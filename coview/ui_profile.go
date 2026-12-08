package main

import (
	"maps"
	"time"
	"unicode/utf16"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The profile card is who you are to the room: your avatar, name and bio, edited where they
// show and saved as you type. In a wide lobby it stands beside the cards (profileRail), filling
// what full screen leaves empty; otherwise it is a bar above them (profileBar).

// railMin is the lobby's width from which the profile card stands beside the cards.
const railMin = 1200

// profileUI is the profile card's state, and the avatars the window has, its own and the room's.
type profileUI struct {
	bio       *ui.Signal[string]
	myPic     *ui.Signal[string]                // hash of this CoView's avatar, "" for none
	pics      *ui.Signal[map[string]*ui.Bitmap] // avatars by hash: this CoView's, and the room's as they come
	asked     map[string]bool                   // avatars fetched, or being fetched
	saves     chan [2]string                    // name and bio to save: the latest only, in order
	saveLater func()                            // cancels the save waiting for the typing to stop
	cropping  *ui.Signal[*cropping]             // the picture picked for the avatar, being cropped
}

var (
	// inlineField is a text field that reads as plain text until pointed at or focused.
	inlineField = s.Of(s.Width(s.Fill), s.Gap(8), s.Padding(0, 8), s.Margin(0, -9), s.Radius(8), s.BorderWidth(1), s.BorderColor(s.Transparent),
		ui.Animate(quick), s.Hover(s.BorderColor(cLine2)),
		s.FocusWithin(s.BorderColor(cAccent), s.Background(cField), s.Shadow(s.BoxShadow{Spread: 3, Color: cAccentTint})))
	bareInput = s.Of(s.Grow(1), s.MinWidth(0), s.Padding(0), s.BorderWidth(0), s.Background(s.Transparent), s.Shadow(s.BoxShadow{}))
	icCamera  = lucide(`<path d="M14.5 4h-5L7 7H4a2 2 0 0 0-2 2v9a2 2 0 0 0 2 2h16a2 2 0 0 0 2-2V9a2 2 0 0 0-2-2h-3l-2.5-3z"/><circle cx="12" cy="13" r="3"/>`)
)

func (u *coviewUI) initProfile(p Prefs) {
	u.bio, u.myPic = ui.NewSignal(p.Bio), ui.NewSignal("")
	u.pics = ui.NewSignalFunc(map[string]*ui.Bitmap(nil), nil)
	u.asked = map[string]bool{}
	u.cropping = ui.NewSignal[*cropping](nil)
	u.showOwnAvatar(u.ctrl.OwnAvatar())
	u.saves = make(chan [2]string, 1)
	go func() { // for the window's life: the focus can leave a field even as it closes
		for p := range u.saves {
			u.ctrl.SetProfileText(p[0], p[1])
		}
	}()
}

// saveProfileSoon saves the name and bio once the typing stops for a moment.
func (u *coviewUI) saveProfileSoon() {
	if u.saveLater != nil {
		u.saveLater()
	}
	u.saveLater = u.c.After(400*time.Millisecond, u.saveProfileNow)
}

// saveProfileNow saves the name and bio, off the main thread: the prefs file is on disk.
func (u *coviewUI) saveProfileNow() {
	if u.saveLater != nil {
		u.saveLater()
		u.saveLater = nil
	}
	select {
	case <-u.saves: // replaced by what is newer
	default:
	}
	u.saves <- [2]string{u.nick.Peek(), u.bio.Peek()}
}

// shownName is the name the room will show: the one typed, else the last saved, else the PC's.
func (u *coviewUI) shownName() string {
	v := u.v.Get()
	return firstNonEmpty(cleanName(u.nick.Get()), cleanName(v.Nick), cleanName(v.Hostname), "无名氏")
}

// profileRail is the profile card beside the lobby's cards, in a wide window.
func (u *coviewUI) profileRail() {
	ui.Column().Label("个人资料").Style(card, s.Width(288), s.NoShrink(true), s.Gap(14)).Children(func() {
		ui.Text("个人资料").Style(h3)
		u.myAvatar(80)
		ui.Column().Style(s.Gap(4)).Children(func() {
			u.nameField(18)
			u.bioField(13)
		})
		ui.Box().Style(s.Height(1), s.Background(cLine))
		ui.Text("别人看到的你").Style(h3)
		u.preview()
		ui.Row().Style(s.Gap(6), s.FontSize(12), s.TextColor(cText3)).Children(func() {
			icon(icMonitor, 13)
			ui.Text(func() string { return firstNonEmpty(u.v.Get().Hostname, "本机") + " · CoView " + appVersion() }).Style(ellips)
		})
	})
}

// profileBar is the profile card above the lobby's cards, when there is no room beside them.
func (u *coviewUI) profileBar() {
	compact := func() bool { return u.c.Size().Get().Width < 720 }
	ui.Row().Label("个人资料").Style(card, s.Margin(22, 0, 0, 0), s.Gap(14), s.Padding(14, 18), s.Align(s.Center)).Children(func() {
		ui.Show(compact, func() { u.myAvatar(40) }, func() { u.myAvatar(48) })
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			u.nameField(16)
			u.bioField(13)
		})
		ui.Column().Hidden(compact).Style(s.Align(s.End), s.Gap(2), s.FontSize(12), s.TextColor(cText3), s.NoShrink(true)).Children(func() {
			ui.Text(func() string { return u.v.Get().Hostname })
			ui.Text(func() string { return "CoView " + appVersion() })
		})
	})
}

