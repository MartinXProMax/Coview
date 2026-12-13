package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
)

// Playback is how this member's viewer plays a share: the Moonlight stream settings that fit
// watching (no input, gamepad, HDR or surround options). Moonlight takes them on its command
// line, so each viewer picks its own; the sharer encodes a separate stream for each.
type Playback struct {
	Resolution  string `json:"resolution"`  // 720, 1080, 1440 or 4K
	FPS         int    `json:"fps"`         // 30, 60 or 120
	BitrateMbps int    `json:"bitrateMbps"` // 0 = Moonlight's default for the resolution and fps
	DisplayMode string `json:"displayMode"` // windowed, borderless or fullscreen
	Codec       string `json:"codec"`       // auto, H.264, HEVC or AV1
	Decoder     string `json:"decoder"`     // auto, hardware or software
	VSync       bool   `json:"vsync"`
	FramePacing bool   `json:"framePacing"`
	Overlay     bool   `json:"overlay"`    // Moonlight's performance overlay in the viewer window
	MuteOnBlur  bool   `json:"muteOnBlur"` // mute while the viewer window is not in front
	KeepAwake   bool   `json:"keepAwake"`  // keep the display on while watching
	Embed       bool   `json:"embed"`      // play inside CoView's window rather than in a window of its own
	BufferMs    int    `json:"bufferMs"`   // hold picture and sound back this long (0-5000) to ride out network jitter
}

// maxBufferMs is the longest playout buffer Moonlight takes (COVIEW_BUFFER_MS).
const maxBufferMs = 5000

// defaultPlayback matches Moonlight's own defaults, except that the picture plays inside CoView.
var defaultPlayback = Playback{Resolution: "1080", FPS: 60, DisplayMode: "windowed", Codec: "auto",
	Decoder: "auto", VSync: true, KeepAwake: true, Embed: true}

func (p Playback) valid() bool {
	return slices.Contains([]string{"720", "1080", "1440", "4K"}, p.Resolution) &&
		slices.Contains([]int{30, 60, 120}, p.FPS) &&
		p.BitrateMbps >= 0 && p.BitrateMbps <= 150 &&
		p.BufferMs >= 0 && p.BufferMs <= maxBufferMs &&
		slices.Contains([]string{"windowed", "borderless", "fullscreen"}, p.DisplayMode) &&
		slices.Contains([]string{"auto", "H.264", "HEVC", "AV1"}, p.Codec) &&
		slices.Contains([]string{"auto", "hardware", "software"}, p.Decoder)
}

// args are the Moonlight "stream" options for p.
func (p Playback) args() []string {
	toggle := func(name string, on bool) string {
		if on {
			return "--" + name
		}
		return "--no-" + name
	}
	mode, mute := p.DisplayMode, p.MuteOnBlur
	if p.Embed {
		// Inside CoView's window, CoView does full screen, and Moonlight's window never has focus
		mode, mute = "windowed", false
	}
	a := []string{"--" + p.Resolution, "--fps", strconv.Itoa(p.FPS), "--display-mode", mode,
		"--video-codec", p.Codec, "--video-decoder", p.Decoder,
		toggle("vsync", p.VSync), toggle("frame-pacing", p.FramePacing), toggle("performance-overlay", p.Overlay),
		toggle("mute-on-focus-loss", mute), toggle("keep-awake", p.KeepAwake)}
	if p.BitrateMbps > 0 {
		a = append(a, "--bitrate", strconv.Itoa(p.BitrateMbps*1000))
	}
	return a
}

// env is what Moonlight takes in its environment for p rather than on its command line.
func (p Playback) env() []string {
	if p.BufferMs > 0 {
		return []string{"COVIEW_BUFFER_MS=" + strconv.Itoa(p.BufferMs)}
	}
	return nil
}

func playbackFile(dataDir string) string { return filepath.Join(dataDir, "playback.json") }

// readPlayback returns the saved settings, or the defaults if there are none or they are damaged.
func readPlayback(dataDir string) Playback {
	p := defaultPlayback
	b, err := os.ReadFile(playbackFile(dataDir))
	if err != nil || json.Unmarshal(b, &p) != nil || !p.valid() {
		return defaultPlayback
	}
	return p
}

func writePlayback(dataDir string, p Playback) error {
	if !p.valid() {
		return errors.New("播放设置无效")
	}
	b, _ := json.MarshalIndent(p, "", "  ")
	return os.WriteFile(playbackFile(dataDir), b, 0o600)
}
