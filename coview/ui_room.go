package main

import (
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The placeholder's buttons.
const (
	bStart = 1 << iota
	bLast
	bReopen
	bEmbed
	bSwitch
	bStop
)

// phase is what the room shows where the picture goes, worked out from the state.
type phase struct {
	Embedded   bool   // the picture plays in the stage, inside CoView's window
	Controls   bool   // someone else's share is up: the bar under the picture shows
	Playing    bool   // this CoView has a viewer for it
	CanShare   bool   // nobody shares and this member may
	SharingNow bool   // this member's share is up
	LivePill   string // the header's "X 正在共享"
	Who, Share string // the sharer's name and the window's title
	WhoPic     string // the sharer's avatar
	Icon       *ui.SVG
	Busy, Live bool
	Title      string
	Text       string
	Warn       string
	Buttons    int
	StopLabel  string
	StageText  string // under the picture until Moonlight's window covers it
}

// phaseOf gives each step of a share its own words, so a few seconds of waiting never looks
// like a hang.
func phaseOf(v View) phase {
	var p phase
	room := v.Room
	if !v.InRoom || room == nil {
		p.Icon, p.Busy, p.Title = icMonitor, true, "正在连接房间…"
		return p
	}
	share := room.Share
	if share == nil {
		p.CanShare = v.IsOwner || room.AllowAll
		if p.CanShare {
			p.Icon, p.Title, p.Text, p.Buttons = icMonitor, "还没有人在共享", "选一个游戏或播放器窗口，房间里的人就能一起看。", bStart
			if v.LastWindow != nil {
				p.Buttons |= bLast
			}
		} else {
			p.Icon, p.Title, p.Text = icHourglass, "等房主开始共享", "这个房间只有房主能共享。"
		}
		return p
	}
	p.Who, p.Share = "?", share.Title
	if i := slices.IndexFunc(room.Members, func(m Member) bool { return m.ID == share.MemberID }); i >= 0 {
		p.Who, p.WhoPic = room.Members[i].Name, room.Members[i].Avatar
	}
	mine := share.MemberID == room.You
	p.SharingNow = mine && share.Ready
	p.Playing = !mine && share.Ready && v.Viewer != ""
	p.Embedded = p.Playing && v.Playback.Embed
	p.Controls = !mine && share.Ready
	if share.Ready && !mine {
		p.LivePill = p.Who + " 正在共享"
	}
	p.StopLabel = "强制停止"
	if mine {
		p.StopLabel = "停止共享"
		if !share.Ready {
			p.StopLabel = "取消"
		}
	}
	switch {
	case mine && !share.Ready:
		p.Icon, p.Busy, p.Title, p.Text, p.Buttons = icMonitor, true, "正在启动共享…", firstNonEmpty(v.ShareNote, "通常需要几秒钟"), bStop
	case mine:
		p.Icon, p.Live, p.Title, p.Buttons, p.Warn = icCast, true, share.Title, bSwitch|bStop, v.ShareNote
		if len(viewersOf(v)) == 0 {
			p.Text = "等朋友打开画面…"
		}
	case !share.Ready:
		p.Icon, p.Busy, p.Title, p.Text = icMonitor, true, p.Who+" 正在启动共享…", "通常需要几秒钟，好了会自动打开画面。"
		if v.IsOwner {
			p.Buttons = bStop
		}
	case !p.Playing:
		p.Icon, p.Title, p.Text, p.Buttons = icMonitor, "你关闭了画面", p.Who+" 还在共享「"+share.Title+"」。", bReopen
		if v.ViewerNote != "" {
			p.Icon, p.Title, p.Text = icAlert, "画面出错退出了", v.ViewerNote
		}
		if v.IsOwner {
			p.Buttons |= bStop
		}
	case !p.Embedded:
		p.Icon, p.Title, p.Text, p.Buttons = icPopout, "画面在独立窗口里播放", p.Who+" 的共享："+share.Title, bEmbed
	}
	p.StageText = "正在打开 " + p.Who + " 的画面…"
	if v.Viewer == "watching" && !v.ViewerFound {
		p.StageText = "画面开在了单独的窗口里，没能放进这里"
	}
	return p
}

// viewersOf is who else is watching, by their stats.
func viewersOf(v View) []Member {
	var out []Member
	if v.Room != nil {
		for _, m := range v.Room.Members {
			if m.Stats != "" && m.ID != v.Room.You {
				out = append(out, m)
			}
		}
	}
	return out
}

// room: the picture on the left, the room on the right (under it in a narrow window).
func (u *coviewUI) room() {
	stacked := func() bool { return u.narrow() && !u.focus.Get() && !u.full.Get() }
	ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Dynamic(func() s.Attr {
		if stacked() {
			return s.Of(s.Direction(s.Vertical), s.Overflow(s.Scroll))
		}
		return s.Of(s.Direction(s.Horizontal), s.Align(s.Stretch))
	})).Children(func() {
		u.stageColumn(stacked)
		u.side(stacked)
	})
}

