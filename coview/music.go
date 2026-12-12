package main

// music.go: the background music a member plays to the room (背景音乐): its songs, from a folder
// on this PC, decoded ahead into a ring that the voice engine reads (voice.Source), plays here
// and sends to everybody else.

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/audio"
	_ "github.com/egoist/mygo/audio/aac"
	_ "github.com/egoist/mygo/audio/flac"
	_ "github.com/egoist/mygo/audio/mp3"
	_ "github.com/egoist/mygo/audio/mp4"
	_ "github.com/egoist/mygo/audio/vorbis"

	"coview/voice"
)

// musicExts are the files the library takes for songs.
var musicExts = []string{".mp3", ".flac", ".ogg", ".oga", ".m4a", ".mp4", ".aac", ".wav"}

// maxSongs caps the library, so that a whole drive chosen by mistake does not take forever.
const maxSongs = 5000

// Song is one song of the library.
type Song struct {
	Path  string `json:"path"`
	Title string `json:"title"` // its file's name, without the extension
}

// scanLibrary lists the songs in dir and the folders in it, in name order.
func scanLibrary(dir string) ([]Song, error) {
	var songs []Song
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		switch {
		case err != nil && path == dir:
			return err
		case err != nil:
			return nil // a folder we may not read: the rest still counts
		case d.IsDir():
			if path != dir && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		case !slices.Contains(musicExts, strings.ToLower(filepath.Ext(path))):
			return nil
		}
		songs = append(songs, Song{Path: path, Title: strings.TrimSuffix(d.Name(), filepath.Ext(path))})
		if len(songs) >= maxSongs {
			return filepath.SkipAll
		}
		return nil
	})
	return songs, err
}

// musicAhead is how much decoded music the player keeps ahead of the speakers, in samples:
// half a second of stereo.
const musicAhead = voice.Rate

// musicStatus is how the player is doing, for the window.
type musicStatus struct {
	Song     int     // the song playing, an index into the songs; -1 before the first
	Pos, Len float64 // seconds into it, and its length (0 if unknown)
	Paused   bool
	Note     string // a song that would not play, "" if none
}

// musicPlayer plays songs one after the other, from the one chosen, around and around. Read
// gives what plays, from the speakers' callback; a goroutine of its own decodes ahead.
type musicPlayer struct {
	songs  []Song
	onSong func(Song) // told when a song starts to be heard, on a goroutine of its own

	mu       sync.Mutex
	order    []int     // the songs' indices in the order they play: shuffled or not
	at       int       // where in order the decoder is
	ring     []float32 // decoded music, 48 kHz stereo
	r, n     int       // the ring's read position and how many samples it holds
	written  int64     // samples ever written to the ring
	read     int64     // samples ever read from it
	marks    []songMark
	cur      songMark // the song being heard
	paused   bool
	jump     bool    // next, previous or play moved at: the decoder starts over there
	seekTo   float64 // seconds into the song to move to, -1 for no seek
	note     string
	closed   bool
	wake     chan struct{} // the decoder: there is room in the ring, or something to do
	finished chan struct{} // closes once the decoder stopped
}

// songMark is where in the ring a song starts to be heard: at sample at, offset seconds into it.
type songMark struct {
	at     int64
	song   int
	offset float64
	frames int64 // the song's length in frames at voice.Rate, 0 if unknown
}

// newMusicPlayer starts playing songs at index first, shuffled or in order.
func newMusicPlayer(songs []Song, first int, shuffle bool, onSong func(Song)) *musicPlayer {
	p := &musicPlayer{songs: songs, onSong: onSong, ring: make([]float32, musicAhead), seekTo: -1,
		cur: songMark{song: -1}, wake: make(chan struct{}, 1), finished: make(chan struct{})}
	p.setOrder(first, shuffle)
	go p.run()
	return p
}

// setOrder lays the songs out from first on: in their order, or shuffled. Call with p.mu held, or before run.
func (p *musicPlayer) setOrder(first int, shuffle bool) {
	n := len(p.songs)
	first = max(0, min(n-1, first))
	p.order = make([]int, 0, n)
	for i := range n {
		p.order = append(p.order, (first+i)%n)
	}
	if shuffle && n > 2 {
		rest := p.order[1:]
		rand.Shuffle(len(rest), func(i, j int) { rest[i], rest[j] = rest[j], rest[i] })
	}
	p.at = 0
}

