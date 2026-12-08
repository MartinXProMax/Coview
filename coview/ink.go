package main

// The pen (画笔): strokes drawn over the shared picture, which everyone watching it sees as they
// are drawn. They go through the owner's CoView, as the chat does, but on a path of their own,
// POST /ink, a long poll: a member's request waits until something is drawn (inkWait at most),
// so a stroke shows on the others' pictures within a round trip rather than at the next poll
// of the room, and what a member draws goes up about 30 times a second while the pen moves.

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"
)

const (
	inkWait      = 10 * time.Second // a long poll waits at most this long for news
	inkStale     = 30 * time.Second // a stroke still drawn but not grown this long is gone: its drawer's CoView went
	inkMaxPoints = 4000             // points of one stroke
	inkMaxLife   = 60 * time.Second // the longest a stroke stays once drawn, but for one that stays until cleared
	inkPerMember = 200              // strokes one member may have up at once: older ones go
	inkTombs     = 512              // strokes taken away that the room remembers, to tell members who poll later
	inkSendGap   = 33 * time.Millisecond
)

// inkShapes are what the pen draws: the line the pointer drew, or a shape from where it went down
// to where it is (a line, an arrow, a box or an ellipse).
var inkShapes = []string{"free", "line", "arrow", "rect", "ellipse"}

// InkStroke is one stroke of a member's pen. Its points are in the picture, from 0 to 1 both ways,
// so that they land on the same spot of everyone's picture, whatever its size; a shape has two.
type InkStroke struct {
	ID    string       `json:"id"`             // its drawer's member ID, "-" and a number of its own
	From  string       `json:"from,omitempty"` // set by the room: its drawer's member ID
	Name  string       `json:"name,omitempty"` // and name, shown at the pen while it draws
	Color string       `json:"color"`          // "#rrggbb"
	Width float32      `json:"width"`          // of the line, as a share of the picture's height
	Shape string       `json:"shape"`          // one of inkShapes
	Pts   [][2]float32 `json:"pts"`
	Done  bool         `json:"done,omitempty"` // the pen came up
	Life  int          `json:"life,omitempty"` // milliseconds it stays once done, fading over the last second; 0 until its drawer clears it
}

// inkRequest is POST /ink's: the caller's own strokes, if it drew, and what it saw last.
type inkRequest struct {
	Token   string      `json:"token"`
	After   int         `json:"after"`             // the answer carries what changed after this change: 0 to start, -1 for nothing
	Wait    bool        `json:"wait,omitempty"`    // hold the answer until something changes, inkWait at most
	Strokes []InkStroke `json:"strokes,omitempty"` // the caller's strokes, new or grown
	Clear   bool        `json:"clear,omitempty"`   // first take away all the caller's strokes
}

// inkAnswer is what changed: the strokes as they are now, and the ones taken away. With Reset,
// Strokes is all there is, and the caller drops the rest.
type inkAnswer struct {
	Seq     int         `json:"seq"`
	Reset   bool        `json:"reset,omitempty"`
	Strokes []InkStroke `json:"strokes,omitempty"`
	Gone    []string    `json:"gone,omitempty"`
}

type inkEntry struct {
	InkStroke
	seq     int       // the change that made it as it is
	touched time.Time // when it last changed
	ended   time.Time // when it came done
}

type inkTomb struct {
	id  string
	seq int
}

// roomInk is the strokes the owner's CoView passes on. Every change counts seq up, and members ask
// for the changes after the last they saw.
type roomInk struct {
	strokes map[string]*inkEntry
	seq     int
	gone    []inkTomb     // strokes taken away, oldest first
	floor   int           // removals up to this change were forgotten: a member who saw less starts over
	wake    chan struct{} // closes, and is replaced, when something changes
}

func newRoomInk() roomInk { return roomInk{strokes: map[string]*inkEntry{}, wake: make(chan struct{})} }

// changed wakes the long polls waiting. Call with r.mu held.
func (k *roomInk) changed() {
	if k.wake != nil {
		close(k.wake)
	}
	k.wake = make(chan struct{})
}

