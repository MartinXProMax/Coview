package main

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"image"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/egoist/mygo"

	"coview/voice"
)

// sunshineHTTP is Sunshine's default GameStream HTTP port; the share is "ready" once it answers.
const sunshineHTTP = "127.0.0.1:47989"

// pollInterval is the room heartbeat interval. A ready share can wake it early.
const pollInterval = 500 * time.Millisecond

// roomCloseWait is how long a closing room waits for every member to hear it closed (they poll
// every pollInterval) before it stops answering.
const roomCloseWait = 2 * time.Second

// refusedTimeout: a room whose PC refuses the connection is gone (nothing listens on RoomPort
// while CoView is not running), so a member leaves after this long rather than memberTimeout.
const refusedTimeout = 1500 * time.Millisecond

// Window is a shareable top-level window.
type Window struct {
	HWND  int64  `json:"hwnd"`
	Title string `json:"title"`
	App   string `json:"app"`
	pid   uint32
	path  string // the program's file
}

// View is everything the page shows. The page polls CoView.State.
type View struct {
	InRoom      bool          `json:"inRoom"`
	IsOwner     bool          `json:"isOwner"`
	Passcode    string        `json:"passcode"` // the owner's, and members' while the owner lets them invite
	LocalIPs    []string      `json:"localIps"` // likewise: the owner's addresses friends can type to join
	Room        *RoomState    `json:"room"`
	Sharing     bool          `json:"sharing"`     // this CoView is the sharer
	ShareNote   string        `json:"shareNote"`   // sharer only: a problem with the shared window
	Viewer      string        `json:"viewer"`      // "", "connecting" or "watching"
	ViewerNote  string        `json:"viewerNote"`  // why the viewer quit with an error, until it is reopened
	ViewerStats string        `json:"viewerStats"` // how the stream is doing, while watching
	ViewerFound bool          `json:"viewerFound"` // CoView has the viewer's window, so it can play inside the page
	Volume      int           `json:"volume"`      // viewer volume, 0-100
	OnTop       bool          `json:"onTop"`       // keep the viewer window above other windows
	Playback    Playback      `json:"playback"`
	Status      string        `json:"status"`
	Hostname    string        `json:"hostname"`
	Chat        []ChatMessage `json:"chat"`    // the room's chat this CoView has seen, oldest first
	CanChat     bool          `json:"canChat"` // the owner's CoView has a chat
	CanInk      bool          `json:"canInk"`  // and a pen: it passes strokes on
	Voice       VoiceView     `json:"voice"`
	Sound       SoundView     `json:"sound"`      // the sound console: levels and the background music
	Nick        string        `json:"nick"`       // the name last used in a room
	JoinAddr    string        `json:"joinAddr"`   // the room address that last worked
	LastWindow  *Window       `json:"lastWindow"` // the window last shared, while it is open and nobody shares
}

// VoiceView is this CoView in the room's voice.
type VoiceView struct {
	Can       bool   `json:"can"`       // this CoView and the owner's both have voice
	On        bool   `json:"on"`        // in the voice (connected or connecting), talking
	Connected bool   `json:"connected"` // its connection is up
	Muted     bool   `json:"muted"`     // the microphone is off
	Note      string `json:"note"`      // a problem with it, "" if none
}

