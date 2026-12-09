package main

import (
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// chatUI is the room's chat: the messages, under the members in the side column, and the line
// to write in. While the side column is hidden (专注观看), the bar under the picture counts
// what came in meanwhile.
type chatUI struct {
	draft *ui.Signal[string]
	seen  *ui.Signal[int] // the last message the user had in view
	items *ui.Memo[[]chatItem]
	list  *ui.ListElement[chatItem, int]
}

// chatItem is a message as the list shows it: one that follows another of the same sender's,
// soon after, shows without the avatar and name again.
type chatItem struct {
	ChatMessage
	Head bool // shows the sender's avatar, name and time
	Mine bool
}

// chatGap is how long after a sender's last message the next one shows its name again.
const chatGap = 5 * time.Minute

func (u *coviewUI) initChat() {
	u.draft, u.seen = ui.NewSignal(""), ui.NewSignal(0)
	u.items = ui.NewMemoFunc(func() []chatItem {
		v := u.v.Get()
		you := ""
		if v.Room != nil {
			you = v.Room.You
		}
		return chatItems(v.Chat, you)
	}, func(a, b []chatItem) bool {
		return len(a) == len(b) && (len(a) == 0 || a[len(a)-1].Seq == b[len(b)-1].Seq && a[0].Seq == b[0].Seq)
	})
	// what shows is seen: the side column is up and the window is in the room
	ui.Effect(func() {
		items := u.items.Get()
		if len(items) > 0 && u.v.Get().InRoom && !u.focus.Get() && !u.full.Get() {
			u.seen.Set(items[len(items)-1].Seq)
		}
	})
}

func chatItems(msgs []ChatMessage, you string) []chatItem {
	out := make([]chatItem, len(msgs))
	for i, m := range msgs {
		out[i] = chatItem{ChatMessage: m, Head: true, Mine: m.From != "" && m.From == you}
		if i > 0 {
			p := msgs[i-1]
			out[i].Head = m.From == "" || p.From != m.From || time.Duration(m.Time-p.Time)*time.Millisecond > chatGap
		}
	}
	return out
}

// unread counts others' messages the user has not had in view.
func (u *coviewUI) unread() int {
	n, seen := 0, u.seen.Get()
	for _, it := range u.items.Get() {
		if it.Seq > seen && it.From != "" && !it.Mine {
			n++
		}
	}
	return n
}

// chatPanel is the chat in the side column: it takes the height the members leave, and a fixed
// one when the column stacks under the picture.
func (u *coviewUI) chatPanel(stacked func() bool) {
	ui.Column().Style(s.MinHeight(0), s.BorderWidth(1, 0, 0, 0), s.BorderColor(cLine), s.Dynamic(func() s.Attr {
		if stacked() {
			return s.Of(s.Height(380), s.NoShrink(true))
		}
		return s.Of(s.Grow(1), s.Basis(0), s.MinHeight(240))
	})).Children(func() {
		ui.Text("聊天").Style(h3, s.Padding(14, 16, 6, 16))
		ui.Box().Style(s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.Show(func() bool { return len(u.items.Get()) == 0 }, func() {
				ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(4), s.Padding(16), s.TextAlign(s.Center)).Children(func() {
					ui.Text("还没有人说话").Style(muted)
					ui.Text(func() string {
						if !u.v.Get().CanChat {
							return "房主的 CoView 版本较旧，暂时不能聊天。"
						}
						return "打个招呼吧，房间里的人都看得到。"
					}).Style(hint)
				})
			}, func() {
				u.list = ui.List(u.items, func(it chatItem) int { return it.Seq }, u.chatRow).
					FollowEnd().FollowAnimation(ui.Smooth).EstimatedRowHeight(24).Label("聊天消息").
					Style(s.Grow(1), s.MinHeight(0), s.Padding(0, 0, 8, 0))
				// rises from below while there is more under what shows, and sinks back as the end comes
				ui.Show(func() bool { return u.list != nil && !u.list.AtEnd() }, func() {
					button("有新消息", icChevron, btn, s.Height(28), s.Padding(0, 10), s.FontSize(12), s.Radius(14),
						s.Position(s.Absolute), s.Bottom(10), s.Left(s.AutoMargin), s.Right(s.AutoMargin),
						s.Shadow(s.BoxShadow{Y: 6, Blur: 16, Spread: -6, Color: cShadowPop}),
						ui.Animate(pop), s.Enter(s.Opacity(0), s.Y(8), s.Scale(.96)), s.Exit(s.Opacity(0), s.Y(8))).OnClick(func() { u.list.ScrollToEnd() })
				})
			})
		})
		u.chatInput()
	})
}