func (u *coviewUI) stageColumn(stacked func() bool) {
	bare := func() bool { return u.focus.Get() || u.full.Get() }
	ui.Column().Style(s.Gap(10), s.Padding(16), s.MinWidth(0), s.MinHeight(0),
		s.When(func() bool { return !stacked() }, s.Grow(1)), s.When(bare, s.Padding(0), s.Gap(0))).Children(func() {
		ui.Box().Style(s.Dynamic(func() s.Attr {
			if stacked() {
				return s.Of(s.Width(s.Fill), s.AspectRatio(16.0/9), s.NoShrink(true))
			}
			return s.Of(s.Grow(1), s.MinHeight(0))
		})).Children(func() {
			// Moonlight's window sits exactly over the stage; nothing the view draws may overlap it
			ui.Row().Ref(&u.stage).Hidden(func() bool { return !u.ph.Get().Embedded }).
				Style(s.Grow(1), s.Background(s.Hex("#000000")), s.Justify(s.Center), s.Gap(10), s.TextColor(s.Hex("#a3a6ae"))).Children(func() {
				ui.Spinner().Style(s.Width(14), s.Height(14))
				ui.Text(func() string { return u.ph.Get().StageText })
			})
			u.placeholder()
		})
		u.controls()
	})
}

// placeholder fills the picture's place whenever there is no picture to show.
func (u *coviewUI) placeholder() {
	ph := u.ph.Get
	viewers := ui.NewMemoFunc(func() []Member {
		if !ph().Live {
			return nil
		}
		return viewersOf(u.v.Get())
	}, slices.Equal[[]Member])
	has := func(b int) func() bool { return func() bool { return ph().Buttons&b != 0 } }
	ui.Column().Hidden(func() bool { return ph().Embedded }).Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.TextAlign(s.Center),
		s.Padding(32), s.Radius(14), s.BorderWidth(1), s.BorderColor(cLine), s.Background(cBg1), s.Overflow(s.Scroll)).Children(func() {
		ui.Box().Style(s.Width(52), s.Height(52), s.Radius(14), s.Align(s.Center), s.Justify(s.Center), s.Margin(0, 0, 18, 0),
			s.Background(cSurface2), s.BorderWidth(1), s.BorderColor(cLine), s.TextColor(cText2), ui.Animate(quick),
			s.When(func() bool { return ph().Live }, s.Background(cLiveTint), s.BorderColor(cLiveLine), s.TextColor(cLiveText))).Children(func() {
			ui.Show(func() bool { return ph().Busy }, func() {
				ui.Spinner().Style(s.Width(22), s.Height(22))
			}, func() {
				ui.Icon(func() *ui.SVG { return ph().Icon }).Style(s.Width(24), s.Height(24)).ContentTransition(swap)
			})
		})
		ui.Show(func() bool { return ph().Live }, func() {
			ui.Row().Style(tagLive, s.FontSize(12), s.Padding(2, 8), s.Radius(999), s.Margin(0, 0, 10, 0)).Children(func() {
				liveDot(6)
				ui.Text("你正在共享")
			})
		})
		// each step of a share says what it waits for; one step's words crossfade into the next's
		ui.Text(func() string { return ph().Title }).Style(s.FontSize(18), s.FontWeight(s.Semibold), s.LetterSpacing(-.2), s.MaxWidth(520)).ContentTransition(swap)
		ui.Text(func() string { return ph().Text }).Hidden(func() bool { return ph().Text == "" }).Style(s.Margin(6, 0, 0, 0), s.TextColor(cText2), s.MaxWidth(460)).ContentTransition(swap)
		ui.Show(func() bool { return len(viewers.Get()) > 0 }, func() {
			ui.Row().Style(s.Margin(14, 0, 0, 0)).Children(func() {
				ui.For(func() []Member {
					vs := viewers.Get()
					return vs[:min(5, len(vs))]
				}, func(m Member) string { return m.ID }, func(m Member) {
					avatar(func() string { return m.Name }, 26, u.pic(func() string { return m.Avatar })).Style(s.Margin(0, -6, 0, 0), s.BorderWidth(2), s.BorderColor(cBg1))
				})
				ui.Text(func() string { return itoa(len(viewers.Get())) + " 人正在观看" }).Style(s.Margin(0, 0, 0, 16), muted, tnum).ContentTransition(count)
			})
		})
		ui.Row().Hidden(func() bool { return ph().Buttons == 0 }).Style(s.Wrap(true), s.Justify(s.Center), s.Gap(10), s.Margin(22, 0, 0, 0), s.MaxWidth(s.Fill)).Children(func() {
			button("开始共享", icPlus, btnPrimary, btnLg).Hidden(func() bool { return !has(bStart)() }).OnClick(func() { u.openPicker(false) })
			button(func() string {
				if w := u.v.Get().LastWindow; w != nil {
					return "共享上次的窗口：" + w.Title
				}
				return ""
			}, icHistory, btn, btnLg, s.MaxWidth(360)).Hidden(func() bool { return !has(bLast)() }).OnClick(func() {
				if w := u.v.Peek().LastWindow; w != nil {
					hwnd, title := w.HWND, w.Title
					u.act(func() error { return u.ctrl.StartShare(hwnd, title) })
				}
			})
			button("重新打开画面", nil, btnPrimary).Hidden(func() bool { return !has(bReopen)() }).OnClick(func() { u.do(u.ctrl.ReopenViewer) })
			button("放回主界面", icPopin, btnPrimary).Hidden(func() bool { return !has(bEmbed)() }).OnClick(func() { u.act(func() error { return u.ctrl.SetEmbed(true) }) })
			button("换一个窗口", nil, btn).Hidden(func() bool { return !has(bSwitch)() }).OnClick(func() { u.openPicker(true) })
			button(func() string { return ph().StopLabel }, nil, btnDanger).Hidden(func() bool { return !has(bStop)() }).OnClick(func() { u.act(u.ctrl.StopShare) })
		})
		u.sharerButtons()
		ui.Row().Hidden(func() bool { return ph().Warn == "" }).Style(s.Margin(20, 0, 0, 0), s.MaxWidth(460), s.Gap(10), s.Align(s.Start), s.TextAlign(s.Start),
			s.Padding(10, 14), s.Radius(10), s.FontSize(13), s.Background(cWarnTint), s.TextColor(cWarnText), s.BorderWidth(1), s.BorderColor(cWarnLine)).Children(func() {
			icon(icAlert, 18).Style(s.Margin(1, 0, 0, 0))
			ui.Text(func() string { return ph().Warn }).Style(s.Grow(1), s.MinWidth(0))
		})
	})
}

