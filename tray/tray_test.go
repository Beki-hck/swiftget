package tray

import (
	"testing"
)

// The icon appears and goes away again without leaving anything behind, and
// SwiftGet's own icon file is understood by Windows.
func TestStartClose(t *testing.T) {
	ico := Icon()
	if iconFrom(ico) == 0 {
		t.Fatal("Windows did not understand the icon file")
	}
	tr, err := Start("SwiftGet test", ico, nil, []Item{{Label: "Show SwiftGet"}, {}, {Label: "Quit"}})
	if err != nil {
		t.Fatal(err)
	}
	tr.SetTip("SwiftGet: 2 downloading")
	if !tr.alive {
		t.Fatal("not shown")
	}
	tr.Close()
	tr.Close() // twice is fine
	tr.Notify("SwiftGet", "no icon: nothing happens") // (a real message is not shown in tests)
	var none *Tray
	none.Notify("SwiftGet", "no tray at all")
	if tr.alive {
		t.Fatal("icon left behind")
	}
	// A second one after the first (the class is registered once).
	tr2, err := Start("again", ico, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	tr2.Close()
}
