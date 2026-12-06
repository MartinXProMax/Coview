// CoView: share one game or video window with a room of friends over LAN or Tailscale.
// The shell (this program) runs the room and drives a patched Sunshine (host) and a
// watch-only Moonlight (viewer) as child processes.
//
// Second instance on the same PC (for testing): CoView.exe --data %APPDATA%\CoView-B
package main

import (
	"embed"
	"flag"
	"io/fs"
	"log"
	"os"
	"path/filepath"

	"github.com/egoist/mygo"

	_ "coview/locales" // the app is in Chinese: MyGo's own dialogs, menus and installer too (mygo.json, i18n)
)

//go:generate go run ./winres

//go:embed web
var web embed.FS

func main() {
	cfgDir, _ := os.UserConfigDir()
	flags := flag.NewFlagSet("coview", flag.ContinueOnError)
	dataDir := flags.String("data", filepath.Join(cfgDir, "CoView"), "folder for this instance's identity, settings and logs")
	flags.Parse(os.Args[1:])

	id, err := loadIdentity(*dataDir)
	if err != nil {
		log.Fatal(err)
	}
	ctrl := NewController(*dataDir, id)
	mygo.BindAs("CoView", ctrl)
	sub, _ := fs.Sub(web, "web")
	mygo.SetFrontend(sub)
	mygo.App.WhenReady(func() {
		if !mygo.WebViewAvailable() { // older Windows 10 without Edge: NewWindow would panic with no window shown
			go func() {
				r, _ := mygo.Dialog.Message(mygo.MessageOptions{Type: mygo.MessageError, Title: "CoView",
					Message: "这台电脑缺少 Microsoft Edge WebView2 运行库，CoView 需要它来显示界面。",
					Detail:  "装好后重新打开 CoView 即可（免费，约 2 分钟）。", Buttons: []string{"打开下载页面", "退出"}})
				if r.Button == 0 {
					mygo.Shell.OpenExternal(webview2Download)
				}
				mygo.App.Quit()
			}()
			return
		}
		// StateKey remembers where the window was; one key per data folder, so test instances keep their own
		// No system title bar: the page's header is the title bar (52 px, as --top-h), with Windows' own buttons at its right
		w := mygo.NewWindow(mygo.WindowOptions{Title: "CoView", URL: "/", Width: 1280, Height: 800, MinWidth: 420, MinHeight: 520,
			TitleBarStyle: mygo.TitleBarHidden, TitleBarHeight: 52, StateKey: "main-" + filepath.Base(*dataDir),
			// The page's --bg: what shows at the edges while a resize outruns the page, which is black without it
			BackgroundColor: "light-dark(#f3f3f5, #0b0c0f)"})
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
			if msg := ctrl.closeWarning(); msg != "" && !confirmed {
				e.PreventDefault()
				go func() {
					r, _ := mygo.Dialog.Message(mygo.MessageOptions{Parent: w, Type: mygo.MessageWarning, Title: "CoView",
						Message: msg, Detail: "确定要关闭吗？", Buttons: []string{"关闭", "取消"}, DefaultButton: 1, CancelButton: 1})
					if r.Button == 0 {
						confirmed = true // set before Close posts to the UI thread, which reads it there
						w.Close()
					}
				}()
				return
			}
			ctrl.endViewer()
		})
	})
	err = mygo.App.Run()
	ctrl.LeaveRoom() // never leave Sunshine or Moonlight running behind us
	if err != nil {
		log.Fatal(err)
	}
}

// webview2Download is Microsoft's Evergreen WebView2 Runtime page (the link mygo itself names).
const webview2Download = "https://go.microsoft.com/fwlink/p/?LinkId=2124703"
