package main

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"coview/voice"
)

// soundUI is the sound console (声音控制台) in the window: the background music card under the
// voice bar, the music library to choose songs from, and the mixer: how loud the shared picture,
// the music and the voice play here.
type soundUI struct {
	lvVoice, lvMusic *ui.Signal[float64] // percent, 0-200
	lvEffects        *ui.Signal[float64]
	duck             *ui.Signal[bool]
	sfxHear, sfxKeys *ui.Signal[bool]     // 播放别人的音效, and Ctrl+Alt+1-9
	sfxEdit          *ui.Signal[bool]     // the board shows how to take sounds off it
	sfxMuted         *ui.Signal[[]string] // members whose effects do not play here
	mixOpen          *ui.Signal[bool]
	library          *ui.Signal[bool]   // the library dialog is open
	songs            *ui.Signal[[]Song] // the library's songs, as last read
	songQuery        *ui.Signal[string]
	songPick         *ui.Signal[string] // the song chosen in the list, by path
	shuffle          *ui.Signal[bool]
	songBusy         *ui.Signal[bool] // a song is starting, or a folder being read
	libTab           *ui.Signal[int]  // the library's tab: 0 本地音乐, 1 音乐软件
	apps             *ui.Signal[[]AudioApp]
	appPick          *ui.Signal[string] // the program chosen in the list, by pid
}

var (
	icMusic     = lucide(`<path d="M9 18V5l12-2v13"/><circle cx="6" cy="18" r="3"/><circle cx="18" cy="16" r="3"/>`)
	icSkipBack  = lucide(`<polygon points="19 20 9 12 19 4 19 20"/><line x1="5" x2="5" y1="19" y2="5"/>`)
	icSkipFwd   = lucide(`<polygon points="5 4 15 12 5 20 5 4"/><line x1="19" x2="19" y1="5" y2="19"/>`)
	icPause     = lucide(`<rect x="14" y="4" width="4" height="16" rx="1"/><rect x="6" y="4" width="4" height="16" rx="1"/>`)
	icTriangle  = lucide(`<polygon points="6 3 20 12 6 21 6 3"/>`)
	icSquare    = lucide(`<rect width="12" height="12" x="6" y="6" rx="1.5"/>`)
	icShuffle   = lucide(`<path d="m18 14 4 4-4 4"/><path d="m18 2 4 4-4 4"/><path d="M2 18h1.973a4 4 0 0 0 3.3-1.7l5.454-8.6a4 4 0 0 1 3.3-1.7H22"/><path d="M2 6h1.972a4 4 0 0 1 3.6 2.2"/><path d="M22 18h-6.041a4 4 0 0 1-3.3-1.8l-.359-.45"/>`)
	icFolder    = lucide(`<path d="M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.69-.9L9.6 3.9A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z"/>`)
	icSearch    = lucide(`<circle cx="11" cy="11" r="8"/><path d="m21 21-4.3-4.3"/>`)
	icZap       = lucide(`<path d="M4 14a1 1 0 0 1-.78-1.63l9.9-10.2a.5.5 0 0 1 .86.46l-1.92 6.02A1 1 0 0 0 13 10h7a1 1 0 0 1 .78 1.63l-9.9 10.2a.5.5 0 0 1-.86-.46l1.92-6.02A1 1 0 0 0 11 14z"/>`)
	icPencil    = lucide(`<path d="M21.174 6.812a1 1 0 0 0-3.986-3.987L3.842 16.174a2 2 0 0 0-.5.83l-1.321 4.352a.5.5 0 0 0 .623.622l4.353-1.32a2 2 0 0 0 .83-.497z"/>`)
	icBellOff   = lucide(`<path d="M10.268 21a2 2 0 0 0 3.464 0"/><path d="M17 17H4a1 1 0 0 1-.74-1.673C4.59 13.956 6 12.499 6 8a6 6 0 0 1 .258-1.742"/><path d="m2 2 20 20"/><path d="M8.668 3.01A6 6 0 0 1 18 8c0 2.687.77 4.653 1.707 6.05"/>`)
	icListMusic = lucide(`<path d="M21 15V6"/><path d="M18.5 18a2.5 2.5 0 1 0 0-5 2.5 2.5 0 0 0 0 5Z"/><path d="M12 12H3"/><path d="M16 6H3"/><path d="M12 18H3"/>`)
	icAppWindow = lucide(`<rect x="2" y="4" width="20" height="16" rx="2"/><path d="M10 4v4"/><path d="M2 8h20"/><path d="M6 4v4"/>`)
	icVolume2   = lucide(`<path d="M11 4.702a.705.705 0 0 0-1.203-.498L6.413 7.587A1.4 1.4 0 0 1 5.416 8H3a1 1 0 0 0-1 1v6a1 1 0 0 0 1 1h2.416a1.4 1.4 0 0 1 .997.413l3.383 3.384A.705.705 0 0 0 11 19.298z"/><path d="M16 9a5 5 0 0 1 0 6"/><path d="M19.364 18.364a9 9 0 0 0 0-12.728"/>`)
)