// drop takes away the strokes f picks, and tells the members.
func (k *roomInk) drop(f func(*inkEntry) bool) {
	var ids []string
	for id, e := range k.strokes {
		if f(e) {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return
	}
	slices.Sort(ids)
	for _, id := range ids {
		delete(k.strokes, id)
		k.seq++
		k.gone = append(k.gone, inkTomb{id, k.seq})
	}
	if n := len(k.gone) - inkTombs; n > 0 {
		k.floor = k.gone[n-1].seq
		k.gone = slices.Clone(k.gone[n:])
	}
	k.changed()
}

// expire forgets the strokes whose time is up, which the members' CoViews let fade on their own,
// and takes away those a CoView that went left half drawn.
func (k *roomInk) expire(now time.Time) {
	for id, e := range k.strokes {
		if e.Done && e.Life > 0 && now.Sub(e.ended) > time.Duration(e.Life)*time.Millisecond+time.Second {
			delete(k.strokes, id)
		}
	}
	k.drop(func(e *inkEntry) bool { return !e.Done && now.Sub(e.touched) > inkStale })
}

// put takes a stroke of m's, new or grown, once cleaned up; false if it is not one.
func (k *roomInk) put(m *Member, s InkStroke, now time.Time) bool {
	if !strings.HasPrefix(s.ID, m.ID+"-") || len(s.ID) > 48 || len(s.Pts) == 0 {
		return false
	}
	s.Pts = slices.Clone(s.Pts[:min(len(s.Pts), inkMaxPoints)])
	for i, p := range s.Pts {
		s.Pts[i] = [2]float32{unit(p[0]), unit(p[1])}
	}
	if !slices.Contains(inkShapes, s.Shape) {
		s.Shape = inkShapes[0]
	}
	if !isColor(s.Color) {
		s.Color = penColors[0]
	}
	s.Width = min(max(unit(s.Width), .002), .03)
	s.Life = min(max(s.Life, 0), int(inkMaxLife/time.Millisecond))
	s.From, s.Name = m.ID, m.Name
	e := k.strokes[s.ID]
	if e == nil {
		k.limit(m.ID)
		e = &inkEntry{}
		k.strokes[s.ID] = e
	}
	if e.Done {
		s.Done = true // requests can cross; a stroke done stays done
	} else if s.Done {
		e.ended = now
	}
	k.seq++
	e.InkStroke, e.seq, e.touched = s, k.seq, now
	return true
}

// limit makes room for one more stroke of member id's, taking away its oldest beyond inkPerMember.
func (k *roomInk) limit(id string) {
	var mine []*inkEntry
	for _, e := range k.strokes {
		if e.From == id {
			mine = append(mine, e)
		}
	}
	if n := len(mine) - inkPerMember + 1; n > 0 {
		slices.SortFunc(mine, func(a, b *inkEntry) int { return a.seq - b.seq })
		old := map[*inkEntry]bool{}
		for _, e := range mine[:n] {
			old[e] = true
		}
		k.drop(func(e *inkEntry) bool { return old[e] })
	}
}

// since is what changed after change after (0 for a member that starts): everything, with
// Reset, for a member that missed removals the room no longer remembers, or that saw changes this
// room never made.
func (k *roomInk) since(after int) inkAnswer {
	a := inkAnswer{Seq: k.seq}
	if after > k.seq || after < k.floor {
		a.Reset, after = true, 0
	}
	var es []*inkEntry
	for _, e := range k.strokes {
		if e.seq > after {
			es = append(es, e)
		}
	}
	slices.SortFunc(es, func(a, b *inkEntry) int { return a.seq - b.seq })
	for _, e := range es {
		a.Strokes = append(a.Strokes, e.InkStroke) // its points are never changed, only replaced
	}
	if !a.Reset {
		for _, t := range k.gone {
			if t.seq > after {
				a.Gone = append(a.Gone, t.id)
			}
		}
	}
	return a
}

// serveInk is POST /ink: it takes the caller's strokes and answers what changed since it last
// asked, at once or, with Wait, once something does.
func (r *Room) serveInk(w http.ResponseWriter, req *http.Request) {
	var in inkRequest
	if json.NewDecoder(http.MaxBytesReader(w, req.Body, 512<<10)).Decode(&in) != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	limit := time.NewTimer(inkWait)
	defer limit.Stop()
	for first := true; ; first = false {
		r.mu.Lock()
		r.prune()
		m := r.byToken(in.Token)
		switch {
		case r.closed: // not told: its CoView hears it on its next poll of the room, and leaves
			r.mu.Unlock()
			http.Error(w, closedMsg, http.StatusUnauthorized)
			return
		case m == nil:
			r.mu.Unlock()
			http.Error(w, "你已不在房间里", http.StatusUnauthorized)
			return
		}
		now := r.now()
		m.seen = now
		if first {
			if in.Clear {
				r.ink.drop(func(e *inkEntry) bool { return e.From == m.ID })
			}
			took := false
			for _, s := range in.Strokes {
				took = r.ink.put(m, s, now) || took
			}
			r.ink.expire(now)
			if took {
				r.ink.changed()
			}
			if in.After < 0 { // a drawer sending: it follows the news with a request of its own
				seq := r.ink.seq
				r.mu.Unlock()
				json.NewEncoder(w).Encode(inkAnswer{Seq: seq})
				return
			}
		}
		a := r.ink.since(in.After)
		wake := r.ink.wake
		r.mu.Unlock()
		if !in.Wait || a.Reset || len(a.Strokes) > 0 || len(a.Gone) > 0 {
			json.NewEncoder(w).Encode(a)
			return
		}
		select {
		case <-wake:
		case <-limit.C:
			json.NewEncoder(w).Encode(a)
			return
		case <-req.Context().Done():
			return
		}
	}
}

// unit is v kept between 0 and 1; NaN is 0.
func unit(v float32) float32 {
	if v != v {
		return 0
	}
	return float32(math.Min(math.Max(float64(v), 0), 1))
}

// isColor reports whether c is a color as "#rrggbb".
func isColor(c string) bool {
	return len(c) == 7 && c[0] == '#' && strings.Trim(c[1:], "0123456789abcdefABCDEF") == ""
}

// --- the member's side ---

// startInk follows the room's ink, and sends ours, while we are in the room, once its owner's
// CoView is one with a pen. Call with c.mu held.
func (c *Controller) startInk() {
	if c.token == "" || c.state == nil || !slices.Contains(c.state.Features, featureInk) {
		return
	}
	c.inkMu.Lock()
	defer c.inkMu.Unlock()
	if c.inkToken == c.token {
		return
	}
	c.inkToken, c.inkYou, c.inkOut, c.inkClear = c.token, c.state.You, nil, false
	ctx, cancel := context.WithCancel(context.Background())
	c.inkCancel = cancel
	go c.followInk(ctx, c.roomURL, c.token)
	go c.sendInk(c.roomURL, c.token)
}

// stopInk forgets the room's ink: we left. Call with c.mu held.
func (c *Controller) stopInk() {
	c.inkMu.Lock()
	c.inkToken, c.inkYou, c.inkOut, c.inkClear = "", "", nil, false
	if c.inkCancel != nil {
		c.inkCancel()
		c.inkCancel = nil
	}
	c.inkMu.Unlock()
	c.overlay.post(overlayNews{reset: true})
}

// inking reports whether we still follow the room's ink as token.
func (c *Controller) inking(token string) bool {
	c.inkMu.Lock()
	defer c.inkMu.Unlock()
	return c.inkToken == token
}

// followInk asks the room for what was drawn, waiting each time until something is, and passes it
// to the overlay.
func (c *Controller) followInk(ctx context.Context, url, token string) {
	after := 0
	for c.inking(token) {
		var a inkAnswer
		if err := c.postWith(ctx, &c.inkClient, url, "/ink", inkRequest{Token: token, After: after, Wait: true}, &a); err != nil {
			if ctx.Err() != nil {
				return
			}
			time.Sleep(time.Second)
			continue
		}
		after = a.Seq
		c.inkMu.Lock()
		you := c.inkYou
		c.inkMu.Unlock()
		c.overlay.post(overlayNews{ink: &a, you: you})
	}
}

// sendInk sends what we drew to the room as it changes: what changed meanwhile goes together, at
// most once every inkSendGap.
func (c *Controller) sendInk(url, token string) {
	for {
		select {
		case <-c.inkKick:
		case <-time.After(time.Second):
		}
		c.inkMu.Lock()
		if c.inkToken != token {
			c.inkMu.Unlock()
			return
		}
		in := inkRequest{Token: token, After: -1, Clear: c.inkClear}
		for _, s := range c.inkOut {
			in.Strokes = append(in.Strokes, s)
		}
		c.inkOut, c.inkClear = nil, false
		c.inkMu.Unlock()
		if len(in.Strokes) == 0 && !in.Clear {
			continue
		}
		if err := c.post(url, "/ink", in, nil); err != nil { // put it back, under what changed since
			c.inkMu.Lock()
			if c.inkToken == token {
				for _, s := range in.Strokes {
					if _, newer := c.inkOut[s.ID]; !newer {
						if c.inkOut == nil {
							c.inkOut = map[string]InkStroke{}
						}
						c.inkOut[s.ID] = s
					}
				}
				c.inkClear = c.inkClear || in.Clear
			}
			c.inkMu.Unlock()
			time.Sleep(300 * time.Millisecond)
			c.kickInk()
			continue
		}
		time.Sleep(inkSendGap)
	}
}

func (c *Controller) kickInk() {
	select {
	case c.inkKick <- struct{}{}:
	default:
	}
}

// DrawInk sends a stroke of ours, new or grown, to the room soon. Its ID is a number of ours,
// unique while we are in the room. It never waits.
func (c *Controller) DrawInk(s InkStroke) {
	c.inkMu.Lock()
	if c.inkToken == "" {
		c.inkMu.Unlock()
		return
	}
	s.ID = c.inkYou + "-" + s.ID
	if c.inkOut == nil {
		c.inkOut = map[string]InkStroke{}
	}
	c.inkOut[s.ID] = s
	c.inkMu.Unlock()
	c.kickInk()
}

// ClearInk takes away all we drew, for everyone. It never waits.
func (c *Controller) ClearInk() {
	c.inkMu.Lock()
	if c.inkToken == "" {
		c.inkMu.Unlock()
		return
	}
	c.inkOut, c.inkClear = nil, true
	c.inkMu.Unlock()
	c.kickInk()
}
