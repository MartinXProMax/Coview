package main

// sfx.go: the sound effects board (音效板): short sounds a member plays to the whole room, as
// Soundpad does, but each CoView plays them itself rather than through anyone's microphone, at
// its own 音效 level, clean and at once.
//
// The owner's room keeps the sounds members played, by their hash (POST /sfx put), and says who
// plays what to members waiting on it (POST /sfx wait, a long poll as /ink's). A member's CoView
// fetches a sound it lacks once (get) and keeps it in sfx\ of its data folder, by hash; the
// board's own sounds (sfx_builtin.go) it makes itself.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/audio"

	"coview/voice"
)

// featureSfx: the owner's CoView passes sound effects on (POST /sfx), 0.4.0 on.
const featureSfx = "sfx"

const (
	maxSfxBytes  = 1 << 20          // one sound's file
	maxSfxLen    = 10 * time.Second // how long one plays at most
	maxPads      = 24               // sounds on one board
	maxPadName   = 12               // characters of a sound's name
	sfxRoomBytes = 48 << 20         // what the room keeps of all sounds; the least recently played go first
	sfxKeep      = 32               // plays the room remembers, for long polls that come back late
	sfxBurst     = 4                // plays one member may make...
	sfxWindow    = 3 * time.Second  // ...within this long
	sfxWait      = 10 * time.Second // a long poll waits at most this long
	sfxDecoded   = 64 << 20         // bytes of decoded sounds a CoView keeps in memory
)

// Pad is one sound of the effects board.
type Pad struct {
	Name string `json:"name"`
	Hash string `json:"hash"` // sfxHash of its file, which is sfx\<hash> in the data folder
}

// SfxPlay is one play of a sound effect in the room.
type SfxPlay struct {
	Seq  int    `json:"seq"`
	From string `json:"from"` // who played it, by member ID
	Name string `json:"name"` // what the player calls it
	Hash string `json:"hash"`
}

// sfxRequest is POST /sfx's: Action put (Hash and Data, the sound's file), get (Hash), play
// (Hash and Name) or wait (the plays after After; After -1 answers at once with only the last Seq).
type sfxRequest struct {
	Token  string `json:"token"`
	Action string `json:"action"`
	Hash   string `json:"hash,omitempty"`
	Name   string `json:"name,omitempty"`
	Data   []byte `json:"data,omitempty"`
	After  int    `json:"after"`
}

// sfxAnswer is what POST /sfx answers: the last play's Seq, the plays asked for, a sound's file.
type sfxAnswer struct {
	Seq   int       `json:"seq"`
	Plays []SfxPlay `json:"plays,omitempty"`
	Data  []byte    `json:"data,omitempty"`
}

// errSfxMissing is the room's answer to playing a sound it does not have yet: put it, and play again.
const errSfxMissing = "房间里还没有这个音效"

// roomSfx is the room's side of the effects: the sounds, and the last plays. Under Room.mu.
type roomSfx struct {
	files map[string]*sfxFile
	bytes int
	plays []SfxPlay
	seq   int
	sent  map[string][]time.Time // when each member last played, for sfxBurst
	wake  chan struct{}          // closes, and is replaced, at each play
}

type sfxFile struct {
	data []byte
	used time.Time
}

func newRoomSfx() roomSfx {
	return roomSfx{files: map[string]*sfxFile{}, sent: map[string][]time.Time{}, wake: make(chan struct{})}
}

func (x *roomSfx) changed() {
	close(x.wake)
	x.wake = make(chan struct{})
}

// put keeps a sound, letting the least recently played go while there are too many.
func (x *roomSfx) put(hash string, data []byte, now time.Time) {
	if f := x.files[hash]; f != nil {
		f.used = now
		return
	}
	x.files[hash] = &sfxFile{data: data, used: now}
	x.bytes += len(data)
	for x.bytes > sfxRoomBytes {
		oldest := ""
		for h, f := range x.files {
			if h != hash && (oldest == "" || f.used.Before(x.files[oldest].used)) {
				oldest = h
			}
		}
		if oldest == "" {
			return
		}
		x.bytes -= len(x.files[oldest].data)
		delete(x.files, oldest)
	}
}

