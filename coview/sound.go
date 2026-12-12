package main

// sound.go: the sound console (声音控制台) on the controller's side: our sound engine (the voice
// and the room's music), the music we play to the room, and how loud each part plays here.
//
// With an owner of 0.4.0 or later (featureMusic) our engine starts as soon as music plays in the
// room, only listening; joining the voice opens the microphone on the same connection and takes
// a slot (POST /voice talk), leaving it gives the slot back and listens on. An older owner's SFU
// knows nothing of listening, so there the engine runs only while we are in the voice, as before.

import (
	"cmp"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"coview/voice"
)

// SoundPrefs are the sound console's. Levels are percent of as it comes, up to 200: 0 for 100,
// and -1 for silent.
type SoundPrefs struct {
	Voice   int    `json:"voice,omitempty"`   // 语音
	Music   int    `json:"music,omitempty"`   // 背景音乐
	Effects int    `json:"effects,omitempty"` // 音效
	NoDuck  bool   `json:"noDuck,omitempty"`  // 有人说话时压低 is off
	Library string `json:"library,omitempty"` // the music folder, "" before one was chosen
	Shuffle bool   `json:"shuffle,omitempty"` // play the library shuffled
	// the effects board (sfx.go): its sounds, once the user changed it (PadsSet; before, the
	// board's own); 播放别人的音效 and the Ctrl+Alt+1-9 keys, both on by default
	Pads      []Pad `json:"pads,omitempty"`
	PadsSet   bool  `json:"padsSet,omitempty"`
	SfxOff    bool  `json:"sfxOff,omitempty"`
	NoSfxKeys bool  `json:"noSfxKeys,omitempty"`
}

// level is a saved level as percent.
func level(v int) int {
	switch {
	case v == 0:
		return 100
	case v < 0:
		return 0
	}
	return min(v, 200)
}

// saveLevel is percent as saved: 0 for as it comes.
func saveLevel(pct int) int {
	switch {
	case pct <= 0:
		return -1
	case pct == 100:
		return 0
	}
	return min(pct, 200)
}

func (p SoundPrefs) levels() voice.Levels {
	l := voice.Levels{Voice: float32(level(p.Voice)) / 100, Music: float32(level(p.Music)) / 100,
		Effects: float32(level(p.Effects)) / 100, Duck: voice.DefaultLevels.Duck}
	if p.NoDuck {
		l.Duck = 1
	}
	return l
}

// SoundView is the sound console in the window.
type SoundView struct {
	VoiceLevel   int       `json:"voiceLevel"` // percent, 0-200
	MusicLevel   int       `json:"musicLevel"`
	EffectsLevel int       `json:"effectsLevel"`
	Duck         bool      `json:"duck"` // music and the shared sound come down while others talk
	Music        MusicView `json:"music"`
	Sfx          SfxView   `json:"sfx"`
}

// MusicView is the room's background music, and ours.
type MusicView struct {
	Can     bool    `json:"can"`   // the owner's CoView passes music on, and this one has sound
	Title   string  `json:"title"` // what plays in the room, "" for nothing
	DJ      string  `json:"dj"`    // who plays it, by name
	Mine    bool    `json:"mine"`  // we do; then the rest is ours
	Paused  bool    `json:"paused"`
	Song    int     `json:"song"` // the song heard, an index into Songs; -1 for none
	Pos     float64 `json:"pos"`  // seconds into it
	Len     float64 `json:"len"`  // its length, 0 if unknown
	Library string  `json:"library"`
	Songs   int     `json:"songs"` // how many songs the library has
	Shuffle bool    `json:"shuffle"`
	Note    string  `json:"note"` // a problem with the library or a song, "" if none
	// App is the program whose sound we play, by name: "" while we play the library or nothing
	App string `json:"app"`
	// CanApp: this computer can play a program's sound (Windows build 20348 or later)
	CanApp bool `json:"canApp"`
}

