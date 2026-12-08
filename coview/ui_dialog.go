package main

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// CoView's popups are one family, in either theme: a panel rising over the dimmed window, its
// head a tinted icon beside the title and what it is about, then its body, then the buttons at
// the bottom right on a strip of their own, the one that does it last. Picking the window to
// share, removing a member, an update, cropping the avatar and closing CoView all use it.

// tone is a dialog's icon color: what kind of thing it asks about.
type tone int

const (
	toneNeutral tone = iota
	toneAccent       // something new, as an update
	toneDanger       // what can't be undone, as removing a member
	toneWarn         // what ends something for others, as closing CoView while hosting
)

var (
	cDangerSolid    = s.LightDark(s.Hex("#d63a3a"), s.Hex("#e5484d"))
	cDangerSolidHov = s.LightDark(s.Hex("#c22f2f"), s.Hex("#f05a5f"))
	cDialogFoot     = s.LightDark(s.Hex("#f7f7f9"), s.Hex("#121318"))

	// btnDangerSolid is the button of a dialog that does what can't be undone.
	btnDangerSolid = s.Of(btn, s.Background(cDangerSolid), s.TextColor(s.Hex("#ffffff")), s.BorderColor(s.Transparent),
		s.Hover(s.Background(cDangerSolidHov)))

	rise = &ui.Transition{Animation: ui.Animation{Duration: 240 * time.Millisecond, Ease: easeUI}, ExitDuration: 140 * time.Millisecond}

	dialogLook = s.Of(s.Padding(0), s.Gap(0), s.Radius(16), s.Overflow(s.Clip), s.Background(cSurface), s.BorderWidth(1), s.BorderColor(cLine2),
		s.Shadow(s.BoxShadow{Y: 24, Blur: 64, Spread: -12, Color: cShadowPop}),
		ui.Animate(rise), s.Enter(s.Opacity(0), s.Scale(.96), s.Y(10)), s.Exit(s.Opacity(0), s.Scale(.98)))
)

// modal shows the house dialog while open is true, width DIPs wide at most: fn fills it, with
// dialogHead, dialogBody and dialogFoot. A press beside it or Escape closes it.
func (u *coviewUI) modal(open *ui.Signal[bool], label string, width float32, fn func(panel ui.Element)) {
	ui.DialogBase(open, func(backdrop, panel ui.Element) {
		backdrop.Style(s.Padding(24), s.Background(cScrim))
		panel.Label(label).Style(dialogLook, s.Width(func() s.Length { return s.Px(min(width, u.c.Size().Get().Width-48)) }))
		fn(panel)
	})
}

// modalFor is modal for each value item holds but its zero value, as the member being removed:
// fn makes the content from it, anew for each value, and keeps showing it as the dialog goes.
// A press beside it or Escape sets item back to its zero value.
func modalFor[T comparable](u *coviewUI, item *ui.Signal[T], label string, width float32, fn func(v T, panel ui.Element)) {
	var zero T
	open := ui.NewSignal(false)
	ui.Watch(func() bool { return item.Get() != zero }, func(on, _ bool) { open.Set(on) })
	ui.Watch(open.Get, func(on, _ bool) {
		if !on && item.Peek() != zero {
			item.Set(zero)
		}
	})
	last := zero
	u.modal(open, label, width, func(panel ui.Element) {
		ui.DynamicOn(func() T {
			if v := item.Get(); v != zero {
				last = v
			}
			return last
		}, func(v T) { fn(v, panel) })
	})
}

// dialogHead is a dialog's head: the icon, tinted by t, the title and what it is about (text,
// a string or a func() string; "" for nothing), and a close button when close is set.
func dialogHead[T ui.StringValue](ic *ui.SVG, t tone, title T, text any, close func()) {
	ui.Row().Style(s.Align(s.Start), s.Gap(14), s.Padding(20, 16, 4, 20)).Children(func() {
		toneIcon(ic, t, 40)
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(4), s.Padding(1, 0, 0, 0)).Children(func() {
			ui.Text(title).Style(s.FontSize(16.5), s.FontWeight(s.Semibold), s.LineHeight(1.35))
			switch t := text.(type) {
			case string:
				if t != "" {
					ui.Text(t).Style(muted, s.LineHeight(1.5))
				}
			case func() string:
				ui.Text(t).Hidden(func() bool { return t() == "" }).Style(muted, s.LineHeight(1.5))
			}
		})
		if close != nil {
			iconButton(icX, "关闭", true).Style(s.Margin(-2, 0, 0, 0)).OnClick(close)
		}
	})
}

// toneIcon is an icon on a rounded square tinted by t, size DIPs across.
func toneIcon(ic *ui.SVG, t tone, size float32) ui.Element {
	bg, fg, line := cSurface2, cText2, cLine
	switch t {
	case toneAccent:
		bg, fg, line = cAccentTint, cAccent, s.Transparent
	case toneDanger:
		bg, fg, line = cDangerTint, cDanger, s.Transparent
	case toneWarn:
		bg, fg, line = cWarnTint, cWarnText, s.Transparent
	}
	return ui.Box().Style(s.Width(size), s.Height(size), s.NoShrink(true), s.Radius(size*.3), s.Align(s.Center), s.Justify(s.Center),
		s.Background(bg), s.TextColor(fg), s.BorderWidth(1), s.BorderColor(line)).Children(func() { icon(ic, size*.5) })
}

// dialogBody holds a dialog's own content, lined up with the title.
func dialogBody(fn func()) ui.Element {
	return ui.Column().Style(s.Gap(12), s.Padding(12, 20, 4, 74), s.MinHeight(0), s.Shrink(1)).Children(fn)
}

// dialogFoot is the strip of a dialog's buttons: lead (nil for none) at its left, as 刷新列表,
// then fn's at its right.
func dialogFoot(lead func(), fn func()) {
	ui.Row().Style(s.Gap(8), s.Padding(12, 16, 12, 16), s.Margin(16, 0, 0, 0), s.NoShrink(true), s.Background(cDialogFoot),
		s.BorderWidth(1, 0, 0, 0), s.BorderColor(cLine)).Children(func() {
		if lead != nil {
			lead()
		}
		ui.Spacer()
		fn()
	})
}

// closeAsk is what closing CoView would end for others, asked before it closes.
type closeAsk struct {
	Title, Text, Button string
}

// closeDialog asks whether to close CoView while it hosts a room or shares; askClose opens it.
func (u *coviewUI) closeDialog() {
	u.modal(u.closeOn, "关闭 CoView", 420, func(ui.Element) {
		a := u.closeWhat
		dialogHead(icLeave, toneWarn, a.Title, a.Text, nil)
		dialogFoot(nil, func() {
			button("取消", nil, btn).AutoFocus().OnClick(func() { u.closeOn.Set(false) })
			button(a.Button, nil, btnDangerSolid).OnClick(func() {
				u.closeOn.Set(false)
				if u.closeGo != nil {
					u.closeGo()
				}
			})
		})
	})
}

// askClose asks, in CoView's own look, before closing ends a room or a share; yes closes. Any thread.
func (u *coviewUI) askClose(a closeAsk, yes func()) {
	u.c.Post(func() {
		u.closeWhat, u.closeGo = a, yes
		u.closeOn.Set(true)
	})
}
