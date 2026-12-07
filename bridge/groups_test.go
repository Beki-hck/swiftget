package bridge

import (
	"testing"
	"time"
)

func TestGroups(t *testing.T) {
	a, m := newTestApp(t)
	r := a.Add("http://127.0.0.1:1/photo[1-3].jpg\nhttp://127.0.0.1:1/alone.zip")
	if r.Added != 4 {
		t.Fatalf("%+v", r)
	}
	sets := map[string]int{}
	for _, v := range m.Snapshot().Downloads {
		sets[v.Set]++
	}
	if sets["photo[1-3].jpg"] != 3 || sets[""] != 1 {
		t.Fatalf("groups: %v", sets)
	}
	if err := a.RenameGroup("photo[1-3].jpg", "  "); err == nil {
		t.Fatal("empty name accepted")
	}
	_ = a.RenameGroup("photo[1-3].jpg", "Holiday photos")
	a.PauseGroup("Holiday photos")
	for _, id := range a.groupIDs("Holiday photos") {
		m.Wait(id, 5*time.Second) // a running one stops a moment later
	}
	var lone string
	for _, v := range m.Snapshot().Downloads {
		if v.Set == "Holiday photos" && v.Status != "paused" {
			t.Fatalf("not paused: %+v", v.Status)
		}
		if v.Set == "" {
			lone = v.ID
		}
	}
	a.SetGroup([]string{lone}, "Holiday photos")
	if n := len(a.groupIDs("Holiday photos")); n != 4 {
		t.Fatalf("want 4 in the group, got %d", n)
	}
	a.RemoveGroup("Holiday photos", false)
	if n := len(m.Snapshot().Downloads); n != 0 {
		t.Fatalf("%d left", n)
	}
}
