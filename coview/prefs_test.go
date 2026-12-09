package main

import (
	"net"
	"reflect"
	"slices"
	"testing"
)

func TestPrefsRoundTrip(t *testing.T) {
	dir := t.TempDir()
	if p := readPrefs(dir); !reflect.DeepEqual(p, Prefs{}) {
		t.Fatalf("no file: got %+v", p)
	}
	want := Prefs{Nick: "小明", JoinAddr: "100.64.0.3", ShareApp: "vlc.exe", ShareTitle: "电影"}
	if err := writePrefs(dir, want); err != nil {
		t.Fatal(err)
	}
	if got := readPrefs(dir); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestLastWindow(t *testing.T) {
	ws := []Window{{HWND: 1, Title: "a", App: "x.exe"}, {HWND: 2, Title: "b", App: "vlc.exe"}, {HWND: 3, Title: "电影", App: "vlc.exe"}}
	if w := lastWindow(ws, "vlc.exe", "电影"); w == nil || w.HWND != 3 {
		t.Fatalf("same title: got %+v", w)
	}
	if w := lastWindow(ws, "vlc.exe", "另一部"); w == nil || w.HWND != 2 {
		t.Fatalf("same program: got %+v", w)
	}
	if w := lastWindow(ws, "game.exe", "a"); w != nil {
		t.Fatalf("program not open: got %+v", w)
	}
	if w := lastWindow([]Window{{HWND: 4}}, "", ""); w != nil {
		t.Fatalf("nothing shared yet: got %+v", w)
	}
}

func TestFirstAnswering(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	closed, _ := net.Listen("tcp", "127.0.0.1:0")
	dead := closed.Addr().String()
	closed.Close()
	if got := firstAnswering([]string{dead, ln.Addr().String()}); got != ln.Addr().String() {
		t.Fatalf("got %s, want the listening one", got)
	}
	if got := firstAnswering([]string{dead}); got != dead {
		t.Fatalf("only one: got %s", got)
	}
}

func TestNews(t *testing.T) {
	a, b, c := Member{ID: "a", Name: "房主"}, Member{ID: "b", Name: "我"}, Member{ID: "c", Name: "小红"}
	before := &RoomState{Members: []Member{a, b}, You: "b"}
	if got := news(nil, before); got != nil {
		t.Fatalf("just joined: got %q", got)
	}
	after := &RoomState{Members: []Member{a, b, c}, You: "b", Share: &Share{Seq: 1, MemberID: "c", Title: "电影"}}
	if got, want := news(before, after), []string{"小红 加入了房间", "小红 开始共享：电影"}; !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	if got := news(after, after); got != nil {
		t.Fatalf("nothing new: got %q", got)
	}
	mine := &RoomState{Members: []Member{a, b, c}, You: "b", Share: &Share{Seq: 2, MemberID: "b", Title: "游戏"}}
	if got := news(after, mine); got != nil {
		t.Fatalf("own share: got %q", got)
	}
}
