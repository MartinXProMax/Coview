//go:build cgo

package voice

import (
	"math"
	"math/rand"
	"testing"
)

// music is a far end the speakers play, as a game's or a film's sound: broadband noise, shaped
// and swelling, over chords that change every half second.
func music(n int, rng *rand.Rand) []float64 {
	out := make([]float64, n)
	var f [3]float64
	lp := 0.0
	for i := range out {
		if i%(Rate/2) == 0 {
			for k := range f {
				f[k] = 150 + rng.Float64()*1500
			}
		}
		t := float64(i) / Rate
		for _, fk := range f {
			out[i] += 0.05 * math.Sin(2*math.Pi*fk*t)
		}
		lp += 0.3 * (rng.NormFloat64() - lp)
		out[i] += 0.25 * lp * (0.6 + 0.4*math.Sin(2*math.Pi*1.3*t))
	}
	return out
}

// talk is a near end: a voiced buzz at a pitch that drifts, in bursts.
func talk(n int, on func(i int) bool) []float64 {
	out := make([]float64, n)
	phase := 0.0
	for i := range out {
		pitch := 140 + 30*math.Sin(2*math.Pi*float64(i)/Rate*0.7)
		phase += 2 * math.Pi * pitch / Rate
		if on(i) {
			for h := 1.0; h <= 12; h++ {
				out[i] += 0.25 / h * math.Sin(h*phase)
			}
		}
	}
	return out
}

func pcm(x float64) int16 { return int16(max(-32768, min(32767, math.Round(x*32767)))) }

func energyDB(x []int16) float64 {
	var e float64
	for _, v := range x {
		e += float64(v) * float64(v)
	}
	return 10 * math.Log10(e/float64(len(x))+1e-9)
}

// TestEchoCancelled plays music to a room that echoes it 60 ms later into the microphone, and
// talks over it for a while: once the canceller has found the echo, the music is gone from what
// it sends, and the talk is not.
func TestEchoCancelled(t *testing.T) {
	apm, err := NewAPM(NoiseModerate, false)
	if err != nil {
		t.Fatal(err)
	}
	defer apm.Close()
	const seconds = 12
	n := seconds * Rate
	rng := rand.New(rand.NewSource(1))
	far := music(n, rng)
	near := talk(n, func(i int) bool { s := i / Rate; return s >= 8 && s < 10 })
	delay := 60 * Rate / 1000
	room := []struct {
		at   int
		gain float64
	}{{0, 0.5}, {37, 0.2}, {113, -0.1}, {260, 0.05}} // the direct sound, then reflections
	mic := make([]float64, n)
	for i := range mic {
		for _, r := range room {
			if j := i - delay - r.at; j >= 0 {
				mic[i] += r.gain * far[j]
			}
		}
		mic[i] += near[i] + 0.002*rng.NormFloat64()
	}

	raw, out := make([]int16, n), make([]int16, n)
	frame, ref := make([]int16, FrameSamples), make([]int16, FrameSamples)
	for f := 0; f+FrameSamples <= n; f += FrameSamples {
		for i := range FrameSamples {
			ref[i], frame[i] = pcm(far[f+i]), pcm(mic[f+i])
			raw[f+i] = frame[i]
		}
		if err := apm.Render(ref); err != nil {
			t.Fatal(err)
		}
		if err := apm.Capture(frame, 0); err != nil {
			t.Fatal(err)
		}
		copy(out[f:], frame)
	}
	span := func(x []int16, from, to float64) []int16 { return x[int(from*Rate):int(to*Rate)] }
	echoIn, echoOut := energyDB(span(raw, 5, 8)), energyDB(span(out, 5, 8))
	talkIn, talkOut := energyDB(span(raw, 8.2, 9.8)), energyDB(span(out, 8.2, 9.8))
	st := apm.Stats()
	t.Logf("echo only: %.1f dB in, %.1f dB out (%.1f dB less); talking over it: %.1f dB in, %.1f out; stats %+v",
		echoIn, echoOut, echoIn-echoOut, talkIn, talkOut, st)
	if echoIn-echoOut < 20 {
		t.Errorf("echo cut by %.1f dB, want at least 20", echoIn-echoOut)
	}
	if talkOut < echoOut+15 {
		t.Errorf("talk %.1f dB out is not well above the echo left (%.1f dB)", talkOut, echoOut)
	}
}

func TestOpusRoundTrip(t *testing.T) {
	enc, err := NewEncoder(32000, 10)
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	dec, err := NewDecoder()
	if err != nil {
		t.Fatal(err)
	}
	defer dec.Close()
	src := talk(Rate, func(int) bool { return true })
	in, out := make([]int16, OpusFrame), make([]int16, OpusFrame)
	buf := make([]byte, 1500)
	var got []int16
	bytes := 0
	for f := 0; f+OpusFrame <= len(src); f += OpusFrame {
		for i := range in {
			in[i] = pcm(src[f+i])
		}
		pkt, err := enc.Encode(in, buf)
		if err != nil {
			t.Fatal(err)
		}
		bytes += len(pkt)
		if f/OpusFrame == 20 { // one lost: concealed
			pkt = nil
		}
		s, err := dec.Decode(pkt, out, false)
		if err != nil || len(s) != OpusFrame {
			t.Fatalf("decode: %v, %d samples", err, len(s))
		}
		got = append(got, s...)
	}
	if kbps := bytes * 8 / 1000; kbps < 20 || kbps > 40 {
		t.Errorf("%d kbps for a second of talk at 32 kbps", kbps)
	}
	if e := energyDB(got[Rate/2:]); e < 60 {
		t.Errorf("decoded talk at %.1f dB", e)
	}
}
