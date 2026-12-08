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
				p.Danmaku, p.Pen = latest.D, latest.P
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
	u.hot.fire = func(id int) { u.c.Post(func() { u.hotkey(id) }) }
	ui.Watch(func() [3]bool {
		return [3]bool{u.sharerDraws(), u.sharerBullets(), u.sharerDraws() && u.ov.penOn.Get()}
	}, func(on, _ [3]bool) {
		u.hot.want(hkPen, on[0])
		u.hot.want(hkDanmaku, on[1])
		u.hot.want(hkEsc, on[2])
	})
}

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
		}).Style(s.Width(18), s.Height(18))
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
// own buttons: both work over the shared window itself, on this screen.
func (u *coviewUI) sharerButtons() {
	dm, pen := u.ov.danmakuOn, u.ov.penOn
	flip := func(b bool) bool { return !b }
	ui.Column().Hidden(func() bool { return !u.sharerDraws() && !u.sharerBullets() }).Style(s.Align(s.Center), s.Gap(10), s.Margin(14, 0, 0, 0),
		s.MaxWidth(460)).Children(func() {
		ui.Row().Style(s.Wrap(true), s.Justify(s.Center), s.Gap(8)).Children(func() {
			button(func() string {
				if pen.Get() {
					return "退出画笔"
				}
				return "在共享的窗口上画"
			}, icPen, btn, s.When(pen.Get, iconOn)).Tooltip(hkPen.name).Hidden(func() bool { return !u.sharerDraws() }).
				OnClick(func() { pen.Update(flip) })
			button(func() string {
				if dm.Get() {
					return "关闭弹幕"
				}
				return "打开弹幕"
			}, icDanmaku, btn).Tooltip(hkDanmaku.name).Hidden(func() bool { return !u.sharerBullets() }).
				OnClick(func() { dm.Update(flip) })
		})
		ui.Text(func() string {
			t := "大家的弹幕和画的会盖在你共享的窗口上，只在你的屏幕上显示，不会拍进画面。"
			if u.sharerDraws() {
				t += "按 " + hkPen.name + " 开始画，Esc 退出。"
			}
			return t
		}).Style(hint, s.LineHeight(1.5))
	})
}

// overlaySettings are the settings drawer's 弹幕 and 画笔.
func (u *coviewUI) overlaySettings() {
	st := u.ov
	segRow := func(name string, sig *ui.Signal[int], labels ...string) {
		ui.Column().Style(s.Gap(8), s.Padding(12, 0)).Children(func() {
			ui.Text(name)
			segmented(sig, name, labels...)
		})
	}
	section(icDanmaku, "弹幕", nil, func() {
		setRow("显示弹幕", "聊天消息从画面上飘过，按 D 也能开关", toggle(st.danmakuOn, "显示弹幕"))
		rule()
		setRow("共享时显示在我的窗口上", "你共享的窗口上也飘弹幕，只有你的屏幕上有，按 "+hkDanmaku.name+" 开关", toggle(st.dmOnShare, "共享时在我的窗口上显示弹幕"))
		rule()
		setRow("聊天同时发成弹幕", "关掉后，你的消息只出现在聊天里", toggle(st.danmakuSend, "聊天同时发成弹幕"))
		rule()
		segRow("字号", st.dmSize, "小", "中", "大")
		rule()
		segRow("速度", st.dmSpeed, "慢", "中", "快")
		rule()
		segRow("显示区域", st.dmArea, "上 1/4", "上半屏", "全屏")
		rule()
		ui.Column().Style(s.Gap(6), s.Padding(12, 0)).Children(func() {
			ui.Row().Style(s.Justify(s.SpaceBetween)).Children(func() {
				ui.Text("不透明度")
				ui.Text(func() string { return itoa(int(st.dmOpacity.Get()+.5)) + "%" }).Style(s.FontSize(12.5), s.TextColor(cText3))
			})
			ui.Slider(st.dmOpacity, 20, 100).Label("弹幕不透明度").Style(s.Width(s.Fill))
		})
	})
	section(icPen, "画笔", nil, func() {
		setRow("共享时显示在我的窗口上", "大家画的会出现在你共享的窗口上，你也能按 "+hkPen.name+" 在上面画", toggle(st.inkOnShare, "共享时在我的窗口上显示笔迹"))
		rule()
		ui.Column().Style(s.Gap(8), s.Padding(12, 0)).Children(func() {
			ui.Text("颜色")
			ui.Row().Label("画笔颜色").Style(s.Gap(6)).Children(func() {
				for i, col := range penColors {
					ui.ButtonBase().Label(penColorNames[i]).Tooltip(penColorNames[i]).Selected(func() bool { return st.penColor.Get() == i }).
						Style(s.Width(30), s.Height(30), s.Radius(15), s.Justify(s.Center), s.Align(s.Center), s.Cursor(s.CursorPointer),
							s.BorderWidth(2), s.BorderColor(s.Transparent), ui.Animate(press), s.Pressed(s.Scale(.92)), s.Checked(s.BorderColor(cAccent))).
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
	ui.Text("看别人共享时，点画面下方的画笔按钮或按 P 开始画；自己共享时，按 "+hkPen.name+" 在共享的窗口上画。房间里的人都看得到。画面底部的工具条也能换颜色和形状，橡皮擦清除你画的；一直保留的笔迹在共享结束时也会清除。").
		Style(hint, s.LineHeight(1.5), s.Margin(8, 2, 0, 2))
}
