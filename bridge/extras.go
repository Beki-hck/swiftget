package bridge

import (
	"errors"
	"net/url"
	"os/exec"
	"path"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"swiftget/engine"
	"swiftget/video"
)

// Extras: one download's own speed limit, what to do when everything is
// finished (sleep, shut down), and the clipboard watcher.

// SetLimit gives one download its own speed limit (bytes a second, 0 = none).
func (a *App) SetLimit(id string, bytesPerSec int64) { a.m.SetLimit(id, bytesPerSec) }

// ---------- when everything is finished ----------

// PowerHook lets the test harness see the action instead of doing it.
var PowerHook func(kind string) error

// DoPower does what the person chose for when every download is finished:
// "sleep", "shutdown" or "close" (SwiftGet only). The window counts down a
// minute first, with Cancel.
func (a *App) DoPower(kind string) error {
	if PowerHook != nil {
		return PowerHook(kind)
	}
	hide := &syscall.SysProcAttr{HideWindow: true}
	switch kind {
	case "close":
		if a.ctx != nil {
			runtime.Quit(a.ctx)
		}
		return nil
	case "shutdown":
		// 15 seconds more, which Windows shows; "shutdown /a" would still stop it.
		c := exec.Command("shutdown", "/s", "/t", "15", "/c", "SwiftGet finished all downloads.")
		c.SysProcAttr = hide
		if err := c.Run(); err != nil {
			return errors.New("Windows did not shut down: " + err.Error())
		}
		return nil
	case "sleep":
		c := exec.Command("powershell", "-NoProfile", "-Command",
			"Add-Type -AssemblyName System.Windows.Forms; [System.Windows.Forms.Application]::SetSuspendState('Suspend', $false, $false)")
		c.SysProcAttr = hide
		if err := c.Start(); err != nil {
			return errors.New("Windows did not go to sleep: " + err.Error())
		}
		go func() { _ = c.Wait() }()
		return nil
	}
	return errors.New("unknown choice: " + kind)
}

// ---------- the clipboard watcher ----------

// downloadExts are file types a copied link is worth offering for.
var downloadExts = map[string]bool{
	".zip": true, ".rar": true, ".7z": true, ".tar": true, ".gz": true, ".xz": true, ".bz2": true, ".iso": true, ".img": true,
	".exe": true, ".msi": true, ".msix": true, ".apk": true, ".dmg": true, ".deb": true, ".rpm": true, ".bin": true,
	".pdf": true, ".epub": true, ".doc": true, ".docx": true, ".xls": true, ".xlsx": true, ".ppt": true, ".pptx": true,
	".mp4": true, ".mkv": true, ".avi": true, ".mov": true, ".webm": true, ".m4v": true, ".wmv": true, ".flv": true,
	".mp3": true, ".m4a": true, ".flac": true, ".wav": true, ".ogg": true, ".aac": true, ".opus": true,
	".jpg": false, ".png": false, // pictures are copied too often to offer
	".torrent": true,
}

// ClipLink says whether copied text is a download link worth offering, and
// returns it cleaned ("" = not one).
func ClipLink(text string) string {
	t := strings.TrimSpace(text)
	if t == "" || strings.ContainsAny(t, " \r\n\t") || len(t) > 8192 {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(t), "magnet:?") {
		return t
	}
	u, err := url.Parse(t)
	if err != nil || !engine.WebLink(u) {
		return ""
	}
	if downloadExts[strings.ToLower(path.Ext(u.Path))] || video.IsVideoLink(t) {
		return t
	}
	return ""
}

// StartClipWatch looks at the clipboard every second while "Watch the
// clipboard" is on in Settings, and calls offer with a newly copied download
// link (not one already in the list). Nothing pops up: the window shows a
// quiet bar. What was on the clipboard when watching began is not offered.
func StartClipWatch(a *App, read func() string, offer func(link string)) (stop func()) {
	done := make(chan struct{})
	var once sync.Once
	go func() {
		t := time.NewTicker(time.Second)
		defer t.Stop()
		on := false
		last := ""
		for {
			select {
			case <-done:
				return
			case <-t.C:
			}
			if !a.m.Settings().WatchClipboard {
				on = false
				continue
			}
			txt := read()
			if !on {
				on, last = true, txt
				continue
			}
			if txt == last {
				continue
			}
			last = txt
			if l := ClipLink(txt); l != "" && !a.inList(l) {
				offer(l)
			}
		}
	}()
	return func() { once.Do(func() { close(done) }) }
}

func (a *App) inList(link string) bool {
	for _, d := range a.m.Snapshot().Downloads {
		if d.URL == link {
			return true
		}
	}
	return false
}

// ClipRead reads the clipboard in the real window.
func ClipRead(a *App) func() string {
	return func() string {
		if a.ctx == nil {
			return ""
		}
		s, err := runtime.ClipboardGetText(a.ctx)
		if err != nil {
			return ""
		}
		return s
	}
}

// ClipOffer tells the real window about a copied link (without bringing it forward).
func ClipOffer(a *App) func(string) {
	return func(link string) {
		if a.ctx != nil {
			runtime.EventsEmit(a.ctx, "clip", link)
		}
	}
}
