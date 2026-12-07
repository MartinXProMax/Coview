package main

import (
	"bytes"
	"encoding/json"
	"image"
	"image/jpeg"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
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

	owner := room.AddOwner(Profile{Name: "A"}, "cert-a")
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

	owner := room.AddOwner(Profile{Name: "A"}, "cert-a")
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

// TestRoomProfiles: profiles ride on joining, cleaned by the owner; the list carries each avatar's
// hash, and members fetch the picture once.
func TestRoomProfiles(t *testing.T) {
	room := NewRoom("test", true)
	srv := httptest.NewServer(room.Handler())
	defer srv.Close()
	c := &Controller{}
	call := func(path string, in roomRequest, out any) error { return c.post(srv.URL, path, in, out) }
	avatarOf := func(gray uint8) []byte {
		var b bytes.Buffer
		img := image.NewGray(image.Rect(0, 0, avatarSide, avatarSide))
		for i := range img.Pix {
			img.Pix[i] = gray
		}
		jpeg.Encode(&b, img, nil)
		return b.Bytes()
	}
	a, b := avatarOf(40), avatarOf(200)

	owner := room.AddOwner(Profile{Name: "A", Bio: "房主", Avatar: a}, "cert-a")
	var bm struct{ Token, ID string }
	long := strings.Repeat("长", 60)
	if err := call("/join", roomRequest{Passcode: room.Passcode(), Name: " 小\n明 ", Bio: long, Avatar: b, Cert: "cert-b"}, &bm); err != nil {
		t.Fatal(err)
	}
	// a member whose avatar is no JPEG still joins, showing its initial
	if err := call("/join", roomRequest{Passcode: room.Passcode(), Name: "C", Avatar: []byte("GIF89a"), Cert: "cert-c"}, nil); err != nil {
		t.Fatal(err)
	}
	// as CoView 0.2.3 joins: no profile
	resp, err := http.Post(srv.URL+"/join", "application/json", strings.NewReader(`{"passcode":"`+room.Passcode()+`","name":"D","cert":"cert-d"}`))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("old join: %v %v", err, resp.Status)
	}
	if err := call("/join", roomRequest{Passcode: room.Passcode(), Name: " \n", Cert: "cert-e"}, nil); err == nil {
		t.Fatal("joined with no name")
	}

	var st RoomState
	if err := call("/state", roomRequest{Token: owner}, &st); err != nil || len(st.Members) != 4 {
		t.Fatalf("state: %v %+v", err, st)
	}
	want := []Member{{Name: "A", Bio: "房主", Avatar: avatarHash(a)}, {Name: "小 明", Bio: strings.Repeat("长", maxBioLen), Avatar: avatarHash(b)}, {Name: "C"}, {Name: "D"}}
	for i, m := range st.Members {
		if m.Name != want[i].Name || m.Bio != want[i].Bio || m.Avatar != want[i].Avatar {
			t.Errorf("member %d: %q %q %q, want %+v", i, m.Name, m.Bio, m.Avatar, want[i])
		}
	}

	var got []byte
	if err := call("/avatar", roomRequest{Token: bm.Token, Hash: avatarHash(a)}, &got); err != nil || !bytes.Equal(got, a) {
		t.Fatalf("avatar: %v, %d bytes", err, len(got))
	}
	if err := call("/avatar", roomRequest{Token: bm.Token, Hash: "0123456789abcdef"}, &got); err == nil {
		t.Fatal("served an avatar nobody has")
	}
	if err := call("/avatar", roomRequest{Token: "stranger", Hash: avatarHash(a)}, &got); err == nil {
		t.Fatal("served an avatar outside the room")
	}
	// the member fetching through its controller, as the window does
	m := &Controller{roomURL: srv.URL, token: bm.Token, avatar: b}
	if got, err := m.Avatar(avatarHash(a)); err != nil || !bytes.Equal(got, a) {
		t.Fatalf("Controller.Avatar: %v", err)
	}
	// B leaves: nobody shows its avatar any more, so the owner drops it
	call("/leave", roomRequest{Token: bm.Token}, nil)
	if _, ok := room.avatars[avatarHash(b)]; ok || len(room.avatars) != 1 {
		t.Fatalf("avatars after B left: %d", len(room.avatars))
	}
}

// TestJoinFits: the largest avatar, with a real cert, fits a /join request, whose limit owners on
// older versions share.
func TestJoinFits(t *testing.T) {
	id, err := loadIdentity(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(roomRequest{Passcode: "123456", Name: strings.Repeat("长", maxNameLen), Bio: strings.Repeat("长", maxBioLen),
		Avatar: make([]byte, maxAvatarBytes), Cert: id.CertPEM})
	if len(body) > 60<<10 {
		t.Fatalf("join of %d bytes", len(body))
	}
}
