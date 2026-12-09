package main

import (
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// coviewUI is CoView's window: the lobby, the room and the settings, drawn by MyGo's native UI.
// It shows what Controller.State says, polled twice a second, and calls the controller's
// methods off the main thread, since most of them wait on the network or a process.
type coviewUI struct {
	ctrl *Controller
	win  *mygo.Window // nil in tests
	c    *ui.Context

	v         *ui.Signal[View]   // the last State
	errMsg    *ui.Signal[string] // the last action's error
	shut      *ui.Signal[string] // the message the user closed, so it stays closed
	settings  *ui.Signal[bool]   // the settings window is open
	focus     *ui.Signal[bool]   // 专注观看: just the picture and its controls
	full      *ui.Signal[bool]   // the picture fills the screen
	kick      *ui.Signal[Member] // asking whether to remove this member
	picker    *ui.Signal[bool]   // the window picker is open
	switchTo  *ui.Signal[bool]   // the picker switches the running share rather than starting one
	windows   *ui.Signal[[]Window]
	closeOn   *ui.Signal[bool] // asking before closing CoView ends a room or a share
	closeWhat closeAsk
	closeGo   func() // closes CoView, once the user said so

	// lobby
	nick, roomName, joinAddr, joinCode *ui.Signal[string]
	ownerOnly                          *ui.Signal[int] // 谁可以共享: 0 everyone, 1 the owner
	found                              *ui.Signal[[]FoundRoom]
	scanning                           *ui.Signal[bool]
	picked                             *ui.Signal[string] // the found room clicked

	// room
	inviteOpen *ui.Signal[bool]
	copied     *ui.Signal[bool]
	volume     *ui.Signal[float64]
	beforeMute float64 // shortcut: not saved, so unmuting after a restart goes to 100
	ph         *ui.Memo[phase]
	stage      ui.Element
	lastStage  [4]float32
	ctlBar     ui.Element // the controls under the picture, whose tooltips reach up over it (tipLane)

	ov      *overlayState   // bullet comments and the pen (ui_overlay.go)
	savedOv savedOverlay    // as last saved
	hot     hotkeys         // the global ones, while we share
	hotLost *ui.Signal[int] // bit 1<<id of each of them another program holds, so Windows would not give it to us
	ovWin   *overlayWindow  // the overlay (ui_overlay.go); nil in tests

	settingsUI
	updateUI
	profileUI
	chatUI
	voiceUI
	soundUI
}

func (u *coviewUI) view() {
	u.c = ui.Current()
	u.c.SetThemes(themes())
	p := u.ctrl.savedPrefs()
	u.v = ui.NewSignalFunc(View{}, func(a, b View) bool { return reflect.DeepEqual(a, b) })
	u.errMsg, u.shut = ui.NewSignal(""), ui.NewSignal("")
	u.settings, u.focus, u.full, u.picker, u.switchTo = ui.NewSignal(false), ui.NewSignal(false), ui.NewSignal(false), ui.NewSignal(false), ui.NewSignal(false)
	u.kick = ui.NewSignal(Member{})
	u.closeOn = ui.NewSignal(false)
	u.windows = ui.NewSignalFunc([]Window(nil), nil)
	u.nick, u.roomName, u.joinAddr, u.joinCode = ui.NewSignal(p.Nick), ui.NewSignal(""), ui.NewSignal(p.JoinAddr), ui.NewSignal("")
	u.ownerOnly = ui.NewSignal(0)
	u.found = ui.NewSignalFunc([]FoundRoom(nil), nil)
	u.scanning, u.picked = ui.NewSignal(false), ui.NewSignal("")
	u.inviteOpen, u.copied = ui.NewSignal(!p.InviteShut), ui.NewSignal(false)
	u.volume = ui.NewSignal(100.0)
	u.beforeMute = 100
	u.ph = ui.NewMemo(func() phase { return phaseOf(u.v.Get()) })
	// the watching volume, from the bar under the picture, the mixer or the settings: saved once
	// the state is in, so the 100 it starts at never overwrites the volume saved
	ui.Watch(func() int { return int(u.volume.Get() + .5) }, func(v, _ int) {
		if cur := u.v.Peek(); cur.Hostname != "" && v != cur.Volume {
			go u.ctrl.SetVolume(v)
		}
	})
	u.initSettings(p)
	u.initUpdates()
	u.initProfile(p)
	u.initChat()
	u.initVoice()
	u.initOverlay(p)
	u.initSound(p) // after the overlay's: the effects' keys are hotkeys as the pen's

	u.poll()
	u.scan()

	u.c.Root().Style(s.Background(cBg), s.TextColor(cText))
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
		u.header()
		ui.Box().Style(s.Grow(1), s.MinHeight(0)).Children(func() {
			// the room and the lobby take each other's place in a short fade, so entering or leaving a
			// room never flashes; the one going goes at once
			ui.Show(func() bool { return u.v.Get().InRoom }, func() {
				ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), sceneIn).Children(u.room)
			}, func() {
				ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), sceneIn).Children(u.lobby)
			})
		})
	})
	u.settingsDialog()
	u.toast()
	u.pickerDialog()
	u.kickDialog()
	u.updateDialog()
	u.cropDialog()
	u.closeDialog()
	u.libraryDialog()
	u.shortcuts()
	u.watchStage()
	u.watchAvatars()
	// the sharer's toolbar, a window of its own (ui_sharebar.go), once this view made what it shows
	u.c.Post(func() {
		if u.win != nil {
			u.openSharebar()
		}
	})
}

