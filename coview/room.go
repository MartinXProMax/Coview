package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"coview/voice"
)

// RoomPort is where the owner's CoView serves the room.
const RoomPort = 47900

// memberTimeout drops a member (and frees the share lock it holds) once it stops polling.
const memberTimeout = 6 * time.Second

// closedMsg is what every member's next request hears once the owner closed the room. It comes as
// 401, as being kicked does, so that members on 0.3.0 and before go back to the lobby at once too,
// rather than waiting out memberTimeout.
const closedMsg = "房主关闭了房间"

// The room's chat: what the owner keeps, what one answer carries, and how fast one member may send.
const (
	maxChatLen  = 500             // characters of one message
	chatKeep    = 200             // messages the owner keeps, and a member shows
	chatBatch   = 50              // newest messages one answer carries: what someone joining sees of before
	chatBurst   = 5               // messages one member may send...
	chatWindow  = 3 * time.Second // ...within this long
	featureChat = "chat"
)

// featureVoice: the owner's CoView passes voice on (see package voice), on UDP voice.Port.
const featureVoice = "voice"

// featureDanmaku: the owner's CoView keeps ChatMessage.Danmaku, so messages can cross the picture;
// featureInk: it passes the pen's strokes on (POST /ink, ink.go). Both from 0.3.2.
// featureInkDelta: it takes and passes on a free line's new points alone (InkStroke.Start), 0.3.3 on.
const (
	featureDanmaku  = "danmaku"
	featureInk      = "ink"
	featureInkDelta = "ink-delta"
)

// featureMusic: the owner's CoView takes members who only listen (POST /voice listen, talk) and
// passes one member's music on to everyone connected (POST /music), 0.4.0 on. Members must not
// send music to an owner without it, whose SFU would pass it on as their voice.
const featureMusic = "music"

// featureWaitReady lets a viewer receive a ready share on its outstanding heartbeat.
const featureWaitReady = "wait-ready"

// maxMusicTitle is how long a song's title may be, in characters.
const maxMusicTitle = 200

// Member is one CoView in the room. Cert is its identity: the sharer's Sunshine trusts
// every member's cert, and viewers pin the sharer's cert, so nobody pairs with a PIN.
type Member struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Addr  string `json:"addr"` // IP the owner saw; loopback means "same machine as the owner"
	Cert  string `json:"cert"`
	Owner bool   `json:"owner"`
	Stats string `json:"stats,omitempty"` // how its viewer is doing, while it watches
	// Version is its CoView's, so a room can tell who should update; "" before 0.2.3, or in a dev build.
	Version string `json:"version,omitempty"`
	// Bio and Avatar are its profile, "" from CoView 0.2.3 and before. Avatar is the hash of its
	// picture, which POST /avatar serves: the list goes out twice a second, the picture once.
	Bio    string `json:"bio,omitempty"`
	Avatar string `json:"avatar,omitempty"`
	// Voice: it is in the room's voice, everyone hears it on Slot; Muted: it turned its microphone off.
	Voice bool `json:"voice,omitempty"`
	Slot  int  `json:"slot,omitempty"`
	Muted bool `json:"muted,omitempty"`

	token string
	seen  time.Time
}

// Share is the one active share. Seq changes on every new share, so viewers know to reconnect.
type Share struct {
	Seq      int    `json:"seq"`
	MemberID string `json:"memberId"`
	Title    string `json:"title"`
	Ready    bool   `json:"ready"` // the sharer's host is up and accepting viewers
}

func (s *Share) readySeq() int {
	if s != nil && s.Ready {
		return s.Seq
	}
	return 0
}

// ChatMessage is one line of the room's chat: a member's message, or a note from the room
// itself (someone joined, left, started sharing), which has no From.
type ChatMessage struct {
	Seq    int    `json:"seq"`
	From   string `json:"from,omitempty"`   // the sender's member ID, "" for a note
	Name   string `json:"name,omitempty"`   // the sender's name as it sent, so the line still reads once it left
	Avatar string `json:"avatar,omitempty"` // the sender's avatar's hash
	Time   int64  `json:"time"`             // Unix milliseconds, by the owner's clock
	Text   string `json:"text"`
	// Danmaku: the sender sent it over the picture too, as a bullet comment (弹幕); never before 0.3.2
	Danmaku bool `json:"danmaku,omitempty"`
}

