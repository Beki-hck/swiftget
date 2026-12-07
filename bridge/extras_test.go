package bridge

import (
	"path/filepath"
	"sync"
	"testing"
	"time"

	"swiftget/engine"
)

func TestClipLink(t *testing.T) {
	for in, want := range map[string]string{
		"https://example.com/files/setup.exe":         "https://example.com/files/setup.exe",
		"  https://example.com/a/Movie.MKV?x=1  ":     "https://example.com/a/Movie.MKV?x=1",
		"magnet:?xt=urn:btih:abc":                     "magnet:?xt=urn:btih:abc",
		"https://example.com/game.torrent":            "https://example.com/game.torrent",
		"https://www.youtube.com/watch?v=dQw4w9WgXcQ": "https://www.youtube.com/watch?v=dQw4w9WgXcQ",
		"https://example.com/":                        "",
		"https://example.com/article.html":            "",
		"https://example.com/photo.jpg":               "",
		"hello world":                                 "",
		"see https://example.com/a.zip here":          "",
		"ftp://example.com/a.zip":                     "ftp://example.com/a.zip",
		"ftp://example.com/folder/":                   "",
	} {
		if got := ClipLink(in); got != want {
			t.Errorf("ClipLink(%q) = %q, want %q", in, got, want)
		}
	}
}

// The watcher offers a newly copied download link only while switched on,
// never what was copied before it was on, never twice, never a link already
// in the list.
func TestClipWatch(t *testing.T) {
	root := t.TempDir()
	m, err := engine.New(engine.Options{DataDir: filepath.Join(root, "data")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	s := engine.Settings{DownloadDir: filepath.Join(root, "dl"), Connections: 2, MaxActive: 3}
	if _, err := m.SetSettings(s); err != nil {
		t.Fatal(err)
	}
	a := New(m)
	var mu sync.Mutex
	clip := "https://example.com/old.zip"
	var offered []string
	set := func(v string) { mu.Lock(); clip = v; mu.Unlock() }
	stop := StartClipWatch(a, func() string { mu.Lock(); defer mu.Unlock(); return clip }, func(l string) {
		mu.Lock()
		offered = append(offered, l)
		mu.Unlock()
	})
	defer stop()
	got := func() []string { mu.Lock(); defer mu.Unlock(); return append([]string(nil), offered...) }

	set("https://example.com/off.zip") // off: not offered
	time.Sleep(1500 * time.Millisecond)
	s.WatchClipboard = true
	if _, err := m.SetSettings(s); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1500 * time.Millisecond) // turned on: what is there now is not offered
	set("just some text")
	time.Sleep(1500 * time.Millisecond)
	set("https://example.com/new.zip")
	time.Sleep(1500 * time.Millisecond)
	if g := got(); len(g) != 1 || g[0] != "https://example.com/new.zip" {
		t.Fatalf("offered %v", g)
	}
	if _, err := m.Add("https://example.com/listed.zip"); err != nil {
		t.Fatal(err)
	}
	set("https://example.com/listed.zip") // already in the list
	time.Sleep(1500 * time.Millisecond)
	if g := got(); len(g) != 1 {
		t.Fatalf("offered %v", g)
	}
}
