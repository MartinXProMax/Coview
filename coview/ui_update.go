package main

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

// CoView updates itself with MyGo's updater: signed releases, as mygo.json's updates says. Our own
// dialog rather than MyGo's update window, as installing replaces host\ and viewer\, which Windows
// refuses while Sunshine or Moonlight runs from them: the dialog leaves the room first.
type updateUI struct {
	update     *ui.Signal[*mygo.Update] // a newer version, nil for none
	updateOn   *ui.Signal[bool]         // the update dialog is open
	installing *ui.Signal[bool]
	progress   *ui.Signal[float64] // of the download, 0-1; negative before it starts
	checking   *ui.Signal[bool]    // a check the user asked for
	updateMsg  *ui.Signal[string]  // how that check or the install went
	denied     *ui.Signal[bool]    // Windows refused to replace CoView's files: the installer may still manage
}

// releasesURL has the installers, for when CoView cannot replace its own files.
const releasesURL = "https://github.com/MartinXProMax/Coview/releases/latest"

// sourceURL is CoView's source, with the modified Sunshine and Moonlight as submodules.
const sourceURL = "https://github.com/MartinXProMax/Coview"

func (u *coviewUI) initUpdates() {
	u.update = ui.NewSignal[*mygo.Update](nil)
	u.updateOn, u.installing, u.checking, u.denied = ui.NewSignal(false), ui.NewSignal(false), ui.NewSignal(false), ui.NewSignal(false)
	u.progress, u.updateMsg = ui.NewSignal(-1.0), ui.NewSignal("")
	if !mygo.Updater.Enabled() {
		return // a plain go build, as in development and tests
	}
	stop := make(chan struct{})
	ui.OnCleanup(func() { close(stop) })
	go func() {
		wait := 10 * time.Second // not while the window is still opening
		for {
			select {
			case <-stop:
				return
			case <-time.After(wait):
			}
			u.checkUpdate(false)
			wait = 24 * time.Hour
		}
	}()
}

// checkUpdate looks for a newer version; asked says the user clicked 检查更新, who then hears the outcome.
// Main thread when asked.
func (u *coviewUI) checkUpdate(asked bool) {
	if asked {
		u.checking.Set(true)
		u.updateMsg.Set("")
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		up, err := mygo.Updater.Check(ctx)
		u.c.Post(func() {
			u.checking.Set(false)
			switch {
			case up != nil:
				u.update.Set(up)
				u.updateMsg.Set("")
				u.updateOn.Set(asked)
			case !asked:
			case errors.Is(err, mygo.ErrUpdatesDisabled):
				u.updateMsg.Set("这份 CoView 不能自己更新：只有用安装包装的才能。")
			case err != nil:
				u.updateMsg.Set("检查失败：" + err.Error())
			default:
				u.updateMsg.Set("已经是最新版本")
			}
		})
	}()
}

func (u *coviewUI) installUpdate() {
	up := u.update.Peek()
	if up == nil || u.installing.Peek() {
		return
	}
	u.installing.Set(true)
	u.progress.Set(-1)
	u.updateMsg.Set("")
	go func() {
		u.ctrl.LeaveRoom() // stops Sunshine and Moonlight, and waits for them to exit
		u.ctrl.WaitClosed()
		err := up.Install(context.Background(), func(done, total int64) {
			if total > 0 {
				u.c.Post(func() { u.progress.Set(float64(done) / float64(total)) })
			}
		})
		u.c.Post(func() {
			if err != nil {
				u.installFailed(err)
				return
			}
			mygo.App.Relaunch(os.Args[1:]...) // keeps --data
		})
	}()
}

// installFailed says why an update did not install; the updater put the old files back.
func (u *coviewUI) installFailed(err error) {
	u.installing.Set(false)
	u.denied.Set(errors.Is(err, fs.ErrPermission))
	msg := "更新失败，CoView 还是原来的版本：" + err.Error()
	if u.denied.Peek() {
		// The updater renames the files aside, which needs more than the installer's overwriting: a folder
		// whose rights stop at writing, or an antivirus that guards .exe files, refuses it.
		exe, _ := os.Executable()
		msg = "更新失败，CoView 还是原来的版本。Windows 不让 CoView 替换 " + filepath.Dir(exe) +
			" 里的文件，可能是这个文件夹的权限不够，或者杀毒软件拦住了。可以下载新版安装包，装在原来的位置上。"
	}
	u.updateMsg.Set(msg)
	u.updateOn.Set(true)
}

