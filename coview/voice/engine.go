//go:build cgo

package voice

import (
	"errors"
	"math"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/gen2brain/malgo"
	"github.com/pion/rtp"
)

// Available reports whether this build can talk (it has the audio, built with cgo).
func Available() bool { return true }

// Options are how the engine talks and plays.
type Options struct {
	Noise NoiseLevel // noise suppression; NoiseHigh is the default
	// PushToTalk sends only while SetTalking(true); otherwise speech is detected. SetPushToTalk changes it.
	PushToTalk bool
	// Mic and Speaker name the devices (as Devices lists them); "" or one gone is Windows' default.
	Mic, Speaker string
	// Talk opens the microphone from the start; otherwise the engine only listens until SetTalk.
	Talk  bool
	Muted bool // start muted, before the first microphone callback
	// Music takes the room's music, and sends ours (SetSource): an owner's CoView of 0.4.0 or later.
	Music bool
}

// Status is how the engine is doing, for the page.
type Status struct {
	Connected bool        // the connection to the room is up
	Speaking  bool        // this member's microphone is being sent
	Heard     [Slots]bool // someone on that slot is audible right now
	Music     bool        // the room's music, or ours, is audible right now
	Effects   int         // sound effects playing right now
	Note      string      // a problem the user should know of, "" if none
}

const (
	sendBitrate = 32000
	sendLossPct = 10
	musicLoss   = 5
	hangover    = 15  // packets sent on after speech stops: 300 ms
	quietLevel  = 300 // RMS under which a frame is not speech, whatever the detector says (about -40 dBFS)
	heardLevel  = 300 // RMS of a decoded frame that counts as someone speaking
	heardHold   = 250 * time.Millisecond
	musicLevel  = 0.003 // RMS (of full scale) of music that counts as audible, about -50 dBFS
	redialAfter = 2 * time.Second
)

// Engine is a member's sound in the room: everybody else heard and the room's music, mixed to the
// speakers; and, while it talks, the microphone, cleaned and sent to the room.
type Engine struct {
	signal Signal
	opts   Options

	apm      *APM
	enc      *Encoder
	mic, ref *queue
	micReady chan struct{}
	players  [Slots]*player
	musicIn  *player // the room's music, as it comes

	// the music we play (SetSource): heard here, and sent to the room from musicOut
	source    atomic.Pointer[sourceBox]
	srcBuf    []float32 // render's, for what the source gives
	musicEnc  *Encoder  // nil without Options.Music
	musicOut  *fqueue
	musicWake chan struct{}
	musicNew  atomic.Bool // the next packet starts the music anew: marker

	musicHeard atomic.Int64 // when music was last audible, Unix ms

	fxMu    sync.Mutex
	effects []*effect // the sound effects playing (PlayEffect), oldest first

	levels atomic.Pointer[Levels]
	duck   atomic.Uint32 // float32 bits: what the music is at now, 1 while nobody talks

	micMu                      sync.Mutex // serializes microphone boundaries with enqueue and send
	micEpoch                   uint64
	muted, talking, pushToTalk bool
	talk                       atomic.Bool  // the microphone is on: the member is in the voice, not only listening
	speaking                   atomic.Int64 // when this member's sound was last sent, Unix ms

	mu     sync.Mutex
	conn   *Conn
	slot   int
	note   string
	closed bool
	stop   chan struct{}
	done   sync.WaitGroup
	dev    *devices // nil when driven by a test
}

type sourceBox struct {
	s    Source
	here bool // played here too, not only sent
}

// player plays one slot (or the music): its packets, decoded and waiting to be mixed.
type player struct {
	mu   sync.Mutex
	ch   int // channels: 1 for a voice, 2 for the music
	jit  *jitter
	dec  *Decoder
	pcm  []int16
	buf  []int16
	out  []int16       // reusable output returned by fill
	gain atomic.Uint32 // float32 bits
	last atomic.Int64  // when it was last audible, Unix ms
}

// Start opens the speakers (and the microphone with Options.Talk) and connects to the room
// through signal. The connection comes up in the background; Status tells when, and the engine
// reconnects by itself if it breaks.
func Start(signal Signal, o Options) (*Engine, error) {
	e, err := newEngine(signal, o)
	if err != nil {
		return nil, err
	}
	if e.dev, err = openDevices(e); err != nil {
		e.free()
		return nil, err
	}
	if o.Talk {
		if err := e.dev.setMic(e, true); err != nil {
			e.dev.close()
			e.free()
			return nil, err
		}
	}
	e.run()
	return e, nil
}