// Invite is what a friend needs to join: the passcode and every address of the owner's PC.
type Invite struct {
	Passcode string   `json:"passcode"`
	Addrs    []string `json:"addrs"`
}

// RoomState is what every member polls.
type RoomState struct {
	Name     string `json:"name"`
	AllowAll bool   `json:"allowAll"` // false: only the owner may share
	// AllowInvite: members may invite friends, so Invite comes to them; false before 0.3.1.
	AllowInvite bool     `json:"allowInvite,omitempty"`
	Invite      *Invite  `json:"invite,omitempty"`
	Members     []Member `json:"members"`
	Share       *Share   `json:"share"`
	You         string   `json:"you"`
	// Features lists what the owner's CoView offers beyond 0.2.4's room ("chat"), so members
	// hide what it lacks; none before 0.2.5.
	Features []string `json:"features,omitempty"`
	// Chat is the messages after the caller's ChatAfter, at most chatBatch of the newest.
	Chat []ChatMessage `json:"chat,omitempty"`
	// Music is what plays in the room, nil while nothing does; never before 0.4.0.
	Music *Music `json:"music,omitempty"`
}

// Music is the room's background music: one member, the DJ, plays it and its CoView sends it
// on its voice connection, which the owner's SFU passes on to everyone connected.
type Music struct {
	DJ    string `json:"dj"`    // the member playing it
	Title string `json:"title"` // what plays now, as the DJ names it
	// Seq changes whenever someone else starts playing, so a DJ who was taken over knows to stop.
	Seq int `json:"seq"`
}

// Room is the owner's in-memory room service.
type Room struct {
	mu          sync.Mutex
	name        string
	passcode    string
	allowAll    bool
	allowInvite bool
	addrs       []string // the owner's addresses, for the invite
	members     []*Member
	share       *Share
	shareReady  chan struct{} // closed and replaced when a new share becomes ready
	seq         int
	banned      map[string]bool        // certs and tokens of kicked members (disjoint strings, so one set)
	avatars     map[string][]byte      // the members' avatars, by hash
	chat        []ChatMessage          // the last chatKeep messages, oldest first
	chatSeq     int                    // the last message's Seq
	sent        map[string][]time.Time // when each member last sent chat, for chatBurst
	voice       *voice.SFU             // passes the voice on; nil if this room has none
	music       *Music                 // what plays, nil for nothing
	musicSeq    int                    // the last Music.Seq
	closed      bool                   // the owner closed it: every request hears closedMsg
	told        map[string]bool        // members who heard it closed, by ID
	ink         roomInk                // the pen's strokes over the picture (ink.go)
	sfx         roomSfx                // the sound effects members played (sfx.go)
	now         func() time.Time
}

func NewRoom(name string, allowAll bool) *Room {
	n, _ := rand.Int(rand.Reader, big.NewInt(1000000))
	return &Room{name: name, passcode: fmt.Sprintf("%06d", n.Int64()), allowAll: allowAll, allowInvite: true, banned: map[string]bool{},
		avatars: map[string][]byte{}, sent: map[string][]time.Time{}, told: map[string]bool{}, ink: newRoomInk(), sfx: newRoomSfx(), shareReady: make(chan struct{}), now: time.Now}
}

func (r *Room) Passcode() string { return r.passcode }

// SetVoice gives the room its voice: sfu passes it on. NewSFU's gone should call VoiceGone.
func (r *Room) SetVoice(sfu *voice.SFU) {
	r.mu.Lock()
	r.voice = sfu
	r.mu.Unlock()
}

// VoiceGone notes that member id's voice connection broke.
func (r *Room) VoiceGone(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, m := range r.members {
		if m.ID == id {
			m.Voice, m.Slot = false, 0
		}
	}
	// its music stays on: its CoView dials again, and the music goes on as the SFU still has it the DJ
}

// stopMusic ends the music if member id plays it. Call with r.mu held.
func (r *Room) stopMusic(id string) {
	if r.music != nil && r.music.DJ == id {
		r.music = nil
		if r.voice != nil {
			r.voice.SetDJ("")
		}
	}
}

