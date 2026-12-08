package main

import (
	"slices"
	"strconv"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// opt is a choice in a settings select: what it says, and the value saved.
type opt struct{ label, value string }

var (
	optResolution = []opt{{"720p", "720"}, {"1080p", "1080"}, {"1440p", "1440"}, {"4K", "4K"}}
	optFPS        = []opt{{"30 帧", "30"}, {"60 帧", "60"}, {"120 帧", "120"}}
	optBitrate    = []opt{{"自动", "0"}, {"5 Mbps", "5"}, {"10 Mbps", "10"}, {"20 Mbps", "20"}, {"40 Mbps", "40"}, {"80 Mbps", "80"}}
	optCodec      = []opt{{"自动", "auto"}, {"H.264", "H.264"}, {"HEVC", "HEVC"}, {"AV1", "AV1"}}
	optDecoder    = []opt{{"自动", "auto"}, {"硬件解码", "hardware"}, {"软件解码", "software"}}
	optDisplay    = []opt{{"窗口", "windowed"}, {"无边框全屏", "borderless"}, {"独占全屏", "fullscreen"}}
	themeSources  = []mygo.ThemeSource{mygo.ThemeSystem, mygo.ThemeLight, mygo.ThemeDark}
)

func labelOf(opts []opt, value string) string {
	for _, o := range opts {
		if o.value == value {
			return o.label
		}
	}
	return opts[0].label
}

func valueOf(opts []opt, label string) string {
	for _, o := range opts {
		if o.label == label {
			return o.value
		}
	}
	return opts[0].value
}

func labels(opts []opt) []string {
	var out []string
	for _, o := range opts {
		out = append(out, o.label)
	}
	return out
}

// presets set resolution and frame rate, with the bitrate Moonlight picks for them; the rest stays.
var presets = []struct{ name, sub, res, fps string }{
	{"流畅", "720p · 30 帧", "720", "30"},
	{"均衡", "1080p · 60 帧", "1080", "60"},
	{"清晰", "1440p · 60 帧", "1440", "60"},
}

// settingsUI is the settings drawer's form: it mirrors the saved settings, and every change
// saves the whole form.
type settingsUI struct {
	theme                                        *ui.Signal[int] // 跟随系统, 浅色, 深色
	res, fps, bitrate, codec, decoder, display   *ui.Signal[string]
	vsync, framePacing, overlay, muteBlur, awake *ui.Signal[bool]
	loaded                                       Playback // as saved: no need to save it again
	voiceSettings
}

func (u *coviewUI) initSettings(p Prefs) {
	t := max(slices.Index(themeSources, mygo.ThemeSource(p.Theme)), 0)
	u.theme = ui.NewSignal(t)
	u.res, u.fps, u.bitrate = ui.NewSignal(""), ui.NewSignal(""), ui.NewSignal("")
	u.codec, u.decoder, u.display = ui.NewSignal(""), ui.NewSignal(""), ui.NewSignal("")
	u.vsync, u.framePacing, u.overlay, u.muteBlur, u.awake = ui.NewSignal(false), ui.NewSignal(false), ui.NewSignal(false), ui.NewSignal(false), ui.NewSignal(false)
	ui.Watch(u.theme.Get, func(t, prev int) {
		if t == prev {
			return // the first run: main set the saved one already
		}
		mygo.Theme.SetSource(themeSources[t]) // the view follows, and so do Windows' title buttons and dialogs
		go u.ctrl.setPref(func(p *Prefs) { p.Theme = string(themeSources[t]) })
	})
	u.initVoiceSettings(p.Voice)
	ui.Watch(u.formPlayback, func(p, _ Playback) {
		if p != u.loaded && p.Resolution != "" {
			u.loaded = p
			u.act(func() error { return u.ctrl.SetPlayback(p) })
		}
	})
}

func (u *coviewUI) loadPlayback(p Playback) {
	u.loaded = p
	u.res.Set(labelOf(optResolution, p.Resolution))
	u.fps.Set(labelOf(optFPS, strconv.Itoa(p.FPS)))
	u.bitrate.Set(labelOf(optBitrate, strconv.Itoa(p.BitrateMbps)))
	u.codec.Set(labelOf(optCodec, p.Codec))
	u.decoder.Set(labelOf(optDecoder, p.Decoder))
	u.display.Set(labelOf(optDisplay, p.DisplayMode))
	u.vsync.Set(p.VSync)
	u.framePacing.Set(p.FramePacing)
	u.overlay.Set(p.Overlay)
	u.muteBlur.Set(p.MuteOnBlur)
	u.awake.Set(p.KeepAwake)
}

// formPlayback is the form as Playback; Embed stays as saved (SetPlayback keeps it).
func (u *coviewUI) formPlayback() Playback {
	if u.res.Get() == "" {
		return Playback{} // not loaded yet
	}
	fps, _ := strconv.Atoi(valueOf(optFPS, u.fps.Get()))
	mbps, _ := strconv.Atoi(valueOf(optBitrate, u.bitrate.Get()))
	return Playback{Resolution: valueOf(optResolution, u.res.Get()), FPS: fps, BitrateMbps: mbps,
		DisplayMode: valueOf(optDisplay, u.display.Get()), Codec: valueOf(optCodec, u.codec.Get()), Decoder: valueOf(optDecoder, u.decoder.Get()),
		VSync: u.vsync.Get(), FramePacing: u.framePacing.Get(), Overlay: u.overlay.Get(), MuteOnBlur: u.muteBlur.Get(), KeepAwake: u.awake.Get(),
		Embed: u.loaded.Embed}
}

// drawer: the settings slide over the room's side column only, so they never reach the picture;
// in the lobby (and a narrow window) over everything, with a scrim.
func (u *coviewUI) drawer() {
	inRoom := func() bool { return u.v.Get().InRoom }
	slide := &ui.Transition{Animation: ui.Animation{Duration: 320 * time.Millisecond, Ease: ui.CubicBezier(.32, .72, 0, 1)},
		ExitDuration: 220 * time.Millisecond}
	ui.Show(func() bool { return u.settings.Get() && !inRoom() }, func() {
		ui.Box().Style(s.Position(s.Absolute), s.Top(52), s.Left(0), s.Right(0), s.Bottom(0), s.Background(cScrim),
			ui.Animate(slide), s.Enter(s.Opacity(0)), s.Exit(s.Opacity(0))).OnClick(func() { u.settings.Set(false) })
	})
	ui.Show(u.settings, func() {
		ui.Column().Label("设置").Style(s.Position(s.Absolute), s.Top(52), s.Right(0), s.Bottom(0), s.Background(cBg1), s.BorderWidth(0, 0, 0, 1), s.BorderColor(cLine),
			s.Width(func() s.Length {
				if u.narrow() {
					return s.Fill
				}
				return s.Px(340)
			}),
			s.When(func() bool { return !inRoom() }, s.Shadow(s.BoxShadow{Y: 24, Blur: 64, Spread: -12, Color: cShadowPop})),
			ui.Animate(slide), s.Enter(s.TranslatePercent(100, 0)), s.Exit(s.TranslatePercent(100, 0))).Children(func() {
			ui.Row().Style(s.Height(56), s.NoShrink(true), s.Gap(10), s.Padding(0, 12, 0, 16), s.BorderWidth(0, 0, 1, 0), s.BorderColor(cLine)).Children(func() {
				toneIcon(icSliders, toneNeutral, 30)
				ui.Text("设置").Style(s.Grow(1), s.FontSize(17), s.FontWeight(s.Semibold))
				iconButton(icX, "关闭设置", false).OnClick(func() { u.settings.Set(false) })
			})
			ui.ScrollView().Style(s.Grow(1), s.Padding(4, 16, 28, 16)).Children(u.settingsBody)
		})
	})
}

// section is a group of settings: its title, with an icon (and extra after it, if any), over a
// card holding what fn makes, its rows divided by rule.
func section(ic *ui.SVG, title string, extra func(), fn func()) {
	sectionTitle(ic, title, extra)
	settingsCard(fn)
}

func sectionTitle(ic *ui.SVG, title string, extra func()) {
	ui.Row().Style(s.Gap(7), s.Margin(22, 2, 8, 2), s.TextColor(cText3)).Children(func() {
		icon(ic, 14)
		ui.Text(title).Style(s.FontSize(12.5), s.FontWeight(s.Semibold))
		if extra != nil {
			extra()
		}
	})
}

func settingsCard(fn func()) {
	ui.Column().Style(s.Background(cSurface), s.BorderWidth(1), s.BorderColor(cLine), s.Radius(12), s.Padding(0, 14)).Children(fn)
}

// rule divides the rows of a section's card.
func rule() { ui.Box().Style(s.Height(1), s.NoShrink(true), s.Background(cLine)) }

// setRow is one setting: its name, an optional note under it, and its control beside them.
func setRow(name, note string, control func()) {
	ui.Row().Style(s.Justify(s.SpaceBetween), s.Gap(12), s.Padding(11, 0), s.MinHeight(52)).Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Text(name)
			if note != "" {
				ui.Text(note).Style(hint)
			}
		})
		control()
	})
}

