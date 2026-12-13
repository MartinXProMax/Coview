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
	optBuffer     = []opt{{"关闭", "0"}, {"0.2 秒", "200"}, {"0.5 秒", "500"}, {"1 秒", "1000"}, {"2 秒", "2000"}, {"3 秒", "3000"}, {"5 秒", "5000"}}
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

// settingsUI is the settings window's form: it mirrors the saved settings, and every change
// saves the whole form.
type settingsUI struct {
	theme                                        *ui.Signal[int] // 跟随系统, 浅色, 深色
	res, fps, bitrate, codec, decoder, display   *ui.Signal[string]
	buffer                                       *ui.Signal[string]
	vsync, framePacing, overlay, muteBlur, awake *ui.Signal[bool]
	loaded                                       Playback // as saved: no need to save it again
	voiceSettings

	page       *ui.Signal[string]         // the category shown, by its id
	partPin    *ui.Signal[string]         // the part chosen in the directory, marked till the user scrolls on
	pinAt      float32                    // where the page scrolls to for it
	partHeads  map[string]ui.Element      // the parts' headings, by "page/part"; and the pages' scroll views, by page
	pageScroll map[string]*ui.ScrollState // where each page is scrolled
}

func (u *coviewUI) initSettings(p Prefs) {
	t := max(slices.Index(themeSources, mygo.ThemeSource(p.Theme)), 0)
	u.theme = ui.NewSignal(t)
	u.page, u.partPin = ui.NewSignal("general"), ui.NewSignal("")
	u.res, u.fps, u.bitrate = ui.NewSignal(""), ui.NewSignal(""), ui.NewSignal("")
	u.codec, u.decoder, u.display = ui.NewSignal(""), ui.NewSignal(""), ui.NewSignal("")
	u.buffer = ui.NewSignal("")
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
	u.buffer.Set(labelOf(optBuffer, strconv.Itoa(p.BufferMs)))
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
	bufferMs, _ := strconv.Atoi(valueOf(optBuffer, u.buffer.Get()))
	return Playback{Resolution: valueOf(optResolution, u.res.Get()), FPS: fps, BitrateMbps: mbps,
		DisplayMode: valueOf(optDisplay, u.display.Get()), Codec: valueOf(optCodec, u.codec.Get()), Decoder: valueOf(optDecoder, u.decoder.Get()),
		VSync: u.vsync.Get(), FramePacing: u.framePacing.Get(), Overlay: u.overlay.Get(), MuteOnBlur: u.muteBlur.Get(), KeepAwake: u.awake.Get(),
		Embed: u.loaded.Embed, BufferMs: bufferMs}
}

// setPage is a category of the settings window: its place in the directory on the left, and its
// parts, each a heading of the page and an entry of the directory's second level under it.
type setPage struct {
	id, name, about string
	icon            *ui.SVG
	parts           []setPart
}

// setPart is a part of a settings page: its heading (with extra after it, if any) and what body makes.
type setPart struct {
	id, name string
	extra    func()
	body     func()
}