// poll reads the state twice a second, and at once after each action.
func (u *coviewUI) poll() {
	stop := make(chan struct{})
	ui.OnCleanup(func() { close(stop) })
	go func() {
		t := time.NewTicker(500 * time.Millisecond)
		defer t.Stop()
		for {
			u.refresh()
			select {
			case <-stop:
				return
			case <-t.C:
			}
		}
	}()
}

// refresh reads the state off the main thread and shows it.
func (u *coviewUI) refresh() {
	v := u.ctrl.State()
	u.c.Post(func() { u.show(v) })
}

func (u *coviewUI) show(v View) {
	prev := u.v.Peek()
	if prev.InRoom && !v.InRoom {
		u.scan() // back in the lobby: the rooms around may have changed
		u.forgetAvatars()
	}
	if u.nick.Peek() == "" && prev.Hostname == "" {
		u.nick.Set(firstNonEmpty(v.Nick, v.Hostname))
	}
	if v.Volume != prev.Volume || prev.Hostname == "" {
		u.volume.Set(float64(v.Volume))
	}
	if prev.Hostname == "" {
		u.loadPlayback(v.Playback)
	}
	u.v.Set(v)
	if !v.InRoom || !u.ph.Peek().Embedded {
		u.focus.Set(false)
		u.setFull(false)
	}
	u.reportStage()
}

// act runs fn off the main thread; its error shows in the message until the next action.
func (u *coviewUI) act(fn func() error) {
	u.errMsg.Set("")
	go func() {
		err := fn()
		u.c.Post(func() {
			if err != nil {
				u.errMsg.Set(err.Error())
				u.shut.Set("")
			}
		})
		u.refresh()
	}()
}

func (u *coviewUI) do(fn func()) { u.act(func() error { fn(); return nil }) }

func firstNonEmpty(xs ...string) string {
	for _, x := range xs {
		if x != "" {
			return x
		}
	}
	return ""
}

// narrow is a window too narrow for the picture beside the room: the room stacks under it.
func (u *coviewUI) narrow() bool { return u.c.Size().Get().Width < 900 }