func newEngine(signal Signal, o Options) (*Engine, error) {
	if o.Noise == NoiseDefault {
		o.Noise = NoiseHigh
	}
	apm, err := NewAPM(o.Noise, true)
	if err != nil {
		return nil, err
	}
	enc, err := NewEncoder(sendBitrate, sendLossPct)
	if err != nil {
		apm.Close()
		return nil, err
	}
	e := &Engine{signal: signal, opts: o, apm: apm, enc: enc, mic: newQueue(Rate), ref: newQueue(Rate / 5),
		micReady: make(chan struct{}, 1), stop: make(chan struct{}), slot: -1,
		musicOut: newFQueue(2 * Rate), musicWake: make(chan struct{}, 1)}
	e.talk.Store(o.Talk)
	e.pushToTalk, e.muted = o.PushToTalk, o.Muted
	l := DefaultLevels
	e.levels.Store(&l)
	e.duck.Store(math.Float32bits(1))
	for i := range e.players {
		if e.players[i], err = newPlayer(1, newJitter()); err != nil {
			e.free()
			return nil, err
		}
	}
	if e.musicIn, err = newPlayer(2, newMusicJitter()); err != nil {
		e.free()
		return nil, err
	}
	if o.Music {
		if e.musicEnc, err = NewMusicEncoder(MusicBitrate, musicLoss); err != nil {
			e.free()
			return nil, err
		}
	}
	return e, nil
}

func newPlayer(ch int, j *jitter) (*player, error) {
	p := &player{ch: ch, jit: j, buf: make([]int16, OpusFrame*ch), out: make([]int16, OpusFrame*ch)}
	p.gain.Store(math.Float32bits(1))
	var err error
	if ch == 2 {
		p.dec, err = NewStereoDecoder()
	} else {
		p.dec, err = NewDecoder()
	}
	return p, err
}

// run starts sending and keeping connected.
func (e *Engine) run() {
	e.done.Add(3)
	go e.process()
	go e.sendMusic()
	go e.keepConnected()
}

// keepConnected dials the room, and again whenever the connection breaks, until Close.
func (e *Engine) keepConnected() {
	defer e.done.Done()
	broke := make(chan struct{}, 1)
	for {
		c, slot, err := Dial(e.signal, e.opts.Music, e.heard, func() {
			select {
			case broke <- struct{}{}:
			default:
			}
		})
		e.mu.Lock()
		if e.closed {
			e.mu.Unlock()
			if c != nil {
				c.Close()
			}
			return
		}
		if err == nil {
			e.conn, e.slot, e.note = c, slot, ""
			e.musicNew.Store(true)
		} else if errors.Is(err, ErrFull) || err.Error() == ErrFull.Error() {
			e.note = "语音人数已满"
		} else {
			e.note = "语音连不上房主：" + err.Error()
		}
		e.mu.Unlock()
		if err == nil {
			select {
			case <-broke:
			case <-e.stop:
				return
			}
			e.mu.Lock()
			if e.conn == c {
				e.conn = nil
			}
			e.mu.Unlock()
			c.Close()
		}
		select {
		case <-time.After(redialAfter):
		case <-e.stop:
			return
		}
	}
}

// heard takes a packet from slot (or the music, on MusicSlot).
func (e *Engine) heard(slot int, p *rtp.Packet) {
	var pl *player
	switch {
	case slot == MusicSlot:
		pl = e.musicIn
	case slot >= 0 && slot < Slots:
		pl = e.players[slot]
	default:
		return
	}
	pl.mu.Lock()
	pl.jit.push(p.SequenceNumber, p.Payload)
	pl.mu.Unlock()
}

// feedMic and feedRef take what the microphone heard and what the speakers played, as 16-bit
// mono samples (from the devices, or a test).
func (e *Engine) feedMic(b []byte) {
	e.micMu.Lock()
	defer e.micMu.Unlock()
	if !e.talk.Load() || e.muted || e.pushToTalk && !e.talking {
		return
	}
	e.mic.pushBytes(b)
	select {
	case e.micReady <- struct{}{}:
	default:
	}
}

func (e *Engine) feedRef(b []byte) { e.ref.pushBytes(b) }

