package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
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

// TestRoomInkDelta: from 0.3.3 a free line goes up, and comes down to members that ask, as its
// new points alone; members before 0.3.3 send and get it whole as before, and a piece that does
// not fit is left out rather than put in the wrong place.
func TestRoomInkDelta(t *testing.T) {
	room := NewRoom("test", true)
	srv := httptest.NewServer(room.Handler())
	defer srv.Close()
	defer room.Close()
	c := &Controller{}
	ink := func(in inkRequest) inkAnswer {
		t.Helper()
		var a inkAnswer
		if err := c.post(srv.URL, "/ink", in, &a); err != nil {
			t.Fatal(err)
		}
		return a
	}
	a := room.AddOwner(Profile{Name: "Heaney"}, "cert-a")
	var joined struct{ Token, ID string }
	if err := c.post(srv.URL, "/join", roomRequest{Passcode: room.Passcode(), Name: "小明", Cert: "cert-b"}, &joined); err != nil {
		t.Fatal(err)
	}
	b := joined.Token
	var st RoomState
	c.post(srv.URL, "/state", roomRequest{Token: a}, &st)
	if !slices.Contains(st.Features, featureInkDelta) {
		t.Fatalf("features %v", st.Features)
	}
	id := st.You + "-1"
	pt := func(i int) [2]float32 { return [2]float32{float32(i) / 100, .5} }
	pts := func(from, to int) (p [][2]float32) {
		for i := from; i < to; i++ {
			p = append(p, pt(i))
		}
		return p
	}
	line := InkStroke{ID: id, Color: "#ffffff", Width: .009, Shape: "free", Life: 5000}
	send := func(start int, p [][2]float32, done bool) {
		s := line
		s.Start, s.Pts, s.Done = start, p, done
		ink(inkRequest{Token: a, After: -1, Strokes: []InkStroke{s}})
	}
	has := func() [][2]float32 {
		room.mu.Lock()
		defer room.mu.Unlock()
		if e := room.ink.strokes[id]; e != nil {
			return slices.Clone(e.Pts)
		}
		return nil
	}

	send(0, pts(0, 1), false)
	x := ink(inkRequest{Token: b, Delta: true})
	if len(x.Strokes) != 1 || x.Strokes[0].Start != 0 || len(x.Strokes[0].Pts) != 1 {
		t.Fatalf("first: %+v", x)
	}
	send(1, pts(1, 3), false)
	if p := has(); !slices.Equal(p, pts(0, 3)) {
		t.Fatalf("grown: room has %v", p)
	}
	y := ink(inkRequest{Token: b, After: x.Seq, Delta: true})
	if s := y.Strokes[0]; s.Start != 1 || !slices.Equal(s.Pts, pts(1, 3)) {
		t.Fatalf("a member with one point gets %+v", s)
	}
	if s := ink(inkRequest{Token: b, After: x.Seq}).Strokes[0]; s.Start != 0 || !slices.Equal(s.Pts, pts(0, 3)) {
		t.Fatalf("a member before 0.3.3 gets %+v", s)
	}
	if s := ink(inkRequest{Token: b, Delta: true}).Strokes[0]; s.Start != 0 || len(s.Pts) != 3 {
		t.Fatalf("a member that starts gets %+v", s)
	}

	// the same piece again, as after an answer that got lost, changes nothing
	send(1, pts(1, 3), false)
	if p := has(); !slices.Equal(p, pts(0, 3)) {
		t.Fatalf("sent again: room has %v", p)
	}
	// a piece past a gap, or of a line the room does not have, is left out
	send(5, pts(5, 6), false)
	if p := has(); !slices.Equal(p, pts(0, 3)) {
		t.Fatalf("past a gap: room has %v", p)
	}
	before := ink(inkRequest{Token: b}).Seq
	ink(inkRequest{Token: a, After: -1, Strokes: []InkStroke{{ID: st.You + "-9", Shape: "free", Start: 2, Pts: pts(2, 3)}}})
	if z := ink(inkRequest{Token: b, After: before, Delta: true}); len(z.Strokes) != 0 {
		t.Fatalf("a piece of no line: %+v", z)
	}

	// a drawer before 0.3.3 sends the line whole: more of it comes as a piece; a different line, whole
	seq := ink(inkRequest{Token: b}).Seq
	send(0, pts(0, 5), false)
	z := ink(inkRequest{Token: b, After: seq, Delta: true})
	if s := z.Strokes[0]; s.Start != 3 || !slices.Equal(s.Pts, pts(3, 5)) {
		t.Fatalf("whole, and more: %+v", s)
	}
	send(0, pts(10, 12), false)
	if s := ink(inkRequest{Token: b, After: z.Seq, Delta: true}).Strokes[0]; s.Start != 0 || !slices.Equal(s.Pts, pts(10, 12)) {
		t.Fatalf("whole, and different: %+v", s)
	}

	// the pen comes up: no new points, done
	seq = ink(inkRequest{Token: b}).Seq
	send(2, nil, true)
	if s := ink(inkRequest{Token: b, After: seq, Delta: true}).Strokes[0]; s.Start != 2 || len(s.Pts) != 0 || !s.Done {
		t.Fatalf("done: %+v", s)
	}

	// a member further behind than the room remembers gets the line whole
	line.ID = st.You + "-2"
	id = line.ID
	send(0, pts(0, 1), false)
	old := ink(inkRequest{Token: b}).Seq
	for i := 1; i <= inkHistory+2; i++ {
		send(i, pts(i, i+1), false)
	}
	if s := ink(inkRequest{Token: b, After: old, Delta: true}).Strokes[0]; s.Start != 0 || len(s.Pts) != inkHistory+3 {
		t.Fatalf("far behind: start %d, %d points", s.Start, len(s.Pts))
	}
	if s := ink(inkRequest{Token: b, After: old + inkHistory + 1, Delta: true}).Strokes[0]; s.Start != inkHistory+2 || len(s.Pts) != 1 {
		t.Fatalf("one behind: start %d, %d points", s.Start, len(s.Pts))
	}
}

