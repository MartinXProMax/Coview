package main

import (
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (u *coviewUI) lobby() {
	nick := func() string { return firstNonEmpty(u.nick.Get(), "无名氏") }
	ui.ScrollView().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.MaxWidth(920), s.Margin(0, s.AutoMargin), s.Padding(48, 24, 64, 24)).Children(func() {
			ui.Text("和朋友一起看").Style(s.FontSize(30), s.LineHeight(1.25), s.FontWeight(650))
			ui.Text("把游戏或播放器窗口共享给房间里的人，只共享你选的那个窗口，画面在你们的电脑之间直传。").Style(s.Margin(8, 0, 0, 0), s.TextColor(cText2), s.FontSize(15), s.MaxWidth(640))
			ui.Row().Style(s.Margin(22, 0, 0, 0), s.Gap(10), s.Padding(5, 6, 5, 5), s.Width(320), s.MaxWidth(s.Fill), s.AlignSelf(s.Start), s.Radius(999),
				s.Background(cSurface), s.BorderWidth(1), s.BorderColor(cLine2), ui.Animate(quick),
				s.FocusWithin(s.BorderColor(cAccent), s.Shadow(s.BoxShadow{Spread: 3, Color: cAccentTint}))).Children(func() {
				avatar(nick, 30)
				ui.Text("你的昵称").Style(s.FontSize(13), s.TextColor(cText3), s.NoWrap(true))
				ui.TextInput(u.nick).MaxLength(24).Label("你的昵称").Style(s.Grow(1), s.MinWidth(0), s.Height(30), s.Padding(0, 6), s.BorderWidth(0), s.Background(s.Transparent), s.Shadow(s.BoxShadow{}))
			})
			ui.Box().Style(s.Margin(32, 0, 0, 0), s.Gap(16), s.Align(s.Start), s.Dynamic(func() s.Attr {
				if u.c.Size().Get().Width < 720 {
					return s.Columns(s.Tracks(s.Fr(1)))
				}
				return s.Columns(s.Repeat(2, s.Fr(1)))
			})).Children(func() {
				u.createCard(nick)
				u.joinCard(nick)
			})
		})
	})
}

func cardHead(title, text string) {
	ui.Column().Children(func() {
		ui.Text(title).Style(h2)
		ui.Text(text).Style(s.Margin(4, 0, 0, 0), muted)
	})
}

func labeled(label string, fn func()) {
	ui.Column().Style(s.Gap(6)).Children(func() {
		ui.Text(label).Style(fieldLabel)
		fn()
	})
}

func (u *coviewUI) createCard(nick func() string) {
	ui.Column().Style(card).Children(func() {
		cardHead("创建房间", "你来当房主，把地址和口令发给朋友。")
		labeled("房间名", func() {
			ui.TextInput(u.roomName).Placeholder("例如：周五电影夜").Label("房间名").Style(field)
		})
		labeled("谁可以共享", func() {
			ui.Segmented(u.ownerOnly, "所有成员", "仅房主").Label("谁可以共享").Style(s.Width(s.Fill))
		})
		button("创建房间", nil, btnPrimary, btnLg, s.Width(s.Fill)).OnClick(func() {
			n := ui.Untrack(nick)
			name, all := firstNonEmpty(u.roomName.Peek(), n+" 的房间"), u.ownerOnly.Peek() == 0
			u.act(func() error { return u.ctrl.CreateRoom(n, name, all) })
		})
	})
}