func (u *coviewUI) chatRow(it chatItem, _ ui.ListRow) {
	if it.From == "" { // a note from the room
		ui.Text(it.Text+" · "+clock(it.Time)).Style(s.FontSize(12), s.TextColor(cText3), s.TextAlign(s.Center), s.Padding(8, 16, 4, 16))
		return
	}
	ui.Row().Style(s.Align(s.Start), s.Gap(10), s.Padding(1, 16), s.When(it.Head, s.Padding(10, 16, 1, 16))).Children(func() {
		if it.Head {
			avatar(func() string { return it.Name }, 28, u.pic(func() string { return it.Avatar })).Style(s.Margin(2, 0, 0, 0))
		} else {
			ui.Box().Style(s.Width(28), s.NoShrink(true))
		}
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
			if it.Head {
				ui.Row().Style(s.Gap(6)).Children(func() {
					ui.Text(it.Name).Style(ellips, s.FontSize(13), s.FontWeight(s.Semibold), s.When(it.Mine, s.TextColor(cAccent)))
					ui.Text(clock(it.Time)).Style(s.FontSize(11), s.TextColor(cText3), s.NoShrink(true))
				})
			}
			ui.Text(it.Text).Style(s.FontSize(13.5), s.LineHeight(1.45)).Selectable()
		})
	})
}

// chatInput is the line to write in: Enter sends.
func (u *coviewUI) chatInput() {
	can := func() bool { return u.v.Get().CanChat }
	ui.Row().Style(s.Gap(8), s.Padding(8, 16, 16, 16)).Children(func() {
		ui.TextInput(u.draft).MaxLength(maxChatLen).Placeholder(func() string {
			if !can() {
				return "房主更新 CoView 后才能聊天"
			}
			return "发消息，Enter 发送"
		}).ReadOnly(func() bool { return !can() }).OnSubmit(u.sendChat).Label("聊天输入框").Style(field, s.Grow(1), s.Width(s.Auto))
		ui.ButtonBase().Label("发送").Tooltip("发送（Enter）").Style(iconBtn, s.Height(38), s.Width(38), s.Radius(8),
			s.When(func() bool { return strings.TrimSpace(u.draft.Get()) != "" && can() }, s.TextColor(cPrimaryFg), s.Background(cPrimary), s.Hover(s.Background(cPrimaryHov), s.TextColor(cPrimaryFg)))).
			Disabled(func() bool { return strings.TrimSpace(u.draft.Get()) == "" || !can() }).OnClick(u.sendChat).Children(func() { icon(icSend, 17) })
	})
}

// sendChat sends what is typed. The line empties at once; if the message does not go, it comes
// back, unless something else was typed meanwhile.
func (u *coviewUI) sendChat() {
	text := strings.TrimSpace(u.draft.Peek())
	if text == "" || !u.v.Peek().CanChat {
		return
	}
	u.draft.Set("")
	if u.list != nil {
		u.list.ScrollToEnd()
	}
	u.errMsg.Set("")
	go func() {
		err := u.ctrl.SendChat(text)
		u.c.Post(func() {
			if err != nil {
				if u.draft.Peek() == "" {
					u.draft.Set(text)
				}
				u.errMsg.Set(err.Error())
				u.shut.Set("")
			}
		})
		u.refresh()
	}()
}

// clock is a message's time of day, as the PC's clock reads it.
func clock(ms int64) string { return time.UnixMilli(ms).Format("15:04") }
