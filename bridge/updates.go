package bridge

import (
	"bytes"
	"encoding/json"
	"slices"
	"sync"
	"time"

	"swiftget/engine"
)

// Update is what the window gets twice a second: the totals, and only the
// downloads that changed since the last update. With 3,000 downloads a whole
// list is about 3 MB; sending it twice a second kept the window busy redrawing
// rows that had not changed.
type Update struct {
	engine.Snapshot          // Downloads: only the ones that changed (all of them when Full)
	Seq             int64    `json:"seq"`   // counts updates; a gap means one was missed
	Full            bool     `json:"full"`  // every download is in this one
	Order           []string `json:"order"` // every download's id in list order; null when the order did not change
}

// updates remembers what the window was last sent.
type updates struct {
	mu    sync.Mutex
	seq   int64
	sent  map[string][]byte // each download as last sent
	order []string
	full  bool // the next update sends everything

	send    func(Update)
	watched bool          // the window is shown
	started bool          // watch was called once
	slow    chan struct{} // closing it ends the slow updates of a hidden window
}

func newUpdates() *updates { return &updates{full: true} }

func (u *updates) next(s engine.Snapshot) Update {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.seq++
	out := Update{Snapshot: s, Seq: u.seq, Full: u.full}
	ids := make([]string, 0, len(s.Downloads))
	changed := []engine.View{}
	sent := make(map[string][]byte, len(s.Downloads))
	for _, v := range s.Downloads {
		ids = append(ids, v.ID)
		b, err := json.Marshal(v)
		if err != nil {
			b = nil // never equal: always sent
		}
		sent[v.ID] = b
		if u.full || b == nil || !bytes.Equal(u.sent[v.ID], b) {
			changed = append(changed, v)
		}
	}
	if u.full || !slices.Equal(ids, u.order) {
		out.Order = ids
	}
	out.Downloads = changed
	u.sent, u.order, u.full = sent, ids, false
	return out
}

func (u *updates) reset() {
	u.mu.Lock()
	u.full = true
	u.mu.Unlock()
}

// NextUpdate turns a snapshot into the next update for the window (main and
// the test harness send it as the "snapshot" event).
func NextUpdate(a *App, s engine.Snapshot) Update { return a.updates.next(s) }

// ResetUpdates makes the next update carry every download (a window that
// just connected knows nothing yet).
func ResetUpdates(a *App) { a.updates.reset() }

// FullUpdate is asked by the window when it missed an update: the next one
// carries every download.
func (a *App) FullUpdate() { a.updates.reset() }

// While the window is hidden (by the clock or minimised) nobody looks at it:
// it gets an update every 5 seconds instead of twice a second (it still needs
// them, e.g. for "When done: shut down"). Shown again, it gets everything at once.
var hiddenEvery = 5 * time.Second // (tests shorten it)

// SetSender starts sending updates with send (main: the Wails event; the test
// harness: its event stream).
func SetSender(a *App, send func(Update)) {
	a.updates.mu.Lock()
	a.updates.send = send
	a.updates.mu.Unlock()
	a.watch(true)
}

// Watching is told by the window when it is shown or hidden.
func (a *App) Watching(on bool) { a.watch(on) }

func (a *App) watch(on bool) {
	u := a.updates
	u.mu.Lock()
	send := u.send
	if send == nil || (u.watched == on && u.started) {
		u.mu.Unlock()
		return
	}
	u.watched, u.started = on, true
	if u.slow != nil {
		close(u.slow)
		u.slow = nil
	}
	u.full = true
	var stop chan struct{}
	if !on {
		stop = make(chan struct{})
		u.slow = stop
	}
	u.mu.Unlock()
	if on {
		a.m.SetOnUpdate(func(s engine.Snapshot) { send(u.next(s)) })
		send(u.next(a.m.Snapshot())) // at once, not in up to half a second
		return
	}
	a.m.SetOnUpdate(nil)
	go func() {
		t := time.NewTicker(hiddenEvery)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				send(u.next(a.m.Snapshot()))
			}
		}
	}()
}

// stopUpdates ends the slow updates of a hidden window (closing).
func (a *App) stopUpdates() {
	u := a.updates
	u.mu.Lock()
	if u.slow != nil {
		close(u.slow)
		u.slow = nil
	}
	u.send = nil
	u.mu.Unlock()
	a.m.SetOnUpdate(nil)
}
