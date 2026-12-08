package main

import (
	"encoding/json"
	"os"
	"path/filepath"

	"coview/voice"
)

// Prefs are the small things CoView remembers between runs, so they need no retyping.
type Prefs struct {
	Nick       string     `json:"nick"`
	Bio        string     `json:"bio"`        // the one line under the name, "" for none
	Avatar     string     `json:"avatar"`     // hash of avatar.jpg in the data folder, "" for the name's initial
	JoinAddr   string     `json:"joinAddr"`   // the room address that last worked
	ShareApp   string     `json:"shareApp"`   // program of the window last shared, such as vlc.exe
	ShareTitle string     `json:"shareTitle"` // and its title, to pick the same one of its windows
	Theme      string     `json:"theme"`      // 外观: "" follows Windows, or light or dark
	InviteShut bool       `json:"inviteShut"` // the owner folded the invite card away
	Voice      VoicePrefs `json:"voice"`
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
