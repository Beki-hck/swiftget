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
	busy  bool   // the link Chrome sent is being looked at
}

var refreshing refreshWait

// RefreshInfo is what the window shows while it waits.
type RefreshInfo struct {
	Waiting bool   `json:"waiting"` // waiting for the click in Chrome
	Done    bool   `json:"done"`    // the fresh link was taken
	Looking bool   `json:"looking"` // the link Chrome sent is being checked
	Error   string `json:"error"`   // the file Chrome sent was a different one
	Page    string `json:"page"`
}

// RefreshPage gives the page a download came from ("" = not known).
func (a *App) RefreshPage(id string) string {
	d, ok := a.m.Get(id)
	if !ok {
		return ""
	}
	for _, p := range []string{d.From, d.Referer, d.Page} {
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
		Looking: refreshing.id == id && refreshing.busy,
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
// is the same file); anything else is added as usual, and caught tells the
// window about it.
//
// Chrome gets its answer at once: it waits 1.5 seconds and then downloads the
// file itself too, while looking at the fresh link can take much longer.
func FromChrome(a *App, add func(engine.AddOptions) (string, error), caught func(id string)) func(engine.AddOptions) (string, error) {
	return func(o engine.AddOptions) (string, error) {
		refreshing.mu.Lock()
		id := ""
		if refreshing.id != "" && !refreshing.busy && time.Now().Before(refreshing.until) {
			id = refreshing.id
			refreshing.busy, refreshing.err = true, ""
		}
		refreshing.mu.Unlock()
		if id == "" {
			return add(o)
		}
		go func() {
			err := a.m.ChangeLinkWith(id, o)
			refreshing.mu.Lock()
			refreshing.busy = false
			if refreshing.id == id {
				if err == nil {
					refreshing.id, refreshing.done = "", id
				} else {
					refreshing.err = strings.TrimSpace(err.Error())
				}
			}
			refreshing.mu.Unlock()
			if err == nil {
				return
			}
			// A different file: it is still a download the person wanted.
			engine.Logf("the link from Chrome did not fit #%s: %v", id, err)
			if n, err := add(o); err == nil && caught != nil {
				caught(n)
			}
		}()
		return id, nil
	}
}
