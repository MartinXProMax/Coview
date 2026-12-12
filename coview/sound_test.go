package main

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"coview/voice"
)

func TestJoinWhileStartingListener(t *testing.T) {
	if !voice.Available() {
		t.Skip("no audio in this build")
	}
	voice.UseNullAudio()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/full/voice" {
			http.Error(w, "语音人数已满", http.StatusConflict)
			return
		}
		w.Write([]byte("{}"))
	}))
	defer srv.Close()
	for _, scenario := range []string{"join", "leave", "full"} {
		e, err := voice.Start(func(string) (string, int, error) { return "", 0, voice.ErrFull }, voice.Options{Music: true})
		if err != nil {
			t.Fatal(err)
		}
		defer e.Close()
		c := &Controller{roomURL: srv.URL, token: "a", starting: true, state: &RoomState{Features: []string{featureVoice, featureMusic}}}
		if scenario == "full" {
			c.roomURL += "/full"
		}
		joined := make(chan error, 1)
		go func() { joined <- c.JoinVoice() }()
		for end := time.Now().Add(time.Second); !c.State().Voice.On; time.Sleep(time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("join did not start")
			}
		}
		if scenario == "leave" {
			c.LeaveVoice()
		}
		c.mu.Lock()
		c.voice, c.voiceMusic, c.starting = e, true, false
		c.mu.Unlock()
		if err := <-joined; (err != nil) != (scenario == "full") || e.Talking() != (scenario == "join") || c.State().Voice.On != e.Talking() {
			t.Fatalf("scenario=%s, engine talk=%v, err=%v", scenario, e.Talking(), err)
		}
	}
}

func TestSoundLevels(t *testing.T) {
	for _, c := range []struct{ saved, pct int }{{0, 100}, {-1, 0}, {50, 50}, {250, 200}} {
		if got := level(c.saved); got != c.pct {
			t.Errorf("level(%d) = %d, want %d", c.saved, got, c.pct)
		}
	}
	for _, pct := range []int{0, 1, 100, 200} {
		if got := level(saveLevel(pct)); got != pct {
			t.Errorf("%d%% saved and read back is %d%%", pct, got)
		}
	}
	l := SoundPrefs{Voice: 50, Music: -1, NoDuck: true}.levels()
	if l.Voice != 0.5 || l.Music != 0 || l.Effects != 1 || l.Duck != 1 {
		t.Errorf("levels %+v", l)
	}
	if l := (SoundPrefs{}).levels(); l != voice.DefaultLevels {
		t.Errorf("default levels %+v, want %+v", l, voice.DefaultLevels)
	}
}

// TestControllerMusic plays a member's music to another over the room's SFU, on audio devices
// that are not there: the other starts listening by itself, joins the voice and leaves it on the
// same connection; then it takes the music over, and the owner stops it.
func TestControllerMusic(t *testing.T) {
	if !voice.Available() {
		t.Skip("no audio in this build")
	}
	voice.UseNullAudio()
	room := NewRoom("test", true)
	srv := httptest.NewServer(room.Handler())
	t.Cleanup(srv.Close) // after the members left, which ends their long polls
	owner := room.AddOwner(Profile{Name: "A"}, "cert-a")
	sfu, err := voice.NewSFU(47918, room.VoiceGone)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sfu.Close)
	room.SetVoice(sfu)

	lib := t.TempDir()
	writeTone(t, filepath.Join(lib, "一.wav"), 44100, 2, 440, 20)
	writeTone(t, filepath.Join(lib, "二.wav"), 44100, 2, 660, 20)
	member := func(name string) *Controller {
		var j struct{ Token string }
		if err := (&Controller{}).post(srv.URL, "/join", roomRequest{Passcode: room.Passcode(), Name: name, Cert: "cert-" + name}, &j); err != nil {
			t.Fatal(err)
		}
		c := &Controller{roomURL: srv.URL, token: j.Token, place: make(chan struct{}, 1), dataDir: t.TempDir()}
		t.Cleanup(c.LeaveRoom)
		c.tick()
		if err := c.SetMusicLibrary(lib); err != nil {
			t.Fatal(err)
		}
		return c
	}
	dj, ear := member("B"), member("C")
	if v := dj.State(); !v.Sound.Music.Can || v.Sound.Music.Songs != 2 {
		t.Fatalf("music view %+v", v.Sound.Music)
	}
	// wait polls c until ok, for up to 10 s
	wait := func(c *Controller, what string, ok func(v View) bool) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
			c.tick()
			if ok(c.State()) {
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

	if err := dj.PlaySong(1); err != nil {
		t.Fatal(err)
	}
	if v := dj.State().Sound.Music; !v.Mine || v.Title != "二" {
		t.Fatalf("the DJ's view %+v", v)
	}
	wait(ear, "the other hears the music", func(v View) bool {
		return v.Sound.Music.Title == "二" && v.Sound.Music.DJ == "B" && !v.Sound.Music.Mine && !v.Voice.On && hears(ear)
	})
	me := func(c *Controller) Member {
		var st RoomState
		c.post(srv.URL, "/state", roomRequest{Token: c.token}, &st)
		i := slices.IndexFunc(st.Members, func(m Member) bool { return m.ID == st.You })
		return st.Members[i]
	}
	if m := me(ear); m.Voice {
		t.Fatalf("a listener shows in the voice: %+v", m)
	}

	if err := ear.JoinVoice(); err != nil {
		t.Fatal(err)
	}
	if m := me(ear); !m.Voice {
		t.Fatalf("after joining the voice: %+v", m)
	}
	ear.LeaveVoice()
	if m := me(ear); m.Voice {
		t.Fatalf("after leaving the voice: %+v", m)
	}
	if !hears(ear) {
		t.Fatal("the music stopped when the listener left the voice")
	}

	dj.SkipSong(-1)
	wait(ear, "the next song's title", func(v View) bool { return v.Sound.Music.Title == "一" })

	if err := ear.PlaySong(0); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2*pollInterval + 100*time.Millisecond)
	wait(dj, "the DJ taken over stops", func(v View) bool {
		return v.Sound.Music.DJ == "C" && !v.Sound.Music.Mine && dj.music == nil
	})
	if err := (&Controller{}).post(srv.URL, "/music", roomRequest{Token: owner, Action: "stop"}, nil); err != nil {
		t.Fatal(err)
	}
	wait(ear, "the music the owner stopped stops", func(v View) bool { return v.Sound.Music.Title == "" && ear.music == nil })
}