// process cleans the microphone 10 ms at a time against what the speakers played meanwhile,
// codes it 20 ms at a time and sends what is speech, while the member talks.
func (e *Engine) process() {
	defer e.done.Done()
	frame, ref, silence := make([]int16, FrameSamples), make([]int16, FrameSamples), make([]int16, FrameSamples)
	pcm := make([]int16, 0, OpusFrame)
	buf, prev := make([]byte, 1500), make([]byte, 0, 1500)
	var ts uint32
	var left int // packets still to send after speech stopped
	var epoch uint64
	voiced := false
	for {
		select {
		case <-e.stop:
			return
		case <-e.micReady:
		}
		for {
			e.micMu.Lock()
			if !e.mic.pop(frame) {
				e.micMu.Unlock()
				break
			}
			if epoch != e.micEpoch {
				epoch, left, voiced = e.micEpoch, 0, false
				pcm, prev = pcm[:0], prev[:0]
				e.enc.reset()
			}
			e.micMu.Unlock()
			rendered := false
			for e.ref.pop(ref) {
				e.apm.Render(ref)
				rendered = true
			}
			if !rendered && e.ref.idle(30*time.Millisecond) { // nothing plays: Windows sends no loopback
				e.apm.Render(silence)
			}
			e.apm.Capture(frame, 0)
			if e.apm.Stats().Voice == 1 && rms(frame) > quietLevel {
				voiced = true
			}
			pcm = append(pcm, frame...)
			if len(pcm) < OpusFrame {
				continue
			}
			pkt, err := e.enc.Encode(pcm, buf)
			pcm = pcm[:0]
			ts += OpusFrame
			if err != nil {
				continue
			}
			e.micMu.Lock()
			if epoch != e.micEpoch {
				e.micMu.Unlock()
				continue
			}
			talk := voiced || e.pushToTalk // closed gates never enqueue microphone samples
			voiced = false
			start := false
			switch {
			case talk:
				start = left == 0
				left = 1
				if !e.pushToTalk {
					left = hangover
				}
			case left > 0:
				left--
			}
			if talk || left > 0 {
				e.send(prev, ts-OpusFrame, start) // the 20 ms before speech was found, so its start is not cut
				e.send(pkt, ts, start && len(prev) == 0)
				prev = prev[:0]
				e.speaking.Store(time.Now().UnixMilli())
			} else {
				prev = append(prev[:0], pkt...)
			}
			e.micMu.Unlock()
		}
	}
}

// send sends a packet if it is one and the connection is up.
func (e *Engine) send(pkt []byte, ts uint32, marker bool) {
	if len(pkt) == 0 {
		return
	}
	e.mu.Lock()
	c := e.conn
	e.mu.Unlock()
	if c != nil {
		c.Send(pkt, ts, marker)
	}
}

// sendMusic codes the music render took from our source, 20 ms at a time, and sends it to the
// room. It runs at the speakers' pace, which render keeps.
func (e *Engine) sendMusic() {
	defer e.done.Done()
	frame := make([]float32, 2*OpusFrame)
	pcm := make([]int16, 2*OpusFrame)
	buf := make([]byte, 4000)
	var ts uint32
	for {
		select {
		case <-e.stop:
			return
		case <-e.musicWake:
		}
		for e.musicOut.pop(frame) {
			ts += OpusFrame
			if e.musicEnc == nil {
				continue
			}
			for i, v := range frame {
				pcm[i] = int16(max(-32768, min(32767, v*32767)))
			}
			pkt, err := e.musicEnc.Encode(pcm, buf)
			if err != nil {
				continue
			}
			e.mu.Lock()
			c := e.conn
			e.mu.Unlock()
			if c != nil {
				c.SendMusic(pkt, ts, e.musicNew.Swap(false))
			}
		}
	}
}

// SetSource sends src to the room, in place of the room's music, and plays it here unless here
// is false (a program's sound, which the member hears from the program itself); nil stops. The
// room must have made this member its DJ for the others to hear it.
func (e *Engine) SetSource(src Source, here bool) {
	if src == nil {
		e.source.Store(nil)
		return
	}
	e.musicNew.Store(true)
	e.source.Store(&sourceBox{src, here})
}