// soundView fills v.Sound and v.Voice. Call with c.mu held.
func (c *Controller) soundView(v *View) {
	sp := c.prefs.Sound
	v.Sound = SoundView{VoiceLevel: level(sp.Voice), MusicLevel: level(sp.Music), EffectsLevel: level(sp.Effects), Duck: !sp.NoDuck}
	if c.state != nil {
		v.Voice.Can = voice.Available() && slices.Contains(c.state.Features, featureVoice)
	}
	v.Voice.On, v.Voice.Muted, v.Voice.Note = c.talk, c.muted, c.voiceErr
	if c.voice != nil {
		st := c.voice.Status()
		v.Voice.Connected = st.Connected
		if st.Note != "" {
			v.Voice.Note = st.Note
		}
	}
	v.Sound.Sfx = SfxView{Can: c.canSfx(), Pads: sp.pads(), Hear: !sp.SfxOff, Keys: !sp.NoSfxKeys}
	if c.state != nil && time.Since(c.sfxLastAt) < sfxLastFor {
		if i := slices.IndexFunc(c.state.Members, func(x Member) bool { return x.ID == c.sfxLast.From }); i >= 0 {
			v.Sound.Sfx.Last = c.state.Members[i].Name + "：" + c.sfxLast.Name
		}
	}
	m := &v.Sound.Music
	m.Can = c.canMusic()
	m.Library, m.Songs, m.Shuffle, m.Note, m.Song = sp.Library, len(c.songs), sp.Shuffle, cmp.Or(c.libNote, c.musicNote), -1
	m.CanApp = m.Can && appAudioSupported()
	if c.state != nil && c.state.Music != nil {
		mu := c.state.Music
		m.Title, m.Mine = mu.Title, mu.DJ == c.state.You
		if i := slices.IndexFunc(c.state.Members, func(x Member) bool { return x.ID == mu.DJ }); i >= 0 {
			m.DJ = c.state.Members[i].Name
		}
	}
	if c.music != nil {
		st := c.music.Status()
		m.Mine, m.Title, m.Paused, m.Song, m.Pos, m.Len = true, c.musicTitle, st.Paused, st.Song, st.Pos, st.Len
		if st.Note != "" {
			m.Note = st.Note
		}
		if st.Song >= 0 && st.Song < len(c.music.songs) {
			m.Title = c.music.songs[st.Song].Title
			if len(c.songs) == 0 || &c.songs[0] != &c.music.songs[0] {
				m.Song = -1 // the current track still belongs to the previous library
			}
		}
	}
	if c.app != nil {
		m.Mine, m.Title, m.App = true, c.musicTitle, c.app.name
	}
}

// canMusic: the room passes music on and we can play sound. Call with c.mu held.
func (c *Controller) canMusic() bool {
	return voice.Available() && c.state != nil && slices.Contains(c.state.Features, featureMusic)
}

// startEngine starts our sound engine, if it is not up: talking (the microphone on) or only
// listening. Opening the devices takes a moment, so it runs without c.mu.
func (c *Controller) startEngine(talk bool) error {
	c.mu.Lock()
	url, token := c.roomURL, c.token
	for c.starting { // someone else is starting it: wait for theirs
		c.mu.Unlock()
		time.Sleep(50 * time.Millisecond)
		c.mu.Lock()
	}
	switch {
	case token == "" || c.token != token:
		c.mu.Unlock()
		return errors.New("不在房间里")
	case c.voice != nil:
		c.mu.Unlock()
		return nil
	}
	music := c.canMusic()
	talk = talk && c.talk
	c.starting = true
	vp := c.prefs.Voice
	c.mu.Unlock()

	signal := func(offer string) (string, int, error) {
		c.mu.Lock()
		in := roomRequest{Token: token, Action: "join", Offer: offer, Muted: c.muted, Listen: music && !c.talk}
		c.mu.Unlock()
		var a voiceAnswer
		err := c.post(url, "/voice", in, &a)
		return a.Answer, a.Slot, err
	}
	e, err := voice.Start(signal, voice.Options{Noise: vp.noise(), PushToTalk: vp.PushToTalk, Mic: vp.Mic, Speaker: vp.Speaker,
		Talk: talk, Music: music, Muted: true})
	c.mu.Lock()
	defer c.mu.Unlock()
	c.starting = false
	if err != nil {
		return err
	}
	if c.token != token || !music && !c.talk { // left the room or hung up meanwhile
		go e.Close()
		return nil
	}
	if e.Talking() && !c.talk {
		e.SetTalk(false)
	}
	e.SetPushToTalk(c.prefs.Voice.PushToTalk)
	e.SetMuted(c.muted)
	e.SetLevels(c.prefs.Sound.levels())
	if c.music != nil {
		e.SetSource(c.music, true)
	}
	if c.app != nil {
		e.SetSource(c.app, false)
	}
	c.voice, c.voiceMusic, c.voiceErr = e, music, ""
	c.applyGains()
	go c.watchTalkKey(e)
	go c.duckShared(e)
	return nil
}

