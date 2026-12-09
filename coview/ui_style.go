package main

import (
	"time"
	"unicode"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The look of design/ui-draft.html: neutral surfaces, one blue accent, red only for live and
// sharing. Each color is a light/dark pair, so every element follows the window's theme.
var (
	cBg          = s.LightDark(s.Hex("#f3f3f5"), s.Hex("#0b0c0f"))
	cBg1         = s.LightDark(s.Hex("#fafafb"), s.Hex("#101115"))
	cSurface     = s.LightDark(s.Hex("#ffffff"), s.Hex("#15171c"))
	cSurface2    = s.LightDark(s.Hex("#f0f0f3"), s.Hex("#1c1e24"))
	cSurface3    = s.LightDark(s.Hex("#e5e5ea"), s.Hex("#25282f"))
	cField       = s.LightDark(s.Hex("#ffffff"), s.Hex("#0d0e12"))
	cLine        = s.LightDark(s.RGBA(16, 18, 27, .08), s.RGBA(255, 255, 255, .07))
	cLine2       = s.LightDark(s.RGBA(16, 18, 27, .14), s.RGBA(255, 255, 255, .12))
	cText        = s.LightDark(s.Hex("#16171b"), s.Hex("#ececef"))
	cText2       = s.LightDark(s.Hex("#565a64"), s.Hex("#a3a6ae"))
	cText3       = s.LightDark(s.Hex("#6a6e78"), s.Hex("#878b95"))
	cPrimary     = s.LightDark(s.Hex("#16171b"), s.Hex("#ececef"))
	cPrimaryFg   = s.LightDark(s.Hex("#ffffff"), s.Hex("#0b0c0f"))
	cPrimaryHov  = s.LightDark(s.Hex("#2b2d33"), s.Hex("#ffffff"))
	cAccent      = s.LightDark(s.Hex("#2f6bff"), s.Hex("#5b8cff"))
	cAccentTint  = s.LightDark(s.RGBA(47, 107, 255, .15), s.RGBA(91, 140, 255, .15))
	cAccentTint2 = s.LightDark(s.RGBA(47, 107, 255, .22), s.RGBA(91, 140, 255, .22))
	cDanger      = s.LightDark(s.Hex("#d63a3a"), s.Hex("#ff6b6b"))
	cDangerTint  = s.LightDark(s.RGBA(214, 58, 58, .12), s.RGBA(255, 107, 107, .12))
	cDangerLine  = s.LightDark(s.RGBA(214, 58, 58, .35), s.RGBA(255, 107, 107, .35))
	cLive        = s.LightDark(s.Hex("#e5484d"), s.Hex("#ff4d55"))
	cLiveText    = s.LightDark(s.Hex("#c4252c"), s.Hex("#ff8a8f"))
	cLiveTint    = s.LightDark(s.RGBA(229, 72, 77, .13), s.RGBA(255, 77, 85, .13))
	cLiveLine    = s.LightDark(s.RGBA(229, 72, 77, .25), s.RGBA(255, 77, 85, .25))
	cOkText      = s.LightDark(s.Hex("#18884a"), s.Hex("#6fe3a6"))
	cSpeak       = s.LightDark(s.Hex("#1fa855"), s.Hex("#3ddc84")) // someone speaking in the voice
	cWarnText    = s.LightDark(s.Hex("#8a5800"), s.Hex("#f5c26b"))
	cWarnTint    = s.LightDark(s.RGBA(245, 165, 36, .14), s.RGBA(245, 165, 36, .1))
	cWarnLine    = s.RGBA(245, 165, 36, .3)
	cShadowPop   = s.LightDark(s.RGBA(16, 18, 27, .28), s.RGBA(0, 0, 0, .7))
	cScrim       = s.LightDark(s.RGBA(16, 18, 27, .32), s.RGBA(0, 0, 0, .55))
)

// themes gives the built-in widgets (switches, selects, sliders, the code boxes) the same colors.
func themes() (light, dark *ui.Theme) {
	make := func(t *ui.Theme, dark bool) *ui.Theme {
		pick := func(l, d string) s.Color {
			if dark {
				return s.Hex(d)
			}
			return s.Hex(l)
		}
		t.Background = pick("#f3f3f5", "#0b0c0f")
		t.Surface = pick("#ffffff", "#0d0e12")
		t.SurfaceHover = pick("#f0f0f3", "#1c1e24")
		t.SurfacePressed = pick("#e5e5ea", "#25282f")
		t.Text = pick("#16171b", "#ececef")
		t.TextMuted = pick("#6a6e78", "#878b95")
		t.Accent = pick("#2f6bff", "#5b8cff")
		t.AccentHover = pick("#2a60e6", "#6f9aff")
		t.AccentPressed = pick("#2455cc", "#4a7ae6")
		t.AccentText = s.Hex("#ffffff")
		t.Danger = pick("#d63a3a", "#ff6b6b")
		t.Focus = t.Accent
		t.Radius = 8
		t.FontSize = 14
		t.Font = "Segoe UI Variable Text, Segoe UI, Microsoft YaHei UI, PingFang SC, Noto Sans CJK SC"
		if dark {
			t.Border = s.RGBA(255, 255, 255, .12)
			t.BorderStrong = s.RGBA(255, 255, 255, .2)
			t.Inverse, t.InverseText = s.Hex("#25282f"), s.Hex("#ececef")
		} else {
			t.Border = s.RGBA(16, 18, 27, .14)
			t.BorderStrong = s.RGBA(16, 18, 27, .24)
			t.Inverse, t.InverseText = s.Hex("#16171b"), s.Hex("#ffffff")
		}
		return t
	}
	return make(ui.LightTheme(), false), make(ui.DarkTheme(), true)
}

const mono = "Cascadia Mono, Consolas, monospace"

// Motion, by Emil Kowalski's design-engineering rules (emil-design-eng): curves of our own, strong
// ease-out for what comes, goes or is pressed, ease-in-out for what moves across the screen, CSS's
// ease for hovers and colors; under 300 ms but for dialogs; out faster than in; nothing grows from
// nothing (.96 at least); and nothing moves for a key that is pressed again and again.
var (
	easeUI    = ui.CubicBezier(.23, 1, .32, 1)  // strong ease-out: entering, leaving, pressing
	easeMove  = ui.CubicBezier(.77, 0, .175, 1) // strong ease-in-out: moving on the screen
	easeHover = ui.CubicBezier(.25, .1, .25, 1) // CSS's ease: hover and color
	quick     = &ui.Transition{Animation: ui.Animation{Duration: 150 * time.Millisecond, Ease: easeHover}}
	press     = &ui.Transition{Animation: ui.Animation{Duration: 160 * time.Millisecond, Ease: easeUI}}
	// pop brings in and takes away a small mark, as a check or a badge
	pop = &ui.Transition{Animation: ui.Animation{Duration: 180 * time.Millisecond, Ease: easeUI}, ExitDuration: 120 * time.Millisecond}
	// popIn is a popover's way in and out: it grows from the button that opened it (MyGo puts a
	// popover's origin at its edge facing the anchor) and goes faster than it came
	popIn = s.Of(ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 180 * time.Millisecond, Ease: easeUI}, ExitDuration: 120 * time.Millisecond}),
		s.Enter(s.Opacity(0), s.Scale(.96)), s.Exit(s.Opacity(0), s.Scale(.98)))
	// unfold opens a row of a card or a list, moving what is below it, and folds it away faster
	unfold = s.Of(ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 220 * time.Millisecond, Ease: easeUI}, ExitDuration: 160 * time.Millisecond}),
		s.Enter(s.Collapse(true), s.Opacity(0)), s.Exit(s.Collapse(true), s.Opacity(0)))
	// swap changes an icon or a label for another in place: the old shrinks away as the new grows
	// in, or crossfades
	swap = ui.ContentTransition{Animation: ui.Animation{Duration: 200 * time.Millisecond, Ease: easeUI}}
	// count rolls the digits of a number that changes, as a member count
	count = ui.ContentTransition{Numeric: true, Animation: ui.Animation{Duration: 240 * time.Millisecond, Ease: easeUI}}
	// scrollGlide scrolls a page to a part chosen in its directory
	scrollGlide = ui.Animation{Duration: 380 * time.Millisecond, Ease: easeMove}
	// sceneIn brings in the room or the lobby, as the other goes
	sceneIn = s.Of(ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 240 * time.Millisecond, Ease: easeUI}}), s.Enter(s.Opacity(0)))
	// tnum gives digits one width, so that numbers that change do not jitter
	tnum = s.FontFeatures("tnum")

	// Buttons: scale on press so every click is felt
	btn = s.Of(s.Height(36), s.Padding(0, 14), s.Gap(8), s.Radius(8), s.BorderWidth(1), s.BorderColor(cLine2),
		s.Background(cSurface2), s.TextColor(cText), s.FontWeight(s.Medium), s.NoWrap(true), s.Justify(s.Center),
		s.Cursor(s.CursorPointer), ui.Animate(press),
		s.Hover(s.Background(cSurface3)), s.Pressed(s.Scale(.97)))
	btnPrimary = s.Of(btn, s.Background(cPrimary), s.TextColor(cPrimaryFg), s.BorderColor(s.Transparent),
		s.Hover(s.Background(cPrimaryHov)))
	btnGhost = s.Of(btn, s.Background(s.Transparent), s.BorderColor(s.Transparent), s.TextColor(cText2),
		s.Hover(s.Background(cSurface2), s.TextColor(cText)))
	btnDanger = s.Of(btn, s.Background(s.Transparent), s.TextColor(cDanger), s.BorderColor(cDangerLine),
		s.Hover(s.Background(cDangerTint)))
	btnLg    = s.Of(s.Height(42), s.Padding(0, 20), s.FontSize(15))
	iconBtn  = s.Of(s.Width(36), s.Height(36), s.NoShrink(true), s.Justify(s.Center), s.Radius(8), s.TextColor(cText2), s.Cursor(s.CursorPointer), ui.Animate(press), s.Hover(s.Background(cSurface2), s.TextColor(cText)), s.Pressed(s.Scale(.95)))
	iconBtnS = s.Of(iconBtn, s.Width(28), s.Height(28))
	iconOn   = s.Of(s.TextColor(cAccent), s.Background(cAccentTint), s.Hover(s.Background(cAccentTint2), s.TextColor(cAccent)))

	// Fields
	field      = s.Of(s.Height(38), s.Width(s.Fill), s.Padding(0, 12), s.Radius(8), s.Background(cField), s.BorderWidth(1), s.BorderColor(cLine2), s.TextColor(cText), ui.Animate(quick), s.Focused(s.BorderColor(cAccent), s.Shadow(s.BoxShadow{Spread: 3, Color: cAccentTint})))
	fieldLabel = s.Of(s.FontSize(13), s.TextColor(cText2), s.FontWeight(s.Medium))
	hint       = s.Of(s.FontSize(12), s.TextColor(cText3))

	card    = s.Of(s.Background(cSurface), s.BorderWidth(1), s.BorderColor(cLine), s.Radius(14), s.Padding(20), s.Gap(16))
	h2      = s.Of(s.FontSize(16), s.FontWeight(s.Semibold))
	h3      = s.Of(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(cText3))
	muted   = s.Of(s.FontSize(13), s.TextColor(cText2))
	tag     = s.Of(s.FontSize(11), s.LineHeight(18.0/11), s.Padding(0, 6), s.Radius(5), s.Background(cSurface3), s.TextColor(cText2), s.FontWeight(s.Medium), s.NoWrap(true))
	tagLive = s.Of(tag, s.Background(cLiveTint), s.TextColor(cLiveText), s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(5))
	dot     = s.Of(s.Width(6), s.Height(6), s.Radius(3), s.Background(cLive))
	chip    = s.Of(s.FontSize(12), s.LineHeight(22.0/12), s.Padding(0, 8), s.Radius(6), s.Background(cSurface2), s.TextColor(cText2), s.NoWrap(true))
	ellips  = s.Of(s.SingleLine(true), s.MinWidth(0))
)

