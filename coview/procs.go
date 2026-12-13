package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// findExe returns the first existing candidate, relative to CoView.exe's folder:
// the packaged layout first, then the dev checkout (Coview\coview\CoView.exe next to the two builds).
func findExe(candidates ...string) string {
	self, _ := os.Executable()
	base := filepath.Dir(self)
	for _, c := range candidates {
		p := filepath.Join(base, c)
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return filepath.Join(base, candidates[0])
}

var (
	sunshineExe  = findExe(`host\sunshine.exe`, `..\Sunshine\build\sunshine.exe`)
	moonlightExe = findExe(`viewer\Moonlight.exe`, `..\moonlight-qt\build\deploy-x64-release\Moonlight.exe`)
)

// writeTrustedMembers writes Sunshine's state file: our uniqueid plus every other member's cert
// as a paired client. The patched Sunshine re-reads it when an unknown client connects.
func writeTrustedMembers(path string, id Identity, members []Member, myID string) error {
	type device struct {
		Name    string `json:"name"`
		Cert    string `json:"cert"`
		UUID    string `json:"uuid"`
		Enabled bool   `json:"enabled"`
	}
	devices := []device{}
	for _, m := range members {
		if m.ID != myID {
			devices = append(devices, device{Name: m.Name, Cert: m.Cert, UUID: m.ID, Enabled: true})
		}
	}
	b, err := json.MarshalIndent(map[string]any{"root": map[string]any{"uniqueid": id.UUID(), "named_devices": devices}}, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp" // rename so Sunshine never reads a half-written file
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// startHost runs Sunshine as a plain user process (needed for window capture) with a config that
// captures only hwnd, ignores all viewer input, never touches the display settings and offers one app, "CoView".
func startHost(dataDir string, id Identity, nick string, hwnd int64, members []Member, myID string) (*proc, error) {
	dir := filepath.Join(dataDir, "host")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	slash := func(name string) string { return filepath.ToSlash(filepath.Join(dir, name)) }
	if err := writeTrustedMembers(filepath.Join(dir, "state.json"), id, members, myID); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, "apps.json"), []byte(`{"env":{},"apps":[{"name":"CoView"}]}`), 0o600); err != nil {
		return nil, err
	}
	conf := strings.Join([]string{
		"sunshine_name = CoView " + nick,
		"file_apps = " + slash("apps.json"),
		"file_state = " + slash("state.json"),
		"credentials_file = " + slash("credentials.json"),
		"log_path = " + slash("sunshine.log"),
		"cert = " + filepath.ToSlash(id.CertPath),
		"pkey = " + filepath.ToSlash(id.KeyPath),
		"capture = wgc",
		"minimum_fps_target = 10", // repeat still frames sparingly; new frames wake the encoder immediately
		"keyboard = disabled",
		"mouse = disabled",
		"controller = disabled",
		"dd_configuration_option = disabled",
		"origin_web_ui_allowed = pc",
		"upnp = disabled",
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(dir, "sunshine.conf"), []byte(conf), 0o600); err != nil {
		return nil, err
	}
	if err := writeCaptureTarget(dataDir, hwnd); err != nil {
		return nil, err
	}
	cmd := exec.Command(sunshineExe, slash("sunshine.conf"))
	cmd.Dir = filepath.Dir(sunshineExe) // Sunshine finds its assets (shaders) relative to the working dir
	cmd.Env = append(os.Environ(), "COVIEW_CAPTURE_FILE="+captureFile(dataDir))
	return startLogged(cmd, filepath.Join(dir, "stdout.log"), "")
}

func volumeFile(dataDir string) string { return filepath.Join(dataDir, "viewer", "volume") }

// readVolume is the viewer volume last set, 100 if never.
func readVolume(dataDir string) int {
	b, err := os.ReadFile(volumeFile(dataDir))
	if v, err2 := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && err2 == nil {
		return v
	}
	return 100
}

// writeVolume tells Moonlight how loud to play; it rereads the file about once a second.
func writeVolume(dataDir string, volume int) error {
	if err := os.MkdirAll(filepath.Dir(volumeFile(dataDir)), 0o700); err != nil {
		return err
	}
	return os.WriteFile(volumeFile(dataDir), []byte(strconv.Itoa(volume)), 0o600)
}

func captureFile(dataDir string) string { return filepath.Join(dataDir, "host", "capture_hwnd") }

// writeCaptureTarget tells our Sunshine which window to capture; it rereads the file every 250 ms,
// so replace the file in one step: neither audio nor video should see a partial HWND.
func writeCaptureTarget(dataDir string, hwnd int64) error {
	path := captureFile(dataDir)
	if err := os.WriteFile(path+".tmp", []byte(strconv.FormatInt(hwnd, 10)), 0o600); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

// startViewer runs Moonlight in watch-only mode against the sharer at addr, trusting sharerCert
// instead of PIN pairing. Its settings stay in dataDir\viewer (portable mode), apart from any real Moonlight.
func startViewer(dataDir string, id Identity, addr, sharerCert string, pb Playback) (*proc, error) {
	dir := filepath.Join(dataDir, "viewer")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, "portable.dat"), nil, 0o600); err != nil {
		return nil, err
	}
	serverCert := filepath.Join(dir, "server.pem")
	if err := os.WriteFile(serverCert, []byte(sharerCert), 0o600); err != nil {
		return nil, err
	}
	if _, err := os.Stat(volumeFile(dataDir)); err != nil {
		writeVolume(dataDir, 100)
	}
	cmd := exec.Command(moonlightExe, append([]string{"stream", addr, "CoView", "--audio-on-host"}, pb.args()...)...)
	cmd.Dir = dir // Moonlight looks for portable.dat in the working dir
	cmd.Env = append(os.Environ(),
		"COVIEW_VIEW_ONLY=1",
		"COVIEW_CLIENT_CERT="+id.CertPath,
		"COVIEW_CLIENT_KEY="+id.KeyPath,
		"COVIEW_SERVER_CERT="+serverCert,
		"COVIEW_VOLUME_FILE="+volumeFile(dataDir),
	)
	cmd.Env = append(cmd.Env, pb.env()...)
	if pb.Embed {
		cmd.Env = append(cmd.Env, "COVIEW_EMBED=1") // Moonlight opens its window hidden; placeViewer shows it
	}
	return startLogged(cmd, filepath.Join(dir, "stdout.log"), "COVIEW: stream started")
}

// proc is a started child process; done closes when it exits.
type proc struct {
	cmd      *exec.Cmd
	done     chan struct{}
	marked   atomic.Bool // the child logged its marker line (Moonlight: the stream is up)
	audioOff atomic.Bool // Sunshine could not capture the window's audio
	marker   []byte
	lastErr  atomic.Value   // string: the child's last "COVIEW: error" line, why it gave up
	stats    atomic.Value   // stats: the viewer's latest "COVIEW: stats" line
	window   atomic.Uintptr // the viewer's stream window, once found
	logFile  *os.File
}

var (
	errTag   = []byte("COVIEW: error ")
	statsTag = []byte("COVIEW: stats ")
)

type stats struct {
	text string // e.g. "60 帧/秒 · 延迟 3 ms · 8.5 Mbps · 丢帧 0.0%"
	at   time.Time
}

// formatStats turns Moonlight's "fps=60 rtt=3 dropped=0.0 mbps=8.5" into a line for the page.
func formatStats(kv string) string {
	f := map[string]string{}
	for _, field := range strings.Fields(kv) {
		k, v, _ := strings.Cut(field, "=")
		f[k] = v
	}
	parts := []string{f["fps"] + " 帧/秒"}
	if f["rtt"] != "0" {
		parts = append(parts, "延迟 "+f["rtt"]+" ms")
	}
	return strings.Join(append(parts, f["mbps"]+" Mbps", "丢帧 "+f["dropped"]+"%"), " · ")
}

// liveStats is the viewer's latest stats line, or "" when it has not sent one lately
// (not watching, or the picture is not changing).
func (p *proc) liveStats() string {
	if !p.running() {
		return ""
	}
	if st, ok := p.stats.Load().(stats); ok && time.Since(st.at) < 3*time.Second {
		return st.text
	}
	return ""
}

// Write tees the child's output to its log file and watches for the marker and error lines.
// shortcut: a line split across two writes is missed; fine while the child logs whole lines.
func (p *proc) Write(b []byte) (int, error) {
	if i := bytes.LastIndex(b, []byte("COVIEW: window audio ")); i >= 0 {
		p.audioOff.Store(bytes.HasPrefix(b[i:], []byte("COVIEW: window audio unavailable")))
	}
	if p.marker != nil && !p.marked.Load() && bytes.Contains(b, p.marker) {
		p.marked.Store(true)
	}
	if i := bytes.Index(b, errTag); i >= 0 {
		msg, _, _ := bytes.Cut(b[i+len(errTag):], []byte("\n"))
		p.lastErr.Store(string(bytes.TrimSpace(msg)))
	}
	if i := bytes.LastIndex(b, statsTag); i >= 0 {
		kv, _, _ := bytes.Cut(b[i+len(statsTag):], []byte("\n"))
		p.stats.Store(stats{formatStats(string(kv)), time.Now()})
	}
	return p.logFile.Write(b)
}

// failed reports whether the child exited with an error (crash, network drop);
// exit code 0 means its window was closed, by the user or by Task Manager's "End task". Our own kill() counts too, so drop a proc you kill.
func (p *proc) failed() bool {
	return p != nil && !p.running() && p.cmd.ProcessState.ExitCode() != 0
}

// why says in a line why a failed child gave up.
func (p *proc) why() string {
	if msg, _ := p.lastErr.Load().(string); msg != "" {
		return msg
	}
	return fmt.Sprintf("观看窗口意外退出（代码 %d）", p.cmd.ProcessState.ExitCode())
}

func (p *proc) running() bool {
	if p == nil {
		return false
	}
	select {
	case <-p.done:
		return false
	default:
		return true
	}
}

func (p *proc) kill() {
	if p.running() {
		p.cmd.Process.Kill()
		<-p.done
	}
}

func startLogged(cmd *exec.Cmd, logPath, marker string) (*proc, error) {
	// Append, so the log of a failed attempt survives the retry; start over once it gets big
	flags := os.O_CREATE | os.O_WRONLY | os.O_APPEND
	if fi, err := os.Stat(logPath); err == nil && fi.Size() > 4<<20 {
		flags |= os.O_TRUNC
	}
	f, err := os.OpenFile(logPath, flags, 0o644)
	if err != nil {
		return nil, err
	}
	fmt.Fprintf(f, "\n===== %s %s =====\n", time.Now().Format("2006-01-02 15:04:05"), strings.Join(cmd.Args, " "))
	p := &proc{cmd: cmd, done: make(chan struct{}), logFile: f}
	if marker != "" {
		p.marker = []byte(marker)
	}
	cmd.Stdout, cmd.Stderr = p, p
	hideConsole(cmd)
	if err := cmd.Start(); err != nil {
		f.Close()
		return nil, fmt.Errorf("启动 %s 失败: %w", filepath.Base(cmd.Path), err)
	}
	killWithUs(cmd.Process.Pid)
	go func() { cmd.Wait(); f.Close(); close(p.done) }()
	return p, nil
}
