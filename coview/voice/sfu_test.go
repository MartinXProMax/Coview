package voice

import (
	"sync"
	"testing"
	"time"

	"github.com/pion/rtp"
)

type heardLog struct {
	mu   sync.Mutex
	from map[int]map[byte]int // slot -> sender byte -> packets
}

func (h *heardLog) add(slot int, p *rtp.Packet) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.from[slot] == nil {
		h.from[slot] = map[byte]int{}
	}
	h.from[slot][p.Payload[0]]++
}

func (h *heardLog) count(slot int, sender byte) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.from[slot][sender]
}

func dialTest(t *testing.T, s *SFU, id string, h *heardLog) (*Conn, int) {
	t.Helper()
	c, slot, err := Dial(func(offer string) (string, int, error) { return s.Join(id, offer) }, h.add, nil)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-c.Connected():
	case <-time.After(10 * time.Second):
		t.Fatalf("%s did not connect", id)
	}
	return c, slot
}

// TestSFU connects three members, has each say a few packets and checks everyone else heard
// them on the speaker's slot, and nobody heard themselves; then one leaves and a fourth takes its slot.
func TestSFU(t *testing.T) {
	gone := make(chan string, 4)
	s, err := NewSFU(47911, func(id string) { gone <- id })
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	names := []byte{'a', 'b', 'c'}
	logs := map[byte]*heardLog{}
	conns := map[byte]*Conn{}
	slots := map[byte]int{}
	for _, n := range names {
		logs[n] = &heardLog{from: map[int]map[byte]int{}}
		conns[n], slots[n] = dialTest(t, s, string(n), logs[n])
	}
	if slots['a'] == slots['b'] || slots['b'] == slots['c'] || slots['a'] == slots['c'] {
		t.Fatalf("slots %v are not distinct", slots)
	}
	say := func(n byte, packets int) {
		for i := range packets {
			conns[n].Send([]byte{n, 0xf8}, uint32(i*OpusFrame), i == 0)
			time.Sleep(5 * time.Millisecond)
		}
	}
	waitHeard := func(listener, speaker byte, want int) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for logs[listener].count(slots[speaker], speaker) < want {
			if time.Now().After(deadline) {
				t.Fatalf("%c heard %d packets of %c on slot %d, want %d", listener, logs[listener].count(slots[speaker], speaker), speaker, slots[speaker], want)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	for _, n := range names {
		say(n, 20)
	}
	for _, l := range names {
		for _, sp := range names {
			if l != sp {
				waitHeard(l, sp, 15) // the first few may go before the track is bound on the far side
			} else if got := logs[l].count(slots[sp], sp); got != 0 {
				t.Errorf("%c heard itself %d times", l, got)
			}
		}
	}

	s.Leave("b")
	conns['b'].Close()
	logs['d'] = &heardLog{from: map[int]map[byte]int{}}
	conns['d'], slots['d'] = dialTest(t, s, "d", logs['d'])
	if slots['d'] != slots['b'] {
		t.Errorf("d got slot %d, want b's %d", slots['d'], slots['b'])
	}
	say('d', 20)
	waitHeard('a', 'd', 15)
	say('a', 20)
	waitHeard('d', 'a', 15)

	// a connection that breaks by itself is reported
	conns['c'].Close()
	select {
	case id := <-gone:
		if id != "c" {
			t.Errorf("gone %q, want c", id)
		}
	case <-time.After(15 * time.Second):
		t.Error("c's broken connection was not reported")
	}
	if _, ok := s.Slot("c"); ok {
		t.Error("c still has a slot")
	}
	select {
	case id := <-gone:
		t.Errorf("gone %q, but only c broke", id)
	default:
	}
}
