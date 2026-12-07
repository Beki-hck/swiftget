package engine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// askManager is a test engine with "Ask where to save" switched on.
func askManager(t *testing.T, root string) *Manager {
	t.Helper()
	m := newManager(t, root, 4)
	s := m.Settings()
	s.AskWhere = true
	if _, err := m.SetSettings(s); err != nil {
		t.Fatal(err)
	}
	return m
}

func addAsking(t *testing.T, m *Manager, url string) string {
	t.Helper()
	id, err := m.AddWith(AddOptions{URL: url, Ask: true})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func status(m *Manager, id string) Status { d, _ := m.Get(id); return d.Status }

// The whole "Save file" path: the download waits, the box learns the real
// name and size, the user picks another name and folder and ticks "always
// here"; the file lands there, and the next file of that type is suggested
// (and, with asking off, saved) in the same folder.
func TestAskWhereToSaveAndRemember(t *testing.T) {
	root := t.TempDir()
	site := &fakeSite{disposition: `attachment; filename="Annual report.pdf"`}
	data := newData(300 << 10)
	site.set(data)
	srv := startSite(t, site)
	m := askManager(t, root)

	id := addAsking(t, m, srv.URL+"/download?id=7")
	if s := status(m, id); s != StatusAsking {
		t.Fatalf("status = %s, want asking", s)
	}
	waitFor(t, "the size and name", 10*time.Second, func() bool { p, _ := m.Plan(id, "", ""); return !p.Checking && p.Size >= 0 })
	time.Sleep(300 * time.Millisecond)
	if s := status(m, id); s != StatusAsking {
		t.Fatalf("it started before the user chose a folder (status %s)", s)
	}
	p, err := m.Plan(id, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != "Annual report.pdf" || p.Size != int64(len(data)) || p.Category != "Documents" {
		t.Fatalf("plan = %+v, want the site's name and size, Documents", p)
	}
	if want := filepath.Join(root, "dl", "Documents"); p.Dir != want {
		t.Fatalf("suggested folder %q, want %q", p.Dir, want)
	}

	work := filepath.Join(root, "Work papers")
	if err := m.Confirm(id, "Report 2026.pdf", work, true, true); err != nil {
		t.Fatal(err)
	}
	d := mustFinish(t, m, id, data, 20*time.Second)
	if want := filepath.Join(work, "Report 2026.pdf"); d.SavedAs != want {
		t.Fatalf("saved as %q, want %q", d.SavedAs, want)
	}

	// Remembered, on disk too.
	var s Settings
	b, _ := os.ReadFile(m.settingsPath())
	if err := json.Unmarshal(b, &s); err != nil || s.Folders["Documents"] != work {
		t.Fatalf("settings.json folders = %v (%v), want Documents -> %s", s.Folders, err, work)
	}
	id2 := addAsking(t, m, srv.URL+"/other.docx")
	if p2, _ := m.Plan(id2, "", ""); p2.Dir != work || !p2.Remembered {
		t.Fatalf("next document suggested %q (remembered=%v), want %q", p2.Dir, p2.Remembered, work)
	}
	// Changing the name to another type suggests that type's folder.
	if p3, _ := m.Plan(id2, "song.mp3", ""); p3.Dir != filepath.Join(root, "dl", "Music") || p3.Category != "Music" {
		t.Fatalf("for an .mp3 it suggested %q (%s)", p3.Dir, p3.Category)
	}
	m.Remove(id2, true)

	// Asking switched off: the next document goes straight to the remembered folder.
	s = m.Settings()
	s.AskWhere = false
	if _, err := m.SetSettings(s); err != nil {
		t.Fatal(err)
	}
	site.mu.Lock() // a request of the removed download may still arrive
	site.disposition = `attachment; filename="second.pdf"`
	site.mu.Unlock()
	id3 := addAsking(t, m, srv.URL+"/download?id=8")
	d3 := mustFinish(t, m, id3, data, 20*time.Second)
	if want := filepath.Join(work, "second.pdf"); d3.SavedAs != want {
		t.Fatalf("with asking off it saved to %q, want %q", d3.SavedAs, want)
	}
}

// A name already used in that folder is shown before it starts, and the new
// file never overwrites the old one.
func TestAskWarnsAboutSameName(t *testing.T) {
	root := t.TempDir()
	site := &fakeSite{}
	data := newData(64 << 10)
	site.set(data)
	srv := startSite(t, site)
	m := askManager(t, root)
	dir := filepath.Join(root, "dl", "Documents")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(dir, "notes.pdf")
	if err := os.WriteFile(old, []byte("my old notes"), 0o644); err != nil {
		t.Fatal(err)
	}
	id := addAsking(t, m, srv.URL+"/notes.pdf")
	p, _ := m.Plan(id, "", "")
	if !p.Exists || p.SaveAs != "notes (1).pdf" {
		t.Fatalf("plan = %+v, want a warning and the name notes (1).pdf", p)
	}
	if err := m.Confirm(id, "notes.pdf", dir, false, true); err != nil {
		t.Fatal(err)
	}
	d := mustFinish(t, m, id, data, 20*time.Second)
	if filepath.Base(d.SavedAs) != "notes (1).pdf" {
		t.Fatalf("saved as %s", d.SavedAs)
	}
	if b, _ := os.ReadFile(old); string(b) != "my old notes" {
		t.Fatal("the old file was overwritten")
	}
	if m.Settings().Folders["Documents"] != "" {
		t.Fatal("a folder was remembered although the box was not ticked")
	}
}

// "Later" keeps it paused; it survives a restart while still asking; bad
// answers are explained; a decided download cannot be decided twice.
func TestAskLaterRestartAndMistakes(t *testing.T) {
	root := t.TempDir()
	site := &fakeSite{}
	data := newData(128 << 10)
	site.set(data)
	srv := startSite(t, site)
	m := askManager(t, root)

	id := addAsking(t, m, srv.URL+"/a.zip")
	for _, c := range []struct{ name, dir string }{{"", root}, {"a.zip", "relative\\folder"}, {"a.zip", ""}} {
		if err := m.Confirm(id, c.name, c.dir, false, true); err == nil {
			t.Fatalf("Confirm(%q, %q) was accepted", c.name, c.dir)
		}
	}
	if err := m.Confirm(id, "a.zip", filepath.Join(root, "later"), false, false); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	if s := status(m, id); s != StatusPaused {
		t.Fatalf("after Later status = %s, want paused", s)
	}
	if err := m.Confirm(id, "a.zip", root, false, true); err == nil {
		t.Fatal("a download that was already decided was decided again")
	}
	m.Resume(id)
	mustFinish(t, m, id, data, 20*time.Second)

	// Still asking when SwiftGet closes: still asking when it opens again.
	id2 := addAsking(t, m, srv.URL+"/b.zip")
	m.Close()
	m2, err := New(testOptions(filepath.Join(root, "data")))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m2.Close)
	time.Sleep(300 * time.Millisecond)
	if s := status(m2, id2); s != StatusAsking {
		t.Fatalf("after reopening status = %s, want asking", s)
	}
	if p, _ := m2.Plan(id2, "", ""); p.Name != "b.zip" {
		t.Fatalf("after reopening the name is %q", p.Name)
	}
	// Plain Add (several links, the tests, the old way) never asks.
	if s := status(m2, add(t, m2, srv.URL+"/c.zip")); s == StatusAsking {
		t.Fatal("a plain Add asked")
	}
}

// Remembered folders that make no sense are dropped instead of used.
func TestRememberedFoldersAreChecked(t *testing.T) {
	root := t.TempDir()
	m := newManager(t, root, 4)
	s := m.Settings()
	s.Folders = map[string]string{"Documents": filepath.Join(root, "docs"), "Music": "not\\a\\full\\path", "Secrets": filepath.Join(root, "x")}
	got, err := m.SetSettings(s)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Folders) != 1 || got.Folders["Documents"] != filepath.Join(root, "docs") {
		t.Fatalf("folders kept = %v, want only Documents", got.Folders)
	}
}

