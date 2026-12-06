package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// sunshineHTTP is Sunshine's default GameStream HTTP port; the share is "ready" once it answers.
const sunshineHTTP = "127.0.0.1:47989"

// pollInterval is how often members poll the room (and their heartbeat), so how fast viewers notice a share.
const pollInterval = 500 * time.Millisecond

// Window is a shareable top-level window.
type Window struct {
	HWND  int64  `json:"hwnd"`
	Title string `json:"title"`
	App   string `json:"app"`
	pid   uint32
}

// View is everything the page shows. The page polls CoView.State.
type View struct {
	InRoom      bool       `json:"inRoom"`
	IsOwner     bool       `json:"isOwner"`
	Passcode    string     `json:"passcode"` // owner only
	LocalIPs    []string   `json:"localIps"` // owner only: addresses members can type to join
	Room        *RoomState `json:"room"`
	Sharing     bool       `json:"sharing"`     // this CoView is the sharer
	ShareNote   string     `json:"shareNote"`   // sharer only: a problem with the shared window
	Viewer      string     `json:"viewer"`      // "", "connecting", "reconnecting" or "watching"
	ViewerTry   int        `json:"viewerTry"`   // reconnect attempt, from 1, while reconnecting
	ViewerNote  string     `json:"viewerNote"`  // why the viewer dropped, until it is watching again
	ViewerStats string     `json:"viewerStats"` // how the stream is doing, while watching
	Volume      int        `json:"volume"`      // viewer volume, 0-100
	OnTop       bool       `json:"onTop"`       // keep the viewer window above other windows
	Status      string     `json:"status"`
	Hostname    string     `json:"hostname"`
}

// Controller is the "CoView" service the page calls. It is a room member: it polls the room
// once a second (which is also its heartbeat) and starts/stops Sunshine and Moonlight to match.
type Controller struct {
	mu       sync.Mutex
	dataDir  string
	id       Identity
	nick     string
	room     *Room // set while we own the room
	server   *http.Server
	disco    net.PacketConn // answers room discovery while we own the room
	roomURL  string
	roomHost string // replaces loopback addresses of members on the owner's machine
	token    string
	state    *RoomState
	lastOK   time.Time
	gen      int // bumped by every local change, so a poll that raced with it is dropped
	status   string

	host         *proc
	shareHWND    int64  // window our host captures
	trusted      string // member certs last written to Sunshine's state file
	viewer       *proc
	viewerSeq    int    // share the viewer was started for
	viewerTry    int    // reconnects since the viewer last reached "watching"
	viewerNote   string // why it last dropped
	volume       int    // 0-100, also in viewer\volume where Moonlight reads it
	onTop        bool
	styled       string    // title and on-top state last applied to the viewer window
	firewallOnce sync.Once // asked Windows to let other PCs in, see openFirewall
	hostname     string
	httpClient   http.Client
}

func NewController(dataDir string, id Identity) *Controller {
	c := &Controller{dataDir: dataDir, id: id, httpClient: http.Client{Timeout: 3 * time.Second}}
	c.hostname, _ = os.Hostname()
	c.volume = readVolume(dataDir)
	go func() {
		for range time.Tick(pollInterval) {
			c.tick()
		}
	}()
	return c
}

func (c *Controller) State() View {
	c.mu.Lock()
	defer c.mu.Unlock()
	v := View{InRoom: c.token != "", IsOwner: c.room != nil, Room: c.state, Status: c.status, Hostname: c.hostname,
		Sharing: c.host.running(), Volume: c.volume, OnTop: c.onTop}
	if v.Sharing && windowMinimized(c.shareHWND) {
		// Windows stops drawing minimized windows, so capture gets no new frames
		v.ShareNote = "共享的窗口被最小化了，大家看到的是静止画面。把它还原就好，放在其他窗口后面也没关系。"
	}
	switch {
	case c.viewer.running() && c.viewer.marked.Load():
		v.Viewer, v.ViewerStats = "watching", c.viewer.liveStats()
	case c.viewer.running() && c.viewerTry > 0, c.viewer.failed() && c.viewerTry < len(viewerRetry):
		v.Viewer, v.ViewerTry, v.ViewerNote = "reconnecting", max(c.viewerTry, 1), c.viewerNote
	case c.viewer.running():
		v.Viewer = "connecting"
	case c.viewer.failed():
		v.ViewerNote = c.viewerNote
	}
	if c.room != nil {
		v.Passcode = c.room.Passcode()
		v.LocalIPs = localIPs()
	}
	return v
}