// Read is voice.Source's: the music as it plays, nothing while paused.
func (p *musicPlayer) Read(buf []float32) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.paused {
		return 0
	}
	n := min(len(buf), p.n) &^ 1
	first := min(n, len(p.ring)-p.r)
	copy(buf, p.ring[p.r:p.r+first])
	copy(buf[first:n], p.ring)
	p.r = (p.r + n) % len(p.ring)
	p.n -= n
	p.read += int64(n)
	for len(p.marks) > 0 && p.marks[0].at <= p.read {
		p.cur = p.marks[0]
		p.marks = p.marks[1:]
		if p.onSong != nil && p.cur.song >= 0 {
			go p.onSong(p.songs[p.cur.song])
		}
	}
	p.poke()
	return n / 2
}

func (p *musicPlayer) poke() {
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

// Status is where the player is.
func (p *musicPlayer) Status() musicStatus {
	p.mu.Lock()
	defer p.mu.Unlock()
	st := musicStatus{Song: p.cur.song, Paused: p.paused, Note: p.note}
	if p.cur.song >= 0 {
		st.Pos = p.cur.offset + float64(max(0, p.read-p.cur.at)/2)/voice.Rate
		st.Len = float64(p.cur.frames) / voice.Rate
	}
	return st
}

// SetPaused pauses or resumes.
func (p *musicPlayer) SetPaused(on bool) {
	p.mu.Lock()
	p.paused = on
	p.mu.Unlock()
}

// Skip moves by n songs: 1 the next, -1 the one before.
func (p *musicPlayer) Skip(n int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.order) == 0 {
		return
	}
	i := slices.Index(p.order, p.cur.song) // the song heard, not the one decoded ahead
	if i < 0 {
		i = p.at
	}
	p.at = ((i+n)%len(p.order) + len(p.order)) % len(p.order)
	p.startOver()
}

// Play replaces the queue with the current library, starting at index.
func (p *musicPlayer) Play(songs []Song, index int, shuffle bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.songs = songs
	p.cur, p.seekTo = songMark{song: -1}, -1
	p.setOrder(index, shuffle)
	p.paused = false
	p.startOver()
}

// Seek moves to sec seconds into the song heard.
func (p *musicPlayer) Seek(sec float64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cur.song < 0 {
		return
	}
	if i := slices.Index(p.order, p.cur.song); i >= 0 {
		p.at = i
	}
	p.seekTo = max(0, sec)
	p.startOver()
}

// startOver drops what was decoded ahead, for the decoder to start again at p.at. Call with p.mu held.
func (p *musicPlayer) startOver() {
	p.r, p.n = 0, 0
	p.written = p.read
	p.marks = p.marks[:0]
	p.jump = true
	p.note = ""
	p.poke()
}

// Close stops the decoder.
func (p *musicPlayer) Close() {
	p.mu.Lock()
	p.closed = true
	p.mu.Unlock()
	p.poke()
	<-p.finished
}

// run decodes song after song into the ring, until Close.
func (p *musicPlayer) run() {
	defer close(p.finished)
	failed := 0 // songs in a row that would not play
	for {
		p.mu.Lock()
		if p.closed || len(p.order) == 0 {
			p.mu.Unlock()
			return
		}
		if p.jump {
			failed = 0
			p.jump = false
		}
		song, seek := p.order[p.at], p.seekTo
		track := p.songs[song]
		p.seekTo = -1
		p.mu.Unlock()

		err := p.decode(track.Path, song, seek)
		p.mu.Lock()
		switch {
		case p.closed:
			p.mu.Unlock()
			return
		case p.jump: // moved meanwhile: p.at is where to go
			p.mu.Unlock()
			continue
		case err != nil:
			failed++
			p.note = fmt.Sprintf("「%s」放不了：%v", track.Title, err)
		default:
			failed = 0
		}
		if failed >= len(p.order) { // none plays: wait for the user to choose again
			p.mu.Unlock()
			if !p.waitJump() {
				return
			}
			failed = 0
			continue
		}
		p.at = (p.at + 1) % len(p.order)
		p.mu.Unlock()
	}
}

// waitJump waits until the user moves somewhere (true) or Close (false).
func (p *musicPlayer) waitJump() bool {
	for range p.wake {
		p.mu.Lock()
		closed, jump := p.closed, p.jump
		p.mu.Unlock()
		if closed {
			return false
		}
		if jump {
			return true
		}
	}
	return false
}

// errJumped stops decoding a song the user moved away from.
var errJumped = errors.New("jumped")

