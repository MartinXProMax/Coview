package main

import (
	"slices"
	"strconv"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// voiceUI is the room's voice in the window: the bar to join, mute and leave it, who speaks,
// and how loud each member plays.
type voiceUI struct {
	speaking  *ui.Signal[[]string] // members heard speaking now, us included
	joining   *ui.Signal[bool]     // opening the microphone and speakers
	volumeFor *ui.Signal[string]   // the member whose volume popover is open
	memberVol *ui.Signal[float64]  // its volume, 0-200
}

func (u *coviewUI) initVoice() {
	u.speaking = ui.NewSignalFunc([]string(nil), slices.Equal[[]string])
	u.joining = ui.NewSignal(false)
	u.volumeFor = ui.NewSignal("")
	u.memberVol = ui.NewSignal(100.0)
	ui.Effect(func() {
		v := u.memberVol.Get()
		if id := u.volumeFor.Peek(); id != "" {
			go u.ctrl.SetMemberVolume(id, int(v+.5))
		}
	})
	u.pollSpeaking()
}

// pollSpeaking asks who speaks ten times a second while we are in the voice; the rest of the
// state comes twice a second, too slow for a ring that follows speech.
func (u *coviewUI) pollSpeaking() {
	stop := make(chan struct{})
	ui.OnCleanup(func() { close(stop) })
	go func() {
		t := time.NewTicker(100 * time.Millisecond)
		defer t.Stop()
		var last []string
		for {
			select {
			case <-stop:
				return
			case <-t.C:
			}
			ids := u.ctrl.Speaking()
			if !slices.Equal(ids, last) {
				last = ids
				u.c.Post(func() { u.speaking.Set(ids) })
			}
		}
	}()
}

func (u *coviewUI) speaks(id string) bool { return slices.Contains(u.speaking.Get(), id) }

func (u *coviewUI) joinVoice() {
	if u.joining.Peek() {
		return
	}
	u.joining.Set(true)
	u.act(func() error {
		defer u.c.Post(func() { u.joining.Set(false) })
		return u.ctrl.JoinVoice()
	})
}

func (u *coviewUI) toggleMic() {
	muted := !u.v.Peek().Voice.Muted
	u.do(func() { u.ctrl.SetMuted(muted) })
}

// voiceBar joins the voice, and once in it shows how it is going, with the microphone switch
// and the way out.
func (u *coviewUI) voiceBar() {
	vv := func() VoiceView { return u.v.Get().Voice }
	ui.Show(func() bool { return vv().Can || vv().On || vv().Note != "" }, func() {
		ui.Column().Style(s.Gap(6)).Children(func() {
			ui.Show(func() bool { return vv().On }, func() {
				// joining turns the button into the bar in a short fade, not a jump
				ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Padding(6, 6, 6, 12), s.Radius(10), s.Background(cSurface),
					s.BorderWidth(1), s.BorderColor(cLine), ui.Animate(pop), s.Enter(s.Opacity(0), s.Scale(.98))).Children(func() {
					ui.Box().Style(s.Width(8), s.Height(8), s.Radius(4), s.NoShrink(true), ui.Animate(quick), s.Background(func() s.Color {
						if vv().Connected {
							return cSpeak
						}
						return cWarnText
					}))
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Margin(0, 0, 0, 4)).Children(func() {
						ui.Text(func() string {
							if vv().Connected {
								return "语音已连接"
							}
							return "正在连接语音…"
						}).Style(ellips, s.FontSize(13), s.FontWeight(s.Medium)).ContentTransition(swap)
						ui.Text(func() string {
							if vv().Muted {
								return "麦克风已关闭"
							}
							return "说话时大家都能听到"
						}).Style(ellips, hint).ContentTransition(swap)
					})
					ui.ButtonBase().Label(func() string {
						if vv().Muted {
							return "打开麦克风"
						}
						return "关闭麦克风"
					}).Tooltip(func() string {
						if vv().Muted {
							return "打开麦克风（Ctrl+Shift+M）"
						}
						return "关闭麦克风（Ctrl+Shift+M）"
					}).Style(iconBtn, s.Dynamic(func() s.Attr {
						if vv().Muted {
							return s.Of(s.Background(cDangerTint), s.TextColor(cDanger), s.Hover(s.Background(cDangerTint), s.TextColor(cDanger)))
						}
						return s.Of()
					})).OnClick(u.toggleMic).Children(func() {
						ui.Icon(func() *ui.SVG {
							if vv().Muted {
								return icMicOff
							}
							return icMic
						}).Style(s.Width(18), s.Height(18)).ContentTransition(swap)
					})
					iconButton(icPhoneOff, "离开语音", false).Style(s.Hover(s.TextColor(cDanger))).OnClick(func() { u.do(u.ctrl.LeaveVoice) })
				})
			}, func() {
				ui.Show(func() bool { return vv().Can }, func() {
					button(func() string {
						if u.joining.Get() {
							return "正在打开麦克风…"
						}
						return "加入语音"
					}, icHeadphones, btn, s.Width(s.Fill), s.Justify(s.Center)).
						Disabled(u.joining.Get).OnClick(u.joinVoice)
				})
			})
			ui.Show(func() bool { return vv().Note != "" }, func() {
				ui.Text(func() string { return vv().Note }).Style(hint, s.TextColor(cWarnText))
			})
		})
	})
}

