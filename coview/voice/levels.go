package voice

// Levels are how loud each part of what the room sounds like plays here, 1 as it comes: the
// voice (on top of each member's own gain, SetGain), the room's music and the sound effects.
// Duck is what the music comes down to while someone else talks, 1 for never.
type Levels struct {
	Voice, Music, Effects float32
	Duck                  float32
}

// DefaultLevels plays everything as it comes and brings the music down to 30 % under speech.
var DefaultLevels = Levels{Voice: 1, Music: 1, Effects: 1, Duck: 0.3}

// A Source is music this member plays to the room: Rate stereo frames, interleaved (left,
// right) float32 samples in [-1, 1]. The engine reads it from the speakers' callback, so Read
// must not wait: it fills what it has and returns the frames it wrote, the rest is silence.
type Source interface {
	Read(buf []float32) int
}

// Duck timing: the music goes down in about 1/duckAttack s when someone starts talking, and comes
// back in about 1/duckRelease s once they stopped (heardHold later).
const (
	duckAttack  = 8.0
	duckRelease = 1.2
)

// duckToward moves the ducking gain g toward target over frames at Rate.
func duckToward(g, target float32, frames int) float32 {
	dt := float32(frames) / Rate
	switch {
	case g > target:
		return max(target, g-duckAttack*dt)
	case g < target:
		return min(target, g+duckRelease*dt)
	}
	return g
}
