package main

import (
	"errors"
	"math"
	"net/http/httptest"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"coview/voice"
)

func TestSongFromTitles(t *testing.T) {
	for _, c := range []struct {
		titles    []string
		name, exe string
		want      string
	}{
		{[]string{"稻香 - 周杰伦"}, "网易云音乐", "cloudmusic.exe", "稻香 - 周杰伦"},
		{[]string{"网易云音乐", "桌面歌词"}, "网易云音乐", "cloudmusic.exe", "桌面歌词"},
		{[]string{"Spotify Premium"}, "Spotify", "Spotify.exe", ""},
		{[]string{"Daft Punk - One More Time"}, "Spotify", "Spotify.exe", "Daft Punk - One More Time"},
		{[]string{"晴天 - 周杰伦 - QQ音乐"}, "QQ音乐", "QQMusic.exe", "晴天 - 周杰伦"},
		{[]string{"foobar2000 v2.1", "  "}, "foobar2000", "foobar2000.exe", ""},
		{nil, "Chrome", "chrome.exe", ""},
	} {
		if got := songFromTitles(c.titles, c.name, c.exe); got != c.want {
			t.Errorf("songFromTitles(%q, %q) = %q, want %q", c.titles, c.name, got, c.want)
		}
	}
}

func TestSortAudioApps(t *testing.T) {
	apps := []AudioApp{{PID: 1, Name: "微信"}, {PID: 2, Name: "spotify", Playing: true}, {PID: 3, Name: "Chrome"}, {PID: 4, Name: "网易云音乐", Playing: true}}
	sortAudioApps(apps)
	var got []int
	for _, a := range apps {
		got = append(got, a.PID)
	}
	if want := []int{2, 4, 3, 1}; !slices.Equal(got, want) {
		t.Errorf("order %v, want %v", got, want)
	}
}

// TestAppCapture: what a program records plays once 40 ms are there, and no more than 300 ms
// wait to be played.
func TestAppCapture(t *testing.T) {
	a := &appCapture{closed: make(chan struct{})}
	out := make([]float32, 2*480) // 10 ms
	frames := func(n int) []float32 {
		s := make([]float32, 2*n)
		for i := range s {
			s[i] = 0.5
		}
		return s
	}
	a.push(frames(960)) // 20 ms
	if n := a.Read(out); n != 0 {
		t.Fatalf("played %d frames before 40 ms were there", n)
	}
	a.push(frames(960))
	if n := a.Read(out); n != 480 || out[0] != 0.5 {
		t.Fatalf("played %d frames (%v), want 480", n, out[0])
	}
	for range 3 {
		a.Read(out)
	}
	if n := a.Read(out); n != 0 { // ran dry: waits for 40 ms again
		t.Fatalf("played %d frames once dry", n)
	}
	a.push(frames(960))
	if n := a.Read(out); n != 0 {
		t.Fatalf("played %d frames with 20 ms after running dry", n)
	}
	a.push(frames(48000)) // a second at once: the engine fell behind
	a.mu.Lock()
	kept := len(a.buf)
	a.mu.Unlock()
	if kept > appKeep || kept < appPrime {
		t.Errorf("kept %d samples, want %d-%d", kept, appPrime, appKeep)
	}
}

// fakeApps stands in for Windows: one program, 网易云音乐, playing a tone, whose window title
// says what plays.
type fakeApps struct {
	mu      sync.Mutex
	title   string
	running bool
	stopped atomic.Int32
	quit    chan struct{}
}

func (f *fakeApps) install(t *testing.T) {
	f.running, f.title = true, "稻香 - 周杰伦"
	old := []any{appAudioSupported, listAudioApps, recordApp, appRunning, appTitle}
	t.Cleanup(func() {
		appAudioSupported, listAudioApps, recordApp, appRunning, appTitle = old[0].(func() bool), old[1].(func() []AudioApp),
			old[2].(func(int, func([]float32)) (func(), <-chan struct{}, error)), old[3].(func(int) bool), old[4].(func(int, string) string)
	})
	appAudioSupported = func() bool { return true }
	listAudioApps = func() []AudioApp {
		f.mu.Lock()
		defer f.mu.Unlock()
		return []AudioApp{{PID: 42, Name: "网易云音乐", Title: f.title, Playing: true}, {PID: 7, Name: "微信"}}
	}
	recordApp = func(pid int, push func([]float32)) (func(), <-chan struct{}, error) {
		if pid != 42 {
			return nil, nil, errors.New("录不到这个程序的声音")
		}
		quit, done := make(chan struct{}), make(chan struct{})
		go func() {
			defer close(done)
			tick := time.NewTicker(10 * time.Millisecond)
			defer tick.Stop()
			buf := make([]float32, 2*480)
			phase := 0.0
			for {
				select {
				case <-quit:
					return
				case <-tick.C:
				}
				for i := range 480 {
					v := float32(0.3 * math.Sin(phase))
					buf[2*i], buf[2*i+1] = v, v
					phase += 2 * math.Pi * 440 / voice.Rate
				}
				push(buf)
			}
		}()
		var once sync.Once
		return func() { once.Do(func() { close(quit); f.stopped.Add(1) }); <-done }, done, nil
	}
	appRunning = func(int) bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.running
	}
	appTitle = func(pid int, name string) string {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.title
	}
}