// Icons are Lucide's, the set the draft used, drawn in the text color.
func lucide(body string) *ui.SVG {
	return ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round">` + body + `</svg>`))
}

var (
	icChevron    = lucide(`<path d="m6 9 6 6 6-6"/>`)
	icX          = lucide(`<path d="M18 6 6 18"/><path d="m6 6 12 12"/>`)
	icCheck      = lucide(`<path d="M20 6 9 17l-5-5"/>`)
	icCopy       = lucide(`<rect width="14" height="14" x="8" y="8" rx="2"/><path d="M4 16c-1.1 0-2-.9-2-2V4c0-1.1.9-2 2-2h10c1.1 0 2 .9 2 2"/>`)
	icFullscreen = lucide(`<path d="M8 3H5a2 2 0 0 0-2 2v3"/><path d="M21 8V5a2 2 0 0 0-2-2h-3"/><path d="M3 16v3a2 2 0 0 0 2 2h3"/><path d="M16 21h3a2 2 0 0 0 2-2v-3"/>`)
	icVol        = lucide(`<path d="M11 5 6 9H2v6h4l5 4V5z"/><path d="M15.5 8.5a5 5 0 0 1 0 7"/><path d="M19 5a10 10 0 0 1 0 14"/>`)
	icMute       = lucide(`<path d="M11 5 6 9H2v6h4l5 4V5z"/><path d="m22 9-6 6"/><path d="m16 9 6 6"/>`)
	icPopout     = lucide(`<path d="M15 3h6v6"/><path d="M10 14 21 3"/><path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6"/>`)
	icPopin      = lucide(`<rect width="18" height="14" x="3" y="5" rx="2"/><path d="M11 15h6v-4"/><path d="m17 15-5-5"/>`)
	icFocus      = lucide(`<rect width="18" height="18" x="3" y="3" rx="2"/><path d="M15 3v18"/><path d="m8 9 3 3-3 3"/>`)
	icUnfocus    = lucide(`<rect width="18" height="18" x="3" y="3" rx="2"/><path d="M15 3v18"/><path d="m11 9-3 3 3 3"/>`)
	icPin        = lucide(`<path d="M12 17v5"/><path d="M9 10.76a2 2 0 0 1-1.11 1.79l-1.78.9A2 2 0 0 0 5 15.24V17h14v-1.76a2 2 0 0 0-1.11-1.79l-1.78-.9A2 2 0 0 1 15 10.76V7a1 1 0 0 1 1-1 2 2 0 0 0 0-4H8a2 2 0 0 0 0 4 1 1 0 0 1 1 1z"/>`)
	icSliders    = lucide(`<path d="M4 21v-7"/><path d="M4 10V3"/><path d="M12 21v-9"/><path d="M12 8V3"/><path d="M20 21v-5"/><path d="M20 12V3"/><path d="M1 14h6"/><path d="M9 8h6"/><path d="M17 16h6"/>`)
	icMonitor    = lucide(`<rect width="20" height="14" x="2" y="3" rx="2"/><path d="M8 21h8"/><path d="M12 17v4"/>`)
	icCast       = lucide(`<path d="M2 8V6a2 2 0 0 1 2-2h16a2 2 0 0 1 2 2v12a2 2 0 0 1-2 2h-6"/><path d="M2 12a9 9 0 0 1 8 8"/><path d="M2 16a5 5 0 0 1 4 4"/><path d="M2 20h.01"/>`)
	icRefresh    = lucide(`<path d="M21 12a9 9 0 0 0-9-9 9.75 9.75 0 0 0-6.74 2.74L3 8"/><path d="M3 3v5h5"/><path d="M3 12a9 9 0 0 0 9 9 9.75 9.75 0 0 0 6.74-2.74L21 16"/><path d="M16 16h5v5"/>`)
	icDownload   = lucide(`<path d="M12 15V3"/><path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/><path d="m7 10 5 5 5-5"/>`)
	icLeave      = lucide(`<path d="M9 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h4"/><path d="m16 17 5-5-5-5"/><path d="M21 12H9"/>`)
	icKick       = lucide(`<path d="M16 21v-2a4 4 0 0 0-4-4H6a4 4 0 0 0-4 4v2"/><circle cx="9" cy="7" r="4"/><path d="M22 11h-6"/>`)
	icStop       = lucide(`<circle cx="12" cy="12" r="10"/><rect width="6" height="6" x="9" y="9" rx="1"/>`)
	icPlus       = lucide(`<path d="M12 5v14"/><path d="M5 12h14"/>`)
	icHistory    = lucide(`<path d="M3 12a9 9 0 1 0 9-9 9.75 9.75 0 0 0-6.74 2.74L3 8"/><path d="M3 3v5h5"/><path d="M12 7v5l4 2"/>`)
	icAlert      = lucide(`<circle cx="12" cy="12" r="10"/><path d="M12 8v4"/><path d="M12 16h.01"/>`)
	icArrow      = lucide(`<path d="M5 12h14"/><path d="m12 5 7 7-7 7"/>`)
	icSend       = lucide(`<path d="M14.536 21.686a.5.5 0 0 0 .937-.024l6.5-19a.496.496 0 0 0-.635-.635l-19 6.5a.5.5 0 0 0-.024.937l7.93 3.18a2 2 0 0 1 1.112 1.11z"/><path d="m21.854 2.147-10.94 10.939"/>`)
	icChat       = lucide(`<path d="M7.9 20A9 9 0 1 0 4 16.1L2 22Z"/>`)
	icMic        = lucide(`<path d="M12 2a3 3 0 0 0-3 3v7a3 3 0 0 0 6 0V5a3 3 0 0 0-3-3Z"/><path d="M19 10v2a7 7 0 0 1-14 0v-2"/><line x1="12" x2="12" y1="19" y2="22"/>`)
	icMicOff     = lucide(`<line x1="2" x2="22" y1="2" y2="22"/><path d="M18.89 13.23A7.12 7.12 0 0 0 19 12v-2"/><path d="M5 10v2a7 7 0 0 0 12 5"/><path d="M15 9.34V5a3 3 0 0 0-5.68-1.33"/><path d="M9 9v3a3 3 0 0 0 5.12 2.12"/><line x1="12" x2="12" y1="19" y2="22"/>`)
	icHeadphones = lucide(`<path d="M3 14h3a2 2 0 0 1 2 2v3a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-7a9 9 0 0 1 18 0v7a2 2 0 0 1-2 2h-1a2 2 0 0 1-2-2v-3a2 2 0 0 1 2-2h3"/>`)
	icPhoneOff   = lucide(`<path d="M10.1 13.9a14 14 0 0 0 3.732 2.668 1 1 0 0 0 1.213-.303l.355-.465A2 2 0 0 1 17 15h3a2 2 0 0 1 2 2v3a2 2 0 0 1-2 2 18 18 0 0 1-12.728-5.272"/><path d="M22 2 2 22"/><path d="M4.76 13.582A18 18 0 0 1 2 4a2 2 0 0 1 2-2h3a2 2 0 0 1 2 2v3a2 2 0 0 1-.8 1.6l-.468.351a1 1 0 0 0-.292 1.233 14 14 0 0 0 .244.473"/>`)
	icHourglass  = lucide(`<path d="M5 22h14"/><path d="M5 2h14"/><path d="M17 22v-4.17a2 2 0 0 0-.59-1.42L12 12l-4.41 4.41A2 2 0 0 0 7 17.83V22"/><path d="M7 2v4.17a2 2 0 0 0 .59 1.42L12 12l4.41-4.41A2 2 0 0 0 17 6.17V2"/>`)
)