// stopEngine closes our engine, if any. Call without c.mu.
func (c *Controller) stopEngine() {
	c.mu.Lock()
	e := c.voice
	c.voice = nil
	c.mu.Unlock()
	if e != nil {
		e.Close()
	}
}

// JoinVoice turns on our microphone and joins the room's voice: on the connection we listen on
// if there is one, otherwise on a new one, which comes up in the background.
func (c *Controller) JoinVoice() error {
	c.mu.Lock()
	switch {
	case c.token == "":
		c.mu.Unlock()
		return errors.New("不在房间里")
	case c.talk:
		c.mu.Unlock()
		return nil
	case c.state == nil || !slices.Contains(c.state.Features, featureVoice):
		c.mu.Unlock()
		return errors.New("房主的 CoView 还没有语音，请 TA 更新到最新版")
	}
	c.talk, c.voiceErr, c.talkSent = true, "", time.Now()
	url, token, joined := c.roomURL, c.token, c.talkSent
	if c.voice == nil {
		c.mu.Unlock()
		err := c.startEngine(true)
		c.mu.Lock()
		if c.token != token || c.talkSent != joined || !c.talk {
			c.mu.Unlock()
			return nil
		}
		if err != nil || c.voice == nil {
			c.talk = false
			c.mu.Unlock()
			return err
		}
		if c.voice.Talking() {
			c.mu.Unlock()
			return nil // the new connection already asked for a slot
		}
	}
	// A listener may have finished opening while JoinVoice waited for startEngine.
	e, muted := c.voice, c.muted
	if err := e.SetTalk(true); err != nil {
		c.talk = false
		c.mu.Unlock()
		return err
	}
	c.mu.Unlock()
	err := c.post(url, "/voice", roomRequest{Token: token, Action: "talk", Muted: muted}, nil)
	var re *roomError
	if errors.As(err, &re) && re.code == http.StatusConflict && strings.Contains(re.msg, "已满") {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.voice == e && c.talkSent == joined {
			c.talk = false
			e.SetTalk(false)
			return err
		}
	}
	// anything else (not connected yet, a lost answer): syncSound tells the room again
	return nil
}

// LeaveVoice hangs up: the microphone goes off, and we listen on to the room's music, or with an
// older owner, close the connection.
func (c *Controller) LeaveVoice() {
	c.mu.Lock()
	e, url, token, keep := c.voice, c.roomURL, c.token, c.voiceMusic
	c.talk, c.talkSent = false, time.Now()
	if !keep {
		c.voice = nil
	} else if e != nil {
		e.SetTalk(false)
	}
	c.mu.Unlock()
	if e == nil {
		return
	}
	if keep {
		if token != "" {
			c.post(url, "/voice", roomRequest{Token: token, Action: "listen"}, nil)
		}
		return
	}
	e.Close()
	if token != "" {
		c.post(url, "/voice", roomRequest{Token: token, Action: "leave"}, nil)
	}
}

