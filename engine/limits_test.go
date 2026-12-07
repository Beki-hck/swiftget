package engine

import (
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// The shared speed limit holds all connections together to the limit.
func TestSpeedLimitAllTogether(t *testing.T) {
	data := newData(2 << 20)
	site := &fakeSite{}
	site.set(data)
	srv := startSite(t, site)
	root := t.TempDir()
	m := newManager(t, root, 8)
	s := m.Settings()
	s.SpeedLimit = 512 << 10
	if _, err := m.SetSettings(s); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	id := add(t, m, srv.URL+"/limited.bin")
	mustFinish(t, m, id, data, 30*time.Second)
	// 2 MB at 512 KB/s: about 4 s (the first quarter second may come at once).
	if el := time.Since(start); el < 3*time.Second || el > 10*time.Second {
		t.Fatalf("2 MB at a 512 KB/s limit took %v", el)
	}
	// Taking the limit off makes it fast again.
	s.SpeedLimit = 0
	if _, err := m.SetSettings(s); err != nil {
		t.Fatal(err)
	}
	start = time.Now()
	mustFinish(t, m, add(t, m, srv.URL+"/fast.bin"), data, 30*time.Second)
	if el := time.Since(start); el > 3*time.Second {
		t.Fatalf("with no limit it took %v", el)
	}
}

// One download can get its own limit, also while it runs.
func TestOwnSpeedLimit(t *testing.T) {
	data := newData(1 << 20)
	site := &fakeSite{}
	site.set(data)
	srv := startSite(t, site)
	m := newManager(t, t.TempDir(), 4)
	id := add(t, m, srv.URL+"/own.bin")
	m.SetLimit(id, 256<<10)
	start := time.Now()
	d := mustFinish(t, m, id, data, 30*time.Second)
	if el := time.Since(start); el < 2500*time.Millisecond {
		t.Fatalf("1 MB at its own 256 KB/s limit took only %v", el)
	}
	if d.Limit != 256<<10 {
		t.Fatalf("limit kept: %d", d.Limit)
	}
	var v View
	for _, x := range m.Snapshot().Downloads {
		if x.ID == id {
			v = x
		}
	}
	if v.Limit != 256<<10 {
		t.Fatalf("window not told the limit: %d", v.Limit)
	}
}

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.now }
func (c *fakeClock) Set(h, min int) {
	c.mu.Lock()
	c.now = time.Date(2026, 12, 4, h, min, 0, 0, time.Local)
	c.mu.Unlock()
}
func clockAt(h, min int) *fakeClock { c := &fakeClock{}; c.Set(h, min); return c }

// The schedule: downloads wait for the set time, run in it, and go back to
// waiting when it is over (keeping what they have).
func TestSchedule(t *testing.T) {
	data := newData(1 << 20)
	site := &fakeSite{rate: 128 << 10} // slow, so it is still running when the time is over
	site.set(data)
	srv := startSite(t, site)
	root := t.TempDir()
	clk := clockAt(12, 0)
	opt := testOptions(filepath.Join(root, "data"))
	opt.Now = clk.Now
	m, err := New(opt)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	if _, err := m.SetSettings(Settings{DownloadDir: filepath.Join(root, "dl"), Connections: 2, MaxActive: 3, ScheduleOn: true, ScheduleFrom: "23:30", ScheduleTo: "06:00"}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.SetSettings(Settings{DownloadDir: filepath.Join(root, "dl"), ScheduleOn: true, ScheduleFrom: "1am", ScheduleTo: "06:00"}); err == nil {
		t.Fatal("a time written wrongly was taken")
	}
	id := add(t, m, srv.URL+"/night.bin")
	time.Sleep(300 * time.Millisecond)
	d, _ := m.Get(id)
	if d.Status != StatusWaiting || !strings.Contains(d.Note, "23:30 to 06:00") {
		t.Fatalf("at noon: status %s, note %q", d.Status, d.Note)
	}
	clk.Set(23, 45) // the night begins
	waitFor(t, "it starts at 23:45", 5*time.Second, func() bool { d, _ := m.Get(id); return d.Status == StatusRunning })
	waitFor(t, "some bytes", 10*time.Second, func() bool { d, _ := m.Get(id); return d.Downloaded() > 100<<10 })
	clk.Set(6, 0) // morning: it stops and waits again
	waitFor(t, "back to waiting at 06:00", 5*time.Second, func() bool { d, _ := m.Get(id); return d.Status == StatusWaiting })
	d, _ = m.Get(id)
	had := d.Downloaded()
	if had == 0 || !strings.Contains(d.Note, "Waiting for the time you set") {
		t.Fatalf("kept %d bytes, note %q", had, d.Note)
	}
	time.Sleep(300 * time.Millisecond)
	if d, _ := m.Get(id); d.Status != StatusWaiting {
		t.Fatalf("started outside the time: %s", d.Status)
	}
	clk.Set(2, 0) // next night: it finishes, from where it was
	mustFinish(t, m, id, data, 30*time.Second)
	// Switching the schedule off lets everything run at any time.
	s := m.Settings()
	s.ScheduleOn = false
	clk.Set(12, 0)
	if _, err := m.SetSettings(s); err != nil {
		t.Fatal(err)
	}
	site2 := &fakeSite{}
	site2.set(data)
	srv2 := startSite(t, site2)
	mustFinish(t, m, add(t, m, srv2.URL+"/day.bin"), data, 20*time.Second)
}

func TestScheduleOpen(t *testing.T) {
	at := func(h, m int) time.Time { return time.Date(2026, 1, 1, h, m, 0, 0, time.Local) }
	night := Settings{ScheduleOn: true, ScheduleFrom: "23:00", ScheduleTo: "07:00"}
	day := Settings{ScheduleOn: true, ScheduleFrom: "09:00", ScheduleTo: "17:30"}
	for _, c := range []struct {
		s    Settings
		h, m int
		want bool
	}{
		{night, 23, 0, true}, {night, 3, 0, true}, {night, 6, 59, true}, {night, 7, 0, false}, {night, 12, 0, false},
		{day, 9, 0, true}, {day, 17, 29, true}, {day, 17, 30, false}, {day, 8, 59, false},
		{Settings{}, 12, 0, true},
	} {
		if got := scheduleOpen(c.s, at(c.h, c.m)); got != c.want {
			t.Errorf("%s-%s at %02d:%02d: %v", c.s.ScheduleFrom, c.s.ScheduleTo, c.h, c.m, got)
		}
	}
}