// AddOwner registers the owner's own CoView, which then polls the room like everyone else.
func (r *Room) AddOwner(p Profile, cert string) (token string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.join(p, "127.0.0.1", cert, true).token
}

// Size reports the room's name and how many members are in it, for discovery answers.
func (r *Room) Size() (name string, members int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.prune()
	return r.name, len(r.members)
}

func (r *Room) SetAllowAll(v bool) {
	r.mu.Lock()
	r.allowAll = v
	r.mu.Unlock()
}

// SetAllowInvite lets members invite friends (they get the passcode and addresses), or not.
func (r *Room) SetAllowInvite(v bool) {
	r.mu.Lock()
	r.allowInvite = v
	r.mu.Unlock()
}

// SetAddrs is where friends can reach the owner's PC, for the invite members get.
func (r *Room) SetAddrs(addrs []string) {
	r.mu.Lock()
	r.addrs = slices.Clone(addrs)
	r.mu.Unlock()
}

// OwnerAvatar is the owner's avatar and its hash, for lobbies around: nil and "" for none.
func (r *Room) OwnerAvatar() (hash string, jpg []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, m := range r.members {
		if m.Owner && m.Avatar != "" {
			return m.Avatar, r.avatars[m.Avatar]
		}
	}
	return "", nil
}

// Close ends the room: from now on members hear closedMsg on their next request, which comes
// within pollInterval, and leave. Untold says when they all have.
func (r *Room) Close() {
	r.mu.Lock()
	r.closed = true
	r.ink.changed() // the long polls of POST /ink hear it too
	r.mu.Unlock()
}

// Untold is how many members have not heard yet that the room closed; one that stopped
// polling drops out after memberTimeout, as ever.
func (r *Room) Untold() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.prune()
	n := 0
	for _, m := range r.members {
		if !m.Owner && !r.told[m.ID] {
			n++
		}
	}
	return n
}

// ForceStop ends whoever is sharing (owner action).
func (r *Room) ForceStop() {
	r.mu.Lock()
	r.endShare()
	r.mu.Unlock()
}

// endShare ends the share, if any, and notes it in the chat once it was up. What was drawn over
// its picture goes with it. Call with r.mu held.
func (r *Room) endShare() {
	if r.share != nil && r.share.Ready {
		r.note(r.nameOf(r.share.MemberID) + " 的共享结束了")
	}
	r.share = nil
	r.ink.drop(func(*inkEntry) bool { return true })
}

func (r *Room) nameOf(id string) string {
	for _, m := range r.members {
		if m.ID == id {
			return m.Name
		}
	}
	return "?"
}

// say adds a message to the chat, from m or, for nil, from the room; danmaku sends a member's
// over the picture too. Call with r.mu held.
func (r *Room) say(m *Member, text string, danmaku bool) {
	r.chatSeq++
	msg := ChatMessage{Seq: r.chatSeq, Time: r.now().UnixMilli(), Text: text}
	if m != nil {
		msg.From, msg.Name, msg.Avatar, msg.Danmaku = m.ID, m.Name, m.Avatar, danmaku
	}
	r.chat = append(r.chat, msg)
	if len(r.chat) > chatKeep {
		r.chat = slices.Delete(r.chat, 0, len(r.chat)-chatKeep)
	}
}

func (r *Room) note(text string) { r.say(nil, text, false) }

// chatAfter is the messages after seq, at most chatBatch of the newest. Call with r.mu held.
func (r *Room) chatAfter(seq int) []ChatMessage {
	i, _ := slices.BinarySearchFunc(r.chat, seq+1, func(m ChatMessage, seq int) int { return m.Seq - seq })
	i = max(i, len(r.chat)-chatBatch)
	return slices.Clone(r.chat[i:])
}

// canSend reports whether m may send another message now, and counts it if so. Call with r.mu held.
func (r *Room) canSend(m *Member) bool {
	now := r.now()
	sent := slices.DeleteFunc(r.sent[m.ID], func(t time.Time) bool { return now.Sub(t) >= chatWindow })
	if len(sent) >= chatBurst {
		r.sent[m.ID] = sent
		return false
	}
	r.sent[m.ID] = append(sent, now)
	return true
}

