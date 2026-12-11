package main

// sfx_builtin.go: the effects board's own sounds. They are recordings from Freesound
// (https://freesound.org), each under CC0 or CC BY 4.0, cut short and made about as loud as
// each other; sfx/ holds them, and scripts/windows/licenses/Sound-Effects-CREDITS.txt says whose
// each one is and under what license (which goes in the installer's licenses folder). The famous
// ones (the Vine boom, the metal pipe, the MLG air horn) are recordings nobody may pass on, so
// these are other recordings of the same kind of sound. Every CoView has the same files, so a
// member who hears one played needs nothing from the room for it; another version's comes from
// the room like any sound a member added.

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"math"
	"sync"

	"github.com/egoist/mygo/audio"
)

const builtinRate = 48000

//go:embed sfx/*.ogg
var builtinSfx embed.FS

// builtinSounds are the board as it starts: each pad's name and its file in sfx/.
var builtinSounds = []struct{ name, file string }{
	{"Boom", "boom.ogg"},
	{"钢管", "pipe.ogg"},
	{"Whoop", "whoop.ogg"},
	{"喇叭", "airhorn.ogg"},
	{"Womp", "womp.ogg"},
	{"Ba dum tss", "rimshot.ogg"},
	{"掌声", "applause.ogg"},
	{"叮", "ding.ogg"},
	{"错误", "buzzer.ogg"},
}

// retiredSounds were the board's own in 0.4.0, made here: made still, so that a board saved with
// them plays on, and a member of 0.4.0 playing one needs nothing from the room for it; no longer
// on a new board.
var retiredSounds = []func() []float32{sfxDing, sfxBoom, sfxApplause, sfxFanfare, sfxSad, sfxChime, sfxWhoosh, sfxBuzz}

var (
	builtinOnce  sync.Once
	builtinPads  []Pad             // the board as it starts
	builtinFiles map[string][]byte // their files, by hash; the retired sounds' too
)

// builtins reads the board's own sounds, and makes the retired ones, once.
func builtins() ([]Pad, map[string][]byte) {
	builtinOnce.Do(func() {
		builtinFiles = map[string][]byte{}
		for _, b := range builtinSounds {
			data, err := builtinSfx.ReadFile("sfx/" + b.file)
			if err != nil {
				panic(err) // embedded: there is no build without it
			}
			h := sfxHash(data)
			builtinFiles[h] = data
			builtinPads = append(builtinPads, Pad{Name: b.name, Hash: h})
		}
		for _, gen := range retiredSounds {
			makeBuiltin(gen)
		}
	})
	return builtinPads, builtinFiles
}

// makeBuiltin makes a sound into a WAV file in builtinFiles, and names it.
func makeBuiltin(gen func() []float32) (hash string) {
	s := gen()
	normalize(s, 0.7)
	var w bytes.Buffer
	audio.NewSound(builtinRate, 1, s).WriteWAV(&w)
	h := sfxHash(w.Bytes())
	builtinFiles[h] = w.Bytes()
	return h
}