// render fills out (interleaved stereo float32, for the speakers) with everybody heard, each at
// its gain, while we are in the voice (SetTalk); and the music: ours if we play some, else the
// room's, down while others talk.
func (e *Engine) render(out []float32) {
	clear(out)
	n := len(out) / 2
	lv := *e.levels.Load()
	now := time.Now().UnixMilli()
	inVoice := e.talk.Load() // only listening: the voice is not for us, only the music
	talk := false
	for _, p := range e.players {
		s := p.fill(n)
		if s != nil && rms(s) > heardLevel {
			p.last.Store(now)
		}
		if inVoice && now-p.last.Load() < heardHold.Milliseconds() {
			talk = true
		}
		if s == nil || !inVoice {
			continue
		}
		g := math.Float32frombits(p.gain.Load()) * lv.Voice / 32768
		for i, v := range s {
			f := float32(v) * g
			out[2*i] += f
			out[2*i+1] += f
		}
	}
	target := float32(1)
	if talk {
		target = lv.Duck
	}
	duck := duckToward(math.Float32frombits(e.duck.Load()), target, n)
	e.duck.Store(math.Float32bits(duck))
	g := lv.Music * duck
	if box := e.source.Load(); box != nil {
		if cap(e.srcBuf) < len(out) {
			e.srcBuf = make([]float32, len(out))
		}
		buf := e.srcBuf[:len(out)]
		got := box.s.Read(buf)
		clear(buf[min(len(buf), 2*max(0, got)):])
		e.musicOut.push(buf)
		select {
		case e.musicWake <- struct{}{}:
		default:
		}
		if !box.here {
			g = 0
		}
		var sum float32
		for i, v := range buf {
			out[i] += v * g
			sum += v * v
		}
		if sum/float32(len(buf)) > musicLevel*musicLevel {
			e.musicHeard.Store(now)
		}
	} else if s := e.musicIn.fill(n); s != nil {
		if rms(s) > musicLevel*32768 {
			e.musicHeard.Store(now)
		}
		g /= 32768
		for i, v := range s {
			out[i] += float32(v) * g
		}
	}
	e.mixEffects(out, lv.Effects)
	for i, v := range out {
		out[i] = max(-1, min(1, v))
	}
}

// effect is a sound effect playing: Rate stereo frames, interleaved, and how far it is.
type effect struct {
	s   []float32
	pos int
}

// maxEffects is how many sound effects play over each other at most: a new one ends the oldest.
const maxEffects = 6

// PlayEffect plays a sound effect here, over everything else, at Levels.Effects, never brought
// down while others talk: s is Rate stereo frames, interleaved, in [-1, 1]. It plays from the
// speakers' next callback on; s must not change after.
func (e *Engine) PlayEffect(s []float32) {
	if len(s) < 2 {
		return
	}
	e.fxMu.Lock()
	defer e.fxMu.Unlock()
	if len(e.effects) >= maxEffects {
		e.effects = e.effects[1:]
	}
	e.effects = append(e.effects, &effect{s: s})
}

// StopEffects ends every sound effect playing.
func (e *Engine) StopEffects() {
	e.fxMu.Lock()
	e.effects = nil
	e.fxMu.Unlock()
}

// mixEffects adds the effects playing to out, at gain g.
func (e *Engine) mixEffects(out []float32, g float32) {
	e.fxMu.Lock()
	defer e.fxMu.Unlock()
	kept := e.effects[:0]
	for _, fx := range e.effects {
		n := min(len(out), len(fx.s)-fx.pos)
		for i, v := range fx.s[fx.pos : fx.pos+n] {
			out[i] += v * g
		}
		if fx.pos += n; fx.pos < len(fx.s) {
			kept = append(kept, fx)
		}
	}
	clear(e.effects[len(kept):])
	e.effects = kept
}

// fill returns the next n frames of the slot (n×channels samples), nil while it is quiet.
func (p *player) fill(n int) []int16 {
	p.mu.Lock()
	defer p.mu.Unlock()
	n *= p.ch
	for len(p.pcm) < n {
		kind, pkt := p.jit.pop()
		var s []int16
		var err error
		switch kind {
		case playNothing:
			if len(p.pcm) == 0 {
				return nil
			}
			p.pcm = append(p.pcm, make([]int16, n-len(p.pcm))...)
			continue
		case playPacket:
			s, err = p.dec.Decode(pkt, p.buf, false)
		case playFEC:
			s, err = p.dec.Decode(pkt, p.buf, true)
		case playLoss:
			s, err = p.dec.Decode(nil, p.buf, false)
		}
		if err != nil {
			s = p.buf[:OpusFrame*p.ch]
			clear(s)
		}
		p.pcm = append(p.pcm, s...)
	}
	if cap(p.out) < n {
		p.out = make([]int16, n)
	}
	p.out = p.out[:n]
	copy(p.out, p.pcm[:n])
	p.pcm = append(p.pcm[:0], p.pcm[n:]...)
	return p.out
}

func rms(s []int16) float64 {
	var e float64
	for _, v := range s {
		e += float64(v) * float64(v)
	}
	return math.Sqrt(e / float64(max(1, len(s))))
}