// appsEvery is how often the programs making sound are looked at again, while the list shows.
const appsEvery = 1500 * time.Millisecond

func (u *coviewUI) initSound(p Prefs) {
	sp := p.Sound
	u.lvVoice, u.lvMusic = ui.NewSignal(float64(level(sp.Voice))), ui.NewSignal(float64(level(sp.Music)))
	u.duck, u.shuffle = ui.NewSignal(!sp.NoDuck), ui.NewSignal(sp.Shuffle)
	u.mixOpen, u.library, u.songBusy = ui.NewSignal(false), ui.NewSignal(false), ui.NewSignal(false)
	u.songs = ui.NewSignalFunc([]Song(nil), slices.Equal[[]Song])
	u.songQuery, u.songPick = ui.NewSignal(""), ui.NewSignal("")
	u.libTab, u.appPick = ui.NewSignal(0), ui.NewSignal("")
	u.apps = ui.NewSignalFunc([]AudioApp(nil), slices.Equal[[]AudioApp])
	// the levels go to the controller one after the other, the latest only, so that a slider
	// dragged fast neither waits on the prefs file nor ends at a level from before
	u.lvEffects = ui.NewSignal(float64(level(sp.Effects)))
	u.sfxHear, u.sfxKeys, u.sfxEdit = ui.NewSignal(!sp.SfxOff), ui.NewSignal(!sp.NoSfxKeys), ui.NewSignal(false)
	u.sfxMuted = ui.NewSignalFunc([]string(nil), slices.Equal[[]string])
	type soundSet struct {
		voice, music, effects  int
		duck, sfxHear, sfxKeys bool
	}
	sets := make(chan soundSet, 1)
	ui.OnCleanup(func() { close(sets) })
	go func() {
		for v := range sets {
			u.ctrl.SetSoundLevels(v.voice, v.music, v.effects, v.duck)
			u.ctrl.SetSfxPrefs(v.sfxHear, v.sfxKeys)
		}
	}()
	ui.Watch(func() soundSet {
		return soundSet{int(u.lvVoice.Get() + .5), int(u.lvMusic.Get() + .5), int(u.lvEffects.Get() + .5), u.duck.Get(), u.sfxHear.Get(), u.sfxKeys.Get()}
	}, func(v, _ soundSet) {
		select {
		case <-sets: // not taken yet: this one replaces it
		default:
		}
		sets <- v
	})
	// Ctrl+Alt+1-9, held while they play a sound of the board here
	ui.Watch(func() int {
		v := u.v.Get()
		if !v.InRoom || !v.Sound.Sfx.Can || !u.sfxKeys.Get() {
			return 0
		}
		return min(sfxKeys, len(v.Sound.Sfx.Pads))
	}, func(n, _ int) {
		for i := range sfxKeys {
			k := hkSfx(i)
			if i >= n {
				u.hotLost.Update(func(bits int) int { return bits &^ (1 << k.id) })
			}
			u.hot.want(k, i < n)
		}
	})
	ui.Watch(u.shuffle.Get, func(on, _ bool) { go u.ctrl.SetShuffle(on) })
	ui.Watch(u.library.Get, func(open, _ bool) {
		if open {
			u.songs.Set(u.ctrl.Songs())
			u.songQuery.Set("")
			if m := u.v.Peek().Sound.Music; m.App != "" && m.CanApp {
				u.libTab.Set(1)
			}
		}
	})
	// the programs making sound, looked at again and again while their list shows
	var stopApps chan struct{}
	ui.Watch(func() bool { return u.library.Get() && u.libTab.Get() == 1 && u.v.Get().Sound.Music.CanApp }, func(on, _ bool) {
		if stopApps != nil {
			close(stopApps)
			stopApps = nil
		}
		if !on {
			return
		}
		stop := make(chan struct{})
		stopApps = stop
		go func() {
			for {
				apps := u.ctrl.AudioApps()
				select {
				case <-stop:
					return
				default:
				}
				u.c.Post(func() { u.setApps(apps) })
				select {
				case <-stop:
					return
				case <-time.After(appsEvery):
				}
			}
		}()
	})
	ui.OnCleanup(func() {
		if stopApps != nil {
			close(stopApps)
		}
	})
}