// Kick removes a member (owner action) and keeps it from rejoining with the same identity.
// shortcut: a kicked member's viewer is closed by its own CoView, not forced by the sharer's host;
// fine among friends, upgrade to ending its Sunshine session if CoView is used with strangers.
func (r *Room) Kick(id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, m := range r.members {
		if m.ID == id {
			if m.Owner {
				return errors.New("不能移出房主")
			}
			r.banned[m.Cert], r.banned[m.token] = true, true
			m.seen = time.Time{}
			r.prune()
			return nil
		}
	}
	return errors.New("这个成员已经不在房间里")
}

func randomHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// join adds a member and returns it. Its profile is cleaned here, as members may run other
// versions; an avatar that is not a small JPEG is dropped, and the member shows its initial.
// Call with r.mu held.
func (r *Room) join(p Profile, addr, cert string, owner bool) *Member {
	m := &Member{ID: randomHex(4), Name: cleanName(p.Name), Bio: cleanBio(p.Bio), Addr: addr, Cert: cert, Owner: owner,
		token: randomHex(16), seen: r.now()}
	if validAvatar(p.Avatar) {
		m.Avatar = avatarHash(p.Avatar)
		r.avatars[m.Avatar] = p.Avatar
	}
	r.members = append(r.members, m)
	if !owner {
		r.note(m.Name + " 加入了房间")
	}
	return m
}

// prune drops members that stopped polling, and the avatars nobody left shows. Call with r.mu held.
func (r *Room) prune() {
	kept := r.members[:0]
	for _, m := range r.members {
		if r.now().Sub(m.seen) < memberTimeout {
			kept = append(kept, m)
			continue
		}
		r.note(m.Name + " 离开了房间") // its share ending goes without saying
		delete(r.sent, m.ID)
		delete(r.sfx.sent, m.ID)
		r.ink.drop(func(e *inkEntry) bool { return e.From == m.ID })
		if r.voice != nil {
			r.voice.Leave(m.ID) // talking or only listening
		}
		r.stopMusic(m.ID)
		if r.share != nil && r.share.MemberID == m.ID {
			r.share = nil
		}
	}
	gone := len(kept) < len(r.members)
	clear(r.members[len(kept):])
	r.members = kept
	if gone {
		for h := range r.avatars {
			if !slices.ContainsFunc(kept, func(m *Member) bool { return m.Avatar == h }) {
				delete(r.avatars, h)
			}
		}
	}
}

func (r *Room) byToken(token string) *Member {
	for _, m := range r.members {
		if m.token == token {
			return m
		}
	}
	return nil
}

func (r *Room) state(you *Member) RoomState {
	s := RoomState{Name: r.name, AllowAll: r.allowAll, AllowInvite: r.allowInvite, You: you.ID, Features: []string{featureChat, featureDanmaku, featureInk, featureInkDelta, featureWaitReady}}
	if r.allowInvite || you.Owner {
		s.Invite = &Invite{Passcode: r.passcode, Addrs: slices.Clone(r.addrs)}
	}
	if r.voice != nil {
		s.Features = append(s.Features, featureVoice, featureMusic, featureSfx)
	}
	if r.music != nil {
		mu := *r.music
		s.Music = &mu
	}
	for _, m := range r.members {
		s.Members = append(s.Members, *m)
	}
	if r.share != nil {
		sh := *r.share
		s.Share = &sh
	}
	return s
}

type roomRequest struct {
	Token    string `json:"token"`
	Passcode string `json:"passcode"`
	Name     string `json:"name"`
	Cert     string `json:"cert"`
	Bio      string `json:"bio,omitempty"`    // join: the caller's profile, which owners on 0.2.3 and before ignore
	Avatar   []byte `json:"avatar,omitempty"` // join: its avatar, a JPEG (base64 in the JSON)
	Hash     string `json:"hash,omitempty"`   // avatar: the one wanted
	Action   string `json:"action"`           // share: start | ready | title | stop
	Title    string `json:"title"`
	Stats    string `json:"stats"`   // state: the caller's viewer stats, "" when not watching
	Version  string `json:"version"` // state: the caller's CoView version

	WaitReady *int `json:"waitReady,omitempty"` // state: last ready share seen, 0 for none
	ShareSeq  int  `json:"shareSeq,omitempty"`  // ready/title/stop: zero for older clients
	// ChatAfter (state, chat) asks for the chat after this message, 0 for the newest chatBatch;
	// unset, as from CoView 0.2.4 and before, the answer carries no chat.
	ChatAfter *int   `json:"chatAfter,omitempty"`
	Text      string `json:"text,omitempty"`    // chat: the message
	Danmaku   bool   `json:"danmaku,omitempty"` // chat: send it over the picture too
	// voice: Action join (with Offer, the caller's WebRTC offer), leave or mute; Muted for join and mute.
	// From 0.4.0 also talk (take a slot, with Muted) and listen (give it back, staying connected),
	// and Listen on join: connect only to hear the room, music above all.
	Offer  string `json:"offer,omitempty"`
	Muted  bool   `json:"muted,omitempty"`
	Listen bool   `json:"listen,omitempty"`
}

