package bridge

import (
	"testing"

	"swiftget/engine"
)

func TestTrayTip(t *testing.T) {
	for _, c := range []struct {
		s    engine.Snapshot
		want string
	}{
		{engine.Snapshot{}, "SwiftGet"},
		{engine.Snapshot{Running: 2, TotalSpeed: 1.5 * (1 << 20)}, "SwiftGet: 2 downloading, 1.5 MB/s"},
		{engine.Snapshot{Running: 1, TotalSpeed: 300 * 1024, Waiting: 4}, "SwiftGet: 1 downloading, 300 KB/s"},
		{engine.Snapshot{Waiting: 3}, "SwiftGet: 3 waiting"},
		{engine.Snapshot{Waiting: 3, Outside: true}, "SwiftGet: 3 waiting for the time you set"},
	} {
		if got := TrayTip(c.s); got != c.want {
			t.Errorf("got %q, want %q", got, c.want)
		}
	}
}

func TestKeepInTraySetting(t *testing.T) {
	a, m := newTestApp(t)
	if !a.KeepInTray() {
		t.Fatal("closing the window must keep SwiftGet running unless chosen otherwise")
	}
	s := m.Settings()
	s.QuitOnClose = true
	if _, err := m.SetSettings(s); err != nil {
		t.Fatal(err)
	}
	if a.KeepInTray() {
		t.Fatal("setting not kept")
	}
}