// setApps shows apps as the programs making sound; with none chosen yet, or the one chosen gone,
// the first playing is.
func (u *coviewUI) setApps(apps []AudioApp) {
	u.apps.Set(apps)
	pick := u.appPick.Peek()
	if slices.ContainsFunc(apps, func(a AudioApp) bool { return itoa(a.PID) == pick }) {
		return
	}
	pick = ""
	if i := slices.IndexFunc(apps, func(a AudioApp) bool { return a.Playing }); i >= 0 {
		pick = itoa(apps[i].PID)
	}
	u.appPick.Set(pick)
}

// songTime is seconds as m:ss.
func songTime(sec float64) string {
	n := int(sec)
	return fmt.Sprintf("%d:%02d", n/60, n%60)
}

// soundSection is the room's sound in the side panel: the voice bar, then the music card, under
// a head with the mixer.
func (u *coviewUI) soundSection() {
	can := func() bool { v := u.v.Get(); return v.Voice.Can || v.Voice.On || v.Sound.Music.Can }
	any := func() bool { v := u.v.Get(); return can() || v.Voice.Note != "" || v.Sound.Sfx.Can }
	// nothing to show, nothing there: an empty column would leave the side a gap twice over
	ui.Show(any, func() { u.soundBody(can) })
}

func (u *coviewUI) soundBody(can func() bool) {
	ui.Column().Style(s.Gap(8)).Children(func() {
		ui.Row().Hidden(func() bool { return !can() }).Style(h3, s.Gap(6), s.Align(s.Center), s.Margin(0, 0, -2, 0)).Children(func() {
			ui.Text("声音").Style(s.Grow(1))
			u.mixer()
		})
		u.voiceBar()
		u.musicCard()
		u.sfxBoard()
	})
}

// mixer is the button that opens the mixer, and the mixer.
func (u *coviewUI) mixer() {
	b := iconButton(icSliders, "声音控制台：分别调节共享内容、背景音乐和语音的音量", true).
		Style(s.When(u.mixOpen, iconOn)).OnClick(func() { u.mixOpen.Set(true) })
	ui.Popover(b, u.mixOpen, func(panel ui.Element) {
		panel.Style(s.Padding(14, 16), s.Gap(14), s.Width(260), popIn).Children(func() {
			ui.Text("声音控制台").Style(s.FontSize(13.5), s.FontWeight(s.Semibold))
			fader(icMonitor, "共享内容", u.volume, 100)
			fader(icMusic, "背景音乐", u.lvMusic, 200)
			fader(icHeadphones, "语音", u.lvVoice, 200)
			ui.Show(func() bool { return u.v.Get().Sound.Sfx.Can }, func() { fader(icZap, "音效", u.lvEffects, 200) })
			rule()
			ui.Row().Style(s.Gap(10), s.Align(s.Center)).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
					ui.Text("有人说话时压低").Style(s.FontSize(13))
					ui.Text("背景音乐和共享内容自动变小，听清语音").Style(hint)
				})
				ui.Switch(u.duck, "")
			})
			ui.Show(func() bool { return u.v.Get().Sound.Sfx.Can }, func() {
				ui.Row().Style(s.Gap(10), s.Align(s.Center)).Children(func() {
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
						ui.Text("播放别人的音效").Style(s.FontSize(13))
						ui.Text("关掉后只听得到自己按的").Style(hint)
					})
					ui.Switch(u.sfxHear, "")
				})
			})
			ui.Text("只影响你听到的大小。每个人的语音音量、音效在成员列表里单独调。").Style(hint)
		})
	})
}

// fader is a level of the mixer: its icon and name, the level in percent, and its slider to max.
func fader(ic *ui.SVG, name string, v *ui.Signal[float64], max float64) {
	ui.Column().Style(s.Gap(4)).Children(func() {
		ui.Row().Style(s.Gap(6), s.TextColor(cText2)).Children(func() {
			icon(ic, 14)
			ui.Text(name).Style(s.Grow(1), s.FontSize(13), s.TextColor(cText))
			ui.Text(func() string { return itoa(int(v.Get()+.5)) + "%" }).Style(hint, tnum)
		})
		ui.Slider(v, 0, max).Label(name + "音量")
	})
}