// Controller is the "CoView" service the page calls. It follows the room state and
// starts/stops Sunshine and Moonlight to match.
type Controller struct {
	mu       sync.Mutex
	dataDir  string
	id       Identity
	nick     string
	room     *Room // set while we own the room
	server   *http.Server
	disco    net.PacketConn // answers room discovery while we own the room
	closed   chan struct{}  // closes once the room we closed last let its members hear it; nil before
	roomURL  string
	roomHost string // replaces loopback addresses of members on the owner's machine
	token    string
	state    *RoomState
	chat     []ChatMessage      // the last chatKeep messages seen, oldest first
	sfu      *voice.SFU         // passes the room's voice on, while we own a room that has it
	muted    bool               // our microphone is off (kept across joins)
	voiceErr string             // why voice stopped or did not start
	gains    map[string]float32 // how loud each member plays, by ID; 1 if not set
	lastOK   time.Time
	gen      int // bumped by every local change, so a poll that raced with it is dropped
	status   string

	// our sound (sound.go): the voice and the room's music
	voice      *voice.Engine      // our sound engine: while we are in the voice, or listen to the music
	voiceMusic bool               // it takes the room's music: the owner's CoView has featureMusic
	talk       bool               // we are in the voice: the microphone is on and we have a slot
	starting   bool               // the engine is being started, without c.mu
	listenOff  string             // the room token the engine would not start with only to listen
	talkSent   time.Time          // when we last told the room we talk or only listen
	music      *musicPlayer       // the music we play to the room, nil for none
	musicSeq   int                // the room's Music.Seq since we play
	musicSince time.Time          // when we started playing
	musicTitle string             // what we told the room plays
	musicNote  string             // why the music we played stopped by itself, "" if it did not
	app        *appCapture        // the program whose sound we play to the room, nil for none
	songs      []Song             // the music library's songs
	libNote    string             // why the library would not load
	sfxToken   string             // the membership whose effects we follow (sfx.go), "" for none
	sfxCancel  context.CancelFunc // ends following them
	sfxMuted   map[string]bool    // members whose effects do not play here, by ID
	sfxSent    []time.Time        // when we last played effects, for sfxBurst
	sfxLast    SfxPlay            // the last of the others' effects played here
	sfxLastAt  time.Time          // when

	// the effects decoded, apart from c.mu: decoding takes a moment
	sfxMu      sync.Mutex
	sfxDecoded map[string][]float32 // by hash
	sfxOrder   []string             // their hashes, the least recently decoded first
	sfxBytes   int

	host         *proc
	shareHWND    int64  // window our host captures
	shareTitle   string // local capture target, authoritative until the room catches up
	syncingTitle bool
	titleFailed  bool
	stopping     int    // share whose stop request is in flight
	trusted      string // member certs last written to Sunshine's state file
	viewer       *proc
	viewerSeq    int // share the viewer was started for
	volume       int // 0-100, also in viewer\volume where Moonlight reads it
	onTop        bool
	playback     Playback       // stream settings for the next viewer; also in playback.json
	viewerTitle  string         // names the viewer window after what it shows, when it is a window of its own
	mainHWND     uintptr        // CoView's own window, which the viewer plays inside (Playback.Embed)
	overlay      *overlayWindow // bullet comments and the pen over the picture (ui_overlay.go); nil in tests
	sharebar     *sharebar      // the sharer's toolbar over the window we share (ui_sharebar.go); nil in tests
	stage        [4]float32     // where in the window it plays: x, y, width, height in DIPs; 0 = not laid out
	place        chan struct{}
	firewallOnce sync.Once // asked Windows to let other PCs in, see openFirewall
	hostname     string
	httpClient   http.Client
	prefs        Prefs            // also in prefs.json
	avatar       []byte           // this CoView's avatar, also in avatar.jpg; nil for none
	alert        func(msg string) // tells the user of news in the room while CoView is in the background
	inkShare     int              // the share whose picture the overlay's strokes are on

	// the pen's strokes (ink.go), apart from c.mu, which waits on the network at times, so that
	// drawing never does
	inkMu     sync.Mutex
	inkToken  string               // the membership whose ink we follow, "" for none
	inkYou    string               // our member ID in it
	inkOut    map[string]InkStroke // our strokes changed since we last sent them, by ID, whole
	inkSent   map[string]int       // points of our free lines being drawn that the room has, by ID
	inkDelta  bool                 // the room takes a free line's new points alone (featureInkDelta)
	inkClear  bool                 // take all ours away, before inkOut
	inkGen    int                  // counts ClearInk
	inkResync bool                 // the overlay wants all the room's ink again (ResyncInk)
	inkKick   chan struct{}
	inkClient http.Client        // for the long polls of POST /ink
	inkCancel context.CancelFunc // ends following the room's ink
	inkPoll   context.CancelFunc // ends the long poll waiting
}

func NewController(dataDir string, id Identity) *Controller {
	c := &Controller{dataDir: dataDir, id: id, httpClient: http.Client{Timeout: 3 * time.Second},
		inkClient: http.Client{Timeout: inkWait + 5*time.Second}, inkKick: make(chan struct{}, 1)}
	c.hostname, _ = os.Hostname()
	c.volume = readVolume(dataDir)
	c.playback = readPlayback(dataDir)
	c.prefs = readPrefs(dataDir)
	c.avatar = readAvatar(dataDir, c.prefs.Avatar)
	c.place = make(chan struct{}, 1)
	go c.placer()
	go c.loadLibrary()
	go builtins() // the effects board's own sounds take a moment to make: not while the window waits
	go func() {
		for {
			if !c.tick() {
				time.Sleep(pollInterval)
			}
		}
	}()
	return c
}

func (c *Controller) State() View {
	c.mu.Lock()
	v := View{InRoom: c.token != "", IsOwner: c.room != nil, Room: c.state, Status: c.status, Hostname: c.hostname,
		Sharing: c.host.running(), Volume: c.volume, OnTop: c.onTop, Playback: c.playback,
		Nick: c.prefs.Nick, JoinAddr: c.prefs.JoinAddr, Chat: c.chat[:len(c.chat):len(c.chat)]}
	if c.state != nil {
		v.CanChat = slices.Contains(c.state.Features, featureChat)
		v.CanInk = slices.Contains(c.state.Features, featureInk)
	}
	if v.Sharing && c.host.audioOff.Load() {
		v.ShareNote = "无法采集这个程序的声音，当前只共享画面。"
	}
	if v.Sharing && c.titleFailed {
		v.ShareNote += "本地已切换窗口，房间标题未同步，正在重试。"
	} else if v.Sharing && c.syncingTitle {
		v.ShareNote += "已切换窗口，正在同步房间标题。"
	}
	c.soundView(&v)
	findLastWindow := c.state != nil && c.state.Share == nil
	shareApp, shareTitle, shareHWND := c.prefs.ShareApp, c.prefs.ShareTitle, c.shareHWND
	switch {
	case c.viewer.running() && c.viewer.marked.Load():
		v.Viewer, v.ViewerStats, v.ViewerFound = "watching", c.viewer.liveStats(), c.viewer.window.Load() != 0
	case c.viewer.running():
		v.Viewer = "connecting"
	case c.viewer.failed():
		v.ViewerNote = explainViewer(c.viewer.why())
	}
	switch {
	case c.room != nil:
		v.Passcode = c.room.Passcode()
		v.LocalIPs = localIPs()
		c.room.SetAddrs(v.LocalIPs) // what members inviting friends hand out
	case c.state != nil && c.state.Invite != nil:
		v.Passcode, v.LocalIPs = c.state.Invite.Passcode, c.state.Invite.Addrs
	}
	c.mu.Unlock()
	if findLastWindow {
		v.LastWindow = lastWindow(listWindows(), shareApp, shareTitle)
	}
	if v.Sharing && windowMinimized(shareHWND) {
		// Windows stops drawing minimized windows, so capture gets no new frames
		v.ShareNote += "共享的窗口被最小化了，大家看到的是静止画面。把它还原就好，放在其他窗口后面也没关系。"
	}
	return v
}

