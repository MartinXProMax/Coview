//go:build !cgo

package voice

import "errors"

// Available reports whether this build can talk: not without cgo.
func Available() bool { return false }

type Options struct {
	Noise        NoiseLevel
	PushToTalk   bool
	Mic, Speaker string
}

// Devices lists no devices: this build has no audio.
func Devices() (mics, speakers []string, err error) { return nil, nil, nil }

type Status struct {
	Connected bool
	Speaking  bool
	Heard     [Slots]bool
	Note      string
}

// Engine is a stand-in: this build has no audio.
type Engine struct{}

func Start(Signal, Options) (*Engine, error) {
	return nil, errors.New("这个版本的 CoView 没有语音（编译时没开 cgo）")
}

func (*Engine) SetMuted(bool)        {}
func (*Engine) SetPushToTalk(bool)   {}
func (*Engine) SetTalking(bool)      {}
func (*Engine) SetGain(int, float32) {}
func (*Engine) Slot() int            { return -1 }
func (*Engine) Status() Status       { return Status{} }
func (*Engine) Close()               {}