func appVersion() string { return firstNonEmpty(mygo.App.Version(), "开发版") }

// versionLess reports whether CoView version a is older than b. "" (before 0.2.3, or a dev build) is older than any.
func versionLess(a, b string) bool {
	if a == "" || b == "" {
		return a == "" && b != ""
	}
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := range max(len(as), len(bs)) {
		var x, y int
		if i < len(as) {
			x, _ = strconv.Atoi(as[i])
		}
		if i < len(bs) {
			y, _ = strconv.Atoi(bs[i])
		}
		if x != y {
			return x < y
		}
	}
	return false
}

// newestIn is the newest CoView version among the room's members.
func newestIn(r *RoomState) string {
	newest := ""
	if r != nil {
		for _, m := range r.Members {
			if versionLess(newest, m.Version) {
				newest = m.Version
			}
		}
	}
	return newest
}

// versionNotice asks to update while someone in the room runs a newer CoView than this one.
func (u *coviewUI) versionNotice() {
	newer := func() string {
		if n := newestIn(u.v.Get().Room); versionLess(mygo.App.Version(), n) {
			return n
		}
		return ""
	}
	ui.Show(func() bool { return newer() != "" }, func() {
		ui.Column().Style(s.Gap(10), s.Padding(12, 14), s.Radius(12), s.FontSize(13), s.Background(cWarnTint), s.TextColor(cWarnText),
			s.BorderWidth(1), s.BorderColor(cWarnLine)).Children(func() {
			ui.Text(func() string {
				return "房间里有人用的是 CoView " + newer() + "，你的是 " + appVersion() + "。大家版本一致时最稳，建议更新。"
			})
			button("更新 CoView", nil, btn, s.Height(32), s.FontSize(13), s.Width(s.Fill)).OnClick(func() {
				switch {
				case !mygo.Updater.Enabled(): // a portable copy or a dev build: only a new download updates it
					go mygo.Shell.OpenExternal(releasesURL)
				case u.update.Peek() != nil:
					u.updateOn.Set(true)
				default:
					u.checkUpdate(true)
				}
			})
		})
	})
}

// updatePill is the header's 有新版本, once a check found one.
func (u *coviewUI) updatePill(small func() bool) {
	ui.Show(func() bool { return u.update.Get() != nil }, func() {
		label := func() string {
			if u.installing.Get() {
				return "正在更新"
			}
			return "有新版本"
		}
		ui.ButtonBase().Label(label).Style(btnGhost, s.Height(32), s.Padding(0, 10), s.When(small, s.Width(32), s.Padding(0)),
			s.Background(cAccentTint), s.TextColor(cAccent), s.Hover(s.Background(cAccentTint2), s.TextColor(cAccent))).
			OnClick(func() { u.updateOn.Set(true) }).Children(func() {
			icon(icDownload, 16)
			ui.Text(label).Hidden(small)
		})
	})
}