// settingsPages are the settings, by category, in the directory's order.
func (u *coviewUI) settingsPages() []setPage {
	pages := []setPage{
		{id: "general", name: "通用", icon: icGear, about: "外观、版本更新和关于 CoView。", parts: []setPart{
			{id: "look", name: "外观", body: func() {
				settingsCard(func() {
					ui.Column().Style(s.Gap(8), s.Padding(12, 0)).Children(func() {
						ui.Text("主题")
						segmented(u.theme, "外观", "跟随系统", "浅色", "深色")
						ui.Text("跟随系统时，随 Windows 的浅色、深色模式切换。").Style(hint)
					})
				})
			}},
			{id: "update", name: "更新", body: func() { settingsCard(u.updateRow) }},
			{id: "about", name: "关于", body: func() { settingsCard(u.licenseRow) }},
		}},
		{id: "picture", name: "画面", icon: icMonitor, about: "只影响你自己看到的画面，共享者会给每位观众单独编码。观看中修改会自动重新打开画面。", parts: []setPart{
			{id: "quality", name: "画质", extra: func() { ui.Text("自定义").Style(tag).Hidden(func() bool { return !u.customQuality() }) }, body: u.qualityPart},
			{id: "codec", name: "编码与解码", body: func() {
				settingsCard(func() {
					pickRow("视频编码", "H.264 最兼容，AV1 要新显卡", u.codec, optCodec)
					rule()
					pickRow("解码方式", "花屏或黑屏时试试软件解码", u.decoder, optDecoder)
				})
			}},
			{id: "display", name: "显示", body: func() {
				settingsCard(func() {
					setRow("垂直同步", "防止画面撕裂，延迟略高", toggle(u.vsync, "垂直同步"))
					rule()
					setRow("帧平滑", "画面更顺，延迟略高", toggle(u.framePacing, "帧平滑"))
					rule()
					pickRow("播放缓冲", "网络不稳时画面更顺，画面和声音都会晚这么久", u.buffer, optBuffer)
					rule()
					setRow("显示性能信息", "在画面上叠加帧率和延迟", toggle(u.overlay, "显示性能信息"))
					rule()
					setRow("观看时不让屏幕休眠", "", toggle(u.awake, "观看时不让屏幕休眠"))
				})
			}},
			{id: "popout", name: "独立窗口", body: func() {
				settingsCard(func() {
					pickRow("显示方式", "画面弹出为独立窗口时用", u.display, optDisplay)
					rule()
					setRow("不在最前面时静音", "", toggle(u.muteBlur, "不在最前面时静音"))
				})
			}},
		}},
		{id: "sound", name: "声音", icon: icHeadphones, about: "各路声音的大小、语音设备和音效。都只影响你自己听到的。", parts: u.soundParts()},
		{id: "danmaku", name: "弹幕", icon: icDanmaku, about: "聊天消息从画面上飘过。看别人共享时按 D 也能开关。", parts: u.danmakuParts()},
		{id: "pen", name: "画笔", icon: icPen, about: "在画面上画给大家看，房间里的人都看得到。", parts: u.penParts()},
	}
	return pages
}

func pageOf(pages []setPage, id string) setPage {
	for _, p := range pages {
		if p.id == id {
			return p
		}
	}
	return pages[0]
}

// customQuality: the form's resolution, frame rate and bitrate are none of the presets'.
func (u *coviewUI) customQuality() bool {
	for _, p := range presets {
		if valueOf(optResolution, u.res.Get()) == p.res && valueOf(optFPS, u.fps.Get()) == p.fps && valueOf(optBitrate, u.bitrate.Get()) == "0" {
			return false
		}
	}
	return true
}

// qualityPart is 画质: the presets, and resolution, frame rate and bitrate one by one.
func (u *coviewUI) qualityPart() {
	ui.Box().Style(s.Columns(s.Repeat(3, s.Fr(1))), s.Gap(8), s.Margin(0, 0, 10, 0)).Children(func() {
		for _, p := range presets {
			on := func() bool {
				return valueOf(optResolution, u.res.Get()) == p.res && valueOf(optFPS, u.fps.Get()) == p.fps && valueOf(optBitrate, u.bitrate.Get()) == "0"
			}
			ui.ButtonBase().Label(p.name).Selected(on).Style(s.Direction(s.Vertical), s.Align(s.Start), s.Gap(3), s.Padding(11, 12, 10, 12), s.Radius(10),
				s.Background(cSurface), s.BorderWidth(1), s.BorderColor(cLine), s.TextColor(cText), s.Cursor(s.CursorPointer), ui.Animate(press),
				s.Hover(s.BorderColor(cLine2)), s.Pressed(s.Scale(.97)),
				s.Checked(s.BorderColor(cAccent), s.Background(cAccentTint), s.TextColor(cText))).OnClick(func() {
				u.res.Set(labelOf(optResolution, p.res))
				u.fps.Set(labelOf(optFPS, p.fps))
				u.bitrate.Set(labelOf(optBitrate, "0"))
			}).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Justify(s.SpaceBetween)).Children(func() {
					ui.Text(p.name).Style(s.FontWeight(s.Semibold))
					ui.Show(on, func() {
						icon(icCheck, 14).Style(s.TextColor(cAccent), ui.Animate(pop), s.Enter(s.Opacity(0), s.Scale(.8)), s.Exit(s.Opacity(0), s.Scale(.8)))
					})
				})
				ui.Text(p.sub).Style(s.FontSize(11.5), s.TextColor(cText3), s.NoWrap(true), tnum)
			})
		}
	})
	settingsCard(func() {
		pickRow("分辨率", "", u.res, optResolution)
		rule()
		pickRow("帧率", "120 帧要共享者用 120Hz 屏幕", u.fps, optFPS)
		rule()
		pickRow("码率", "自动会按分辨率和帧率来定", u.bitrate, optBitrate)
	})
}