// voiceAnswer is what POST /voice answers a join with.
type voiceAnswer struct {
	Answer string `json:"answer"`
	Slot   int    `json:"slot"`
}

// jpegBytes is an answer sent as the picture itself rather than as JSON.
type jpegBytes []byte

// Handler serves the room API: POST /join, /state (also the heartbeat), /share, /chat, /voice, /music, /sfx, /ink, /avatar, /leave;
// and GET /owner-avatar, which needs no passcode: lobbies around show it with the room, as they show the owner's name.
func (r *Room) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /owner-avatar", func(w http.ResponseWriter, req *http.Request) {
		_, jpg := r.OwnerAvatar()
		if jpg == nil {
			http.Error(w, "房主没有头像", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "image/jpeg")
		w.Write(jpg)
	})
	mux.HandleFunc("POST /join", func(w http.ResponseWriter, req *http.Request) {
		var in roomRequest
		if json.NewDecoder(http.MaxBytesReader(w, req.Body, 64<<10)).Decode(&in) != nil || cleanName(in.Name) == "" || in.Cert == "" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		r.mu.Lock()
		closed := r.closed
		r.mu.Unlock()
		if closed {
			http.Error(w, "这个房间已经关闭了", http.StatusGone)
			return
		}
		if in.Passcode != r.passcode {
			time.Sleep(time.Second) // slows down guessing the 6-digit code
			http.Error(w, "房间口令不对", http.StatusForbidden)
			return
		}
		host, _, _ := net.SplitHostPort(req.RemoteAddr)
		r.mu.Lock()
		if r.banned[in.Cert] {
			r.mu.Unlock()
			http.Error(w, "你已被房主移出这个房间", http.StatusForbidden)
			return
		}
		m := r.join(Profile{Name: in.Name, Bio: in.Bio, Avatar: in.Avatar}, host, in.Cert, false)
		r.mu.Unlock()
		json.NewEncoder(w).Encode(map[string]string{"token": m.token, "id": m.ID})
	})
	mux.HandleFunc("POST /state", r.withMember(func(m *Member, in roomRequest) (any, int, string) {
		m.Stats, m.Version = in.Stats, in.Version
		return r.stateWithChat(m, in), 0, ""
	}))
	mux.HandleFunc("POST /chat", r.withMember(func(m *Member, in roomRequest) (any, int, string) {
		text := cleanText(in.Text, maxChatLen)
		switch {
		case text == "":
			return nil, http.StatusBadRequest, "消息是空的"
		case !r.canSend(m):
			return nil, http.StatusTooManyRequests, "发得太快了，歇一下再发"
		}
		r.say(m, text, in.Danmaku)
		return r.stateWithChat(m, in), 0, ""
	}))
	mux.HandleFunc("POST /share", r.withMember(func(m *Member, in roomRequest) (any, int, string) {
		if in.ShareSeq != 0 && (r.share == nil || in.ShareSeq != r.share.Seq) {
			if in.Action == "stop" {
				return r.state(m), 0, "" // the requested share already ended
			}
			return nil, http.StatusConflict, "这次共享已结束"
		}
		switch in.Action {
		case "start":
			if r.share != nil {
				return nil, http.StatusConflict, "已经有人在共享"
			}
			if !m.Owner && !r.allowAll {
				return nil, http.StatusForbidden, "房主只允许自己共享"
			}
			r.seq++
			r.share = &Share{Seq: r.seq, MemberID: m.ID, Title: in.Title}
			r.ink.drop(func(*inkEntry) bool { return true }) // a new picture: nothing drawn on it yet
		case "ready":
			if r.share == nil || r.share.MemberID != m.ID {
				return nil, http.StatusConflict, "你没有在共享"
			}
			if !r.share.Ready {
				r.note(m.Name + " 开始共享「" + r.share.Title + "」")
				r.share.Ready = true
				close(r.shareReady)
				r.shareReady = make(chan struct{})
			}
		case "title": // the sharer switched windows; same share, so viewers stay connected
			if r.share == nil || r.share.MemberID != m.ID {
				return nil, http.StatusConflict, "你没有在共享"
			}
			r.share.Title = in.Title
		case "stop":
			if r.share != nil && (r.share.MemberID == m.ID || m.Owner) {
				r.endShare()
			}
		default:
			return nil, http.StatusBadRequest, "unknown action"
		}
		return r.state(m), 0, ""
	}))
	mux.HandleFunc("POST /voice", r.serveVoice)
	mux.HandleFunc("POST /music", r.withMember(r.serveMusic))
	mux.HandleFunc("POST /sfx", r.serveSfx)
	mux.HandleFunc("POST /ink", r.serveInk)
	mux.HandleFunc("POST /avatar", r.withMember(func(m *Member, in roomRequest) (any, int, string) {
		if b, ok := r.avatars[in.Hash]; ok {
			return jpegBytes(b), 0, ""
		}
		return nil, http.StatusNotFound, "没有这个头像"
	}))
	mux.HandleFunc("POST /leave", r.withMember(func(m *Member, in roomRequest) (any, int, string) {
		m.seen = time.Time{}
		r.prune()
		return map[string]bool{"ok": true}, 0, ""
	}))
	return mux
}

