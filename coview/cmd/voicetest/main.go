//go:build cgo

// voicetest checks CoView's voice chain on a real PC before it goes into CoView: the
// microphone, cleaned by WebRTC's audio processing against what the speakers play (WASAPI
// loopback, so a video playing in another program counts too), then coded with Opus, sent
// through a Pion WebRTC connection to itself, decoded and played.
//
// It walks through three steps and leaves what it heard, and a summary, in a folder next to it:
//
//	voicetest.exe
package main

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/gen2brain/malgo"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"

	"coview/voice"
)

func main() {
	if err := run(); err != nil {
		fmt.Println("\n出错了：", err)
	}
	fmt.Println("\n按 Enter 关闭。")
	bufio.NewReader(os.Stdin).ReadString('\n')
}

// queue is a FIFO of samples fed by an audio callback, bounded so a stalled reader cannot grow it.
type queue struct {
	mu   sync.Mutex
	s    []int16
	max  int
	last time.Time // when samples last came
}

func (q *queue) push(b []byte) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for i := 0; i+1 < len(b); i += 2 {
		q.s = append(q.s, int16(binary.LittleEndian.Uint16(b[i:])))
	}
	if over := len(q.s) - q.max; over > 0 {
		q.s = q.s[over:]
	}
	q.last = time.Now()
}

func (q *queue) pushSamples(s []int16) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.s = append(q.s, s...)
	if over := len(q.s) - q.max; over > 0 {
		q.s = q.s[over:]
	}
	q.last = time.Now()
}

// pop takes n samples into out if there are that many.
func (q *queue) pop(out []int16) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.s) < len(out) {
		return false
	}
	copy(out, q.s)
	q.s = q.s[len(out):]
	return true
}

func (q *queue) len() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.s)
}

func (q *queue) idle(d time.Duration) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return time.Since(q.last) > d
}

// fill writes samples into a playback buffer, silence where there are none.
func (q *queue) fill(out []byte) {
	q.mu.Lock()
	defer q.mu.Unlock()
	n := min(len(out)/2, len(q.s))
	for i := range n {
		binary.LittleEndian.PutUint16(out[2*i:], uint16(q.s[i]))
	}
	clear(out[2*n:])
	q.s = q.s[n:]
}

type chain struct {
	apm            *voice.APM
	mic, ref, play *queue
	raw, clean     []int16 // what the step recorded
	refRec         []int16
	recording      bool
	onClean        func(frame []int16) // the step's use of each clean frame
	mu             sync.Mutex
	renders, zeros int
}