// canPlay notes a play by member id now, unless it played sfxBurst within sfxWindow.
func (x *roomSfx) canPlay(id string, now time.Time) bool {
	t := x.sent[id]
	ok := burst(&t, now)
	x.sent[id] = t
	return ok
}

// burst notes a play now in times, the plays before it, unless sfxBurst of them were within sfxWindow.
func burst(times *[]time.Time, now time.Time) bool {
	recent := (*times)[:0]
	for _, t := range *times {
		if now.Sub(t) < sfxWindow {
			recent = append(recent, t)
		}
	}
	*times = recent
	if len(recent) >= sfxBurst {
		return false
	}
	*times = append(recent, now)
	return true
}

func (x *roomSfx) after(seq int) []SfxPlay {
	i := slices.IndexFunc(x.plays, func(p SfxPlay) bool { return p.Seq > seq })
	if i < 0 {
		return nil
	}
	return slices.Clone(x.plays[i:])
}

// checkSfx makes sure data is a sound CoView plays, and short enough.
func checkSfx(data []byte) error {
	if len(data) > maxSfxBytes {
		return fmt.Errorf("文件太大（最多 %d KB）", maxSfxBytes>>10)
	}
	d, _, err := audio.NewDecoder(bytes.NewReader(data))
	if err != nil {
		return errors.New("不是能播放的声音文件（mp3、flac、ogg、m4a、wav）")
	}
	rate := d.SampleRate()
	if rate <= 0 || d.Channels() <= 0 {
		return errors.New("声音文件读不出来")
	}
	limit := int64(maxSfxLen.Seconds() * float64(rate))
	if n := d.Len(); n > limit {
		return fmt.Errorf("太长了（最多 %d 秒）", int(maxSfxLen.Seconds()))
	} else if n > 0 {
		return nil
	}
	// a length it does not know: count
	buf := make([]float32, 4096*d.Channels())
	var frames int64
	for frames <= limit {
		n, err := d.Read(buf)
		frames += int64(n / d.Channels())
		if err == io.EOF || n == 0 {
			return nil
		}
		if err != nil {
			return errors.New("声音文件坏了")
		}
	}
	return fmt.Errorf("太长了（最多 %d 秒）", int(maxSfxLen.Seconds()))
}