func (c *Controller) CreateRoom(nick, name string, allowAll bool) error {
	c.openFirewall()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token != "" {
		return errors.New("已经在房间里")
	}
	ln, err := net.Listen("tcp", ":"+strconv.Itoa(RoomPort))
	if err != nil {
		return fmt.Errorf("无法开启房间端口 %d（是否已经开了一个房间？）: %w", RoomPort, err)
	}
	room := NewRoom(name, allowAll)
	c.server = &http.Server{Handler: room.Handler(), ReadHeaderTimeout: 5 * time.Second}
	go c.server.Serve(ln)
	// Discovery is a convenience: if the UDP port is taken, members can still type the address.
	if c.disco, err = net.ListenPacket("udp4", ":"+strconv.Itoa(RoomPort)); err == nil {
		go serveDiscovery(c.disco, func() roomBeacon {
			name, members := room.Size()
			return roomBeacon{ID: c.id.UUID(), Name: name, Owner: nick, Members: members}
		})
	}
	c.room, c.nick = room, nick
	c.joined(room.AddOwner(nick, c.id.CertPEM), "127.0.0.1:"+strconv.Itoa(RoomPort))
	return nil
}

func (c *Controller) JoinRoom(addr, passcode, nick string) error {
	addr = strings.TrimSpace(addr)
	if _, _, err := net.SplitHostPort(addr); err != nil {
		addr = net.JoinHostPort(strings.Trim(addr, "[]"), strconv.Itoa(RoomPort))
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token != "" {
		return errors.New("已经在房间里")
	}
	var out struct{ Token string }
	if err := c.post("http://"+addr, "/join", roomRequest{Passcode: strings.TrimSpace(passcode), Name: nick, Cert: c.id.CertPEM}, &out); err != nil {
		return err
	}
	c.nick = nick
	c.joined(out.Token, addr)
	return nil
}

// joined records membership. Call with c.mu held.
func (c *Controller) joined(token, addr string) {
	c.token, c.roomURL, c.lastOK, c.status = token, "http://"+addr, time.Now(), ""
	c.roomHost, _, _ = net.SplitHostPort(addr)
	c.gen++
}

func (c *Controller) LeaveRoom() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token != "" {
		c.post(c.roomURL, "/leave", roomRequest{Token: c.token}, nil)
	}
	c.leave("")
}

// leave drops local membership and stops everything. Call with c.mu held.
func (c *Controller) leave(status string) {
	c.host.kill()
	c.viewer.kill()
	c.host, c.viewer, c.viewerSeq, c.trusted = nil, nil, 0, ""
	if c.server != nil {
		c.server.Shutdown(context.Background())
	}
	if c.disco != nil {
		c.disco.Close()
	}
	c.room, c.server, c.disco, c.token, c.state, c.status = nil, nil, nil, "", nil, status
	c.gen++
}

func (c *Controller) ListWindows() []Window { return listWindows() }

// FindRooms lists open rooms on the LAN, the tailnet and this PC.
func (c *Controller) FindRooms() []FoundRoom { return discoverRooms(800 * time.Millisecond) }

func (c *Controller) StartShare(hwnd int64, title string) error {
	c.openFirewall()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token == "" {
		return errors.New("还没有加入房间")
	}
	var st RoomState
	if err := c.post(c.roomURL, "/share", roomRequest{Token: c.token, Action: "start", Title: title}, &st); err != nil {
		return err
	}
	c.gen++
	c.state = &st
	host, err := startHost(c.dataDir, c.id, c.nick, hwnd, st.Members, st.You)
	if err != nil {
		c.post(c.roomURL, "/share", roomRequest{Token: c.token, Action: "stop"}, &st)
		return err
	}
	c.host, c.shareHWND, c.trusted, c.status = host, hwnd, certsOf(st.Members), ""
	go c.announceWhenReady(host, c.roomURL, c.token)
	return nil
}

