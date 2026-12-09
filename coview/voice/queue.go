package voice

import (
	"encoding/binary"
	"sync"
	"time"
)

// queue is a FIFO of samples that an audio callback fills, bounded so that a stalled reader
// cannot grow it: the oldest samples go.
type queue struct {
	mu   sync.Mutex
	s    []int16
	max  int
	last time.Time // when samples last came
}

func newQueue(max int) *queue { return &queue{max: max} }

// pushBytes appends 16-bit little-endian samples.
func (q *queue) pushBytes(b []byte) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for i := 0; i+1 < len(b); i += 2 {
		q.s = append(q.s, int16(binary.LittleEndian.Uint16(b[i:])))
	}
	q.trim()
}

func (q *queue) push(s []int16) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.s = append(q.s, s...)
	q.trim()
}

func (q *queue) trim() {
	if over := len(q.s) - q.max; over > 0 {
		q.s = append(q.s[:0], q.s[over:]...)
	}
	q.last = time.Now()
}

// pop takes len(out) samples into out if there are that many.
func (q *queue) pop(out []int16) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.s) < len(out) {
		return false
	}
	copy(out, q.s)
	q.s = append(q.s[:0], q.s[len(out):]...)
	return true
}

// idle reports whether nothing came for d.
func (q *queue) idle(d time.Duration) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return time.Since(q.last) > d
}

// fqueue is a FIFO of float32 samples, bounded like queue: the music on its way to the encoder.
type fqueue struct {
	mu  sync.Mutex
	s   []float32
	max int
}

func newFQueue(max int) *fqueue { return &fqueue{max: max} }

func (q *fqueue) push(s []float32) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.s = append(q.s, s...)
	if over := len(q.s) - q.max; over > 0 {
		q.s = append(q.s[:0], q.s[over:]...)
	}
}

// pop takes len(out) samples into out if there are that many.
func (q *fqueue) pop(out []float32) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.s) < len(out) {
		return false
	}
	copy(out, q.s)
	q.s = append(q.s[:0], q.s[len(out):]...)
	return true
}
