//go:build cgo

package voice

/*
#cgo pkg-config: webrtc-audio-processing-1
// GNU C++17: the library's flags undefine __STRICT_ANSI__ on Windows, and GCC 14 and later's
// <limits> then needs GNU numeric literals (1.0Q)
#cgo CXXFLAGS: -std=gnu++17
#cgo windows LDFLAGS: -static
#include <stdlib.h>
#include "apm.h"
*/
import "C"

import (
	"errors"
	"strconv"
	"unsafe"
)

// APM cleans the microphone: it cancels what the speakers play (Render) out of what the
// microphone hears (Capture), suppresses noise and evens the level. Not safe for concurrent use.
type APM struct{ p *C.coview_apm }

func NewAPM(noise NoiseLevel, agc bool) (*APM, error) {
	a := 0
	if agc {
		a = 1
	}
	p := C.coview_apm_new(C.int(Rate), C.int(max(0, noise)), C.int(a))
	if p == nil {
		return nil, errors.New("voice: audio processing did not start")
	}
	return &APM{p}, nil
}

func (a *APM) Close() {
	if a.p != nil {
		C.coview_apm_free(a.p)
		a.p = nil
	}
}

// Render gives it a 10 ms frame (FrameSamples) of what the speakers play.
func (a *APM) Render(frame []int16) error {
	if len(frame) != FrameSamples {
		return errors.New("voice: a render frame is 10 ms")
	}
	return apmErr(C.coview_apm_render(a.p, (*C.int16_t)(unsafe.Pointer(&frame[0]))))
}

// Capture cleans a 10 ms frame of the microphone in place. delayMs is the render-to-capture
// delay the caller knows of, 0 if none: the canceller finds it on its own.
func (a *APM) Capture(frame []int16, delayMs int) error {
	if len(frame) != FrameSamples {
		return errors.New("voice: a capture frame is 10 ms")
	}
	return apmErr(C.coview_apm_capture(a.p, (*C.int16_t)(unsafe.Pointer(&frame[0])), C.int(delayMs)))
}

// Stats is how the processing goes; a field is -1 while unknown.
type Stats struct {
	Voice   int     // the last frame held speech: 1, 0
	ERLE    float64 // how much echo the canceller removes, dB
	DelayMs int     // the echo delay it found
	Echo    float64 // how likely echo is left, 0-1
}

func (a *APM) Stats() Stats {
	s := C.coview_apm_get_stats(a.p)
	return Stats{Voice: int(s.voice), ERLE: float64(s.erle), DelayMs: int(s.delay_ms), Echo: float64(s.echo)}
}

func apmErr(code C.int) error {
	if code != 0 {
		return errors.New("voice: audio processing failed, code " + strconv.Itoa(int(code)))
	}
	return nil
}