// CreateRoom opens a room named name, owned by this CoView as nick, with the bio and avatar
// from the lobby's profile card.
func (c *Controller) CreateRoom(name string, allowAll bool, nick, bio string) error {
	c.openFirewall()
	c.WaitClosed() // the room closed last holds the port until its members heard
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
	room.SetAddrs(localIPs())
	c.server = &http.Server{Handler: room.Handler(), ReadHeaderTimeout: 5 * time.Second}
	go c.server.Serve(ln)
	me := c.profile(nick, bio)
	// Discovery is a convenience: if the UDP port is taken, members can still type the address.
	if c.disco, err = net.ListenPacket("udp4", ":"+strconv.Itoa(RoomPort)); err == nil {
		go serveDiscovery(c.disco, func() roomBeacon {
			name, members := room.Size()
			avatar, _ := room.OwnerAvatar()
			return roomBeacon{ID: c.id.UUID(), Name: name, Owner: me.Name, Members: members, Avatar: avatar}
		})
	}
	// Voice too is a convenience: without its port the room has none, and says so to members.
	if sfu, err := voice.NewSFU(voice.Port, room.VoiceGone); err == nil {
		room.SetVoice(sfu)
		c.sfu = sfu
	} else {
		c.voiceErr = fmt.Sprintf("语音端口 %d 被占用，这个房间暂时没有语音", voice.Port)
	}
	c.room, c.nick = room, me.Name
	c.joined(room.AddOwner(me, c.id.CertPEM), "127.0.0.1:"+strconv.Itoa(RoomPort))
	return nil
}

// JoinRoom joins the room at addr, which may list several addresses of the owner, as an invite
// does (LAN and Tailscale); the first that answers is used.
func (c *Controller) JoinRoom(addr, passcode, nick, bio string) error {
	var addrs []string
	for _, a := range strings.FieldsFunc(addr, func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune("/,，、", r) }) {
		if _, _, err := net.SplitHostPort(a); err != nil {
			a = net.JoinHostPort(strings.Trim(a, "[]"), strconv.Itoa(RoomPort))
		}
		addrs = append(addrs, a)
	}
	if len(addrs) == 0 {
		return errors.New("请填写房主地址")
	}
	addr = firstAnswering(addrs)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token != "" {
		return errors.New("已经在房间里")
	}
	me := c.profile(nick, bio)
	var out struct{ Token string }
	join := roomRequest{Passcode: strings.TrimSpace(passcode), Name: me.Name, Bio: me.Bio, Avatar: me.Avatar, Cert: c.id.CertPEM}
	if err := c.post("http://"+addr, "/join", join, &out); err != nil {
		return err
	}
	c.nick = me.Name
	c.remember(func(p *Prefs) { p.JoinAddr = strings.TrimSuffix(addr, ":"+strconv.Itoa(RoomPort)) })
	c.joined(out.Token, addr)
	return nil
}

// firstAnswering returns the first of addrs that accepts a connection, trying them all at once,
// or addrs[0] if none does, so that joining it explains why.
func firstAnswering(addrs []string) string {
	if len(addrs) == 1 {
		return addrs[0]
	}
	ok := make(chan string, len(addrs))
	for _, a := range addrs {
		go func() {
			conn, err := net.DialTimeout("tcp", a, 1500*time.Millisecond)
			if err != nil {
				a = ""
			} else {
				conn.Close()
			}
			ok <- a
		}()
	}
	for range addrs {
		if a := <-ok; a != "" {
			return a
		}
	}
	return addrs[0]
}

// profile is who this CoView is in the room it enters: nick and bio as the lobby has them (the
// last name, or the PC's, for none), and its avatar. Call with c.mu held.
func (c *Controller) profile(nick, bio string) Profile {
	c.saveProfileText(nick, bio)
	return Profile{Name: firstNonEmpty(cleanName(c.prefs.Nick), cleanName(c.hostname), "无名氏"), Bio: c.prefs.Bio, Avatar: c.avatar}
}

// SetProfileText saves the name and bio typed in the lobby, for the next room. An empty name
// keeps the last one.
func (c *Controller) SetProfileText(name, bio string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.saveProfileText(name, bio)
}

// saveProfileText is SetProfileText with c.mu held.
func (c *Controller) saveProfileText(name, bio string) {
	name, bio = cleanName(name), cleanBio(bio)
	if (name == "" || name == c.prefs.Nick) && bio == c.prefs.Bio {
		return
	}
	c.remember(func(p *Prefs) {
		if name != "" {
			p.Nick = name
		}
		p.Bio = bio
	})
}

