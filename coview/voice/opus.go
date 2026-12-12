//go:build cgo

package voice

/*
#cgo pkg-config: opus
#include <opus.h>

static int set_int(OpusEncoder *e, int request, int v) { return opus_encoder_ctl(e, request, v); }
static void reset_encoder(OpusEncoder *e) { opus_encoder_ctl(e, OPUS_RESET_STATE); }
*/
import "C"

import (
	"errors"
	"unsafe"
)

// Encoder codes 20 ms frames as Opus: mono speech (NewEncoder) or stereo music
// (NewMusicEncoder). Not safe for concurrent use.
type Encoder struct {
	e  *C.OpusEncoder
	ch int
}

// NewEncoder makes an encoder at bitrate bits/s, with in-band FEC for loss of about lossPct %.
func NewEncoder(bitrate, lossPct int) (*Encoder, error) {
	return newEncoder(1, C.OPUS_APPLICATION_VOIP, C.OPUS_SIGNAL_VOICE, bitrate, lossPct)
}

// NewMusicEncoder makes an encoder of stereo music at bitrate bits/s, its frames interleaved
// (left, right), with in-band FEC for loss of about lossPct %.
func NewMusicEncoder(bitrate, lossPct int) (*Encoder, error) {
	return newEncoder(2, C.OPUS_APPLICATION_AUDIO, C.OPUS_SIGNAL_MUSIC, bitrate, lossPct)
}

func newEncoder(ch int, app, signal C.int, bitrate, lossPct int) (*Encoder, error) {
	var err C.int
	e := C.opus_encoder_create(C.opus_int32(Rate), C.int(ch), app, &err)
	if err != C.OPUS_OK {
		return nil, opusErr(err)
	}
	for _, s := range [][2]C.int{{C.OPUS_SET_BITRATE_REQUEST, C.int(bitrate)}, {C.OPUS_SET_INBAND_FEC_REQUEST, 1},
		{C.OPUS_SET_PACKET_LOSS_PERC_REQUEST, C.int(lossPct)}, {C.OPUS_SET_DTX_REQUEST, 0}, {C.OPUS_SET_SIGNAL_REQUEST, signal}} {
		if r := C.set_int(e, s[0], s[1]); r != C.OPUS_OK {
			C.opus_encoder_destroy(e)
			return nil, opusErr(r)
		}
	}
	return &Encoder{e, ch}, nil
}

// Encode codes one OpusFrame of samples (of each channel, interleaved) into a packet, written into buf.
func (e *Encoder) Encode(pcm []int16, buf []byte) ([]byte, error) {
	if len(pcm) != OpusFrame*e.ch {
		return nil, errors.New("voice: an Opus frame is 20 ms")
	}
	n := C.opus_encode(e.e, (*C.opus_int16)(unsafe.Pointer(&pcm[0])), C.int(OpusFrame), (*C.uchar)(unsafe.Pointer(&buf[0])), C.opus_int32(len(buf)))
	if n < 0 {
		return nil, opusErr(n)
	}
	return buf[:n], nil
}

// reset drops codec lookahead and in-band FEC from the previous talk burst.
func (e *Encoder) reset() { C.reset_encoder(e.e) }

func (e *Encoder) Close() {
	if e.e != nil {
		C.opus_encoder_destroy(e.e)
		e.e = nil
	}
}

// Decoder decodes one sender's Opus packets. Not safe for concurrent use.
type Decoder struct {
	d  *C.OpusDecoder
	ch int
}

// NewDecoder decodes mono, NewStereoDecoder stereo (interleaved).
func NewDecoder() (*Decoder, error)       { return newDecoder(1) }
func NewStereoDecoder() (*Decoder, error) { return newDecoder(2) }

func newDecoder(ch int) (*Decoder, error) {
	var err C.int
	d := C.opus_decoder_create(C.opus_int32(Rate), C.int(ch), &err)
	if err != C.OPUS_OK {
		return nil, opusErr(err)
	}
	return &Decoder{d, ch}, nil
}

// Decode decodes a packet into pcm (room for OpusFrame samples of each channel at least) and
// returns the samples, interleaved.
// A nil packet stands for one lost: Opus fills the gap. fec decodes the lost packet before
// packet from the FEC that packet carries, for the frame before it.
func (d *Decoder) Decode(packet []byte, pcm []int16, fec bool) ([]int16, error) {
	var data *C.uchar
	if len(packet) > 0 {
		data = (*C.uchar)(unsafe.Pointer(&packet[0]))
	}
	f := 0
	if fec {
		f = 1
	}
	n := C.opus_decode(d.d, data, C.opus_int32(len(packet)), (*C.opus_int16)(unsafe.Pointer(&pcm[0])), C.int(min(len(pcm)/d.ch, OpusFrame)), C.int(f))
	if n < 0 {
		return nil, opusErr(n)
	}
	return pcm[:int(n)*d.ch], nil
}

func (d *Decoder) Close() {
	if d.d != nil {
		C.opus_decoder_destroy(d.d)
		d.d = nil
	}
}

func opusErr(code C.int) error {
	return errors.New("voice: opus: " + C.GoString(C.opus_strerror(code)))
}