// openFirewall lets other PCs reach our room and stream before we start listening. It may show
// a UAC prompt, so it runs without c.mu, and it asks at most once per run.
func (c *Controller) openFirewall() {
	c.firewallOnce.Do(func() {
		if !allowThroughFirewall() {
			c.mu.Lock()
			c.status = "没有放行防火墙，其他电脑可能连不上你。可以在 Windows 的“允许应用通过防火墙”里勾上 CoView 和 sunshine。"
			c.mu.Unlock()
		}
	})
}

// announceWhenReady tells the room the moment Sunshine accepts connections, instead of waiting
// for the next poll, so viewers start connecting as early as possible.
func (c *Controller) announceWhenReady(host *proc, url, token string) {
	for host.running() {
		if conn, err := net.DialTimeout("tcp", sunshineHTTP, 100*time.Millisecond); err == nil {
			conn.Close()
			c.post(url, "/share", roomRequest{Token: token, Action: "ready"}, nil)
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// SwitchShare points our running share at another window; viewers stay connected.
func (c *Controller) SwitchShare(hwnd int64, title string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.host.running() {
		return errors.New("你没有在共享")
	}
	if err := writeCaptureTarget(c.dataDir, hwnd); err != nil {
		return err
	}
	c.shareHWND = hwnd
	var st RoomState
	if err := c.post(c.roomURL, "/share", roomRequest{Token: c.token, Action: "title", Title: title}, &st); err != nil {
		return err
	}
	c.state = &st
	return nil
}

// StopShare ends our own share, or, for the owner, whoever is sharing.
func (c *Controller) StopShare() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stopShare()
}

// stopShare is StopShare with c.mu held.
func (c *Controller) stopShare() error {
	if c.token == "" {
		return nil
	}
	var st RoomState
	err := c.post(c.roomURL, "/share", roomRequest{Token: c.token, Action: "stop"}, &st)
	if err == nil {
		c.state = &st
	}
	c.host.kill()
	c.host = nil
	c.gen++
	return err
}

// Kick removes a member from our room (owner only).
func (c *Controller) Kick(id string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.room == nil {
		return errors.New("只有房主可以移出成员")
	}
	return c.room.Kick(id)
}

func (c *Controller) SetAllowAll(v bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.room != nil {
		c.room.SetAllowAll(v)
	}
}

// viewerRetry is how long to wait before each reconnect of a viewer that dropped; then it gives up.
var viewerRetry = []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 15 * time.Second}

// startViewer opens a viewer on the sharer of sh. Call with c.mu held.
func (c *Controller) startViewer(sh *Share) {
	for _, m := range c.state.Members {
		if m.ID != sh.MemberID {
			continue
		}
		addr := m.Addr
		if ip := net.ParseIP(addr); ip != nil && ip.IsLoopback() {
			addr = c.roomHost
		}
		v, err := startViewer(c.dataDir, c.id, addr, m.Cert)
		if err != nil {
			c.status = err.Error()
		}
		c.viewer = v
	}
}

// SetVolume sets how loud the viewer plays, 0-100; Moonlight picks it up within a second.
func (c *Controller) SetVolume(volume int) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.volume = min(max(volume, 0), 100)
	return writeVolume(c.dataDir, c.volume)
}

// SetOnTop keeps the viewer window above other windows, or not.
func (c *Controller) SetOnTop(on bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.onTop = on
}

// ReopenViewer reopens the viewer window after the user closed it.
func (c *Controller) ReopenViewer() {
	c.mu.Lock()
	c.viewerSeq = 0
	c.mu.Unlock()
}

// tick polls the room and brings the local processes in line with it.
func (c *Controller) tick() {
	c.mu.Lock()
	url, token, gen, watching := c.roomURL, c.token, c.gen, c.viewer.liveStats()
	c.mu.Unlock()
	if token == "" {
		return
	}
	var st RoomState
	err := c.post(url, "/state", roomRequest{Token: token, Stats: watching}, &st)

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gen != gen {
		return
	}
	var re *roomError
	if errors.As(err, &re) && re.code == http.StatusUnauthorized {
		c.leave(re.msg) // kicked, or dropped after a long outage: no point retrying
		return
	}
	if err != nil {
		if time.Since(c.lastOK) > memberTimeout {
			c.leave("和房间断开了：" + err.Error())
		}
		return
	}
	c.lastOK, c.state = time.Now(), &st
	if c.reconcile() {
		go c.post(url, "/share", roomRequest{Token: token, Action: "ready"}, nil)
	}
}

