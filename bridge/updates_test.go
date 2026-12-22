package bridge

import (
	"encoding/json"
	"sync"
	"testing"
	"time"

	"swiftget/engine"
)

func view(id, name string, done int64) engine.View {
	return engine.View{ID: id, FileName: name, Size: 100, Downloaded: done, Status: engine.StatusRunning, Map: make([]byte, 160)}
}

func TestUpdatesCarryOnlyWhatChanged(t *testing.T) {
	u := newUpdates()
	s := engine.Snapshot{Downloads: []engine.View{view("a", "a.bin", 1), view("b", "b.bin", 2), view("c", "c.bin", 3)}}
	first := u.next(s)
	if !first.Full || len(first.Downloads) != 3 || len(first.Order) != 3 {
		t.Fatalf("first update: full %v, %d rows, order %v", first.Full, len(first.Downloads), first.Order)
	}
	quiet := u.next(s)
	if quiet.Full || len(quiet.Downloads) != 0 || quiet.Order != nil || quiet.Seq != first.Seq+1 {
		t.Fatalf("nothing changed, yet: %+v", quiet)
	}
	if b, _ := json.Marshal(quiet); len(b) > 1000 {
		t.Fatalf("a quiet update is %d bytes", len(b))
	}
	// One download moves on: only it is sent; the order stays.
	s.Downloads[1].Downloaded = 50
	one := u.next(s)
	if len(one.Downloads) != 1 || one.Downloads[0].ID != "b" || one.Order != nil {
		t.Fatalf("one changed: %d rows, order %v", len(one.Downloads), one.Order)
	}
	// Removed and moved: the new order is sent, no rows.
	s.Downloads = []engine.View{s.Downloads[2], s.Downloads[0]}
	moved := u.next(s)
	if len(moved.Downloads) != 0 || len(moved.Order) != 2 || moved.Order[0] != "c" {
		t.Fatalf("moved: %d rows, order %v", len(moved.Downloads), moved.Order)
	}
	// The window missed one: it asks, and the next update has everything.
	u.reset()
	all := u.next(s)
	if !all.Full || len(all.Downloads) != 2 || len(all.Order) != 2 {
		t.Fatalf("after a reset: %+v", all)
	}
	// An empty list is [] (the window needs a list, not null).
	empty := u.next(engine.Snapshot{Downloads: []engine.View{}})
	if b, _ := json.Marshal(empty); !json.Valid(b) || empty.Order == nil || empty.Downloads == nil {
		t.Fatalf("empty list: %s", b)
	}
}

func TestAHiddenWindowGetsFewerUpdates(t *testing.T) {
	old := hiddenEvery
	hiddenEvery = 300 * time.Millisecond
	defer func() { hiddenEvery = old }()
	a, _ := newTestApp(t)
	var mu sync.Mutex
	var got []Update
	SetSender(a, func(u Update) { mu.Lock(); got = append(got, u); mu.Unlock() })
	defer a.stopUpdates()
	count := func() int { mu.Lock(); defer mu.Unlock(); return len(got) }
	time.Sleep(1200 * time.Millisecond)
	shown := count()
	if shown < 3 {
		t.Fatalf("shown window: %d updates in 1.2 s (twice a second expected)", shown)
	}
	a.Watching(false)
	time.Sleep(1300 * time.Millisecond)
	hidden := count() - shown
	if hidden < 2 || hidden > 6 {
		t.Fatalf("hidden window: %d updates in 1.3 s with one every 0.3 s", hidden)
	}
	before := count()
	a.Watching(true) // shown again: everything at once
	mu.Lock()
	last := got[len(got)-1]
	mu.Unlock()
	if count() != before+1 || !last.Full {
		t.Fatalf("shown again: no full update at once (%d new, full %v)", count()-before, last.Full)
	}
}
