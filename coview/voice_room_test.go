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
	}, false, func(int, *rtp.Packet) {}, nil)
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

// TestRoomMusic connects two members only to listen, lets them talk and stop again, and passes
// the music from one to the other and back: who plays shows in the room, and ends as they go.
func TestRoomMusic(t *testing.T) {
	room := NewRoom("test", true)
	srv := httptest.NewServer(room.Handler())
	defer srv.Close()
	c := &Controller{}
	call := func(path string, in roomRequest, out any) error { return c.post(srv.URL, path, in, out) }
	owner := room.AddOwner(Profile{Name: "A"}, "cert-a")
	sfu, err := voice.NewSFU(47917, room.VoiceGone)
	if err != nil {
		t.Fatal(err)
	}
	defer sfu.Close()
	room.SetVoice(sfu)
	var st RoomState
	call("/state", roomRequest{Token: owner}, &st)
	if !slices.Contains(st.Features, featureMusic) {
		t.Fatalf("features %v lack music", st.Features)
	}

	join := func(name string) (token, id string, conn *voice.Conn) {
		var joined struct{ Token, ID string }
		if err := call("/join", roomRequest{Passcode: room.Passcode(), Name: name, Cert: "cert-" + name}, &joined); err != nil {
			t.Fatal(err)
		}
		if err := call("/music", roomRequest{Token: joined.Token, Action: "play", Title: "x"}, nil); err == nil {
			t.Fatal("played music with no voice connection")
		}
		conn, slot, err := voice.Dial(func(offer string) (string, int, error) {
			var a voiceAnswer
			err := call("/voice", roomRequest{Token: joined.Token, Action: "join", Offer: offer, Listen: true}, &a)
			return a.Answer, a.Slot, err
		}, true, func(int, *rtp.Packet) {}, nil)
		if err != nil || slot != -1 {
			t.Fatalf("listen: slot %d, %v", slot, err)
		}
		select {
		case <-conn.Connected():
		case <-time.After(10 * time.Second):
			t.Fatal("voice did not connect")
		}
		return joined.Token, joined.ID, conn
	}
	member := func(st RoomState, id string) Member {
		for _, m := range st.Members {
			if m.ID == id {
				return m
			}
		}
		t.Fatalf("%s not in %+v", id, st.Members)
		return Member{}
	}
	b, bID, bConn := join("B")
	defer bConn.Close()
	call("/state", roomRequest{Token: owner}, &st)
	if m := member(st, bID); m.Voice {
		t.Fatalf("a listener shows as talking: %+v", m)
	}

	st = RoomState{}
	if err := call("/voice", roomRequest{Token: b, Action: "talk", Muted: true}, &st); err != nil {
		t.Fatal(err)
	}
	if m := member(st, bID); !m.Voice || !m.Muted {
		t.Fatalf("after talk: %+v", m)
	}
	if s, _ := sfu.Slot(bID); s != member(st, bID).Slot {
		t.Fatalf("sfu slot %d, room %d", s, member(st, bID).Slot)
	}
	st = RoomState{}
	call("/voice", roomRequest{Token: b, Action: "listen"}, &st)
	if m := member(st, bID); m.Voice {
		t.Fatalf("after listen: %+v", m)
	}
	if s, ok := sfu.Slot(bID); !ok || s != -1 {
		t.Fatalf("sfu slot %d %v after listen", s, ok)
	}

	st = RoomState{}
	if err := call("/music", roomRequest{Token: b, Action: "play", Title: "  song 1\n"}, &st); err != nil {
		t.Fatal(err)
	}
	if st.Music == nil || st.Music.DJ != bID || st.Music.Title != "song 1" {
		t.Fatalf("music %+v", st.Music)
	}
	seq := st.Music.Seq
	call("/music", roomRequest{Token: b, Action: "title", Title: "song 2"}, &st)
	if st.Music.Title != "song 2" || st.Music.Seq != seq {
		t.Fatalf("after title: %+v", st.Music)
	}

	cTok, cID, cConn := join("C")
	defer cConn.Close()
	st = RoomState{}
	call("/music", roomRequest{Token: cTok, Action: "play", Title: "song 3"}, &st)
	if st.Music == nil || st.Music.DJ != cID || st.Music.Seq == seq {
		t.Fatalf("C took over: %+v", st.Music)
	}
	if err := call("/music", roomRequest{Token: b, Action: "title", Title: "song 4"}, nil); err == nil {
		t.Fatal("B named a song after C took over")
	}
	if err := call("/music", roomRequest{Token: b, Action: "stop"}, nil); err != nil {
		t.Fatal(err)
	}
	call("/state", roomRequest{Token: owner}, &st)
	if st.Music == nil || st.Music.DJ != cID {
		t.Fatalf("B stopped C's music: %+v", st.Music)
	}
	call("/voice", roomRequest{Token: cTok, Action: "leave"}, nil)
	st = RoomState{}
	call("/state", roomRequest{Token: owner}, &st)
	if st.Music != nil {
		t.Fatalf("music went on after its DJ left the voice: %+v", st.Music)
	}

	room.SetAllowAll(false)
	if err := call("/music", roomRequest{Token: b, Action: "play"}, nil); err == nil {
		t.Fatal("a member played music in a room where only the owner may share")
	}
}
