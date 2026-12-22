// SwiftGet: a fast download manager for Windows.
package main

import (
	"context"
	"crypto/ed25519"
	"embed"
	"encoding/hex"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/windows"

	"swiftget/bridge"
	"swiftget/bt"
	"swiftget/catcher"
	"swiftget/engine"
	"swiftget/internal/guard"
	"swiftget/internal/one"
	"swiftget/meter"
	"swiftget/tray"
	"swiftget/video"
)

const version = "0.9.2"

// The ways to support SwiftGet (the cup in the top bar): "" = not set up yet, not shown.
const supportCard = "" // the page that takes cards

var supportWallet = bridge.Wallet{Coin: "USDT", Network: "Tron (TRC20)", Address: "TDRHB5m8Chxp1S6uhWeDVh9rhhfzbVTWKZ", Min: "1"}

// updateFeed is the address of the "newest version" file for updates ("" = not set up yet).
const updateFeed = "https://github.com/Beki-hck/swiftget/releases/latest/download/latest.json"

// updateKey is the public key updates must be signed with (cmd/updatekey).
// Its secret half is kept by SwiftGet's maker, never in this code.
const updateKey = "f3d382e8fda9e9fbb47c47b9ce9eacd8f81b822c832b8e4156a37555cdc2c70a"

//go:embed all:frontend/dist
var assets embed.FS

// dataDir is where SwiftGet keeps its list and settings (a few KB).
// SWIFTGET_DATA can point somewhere else (the automatic tests use this).
func dataDir() string {
	if d := os.Getenv("SWIFTGET_DATA"); d != "" {
		return d
	}
	if d, err := os.UserConfigDir(); err == nil {
		return filepath.Join(d, "SwiftGet")
	}
	return "SwiftGet-data"
}

// videoTool is yt-dlp + ffmpeg for video downloads (nil when yt-dlp is missing:
// videos then explain how to get it).
func videoTool() engine.VideoTool {
	if t := video.Find(); t.YtDlp != "" {
		return &video.Engine{Tools: t}
	}
	return nil
}