var (
	icPalette = lucide(`<circle cx="13.5" cy="6.5" r=".5" fill="currentColor"/><circle cx="17.5" cy="10.5" r=".5" fill="currentColor"/><circle cx="8.5" cy="7.5" r=".5" fill="currentColor"/><circle cx="6.5" cy="12.5" r=".5" fill="currentColor"/><path d="M12 2C6.5 2 2 6.5 2 12s4.5 10 10 10c.926 0 1.648-.746 1.648-1.688 0-.437-.18-.835-.437-1.125-.29-.289-.438-.652-.438-1.125a1.64 1.64 0 0 1 1.668-1.668h1.996c3.051 0 5.555-2.503 5.555-5.554C21.965 6.012 17.461 2 12 2z"/>`)
	icPlay    = lucide(`<path d="M10 7.75a.75.75 0 0 1 1.142-.638l3.664 2.249a.75.75 0 0 1 0 1.278l-3.664 2.25a.75.75 0 0 1-1.142-.64z"/><path d="M12 17v4"/><path d="M8 21h8"/><rect x="2" y="3" width="20" height="14" rx="2"/>`)
	icInfo    = lucide(`<circle cx="12" cy="12" r="10"/><path d="M12 16v-4"/><path d="M12 8h.01"/>`)
	icGear    = lucide(`<path d="M12.22 2h-.44a2 2 0 0 0-2 2v.18a2 2 0 0 1-1 1.73l-.43.25a2 2 0 0 1-2 0l-.15-.08a2 2 0 0 0-2.73.73l-.22.38a2 2 0 0 0 .73 2.73l.15.1a2 2 0 0 1 1 1.72v.51a2 2 0 0 1-1 1.74l-.15.09a2 2 0 0 0-.73 2.73l.22.38a2 2 0 0 0 2.73.73l.15-.08a2 2 0 0 1 2 0l.43.25a2 2 0 0 1 1 1.73V20a2 2 0 0 0 2 2h.44a2 2 0 0 0 2-2v-.18a2 2 0 0 1 1-1.73l.43-.25a2 2 0 0 1 2 0l.15.08a2 2 0 0 0 2.73-.73l.22-.39a2 2 0 0 0-.73-2.73l-.15-.08a2 2 0 0 1-1-1.74v-.5a2 2 0 0 1 1-1.74l.15-.09a2 2 0 0 0 .73-2.73l-.22-.38a2 2 0 0 0-2.73-.73l-.15.08a2 2 0 0 1-2 0l-.43-.25a2 2 0 0 1-1-1.73V4a2 2 0 0 0-2-2z"/><circle cx="12" cy="12" r="3"/>`)
)

