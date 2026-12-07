package bridge

import (
	"errors"
	"strings"
	"sync"
	"time"

	"swiftget/engine"
)

// "Refresh link" (IDM calls it "Refresh download address"): a link that ran
// out is replaced by a fresh one. Paste it, or open the download's page in
// Chrome and click the download there: the next download Chrome hands over
// (within RefreshWait) continues the old one instead of starting a new one.

// RefreshWait is how long SwiftGet waits for the click in Chrome.
var RefreshWait = 10 * time.Minute

type refreshWait struct {
	mu    sync.Mutex
	id    string
	until time.Time
	done  string // id that got its fresh link last ("" = none)
	err   string // why the last one Chrome sent did not fit
}

var refreshing refreshWait

// RefreshInfo is what the window shows while it waits.
type RefreshInfo struct {
	Waiting bool   `json:"waiting"` // waiting for the click in Chrome
	Done    bool   `json:"done"`    // the fresh link was taken
	Error   string `json:"error"`   // the file Chrome sent was a different one
	Page    string `json:"page"`
}

// RefreshPage gives the page a download came from ("" = not known).
func (a *App) RefreshPage(id string) string {
	d, ok := a.m.Get(id)
	if !ok {
		return ""
	}
	for _, p := range []string{d.Referer, d.Page} {
		if webLink(p) {
			return p
		}
	}
	return ""
}

// RefreshFromPage opens the download's page in Chrome and waits for the
// person to click the download there.
func (a *App) RefreshFromPage(id string) (RefreshInfo, error) {
	page := a.RefreshPage(id)
	if page == "" {
		return RefreshInfo{}, errors.New("SwiftGet does not know the page this download came from. Open it yourself, copy the download link and paste it here.")
	}
	refreshing.mu.Lock()
	refreshing.id, refreshing.until, refreshing.done, refreshing.err = id, time.Now().Add(RefreshWait), "", ""
	refreshing.mu.Unlock()
	if err := OpenOnPC(page); err != nil {
		a.CancelRefresh()
		return RefreshInfo{}, err
	}
	return RefreshInfo{Waiting: true, Page: page}, nil
}

// RefreshStatus says whether the fresh link came (the box asks twice a second).
func (a *App) RefreshStatus(id string) RefreshInfo {
	refreshing.mu.Lock()
	defer refreshing.mu.Unlock()
	return RefreshInfo{
		Waiting: refreshing.id == id && time.Now().Before(refreshing.until),
		Done:    refreshing.done == id,
		Error:   refreshing.err,
	}
}

// CancelRefresh stops waiting for the click in Chrome.
func (a *App) CancelRefresh() {
	refreshing.mu.Lock()
	refreshing.id, refreshing.err = "", ""
	refreshing.mu.Unlock()
}

// FromChrome wraps how a download from Chrome is added: while a refresh
// waits, the download Chrome hands over continues the old download (when it
// is the same file); anything else is added as usual.
func FromChrome(a *App, add func(engine.AddOptions) (string, error)) func(engine.AddOptions) (string, error) {
	return func(o engine.AddOptions) (string, error) {
		refreshing.mu.Lock()
		id := ""
		if refreshing.id != "" && time.Now().Before(refreshing.until) {
			id = refreshing.id
		}
		refreshing.mu.Unlock()
		if id == "" {
			return add(o)
		}
		if err := a.m.ChangeLinkWith(id, o); err != nil {
			refreshing.mu.Lock()
			refreshing.err = strings.TrimSpace(err.Error())
			refreshing.mu.Unlock()
			return add(o) // a different file: it is still a download the person wanted
		}
		refreshing.mu.Lock()
		if refreshing.id == id {
			refreshing.id, refreshing.done, refreshing.err = "", id, ""
		}
		refreshing.mu.Unlock()
		return id, nil
	}
}
