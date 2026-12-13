package main

import (
	"os"
	"slices"
	"testing"
)

func TestPlaybackAndEmbedAreSavedTogether(t *testing.T) {
	c := &Controller{dataDir: t.TempDir(), playback: defaultPlayback}
	for range 12 {
		old := c.State().Playback
		p := old
		p.FPS = 90 - old.FPS // alternate between 30 and 60
		start, done := make(chan struct{}), make(chan error, 2)
		go func() { <-start; done <- c.SetPlayback(p) }()
		go func() { <-start; done <- c.SetEmbed(!old.Embed) }()
		close(start)
		for range 2 {
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		}
		p.Embed = !old.Embed
		got, saved := c.State().Playback, readPlayback(c.dataDir)
		if got != p || saved != p || !slices.Equal(got.args(), p.args()) {
			t.Fatalf("want %+v, got %+v, saved %+v", p, got, saved)
		}
	}
}

func TestPlayback(t *testing.T) {
	dir := t.TempDir()
	if readPlayback(dir) != defaultPlayback {
		t.Fatal("no file should give the defaults")
	}
	want := []string{"--1080", "--fps", "60", "--display-mode", "windowed", "--video-codec", "auto", "--video-decoder", "auto",
		"--vsync", "--no-frame-pacing", "--no-performance-overlay", "--no-mute-on-focus-loss", "--keep-awake"}
	if got := defaultPlayback.args(); !slices.Equal(got, want) {
		t.Fatalf("default args %q", got)
	}

	p := defaultPlayback
	p.Resolution, p.FPS, p.BitrateMbps, p.Codec, p.Overlay = "4K", 120, 50, "AV1", true
	p.Embed, p.DisplayMode, p.MuteOnBlur = false, "fullscreen", true
	if err := writePlayback(dir, p); err != nil || readPlayback(dir) != p {
		t.Fatalf("round trip: %v %+v", err, readPlayback(dir))
	}
	if a := p.args(); a[0] != "--4K" || !slices.Contains(a, "--performance-overlay") || a[len(a)-1] != "50000" ||
		!slices.Contains(a, "fullscreen") || !slices.Contains(a, "--mute-on-focus-loss") {
		t.Fatalf("custom args %q", a)
	}
	p.Embed = true // inside CoView: always a plain window that never has focus
	if a := p.args(); !slices.Contains(a, "windowed") || !slices.Contains(a, "--no-mute-on-focus-loss") {
		t.Fatalf("embedded args %q", a)
	}

	if defaultPlayback.BufferMs != 0 || defaultPlayback.env() != nil {
		t.Fatal("the playout buffer should be off by default")
	}
	p.BufferMs = 5000
	if err := writePlayback(dir, p); err != nil || readPlayback(dir) != p {
		t.Fatalf("buffer round trip: %v %+v", err, readPlayback(dir))
	}
	if e := p.env(); !slices.Equal(e, []string{"COVIEW_BUFFER_MS=5000"}) {
		t.Fatalf("buffer env %q", e)
	}
	over := p
	over.BufferMs = 5001
	if writePlayback(dir, over) == nil {
		t.Fatal("a buffer over 5 s accepted")
	}

	// Values from the page become Moonlight arguments, so anything off the list is refused
	bad := p
	bad.Codec = "--pin"
	if writePlayback(dir, bad) == nil {
		t.Fatal("bad codec accepted")
	}
	os.WriteFile(playbackFile(dir), []byte(`{"fps": 7}`), 0o600)
	if readPlayback(dir) != defaultPlayback {
		t.Fatal("a bad file should give the defaults")
	}
}