// soundParts are the settings' 声音: the mixer's levels; and where CoView has sound, the voice's
// devices and way of talking, and the effects.
func (u *coviewUI) soundParts() []setPart {
	parts := []setPart{{id: "levels", name: "音量", body: func() {
		settingsCard(func() {
			ui.Column().Style(s.Gap(16), s.Padding(14, 0)).Children(func() {
				fader(icMonitor, "共享内容", u.volume, 100)
				if voice.Available() {
					fader(icMusic, "背景音乐", u.lvMusic, 200)
					fader(icHeadphones, "语音", u.lvVoice, 200)
					fader(icZap, "音效", u.lvEffects, 200)
				}
			})
			if voice.Available() {
				rule()
				setRow("有人说话时压低", "背景音乐和共享内容自动变小，听清语音", toggle(u.duck, "有人说话时压低"))
			}
		})
		ui.Text("和房间里的声音控制台是同一组设置。每个人的语音音量、音效在成员列表里单独调。").Style(hint, s.LineHeight(1.5), s.Margin(8, 2, 0, 2))
	}}}
	if !voice.Available() {
		return parts
	}
	parts = append(parts, u.voiceParts()...)
	return append(parts, setPart{id: "sfx", name: "音效", body: func() {
		settingsCard(func() {
			setRow("播放别人的音效", "关掉后只听得到自己按的", toggle(u.sfxHear, "播放别人的音效"))
			rule()
			setRow("Ctrl+Alt+1~9 快捷键", "按音效板上的前 9 个音效，在游戏里也能按", toggle(u.sfxKeys, "音效快捷键"))
		})
		ui.Text(func() string { return u.sfxKeysLost() + " 被别的程序占用了，用不了" }).Hidden(func() bool { return u.sfxKeysLost() == "" }).
			Style(hint, s.TextColor(cWarnText), s.Margin(8, 2, 0, 2))
	}})
}

