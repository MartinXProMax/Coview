package main

// What CoView draws over the picture: bullet comments (弹幕) crossing it, and the pen's strokes
// (画笔), the room's and the user's own. Moonlight's window is a child of CoView's, and nothing
// CoView's window draws covers it, not even through DirectComposition (tried on 12-08: the
// picture hid it as soon as Moonlight's window moved in). So CoView opens a second, transparent
// window of its own, owned by the main one, and keeps it exactly over the picture: inside
// CoView's window, or over Moonlight's own once popped out. The mouse goes through it, but while
// the pen is on.
//
// While the user shares, the same window covers the shared window on their own screen, so they
// see what the others write and draw on it, and can draw there too. Our Sunshine captures only
// the shared window (Windows.Graphics.Capture), never what lies over it, so the overlay stays
// out of the picture; it is kept out of other captures too.

import (
	"math"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The choices of the settings, in the order the settings show them.
var (
	dmSizes       = []float32{.036, .046, .06} // the text's size, as a share of the picture's height
	dmSpeeds      = []float32{12, 8, 5.5}      // seconds to cross the picture
	dmAreas       = []float32{.25, .5, 1}      // how much of the picture, from its top, they cross
	penColors     = []string{"#ff3b30", "#ffd60a", "#34c759", "#0a84ff", "#bf5af2", "#ffffff"}
	penColorNames = []string{"红色", "黄色", "绿色", "蓝色", "紫色", "白色"}
	penWidths     = []float32{.005, .009, .015} // as a share of the picture's height
	penKeeps      = []int{5000, 15000, 0}       // milliseconds a stroke stays; 0 until cleared
	shapeNames    = []string{"自由画", "直线", "箭头", "方框", "圆圈"}
)

const (
	bulletWait  = 8 * time.Second // a bullet comment that finds no free line this long is dropped
	bulletRunes = 60              // a longer message goes up cut short
	uiFont      = "Segoe UI Variable Text, Segoe UI, Microsoft YaHei UI, PingFang SC, Noto Sans CJK SC"
)

// overlayState is the settings of the bullet comments and the pen, which the settings window, the
// bar under the picture and the overlay share. Like all signals, it lives on the UI goroutine,
// which every window shares.
type overlayState struct {
	danmakuOn, danmakuSend                *ui.Signal[bool]
	dmOnShare, inkOnShare                 *ui.Signal[bool]    // over the window the user shares, on their screen
	dmSize, dmSpeed, dmArea               *ui.Signal[int]     // indexes into dmSizes, dmSpeeds and dmAreas
	dmOpacity                             *ui.Signal[float64] // percent
	penOn                                 *ui.Signal[bool]
	penColor, penWidth, penShape, penKeep *ui.Signal[int]  // indexes into penColors, penWidths, inkShapes and penKeeps
	barOn                                 *ui.Signal[bool] // the sharer's toolbar shows on the shared window (ui_sharebar.go)
}

// savedOverlay is overlayState as prefs.json keeps it.
type savedOverlay struct {
	D DanmakuPrefs
	P PenPrefs
	B SharebarPrefs
}

func newOverlayState(p Prefs) *overlayState {
	d, pen := p.Danmaku, p.Pen
	opacity := float64(d.Opacity)
	if opacity == 0 {
		opacity = 90
	}
	return &overlayState{
		danmakuOn: ui.NewSignal(!d.Hide), danmakuSend: ui.NewSignal(!d.Private),
		dmOnShare: ui.NewSignal(!d.NotOnShare), inkOnShare: ui.NewSignal(!pen.NotOnShare),
		dmSize: ui.NewSignal(choice(d.Size, len(dmSizes), 1)), dmSpeed: ui.NewSignal(choice(d.Speed, len(dmSpeeds), 1)),
		dmArea: ui.NewSignal(choice(d.Area, len(dmAreas), 1)), dmOpacity: ui.NewSignal(min(max(opacity, 20), 100)),
		penOn:    ui.NewSignal(false),
		penColor: ui.NewSignal(choice(pen.Color, len(penColors), 0)), penWidth: ui.NewSignal(choice(pen.Width, len(penWidths), 1)),
		penShape: ui.NewSignal(choice(pen.Shape, len(inkShapes), 0)), penKeep: ui.NewSignal(choice(pen.Keep, len(penKeeps), 0)),
		barOn: ui.NewSignal(!p.ShareBar.Hide),
	}
}

// saved is the settings as prefs.json keeps them.
func (st *overlayState) saved() savedOverlay {
	return savedOverlay{
		D: DanmakuPrefs{Hide: !st.danmakuOn.Get(), Private: !st.danmakuSend.Get(), Size: st.dmSize.Get() + 1, Speed: st.dmSpeed.Get() + 1,
			Area: st.dmArea.Get() + 1, Opacity: int(st.dmOpacity.Get() + .5), NotOnShare: !st.dmOnShare.Get()},
		P: PenPrefs{Color: st.penColor.Get() + 1, Width: st.penWidth.Get() + 1, Shape: st.penShape.Get() + 1, Keep: st.penKeep.Get() + 1,
			NotOnShare: !st.inkOnShare.Get()},
		B: SharebarPrefs{Hide: !st.barOn.Get()},
	}
}

// overlayNews is what the controller passes the overlay: bullet comments, strokes, or a new picture.
type overlayNews struct {
	bullets []ChatMessage
	ink     *inkAnswer
	reset   bool   // the picture changed, or we left: everything drawn goes
	you     string // our member ID
	mode    bool   // it went from a picture to the shared window, or back
}

// bulletsIn is the messages of msgs that cross the picture.
func bulletsIn(msgs []ChatMessage) []ChatMessage {
	var out []ChatMessage
	for _, m := range msgs {
		if m.Danmaku && m.From != "" {
			out = append(out, m)
		}
	}
	return out
}

// overlayWindow is the window over the picture, and what it shows.
type overlayWindow struct {
	win    *mygo.Window // nil in tests
	hwnd   uintptr
	main   uintptr
	st     *overlayState
	draw   func(InkStroke) // sends a stroke of ours to the room (Controller.DrawInk)
	clear  func()          // takes ours away there (Controller.ClearInk)
	kick   func()          // asks the placer to look again (Controller.kick)
	resync func()          // asks the room for all its ink again (Controller.ResyncInk)

	// on the placer's goroutine
	shown   bool
	owner   uintptr     // the window it stays above: CoView's, or none while it follows a window of another program
	follow  atomic.Bool // it covers a window of another program, which tells nobody when it moves
	hidden  atomic.Bool // out of sight: bullet comments that come meanwhile are not kept for later
	onShare atomic.Bool // it covers the window the user shares, not a picture
	showOn  atomic.Bool // the settings show bullet comments or strokes over the window the user shares
	// busy: it has bullet comments or strokes to show, or the pen is on (set on the UI goroutine).
	// Over the shared window it shows only then, and overlayLinger after it last painted: a window
	// over a game, even a clear one, can keep Windows from handing the game's frames to the
	// display directly.
	busy    atomic.Bool
	painted atomic.Int64 // when it last painted, in Unix nanoseconds (UI goroutine)

	mu    sync.Mutex
	c     *ui.Context // once its view ran
	inbox []overlayNews

	// on the UI goroutine
	sharing *ui.Signal[bool] // onShare, as the view last took it up
	layer   ui.Element
	video   ui.Rect // the picture in the window, as last painted
	flying  []*bullet
	waiting []*bullet           // for a free line, oldest first
	ink     []*inkLine          // the strokes, oldest first
	theirs  map[string]*inkLine // the others' strokes, by ID
	drawing *inkLine            // ours, while the pen is down
	n       int                 // our strokes so far: the next one's ID
}

func newOverlay(st *overlayState, draw func(InkStroke), clear func()) *overlayWindow {
	return &overlayWindow{st: st, draw: draw, clear: clear, theirs: map[string]*inkLine{}, sharing: ui.NewSignal(false)}
}

// openOverlay makes the overlay, hidden until the placer has a picture for it to cover.
func (c *Controller) openOverlay(main *mygo.Window, st *overlayState) *overlayWindow {
	o := newOverlay(st, c.DrawInk, c.ClearInk)
	o.kick, o.resync = c.kick, c.ResyncInk
	o.main = main.NativeHandle()
	o.owner = o.main
	o.win = mygo.NewWindow(mygo.WindowOptions{Title: "CoView 弹幕和画笔", Width: 320, Height: 180, Parent: main,
		Frameless: true, Transparent: true, SkipTaskbar: true, DisableFocus: true, DisableShadow: true, IgnoreMouseEvents: true,
		DisableResize: true, DisableMinimize: true, DisableMaximize: true, DisableFullScreen: true, Hidden: true,
		Content: ui.View(o.view)})
	o.hwnd = o.win.NativeHandle()
	// It stays where it is when the main window moves: the placer moves it along
	for _, on := range []func(func()) func(){main.OnMove, main.OnResize, main.OnMinimize, main.OnRestore} {
		on(c.kick)
	}
	c.mu.Lock()
	c.overlay = o
	c.mu.Unlock()
	c.kick()
	// Moonlight's own window and the shared one move, come to the front and go behind others
	// without a word to CoView, so while the overlay covers one the placer looks about 60 times a second
	go func() {
		for range time.Tick(16 * time.Millisecond) {
			if o.follow.Load() {
				c.kick()
			}
		}
	}()
	return o
}

// coverViewer keeps the overlay exactly over the viewer's picture, inside CoView's window
// (embedded) or in Moonlight's own, and out of sight when there is none. The placer calls it each
// time it runs, after it placed the viewer; inside is whether the picture shows in the page now.
//
// Inside, the overlay is owned by CoView's window, which keeps it above that window and its
// children, Moonlight's among them. Over a window of Moonlight's own it is owned by nothing, as a
// window that Moonlight's owned would close with it, and it is kept right above that window in
// the order of windows instead, topmost when that one is.
func (o *overlayWindow) coverViewer(viewer uintptr, embedded, inside bool) {
	if o == nil || o.win == nil {
		return
	}
	o.setMode(false)
	alone := viewer != 0 && !embedded
	o.follow.Store(alone)
	var show bool
	if alone {
		show = windowVisible(viewer) && !windowMinimized(int64(viewer))
	} else {
		show = viewer != 0 && inside && !windowMinimized(int64(o.main))
	}
	if show {
		owner := o.main
		if alone {
			owner = 0
		}
		if owner != o.owner {
			setOwner(o.hwnd, owner)
			o.owner = owner
			if owner != 0 {
				stackOver(o.hwnd, owner)
			}
		}
		coverWindow(o.hwnd, viewer)
	}
	o.hidden.Store(!show)
	o.setShown(show)
	if show && alone {
		stackOver(o.hwnd, viewer)
	}
}

// coverShared keeps the overlay over the window the user shares (0: none), on their screen, while
// the settings show anything there and there is something to show. Like Moonlight's own window,
// it belongs to another program: the overlay is owned by nothing and kept right above it in the
// order of windows. It returns the window the sharer's toolbar goes above: the overlay while it
// shows, else target.
func (o *overlayWindow) coverShared(target uintptr) uintptr {
	if o == nil || o.win == nil {
		return target
	}
	o.setMode(target != 0)
	seen := target != 0 && o.showOn.Load() && windowVisible(target) && !windowMinimized(int64(target))
	o.hidden.Store(!seen)
	show := seen && (o.busy.Load() || time.Since(time.Unix(0, o.painted.Load())) < overlayLinger)
	o.follow.Store(show)
	if show {
		if o.owner != 0 {
			setOwner(o.hwnd, 0)
			o.owner = 0
		}
		coverFrame(o.hwnd, target)
	}
	o.setShown(show)
	if show {
		stackOver(o.hwnd, target)
		return o.hwnd
	}
	return target
}

// overlayLinger is how long the overlay stays over the shared window after its last frame, with
// nothing left to show, before it hides. Windows takes no frame from a window out of sight, and
// the frame it was handed last keeps the next one waiting once the window shows again, up to a
// second (mygo's renderer waits on the swap chain): hidden right after a frame, the overlay showed
// the next stroke a second late. By now Windows took that frame.
const overlayLinger = time.Second

// setMode tells the overlay whether it covers the shared window or a picture.
func (o *overlayWindow) setMode(share bool) {
	if o.onShare.Swap(share) != share {
		mygo.RunOnMain(func() { keepFromCapture(o.hwnd, share) }) // a window's own thread had better set it
		o.post(overlayNews{mode: true})
	}
}

func (o *overlayWindow) setShown(show bool) {
	if show != o.shown {
		o.shown = show
		if show {
			o.win.ShowInactive()
		} else {
			o.win.Hide()
		}
	}
}

// post hands the overlay news from any goroutine; its UI goroutine takes it up soon.
func (o *overlayWindow) post(n overlayNews) {
	if o == nil || len(n.bullets) == 0 && n.ink == nil && !n.reset && !n.mode {
		return
	}
	o.mu.Lock()
	o.inbox = append(o.inbox, n)
	c := o.c
	o.mu.Unlock()
	if c != nil {
		c.Post(o.drain)
	}
}

// drain takes up the news posted.
func (o *overlayWindow) drain() {
	o.mu.Lock()
	news := o.inbox
	o.inbox = nil
	o.mu.Unlock()
	if len(news) == 0 {
		return
	}
	o.sharing.Set(o.onShare.Load())
	now := o.now()
	for _, n := range news {
		if n.reset {
			o.ink, o.theirs, o.drawing = nil, map[string]*inkLine{}, nil
		}
		if !o.hidden.Load() && o.bulletsOn() {
			for _, m := range n.bullets {
				text := strings.Join(strings.Fields(m.Text), " ")
				if utf8.RuneCountInString(text) > bulletRunes {
					text = string([]rune(text)[:bulletRunes-1]) + "…"
				}
				o.waiting = append(o.waiting, &bullet{text: text, own: m.From == n.you, at: now})
			}
			if extra := len(o.waiting) - 100; extra > 0 {
				o.waiting = o.waiting[extra:]
			}
		}
		if a := n.ink; a != nil {
			o.takeInk(*a, n.you, now)
		}
	}
	o.layer.Repaint()
	o.checkBusy()
}

// checkBusy notes whether the overlay has anything to show, and has the placer show or hide it
// over the shared window when that changes. UI goroutine.
func (o *overlayWindow) checkBusy() {
	busy := o.st.penOn.Peek() || len(o.flying)+len(o.waiting) > 0 && o.bulletsOn() || len(o.ink) > 0 && o.inkOn()
	if o.busy.Swap(busy) != busy && o.kick != nil {
		o.kick()
	}
}

// takeInk brings the others' strokes in line with what the room says changed.
func (o *overlayWindow) takeInk(a inkAnswer, you string, now time.Time) {
	gone := map[*inkLine]bool{}
	for id, l := range o.theirs {
		if a.Reset {
			gone[l] = true
			delete(o.theirs, id)
		}
	}
	for _, id := range a.Gone {
		if l := o.theirs[id]; l != nil {
			gone[l] = true
			delete(o.theirs, id)
		}
	}
	if len(gone) > 0 {
		o.dropInk(func(l *inkLine) bool { return gone[l] })
	}
	lost := false
	for _, s := range a.Strokes {
		if s.From == you {
			continue // ours we have as we draw them
		}
		l := o.theirs[s.ID]
		if s.Start > 0 { // a free line grown: its points from s.Start on
			if l == nil || s.Start > len(l.Pts) {
				lost = true // we let it go, or missed some of it
				continue
			}
			if s.Start == len(l.Pts) {
				s.Pts = append(l.Pts, s.Pts...) // only this goroutine reads them
			} else {
				s.Pts = append(l.Pts[:s.Start:s.Start], s.Pts...)
			}
			s.Start = 0
		} else if len(s.Pts) == 0 {
			continue
		}
		if l == nil {
			l = &inkLine{}
			o.theirs[s.ID] = l
			o.ink = append(o.ink, l)
		}
		if s.Done && !l.Done {
			l.ended = now
		}
		l.grow(s, now, a.Reset)
	}
	if lost && o.resync != nil {
		o.resync()
	}
}

func (o *overlayWindow) dropInk(f func(*inkLine) bool) {
	keep := o.ink[:0]
	for _, l := range o.ink {
		if !f(l) {
			keep = append(keep, l)
		}
	}
	clear(o.ink[len(keep):])
	o.ink = keep
}

func (o *overlayWindow) now() time.Time {
	if o.c != nil {
		return o.c.Now()
	}
	return time.Now()
}

// overlayVeil is all but invisible, but not nothing: where a transparent window is fully clear,
// Windows may let the mouse through it, and the pen should work anywhere on the picture.
var overlayVeil = s.RGBA(0, 0, 0, 0.01)

// view is the overlay's content: one element over the whole window that paints, and the pen's
// toolbar while the pen is on.
func (o *overlayWindow) view() {
	c := ui.Current()
	c.Root().Style(s.Background(s.Transparent), s.Font(uiFont))
	st := o.st
	o.layer = ui.Box().Style(s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Bottom(0),
		s.Cursor(func() s.CursorShape {
			if st.penOn.Get() {
				return s.CursorCrosshair
			}
			return s.CursorDefault
		})).Draw(o.paint).OnPointer(o.pointer)
	o.toolbar(c)
	ui.Watch(func() bool { return st.dmOnShare.Get() && st.danmakuOn.Get() || st.inkOnShare.Get() }, func(on, _ bool) {
		o.showOn.Store(on)
		if o.kick != nil {
			o.kick()
		}
	})
	ui.Watch(st.penOn.Get, func(on, _ bool) {
		if o.win != nil {
			o.win.SetIgnoreMouseEvents(!on)
		}
		if !on {
			o.penUp()
		}
		o.checkBusy()
	})
	ui.Effect(func() { // what paint reads
		st.danmakuOn.Get()
		st.dmSize.Get()
		st.dmSpeed.Get()
		st.dmArea.Get()
		st.dmOpacity.Get()
		st.dmOnShare.Get()
		st.inkOnShare.Get()
		st.penOn.Get()
		o.sharing.Get()
		o.layer.Repaint()
		o.checkBusy()
	})
	o.mu.Lock()
	o.c = c
	o.mu.Unlock()
	o.drain()
}

// fitVideo is where Moonlight shows a 16:9 picture in a w×h window: as large as fits, centered.
func fitVideo(w, h float32) ui.Rect {
	const aspect = 16.0 / 9
	if w <= 0 || h <= 0 {
		return ui.Rect{}
	}
	if w/h > aspect {
		vw := h * aspect
		return ui.Rect{X: (w - vw) / 2, Y: 0, W: vw, H: h}
	}
	vh := w / aspect
	return ui.Rect{X: 0, Y: (h - vh) / 2, W: w, H: vh}
}

// coverVideo is the 16:9 picture our Sunshine makes of a w×h window, laid over that window: the
// window fills it one way, as large as fits and centered, and it reaches past the window the
// other. Where the others draw on the picture lands here on the shared window.
func coverVideo(w, h float32) ui.Rect {
	const aspect = 16.0 / 9
	if w <= 0 || h <= 0 {
		return ui.Rect{}
	}
	if w/h > aspect {
		vh := w / aspect
		return ui.Rect{X: 0, Y: (h - vh) / 2, W: w, H: vh}
	}
	vw := h * aspect
	return ui.Rect{X: (w - vw) / 2, Y: 0, W: vw, H: h}
}

// frames are, in a w×h overlay, where the picture shows (bullet comments cross it, and the pen's
// toolbar sits on it) and the 16:9 picture that strokes are placed in. Over a picture, both are
// the picture; over the shared window, the first is the window.
func frames(w, h float32, share bool) (shows, video ui.Rect) {
	if share {
		return ui.Rect{W: w, H: h}, coverVideo(w, h)
	}
	v := fitVideo(w, h)
	return v, v
}

// bulletsOn and inkOn: the settings show them where the overlay is now. UI goroutine.
func (o *overlayWindow) bulletsOn() bool {
	return o.st.danmakuOn.Peek() && (!o.sharing.Peek() || o.st.dmOnShare.Peek())
}
func (o *overlayWindow) inkOn() bool { return !o.sharing.Peek() || o.st.inkOnShare.Peek() }

func (o *overlayWindow) paint(p *ui.Painter, r ui.Rect) {
	now := p.Now()
	shows, video := frames(r.W, r.H, o.sharing.Peek())
	o.video = video
	at := func(f ui.Rect) ui.Rect { return ui.Rect{X: r.X + f.X, Y: r.Y + f.Y, W: f.W, H: f.H} }
	if o.st.penOn.Peek() {
		p.Fill(r, overlayVeil, 0)
	}
	next := time.Duration(-1)
	p.Clip(at(shows), 0, func() { // nothing spills off the picture
		next = soonest(o.paintInk(p, at(video), now), o.paintBullets(p, at(shows), now))
	})
	switch {
	case next == 0:
		p.AnimationFrame()
	case next > 0:
		p.RepaintAfter(next)
	}
	o.painted.Store(time.Now().UnixNano())
	o.checkBusy() // the last stroke faded, or the last bullet comment flew off
}

// soonest is the sooner of two times to paint again, where -1 is never.
func soonest(a, b time.Duration) time.Duration {
	switch {
	case a < 0:
		return b
	case b < 0:
		return a
	}
	return min(a, b)
}

// bullet is a bullet comment: waiting for a free line, then crossing the picture on it.
type bullet struct {
	text  string
	own   bool
	at    time.Time // when it came
	start time.Time // when it set off from the right edge
	lane  int
	size  float32 // shaped at
	w, h  float32
	paint func(p *ui.Painter, x, y float32, c s.Color)
}

func (b *bullet) shape(p *ui.Painter, size float32) {
	if b.paint != nil && b.size == size {
		return
	}
	l := p.ShapeText(b.text, s.Of(s.FontSize(size), s.FontWeight(s.Semibold), s.Font(uiFont)), 0)
	b.size, b.w, b.h = size, l.Width, l.Height
	b.paint = func(p *ui.Painter, x, y float32, c s.Color) { p.Text(l, x, y, c) }
}

// paintBullets moves the bullet comments along: all at one speed, so none catches up with the
// one ahead on its line, and each waiting one sets off on the first line with room at the right
// edge. It returns when to paint again.
func (o *overlayWindow) paintBullets(p *ui.Painter, vr ui.Rect, now time.Time) time.Duration {
	st := o.st
	if !o.bulletsOn() || vr.W <= 0 || vr.H <= 0 {
		o.flying, o.waiting = nil, nil
		return -1
	}
	size := min(max(vr.H*dmSizes[st.dmSize.Peek()], 13), 60)
	lineH := size * 1.45
	lanes := max(1, int(vr.H*dmAreas[st.dmArea.Peek()]/lineH))
	speed := vr.W / dmSpeeds[st.dmSpeed.Peek()]
	alpha := float32(st.dmOpacity.Peek() / 100)
	right := vr.X + vr.W
	x := func(b *bullet) float32 { return right - speed*float32(now.Sub(b.start).Seconds()) }

	tails := make([]float32, lanes) // where the last on each line ends
	for i := range tails {
		tails[i] = -math.MaxFloat32
	}
	for _, b := range o.flying {
		b.shape(p, size)
		if b.lane < lanes {
			tails[b.lane] = max(tails[b.lane], x(b)+b.w)
		}
	}
	waiting := o.waiting[:0]
	for _, b := range o.waiting {
		if now.Sub(b.at) > bulletWait {
			continue
		}
		b.shape(p, size)
		lane := -1
		for i, t := range tails {
			if t+size*1.5 <= right {
				lane = i
				break
			}
		}
		if lane < 0 {
			waiting = append(waiting, b)
			continue
		}
		b.start, b.lane, tails[lane] = now, lane, right+b.w
		o.flying = append(o.flying, b)
	}
	clear(o.waiting[len(waiting):])
	o.waiting = waiting

	flying := o.flying[:0]
	edge := max(1, size/20)
	for _, b := range o.flying {
		bx := x(b)
		if bx+b.w < vr.X || b.lane >= lanes {
			continue
		}
		flying = append(flying, b)
		y := vr.Y + float32(b.lane)*lineH + (lineH-b.h)/2
		if b.own { // the user's own, boxed, as players show one's own comments
			p.Border(ui.Rect{X: bx - 5, Y: y - 2, W: b.w + 10, H: b.h + 4}, s.RGBA(255, 255, 255, alpha*.85), 1.5, 6)
		}
		for _, d := range [][2]float32{{-edge, 0}, {edge, 0}, {0, -edge}, {0, edge}} {
			b.paint(p, bx+d[0], y+d[1], s.RGBA(0, 0, 0, alpha*.8))
		}
		b.paint(p, bx, y, s.RGBA(255, 255, 255, alpha))
	}
	clear(o.flying[len(flying):])
	o.flying = flying
	if len(o.flying)+len(o.waiting) > 0 {
		return 0
	}
	return -1
}

// inkLine is a stroke as the overlay has it: one of ours, or one the room passed on.
type inkLine struct {
	InkStroke
	mine  bool
	seen  time.Time // when it last changed here
	ended time.Time // when it came done here; zero while it is drawn
	// Another's line comes in pieces, as often as the network lets it: drawn as they come, it grew
	// in jerks. It grows smoothly instead, over pace from when its last piece came (seen): from
	// what it showed then (from points of a free line, a shape's far end at fromEnd) to all of it.
	from    float64
	fromEnd [2]float32
	pace    time.Duration
}

// How long another's line takes to show a piece that came: about as long as the pieces take to
// come, which it shows them one piece late. The first piece takes inkPaceFirst.
const (
	inkPaceFirst = 50 * time.Millisecond
	inkPaceMin   = 16 * time.Millisecond
	inkPaceMax   = 150 * time.Millisecond
)

// grow takes in s, the line as it came now, and has it grow smoothly from what it shows to all of
// it; at once when it comes whole, or anew (a new line, gone or done is drawn at once).
func (l *inkLine) grow(s InkStroke, now time.Time, whole bool) {
	if len(l.Pts) == 0 || whole {
		l.InkStroke, l.seen, l.pace = s, now, 0
		if !whole && !s.Done && s.Shape == inkShapes[0] {
			l.from, l.pace = 0, inkPaceFirst
		}
		return
	}
	shown := l.showing(now)
	gap := min(max(now.Sub(l.seen), inkPaceMin), inkPaceMax)
	if l.pace > 0 {
		gap = (l.pace + gap) / 2
	}
	l.from, l.fromEnd = float64(len(shown.Pts)), shown.Pts[len(shown.Pts)-1]
	if shown.Shape == inkShapes[0] && len(shown.Pts) > 1 && len(shown.Pts) <= len(l.Pts) && shown.Pts[len(shown.Pts)-1] != l.Pts[len(shown.Pts)-1] {
		l.from-- // the last one shown is partway to the next
		a, b := l.Pts[len(shown.Pts)-2], l.Pts[len(shown.Pts)-1]
		z := shown.Pts[len(shown.Pts)-1]
		if d := math.Hypot(float64(b[0]-a[0]), float64(b[1]-a[1])); d > 0 {
			l.from += math.Hypot(float64(z[0]-a[0]), float64(z[1]-a[1])) / d
		}
	}
	l.InkStroke, l.seen, l.pace = s, now, gap
	l.from = min(l.from, float64(len(s.Pts)))
}

// showing is as much of the line as shows at now.
func (l *inkLine) showing(now time.Time) InkStroke {
	f := 1.0
	if l.pace > 0 {
		f = float64(now.Sub(l.seen)) / float64(l.pace)
	}
	if l.mine || f >= 1 || len(l.Pts) == 0 {
		return l.InkStroke
	}
	f = max(f, 0)
	s := l.InkStroke
	if s.Shape != inkShapes[0] {
		a, z := l.fromEnd, s.Pts[len(s.Pts)-1]
		end := [2]float32{a[0] + (z[0]-a[0])*float32(f), a[1] + (z[1]-a[1])*float32(f)}
		s.Pts = [][2]float32{s.Pts[0], end}
		return s
	}
	n := l.from + (float64(len(s.Pts))-l.from)*f // points shown, the last maybe partway
	k := min(max(int(n), 1), len(s.Pts))
	pts := s.Pts[:k:k]
	if t := n - float64(k); t > 0 && k < len(s.Pts) {
		a, b := s.Pts[k-1], s.Pts[k]
		pts = append(pts, [2]float32{a[0] + (b[0]-a[0])*float32(t), a[1] + (b[1]-a[1])*float32(t)})
	}
	s.Pts = pts
	return s
}

// paintInk draws the strokes, fading those whose time is running out, and returns when to paint
// again. Where the settings hide strokes, their time runs out all the same.
func (o *overlayWindow) paintInk(p *ui.Painter, vr ui.Rect, now time.Time) time.Duration {
	show := o.inkOn()
	next := time.Duration(-1)
	keep := o.ink[:0]
	for _, l := range o.ink {
		alpha := float32(1)
		switch {
		case !l.Done && !l.mine && now.Sub(l.seen) > inkStale:
			delete(o.theirs, l.ID)
			continue
		case l.Done && l.Life > 0:
			left := time.Duration(l.Life)*time.Millisecond - now.Sub(l.ended)
			if left <= 0 {
				if !l.mine {
					delete(o.theirs, l.ID)
				}
				continue
			}
			if left > time.Second {
				next = soonest(next, left-time.Second)
			} else {
				alpha, next = float32(left.Seconds()), 0
			}
		}
		keep = append(keep, l)
		if !show {
			continue
		}
		shown := l.showing(now)
		if len(shown.Pts) != len(l.Pts) || shown.Pts[len(shown.Pts)-1] != l.Pts[len(l.Pts)-1] {
			next = 0 // still growing
		}
		drawStroke(p, shown, vr, alpha)
		if !l.mine && !l.Done {
			nameTag(p, shown, vr)
		}
	}
	clear(o.ink[len(keep):])
	o.ink = keep
	return next
}

// drawStroke draws a stroke over the picture at vr.
func drawStroke(p *ui.Painter, l InkStroke, vr ui.Rect, alpha float32) {
	if len(l.Pts) == 0 {
		return
	}
	r, g, b := hexRGB(l.Color)
	c := s.RGBA(r, g, b, alpha)
	w := max(1.5, l.Width*vr.H)
	at := func(pt [2]float32) [2]float32 { return [2]float32{vr.X + pt[0]*vr.W, vr.Y + pt[1]*vr.H} }
	a, z := at(l.Pts[0]), at(l.Pts[len(l.Pts)-1])
	switch l.Shape {
	case "line":
		p.StrokePolyline([][2]float32{a, z}, w, c)
	case "arrow":
		p.StrokePolyline([][2]float32{a, z}, w, c)
		dx, dy := z[0]-a[0], z[1]-a[1]
		if n := float32(math.Hypot(float64(dx), float64(dy))); n > 1 {
			head := min(max(12, w*4), n*.6)
			ux, uy := dx/n, dy/n
			const sin, cos = .4695, .8829 // 28°
			h1 := [2]float32{z[0] - head*(ux*cos-uy*sin), z[1] - head*(uy*cos+ux*sin)}
			h2 := [2]float32{z[0] - head*(ux*cos+uy*sin), z[1] - head*(uy*cos-ux*sin)}
			p.StrokePolyline([][2]float32{h1, z, h2}, w, c)
		}
	case "rect":
		p.StrokePolyline([][2]float32{a, {z[0], a[1]}, z, {a[0], z[1]}, a}, w, c)
	case "ellipse":
		cx, cy := (a[0]+z[0])/2, (a[1]+z[1])/2
		rx, ry := float32(math.Abs(float64(z[0]-a[0])))/2, float32(math.Abs(float64(z[1]-a[1])))/2
		pts := make([][2]float32, 65)
		for i := range pts {
			t := 2 * math.Pi * float64(i) / 64
			pts[i] = [2]float32{cx + rx*float32(math.Cos(t)), cy + ry*float32(math.Sin(t))}
		}
		p.StrokePolyline(pts, w, c)
	default:
		if len(l.Pts) == 1 {
			p.Fill(ui.Rect{X: a[0] - w/2, Y: a[1] - w/2, W: w, H: w}, c, w/2)
			return
		}
		pts := make([][2]float32, len(l.Pts))
		for i, pt := range l.Pts {
			pts[i] = at(pt)
		}
		p.StrokePolyline(pts, w, c)
	}
}

// nameTag says who draws a stroke, beside its pen.
func nameTag(p *ui.Painter, l InkStroke, vr ui.Rect) {
	pt := l.Pts[len(l.Pts)-1]
	x, y := vr.X+pt[0]*vr.W+10, vr.Y+pt[1]*vr.H+10
	t := p.ShapeText(l.Name, s.Of(s.FontSize(12), s.FontWeight(s.Medium), s.Font(uiFont)), 0)
	h := t.Height + 6
	p.Fill(ui.Rect{X: x, Y: y, W: t.Width + 24, H: h}, s.RGBA(0, 0, 0, .62), h/2)
	r, g, b := hexRGB(l.Color)
	p.Fill(ui.Rect{X: x + 8, Y: y + h/2 - 3, W: 6, H: 6}, s.RGBA(r, g, b, 1), 3)
	p.Text(t, x+18, y+3, s.RGBA(255, 255, 255, 1))
}

// hexRGB reads "#rrggbb"; anything else is red.
func hexRGB(c string) (r, g, b uint8) {
	if !isColor(c) {
		c = penColors[0]
	}
	v, _ := strconv.ParseUint(c[1:], 16, 32)
	return uint8(v >> 16), uint8(v >> 8), uint8(v)
}

// pointer draws with the pen while it is on: a stroke from where the button goes down to where it
// comes up, which goes to the room as it grows.
func (o *overlayWindow) pointer(ev ui.PointerEvent) {
	if !o.st.penOn.Peek() || o.video.W <= 0 {
		return
	}
	pt := [2]float32{unit((ev.X - o.video.X) / o.video.W), unit((ev.Y - o.video.Y) / o.video.H)}
	switch ev.Kind {
	case ui.PointerPress:
		if ev.Button != 0 {
			return
		}
		o.penUp()
		st := o.st
		o.penDown(pt, InkStroke{Color: penColors[st.penColor.Peek()], Width: penWidths[st.penWidth.Peek()],
			Shape: inkShapes[st.penShape.Peek()], Life: penKeeps[st.penKeep.Peek()]})
	case ui.PointerMove:
		l := o.drawing
		if l == nil {
			return
		}
		if l.Shape != inkShapes[0] {
			l.Pts = [][2]float32{l.Pts[0], pt} // a new slice: the one sent may still be on its way
		} else {
			last := l.Pts[len(l.Pts)-1]
			if math.Hypot(float64((pt[0]-last[0])*o.video.W), float64((pt[1]-last[1])*o.video.H)) < 1.5 {
				return
			}
			if len(l.Pts) >= inkMaxPoints { // as long as a line goes: it goes on as a new one
				o.penUp()
				o.penDown(last, l.InkStroke)
				l = o.drawing
			}
			l.Pts = append(l.Pts, pt) // past the length sent, so what was sent stays as it was
		}
	case ui.PointerRelease, ui.PointerCancel:
		if o.drawing == nil {
			return
		}
		o.penUp()
		o.layer.Repaint()
		return
	default:
		return
	}
	o.send(o.drawing)
	o.layer.Repaint()
}

// penDown starts a stroke of ours at pt, drawn as like is.
func (o *overlayWindow) penDown(pt [2]float32, like InkStroke) {
	o.n++
	o.drawing = &inkLine{InkStroke: InkStroke{ID: strconv.Itoa(o.n), Color: like.Color, Width: like.Width,
		Shape: like.Shape, Life: like.Life, Pts: [][2]float32{pt}}, mine: true, seen: o.now()}
	o.ink = append(o.ink, o.drawing)
}

// penUp ends the stroke being drawn, if any.
func (o *overlayWindow) penUp() {
	if l := o.drawing; l != nil {
		l.Done, l.ended, o.drawing = true, o.now(), nil
		o.send(l)
	}
}

func (o *overlayWindow) send(l *inkLine) {
	if o.draw != nil && l != nil {
		o.draw(l.InkStroke)
	}
}

// clearMine takes away what we drew, here and for everyone.
func (o *overlayWindow) clearMine() {
	o.drawing = nil
	o.dropInk(func(l *inkLine) bool { return l.mine })
	if o.clear != nil {
		o.clear()
	}
	o.layer.Repaint()
	o.checkBusy()
}

var (
	icPen     = lucide(`<path d="M12 20h9"/><path d="M16.376 3.622a1 1 0 0 1 3.002 3.002L7.368 18.635a2 2 0 0 1-.855.506l-2.872.838a.5.5 0 0 1-.62-.62l.838-2.872a2 2 0 0 1 .506-.854z"/>`)
	icDanmaku = lucide(`<path d="M21 15a2 2 0 0 1-2 2H7l-4 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2z"/><path d="M13 8H7"/><path d="M17 12H7"/>`)
	icNoDm    = lucide(`<path d="M21 15V5a2 2 0 0 0-2-2H9"/><path d="m2 2 20 20"/><path d="M3.6 3.6c-.4.3-.6.8-.6 1.4v16l4-4h10"/>`)
	icEraser  = lucide(`<path d="m7 21-4.3-4.3c-1-1-1-2.5 0-3.4l9.6-9.6c1-1 2.5-1 3.4 0l5.6 5.6c1 1 1 2.5 0 3.4L13 21"/><path d="M22 21H7"/><path d="m5 11 9 9"/>`)
	// the shapes, in the order of inkShapes
	icShapes = []*ui.SVG{
		lucide(`<path d="M3 17c3-6 5-9 7-6s1 6 4 5 4-6 7-9"/>`),
		lucide(`<path d="M5 19 19 5"/>`),
		lucide(`<path d="M7 17 17 7"/><path d="M8 7h9v9"/>`),
		lucide(`<rect width="16" height="14" x="4" y="5" rx="1.5"/>`),
		lucide(`<ellipse cx="12" cy="12" rx="9" ry="7"/>`),
	}
)

// The pen's toolbar, dark whatever the theme, as it sits over the picture.
var (
	cToolText = s.RGBA(255, 255, 255, .78)
	toolBtn   = s.Of(s.Width(30), s.Height(30), s.NoShrink(true), s.Justify(s.Center), s.Align(s.Center), s.Radius(8), s.TextColor(cToolText),
		s.Cursor(s.CursorPointer), ui.Animate(press), s.Hover(s.Background(s.RGBA(255, 255, 255, .12)), s.TextColor(s.Hex("#ffffff"))),
		s.Pressed(s.Scale(.94)), s.Checked(s.Background(s.RGBA(255, 255, 255, .22)), s.TextColor(s.Hex("#ffffff"))))
)

// toolbar is the pen's: its color, width and shape, taking away what the user drew, and leaving
// the pen, at the bottom of the picture, where bullet comments do not cross. Over the window the
// user shares, the sharer's toolbar has them instead, while it is on (ui_sharebar.go).
func (o *overlayWindow) toolbar(c *ui.Context) {
	st := o.st
	pic := ui.NewMemo(func() ui.Rect {
		sz := c.Size().Get()
		shows, _ := frames(sz.Width, sz.Height, o.sharing.Get())
		return shows
	})
	ui.Show(func() bool { return st.penOn.Get() && !(o.sharing.Get() && st.barOn.Get()) }, func() {
		ui.Row().PassThrough(true).Style(s.Position(s.Absolute), s.Justify(s.Center), s.Dynamic(func() s.Attr {
			r := pic.Get()
			return s.Of(s.Left(r.X), s.Bottom(c.Size().Get().Height-r.Y-r.H+12), s.Width(s.Px(r.W)))
		})).Children(func() {
			// on a small picture it takes two rows
			ui.Row().Label("画笔工具").Style(s.Wrap(true), s.Justify(s.Center), s.MaxWidth(func() s.Length { return s.Px(max(0, pic.Get().W-16)) }),
				toolCard, ui.Animate(quick), s.Enter(s.Opacity(0), s.Y(8)), s.Exit(s.Opacity(0))).Children(func() {
				penTools(st, o.clearMine, func() string {
					if o.sharing.Get() {
						return "退出画笔（Esc 或 " + hkPen.name + "）"
					}
					return "退出画笔（P）"
				})
			})
		})
	})
}

// toolCard is the dark card the pen's tools sit on, over the picture or the shared window.
var toolCard = s.Of(s.Gap(2), s.Padding(6), s.Radius(12), s.Background(s.RGBA(22, 23, 28, .88)),
	s.BorderWidth(1), s.BorderColor(s.RGBA(255, 255, 255, .1)), s.Shadow(s.BoxShadow{Y: 8, Blur: 24, Spread: -6, Color: s.RGBA(0, 0, 0, .5)}))

// penTools are the pen's buttons: its colors, widths and shapes, the eraser, which takes away what
// the user drew (clearMine), and leaving the pen, whose tooltip is exitTip.
func penTools(st *overlayState, clearMine func(), exitTip func() string) {
	sep := func() {
		ui.Box().Style(s.Width(1), s.Height(18), s.Margin(0, 4), s.Background(s.RGBA(255, 255, 255, .18)))
	}
	pick := func(sig *ui.Signal[int], i int, name string, look func()) {
		ui.ButtonBase().Label(name).Tooltip(name).Selected(func() bool { return sig.Get() == i }).Style(toolBtn).
			OnClick(func() { sig.Set(i) }).Children(look)
	}
	for i, col := range penColors {
		pick(st.penColor, i, penColorNames[i], func() {
			ui.Box().Style(s.Width(16), s.Height(16), s.Radius(8), s.Background(s.Hex(col)),
				s.When(func() bool { return st.penColor.Get() == i }, s.Shadow(s.BoxShadow{Spread: 2, Color: s.Hex("#ffffff")})))
		})
	}
	sep()
	for i, name := range []string{"细", "中", "粗"} {
		pick(st.penWidth, i, name, func() {
			d := float32(4 + 3*i)
			ui.Box().Style(s.Width(d), s.Height(d), s.Radius(d/2), s.Background(s.Hex("#ffffff")))
		})
	}
	sep()
	for i, ic := range icShapes {
		pick(st.penShape, i, shapeNames[i], func() { icon(ic, 18) })
	}
	sep()
	ui.ButtonBase().Label("清除我画的").Tooltip("清除我画的").Style(toolBtn).OnClick(clearMine).Children(func() { icon(icEraser, 18) })
	ui.ButtonBase().Label("退出画笔").Tooltip(exitTip).Style(toolBtn).OnClick(func() { st.penOn.Set(false) }).Children(func() { icon(icX, 18) })
}