// SetAvatar makes the square crop of a picture the user picked (pictureSize's upright pixels)
// this CoView's avatar, and returns it as rooms get it. On an error the avatar stays as it was.
func (c *Controller) SetAvatar(picture []byte, crop image.Rectangle) ([]byte, error) {
	jpg, err := makeAvatar(picture, crop)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := os.WriteFile(avatarFile(c.dataDir), jpg, 0o644); err != nil {
		return nil, fmt.Errorf("头像没能保存：%w", err)
	}
	c.avatar = jpg
	c.remember(func(p *Prefs) { p.Avatar = avatarHash(jpg) })
	return jpg, nil
}

// ClearAvatar goes back to the name's initial.
func (c *Controller) ClearAvatar() {
	c.mu.Lock()
	defer c.mu.Unlock()
	os.Remove(avatarFile(c.dataDir))
	c.avatar = nil
	c.remember(func(p *Prefs) { p.Avatar = "" })
}

// OwnAvatar is this CoView's avatar, nil for none.
func (c *Controller) OwnAvatar() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.avatar
}

// Avatar gets a room member's avatar by its hash, from the room's owner (its own without asking).
func (c *Controller) Avatar(hash string) ([]byte, error) {
	c.mu.Lock()
	url, token, own := c.roomURL, c.token, c.avatar
	c.mu.Unlock()
	if hash != "" && hash == avatarHash(own) {
		return own, nil
	}
	if token == "" {
		return nil, errors.New("不在房间里")
	}
	var b []byte
	if err := c.post(url, "/avatar", roomRequest{Token: token, Hash: hash}, &b); err != nil {
		return nil, err
	}
	if avatarHash(b) != hash {
		return nil, errors.New("头像和它的哈希对不上")
	}
	return b, nil
}

// RoomAvatar gets the avatar of a room's owner, as the lobby lists the room: from the owner's
// CoView at addr (an IP, on RoomPort unless it says), which serves it to anyone, as discovery
// tells anyone the owner's name.
func (c *Controller) RoomAvatar(addr, hash string) ([]byte, error) {
	if _, _, err := net.SplitHostPort(addr); err != nil {
		addr = net.JoinHostPort(addr, strconv.Itoa(RoomPort))
	}
	resp, err := c.httpClient.Get("http://" + addr + "/owner-avatar")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("房主的头像没拿到（%d）", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxAvatarBytes+1))
	switch {
	case err != nil:
		return nil, err
	case len(b) > maxAvatarBytes:
		return nil, errors.New("头像太大")
	case avatarHash(b) != hash:
		return nil, errors.New("头像和它的哈希对不上")
	}
	return b, nil
}

// savedPrefs is what CoView remembers, for the window to start from.
func (c *Controller) savedPrefs() Prefs {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.prefs
}

// setPref changes what CoView remembers, from the window.
func (c *Controller) setPref(change func(*Prefs)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.remember(change)
}

// remember changes and saves the prefs. Call with c.mu held.
func (c *Controller) remember(change func(*Prefs)) {
	change(&c.prefs)
	writePrefs(c.dataDir, c.prefs) // only a convenience: not worth failing over
}

// rememberShare notes the program of the window shared, for "share the last window". Call with c.mu held.
func (c *Controller) rememberShare(hwnd int64, title string) {
	for _, w := range listWindows() {
		if w.HWND == hwnd {
			c.remember(func(p *Prefs) { p.ShareApp, p.ShareTitle = w.App, title })
		}
	}
}

// joined records membership. Call with c.mu held.
func (c *Controller) joined(token, addr string) {
	c.token, c.roomURL, c.lastOK, c.status, c.chat = token, "http://"+addr, time.Now(), "", nil
	c.roomHost, _, _ = net.SplitHostPort(addr)
	c.gen++
}

// LeaveRoom leaves the room, or, for its owner, closes it: see closeRoom. Before CoView exits,
// WaitClosed lets the members hear it.
func (c *Controller) LeaveRoom() {
	c.mu.Lock()
	url, token, member := c.roomURL, c.token, c.room == nil
	c.leave("")
	c.mu.Unlock()
	if token != "" && member {
		c.post(url, "/leave", roomRequest{Token: token}, nil)
	}
}

// WaitClosed waits until the members of the room we closed heard it, roomCloseWait at most.
func (c *Controller) WaitClosed() {
	c.mu.Lock()
	done := c.closed
	c.mu.Unlock()
	if done != nil {
		<-done
	}
}

// leave drops local membership and stops everything. Call with c.mu held.
func (c *Controller) leave(status string) {
	c.host.kill()
	c.viewer.kill()
	c.host, c.viewer, c.viewerSeq, c.trusted = nil, nil, 0, ""
	c.stopping = 0
	if c.room != nil {
		c.closeRoom()
	}
	c.room, c.server, c.disco, c.token, c.state, c.status, c.chat = nil, nil, nil, "", nil, status, nil
	c.stopInk()
	c.stopSfx()
	c.inkShare = 0
	// Closing waits for their goroutines, which may wait for c.mu
	c.endMusic()
	if e := c.voice; e != nil {
		e.SetMuted(true)
		go e.Close()
	}
	if sfu := c.sfu; sfu != nil {
		go sfu.Close()
	}
	c.voice, c.sfu, c.voiceErr, c.voiceMusic, c.talk, c.listenOff, c.musicNote = nil, nil, "", false, false, "", ""
	c.gen++
}

