package main

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStopCaptureBeforeNotifyingOwner(t *testing.T) {
	if os.Getenv("COVIEW_SLEEP_CHILD") == "1" {
		time.Sleep(10 * time.Second)
		return
	}
	for _, path := range []string{"/share", "/leave", "missing-seq"} {
		t.Run(path, func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=^TestStopCaptureBeforeNotifyingOwner$")
			cmd.Env = append(os.Environ(), "COVIEW_SLEEP_CHILD=1")
			host, err := startLogged(cmd, filepath.Join(t.TempDir(), "host.log"), "")
			if err != nil {
				t.Fatal(err)
			}
			defer host.kill()
			c := &Controller{token: "a", host: host, state: &RoomState{You: "a", Share: &Share{Seq: 7, MemberID: "a"}}}
			if path == "missing-seq" {
				c.state = nil
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if host.running() || r.URL.Path != path {
					t.Errorf("host running=%v at %s", host.running(), r.URL.Path)
				}
				var in roomRequest
				if path == "/share" && (json.NewDecoder(r.Body).Decode(&in) != nil || in.Action != "stop" || in.ShareSeq != 7) {
					t.Errorf("stop did not target the active share: %+v", in)
				}
				if !c.mu.TryLock() {
					t.Error("controller locked while waiting for the owner")
				} else {
					c.mu.Unlock()
				}
				io.WriteString(w, "{}")
			}))
			defer srv.Close()
			c.roomURL = srv.URL
			if path == "/leave" {
				c.LeaveRoom()
			} else if err := c.StopShare(); err != nil {
				t.Fatal(err)
			}
			if host.running() {
				t.Fatal("capture still running")
			}
		})
	}
}

func TestShareAudioWarning(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "sunshine")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	c := &Controller{host: &proc{logFile: f, done: make(chan struct{})}}
	fmtOff := "COVIEW: window audio unavailable\n"
	io.WriteString(c.host, fmtOff)
	if !strings.Contains(c.State().ShareNote, "只共享画面") {
		t.Fatal("missing video-only warning")
	}
	io.WriteString(c.host, fmtOff+"COVIEW: window audio active\n")
	if c.State().ShareNote != "" {
		t.Fatal("warning persisted after audio recovered")
	}
}

// A child that logs "COVIEW: error ..." and exits non-zero counts as failed, with that line as the
// reason; exit code 0 (the user closed the window) does not.
func TestProcFailed(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("needs sh")
	}
	run := func(script string) *proc {
		p, err := startLogged(exec.Command("sh", "-c", script), filepath.Join(t.TempDir(), "log"), "COVIEW: stream started")
		if err != nil {
			t.Fatal(err)
		}
		<-p.done
		return p
	}
	p := run(`echo "00:01 - Qt Info: COVIEW: stream started"; echo "00:02 - SDL Info (0): COVIEW: stats fps=60 rtt=3 dropped=0.5 mbps=8.2"; echo "00:03 - Qt Critical: COVIEW: error Connection terminated Error code: -1"; exit 1`)
	if st, _ := p.stats.Load().(stats); st.text != "60 帧/秒 · 延迟 3 ms · 8.2 Mbps · 丢帧 0.5%" {
		t.Fatalf("stats %q", st.text)
	}
	if !p.marked.Load() || !p.failed() || p.why() != "Connection terminated Error code: -1" {
		t.Fatalf("marked=%v failed=%v why=%q", p.marked.Load(), p.failed(), p.why())
	}
	if p := run(`exit 3`); !p.failed() || p.why() != "观看窗口意外退出（代码 3）" {
		t.Fatalf("crash: failed=%v why=%q", p.failed(), p.why())
	}
	if p := run(`echo "COVIEW: stream started"; exit 0`); p.failed() {
		t.Fatal("a window the user closed counts as failed")
	}
}

func TestPortTaken(t *testing.T) {
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	freeAddr := free.Addr().String()
	free.Close()
	if err := portTaken(freeAddr); err != nil {
		t.Fatalf("free port: %v", err)
	}

	for _, tc := range []struct{ body, want string }{
		{`<?xml version="1.0" encoding="utf-8"?><root status_code="200"><hostname>狼与葡萄酒</hostname></root>`, "「狼与葡萄酒」"},
		{`<?xml version="1.0" encoding="utf-8"?><root status_code="200"><hostname>CoView 狼与葡萄酒</hostname></root>`, "另一个 CoView"},
		{`not found`, "被别的程序占用"},
	} {
		// Like Sunshine, hold the port on every address: Windows lets another program take all
		// addresses of a port that something holds on 127.0.0.1 only.
		l, err := net.Listen("tcp", ":0")
		if err != nil {
			t.Fatal(err)
		}
		srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, tc.body) }))
		srv.Listener.Close()
		srv.Listener = l
		srv.Start()
		_, port, _ := net.SplitHostPort(l.Addr().String())
		err = portTaken(net.JoinHostPort("127.0.0.1", port))
		srv.Close()
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q: got %v, want %q", tc.body, err, tc.want)
		}
	}
}