// pickRow is a setting chosen in a select; its note goes under both, the select leaving little
// room beside it.
func pickRow(name, note string, sig *ui.Signal[string], opts []opt) {
	ui.Column().Style(s.Gap(4), s.Padding(10, 0)).Children(func() {
		ui.Row().Style(s.Justify(s.SpaceBetween), s.Gap(12)).Children(func() {
			ui.Text(name).Style(ellips)
			ui.Select(sig, labels(opts)).Label(name).Style(s.Width(128), s.NoShrink(true), s.FontSize(13))
		})
		if note != "" {
			ui.Text(note).Style(hint)
		}
	})
}

func toggle(sig *ui.Signal[bool], name string) func() {
	return func() { ui.Switch(sig, "").Label(name) }
}

func (u *coviewUI) settingsBody() {
	sectionTitle(icPalette, "外观", nil)
	segmented(u.theme, "外观", "跟随系统", "浅色", "深色")
	custom := func() bool {
		for _, p := range presets {
			if valueOf(optResolution, u.res.Get()) == p.res && valueOf(optFPS, u.fps.Get()) == p.fps && valueOf(optBitrate, u.bitrate.Get()) == "0" {
				return false
			}
		}
		return true
	}
	sectionTitle(icPlay, "播放", func() { ui.Text("自定义").Style(tag).Hidden(func() bool { return !custom() }) })
	ui.Text("只影响你自己看到的画面，共享者会给每位观众单独编码。观看中修改会自动重新打开画面。").Style(hint, s.LineHeight(1.5), s.Margin(0, 2, 10, 2))
	ui.Box().Style(s.Columns(s.Repeat(3, s.Fr(1))), s.Gap(8), s.Margin(0, 0, 10, 0)).Children(func() {
		for _, p := range presets {
			on := func() bool {
				return valueOf(optResolution, u.res.Get()) == p.res && valueOf(optFPS, u.fps.Get()) == p.fps && valueOf(optBitrate, u.bitrate.Get()) == "0"
			}
			ui.ButtonBase().Label(p.name).Selected(on).Style(s.Direction(s.Vertical), s.Align(s.Start), s.Gap(3), s.Padding(10, 10, 9, 10), s.Radius(10),
				s.Background(cSurface), s.BorderWidth(1), s.BorderColor(cLine), s.TextColor(cText), s.Cursor(s.CursorPointer), ui.Animate(press),
				s.Hover(s.Background(cSurface2)), s.Pressed(s.Scale(.97)),
				s.Checked(s.BorderColor(cAccent), s.Background(cAccentTint), s.TextColor(cText))).OnClick(func() {
				u.res.Set(labelOf(optResolution, p.res))
				u.fps.Set(labelOf(optFPS, p.fps))
				u.bitrate.Set(labelOf(optBitrate, "0"))
			}).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Justify(s.SpaceBetween)).Children(func() {
					ui.Text(p.name).Style(s.FontWeight(s.Semibold))
					icon(icCheck, 14).Hidden(func() bool { return !on() }).Style(s.TextColor(cAccent))
				})
				ui.Text(p.sub).Style(s.FontSize(11.5), s.TextColor(cText3), s.NoWrap(true))
			})
		}
	})
	settingsCard(func() {
		pickRow("分辨率", "", u.res, optResolution)
		rule()
		pickRow("帧率", "120 帧要共享者用 120Hz 屏幕", u.fps, optFPS)
		rule()
		pickRow("码率", "自动会按分辨率和帧率来定", u.bitrate, optBitrate)
		rule()
		pickRow("视频编码", "H.264 最兼容，AV1 要新显卡", u.codec, optCodec)
		rule()
		pickRow("解码方式", "花屏或黑屏时试试软件解码", u.decoder, optDecoder)
		rule()
		setRow("垂直同步", "防止画面撕裂，延迟略高", toggle(u.vsync, "垂直同步"))
		rule()
		setRow("帧平滑", "画面更顺，延迟略高", toggle(u.framePacing, "帧平滑"))
		rule()
		setRow("显示性能信息", "在画面上叠加帧率和延迟", toggle(u.overlay, "显示性能信息"))
		rule()
		setRow("观看时不让屏幕休眠", "", toggle(u.awake, "观看时不让屏幕休眠"))
	})
	section(icPopout, "独立窗口时", nil, func() {
		pickRow("显示方式", "", u.display, optDisplay)
		rule()
		setRow("不在最前面时静音", "", toggle(u.muteBlur, "不在最前面时静音"))
	})
	u.overlaySettings()
	u.voiceSettingsBody()
	u.aboutRows()
}