// sfxHash names a sound's file: its SHA-256, in hex.
func sfxHash(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// normalize scales s so that its loudest sample is at peak.
func normalize(s []float32, peak float32) {
	var p float32
	for _, v := range s {
		p = max(p, float32(math.Abs(float64(v))))
	}
	if p == 0 {
		return
	}
	for i := range s {
		s[i] *= peak / p
	}
}

// noise is white noise in [-1, 1] that comes out the same every time (an LCG).
type noise uint32

func (n *noise) next() float32 {
	*n = *n*1664525 + 1013904223
	return float32(int32(*n)) / (1 << 31)
}

func seconds(sec float64) []float32 { return make([]float32, int(sec*builtinRate)) }

// sine adds a sine at freq Hz to s from start seconds, amp loud, fading over decay seconds
// (an exponential: a 63 % drop each decay), with a 5 ms attack so it does not click.
func sine(s []float32, start, freq, amp, decay float64) {
	from := int(start * builtinRate)
	for i := from; i < len(s); i++ {
		t := float64(i-from) / builtinRate
		env := math.Exp(-t/decay) * min(1, t/0.005)
		if env < 1e-4 && t > 0.005 {
			return
		}
		s[i] += float32(amp * env * math.Sin(2*math.Pi*freq*t))
	}
}

// The sounds 0.4.0 made, kept as they were (see retiredSounds).

// sfxDing is a small bell: a few inharmonic partials, the high ones dying first.
func sfxDing() []float32 {
	s := seconds(1.4)
	for _, p := range [][3]float64{{1, 1, 0.5}, {2.76, 0.45, 0.25}, {5.4, 0.25, 0.12}, {8.93, 0.12, 0.06}} {
		sine(s, 0, 1046.5*p[0], p[1], p[2])
	}
	return s
}

// sfxBoom is a deep drum: a sine falling from 140 to 45 Hz, with a click on top.
func sfxBoom() []float32 {
	s := seconds(0.8)
	n := noise(7)
	phase := 0.0
	for i := range s {
		t := float64(i) / builtinRate
		f := 45 + 95*math.Exp(-t/0.06)
		phase += 2 * math.Pi * f / builtinRate
		s[i] = float32(math.Sin(phase)*math.Exp(-t/0.25)*min(1, t/0.002) + float64(n.next())*0.3*math.Exp(-t/0.004))
	}
	return s
}

// sfxApplause is a crowd clapping: many short bursts of filtered noise, swelling then dying down.
func sfxApplause() []float32 {
	s := seconds(2.6)
	n := noise(11)
	for c := 0; c < 260; c++ {
		at := 2.3 * math.Pow(float64(n.next()+1)/2, 0.8) // more claps early on
		start := int(at * builtinRate)
		amp := 0.4 + 0.6*float64(n.next()+1)/2
		if at > 1.6 {
			amp *= (2.3 - at) / 0.7
		}
		lp, hp := float32(0), float32(0)
		cut := float32(0.25 + 0.2*(n.next()+1)/2) // each pair of hands sounds a little different
		for i := start; i < min(len(s), start+builtinRate/25); i++ {
			t := float64(i-start) / builtinRate
			x := n.next()
			lp += cut * (x - lp)
			hp = lp - hp*0.6
			s[i] += float32(amp*math.Exp(-t/0.008)) * hp
		}
	}
	return s
}

// square adds a soft square at freq Hz (its first odd harmonics) from start, for length seconds.
func square(s []float32, start, length, freq, amp float64) {
	from, to := int(start*builtinRate), min(len(s), int((start+length)*builtinRate))
	for i := from; i < to; i++ {
		t := float64(i-from) / builtinRate
		env := min(1, t/0.01) * min(1, (start+length-float64(i)/builtinRate)/0.03)
		v := 0.0
		for h := 1; h <= 7; h += 2 {
			v += math.Sin(2*math.Pi*freq*float64(h)*t) / float64(h)
		}
		s[i] += float32(amp * env * v)
	}
}

// sfxFanfare is a rising major arpeggio, its last note held.
func sfxFanfare() []float32 {
	s := seconds(1.5)
	for i, f := range []float64{523.25, 659.25, 783.99} {
		square(s, 0.12*float64(i), 0.13, f, 0.5)
	}
	square(s, 0.36, 1.0, 1046.5, 0.5)
	square(s, 0.36, 1.0, 783.99, 0.25)
	return s
}

// sfxSad is the sad trombone: four notes going down, the last one wobbling.
func sfxSad() []float32 {
	s := seconds(2.2)
	notes := []float64{392, 370, 349.2, 329.6}
	phase := 0.0
	for i := range s {
		t := float64(i) / builtinRate
		k := min(3, int(t/0.42))
		f := notes[k]
		if k == 3 {
			f *= 1 + 0.012*math.Sin(2*math.Pi*6*(t-1.26))
		}
		phase += 2 * math.Pi * f / builtinRate
		start := 0.42 * float64(k)
		env := min(1, (t-start)/0.02) * min(1, (2.2-t)/0.3)
		if k < 3 {
			env *= min(1, (start+0.42-t)/0.04)
		}
		v := 0.0
		for h := 1; h <= 6; h++ {
			v += math.Sin(phase*float64(h)) / float64(h*h)
		}
		s[i] = float32(env * v)
	}
	return s
}

// sfxChime is a two-note doorbell.
func sfxChime() []float32 {
	s := seconds(1.4)
	sine(s, 0, 1318.5, 1, 0.35)
	sine(s, 0, 2637, 0.2, 0.15)
	sine(s, 0.28, 1046.5, 1, 0.5)
	sine(s, 0.28, 2093, 0.2, 0.2)
	return s
}

// sfxWhoosh is air going by: noise through a band sweeping up and down, swelling and fading.
func sfxWhoosh() []float32 {
	s := seconds(0.7)
	n := noise(3)
	var low, band float32
	for i := range s {
		t := float64(i) / 0.7 / builtinRate
		f := float32(0.02 + 0.25*math.Sin(math.Pi*t)) // the band's place, as a share of the rate
		x := n.next()
		low += f * band
		high := x - low - 0.5*band
		band += f * high
		s[i] = band * float32(math.Sin(math.Pi*t)*math.Sin(math.Pi*t))
	}
	return s
}

// sfxBuzz is a wrong-answer buzzer: two low squares beating.
func sfxBuzz() []float32 {
	s := seconds(0.6)
	square(s, 0, 0.6, 110, 0.5)
	square(s, 0, 0.6, 116, 0.5)
	return s
}