// closeRoom closes the room we own. Lobbies stop listing it at once; members hear it on their
// next poll and go back to theirs, instead of noticing the owner gone after memberTimeout. The
// room answers until they all have (or roomCloseWait), in the background. Call with c.mu held.
func (c *Controller) closeRoom() {
	room, server := c.room, c.server
	room.Close()
	if c.disco != nil {
		c.disco.Close()
	}
	done := make(chan struct{})
	c.closed = done
	go func() {
		defer close(done)
		for end := time.Now().Add(roomCloseWait); room.Untold() > 0 && time.Now().Before(end); {
			time.Sleep(50 * time.Millisecond)
		}
		if server == nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if server.Shutdown(ctx) != nil {
			server.Close()
		}
	}()
}

// chatSeq is the last chat message seen. Call with c.mu held.
func (c *Controller) chatSeq() int {
	if len(c.chat) == 0 {
		return 0
	}
	return c.chat[len(c.chat)-1].Seq
}

// addChat keeps the messages of an answer that are new, and returns them. Answers can cross (a
// poll and a send), so a message already seen is skipped. Call with c.mu held.
func (c *Controller) addChat(msgs []ChatMessage) []ChatMessage {
	last := c.chatSeq()
	i := slices.IndexFunc(msgs, func(m ChatMessage) bool { return m.Seq > last })
	if i < 0 {
		return nil
	}
	fresh := msgs[i:]
	c.chat = append(c.chat, fresh...)
	if n := len(c.chat); n > chatKeep {
		c.chat = c.chat[n-chatKeep:] // a new start, not a move: State hands out the old slice
	}
	return fresh
}

// SendChat says text in the room's chat.
func (c *Controller) SendChat(text string) error {
	c.mu.Lock()
	if c.token == "" {
		c.mu.Unlock()
		return errors.New("不在房间里")
	}
	url := c.roomURL
	after := c.chatSeq()
	var st RoomState
	in := roomRequest{Token: c.token, Text: text, ChatAfter: &after, Danmaku: !c.prefs.Danmaku.Private}
	c.mu.Unlock()
	if err := c.post(url, "/chat", in, &st); err != nil {
		var re *roomError
		if errors.As(err, &re) && re.code == http.StatusNotFound {
			return errors.New("房主的 CoView 版本较旧，还不能聊天")
		}
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token == in.Token {
		c.overlay.post(overlayNews{bullets: bulletsIn(c.addChat(st.Chat)), you: st.You})
	}
	return nil
}

// ListWindows lists the windows the user can share.
func (c *Controller) ListWindows() []Window { return listWindows() }

// closeWarning says what closing CoView would end for others, or nil if nothing.
func (c *Controller) closeWarning() *closeAsk {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case c.room != nil:
		return &closeAsk{"关闭 CoView 会解散房间", "你是房主。关闭后房间就没有了，房间里的人会马上回到首页。", "解散房间并关闭"}
	case c.host.running():
		what := "你正在共享"
		if st := c.state; st != nil && st.Share != nil && st.Share.Title != "" {
			what += "「" + st.Share.Title + "」"
		}
		return &closeAsk{"关闭 CoView 会停止共享", what + "，关闭后大家就看不到画面了。", "停止共享并关闭"}
	}
	return nil
}

// FindRooms lists open rooms on the LAN, the tailnet and this PC.
func (c *Controller) FindRooms() []FoundRoom { return discoverRooms(800 * time.Millisecond) }

func (c *Controller) StartShare(hwnd int64, title string) error {
	c.openFirewall()
	if err := portTaken(sunshineHTTP); err != nil {
		return err
	}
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
		go c.notifyStop(c.roomURL, c.stopShare())
		return err
	}
	c.shareTitle, c.syncingTitle, c.titleFailed = title, false, false
	c.host, c.shareHWND, c.trusted, c.status = host, hwnd, certsOf(st.Members), ""
	go c.announceWhenReady(host, c.roomURL, c.token, shareSeq(&st))
	c.rememberShare(hwnd, title)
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
func (c *Controller) announceWhenReady(host *proc, url, token string, seq int) {
	const probeInterval = 50 * time.Millisecond
	for host.running() {
		delay := probeInterval
		if conn, err := net.DialTimeout("tcp", sunshineHTTP, probeInterval); err == nil {
			conn.Close()
			err = c.post(url, "/share", roomRequest{Token: token, Action: "ready", ShareSeq: seq}, nil)
			var re *roomError
			if err == nil || errors.As(err, &re) && (re.code == http.StatusConflict || re.code == http.StatusUnauthorized) {
				return
			}
			delay = pollInterval
		}
		select {
		case <-host.done:
			return
		case <-time.After(delay):
		}
	}
}

