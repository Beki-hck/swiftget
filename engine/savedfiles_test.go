package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A list and settings written twice: the file and the copy before it (.bak).
func savedTwice(t *testing.T) (dir string) {
	t.Helper()
	root := t.TempDir()
	dir = filepath.Join(root, "data")
	m, err := New(testOptions(dir))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.SetSettings(Settings{DownloadDir: filepath.Join(root, "dl"), Connections: 5, MaxActive: 2, AskWhere: false}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.SetSettings(Settings{DownloadDir: filepath.Join(root, "dl"), Connections: 6, MaxActive: 2, AskWhere: false}); err != nil {
		t.Fatal(err)
	}
	m.Close()
	list := `{"downloads":[{"id":"a1","url":"http://127.0.0.1:1/a.bin","fileName":"a.bin","dir":"` + filepath.ToSlash(root) + `","size":10,"status":"paused","added":"2026-12-21T09:00:00Z"}]}`
	if err := writeKept(filepath.Join(dir, "downloads.json"), []byte(list)); err != nil {
		t.Fatal(err)
	}
	if err := writeKept(filepath.Join(dir, "downloads.json"), []byte(list)); err != nil {
		t.Fatal(err)
	}
	return dir
}

func reopen(t *testing.T, dir string, safe bool) *Manager {
	t.Helper()
	o := testOptions(dir)
	o.SafeStart = safe
	m, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	return m
}

func TestDamagedListUsesTheCopyBefore(t *testing.T) {
	dir := savedTwice(t)
	// A power cut at a bad moment: the file is there but full of zeros.
	_ = os.WriteFile(filepath.Join(dir, "downloads.json"), make([]byte, 300), 0o644)
	m := reopen(t, dir, false)
	if _, ok := m.Get("a1"); !ok {
		t.Fatal("the list was lost: the copy before was not used")
	}
	if r := m.Recovered(); len(r) != 1 || !strings.Contains(r[0], "list file was damaged") {
		t.Fatalf("not told: %q", r)
	}
	if _, err := os.Stat(filepath.Join(dir, "downloads.json.broken")); err != nil {
		t.Fatal("the damaged file was not kept")
	}
}

func TestDamagedSettingsUseTheCopyBefore(t *testing.T) {
	dir := savedTwice(t)
	p := filepath.Join(dir, "settings.json")
	_ = writeKept(p, []byte(`{"downloadDir": "D:\\Downloads", "connections": 5, "maxActive": 2}`))
	_ = writeKept(p, []byte(`{"downloadDir": "D:\\Downloads", "connections": 6, "maxActive": 2}`))
	_ = os.WriteFile(p, []byte(`{"downloadDir": "D:\\Dow`), 0o644) // cut off
	m := reopen(t, dir, false)
	if s := m.Settings(); s.Connections != 5 {
		t.Fatalf("settings not taken from the copy before: %d connections", s.Connections)
	}
	if r := m.Recovered(); len(r) != 1 || !strings.Contains(r[0], "settings file was damaged") {
		t.Fatalf("not told: %q", r)
	}
}

func TestClosedBetweenTheTwoRenamesLosesNothing(t *testing.T) {
	dir := savedTwice(t)
	// writeKept moved the file to .bak, then SwiftGet stopped before the new one went in.
	_ = os.Remove(filepath.Join(dir, "downloads.json"))
	m := reopen(t, dir, false)
	if _, ok := m.Get("a1"); !ok {
		t.Fatal("the list was lost")
	}
	if r := m.Recovered(); len(r) != 0 {
		t.Fatalf("nothing was damaged, but the window is told %q", r)
	}
}

func TestBothBrokenStartsNewAndKeepsTheBrokenOne(t *testing.T) {
	dir := savedTwice(t)
	for _, f := range []string{"downloads.json", "downloads.json.bak"} {
		_ = os.WriteFile(filepath.Join(dir, f), []byte("{not json"), 0o644)
	}
	m := reopen(t, dir, false)
	if len(m.Snapshot().Downloads) != 0 {
		t.Fatal("a broken list gave downloads")
	}
	if r := m.Recovered(); len(r) != 1 || !strings.Contains(r[0], "downloads.json.broken") {
		t.Fatalf("not told: %q", r)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "downloads.json.broken")); string(b) != "{not json" {
		t.Fatal("the damaged file was not kept as it was")
	}
}

func TestSafeStartStartsNothing(t *testing.T) {
	dir := savedTwice(t)
	b, _ := os.ReadFile(filepath.Join(dir, "downloads.json"))
	_ = os.WriteFile(filepath.Join(dir, "downloads.json"), []byte(strings.Replace(string(b), `"paused"`, `"running"`, 1)), 0o644)
	m := reopen(t, dir, true)
	if d, _ := m.Get("a1"); d.Status != StatusPaused {
		t.Fatalf("after crashes, a download that was running is %s (should wait paused)", d.Status)
	}
}