// voiceRing rings a member's avatar while it speaks.
func (u *coviewUI) voiceRing(id string, inner func()) {
	ui.Box().Style(s.Padding(2), s.Radius(19), s.BorderWidth(2), s.NoShrink(true), ui.Animate(quick),
		s.BorderColor(func() s.Color {
			if u.speaks(id) {
				return cSpeak
			}
			return s.Transparent
		})).Children(inner)
}

// voiceMark is the small sign after a member's name: in the voice, or in it muted.
func voiceMark(m Member) {
	if !m.Voice {
		return
	}
	if m.Muted {
		ui.Box().Tooltip("在语音里，麦克风关着").Style(s.TextColor(cDanger)).Children(func() { icon(icMicOff, 13) })
		return
	}
	ui.Box().Tooltip("在语音里").Style(s.TextColor(cText3)).Children(func() { icon(icHeadphones, 13) })
}

// volumeButton opens a popover with a slider for how loud m plays to us.
func (u *coviewUI) volumeButton(m Member, revealed s.Attr) {
	open := ui.NewSignal(false)
	b := iconButton(icVol, "调节 "+m.Name+" 的音量", true).Style(revealed).OnClick(func() {
		u.volumeFor.Set("")
		u.memberVol.Set(float64(u.ctrl.MemberVolume(m.ID)))
		u.volumeFor.Set(m.ID)
		open.Set(true)
	})
	ui.Popover(b, open, func(panel ui.Element) {
		panel.Style(s.Padding(12, 14), s.Gap(8), s.Width(220), popIn).Children(func() {
			ui.Row().Style(s.Gap(6)).Children(func() {
				ui.Text(m.Name+" 的音量").Style(ellips, s.Grow(1), s.FontSize(13), s.FontWeight(s.Medium))
				ui.Text(func() string { return itoa(int(u.memberVol.Get()+.5)) + "%" }).Style(hint, tnum)
			})
			ui.Slider(u.memberVol, 0, 200).Label(m.Name + " 的音量")
			ui.Text("只影响你听到的大小").Style(hint)
		})
	})
}

var (
	optTalkKey = []opt{{"鼠标后退键", "5"}, {"鼠标前进键", "6"}, {"` 键（Esc 下面）", "192"}, {"右 Ctrl", "163"}, {"右 Alt", "165"}, {"F8", "119"}}
	optNoise   = []opt{{"高（推荐）", "0"}, {"很高", "4"}, {"中", "2"}, {"低", "1"}, {"关", "-1"}}
)

// defaultDevice is the device choice that follows Windows.
const defaultDevice = "跟随系统"

// voiceSettings is the 语音 part of the settings form.
type voiceSettings struct {
	mic, speaker, talkKey, noise *ui.Signal[string]
	talkMode                     *ui.Signal[int] // 0 speech detection, 1 push-to-talk
	mics, speakers               *ui.Signal[[]string]
	voiceLoaded                  VoicePrefs
}

