package main

import (
	"errors"
	"image"
	"math"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// A picture picked for the avatar opens in cropDialog first: the user drags it and zooms it until
// the circle shows the part they want, and only that part becomes the avatar.

// cropping is a picture the user picked, being cropped to the avatar.
type cropping struct {
	data []byte     // the file, made the avatar once the crop is picked
	w, h int        // its size upright, in pixels
	bmp  *ui.Bitmap // a smaller copy, showing it
}

const (
	cropStage   = 320  // the square showing the picture, in DIPs, smaller in a short window
	cropCircle  = .78  // the circle the avatar is cut from, of the square
	cropMaxZoom = 5.0  // from the picture's short side filling the circle
	cropShown   = 2048 // the copy showing the picture, a side in pixels: enough at cropMaxZoom on a 200% screen
)

var (
	icZoomOut = lucide(`<circle cx="11" cy="11" r="8"/><path d="m21 21-4.3-4.3"/><path d="M8 11h6"/>`)
	icZoomIn  = lucide(`<circle cx="11" cy="11" r="8"/><path d="m21 21-4.3-4.3"/><path d="M11 8v6"/><path d="M8 11h6"/>`)
)

// openPicture reads a picture the user picked and opens it to crop, or says why it can't. Off
// the main thread: a photo takes a moment to decode.
func (u *coviewUI) openPicture(path string) {
	data, err := readPicture(path)
	var w, h int
	if err == nil {
		w, h, err = pictureSize(data)
	}
	var bmp *ui.Bitmap
	if err == nil {
		if bmp, err = ui.DecodeBitmapScaled(data, cropShown); err != nil {
			err = errors.New("这张图片读不出来，可能已经损坏")
		}
	}
	u.c.Post(func() {
		if err != nil {
			u.errMsg.Set(err.Error())
			u.shut.Set("")
			return
		}
		u.cropping.Set(&cropping{data: data, w: w, h: h, bmp: bmp})
	})
}

// cropView is where the crop shows on the picture: its middle and side in the picture's
// upright pixels.
type cropView struct{ x, y, side float64 }

// clamp moves the crop to stay on the picture, as wide or tall as it is.
func (v cropView) clamp(w, h int) cropView {
	v.x = min(max(v.x, v.side/2), float64(w)-v.side/2)
	v.y = min(max(v.y, v.side/2), float64(h)-v.side/2)
	return v
}

// rect is the crop in whole pixels, for makeAvatar.
func (v cropView) rect() image.Rectangle {
	side := int(math.Round(v.side))
	x, y := int(math.Round(v.x-v.side/2)), int(math.Round(v.y-v.side/2))
	return image.Rect(x, y, x+side, y+side)
}

// cropDialog shows the picture being cropped under a circle: dragging moves it, the wheel, a
// pinch, the slider and + and - zoom it, and the arrows move it once the picture has the focus.
func (u *coviewUI) cropDialog() {
	ui.DialogFor(u.cropping, func(p *cropping, panel ui.Element) {
		short := float64(min(p.w, p.h))
		// The crop's side is never under minAvatarPx pixels, which blur once enlarged.
		maxZoom := min(cropMaxZoom, max(1, short/minAvatarPx))
		zoom := ui.NewSignal(1.0)
		at := ui.NewSignal(cropView{float64(p.w) / 2, float64(p.h) / 2, short})
		saving, dragging := ui.NewSignal(false), ui.NewSignal(false)
		move := func(x, y float64) {
			at.Set(cropView{x, y, short / zoom.Peek()}.clamp(p.w, p.h))
		}
		zoomBy := func(f float64) { zoom.Set(min(max(zoom.Peek()*f, 1), maxZoom)) }
		ui.Watch(zoom.Get, func(float64, float64) { v := at.Peek(); move(v.x, v.y) })
		// side is the square's, in DIPs: the dialog fits the shortest window CoView makes.
		side := func() float64 { return min(cropStage, max(200, float64(u.c.Size().Get().Height)-240)) }
		// k is how many DIPs a pixel of the picture takes in the square.
		k := func() float64 { return side() * cropCircle / at.Get().side }
		px := func(f func() float64) func() s.Length { return func() s.Length { return s.Px(float32(f())) } }
		offset := func(f func() float64) func() s.Length { return func() s.Length { return s.Offset(float32(f())) } }

		panel.Label("调整头像").Style(s.Width(cropStage+40), s.Gap(14), s.Padding(20), s.Radius(16), s.Background(cSurface))
		ui.Row().Style(s.Align(s.Start), s.Gap(12)).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
				ui.Text("调整头像").Style(s.FontSize(17), s.FontWeight(s.Semibold))
				ui.Text("拖动图片选择要显示的部分，滚轮或滑块缩放。").Style(s.Margin(4, 0, 0, 0), muted)
			})
			iconButton(icX, "关闭", false).Style(s.Margin(-6, -8, 0, 0)).OnClick(func() { u.cropping.Set(nil) })
		})

		var from ui.Point
		var start cropView
		stage := ui.Box().Label("头像取景，可拖动，方向键移动，加减号缩放").Focusable().Style(s.Width(px(side)), s.Height(px(side)), s.NoShrink(true),
			s.AlignSelf(s.Center), s.Radius(12), s.Overflow(s.Clip), s.Background(cSurface3),
			s.Cursor(func() s.CursorShape {
				if dragging.Get() {
					return s.CursorGrabbing
				}
				return s.CursorGrab
			}))
		stage.OnPointer(func(ev ui.PointerEvent) {
			switch ev.Kind {
			case ui.PointerPress:
				if ev.Button == 0 {
					from, start = ev.Window, at.Peek()
					dragging.Set(true)
				}
			case ui.PointerMove:
				if dragging.Peek() {
					k := ui.Untrack(side) * cropCircle / start.side
					move(start.x-float64(ev.Window.X-from.X)/k, start.y-float64(ev.Window.Y-from.Y)/k)
				}
			case ui.PointerRelease, ui.PointerCancel:
				dragging.Set(false)
			}
		})
		stage.OnScroll(func(ev ui.ScrollEvent) bool {
			// A wheel's notch zooms by about a tenth; a touchpad's scrolling as smoothly.
			zoomBy(math.Exp(-float64(ev.DY) / 400))
			return true
		})
		stage.OnPinch(func(pn ui.Pinch) { zoomBy(float64(pn.Scale)) })
		stage.OnKey(func(ev ui.KeyEvent) bool {
			step := 8 / ui.Untrack(k) // DIPs, in the picture's pixels
			v := at.Peek()
			switch ev.Key {
			case ui.KeyLeft:
				move(v.x-step, v.y)
			case ui.KeyRight:
				move(v.x+step, v.y)
			case ui.KeyUp:
				move(v.x, v.y-step)
			case ui.KeyDown:
				move(v.x, v.y+step)
			case ui.KeyEqual:
				zoomBy(1.1)
			case ui.KeyMinus:
				zoomBy(1 / 1.1)
			default:
				return false
			}
			return true
		})
		stage.Children(func() {
			ui.Image(p.bmp).Label("要裁剪的图片").Style(s.Position(s.Absolute),
				s.Left(offset(func() float64 { return side()/2 - at.Get().x*k() })),
				s.Top(offset(func() float64 { return side()/2 - at.Get().y*k() })),
				s.Width(px(func() float64 { return float64(p.w) * k() })),
				s.Height(px(func() float64 { return float64(p.h) * k() })))
			// The circle, ringed, and the picture outside it dimmed by its shadow.
			edge := px(func() float64 { return side() * (1 - cropCircle) / 2 })
			circle := px(func() float64 { return side() * cropCircle })
			ui.Box().Style(s.Position(s.Absolute), s.Left(edge), s.Top(edge), s.Width(circle), s.Height(circle), s.Radius(cropStage), // half its side or more: a circle
				s.BorderWidth(2), s.BorderColor(s.RGBA(255, 255, 255, .9)), s.Shadow(s.BoxShadow{Spread: cropStage, Color: s.RGBA(0, 0, 0, .5)}))
		})

		ui.Row().Style(s.Gap(6), s.Align(s.Center), s.TextColor(cText2)).Children(func() {
			iconButton(icZoomOut, "缩小", true).Disabled(func() bool { return zoom.Get() <= 1 }).OnClick(func() { zoomBy(1 / 1.25) })
			ui.Slider(zoom, 1, maxZoom).Label("缩放").Disabled(maxZoom <= 1).Style(s.Grow(1))
			iconButton(icZoomIn, "放大", true).Disabled(func() bool { return zoom.Get() >= maxZoom }).OnClick(func() { zoomBy(1.25) })
		})

		ui.Row().Style(s.Gap(8), s.Margin(4, 0, 0, 0)).Children(func() {
			button("换一张", nil, btnGhost).Disabled(saving).OnClick(u.pickAvatar)
			ui.Spacer()
			button("取消", nil, btn).OnClick(func() { u.cropping.Set(nil) })
			button(func() string {
				if saving.Get() {
					return "正在保存…"
				}
				return "使用这张头像"
			}, nil, btnPrimary).Disabled(saving).AutoFocus().OnClick(func() {
				saving.Set(true)
				crop := at.Peek().rect()
				go func() {
					jpg, err := u.ctrl.SetAvatar(p.data, crop)
					u.c.Post(func() {
						if u.cropping.Peek() == p {
							u.cropping.Set(nil)
						}
						if err != nil {
							u.errMsg.Set(err.Error())
							u.shut.Set("")
							return
						}
						u.showOwnAvatar(jpg)
					})
				}()
			})
		})
	})
}