func (u *coviewUI) updateDialog() {
	u.modal(u.updateOn, "更新 CoView", 480, func(ui.Element) {
		up := u.update.Peek()
		if up == nil {
			return
		}
		dialogHead(icDownload, toneAccent, "CoView "+up.Version+" 可以更新了", "你现在用的是 "+appVersion()+"，更新后会自动重新打开。", nil)
		dialogBody(func() {
			if up.Notes != "" {
				ui.ScrollView().Style(s.MaxHeight(240), s.Padding(10, 14), s.Radius(10), s.Background(cSurface2), s.BorderWidth(1), s.BorderColor(cLine), s.FontSize(13)).Children(func() {
					markdown.View(up.Notes, nil)
				})
			}
			ui.Show(func() bool { return u.v.Get().InRoom && !u.installing.Get() }, func() {
				callout(icAlert, cWarnTint, cWarnText, cWarnLine, "更新前会先离开房间，正在进行的共享和观看会停止。")
			})
			ui.Show(u.installing, func() {
				ui.Column().Style(s.Gap(6)).Children(func() {
					ui.ProgressBar(u.progress.Get).Label("下载更新").Style(s.Height(6), s.Radius(3))
					ui.Text(func() string {
						if p := u.progress.Get(); p >= 0 {
							return "正在下载… " + itoa(int(p*100)) + "%"
						}
						return "正在停止共享和观看…"
					}).Style(hint)
				})
			})
			ui.Show(func() bool { return u.updateMsg.Get() != "" }, func() {
				callout(icAlert, cDangerTint, cDanger, cDangerLine, u.updateMsg.Get)
			})
		})
		dialogFoot(nil, func() {
			button("以后再说", nil, btn).Hidden(u.installing).OnClick(func() { u.updateOn.Set(false) })
			ui.Show(func() bool { return u.denied.Get() && !u.installing.Get() }, func() {
				button("下载安装包", icDownload, btn).OnClick(func() { go mygo.Shell.OpenExternal(releasesURL) })
			})
			button(func() string {
				if u.v.Get().InRoom {
					return "离开房间并更新"
				}
				return "更新并重启"
			}, nil, btnPrimary).Disabled(u.installing).OnClick(u.installUpdate)
		})
	})
}

// callout is a line of note in a box of its color, as a dialog's warning: text is a string or a func() string.
func callout[T ui.StringValue](ic *ui.SVG, bg, fg, line s.Color, text T) {
	ui.Row().Style(s.Align(s.Start), s.Gap(8), s.Padding(9, 12), s.Radius(10), s.FontSize(13), s.Background(bg), s.TextColor(fg),
		s.BorderWidth(1), s.BorderColor(line)).Children(func() {
		icon(ic, 16).Style(s.Margin(1, 0, 0, 0))
		ui.Text(text).Style(s.Grow(1), s.MinWidth(0))
	})
}

// aboutRows are 设置's 关于: the version, and checking for a newer one.
func (u *coviewUI) aboutRows() {
	section(icInfo, "关于", nil, func() {
		u.aboutBody()
	})
}

func (u *coviewUI) aboutBody() {
	ui.Row().Style(s.Gap(12), s.Padding(12, 0)).Children(func() {
		ui.Box().Style(s.Width(36), s.Height(36), s.NoShrink(true), s.Radius(10), s.Align(s.Center), s.Justify(s.Center),
			s.Background(cSurface2), s.BorderWidth(1), s.BorderColor(cLine)).Children(func() { brand(22) })
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Text("CoView " + appVersion()).Style(s.FontWeight(s.Medium))
			ui.Text(func() string {
				switch {
				case u.checking.Get():
					return "正在检查…"
				case u.update.Get() != nil:
					return "有新版本 " + u.update.Get().Version
				case !mygo.Updater.Enabled():
					return "这份 CoView 不能自己更新：只有用安装包装的才能。"
				}
				return firstNonEmpty(u.updateMsg.Get(), "每天自动检查一次更新")
			}).Style(hint)
		})
		ui.Show(u.checking, func() { ui.Spinner().Style(s.Width(16), s.Height(16)) }, func() {
			button("检查更新", nil, btn, s.Height(32), s.FontSize(13)).OnClick(func() {
				if u.update.Peek() != nil {
					u.updateOn.Set(true)
					return
				}
				u.checkUpdate(true)
			})
		})
	})
	rule()
	// GPL-3.0's "Appropriate Legal Notices": the license, no warranty, and where the source is.
	ui.Row().Style(s.Justify(s.SpaceBetween), s.Gap(12), s.Padding(12, 0)).Children(func() {
		ui.Text("CoView 是自由软件，以 GPL-3.0 发布，不提供任何担保。共享端改自 Sunshine，观看端改自 Moonlight。").Style(hint, s.LineHeight(1.5), s.MinWidth(0), s.Shrink(1))
		button("源代码", nil, btn, s.Height(32), s.FontSize(13), s.NoShrink(true)).OnClick(func() { go mygo.Shell.OpenExternal(sourceURL) })
	})
}