// musicCard is the room's background music: what plays and who plays it; our transport while it
// is ours; and the way to the library.
func (u *coviewUI) musicCard() {
	mv := func() MusicView { return u.v.Get().Sound.Music }
	playing := func() bool { return mv().Title != "" || mv().Mine }
	ui.Show(func() bool { return mv().Can }, func() {
		ui.Column().Style(s.Gap(10), s.Padding(10, 10, 10, 12), s.Radius(10), s.Background(cSurface), s.BorderWidth(1), s.BorderColor(cLine)).Children(func() {
			ui.Row().Style(s.Gap(10), s.Align(s.Center)).Children(func() {
				ui.Box().Style(s.Width(32), s.Height(32), s.Radius(8), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), ui.Animate(quick),
					s.Background(func() s.Color {
						if playing() {
							return cAccentTint
						}
						return cSurface2
					}), s.TextColor(func() s.Color {
						if playing() {
							return cAccent
						}
						return cText3
					})).Children(func() { icon(icMusic, 16) })
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
					ui.Text(func() string {
						if !playing() {
							return "背景音乐"
						}
						return mv().Title
					}).Style(ellips, s.FontSize(13), s.FontWeight(s.Medium)).ContentTransition(swap)
					ui.Text(func() string {
						m := mv()
						switch {
						case m.Mine && m.App != "":
							return "你在放「" + m.App + "」的声音"
						case m.Mine && m.Paused:
							return "你暂停了"
						case m.Mine && m.Len > 0:
							return "你在放 · " + songTime(m.Pos) + " / " + songTime(m.Len)
						case m.Mine:
							return "你在放给大家听"
						case m.Title != "":
							return m.DJ + " 在放"
						case m.CanApp:
							return "选一首歌，或者放音乐软件的声音"
						}
						return "选一首歌放给大家听"
					}).Style(ellips, hint, tnum)
				})
				ui.Show(func() bool { return mv().Mine && mv().App != "" }, func() {
					iconButton(icSquare, "停止播放", true).Style(s.Hover(s.TextColor(cDanger))).OnClick(func() { u.act(u.ctrl.StopMusic) })
				})
				iconButton(icListMusic, "音乐库：选歌", true).OnClick(func() { u.library.Set(true) })
			})
			ui.Show(func() bool { return mv().Mine && mv().Len > 0 }, func() {
				// the played part is a clip of a full bar, gliding linearly over the half second to the
				// next reading, so it runs on rather than stepping (and lays nothing out)
				ui.Box().Style(s.Height(3), s.Radius(2), s.Background(cSurface3), s.Overflow(s.Clip)).Children(func() {
					ui.Box().Style(s.Height(3), s.Width(s.Fill), s.Background(cAccent),
						ui.Animate(&ui.Transition{ClipInset: true, Animation: ui.Animation{Duration: 500 * time.Millisecond, Ease: ui.Linear}}),
						s.ClipInset(func() s.Inset {
							m := mv()
							return s.Inset{Right: 100 - float32(100*min(1, m.Pos/max(m.Len, 1))), Percent: true}
						}))
				})
			})
			// our transport for the library's songs; a program's are chosen, paused and skipped in the
			// program itself, so only its stop shows, up beside the library
			ui.Show(func() bool { return mv().Mine && mv().App == "" }, func() {
				ui.Row().Style(s.Gap(2), s.Justify(s.Center)).Children(func() {
					iconButton(icSkipBack, "上一首", true).OnClick(func() { go u.ctrl.SkipSong(-1) })
					ui.ButtonBase().Label(func() string {
						if mv().Paused {
							return "继续"
						}
						return "暂停"
					}).Tooltip(func() string {
						if mv().Paused {
							return "继续"
						}
						return "暂停"
					}).Style(iconBtnS).OnClick(func() {
						paused := !u.v.Peek().Sound.Music.Paused
						u.do(func() { u.ctrl.PauseMusic(paused) })
					}).Children(func() {
						ui.Icon(func() *ui.SVG {
							if mv().Paused {
								return icTriangle
							}
							return icPause
						}).Style(s.Width(16), s.Height(16)).ContentTransition(swap)
					})
					iconButton(icSkipFwd, "下一首", true).OnClick(func() { go u.ctrl.SkipSong(1) })
					iconButton(icSquare, "停止播放", true).Style(s.Hover(s.TextColor(cDanger))).OnClick(func() { u.act(u.ctrl.StopMusic) })
				})
			})
			ui.Show(func() bool { m := mv(); return !m.Mine && m.Title != "" && u.v.Get().IsOwner }, func() {
				button("停止 TA 的音乐", icSquare, btnGhost, s.Height(30), s.FontSize(13)).OnClick(func() { u.act(u.ctrl.StopMusic) })
			})
			ui.Show(func() bool { return mv().Note != "" }, func() {
				ui.Text(func() string { return mv().Note }).Style(hint, s.TextColor(cWarnText))
			})
		})
	})
}