// header is the window's title bar: it drags the window, double-click maximizes, and Windows'
// own buttons sit at its right.
func (u *coviewUI) header() {
	bar := u.c.TitleBar()
	small := func() bool { return u.c.Size().Get().Width < 860 }
	inRoom := func() bool { return u.v.Get().InRoom }
	ui.Row().DragWindow().Hidden(u.full).Style(s.Height(52), s.NoShrink(true), s.Gap(12), s.BorderWidth(0, 0, 1, 0), s.BorderColor(cLine), s.Background(cBg1),
		s.Padding(func() s.Edges { return s.Pad(0, bar.Get().Right+8, 0, 16) })).Children(func() {
		ui.Row().Style(s.Gap(8), s.FontWeight(s.Semibold), s.FontSize(15)).Children(func() {
			brand(22)
			ui.Text("CoView")
		})
		ui.Show(inRoom, func() {
			ui.Row().Style(s.Gap(10), s.MinWidth(0), s.Shrink(1)).Children(func() {
				ui.Box().Style(s.Width(1), s.Height(18), s.Background(cLine2))
				ui.Text(func() string {
					if r := u.v.Get().Room; r != nil {
						return r.Name
					}
					return "正在连接房间…"
				}).Style(ellips, s.FontWeight(s.Semibold))
				ui.Show(func() bool { return u.v.Get().Room != nil }, func() {
					ui.Text(func() string { return itoa(len(u.v.Get().Room.Members)) + " 人" }).Style(tag, tnum).ContentTransition(count)
				})
			})
		})
		ui.Show(func() bool { ph := u.ph.Get(); return ph.LivePill != "" && u.c.Size().Get().Width >= 600 }, func() {
			ui.Row().Style(s.Gap(8), s.Height(26), s.Padding(0, 10), s.Radius(13), s.FontSize(12.5), s.Background(cLiveTint), s.TextColor(cLiveText), s.NoShrink(true),
				ui.Animate(pop), s.Enter(s.Opacity(0), s.Scale(.96)), s.Exit(s.Opacity(0), s.Scale(.98))).Children(func() {
				liveDot(7)
				ui.Text(func() string { return u.ph.Get().LivePill }).Style(s.NoWrap(true))
			})
		})
		ui.Spacer()
		headerButton := func(label func() string, ic *ui.SVG, on func(), pressed func() bool) {
			b := ui.ButtonBase().Label(label).Style(btnGhost, s.Height(32), s.Padding(0, 10),
				s.When(small, s.Width(32), s.Padding(0)), s.When(pressed, s.Background(cSurface2), s.TextColor(cText))).OnClick(on)
			b.Children(func() {
				icon(ic, 16)
				ui.Text(label).Hidden(small)
			})
		}
		u.updatePill(small)
		headerButton(func() string { return "设置" }, icSliders, func() { u.settings.Set(true) }, func() bool { return false })
		ui.Show(inRoom, func() {
			headerButton(func() string {
				if u.v.Get().IsOwner {
					return "关闭房间"
				}
				return "离开房间"
			}, icLeave, func() { u.do(u.ctrl.LeaveRoom) }, func() bool { return false })
		})
	})
}

// brand is CoView's mark: two overlapping circles, the second in the accent.
func brand(size float32) {
	k := size / 24
	ui.Box().Style(s.Width(size), s.Height(size), s.NoShrink(true)).Children(func() {
		ui.Box().Style(s.Position(s.Absolute), s.Left(2.5*k), s.Top(5.5*k), s.Width(13*k), s.Height(13*k), s.Radius(6.5*k), s.Background(cText))
		ui.Box().Style(s.Position(s.Absolute), s.Left(8.5*k), s.Top(5.5*k), s.Width(13*k), s.Height(13*k), s.Radius(6.5*k), s.Background(cAccent), s.Opacity(.9))
	})
}

