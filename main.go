package main

import (
	"embed"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/windows"

	"github.com/va3mw/SliceLink/internal/config"
	"github.com/va3mw/SliceLink/internal/logx"
	"github.com/va3mw/SliceLink/internal/report"
)

//go:embed all:frontend/dist
var assets embed.FS

const version = "0.4.6"

// appID identifies the app when signing in; build.sh sets it.
var appID string

// waitPIDFlag is passed to a copy restarted by an update, so it waits for the
// previous one to exit before starting.
const waitPIDFlag = "-wait-pid"

// captureFlag records every radio command in the log, for fault finding.
const captureFlag = "-capture"

func main() {
	if len(os.Args) > 1 && os.Args[1] == elevatedInstallFlag {
		os.Exit(runElevatedInstall(os.Args[2:]))
	}
	if len(os.Args) > 1 && os.Args[1] == firewallFlag {
		os.Exit(runElevatedFirewall(os.Args[2:]))
	}
	for i, a := range os.Args {
		if a == waitPIDFlag && i+1 < len(os.Args) {
			if pid, err := strconv.Atoi(os.Args[i+1]); err == nil {
				waitForExit(pid, 15*time.Second)
			}
		}
	}
	cfg := config.Load()
	l := logx.New(filepath.Join(config.Dir(), "logs"))
	l.SetTraffic(slices.Contains(os.Args[1:], captureFlag))
	l.Log(logx.Info, "app", "SliceLink %s starting; settings in %s", version, config.Dir())

	if when, err := report.WatchCrashes(l.Dir()); err != nil {
		l.Log(logx.Debug, "app", "crash details will not be saved: %v", err)
	} else if !when.IsZero() {
		l.Log(logx.Error, "app", "SliceLink crashed on %s; About > Report a problem collects the details", when.Format("2006-01-02 15:04:05"))
	}

	app := NewApp(l, cfg)
	err := wails.Run(&options.App{
		Title:            "SliceLink " + version,
		Width:            340,
		Height:           640,
		MinWidth:         310,
		MinHeight:        480,
		AssetServer:      &assetserver.Options{Assets: assets},
		BackgroundColour: &options.RGBA{R: 236, G: 236, B: 236, A: 1},
		StartHidden:      true, // shown by OnDomReady at its saved position
		OnStartup:        app.startup,
		OnDomReady:       app.domReady,
		OnBeforeClose:    app.beforeClose,
		OnShutdown:       app.shutdown,
		Bind:             []interface{}{app},
		SingleInstanceLock: &options.SingleInstanceLock{
			UniqueId: "va3mw-slicelink-1",
		},
		Windows: &windows.Options{},
	})
	if err != nil {
		l.Log(logx.Error, "app", "wails: %v", err)
	}
}
