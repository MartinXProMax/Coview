package voice

import (
	"fmt"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/pion/ice/v4"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

// SFU is the owner's side of a room's voice: it takes every member's connection on one UDP port
// and passes each one's packets on to everybody else, as they are.
type SFU struct {
	api  *webrtc.API
	mux  *ice.MultiUDPMuxDefault
	gone func(id string) // a member's connection broke by itself (not by Leave)

	mu        sync.Mutex
	peers     map[string]*peer
	closed    bool
	listeners atomic.Pointer[[]*peer] // the peers, for forwarding without the lock
	streams   [Slots]slotStream
}

// slotStream numbers the packets that go out on a slot. Listeners keep their slot's track while
// the people speaking on it change (and reconnect), and SRTP drops packets whose numbers it has
// seen, so each slot's numbers and timestamps run on from one speaker to the next.
type slotStream struct {
	mu       sync.Mutex
	from     *webrtc.TrackRemote // whose packets are numbered now
	seqShift uint16
	tsShift  uint32
	seq      uint16 // the last sent
	ts       uint32
	sent     bool
}

// renumber rewrites p, which came from t, into the slot's numbering.
func (st *slotStream) renumber(t *webrtc.TrackRemote, p *rtp.Packet) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.from != t { // a new speaker, or the same one reconnected: carry on a second later
		st.from = t
		st.seqShift = st.seq + 1 - p.SequenceNumber
		st.tsShift = st.ts + Rate - p.Timestamp
		p.Marker = true
	}
	p.SequenceNumber += st.seqShift
	p.Timestamp += st.tsShift
	if !st.sent || int16(p.SequenceNumber-st.seq) > 0 {
		st.seq, st.ts, st.sent = p.SequenceNumber, p.Timestamp, true
	}
}

type peer struct {
	id   string
	slot int
	pc   *webrtc.PeerConnection
	out  []*webrtc.TrackLocalStaticRTP // out[s] carries slot s to this peer; as many as it can receive
}

// NewSFU listens on UDP port on every local IPv4 address. gone is told when a member's
// connection broke without Leave, from its own goroutine.
func NewSFU(port int, gone func(id string)) (*SFU, error) {
	mux, err := ice.NewMultiUDPMuxFromPort(port, ice.UDPMuxFromPortWithNetworks(ice.NetworkTypeUDP4), ice.UDPMuxFromPortWithLoopback())
	if err != nil {
		return nil, err
	}
	api, err := newAPI(mux)
	if err != nil {
		mux.Close()
		return nil, err
	}
	s := &SFU{api: api, mux: mux, gone: gone, peers: map[string]*peer{}}
	s.listeners.Store(&[]*peer{})
	return s, nil
}

// Join connects member id from its offer (see Dial), replacing a connection it had, and
// returns the answer and the slot everyone hears it on.
func (s *SFU) Join(id, offer string) (answer string, slot int, err error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return "", 0, fmt.Errorf("voice: closed")
	}
	old := s.peers[id]
	slot = -1
	if old != nil {
		slot = old.slot // keep it: listeners keep the same slot for the same person
		s.remove(old)
	} else {
		for i := range Slots {
			if !slices.ContainsFunc(*s.listeners.Load(), func(p *peer) bool { return p.slot == i }) {
				slot = i
				break
			}
		}
	}
	s.mu.Unlock()
	if old != nil {
		go old.pc.Close()
	}
	if slot < 0 {
		return "", 0, ErrFull
	}

	pc, err := s.api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return "", 0, err
	}
	p := &peer{id: id, slot: slot, pc: pc}
	pc.OnTrack(func(t *webrtc.TrackRemote, _ *webrtc.RTPReceiver) { s.forward(p, t) })
	pc.OnConnectionStateChange(func(st webrtc.PeerConnectionState) {
		if st == webrtc.PeerConnectionStateFailed || st == webrtc.PeerConnectionStateClosed {
			s.drop(p)
		}
	})
	answer, err = s.answer(p, offer)
	if err != nil {
		pc.Close()
		return "", 0, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.peers[id] != nil { // closed, or joined again meanwhile
		go pc.Close()
		return "", 0, fmt.Errorf("voice: joined twice at once")
	}
	s.peers[id] = p
	s.refresh()
	return answer, slot, nil
}

// answer takes the member's offer: its microphone, and Slots tracks to hear the others on.
func (s *SFU) answer(p *peer, offer string) (string, error) {
	if err := p.pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: offer}); err != nil {
		return "", err
	}
	for _, t := range p.pc.GetTransceivers() {
		if len(p.out) == Slots || t.Kind() != webrtc.RTPCodecTypeAudio || t.Direction() != webrtc.RTPTransceiverDirectionSendonly {
			continue
		}
		// AddTrack takes the first transceiver the member offered to receive on: this one
		track, err := webrtc.NewTrackLocalStaticRTP(opus, fmt.Sprintf("s%d", len(p.out)), "coview")
		if err != nil {
			return "", err
		}
		sender, err := p.pc.AddTrack(track)
		if err != nil {
			return "", err
		}
		go drain(sender)
		p.out = append(p.out, track)
	}
	a, err := p.pc.CreateAnswer(nil)
	if err != nil {
		return "", err
	}
	return localDescription(p.pc, a)
}

// forward passes what p says on to everybody else, on p's slot.
func (s *SFU) forward(p *peer, t *webrtc.TrackRemote) {
	for {
		pkt, _, err := t.ReadRTP()
		if err != nil {
			return
		}
		s.streams[p.slot].renumber(t, pkt)
		for _, q := range *s.listeners.Load() {
			if q != p && p.slot < len(q.out) {
				q.out[p.slot].WriteRTP(pkt) // copies the packet; fails only once q closed
			}
		}
	}
}

// Leave disconnects member id, if it is connected.
func (s *SFU) Leave(id string) {
	s.mu.Lock()
	p := s.peers[id]
	if p != nil {
		s.remove(p)
	}
	s.mu.Unlock()
	if p != nil {
		go p.pc.Close()
	}
}

// drop forgets p once its connection broke, and tells, unless it was replaced or left meanwhile.
func (s *SFU) drop(p *peer) {
	s.mu.Lock()
	current := s.peers[p.id] == p
	if current {
		s.remove(p)
	}
	s.mu.Unlock()
	if current {
		go p.pc.Close()
		if s.gone != nil {
			go s.gone(p.id)
		}
	}
}

// remove takes p out of the peers. Call with s.mu held.
func (s *SFU) remove(p *peer) {
	delete(s.peers, p.id)
	s.refresh()
}

// refresh republishes the listeners after the peers changed. Call with s.mu held.
func (s *SFU) refresh() {
	l := make([]*peer, 0, len(s.peers))
	for _, p := range s.peers {
		l = append(l, p)
	}
	s.listeners.Store(&l)
}

// Slot reports the slot member id speaks on, if it is connected.
func (s *SFU) Slot(id string) (int, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p := s.peers[id]; p != nil {
		return p.slot, true
	}
	return 0, false
}

// Close disconnects everybody and frees the port.
func (s *SFU) Close() {
	s.mu.Lock()
	s.closed = true
	peers := s.peers
	s.peers = map[string]*peer{}
	s.refresh()
	s.mu.Unlock()
	for _, p := range peers {
		p.pc.Close()
	}
	s.mux.Close()
}
