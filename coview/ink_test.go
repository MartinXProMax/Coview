package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"
)

// TestRoomInk: a member's strokes reach the others' long polls at once, cleaned up and named;
// they go when their drawer clears them, leaves, or the share changes; and a member who missed
// changes the room forgot starts over.
func TestRoomInk(t *testing.T) {
	now := time.Now()
	room := NewRoom("test", true)
	room.now = func() time.Time { return now }
	srv := httptest.NewServer(room.Handler())
	defer srv.Close()
	defer room.Close() // before srv.Close, which waits for the long polls
	c := &Controller{}
	ink := func(in inkRequest) (inkAnswer, error) {
		var a inkAnswer
		err := c.post(srv.URL, "/ink", in, &a)
		return a, err
	}
	a := room.AddOwner(Profile{Name: "Heaney"}, "cert-a")
	var joined struct{ Token, ID string }
	if err := c.post(srv.URL, "/join", roomRequest{Passcode: room.Passcode(), Name: "小明", Cert: "cert-b"}, &joined); err != nil {
		t.Fatal(err)
	}
	b := joined.Token
	var st RoomState
	if err := c.post(srv.URL, "/state", roomRequest{Token: a}, &st); err != nil {
		t.Fatal(err)
	}
	aID := st.You
	if !slices.Contains(st.Features, featureInk) || !slices.Contains(st.Features, featureDanmaku) {
		t.Fatalf("features %v", st.Features)
	}

	// B follows: nothing is drawn yet, so its long poll waits, until A draws
	got := make(chan inkAnswer, 1)
	go func() {
		x, err := ink(inkRequest{Token: b, Wait: true})
		if err != nil {
			t.Error(err)
		}
		got <- x
	}()
	time.Sleep(100 * time.Millisecond)
	select {
	case x := <-got:
		t.Fatalf("answered before anything was drawn: %+v", x)
	default:
	}
	stroke := InkStroke{ID: aID + "-1", Color: "#ffd60a", Width: .009, Shape: "arrow", Pts: [][2]float32{{.1, .2}, {.5, 2}}, Life: 5000}
	other := InkStroke{ID: joined.ID + "-1", Color: "red", Width: 1, Shape: "star", Pts: [][2]float32{{.3, .3}}}
	if _, err := ink(inkRequest{Token: a, After: -1, Strokes: []InkStroke{stroke, other}}); err != nil {
		t.Fatal(err)
	}
	var x inkAnswer
	select {
	case x = <-got:
	case <-time.After(2 * time.Second):
		t.Fatal("B did not hear A draw")
	}
	if len(x.Strokes) != 1 { // B's ID on A's stroke is not A's to draw
		t.Fatalf("B got %+v", x)
	}
	if s := x.Strokes[0]; s.From != aID || s.Name != "Heaney" || s.Shape != "arrow" || s.Pts[1] != [2]float32{.5, 1} || s.Done {
		t.Errorf("B got %+v", s)
	}
	// B's own, odd in every way, comes out cleaned
	if _, err := ink(inkRequest{Token: b, After: -1, Strokes: []InkStroke{other}}); err != nil {
		t.Fatal(err)
	}
	x, _ = ink(inkRequest{Token: a, After: x.Seq})
	if len(x.Strokes) != 1 || x.Strokes[0].Color != penColors[0] || x.Strokes[0].Shape != "free" || x.Strokes[0].Width != .03 {
		t.Errorf("A got %+v", x.Strokes)
	}

	// A's pen comes up; then A clears what it drew
	stroke.Done = true
	ink(inkRequest{Token: a, After: -1, Strokes: []InkStroke{stroke}})
	x, _ = ink(inkRequest{Token: b, After: x.Seq})
	if len(x.Strokes) != 1 || !x.Strokes[0].Done {
		t.Fatalf("done: %+v", x)
	}
	ink(inkRequest{Token: a, After: -1, Clear: true})
	x, _ = ink(inkRequest{Token: b, After: x.Seq})
	if !slices.Equal(x.Gone, []string{stroke.ID}) || len(x.Strokes) != 0 {
		t.Fatalf("cleared: %+v", x)
	}

	// a stroke done goes once its time is up; one left half drawn, after inkStale
	stroke.ID, stroke.Done = aID+"-2", true
	half := InkStroke{ID: aID + "-3", Shape: "free", Color: "#ffffff", Width: .005, Pts: [][2]float32{{.5, .5}}}
	ink(inkRequest{Token: a, After: -1, Strokes: []InkStroke{stroke, half}})
	beat := func() {
		for _, tok := range []string{a, b} {
			c.post(srv.URL, "/state", roomRequest{Token: tok}, nil)
		}
	}
	now = now.Add(5 * time.Second)
	beat()
	if x, _ = ink(inkRequest{Token: b}); len(x.Strokes) != 3 { // B's own, and A's two
		t.Fatalf("before their time: %+v", x.Strokes)
	}
	now = now.Add(2 * time.Second)
	beat()
	if x, _ = ink(inkRequest{Token: b}); len(x.Strokes) != 2 {
		t.Fatalf("after the done one's time: %+v", x.Strokes)
	}
	room.mu.Lock()
	room.ink.strokes[half.ID].touched = now.Add(-inkStale - time.Second)
	room.mu.Unlock()
	if x, _ = ink(inkRequest{Token: b}); len(x.Strokes) != 1 || !slices.Contains(x.Gone, half.ID) {
		t.Fatalf("a stroke left half drawn: %+v", x)
	}

	// a new share: what was drawn on the last picture goes
	seq := x.Seq
	if err := c.post(srv.URL, "/share", roomRequest{Token: a, Action: "start", Title: "game"}, nil); err != nil {
		t.Fatal(err)
	}
	if x, _ = ink(inkRequest{Token: b, After: seq}); !slices.Contains(x.Gone, other.ID) {
		t.Fatalf("new share: %+v", x)
	}

	// a member who missed removals the room forgot starts over
	room.mu.Lock()
	room.ink.floor = room.ink.seq
	room.mu.Unlock()
	if x, _ = ink(inkRequest{Token: b, After: 1}); !x.Reset {
		t.Fatalf("missed removals: %+v", x)
	}

	// closing the room ends the long polls at once
	go func() {
		_, err := ink(inkRequest{Token: b, After: x.Seq, Wait: true})
		var re *roomError
		if !errors.As(err, &re) || re.code != http.StatusUnauthorized {
			t.Errorf("long poll of a room closing: %v", err)
		}
		got <- inkAnswer{}
	}()
	time.Sleep(100 * time.Millisecond)
	room.Close()
	select {
	case <-got:
	case <-time.After(2 * time.Second):
		t.Fatal("the long poll did not hear the room close")
	}
}

