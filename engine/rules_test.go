package engine

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestShowOf(t *testing.T) {
	for in, want := range map[string]string{
		"The.Tea.Show.S01E02.1080p.mkv": "The Tea Show",
		"tea_garden - s2e10.mp4":        "tea garden",
		"Holiday.2019.mkv":              "",
		"S01E02.mkv":                    "",
	} {
		if got := ShowOf(in); got != want {
			t.Errorf("ShowOf(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPickDirAndConns(t *testing.T) {
	s := Settings{DownloadDir: `D:\dl`, Connections: 8, TVShows: true,
		Sites: []SiteRule{{Host: "example.com", Connections: 2, Folder: `D:\ex`}, {Host: "cdn.example.com", Connections: 16}},
		Rules: []FolderRule{{Contains: "invoice", Folder: `D:\Work`}}}
	cases := []struct{ name, link, want string }{
		{"a.zip", "https://www.example.com/a.zip", `D:\ex`},
		{"a.zip", "https://dl.example.com/a.zip", `D:\ex`},
		{"Invoice-May.pdf", "https://other.org/x", `D:\Work`},
		{"The.Tea.Show.S01E02.mkv", "https://other.org/x", `D:\dl\TV Shows\The Tea Show`},
		{"The.Tea.Show.S01E02.srt", "https://other.org/x", `D:\dl\Other`},
		{"song.mp3", "https://other.org/x", `D:\dl\Music`},
	}
	for _, c := range cases {
		if got := pickDir(s, c.name, c.link); got != c.want {
			t.Errorf("pickDir(%q, %q) = %q, want %q", c.name, c.link, got, c.want)
		}
	}
	if n := connsFor(s, "https://example.com/x"); n != 2 {
		t.Fatalf("example.com: %d", n)
	}
	if n := connsFor(s, "https://cdn.example.com/x"); n != 16 {
		t.Fatalf("cdn: %d (the longer site name wins)", n)
	}
	if n := connsFor(s, "https://else.net/x"); n != 8 {
		t.Fatalf("else: %d", n)
	}
	bad := Settings{Sites: []SiteRule{{Host: "x.com", Folder: "relative"}}}
	if cleanRules(&bad) == nil {
		t.Fatal("a folder that is not a full path was accepted")
	}
	ok := Settings{Sites: []SiteRule{{Host: " https://WWW.Tea.com/page ", Connections: 4}, {Host: "empty.com"}},
		Rules: []FolderRule{{}}}
	if err := cleanRules(&ok); err != nil || len(ok.Sites) != 1 || ok.Sites[0].Host != "tea.com" || len(ok.Rules) != 0 {
		t.Fatalf("%v %+v", err, ok)
	}
}

func TestSiteFolderAndHistory(t *testing.T) {
	site := &fakeSite{}
	site.set(newData(200 << 10))
	srv := startSite(t, site)
	root := t.TempDir()
	m := newManager(t, root, 4)
	s := m.Settings()
	s.Sites = []SiteRule{{Host: "127.0.0.1", Folder: filepath.Join(root, "From local")}}
	if _, err := m.SetSettings(s); err != nil {
		t.Fatal(err)
	}
	id := add(t, m, srv.URL+"/report.bin")
	d := mustFinish(t, m, id, site.data, 20*time.Second)
	if d.Dir != filepath.Join(root, "From local") {
		t.Fatalf("dir %q", d.Dir)
	}
	m.Remove(id, false)
	var h []HistoryItem
	for i := 0; i < 50 && len(h) == 0; i++ { // written a moment later
		time.Sleep(20 * time.Millisecond)
		h = m.History("report", 10)
	}
	if len(h) != 1 || h[0].Name != "report.bin" || !h[0].Exists || h[0].Link != srv.URL+"/report.bin" || h[0].Kind != "file" {
		t.Fatalf("history %+v", h)
	}
	if len(m.History("nothing like it", 10)) != 0 {
		t.Fatal("wrong words matched")
	}
	if err := m.ClearHistory(); err != nil || len(m.History("", 10)) != 0 {
		t.Fatal("not cleared")
	}
}

func zipOf(t *testing.T, files map[string]string) []byte {
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for n, body := range files {
		f, err := w.Create(n)
		if err != nil {
			t.Fatal(err)
		}
		f.Write([]byte(body))
	}
	w.Close()
	return b.Bytes()
}

func TestUnzipByItself(t *testing.T) {
	site := &fakeSite{}
	site.set(zipOf(t, map[string]string{"readme.txt": "hello", "data/tea.txt": "green"}))
	srv := startSite(t, site)
	root := t.TempDir()
	m := newManager(t, root, 2)
	s := m.Settings()
	s.Unzip = true
	m.SetSettings(s)
	id := add(t, m, srv.URL+"/Tea%20Pack.zip")
	mustFinish(t, m, id, site.data, 20*time.Second)
	var d Download
	for i := 0; i < 100; i++ {
		d, _ = m.Get(id)
		if d.Unpacked != "" && d.Unpacked != "-" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if d.Unpacked != filepath.Join(d.Dir, "Tea Pack") {
		t.Fatalf("unpacked %q note %q", d.Unpacked, d.Note)
	}
	if b, _ := os.ReadFile(filepath.Join(d.Unpacked, "data", "tea.txt")); string(b) != "green" {
		t.Fatalf("got %q", b)
	}

	// A zip that points outside its folder is refused.
	evil := filepath.Join(root, "evil.zip")
	os.WriteFile(evil, zipOf(t, map[string]string{"../../outside.txt": "x"}), 0o644)
	if err := unzipFile(evil, filepath.Join(root, "evil"), 1<<40); err == nil {
		t.Fatal("zip slip not refused")
	}
	if _, err := os.Stat(filepath.Join(root, "..", "outside.txt")); err == nil {
		t.Fatal("wrote outside")
	}
}

func TestIsArchive(t *testing.T) {
	for n, want := range map[string]bool{"a.zip": true, "Game.part1.rar": true, "Game.part01.rar": true, "Game.part2.rar": false,
		"Game.part10.rar": false, "x.rar": true, "x.7z": true, "x.7z.001": true, "x.7z.002": false, "x.exe": false, "x.r00": false} {
		if IsArchive(n) != want {
			t.Errorf("IsArchive(%q) = %v", n, !want)
		}
	}
	if unpackedName("Tea Quest.part1.rar") != "Tea Quest" || unpackedName("x.tar.gz") != "x" {
		t.Fatal(unpackedName("Tea Quest.part1.rar"))
	}
}

func TestMoveNextAndImport(t *testing.T) {
	root := t.TempDir()
	m := newManager(t, root, 2)
	s := m.Settings()
	s.MaxActive = 1
	m.SetSettings(s)
	// Links nobody answers: they wait their turn.
	a := add(t, m, "http://127.0.0.1:1/a.bin")
	b := add(t, m, "http://127.0.0.1:1/b.bin")
	c := add(t, m, "http://127.0.0.1:1/c.bin")
	for _, id := range []string{a, b, c} {
		m.Pause(id)
	}
	m.Move([]string{a}, c) // a goes on top
	var ids []string
	for _, v := range m.Snapshot().Downloads {
		ids = append(ids, v.ID)
	}
	if len(ids) != 3 || ids[0] != a || ids[1] != c || ids[2] != b {
		t.Fatalf("order %v (a=%s b=%s c=%s)", ids, a, b, c)
	}
	m.Move([]string{c}, "")
	ids = ids[:0]
	for _, v := range m.Snapshot().Downloads {
		ids = append(ids, v.ID)
	}
	if ids[2] != c {
		t.Fatalf("c not at the end: %v", ids)
	}
	m.DownloadNext(a)
	if d, _ := m.Get(a); d.Next.IsZero() || d.Status == StatusPaused {
		t.Fatalf("download next: %+v", d.Status)
	}

	exp := m.Export()
	m2 := newManager(t, t.TempDir(), 2)
	added, skipped := m2.Import(exp)
	if added != 3 || skipped != 0 {
		t.Fatalf("import %d %d", added, skipped)
	}
	for _, v := range m2.Snapshot().Downloads {
		if v.Status != StatusPaused {
			t.Fatalf("restored as %s", v.Status)
		}
	}
	if added, skipped := m2.Import(exp); added != 0 || skipped != 3 {
		t.Fatalf("second import %d %d", added, skipped)
	}
}

func TestUnzipWaitsForTheWholeGroupAnd7Zip(t *testing.T) {
	exe := SevenZip()
	if exe == "" {
		t.Skip("7-Zip not found")
	}
	root := t.TempDir()
	// A real .7z made by 7-Zip.
	src := filepath.Join(root, "src")
	os.MkdirAll(src, 0o755)
	os.WriteFile(filepath.Join(src, "setup.exe.txt"), []byte("install me"), 0o644)
	arch := filepath.Join(root, "Game.7z")
	if out, err := exec.Command(exe, "a", "-bd", arch, filepath.Join(src, "*")).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	packed, _ := os.ReadFile(arch)
	site := &fakeSite{}
	site.set(packed)
	slow := &fakeSite{rate: 64 << 10}
	slow.set(newData(150 << 10))
	srv, srv2 := startSite(t, site), startSite(t, slow)
	m := newManager(t, root, 2)
	s := m.Settings()
	s.Unzip = true
	m.SetSettings(s)
	a, err := m.AddWith(AddOptions{URL: srv.URL + "/Game.7z", Set: "Game"})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := m.AddWith(AddOptions{URL: srv2.URL + "/Game-extra.bin", Set: "Game"})
	mustFinish(t, m, a, site.data, 20*time.Second)
	if d, _ := m.Get(a); d.Unpacked != "" {
		t.Fatal("unpacked before the whole group was done")
	}
	mustFinish(t, m, b, slow.data, 20*time.Second)
	var d Download
	for i := 0; i < 200; i++ {
		d, _ = m.Get(a)
		if d.Unpacked != "" && d.Unpacked != "-" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if got, _ := os.ReadFile(filepath.Join(d.Unpacked, "setup.exe.txt")); string(got) != "install me" {
		t.Fatalf("unpacked %q note %q", d.Unpacked, d.Note)
	}
}

func TestHoldWhileFullScreen(t *testing.T) {
	slow := &fakeSite{rate: 128 << 10}
	slow.set(newData(400 << 10))
	srv := startSite(t, slow)
	m := newManager(t, t.TempDir(), 2)
	id := add(t, m, srv.URL+"/film.bin")
	for i := 0; i < 200; i++ {
		if d, _ := m.Get(id); d.Downloaded() > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	m.SetHold("a full-screen game or film runs")
	var d Download
	for i := 0; i < 200; i++ {
		d, _ = m.Get(id)
		if d.Status == StatusWaiting {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if d.Status != StatusWaiting || d.Note != "Waiting while a full-screen game or film runs." {
		t.Fatalf("held: %s %q", d.Status, d.Note)
	}
	if s := m.Snapshot(); s.Held == "" || s.Running != 0 {
		t.Fatalf("snapshot %+v", s.Held)
	}
	time.Sleep(300 * time.Millisecond)
	if d2, _ := m.Get(id); d2.Status != StatusWaiting {
		t.Fatalf("started while held: %s", d2.Status)
	}
	m.SetHold("")
	d = mustFinish(t, m, id, slow.data, 20*time.Second)
	if d.Note != "" {
		t.Fatalf("note left: %q", d.Note)
	}
}

func TestUnpackWithSavedPassword(t *testing.T) {
	exe := SevenZip()
	if exe == "" {
		t.Skip("7-Zip not found")
	}
	root := t.TempDir()
	src := filepath.Join(root, "src")
	os.MkdirAll(src, 0o755)
	os.WriteFile(filepath.Join(src, "secret.txt"), []byte("tea"), 0o644)
	for _, c := range []struct{ name, args string }{{"Locked.7z", "-mhe=on"}, {"Locked.zip", ""}} {
		arch := filepath.Join(root, c.name)
		args := []string{"a", "-bd", "-pfitgirl", arch, filepath.Join(src, "*")}
		if c.args != "" {
			args = append(args, c.args)
		}
		if out, err := exec.Command(exe, args...).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
		m := newManager(t, filepath.Join(root, c.name+"-data"), 1)
		// No saved password: a plain message, nothing left behind.
		m.unpack("x", arch, nil)
		dest := filepath.Join(root, "Locked")
		if _, err := os.Stat(dest); err == nil {
			t.Fatalf("%s: a folder was left after a wrong password", c.name)
		}
		// The right one among others.
		if err := sevenZip(context.Background(), arch, dest, []string{"wrong", "", "fitgirl"}); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if b, _ := os.ReadFile(filepath.Join(dest, "secret.txt")); string(b) != "tea" {
			t.Fatalf("%s: got %q", c.name, b)
		}
		os.RemoveAll(dest)
		err := sevenZip(context.Background(), arch, dest, []string{"nope"})
		if err == nil || !strings.Contains(err.Error(), "none of your saved passwords") {
			t.Fatalf("%s: %v", c.name, err)
		}
		os.RemoveAll(dest)
	}
	// A .zip with a password goes to 7-Zip with the saved passwords.
	if err := unzipFile(filepath.Join(root, "Locked.zip"), filepath.Join(root, "z"), 1<<40); !errors.Is(err, errZipPassword) {
		t.Fatalf("zip: %v", err)
	}
}

func TestSpeedModes(t *testing.T) {
	s := Settings{LinePeak: 1000 << 10}
	if effectiveLimit(s) != 0 {
		t.Fatal("full speed has a limit")
	}
	s.SpeedMode = ModeBrowse
	if got := effectiveLimit(s); got != 600<<10 {
		t.Fatalf("browse %d", got)
	}
	s.SpeedMode = ModeSlow
	if got := effectiveLimit(s); got != 250<<10 {
		t.Fatalf("slow %d", got)
	}
	s.SpeedLimit = 100 << 10 // the own limit is lower: it wins
	if got := effectiveLimit(s); got != 100<<10 {
		t.Fatalf("own limit %d", got)
	}
	s = Settings{SpeedMode: ModeSlow} // nothing measured yet: a guess of 1 MB/s
	if got := effectiveLimit(s); got != 256<<10 {
		t.Fatalf("guess %d", got)
	}
	m := newManager(t, t.TempDir(), 1)
	if err := m.SetSpeedMode("turbo"); err == nil {
		t.Fatal("unknown mode taken")
	}
	m.mu.Lock()
	m.learnPeakLocked(500 << 10)
	m.mu.Unlock()
	if err := m.SetSpeedMode(ModeBrowse); err != nil {
		t.Fatal(err)
	}
	if sn := m.Snapshot(); sn.SpeedMode != ModeBrowse || sn.SpeedLimit != 300<<10 {
		t.Fatalf("%s %d", sn.SpeedMode, sn.SpeedLimit)
	}
	m.mu.Lock()
	m.learnPeakLocked(900 << 10) // not learned while slowed down
	m.mu.Unlock()
	if m.Settings().LinePeak != 500<<10 {
		t.Fatal("peak learned while limited")
	}
}

func TestMirrorsForGameParts(t *testing.T) {
	m := newManager(t, t.TempDir(), 2)
	id, err := m.AddWith(AddOptions{URL: "https://datanodes.example/abc", HostPage: true, Set: "Tea Quest", FileName: "TQ.part01.rar",
		Mirrors: []string{"https://fuckingfast.example/x#TQ.part01.rar", "not a link", "https://other.example/y"}})
	if err != nil {
		t.Fatal(err)
	}
	job, ok := m.TakeLinkJob(2)
	if !ok || job.Page != "https://datanodes.example/abc" {
		t.Fatalf("%+v", job)
	}
	m.LinkFailed(id, "The file was removed from this host.", false)
	d, _ := m.Get(id)
	if d.Status != StatusLink || d.Page != "https://fuckingfast.example/x#TQ.part01.rar" || !strings.Contains(d.Note, "Trying fuckingfast.example") {
		t.Fatalf("not moved to the next host: %s %q %q", d.Status, d.Page, d.Note)
	}
	if job, ok := m.TakeLinkJob(2); !ok || job.ID != id || !strings.Contains(job.Page, "fuckingfast") {
		t.Fatalf("not offered again: %+v", job)
	}
	m.LinkFailed(id, "Premium only.", false)
	m.TakeLinkJob(2)
	m.LinkFailed(id, "Gone.", false)
	if d, _ := m.Get(id); d.Status != StatusError || d.Error != "Gone." {
		t.Fatalf("no hosts left: %s %q", d.Status, d.Error)
	}
}

func TestCheckLinks(t *testing.T) {
	site := &fakeSite{}
	site.set(newData(12345))
	srv := startSite(t, site)
	m := newManager(t, t.TempDir(), 2)
	page := httptestPage(t)
	got := m.CheckLinks([]string{srv.URL + "/game.zip", "hello", "http://127.0.0.1:1/nobody.bin", page})
	if !got[0].OK || got[0].Size != 12345 || got[0].Name != "game.zip" {
		t.Fatalf("good link %+v", got[0])
	}
	if got[1].OK || got[1].Why == "" || got[2].OK || got[2].Why == "" || got[3].OK || !strings.Contains(got[3].Why, "web page") {
		t.Fatalf("%+v", got[1:])
	}
}

func httptestPage(t *testing.T) string {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte("<html><body>Click the button</body></html>"))
	}))
	t.Cleanup(s.Close)
	return s.URL + "/download-page"
}
