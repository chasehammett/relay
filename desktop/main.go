// relay desktop app: the control panel as a native app, built with Wails on
// the system webview (WebKit on macOS and Linux, WebView2 on Windows).
//
//	cd desktop && wails build                      # macOS, Windows
//	cd desktop && wails build -tags webkit2_41     # Linux with WebKitGTK 4.1
package main

import (
	"embed"
	"log"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/menu"
	"github.com/wailsapp/wails/v2/pkg/menu/keys"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/linux"
	"github.com/wailsapp/wails/v2/pkg/options/mac"
	"github.com/wailsapp/wails/v2/pkg/options/windows"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

//go:embed all:frontend/dist
var assets embed.FS

func main() {
	app := &App{}
	err := wails.Run(&options.App{
		Title:            "relay",
		Width:            1440,
		Height:           900,
		MinWidth:         960,
		MinHeight:        620,
		BackgroundColour: &options.RGBA{R: 7, G: 8, B: 13, A: 255},
		AssetServer:      &assetserver.Options{Assets: assets},
		Menu:             appMenu(app),
		OnStartup:        app.startup,
		OnShutdown:       app.shutdown,
		Bind:             []interface{}{app},
		SingleInstanceLock: &options.SingleInstanceLock{
			UniqueId: "dev.relay.desktop",
			OnSecondInstanceLaunch: func(d options.SecondInstanceData) {
				runtime.WindowUnminimise(app.ctx)
				runtime.Show(app.ctx)
				if len(d.Args) > 0 {
					go func() { _ = app.open(d.Args[0]) }()
				}
			},
		},
		Mac: &mac.Options{
			Appearance: mac.NSAppearanceNameDarkAqua,
			About:      &mac.AboutInfo{Title: "relay", Message: "The software factory for coding agents.\nVersion " + version},
		},
		Windows: &windows.Options{Theme: windows.Dark},
		Linux:   &linux.Options{ProgramName: "relay"},
	})
	if err != nil {
		log.Fatal(err)
	}
}

func appMenu(app *App) *menu.Menu {
	m := menu.NewMenu()
	if mac := menu.AppMenu(); mac != nil {
		m.Append(mac)
	}
	file := m.AddSubmenu("File")
	file.AddText("Open Folder…", keys.CmdOrCtrl("o"), func(*menu.CallbackData) {
		go func() {
			if msg := app.ChooseFolder(); msg != "" {
				_, _ = runtime.MessageDialog(app.ctx, runtime.MessageDialogOptions{Type: runtime.ErrorDialog, Title: "Could not open the folder", Message: msg})
			}
		}()
	})
	file.AddText("Start Page", keys.Combo("h", keys.CmdOrCtrlKey, keys.ShiftKey), func(*menu.CallbackData) { go app.StartPage() })
	file.AddSeparator()
	file.AddText("Reload", keys.CmdOrCtrl("r"), func(*menu.CallbackData) { runtime.WindowReload(app.ctx) })
	m.Append(menu.EditMenu())
	if win := menu.WindowMenu(); win != nil {
		m.Append(win)
	}
	return m
}
