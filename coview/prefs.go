package main

import (
	"encoding/json"
	"os"
	"path/filepath"

	"coview/voice"
)

// Prefs are the small things CoView remembers between runs, so they need no retyping.
type Prefs struct {
	Nick       string        `json:"nick"`
	Bio        string        `json:"bio"`        // the one line under the name, "" for none
	Avatar     string        `json:"avatar"`     // hash of avatar.jpg in the data folder, "" for the name's initial
	JoinAddr   string        `json:"joinAddr"`   // the room address that last worked
	ShareApp   string        `json:"shareApp"`   // program of the window last shared, such as vlc.exe
	ShareTitle string        `json:"shareTitle"` // and its title, to pick the same one of its windows
	Theme      string        `json:"theme"`      // 外观: "" follows Windows, or light or dark
	InviteShut bool          `json:"inviteShut"` // the owner folded the invite card away
	Voice      VoicePrefs    `json:"voice"`
	Sound      SoundPrefs    `json:"sound"` // the sound console's (sound.go)
	Danmaku    DanmakuPrefs  `json:"danmaku"`
	Pen        PenPrefs      `json:"pen"`
	ShareBar   SharebarPrefs `json:"shareBar"`
}

// DanmakuPrefs are how bullet comments (弹幕) cross the picture, and whether the user's chat
// messages go up as ones. Each choice is 1 to the number of choices, and 0 for the default.
type DanmakuPrefs struct {
	Hide    bool `json:"hide,omitempty"`    // 显示弹幕 is off
	Private bool `json:"private,omitempty"` // 聊天同时发成弹幕 is off: the user's messages stay in the chat
	Size    int  `json:"size,omitempty"`    // small, medium, large; medium by default
	Speed   int  `json:"speed,omitempty"`   // slow, medium, fast; medium by default
	Area    int  `json:"area,omitempty"`    // the top quarter of the picture, its top half, all of it; the top half by default
	Opacity int  `json:"opacity,omitempty"` // percent, 20 to 100; 0 for 90
	// 共享时显示在我的窗口上 is off: while the user shares, none cross the shared window on their screen
	NotOnShare bool `json:"notOnShare,omitempty"`
}

// PenPrefs are how the pen (画笔) draws: its color (penColors), width (penWidths), shape
// (inkShapes) and how long a stroke stays (penKeeps), each 1 to the number of choices, 0 for the default.
type PenPrefs struct {
	Color int `json:"color,omitempty"` // red by default
	Width int `json:"width,omitempty"` // medium by default
	Shape int `json:"shape,omitempty"` // free by default
	Keep  int `json:"keep,omitempty"`  // 5 seconds by default
	// 共享时显示在我的窗口上 is off: while the user shares, the others' strokes do not show on the
	// shared window on their screen, and they cannot draw there
	NotOnShare bool `json:"notOnShare,omitempty"`
}

// SharebarPrefs are the sharer's toolbar's (ui_sharebar.go).
type SharebarPrefs struct {
	Hide bool `json:"hide,omitempty"` // 共享工具栏 is off: none shows on the shared window
}

// choice is a saved choice v of n as an index, def for none or one out of range.
func choice(v, n, def int) int {
	if v < 1 || v > n {
		return def
	}
	return v - 1
}

// VoicePrefs are how this CoView talks in a room's voice.
type VoicePrefs struct {
	Mic        string `json:"mic,omitempty"`        // the microphone's name, "" for Windows' default
	Speaker    string `json:"speaker,omitempty"`    // the speakers', "" for the default
	PushToTalk bool   `json:"pushToTalk,omitempty"` // send only while TalkKey is held
	TalkKey    int    `json:"talkKey,omitempty"`    // a Windows virtual-key code; 0 for the default, defaultTalkKey
	Noise      int    `json:"noise,omitempty"`      // noise suppression 1-4 (low to very high), 0 for high; -1 off
}

// defaultTalkKey is the mouse's back side button, which games rarely use.
const defaultTalkKey = 0x05

func (v VoicePrefs) talkKey() int {
	if v.TalkKey == 0 {
		return defaultTalkKey
	}
	return v.TalkKey
}

func (v VoicePrefs) noise() voice.NoiseLevel {
	switch {
	case v.Noise < 0:
		return voice.NoiseOff
	case v.Noise == 0 || v.Noise > int(voice.NoiseVeryHigh):
		return voice.NoiseHigh
	}
	return voice.NoiseLevel(v.Noise)
}

func prefsFile(dataDir string) string { return filepath.Join(dataDir, "prefs.json") }

// readPrefs returns what was saved; a missing or damaged file just starts over.
func readPrefs(dataDir string) Prefs {
	var p Prefs
	if b, err := os.ReadFile(prefsFile(dataDir)); err == nil {
		json.Unmarshal(b, &p)
	}
	return p
}

func writePrefs(dataDir string, p Prefs) error {
	b, _ := json.MarshalIndent(p, "", "  ")
	return os.WriteFile(prefsFile(dataDir), b, 0o600)
}

// lastWindow finds the window last shared among ws: the one with the same title, else any
// window of the same program; nil if that program has none open.
func lastWindow(ws []Window, app, title string) *Window {
	var found *Window
	for i, w := range ws {
		if w.App != app || app == "" {
			continue
		}
		if w.Title == title {
			return &ws[i]
		}
		if found == nil {
			found = &ws[i]
		}
	}
	return found
}