// decode decodes song from seek seconds into the ring, as there is room, to its end.
func (p *musicPlayer) decode(path string, song int, seek float64) error {
	f, err := os.Open(path)
	if err != nil {
		return errors.New("文件打不开")
	}
	defer f.Close()
	d, _, err := audio.NewDecoder(f)
	if errors.Is(err, audio.ErrFormat) {
		return errors.New("不支持这种格式")
	} else if err != nil {
		return errors.New("文件读不出来")
	}
	rate, ch := d.SampleRate(), d.Channels()
	if rate <= 0 || ch <= 0 {
		return errors.New("文件读不出来")
	}
	if seek > 0 {
		if err := d.SetPosition(int64(seek * float64(rate))); err != nil {
			seek = 0
		}
	} else {
		seek = 0
	}
	var frames int64
	if n := d.Len(); n > 0 {
		frames = n * voice.Rate / int64(rate)
	}
	mark := songMark{song: song, offset: seek, frames: frames}

	rs := newResampler(rate)
	in := make([]float32, 2048*ch)
	stereo := make([]float32, 0, 4096)
	var out []float32
	for {
		n, err := d.Read(in)
		stereo = toStereo(stereo[:0], in[:n-n%ch], ch)
		out = rs.push(out[:0], stereo)
		if werr := p.write(out, &mark); werr != nil {
			return werr
		}
		switch {
		case err != nil && err != io.EOF:
			return errors.New("文件坏了")
		case err == io.EOF || n == 0:
			if mark.song >= 0 && seek == 0 {
				return errors.New("没有音频采样")
			}
			return nil
		}
	}
}

// write puts music into the ring, waiting for room, unless the user moved on (errJumped).
func (p *musicPlayer) write(s []float32, mark *songMark) error {
	for len(s) > 0 {
		p.mu.Lock()
		if p.closed || p.jump {
			p.mu.Unlock()
			return errJumped
		}
		room := len(p.ring) - p.n
		if room == 0 {
			p.mu.Unlock()
			select {
			case <-p.wake:
			case <-time.After(50 * time.Millisecond):
			}
			continue
		}
		if mark.song >= 0 { // publish the start only alongside the first samples
			mark.at = p.written
			p.marks = append(p.marks, *mark)
			mark.song = -1
		}
		k := min(room, len(s))
		w := (p.r + p.n) % len(p.ring)
		first := min(k, len(p.ring)-w)
		copy(p.ring[w:], s[:first])
		copy(p.ring, s[first:k])
		p.n += k
		p.written += int64(k)
		p.mu.Unlock()
		s = s[k:]
	}
	return nil
}

// toStereo appends in's frames of ch channels to dst as stereo: mono on both sides, past two
// channels only the first two.
func toStereo(dst, in []float32, ch int) []float32 {
	switch ch {
	case 2:
		return append(dst, in...)
	case 1:
		for _, v := range in {
			dst = append(dst, v, v)
		}
		return dst
	}
	for i := 0; i+ch <= len(in); i += ch {
		dst = append(dst, in[i], in[i+1])
	}
	return dst
}

// resampler brings stereo at one rate to voice.Rate, with cubic (Catmull-Rom) interpolation:
// clean enough for music coming up from 44.1 kHz, and for the odd file above 48 kHz.
type resampler struct {
	step float64       // source frames per output frame
	t    float64       // where the next output frame falls past hist[1], in source frames
	hist [4][2]float32 // the last four source frames
}

func newResampler(rate int) *resampler {
	return &resampler{step: float64(rate) / voice.Rate, t: 0}
}

// push appends to dst what the stereo frames in come to at voice.Rate.
func (r *resampler) push(dst, in []float32) []float32 {
	if r.step == 1 {
		return append(dst, in...)
	}
	for i := 0; i+1 < len(in); i += 2 {
		r.hist[0], r.hist[1], r.hist[2] = r.hist[1], r.hist[2], r.hist[3]
		r.hist[3] = [2]float32{in[i], in[i+1]}
		for ; r.t < 1; r.t += r.step {
			t := float32(r.t)
			for c := range 2 {
				y0, y1, y2, y3 := r.hist[0][c], r.hist[1][c], r.hist[2][c], r.hist[3][c]
				v := y1 + 0.5*t*(y2-y0+t*(2*y0-5*y1+4*y2-y3+t*(3*(y1-y2)+y3-y0)))
				dst = append(dst, max(-1, min(1, v)))
			}
		}
		r.t--
	}
	return dst
}
