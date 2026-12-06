package main

import (
	"os/exec"
	"path/filepath"
	"testing"
)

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
