package bt

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"github.com/anacrolix/torrent"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"swiftget/engine"
	"swiftget/internal/testpage"
)

func site(t *testing.T) string {
	t.Helper()
	if err := testpage.MakeTorrents(); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !testpage.Serve(w, r) {
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func get(t *testing.T, u string) []byte {
	t.Helper()
	r, err := http.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	b, _ := io.ReadAll(r.Body)
	if r.StatusCode != 200 {
		t.Fatalf("%s: %d %s", u, r.StatusCode, b)
	}
	return b
}

type setup struct {
	m    *engine.Manager
	c    *Client
	root string
}

func newSetup(t *testing.T, ratio float64) setup {
	t.Helper()
	root := t.TempDir()
	data := filepath.Join(root, "data")
	c := New(Options{DataDir: data, LocalOnly: true, SeedRatio: ratio, SeedTime: time.Hour})
	m, err := engine.New(engine.Options{DataDir: data, Tick: 50 * time.Millisecond, Torrent: c,
		Scanner: func(context.Context, string) (string, string) { return engine.ScanSafe, "ok" }})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.SetSettings(engine.Settings{DownloadDir: filepath.Join(root, "dl"), Connections: 4, MaxActive: 3, ScanFiles: true}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close(); c.Close() })
	return setup{m: m, c: c, root: root}
}

func waitStatus(t *testing.T, m *engine.Manager, id string, want engine.Status, d time.Duration) engine.Download {
	t.Helper()
	end := time.Now().Add(d)
	for time.Now().Before(end) {
		x, _ := m.Get(id)
		if x.Status == want {
			return x
		}
		if x.Status == engine.StatusError && want != engine.StatusError {
			t.Fatalf("error: %s", x.Error)
		}
		time.Sleep(50 * time.Millisecond)
	}
	x, _ := m.Get(id)
	if x.Torrent != nil {
		for _, f := range x.Torrent.Files {
			t.Logf("%-32s want=%v %d/%d", f.Path, f.Want, f.Done, f.Size)
		}
		_ = filepath.WalkDir(x.Dir, func(p string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				fi, _ := d.Info()
				t.Logf("on disk: %s (%d)", p, fi.Size())
			}
			return nil
		})
	}
	t.Fatalf("status %s (want %s), note %q", x.Status, want, x.Note)
	return x
}

func sameAsSharer(t *testing.T, base, file, rel string) {
	t.Helper()
	got, err := shaOf(file)
	if err != nil {
		t.Fatalf("%s: %v", rel, err)
	}
	if want := string(get(t, base+"/torrent/sha/"+rel)); got != want {
		t.Fatalf("%s differs from what was shared", rel)
	}
}