// myAvatar is this CoView's avatar, size DIPs across: a click offers to change it, and a picture
// dropped on it becomes it.
func (u *coviewUI) myAvatar(size float32) {
	badge := max(18, size*.3)
	b := ui.ButtonBase().Label("更换头像").Tooltip("更换头像，也可以把图片拖到这里").Style(s.Width(size), s.Height(size), s.NoShrink(true), s.Padding(0),
		s.Radius(size/2), s.Cursor(s.CursorPointer), ui.Animate(press), s.Pressed(s.Scale(.97)))
	b.Group().Children(func() {
		avatar(u.shownName, size, u.pic(u.myPic.Get))
		ui.Column().Style(s.Position(s.Absolute), s.Top(0), s.Left(0), s.Width(size), s.Height(size), s.Radius(size/2), s.Align(s.Center), s.Justify(s.Center),
			s.Gap(2), s.Background(s.RGBA(0, 0, 0, .45)), s.TextColor(s.Hex("#ffffff")), s.FontSize(12), s.FontWeight(s.Medium),
			s.Opacity(0), s.GroupHover(s.Opacity(1)), ui.Animate(quick)).Children(func() {
			icon(icCamera, max(16, size/4))
			if size >= 64 {
				ui.Text("更换")
			}
		})
		ui.Box().Style(s.Position(s.Absolute), s.Right(-2), s.Bottom(-2), s.Width(badge), s.Height(badge), s.Radius(badge/2), s.Align(s.Center), s.Justify(s.Center),
			s.Background(cSurface2), s.BorderWidth(2), s.BorderColor(cSurface), s.TextColor(cText2)).Children(func() {
			icon(icCamera, badge/2)
		})
	})
	b.PopoverMenuButton(func(m *ui.Menu) {
		m.Item("选择图片…").OnClick(u.pickAvatar)
		m.Item("恢复默认头像").Disabled(u.myPic.Peek() == "").OnClick(func() {
			u.myPic.Set("")
			go u.ctrl.ClearAvatar()
		})
	})
	b.OnFileDrop(func(files []string) {
		if len(files) > 0 {
			path := files[0]
			go u.openPicture(path)
		}
	})
}

// pickAvatar asks for a picture to crop to the avatar.
func (u *coviewUI) pickAvatar() {
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: u.win, Title: "选择头像图片",
			Filters: []mygo.FileFilter{{Name: "图片", Extensions: []string{"png", "jpg", "jpeg", "gif", "webp"}}}})
		if err == nil && len(paths) > 0 {
			u.openPicture(paths[0])
		}
	}()
}

func (u *coviewUI) showOwnAvatar(jpg []byte) {
	h := avatarHash(jpg)
	if h != "" {
		if b, err := ui.DecodeBitmap(jpg); err == nil {
			u.addPic(h, b)
		} else {
			h = ""
		}
	}
	u.myPic.Set(h)
}

func (u *coviewUI) addPic(hash string, b *ui.Bitmap) {
	m := maps.Clone(u.pics.Peek())
	if m == nil {
		m = map[string]*ui.Bitmap{}
	}
	m[hash] = b
	u.pics.Set(m)
}

// pic is the avatar of the hash, once the window has it.
func (u *coviewUI) pic(hash func() string) func() *ui.Bitmap {
	return func() *ui.Bitmap {
		if h := hash(); h != "" {
			return u.pics.Get()[h]
		}
		return nil
	}
}