// Segments of the house segmented control: the chosen one raised on the track.
var (
	cSegOn  = s.LightDark(s.Hex("#ffffff"), s.Hex("#2b2e36"))
	segment = s.Of(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center), s.Padding(0, 10), s.Radius(7),
		s.FontSize(13.5), s.TextColor(cText2), s.Cursor(s.CursorPointer), ui.Animate(quick),
		s.Hover(s.TextColor(cText)),
		s.Checked(s.Background(cSegOn), s.TextColor(cText), s.FontWeight(s.Medium),
			s.Shadow(s.BoxShadow{Y: 1, Blur: 3, Color: s.LightDark(s.RGBA(16, 18, 27, .14), s.RGBA(0, 0, 0, .4))})))
)

// segmented is the house segmented control, as the drafts' 外观: a track the width of its parent,
// shared equally by labels, the chosen one raised on it.
func segmented(sel *ui.Signal[int], name string, labels ...string) ui.Element {
	sg := ui.SegmentedBase(sel)
	sg.Group.Label(name).Style(s.Direction(s.Horizontal), s.Align(s.Stretch), s.Width(s.Fill), s.Height(36), s.NoShrink(true), s.Padding(3), s.Gap(2),
		s.Radius(10), s.Background(cSurface2), s.BorderWidth(1), s.BorderColor(cLine)).Children(func() {
		for _, l := range labels {
			sg.Segment().Label(l).Style(segment).Children(func() { ui.Text(l).Style(ellips) })
		}
	})
	return sg.Group
}

