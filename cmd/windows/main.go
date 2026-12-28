// Command windows is the Windows tray application.
package main

import (
	"flag"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"

	"github.com/vj1024/ssh-tunnel"
	"github.com/vj1024/ssh-tunnel/engine"
	"github.com/vj1024/ssh-tunnel/internal/securestore"
	"github.com/vj1024/ssh-tunnel/internal/winshell"
)

// Version is shown in the UI and in the executable's version resource.
// scripts/build-windows.sh sets it from the VERSION file; "dev" marks a
// binary built without the script.
var Version = "dev"

func main() {
	var (
		data        string
		hidden      bool
		restartWait int
	)
	flag.StringVar(&data, "data", "", "data `directory` (default: %APPDATA%\\ssh-tunnel)")
	flag.BoolVar(&hidden, "hidden", false, "start minimized to the tray")
	flag.IntVar(&restartWait, "restart-wait", 0, "internal: wait for this process to exit, then start normally")
	flag.Parse()

	// Started by the 重启 action as: ssh-tunnel --restart-wait <pid> [arguments].
	if restartWait != 0 {
		winshell.RunRestartHelper(restartWait, winshell.AfterRestartFlag(os.Args[1:]))
		return
	}

	if data == "" {
		dir, err := os.UserConfigDir()
		fatal(err)
		data = filepath.Join(dir, "ssh-tunnel")
	}
	eng, err := engine.New(securestore.File(filepath.Join(data, "config.json")), nil)
	fatal(err)
	ui, err := sshtunnel.WebAssets()
	fatal(err)
	fatal(winshell.Run(eng, ui, winshell.Options{Version: Version, StartHidden: hidden}))
}

// fatal reports err in a dialog: a GUI application has no console.
func fatal(err error) {
	if err == nil {
		return
	}
	title, _ := windows.UTF16PtrFromString("SSH Tunnel")
	text, _ := windows.UTF16PtrFromString(err.Error())
	_, _ = windows.MessageBox(0, text, title, windows.MB_OK|windows.MB_ICONERROR)
	os.Exit(1)
}
