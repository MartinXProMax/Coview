package main

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"coview/voice"
)

func TestSfxMuteDuringDownload(t *testing.T) {
	if !voice.Available() {
		t.Skip("no audio in this build")
	}
	voice.UseNullAudio()
	e, err := voice.Start(func(string) (string, int, error) { return "", 0, voice.ErrFull }, voice.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	file := filepath.Join(t.TempDir(), "tone.wav")
	writeTone(t, file, 24000, 1, 440, 1)
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, global := range []bool{true, false} {
		c := &Controller{dataDir: t.TempDir(), token: "b", voice: e}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		fetched := false
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var in sfxRequest
			json.NewDecoder(r.Body).Decode(&in)
			var a sfxAnswer
			switch {
			case in.Action == "get":
				if global {
					c.SetSfxPrefs(false, true)
				} else {
					c.SetSfxMuted("a", true)
				}
				fetched, a.Data = true, data
			case in.After == 0:
				a.Seq, a.Plays = 1, []SfxPlay{{From: "a", Hash: sfxHash(data)}}
			case in.After == 1:
				cancel()
			}
			json.NewEncoder(w).Encode(a)
		}))
		c.followSfx(ctx, srv.URL, "b", "b")
		srv.Close()
		cancel()
		if !fetched || e.Status().Effects != 0 || !c.sfxLastAt.IsZero() {
			t.Fatalf("global=%v fetched=%v effects=%d", global, fetched, e.Status().Effects)
		}
	}
}

// TestBuiltinSfx: the board's own sounds play, are short and about as loud as each other, and
// each is credited; and the ones retired still play.
func TestBuiltinSfx(t *testing.T) {
	pads, files := builtins()
	if len(pads) != len(builtinSounds) || len(files) != len(pads)+len(retiredSounds) {
		t.Fatalf("%d pads, %d files", len(pads), len(files))
	}
	// the board as 0.4.0 made it, which a board saved then holds, and its members play
	for _, h := range []string{
		"db7a1e7be452c447fe46aa14642a7883dfdcbb0a49152d39bbf2639649a53089", // 叮
		"371272469319ac90e386b73a1aac6887c471144ab6f87133737df2d0f9f8fdd2", // 咚
		"e88a2e79e3a893210329a1a384b10c5dfe7d356969cc3f3d321d895f9caa7553", // 掌声
		"0b63c77a9ae6f5fb7929f40d7cad0c908af7e3ac7fe721c06d24270e7d95d55d", // 胜利
		"2b8c23078a9b913e06a80eb3a3303e9cc0b45a153b1fe1d354faa1d22018a3fd", // 失败
		"1f60d5d5fb6fbefeb7d2b9fd0a4b646b3d4b69ddeeec2287b8280b00e8b198bb", // 提示
		"b99a251411c6ee4ca74f7370c5db392a64703b8102fd216d0a0129d5625a60f4", // 嗖
		"cb71f71fb9776c9216420b1c5864bd4c641164a691e89827722ed882fe32c521", // 错误
	} {
		if files[h] == nil {
			t.Errorf("a retired sound %s… is gone", h[:8])
		}
	}
	credits, err := os.ReadFile(filepath.Join("..", "scripts", "windows", "licenses", "Sound-Effects-CREDITS.txt"))
	if err != nil {
		t.Fatal(err)
	}
	for i, p := range pads {
		if !bytes.Contains(credits, []byte("sfx/"+builtinSounds[i].file)) {
			t.Errorf("%s: %s is not in the credits", p.Name, builtinSounds[i].file)
		}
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
		if sec < 0.3 || sec > 5 || pk < 0.5 || pk > 0.95 || math.IsNaN(float64(pk)) {
			t.Errorf("%s: %.2f s long, peak %.2f", p.Name, sec, pk)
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