func run() error {
	fmt.Println("CoView 语音验证工具")
	fmt.Println("====================")
	dir := filepath.Join(filepath.Dir(exe()), "voicetest-"+time.Now().Format("0102-150405"))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	var log strings.Builder
	say := func(format string, args ...any) {
		s := fmt.Sprintf(format, args...)
		fmt.Println(s)
		log.WriteString(s + "\n")
	}
	defer func() { os.WriteFile(filepath.Join(dir, "summary.txt"), []byte(log.String()), 0o644) }()

	apm, err := voice.NewAPM(voice.NoiseHigh, true)
	if err != nil {
		return err
	}
	defer apm.Close()
	c := &chain{apm: apm, mic: &queue{max: voice.Rate}, ref: &queue{max: voice.Rate / 5}, play: &queue{max: voice.Rate / 2}}

	ctx, err := malgo.InitContext([]malgo.Backend{malgo.BackendWasapi}, malgo.ContextConfig{}, nil)
	if err != nil {
		return fmt.Errorf("打不开声音系统：%w", err)
	}
	defer func() { ctx.Uninit(); ctx.Free() }()
	open := func(kind malgo.DeviceType, data malgo.DataProc) (*malgo.Device, error) {
		cfg := malgo.DefaultDeviceConfig(kind)
		cfg.SampleRate = voice.Rate
		cfg.PeriodSizeInMilliseconds = 10
		cfg.PerformanceProfile = malgo.LowLatency
		cfg.Capture.Format, cfg.Capture.Channels = malgo.FormatS16, 1
		cfg.Playback.Format, cfg.Playback.Channels = malgo.FormatS16, 1
		d, err := malgo.InitDevice(ctx.Context, cfg, malgo.DeviceCallbacks{Data: data})
		if err != nil {
			return nil, err
		}
		return d, d.Start()
	}
	mic, err := open(malgo.Capture, func(_, in []byte, _ uint32) { c.mic.push(in) })
	if err != nil {
		return fmt.Errorf("打不开麦克风：%w", err)
	}
	defer mic.Uninit()
	loop, err := open(malgo.Loopback, func(_, in []byte, _ uint32) { c.ref.push(in) })
	if err != nil {
		return fmt.Errorf("录不到扬声器的声音（loopback）：%w", err)
	}
	defer loop.Uninit()
	spk, err := open(malgo.Playback, func(out, _ []byte, _ uint32) { c.play.fill(out) })
	if err != nil {
		return fmt.Errorf("打不开扬声器：%w", err)
	}
	defer spk.Uninit()
	say("麦克风、扬声器和扬声器回放都打开了（48 kHz）。")

	stop := make(chan struct{})
	defer close(stop)
	go c.process(stop)

	in := bufio.NewReader(os.Stdin)
	wait := func(text string) {
		fmt.Print("\n" + text + "\n准备好了按 Enter 开始。")
		in.ReadString('\n')
	}
	step := func(name string, seconds int) (raw, clean, ref []int16) {
		c.mu.Lock()
		c.raw, c.clean, c.refRec, c.recording = nil, nil, nil, true
		c.mu.Unlock()
		for s := seconds; s > 0; s-- {
			fmt.Printf("\r  %s：还剩 %2d 秒", name, s)
			time.Sleep(time.Second)
		}
		fmt.Printf("\r  %s：好了            \n", name)
		c.mu.Lock()
		defer c.mu.Unlock()
		c.recording = false
		return c.raw, c.clean, c.refRec
	}

	// 1: echo only
	wait("第 1 步（15 秒）：用外放（不是耳机）播放一段视频或音乐，音量调到平时看片的大小。这一步不要说话。")
	raw1, clean1, ref1 := step("第 1 步", 15)
	writeWAV(filepath.Join(dir, "1-mic.wav"), raw1)
	writeWAV(filepath.Join(dir, "1-sent.wav"), clean1)
	writeWAV(filepath.Join(dir, "1-speakers.wav"), ref1)
	// the first seconds the canceller is still learning the room
	cut := level(skip(raw1, 5)) - level(skip(clean1, 5))
	say("第 1 步：扬声器 %.0f dB，麦克风 %.0f dB，处理后 %.0f dB。后 10 秒里外放的声音被压低了 %.0f dB（20 dB 以上就基本听不到）。",
		level(skip(ref1, 5)), level(skip(raw1, 5)), level(skip(clean1, 5)), cut)
	if level(skip(ref1, 5)) < 30 {
		say("  注意：几乎没录到扬声器在放的声音，回声消除没东西可学。确认视频在用默认的播放设备外放。")
	}

	// 2: talking over it
	wait("第 2 步（15 秒）：视频继续外放，同时正常说话，比如从 1 数到 20。")
	raw2, clean2, ref2 := step("第 2 步", 15)
	writeWAV(filepath.Join(dir, "2-mic.wav"), raw2)
	writeWAV(filepath.Join(dir, "2-sent.wav"), clean2)
	writeWAV(filepath.Join(dir, "2-speakers.wav"), ref2)
	say("第 2 步：麦克风 %.0f dB，处理后 %.0f dB。2-sent.wav 就是别人会听到的：应该只有你的声音。", level(raw2), level(clean2))

	// 3: round trip through Opus and WebRTC
	wait("第 3 步（20 秒）：你的声音会经过 Opus 编码和一条 WebRTC 连接，再从扬声器放出来。说几句话听听。\n外放也行（回声消除会把它消掉，不会啸叫），戴耳机听得更清楚。这一步可以把视频暂停。")
	stats, err := c.roundTrip(func() { step("第 3 步", 20) })
	if err != nil {
		return fmt.Errorf("第 3 步：%w", err)
	}
	say("第 3 步：发了 %d 个包，收到 %d 个，平均 %.0f 字节/包（约 %.0f kbps）。编码 + 连接 + 解码平均 %.1f ms，播放缓冲约 %.0f ms。",
		stats.sent, stats.got, stats.bytes/float64(max(1, stats.sent)), stats.bytes*8/1000/20, stats.ms, stats.buffered)

	st := apm.Stats()
	say("回声消除自己的估计：回声延迟 %d ms，消除量 %.1f dB。", st.DelayMs, st.ERLE)
	c.mu.Lock()
	say("参考信号：%d 帧来自扬声器回放，%d 帧补的静音。", c.renders, c.zeros)
	c.mu.Unlock()
	say("\n结果在：%s", dir)
	say("把整个文件夹留着就好，Claude 会去读。")
	return nil
}

