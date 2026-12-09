package voice

import (
	"sync"

	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

// Conn is a member's connection to the room's SFU: its microphone goes up, and everybody else
// comes down, each on their slot; with the room's music, the music it plays goes up and the
// room's comes down, on MusicSlot.
type Conn struct {
	pc       *webrtc.PeerConnection
	mic      *webrtc.TrackLocalStaticRTP
	music    *webrtc.TrackLocalStaticRTP // nil without the room's music
	seq      uint16
	musicSeq uint16

	once      sync.Once
	connected chan struct{}
}

// Signal hands an offer to the room (POST /voice) and returns its answer and the caller's slot.
type Signal func(offer string) (answer string, slot int, err error)

// Dial connects to the room's SFU through signal. heard gets every packet that comes, with the
// slot it came on (MusicSlot for the music), from one goroutine per slot. broke is called once if
// the connection breaks by itself (not by Close). withMusic asks for the room's music as well,
// which only an owner's CoView of 0.4.0 or later can give: an older one would take the music sent
// for the microphone.
func Dial(signal Signal, withMusic bool, heard func(slot int, p *rtp.Packet), broke func()) (*Conn, int, error) {
	api, err := newAPI(nil)
	if err != nil {
		return nil, 0, err
	}
	pc, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return nil, 0, err
	}
	c := &Conn{pc: pc, connected: make(chan struct{})}
	fail := func(err error) (*Conn, int, error) {
		pc.Close()
		return nil, 0, err
	}
	var recv []*webrtc.RTPReceiver
	for range Slots {
		t, err := pc.AddTransceiverFromKind(webrtc.RTPCodecTypeAudio, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly})
		if err != nil {
			return fail(err)
		}
		recv = append(recv, t.Receiver())
	}
	if withMusic { // the room's music comes on the one after the slots
		t, err := pc.AddTransceiverFromKind(webrtc.RTPCodecTypeAudio, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly})
		if err != nil {
			return fail(err)
		}
		recv = append(recv, t.Receiver())
	}
	if c.mic, err = webrtc.NewTrackLocalStaticRTP(opus, micTrackID, "coview"); err != nil {
		return fail(err)
	}
	t, err := pc.AddTransceiverFromTrack(c.mic, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionSendonly})
	if err != nil {
		return fail(err)
	}
	go drain(t.Sender())
	if withMusic {
		if c.music, err = webrtc.NewTrackLocalStaticRTP(opus, musicTrackID, "coview"); err != nil {
			return fail(err)
		}
		t, err := pc.AddTransceiverFromTrack(c.music, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionSendonly})
		if err != nil {
			return fail(err)
		}
		go drain(t.Sender())
	}
	pc.OnTrack(func(t *webrtc.TrackRemote, r *webrtc.RTPReceiver) {
		slot := -1
		for i, x := range recv {
			if x == r {
				slot = i
			}
		}
		for slot >= 0 {
			p, _, err := t.ReadRTP()
			if err != nil {
				return
			}
			heard(slot, p)
		}
	})
	pc.OnConnectionStateChange(func(st webrtc.PeerConnectionState) {
		switch st {
		case webrtc.PeerConnectionStateConnected:
			c.once.Do(func() { close(c.connected) })
		case webrtc.PeerConnectionStateFailed:
			if broke != nil {
				go broke()
			}
		}
	})

	offer, err := pc.CreateOffer(nil)
	if err != nil {
		return fail(err)
	}
	sdp, err := localDescription(pc, offer)
	if err != nil {
		return fail(err)
	}
	answer, slot, err := signal(sdp)
	if err != nil {
		return fail(err)
	}
	if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: answer}); err != nil {
		return fail(err)
	}
	return c, slot, nil
}

// Connected is closed once the connection is up.
func (c *Conn) Connected() <-chan struct{} { return c.connected }

// Send sends one Opus packet of the microphone. ts is its RTP timestamp, which runs on through
// silence that was not sent; marker starts a talk spurt. Not safe for concurrent use.
func (c *Conn) Send(payload []byte, ts uint32, marker bool) error {
	c.seq++
	return c.mic.WriteRTP(&rtp.Packet{Header: rtp.Header{Version: 2, Marker: marker, SequenceNumber: c.seq, Timestamp: ts}, Payload: payload})
}

// SendMusic sends one Opus packet of the music this member plays, as Send does the microphone's.
// It does nothing on a connection without music. Not safe for concurrent use.
func (c *Conn) SendMusic(payload []byte, ts uint32, marker bool) error {
	if c.music == nil {
		return nil
	}
	c.musicSeq++
	return c.music.WriteRTP(&rtp.Packet{Header: rtp.Header{Version: 2, Marker: marker, SequenceNumber: c.musicSeq, Timestamp: ts}, Payload: payload})
}

func (c *Conn) Close() error { return c.pc.Close() }