// TestRoomInkDeltaRace: the points of a line answers hold are never written over while they are
// sent, though the line grows meanwhile (go test -race).
func TestRoomInkDeltaRace(t *testing.T) {
	room := NewRoom("test", true)
	srv := httptest.NewServer(room.Handler())
	defer srv.Close()
	defer room.Close()
	c := &Controller{}
	a := room.AddOwner(Profile{Name: "Heaney"}, "cert-a")
	var st RoomState
	c.post(srv.URL, "/state", roomRequest{Token: a}, &st)
	done := make(chan struct{})
	go func() {
		defer close(done)
		after := 0
		for i := 0; i < 200; i++ {
			var x inkAnswer
			if c.post(srv.URL, "/ink", inkRequest{Token: a, After: after, Delta: i%2 == 0}, &x) == nil {
				after = x.Seq
			}
		}
	}()
	s := InkStroke{ID: st.You + "-1", Shape: "free", Color: "#ffffff", Width: .009}
	for i := 0; i < 300; i++ {
		s.Start, s.Pts = i, [][2]float32{{float32(i) / 300, .5}}
		if i%7 == 6 { // now and then a piece sent again
			s.Start, s.Pts = i-1, [][2]float32{{float32(i-1) / 300, .5}, {float32(i) / 300, .5}}
		}
		c.post(srv.URL, "/ink", inkRequest{Token: a, After: -1, Strokes: []InkStroke{s}}, nil)
	}
	<-done
	room.mu.Lock()
	n := len(room.ink.strokes[s.ID].Pts)
	room.mu.Unlock()
	if n != 300 {
		t.Fatalf("the line has %d points, want 300", n)
	}
}

