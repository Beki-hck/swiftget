package bridge

import (
	"path/filepath"

	"strings"
	"swiftget/engine"
	"testing"
)

func TestExpandLinks(t *testing.T) {
	got, err := ExpandLinks("https://s.com/img[001-003].jpg\n\n# note\nhttps://s.com/part[a-c].zip\nhttps://s.com/x.zip\nhttps://s.com/x.zip")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"https://s.com/img001.jpg", "https://s.com/img002.jpg", "https://s.com/img003.jpg",
		"https://s.com/parta.zip", "https://s.com/partb.zip", "https://s.com/partc.zip", "https://s.com/x.zip"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("got %v", got)
	}
	// no padding, counting down, two ranges in one line
	got, _ = ExpandLinks("https://s.com/s[2-1]/e[8-10].mp4")
	if strings.Join(got, " ") != "https://s.com/s2/e8.mp4 https://s.com/s2/e9.mp4 https://s.com/s2/e10.mp4 https://s.com/s1/e8.mp4 https://s.com/s1/e9.mp4 https://s.com/s1/e10.mp4" {
		t.Fatalf("got %v", got)
	}
	// brackets that are not a range stay as they are
	got, _ = ExpandLinks("https://s.com/a[x].zip")
	if len(got) != 1 || got[0] != "https://s.com/a[x].zip" {
		t.Fatalf("got %v", got)
	}
	if _, err := ExpandLinks("https://s.com/f[1-99999].zip"); err == nil {
		t.Fatal("a huge range must be refused")
	}
	if _, err := ExpandLinks("https://s.com/f[1-100][1-100].zip"); err == nil {
		t.Fatal("10,000 links must be refused")
	}
	if _, err := ExpandLinks("https://s.com/f[a-Z].zip"); err == nil {
		t.Fatal("mixed letters must be refused")
	}
}

func TestBatchPreviewAndDuplicates(t *testing.T) {
	a, _ := newTestApp(t)
	b := a.BatchPreview("http://127.0.0.1:1/f[01-12].bin")
	if !b.Batch || b.Count != 12 || b.First != "http://127.0.0.1:1/f01.bin" || b.Last != "http://127.0.0.1:1/f12.bin" {
		t.Fatalf("preview %+v", b)
	}
	if b := a.BatchPreview("http://127.0.0.1:1/one.bin"); b.Batch || b.Count != 1 {
		t.Fatalf("preview %+v", b)
	}
	r := a.Add("http://127.0.0.1:1/f[1-3].bin")
	if r.Added != 3 {
		t.Fatalf("added %+v", r)
	}
	d := a.Duplicates([]string{"http://127.0.0.1:1/f2.bin", "http://127.0.0.1:1/new.bin"})
	if len(d) != 1 || d[0].Link != "http://127.0.0.1:1/f2.bin" || d[0].ID != r.IDs[1] {
		t.Fatalf("duplicates %+v", d)
	}
}

func newTestApp(t *testing.T) (*App, *engine.Manager) {
	t.Helper()
	root := t.TempDir()
	m, err := engine.New(engine.Options{DataDir: filepath.Join(root, "data")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	if _, err := m.SetSettings(engine.Settings{DownloadDir: filepath.Join(root, "dl"), Connections: 2, MaxActive: 3}); err != nil {
		t.Fatal(err)
	}
	return New(m), m
}