// reconcile starts/stops Sunshine and Moonlight to match c.state and reports whether our
// freshly started host should be announced as ready. Call with c.mu held.
func (c *Controller) reconcile() (announceReady bool) {
	sh := c.state.Share
	mine := sh != nil && sh.MemberID == c.state.You

	if !mine && c.host != nil {
		c.host.kill() // the owner stopped us, or the room lost track of us
		c.host = nil
	}
	if mine {
		if !c.host.running() {
			c.status = "共享端已退出，详情见数据目录 host\\sunshine.log"
			c.host = nil
			go c.post(c.roomURL, "/share", roomRequest{Token: c.token, Action: "stop"}, nil)
			return false
		}
		if !windowExists(c.shareHWND) {
			c.stopShare()
			c.status = "共享的窗口已经关闭，共享已停止"
			return false
		}
		if certs := certsOf(c.state.Members); certs != c.trusted {
			if err := writeTrustedMembers(filepath.Join(c.dataDir, "host", "state.json"), c.id, c.state.Members, c.state.You); err == nil {
				c.trusted = certs
			}
		}
		if !sh.Ready {
			if conn, err := net.DialTimeout("tcp", sunshineHTTP, 300*time.Millisecond); err == nil {
				conn.Close()
				return true
			}
		}
	}

	watch := sh != nil && !mine && sh.Ready
	if !watch || sh.Seq != c.viewerSeq {
		c.viewer.kill()
		c.viewer = nil
	}
	if !watch {
		c.viewerSeq = 0
		return false
	}
	if sh.Seq != c.viewerSeq {
		c.viewerSeq, c.viewerTry, c.viewerNote = sh.Seq, 0, "" // set even on failure, so a broken viewer is not relaunched every second
		c.startViewer(sh)
	} else if v := c.viewer; v.running() && v.marked.Load() {
		// Name the window after what it shows, and keep it on top if asked
		who := "?"
		for _, m := range c.state.Members {
			if m.ID == sh.MemberID {
				who = m.Name
			}
		}
		title := "CoView · 正在看 " + who + " 的共享：" + sh.Title
		if key := fmt.Sprint(v.cmd.Process.Pid, title, c.onTop); key != c.styled {
			c.styled = key
			// Off the lock: setting another process's window title waits for that process
			go func(pid int, onTop bool) {
				if !styleViewer(pid, title, onTop) {
					c.mu.Lock()
					if c.styled == key {
						c.styled = "" // window not up yet: try again on the next poll
					}
					c.mu.Unlock()
				}
			}(v.cmd.Process.Pid, c.onTop)
		}
	} else if v.failed() {
		// It died on its own while the share goes on (network drop, crash): reopen it, waiting longer
		// each time. A user who closed the window (exit code 0) gets the "reopen" button instead.
		if v.marked.Load() {
			c.viewerTry = 0 // it had been watching, so this is a fresh drop
		}
		c.viewerNote = explainViewer(v.why())
		if c.viewerTry < len(viewerRetry) && time.Since(v.ended) >= viewerRetry[c.viewerTry] {
			c.viewerTry++
			c.startViewer(sh)
		}
	}
	return false
}

func certsOf(members []Member) string {
	var b strings.Builder
	for _, m := range members {
		b.WriteString(m.Cert)
	}
	return b.String()
}

// roomError is a refusal from the room service (as opposed to not reaching it).
type roomError struct {
	code int
	msg  string
}

func (e *roomError) Error() string { return e.msg }

// post sends a room request and decodes the JSON answer into out (if not nil).
func (c *Controller) post(base, path string, in roomRequest, out any) error {
	body, _ := json.Marshal(in)
	resp, err := c.httpClient.Post(base+path, "application/json", bytes.NewReader(body))
	if err != nil {
		host := strings.TrimPrefix(base, "http://")
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		return errors.New(explainDial(host, err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return &roomError{resp.StatusCode, strings.TrimSpace(string(msg))}
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// localIPs lists this machine's IPv4 addresses (LAN and Tailscale) for the owner to hand out.
func localIPs() []string {
	var ips []string
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && !n.IP.IsLoopback() && !n.IP.IsLinkLocalUnicast() {
			ips = append(ips, n.IP.String())
		}
	}
	return ips
}