// TestControllerInkDelta: a member's line goes up as pieces to a room that takes them, whole to
// one that does not; a request the room refuses is not sent again and again; and the overlay asks
// for all the ink again when it gets a piece of a line it does not have.
func TestControllerInkDelta(t *testing.T) {
	for _, delta := range []bool{true, false} {
		room := NewRoom("test", true)
		var mu sync.Mutex
		var sent []InkStroke
		refuse := 0
		h := room.Handler()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/ink" {
				body, _ := io.ReadAll(r.Body)
				var in inkRequest
				json.Unmarshal(body, &in)
				mu.Lock()
				sent = append(sent, in.Strokes...)
				no := refuse > 0 && len(in.Strokes) > 0
				if no {
					refuse--
				}
				mu.Unlock()
				if no {
					http.Error(w, "bad request", http.StatusBadRequest)
					return
				}
				r.Body = io.NopCloser(bytes.NewReader(body))
			}
			h.ServeHTTP(w, r)
		}))
		a := room.AddOwner(Profile{Name: "Heaney"}, "cert-a")
		c := &Controller{inkKick: make(chan struct{}, 1)}
		var joined struct{ Token, ID string }
		if err := c.post(srv.URL, "/join", roomRequest{Passcode: room.Passcode(), Name: "小明", Cert: "cert-b"}, &joined); err != nil {
			t.Fatal(err)
		}
		c.overlay = newOverlay(nil, nil, nil)
		features := []string{featureChat, featureInk}
		if delta {
			features = append(features, featureInkDelta)
		}
		c.mu.Lock()
		c.token, c.roomURL = joined.Token, srv.URL
		c.state = &RoomState{You: joined.ID, Features: features}
		c.startInk()
		c.mu.Unlock()

		// a line drawn point by point, each sent once the last got through
		line := InkStroke{ID: "1", Color: "#0a84ff", Width: .009, Shape: "free", Life: 5000}
		count := func() int {
			mu.Lock()
			defer mu.Unlock()
			return len(sent)
		}
		for i := 0; i < 20; i++ {
			line.Pts = append(line.Pts, [2]float32{float32(i) / 20, .5})
			line.Done = i == 19
			n := count()
			c.DrawInk(line)
			for j := 0; count() == n; j++ {
				if j == 200 {
					t.Fatalf("delta %v: point %d never went up", delta, i)
				}
				time.Sleep(5 * time.Millisecond)
			}
		}
		var x inkAnswer
		c.post(srv.URL, "/ink", inkRequest{Token: a}, &x)
		if len(x.Strokes) != 1 || len(x.Strokes[0].Pts) != 20 || !x.Strokes[0].Done {
			t.Fatalf("delta %v: the room has %+v", delta, x.Strokes)
		}
		mu.Lock()
		points := 0
		for _, s := range sent {
			points += len(s.Pts)
			if !delta && s.Start != 0 {
				t.Errorf("a piece to a room before 0.3.3: %+v", s)
			}
		}
		sent = nil
		refuse = 1
		mu.Unlock()
		if delta && points > 25 || !delta && points != 210 {
			t.Errorf("delta %v: %d points went up for a line of 20", delta, points)
		}

		// a request the room refuses goes once; what comes after still goes
		c.DrawInk(InkStroke{ID: "2", Shape: "line", Color: "#ffffff", Width: .009, Pts: [][2]float32{{0, 0}, {1, 1}}})
		time.Sleep(400 * time.Millisecond)
		c.DrawInk(InkStroke{ID: "3", Shape: "line", Color: "#ffffff", Width: .009, Pts: [][2]float32{{0, 0}, {1, 1}}})
		for j := 0; count() < 2; j++ {
			if j == 200 {
				t.Fatalf("delta %v: nothing went up after a refusal", delta)
			}
			time.Sleep(5 * time.Millisecond)
		}
		time.Sleep(500 * time.Millisecond)
		mu.Lock()
		var ids []string
		for _, s := range sent {
			ids = append(ids, s.ID)
		}
		mu.Unlock()
		if want := []string{joined.ID + "-2", joined.ID + "-3"}; !slices.Equal(ids, want) {
			t.Errorf("delta %v: sent %v, want %v", delta, ids, want)
		}
		c.mu.Lock()
		c.stopInk()
		c.mu.Unlock()
		room.Close()
		srv.Close()
	}
}