// serveVoice is POST /voice. Setting up a joining member's connection takes a moment, so it
// runs without r.mu, between two lookups of the member with it.
func (r *Room) serveVoice(w http.ResponseWriter, req *http.Request) {
	var in roomRequest
	if json.NewDecoder(http.MaxBytesReader(w, req.Body, 64<<10)).Decode(&in) != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	r.mu.Lock()
	r.prune()
	m := r.byToken(in.Token)
	sfu := r.voice
	switch {
	case r.closed:
		r.tell(m)
		r.mu.Unlock()
		http.Error(w, closedMsg, http.StatusUnauthorized)
		return
	case m == nil:
		r.mu.Unlock()
		http.Error(w, "你已不在房间里", http.StatusUnauthorized)
		return
	case sfu == nil:
		r.mu.Unlock()
		http.Error(w, "房主的 CoView 没有开启语音", http.StatusConflict)
		return
	case in.Action == "leave" || in.Action == "mute" || in.Action == "talk" || in.Action == "listen":
		m.seen = r.now()
		switch in.Action {
		case "leave":
			sfu.Leave(m.ID)
			m.Voice, m.Slot, m.Muted = false, 0, false
			r.stopMusic(m.ID)
		case "mute":
			m.Muted = in.Muted
		case "talk":
			slot, err := sfu.Talk(m.ID, true)
			if err != nil {
				r.mu.Unlock()
				voiceError(w, err)
				return
			}
			m.Voice, m.Slot, m.Muted = true, slot, in.Muted
		case "listen":
			sfu.Talk(m.ID, false)
			m.Voice, m.Slot, m.Muted = false, 0, false
		}
		st := r.state(m)
		r.mu.Unlock()
		json.NewEncoder(w).Encode(st)
		return
	case in.Action != "join" || in.Offer == "":
		r.mu.Unlock()
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	id := m.ID
	r.mu.Unlock()

	answer, slot, err := sfu.Join(id, in.Offer, !in.Listen)
	r.mu.Lock()
	defer r.mu.Unlock()
	m = r.byToken(in.Token)
	switch {
	case m == nil: // it left meanwhile
		if err == nil {
			sfu.Leave(id)
		}
		http.Error(w, "你已不在房间里", http.StatusUnauthorized)
	case err != nil:
		voiceError(w, err)
	default:
		m.seen = r.now()
		if in.Listen {
			m.Voice, m.Slot, m.Muted = false, 0, false
		} else {
			m.Voice, m.Slot, m.Muted = true, slot, in.Muted
		}
		json.NewEncoder(w).Encode(voiceAnswer{answer, slot})
	}
}

// voiceError answers a failed join or talk.
func voiceError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, voice.ErrFull):
		http.Error(w, "语音人数已满（最多 "+strconv.Itoa(voice.Slots)+" 人说话）", http.StatusConflict)
	case errors.Is(err, voice.ErrNotJoined):
		http.Error(w, "语音还没连上", http.StatusConflict)
	default:
		http.Error(w, "语音连接没建立："+err.Error(), http.StatusInternalServerError)
	}
}