// controls: who shares what, how it plays, and the viewing controls, under the picture.
func (u *coviewUI) controls() {
	ph := u.ph.Get
	var bar ui.Element
	stats := ui.NewMemoFunc(func() []string {
		if !ph().Embedded || u.v.Get().ViewerStats == "" {
			return nil
		}
		return strings.Split(u.v.Get().ViewerStats, " · ")
	}, slices.Equal[[]string])
	bare := func() bool { return u.focus.Get() }
	ui.Row().Ref(&bar).Hidden(func() bool { return !ph().Controls || u.full.Get() }).Style(s.Height(56), s.NoShrink(true), s.Gap(12), s.Padding(0, 8, 0, 12),
		s.Background(cSurface), s.BorderWidth(1), s.BorderColor(cLine), s.Radius(12),
		s.When(bare, s.Radius(0), s.BorderWidth(1, 0, 0, 0))).Children(func() {
		ui.Row().Style(s.Gap(10), s.Grow(1), s.MinWidth(0)).Children(func() {
			avatar(func() string { return ph().Who }, 30, u.pic(func() string { return ph().WhoPic }))
			ui.Column().Style(s.MinWidth(0), s.Grow(1)).Children(func() {
				ui.Text(func() string { return ph().Who + " 的共享" }).Style(ellips, s.FontSize(13), s.FontWeight(s.Medium))
				ui.Text(func() string { return ph().Share }).Style(ellips, s.FontSize(12), s.TextColor(cText2))
			})
		})
		ui.Row().Hidden(func() bool { return len(stats.Get()) == 0 || bar.Size().Get().Width < 720 }).Style(s.Gap(6)).Children(func() {
			ui.For(stats, func(t string) string { return t }, func(t string) { ui.Text(t).Style(chip) })
		})
		ui.Row().Style(s.Gap(2)).Children(func() {
			muted := func() bool { return u.volume.Get() <= 0 }
			ui.ButtonBase().Label("静音").Tooltip(func() string {
				if muted() {
					return "取消静音（M）"
				}
				return "静音（M）"
			}).Style(iconBtn).OnClick(u.toggleMute).Children(func() {
				ui.Icon(func() *ui.SVG {
					if muted() {
						return icMute
					}
					return icVol
				}).Style(s.Width(18), s.Height(18)).ContentTransition(swap)
			})
			ui.Slider(u.volume, 0, 100).Label("观看音量").Style(s.Width(88), s.Margin(0, 6))
			ui.Text(func() string { return itoa(int(u.volume.Get() + .5)) }).Style(s.Width(24), s.FontSize(12), s.TextColor(cText3), s.TextAlign(s.End), tnum)
		})
		playing := func() bool { return ph().Playing }
		ui.Box().Hidden(func() bool { return !playing() }).Style(s.Width(1), s.Height(20), s.Background(cLine2), s.Margin(0, 4))
		ui.Row().Style(s.Gap(2)).Children(func() {
			iconButton(icRefresh, "重新打开画面", false).Hidden(func() bool { return !playing() || u.v.Get().Viewer != "connecting" }).OnClick(func() { u.do(u.ctrl.ReopenViewer) })
			iconButton(icPin, "观看窗口保持在最上层", false).Hidden(func() bool { return !playing() || u.v.Get().Playback.Embed }).
				Style(s.When(func() bool { return u.v.Get().OnTop }, iconOn)).OnClick(func() {
				on := !u.v.Peek().OnTop
				u.do(func() { u.ctrl.SetOnTop(on) })
			})
			u.overlayButtons(playing)
			embedded := func() bool { return ph().Embedded }
			focusBtn := ui.ButtonBase().Label("专注观看").Tooltip(func() string {
				if u.focus.Get() {
					return "退出专注"
				}
				return "专注观看：只留画面"
			}).Hidden(func() bool { return !embedded() }).Style(iconBtn, s.When(u.focus, iconOn)).OnClick(func() { u.focus.Update(func(b bool) bool { return !b }) })
			focusBtn.Children(func() {
				ui.Icon(func() *ui.SVG {
					if u.focus.Get() {
						return icUnfocus
					}
					return icFocus
				}).Style(s.Width(18), s.Height(18)).ContentTransition(swap)
			})
			chatBtn := ui.ButtonBase().Label("聊天").Tooltip(func() string {
				if n := u.unread(); n > 0 {
					return itoa(n) + " 条新消息，点开聊天"
				}
				return "打开聊天"
			}).Hidden(func() bool { return !u.focus.Get() }).Style(iconBtn).OnClick(func() { u.focus.Set(false) })
			chatBtn.Children(func() {
				icon(icChat, 18)
				// the count pops in with the first message, and rolls as more come
				ui.Show(func() bool { return u.unread() > 0 }, func() {
					ui.Text(func() string { return itoa(min(u.unread(), 99)) }).ContentTransition(count).
						Style(s.Position(s.Absolute), s.Top(3), s.Right(2), s.Height(16), s.MinWidth(16), s.Padding(0, 4), s.Radius(8),
							s.FontSize(10.5), s.FontWeight(s.Semibold), s.TextAlign(s.Center), s.LineHeight(16.0/10.5), s.Background(cAccent), s.TextColor(s.Hex("#ffffff")), tnum,
							ui.Animate(pop), s.Enter(s.Opacity(0), s.Scale(.9)), s.Exit(s.Opacity(0), s.Scale(.9)))
				})
			})
			iconButton(icPopout, "弹出为独立窗口", false).Hidden(func() bool { return !embedded() }).OnClick(func() { u.act(func() error { return u.ctrl.SetEmbed(false) }) })
			iconButton(icFullscreen, "全屏（F，Esc 退出）", false).Hidden(func() bool { return !embedded() }).OnClick(func() { u.setFull(true) })
			iconButton(icX, "关闭画面", false).Hidden(func() bool { return !playing() }).OnClick(func() { u.do(u.ctrl.CloseViewer) })
		})
	})
	u.ctlBar = bar
}