// portTaken says why we cannot share when something on this PC already holds Sunshine's port
// at addr, usually a Sunshine or Apollo the user installed. Our Sunshine would start anyway, but
// viewers reach the other one, find a certificate they do not trust, and wait until they give up.
func portTaken(addr string) error {
	_, port, _ := net.SplitHostPort(addr)
	// Sunshine holds the port on all addresses, IPv4 only or both families; ask for each.
	if canListen("tcp", ":"+port) && canListen("tcp4", "0.0.0.0:"+port) {
		return nil
	}
	switch name := serverName("http://" + addr + "/serverinfo"); {
	case strings.HasPrefix(name, "CoView"):
		return errors.New("这台电脑上的另一个 CoView 正在共享，或者上次的共享没有退出干净。请先停止它（任务管理器里结束 sunshine.exe），再开始共享。")
	case name != "":
		return fmt.Errorf("这台电脑上已经在运行另一个串流服务「%s」（一般是自己装的 Sunshine 或 Apollo），它占着端口 %s，大家会连到它，看不到你的共享。请先退出它，再开始共享。", name, port)
	default:
		return fmt.Errorf("端口 %s 被别的程序占用了，大家连不上你的共享。请先关掉占用它的程序，再开始共享。", port)
	}
}

func canListen(network, addr string) bool {
	l, err := net.Listen(network, addr)
	if err != nil {
		return false
	}
	l.Close()
	return true
}

// serverName is the name a GameStream host (Sunshine, Apollo) at url gives itself, or "".
func serverName(url string) string {
	client := http.Client{Timeout: time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	var info struct {
		Hostname string `xml:"hostname"`
	}
	xml.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&info)
	return strings.TrimSpace(info.Hostname)
}

// SwitchShare points our running share at another window; viewers stay connected.
func (c *Controller) SwitchShare(hwnd int64, title string) error {
	if !windowExists(hwnd) {
		return errors.New("要共享的窗口已经关闭")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.host.running() || c.state == nil || c.state.Share == nil || c.state.Share.MemberID != c.state.You {
		return errors.New("你没有在共享")
	}
	if err := writeCaptureTarget(c.dataDir, hwnd); err != nil {
		return err
	}
	c.shareHWND, c.shareTitle, c.titleFailed = hwnd, title, false
	c.rememberShare(hwnd, title)
	c.gen++
	st, sh := *c.state, *c.state.Share
	sh.Title = title
	st.Share = &sh
	c.state = &st
	c.kick()
	c.syncShareTitle()
	return nil
}

// syncShareTitle serializes title changes for this host. A failed update is retried by reconcile.
// Call with c.mu held.
func (c *Controller) syncShareTitle() {
	if c.syncingTitle {
		return
	}
	c.syncingTitle = true
	host, url := c.host, c.roomURL
	in := roomRequest{Token: c.token, Action: "title", Title: c.shareTitle, ShareSeq: c.state.Share.Seq}
	go func() {
		err := c.post(url, "/share", in, nil)
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.host != host || shareSeq(c.state) != in.ShareSeq {
			return
		}
		c.syncingTitle = false
		if c.shareTitle != in.Title {
			c.syncShareTitle()
		} else {
			c.titleFailed = err != nil
		}
	}()
}

// StopShare ends our own share, or, for the owner, whoever is sharing.
func (c *Controller) StopShare() error {
	c.mu.Lock()
	url, in := c.roomURL, c.stopShare()
	c.mu.Unlock()
	return c.notifyStop(url, in)
}

// stopShare ends local capture under c.mu and snapshots the share to end on the owner.
func (c *Controller) stopShare() roomRequest {
	seq := shareSeq(c.state)
	c.host.kill()
	c.host = nil
	if c.token == "" || seq == 0 || seq == c.stopping {
		return roomRequest{}
	}
	c.stopping = seq
	if c.state.Share.MemberID == c.state.You {
		st := *c.state
		st.Share = nil
		c.state = &st
	}
	c.kick()
	c.gen++
	return roomRequest{Token: c.token, Action: "stop", ShareSeq: seq}
}

// notifyStop runs without c.mu. An old reply must not replace a later room snapshot.
func (c *Controller) notifyStop(url string, in roomRequest) error {
	if in.Token == "" {
		return nil
	}
	err := c.post(url, "/share", in, nil)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token == in.Token && c.stopping == in.ShareSeq {
		c.stopping = 0
		c.gen++
		if err == nil && shareSeq(c.state) == in.ShareSeq {
			st := *c.state
			st.Share = nil
			c.state = &st
		}
	}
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

// SetAllowInvite lets the members of our room invite friends, or not (owner only).
func (c *Controller) SetAllowInvite(v bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.room != nil {
		c.room.SetAllowInvite(v)
	}
}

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
		v, err := startViewer(c.dataDir, c.id, addr, m.Cert, c.playback)
		if err != nil {
			c.status = err.Error()
		}
		c.viewer = v
		if v != nil {
			go c.findViewerWindow(v)
		}
	}
}

