package main

// appaudio.go: playing a program's sound to the room (放音乐软件的声音). The DJ picks a program
// making sound, a music app usually, and Windows records only that program and its children
// (process loopback, as Sunshine does for the shared window); the recording goes out on the music
// track in place of a song from the library. The DJ goes on choosing songs in the program itself
// and hears it from there, so the engine sends it without playing it here.

import (
	"cmp"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"coview/voice"
)

// AudioApp is a program making sound, to play to the room.
type AudioApp struct {
	PID     int    `json:"pid"`     // the process recorded, with its children
	Name    string `json:"name"`    // what it is called: its file's description, or its file's name
	Title   string `json:"title"`   // what its window says plays (the song, often), "" if nothing more than its name
	Playing bool   `json:"playing"` // it makes sound right now
}

// How this computer records a program's sound (appaudio_windows.go); the tests stand in for it.
var (
	// appAudioSupported: Windows can record one program (build 20348 or later).
	appAudioSupported = canRecordApps
	// listAudioApps lists the programs with sound open, playing ones first.
	listAudioApps = audioApps
	// recordApp records process pid and its children: push gets 48 kHz stereo, interleaved, as
	// it comes. ended closes if the recording stops by itself; stop ends it.
	recordApp = startAppRecording
	// appRunning: process pid has not exited.
	appRunning = processRunning
	// appTitle is what the windows of process pid say plays, "" if nothing more than name.
	appTitle = windowTitleOf
)

// sortAudioApps puts the programs playing first, then by name.
func sortAudioApps(apps []AudioApp) {
	slices.SortStableFunc(apps, func(a, b AudioApp) int {
		if a.Playing != b.Playing {
			if a.Playing {
				return -1
			}
			return 1
		}
		return cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
}

// songFromTitles picks from a program's window titles the one that says what plays: music apps
// put the song in it ("稻香 - 周杰伦"), or just their own name while nothing does.
func songFromTitles(titles []string, name, exe string) string {
	names := []string{name, strings.TrimSuffix(exe, ".exe")}
	for _, t := range titles {
		t = strings.TrimSpace(t)
		for _, n := range names {
			if n == "" {
				continue
			}
			for _, sep := range []string{" - ", " – ", " — ", " | "} {
				if len(t) > len(sep+n) && strings.EqualFold(t[len(t)-len(sep+n):], sep+n) {
					t = strings.TrimSpace(t[:len(t)-len(sep+n)])
				}
			}
		}
		if t == "" || slices.ContainsFunc(names, func(n string) bool {
			return n != "" && strings.Contains(strings.ToLower(t), strings.ToLower(n))
		}) {
			continue
		}
		return cut(t, maxMusicTitle)
	}
	return ""
}

// cut shortens s to n characters at most.
func cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// The recording waits for appPrime of sound before it plays, and keeps no more than appKeep:
// the program records at its speaker's pace and the engine plays at ours, which drift apart.
const (
	appPrime = 2 * voice.Rate / 25     // 40 ms, stereo samples
	appKeep  = 2 * voice.Rate * 3 / 10 // 300 ms
)

// appCapture is a program's sound recorded, as the music we play: a voice.Source.
type appCapture struct {
	pid  int
	name string

	mu     sync.Mutex
	buf    []float32 // recorded and not played yet: stereo, interleaved
	primed bool      // buf filled up to appPrime since it last ran dry

	stop   func()
	ended  <-chan struct{} // the recording stopped by itself
	closed chan struct{}   // we stopped it
	once   sync.Once
}

// startAppCapture starts recording process pid, named name.
func startAppCapture(pid int, name string) (*appCapture, error) {
	a := &appCapture{pid: pid, name: name, closed: make(chan struct{})}
	stop, ended, err := recordApp(pid, a.push)
	if err != nil {
		return nil, err
	}
	a.stop, a.ended = stop, ended
	return a, nil
}

func (a *appCapture) push(s []float32) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.buf = append(a.buf, s...)
	if len(a.buf) > appKeep { // fell behind: drop the oldest, back to appPrime
		drop := (len(a.buf) - appPrime) &^ 1
		a.buf = a.buf[:copy(a.buf, a.buf[drop:])]
	}
}

// Read gives the engine what was recorded, as frames; none until appPrime is there.
func (a *appCapture) Read(buf []float32) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.primed && len(a.buf) < appPrime {
		return 0
	}
	a.primed = true
	n := copy(buf, a.buf) &^ 1
	a.buf = a.buf[:copy(a.buf, a.buf[n:])]
	if len(a.buf) == 0 {
		a.primed = false
	}
	return n / 2
}

func (a *appCapture) close() {
	a.once.Do(func() {
		close(a.closed)
		if a.stop != nil {
			a.stop()
		}
	})
}

// appFollow is how often the program we play is looked at: still there, what it plays.
const appFollow = 2 * time.Second

// AudioApps lists the programs that make sound, to play one to the room; nil where Windows can't
// record a program.
func (c *Controller) AudioApps() []AudioApp {
	if !appAudioSupported() {
		return nil
	}
	return listAudioApps()
}

// PlayApp plays what program pid (named name) makes to the room, taking over from whoever
// played; we hear it from the program itself, so it is sent only.
func (c *Controller) PlayApp(pid int, name string) error {
	c.mu.Lock()
	if err := c.canPlayMusic(); err != nil {
		c.mu.Unlock()
		return err
	}
	if c.app != nil && c.app.pid == pid {
		c.mu.Unlock()
		return nil
	}
	c.mu.Unlock()
	if !appAudioSupported() {
		return errors.New("这台电脑的 Windows 不能只录一个程序的声音，需要 Windows build 20348 或更新的版本（Windows 11 / Windows Server 2022 起）")
	}
	a, err := startAppCapture(pid, name)
	if err != nil {
		return err
	}
	title := cmp.Or(appTitle(pid, name), name)
	if err := c.startDJ(title, a, false, func() { c.app = a }, a.close); err != nil {
		return err
	}
	go c.followApp(a)
	return nil
}

// followApp tells the room what the program we play plays now, and stops when it is gone.
func (c *Controller) followApp(a *appCapture) {
	t := time.NewTicker(appFollow)
	defer t.Stop()
	for {
		select {
		case <-a.closed:
			return
		case <-a.ended:
			c.appGone(a, "录不到「"+a.name+"」的声音了，音乐停了")
			return
		case <-t.C:
		}
		if !appRunning(a.pid) {
			c.appGone(a, "「"+a.name+"」关掉了，音乐停了")
			return
		}
		title := cmp.Or(appTitle(a.pid, a.name), a.name)
		c.mu.Lock()
		if c.app != a {
			c.mu.Unlock()
			return
		}
		if title == c.musicTitle {
			c.mu.Unlock()
			continue
		}
		c.musicTitle = title
		url, token := c.roomURL, c.token
		c.mu.Unlock()
		c.post(url, "/music", roomRequest{Token: token, Action: "title", Title: title}, nil)
	}
}

// appGone stops playing program a, which closed or can't be recorded any more, and says so.
func (c *Controller) appGone(a *appCapture, note string) {
	c.mu.Lock()
	if c.app != a {
		c.mu.Unlock()
		return
	}
	c.endMusic()
	c.musicNote = note
	url, token := c.roomURL, c.token
	c.gen++
	c.mu.Unlock()
	if token != "" {
		c.post(url, "/music", roomRequest{Token: token, Action: "stop"}, nil)
	}
}
