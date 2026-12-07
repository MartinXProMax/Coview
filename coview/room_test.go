package main

import (
	"net"
	"net/http/httptest"
	"testing"
	"time"
)

func TestRoomShareLockAndHeartbeat(t *testing.T) {
	now := time.Now()
	room := NewRoom("test", false)
	room.now = func() time.Time { return now }
	srv := httptest.NewServer(room.Handler())
	defer srv.Close()
	c := &Controller{}
	call := func(path string, in roomRequest, out any) error { return c.post(srv.URL, path, in, out) }

	owner := room.AddOwner("A", "cert-a")
	if err := call("/join", roomRequest{Passcode: "wrong", Name: "B", Cert: "cert-b"}, nil); err == nil {
		t.Fatal("joined with a wrong passcode")
	}
	var joined struct{ Token string }
	if err := call("/join", roomRequest{Passcode: room.Passcode(), Name: "B", Cert: "cert-b"}, &joined); err != nil {
		t.Fatal(err)
	}
	b := joined.Token

	if err := call("/share", roomRequest{Token: b, Action: "start"}, nil); err == nil {
		t.Fatal("member shared while only the owner may")
	}
	room.SetAllowAll(true)
	var st RoomState
	if err := call("/share", roomRequest{Token: b, Action: "start", Title: "game"}, &st); err != nil || st.Share == nil || st.Share.Ready {
		t.Fatalf("member start: %v %+v", err, st.Share)
	}
	if err := call("/share", roomRequest{Token: owner, Action: "start"}, nil); err == nil {
		t.Fatal("two people shared at once")
	}
	if err := call("/share", roomRequest{Token: owner, Action: "ready"}, nil); err == nil {
		t.Fatal("non-sharer marked the share ready")
	}
	if err := call("/share", roomRequest{Token: b, Action: "ready"}, &st); err != nil || !st.Share.Ready || len(st.Members) != 2 {
		t.Fatalf("ready: %v %+v", err, st)
	}
	// A watching member's stats and every member's version ride on its heartbeat, so the room sees them.
	call("/state", roomRequest{Token: owner, Stats: "60 帧/秒", Version: "0.2.3"}, nil)
	if err := call("/state", roomRequest{Token: b}, &st); err != nil || st.Members[0].Stats != "60 帧/秒" || st.Members[1].Stats != "" ||
		st.Members[0].Version != "0.2.3" || st.Members[1].Version != "" {
		t.Fatalf("stats: %v %+v", err, st.Members)
	}

	// Switching windows renames the share but keeps it (same Seq), so viewers stay connected.
	if err := call("/share", roomRequest{Token: owner, Action: "title", Title: "x"}, nil); err == nil {
		t.Fatal("non-sharer renamed the share")
	}
	if err := call("/share", roomRequest{Token: b, Action: "title", Title: "video"}, &st); err != nil || st.Share.Title != "video" || st.Share.Seq != 1 || !st.Share.Ready {
		t.Fatalf("title: %v %+v", err, st)
	}

	// B stops polling: after the timeout it is dropped and the lock is free for the owner.
	now = now.Add(memberTimeout - time.Second)
	if err := call("/state", roomRequest{Token: owner}, &st); err != nil || st.Share == nil {
		t.Fatalf("share dropped too early: %v %+v", err, st)
	}
	now = now.Add(2 * time.Second)
	if err := call("/share", roomRequest{Token: owner, Action: "start", Title: "movie"}, &st); err != nil || len(st.Members) != 1 || st.Share.Seq != 2 {
		t.Fatalf("owner start after B timed out: %v %+v", err, st)
	}
	if err := call("/state", roomRequest{Token: b}, nil); err == nil {
		t.Fatal("dropped member still accepted")
	}
}

func TestRoomKick(t *testing.T) {
	room := NewRoom("test", true)
	srv := httptest.NewServer(room.Handler())
	defer srv.Close()
	c := &Controller{}
	call := func(path string, in roomRequest, out any) error { return c.post(srv.URL, path, in, out) }

	owner := room.AddOwner("A", "cert-a")
	var b struct{ Token, ID string }
	if err := call("/join", roomRequest{Passcode: room.Passcode(), Name: "B", Cert: "cert-b"}, &b); err != nil {
		t.Fatal(err)
	}
	if err := call("/share", roomRequest{Token: b.Token, Action: "start"}, nil); err != nil {
		t.Fatal(err)
	}
	var st RoomState
	call("/state", roomRequest{Token: owner}, &st)
	if err := room.Kick(st.You); err == nil {
		t.Fatal("kicked the owner")
	}
	if err := room.Kick(b.ID); err != nil {
		t.Fatal(err)
	}
	if err := call("/state", roomRequest{Token: owner}, &st); err != nil || st.Share != nil || len(st.Members) != 1 {
		t.Fatalf("kicked sharer still in room: %v %+v", err, st)
	}
	err := call("/state", roomRequest{Token: b.Token}, nil)
	if re, ok := err.(*roomError); !ok || re.code != 401 || re.msg != "你被房主移出了房间" {
		t.Fatalf("kicked member poll: %v", err)
	}
	if err := call("/join", roomRequest{Passcode: room.Passcode(), Name: "B", Cert: "cert-b"}, nil); err == nil {
		t.Fatal("kicked member rejoined")
	}
}

func TestDiscovery(t *testing.T) {
	conn, err := net.ListenPacket("udp4", "127.0.0.1:47900")
	if err != nil {
		t.Skip("room port busy:", err)
	}
	defer conn.Close()
	go serveDiscovery(conn, func() roomBeacon { return roomBeacon{ID: "x", Name: "电影夜", Owner: "A", Members: 2} })
	rooms := discoverRooms(300 * time.Millisecond)
	if len(rooms) != 1 || rooms[0].Name != "电影夜" || rooms[0].Addr != "127.0.0.1" || rooms[0].Via != "本机" {
		t.Fatalf("found %+v", rooms)
	}
}