func main() {
	started := time.Now()
	// The crash watcher: a second, small SwiftGet that starts SwiftGet again
	// after a crash (internal/guard).
	if len(os.Args) > 3 && os.Args[1] == guard.WatchArg {
		pid, _ := strconv.Atoi(os.Args[2])
		guard.OpenLog(os.Args[3])
		exe, _ := os.Executable()
		guard.Watch(os.Args[3], pid, func() error { return exec.Command(exe, guard.RestartedArg).Start() })
		return
	}
	restarted := len(os.Args) > 1 && strings.EqualFold(os.Args[1], guard.RestartedArg)
	// Only one SwiftGet: started again, it shows the running one's window and
	// ends ("SwiftGet.exe /quit" closes the running one for real).
	quitArg := len(os.Args) > 1 && strings.EqualFold(os.Args[1], "/quit")
	lock, first, lerr := one.Take(dataDir())
	if lerr != nil {
		log.Print(lerr)
	}
	if !first && lerr == nil {
		_ = one.Ring(dataDir(), quitArg)
		return
	}
	if quitArg {
		return // nothing running to close
	}
	// A log (<data>\swiftget.log), a report if SwiftGet crashes, and the watcher.
	guard.OpenLog(dataDir())
	guard.Leftovers(dataDir())
	guard.Protect(dataDir())
	crashes := 0
	if restarted {
		crashes = len(guard.RecentCrashes(dataDir(), time.Now()))
		log.Printf("SwiftGet %s started again after a crash (%d in the last %s)", version, crashes, guard.Window)
	} else {
		log.Printf("SwiftGet %s started", version)
	}
	// Tests of the crash watcher (test.ps1): crash on purpose, once.
	if s := os.Getenv("SWIFTGET_CRASHTEST"); s != "" && !restarted {
		if d, err := time.ParseDuration(s); err == nil {
			go func() { time.Sleep(d); panic("crash test (SWIFTGET_CRASHTEST)") }()
		}
	}

	// Torrents: share back once (stop at as much shared as downloaded, or after an hour).
	limit := engine.NewLimiter() // one speed limit for every download, torrents too
	tor := bt.New(bt.Options{DataDir: dataDir(), SeedRatio: 1, SeedTime: time.Hour, Limiter: limit})
	// Crashed more than once lately: nothing starts by itself (one download may be the cause).
	m, err := engine.New(engine.Options{DataDir: dataDir(), Video: videoTool(), Torrent: tor, Limiter: limit, SafeStart: crashes >= 2})
	if err != nil {
		log.Fatal(err)
	}
	for _, r := range m.Recovered() {
		log.Print(r)
	}
	app := bridge.New(m)
	bridge.SetStartInfo(app, bridge.StartInfo{Restarted: restarted, Crashes: crashes, Report: guard.Report(dataDir()), Recovered: m.Recovered()})
	bridge.Version = version
	bridge.UpdateFeed = updateFeed
	bridge.SupportCard, bridge.SupportWallet = supportCard, supportWallet
	if k, err := hex.DecodeString(updateKey); err == nil && len(k) == ed25519.PublicKeySize {
		bridge.UpdateKey = ed25519.PublicKey(k)
	}
	bridge.SetTorrents(app, tor)
	bridge.StartVideoUpdates(app, dataDir())
	var quitting atomic.Bool // Quit from the icon's menu: really close
	bridge.QuitApp = func(a *bridge.App) { quitting.Store(true); a.Quit() }
	if lock != nil {
		lock.Listen(app.ShowWindow, func() { quitting.Store(true); app.Quit() })
	}

	// The icon by the clock (click: show the window; right-click: menu).
	icon, terr := tray.Start("SwiftGet", tray.Icon(), app.ShowWindow, []tray.Item{
		{Label: "Show SwiftGet", Do: app.ShowWindow},
		{},
		{Label: "Pause all", Do: m.PauseAll},
		{Label: "Resume all", Do: m.ResumeAll},
		{},
		{Label: "Quit SwiftGet", Do: func() { quitting.Store(true); app.Quit() }},
	})
	if terr != nil {
		log.Print(terr)
	}
	stopTip := make(chan struct{})
	go func() { // the icon's words: how many are downloading, how fast
		t := time.NewTicker(2 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-stopTip:
				return
			case <-t.C:
				icon.SetTip(bridge.TrayTip(m.Snapshot()))
			}
		}
	}()

	// The small speed meter on top of other windows, the "done" message, and
	// waiting while a full-screen game or film runs.
	st := m.Settings()
	mt, merr := meter.Start(st.MeterX, st.MeterY)
	if merr != nil {
		log.Print(merr)
	} else {
		mt.Open, mt.Hide, mt.Moved = app.ShowWindow, app.HideMeter, app.MeterMoved
	}
	stopDesk := bridge.StartDesk(app, bridge.Desk{Notify: icon.Notify, Meter: mt.Set})
	stopWatchFolder := bridge.StartFolderWatch(app)
	stopFeeds := bridge.StartFeeds(app)
	bridge.ResumeRemote(app) // the phone remote stays on across restarts until stopped
	bridge.ResumeTelegram(app)

	// The door for the browser extension (only it may use it; see catcher).
	live := &catcher.Live{}
	pages := bridge.StartPages(app, live)
	cs := &catcher.Server{Add: bridge.FromChrome(app, askFirst(m), func(id string) { bridge.Caught(app, id) }), Version: version, OnCaught: func(id string) { bridge.Caught(app, id) }, Live: live,
		Show: app.ShowWindow,
		Grab: func(p catcher.Page) (string, error) {
			id, err := bridge.StoreBrowserPage(app, bridge.BrowserPage(p))
			if err == nil {
				bridge.ShowGrab(app, id)
			}
			return id, err
		}}
	cs.Video = bridge.VideoButton(app)
	cs.Torrent = bridge.TorrentFromChrome(app)
	// The clipboard watcher (only when switched on in Settings).
	stopClip := bridge.StartClipWatch(app, bridge.ClipRead(app), bridge.ClipOffer(app))
	// Pages watched for changes are looked at in the background.
	stopChanges := bridge.StartChangeWatch(app)
	srv, port, cerr := catcher.Listen(cs.Handler(), catcher.Ports)
	bridge.SetCatch(app, port, cerr)
	if cerr != nil {
		log.Print(cerr)
	}

	err = wails.Run(&options.App{
		Title:            "SwiftGet",
		Width:            1180,
		Height:           760,
		MinWidth:         900,
		MinHeight:        600,
		BackgroundColour: &options.RGBA{R: 17, G: 18, B: 20, A: 255},
		AssetServer:      &assetserver.Options{Assets: assets},
		OnStartup:        func(ctx context.Context) { bridge.Startup(app, ctx) },
		OnDomReady:       func(context.Context) { log.Printf("window ready %d ms after the start", time.Since(started).Milliseconds()) },
		// Closing the window: when chosen in Settings, SwiftGet keeps running by the clock.
		OnBeforeClose: func(context.Context) bool {
			if !quitting.Load() && icon != nil && app.KeepInTray() {
				app.HideWindow()
				return true
			}
			return false
		},
		OnShutdown: func(context.Context) {
			// Never hang while closing: the list is saved every second anyway.
			time.AfterFunc(20*time.Second, func() { log.Print("closing took too long"); os.Exit(0) })
			lock.Close()
			close(stopTip)
			stopDesk()
			stopWatchFolder()
			stopFeeds()
			mt.Close()
			icon.Close()
			pages.Stop()
			stopClip()
			stopChanges()
			if srv != nil {
				_ = srv.Close()
			}
			bridge.Shutdown(app)
			tor.Close()
		},
		Bind:    []interface{}{app},
		Windows: &windows.Options{Theme: windows.Dark},
	})
	if err != nil {
		m.Close()
		log.Fatal(err)
	}
}

// askFirst: downloads from Chrome wait for the "Save file" box (when asking
// is on in Settings).
func askFirst(m *engine.Manager) func(engine.AddOptions) (string, error) {
	return func(o engine.AddOptions) (string, error) {
		o.Ask = true
		return m.AddWith(o)
	}
}