func (u *coviewUI) joinCard(nick func() string) {
	// The owner's invite is one text with every address and the passcode; pasting it into either field fills both
	pasteInvite := func(text string) bool {
		addr, code, ok := parseInvite(text)
		if ok {
			u.joinAddr.Set(addr)
			u.joinCode.Set(code)
		}
		return ok
	}
	ui.Column().Style(card).Children(func() {
		cardHead("加入房间", "点附近的房间，或者填房主发来的地址和口令。")
		ui.Column().Style(s.Gap(6)).Children(func() {
			ui.Row().Style(s.Height(28), s.Justify(s.SpaceBetween)).Children(func() {
				ui.Text("附近的房间").Style(fieldLabel)
				iconButton(icRefresh, "重新查找", true).OnClick(u.scan)
			})
			u.foundRooms()
		})
		var code ui.Element
		labeled("房主地址", func() {
			ui.TextInput(u.joinAddr).Placeholder("例如 192.168.1.20 或 100.64.0.3").OnPaste(func(t string) bool {
				if pasteInvite(t) {
					code.Focus()
					return true
				}
				return false
			}).Label("房主地址").Style(field)
			ui.Text("局域网 IP、Tailscale IP 或 MagicDNS 名称；整段邀请也能直接粘贴进来。").Style(hint)
		})
		labeled("房间口令", func() {
			code = ui.OneTimeCodeInput(u.joinCode).Label("房间口令").Style(s.Width(s.Fill), s.Gap(6), s.Font(mono), s.FontSize(22)).
				OnKey(func(ev ui.KeyEvent) bool {
					// a whole invite pasted here would fill the boxes with the address's digits
					return ev.Key == ui.KeyV && ev.Mods == ui.Cmd && pasteInvite(u.c.Clipboard().Text())
				})
		})
		button("加入", nil, btnPrimary, btnLg, s.Width(s.Fill)).OnClick(func() {
			addr, code, n := u.joinAddr.Peek(), u.joinCode.Peek(), ui.Untrack(nick)
			u.act(func() error { return u.ctrl.JoinRoom(addr, code, n) })
		})
	})
}

// foundRooms lists the rooms discovery found; two rows high, so the form below never jumps.
func (u *coviewUI) foundRooms() {
	ui.Column().Style(s.Gap(6), s.MinHeight(116)).Children(func() {
		note := func(text string, busy bool) {
			ui.Row().Style(s.Gap(10), s.Padding(10, 2), s.FontSize(13), s.TextColor(cText3)).Children(func() {
				if busy {
					ui.Spinner().Style(s.Width(14), s.Height(14))
				}
				ui.Text(text)
			})
		}
		ui.Show(u.scanning, func() { note("正在查找局域网、Tailscale 和本机上的房间…", true) }, func() {
			ui.Show(func() bool { return len(u.found.Get()) == 0 }, func() {
				note("没找到房间。确认朋友已经创建了房间，或者在下面直接填地址。", false)
			})
			ui.For(u.found, func(r FoundRoom) string { return r.ID + r.Addr }, func(r FoundRoom) {
				on := func() bool { return u.picked.Get() == r.Addr }
				ui.ButtonBase().Label(r.Name).Style(s.Width(s.Fill), s.Gap(10), s.Padding(9, 10), s.Radius(10), s.BorderWidth(1), s.BorderColor(cLine),
					s.Background(cSurface2), s.Justify(s.Start), s.Cursor(s.CursorPointer), ui.Animate(press), s.Hover(s.Background(cSurface3)), s.Pressed(s.Scale(.98)),
					s.When(on, s.BorderColor(cAccent), s.Background(cAccentTint), s.Hover(s.Background(cAccentTint2)))).OnClick(func() {
					u.picked.Set(r.Addr)
					u.joinAddr.Set(r.Addr)
				}).Children(func() {
					avatar(func() string { return r.Owner }, 30)
					ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
						ui.Text(r.Name).Style(ellips, s.FontWeight(s.Medium))
						ui.Text("房主 "+r.Owner+" · "+itoa(r.Members)+" 人").Style(s.FontSize(12), s.TextColor(cText3))
					})
					ui.Text(r.Via).Style(tag)
				})
			})
		})
	})
}

// scan looks for rooms on the LAN, the tailnet and this PC.
func (u *coviewUI) scan() {
	if u.scanning.Peek() {
		return
	}
	u.scanning.Set(true)
	go func() {
		rooms := u.ctrl.FindRooms()
		u.c.Post(func() {
			u.found.Set(slices.Clone(rooms))
			u.scanning.Set(false)
		})
	}()
}
