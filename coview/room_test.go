package main

import (
	"bytes"
	"encoding/json"
	"image"
	"image/jpeg"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestStateWaitsForShareReady(t *testing.T) {
	room := NewRoom("test", true)
	srv := httptest.NewServer(room.Handler())
	defer srv.Close()
	c := &Controller{}
	owner := room.AddOwner(Profile{Name: "A"}, "cert-a")
	var member struct{ Token string }
	if err := c.post(srv.URL, "/join", roomRequest{Passcode: room.Passcode(), Name: "B", Cert: "cert-b"}, &member); err != nil {
		t.Fatal(err)
	}
	var start RoomState
	if err := c.post(srv.URL, "/share", roomRequest{Token: owner, Action: "start"}, &start); err != nil {
		t.Fatal(err)
	}
	wait := func() <-chan *Share {
		ch := make(chan *Share, 1)
		go func() {
			var st RoomState
			lastReady := 0
			err := c.post(srv.URL, "/state", roomRequest{Token: member.Token, WaitReady: &lastReady}, &st)
			if err != nil {
				t.Error(err)
			}
			ch <- st.Share
		}()
		return ch
	}
	pending := wait()
	select {
	case <-pending:
		t.Fatal("viewer's heartbeat returned before the host was ready")
	case <-time.After(50 * time.Millisecond):
	}
	if err := c.post(srv.URL, "/share", roomRequest{Token: owner, Action: "ready", ShareSeq: start.Share.Seq + 1}, nil); err == nil {
		t.Fatal("accepted readiness for a different share")
	}
	if err := c.post(srv.URL, "/share", roomRequest{Token: owner, Action: "ready", ShareSeq: start.Share.Seq}, nil); err != nil {
		t.Fatal(err)
	}
	for _, ch := range []<-chan *Share{pending, wait()} {
		select {
		case sh := <-ch:
			if sh == nil || !sh.Ready || sh.Seq != start.Share.Seq {
				t.Fatalf("unexpected share: %+v", sh)
			}
		case <-time.After(pollInterval / 2):
			t.Fatal("viewer waited until its next heartbeat to open the share")
		}
	}
}

func TestHeartbeatWithOlderOwner(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var in roomRequest
		if err := json.NewDecoder(req.Body).Decode(&in); err != nil || in.WaitReady != nil {
			t.Errorf("unexpected heartbeat: waitReady=%v err=%v", in.WaitReady, err)
		}
		json.NewEncoder(w).Encode(RoomState{You: "viewer"})
	}))
	defer srv.Close()
	c := &Controller{roomURL: srv.URL, token: "member"}
	for range 2 {
		if c.tick() || c.state == nil {
			t.Fatal("an owner without wait-ready should be polled at the normal interval")
		}
	}
}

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
	if err := call("/share", roomRequest{Token: owner, Action: "title", ShareSeq: 1, Title: "old"}, nil); err == nil {
		t.Fatal("renamed a later share")
	}
	if err := call("/share", roomRequest{Token: owner, Action: "ready", ShareSeq: 1}, nil); err == nil {
		t.Fatal("announced a later share before it was ready")
	}
	var latest RoomState
	if err := call("/share", roomRequest{Token: owner, Action: "stop", ShareSeq: 1}, &latest); err != nil || latest.Share == nil || latest.Share.Ready || latest.Share.Title != "movie" {
		t.Fatalf("stale stop changed the current share: %v %+v", err, latest.Share)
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

// TestRoomClose: once the owner closes the room, every member's next request hears so, as a
// kicked member does (CoView 0.3.0 and before leave on that at once), and the owner knows when
// they all have.
func TestRoomClose(t *testing.T) {
	room := NewRoom("test", true)
	srv := httptest.NewServer(room.Handler())
	defer srv.Close()
	c := &Controller{}
	call := func(path string, in roomRequest, out any) error { return c.post(srv.URL, path, in, out) }
	owner := room.AddOwner(Profile{Name: "A"}, "cert-a")
	var b, d struct{ Token, ID string }
	call("/join", roomRequest{Passcode: room.Passcode(), Name: "B", Cert: "cert-b"}, &b)
	call("/join", roomRequest{Passcode: room.Passcode(), Name: "D", Cert: "cert-d"}, &d)
	if n := room.Untold(); n != 2 {
		t.Fatalf("untold before closing: %d", n)
	}

	room.Close()
	err := call("/state", roomRequest{Token: b.Token}, nil)
	if re, ok := err.(*roomError); !ok || re.code != http.StatusUnauthorized || re.msg != closedMsg {
		t.Fatalf("B's poll after closing: %v", err)
	}
	if n := room.Untold(); n != 1 {
		t.Fatalf("untold once B heard: %d", n)
	}
	// D was in the voice's request when it heard; the owner's own poll does not count
	if err := call("/voice", roomRequest{Token: d.Token, Action: "leave"}, nil); err == nil || err.Error() != closedMsg {
		t.Fatalf("D's voice after closing: %v", err)
	}
	call("/state", roomRequest{Token: owner}, nil)
	if n := room.Untold(); n != 0 {
		t.Fatalf("untold once all heard: %d", n)
	}
	if err := call("/join", roomRequest{Passcode: room.Passcode(), Name: "E", Cert: "cert-e"}, nil); err == nil {
		t.Fatal("joined a closed room")
	}

	// A member's CoView goes back to the lobby on its next poll, saying why.
	room2 := NewRoom("test", true)
	srv2 := httptest.NewServer(room2.Handler())
	defer srv2.Close()
	room2.AddOwner(Profile{Name: "A"}, "cert-a")
	var m struct{ Token string }
	if err := c.post(srv2.URL, "/join", roomRequest{Passcode: room2.Passcode(), Name: "B", Cert: "cert-b"}, &m); err != nil {
		t.Fatal(err)
	}
	alerts := make(chan string, 1)
	member := &Controller{roomURL: srv2.URL, token: m.Token, place: make(chan struct{}, 1), alert: func(msg string) { alerts <- msg }}
	member.tick()
	if v := member.State(); !v.InRoom {
		t.Fatal("not in the room before it closed")
	}
	room2.Close()
	member.tick()
	if v := member.State(); v.InRoom || v.Status != closedMsg {
		t.Fatalf("after the room closed: in %v, status %q", v.InRoom, v.Status)
	}
	select {
	case msg := <-alerts:
		if msg != closedMsg {
			t.Fatalf("alert %q", msg)
		}
	case <-time.After(time.Second):
		t.Fatal("no alert")
	}
}

// TestRoomGone: a member whose owner's PC refuses the connection (CoView is not running there)
// leaves after refusedTimeout, without waiting out memberTimeout.
func TestRoomGone(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close() // nothing listens there now
	c := &Controller{roomURL: "http://" + addr, token: "t", lastOK: time.Now(), place: make(chan struct{}, 1)}
	c.tick()
	if !c.State().InRoom {
		t.Fatal("left at the first refusal")
	}
	c.mu.Lock()
	c.lastOK = time.Now().Add(-refusedTimeout - time.Millisecond)
	c.mu.Unlock()
	c.tick()
	if v := c.State(); v.InRoom || !strings.Contains(v.Status, "房间已经关闭") {
		t.Fatalf("after refusals for %v: in %v, status %q", refusedTimeout, v.InRoom, v.Status)
	}
}

// TestRoomInvite: members get the passcode and the owner's addresses while the owner lets them
// invite, which a room does from the start.
func TestRoomInvite(t *testing.T) {
	room := NewRoom("test", true)
	room.SetAddrs([]string{"192.168.1.20", "100.64.0.3"})
	srv := httptest.NewServer(room.Handler())
	defer srv.Close()
	c := &Controller{}
	call := func(path string, in roomRequest, out any) error { return c.post(srv.URL, path, in, out) }
	owner := room.AddOwner(Profile{Name: "A"}, "cert-a")
	var b struct{ Token string }
	call("/join", roomRequest{Passcode: room.Passcode(), Name: "B", Cert: "cert-b"}, &b)

	var st RoomState
	if err := call("/state", roomRequest{Token: b.Token}, &st); err != nil || !st.AllowInvite || st.Invite == nil ||
		st.Invite.Passcode != room.Passcode() || !slices.Equal(st.Invite.Addrs, []string{"192.168.1.20", "100.64.0.3"}) {
		t.Fatalf("member's state: %v %+v", err, st)
	}
	member := &Controller{roomURL: srv.URL, token: b.Token, place: make(chan struct{}, 1)}
	defer member.LeaveRoom() // ends its long poll of the room's ink, which srv.Close would wait for
	member.tick()
	if v := member.State(); v.Passcode != room.Passcode() || len(v.LocalIPs) != 2 {
		t.Fatalf("member's view: %q %v", v.Passcode, v.LocalIPs)
	}

	room.SetAllowInvite(false)
	st = RoomState{}
	if err := call("/state", roomRequest{Token: b.Token}, &st); err != nil || st.AllowInvite || st.Invite != nil {
		t.Fatalf("member's state, invites off: %v %+v", err, st)
	}
	member.tick()
	if v := member.State(); v.Passcode != "" || v.LocalIPs != nil {
		t.Fatalf("member's view, invites off: %q %v", v.Passcode, v.LocalIPs)
	}
	if err := call("/state", roomRequest{Token: owner}, &st); err != nil || st.Invite == nil {
		t.Fatalf("owner's state, invites off: %v %+v", err, st)
	}
}

// TestOwnerAvatar: lobbies around get the owner's avatar without the passcode, and only the owner's.
func TestOwnerAvatar(t *testing.T) {
	jpg := func(gray uint8) []byte {
		var b bytes.Buffer
		img := image.NewGray(image.Rect(0, 0, avatarSide, avatarSide))
		for i := range img.Pix {
			img.Pix[i] = gray
		}
		jpeg.Encode(&b, img, nil)
		return b.Bytes()
	}
	room := NewRoom("test", true)
	srv := httptest.NewServer(room.Handler())
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")
	c := &Controller{}
	if _, err := c.RoomAvatar(addr, "0123456789abcdef"); err == nil {
		t.Fatal("an avatar from a room with no owner")
	}
	a, b := jpg(40), jpg(200)
	room.AddOwner(Profile{Name: "A", Avatar: a}, "cert-a")
	c.post(srv.URL, "/join", roomRequest{Passcode: room.Passcode(), Name: "B", Avatar: b, Cert: "cert-b"}, nil)
	if h, _ := room.OwnerAvatar(); h != avatarHash(a) {
		t.Fatalf("beacon's avatar %q", h)
	}
	if got, err := c.RoomAvatar(addr, avatarHash(a)); err != nil || !bytes.Equal(got, a) {
		t.Fatalf("RoomAvatar: %v, %d bytes", err, len(got))
	}
	if _, err := c.RoomAvatar(addr, avatarHash(b)); err == nil {
		t.Fatal("a member's avatar served as the owner's")
	}
}

func TestDiscovery(t *testing.T) {
	conn, err := net.ListenPacket("udp4", "127.0.0.1:47900")
	if err != nil {
		t.Skip("room port busy:", err)
	}
	defer conn.Close()
	go serveDiscovery(conn, func() roomBeacon {
		return roomBeacon{ID: "x", Name: "电影夜", Owner: "A", Members: 2, Avatar: "0123456789abcdef"}
	})
	rooms := discoverRooms(300 * time.Millisecond)
	if len(rooms) != 1 || rooms[0].Name != "电影夜" || rooms[0].Addr != "127.0.0.1" || rooms[0].Via != "本机" || rooms[0].Avatar != "0123456789abcdef" {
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

// TestRoomChat: messages and the room's notes ride on the poll after what the member saw last,
// cleaned and rate-limited by the owner; members on 0.2.4 and before, asking for none, get none.
func TestRoomChat(t *testing.T) {
	now := time.Now()
	room := NewRoom("test", true)
	room.now = func() time.Time { return now }
	srv := httptest.NewServer(room.Handler())
	defer srv.Close()
	c := &Controller{}
	call := func(path string, in roomRequest, out any) error { return c.post(srv.URL, path, in, out) }
	after := func(seq int) *int { return &seq }
	texts := func(msgs []ChatMessage) []string {
		var out []string
		for _, m := range msgs {
			out = append(out, m.Name+"|"+m.Text)
		}
		return out
	}

	owner := room.AddOwner(Profile{Name: "A"}, "cert-a")
	var b struct{ Token, ID string }
	if err := call("/join", roomRequest{Passcode: room.Passcode(), Name: "B", Cert: "cert-b"}, &b); err != nil {
		t.Fatal(err)
	}
	var st RoomState
	if err := call("/chat", roomRequest{Token: b.Token, Text: "  大家好\n今晚看什么 ", ChatAfter: after(0)}, &st); err != nil {
		t.Fatal(err)
	}
	if got := texts(st.Chat); !slices.Equal(got, []string{"|B 加入了房间", "B|大家好 今晚看什么"}) || st.Chat[1].From != b.ID || !slices.Contains(st.Features, "chat") {
		t.Fatalf("chat after sending: %q %+v", got, st)
	}
	last := st.Chat[1].Seq
	if err := call("/chat", roomRequest{Token: b.Token, Text: " \n "}, nil); err == nil {
		t.Fatal("sent an empty message")
	}
	if err := call("/chat", roomRequest{Token: "stranger", Text: "hi"}, nil); err == nil {
		t.Fatal("a stranger chatted")
	}

	// the owner's poll carries only what is new to it; one without ChatAfter, none
	call("/chat", roomRequest{Token: owner, Text: strings.Repeat("长", maxChatLen+20)}, nil)
	if err := call("/state", roomRequest{Token: owner, ChatAfter: after(last)}, &st); err != nil || len(st.Chat) != 1 ||
		st.Chat[0].Text != strings.Repeat("长", maxChatLen) || st.Chat[0].Name != "A" {
		t.Fatalf("owner's poll: %v %q", err, texts(st.Chat))
	}
	var old RoomState
	if err := call("/state", roomRequest{Token: b.Token}, &old); err != nil || old.Chat != nil {
		t.Fatalf("old member's poll: %v %q", err, texts(old.Chat))
	}

	// five within 3 s, then wait
	for i := range chatBurst - 1 { // B sent one already
		if err := call("/chat", roomRequest{Token: b.Token, Text: "x"}, nil); err != nil {
			t.Fatalf("message %d: %v", i+2, err)
		}
	}
	err := call("/chat", roomRequest{Token: b.Token, Text: "x"}, nil)
	if re, ok := err.(*roomError); !ok || re.code != http.StatusTooManyRequests {
		t.Fatalf("message %d: %v", chatBurst+1, err)
	}
	now = now.Add(chatWindow)
	if err := call("/chat", roomRequest{Token: b.Token, Text: "x"}, nil); err != nil {
		t.Fatalf("after the wait: %v", err)
	}

	// sharing and leaving are noted
	call("/share", roomRequest{Token: b.Token, Action: "start", Title: "Elden Ring"}, nil)
	call("/share", roomRequest{Token: b.Token, Action: "ready"}, nil)
	call("/share", roomRequest{Token: owner, Action: "stop"}, nil)
	call("/leave", roomRequest{Token: b.Token}, nil)
	st = RoomState{}
	call("/state", roomRequest{Token: owner, ChatAfter: after(room.chatSeq - 3)}, &st)
	if got := texts(st.Chat); !slices.Equal(got, []string{"|B 开始共享「Elden Ring」", "|B 的共享结束了", "|B 离开了房间"}) {
		t.Fatalf("notes: %q", got)
	}

	// someone joining sees the newest chatBatch; the owner keeps chatKeep
	for i := range chatKeep {
		now = now.Add(chatWindow)
		call("/chat", roomRequest{Token: owner, Text: strconv.Itoa(i)}, nil)
	}
	st = RoomState{}
	call("/state", roomRequest{Token: owner, ChatAfter: after(0)}, &st)
	if len(st.Chat) != chatBatch || st.Chat[chatBatch-1].Text != strconv.Itoa(chatKeep-1) || len(room.chat) != chatKeep {
		t.Fatalf("history: %d messages, the last %q; the room keeps %d", len(st.Chat), st.Chat[len(st.Chat)-1].Text, len(room.chat))
	}
}

// TestControllerChat: a member keeps what it saw once, in order, though a send's answer and a
// poll's cross.
func TestControllerChat(t *testing.T) {
	c := &Controller{}
	msg := func(seq int) ChatMessage { return ChatMessage{Seq: seq, From: "x", Text: strconv.Itoa(seq)} }
	if fresh := c.addChat([]ChatMessage{msg(1), msg(2)}); len(fresh) != 2 {
		t.Fatalf("fresh %v", fresh)
	}
	if fresh := c.addChat([]ChatMessage{msg(2), msg(3)}); len(fresh) != 1 || fresh[0].Seq != 3 {
		t.Fatalf("fresh %v", fresh)
	}
	if fresh := c.addChat([]ChatMessage{msg(1)}); fresh != nil || len(c.chat) != 3 {
		t.Fatalf("stale answer added %v", fresh)
	}
	view := c.chat[:len(c.chat):len(c.chat)] // as State hands it out
	for i := range chatKeep {
		c.addChat([]ChatMessage{msg(4 + i)})
	}
	if len(c.chat) != chatKeep || c.chat[0].Seq != 4 || view[0].Seq != 1 {
		t.Fatalf("kept %d from %d; the view handed out before now starts at %d", len(c.chat), c.chat[0].Seq, view[0].Seq)
	}
}

// TestControllerSendChat: a member's CoView sends, and its poll brings others' messages, which it
// tells the user of while in the background (not what was said before it joined).
func TestControllerSendChat(t *testing.T) {
	room := NewRoom("test", true)
	srv := httptest.NewServer(room.Handler())
	defer srv.Close()
	owner := room.AddOwner(Profile{Name: "A"}, "cert-a")
	room.say(nil, "房间开了", false) // before B joined

	var b struct{ Token, ID string }
	if err := (&Controller{}).post(srv.URL, "/join", roomRequest{Passcode: room.Passcode(), Name: "B", Cert: "cert-b"}, &b); err != nil {
		t.Fatal(err)
	}
	alerts := make(chan string, 4)
	c := &Controller{roomURL: srv.URL, token: b.Token, place: make(chan struct{}, 1), alert: func(msg string) { alerts <- msg }}
	c.tick()
	if v := c.State(); !v.CanChat || len(v.Chat) != 2 || v.Room.Chat != nil {
		t.Fatalf("first poll: %+v", v)
	}
	if err := c.SendChat("我到了"); err != nil {
		t.Fatal(err)
	}
	(&Controller{}).post(srv.URL, "/chat", roomRequest{Token: owner, Text: "欢迎"}, nil)
	c.tick()
	v := c.State()
	if len(v.Chat) != 4 || v.Chat[2].Text != "我到了" || v.Chat[3].Name != "A" {
		t.Fatalf("chat: %+v", v.Chat)
	}
	if !v.Chat[2].Danmaku || v.Chat[3].Danmaku { // ours goes over the picture too, as the settings have it by default
		t.Errorf("bullet comments: ours %v, A's %v", v.Chat[2].Danmaku, v.Chat[3].Danmaku)
	}
	select {
	case msg := <-alerts:
		if msg != "A：欢迎" {
			t.Fatalf("alert %q", msg)
		}
	case <-time.After(time.Second):
		t.Fatal("no alert for A's message")
	}
	select {
	case msg := <-alerts:
		t.Fatalf("another alert: %q", msg)
	default:
	}
	c.LeaveRoom()
	if v := c.State(); v.Chat != nil {
		t.Fatalf("chat kept after leaving: %+v", v.Chat)
	}
}

// TestOwnerCloses: the owner closing its room sends everyone back to the lobby within a poll or
// two, not memberTimeout; and CoView, about to exit, waits only until they heard.
func TestOwnerCloses(t *testing.T) {
	newCtrl := func() *Controller {
		dir := t.TempDir()
		id, err := loadIdentity(dir)
		if err != nil {
			t.Fatal(err)
		}
		return NewController(dir, id)
	}
	owner, member := newCtrl(), newCtrl()
	owner.firewallOnce.Do(func() {}) // loopback only: tests must not ask for elevation or change firewall rules
	if err := owner.CreateRoom("电影夜", true, "A", ""); err != nil {
		t.Skip("room port busy:", err)
	}
	defer owner.LeaveRoom()
	if err := member.JoinRoom("127.0.0.1", owner.State().Passcode, "B", ""); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * pollInterval) // both have polled
	if v := member.State(); !v.InRoom || v.Room == nil || len(v.Room.Members) != 2 {
		t.Fatalf("member before closing: %+v", v.Room)
	}

	start := time.Now()
	owner.LeaveRoom()
	if owner.State().InRoom {
		t.Fatal("owner still in its room")
	}
	for member.State().InRoom {
		if time.Since(start) > 3*time.Second {
			t.Fatal("member still in the room 3 s after it closed")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if took, v := time.Since(start), member.State(); took > 2*pollInterval+500*time.Millisecond || v.Status != closedMsg {
		t.Fatalf("member left after %v, saying %q", took, v.Status)
	}
	owner.WaitClosed()
	if took := time.Since(start); took > roomCloseWait {
		t.Fatalf("closing took %v", took)
	}
	if rooms := discoverRooms(300 * time.Millisecond); len(rooms) != 0 {
		t.Fatalf("the closed room is still found: %+v", rooms)
	}
	// and the port is free for the next room at once
	if err := owner.CreateRoom("又一个", true, "A", ""); err != nil {
		t.Fatal(err)
	}
}