// libraryDialog is the music library: the songs of the folder chosen, to play one to the room;
// and where Windows can record one program, the programs making sound, to play one's instead.
func (u *coviewUI) libraryDialog() {
	shown := ui.NewMemoFunc(func() []Song {
		q := strings.ToLower(strings.TrimSpace(u.songQuery.Get()))
		var out []Song
		for _, s := range u.songs.Get() {
			if q == "" || strings.Contains(strings.ToLower(s.Title), q) {
				out = append(out, s)
			}
		}
		return out
	}, slices.Equal[[]Song])
	index := func(path string) int {
		return slices.IndexFunc(u.songs.Peek(), func(s Song) bool { return s.Path == path })
	}
	// start runs play, a song or a program starting, and closes the library once it does
	start := func(play func() error) {
		if u.songBusy.Peek() {
			return
		}
		u.songBusy.Set(true)
		u.act(func() error {
			defer u.c.Post(func() { u.songBusy.Set(false) })
			err := play()
			if err == nil {
				u.c.Post(func() { u.library.Set(false) })
			}
			return err
		})
	}
	play := func(i int) {
		if i >= 0 {
			start(func() error { return u.ctrl.PlaySong(i) })
		}
	}
	playApp := func(key string) {
		apps := u.apps.Peek()
		if i := slices.IndexFunc(apps, func(a AudioApp) bool { return itoa(a.PID) == key }); i >= 0 {
			a := apps[i]
			start(func() error { return u.ctrl.PlayApp(a.PID, a.Name) })
		}
	}
	appTab := func() bool { return u.libTab.Get() == 1 && u.v.Get().Sound.Music.CanApp }
	u.modal(u.library, "音乐库", 520, func(ui.Element) {
		dialogHead(icMusic, toneAccent, "音乐库", func() string {
			if appTab() {
				return "放正在出声的软件给大家听：网易云音乐、QQ 音乐、Spotify、浏览器都行"
			}
			if lib := u.v.Get().Sound.Music.Library; lib != "" {
				return lib
			}
			return "选一个放歌的文件夹，里面的 mp3、flac、ogg、m4a、wav 都能放给大家听"
		}, func() { u.library.Set(false) })
		dialogBody(func() {
			ui.Show(func() bool { return u.v.Get().Sound.Music.CanApp }, func() {
				segmented(u.libTab, "音源", "本地音乐", "音乐软件")
			})
			ui.Show(func() bool { return !appTab() && len(u.songs.Get()) > 0 }, func() {
				ui.Row().Style(field, s.Gap(8), s.Align(s.Center), s.Padding(0, 10)).Children(func() {
					ui.Box().Style(s.TextColor(cText3)).Children(func() { icon(icSearch, 15) })
					ui.TextInput(u.songQuery).Placeholder(func() string { return "在 " + itoa(len(u.songs.Get())) + " 首歌里找" }).
						Label("找歌").Style(s.Grow(1), s.Height(36), s.Background(s.Transparent), s.BorderWidth(0))
				})
				ui.List(shown, func(s Song) string { return s.Path }, func(song Song, r ui.ListRow) {
					ui.Row().Style(s.Gap(10), s.Align(s.Center), s.Padding(0, 8), s.Height(34)).Children(func() {
						ui.Box().Style(s.TextColor(cText3)).Children(func() { icon(icMusic, 14) })
						ui.Text(song.Title).Style(ellips, s.Grow(1), s.FontSize(13))
					})
				}).Select(u.songPick).RowLabel(func(s Song) string { return s.Title }).
					OnActivate(func(song Song) { play(index(song.Path)) }).
					Style(s.Height(300), s.Radius(8), s.BorderWidth(1), s.BorderColor(cLine))
				ui.Text("选一首放给大家听（双击也行），放完接着放下一首。").Style(hint)
			})
			ui.Show(appTab, func() { u.appList(playApp) })
		})
		dialogFoot(func() {
			ui.Show(func() bool { return !appTab() }, func() {
				button(func() string {
					if len(u.songs.Get()) == 0 {
						return "选择文件夹…"
					}
					return "换文件夹…"
				}, icFolder, btn).Disabled(u.songBusy.Get).OnClick(u.pickLibrary)
			})
		}, func() {
			ui.Show(func() bool { return !appTab() }, func() {
				ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Margin(0, 8, 0, 0)).Children(func() {
					ui.Box().Style(s.TextColor(cText3)).Children(func() { icon(icShuffle, 15) })
					ui.Text("随机").Style(muted)
					ui.Switch(u.shuffle, "")
				})
			})
			button(func() string {
				if u.songBusy.Get() {
					return "正在连接…"
				}
				return "放给大家听"
			}, icTriangle, btnPrimary).Disabled(func() bool {
				if appTab() {
					return u.appPick.Get() == "" || u.songBusy.Get()
				}
				return u.songPick.Get() == "" || u.songBusy.Get()
			}).OnClick(func() {
				if appTab() {
					playApp(u.appPick.Peek())
				} else {
					play(index(u.songPick.Peek()))
				}
			})
		})
	})
}

// appList is the programs making sound, to play one's to the room.
func (u *coviewUI) appList(play func(key string)) {
	ui.Show(func() bool { return len(u.apps.Get()) > 0 }, func() {
		ui.List(u.apps.Get, func(a AudioApp) string { return itoa(a.PID) }, func(a AudioApp, r ui.ListRow) {
			ui.Row().Style(s.Gap(10), s.Align(s.Center), s.Padding(0, 10), s.Height(46)).Children(func() {
				ui.Box().Style(s.Width(28), s.Height(28), s.Radius(7), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center),
					s.Background(cSurface2), s.TextColor(cText3), s.When(func() bool { return a.Playing }, s.Background(cAccentTint), s.TextColor(cAccent))).
					Children(func() {
						if a.Playing {
							icon(icVolume2, 15)
						} else {
							icon(icAppWindow, 15)
						}
					})
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
					ui.Text(a.Name).Style(ellips, s.FontSize(13), s.FontWeight(s.Medium))
					sub := "现在没有声音"
					switch {
					case a.Title != "":
						sub = a.Title
					case a.Playing:
						sub = "正在出声"
					}
					ui.Text(sub).Style(ellips, hint)
				})
			})
		}).Select(u.appPick).RowLabel(func(a AudioApp) string { return a.Name }).
			OnActivate(func(a AudioApp) { play(itoa(a.PID)) }).
			Style(s.Height(300), s.Radius(8), s.BorderWidth(1), s.BorderColor(cLine))
		ui.Text("它的声音会原样放给大家听，别的声音不会。切歌、暂停在那个软件里操作。").Style(hint, s.LineHeight(1.5))
	})
	ui.Show(func() bool { return len(u.apps.Get()) == 0 }, func() {
		ui.Column().Style(s.Height(300), s.Gap(8), s.Align(s.Center), s.Justify(s.Center), s.Radius(8), s.BorderWidth(1), s.BorderColor(cLine)).Children(func() {
			ui.Box().Style(s.TextColor(cText3)).Children(func() { icon(icVolume2, 28) })
			ui.Text("没有找到正在出声的软件").Style(s.FontSize(13), s.FontWeight(s.Medium))
			ui.Text("先在音乐软件里放一首歌，它就会出现在这里").Style(hint)
		})
	})
}

