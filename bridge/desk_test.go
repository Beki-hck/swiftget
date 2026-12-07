package bridge

import (
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"swiftget/engine"
)

func TestDoneMessages(t *testing.T) {
	var w doneWatch
	v := func(id, name, set string, st engine.Status) engine.View {
		return engine.View{ID: id, FileName: name, Set: set, Status: st}
	}
	s := engine.Snapshot{Downloads: []engine.View{v("old", "old.zip", "", engine.StatusDone), v("a", "a.zip", "", engine.StatusRunning),
		v("p1", "g.part1.rar", "Game", engine.StatusDone), v("p2", "g.part2.rar", "Game", engine.StatusRunning)}}
	if got, fresh := w.check(s); len(got) != 0 || len(fresh) != 0 {
		t.Fatalf("told about old ones: %v", got)
	}
	s.Downloads[1].Status = engine.StatusDone
	if got, fresh := w.check(s); len(got) != 1 || got[0] != "Downloaded: a.zip" || len(fresh) != 1 || fresh[0].ID != "a" {
		t.Fatalf("%v", got)
	}
	s.Downloads[3].Status = engine.StatusDone
	if got, _ := w.check(s); len(got) != 1 || got[0] != `All 2 files of "Game" are downloaded.` {
		t.Fatalf("%v", got)
	}
	if got, fresh := w.check(s); len(got) != 0 || len(fresh) != 0 {
		t.Fatalf("told twice: %v", got)
	}
}

func TestMeterWords(t *testing.T) {
	if show, _, _, _ := MeterWords(engine.Snapshot{}); show {
		t.Fatal("shown with nothing downloading")
	}
	s := engine.Snapshot{Running: 2, TotalSpeed: 1.5 * (1 << 20), Downloads: []engine.View{
		{Status: engine.StatusRunning, Size: 100, Downloaded: 30}, {Status: engine.StatusRunning, Size: 100, Downloaded: 50},
		{Status: engine.StatusDone, Size: 900, Downloaded: 900}}}
	show, speed, line, pct := MeterWords(s)
	if !show || speed != "1.5 MB/s" || line != "2 downloading · 40%" || pct != 40 {
		t.Fatalf("%v %q %q %v", show, speed, line, pct)
	}
}

func TestDeskFullScreenAndMeter(t *testing.T) {
	a, m := newTestApp(t)
	var full atomic.Bool
	old, oldEvery := FullScreenNow, DeskEvery
	FullScreenNow, DeskEvery = full.Load, 20*time.Millisecond
	defer func() { FullScreenNow, DeskEvery = old, oldEvery }()
	var mu sync.Mutex
	var shown []bool
	stop := StartDesk(a, Desk{Meter: func(show bool, _, _ string, _ float64) { mu.Lock(); shown = append(shown, show); mu.Unlock() }})
	defer stop()
	full.Store(true)
	held := func() string { return m.Snapshot().Held }
	for i := 0; i < 100 && held() == ""; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(held(), "full-screen") {
		t.Fatalf("not held: %q", held())
	}
	full.Store(false)
	for i := 0; i < 100 && held() != ""; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if held() != "" {
		t.Fatal("still held")
	}
	// "Keep downloading while a full-screen game or film runs"
	s := m.Settings()
	s.KeepOnFullScreen = true
	m.SetSettings(s)
	full.Store(true)
	time.Sleep(100 * time.Millisecond)
	if held() != "" {
		t.Fatal("held though the setting says keep going")
	}
	a.HideMeter()
	a.MeterMoved(40, 50)
	if s := m.Settings(); s.ShowMeter || s.MeterX != 40 || s.MeterY != 50 {
		t.Fatalf("%+v", s)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(shown) == 0 {
		t.Fatal("meter never told")
	}
}
