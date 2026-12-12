//go:build !cgo

package voice

import "errors"

// Available reports whether this build can talk: not without cgo.
func Available() bool { return false }

type Options struct {
	Noise              NoiseLevel
	PushToTalk         bool
	Mic, Speaker       string
	Talk, Music, Muted bool
}

// UseNullAudio does nothing: this build has no audio.
func UseNullAudio() {}

// Devices lists no devices: this build has no audio.
func Devices() (mics, speakers []string, err error) { return nil, nil, nil }

type Status struct {
	Connected bool
	Speaking  bool
	Heard     [Slots]bool
	Music     bool
	Effects   int
	Note      string
}

// Engine is a stand-in: this build has no audio.
type Engine struct{}

func Start(Signal, Options) (*Engine, error) {
	return nil, errors.New("这个版本的 CoView 没有语音（编译时没开 cgo）")
}

func (*Engine) SetMuted(bool)          {}
func (*Engine) SetPushToTalk(bool)     {}
func (*Engine) SetTalking(bool)        {}
func (*Engine) SetTalk(bool) error     { return nil }
func (*Engine) Talking() bool          { return false }
func (*Engine) SetGain(int, float32)   {}
func (*Engine) SetLevels(Levels)       {}
func (*Engine) SetSource(Source, bool) {}
func (*Engine) PlayEffect([]float32)   {}
func (*Engine) StopEffects()           {}
func (*Engine) DuckGain() float32      { return 1 }
func (*Engine) Slot() int              { return -1 }
func (*Engine) Status() Status         { return Status{} }
func (*Engine) Close()                 {}