// serveSfx is POST /sfx.
func (r *Room) serveSfx(w http.ResponseWriter, req *http.Request) {
	var in sfxRequest
	if json.NewDecoder(http.MaxBytesReader(w, req.Body, maxSfxBytes*3/2+4096)).Decode(&in) != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if in.Action == "put" { // checked before the lock: decoding takes a moment
		if sfxHash(in.Data) != in.Hash {
			http.Error(w, "音效传坏了", http.StatusBadRequest)
			return
		}
		if err := checkSfx(in.Data); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	limit := time.NewTimer(sfxWait)
	defer limit.Stop()
	for {
		r.mu.Lock()
		r.prune()
		m := r.byToken(in.Token)
		switch {
		case r.closed:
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
		x := &r.sfx
		var out sfxAnswer
		code, msg := 0, ""
		switch in.Action {
		case "put":
			x.put(in.Hash, in.Data, now)
		case "get":
			if f := x.files[in.Hash]; f != nil {
				out.Data = f.data
			} else {
				code, msg = http.StatusNotFound, "房间里没有这个音效"
			}
		case "play":
			switch f := x.files[in.Hash]; {
			case f == nil:
				code, msg = http.StatusPreconditionFailed, errSfxMissing
			case !x.canPlay(m.ID, now):
				code, msg = http.StatusTooManyRequests, "音效按得太快了，歇一下"
			default:
				f.used = now
				x.seq++
				x.plays = append(x.plays, SfxPlay{Seq: x.seq, From: m.ID, Name: cleanText(in.Name, maxPadName), Hash: in.Hash})
				if len(x.plays) > sfxKeep {
					x.plays = slices.Delete(x.plays, 0, len(x.plays)-sfxKeep)
				}
				x.changed()
			}
		case "wait":
			if in.After >= 0 {
				out.Plays = x.after(in.After)
			}
		default:
			code, msg = http.StatusBadRequest, "unknown action"
		}
		out.Seq = x.seq
		wake := x.wake
		r.mu.Unlock()
		switch {
		case code != 0:
			http.Error(w, msg, code)
			return
		case in.Action != "wait" || in.After < 0 || len(out.Plays) > 0:
			json.NewEncoder(w).Encode(out)
			return
		}
		select {
		case <-wake:
		case <-limit.C:
			json.NewEncoder(w).Encode(out)
			return
		case <-req.Context().Done():
			return
		}
	}
}

// --- the member's side ---

// SfxView is the effects board in the window.
type SfxView struct {
	Can  bool   `json:"can"` // the owner's CoView passes effects on, and this one has sound
	Pads []Pad  `json:"pads"`
	Hear bool   `json:"hear"` // the others' effects play here
	Keys bool   `json:"keys"` // Ctrl+Alt+1-9 play the first nine
	Last string `json:"last"` // who played what last, for a few seconds: "小明：掌声"
}

// sfxLastFor is how long the board says who played what last.
const sfxLastFor = 4 * time.Second

// pads is the board: the user's, or the board's own sounds before the user changed it.
func (p SoundPrefs) pads() []Pad {
	if p.PadsSet {
		return p.Pads
	}
	pads, _ := builtins()
	return pads
}

func sfxDir(dataDir string) string { return filepath.Join(dataDir, "sfx") }

// canSfx: the room passes effects on and we can play sound. Call with c.mu held.
func (c *Controller) canSfx() bool {
	return voice.Available() && c.state != nil && slices.Contains(c.state.Features, featureSfx)
}

// sfxFile is a sound's file, by hash: the board's own, or one kept in the data folder.
func (c *Controller) sfxFile(hash string) ([]byte, error) {
	if _, files := builtins(); files[hash] != nil {
		return files[hash], nil
	}
	b, err := os.ReadFile(filepath.Join(sfxDir(c.dataDir), hash))
	if err == nil && sfxHash(b) != hash {
		return nil, errors.New("音效文件变了")
	}
	return b, err
}

// keepSfx keeps a sound's file in the data folder.
func (c *Controller) keepSfx(hash string, data []byte) {
	dir := sfxDir(c.dataDir)
	if os.MkdirAll(dir, 0o700) == nil {
		os.WriteFile(filepath.Join(dir, hash), data, 0o600)
	}
}

// decodeSfx is a sound's file as the engine plays it: voice.Rate stereo, interleaved.
func decodeSfx(data []byte) ([]float32, error) {
	d, _, err := audio.NewDecoder(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	rate, ch := d.SampleRate(), d.Channels()
	if rate <= 0 || ch <= 0 {
		return nil, errors.New("声音文件读不出来")
	}
	rs := newResampler(rate)
	in := make([]float32, 4096*ch)
	var stereo, out []float32
	limit := int(maxSfxLen.Seconds()*voice.Rate) * 2
	for len(out) < limit {
		n, err := d.Read(in)
		stereo = toStereo(stereo[:0], in[:n-n%ch], ch)
		out = rs.push(out, stereo)
		if err == io.EOF || n == 0 {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	return out[:min(len(out), limit)], nil
}

// sfxSound is a sound decoded, from memory, the data folder, or (with fetch) the room.
func (c *Controller) sfxSound(hash string, fetch func() ([]byte, error)) ([]float32, error) {
	c.sfxMu.Lock()
	s, ok := c.sfxDecoded[hash]
	c.sfxMu.Unlock()
	if ok {
		return s, nil
	}
	data, err := c.sfxFile(hash)
	if err != nil && fetch != nil {
		if data, err = fetch(); err == nil {
			if sfxHash(data) != hash {
				return nil, errors.New("音效传坏了")
			}
			c.keepSfx(hash, data)
		}
	}
	if err != nil {
		return nil, err
	}
	if s, err = decodeSfx(data); err != nil {
		return nil, err
	}
	c.sfxMu.Lock()
	defer c.sfxMu.Unlock()
	if c.sfxDecoded == nil {
		c.sfxDecoded = map[string][]float32{}
	}
	for c.sfxBytes+4*len(s) > sfxDecoded && len(c.sfxOrder) > 0 { // the least recently decoded go
		old := c.sfxOrder[0]
		c.sfxOrder = c.sfxOrder[1:]
		c.sfxBytes -= 4 * len(c.sfxDecoded[old])
		delete(c.sfxDecoded, old)
	}
	c.sfxDecoded[hash] = s
	c.sfxOrder = append(c.sfxOrder, hash)
	c.sfxBytes += 4 * len(s)
	return s, nil
}

// soundEngine is our engine, started (only listening) if it is not up: effects play through it.
func (c *Controller) soundEngine() (*voice.Engine, error) {
	c.mu.Lock()
	e := c.voice
	c.mu.Unlock()
	if e != nil {
		return e, nil
	}
	if err := c.startEngine(false); err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.voice == nil {
		return nil, errors.New("声音没有打开")
	}
	return c.voice, nil
}

// Pads is the effects board.
func (c *Controller) Pads() []Pad {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.prefs.Sound.pads()
}

// AddPads adds sound files to the board, each named after its file; a file that will not do is
// left out, and the error says which and why.
func (c *Controller) AddPads(paths []string) error {
	var bad []string
	var added []Pad
	for _, p := range paths {
		name := strings.TrimSuffix(filepath.Base(p), filepath.Ext(p))
		data, err := os.ReadFile(p)
		if err == nil {
			err = checkSfx(data)
		}
		if err != nil {
			bad = append(bad, "「"+name+"」"+err.Error())
			continue
		}
		h := sfxHash(data)
		c.keepSfx(h, data)
		added = append(added, Pad{Name: cleanText(name, maxPadName), Hash: h})
	}
	c.mu.Lock()
	pads := slices.Clone(c.prefs.Sound.pads())
	for _, p := range added {
		switch {
		case slices.ContainsFunc(pads, func(q Pad) bool { return q.Hash == p.Hash }):
		case len(pads) >= maxPads:
			bad = append(bad, fmt.Sprintf("「%s」没加上：音效板最多 %d 个", p.Name, maxPads))
		default:
			pads = append(pads, p)
		}
	}
	c.remember(func(p *Prefs) { p.Sound.Pads, p.Sound.PadsSet = pads, true })
	c.mu.Unlock()
	if len(bad) > 0 {
		return errors.New(strings.Join(bad, "\n"))
	}
	return nil
}

// RemovePad takes sound i off the board.
func (c *Controller) RemovePad(i int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	pads := slices.Clone(c.prefs.Sound.pads())
	if i < 0 || i >= len(pads) {
		return
	}
	pads = slices.Delete(pads, i, i+1)
	c.remember(func(p *Prefs) { p.Sound.Pads, p.Sound.PadsSet = pads, true })
}

// ResetPads puts the board back as it started: the board's own sounds.
func (c *Controller) ResetPads() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.remember(func(p *Prefs) { p.Sound.Pads, p.Sound.PadsSet = nil, false })
}

// SetSfxPrefs sets whether the others' effects play here, and whether Ctrl+Alt+1-9 play ours.
func (c *Controller) SetSfxPrefs(hear, keys bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.remember(func(p *Prefs) { p.Sound.SfxOff, p.Sound.NoSfxKeys = !hear, !keys })
	if !hear && c.voice != nil {
		c.voice.StopEffects()
	}
}

// SetSfxMuted stops playing member id's effects here, or plays them again.
func (c *Controller) SetSfxMuted(id string, muted bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.sfxMuted == nil {
		c.sfxMuted = map[string]bool{}
	}
	c.sfxMuted[id] = muted
}

// SfxMuted: member id's effects do not play here.
func (c *Controller) SfxMuted(id string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sfxMuted[id]
}

// PlayPad plays sound i of the board: here at once, and to the room, which gets the sound first
// if it lacks it.
func (c *Controller) PlayPad(i int) error {
	c.mu.Lock()
	pads := c.prefs.Sound.pads()
	url, token, can := c.roomURL, c.token, c.canSfx()
	c.mu.Unlock()
	switch {
	case token == "":
		return errors.New("不在房间里")
	case !can:
		return errors.New("房主的 CoView 还不能放音效，请 TA 更新到最新版")
	case i < 0 || i >= len(pads):
		return errors.New("没有这个音效")
	}
	pad := pads[i]
	c.mu.Lock()
	ok := burst(&c.sfxSent, time.Now())
	c.mu.Unlock()
	if !ok {
		return errors.New("音效按得太快了，歇一下")
	}
	s, err := c.sfxSound(pad.Hash, nil)
	if err != nil {
		return fmt.Errorf("「%s」放不了：%v", pad.Name, err)
	}
	e, err := c.soundEngine()
	if err != nil {
		return err
	}
	e.PlayEffect(s)
	go c.sendSfx(url, token, pad)
	return nil
}

// sendSfx tells the room we played pad, putting the sound there first if it asks for it.
func (c *Controller) sendSfx(url, token string, pad Pad) {
	play := func() error {
		return c.postWith(context.Background(), &c.inkClient, url, "/sfx", sfxRequest{Token: token, Action: "play", Hash: pad.Hash, Name: pad.Name}, nil)
	}
	err := play()
	var re *roomError
	if !errors.As(err, &re) || re.code != http.StatusPreconditionFailed {
		return
	}
	data, err := c.sfxFile(pad.Hash)
	if err != nil {
		return
	}
	if c.postWith(context.Background(), &c.inkClient, url, "/sfx", sfxRequest{Token: token, Action: "put", Hash: pad.Hash, Data: data}, nil) == nil {
		play()
	}
}

// startSfx follows the room's effects while we are in a room whose owner's CoView passes them on.
// Call with c.mu held.
func (c *Controller) startSfx() {
	if !c.canSfx() || c.sfxToken == c.token {
		return
	}
	c.stopSfx()
	ctx, cancel := context.WithCancel(context.Background())
	c.sfxToken, c.sfxCancel, c.sfxSent = c.token, cancel, nil
	go c.followSfx(ctx, c.roomURL, c.token, c.state.You)
}

// stopSfx stops following the room's effects. Call with c.mu held.
func (c *Controller) stopSfx() {
	if c.sfxCancel != nil {
		c.sfxCancel()
	}
	c.sfxToken, c.sfxCancel, c.sfxMuted = "", nil, nil
}

// followSfx waits for the room's plays and plays each here, but ours, those of members muted,
// or all with 播放别人的音效 off.
func (c *Controller) followSfx(ctx context.Context, url, token, you string) {
	after := -1 // the first answer is where to start: plays from before we came are not news
	for ctx.Err() == nil {
		var a sfxAnswer
		err := c.postWith(ctx, &c.inkClient, url, "/sfx", sfxRequest{Token: token, Action: "wait", After: after}, &a)
		if err != nil {
			select {
			case <-ctx.Done():
			case <-time.After(time.Second):
			}
			continue
		}
		after = a.Seq
		for _, p := range a.Plays {
			c.mu.Lock()
			skip := p.From == you || c.token != token || c.sfxMuted[p.From] || c.prefs.Sound.SfxOff
			c.mu.Unlock()
			if skip {
				continue
			}
			s, err := c.sfxSound(p.Hash, func() ([]byte, error) {
				var got sfxAnswer
				err := c.postWith(ctx, &c.inkClient, url, "/sfx", sfxRequest{Token: token, Action: "get", Hash: p.Hash}, &got)
				return got.Data, err
			})
			if err != nil || ctx.Err() != nil {
				continue
			}
			if e, err := c.soundEngine(); err == nil {
				c.mu.Lock()
				if ctx.Err() == nil && c.token == token && c.voice == e && !c.sfxMuted[p.From] && !c.prefs.Sound.SfxOff {
					c.sfxLast, c.sfxLastAt = p, time.Now()
					e.PlayEffect(s)
				}
				c.mu.Unlock()
			}
		}
	}
}
