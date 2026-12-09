package voice

// What a jitter buffer says to play for the next 20 ms.
type playKind int

const (
	playNothing playKind = iota // the speaker is quiet
	playPacket                  // decode the packet
	playFEC                     // the packet is lost: decode it from the FEC in the one after
	playLoss                    // the packet is lost: let the decoder fill in
)

const (
	jitterCap = 64 // packets held at most: 1.28 s
	jitterMin = 2  // packets held before a talk spurt starts playing, at least: 40 ms
	jitterMax = 8  // ... at most, after packets came late: 160 ms
	// Music waits longer: a gap is heard more in a song than in speech, and nobody answers it.
	musicJitterMin = 5   // 100 ms
	musicJitterMax = 15  // 300 ms
	jitterConceal  = 3   // packets in a row filled in before the speaker counts as quiet again
	jitterRelax    = 500 // packets played without one coming late before the wait shortens
)

// jitter holds one speaker's packets until they are due, and says what to play every 20 ms. It
// waits for target packets before it starts, more after packets came too late, fewer as time
// passes without that, and drops packets when it holds too many (the speaker's clock runs fast,
// or a burst came in). Not safe for concurrent use.
type jitter struct {
	buf     [jitterCap][]byte
	has     [jitterCap]bool
	seqs    [jitterCap]uint16
	held    int
	next    uint16 // the sequence number due
	playing bool
	target  int
	misses  int // packets filled in a row
	calm    int // packets played since one came late

	late, lost, dropped int // counts, for stats

	lo, hi int // the least and the most packets it waits for: jitterMin and jitterMax for speech
}

func newJitter() *jitter { return &jitter{target: jitterMin, lo: jitterMin, hi: jitterMax} }

// newMusicJitter is a jitter buffer for the room's music, which waits longer.
func newMusicJitter() *jitter {
	return &jitter{target: musicJitterMin, lo: musicJitterMin, hi: musicJitterMax}
}

// push takes a packet that came. payload is kept, so the caller must not reuse it.
func (j *jitter) push(seq uint16, payload []byte) {
	if j.held == 0 && !j.playing {
		j.next = seq
	}
	d := int16(seq - j.next)
	switch {
	case d < 0 && d > -jitterCap: // its turn is past
		j.late++
		j.calm = 0
		if j.playing {
			j.target = min(j.target+1, j.hi)
		} else if j.held > 0 { // a talk spurt still waiting to start: an earlier packet
			j.next = seq
			break
		}
		return
	case d < 0 || d >= jitterCap: // a new stream (the speaker reconnected) or a long gap
		j.reset()
		j.next = seq
	}
	i := seq % jitterCap
	if j.has[i] && j.seqs[i] == seq {
		return // a duplicate
	}
	if !j.has[i] {
		j.held++
	}
	j.buf[i], j.has[i], j.seqs[i] = payload, true, seq
}

func (j *jitter) reset() {
	clear(j.buf[:])
	clear(j.has[:])
	j.held, j.playing, j.misses = 0, false, 0
}

// take removes and returns the packet seq, if held.
func (j *jitter) take(seq uint16) ([]byte, bool) {
	i := seq % jitterCap
	if !j.has[i] || j.seqs[i] != seq {
		return nil, false
	}
	p := j.buf[i]
	j.buf[i], j.has[i] = nil, false
	j.held--
	return p, true
}

func (j *jitter) peek(seq uint16) ([]byte, bool) {
	i := seq % jitterCap
	if !j.has[i] || j.seqs[i] != seq {
		return nil, false
	}
	return j.buf[i], true
}

// pop says what to play for the next 20 ms, and the packet to decode it from.
func (j *jitter) pop() (playKind, []byte) {
	if !j.playing {
		if j.held < j.target {
			return playNothing, nil
		}
		j.playing = true
	}
	for j.held > j.target+j.lo { // too far behind: catch up
		if _, ok := j.take(j.next); ok {
			j.dropped++
		}
		j.next++
	}
	if j.calm++; j.calm >= jitterRelax && j.target > j.lo {
		j.target--
		j.calm = 0
	}
	seq := j.next
	if p, ok := j.take(seq); ok {
		j.next++
		j.misses = 0
		return playPacket, p
	}
	if j.held == 0 {
		// nothing more came: the end of a talk spurt, or a gap
		if j.misses++; j.misses > jitterConceal {
			j.playing, j.misses = false, 0
			return playNothing, nil
		}
		j.next++
		return playLoss, nil
	}
	j.next++
	j.lost++
	j.misses++
	if p, ok := j.peek(seq + 1); ok {
		return playFEC, p
	}
	return playLoss, nil
}