// watchAvatars fetches each room member's avatar once, as its hash shows up in the room, and the
// avatar of each room's owner the lobby lists. One that fails is asked for again as the room
// next changes (or the lobby looks again), 5 s on.
func (u *coviewUI) watchAvatars() {
	ui.Effect(func() {
		r := u.v.Get().Room
		if r == nil {
			return
		}
		for _, m := range r.Members {
			u.fetchPic(m.Avatar, func() ([]byte, error) { return u.ctrl.Avatar(m.Avatar) })
		}
	})
	ui.Effect(func() {
		for _, r := range u.found.Get() {
			u.fetchPic(r.Avatar, func() ([]byte, error) { return u.ctrl.RoomAvatar(r.Addr, r.Avatar) })
		}
	})
}

// fetchPic gets the avatar of hash with get, off the main thread, unless the window has it or
// is getting it already.
func (u *coviewUI) fetchPic(h string, get func() ([]byte, error)) {
	if h == "" || u.asked[h] || u.pics.Peek()[h] != nil {
		return
	}
	u.asked[h] = true
	go func() {
		b, err := get()
		u.c.Post(func() {
			if err != nil {
				u.c.After(5*time.Second, func() { delete(u.asked, h) })
				return
			}
			if bm, err := ui.DecodeBitmap(b); err == nil {
				u.addPic(h, bm)
			}
		})
	}()
}

// forgetAvatars drops the room's avatars, as the window leaves it; its own stays.
func (u *coviewUI) forgetAvatars() {
	own := u.myPic.Peek()
	m := map[string]*ui.Bitmap{}
	if b := u.pics.Peek()[own]; b != nil {
		m[own] = b
	}
	u.pics.Set(m)
	clear(u.asked)
}

// nameField edits the name in place, saving as it is typed; emptied, it goes back to the last
// name as the focus leaves it.
func (u *coviewUI) nameField(size float32) {
	ui.Row().Style(inlineField, s.Height(size+16)).Children(func() {
		in := ui.TextInput(u.nick).MaxLength(maxNameLen).Placeholder(func() string { return firstNonEmpty(u.v.Get().Hostname, "你的名称") }).
			OnChange(u.saveProfileSoon)
		in.Label("你的名称").Style(bareInput, s.Height(size+12), s.FontSize(size), s.FontWeight(s.Semibold)).OnFocusLeave(func() {
			if cleanName(u.nick.Peek()) == "" {
				v := u.v.Peek()
				u.nick.Set(firstNonEmpty(v.Nick, v.Hostname))
			}
			u.saveProfileNow()
		})
	})
}

// bioField edits the one-line bio in place, counting what is left while it has the focus.
func (u *coviewUI) bioField(size float32) {
	focused := ui.NewSignal(false)
	used := func() int { return len(utf16.Encode([]rune(u.bio.Get()))) } // as MaxLength counts
	ui.Row().Style(inlineField, s.Height(size+16)).Children(func() {
		in := ui.TextInput(u.bio).MaxLength(maxBioLen).Placeholder("写一句话介绍自己（可不填）").OnChange(u.saveProfileSoon)
		in.Label("简介").Style(bareInput, s.Height(size+12), s.FontSize(size), s.TextColor(cText2), s.Focused(s.TextColor(cText))).
			OnFocus(focused.Set).OnFocusLeave(u.saveProfileNow)
		ui.Text(func() string { return itoa(used()) + "/" + itoa(maxBioLen) }).Hidden(func() bool { return !focused.Get() }).
			Style(s.FontSize(11.5), s.TextColor(cText3), s.NoWrap(true), s.When(func() bool { return used() > maxBioLen-5 }, s.TextColor(cWarnText)))
	})
}

// preview is this CoView as the room's member list will show it.
func (u *coviewUI) preview() {
	bio := func() string { return cleanBio(u.bio.Get()) }
	ui.Row().Style(s.Gap(10), s.Padding(7, 8), s.Radius(10), s.Background(cBg1), s.BorderWidth(1), s.BorderColor(cLine)).Children(func() {
		avatar(u.shownName, 30, u.pic(u.myPic.Get))
		ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
			ui.Row().Style(s.Gap(6)).Children(func() {
				ui.Text(u.shownName).Style(ellips, s.FontWeight(s.Medium))
				ui.Text("你").Style(tag)
			})
			ui.Text(bio).Hidden(func() bool { return bio() == "" }).Style(ellips, s.FontSize(12), s.TextColor(cText3))
		})
	})
}
