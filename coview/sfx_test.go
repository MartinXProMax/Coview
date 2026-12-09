package main

import (
	"bytes"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/audio"

	"coview/voice"
)

// TestBuiltinSfx: the board's own sounds come out the same each time, play, and are short.
func TestBuiltinSfx(t *testing.T) {
	pads, files := builtins()
	if len(pads) != len(builtinSounds) || len(files) != len(pads) {
		t.Fatalf("%d pads, %d files", len(pads), len(files))
	}
	for i, p := range pads {
		again := builtinSounds[i].make()
		normalize(again, 0.7)
		if err := checkSfx(files[p.Hash]); err != nil {
			t.Errorf("%s: %v", p.Name, err)
			continue
		}
		s, err := decodeSfx(files[p.Hash])
		if err != nil {
			t.Errorf("%s: %v", p.Name, err)
			continue
		}
		sec := float64(len(s)/2) / voice.Rate
		pk := peak(s)
		if sec < 0.3 || sec > 3 || pk < 0.6 || pk > 0.75 || math.IsNaN(float64(pk)) {
			t.Errorf("%s: %.2f s long, peak %.2f", p.Name, sec, pk)
		}
		var w bytes.Buffer
		audio.NewSound(builtinRate, 1, again).WriteWAV(&w)
		if sfxHash(w.Bytes()) != p.Hash {
			t.Errorf("%s: made again, it comes out different", p.Name)
		}
	}
}