// syncSound brings our sound in line with the room's latest state: it starts listening once
// music plays, and tells the room again whether we talk if it missed it. Call with c.mu held.
func (c *Controller) syncSound() {
	st := c.state
	if c.voice == nil && !c.starting && c.canMusic() && st.Music != nil && c.listenOff != c.token {
		token := c.token
		go func() {
			if err := c.startEngine(false); err != nil {
				c.mu.Lock()
				if c.token == token {
					c.listenOff = token // no retrying on every poll; joining the voice tries again
					c.voiceErr = "听不到背景音乐：" + err.Error()
				}
				c.mu.Unlock()
			}
		}()
	}
	if (c.music != nil || c.app != nil) && time.Since(c.musicSince) > 2*pollInterval && (st.Music == nil || st.Music.Seq != c.musicSeq) {
		// someone else took over, or the owner stopped us
		c.endMusic()
	}
	if c.voice == nil || !c.voiceMusic || time.Since(c.talkSent) < 3*time.Second || !c.voice.Status().Connected {
		return
	}
	if i := slices.IndexFunc(st.Members, func(m Member) bool { return m.ID == st.You }); i >= 0 && st.Members[i].Voice != c.talk {
		c.talkSent = time.Now()
		action := "listen"
		if c.talk {
			action = "talk"
		}
		go c.post(c.roomURL, "/voice", roomRequest{Token: c.token, Action: action, Muted: c.muted}, nil)
	}
}

// watchTalkKey holds e's push-to-talk while the key is down, wherever the focus is (a game,
// usually), for as long as e runs.
func (c *Controller) watchTalkKey(e *voice.Engine) {
	t := time.NewTicker(15 * time.Millisecond)
	defer t.Stop()
	var vp VoicePrefs
	for range t.C {
		if c.mu.TryLock() {
			current := c.voice == e
			vp = c.prefs.Voice
			c.mu.Unlock()
			if !current {
				return
			}
		}
		// Even a slow room request must not delay a key release.
		e.SetTalking(vp.PushToTalk && keyDown(vp.talkKey()))
	}
}

// duckShared brings the shared picture's sound down with the music while others talk, for as
// long as e runs: Moonlight's own volume (viewer\volume) stays as the user set it.
func (c *Controller) duckShared(e *voice.Engine) {
	defer lockCOM()()
	t := time.NewTicker(30 * time.Millisecond)
	defer t.Stop()
	var sess processVolume
	defer func() { sess.set(1); sess.close() }()
	pid := 0
	for range t.C {
		c.mu.Lock()
		current := c.voice == e
		viewer := 0
		if c.viewer.running() {
			viewer = c.viewer.cmd.Process.Pid
		}
		c.mu.Unlock()
		if !current {
			return
		}
		if viewer != pid {
			sess.close()
			pid = viewer
			sess = processVolume{pid: pid}
		}
		if pid != 0 {
			sess.set(e.DuckGain())
		}
	}
}

// VoiceDevices lists the microphones and speakers to choose from, Windows' default first.
func (c *Controller) VoiceDevices() (mics, speakers []string) {
	mics, speakers, _ = voice.Devices()
	return mics, speakers
}

// SetVoicePrefs saves how we talk. A new device or noise level takes a new engine, which
// connects again in the same way (talking or listening); push-to-talk and its key apply at once.
func (c *Controller) SetVoicePrefs(v VoicePrefs) error {
	c.mu.Lock()
	old := c.prefs.Voice
	c.remember(func(p *Prefs) { p.Voice = v })
	e, talk, music := c.voice, c.talk, c.voiceMusic
	c.mu.Unlock()
	if e == nil {
		return nil
	}
	e.SetPushToTalk(v.PushToTalk)
	if v.Mic == old.Mic && v.Speaker == old.Speaker && v.noise() == old.noise() {
		return nil
	}
	if !music { // an older owner's SFU: hang up first, as before
		c.LeaveVoice()
		return c.JoinVoice()
	}
	c.stopEngine() // the new connection replaces the old one in the SFU
	return c.startEngine(talk)
}

// SetMuted turns our microphone off or on, and tells the room so that others see it.
func (c *Controller) SetMuted(muted bool) {
	c.mu.Lock()
	c.muted = muted
	e, url, token, talk := c.voice, c.roomURL, c.token, c.talk
	if e != nil {
		e.SetMuted(muted)
	}
	c.mu.Unlock()
	if e != nil && talk {
		c.post(url, "/voice", roomRequest{Token: token, Action: "mute", Muted: muted}, nil)
	}
}