// openPicker lists the windows to share; picking one starts a share, or switches the running one to it.
func (u *coviewUI) openPicker(switching bool) {
	u.switchTo.Set(switching)
	u.loadWindows()
	u.picker.Set(true)
}

func (u *coviewUI) loadWindows() {
	go func() {
		ws := u.ctrl.ListWindows()
		u.c.Post(func() { u.windows.Set(ws) })
	}()
}

// pickerDialog only opens while there is no picture, so it never sits under Moonlight's window.
func (u *coviewUI) pickerDialog() {
	ui.Watch(func() bool {
		ph := u.ph.Get()
		if u.switchTo.Get() {
			return !ph.SharingNow
		}
		return !ph.CanShare
	}, func(gone, _ bool) {
		if gone {
			u.picker.Set(false)
		}
	})
	u.modal(u.picker, "选择要共享的窗口", 560, func(panel ui.Element) {
		panel.Style(s.MaxHeight(func() s.Length { return s.Px(min(640, u.c.Size().Get().Height-64)) }))
		dialogHead(icCast, toneNeutral, func() string {
			if u.switchTo.Get() {
				return "换一个窗口"
			}
			return "选择要共享的窗口"
		}, "游戏请用窗口化或无边框模式；受版权保护的视频会是黑屏。", func() { u.picker.Set(false) })
		ui.ScrollView().Style(s.Grow(1), s.Shrink(1), s.MinHeight(0), s.Padding(10, 10, 0, 10)).Children(func() {
			ui.Show(func() bool { return len(u.windows.Get()) == 0 }, func() {
				ui.Column().Style(s.Align(s.Center), s.Gap(10), s.Padding(28, 24), s.TextAlign(s.Center)).Children(func() {
					toneIcon(icMonitor, toneNeutral, 44)
					ui.Text("没找到可以共享的窗口").Style(s.FontWeight(s.Medium))
					ui.Text("先把游戏或播放器打开，再点刷新列表。").Style(muted)
				})
			})
			ui.For(u.windows, func(w Window) int64 { return w.HWND }, u.windowRow)
		})
		dialogFoot(func() { button("刷新列表", icRefresh, btnGhost).OnClick(u.loadWindows) }, func() {
			button("取消", nil, btn).OnClick(func() { u.picker.Set(false) })
		})
	})
}