// TestRoomSfx puts a sound in the room, plays it, and hears the play on a long poll; the room
// wants a sound before it is played, refuses what is not one, and slows down a member who plays
// too fast.
func TestRoomSfx(t *testing.T) {
	room := NewRoom("test", true)
	srv := httptest.NewServer(room.Handler())
	t.Cleanup(srv.Close)
	c := &Controller{}
	owner := room.AddOwner(Profile{Name: "A"}, "cert-a")
	var j struct{ Token, ID string }
	if err := c.post(srv.URL, "/join", roomRequest{Passcode: room.Passcode(), Name: "B", Cert: "cert-b"}, &j); err != nil {
		t.Fatal(err)
	}
	call := func(in sfxRequest) (sfxAnswer, int) {
		var a sfxAnswer
		err := c.postWith(t.Context(), &http.Client{Timeout: 20 * time.Second}, srv.URL, "/sfx", in, &a)
		if re, ok := err.(*roomError); ok {
			return a, re.code
		} else if err != nil {
			t.Fatal(err)
		}
		return a, 0
	}
	_, files := builtins()
	pads, _ := builtins()
	ding := files[pads[0].Hash]

	if _, code := call(sfxRequest{Token: j.Token, Action: "play", Hash: pads[0].Hash, Name: "叮"}); code != http.StatusPreconditionFailed {
		t.Fatalf("playing a sound the room lacks: %d", code)
	}
	if _, code := call(sfxRequest{Token: j.Token, Action: "put", Hash: pads[1].Hash, Data: ding}); code != http.StatusBadRequest {
		t.Fatalf("putting a sound under another's hash: %d", code)
	}
	if _, code := call(sfxRequest{Token: j.Token, Action: "put", Hash: sfxHash([]byte("not a sound")), Data: []byte("not a sound")}); code != http.StatusBadRequest {
		t.Fatalf("putting what is not a sound: %d", code)
	}
	if _, code := call(sfxRequest{Token: j.Token, Action: "put", Hash: pads[0].Hash, Data: ding}); code != 0 {
		t.Fatalf("put: %d", code)
	}
	start, _ := call(sfxRequest{Token: owner, Action: "wait", After: -1})
	heard := make(chan sfxAnswer, 1)
	go func() {
		a, _ := call(sfxRequest{Token: owner, Action: "wait", After: start.Seq})
		heard <- a
	}()
	time.Sleep(100 * time.Millisecond) // waiting
	if _, code := call(sfxRequest{Token: j.Token, Action: "play", Hash: pads[0].Hash, Name: "叮叮叮叮叮叮叮叮叮叮叮叮叮叮"}); code != 0 {
		t.Fatalf("play: %d", code)
	}
	select {
	case a := <-heard:
		if len(a.Plays) != 1 || a.Plays[0].From != j.ID || a.Plays[0].Hash != pads[0].Hash || len([]rune(a.Plays[0].Name)) != maxPadName {
			t.Fatalf("heard %+v", a)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the long poll did not hear the play")
	}
	got, code := call(sfxRequest{Token: owner, Action: "get", Hash: pads[0].Hash})
	if code != 0 || string(got.Data) != string(ding) {
		t.Fatalf("get: %d, %d bytes", code, len(got.Data))
	}
	codes := []int{}
	for range sfxBurst {
		_, code := call(sfxRequest{Token: j.Token, Action: "play", Hash: pads[0].Hash})
		codes = append(codes, code)
	}
	if codes[sfxBurst-2] != 0 || codes[sfxBurst-1] != http.StatusTooManyRequests {
		t.Fatalf("playing fast: %v", codes)
	}
}

// TestControllerSfx plays the board's own sound and one a member added, to another member, over a
// room, on audio devices that are not there; a member muted is not heard.
func TestControllerSfx(t *testing.T) {
	if !voice.Available() {
		t.Skip("no audio in this build")
	}
	voice.UseNullAudio()
	room := NewRoom("test", true)
	srv := httptest.NewServer(room.Handler())
	t.Cleanup(srv.Close)
	room.AddOwner(Profile{Name: "A"}, "cert-a")
	sfu, err := voice.NewSFU(47919, room.VoiceGone)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sfu.Close)
	room.SetVoice(sfu)
	member := func(name string) (*Controller, string) {
		var j struct{ Token, ID string }
		if err := (&Controller{}).post(srv.URL, "/join", roomRequest{Passcode: room.Passcode(), Name: name, Cert: "cert-" + name}, &j); err != nil {
			t.Fatal(err)
		}
		c := &Controller{roomURL: srv.URL, token: j.Token, place: make(chan struct{}, 1), dataDir: t.TempDir(),
			inkClient: http.Client{Timeout: inkWait + 5*time.Second}, inkKick: make(chan struct{}, 1)}
		t.Cleanup(c.LeaveRoom)
		c.tick()
		return c, j.ID
	}
	b, bID := member("B")
	ear, _ := member("C")
	if v := b.State().Sound.Sfx; !v.Can || len(v.Pads) != len(builtinSounds) || !v.Hear || !v.Keys {
		t.Fatalf("sfx view %+v", v)
	}
	playing := func(c *Controller) int {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.voice == nil {
			return 0
		}
		return c.voice.Status().Effects
	}
	hears := func(what string) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); playing(ear) == 0; time.Sleep(10 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("%s: never heard", what)
			}
		}
	}
	if err := b.PlayPad(0); err != nil {
		t.Fatal(err)
	}
	if playing(b) == 0 {
		t.Fatal("the player does not hear its own sound")
	}
	hears("the board's own sound")
	ear.voice.StopEffects()

	f := filepath.Join(t.TempDir(), "大笑.wav")
	writeTone(t, f, 22050, 1, 600, 0.5)
	long := filepath.Join(t.TempDir(), "太长.wav")
	writeTone(t, long, 8000, 1, 600, 11)
	if err := b.AddPads([]string{f, long}); err == nil {
		t.Fatal("a sound of 11 s went on the board")
	}
	pads := b.Pads()
	if n := len(pads); n != len(builtinSounds)+1 || pads[n-1].Name != "大笑" {
		t.Fatalf("pads %+v", pads)
	}
	if err := b.PlayPad(len(pads) - 1); err != nil {
		t.Fatal(err)
	}
	hears("a sound the member added, which the room did not have")
	if _, err := os.Stat(filepath.Join(sfxDir(ear.dataDir), pads[len(pads)-1].Hash)); err != nil {
		t.Errorf("the listener did not keep the sound it fetched: %v", err)
	}

	time.Sleep(sfxWindow) // past the burst
	ear.voice.StopEffects()
	ear.SetSfxMuted(bID, true)
	if err := b.PlayPad(1); err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	if n := playing(ear); n != 0 {
		t.Fatalf("%d effects of a member muted play", n)
	}
	b.RemovePad(0)
	if p := b.Pads(); len(p) != len(builtinSounds) || p[0].Name != builtinSounds[1].name {
		t.Fatalf("after removing the first: %+v", p)
	}
	b.ResetPads()
	if p := b.Pads(); len(p) != len(builtinSounds) {
		t.Fatalf("after reset: %+v", p)
	}
}