// SetMemberVolume sets how loud member id plays to us, 0-200 (100 as it comes).
func (c *Controller) SetMemberVolume(id string, volume int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gains == nil {
		c.gains = map[string]float32{}
	}
	c.gains[id] = float32(max(0, min(200, volume))) / 100
	c.applyGains()
}

// MemberVolume is how loud member id plays to us, 0-200.
func (c *Controller) MemberVolume(id string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if g, ok := c.gains[id]; ok {
		return int(g*100 + 0.5)
	}
	return 100
}

// applyGains sets each voice slot to the volume of the member on it. Call with c.mu held.
func (c *Controller) applyGains() {
	if c.voice == nil || c.state == nil {
		return
	}
	for _, m := range c.state.Members {
		if m.Voice && m.ID != c.state.You {
			g, ok := c.gains[m.ID]
			if !ok {
				g = 1
			}
			c.voice.SetGain(m.Slot, g)
		}
	}
}

// Speaking lists the members heard speaking right now, us included: the page asks often.
func (c *Controller) Speaking() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.voice == nil || c.state == nil {
		return nil
	}
	st := c.voice.Status()
	var ids []string
	for _, m := range c.state.Members {
		switch {
		case m.ID == c.state.You:
			if st.Speaking && !c.muted {
				ids = append(ids, m.ID)
			}
		case m.Voice && m.Slot >= 0 && m.Slot < voice.Slots && st.Heard[m.Slot]:
			ids = append(ids, m.ID)
		}
	}
	return ids
}

// SetSoundLevels sets how loud the voice, the music and the effects play here, in percent
// (0-200), and whether music and the shared sound come down while others talk.
func (c *Controller) SetSoundLevels(voiceLevel, music, effects int, duck bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.remember(func(p *Prefs) {
		p.Sound.Voice, p.Sound.Music, p.Sound.Effects, p.Sound.NoDuck = saveLevel(voiceLevel), saveLevel(music), saveLevel(effects), !duck
	})
	if c.voice != nil {
		c.voice.SetLevels(c.prefs.Sound.levels())
	}
}

// SetMusicLibrary makes dir the music folder, and reads its songs.
func (c *Controller) SetMusicLibrary(dir string) error {
	songs, err := scanLibrary(dir)
	c.mu.Lock()
	defer c.mu.Unlock()
	if err != nil {
		return fmt.Errorf("这个文件夹打不开：%v", err)
	}
	if len(songs) == 0 {
		return errors.New("这个文件夹里没有能放的音乐（mp3、flac、ogg、m4a、wav）")
	}
	c.remember(func(p *Prefs) { p.Sound.Library = dir })
	c.songs, c.libNote = songs, ""
	return nil
}

// loadLibrary reads the songs of the saved music folder, at start.
func (c *Controller) loadLibrary() {
	c.mu.Lock()
	dir := c.prefs.Sound.Library
	c.mu.Unlock()
	if dir == "" {
		return
	}
	songs, err := scanLibrary(dir)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.prefs.Sound.Library != dir || c.songs != nil {
		return // chose another meanwhile
	}
	c.songs = songs
	if err != nil {
		c.libNote = "音乐文件夹打不开：" + dir
	}
}

// Songs lists the music library's songs.
func (c *Controller) Songs() []Song {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.songs
}

// SetShuffle plays the library shuffled from the next song we choose, or in order.
func (c *Controller) SetShuffle(on bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.remember(func(p *Prefs) { p.Sound.Shuffle = on })
}

// PlaySong plays song index of the library to the room, and the rest after it, taking over
// from whoever played. It starts our engine first if need be, and waits for its connection.
func (c *Controller) PlaySong(index int) error {
	c.mu.Lock()
	if err := c.canPlayMusic(); err != nil {
		c.mu.Unlock()
		return err
	}
	if index < 0 || index >= len(c.songs) {
		c.mu.Unlock()
		return errors.New("没有这首歌")
	}
	if p := c.music; p != nil { // ours already plays: move to it
		p.Play(c.songs, index, c.prefs.Sound.Shuffle)
		c.mu.Unlock()
		return nil
	}
	songs, shuffle := c.songs, c.prefs.Sound.Shuffle
	c.mu.Unlock()
	var p *musicPlayer
	p = newMusicPlayer(songs, index, shuffle, func(s Song) { c.songStarted(p, s) })
	return c.startDJ(songs[index].Title, p, true, func() { c.music = p }, p.Close)
}