// findViewerWindow notes v's stream window as soon as Moonlight opens it, so that it moves into
// the page before it is seen as a window of its own for long; and again if that window goes.
func (c *Controller) findViewerWindow(v *proc) {
	for v.running() {
		if h := v.window.Load(); h == 0 || !windowExists(int64(h)) {
			if found := viewerWindow(v.cmd.Process.Pid); found != h {
				v.window.Store(found)
				c.kick()
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// kick asks placer to look again. It never blocks.
func (c *Controller) kick() {
	select {
	case c.place <- struct{}{}:
	default:
	}
}

// placer keeps the viewer window where it belongs: inside CoView's window over the page's stage,
// or a window of its own, and the overlay over it, or over the window we share, and the sharer's
// toolbar on that. It runs alone and
// off c.mu, as moving another process's window waits for that process.
func (c *Controller) placer() {
	var done string
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case _, ok := <-c.place:
			if !ok {
				return
			}
		case <-timer.C:
		}
		c.mu.Lock()
		var hwnd uintptr
		if c.viewer != nil {
			hwnd = c.viewer.window.Load()
		}
		shared := c.sharedWindow()
		parent, stage, title, onTop := c.mainHWND, c.stage, c.viewerTitle, c.onTop
		if !c.playback.Embed {
			parent, stage = 0, [4]float32{}
		} else {
			title, onTop = "", false
		}
		overlay, bar := c.overlay, c.sharebar
		c.mu.Unlock()
		if hwnd == 0 {
			bar.follow(shared, overlay.coverShared(shared)) // the bar goes above the overlay
		} else {
			if key := fmt.Sprint(hwnd, parent, stage, title, onTop); key != done {
				placeViewer(hwnd, parent, stage, title, onTop)
				done = key
			}
			overlay.coverViewer(hwnd, parent != 0, stage[2] > 0)
			bar.follow(shared, shared)
		}
		if delay := placementInterval(overlay, bar); delay > 0 {
			timer.Reset(delay)
		} else {
			timer.Stop()
		}
	}
}

// External windows can move without notifying CoView. A hidden bar only watches for the cursor.
func placementInterval(overlay *overlayWindow, bar *sharebar) time.Duration {
	switch {
	case overlay != nil && overlay.follow || bar != nil && bar.shown:
		return 16 * time.Millisecond
	case bar != nil && bar.active:
		return 100 * time.Millisecond
	default:
		return 0
	}
}

// sharedWindow is the window we share while the others can watch it, else 0. Call with c.mu held.
func (c *Controller) sharedWindow() uintptr {
	st := c.state
	if st == nil || st.Share == nil || st.Share.MemberID != st.You || !st.Share.Ready || !c.host.running() {
		return 0
	}
	return uintptr(c.shareHWND)
}

// setMainWindow tells the controller which window the viewer plays inside, and how to tell the
// user of news in the room. alert is called without c.mu, as it may wait for the UI thread.
func (c *Controller) setMainWindow(hwnd uintptr, alert func(msg string)) {
	c.mu.Lock()
	c.mainHWND, c.alert = hwnd, alert
	c.mu.Unlock()
	c.kick()
}

// endViewer closes the viewer before CoView's window goes, as the viewer may be inside it.
func (c *Controller) endViewer() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.viewer.kill()
}

// SetStage tells where the window shows the picture: x, y, width and height in DIPs of its
// content; all 0 when it shows none.
func (c *Controller) SetStage(x, y, width, height float32) {
	c.mu.Lock()
	c.stage = [4]float32{x, y, width, height}
	c.mu.Unlock()
	c.kick()
}

// CloseViewer stops watching, as the viewer window's own close button does; the page then
// offers to reopen it.
func (c *Controller) CloseViewer() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if v := c.viewer; v.running() {
		if h := v.window.Load(); h != 0 {
			closeWindow(h)
		} else {
			v.kill() // still connecting, no window to close yet
		}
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
	c.kick()
}

// SetPlayback saves the viewer's stream settings (the settings form, so not Embed).
func (c *Controller) SetPlayback(p Playback) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	p.Embed = c.playback.Embed
	return c.savePlayback(p)
}

// SetEmbed plays the picture inside CoView's window, or in a window of its own.
func (c *Controller) SetEmbed(on bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.playback
	p.Embed = on
	return c.savePlayback(p)
}

// savePlayback saves p and applies it with c.mu held. An open viewer reopens if Moonlight needs other options
// (on its command line or in its environment);
// moving it in or out of CoView's window needs none, unless it uses its own full screen or mute.
func (c *Controller) savePlayback(p Playback) error {
	if err := writePlayback(c.dataDir, p); err != nil {
		return err
	}
	if c.viewer.running() && (!slices.Equal(p.args(), c.playback.args()) || !slices.Equal(p.env(), c.playback.env())) {
		c.viewerSeq = 0
	}
	c.playback = p
	c.kick()
	return nil
}

// ReopenViewer reopens the viewer window after the user closed it.
func (c *Controller) ReopenViewer() {
	c.mu.Lock()
	c.viewerSeq = 0
	c.mu.Unlock()
}