// windowRow is a window in the picker, with its program's icon.
func (u *coviewUI) windowRow(w Window) {
	img := ui.NewSignal[ui.ImageSource](nil)
	if w.path != "" {
		path := w.path
		go func() {
			png, err := mygo.Shell.FileIcon(path, 64)
			if err != nil {
				return
			}
			if src, err := ui.DecodeImage(png); err == nil {
				u.c.Post(func() { img.Set(src) })
			}
		}()
	}
	ui.ButtonBase().Label(w.Title).Group().Style(s.Width(s.Fill), s.Gap(12), s.Padding(10), s.Radius(10), s.Justify(s.Start), s.Cursor(s.CursorPointer),
		ui.Animate(press), s.Hover(s.Background(cSurface2)), s.Pressed(s.Scale(.98))).OnClick(func() {
		u.picker.Set(false)
		hwnd, title, switching := w.HWND, w.Title, u.switchTo.Peek()
		u.act(func() error {
			if switching {
				return u.ctrl.SwitchShare(hwnd, title)
			}
			return u.ctrl.StartShare(hwnd, title)
		})
	}).Children(func() {
		ui.Box().Style(s.Width(36), s.Height(36), s.NoShrink(true), s.Radius(9), s.Align(s.Center), s.Justify(s.Center), s.Background(cSurface3), s.TextColor(cText2)).Children(func() {
			ui.Show(func() bool { return img.Get() != nil }, func() {
				ui.Image(img).Style(s.Width(26), s.Height(26))
			}, func() { icon(icMonitor, 18) })
		})
		ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
			ui.Text(w.Title).Style(ellips)
			ui.Text(w.App).Style(ellips, s.FontSize(12), s.TextColor(cText3))
		})
		ui.Row().Style(s.Gap(4), s.FontSize(12.5), s.TextColor(cText2), s.Opacity(0), s.GroupHover(s.Opacity(1)), ui.Animate(quick)).Children(func() {
			ui.Text("共享")
			icon(icArrow, 14)
		})
	})
}

// kickDialog asks before removing a member: a removed member cannot use the passcode again.
func (u *coviewUI) kickDialog() {
	modalFor(u, u.kick, "移出房间", 400, func(m Member, _ ui.Element) {
		dialogHead(icKick, toneDanger, "把 "+m.Name+" 移出房间？", "移出后 TA 会回到首页，也不能再用这个口令加入。", nil)
		dialogBody(func() {
			ui.Row().Style(s.Gap(10), s.Padding(8, 10), s.Radius(10), s.Background(cSurface2)).Children(func() {
				avatar(func() string { return m.Name }, 28, u.pic(func() string { return m.Avatar }))
				ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
					ui.Text(m.Name).Style(ellips, s.FontWeight(s.Medium))
					if m.Bio != "" {
						ui.Text(m.Bio).Style(ellips, s.FontSize(12), s.TextColor(cText3))
					}
				})
			})
		})
		dialogFoot(nil, func() {
			button("取消", nil, btn).OnClick(func() { u.kick.Set(Member{}) }).AutoFocus()
			button("移出", nil, btnDangerSolid).OnClick(func() {
				u.kick.Set(Member{})
				u.act(func() error { return u.ctrl.Kick(m.ID) })
			})
		})
	})
}