// process cleans the microphone 10 ms at a time against what the speakers played meanwhile.
func (c *chain) process(stop chan struct{}) {
	frame, ref := make([]int16, voice.FrameSamples), make([]int16, voice.FrameSamples)
	silence := make([]int16, voice.FrameSamples)
	for {
		select {
		case <-stop:
			return
		default:
		}
		if !c.mic.pop(frame) {
			time.Sleep(2 * time.Millisecond)
			continue
		}
		raw := append([]int16(nil), frame...)
		rendered := false
		for c.ref.pop(ref) {
			c.apm.Render(ref)
			rendered = true
			c.mu.Lock()
			c.renders++
			if c.recording {
				c.refRec = append(c.refRec, ref...)
			}
			c.mu.Unlock()
		}
		if !rendered && c.ref.idle(30*time.Millisecond) { // nothing plays: Windows sends no loopback
			c.apm.Render(silence)
			c.mu.Lock()
			c.zeros++
			if c.recording {
				c.refRec = append(c.refRec, silence...)
			}
			c.mu.Unlock()
		}
		c.apm.Capture(frame, 0)
		c.mu.Lock()
		if c.recording {
			c.raw = append(c.raw, raw...)
			c.clean = append(c.clean, frame...)
		}
		f := c.onClean
		c.mu.Unlock()
		if f != nil {
			f(frame)
		}
	}
}

type tripStats struct {
	sent, got int
	bytes, ms float64
	buffered  float64
}

