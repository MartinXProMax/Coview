package main

// The sharer's toolbar (共享工具栏): a small bar of CoView's own at the top of the window the user
// shares, on their screen, so that they work the room from where they are busy: who watches, the
// pen and its tools, the bullet comments, the microphone, the room's members and invite, the
// settings of what shows over the window, and stopping the share.
//
// Like the overlay (ui_overlay.go), it is a window of its own, owned by nothing, kept right above
// the shared window in the order of windows and out of every capture; the placer keeps it in
// place. It goes right above the shared window's frame when the display has room for it there.
// Else (a maximized or full-screen window) it goes just inside the frame's top edge, where it
// shows for a few seconds after the share starts, and then only while the mouse comes to that
// edge, under the bar, or the bar has something open: a window over a game, even a small one,
// can keep Windows from handing the game's frames to the display directly. For the same reason
// the window is only as large as what it shows: the placer sizes it to what the view measured,
// which lays out in room of its own (barRoom), so that the window's size never squeezes it.

import (
	"math"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// rect is a rectangle on the screen, in pixels, as Win32 has them.
type rect struct{ L, T, R, B int32 }

func (r rect) has(pt [2]int32) bool {
	return pt[0] >= r.L && pt[0] < r.R && pt[1] >= r.T && pt[1] < r.B
}

const (
	barPad     = 12                      // DIPs of clear window around the bar and what opens under it, for their shadow
	barGap     = 6                       // DIPs between the bar and the shared window's top edge
	barEdge    = 4                       // DIPs either side of the top edge, under the bar, where the mouse calls it in
	barIntro   = 5 * time.Second         // it shows this long when it comes, inside the frame
	barLinger  = 1200 * time.Millisecond // and this long after the mouse leaves it
	barConfirm = 3 * time.Second         // 停止共享 and 移出 wait this long for the second click
	// barSettle: it hides no sooner after it was last wanted, so that Windows took its last frame
	// (see overlayLinger), which would else keep the next waiting once it shows again
	barSettle = time.Second
	barRoom   = 2000 // DIPs wide the view lays out in, more than the bar ever takes
)

// barSpot is where the bar's window goes, in pixels: its top-left corner, and whether that puts
// the bar inside frame, the shared window's. The bar goes centered over frame, kept in work, the
// work area of its display: right above frame when work has room for it there, else just inside
// its top edge. w is the width of the bar's window; top how far below its top the bar's bottom is
// (pad and the bar's height); pad the clear margin around what it shows; gap the room between the
// bar and frame's edge.
func barSpot(frame, work rect, w, top, pad, gap int32) (x, y int32, inside bool) {
	x = (frame.L+frame.R)/2 - w/2
	x = max(min(x, work.R-w+pad), work.L-pad)
	y = frame.T - gap - top
	if y+pad < work.T {
		y, inside = max(frame.T, work.T)+gap-pad, true
	}
	return x, y, inside
}

// sharebar is the sharer's toolbar's window.
type sharebar struct {
	win  *mygo.Window // nil in tests
	hwnd uintptr
	kick func() // asks the placer to look again (Controller.kick)

	// set on the UI goroutine, read by the placer
	on   atomic.Bool  // the settings show the bar
	keep atomic.Bool  // something in it is open or waits for a click: it stays in sight
	top  atomic.Int32 // DIPs from the window's top to the bar's bottom
	w, h atomic.Int32 // DIPs the window takes: what shows, and its clear margin

	// read by the goroutine that kicks the placer
	active  atomic.Bool // it follows a shared window: in sight, or waiting for the mouse
	inSight atomic.Bool

	// on the placer's goroutine
	shown, freed bool
	wasOn        bool
	wanted       time.Time // when it was last wanted in sight
	until        time.Time // it shows till then, having just come
	called       time.Time // when the mouse was last at the edge or over it
	now          func() time.Time
}

// openSharebar makes the sharer's toolbar, hidden until the placer has a shared window for it.
// UI goroutine, once the main window's view ran.
func (u *coviewUI) openSharebar() {
	b := &sharebar{kick: u.ctrl.kick, now: time.Now}
	b.w.Store(760) // until the view measured what it shows
	b.h.Store(72)
	b.win = mygo.NewWindow(mygo.WindowOptions{Title: "CoView 共享工具栏", Width: 760, Height: 72, Parent: u.win,
		Frameless: true, Transparent: true, SkipTaskbar: true, DisableFocus: true, DisableShadow: true,
		DisableResize: true, DisableMinimize: true, DisableMaximize: true, DisableFullScreen: true, Hidden: true,
		Content: ui.View(func() { u.sharebarView(b) })})
	b.hwnd = b.win.NativeHandle()
	keepFromCapture(b.hwnd, true) // the main thread, the window's own
	u.ctrl.setSharebar(b)
	// The shared window moves without a word to CoView, and the mouse comes to its edge: while the
	// bar is in sight the placer looks about 60 times a second, else 10 while it follows one
	go func() {
		for n := 0; ; n++ {
			time.Sleep(16 * time.Millisecond)
			if b.inSight.Load() || b.active.Load() && n%6 == 0 {
				b.kick()
			}
		}
	}()
}

// setSharebar hands the placer the sharer's toolbar.
func (c *Controller) setSharebar(b *sharebar) {
	c.mu.Lock()
	c.sharebar = b
	c.mu.Unlock()
	c.kick()
}

// follow keeps the bar on target, the window the user shares (0: none), right above above in the
// order of windows: the overlay while it covers target, else target. The placer calls it each
// time it runs.
func (b *sharebar) follow(target, above uintptr) {
	if b == nil || b.win == nil {
		return
	}
	on := target != 0 && b.on.Load() && windowVisible(target) && !windowMinimized(int64(target))
	b.active.Store(on)
	now := b.now()
	if on && !b.wasOn {
		b.until = now.Add(barIntro)
	}
	b.wasOn = on
	show := false
	var frame rect
	if on {
		frame, on = windowFrame(target)
	}
	if on {
		work := workArea(target)
		scale := windowScale(b.hwnd)
		px := func(dips float32) int32 { return int32(math.Round(float64(dips * scale))) }
		w, h := px(float32(b.w.Load())), px(float32(b.h.Load()))
		pad := px(barPad)
		x, y, inside := barSpot(frame, work, w, px(float32(b.top.Load())), pad, px(barGap))
		want := !inside || b.keep.Load() || now.Before(b.until)
		if inside {
			pt := cursorAt()
			edge := max(frame.T, work.T)
			if (rect{x + pad, edge - px(barEdge), x + w - pad, edge + px(barEdge)}).has(pt) || b.shown && (rect{x, y, x + w, y + h}).has(pt) {
				b.called = now
			}
			want = want || now.Sub(b.called) < barLinger
		}
		if want {
			b.wanted = now
		}
		show = want || b.shown && now.Sub(b.wanted) < barSettle
		if show {
			if !b.freed { // owned by nothing, so that it is not kept above CoView's window
				setOwner(b.hwnd, 0)
				b.freed = true
			}
			if at := (rect{x, y, x + w, y + h}); windowBounds(b.hwnd) != at {
				placeAt(b.hwnd, at)
			}
		}
	}
	if show != b.shown {
		b.shown = show
		if show {
			b.win.ShowInactive()
		} else {
			b.win.Hide()
		}
	}
	b.inSight.Store(show)
	if show {
		stackOver(b.hwnd, above)
	}
}

// The bar's look: dark whatever the theme, as the pen's tools are, which it carries.
var (
	barCard = s.Of(toolCard, s.Direction(s.Horizontal), s.Align(s.Center), s.NoShrink(true), s.Background(s.RGBA(22, 23, 28, .94)))
	barBtn  = s.Of(toolBtn, s.Width(s.Auto), s.Gap(6), s.Padding(0, 10), s.FontSize(13), s.NoWrap(true),
		s.Checked(s.Background(cAccentTint2), s.TextColor(s.Hex("#ffffff"))))
	barSep   = s.Of(s.Width(1), s.Height(18), s.Margin(0, 4), s.NoShrink(true), s.Background(s.RGBA(255, 255, 255, .18)))
	barPanel = s.Of(s.Width(340), s.NoShrink(true), s.Gap(10), s.Padding(14), s.Radius(12), s.Background(s.RGBA(22, 23, 28, .97)),
		s.BorderWidth(1), s.BorderColor(s.RGBA(255, 255, 255, .1)), s.Shadow(s.BoxShadow{Y: 8, Blur: 24, Spread: -6, Color: s.RGBA(0, 0, 0, .5)}))
	barLabel = s.Of(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(cText3))

	icUsers = lucide(`<path d="M16 21v-2a4 4 0 0 0-4-4H6a4 4 0 0 0-4 4v2"/><circle cx="9" cy="7" r="4"/><path d="M22 21v-2a4 4 0 0 0-3-3.87"/><path d="M16 3.13a4 4 0 0 1 0 7.75"/>`)
)

// The bar's panels, which open under it.
const (
	panelNone = iota
	panelRoom
	panelSettings
)

// sharebarView is the bar's content: the bar, the pen's tools under it while the pen is on, and
// under them the room or the settings, when opened.
func (u *coviewUI) sharebarView(b *sharebar) {
	c := ui.Current()
	_, dark := themes()
	c.SetTheme(dark)
	c.Root().Style(s.Background(s.Transparent), s.Font(uiFont), s.TextColor(cText))
	st := u.ov
	sharing := func() bool { return u.ph.Get().SharingNow }
	panel := ui.NewSignal(panelNone)
	stopArmed := ui.NewSignal(false)
	penHere := func() bool { return sharing() && u.sharerDraws() && st.penOn.Get() }
	flip := func(v bool) bool { return !v }
	open := func(p int) func() { // or shut, if open
		return func() {
			if panel.Peek() == p {
				panel.Set(panelNone)
			} else {
				panel.Set(p)
			}
		}
	}

	var bar, tools, box ui.Element
	// room of its own, centered in the window, whatever the window's size
	ui.Box().Style(s.Position(s.Absolute), s.Top(0), s.Width(barRoom), s.Left(func() float32 { return (c.Size().Get().Width - barRoom) / 2 })).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(barPad), s.Gap(6), s.Align(s.Center)).Children(func() {
			ui.Row().Ref(&bar).Label("共享工具栏").Style(barCard).Children(func() {
				ui.Row().Style(s.Gap(7), s.Padding(0, 8, 0, 6), s.NoShrink(true)).Children(func() {
					ui.Box().Style(dot, s.Width(7), s.Height(7), s.Radius(3.5), s.NoShrink(true)) // still: a ping would draw 60 frames a second
					ui.Text(func() string {
						if n := len(viewersOf(u.v.Get())); n > 0 {
							return "共享中 · " + itoa(n) + " 人在看"
						}
						return "共享中"
					}).Style(s.FontSize(13), s.FontWeight(s.Medium), s.NoWrap(true))
				})
				ui.Box().Style(barSep)
				button("画笔", icPen, barBtn).Label("画笔").Selected(st.penOn.Get).Hidden(func() bool { return !u.sharerDraws() }).
					OnClick(func() { st.penOn.Update(flip) })
				ui.ButtonBase().Label("弹幕").Selected(st.danmakuOn.Get).Hidden(func() bool { return !u.sharerBullets() }).Style(barBtn).
					OnClick(func() { st.danmakuOn.Update(flip) }).Children(func() {
					ui.Icon(func() *ui.SVG {
						if st.danmakuOn.Get() {
							return icDanmaku
						}
						return icNoDm
					}).Style(s.Width(16), s.Height(16))
					ui.Text("弹幕")
				})
				ui.ButtonBase().Label(func() string {
					if u.v.Get().Voice.Muted {
						return "打开麦克风"
					}
					return "关闭麦克风"
				}).Hidden(func() bool { return !u.v.Get().Voice.On }).Style(barBtn).OnClick(u.toggleMic).Children(func() {
					ui.Icon(func() *ui.SVG {
						if u.v.Get().Voice.Muted {
							return icMicOff
						}
						return icMic
					}).Style(s.Width(16), s.Height(16))
					ui.Text(func() string {
						if u.v.Get().Voice.Muted {
							return "已静音"
						}
						return "麦克风"
					})
				})
				ui.Box().Style(barSep).Hidden(func() bool { return !u.sharerDraws() && !u.sharerBullets() && !u.v.Get().Voice.On })
				button("房间", icUsers, barBtn).Label("房间").Selected(func() bool { return panel.Get() == panelRoom }).OnClick(open(panelRoom))
				button("设置", icSliders, barBtn).Label("设置").Selected(func() bool { return panel.Get() == panelSettings }).OnClick(open(panelSettings))
				ui.Box().Style(barSep)
				button("CoView", icPopin, barBtn).Label("打开 CoView 窗口").OnClick(u.showMain)
				ui.ButtonBase().Label(func() string {
					if stopArmed.Get() {
						return "再点一次停止共享"
					}
					return "停止共享"
				}).Style(barBtn, s.TextColor(cDanger), s.Hover(s.Background(cDangerTint), s.TextColor(cDanger)),
					s.When(stopArmed, s.Background(cDanger), s.TextColor(s.Hex("#ffffff")), s.Hover(s.Background(cDanger), s.TextColor(s.Hex("#ffffff"))))).
					OnClick(func() {
						if !stopArmed.Peek() {
							stopArmed.Set(true)
							c.After(barConfirm, func() { stopArmed.Set(false) })
							return
						}
						stopArmed.Set(false)
						u.act(u.ctrl.StopShare)
					}).Children(func() {
					icon(icStop, 16)
					ui.Text(func() string {
						if stopArmed.Get() {
							return "确认停止？"
						}
						return "停止共享"
					})
				})
			})
			ui.Row().Ref(&tools).Label("画笔工具").Hidden(func() bool { return !penHere() }).Style(toolCard, s.NoShrink(true)).Children(func() {
				penTools(st, u.clearMine, func() string {
					if u.hotkeyLost(hkEsc) {
						return "退出画笔"
					}
					return "退出画笔（Esc）"
				})
			})
			ui.Column().Ref(&box).Hidden(func() bool { return panel.Get() == panelNone }).Style(barPanel, s.Width(func() float32 {
				if panel.Get() == panelSettings {
					return 640
				}
				return 340
			})).Children(func() {
				ui.Show(func() bool { return panel.Get() == panelRoom }, func() { u.barRoom(c) })
				ui.Show(func() bool { return panel.Get() == panelSettings }, u.barSettings)
			})
		})
	})

	// The placer makes the window as large as what shows, and puts the bar where it goes
	barSize, toolsSize, boxSize := bar.Size(), tools.Size(), box.Size()
	ui.Watch(func() [3]ui.Size {
		var sz [3]ui.Size
		sz[0] = barSize.Get()
		if penHere() {
			sz[1] = toolsSize.Get()
		}
		if panel.Get() != panelNone {
			sz[2] = boxSize.Get()
		}
		return sz
	}, func(sz, _ [3]ui.Size) {
		var w, h float32
		for i, z := range sz {
			if z.Width > 0 && z.Height > 0 {
				w = max(w, z.Width)
				if i > 0 {
					h += 6
				}
				h += z.Height
			}
		}
		if w > 0 {
			b.top.Store(int32(math.Ceil(float64(barPad + sz[0].Height))))
			b.w.Store(int32(math.Ceil(float64(w + 2*barPad))))
			b.h.Store(int32(math.Ceil(float64(h + 2*barPad))))
		}
		b.kick()
	})
	ui.Watch(func() bool { return st.barOn.Get() }, func(on, _ bool) {
		b.on.Store(on)
		b.kick()
	})
	ui.Watch(func() bool { return panel.Get() != panelNone || penHere() || stopArmed.Get() }, func(keep, _ bool) {
		b.keep.Store(keep)
		b.kick()
	})
	ui.Watch(sharing, func(on, _ bool) {
		if !on {
			panel.Set(panelNone)
			stopArmed.Set(false)
		}
	})
}

