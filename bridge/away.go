package bridge

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path"
	"strings"
	"sync"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"swiftget/engine"
)

// Things the phone page and the Telegram bot both do ("away" = not at the
// computer). Nothing here ever asks a question on the computer's screen: a
// link added from away goes straight to its usual folder.

var (
	whenMu   sync.Mutex
	whenDone = map[*App]string{}
)

// OnWhenDone lets the test harness see "When done" chosen from away (the real
// window gets a "whendone" event).
var OnWhenDone func(kind string)

func validWhen(k string) bool {
	return k == "none" || k == "sleep" || k == "shutdown" || k == "close"
}

// WhenWords is "When done" in plain words.
var WhenWords = map[string]string{"none": "Do nothing", "sleep": "Put the computer to sleep",
	"shutdown": "Shut down the computer", "close": "Close SwiftGet"}

// SetWhenDone: the window tells what "When done" is set to (so the phone and
// the bot can show it).
func (a *App) SetWhenDone(kind string) {
	if !validWhen(kind) {
		return
	}
	whenMu.Lock()
	whenDone[a] = kind
	whenMu.Unlock()
}

// WhenDoneNow is what "When done" is set to ("none" = nothing).
func (a *App) WhenDoneNow() string {
	whenMu.Lock()
	defer whenMu.Unlock()
	if k := whenDone[a]; k != "" {
		return k
	}
	return "none"
}

// whenDoneAway sets "When done" from the phone or the bot; the window does it
// (with its one-minute countdown that can be cancelled at the computer).
func whenDoneAway(a *App, kind string) error {
	if !validWhen(kind) {
		return errors.New("Choose what happens when everything is done.")
	}
	a.SetWhenDone(kind)
	if OnWhenDone != nil {
		OnWhenDone(kind)
	}
	if a.ctx != nil {
		runtime.EventsEmit(a.ctx, "whendone", kind)
	}
	return nil
}

// linkKind says which box a link needs: "torrent", "video" or "" (a plain file).
func linkKind(a *App, link string) string {
	l := strings.ToLower(strings.TrimSpace(link))
	if strings.HasPrefix(l, "magnet:") || isTorrentLink(link) {
		return "torrent"
	}
	if a.IsVideoLink(link) {
		return "video"
	}
	return ""
}

// awayAdd adds plain links (one per line, ranges too) without asking where.
func awayAdd(a *App, text string) (int, error) {
	links, err := ExpandGrouped(text)
	if err != nil {
		return 0, err
	}
	n := 0
	var first error
	for _, l := range links {
		if _, err := a.m.AddWith(engine.AddOptions{URL: l.URL, Set: l.Group}); err != nil {
			if first == nil {
				first = errors.New(shorten(l.URL) + ": " + err.Error())
			}
			continue
		}
		n++
	}
	if n == 0 {
		if first == nil {
			first = errors.New("Paste a link first.")
		}
		return 0, first
	}
	return n, nil
}

// awayFile is the finished file of a download that may be sent away from
// the computer (to a phone): never a threat, never a folder of files.
func (a *App) awayFile(id string) (string, int64, error) {
	d, ok := a.m.Get(id)
	if !ok {
		return "", 0, errors.New("This download is not in the list any more.")
	}
	if d.Status != engine.StatusDone {
		return "", 0, errors.New("Only a finished download can be sent to a phone.")
	}
	if d.Scan == engine.ScanThreat {
		return "", 0, errors.New("Windows Defender found a threat in this file, so SwiftGet will not send it.")
	}
	p := d.SavedAs
	fi, err := os.Stat(p)
	if err != nil || p == "" {
		return "", 0, errors.New("The file is not on the computer any more.")
	}
	if fi.IsDir() {
		return "", 0, errors.New("This is a folder of files. Send one file at a time: open the folder on the computer and pick a file.")
	}
	return p, fi.Size(), nil
}

// statusWords is one download's state in a few words (phone and bot).
func statusWords(v engine.View) string {
	switch v.Status {
	case engine.StatusRunning:
		w := sizeWords(v.Speed) + "/s"
		if p := progressWords(v); p != "" {
			w += " · " + p
		}
		return w
	case engine.StatusDone:
		if v.Size > 0 {
			return "Done · " + sizeWords(float64(v.Size))
		}
		return "Done"
	case engine.StatusChecking:
		return "Checking"
	}
	w := "Waiting"
	switch v.Status {
	case engine.StatusPaused:
		w = "Paused"
	case engine.StatusError:
		w = "Stopped"
	case engine.StatusAsking:
		w = "Waits for a folder on the computer"
	case engine.StatusLink:
		w = "Waits for Chrome"
	}
	if p := progressWords(v); p != "" {
		w += " · " + p
	}
	if v.Status == engine.StatusError && v.Error != "" {
		w += " · " + v.Error
	}
	return w
}

// viewName is a download's name, also before the file name is known.
func viewName(v engine.View) string {
	if v.FileName != "" {
		return v.FileName
	}
	if u, err := url.Parse(v.URL); err == nil {
		if b := path.Base(u.Path); b != "" && b != "/" && b != "." {
			return b
		}
		return u.Host
	}
	return "…"
}

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

// clipName shortens a long file name in the middle, so its end stays
// readable: "Phantom_Blade_Zero…part57.rar" (the part number matters).
func clipName(s string, n int) string {
	r := []rune(s)
	if len(r) <= n || n < 16 {
		return clip(s, n)
	}
	tail := n * 2 / 5
	return string(r[:n-tail-1]) + "…" + string(r[len(r)-tail:])
}

// progressWords: "45% · 900 MB of 2.0 GB" ("" when the size is not known).
func progressWords(v engine.View) string {
	if v.Size <= 0 {
		if v.Downloaded > 0 {
			return sizeWords(float64(v.Downloaded)) + " so far"
		}
		return ""
	}
	return fmt.Sprintf("%d%% · %s of %s", v.Downloaded*100/v.Size, sizeWords(float64(v.Downloaded)), sizeWords(float64(v.Size)))
}