// side: the invite (the owner's, and members' while the owner lets them invite) and who is in the
// room, then the chat, which takes the height left; the members scroll once they would leave the
// chat less than its least.
func (u *coviewUI) side(stacked func() bool) {
	ui.Column().Hidden(func() bool { return u.focus.Get() || u.full.Get() }).Style(s.Background(cBg1), s.Dynamic(func() s.Attr {
		if stacked() {
			return s.Of(s.Width(s.Fill), s.BorderWidth(1, 0, 0, 0), s.BorderColor(cLine), s.NoShrink(true))
		}
		return s.Of(s.Width(340), s.NoShrink(true), s.MinHeight(0), s.BorderWidth(0, 0, 0, 1), s.BorderColor(cLine))
	})).Children(func() {
		ui.Column().Style(s.Gap(20), s.Padding(16, 16, 12, 16), s.MinHeight(0), s.When(func() bool { return !stacked() }, s.Shrink(1), s.Overflow(s.Scroll))).Children(func() {
			u.versionNotice()
			ui.Show(func() bool { return u.v.Get().IsOwner }, u.invite)
			ui.Show(func() bool { v := u.v.Get(); return !v.IsOwner && v.Passcode != "" }, u.invite) // a member's, folded at first
			// (each a column of its own: folded, its panel leaves no gap of the side's behind)
			u.soundSection()
			ui.Column().Children(func() {
				ui.Row().Style(h3, s.Gap(6), s.Margin(0, 0, 8, 0)).Children(func() {
					ui.Text("成员")
					ui.Text(func() string {
						if r := u.v.Get().Room; r != nil {
							return itoa(len(r.Members))
						}
						return ""
					}).Style(tnum).ContentTransition(count)
				})
				u.members()
			})
		})
		u.chatPanel(stacked)
	})
}

