// Package voice is CoView's voice chat.
//
// Every member's CoView holds one WebRTC connection (Pion) to the room owner's, whose SFU passes
// each speaker's Opus packets on to everybody else, untouched: nobody decodes or mixes but the
// listeners. A listener's connection has one receiving track per slot (Slots of them), set up
// once when it joins, so people coming and going never renegotiate it; the room tells who
// speaks on which slot.
//
// The audio itself (Engine: the microphone cleaned by WebRTC's audio processing against what the
// speakers play, Opus, the devices) needs cgo. Without it the package still has the SFU and the
// connection, and Available reports false.
package voice

import "time"

// Rate is the sample rate everything runs at, FrameSamples one 10 ms frame of it and OpusFrame
// the 20 ms that one packet carries.
const (
	Rate         = 48000
	FrameSamples = Rate / 100
	OpusFrame    = Rate / 50
	packetTime   = 20 * time.Millisecond
)

// Port is the UDP port the owner's SFU takes every member's connection on.
const Port = 47901

// Slots is how many people can be in one room's voice at once.
const Slots = 16

// MusicSlot is the slot Dial's heard reports the room's music on, past the voice's.
const MusicSlot = Slots

// The room's music: stereo Opus at MusicBitrate, on a track of its own (micTrackID is the voice's).
const (
	MusicBitrate = 128000
	musicTrackID = "music"
	micTrackID   = "mic"
)

// NoiseLevel is how hard noise suppression works.
type NoiseLevel int

const (
	NoiseDefault NoiseLevel = iota
	NoiseLow
	NoiseModerate
	NoiseHigh
	NoiseVeryHigh
	NoiseOff NoiseLevel = -1
)