// showMain brings CoView's window to the front.
func (u *coviewUI) showMain() {
	if u.win == nil {
		return
	}
	if u.win.IsMinimized() {
		u.win.Restore()
	}
	u.win.Show()
	u.win.Focus()
}

// clearMine takes away what the user drew, from the overlay and the room.
func (u *coviewUI) clearMine() {
	if o := u.ovWin; o != nil && o.layer.Valid() {
		o.clearMine()
	} else {
		go u.ctrl.ClearInk()
	}
}

// barRoom is the bar's 房间: who is in the room, the invite, and the owner's room settings. c is
// the bar's window's context.
func (u *coviewUI) barRoom(c *ui.Context) {
	room := func() *RoomState { return u.v.Get().Room }
	members := ui.NewMemoFunc(func() []Member {
		if r := room(); r != nil {
			return r.Members
		}
		return nil
	}, slices.Equal[[]Member])
	kicking := ui.NewSignal("") // the member whose 移出 waits for the second click
	copied := ui.NewSignal(false)
	ui.Row().Style(s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
		ui.Text(func() string {
			if r := room(); r != nil {
				return r.Name
			}
			return ""
		}).Style(s.FontWeight(s.Semibold), ellips)
		ui.Text(func() string { return itoa(len(members.Get())) + " 人" }).Style(hint, s.NoShrink(true))
	})
	ui.ScrollView().Style(s.MaxHeight(220), s.Margin(0, -6)).Children(func() {
		ui.Column().Style(s.Gap(2)).Children(func() {
			ui.For(members, func(m Member) string { return m.ID }, func(m Member) {
				you := func() bool { r := room(); return r != nil && r.You == m.ID }
				ui.Row().Style(s.Gap(8), s.Padding(5, 6), s.Radius(8), s.Hover(s.Background(s.RGBA(255, 255, 255, .05)))).Children(func() {
					avatar(func() string { return m.Name }, 24, u.pic(func() string { return m.Avatar }))
					ui.Text(m.Name).Style(ellips, s.Grow(1), s.FontSize(13))
					if m.Owner {
						ui.Text("房主").Style(tag)
					}
					ui.Show(you, func() { ui.Text("你").Style(tag) })
					if m.Stats != "" {
						ui.Text("在看").Style(tag, s.Background(cAccentTint), s.TextColor(cAccent)).Tooltip(m.Stats)
					}
					if !m.Owner {
						ui.Show(func() bool { return u.v.Get().IsOwner && !you() }, func() {
							armed := func() bool { return kicking.Get() == m.ID }
							ui.ButtonBase().Label(func() string {
								if armed() {
									return "确认把 " + m.Name + " 移出房间"
								}
								return "把 " + m.Name + " 移出房间"
							}).Style(s.Height(24), s.Padding(0, 8), s.Radius(6), s.FontSize(12), s.NoShrink(true), s.Cursor(s.CursorPointer),
								s.TextColor(cText3), s.Hover(s.TextColor(cDanger), s.Background(cDangerTint)),
								s.When(armed, s.Background(cDanger), s.TextColor(s.Hex("#ffffff")), s.Hover(s.Background(cDanger), s.TextColor(s.Hex("#ffffff"))))).
								OnClick(func() {
									if !armed() {
										kicking.Set(m.ID)
										c.After(barConfirm, func() {
											if kicking.Peek() == m.ID {
												kicking.Set("")
											}
										})
										return
									}
									kicking.Set("")
									u.act(func() error { return u.ctrl.Kick(m.ID) })
								}).Children(func() {
								ui.Text(func() string {
									if armed() {
										return "确认移出"
									}
									return "移出"
								})
							})
						})
					}
				})
			})
		})
	})
	ui.Show(func() bool { return u.v.Get().Passcode != "" }, func() {
		ui.Box().Style(s.Height(1), s.Background(cLine))
		ui.Row().Style(s.Gap(10)).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
				ui.Text("口令").Style(hint)
				ui.Text(func() string { return u.v.Get().Passcode }).Style(s.Font(mono), s.FontSize(20), s.FontWeight(s.Semibold)).Selectable()
			})
			button(func() string {
				if copied.Get() {
					return "已复制"
				}
				return "复制邀请"
			}, icCopy, btn, s.Height(32), s.FontSize(13), s.When(copied, s.TextColor(cOkText))).OnClick(func() {
				c.WriteClipboard(inviteText(u.v.Peek()))
				copied.Set(true)
				c.After(2*time.Second, func() { copied.Set(false) })
			})
		})
	})
	ui.Show(func() bool { return u.v.Get().IsOwner }, func() {
		ui.Box().Style(s.Height(1), s.Background(cLine))
		u.roomSwitch("允许所有成员共享", func(r *RoomState) bool { return r.AllowAll }, u.ctrl.SetAllowAll)
		u.roomSwitch("允许成员邀请朋友", func(r *RoomState) bool { return r.AllowInvite }, u.ctrl.SetAllowInvite)
	})
	ui.Show(func() bool { return u.ph.Get().Buttons&bSwitch != 0 }, func() {
		button("换一个窗口共享", icMonitor, btn, s.Width(s.Fill), s.Height(34)).OnClick(func() {
			u.showMain()
			u.openPicker(true)
		})
	})
	ui.Text(u.errMsg.Get).Hidden(func() bool { return u.errMsg.Get() == "" }).Style(s.FontSize(12.5), s.TextColor(cDanger), s.LineHeight(1.4))
}