// "Grab from page" puts files in a folder of its own; the file keeps the
// site's name, and a folder that is not a full path is refused.
func TestAddIntoChosenFolder(t *testing.T) {
	root := t.TempDir()
	site := &fakeSite{disposition: `attachment; filename="guide.pdf"`}
	data := newData(100 << 10)
	site.set(data)
	srv := startSite(t, site)
	m := askManager(t, root) // asking is on, but a chosen folder never asks
	dir := filepath.Join(root, "Grabbed", "Coffee", "Documents")
	id, err := m.AddWith(AddOptions{URL: srv.URL + "/dl?x=1", Dir: dir, Ask: true})
	if err != nil {
		t.Fatal(err)
	}
	d := mustFinish(t, m, id, data, 20*time.Second)
	if want := filepath.Join(dir, "guide.pdf"); d.SavedAs != want {
		t.Fatalf("saved as %q, want %q", d.SavedAs, want)
	}
	if _, err := m.AddWith(AddOptions{URL: srv.URL + "/a", Dir: `relative\dir`}); err == nil {
		t.Fatal("a folder that is not a full path was accepted")
	}
}

// Saves of the settings at the same moment never let an older copy win in
// the file (the window lost "welcomed" this way while the speed mode saved).
func TestSettingsSavesInOrder(t *testing.T) {
	m := newManager(t, t.TempDir(), 4)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 200; i++ {
			_ = m.SetSpeedMode([]string{ModeFull, ModeBrowse, ModeSlow}[i%3])
		}
	}()
	s := m.Settings()
	s.Welcomed = true
	if _, err := m.SetSettings(s); err != nil {
		t.Fatal(err)
	}
	<-done
	b, _ := os.ReadFile(m.settingsPath())
	var got Settings
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if got.SpeedMode != m.Settings().SpeedMode {
		t.Fatalf("the file has speed mode %q, the engine %q", got.SpeedMode, m.Settings().SpeedMode)
	}
	if !got.Welcomed && m.Settings().Welcomed {
		t.Fatal("the file lost welcomed")
	}
}
