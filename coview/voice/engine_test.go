//go:build cgo

package voice

import (
	"encoding/binary"
	"testing"
	"time"
)

// TestEngines has one engine talk through an SFU while another listens: the listener hears it
// on the talker's slot, loud, and stops hearing it once the talker mutes.
func TestEngines(t *testing.T) {
	s, err := NewSFU(47912, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	signal := func(id string) Signal {
		return func(offer string) (string, int, error) { return s.Join(id, offer) }
	}
	a, err := newEngine(signal("a"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	a.run()
	defer a.Close()
	b, err := newEngine(signal("b"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	b.run()
	defer b.Close()
	deadline := time.Now().Add(10 * time.Second)
	for !a.Status().Connected || !b.Status().Connected {
		if time.Now().After(deadline) {
			t.Fatalf("not connected: a %+v, b %+v", a.Status(), b.Status())
		}
		time.Sleep(20 * time.Millisecond)
	}
	slot := a.Slot()

	// a talks for 3 s; b's speakers play, 10 ms at a time, as a device would ask
	voice := talk(3*Rate, func(int) bool { return true })
	frame := make([]byte, 2*FrameSamples)
	out := make([]byte, 2*FrameSamples)
	var heard []int16
	sawHeard := false
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	play := func(frames int, mic func(i int) int16) {
		for f := range frames {
			<-tick.C
			for i := range FrameSamples {
				binary.LittleEndian.PutUint16(frame[2*i:], uint16(mic(f*FrameSamples+i)))
			}
			a.feedMic(frame)
			b.mix(out)
			for i := range FrameSamples {
				heard = append(heard, int16(binary.LittleEndian.Uint16(out[2*i:])))
			}
			if b.Status().Heard[slot] {
				sawHeard = true
			}
		}
	}
	play(300, func(i int) int16 { return pcm(voice[i] * 0.5) })
	if db := energyDB(heard[Rate:]); db < 60 {
		t.Errorf("b heard a at %.1f dB, want speech (60+)", db)
	}
	if !sawHeard {
		t.Error("b never showed a as speaking")
	}
	if !a.Status().Speaking {
		t.Error("a does not show itself speaking")
	}

	a.SetMuted(true)
	heard = heard[:0]
	play(100, func(i int) int16 { return pcm(voice[i%len(voice)] * 0.5) })
	if db := energyDB(heard[Rate/2:]); db > 20 {
		t.Errorf("b heard a muted at %.1f dB", db)
	}
}