// resetMic discards queued samples and invalidates any frame being processed. Hold micMu.
func (e *Engine) resetMic() {
	e.micEpoch++
	e.mic.s = e.mic.s[:0]
	e.speaking.Store(0)
}

// SetMuted stops (or resumes) sending the microphone.
func (e *Engine) SetMuted(m bool) {
	e.micMu.Lock()
	defer e.micMu.Unlock()
	if e.muted != m {
		e.muted = m
		e.resetMic()
	}
}

// SetTalking is the push-to-talk key, with Options.PushToTalk.
func (e *Engine) SetTalking(t bool) {
	e.micMu.Lock()
	defer e.micMu.Unlock()
	if e.talking != t {
		e.talking = t
		if e.pushToTalk {
			e.resetMic()
		}
	}
}

// SetPushToTalk switches between push-to-talk and speech detection.
func (e *Engine) SetPushToTalk(on bool) {
	e.micMu.Lock()
	defer e.micMu.Unlock()
	if e.pushToTalk != on {
		e.pushToTalk, e.talking = on, false
		e.resetMic()
	}
}

// SetTalk opens the microphone and sends it (on), or closes it and only listens. The room
// decides whether anyone hears it (POST /voice "talk").
func (e *Engine) SetTalk(on bool) error {
	if !on {
		e.micMu.Lock()
		e.talk.Store(false)
		e.resetMic()
		e.micMu.Unlock()
	}
	if e.dev != nil {
		if err := e.dev.setMic(e, on); err != nil {
			return err
		}
	}
	if on {
		e.talk.Store(true)
	}
	return nil
}

// Talking reports whether the microphone is on (SetTalk).
func (e *Engine) Talking() bool { return e.talk.Load() }

// SetGain sets how loud slot plays, 1 as it came.
func (e *Engine) SetGain(slot int, g float32) {
	if slot >= 0 && slot < Slots {
		e.players[slot].gain.Store(math.Float32bits(g))
	}
}

// SetLevels sets how loud the voice, the music and the effects play here, and the ducking.
func (e *Engine) SetLevels(l Levels) {
	l.Duck = max(0, min(1, l.Duck))
	e.levels.Store(&l)
}

// DuckGain is what the music is brought down to right now, 1 while nobody else talks: the
// shared picture's sound can follow it.
func (e *Engine) DuckGain() float32 { return math.Float32frombits(e.duck.Load()) }

// Slot is the slot this member speaks on, -1 while not connected.
func (e *Engine) Slot() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.conn == nil {
		return -1
	}
	return e.slot
}

func (e *Engine) Status() Status {
	e.mu.Lock()
	st := Status{Note: e.note}
	if e.conn != nil {
		select {
		case <-e.conn.Connected():
			st.Connected = true
		default:
		}
	}
	e.mu.Unlock()
	if e.dev != nil && st.Note == "" {
		st.Note = e.dev.problem()
	}
	now := time.Now().UnixMilli()
	st.Speaking = now-e.speaking.Load() < heardHold.Milliseconds()
	for i, p := range e.players {
		st.Heard[i] = now-p.last.Load() < heardHold.Milliseconds()
	}
	st.Music = now-e.musicHeard.Load() < time.Second.Milliseconds()
	e.fxMu.Lock()
	st.Effects = len(e.effects)
	e.fxMu.Unlock()
	return st
}

// Close hangs up and lets go of the devices.
func (e *Engine) Close() {
	e.SetMuted(true)
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return
	}
	e.closed = true
	close(e.stop)
	c := e.conn
	e.conn = nil
	e.mu.Unlock()
	if e.dev != nil {
		e.dev.close()
	}
	if c != nil {
		c.Close()
	}
	e.done.Wait()
	e.free()
}

func (e *Engine) free() {
	for _, p := range append(e.players[:], e.musicIn) {
		if p != nil && p.dec != nil {
			p.dec.Close()
		}
	}
	if e.musicEnc != nil {
		e.musicEnc.Close()
	}
	e.enc.Close()
	e.apm.Close()
}

// devices are the speakers and, while the member talks, the microphone and what the speakers
// play (WASAPI loopback).
type devices struct {
	ctx *malgo.AllocatedContext
	spk *malgo.Device

	mu        sync.Mutex
	mic, loop *malgo.Device
	note      string // loopback did not open: no echo cancelling
}

