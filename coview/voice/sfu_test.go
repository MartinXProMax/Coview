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
	c, slot, err := Dial(func(offer string) (string, int, error) { return s.Join(id, offer, true) }, false, h.add, nil)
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

// TestSFUListenAndMusic connects members that only listen: what their microphones send goes
// nowhere until they talk, and then on a slot of their own; the DJ's music reaches everybody
// else on the music track, and nobody else's music goes anywhere.
func TestSFUListenAndMusic(t *testing.T) {
	s, err := NewSFU(47914, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	logs := map[byte]*heardLog{}
	conns := map[byte]*Conn{}
	slots := map[byte]int{}
	for _, n := range []byte{'a', 'b', 'c'} {
		logs[n] = &heardLog{from: map[int]map[byte]int{}}
		talk := n == 'a'
		c, slot, err := Dial(func(offer string) (string, int, error) { return s.Join(string(n), offer, talk) }, true, logs[n].add, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		select {
		case <-c.Connected():
		case <-time.After(10 * time.Second):
			t.Fatalf("%c did not connect", n)
		}
		conns[n], slots[n] = c, slot
	}
	if slots['a'] < 0 || slots['b'] != -1 || slots['c'] != -1 {
		t.Fatalf("slots %v: want a talking, b and c listening (-1)", slots)
	}
	say := func(n byte, music bool, packets int) {
		for i := range packets {
			if music {
				conns[n].SendMusic([]byte{n, 0xfc}, uint32(i*OpusFrame), i == 0)
			} else {
				conns[n].Send([]byte{n, 0xf8}, uint32(i*OpusFrame), i == 0)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	wait := func(listener byte, slot int, speaker byte, want int) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for logs[listener].count(slot, speaker) < want {
			if time.Now().After(deadline) {
				t.Fatalf("%c heard %d packets of %c on slot %d, want %d", listener, logs[listener].count(slot, speaker), speaker, slot, want)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	total := func(n byte, slot int) int {
		sum := 0
		for _, sp := range []byte{'a', 'b', 'c'} {
			sum += logs[n].count(slot, sp)
		}
		return sum
	}

	say('a', false, 20)
	wait('b', slots['a'], 'a', 15)
	wait('c', slots['a'], 'a', 15)
	say('b', false, 20) // listening: nobody hears it
	time.Sleep(200 * time.Millisecond)
	for slot := range Slots {
		if n := logs['a'].count(slot, 'b'); n > 0 {
			t.Fatalf("a heard %d packets of b, which only listens, on slot %d", n, slot)
		}
	}

	slot, err := s.Talk("b", true)
	if err != nil || slot < 0 || slot == slots['a'] {
		t.Fatalf("Talk(b) = %d, %v; want a slot of its own (a has %d)", slot, err, slots['a'])
	}
	say('b', false, 20)
	wait('a', slot, 'b', 15)
	if got, _ := s.Slot("b"); got != slot {
		t.Errorf("Slot(b) = %d, want %d", got, slot)
	}
	if got, _ := s.Talk("b", false); got != -1 {
		t.Errorf("Talk(b, false) = %d, want -1", got)
	}

	// music: nobody's goes on until there is a DJ, then only the DJ's
	say('c', true, 10)
	time.Sleep(200 * time.Millisecond)
	if n := total('a', MusicSlot) + total('b', MusicSlot); n > 0 {
		t.Fatalf("%d packets of music went on with no DJ", n)
	}
	s.SetDJ("c")
	say('c', true, 20)
	wait('a', MusicSlot, 'c', 15)
	wait('b', MusicSlot, 'c', 15)
	if n := logs['c'].count(MusicSlot, 'c'); n > 0 {
		t.Errorf("the DJ heard its own music %d times", n)
	}
	say('a', true, 10) // not the DJ
	time.Sleep(200 * time.Millisecond)
	if n := logs['b'].count(MusicSlot, 'a'); n > 0 {
		t.Errorf("b heard %d packets of a's music, which is not the DJ", n)
	}
	for slot := range Slots {
		if n := logs['b'].count(slot, 'c'); n > 0 {
			t.Errorf("c's music came on voice slot %d", slot)
		}
	}
}

// TestOldMemberNoMusic: a member that asks for no music (as one before 0.4.0) connects and
// talks as before, and the room's music does not reach it.
func TestOldMemberNoMusic(t *testing.T) {
	s, err := NewSFU(47915, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	old := &heardLog{from: map[int]map[byte]int{}}
	dj := &heardLog{from: map[int]map[byte]int{}}
	o, oslot := dialTest(t, s, "old", old)
	defer o.Close()
	d, _, err := Dial(func(offer string) (string, int, error) { return s.Join("dj", offer, true) }, true, dj.add, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	<-d.Connected()
	s.SetDJ("dj")
	for i := range 20 {
		d.SendMusic([]byte{'d', 0xfc}, uint32(i*OpusFrame), i == 0)
		o.Send([]byte{'o', 0xf8}, uint32(i*OpusFrame), i == 0)
		time.Sleep(5 * time.Millisecond)
	}
	deadline := time.Now().Add(5 * time.Second)
	for dj.count(oslot, 'o') < 15 {
		if time.Now().After(deadline) {
			t.Fatalf("the DJ heard %d packets of the old member", dj.count(oslot, 'o'))
		}
		time.Sleep(10 * time.Millisecond)
	}
	if n := old.count(MusicSlot, 'd'); n > 0 {
		t.Errorf("an old member got %d packets of music", n)
	}
}