func (u *coviewUI) initVoiceSettings(v VoicePrefs) {
	u.voiceLoaded = v
	u.mic, u.speaker = ui.NewSignal(firstNonEmpty(v.Mic, defaultDevice)), ui.NewSignal(firstNonEmpty(v.Speaker, defaultDevice))
	u.talkKey, u.noise = ui.NewSignal(labelOf(optTalkKey, itoa(v.talkKey()))), ui.NewSignal(labelOf(optNoise, itoa(v.Noise)))
	mode := 0
	if v.PushToTalk {
		mode = 1
	}
	u.talkMode = ui.NewSignal(mode)
	u.mics, u.speakers = ui.NewSignalFunc([]string(nil), slices.Equal[[]string]), ui.NewSignalFunc([]string(nil), slices.Equal[[]string])
	ui.Watch(u.settings.Get, func(open, _ bool) {
		if open {
			go func() {
				mics, speakers := u.ctrl.VoiceDevices()
				u.c.Post(func() { u.mics.Set(mics); u.speakers.Set(speakers) })
			}()
		}
	})
	ui.Watch(u.formVoice, func(v, _ VoicePrefs) {
		if v != u.voiceLoaded {
			u.voiceLoaded = v
			u.act(func() error { return u.ctrl.SetVoicePrefs(v) })
		}
	})
}

func (u *coviewUI) formVoice() VoicePrefs {
	device := func(name string) string {
		if name == defaultDevice {
			return ""
		}
		return name
	}
	key, _ := strconv.Atoi(valueOf(optTalkKey, u.talkKey.Get()))
	if key == defaultTalkKey {
		key = 0
	}
	noise, _ := strconv.Atoi(valueOf(optNoise, u.noise.Get()))
	return VoicePrefs{Mic: device(u.mic.Get()), Speaker: device(u.speaker.Get()), PushToTalk: u.talkMode.Get() == 1, TalkKey: key, Noise: noise}
}

// deviceChoices is the default, the devices there are, and the one chosen even if it is unplugged now.
func deviceChoices(chosen string, there []string) []string {
	out := append([]string{defaultDevice}, there...)
	if !slices.Contains(out, chosen) {
		out = append(out, chosen)
	}
	return out
}

// voiceParts are the settings' 语音设备 and 说话方式, under 声音.
func (u *coviewUI) voiceParts() []setPart {
	device := func(ic *ui.SVG, name string, sig *ui.Signal[string], there *ui.Signal[[]string]) {
		ui.Column().Style(s.Gap(8), s.Padding(12, 0)).Children(func() {
			ui.Row().Style(s.Gap(6), s.TextColor(cText2)).Children(func() {
				icon(ic, 14)
				ui.Text(name).Style(s.TextColor(cText))
			})
			ui.Select(sig, func() []string { return deviceChoices(sig.Get(), there.Get()) }).Label(name).Style(s.Width(s.Fill), s.FontSize(13))
		})
	}
	return []setPart{
		{id: "devices", name: "语音设备", body: func() {
			settingsCard(func() {
				device(icMic, "麦克风", u.mic, u.mics)
				rule()
				device(icVol, "扬声器", u.speaker, u.speakers)
				rule()
				pickRow("降噪", "风扇、键盘声太吵时调高", u.noise, optNoise)
			})
			ui.Text("换麦克风、扬声器或降噪时，语音会重新连接一下。").Style(hint, s.Margin(8, 2, 0, 2))
		}},
		{id: "talk", name: "说话方式", body: func() {
			settingsCard(func() {
				ui.Column().Style(s.Gap(8), s.Padding(12, 0)).Children(func() {
					segmented(u.talkMode, "说话方式", "自动检测", "按键说话")
					ui.Text(func() string {
						if u.talkMode.Get() == 1 {
							return "按住说话键时，大家才听得到你。"
						}
						return "你一说话，大家就听得到。"
					}).Style(hint)
				})
				ui.Show(func() bool { return u.talkMode.Get() == 1 }, func() {
					ui.Column().Style(unfold).Children(func() {
						rule()
						pickRow("说话键", "按住时说话，在游戏里也能按", u.talkKey, optTalkKey)
					})
				})
			})
		}},
	}
}