// barSettings is the bar's 设置: what shows over the shared window and how, and the hotkeys.
func (u *coviewUI) barSettings() {
	st := u.ov
	row := func(name string, sig *ui.Signal[bool]) {
		ui.Row().Style(s.Justify(s.SpaceBetween), s.Gap(12), s.MinHeight(30)).Children(func() {
			ui.Text(name).Style(s.FontSize(13))
			ui.Switch(sig, "").Label(name)
		})
	}
	seg := func(name string, sig *ui.Signal[int], labels ...string) {
		ui.Column().Style(s.Gap(6)).Children(func() {
			ui.Text(name).Style(s.FontSize(13))
			segmented(sig, name, labels...).Style(s.Height(32))
		})
	}
	// two columns side by side, as wide as the bar, so that every option shows without a scroll
	col := s.Of(s.Gap(10), s.Grow(1), s.Basis(0))
	ui.ScrollView().Style(s.MaxHeight(440), s.Margin(0, -14), s.Padding(0, 14)).Children(func() {
		ui.Row().Style(s.Gap(16), s.Align(s.Start)).Children(func() {
			ui.Column().Style(col).Children(func() {
				ui.Text("弹幕").Style(barLabel)
				row("在我的窗口上显示弹幕", st.dmOnShare)
				row("聊天同时发成弹幕", st.danmakuSend)
				seg("字号", st.dmSize, "小", "中", "大")
				seg("速度", st.dmSpeed, "慢", "中", "快")
				seg("显示区域", st.dmArea, "上 1/4", "上半屏", "全屏")
				ui.Column().Style(s.Gap(4)).Children(func() {
					ui.Row().Style(s.Justify(s.SpaceBetween)).Children(func() {
						ui.Text("不透明度").Style(s.FontSize(13))
						ui.Text(func() string { return itoa(int(st.dmOpacity.Get()+.5)) + "%" }).Style(s.FontSize(12.5), s.TextColor(cText3))
					})
					ui.Slider(st.dmOpacity, 20, 100).Label("弹幕不透明度").Style(s.Width(s.Fill))
				})
			})
			ui.Box().Style(s.Width(1), s.NoShrink(true), s.AlignSelf(s.Stretch), s.Background(cLine))
			ui.Column().Style(col).Children(func() {
				ui.Text("画笔").Style(barLabel)
				row("在我的窗口上显示笔迹", st.inkOnShare)
				seg("笔迹停留", st.penKeep, "5 秒", "15 秒", "一直保留")
				ui.Box().Style(s.Height(1), s.Background(cLine))
				ui.Text("快捷键").Style(barLabel)
				for _, k := range []struct {
					k    hotkey
					what string
				}{{hkPen, "画笔"}, {hkDanmaku, "弹幕开关"}} {
					ui.Row().Style(s.Justify(s.SpaceBetween), s.Gap(12)).Children(func() {
						ui.Text(k.what).Style(s.FontSize(13))
						ui.Text(func() string {
							if u.hotkeyLost(k.k) {
								return k.k.name + " 被别的程序占用了"
							}
							return k.k.name
						}).Style(s.FontSize(12.5), s.Font(mono), s.TextColor(func() s.Color {
							if u.hotkeyLost(k.k) {
								return cWarnText
							}
							return cText3
						}))
					})
				}
				ui.Box().Style(s.Height(1), s.Background(cLine))
				row("显示共享工具栏", st.barOn)
				ui.Text("关掉后，可以在 CoView 的设置 › 画笔里再打开。工具栏和弹幕、笔迹一样只在你的屏幕上，不会拍进画面。").Style(hint, s.LineHeight(1.5))
			})
		})
	})
}

// hotkeysLost says which of the hotkeys another program holds, "" if none does.
func (u *coviewUI) hotkeysLost() string {
	var names []string
	for _, k := range []hotkey{hkPen, hkDanmaku, hkEsc} {
		if u.hotkeyLost(k) {
			names = append(names, k.name)
		}
	}
	if len(names) == 0 {
		return ""
	}
	return strings.Join(names, "、") + " 被别的程序占用了，在 CoView 里不起作用，请用按钮或共享工具栏。"
}
