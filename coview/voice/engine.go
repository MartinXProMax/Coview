//go:build cgo

package voice

import (
	"encoding/binary"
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

// Options are how the engine talks.
type Options struct {
	Noise NoiseLevel // noise suppression; NoiseHigh is the default
	// PushToTalk sends only while SetTalking(true); otherwise speech is detected. SetPushToTalk changes it.
	PushToTalk bool
	// Mic and Speaker name the devices (as Devices lists them); "" or one gone is Windows' default.
	Mic, Speaker string
}

// Status is how the engine is doing, for the page.
type Status struct {
	Connected bool        // the connection to the room is up
	Speaking  bool        // this member's microphone is being sent
	Heard     [Slots]bool // someone on that slot is audible right now
	Note      string      // a problem the user should know of, "" if none
}

const (
	sendBitrate = 32000
	sendLossPct = 10
	hangover    = 15  // packets sent on after speech stops: 300 ms
	quietLevel  = 300 // RMS under which a frame is not speech, whatever the detector says (about -40 dBFS)
	heardLevel  = 300 // RMS of a decoded frame that counts as someone speaking
	heardHold   = 250 * time.Millisecond
	redialAfter = 2 * time.Second
)

// Engine is a member's voice: the microphone, cleaned and sent to the room, and everybody else
// heard and mixed to the speakers.
type Engine struct {
	signal Signal
	opts   Options

	apm      *APM
	enc      *Encoder
	mic, ref *queue
	micReady chan struct{}
	players  [Slots]*player

	muted, talking atomic.Bool
	pushToTalk     atomic.Bool
	speaking       atomic.Int64 // when this member's sound was last sent, Unix ms

	mu     sync.Mutex
	conn   *Conn
	slot   int
	note   string
	closed bool
	stop   chan struct{}
	done   sync.WaitGroup
	dev    *devices // nil when driven by a test
}

// player plays one slot: its packets, decoded and waiting to be mixed.
type player struct {
	mu   sync.Mutex
	jit  *jitter
	dec  *Decoder
	pcm  []int16
	buf  []int16
	gain atomic.Uint32 // float32 bits
	last atomic.Int64  // when it was last audible, Unix ms
}

// Start opens the default microphone and speakers and connects to the room through signal.
// The connection comes up in the background; Status tells when, and the engine reconnects by
// itself if it breaks.
func Start(signal Signal, o Options) (*Engine, error) {
	e, err := newEngine(signal, o)
	if err != nil {
		return nil, err
	}
	if e.dev, err = openDevices(e); err != nil {
		e.free()
		return nil, err
	}
	e.run()
	return e, nil
}

func newEngine(signal Signal, o Options) (*Engine, error) {
	if o.Noise == 0 {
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
		micReady: make(chan struct{}, 1), stop: make(chan struct{}), slot: -1}
	e.pushToTalk.Store(o.PushToTalk)
	for i := range e.players {
		p := &player{jit: newJitter(), buf: make([]int16, OpusFrame)}
		p.gain.Store(math.Float32bits(1))
		if p.dec, err = NewDecoder(); err != nil {
			e.free()
			return nil, err
		}
		e.players[i] = p
	}
	return e, nil
}

// run starts sending and keeping connected.
func (e *Engine) run() {
	e.done.Add(2)
	go e.process()
	go e.keepConnected()
}

// keepConnected dials the room, and again whenever the connection breaks, until Close.
func (e *Engine) keepConnected() {
	defer e.done.Done()
	broke := make(chan struct{}, 1)
	for {
		c, slot, err := Dial(e.signal, e.heard, func() {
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

// heard takes a packet from slot.
func (e *Engine) heard(slot int, p *rtp.Packet) {
	if slot < 0 || slot >= Slots {
		return
	}
	pl := e.players[slot]
	pl.mu.Lock()
	pl.jit.push(p.SequenceNumber, p.Payload)
	pl.mu.Unlock()
}

// feedMic and feedRef take what the microphone heard and what the speakers played, as 16-bit
// mono samples (from the devices, or a test).
func (e *Engine) feedMic(b []byte) {
	e.mic.pushBytes(b)
	select {
	case e.micReady <- struct{}{}:
	default:
	}
}

func (e *Engine) feedRef(b []byte) { e.ref.pushBytes(b) }

// process cleans the microphone 10 ms at a time against what the speakers played meanwhile,
// codes it 20 ms at a time and sends what is speech.
func (e *Engine) process() {
	defer e.done.Done()
	frame, ref, silence := make([]int16, FrameSamples), make([]int16, FrameSamples), make([]int16, FrameSamples)
	pcm := make([]int16, 0, OpusFrame)
	buf, prev := make([]byte, 1500), make([]byte, 0, 1500)
	var ts uint32
	var left int // packets still to send after speech stopped
	voiced := false
	for {
		select {
		case <-e.stop:
			return
		case <-e.micReady:
		}
		for e.mic.pop(frame) {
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
			talk := voiced
			if e.pushToTalk.Load() {
				talk = e.talking.Load()
			}
			voiced = false
			if e.muted.Load() {
				talk, left = false, 0
			}
			start := false
			switch {
			case talk:
				start = left == 0
				left = hangover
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

// mix fills out (16-bit mono) with everybody heard, each at its gain.
func (e *Engine) mix(out []byte) {
	n := len(out) / 2
	sum := make([]int32, n) // shortcut: an allocation per callback; fine at 100 a second
	now := time.Now().UnixMilli()
	for _, p := range e.players {
		s := p.fill(n)
		if s == nil {
			continue
		}
		if rms(s) > heardLevel {
			p.last.Store(now)
		}
		g := math.Float32frombits(p.gain.Load())
		for i, v := range s {
			sum[i] += int32(float32(v) * g)
		}
	}
	for i, v := range sum {
		binary.LittleEndian.PutUint16(out[2*i:], uint16(int16(max(-32768, min(32767, v)))))
	}
}

// fill returns the next n samples of the slot, nil while it is quiet.
func (p *player) fill(n int) []int16 {
	p.mu.Lock()
	defer p.mu.Unlock()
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
			s = p.buf[:OpusFrame]
			clear(s)
		}
		p.pcm = append(p.pcm, s...)
	}
	out := append([]int16(nil), p.pcm[:n]...)
	p.pcm = append(p.pcm[:0], p.pcm[n:]...)
	return out
}

func rms(s []int16) float64 {
	var e float64
	for _, v := range s {
		e += float64(v) * float64(v)
	}
	return math.Sqrt(e / float64(max(1, len(s))))
}

// SetMuted stops (or resumes) sending the microphone.
func (e *Engine) SetMuted(m bool) { e.muted.Store(m) }

// SetTalking is the push-to-talk key, with Options.PushToTalk.
func (e *Engine) SetTalking(t bool) { e.talking.Store(t) }

// SetPushToTalk switches between push-to-talk and speech detection.
func (e *Engine) SetPushToTalk(on bool) { e.pushToTalk.Store(on) }

// SetGain sets how loud slot plays, 1 as it came.
func (e *Engine) SetGain(slot int, g float32) {
	if slot >= 0 && slot < Slots {
		e.players[slot].gain.Store(math.Float32bits(g))
	}
}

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
	if e.dev != nil && e.dev.note != "" && st.Note == "" {
		st.Note = e.dev.note
	}
	now := time.Now().UnixMilli()
	st.Speaking = now-e.speaking.Load() < heardHold.Milliseconds()
	for i, p := range e.players {
		st.Heard[i] = now-p.last.Load() < heardHold.Milliseconds()
	}
	return st
}

// Close hangs up and lets go of the devices.
func (e *Engine) Close() {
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
	for _, p := range e.players {
		if p != nil {
			p.dec.Close()
		}
	}
	e.enc.Close()
	e.apm.Close()
}

// devices are the microphone, the speakers and what the speakers play (WASAPI loopback).
type devices struct {
	ctx            *malgo.AllocatedContext
	mic, loop, spk *malgo.Device
	note           string // loopback did not open: no echo cancelling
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

func openDevices(e *Engine) (*devices, error) {
	ctx, err := malgo.InitContext([]malgo.Backend{malgo.BackendWasapi}, malgo.ContextConfig{}, nil)
	if err != nil {
		return nil, errors.New("打不开声音系统：" + err.Error())
	}
	d := &devices{ctx: ctx}
	// find is the device named name, nil (the default) if there is none
	find := func(kind malgo.DeviceType, name string) unsafe.Pointer {
		if name == "" {
			return nil
		}
		infos, _ := ctx.Devices(kind)
		for _, info := range infos {
			if info.Name() == name {
				return info.ID.Pointer()
			}
		}
		return nil
	}
	open := func(kind malgo.DeviceType, data malgo.DataProc) (*malgo.Device, error) {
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
		cfg.Playback.Format, cfg.Playback.Channels = malgo.FormatS16, 1
		dev, err := malgo.InitDevice(ctx.Context, cfg, malgo.DeviceCallbacks{Data: data})
		if err != nil {
			return nil, err
		}
		if err := dev.Start(); err != nil {
			dev.Uninit()
			return nil, err
		}
		return dev, nil
	}
	if d.mic, err = open(malgo.Capture, func(_, in []byte, _ uint32) { e.feedMic(in) }); err != nil {
		d.close()
		return nil, errors.New("打不开麦克风：" + err.Error())
	}
	if d.spk, err = open(malgo.Playback, func(out, _ []byte, _ uint32) { e.mix(out) }); err != nil {
		d.close()
		return nil, errors.New("打不开扬声器：" + err.Error())
	}
	if d.loop, err = open(malgo.Loopback, func(_, in []byte, _ uint32) { e.feedRef(in) }); err != nil {
		d.note = "录不到扬声器的声音，外放时别人可能听到回声，建议戴耳机"
	}
	return d, nil
}

func (d *devices) close() {
	for _, dev := range []*malgo.Device{d.mic, d.loop, d.spk} {
		if dev != nil {
			dev.Uninit()
		}
	}
	d.ctx.Uninit()
	d.ctx.Free()
}