// Devices lists the microphones and the speakers by name, Windows' default first.
func Devices() (mics, speakers []string, err error) {
	ctx, err := malgo.InitContext([]malgo.Backend{malgo.BackendWasapi}, malgo.ContextConfig{}, nil)
	if err != nil {
		return nil, nil, err
	}
	defer func() { ctx.Uninit(); ctx.Free() }()
	names := func(kind malgo.DeviceType) []string {
		infos, _ := ctx.Devices(kind)
		var out []string
		for _, d := range infos {
			if d.IsDefault != 0 {
				out = append([]string{d.Name()}, out...)
			} else {
				out = append(out, d.Name())
			}
		}
		return out
	}
	return names(malgo.Capture), names(malgo.Playback), nil
}

// openDevices opens the speakers; the microphone waits for setMic.
// backends are where the devices come from: Windows' own (WASAPI).
var backends = []malgo.Backend{malgo.BackendWasapi}

// UseNullAudio makes engines from now on play to, and record from, devices that are not there,
// at their pace: for tests, on machines without sound.
func UseNullAudio() { backends = []malgo.Backend{malgo.BackendNull} }

func openDevices(e *Engine) (*devices, error) {
	ctx, err := malgo.InitContext(backends, malgo.ContextConfig{}, nil)
	if err != nil {
		return nil, errors.New("打不开声音系统：" + err.Error())
	}
	d := &devices{ctx: ctx}
	spk, err := d.open(e, malgo.Playback, func(out, _ []byte, _ uint32) {
		if len(out) >= 4 {
			e.render(unsafe.Slice((*float32)(unsafe.Pointer(&out[0])), len(out)/4))
		}
	})
	if err != nil {
		d.close()
		return nil, errors.New("打不开扬声器：" + err.Error())
	}
	d.spk = spk
	return d, nil
}

// open opens a device of kind, with data its callback: the speakers in stereo float32, the
// microphone and the loopback in 16-bit mono.
func (d *devices) open(e *Engine, kind malgo.DeviceType, data malgo.DataProc) (*malgo.Device, error) {
	// find is the device named name, nil (the default) if there is none
	find := func(kind malgo.DeviceType, name string) unsafe.Pointer {
		if name == "" {
			return nil
		}
		infos, _ := d.ctx.Devices(kind)
		for _, info := range infos {
			if info.Name() == name {
				return info.ID.Pointer()
			}
		}
		return nil
	}
	cfg := malgo.DefaultDeviceConfig(kind)
	switch kind {
	case malgo.Capture:
		cfg.Capture.DeviceID = find(malgo.Capture, e.opts.Mic)
	case malgo.Playback:
		cfg.Playback.DeviceID = find(malgo.Playback, e.opts.Speaker)
	}
	// Loopback stays on the default device, which the stream plays on; with other speakers
	// chosen, they are most likely headphones, which do not echo.
	cfg.SampleRate = Rate
	cfg.PeriodSizeInMilliseconds = 10
	cfg.PerformanceProfile = malgo.LowLatency
	cfg.Capture.Format, cfg.Capture.Channels = malgo.FormatS16, 1
	cfg.Playback.Format, cfg.Playback.Channels = malgo.FormatF32, 2
	dev, err := malgo.InitDevice(d.ctx.Context, cfg, malgo.DeviceCallbacks{Data: data})
	if err != nil {
		return nil, err
	}
	if err := dev.Start(); err != nil {
		dev.Uninit()
		return nil, err
	}
	return dev, nil
}

// setMic opens the microphone and the loopback (on), or closes them.
func (d *devices) setMic(e *Engine, on bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !on {
		for _, dev := range []*malgo.Device{d.mic, d.loop} {
			if dev != nil {
				dev.Uninit()
			}
		}
		d.mic, d.loop, d.note = nil, nil, ""
		return nil
	}
	if d.mic != nil {
		return nil
	}
	mic, err := d.open(e, malgo.Capture, func(_, in []byte, _ uint32) { e.feedMic(in) })
	if err != nil {
		return errors.New("打不开麦克风：" + err.Error())
	}
	d.mic = mic
	if d.loop, err = d.open(e, malgo.Loopback, func(_, in []byte, _ uint32) { e.feedRef(in) }); err != nil {
		d.note = "录不到扬声器的声音，外放时别人可能听到回声，建议戴耳机"
	}
	return nil
}

func (d *devices) problem() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.note
}

func (d *devices) close() {
	d.setMic(nil, false)
	if d.spk != nil {
		d.spk.Uninit()
	}
	d.ctx.Uninit()
	d.ctx.Free()
}
