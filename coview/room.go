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
	"sync"
	"time"
)

// RoomPort is where the owner's CoView serves the room.
const RoomPort = 47900

// memberTimeout drops a member (and frees the share lock it holds) once it stops polling.
const memberTimeout = 6 * time.Second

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

// RoomState is what every member polls.
type RoomState struct {
	Name     string   `json:"name"`
	AllowAll bool     `json:"allowAll"` // false: only the owner may share
	Members  []Member `json:"members"`
	Share    *Share   `json:"share"`
	You      string   `json:"you"`
}

// Room is the owner's in-memory room service.
type Room struct {
	mu       sync.Mutex
	name     string
	passcode string
	allowAll bool
	members  []*Member
	share    *Share
	seq      int
	banned   map[string]bool   // certs and tokens of kicked members (disjoint strings, so one set)
	avatars  map[string][]byte // the members' avatars, by hash
	now      func() time.Time
}

func NewRoom(name string, allowAll bool) *Room {
	n, _ := rand.Int(rand.Reader, big.NewInt(1000000))
	return &Room{name: name, passcode: fmt.Sprintf("%06d", n.Int64()), allowAll: allowAll, banned: map[string]bool{}, avatars: map[string][]byte{}, now: time.Now}
}

func (r *Room) Passcode() string { return r.passcode }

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

// ForceStop ends whoever is sharing (owner action).
func (r *Room) ForceStop() {
	r.mu.Lock()
	r.share = nil
	r.mu.Unlock()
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
	return m
}

// prune drops members that stopped polling, and the avatars nobody left shows. Call with r.mu held.
func (r *Room) prune() {
	kept := r.members[:0]
	for _, m := range r.members {
		if r.now().Sub(m.seen) < memberTimeout {
			kept = append(kept, m)
		} else if r.share != nil && r.share.MemberID == m.ID {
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
	s := RoomState{Name: r.name, AllowAll: r.allowAll, You: you.ID}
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
}

// jpegBytes is an answer sent as the picture itself rather than as JSON.
type jpegBytes []byte

// Handler serves the room API: POST /join, /state (also the heartbeat), /share, /avatar, /leave.
func (r *Room) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /join", func(w http.ResponseWriter, req *http.Request) {
		var in roomRequest
		if json.NewDecoder(http.MaxBytesReader(w, req.Body, 64<<10)).Decode(&in) != nil || cleanName(in.Name) == "" || in.Cert == "" {
			http.Error(w, "bad request", http.StatusBadRequest)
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
		return r.state(m), 0, ""
	}))
	mux.HandleFunc("POST /share", r.withMember(func(m *Member, in roomRequest) (any, int, string) {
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
		case "ready":
			if r.share == nil || r.share.MemberID != m.ID {
				return nil, http.StatusConflict, "你没有在共享"
			}
			r.share.Ready = true
		case "title": // the sharer switched windows; same share, so viewers stay connected
			if r.share == nil || r.share.MemberID != m.ID {
				return nil, http.StatusConflict, "你没有在共享"
			}
			r.share.Title = in.Title
		case "stop":
			if r.share != nil && (r.share.MemberID == m.ID || m.Owner) {
				r.share = nil
			}
		default:
			return nil, http.StatusBadRequest, "unknown action"
		}
		return r.state(m), 0, ""
	}))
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

// withMember decodes the request, authenticates the token, refreshes the heartbeat
// and runs f with r.mu held.
func (r *Room) withMember(f func(m *Member, in roomRequest) (any, int, string)) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		var in roomRequest
		if json.NewDecoder(http.MaxBytesReader(w, req.Body, 64<<10)).Decode(&in) != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		r.prune()
		m := r.byToken(in.Token)
		if m == nil {
			msg := "你已不在房间里（掉线太久）"
			if r.banned[in.Token] {
				msg = "你被房主移出了房间"
			}
			http.Error(w, msg, http.StatusUnauthorized)
			return
		}
		m.seen = r.now()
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
