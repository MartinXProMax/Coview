package main

// While the user shares, they are busy in the shared window, not in CoView's: the keys that work
// the pen and the bullet comments there are global hotkeys, held only while they are of use.

// hotkey is a key combination that works whichever program has the keyboard.
type hotkey struct {
	id       int
	mods, vk uint32 // as RegisterHotKey takes them
	name     string
}

const (
	modAlt  = 0x1
	modCtrl = 0x2
)

var (
	hkPen     = hotkey{1, modCtrl | modAlt, 'P', "Ctrl+Alt+P"}
	hkDanmaku = hotkey{2, modCtrl | modAlt, 'D', "Ctrl+Alt+D"}
	hkEsc     = hotkey{3, 0, 0x1b, "Esc"} // only while the pen is on over the shared window
)

// Ctrl+Alt+1 to 9 play the first nine sounds of the effects board, while in a room that has it.
const (
	hkSfxFirst = 10 // the id of Ctrl+Alt+1; the others follow
	sfxKeys    = 9
)

func hkSfx(i int) hotkey {
	return hotkey{hkSfxFirst + i, modCtrl | modAlt, uint32('1' + i), "Ctrl+Alt+" + string(rune('1'+i))}
}

// hotkeys are the global hotkeys CoView holds. It lives on the UI goroutine.
type hotkeys struct {
	fire  func(id int)          // when one is pressed, on a goroutine of its own
	taken func(id int, ok bool) // after each try to hold one: ok false when another program holds it; same goroutine
	on    map[int]bool
	set   func(k hotkey, on bool) // registers or drops k; nil until a first one is wanted
}

// want holds k, or lets go of it.
func (h *hotkeys) want(k hotkey, on bool) {
	if h.on[k.id] == on {
		return
	}
	if h.on == nil {
		h.on = map[int]bool{}
	}
	h.on[k.id] = on
	if h.set == nil && on {
		h.set = startHotkeys(h.fire, h.taken)
	}
	if h.set != nil {
		h.set(k, on)
	}
}