// icon is an SVG icon of size DIPs.
func icon(svg *ui.SVG, size float32) ui.Element {
	return ui.Icon(svg).Style(s.Width(size), s.Height(size))
}

// button is the house button: style is btn, btnPrimary, btnGhost or btnDanger, plus any extras.
func button(label any, ic *ui.SVG, style ...s.Attr) ui.Element {
	b := ui.ButtonBase().Style(style...)
	b.Children(func() {
		if ic != nil {
			icon(ic, 16)
		}
		switch l := label.(type) {
		case string:
			if l != "" {
				ui.Text(l).Style(ellips)
			}
		case func() string:
			ui.Text(l).Style(ellips)
		}
	})
	return b
}

// iconButton is a square button showing only an icon, named for assistive technology and its tooltip.
func iconButton(ic *ui.SVG, name string, small bool) ui.Element {
	st, size := iconBtn, float32(18)
	if small {
		st, size = iconBtnS, 16
	}
	b := ui.ButtonBase().Label(name).Tooltip(name).Style(st)
	b.Children(func() { icon(ic, size) })
	return b
}

// liveDot is the red "sharing now" dot, with a ring that swells and fades every 2 s (the old
// page's ping). Under Reduce Motion the ring stays hidden.
func liveDot(size float32) ui.Element {
	ping := func(from, to float32) *ui.Animated {
		return ui.Keyframes([]ui.Keyframe{{Value: from}, {At: 1400 * time.Millisecond, Value: to, Ease: easeUI}},
			ui.KeyframeOptions{Repeat: ui.RepeatForever, RepeatDelay: 600 * time.Millisecond})
	}
	return ui.Box().Style(dot, s.Width(size), s.Height(size), s.Radius(size/2), s.NoShrink(true)).Children(func() {
		ui.Box().Style(s.Position(s.Absolute), s.Top(0), s.Left(0), s.Width(size), s.Height(size), s.Radius(size/2), s.Background(cLive),
			ui.LivePose(ui.AnimatedPose{Scale: ping(1, 2.6)}), ui.LiveOpacity(ping(.6, 0)))
	})
}