// pickLibrary asks for the music folder, and reads its songs.
func (u *coviewUI) pickLibrary() {
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: u.win, Title: "选择放歌的文件夹", Directory: true})
		if err != nil || len(paths) == 0 {
			return
		}
		u.c.Post(func() { u.songBusy.Set(true) })
		err = u.ctrl.SetMusicLibrary(paths[0])
		songs := u.ctrl.Songs()
		u.c.Post(func() {
			u.songBusy.Set(false)
			u.songs.Set(songs)
			if err != nil {
				u.errMsg.Set(err.Error())
			}
			u.refresh()
		})
	}()
}

// sfxBoard is the effects board: a sound a press, for everyone in the room; and, while editing,
// the way to add sounds and take them off.
func (u *coviewUI) sfxBoard() {
	sv := func() SfxView { return u.v.Get().Sound.Sfx }
	ui.Show(func() bool { return sv().Can }, func() {
		ui.Column().Style(s.Gap(8), s.Padding(10, 10, 10, 12), s.Radius(10), s.Background(cSurface), s.BorderWidth(1), s.BorderColor(cLine)).Children(func() {
			ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Box().Style(s.TextColor(cText3)).Children(func() { icon(icZap, 15) })
				ui.Text("音效板").Style(s.Grow(1), s.FontSize(13), s.FontWeight(s.Medium))
				ui.Text(func() string { return sv().Last }).Hidden(func() bool { return sv().Last == "" }).Style(ellips, hint)
				ui.ButtonBase().Label(func() string {
					if u.sfxEdit.Get() {
						return "完成"
					}
					return "编辑音效板"
				}).Tooltip(func() string {
					if u.sfxEdit.Get() {
						return "完成"
					}
					return "编辑音效板：添加、删除音效"
				}).Style(iconBtnS, s.When(u.sfxEdit, iconOn)).OnClick(func() { u.sfxEdit.Update(func(b bool) bool { return !b }) }).
					Children(func() {
						ui.Icon(func() *ui.SVG {
							if u.sfxEdit.Get() {
								return icCheck
							}
							return icPencil
						}).Style(s.Width(15), s.Height(15)).ContentTransition(swap)
					})
			})
			// the pads, three to a row, made anew when the board or its mode changes
			ui.DynamicOn(func() string {
				var b strings.Builder
				for _, p := range sv().Pads {
					b.WriteString(p.Name + "\x00" + p.Hash + "\x00")
				}
				fmt.Fprint(&b, u.sfxEdit.Get())
				return b.String()
			}, func(string) {
				pads, edit := u.v.Peek().Sound.Sfx.Pads, u.sfxEdit.Peek()
				cells := len(pads)
				if edit {
					cells++ // 添加
				}
				ui.Column().Style(s.Gap(6)).Children(func() {
					for r := 0; r < cells; r += 3 {
						ui.Row().Style(s.Gap(6)).Children(func() {
							for i := r; i < r+3; i++ {
								switch {
								case i < len(pads):
									u.pad(i, pads[i], edit)
								case i == len(pads) && edit:
									button("添加", icPlus, btnGhost, s.Grow(1), s.Basis(0), s.MinWidth(0), s.Height(34), s.Padding(0, 6), s.FontSize(13),
										s.BorderColor(cLine2), s.BorderStyle(s.Dashed)).Tooltip("添加音效：mp3、wav、ogg 等，每个 10 秒以内").OnClick(u.pickPads)
								default: // as wide as a pad
									ui.Box().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Padding(0, 6), s.BorderWidth(1), s.BorderColor(s.Transparent))
								}
							}
						})
					}
				})
			})
			ui.Show(u.sfxEdit.Get, func() {
				ui.Column().Style(s.Gap(8), unfold).Children(func() {
					ui.Row().Style(s.Gap(10), s.Align(s.Center)).Children(func() {
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
							ui.Text("Ctrl+Alt+1~9 快捷键").Style(s.FontSize(13))
							ui.Text("按前 9 个音效，在游戏里也能按").Style(hint)
						})
						ui.Switch(u.sfxKeys, "")
					})
					button("恢复默认音效", icRefresh, btnGhost, s.Height(30), s.FontSize(13)).OnClick(func() { u.do(u.ctrl.ResetPads) })
				})
			})
			ui.Show(func() bool { return !u.sfxEdit.Get() && sv().Keys && len(sv().Pads) > 0 }, func() {
				ui.Text(func() string {
					if lost := u.sfxKeysLost(); lost != "" {
						return lost + " 被别的程序占用了，用不了"
					}
					return "大家都听得到。Ctrl+Alt+1~9 按前 9 个，在游戏里也能按。"
				}).Style(hint, s.LineHeight(1.5), s.TextColor(func() s.Color {
					if u.sfxKeysLost() != "" {
						return cWarnText
					}
					return cText3
				}))
			})
		})
	})
}