// A .torrent file: the list of files, the ticks (only English kept), the
// download into Torrents\<name>, and nothing of the unticked files left.
func TestTorrentFileOnlyTickedFiles(t *testing.T) {
	base := site(t)
	s := newSetup(t, 0)
	meta, err := s.c.LookFile(get(t, base+"/torrent/Tea-Quest.torrent"))
	if err != nil {
		t.Fatal(err)
	}
	if meta.Name != "Tea Quest" || len(meta.Files) != len(testpage.TorrentFiles) || meta.InfoHash != testpage.TorrentInfoHash("Tea Quest") {
		t.Fatalf("meta %+v", meta)
	}
	var total int64
	for i := range meta.Files {
		f := &meta.Files[i]
		total += f.Size
		if f.Lang != "" && f.Lang != "english" {
			f.Want = false // "Only English"
		}
	}
	if meta.Size != total {
		t.Fatalf("size %d, files add up to %d", meta.Size, total)
	}
	id, err := s.m.AddWith(engine.AddOptions{Torrent: &engine.Torrent{InfoHash: meta.InfoHash, Name: meta.Name, Files: meta.Files}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.m.AddWith(engine.AddOptions{Torrent: &engine.Torrent{InfoHash: meta.InfoHash, Name: meta.Name, Files: meta.Files}}); err == nil || !strings.Contains(err.Error(), "already") {
		t.Fatalf("the same torrent twice: %v", err)
	}
	d := waitStatus(t, s.m, id, engine.StatusDone, 2*time.Minute)
	folder := filepath.Join(s.root, "dl", "Torrents", "Tea Quest")
	if d.SavedAs != folder {
		t.Fatalf("saved as %q", d.SavedAs)
	}
	if !d.Risky { // it has setup.exe
		t.Fatal("a torrent with programs in it was not marked risky")
	}
	for _, f := range meta.Files {
		p := filepath.Join(folder, filepath.FromSlash(f.Path))
		if f.Want {
			sameAsSharer(t, base, p, "Tea Quest/"+f.Path)
		} else if _, err := os.Stat(p); err == nil {
			t.Errorf("%s was not ticked but is on disk", f.Path)
		} else if _, err := os.Stat(p + ".part"); err == nil {
			t.Errorf("%s.part was left behind", f.Path)
		}
	}
	v := view(s.m, id)
	if v.Torrent == nil || v.Torrent.All != len(meta.Files) || v.Torrent.Files != len(meta.Files)-3 || v.Category != "Torrents" {
		t.Fatalf("view %+v %+v", v, v.Torrent)
	}
	if v.Size != v.Downloaded || v.Size >= total {
		t.Fatalf("size %d downloaded %d (all files %d)", v.Size, v.Downloaded, total)
	}
}

func view(m *engine.Manager, id string) engine.View {
	for _, v := range m.Snapshot().Downloads {
		if v.ID == id {
			return v
		}
	}
	return engine.View{}
}

// A magnet link: the list of files comes from the sharer; a single-file
// torrent is saved as that one file.
func TestMagnetOneFile(t *testing.T) {
	base := site(t)
	s := newSetup(t, 0)
	link := string(get(t, base+"/torrent/Tea-Film.magnet"))
	if HashOfMagnet(link) != testpage.TorrentInfoHash("Tea Film.mkv") {
		t.Fatalf("hash of %q", link)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	meta, err := s.c.LookMagnet(ctx, link, nil)
	if err != nil {
		t.Fatal(err)
	}
	if meta.Name != "Tea Film.mkv" || len(meta.Files) != 1 || meta.Files[0].Path != "Tea Film.mkv" {
		t.Fatalf("meta %+v", meta)
	}
	id, err := s.m.AddWith(engine.AddOptions{Torrent: &engine.Torrent{InfoHash: meta.InfoHash, Name: meta.Name, Files: meta.Files}})
	if err != nil {
		t.Fatal(err)
	}
	d := waitStatus(t, s.m, id, engine.StatusDone, time.Minute)
	want := filepath.Join(s.root, "dl", "Torrents", "Tea Film.mkv")
	if d.SavedAs != want {
		t.Fatalf("saved as %q", d.SavedAs)
	}
	sameAsSharer(t, base, want, "Tea Film.mkv")
	// Its list of files was kept: it is known without asking again.
	if m, err := s.c.LookSaved(meta.InfoHash); err != nil || m.Name != meta.Name {
		t.Fatalf("not kept: %v", err)
	}
	// Removing it with its file forgets everything.
	s.m.Remove(id, true)
	if _, err := os.Stat(want); err == nil {
		t.Fatal("the file is still there")
	}
	if _, err := s.c.LookSaved(meta.InfoHash); err == nil {
		t.Fatal("its list of files was kept after removing it")
	}
}

// Ticks changed while it downloads; pause and resume carry on; ticking
// another file of a finished torrent downloads only that file.
func TestChangeTicksPauseResume(t *testing.T) {
	base := site(t)
	s := newSetup(t, 0)
	meta, err := s.c.LookFile(get(t, base+"/torrent/Tea-Quest.torrent"))
	if err != nil {
		t.Fatal(err)
	}
	idx := map[string]int{}
	for i, f := range meta.Files {
		idx[f.Path] = i
		meta.Files[i].Want = f.Path != "fg-selective-german.bin"
	}
	id, err := s.m.AddWith(engine.AddOptions{Torrent: &engine.Torrent{InfoHash: meta.InfoHash, Name: meta.Name, Files: meta.Files}})
	if err != nil {
		t.Fatal(err)
	}
	// Some data, then untick the Spanish pack while it runs.
	end := time.Now().Add(time.Minute)
	for view(s.m, id).Downloaded < 2<<20 && time.Now().Before(end) {
		time.Sleep(50 * time.Millisecond)
	}
	want := make([]bool, len(meta.Files))
	for i, f := range meta.Files {
		want[i] = f.Want && f.Path != "Languages/Spanish/speech.pak"
	}
	if err := s.m.SetTorrentFiles(id, want); err != nil {
		t.Fatal(err)
	}
	if err := s.m.SetTorrentFiles(id, make([]bool, len(want))); err == nil {
		t.Fatal("no file ticked was allowed")
	}
	s.m.Pause(id)
	d := waitStatus(t, s.m, id, engine.StatusPaused, 30*time.Second)
	got := d.Downloaded()
	s.m.Resume(id)
	d = waitStatus(t, s.m, id, engine.StatusDone, 2*time.Minute)
	if d.Downloaded() < got {
		t.Fatal("progress went backwards")
	}
	folder := filepath.Join(s.root, "dl", "Torrents", "Tea Quest")
	if _, err := os.Stat(filepath.Join(folder, "Languages", "Spanish", "speech.pak")); err == nil {
		t.Fatal("the Spanish pack was unticked while it downloaded, but it is on disk")
	}
	// Tick the German pack now: only it is fetched.
	want[idx["fg-selective-german.bin"]] = true
	if err := s.m.SetTorrentFiles(id, want); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, s.m, id, engine.StatusDone, 2*time.Minute)
	sameAsSharer(t, base, filepath.Join(folder, "fg-selective-german.bin"), "Tea Quest/fg-selective-german.bin")
	sameAsSharer(t, base, filepath.Join(folder, "Data", "game.bin"), "Tea Quest/Data/game.bin")
}

// After it finishes it goes on sharing, until as much was shared as was
// downloaded (here nobody asks, so it is still sharing); Remove stops it.
func TestSharesAfterwardsUntilRemoved(t *testing.T) {
	base := site(t)
	s := newSetup(t, 1.0)
	meta, err := s.c.LookFile(get(t, base+"/torrent/Tea-Film.torrent"))
	if err != nil {
		t.Fatal(err)
	}
	id, err := s.m.AddWith(engine.AddOptions{Torrent: &engine.Torrent{InfoHash: meta.InfoHash, Name: meta.Name, Files: meta.Files}})
	if err != nil {
		t.Fatal(err)
	}
	waitStatus(t, s.m, id, engine.StatusDone, time.Minute)
	if v := view(s.m, id); v.Torrent == nil || !v.Torrent.Seeding {
		t.Fatalf("not sharing after it finished: %+v", v.Torrent)
	}
	s.m.Remove(id, false)
	if s.c.Seed(meta.InfoHash).Seeding {
		t.Fatal("still sharing after it was removed")
	}
	// Removed without deleting: the finished file stays.
	if _, err := os.Stat(filepath.Join(s.root, "dl", "Torrents", "Tea Film.mkv")); err != nil {
		t.Fatal("the finished file was deleted")
	}
}

// Sharing stops by itself once as much was shared as was downloaded.
func TestSharingStopsAtRatio(t *testing.T) {
	c := New(Options{DataDir: t.TempDir(), LocalOnly: true, SeedRatio: 1.0, SeedTime: 50 * time.Millisecond})
	defer c.Close()
	if _, err := c.client(); err != nil {
		t.Fatal(err)
	}
	// Time's up: a seed added now is dropped by the loop within a few seconds.
	base := site(t)
	meta, err := c.LookFile(get(t, base+"/torrent/Tea-Film.torrent"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := c.Run(ctx, meta.InfoHash, dir, []bool{true}, func(engine.TorrentProgress) {}); err != nil {
		t.Fatal(err)
	}
	if !c.Seed(meta.InfoHash).Seeding {
		t.Fatal("not sharing right after it finished")
	}
	end := time.Now().Add(10 * time.Second)
	for c.Seed(meta.InfoHash).Seeding && time.Now().Before(end) {
		time.Sleep(100 * time.Millisecond)
	}
	if c.Seed(meta.InfoHash).Seeding {
		t.Fatal("still sharing after its time was up")
	}
}

// Bad input is refused in plain words.
func TestBadTorrents(t *testing.T) {
	c := New(Options{DataDir: t.TempDir(), LocalOnly: true})
	defer c.Close()
	if _, err := c.LookFile([]byte("<html>not a torrent</html>")); err == nil || !strings.Contains(err.Error(), "not a torrent") {
		t.Fatalf("html: %v", err)
	}
	if HashOfMagnet("magnet:?dn=nothing") != "" || HashOfMagnet("https://x") != "" {
		t.Fatal("a magnet link without a fingerprint was accepted")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	// Nobody shares this one: it says so when the time is up.
	_, err := c.LookMagnet(ctx, "magnet:?xt=urn:btih:"+strings.Repeat("ab", 20), nil)
	if err == nil || !strings.Contains(err.Error(), "Nobody sharing") {
		t.Fatalf("nobody: %v", err)
	}
	m, err := engine.New(engine.Options{DataDir: t.TempDir(), Torrent: c})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	for _, f := range []string{"../evil.exe", "a/../../b", `C:\x`, "/abs"} {
		_, err := m.AddWith(engine.AddOptions{Torrent: &engine.Torrent{InfoHash: strings.Repeat("cd", 20), Name: "x", Files: []engine.TFile{{Path: f, Size: 1, Want: true}}}})
		if err == nil || !strings.Contains(err.Error(), "dangerous") {
			t.Errorf("%q: %v", f, err)
		}
	}
}

func shaOf(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// visible lists the files Explorer shows under root ("/" between folders).
func visible(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p != root && hidden(p) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.IsDir() {
			r, _ := filepath.Rel(root, p)
			out = append(out, filepath.ToSlash(r))
		}
		return nil
	})
	sort.Strings(out)
	return out
}

// While a finished torrent shares, the bits of unticked files it must keep
// are hidden (and folders holding only those); when sharing stops they are
// deleted, with the folders they leave empty.
func TestScrapsHiddenWhileSharingThenGone(t *testing.T) {
	base := site(t)
	s := newSetup(t, 1.0)
	meta, err := s.c.LookFile(get(t, base+"/torrent/Tea-Quest.torrent"))
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for i := range meta.Files {
		f := &meta.Files[i]
		if (f.Lang != "" && f.Lang != "english") || strings.HasPrefix(f.Path, "_Redist/") {
			f.Want = false
		} else {
			want = append(want, f.Path)
		}
	}
	sort.Strings(want)
	id, err := s.m.AddWith(engine.AddOptions{Torrent: &engine.Torrent{InfoHash: meta.InfoHash, Name: meta.Name, Files: meta.Files}})
	if err != nil {
		t.Fatal(err)
	}
	waitStatus(t, s.m, id, engine.StatusDone, 2*time.Minute)
	if !s.c.Seed(meta.InfoHash).Seeding {
		t.Fatal("not sharing")
	}
	folder := filepath.Join(s.root, "dl", "Torrents", "Tea Quest")
	if got := visible(t, folder); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("while sharing, Explorer shows\n%v\nwant\n%v", got, want)
	}
	s.c.Drop(meta.InfoHash, false) // sharing ends (as at ratio 1 or after an hour)
	var left []string
	_ = filepath.WalkDir(folder, func(p string, d os.DirEntry, err error) error {
		if err == nil && (strings.HasSuffix(p, ".part") || (d.IsDir() && (d.Name() == "_Redist" || d.Name() == "Spanish"))) {
			left = append(left, p)
		}
		return nil
	})
	if len(left) > 0 {
		t.Fatalf("left behind after sharing: %v", left)
	}
	if got := visible(t, folder); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("after sharing: %v", got)
	}
}

// Watching while it downloads: a video of a slowly shared torrent can be read
// from its start long before the torrent is finished, and what is read is the
// exact file.
func TestWatchWhileDownloading(t *testing.T) {
	base := site(t)
	s := newSetup(t, 1.0)
	meta, err := s.c.LookFile(get(t, base+"/torrent/Tea-Show.torrent"))
	if err != nil {
		t.Fatal(err)
	}
	id, err := s.m.AddWith(engine.AddOptions{Torrent: &engine.Torrent{InfoHash: meta.InfoHash, Name: meta.Name, Files: meta.Files}})
	if err != nil {
		t.Fatal(err)
	}
	var r io.ReadSeekCloser
	end := time.Now().Add(30 * time.Second)
	for {
		r, _, err = s.c.Open(context.Background(), meta.InfoHash, "Episode 2.webm")
		if err == nil || time.Now().After(end) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	first := make([]byte, 64<<10)
	if _, err := io.ReadFull(r, first); err != nil {
		t.Fatal(err)
	}
	if v := view(s.m, id); v.Status == engine.StatusDone || v.Downloaded > v.Size/2 {
		t.Fatalf("the start of the video came only after most of the torrent (%d of %d)", v.Downloaded, v.Size)
	}
	// Jumping ahead (as a player does to find the length) works too.
	if _, err := r.Seek(-4096, io.SeekEnd); err != nil {
		t.Fatal(err)
	}
	tail := make([]byte, 4096)
	if _, err := io.ReadFull(r, tail); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	h := sha256.New()
	if _, err := io.Copy(h, r); err != nil {
		t.Fatal(err)
	}
	if got, want := hex.EncodeToString(h.Sum(nil)), string(get(t, base+"/torrent/sha/Tea%20Show/Episode%202.webm")); got != want {
		t.Fatal("what was read while downloading is not the shared file")
	}
	waitStatus(t, s.m, id, engine.StatusDone, 2*time.Minute)
}

// The speed limit in Settings holds for torrents too (one limit for all).
func TestTorrentSpeedLimit(t *testing.T) {
	base := site(t)
	root := t.TempDir()
	data := filepath.Join(root, "data")
	lim := engine.NewLimiter()
	c := New(Options{DataDir: data, LocalOnly: true, Limiter: lim})
	m, err := engine.New(engine.Options{DataDir: data, Tick: 50 * time.Millisecond, Torrent: c, Limiter: lim,
		Scanner: func(context.Context, string) (string, string) { return engine.ScanSafe, "ok" }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close(); c.Close() })
	if _, err := m.SetSettings(engine.Settings{DownloadDir: filepath.Join(root, "dl"), Connections: 4, MaxActive: 3, SpeedLimit: 512 << 10}); err != nil {
		t.Fatal(err)
	}
	meta, err := c.LookFile(get(t, base+"/torrent/Tea-Film.torrent"))
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	id, err := m.AddWith(engine.AddOptions{Torrent: &engine.Torrent{InfoHash: meta.InfoHash, Name: meta.Name, Files: meta.Files}})
	if err != nil {
		t.Fatal(err)
	}
	waitStatus(t, m, id, engine.StatusDone, time.Minute)
	// 2 MB at 512 KB/s: about 4 s (the sharer alone would take under 1 s).
	if el := time.Since(start); el < 3*time.Second {
		t.Fatalf("2 MB torrent at a 512 KB/s limit took only %v", el)
	}
}

// A magnet link works with the shared speed limiter and no limit set (a
// zero burst once made the torrent library overflow and never get the list).
func TestMagnetWithSharedLimiter(t *testing.T) {
	base := site(t)
	c := New(Options{DataDir: t.TempDir(), LocalOnly: true, Limiter: engine.NewLimiter()})
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	m, err := c.LookMagnet(ctx, string(get(t, base+"/torrent/Tea-Quest.magnet")), nil)
	if err != nil {
		t.Fatal(err)
	}
	if m.Name != "Tea Quest" {
		t.Fatalf("name %q", m.Name)
	}
}

// "Get first": the marked file gets a higher priority than the others, also
// when it is marked while the torrent runs.
func TestGetFirst(t *testing.T) {
	base := site(t)
	s := newSetup(t, 0)
	meta, err := s.c.LookFile(get(t, base+"/torrent/Tea-Quest.torrent"))
	if err != nil {
		t.Fatal(err)
	}
	id, err := s.m.AddWith(engine.AddOptions{Torrent: &engine.Torrent{InfoHash: meta.InfoHash, Name: meta.Name, Files: meta.Files}})
	if err != nil {
		t.Fatal(err)
	}
	first := make([]bool, len(meta.Files))
	pick := len(meta.Files) - 1
	first[pick] = true
	if err := s.m.SetTorrentFirst(id, first); err != nil {
		t.Fatal(err)
	}
	if err := s.m.SetTorrentFirst(id, []bool{true}); err == nil {
		t.Fatal("a list of the wrong length was taken")
	}
	hash := strings.ToLower(meta.InfoHash)
	deadline := time.Now().Add(20 * time.Second)
	for {
		s.c.mu.Lock()
		a := s.c.runs[hash]
		s.c.mu.Unlock()
		if a != nil {
			fs := a.t.Files()
			if fs[pick].Priority() == torrent.PiecePriorityHigh && fs[0].Priority() == torrent.PiecePriorityNormal {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("the marked file was not got first")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if d, _ := s.m.Get(id); !d.Torrent.Files[pick].First {
		t.Fatal("not kept in the list")
	}
}