// serveMusic is POST /music: Action play (with Title) makes the caller the room's DJ, taking over
// from whoever played before; title names what it plays now; stop ends its music (or anyone's, for
// the owner). The DJ sends the music itself on its voice connection, so it must have one.
func (r *Room) serveMusic(m *Member, in roomRequest) (any, int, string) {
	title := cleanText(in.Title, maxMusicTitle)
	switch in.Action {
	case "play":
		switch {
		case r.voice == nil:
			return nil, http.StatusConflict, "房主的 CoView 没有开启语音"
		case !m.Owner && !r.allowAll:
			return nil, http.StatusForbidden, "房主只允许自己放音乐"
		}
		if _, ok := r.voice.Slot(m.ID); !ok {
			return nil, http.StatusConflict, "语音还没连上"
		}
		if r.music == nil || r.music.DJ != m.ID {
			r.musicSeq++
			r.music = &Music{DJ: m.ID, Seq: r.musicSeq}
			r.voice.SetDJ(m.ID)
			r.note(m.Name + " 开始放音乐")
		}
		r.music.Title = title
	case "title":
		if r.music == nil || r.music.DJ != m.ID {
			return nil, http.StatusConflict, "你没有在放音乐"
		}
		r.music.Title = title
	case "stop":
		if r.music != nil && (r.music.DJ == m.ID || m.Owner) {
			r.stopMusic(r.music.DJ)
		}
	default:
		return nil, http.StatusBadRequest, "unknown action"
	}
	return r.state(m), 0, ""
}

// tell notes that m (if a member) heard that the room closed. Call with r.mu held.
func (r *Room) tell(m *Member) {
	if m != nil {
		r.told[m.ID] = true
	}
}

// stateWithChat is the state for m, with the chat after in.ChatAfter if it asked. Call with r.mu held.
func (r *Room) stateWithChat(m *Member, in roomRequest) RoomState {
	s := r.state(m)
	if in.ChatAfter != nil {
		s.Chat = r.chatAfter(*in.ChatAfter)
	}
	return s
}

// requestMember authenticates the request and refreshes its heartbeat. Call with r.mu held.
func (r *Room) requestMember(w http.ResponseWriter, token string) *Member {
	r.prune()
	m := r.byToken(token)
	if r.closed {
		r.tell(m)
		http.Error(w, closedMsg, http.StatusUnauthorized)
		return nil
	}
	if m == nil {
		msg := "你已不在房间里（掉线太久）"
		if r.banned[token] {
			msg = "你被房主移出了房间"
		}
		http.Error(w, msg, http.StatusUnauthorized)
		return nil
	}
	m.seen = r.now()
	return m
}

// withMember runs f for an authenticated member with r.mu held.
func (r *Room) withMember(f func(m *Member, in roomRequest) (any, int, string)) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		var in roomRequest
		if json.NewDecoder(http.MaxBytesReader(w, req.Body, 64<<10)).Decode(&in) != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		m := r.requestMember(w, in.Token)
		if m == nil {
			return
		}
		if in.WaitReady != nil && req.URL.Path == "/state" && *in.WaitReady == r.share.readySeq() {
			ready := r.shareReady
			r.mu.Unlock()
			select {
			case <-ready:
			case <-time.After(pollInterval):
			case <-req.Context().Done():
			}
			r.mu.Lock()
			if req.Context().Err() != nil {
				return
			}
			if m = r.requestMember(w, in.Token); m == nil {
				return
			}
		}
		out, code, msg := f(m, in)
		if code != 0 {
			http.Error(w, msg, code)
			return
		}
		if b, ok := out.(jpegBytes); ok {
			w.Header().Set("Content-Type", "image/jpeg")
			w.Write(b)
			return
		}
		json.NewEncoder(w).Encode(out)
	}
}