// sfxKeysLost names the Ctrl+Alt+digit keys another program holds, "" for none.
func (u *coviewUI) sfxKeysLost() string {
	var lost []string
	for i := range sfxKeys {
		if k := hkSfx(i); u.hotkeyLost(k) {
			lost = append(lost, k.name)
		}
	}
	return strings.Join(lost, "、")
}

// pad is sound i of the board: a press plays it; while editing, it has an × to take it off.
func (u *coviewUI) pad(i int, p Pad, edit bool) {
	tip := p.Name
	if i < sfxKeys && !edit {
		tip += "（" + hkSfx(i).name + "）"
	}
	b := ui.ButtonBase().Label(p.Name).Tooltip(tip).Style(btn, s.Grow(1), s.Basis(0), s.MinWidth(0), s.Height(34), s.Padding(0, 6), s.Gap(4), s.FontSize(13),
		s.Pressed(s.Scale(.96), s.Background(cAccentTint), s.TextColor(cAccent)))
	b.Children(func() {
		ui.Text(p.Name).Style(ellips)
		if edit {
			ui.Box().Style(s.TextColor(cText3), s.NoShrink(true)).Children(func() { icon(icX, 13) })
		}
	})
	if edit {
		b.Label("删除 " + p.Name).OnClick(func() { u.do(func() { u.ctrl.RemovePad(i) }) })
		return
	}
	b.OnClick(func() { u.act(func() error { return u.ctrl.PlayPad(i) }) })
}

// pickPads asks for sound files to add to the board.
func (u *coviewUI) pickPads() {
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: u.win, Title: "选择音效", Multiple: true,
			Filters: []mygo.FileFilter{{Name: "声音", Extensions: slices.Clone(musicExts)}}})
		if err != nil || len(paths) == 0 {
			return
		}
		u.act(func() error { return u.ctrl.AddPads(paths) })
	}()
}

// sfxMuteButton turns member m's effects off here, or on again: it shows while they are off.
func (u *coviewUI) sfxMuteButton(m Member, revealed s.Attr) {
	muted := func() bool { return slices.Contains(u.sfxMuted.Get(), m.ID) }
	ui.ButtonBase().Label(func() string {
		if muted() {
			return "已屏蔽 " + m.Name + " 的音效，点一下恢复"
		}
		return "屏蔽 " + m.Name + " 的音效"
	}).Tooltip(func() string {
		if muted() {
			return "已屏蔽 " + m.Name + " 的音效，点一下恢复"
		}
		return "屏蔽 " + m.Name + " 的音效"
	}).Style(iconBtnS, s.Dynamic(func() s.Attr {
		if muted() {
			return s.Of(s.TextColor(cDanger))
		}
		return revealed
	})).OnClick(func() {
		on := !slices.Contains(u.sfxMuted.Peek(), m.ID)
		u.sfxMuted.Update(func(ids []string) []string {
			ids = slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return id == m.ID })
			if on {
				ids = append(ids, m.ID)
			}
			return ids
		})
		go u.ctrl.SetSfxMuted(m.ID, on)
	}).Children(func() { icon(icBellOff, 16) })
}