// settingsDialog is the settings window: the directory of categories on the left, each opening
// to its parts while chosen, and the chosen category's page on the right.
func (u *coviewUI) settingsDialog() {
	pages := u.settingsPages()
	u.modal(u.settings, "设置", 940, func(panel ui.Element) {
		panel.Style(s.Direction(s.Horizontal), s.Align(s.Stretch),
			s.Height(func() s.Length { return s.Px(min(700, u.c.Size().Get().Height-48)) }))
		u.partHeads = map[string]ui.Element{}
		u.settingsNav(pages)
		u.settingsPane(pages)
	})
}

// openPage shows category id from its top.
func (u *coviewUI) openPage(id string) {
	if u.page.Peek() == id {
		u.scrollOf(id).ScrollTo(0, 0, scrollGlide)
		u.partPin.Set("")
		return
	}
	u.scrollOf(id).ScrollTo(0, 0)
	u.partPin.Set("")
	u.page.Set(id)
}

// goPart scrolls the page to part id, which the directory marks till the user scrolls on.
func (u *coviewUI) goPart(page, id string) {
	head, ok := u.partHeads[page+"/"+id]
	view, okView := u.partHeads[page]
	if !ok || !okView || !head.Valid() || !view.Valid() {
		return
	}
	st := u.scrollOf(page)
	y := ui.Untrack(st.Y) + head.LayoutBounds().Y - view.LayoutBounds().Y - partGap
	y = min(max(0, y), ui.Untrack(st.MaxY))
	u.partPin.Set(id)
	u.pinAt = y
	st.ScrollTo(0, y, scrollGlide)
}

// scrollOf is where page id is scrolled, kept while CoView runs.
func (u *coviewUI) scrollOf(id string) *ui.ScrollState {
	if u.pageScroll == nil {
		u.pageScroll = map[string]*ui.ScrollState{}
	}
	if u.pageScroll[id] == nil {
		u.pageScroll[id] = ui.NewScrollState()
	}
	return u.pageScroll[id]
}

// partGap is the room left above a part's heading scrolled to.
const partGap = 18

// shownPart is the part of the page the directory marks: the one chosen in it, until the user
// scrolls on; else the last whose heading has reached the top of the page; at the bottom, the last.
func (u *coviewUI) shownPart(pages []setPage) string {
	id := u.page.Get()
	p := pageOf(pages, id)
	if pin := u.partPin.Get(); pin != "" {
		return pin
	}
	st := u.scrollOf(p.id)
	y, maxY := st.Y(), st.MaxY()
	if len(p.parts) == 0 {
		return ""
	}
	if maxY > 0 && y >= maxY-1 {
		return p.parts[len(p.parts)-1].id
	}
	view, ok := u.partHeads[p.id]
	if !ok || !view.Valid() {
		return p.parts[0].id
	}
	top := view.LayoutBounds().Y
	shown := p.parts[0].id
	for _, part := range p.parts {
		h, ok := u.partHeads[p.id+"/"+part.id]
		if ok && h.Valid() && h.LayoutBounds().Y-top <= partGap+24 {
			shown = part.id
		}
	}
	return shown
}