func (f *fakeApps) set(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn()
}

// TestControllerApp plays a program's sound to the room: the other member hears it, titled by
// the program's window; a new song in the program tells the room; a song from the library takes
// over from the program, and the program back; the program closing stops it, and says so.
func TestControllerApp(t *testing.T) {
	if !voice.Available() {
		t.Skip("no audio in this build")
	}
	voice.UseNullAudio()
	var f fakeApps
	f.install(t)
	room := NewRoom("test", true)
	srv := httptest.NewServer(room.Handler())
	t.Cleanup(srv.Close)
	room.AddOwner(Profile{Name: "A"}, "cert-a")
	sfu, err := voice.NewSFU(47920, room.VoiceGone)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sfu.Close)
	room.SetVoice(sfu)
	lib := t.TempDir()
	writeTone(t, lib+"/一.wav", 48000, 2, 440, 20)
	member := func(name string) *Controller {
		var j struct{ Token string }
		if err := (&Controller{}).post(srv.URL, "/join", roomRequest{Passcode: room.Passcode(), Name: name, Cert: "cert-" + name}, &j); err != nil {
			t.Fatal(err)
		}
		c := &Controller{roomURL: srv.URL, token: j.Token, place: make(chan struct{}, 1), dataDir: t.TempDir()}
		t.Cleanup(c.LeaveRoom)
		c.tick()
		return c
	}
	dj, ear := member("B"), member("C")
	wait := func(c *Controller, what string, ok func(v MusicView) bool) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
			c.tick()
			if ok(c.State().Sound.Music) {
				return
			}
			if time.Now().After(end) {
				t.Fatalf("%s: never; view %+v", what, c.State().Sound.Music)
			}
		}
	}
	hears := func(c *Controller) bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.voice != nil && c.voice.Status().Music
	}

	if v := dj.State().Sound.Music; !v.CanApp {
		t.Fatalf("music view %+v: can't play a program", v)
	}
	if apps := dj.AudioApps(); len(apps) != 2 || apps[0].Name != "网易云音乐" {
		t.Fatalf("programs %+v", apps)
	}
	if err := dj.PlayApp(7, "微信"); err == nil {
		t.Fatal("played a program that can't be recorded")
	}
	if err := dj.PlayApp(42, "网易云音乐"); err != nil {
		t.Fatal(err)
	}
	if v := dj.State().Sound.Music; !v.Mine || v.App != "网易云音乐" || v.Title != "稻香 - 周杰伦" {
		t.Fatalf("the DJ's view %+v", v)
	}
	wait(ear, "the other hears the program", func(v MusicView) bool {
		return v.Title == "稻香 - 周杰伦" && v.DJ == "B" && !v.Mine && hears(ear)
	})

	f.set(func() { f.title = "" }) // nothing more than its name: the program's name it is
	wait(ear, "the program's name", func(v MusicView) bool { return v.Title == "网易云音乐" })
	f.set(func() { f.title = "晴天 - 周杰伦" })
	wait(ear, "the next song's title", func(v MusicView) bool { return v.Title == "晴天 - 周杰伦" })

	if err := dj.SetMusicLibrary(lib); err != nil {
		t.Fatal(err)
	}
	if err := dj.PlaySong(0); err != nil {
		t.Fatal(err)
	}
	if v := dj.State().Sound.Music; v.App != "" || v.Title != "一" {
		t.Fatalf("after a song took over: %+v", v)
	}
	stopped := func(n int32) {
		t.Helper()
		for end := time.Now().Add(2 * time.Second); f.stopped.Load() != n; time.Sleep(10 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("recordings stopped: %d, want %d", f.stopped.Load(), n)
			}
		}
	}
	stopped(1)
	wait(ear, "the song", func(v MusicView) bool { return v.Title == "一" })
	if err := dj.PlayApp(42, "网易云音乐"); err != nil {
		t.Fatal(err)
	}
	if v := dj.State().Sound.Music; v.App != "网易云音乐" || v.Paused || dj.music != nil {
		t.Fatalf("the program back: %+v", v)
	}

	f.set(func() { f.running = false })
	wait(dj, "the program closed stops", func(v MusicView) bool {
		return !v.Mine && v.App == "" && v.Note == "「网易云音乐」关掉了，音乐停了"
	})
	wait(ear, "the music the program played stops", func(v MusicView) bool { return v.Title == "" })
	stopped(2)
}