// roundTrip sends the clean microphone through Opus and a WebRTC connection to itself, and plays
// what arrives, while during runs.
func (c *chain) roundTrip(during func()) (tripStats, error) {
	var st tripStats
	m := &webrtc.MediaEngine{}
	if err := m.RegisterDefaultCodecs(); err != nil {
		return st, err
	}
	var se webrtc.SettingEngine
	se.SetIncludeLoopbackCandidate(true)
	api := webrtc.NewAPI(webrtc.WithMediaEngine(m), webrtc.WithSettingEngine(se))
	a, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return st, err
	}
	defer a.Close()
	b, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return st, err
	}
	defer b.Close()
	track, err := webrtc.NewTrackLocalStaticSample(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2}, "voice", "coview")
	if err != nil {
		return st, err
	}
	if _, err := a.AddTrack(track); err != nil {
		return st, err
	}

	var mu sync.Mutex
	var sentAt []time.Time
	var total time.Duration
	connected := make(chan struct{})
	var once sync.Once
	a.OnConnectionStateChange(func(s webrtc.PeerConnectionState) {
		if s == webrtc.PeerConnectionStateConnected {
			once.Do(func() { close(connected) })
		}
	})
	b.OnTrack(func(t *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		dec, err := voice.NewDecoder()
		if err != nil {
			return
		}
		defer dec.Close()
		pcm := make([]int16, voice.OpusFrame)
		for {
			pkt, _, err := t.ReadRTP()
			if err != nil {
				return
			}
			out, err := dec.Decode(pkt.Payload, pcm, false)
			mu.Lock()
			if len(sentAt) > 0 {
				total += time.Since(sentAt[0])
				sentAt = sentAt[1:]
			}
			st.got++
			mu.Unlock()
			if err == nil {
				c.play.pushSamples(out)
			}
		}
	})

	offer, err := a.CreateOffer(nil)
	if err != nil {
		return st, err
	}
	g := webrtc.GatheringCompletePromise(a)
	a.SetLocalDescription(offer)
	<-g
	if err := b.SetRemoteDescription(*a.LocalDescription()); err != nil {
		return st, err
	}
	answer, err := b.CreateAnswer(nil)
	if err != nil {
		return st, err
	}
	g = webrtc.GatheringCompletePromise(b)
	b.SetLocalDescription(answer)
	<-g
	if err := a.SetRemoteDescription(*b.LocalDescription()); err != nil {
		return st, err
	}
	select {
	case <-connected:
	case <-time.After(10 * time.Second):
		return st, fmt.Errorf("WebRTC 连接 10 秒没连上")
	}

	enc, err := voice.NewEncoder(32000, 10)
	if err != nil {
		return st, err
	}
	defer enc.Close()
	half := make([]int16, 0, voice.OpusFrame)
	buf := make([]byte, 1500)
	var bufSum, bufN float64
	c.mu.Lock()
	c.onClean = func(frame []int16) {
		half = append(half, frame...)
		if len(half) < voice.OpusFrame {
			return
		}
		pkt, err := enc.Encode(half, buf)
		half = half[:0]
		if err != nil {
			return
		}
		mu.Lock()
		sentAt = append(sentAt, time.Now())
		st.sent++
		st.bytes += float64(len(pkt))
		mu.Unlock()
		track.WriteSample(media.Sample{Data: append([]byte(nil), pkt...), Duration: 20 * time.Millisecond})
		bufSum += float64(c.play.len()) * 1000 / voice.Rate
		bufN++
	}
	c.mu.Unlock()
	during()
	c.mu.Lock()
	c.onClean = nil
	c.mu.Unlock()
	mu.Lock()
	defer mu.Unlock()
	if st.got > 0 {
		st.ms = float64(total.Microseconds()) / 1000 / float64(st.got)
	}
	if bufN > 0 {
		st.buffered = bufSum / bufN
	}
	return st, nil
}

func skip(x []int16, seconds int) []int16 { return x[min(len(x), seconds*voice.Rate):] }

// level is the loudness of x in dB over one step of 16-bit audio, 0 for silence.
func level(x []int16) float64 {
	if len(x) == 0 {
		return 0
	}
	var e float64
	for _, v := range x {
		e += float64(v) * float64(v)
	}
	return 10 * math.Log10(e/float64(len(x))+1)
}

func writeWAV(path string, s []int16) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return wav(f, s)
}

func wav(w io.Writer, s []int16) error {
	n := uint32(len(s) * 2)
	h := make([]byte, 44)
	copy(h, "RIFF")
	binary.LittleEndian.PutUint32(h[4:], 36+n)
	copy(h[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(h[16:], 16)
	binary.LittleEndian.PutUint16(h[20:], 1)
	binary.LittleEndian.PutUint16(h[22:], 1)
	binary.LittleEndian.PutUint32(h[24:], voice.Rate)
	binary.LittleEndian.PutUint32(h[28:], voice.Rate*2)
	binary.LittleEndian.PutUint16(h[32:], 2)
	binary.LittleEndian.PutUint16(h[34:], 16)
	copy(h[36:], "data")
	binary.LittleEndian.PutUint32(h[40:], n)
	if _, err := w.Write(h); err != nil {
		return err
	}
	return binary.Write(w, binary.LittleEndian, s)
}

func exe() string {
	p, err := os.Executable()
	if err != nil {
		return "."
	}
	return p
}
