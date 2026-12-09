// CoView: share one game or video window with a room of friends over LAN or Tailscale.
// The shell (this program) runs the room and drives a patched Sunshine (host) and a
// watch-only Moonlight (viewer) as child processes.
//
// Second instance on the same PC (for testing): CoView.exe --data %APPDATA%\CoView-B
package main

import (
	"flag"
	"log"
	"os"
	"path/filepath"
	"runtime/debug"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	_ "coview/locales" // the app is in Chinese: MyGo's own dialogs, menus and installer too (mygo.json, i18n)
)

//go:generate go run ./winres

func main() {
	cfgDir, _ := os.UserConfigDir()
	flags := flag.NewFlagSet("coview", flag.ContinueOnError)
	dataDir := flags.String("data", filepath.Join(cfgDir, "CoView"), "folder for this instance's identity, settings and logs")
	flags.Parse(os.Args[1:])

	id, err := loadIdentity(*dataDir)
	if err != nil {
		log.Fatal(err)
	}
	// A crash ends a windowed program without a word: what it was goes to crash.log in the data folder
	if f, err := os.OpenFile(filepath.Join(*dataDir, "crash.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
		debug.SetCrashOutput(f, debug.CrashOptions{})
		f.Close() // SetCrashOutput keeps its own copy
	}
	ctrl := NewController(*dataDir, id)
	mygo.Theme.SetSource(mygo.ThemeSource(ctrl.savedPrefs().Theme)) // 设置 › 外观, before the window shows
	mygo.App.WhenReady(func() {
		ov := newOverlayState(ctrl.savedPrefs()) // the settings of the bullet comments and the pen, which both windows show
		u := &coviewUI{ctrl: ctrl, ov: ov}
		// StateKey remembers where the window was; one key per data folder, so test instances keep their own
		// No system title bar: the view's header is the title bar (52 px), with Windows' own buttons at its right
		w := mygo.NewWindow(mygo.WindowOptions{Title: "CoView", Width: 1280, Height: 800, MinWidth: 420, MinHeight: 520,
			TitleBarStyle: mygo.TitleBarHidden, TitleBarHeight: 52, StateKey: "main-" + filepath.Base(*dataDir),
			// cBg: what shows at the edges while a resize outruns the view
			BackgroundColor: "light-dark(#f3f3f5, #0b0c0f)", Content: ui.View(u.view)})
		u.win = w
		// the bullet comments and the pen over the picture, see ui_overlay.go
		u.ovWin = ctrl.openOverlay(w, ov)
		w.OnLeaveFullScreen(func() { u.c.Post(func() { u.setFull(false) }) }) // Esc or Windows left full screen
		ctrl.setMainWindow(w.NativeHandle(), func(msg string) {
			if w.IsFocused() {
				return
			}
			w.FlashFrame(true) // until the user brings CoView to the front
			if mygo.NotificationsSupported() {
				n := mygo.NewNotification(mygo.NotificationOptions{Title: "CoView", Body: msg})
				n.OnClick(func() {
					if w.IsMinimized() {
						w.Restore()
					}
					w.Focus()
				})
				n.Show()
			}
		})
		confirmed := false
		w.OnClose(func(e *mygo.CloseEvent) {
			if ask := ctrl.closeWarning(); ask != nil && !confirmed {
				e.PreventDefault()
				if w.IsMinimized() { // closed from the taskbar: the question shows in the window
					w.Restore()
				}
				w.Focus()
				u.askClose(*ask, func() {
					confirmed = true // set before Close posts to the UI thread, which reads it there
					go w.Close()
				})
				return
			}
			ctrl.endViewer()
		})
	})
	err = mygo.App.Run()
	ctrl.LeaveRoom()  // never leave Sunshine or Moonlight running behind us
	ctrl.WaitClosed() // the owner's members hear the room closed, and leave it at once
	if err != nil {
		log.Fatal(err)
	}
}