var (
	cNavHover = s.LightDark(s.RGBA(16, 18, 27, .05), s.RGBA(255, 255, 255, .05))
	cNavOn    = s.LightDark(s.Hex("#ffffff"), s.Hex("#1c1e24"))

	navItem = s.Of(s.Height(34), s.NoShrink(true), s.Gap(10), s.Padding(0, 10), s.Radius(8), s.Justify(s.Start), s.BorderWidth(1), s.BorderColor(s.Transparent),
		s.FontSize(14), s.FontWeight(s.Medium), s.TextColor(cText2), s.Cursor(s.CursorPointer), ui.Animate(press),
		s.Hover(s.Background(cNavHover), s.TextColor(cText)), s.Pressed(s.Scale(.98)),
		s.Checked(s.Background(cNavOn), s.BorderColor(cLine), s.TextColor(cText),
			s.Shadow(s.BoxShadow{Y: 1, Blur: 2, Color: s.LightDark(s.RGBA(16, 18, 27, .08), s.RGBA(0, 0, 0, .3))})))
	// the parts, on a rail under the category's icon: the one shown marks it in the accent
	navPart = s.Of(s.Height(30), s.NoShrink(true), s.Padding(0, 8, 0, 18), s.Margin(0, 0, 0, -1), s.BorderWidth(0, 0, 0, 2), s.BorderColor(s.Transparent),
		s.Justify(s.Start), s.FontSize(13), s.TextColor(cText3), s.Cursor(s.CursorPointer), ui.Animate(quick),
		s.Hover(s.TextColor(cText)),
		s.Checked(s.Background(s.Transparent), s.BorderColor(cAccent), s.TextColor(cText), s.FontWeight(s.Medium)))
)

// settingsNav is the directory: the categories, and under the chosen one its parts.
func (u *coviewUI) settingsNav(pages []setPage) {
	slim := func() bool { return u.c.Size().Get().Width < 760 }
	shown := ui.NewMemo(func() string { return u.shownPart(pages) })
	ui.ScrollView().Label("设置目录").Style(s.NoShrink(true), s.Gap(2), s.Padding(20, 12, 16, 12), s.Background(cBg), s.BorderWidth(0, 1, 0, 0), s.BorderColor(cLine),
		s.Width(func() s.Length {
			if slim() {
				return s.Px(150)
			}
			return s.Px(212)
		})).Children(func() {
		ui.Row().Style(s.Gap(9), s.Padding(0, 10), s.Margin(0, 0, 14, 0)).Children(func() {
			brand(20)
			ui.Text("设置").Style(s.FontSize(17), s.FontWeight(s.Semibold), s.LetterSpacing(-.2))
		})
		for _, p := range pages {
			on := func() bool { return u.page.Get() == p.id }
			ui.ButtonBase().Label(p.name).Selected(on).Style(navItem).OnClick(func() { u.openPage(p.id) }).Children(func() {
				ui.Box().Style(s.NoShrink(true), s.TextColor(func() s.Color {
					if on() {
						return cAccent
					}
					return cText3
				}), ui.Animate(quick)).Children(func() { icon(p.icon, 16) })
				ui.Text(p.name).Style(ellips)
			})
			if len(p.parts) < 2 {
				continue
			}
			ui.Show(func() bool { return on() && !slim() }, func() {
				ui.Column().Label(p.name+"的分类").Style(s.Margin(2, 0, 8, 18), s.BorderWidth(0, 0, 0, 1), s.BorderColor(cLine2),
					ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 220 * time.Millisecond, Ease: easeUI}, ExitDuration: 160 * time.Millisecond}),
					s.Enter(s.Collapse(true), s.Opacity(0)), s.Exit(s.Collapse(true), s.Opacity(0))).Children(func() {
					for _, part := range p.parts {
						ui.ButtonBase().Label(part.name).Selected(func() bool { return shown.Get() == part.id }).Style(navPart).
							OnClick(func() { u.goPart(p.id, part.id) }).Children(func() { ui.Text(part.name).Style(ellips) })
					}
				})
			})
		}
	})
}