// invite: the passcode and addresses, and one button copying both; it folds away once friends are
// in. The owner's has who may share and invite too, and stays as the owner left it; a member's
// starts folded, leaving the chat its room.
func (u *coviewUI) invite() {
	open := u.inviteOpen
	if !u.v.Peek().IsOwner {
		open = ui.NewSignal(false)
	}
	ui.Column().Children(func() { u.inviteBody(open) })
	if open == u.inviteOpen {
		ui.Watch(u.inviteOpen.Get, func(open, _ bool) { go u.ctrl.setPref(func(p *Prefs) { p.InviteShut = !open }) })
	}
}

func (u *coviewUI) inviteBody(open *ui.Signal[bool]) {
	co := ui.CollapsibleBase(open)
	co.Trigger.Label("邀请朋友").Style(s.Justify(s.SpaceBetween), s.Padding(4, 6), s.Margin(-4, -6, 4, -6), s.Radius(6), s.Cursor(s.CursorPointer),
		ui.Animate(quick), s.Hover(s.Background(cSurface2))).Children(func() {
		ui.Text("邀请朋友").Style(h3)
		// the chevron turns as the panel opens, on the same curve
		icon(icChevron, 14).Style(s.TextColor(cText3), ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 220 * time.Millisecond, Ease: easeUI}}),
			s.When(open, s.Rotate(180)))
	})
	co.Panel(func(panel ui.Element) {
		panel.Style(unfold)
		ui.Column().Style(s.Gap(12), s.Padding(14), s.Radius(12), s.Background(cSurface), s.BorderWidth(1), s.BorderColor(cLine)).Children(func() {
			ui.Column().Children(func() {
				ui.Text("口令").Style(hint, s.Margin(0, 0, 6, 0))
				ui.Row().Style(s.Gap(6)).Label(func() string { return "口令 " + u.v.Get().Passcode }).Children(func() {
					for i := range 6 {
						ui.Box().Style(s.Grow(1), s.Basis(0), s.Height(42), s.Radius(8), s.Background(cSurface2), s.Align(s.Center), s.Justify(s.Center),
							s.Font(mono), s.FontSize(22), s.FontWeight(s.Semibold), s.When(i == 2, s.Margin(0, 6, 0, 0))).Children(func() {
							ui.Text(func() string {
								if c := u.v.Get().Passcode; len(c) > i {
									return c[i : i+1]
								}
								return ""
							})
						})
					}
				})
			})
			ui.Column().Children(func() {
				ui.Text("地址（任选一个能连上的）").Style(hint, s.Margin(0, 0, 6, 0))
				ui.Row().Style(s.Wrap(true), s.Gap(6)).Children(func() {
					ui.For(func() []string { return u.v.Get().LocalIPs }, func(ip string) string { return ip }, func(ip string) {
						ui.Text(ip).Style(chip, s.Font(mono)).Selectable()
					})
				})
			})
			// copied: the label and its icon change in place, and the button goes green for a moment
			ui.ButtonBase().Label(func() string {
				if u.copied.Get() {
					return "已复制，发给朋友吧"
				}
				return "复制邀请（地址和口令）"
			}).Style(btn, s.Width(s.Fill), s.When(u.copied, s.TextColor(cOkText))).OnClick(func() {
				u.c.WriteClipboard(inviteText(u.v.Peek()))
				u.copied.Set(true)
				u.c.After(2*time.Second, func() { u.copied.Set(false) })
			}).Children(func() {
				ui.Icon(func() *ui.SVG {
					if u.copied.Get() {
						return icCheck
					}
					return icCopy
				}).Style(s.Width(16), s.Height(16)).ContentTransition(swap)
				ui.Text(func() string {
					if u.copied.Get() {
						return "已复制，发给朋友吧"
					}
					return "复制邀请（地址和口令）"
				}).Style(ellips).ContentTransition(swap)
			})
			ui.Show(func() bool { return u.v.Get().IsOwner }, func() {
				u.roomSwitch("允许所有成员共享", func(r *RoomState) bool { return r.AllowAll }, u.ctrl.SetAllowAll)
				u.roomSwitch("允许成员邀请朋友", func(r *RoomState) bool { return r.AllowInvite }, u.ctrl.SetAllowInvite)
			}, func() {
				ui.Text("房主允许大家邀请，复制后发给朋友就行。").Style(hint)
			})
		})
	})
}

