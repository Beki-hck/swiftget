package bridge

import (
	"fmt"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"swiftget/engine"
)

// On the desktop, outside the window: downloads wait while a full-screen game
// or film runs, a Windows message when a download is done (if chosen), and the
// small always-on-top speed meter.

// FullScreenWhy is the reason shown on waiting downloads.
const FullScreenWhy = "a full-screen game or film runs"

// FullScreenNow says whether a full-screen game, film or presentation is in
// front (the tests swap it).
var FullScreenNow = fullScreen

// DeskEvery is how often the desktop is looked at.
var DeskEvery = time.Second

var pSHQueryUserNotificationState = syscall.NewLazyDLL("shell32.dll").NewProc("SHQueryUserNotificationState")

func fullScreen() bool {
	if pSHQueryUserNotificationState.Find() != nil {
		return false
	}
	var st int32
	if r, _, _ := pSHQueryUserNotificationState.Call(uintptr(unsafe.Pointer(&st))); r != 0 {
		return false
	}
	// 2 = a full-screen program, 3 = a full-screen game (Direct3D), 4 = presentation mode.
	return st == 2 || st == 3 || st == 4
}

// Desk is what the desktop helpers can do (nil parts are left out).
type Desk struct {
	Notify func(title, text string)
	Meter  func(show bool, speed, line string, pct float64)
}

// MeterWords is what the speed meter says: shown while something downloads.
func MeterWords(s engine.Snapshot) (show bool, speed, line string, pct float64) {
	if s.Running == 0 {
		return false, "", "", -1
	}
	var got, size int64
	for _, v := range s.Downloads {
		if (v.Status == engine.StatusRunning || v.Status == engine.StatusChecking) && v.Size > 0 {
			got += v.Downloaded
			size += v.Size
		}
	}
	pct = -1
	line = fmt.Sprintf("%d downloading", s.Running)
	if size > 0 {
		pct = float64(got) * 100 / float64(size)
		line += fmt.Sprintf(" · %.0f%%", pct)
	}
	return true, sizeWords(s.TotalSpeed) + "/s", line, pct
}

// doneWatch finds downloads that just finished and says what to tell.
type doneWatch struct {
	seen  map[string]bool
	told  map[string]bool // groups already told
	first bool
}

func (w *doneWatch) check(s engine.Snapshot) (msgs []string, fresh []engine.View) {
	if w.seen == nil {
		w.seen, w.told, w.first = map[string]bool{}, map[string]bool{}, true
	}
	sets := map[string][]engine.View{}
	for _, v := range s.Downloads {
		if v.Set != "" {
			sets[v.Set] = append(sets[v.Set], v)
		}
	}
	var out []string
	for _, v := range s.Downloads {
		if v.Status != engine.StatusDone || w.seen[v.ID] {
			continue
		}
		w.seen[v.ID] = true
		if w.first {
			continue // finished before SwiftGet started: nothing new
		}
		fresh = append(fresh, v)
		if g := sets[v.Set]; len(g) >= 2 {
			all := true
			for _, x := range g {
				all = all && x.Status == engine.StatusDone
			}
			if all && !w.told[v.Set] {
				w.told[v.Set] = true
				out = append(out, fmt.Sprintf("All %d files of \"%s\" are downloaded.", len(g), v.Set))
			}
			continue
		}
		out = append(out, "Downloaded: "+v.FileName)
	}
	w.first = false
	return out, fresh
}

// DonePing makes the short "done" sound (the tests swap it).
var DonePing = func() { _, _, _ = pMessageBeep.Call(0x40) } // MB_ICONASTERISK: Windows' own "information" sound

var pMessageBeep = syscall.NewLazyDLL("user32.dll").NewProc("MessageBeep")

// OpenWhenDone opens a finished file chosen with "Open when done" (the tests swap it).
var OpenWhenDone = func(a *App, id string) { _ = a.OpenFile(id) }

// SetOpenWhenDone: the right-click menu's "Open when done".
func (a *App) SetOpenWhenDone(id string, on bool) { a.m.SetOpenWhenDone(id, on) }

// StartDesk looks at the desktop every DeskEvery until stop is called (stop
// waits for the last look to end, at most 2 seconds).
func StartDesk(a *App, d Desk) (stop func()) {
	quit, ended := make(chan struct{}), make(chan struct{})
	var once sync.Once
	go func() {
		defer close(ended)
		t := time.NewTicker(DeskEvery)
		defer t.Stop()
		var dw doneWatch
		awake := false
		defer func() {
			if awake {
				KeepAwake(false)
			}
		}()
		for {
			set := a.m.Settings()
			if !set.KeepOnFullScreen && FullScreenNow() {
				a.m.SetHold(FullScreenWhy)
			} else {
				a.m.SetHold("")
			}
			snap := a.m.Snapshot()
			if want := snap.Running > 0; want != awake { // no sleep while downloading
				awake = want
				KeepAwake(awake)
			}
			msgs, fresh := dw.check(snap)
			AwayWatch(a, snap) // problems, to the paired Telegram chat
			for _, msg := range msgs {
				if set.DoneMessage && d.Notify != nil {
					d.Notify("SwiftGet", msg)
				}
				TellAway(a, msg) // the paired Telegram chat
			}
			if set.DoneSound && len(msgs) > 0 {
				DonePing()
			}
			for _, v := range fresh {
				// Never a file Windows Defender or SwiftGet warns about.
				if v.OpenWhenDone && !v.Risky && v.Scan != engine.ScanThreat {
					OpenWhenDone(a, v.ID)
				}
			}
			if d.Meter != nil {
				show, speed, line, pct := MeterWords(snap)
				d.Meter(show && set.ShowMeter, speed, line, pct)
			}
			select {
			case <-quit:
				return
			case <-t.C:
			}
		}
	}()
	return func() {
		once.Do(func() { close(quit) })
		select {
		case <-ended:
		case <-time.After(2 * time.Second):
		}
	}
}

// HideMeter switches the speed meter off (its right-click menu).
func (a *App) HideMeter() {
	s := a.m.Settings()
	s.ShowMeter = false
	_, _ = a.m.SetSettings(s)
}

// MeterMoved remembers where the speed meter was dragged.
func (a *App) MeterMoved(x, y int) {
	s := a.m.Settings()
	s.MeterX, s.MeterY = x, y
	_, _ = a.m.SetSettings(s)
}
