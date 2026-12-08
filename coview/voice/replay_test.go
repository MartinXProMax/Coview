//go:build cgo

package voice

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestReplay runs a voicetest recording (COVIEW_REPLAY=<its folder>) through the processing
// again, offline: <step>-speakers.wav as what played, <step>-mic.wav as what the microphone
// heard, one 10 ms frame of each in turn, and prints how loud what is left is, 10 frames a line.
// COVIEW_REPLAY_NOISE and COVIEW_REPLAY_AGC=0 change the settings.
func TestReplay(t *testing.T) {
	dir := os.Getenv("COVIEW_REPLAY")
	if dir == "" {
		t.Skip("COVIEW_REPLAY not set")
	}
	step := os.Getenv("COVIEW_REPLAY_STEP")
	if step == "" {
		step = "1"
	}
	noise := NoiseHigh
	if v := os.Getenv("COVIEW_REPLAY_NOISE"); v != "" {
		fmt.Sscan(v, &noise)
	}
	a, err := NewAPM(noise, os.Getenv("COVIEW_REPLAY_AGC") != "0")
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	spk, mic := readWAV(t, filepath.Join(dir, step+"-speakers.wav")), readWAV(t, filepath.Join(dir, step+"-mic.wav"))
	// COVIEW_REPLAY_SHIFT=n renders n frames of the speakers ahead of the microphone (behind if < 0)
	var shift int
	fmt.Sscan(os.Getenv("COVIEW_REPLAY_SHIFT"), &shift)
	if shift > 0 {
		for i := range shift {
			a.Render(spk[i*FrameSamples : (i+1)*FrameSamples])
		}
		spk = spk[shift*FrameSamples:]
	} else if shift < 0 {
		mic = mic[-shift*FrameSamples:]
	}
	// COVIEW_REPLAY_LOOPS=n plays it n times over, for a canceller that has learnt longer
	loops := 1
	fmt.Sscan(os.Getenv("COVIEW_REPLAY_LOOPS"), &loops)
	n := min(len(spk), len(mic)) / FrameSamples * FrameSamples
	spk, mic = slices.Repeat(spk[:n], loops), slices.Repeat(mic[:n], loops)
	var out []int16
	var line []string
	for i := 0; (i+1)*FrameSamples <= min(len(spk), len(mic)); i++ {
		a.Render(spk[i*FrameSamples : (i+1)*FrameSamples])
		f := append([]int16(nil), mic[i*FrameSamples:(i+1)*FrameSamples]...)
		a.Capture(f, 0)
		out = append(out, f...)
		line = append(line, fmt.Sprintf("%2.0f", energyDB(f)))
		if len(line) == 10 {
			t.Logf("%5.2fs %s", float64(i-9)/100, strings.Join(line, " "))
			line = line[:0]
		}
	}
	if p := os.Getenv("COVIEW_REPLAY_OUT"); p != "" {
		writeWAVFile(t, p, out)
	}
	t.Logf("stats: %+v", a.Stats())
}

func readWAV(t *testing.T, path string) []int16 {
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s := make([]int16, (len(b)-44)/2)
	for i := range s {
		s[i] = int16(binary.LittleEndian.Uint16(b[44+2*i:]))
	}
	return s
}

func writeWAVFile(t *testing.T, path string, s []int16) {
	h := make([]byte, 44, 44+2*len(s))
	copy(h, "RIFF")
	binary.LittleEndian.PutUint32(h[4:], uint32(36+2*len(s)))
	copy(h[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(h[16:], 16)
	binary.LittleEndian.PutUint16(h[20:], 1)
	binary.LittleEndian.PutUint16(h[22:], 1)
	binary.LittleEndian.PutUint32(h[24:], Rate)
	binary.LittleEndian.PutUint32(h[28:], Rate*2)
	binary.LittleEndian.PutUint16(h[32:], 2)
	binary.LittleEndian.PutUint16(h[34:], 16)
	copy(h[36:], "data")
	binary.LittleEndian.PutUint32(h[40:], uint32(2*len(s)))
	for _, v := range s {
		h = binary.LittleEndian.AppendUint16(h, uint16(v))
	}
	if err := os.WriteFile(path, h, 0o644); err != nil {
		t.Fatal(err)
	}
}
