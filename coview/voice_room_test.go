package main

import (
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/pion/rtp"

	"coview/voice"
)

// TestRoomVoice joins a member to the room's voice over POST /voice, mutes it, and checks the
// room shows both; then the member times out and its slot goes back.
func TestRoomVoice(t *testing.T) {
	now := time.Now()
	room := NewRoom("test", true)
	room.now = func() time.Time { return now }
	srv := httptest.NewServer(room.Handler())
	defer srv.Close()
	c := &Controller{}
	call := func(path string, in roomRequest, out any) error { return c.post(srv.URL, path, in, out) }
	owner := room.AddOwner(Profile{Name: "A"}, "cert-a")
	var joined struct{ Token string }
	if err := call("/join", roomRequest{Passcode: room.Passcode(), Name: "B", Cert: "cert-b"}, &joined); err != nil {
		t.Fatal(err)
	}
	b := joined.Token

	var st RoomState
	call("/state", roomRequest{Token: b}, &st)
	if slices.Contains(st.Features, featureVoice) {
		t.Fatal("a room without an SFU offers voice")
	}
	if err := call("/voice", roomRequest{Token: b, Action: "join", Offer: "x"}, nil); err == nil {
		t.Fatal("joined the voice of a room without one")
	}

	sfu, err := voice.NewSFU(47913, room.VoiceGone)
	if err != nil {
		t.Fatal(err)
	}
	defer sfu.Close()
	room.SetVoice(sfu)
	call("/state", roomRequest{Token: b}, &st)
	if !slices.Contains(st.Features, featureVoice) {
		t.Fatalf("features %v lack voice", st.Features)
	}
	conn, slot, err := voice.Dial(func(offer string) (string, int, error) {
		var a voiceAnswer
		err := call("/voice", roomRequest{Token: b, Action: "join", Offer: offer, Muted: true}, &a)
		return a.Answer, a.Slot, err
	}, func(int, *rtp.Packet) {}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	select {
	case <-conn.Connected():
	case <-time.After(10 * time.Second):
		t.Fatal("voice did not connect")
	}
	call("/state", roomRequest{Token: owner}, &st)
	if m := st.Members[1]; !m.Voice || m.Slot != slot || !m.Muted {
		t.Fatalf("member after joining muted: %+v, slot %d", m, slot)
	}
	st = RoomState{} // fields left out are false, not as they were
	if err := call("/voice", roomRequest{Token: b, Action: "mute", Muted: false}, &st); err != nil || st.Members[1].Muted {
		t.Fatalf("unmute: %v %+v", err, st.Members[1])
	}
	if s, ok := sfu.Slot(st.Members[1].ID); !ok || s != slot {
		t.Fatalf("sfu slot %d %v, want %d", s, ok, slot)
	}

	// B stops polling: the room drops it and its voice
	id := st.Members[1].ID
	now = now.Add(memberTimeout - time.Second)
	call("/state", roomRequest{Token: owner}, nil)
	now = now.Add(2 * time.Second)
	st = RoomState{}
	call("/state", roomRequest{Token: owner}, &st)
	if len(st.Members) != 1 {
		t.Fatalf("members %+v", st.Members)
	}
	if _, ok := sfu.Slot(id); ok {
		t.Fatal("the SFU kept the dropped member")
	}
}
