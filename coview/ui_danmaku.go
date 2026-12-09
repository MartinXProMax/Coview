package main

import (
	"sync"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The main window's side of the bullet comments and the pen (the overlay draws them, see
// ui_overlay.go): their buttons under the picture, and their settings.

func (u *coviewUI) initOverlay(p Prefs) {
	if u.ov == nil { // tests make the window alone
		u.ov = newOverlayState(p)
	}
	// Each change saves off the UI goroutine, and those saves may run in any order: each saves the
	// settings as they are by then, so the last to run leaves the latest.
	var mu sync.Mutex
	var latest savedOverlay
	ui.Watch(u.ov.saved, func(now, prev savedOverlay) {
		if now == prev { // the first run: as saved
			u.savedOv = now
			return
		}
		if now != u.savedOv {
			u.savedOv = now
			mu.Lock()
			latest = now
			mu.Unlock()
			go u.ctrl.setPref(func(p *Prefs) {
				mu.Lock()
				p.Danmaku, p.Pen, p.ShareBar = latest.D, latest.P, latest.B
				mu.Unlock()
			})
		}
	})
	ui.Watch(u.canDraw, func(can, _ bool) { // the pen goes with the picture
		if !can {
			u.ov.penOn.Set(false)
		}
	})
	// the keys that work over the shared window, held while they do something there
	u.hotLost = ui.NewSignal(0)
	u.hot.fire = func(id int) { u.c.Post(func() { u.hotkey(id) }) }
	u.hot.taken = func(id int, ok bool) {
		u.c.Post(func() {
			if u.hot.on[id] { // still wanted: not an answer from before it was let go
				u.hotLost.Update(func(bits int) int { return bits&^(1<<id) | lostBit(id, !ok) })
			}
		})
	}
	want := func(k hotkey, on bool) {
		if !on {
			u.hotLost.Update(func(bits int) int { return bits &^ (1 << k.id) })
		}
		u.hot.want(k, on)
	}
	ui.Watch(func() [3]bool {
		return [3]bool{u.sharerDraws(), u.sharerBullets(), u.sharerDraws() && u.ov.penOn.Get()}
	}, func(on, _ [3]bool) {
		want(hkPen, on[0])
		want(hkDanmaku, on[1])
		want(hkEsc, on[2])
	})
}

func lostBit(id int, lost bool) int {
	if lost {
		return 1 << id
	}
	return 0
}

// hotkeyLost: another program holds k, so it does nothing in CoView.
func (u *coviewUI) hotkeyLost(k hotkey) bool { return u.hotLost.Get()&(1<<k.id) != 0 }

// canDraw: someone else's picture plays here, or we share, and the owner's CoView passes strokes on.
func (u *coviewUI) canDraw() bool { return u.ph.Get().Playing && u.v.Get().CanInk || u.sharerDraws() }

// sharerDraws and sharerBullets: we share, and the settings show the others' strokes, or the
// bullet comments, over the window we share. The pen works there while the strokes show.
func (u *coviewUI) sharerDraws() bool {
	return u.ph.Get().SharingNow && u.v.Get().CanInk && u.ov.inkOnShare.Get()
}
func (u *coviewUI) sharerBullets() bool {
	return u.ph.Get().SharingNow && u.v.Get().CanInk && u.ov.dmOnShare.Get()
}

// hotkey does what a global hotkey asks.
func (u *coviewUI) hotkey(id int) {
	switch id {
	case hkPen.id:
		if u.canDraw() {
			u.ov.penOn.Update(func(b bool) bool { return !b })
		}
	case hkDanmaku.id:
		if u.sharerBullets() {
			u.ov.danmakuOn.Update(func(b bool) bool { return !b })
		}
	case hkEsc.id:
		u.ov.penOn.Set(false)
	default:
		if i := id - hkSfxFirst; i >= 0 && i < sfxKeys {
			u.act(func() error { return u.ctrl.PlayPad(i) })
		}
	}
}

// overlayButtons are the bullet comments' switch and the pen's, in the bar under the picture.
func (u *coviewUI) overlayButtons(playing func() bool) {
	dm, pen := u.ov.danmakuOn, u.ov.penOn
	flip := func(b bool) bool { return !b }
	ui.ButtonBase().Label("弹幕").Tooltip(func() string {
		if dm.Get() {
			return "关闭弹幕（D）"
		}
		return "打开弹幕（D）"
	}).Hidden(func() bool { return !playing() }).Style(iconBtn, s.When(dm.Get, iconOn)).OnClick(func() { dm.Update(flip) }).Children(func() {
		ui.Icon(func() *ui.SVG {
			if dm.Get() {
				return icDanmaku
			}
			return icNoDm
		}).Style(s.Width(18), s.Height(18)).ContentTransition(swap)
	})
	ui.ButtonBase().Label("画笔").Tooltip(func() string {
		if pen.Get() {
			return "退出画笔（P）"
		}
		return "画笔：在画面上画给大家看（P）"
	}).Hidden(func() bool { return !u.canDraw() }).Style(iconBtn, s.When(pen.Get, iconOn)).OnClick(func() { pen.Update(flip) }).Children(func() {
		icon(icPen, 18)
	})
}

// sharerButtons are the bullet comments' switch and the pen's for the sharer, under the share's
// own buttons: both work over the shared window itself, on this screen; and the sharer's toolbar's
// switch (ui_sharebar.go).
func (u *coviewUI) sharerButtons() {
	dm, pen, bar := u.ov.danmakuOn, u.ov.penOn, u.ov.barOn
	flip := func(b bool) bool { return !b }
	keyTip := func(k hotkey) func() string {
		return func() string {
			if u.hotkeyLost(k) {
				return k.name + " 被别的程序占用了"
			}
			return k.name
		}
	}
	ui.Column().Hidden(func() bool { return !u.ph.Get().SharingNow }).Style(s.Align(s.Center), s.Gap(10), s.Margin(14, 0, 0, 0),
		s.MaxWidth(460)).Children(func() {
		ui.Row().Style(s.Wrap(true), s.Justify(s.Center), s.Gap(8)).Children(func() {
			button(func() string {
				if pen.Get() {
					return "退出画笔"
				}
				return "在共享的窗口上画"
			}, icPen, btn, s.When(pen.Get, iconOn)).Tooltip(keyTip(hkPen)).Hidden(func() bool { return !u.sharerDraws() }).
				OnClick(func() { pen.Update(flip) })
			button(func() string {
				if dm.Get() {
					return "关闭弹幕"
				}
				return "打开弹幕"
			}, icDanmaku, btn).Tooltip(keyTip(hkDanmaku)).Hidden(func() bool { return !u.sharerBullets() }).
				OnClick(func() { dm.Update(flip) })
			button(func() string {
				if bar.Get() {
					return "隐藏共享工具栏"
				}
				return "显示共享工具栏"
			}, icSliders, btn).Tooltip("共享的窗口顶上的工具栏：房间、设置和画笔").OnClick(func() { bar.Update(flip) })
		})
		ui.Text(func() string {
			t := ""
			if u.sharerDraws() || u.sharerBullets() {
				t = "大家的弹幕和画的会盖在你共享的窗口上，只在你的屏幕上显示，不会拍进画面。"
			}
			if u.sharerDraws() && !u.hotkeyLost(hkPen) {
				t += "按 " + hkPen.name + " 开始画，Esc 退出。"
			}
			if u.ov.barOn.Get() {
				t += "共享的窗口顶上有工具栏，管理房间、调整设置和画笔都在那里。"
			}
			return t
		}).Style(hint, s.LineHeight(1.5))
		ui.Text(u.hotkeysLost).Hidden(func() bool { return u.hotkeysLost() == "" }).Style(hint, s.TextColor(cWarnText), s.LineHeight(1.5))
	})
}

// danmakuParts are the settings' 弹幕: whether and where bullet comments show, and how.
func (u *coviewUI) danmakuParts() []setPart {
	st := u.ov
	return []setPart{
		{id: "show", name: "显示", body: func() {
			settingsCard(func() {
				setRow("显示弹幕", "聊天消息从画面上飘过，按 D 也能开关", toggle(st.danmakuOn, "显示弹幕"))
				rule()
				setRow("共享时显示在我的窗口上", "你共享的窗口上也飘弹幕，只有你的屏幕上有，按 "+hkDanmaku.name+" 开关", toggle(st.dmOnShare, "共享时在我的窗口上显示弹幕"))
				rule()
				setRow("聊天同时发成弹幕", "关掉后，你的消息只出现在聊天里", toggle(st.danmakuSend, "聊天同时发成弹幕"))
			})
		}},
		{id: "look", name: "样式", body: func() {
			settingsCard(func() {
				segRow("字号", st.dmSize, "小", "中", "大")
				rule()
				segRow("速度", st.dmSpeed, "慢", "中", "快")
				rule()
				segRow("显示区域", st.dmArea, "上 1/4", "上半屏", "全屏")
				rule()
				ui.Column().Style(s.Gap(6), s.Padding(12, 0)).Children(func() {
					ui.Row().Style(s.Justify(s.SpaceBetween)).Children(func() {
						ui.Text("不透明度")
						ui.Text(func() string { return itoa(int(st.dmOpacity.Get()+.5)) + "%" }).Style(s.FontSize(12.5), s.TextColor(cText3), tnum)
					})
					ui.Slider(st.dmOpacity, 20, 100).Label("弹幕不透明度").Style(s.Width(s.Fill))
				})
			})
		}},
	}
}

// penParts are the settings' 画笔: what shows over the window we share, the pen, and how to draw.
func (u *coviewUI) penParts() []setPart {
	st := u.ov
	return []setPart{
		{id: "share", name: "共享时", body: func() {
			settingsCard(func() {
				setRow("共享时显示在我的窗口上", "大家画的会出现在你共享的窗口上，你也能按 "+hkPen.name+" 在上面画", toggle(st.inkOnShare, "共享时在我的窗口上显示笔迹"))
				rule()
				setRow("共享工具栏", "共享时在你的窗口顶上显示工具栏：管理房间、调整设置和画笔，只有你看得到", toggle(st.barOn, "共享工具栏"))
			})
		}},
		{id: "brush", name: "笔", body: func() {
			settingsCard(func() {
				ui.Column().Style(s.Gap(8), s.Padding(12, 0)).Children(func() {
					ui.Text("颜色")
					ui.Row().Label("画笔颜色").Style(s.Gap(6)).Children(func() {
						for i, col := range penColors {
							ui.ButtonBase().Label(penColorNames[i]).Tooltip(penColorNames[i]).Selected(func() bool { return st.penColor.Get() == i }).
								Style(s.Width(30), s.Height(30), s.Radius(15), s.Justify(s.Center), s.Align(s.Center), s.Cursor(s.CursorPointer),
									s.BorderWidth(2), s.BorderColor(s.Transparent), ui.Animate(press), s.Pressed(s.Scale(.95)), s.Checked(s.BorderColor(cAccent))).
								OnClick(func() { st.penColor.Set(i) }).Children(func() {
								ui.Box().Style(s.Width(20), s.Height(20), s.Radius(10), s.Background(s.Hex(col)), s.BorderWidth(1), s.BorderColor(cLine2))
							})
						}
					})
				})
				rule()
				segRow("粗细", st.penWidth, "细", "中", "粗")
				rule()
				segRow("形状", st.penShape, "自由", "直线", "箭头", "方框", "圆圈")
				rule()
				segRow("笔迹停留", st.penKeep, "5 秒", "15 秒", "一直保留")
			})
		}},
		{id: "howto", name: "怎么画", body: func() {
			ui.Text("看别人共享时，点画面下方的画笔按钮或按 P 开始画；自己共享时，按 "+hkPen.name+" 或点共享工具栏上的画笔，在共享的窗口上画。房间里的人都看得到。工具条也能换颜色和形状，橡皮擦清除你画的；一直保留的笔迹在共享结束时也会清除。").
				Style(muted, s.LineHeight(1.6), s.Margin(0, 2), s.MaxWidth(560))
			ui.Text(u.hotkeysLost).Hidden(func() bool { return u.hotkeysLost() == "" }).Style(hint, s.TextColor(cWarnText), s.LineHeight(1.5), s.Margin(8, 2, 0, 2))
		}},
	}
}