// TestOverlayInkPieces: the overlay puts a line's pieces together, and asks for all the ink again
// when it gets a piece of a line it does not have.
func TestOverlayInkPieces(t *testing.T) {
	o := newOverlay(nil, nil, nil)
	asked := 0
	o.resync = func() { asked++ }
	now := time.Now()
	pts := func(from, to int) (p [][2]float32) {
		for i := from; i < to; i++ {
			p = append(p, [2]float32{float32(i) / 10, .5})
		}
		return p
	}
	o.takeInk(inkAnswer{Strokes: []InkStroke{{ID: "x-1", From: "x", Shape: "free", Pts: pts(0, 2)}}}, "me", now)
	o.takeInk(inkAnswer{Strokes: []InkStroke{{ID: "x-1", From: "x", Shape: "free", Start: 2, Pts: pts(2, 4)}}}, "me", now)
	o.takeInk(inkAnswer{Strokes: []InkStroke{{ID: "x-1", From: "x", Shape: "free", Start: 3, Pts: pts(3, 5)}}}, "me", now)
	if l := o.theirs["x-1"]; l == nil || !slices.Equal(l.Pts, pts(0, 5)) || asked != 0 {
		t.Fatalf("pieced together: %+v, asked %d", l, asked)
	}
	o.takeInk(inkAnswer{Strokes: []InkStroke{{ID: "x-1", From: "x", Shape: "free", Start: 5, Done: true}}}, "me", now)
	if l := o.theirs["x-1"]; !l.Done || len(l.Pts) != 5 {
		t.Fatalf("done: %+v", l)
	}
	o.takeInk(inkAnswer{Strokes: []InkStroke{{ID: "x-1", From: "x", Shape: "free", Start: 9, Pts: pts(9, 10)}}}, "me", now)
	o.takeInk(inkAnswer{Strokes: []InkStroke{{ID: "y-1", From: "y", Shape: "free", Start: 4, Pts: pts(4, 5)}}}, "me", now)
	if asked != 2 || o.theirs["y-1"] != nil || len(o.theirs["x-1"].Pts) != 5 {
		t.Fatalf("pieces that do not fit: asked %d, %+v", asked, o.theirs)
	}
}

// TestControllerInkResync: when the overlay asks, the waiting long poll ends and the next answer
// is all the room's ink, which the overlay takes as such.
func TestControllerInkResync(t *testing.T) {
	room := NewRoom("test", true)
	srv := httptest.NewServer(room.Handler())
	defer srv.Close()
	defer room.Close()
	a := room.AddOwner(Profile{Name: "Heaney"}, "cert-a")
	var st RoomState
	c := &Controller{inkKick: make(chan struct{}, 1)}
	c.post(srv.URL, "/state", roomRequest{Token: a}, &st)
	o := newOverlay(nil, nil, nil)
	c.overlay = o
	c.mu.Lock()
	c.token, c.roomURL, c.state = a, srv.URL, &st
	c.startInk()
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.stopInk()
		c.mu.Unlock()
	}()
	news := func() []inkAnswer {
		o.mu.Lock()
		defer o.mu.Unlock()
		var out []inkAnswer
		for _, n := range o.inbox {
			if n.ink != nil {
				out = append(out, *n.ink)
			}
		}
		o.inbox = nil
		return out
	}
	wait := func(what string, ok func([]inkAnswer) bool) {
		t.Helper()
		var got []inkAnswer
		for i := 0; ; i++ {
			got = append(got, news()...)
			if ok(got) {
				return
			}
			if i == 300 {
				t.Fatalf("%s: got %+v", what, got)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	// the first answer, all there is, comes once something is drawn
	c.post(srv.URL, "/ink", inkRequest{Token: a, After: -1, Strokes: []InkStroke{{ID: st.You + "-1", Shape: "line", Pts: [][2]float32{{0, 0}, {1, 1}}}}}, nil)
	wait("first", func(g []inkAnswer) bool { return len(g) > 0 && g[0].Reset && len(g[0].Strokes) == 1 })
	time.Sleep(50 * time.Millisecond) // the next long poll waits
	start := time.Now()
	c.ResyncInk()
	wait("again", func(g []inkAnswer) bool { return len(g) > 0 && g[len(g)-1].Reset && len(g[len(g)-1].Strokes) == 1 })
	if time.Since(start) > 2*time.Second {
		t.Errorf("the resync waited out the long poll: %v", time.Since(start))
	}
}
