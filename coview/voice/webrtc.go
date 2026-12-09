package voice

import (
	"errors"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/webrtc/v4"
)

// opus is the one codec a room's voice speaks. Packets are mono; SDP names Opus as stereo always.
var opus = webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: Rate, Channels: 2, SDPFmtpLine: "minptime=10;useinbandfec=1"}

// ErrFull is Join's answer when all Slots are taken.
var ErrFull = errors.New("voice: every slot is taken")

// ErrNotJoined is Talk's answer for a member with no connection.
var ErrNotJoined = errors.New("voice: not connected")

// newAPI makes the Pion API both sides use: Opus only, host candidates over UDP4 (a LAN or
// Tailscale reaches the owner directly, so there is no STUN), no mDNS. mux, on the owner, takes
// every connection on one port.
func newAPI(mux ice.UDPMux) (*webrtc.API, error) {
	m := &webrtc.MediaEngine{}
	if err := m.RegisterCodec(webrtc.RTPCodecParameters{RTPCodecCapability: opus, PayloadType: 111}, webrtc.RTPCodecTypeAudio); err != nil {
		return nil, err
	}
	var se webrtc.SettingEngine
	se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	se.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	se.SetIncludeLoopbackCandidate(true) // the owner's own CoView is a member too
	// A member that vanished is dropped after 10 s; the room drops it after 6 anyway.
	se.SetICETimeouts(3*time.Second, 10*time.Second, time.Second)
	if mux != nil {
		se.SetICEUDPMux(mux)
	}
	return webrtc.NewAPI(webrtc.WithMediaEngine(m), webrtc.WithSettingEngine(se)), nil
}

// localDescription sets d as pc's local description and waits for its candidates, which are
// all local addresses and so come at once: signaling is one request, with no trickle.
func localDescription(pc *webrtc.PeerConnection, d webrtc.SessionDescription) (string, error) {
	gathered := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(d); err != nil {
		return "", err
	}
	select {
	case <-gathered:
	case <-time.After(5 * time.Second):
		return "", errors.New("voice: gathering candidates timed out")
	}
	return pc.LocalDescription().SDP, nil
}

// drain reads what the other side reports about a track sent to it, which Pion needs read.
func drain(s *webrtc.RTPSender) {
	buf := make([]byte, 1500)
	for {
		if _, _, err := s.Read(buf); err != nil {
			return
		}
	}
}