// toast shows the last action's error, or what CoView has to say, until closed or replaced:
// under the header in the lobby, at the bottom of the room's side column in a room.
func (u *coviewUI) toast() {
	msg := ui.NewMemo(func() string {
		m := firstNonEmpty(u.errMsg.Get(), u.v.Get().Status)
		if m == u.shut.Get() {
			return ""
		}
		return m
	})
	ui.Show(func() bool { return msg.Get() != "" }, func() {
		inRoom := func() bool { return u.v.Get().InRoom }
		ui.Row().Style(s.Position(s.Absolute), s.Align(s.Center), s.Gap(12), s.Padding(10, 8, 10, 10), s.Radius(14), s.FontSize(13), s.LineHeight(1.5),
			s.Background(cSurface), s.BorderWidth(1), s.BorderColor(cLine2), s.Shadow(s.BoxShadow{Y: 24, Blur: 64, Spread: -12, Color: cShadowPop}),
			// s.Dynamic, not s.When: what s.When adds must be constant, and a reactive value
			// there panics on the main thread
			s.Dynamic(func() s.Attr {
				switch {
				case !inRoom(): // centered under the header; auto margins don't center what is placed absolutely
					w := u.c.Size().Get().Width
					width := min(480, w-32)
					return s.Of(s.Top(68), s.Left((w-width)/2), s.Width(s.Px(width)))
				case u.focus.Get() || u.full.Get() || u.narrow():
					return s.Of(s.Right(16), s.Width(308), s.Bottom(16))
				}
				return s.Of(s.Right(16), s.Width(308), s.Bottom(76)) // above the chat's line to write in
			}),
			// in from below and out the same way, faster than it came
			ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 300 * time.Millisecond, Ease: easeUI}, ExitDuration: 180 * time.Millisecond}),
			s.Enter(s.Opacity(0), s.Y(12), s.Scale(.98)), s.Exit(s.Opacity(0), s.Y(8))).
			Label("提示").Children(func() {
			toneIcon(icAlert, toneDanger, 30)
			ui.Text(msg).Style(s.Grow(1), s.MinWidth(0))
			iconButton(icX, "关闭提示", true).Style(s.AlignSelf(s.Start)).OnClick(func() { u.shut.Set(msg.Peek()) })
		})
	})
}

// shortcuts while watching: F full screen, M mute, ↑↓ volume, D bullet comments, P the pen; Esc
// leaves the pen, then full screen, then settings.
func (u *coviewUI) shortcuts() {
	watching := func() bool { return u.ph.Peek().Controls && !u.c.FocusTakesText() }
	ui.Shortcut(0, ui.KeyF, func() {
		if watching() && u.ph.Peek().Embedded {
			u.setFull(!u.full.Peek())
		}
	})
	ui.Shortcut(0, ui.KeyM, func() {
		if watching() {
			u.toggleMute()
		}
	})
	for _, k := range []ui.Key{ui.KeyUp, ui.KeyDown} {
		ui.Shortcut(0, k, func() {
			if watching() {
				d := 10.0
				if k == ui.KeyDown {
					d = -10
				}
				u.setVolume(u.volume.Peek() + d)
			}
		})
	}
	ui.Shortcut(0, ui.KeyD, func() {
		if watching() && u.ph.Peek().Playing {
			u.ov.danmakuOn.Update(func(b bool) bool { return !b })
		}
	})
	ui.Shortcut(0, ui.KeyP, func() {
		if watching() && u.canDraw() {
			u.ov.penOn.Update(func(b bool) bool { return !b })
		}
	})
	// the microphone in the voice: a combination, since typing in the chat must not toggle it
	ui.Shortcut(ui.Ctrl|ui.Shift, ui.KeyM, func() {
		if u.v.Peek().Voice.On {
			u.toggleMic()
		}
	})
	ui.Shortcut(0, ui.KeyEscape, func() {
		switch {
		case u.ov.penOn.Peek():
			u.ov.penOn.Set(false)
		case u.full.Peek():
			u.setFull(false)
		case u.settings.Peek():
			u.settings.Set(false)
		}
	})
}