// roomSwitch is one of the owner's room settings: on as the room has it, and set by a flip.
func (u *coviewUI) roomSwitch(name string, get func(*RoomState) bool, set func(bool)) {
	on := ui.NewSignal(false)
	ui.Watch(func() bool { r := u.v.Get().Room; return r != nil && get(r) }, func(v, _ bool) { on.Set(v) })
	ui.Watch(on.Get, func(v, _ bool) {
		if r := u.v.Peek().Room; r != nil && get(r) != v {
			u.do(func() { set(v) })
		}
	})
	ui.Row().Style(s.Justify(s.SpaceBetween), s.Gap(12)).Children(func() {
		ui.Text(name)
		ui.Switch(on, "").Label(name)
	})
}

func (u *coviewUI) members() {
	// the rows are kept by who they show, not by what (a row For makes anew whenever its member's
	// stats change would come in again every half second): each shows its member as they are now
	ids := ui.NewMemoFunc(func() []string {
		var out []string
		if r := u.v.Get().Room; r != nil {
			for _, m := range r.Members {
				out = append(out, m.ID)
			}
		}
		return out
	}, slices.Equal[[]string])
	ui.Column().Style(s.Gap(2)).Children(func() {
		ui.For(ids, func(id string) string { return id }, func(id string) {
			sharing := func() bool { r := u.v.Get().Room; return r != nil && r.Share != nil && r.Share.MemberID == id }
			owner := func() bool { return u.v.Get().IsOwner }
			revealed := s.Of(s.Opacity(0), s.GroupHover(s.Opacity(1)), s.GroupFocusWithin(s.Opacity(1)), ui.Animate(quick))
			var last Member
			member := func() Member {
				if r := u.v.Get().Room; r != nil {
					if i := slices.IndexFunc(r.Members, func(m Member) bool { return m.ID == id }); i >= 0 {
						last = r.Members[i]
					}
				}
				return last // as they were, while their row folds away
			}
			// someone joining opens their row, someone leaving folds it away; the room's first
			// members come with it, unanimated
			ui.Column().Style(unfold).Children(func() {
				ui.DynamicOn(member, func(m Member) { u.memberRow(m, sharing, owner, revealed) })
			})
		})
	})
}

