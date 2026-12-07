package bridge

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWatchFolderMovesWhatItCannotAdd(t *testing.T) {
	a, m := newTestApp(t)
	dir := filepath.Join(t.TempDir(), "Torrent files")
	os.MkdirAll(dir, 0o755)
	s := m.Settings()
	s.WatchFolder = dir
	if _, err := m.SetSettings(s); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(dir, "broken.torrent")
	os.WriteFile(f, []byte("not a torrent"), 0o644)
	os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("leave me"), 0o644)
	if got := a.checkWatchFolder(); len(got) != 0 {
		t.Fatalf("a brand-new file was taken while it may still be written: %v", got)
	}
	old := time.Now().Add(-5 * time.Second)
	os.Chtimes(f, old, old)
	a.checkWatchFolder()
	if _, err := os.Stat(f); err == nil {
		t.Fatal("not moved")
	}
	why, err := os.ReadFile(filepath.Join(dir, "Could not add", "broken.torrent - why.txt"))
	if err != nil || len(why) == 0 {
		t.Fatalf("no note: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "notes.txt")); err != nil {
		t.Fatal("another file was touched")
	}
	s.WatchFolder = "relative/path"
	if _, err := m.SetSettings(s); err == nil {
		t.Fatal("a folder that is not a full path was taken")
	}
}
