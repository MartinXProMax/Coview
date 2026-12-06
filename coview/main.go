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
)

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
		w := mygo.NewWindow(mygo.WindowOptions{Title: "CoView", URL: "/", Width: 880, Height: 760, MinWidth: 420, MinHeight: 520})
		ctrl.setMainWindow(w.NativeHandle())
		w.OnClose(func(*mygo.CloseEvent) { ctrl.endViewer() })
	})
	err = mygo.App.Run()
	ctrl.LeaveRoom() // never leave Sunshine or Moonlight running behind us
	if err != nil {
		log.Fatal(err)
	}
}

// webview2Download is Microsoft's Evergreen WebView2 Runtime page (the link mygo itself names).
const webview2Download = "https://go.microsoft.com/fwlink/p/?LinkId=2124703"