// canPlayMusic says why we can't play music to the room, if we can't. Call with c.mu held.
func (c *Controller) canPlayMusic() error {
	switch {
	case c.token == "":
		return errors.New("不在房间里")
	case !c.canMusic():
		return errors.New("房主的 CoView 还不能放背景音乐，请 TA 更新到最新版")
	}
	return nil
}

// startDJ makes us the room's DJ, playing src (here too, if here), titled title: it starts our
// engine first if need be, and waits for its connection. take, with c.mu held, keeps src as
// what we play once the room agreed; drop lets it go if not.
func (c *Controller) startDJ(title string, src voice.Source, here bool, take, drop func()) error {
	c.mu.Lock()
	c.listenOff = ""
	c.mu.Unlock()
	if err := c.startEngine(false); err != nil {
		drop()
		return err
	}
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		c.mu.Lock()
		e := c.voice
		c.mu.Unlock()
		if e == nil {
			drop()
			return errors.New("声音没有打开")
		}
		if e.Status().Connected {
			break
		}
		if time.Now().After(end) {
			drop()
			return errors.New("连不上房主的语音，音乐放不出去")
		}
	}

	c.mu.Lock()
	url, token := c.roomURL, c.token
	c.mu.Unlock()
	var st RoomState
	if err := c.post(url, "/music", roomRequest{Token: token, Action: "play", Title: title}, &st); err != nil {
		drop()
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token != token || c.voice == nil || st.Music == nil { // left meanwhile
		go drop()
		return nil
	}
	c.endMusic() // two at once: the later wins
	take()
	c.musicSeq, c.musicSince, c.musicTitle, c.musicNote = st.Music.Seq, time.Now(), title, ""
	c.voice.SetSource(src, here)
	c.gen++ // a poll from before is not news
	return nil
}

// songStarted tells the room what p plays now, once it is heard.
func (c *Controller) songStarted(p *musicPlayer, s Song) {
	c.mu.Lock()
	if c.music != p || c.musicTitle == s.Title {
		c.mu.Unlock()
		return
	}
	c.musicTitle = s.Title
	url, token := c.roomURL, c.token
	c.mu.Unlock()
	c.post(url, "/music", roomRequest{Token: token, Action: "title", Title: s.Title}, nil)
}

// endMusic stops the music we play, here. Call with c.mu held.
func (c *Controller) endMusic() {
	p, a := c.music, c.app
	if p == nil && a == nil {
		return
	}
	c.music, c.app, c.musicTitle = nil, nil, ""
	if c.voice != nil {
		c.voice.SetSource(nil, false)
	}
	if p != nil {
		go p.Close()
	}
	if a != nil {
		go a.close()
	}
}

// StopMusic stops the music we play, or for the owner, whoever's plays.
func (c *Controller) StopMusic() error {
	c.mu.Lock()
	mine := c.music != nil || c.app != nil
	c.endMusic()
	url, token := c.roomURL, c.token
	playing := c.state != nil && c.state.Music != nil
	c.gen++
	c.mu.Unlock()
	if token == "" || !mine && !playing {
		return nil
	}
	return c.post(url, "/music", roomRequest{Token: token, Action: "stop"}, nil)
}

// PauseMusic pauses the music we play, or resumes it.
func (c *Controller) PauseMusic(on bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.music != nil {
		c.music.SetPaused(on)
	}
}

// SkipSong moves the music we play by n songs: 1 the next, -1 the one before.
func (c *Controller) SkipSong(n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.music != nil {
		c.music.Skip(n)
	}
}

// SeekSong moves to sec seconds into the song we play.
func (c *Controller) SeekSong(sec float64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.music != nil {
		c.music.Seek(sec)
	}
}
