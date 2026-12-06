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
		mygo.NewWindow(mygo.WindowOptions{Title: "CoView", URL: "/", Width: 560, Height: 720, MinWidth: 420, MinHeight: 520})
	})
	err = mygo.App.Run()
	ctrl.LeaveRoom() // never leave Sunshine or Moonlight running behind us
	if err != nil {
		log.Fatal(err)
	}
}
