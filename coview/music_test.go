package main

import (
	"math"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/audio"

	"coview/voice"
)

// writeTone writes a WAV of a sine at freq Hz, sec seconds of it at rate, mono or stereo.
func writeTone(t *testing.T, path string, rate, ch int, freq, sec float64) {
	t.Helper()
	n := int(sec * float64(rate))
	s := make([]float32, 0, n*ch)
	for i := range n {
		v := float32(0.5 * math.Sin(2*math.Pi*freq*float64(i)/float64(rate)))
		for range ch {
			s = append(s, v)
		}
	}
	os.MkdirAll(filepath.Dir(path), 0o755)
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := audio.NewSound(rate, ch, s).WriteWAV(f); err != nil {
		t.Fatal(err)
	}
}

func TestScanLibrary(t *testing.T) {
	dir := t.TempDir()
	writeTone(t, filepath.Join(dir, "b.wav"), 8000, 1, 440, 0.1)
	writeTone(t, filepath.Join(dir, "A 歌.WAV"), 8000, 1, 440, 0.1)
	writeTone(t, filepath.Join(dir, "sub", "c.wav"), 8000, 1, 440, 0.1)
	writeTone(t, filepath.Join(dir, ".hidden", "d.wav"), 8000, 1, 440, 0.1)
	os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("x"), 0o644)
	songs, err := scanLibrary(dir)
	if err != nil {
		t.Fatal(err)
	}
	var titles []string
	for _, s := range songs {
		titles = append(titles, s.Title)
	}
	if want := []string{"A 歌", "b", "c"}; !slices.Equal(titles, want) {
		t.Fatalf("songs %q, want %q", titles, want)
	}
	if _, err := scanLibrary(filepath.Join(dir, "none")); err == nil {
		t.Fatal("a folder that is not there scanned fine")
	}
}

// pitch is the frequency of a tone in stereo samples at voice.Rate, by its zero crossings.
func pitch(s []float32) float64 {
	cross := 0
	for i := 2; i < len(s); i += 2 {
		if (s[i-2] < 0) != (s[i] < 0) {
			cross++
		}
	}
	return float64(cross) / 2 / (float64(len(s)/2) / voice.Rate)
}

func peak(s []float32) float32 {
	var p float32
	for _, v := range s {
		p = max(p, float32(math.Abs(float64(v))))
	}
	return p
}

func TestMusicLibraryChangeAndEmptyTrack(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	writeTone(t, filepath.Join(a, "empty.wav"), 48000, 2, 440, 0)
	writeTone(t, filepath.Join(b, "new.wav"), 48000, 2, 880, 1)
	writeTone(t, filepath.Join(b, "other.wav"), 48000, 2, 440, 1)
	c := &Controller{dataDir: t.TempDir(), token: "me", state: &RoomState{Features: []string{featureMusic}}}
	if err := c.SetMusicLibrary(a); err != nil {
		t.Fatal(err)
	}
	p := newMusicPlayer(c.songs, 0, false, nil)
	defer p.Close()
	c.music = p
	for end := time.Now().Add(time.Second); p.Status().Note == ""; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("empty WAV not rejected")
		}
	}
	if n := p.Read(make([]float32, 960)); n != 0 || p.Status().Song != -1 {
		t.Fatal("empty WAV published a song or samples")
	}
	if !voice.Available() {
		return
	}
	if err := c.SetMusicLibrary(b); err != nil {
		t.Fatal(err)
	}
	for i, freq := range []float64{880, 440} {
		if err := c.PlaySong(i); err != nil {
			t.Fatal(err)
		}
		buf := make([]float32, 9600)
		for n, end := 0, time.Now().Add(time.Second); n < len(buf); time.Sleep(time.Millisecond) {
			n += 2 * p.Read(buf[n:])
			if time.Now().After(end) {
				t.Fatal("no samples after changing library")
			}
		}
		if got := pitch(buf); math.Abs(got-freq) > 10 || c.State().Sound.Music.Song != i {
			t.Fatalf("track %d: got %.1f Hz, want %.1f", i, got, freq)
		}
	}
}

// TestMusicPlayer plays a 44.1 kHz mono song and a 48 kHz stereo one, one after the other, at
// their pitch, and moves between them.
func TestMusicPlayer(t *testing.T) {
	dir := t.TempDir()
	writeTone(t, filepath.Join(dir, "1.wav"), 44100, 1, 440, 1)
	writeTone(t, filepath.Join(dir, "2.wav"), 48000, 2, 1000, 1)
	os.WriteFile(filepath.Join(dir, "3.mp3"), []byte("not music"), 0o644)
	songs, err := scanLibrary(dir)
	if err != nil || len(songs) != 3 {
		t.Fatalf("%v %v", songs, err)
	}
	var mu sync.Mutex
	var started []string
	p := newMusicPlayer(songs, 0, false, func(s Song) {
		mu.Lock()
		started = append(started, s.Title)
		mu.Unlock()
	})
	defer p.Close()

	// play takes sec seconds of what plays, 10 ms at a time, waiting a little for the decoder
	play := func(sec float64) []float32 {
		var out []float32
		want := 2 * int(sec*voice.Rate)
		for tries := 0; len(out) < want && tries < 1000; {
			buf := make([]float32, min(2*voice.FrameSamples, want-len(out)))
			n := p.Read(buf)
			if n == 0 {
				tries++
				time.Sleep(time.Millisecond)
			}
			out = append(out, buf[:2*n]...)
		}
		return out
	}
	first := play(0.9)
	if f := pitch(first[voice.Rate/5:]); math.Abs(f-440) > 5 {
		t.Errorf("the 44.1 kHz song plays at %.1f Hz, want 440", f)
	}
	if pk := peak(first[voice.Rate/5:]); pk < 0.45 || pk > 0.55 {
		t.Errorf("its peak is %.2f, want 0.5", pk)
	}
	if st := p.Status(); st.Song != 0 || st.Pos < 0.8 || st.Pos > 1 || math.Abs(st.Len-1) > 0.01 {
		t.Errorf("status %+v", st)
	}
	second := play(0.6)
	if f := pitch(second[voice.Rate/5:]); math.Abs(f-1000) > 5 {
		t.Errorf("the next song plays at %.1f Hz, want 1000", f)
	}
	if st := p.Status(); st.Song != 1 {
		t.Errorf("status %+v while the second song plays", st)
	}

	p.Skip(-1)
	if f := pitch(play(0.3)[voice.Rate/10:]); math.Abs(f-440) > 5 {
		t.Errorf("back to the first song, it plays at %.1f Hz", f)
	}
	p.Seek(0.5)
	play(0.1)
	if st := p.Status(); st.Song != 0 || st.Pos < 0.55 || st.Pos > 0.7 {
		t.Errorf("status %+v after seeking to 0.5 s and playing 0.1", st)
	}
	p.SetPaused(true)
	if n := p.Read(make([]float32, 960)); n != 0 {
		t.Errorf("paused, it still gave %d frames", n)
	}
	p.SetPaused(false)

	// the one that is not music is skipped, with a note, and it goes around to the first again
	p.Play(songs, 1, false)
	play(1.3)
	if st := p.Status(); st.Song != 0 || st.Note == "" {
		t.Errorf("status %+v after the song that is not music", st)
	}
	time.Sleep(50 * time.Millisecond) // onSong runs on goroutines of its own
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(started[:2], []string{"1", "2"}) || started[len(started)-1] != "1" {
		t.Errorf("songs started: %q", started)
	}
}
