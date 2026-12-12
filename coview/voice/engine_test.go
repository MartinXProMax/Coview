//go:build cgo

package voice

import (
	"encoding/binary"
	"math"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/rtp"
)

func TestNoiseOff(t *testing.T) {
	e, err := newEngine(nil, Options{Noise: NoiseOff})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if e.opts.Noise != NoiseOff {
		t.Errorf("requested off, actual noise=%d", e.opts.Noise)
	}
}

func TestMicBoundaries(t *testing.T) {
	s, err := NewSFU(47921, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var got atomic.Int32
	listener, _, err := Dial(func(offer string) (string, int, error) { return s.Join("b", offer, true) }, false, func(_ int, _ *rtp.Packet) { got.Add(1) }, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	select {
	case <-listener.Connected():
	case <-time.After(5 * time.Second):
		t.Fatal("listener did not connect")
	}
	e, err := newEngine(func(offer string) (string, int, error) { return s.Join("a", offer, true) }, Options{Talk: true, PushToTalk: true})
	if err != nil {
		t.Fatal(err)
	}
	e.run()
	defer e.Close()
	for until := time.Now().Add(5 * time.Second); !e.Status().Connected; {
		if time.Now().After(until) {
			t.Fatal("sender did not connect")
		}
		time.Sleep(time.Millisecond * 10)
	}
	feed := func(n int) {
		for range n {
			e.feedMic(make([]byte, 2*OpusFrame))
			time.Sleep(packetTime)
		}
		time.Sleep(100 * time.Millisecond)
	}
	e.SetTalking(true)
	feed(8)
	before := got.Load()
	if before == 0 {
		t.Fatal("no baseline")
	}
	e.SetTalking(false)
	feed(4)
	after := got.Load()
	if after != before {
		t.Errorf("after PTT release: received %d more 20ms packets, want 0", after-before)
	}
	e.SetTalking(true)
	e.feedMic(make([]byte, 2*FrameSamples)) // half a packet must not survive mute
	e.SetMuted(true)
	e.SetTalking(true)
	feed(3)
	muted := got.Load()
	if muted != after {
		t.Fatal("sent during mute")
	}
	e.SetMuted(false)
	e.feedMic(make([]byte, 2*FrameSamples))
	time.Sleep(100 * time.Millisecond)
	if got.Load() != muted {
		t.Fatal("partial frame survived mute")
	}
	e.SetTalk(false)
	feed(2)
	e.SetTalk(true)
	feed(1)
	if delta := got.Load() - muted; delta != 1 {
		t.Errorf("unmute + one new 20ms frame: received %d packets, want 1", delta)
	}
}

func TestPlayerFillReusesOutput(t *testing.T) {
	pcm := make([]int16, 2*OpusFrame)
	for i := range pcm {
		pcm[i] = int16(i + 1)
	}
	p := &player{ch: 1, pcm: pcm, out: make([]int16, OpusFrame)}

	first := p.fill(len(pcm))
	if len(first) != len(pcm) || first[0] != pcm[0] || first[len(first)-1] != pcm[len(pcm)-1] {
		t.Fatalf("fill returned %d samples, want %d matching the input", len(first), len(pcm))
	}
	firstPtr := &first[0]

	p.pcm = append(p.pcm[:0], pcm...)
	second := p.fill(len(pcm))
	if &second[0] != firstPtr {
		t.Fatal("fill allocated a new output buffer")
	}
}

// TestEngines has one engine talk through an SFU while another listens: the listener hears it
// on the talker's slot, loud, and stops hearing it once the talker mutes.
func TestEngines(t *testing.T) {
	s, err := NewSFU(47912, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	signal := func(id string) Signal {
		return func(offer string) (string, int, error) { return s.Join(id, offer, true) }
	}
	a, err := newEngine(signal("a"), Options{Talk: true})
	if err != nil {
		t.Fatal(err)
	}
	a.run()
	defer a.Close()
	b, err := newEngine(signal("b"), Options{Talk: true})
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
	out := make([]float32, 2*FrameSamples) // stereo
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
			b.render(out)
			for i := range FrameSamples {
				heard = append(heard, int16(out[2*i]*32767))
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

// tone is a Source of a stereo sine, left at f Hz and right at 2f, at amplitude a.
type tone struct {
	f, a float64
	i    int
}

func (s *tone) Read(buf []float32) int {
	for k := 0; k+1 < len(buf); k += 2 {
		t := float64(s.i) / Rate
		buf[k] = float32(s.a * math.Sin(2*math.Pi*s.f*t))
		buf[k+1] = float32(s.a * math.Sin(2*math.Pi*2*s.f*t))
		s.i++
	}
	return len(buf) / 2
}

// TestEngineMusic has a play a tone to the room as its DJ while b only listens: b hears it, in
// stereo, and while a talks over it b's music comes down, then back once a stops.
func TestEngineMusic(t *testing.T) {
	s, err := NewSFU(47916, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	a, err := newEngine(func(offer string) (string, int, error) { return s.Join("a", offer, true) }, Options{Talk: true, Music: true})
	if err != nil {
		t.Fatal(err)
	}
	a.run()
	defer a.Close()
	b, err := newEngine(func(offer string) (string, int, error) { return s.Join("b", offer, false) }, Options{Music: true})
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
	s.SetDJ("a")
	a.SetSource(&tone{f: 440, a: 0.3}, true)

	speech := talk(2*Rate, func(int) bool { return true })
	frame := make([]byte, 2*FrameSamples)
	aOut, bOut := make([]float32, 2*FrameSamples), make([]float32, 2*FrameSamples)
	var left, right, mine []int16 // b's channels, and a's left
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	play := func(frames int, speak bool) (minDuck float32) {
		minDuck = 1
		left, right, mine = left[:0], right[:0], mine[:0]
		for f := range frames {
			<-tick.C
			if speak {
				for i := range FrameSamples {
					binary.LittleEndian.PutUint16(frame[2*i:], uint16(pcm(speech[(f*FrameSamples+i)%len(speech)]*0.5)))
				}
			} else {
				clear(frame)
			}
			a.feedMic(frame)
			a.render(aOut) // a's speakers pull the music, which also goes to the room
			b.render(bOut)
			for i := range FrameSamples {
				left = append(left, int16(bOut[2*i]*32767))
				right = append(right, int16(bOut[2*i+1]*32767))
				mine = append(mine, int16(aOut[2*i]*32767))
			}
			minDuck = min(minDuck, b.DuckGain())
		}
		return minDuck
	}
	if d := play(150, false); d < 1 {
		t.Errorf("b's music ducked to %.2f with nobody talking", d)
	}
	if db := energyDB(mine[Rate/2:]); db < 70 {
		t.Errorf("the DJ heard its own music at %.1f dB, want it clearly (70+)", db)
	}
	l, r := energyDB(left[Rate/2:]), energyDB(right[Rate/2:])
	if l < 70 || r < 70 {
		t.Fatalf("b heard the music at %.1f / %.1f dB, want it clearly (70+)", l, r)
	}
	// stereo: the right channel is the octave, so the two differ
	diff := 0.0
	for i := Rate / 2; i < len(left); i++ {
		diff += math.Abs(float64(left[i]) - float64(right[i]))
	}
	if diff/float64(len(left)-Rate/2) < 1000 {
		t.Error("b's music came out the same on both channels: not stereo")
	}
	if d := play(100, true); d < 1 {
		t.Errorf("b's music ducked to %.2f for a voice it only listens past", d)
	}
	b.SetTalk(true)
	if d := play(150, true); d > 0.5 {
		t.Errorf("b's music only came down to %.2f while a talked", d)
	}
	play(150, false)
	if d := b.DuckGain(); d < 0.99 {
		t.Errorf("b's music stayed at %.2f after a stopped talking", d)
	}

	// a program's sound: the DJ hears it from the program, so only the room gets it
	a.SetSource(&tone{f: 440, a: 0.3}, false)
	play(100, false)
	if db := energyDB(mine[Rate/4:]); db > 20 {
		t.Errorf("the DJ heard a program's sound it sends at %.1f dB, want nothing", db)
	}
	if db := energyDB(left[Rate/2:]); db < 70 {
		t.Errorf("b heard a program's sound at %.1f dB, want it clearly (70+)", db)
	}

	a.SetSource(nil, false)
	play(50, false)
	if db := energyDB(left[Rate/4:]); db > 20 {
		t.Errorf("b still heard music at %.1f dB after a stopped it", db)
	}
}

// TestEngineEffects plays two sound effects over each other at the effects' level, and lets them end.
func TestEngineEffects(t *testing.T) {
	e, err := newEngine(func(string) (string, int, error) { return "", 0, ErrFull }, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer e.free()
	if e.opts.Noise != NoiseHigh {
		t.Fatal("unset noise level must default to high")
	}
	fx := make([]float32, 2*Rate/10) // 100 ms of a full-scale square
	for i := range fx {
		fx[i] = float32(1 - 2*(i/2/24%2))
	}
	out := make([]float32, 2*FrameSamples)
	peak := func() (p float32) {
		e.render(out)
		for _, v := range out {
			p = max(p, float32(math.Abs(float64(v))))
		}
		return p
	}
	e.SetLevels(Levels{Effects: 0.25, Duck: 1})
	e.PlayEffect(fx)
	if p := peak(); math.Abs(float64(p-0.25)) > 0.01 {
		t.Errorf("an effect at a quarter plays at %.2f", p)
	}
	e.PlayEffect(fx)
	if p := peak(); p < 0.45 {
		t.Errorf("two effects over each other play at %.2f, want both", p)
	}
	for range 10 {
		peak()
	}
	if p := peak(); p != 0 {
		t.Errorf("still %.2f once both ended", p)
	}
	for range maxEffects + 3 {
		e.PlayEffect(fx)
	}
	if n := len(e.effects); n != maxEffects {
		t.Errorf("%d effects at once, want at most %d", n, maxEffects)
	}
	e.StopEffects()
	if p := peak(); p != 0 {
		t.Errorf("%.2f after StopEffects", p)
	}
}
