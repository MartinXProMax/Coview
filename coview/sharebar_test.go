package main

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestSharingIndicatorSettles(t *testing.T) {
	tt := ui.NewTester(func() { liveDot(7) }, 64, 64)
	tt.Advance(2 * time.Second)
	frames := 0
	for range 120 {
		if tt.FrameRequested() {
			frames++
		}
		tt.Frame()
	}
	if frames != 0 {
		t.Fatalf("steady sharing indicator requested %d of 120 frames", frames)
	}
}

func TestPlacementInterval(t *testing.T) {
	for _, tc := range []struct {
		name    string
		overlay *overlayWindow
		bar     *sharebar
		want    time.Duration
	}{
		{"startup", nil, nil, 0},
		{"idle", &overlayWindow{}, &sharebar{}, 0},
		{"hidden toolbar", nil, &sharebar{active: true}, 100 * time.Millisecond},
		{"visible toolbar", nil, &sharebar{active: true, shown: true}, 16 * time.Millisecond},
		{"overlay and hidden toolbar", &overlayWindow{follow: true}, &sharebar{active: true}, 16 * time.Millisecond},
		{"viewer overlay", &overlayWindow{follow: true}, nil, 16 * time.Millisecond},
	} {
		if got := placementInterval(tc.overlay, tc.bar); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestBarSpot: the sharer's toolbar goes centered right above the shared window when the display
// has room for it there, else just inside the window's top edge, and stays on the display.
func TestBarSpot(t *testing.T) {
	const w, top, pad, gap = 700, 56, 12, 6 // a bar 44 high, in a window 700 wide
	work := rect{0, 0, 1920, 1040}
	for _, c := range []struct {
		name        string
		frame, work rect
		x, y        int32
		inside      bool
	}{
		{"room above", rect{400, 300, 1400, 900}, work, 550, 238, false},
		{"maximized", rect{0, 0, 1920, 1040}, work, 610, -6, true},
		{"just room above", rect{400, 50, 1400, 900}, work, 550, -12, false}, // the bar's top on the display's
		{"not quite", rect{400, 49, 1400, 900}, work, 550, 43, true},
		{"off the left", rect{-600, 300, 400, 900}, work, -12, 238, false},
		{"off the right", rect{1700, 300, 2700, 900}, work, 1232, 238, false},
		{"taskbar on top", rect{0, 48, 1920, 1080}, rect{0, 48, 1920, 1080}, 610, 42, true},
		{"off the top", rect{400, -200, 1400, 600}, work, 550, -6, true},
	} {
		x, y, inside := barSpot(c.frame, c.work, w, top, pad, gap)
		if x != c.x || y != c.y || inside != c.inside {
			t.Errorf("%s: at %d, %d, inside %v; want %d, %d, %v", c.name, x, y, inside, c.x, c.y, c.inside)
		}
		if !inside && y+top != c.frame.T-gap {
			t.Errorf("%s: the bar's bottom at %d, want %d above the window", c.name, y+top, gap)
		}
	}
}

// TestSharebar: while the user shares, the toolbar shows who watches and has the pen, the bullet
// comments, the room and the settings; stopping the share and removing a member take a second
// click; and it says when another program holds a hotkey. COVIEW_SHOTS=<folder> saves pictures.
func TestSharebar(t *testing.T) {
	dir := t.TempDir()
	id, err := loadIdentity(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctrl := NewController(dir, id)
	u := &coviewUI{ctrl: ctrl}
	u.hot.set = func(hotkey, bool) {} // the test holds none for real
	main := ui.NewTester(u.view, 1280, 800)
	kicks := 0
	b := &sharebar{kick: func() { kicks++ }, now: time.Now}
	tt := ui.NewTester(func() { u.sharebarView(b) }, 760, 640)
	settle := func() {
		main.Advance(100 * time.Millisecond)
		tt.Advance(100 * time.Millisecond)
	}
	ctrl.mu.Lock()
	ctrl.token, ctrl.roomURL, ctrl.lastOK = "t", "http://127.0.0.1:1", time.Now()
	ctrl.room = NewRoom("周五电影夜", true) // we own it
	ctrl.state = &RoomState{Name: "周五电影夜", You: "a", Share: &Share{Seq: 1, MemberID: "a", Title: "Elden Ring", Ready: true},
		Members:  []Member{{ID: "a", Name: "Heaney", Owner: true}, {ID: "b", Name: "小明", Stats: "60 fps · 12 ms"}, {ID: "c", Name: "阿花"}},
		Features: []string{featureChat, featureDanmaku, featureInk, featureInkDelta}}
	code := ctrl.room.Passcode()
	ctrl.mu.Unlock()
	u.refresh()
	settle()
	settle()
	shot := func(name string) {
		if shots := os.Getenv("COVIEW_SHOTS"); shots != "" {
			f, err := os.Create(filepath.Join(shots, name))
			if err != nil {
				t.Fatal(err)
			}
			png.Encode(f, tt.Image())
			f.Close()
		}
	}
	expect := func(when string, texts ...string) {
		t.Helper()
		for _, s := range texts {
			if !tt.HasText(s) {
				t.Errorf("%s: no %q in %q", when, s, tt.Texts())
			}
		}
	}
	expect("sharing", "共享中 · 1 人在看", "画笔", "弹幕", "房间", "设置", "CoView", "停止共享")
	if !b.on.Load() || b.keep.Load() || b.top.Load() <= barPad {
		t.Errorf("sharing: on %v, kept %v, bar's bottom %d", b.on.Load(), b.keep.Load(), b.top.Load())
	}
	shot("sharebar.png")

	// In a window narrower than the bar, it still measures its whole width, so the placer can grow
	// the window to fit; it once took the window's width and so kept it too narrow.
	nb := &sharebar{kick: func() {}, now: time.Now}
	narrow := ui.NewTester(func() { u.sharebarView(nb) }, 400, 72)
	narrow.Advance(100 * time.Millisecond)
	narrow.Advance(100 * time.Millisecond)
	if w := nb.w.Load(); w <= 400 || w != b.w.Load() {
		t.Errorf("narrow window: the bar measures %d wide, in a wide window %d", w, b.w.Load())
	}
	narrow.Click("设置")
	narrow.Advance(100 * time.Millisecond)
	narrow.Advance(100 * time.Millisecond)
	if w, h := nb.w.Load(), nb.h.Load(); w < b.w.Load() || h < 300 {
		t.Errorf("narrow window, settings open: measures %d×%d, so the window would not grow to show it all", w, h)
	}

	tt.Click("房间")
	settle()
	expect("room", "周五电影夜", "3 人", "Heaney", "小明", "阿花", "在看", code, "复制邀请", "允许所有成员共享")
	if !b.keep.Load() {
		t.Error("room open, yet the bar would hide")
	}
	shot("sharebar-room.png")
	tt.Click("把 小明 移出房间")
	settle()
	expect("removing", "确认移出")
	tt.Advance(barConfirm + 100*time.Millisecond)
	if tt.HasText("确认移出") {
		t.Error("移出 still waits for its second click after 3 s")
	}

	tt.Click("设置")
	settle()
	expect("settings", "在我的窗口上显示弹幕", "在我的窗口上显示笔迹", "笔迹停留", "Ctrl+Alt+P", "Ctrl+Alt+D", "显示共享工具栏")
	u.hot.taken(hkPen.id, false) // another program holds Ctrl+Alt+P
	settle()
	expect("hotkey lost", "Ctrl+Alt+P 被别的程序占用了")
	if r, _ := tt.Find("显示共享工具栏"); r.Y+r.H > float32(b.h.Load()) {
		t.Errorf("settings: the last option ends at %v, below the window's %d; a scroll hides it", r.Y+r.H, b.h.Load())
	}
	if !main.HasText(u.hotkeysLost()) || u.hotkeysLost() == "" {
		t.Errorf("hotkey lost: the room page says nothing of it: %q", main.Texts())
	}
	shot("sharebar-settings.png")
	tt.Click("设置")
	settle()
	if b.keep.Load() || tt.HasText("在我的窗口上显示弹幕") {
		t.Error("settings shut, yet still open")
	}

	tt.Click("画笔")
	settle()
	if _, ok := tt.Find("画笔工具"); !u.ov.penOn.Peek() || !ok || !b.keep.Load() {
		t.Errorf("pen: on %v, its tools shown %v, bar kept %v", u.ov.penOn.Peek(), ok, b.keep.Load())
	}
	shot("sharebar-pen.png")
	tt.Click("退出画笔")
	settle()
	if u.ov.penOn.Peek() {
		t.Error("退出画笔 left the pen on")
	}

	tt.Click("停止共享")
	settle()
	expect("stopping", "确认停止？")
	if !b.keep.Load() {
		t.Error("停止共享 waits for its second click, yet the bar would hide")
	}
	tt.Advance(barConfirm + 100*time.Millisecond)
	settle()
	if tt.HasText("确认停止？") || b.keep.Load() {
		t.Error("停止共享 still waits for its second click after 3 s")
	}

	u.ov.barOn.Set(false) // 显示共享工具栏 off
	settle()
	if b.on.Load() || u.savedOv.B != (SharebarPrefs{Hide: true}) {
		t.Errorf("toolbar off: on %v, saved %+v", b.on.Load(), u.savedOv.B)
	}
	if kicks == 0 {
		t.Error("the placer was never asked to look again")
	}
}