// settingsPane is the chosen category's page: its title, and its parts under it, scrolling.
func (u *coviewUI) settingsPane(pages []setPage) {
	slim := func() bool { return u.c.Size().Get().Width < 760 }
	pad := func() float32 {
		if slim() {
			return 18
		}
		return 32
	}
	ui.Box().Style(s.Grow(1), s.MinWidth(0), s.Background(cBg1)).Children(func() {
		ui.DynamicOn(u.page.Get, func(id string) {
			p := pageOf(pages, id)
			st := u.scrollOf(p.id)
			// a new page comes in, the old one goes at once: the click is answered without waiting
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 200 * time.Millisecond, Ease: easeUI}}),
				s.Enter(s.Opacity(0), s.Y(6))).Children(func() {
				ui.Column().Style(s.NoShrink(true), s.Gap(4), s.BorderWidth(0, 0, 1, 0), ui.Animate(quick),
					s.Padding(func() s.Edges { return s.Pad(24, 64, 16, pad()) }),
					// the line under the title shows once the page scrolls under it
					s.BorderColor(func() s.Color {
						if st.Y() > 1 {
							return cLine
						}
						return s.Transparent
					})).Children(func() {
					ui.Text(p.name).Style(s.FontSize(21), s.FontWeight(s.Semibold), s.LetterSpacing(-.3))
					ui.Text(p.about).Style(muted, s.LineHeight(1.5), s.MaxWidth(560))
				})
				var view ui.Element
				ui.ScrollView().Ref(&view).TrackScroll(st).Label(p.name).Style(s.Grow(1), s.MinHeight(0),
					s.Padding(func() s.Edges { return s.Pad(0, pad(), 28, pad()) })).Children(func() {
					for i, part := range p.parts {
						u.partHeads[p.id+"/"+part.id] = partHead(part, i == 0)
						part.body()
					}
				})
				u.partHeads[p.id] = view
			})
		})
		iconButton(icX, "关闭设置", false).Style(s.Position(s.Absolute), s.Top(18), s.Right(18)).OnClick(func() { u.settings.Set(false) })
	})
	// the part chosen in the directory stays marked until the user scrolls away from it
	ui.Effect(func() {
		st := u.scrollOf(u.page.Get())
		y := st.Y()
		if st.Scrolling() || u.partPin.Peek() == "" {
			return
		}
		if y < u.pinAt-4 || y > u.pinAt+4 {
			u.partPin.Set("")
		}
	})
}

// partHead is a part's heading on its page.
func partHead(part setPart, first bool) ui.Element {
	var head ui.Element
	ui.Row().Ref(&head).Style(s.Gap(8), s.Margin(26, 2, 10, 2), s.When(first, s.Margin(8, 2, 10, 2))).Children(func() {
		ui.Text(part.name).Style(s.FontSize(14), s.FontWeight(s.Semibold))
		if part.extra != nil {
			part.extra()
		}
	})
	return head
}

func settingsCard(fn func()) {
	ui.Column().Style(s.Background(cSurface), s.BorderWidth(1), s.BorderColor(cLine), s.Radius(12), s.Padding(0, 16)).Children(fn)
}

// rule divides the rows of a part's card.
func rule() { ui.Box().Style(s.Height(1), s.NoShrink(true), s.Background(cLine)) }

// setRow is one setting: its name, an optional note under it, and its control beside them.
func setRow(name, note string, control func()) {
	ui.Row().Style(s.Justify(s.SpaceBetween), s.Gap(16), s.Padding(12, 0), s.MinHeight(54)).Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Text(name)
			if note != "" {
				ui.Text(note).Style(hint, s.LineHeight(1.45))
			}
		})
		control()
	})
}

// pickRow is a setting chosen in a select, its note under its name.
func pickRow(name, note string, sig *ui.Signal[string], opts []opt) {
	setRow(name, note, func() {
		ui.Select(sig, labels(opts)).Label(name).Style(s.Width(168), s.NoShrink(true), s.FontSize(13))
	})
}

// segRow is a setting chosen in the house segmented control, under its name.
func segRow(name string, sig *ui.Signal[int], labels ...string) {
	ui.Column().Style(s.Gap(8), s.Padding(12, 0)).Children(func() {
		ui.Text(name)
		segmented(sig, name, labels...)
	})
}

func toggle(sig *ui.Signal[bool], name string) func() {
	return func() { ui.Switch(sig, "").Label(name) }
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
		}, "游戏请用窗口化或无边框模式；受版权保护的视频会是黑屏。无法采集程序声音时只共享画面。", func() { u.picker.Set(false) })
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