// TestControllerInk: what a member draws goes to the room, under its member ID, and what others
// draw comes to its overlay.
func TestControllerInk(t *testing.T) {
	room := NewRoom("test", true)
	srv := httptest.NewServer(room.Handler())
	defer srv.Close()
	defer room.Close()
	a := room.AddOwner(Profile{Name: "Heaney"}, "cert-a")
	c := &Controller{inkKick: make(chan struct{}, 1)}
	var joined struct{ Token, ID string }
	if err := c.post(srv.URL, "/join", roomRequest{Passcode: room.Passcode(), Name: "小明", Cert: "cert-b"}, &joined); err != nil {
		t.Fatal(err)
	}
	o := newOverlay(nil, nil, nil) // no view: what comes waits in its inbox
	c.overlay = o
	c.mu.Lock()
	c.token, c.roomURL = joined.Token, srv.URL
	c.state = &RoomState{You: joined.ID, Features: []string{featureChat, featureInk}}
	c.startInk()
	c.mu.Unlock()

	c.DrawInk(InkStroke{ID: "7", Color: "#0a84ff", Width: .009, Shape: "line", Pts: [][2]float32{{.1, .1}, {.9, .9}}})
	var x inkAnswer
	for i := 0; len(x.Strokes) == 0; i++ {
		if i == 100 {
			t.Fatal("the stroke drawn never reached the room")
		}
		time.Sleep(20 * time.Millisecond)
		c.post(srv.URL, "/ink", inkRequest{Token: a}, &x)
	}
	if s := x.Strokes[0]; s.ID != joined.ID+"-7" || s.Name != "小明" {
		t.Errorf("the room has %+v", s)
	}
	var stA RoomState
	c.post(srv.URL, "/state", roomRequest{Token: a}, &stA)
	c.post(srv.URL, "/ink", inkRequest{Token: a, After: -1, Strokes: []InkStroke{{ID: stA.You + "-1", Pts: [][2]float32{{.5, .5}}}}}, nil)
	for i := 0; ; i++ {
		o.mu.Lock()
		var theirs []InkStroke
		for _, n := range o.inbox {
			if n.ink != nil {
				for _, s := range n.ink.Strokes {
					if s.From == stA.You {
						theirs = append(theirs, s)
					}
				}
			}
		}
		o.mu.Unlock()
		if len(theirs) > 0 {
			break
		}
		if i == 100 {
			t.Fatal("what the owner drew never came to the overlay")
		}
		time.Sleep(20 * time.Millisecond)
	}
	c.mu.Lock()
	c.stopInk()
	c.mu.Unlock()
}