func (u *coviewUI) setFull(on bool) {
	if u.full.Peek() == on {
		return
	}
	u.full.Set(on)
	if u.win != nil {
		u.win.SetFullScreen(on)
	}
}

func (u *coviewUI) toggleMute() {
	if v := u.volume.Peek(); v > 0 {
		u.beforeMute = v
		u.setVolume(0)
	} else {
		u.setVolume(u.beforeMute)
	}
}

func (u *coviewUI) setVolume(v float64) {
	u.volume.Set(min(100, max(0, v)))
}

// watchStage tells the controller where the picture goes, so Moonlight's window sits exactly on
// the stage, and nowhere while something covers it (the settings window, a dialog): the native
// window would hide whatever the view draws there.
func (u *coviewUI) watchStage() {
	ui.Effect(func() {
		u.c.Size().Get()
		u.stage.Size().Get()
		u.ph.Get()
		u.full.Get()
		u.focus.Get()
		u.settings.Get()
		u.picker.Get()
		u.kick.Get()
		u.updateOn.Get()
		u.closeOn.Get()
		u.reportStage()
	})
}

func (u *coviewUI) reportStage() {
	var r [4]float32
	covered := u.picker.Peek() || u.kick.Peek() != (Member{}) || u.updateOn.Peek() || u.closeOn.Peek() || u.settings.Peek()
	if u.v.Peek().InRoom && u.ph.Peek().Embedded && !covered {
		b := u.stage.LayoutBounds()
		r = [4]float32{b.X, b.Y, b.W, b.H - u.tipLane(b)}
	}
	if r != u.lastStage {
		u.lastStage = r
		u.ctrl.SetStage(r[0], r[1], r[2], r[3])
	}
}

// tipRoom is how far above its buttons a tooltip of the controls under the picture reaches: its
// height and its gap from the button (MyGo puts tips above their anchors).
const tipRoom = 34

// tipLane is how much of the stage's bottom Moonlight's window leaves free, so that the tooltips
// of the controls under it show whole: the native window would hide the part of a tip over it.
// The stage's black shows there, as under a picture that does not fill the stage.
func (u *coviewUI) tipLane(stage ui.Rect) float32 {
	if !u.ctlBar.Valid() || !u.ph.Peek().Controls || u.full.Peek() {
		return 0
	}
	bar := u.ctlBar.LayoutBounds()
	if bar.H <= 0 {
		return 0
	}
	buttons := bar.Y + (bar.H-36)/2 // iconBtn's 36 DIPs, in the middle of the bar
	return min(max(0, tipRoom-(buttons-(stage.Y+stage.H))), stage.H/4)
}

var itoa = strconv.Itoa

// parseInvite reads the room invite the owner copies (see inviteText): every address, and the
// passcode. ok is false for anything else, which then pastes as it is.
func parseInvite(text string) (addr, code string, ok bool) {
	_, after, found := strings.Cut(text, "地址")
	if !found {
		return "", "", false
	}
	after = strings.TrimLeft(after, "：: \t")
	addr, _, _ = strings.Cut(after, "\n")
	addr, _, _ = strings.Cut(addr, "口令")
	_, after, found = strings.Cut(text, "口令")
	if !found {
		return "", "", false
	}
	after = strings.TrimLeft(after, "：: \t")
	if len(after) < 6 || strings.Trim(after[:6], "0123456789") != "" {
		return "", "", false
	}
	return strings.TrimSpace(addr), after[:6], strings.TrimSpace(addr) != ""
}

// inviteText is what 复制邀请 copies: a friend pastes it whole into 加入房间.
func inviteText(v View) string {
	return "来 CoView 一起看「" + v.Room.Name + "」\n地址：" + strings.Join(v.LocalIPs, " / ") + "\n口令：" + v.Passcode +
		"\n在 CoView 的“加入房间”里，把这段话整个粘贴到地址框，再点加入。"
}