// avatar is a member's picture (pic, if given and loaded), or else their initial on a steady
// color made from their name, cropped to a circle size DIPs across.
func avatar(name func() string, size float32, pic ...func() *ui.Bitmap) ui.Element {
	hue := func() float32 {
		h := 17
		for _, r := range name() {
			h = (h*31 + int(r)) % 360
		}
		return float32(h)
	}
	initial := func() {
		ui.Text(func() string {
			for _, r := range name() {
				return string(unicode.ToUpper(r))
			}
			return "?"
		})
	}
	return ui.Box().Style(s.Width(size), s.Height(size), s.NoShrink(true), s.Radius(size/2), s.Overflow(s.Clip), s.Align(s.Center), s.Justify(s.Center),
		s.FontSize(size*13/30), s.FontWeight(s.Semibold),
		s.Background(func() s.Color { h := hue(); return s.LightDark(s.Oklch(.93, .04, h), s.Oklch(.34, .06, h)) }),
		s.TextColor(func() s.Color { h := hue(); return s.LightDark(s.Oklch(.45, .11, h), s.Oklch(.9, .08, h)) })).
		Children(func() {
			if len(pic) == 0 {
				initial()
				return
			}
			ui.Show(func() bool { return pic[0]() != nil }, func() {
				ui.Image(func() ui.ImageSource {
					if b := pic[0](); b != nil {
						return b
					}
					return nil
				}).Fit(ui.Cover).Style(s.Width(s.Fill), s.Height(s.Fill))
			}, initial)
		})
}