func (u *coviewUI) memberRow(m Member, sharing, owner func() bool, revealed s.Attr) {
	ui.Row().Group().Style(s.Gap(10), s.Padding(7, 8), s.Radius(10), s.Hover(s.Background(cSurface)), ui.Animate(quick)).Children(func() {
		u.voiceRing(m.ID, func() { avatar(func() string { return m.Name }, 30, u.pic(func() string { return m.Avatar })) })
		ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
			ui.Row().Style(s.Gap(6)).Children(func() {
				ui.Text(m.Name).Style(ellips, s.FontWeight(s.Medium))
				if m.Owner {
					ui.Text("房主").Style(tag)
				}
				ui.Show(func() bool { r := u.v.Get().Room; return r != nil && r.You == m.ID }, func() { ui.Text("你").Style(tag) })
				voiceMark(m)
				ui.Show(func() bool { return versionLess(m.Version, newestIn(u.v.Get().Room)) }, func() {
					ui.Text("旧版本").Style(tag, s.Background(cWarnTint), s.TextColor(cWarnText)).Tooltip("CoView " + firstNonEmpty(m.Version, "0.2.2 或更早") + "，请提醒 TA 更新")
				})
			})
			switch {
			case m.Stats != "": // frame rate and latency fit the row; the rest of the stats are in the tooltip
				parts := strings.Split(m.Stats, " · ")
				ui.Text(strings.Join(parts[:min(2, len(parts))], " · ")).Style(ellips, s.FontSize(12), s.TextColor(cText3)).Tooltip(m.Stats)
			case m.Bio != "": // while not watching: the bio, whole in the tooltip
				ui.Text(m.Bio).Style(ellips, s.FontSize(12), s.TextColor(cText3)).Tooltip(m.Bio)
			}
		})
		ui.Show(sharing, func() {
			ui.Row().Style(tagLive).Children(func() {
				liveDot(6)
				ui.Text("共享中")
			})
		})
		ui.Show(func() bool { v := u.v.Get(); return v.Sound.Sfx.Can && v.Room != nil && v.Room.You != m.ID }, func() {
			u.sfxMuteButton(m, revealed)
		})
		ui.Show(func() bool { v := u.v.Get(); return m.Voice && v.Voice.On && v.Room != nil && v.Room.You != m.ID }, func() {
			u.volumeButton(m, revealed)
		})
		if !m.Owner {
			ui.Show(func() bool { return owner() && sharing() }, func() {
				iconButton(icStop, "强制停止共享", true).Style(revealed, s.Hover(s.TextColor(cDanger))).OnClick(func() { u.act(u.ctrl.StopShare) })
			})
			ui.Show(owner, func() {
				iconButton(icKick, "移出房间", true).Style(revealed, s.Hover(s.TextColor(cDanger))).OnClick(func() { u.kick.Set(m) })
			})
		}
	})
}