// tick applies a heartbeat. When the room supports waiting for readiness, send the next
// heartbeat immediately so the server can answer as soon as Sunshine is ready.
func (c *Controller) tick() bool {
	c.mu.Lock()
	if c.token == "" {
		c.mu.Unlock()
		return false
	}
	url, token, gen, watching, after := c.roomURL, c.token, c.gen, c.viewer.liveStats(), c.chatSeq()
	in := roomRequest{Token: token, Stats: watching, Version: mygo.App.Version(), ChatAfter: &after}
	if c.state != nil && slices.Contains(c.state.Features, featureWaitReady) {
		seq := c.state.Share.readySeq()
		in.WaitReady = &seq
	}
	c.mu.Unlock()
	var st RoomState
	err := c.post(url, "/state", in, &st)

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gen != gen {
		return false
	}
	var re *roomError
	if errors.As(err, &re) && re.code == http.StatusUnauthorized {
		c.leave(re.msg) // kicked, the room closed, or dropped after a long outage: no point retrying
		if c.alert != nil {
			go c.alert(re.msg)
		}
		return false
	}
	if err != nil {
		switch gone := time.Since(c.lastOK); {
		case errors.Is(err, errRefused) && gone > refusedTimeout:
			c.leave("房间已经关闭：房主的 CoView 不在了。")
		case gone > memberTimeout:
			c.leave("和房间断开了：" + err.Error())
		}
		return false
	}
	msgs := news(c.state, &st)
	fresh := c.addChat(st.Chat)
	if c.state != nil { // not what was there before we joined
		for _, m := range fresh {
			if m.From != "" && m.From != st.You {
				msgs = append(msgs, m.Name+"："+m.Text)
			}
		}
		c.overlay.post(overlayNews{bullets: bulletsIn(fresh), you: st.You})
	}
	if seq := shareSeq(&st); seq != c.inkShare { // a new picture: what was drawn on the last is gone
		c.inkShare = seq
		c.overlay.post(overlayNews{reset: true})
	}
	if len(msgs) > 0 && c.alert != nil {
		go c.alert(strings.Join(msgs, "\n"))
	}
	st.Chat = nil // kept in c.chat; the state the window compares stays small
	c.lastOK, c.state = time.Now(), &st
	c.kick() // the overlay may go over the window we share, or come off it
	c.startInk()
	c.startSfx()
	c.applyGains()
	c.syncSound()
	c.reconcile()
	return slices.Contains(st.Features, featureWaitReady)
}

// reconcile starts/stops Sunshine and Moonlight to match c.state. Call with c.mu held.
func (c *Controller) reconcile() {
	sh := c.state.Share
	mine := sh != nil && sh.MemberID == c.state.You

	if !mine && c.host != nil {
		c.host.kill() // the owner stopped us, or the room lost track of us
		c.host = nil
	}
	if mine {
		if c.stopping != 0 && sh.Seq == c.stopping {
			c.state.Share = nil
			return
		}
		if !c.host.running() {
			c.status = "共享端已退出，详情见数据目录 host\\sunshine.log"
			go c.notifyStop(c.roomURL, c.stopShare())
			return
		}
		if !windowExists(c.shareHWND) {
			go c.notifyStop(c.roomURL, c.stopShare())
			c.status = "共享的窗口已经关闭，共享已停止"
			return
		}
		if sh.Title != c.shareTitle {
			sh.Title = c.shareTitle
			c.syncShareTitle()
		} else {
			c.titleFailed = false // the previous response may have been lost
		}
		if certs := certsOf(c.state.Members); certs != c.trusted {
			if err := writeTrustedMembers(filepath.Join(c.dataDir, "host", "state.json"), c.id, c.state.Members, c.state.You); err == nil {
				c.trusted = certs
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
		return
	}
	if sh.Seq != c.viewerSeq {
		c.viewerSeq = sh.Seq // set even on failure, so a broken viewer is not relaunched every second
		c.startViewer(sh)
	}
	c.viewerTitle = "CoView · 正在看 " + memberName(c.state, sh.MemberID) + " 的共享：" + sh.Title
	c.kick()
}

func memberName(st *RoomState, id string) string {
	for _, m := range st.Members {
		if m.ID == id {
			return m.Name
		}
	}
	return "?"
}

// news lists what happened in the room between two polls that the user wants to hear of while
// CoView is in the background: someone joined, someone started sharing.
// shareSeq is the Seq of st's share, 0 for none.
func shareSeq(st *RoomState) int {
	if st == nil || st.Share == nil {
		return 0
	}
	return st.Share.Seq
}

func news(prev, cur *RoomState) []string {
	if prev == nil {
		return nil // just joined: everyone there is not news
	}
	known := map[string]bool{}
	for _, m := range prev.Members {
		known[m.ID] = true
	}
	var out []string
	for _, m := range cur.Members {
		if !known[m.ID] && m.ID != cur.You {
			out = append(out, m.Name+" 加入了房间")
		}
	}
	if sh := cur.Share; sh != nil && sh.MemberID != cur.You && (prev.Share == nil || prev.Share.Seq != sh.Seq) {
		out = append(out, memberName(cur, sh.MemberID)+" 开始共享："+sh.Title)
	}
	return out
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

// dialError is not reaching the room service: explainDial's words for err.
type dialError struct {
	msg string
	err error
}

func (e *dialError) Error() string { return e.msg }
func (e *dialError) Unwrap() error { return e.err }

// post sends a room request and decodes the JSON answer into out (if not nil).
func (c *Controller) post(base, path string, in, out any) error {
	return c.postWith(context.Background(), &c.httpClient, base, path, in, out)
}

// postWith is post through client, until ctx is done.
func (c *Controller) postWith(ctx context.Context, client *http.Client, base, path string, in, out any) error {
	body, _ := json.Marshal(in)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		host := strings.TrimPrefix(base, "http://")
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		return &dialError{explainDial(host, err), err}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return &roomError{resp.StatusCode, strings.TrimSpace(string(msg))}
	}
	switch out := out.(type) {
	case nil:
		return nil
	case *[]byte: // a picture, as /avatar answers
		b, err := io.ReadAll(io.LimitReader(resp.Body, maxAvatarBytes+1))
		if err == nil && len(b) > maxAvatarBytes {
			err = errors.New("头像太大")
		}
		*out = b
		return err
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
