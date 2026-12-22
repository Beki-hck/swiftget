package engine

// These tests run a small fake website on this PC that can be slow, drop
// connections, refuse resume, hang, or change the file, and check that the
// engine still ends with exactly the right bytes on disk.

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// ---------- fake website ----------

type fakeSite struct {
	mu          sync.Mutex
	data        []byte
	etag        string
	noRange     bool  // server ignores Range (always sends the whole file)
	probeOnly   bool  // says it sends parts ("bytes=0-0"), then sends the whole file for every part
	maxAtOnce   int32 // more connections than this get refuseWith
	refuseWith  int
	noBrowsers  bool // 403 for anything that calls itself a browser
	noAsk       int  // any Range question is answered with this code
	gzipped     bool // packs the answer though it was asked not to
	oneGo       bool // sends the whole file (200) for a Range that starts at byte 0
	active      atomic.Int32
	partsOff    atomic.Bool // from now on like probeOnly
	pageAfter   int32       // with probeOnly: this many answers, then a web page instead of the file (0 = never)
	noLength    bool        // with noRange: no Content-Length (size unknown)
	dropAfter   int64       // cut each answer after this many bytes (0 = never)
	rate        int         // bytes per second per answer (0 = full speed)
	slowStart   bool        // only answers that start at byte 0 are slowed down
	failFirst   int32       // first N requests get "503 busy"
	hangOnce    atomic.Bool
	status      int // answer every request with this code
	disposition string

	requests atomic.Int64
	served   atomic.Int64
}

func newData(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b
}

func sum(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

func (s *fakeSite) set(data []byte) {
	s.mu.Lock()
	s.data = data
	s.etag = `"` + sum(data)[:16] + `"`
	s.mu.Unlock()
}

// limitedWriter slows down and/or cuts an answer.
type limitedWriter struct {
	http.ResponseWriter
	site    *fakeSite
	rate    int
	written int64
	hang    bool
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	total := 0
	for len(p) > 0 {
		chunk := p
		if w.rate > 0 {
			step := w.rate / 20
			if step < 1 {
				step = 1
			}
			if len(chunk) > step {
				chunk = chunk[:step]
			}
		}
		if w.site.dropAfter > 0 {
			left := w.site.dropAfter - w.written
			if left <= 0 {
				panic(http.ErrAbortHandler) // cut the connection
			}
			if int64(len(chunk)) > left {
				chunk = chunk[:left]
			}
		}
		n, err := w.ResponseWriter.Write(chunk)
		w.written += int64(n)
		w.site.served.Add(int64(n))
		total += n
		if err != nil {
			return total, err
		}
		p = p[n:]
		if w.hang && w.written > 1000 {
			if f, ok := w.ResponseWriter.(http.Flusher); ok {
				f.Flush()
			}
			time.Sleep(4 * time.Second) // stops sending, like a frozen connection
			panic(http.ErrAbortHandler)
		}
		if w.rate > 0 {
			time.Sleep(50 * time.Millisecond)
		}
	}
	return total, nil
}

func (s *fakeSite) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.requests.Add(1)
	if r.URL.Path == "/go" {
		http.Redirect(w, r, "/files/real%20name.bin", http.StatusFound)
		return
	}
	if atomic.AddInt32(&s.failFirst, -1) >= 0 {
		w.WriteHeader(503)
		return
	}
	if s.status != 0 {
		w.WriteHeader(s.status)
		return
	}
	s.mu.Lock()
	data, etag, disp := s.data, s.etag, s.disposition
	s.mu.Unlock()
	if disp != "" {
		w.Header().Set("Content-Disposition", disp)
	}
	hang := r.Header.Get("Range") != "bytes=0-0" && s.hangOnce.CompareAndSwap(true, false)
	rate := s.rate
	if s.slowStart && !strings.HasPrefix(r.Header.Get("Range"), "bytes=0-") {
		rate = 0
	}
	lw := &limitedWriter{ResponseWriter: w, site: s, rate: rate, hang: hang}
	if s.noBrowsers && strings.Contains(r.UserAgent(), "Mozilla") {
		w.WriteHeader(403)
		return
	}
	if s.noAsk != 0 && r.Header.Get("Range") != "" {
		w.WriteHeader(s.noAsk)
		return
	}
	if s.maxAtOnce > 0 && r.Header.Get("Range") != "bytes=0-0" {
		n := s.active.Add(1)
		defer s.active.Add(-1)
		if n > s.maxAtOnce {
			w.WriteHeader(s.refuseWith)
			return
		}
	}
	if s.gzipped {
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("Content-Type", "text/plain")
		z := gzip.NewWriter(w)
		_, _ = z.Write(data)
		_ = z.Close()
		return
	}
	if s.pageAfter > 0 && s.requests.Load() > int64(s.pageAfter) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<html><body>This link has run out</body></html>"))
		return
	}
	if s.noRange || (s.oneGo && r.Header.Get("Range") != "bytes=0-0") || ((s.probeOnly || s.partsOff.Load()) && r.Header.Get("Range") != "bytes=0-0") {
		if !s.noLength {
			w.Header().Set("Content-Length", fmt.Sprint(len(data)))
		}
		w.WriteHeader(200)
		_, _ = lw.Write(data)
		return
	}
	w.Header().Set("ETag", etag)
	http.ServeContent(lw, r, "", time.Time{}, bytes.NewReader(data))
}

func startSite(t *testing.T, s *fakeSite) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	return srv
}

// ---------- test engine ----------

var scansDone atomic.Int64

func fakeScan(ctx context.Context, path string) (string, string) {
	scansDone.Add(1)
	return ScanSafe, "test scan"
}

func testOptions(dataDir string) Options {
	return Options{
		DataDir: dataDir, MinSplit: 32 << 10, BufSize: 8 << 10,
		StallTimeout: 700 * time.Millisecond, MaxRetries: 8, RetryBase: 10 * time.Millisecond,
		Scanner: fakeScan, Tick: 50 * time.Millisecond,
	}
}

func newManager(t *testing.T, root string, conns int) *Manager {
	t.Helper()
	m, err := New(testOptions(filepath.Join(root, "data")))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.SetSettings(Settings{DownloadDir: filepath.Join(root, "dl"), Connections: conns, MaxActive: 3, ScanFiles: true}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	return m
}

func add(t *testing.T, m *Manager, url string) string {
	t.Helper()
	id, err := m.Add(url)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// mustFinish waits for the download and checks the bytes on disk.
func mustFinish(t *testing.T, m *Manager, id string, want []byte, timeout time.Duration) Download {
	t.Helper()
	d, ok := m.Wait(id, timeout)
	if !ok || d.Status != StatusDone {
		t.Fatalf("download did not finish: status=%s error=%q ok=%v", d.Status, d.Error, ok)
	}
	got, err := os.ReadFile(d.SavedAs)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want) || sum(got) != sum(want) {
		t.Fatalf("wrong bytes on disk: got %d bytes, want %d", len(got), len(want))
	}
	if d.SHA256 != sum(want) {
		t.Fatalf("SHA256 shown is %s, want %s", d.SHA256, sum(want))
	}
	if exists(d.SavedAs + partSuffix) {
		t.Fatal("the unfinished .sgpart file was left behind")
	}
	return d
}

func waitFor(t *testing.T, what string, timeout time.Duration, cond func() bool) {
	t.Helper()
	end := time.Now().Add(timeout)
	for time.Now().Before(end) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for: %s", what)
}

func progress(m *Manager, id string) float64 {
	d, _ := m.Get(id)
	if d.Size <= 0 {
		return 0
	}
	return float64(d.Downloaded()) / float64(d.Size)
}

// ---------- the tests ----------

func TestManyConnectionsGiveExactBytes(t *testing.T) {
	site := &fakeSite{}
	site.set(newData(3<<20 + 12345)) // odd size on purpose
	srv := startSite(t, site)
	m := newManager(t, t.TempDir(), 8)
	id := add(t, m, srv.URL+"/file.bin")
	d := mustFinish(t, m, id, site.data, 20*time.Second)
	if !d.Resumable || len(d.Segments) < 8 {
		t.Fatalf("expected at least 8 parts, got %d (resumable=%v)", len(d.Segments), d.Resumable)
	}
	if filepath.Base(d.Dir) != "Other" || d.FileName != "file.bin" {
		t.Fatalf("unexpected place: %s / %s", d.Dir, d.FileName)
	}
	if d.Scan != ScanSafe {
		t.Fatalf("scan result %q", d.Scan)
	}
}

func TestManyConnectionsAreFaster(t *testing.T) {
	data := newData(1 << 20)
	timeIt := func(conns int) time.Duration {
		site := &fakeSite{rate: 256 << 10} // each connection is slow: 256 KB/s
		site.set(data)
		srv := startSite(t, site)
		m := newManager(t, t.TempDir(), conns)
		start := time.Now()
		id := add(t, m, srv.URL+"/f.bin")
		mustFinish(t, m, id, data, 30*time.Second)
		return time.Since(start)
	}
	one := timeIt(1)
	eight := timeIt(8)
	t.Logf("1 connection: %v, 8 connections: %v", one, eight)
	if eight*3 > one {
		t.Fatalf("8 connections were not much faster: %v vs %v", eight, one)
	}
}

func TestSmartSplittingKeepsConnectionsBusy(t *testing.T) {
	// The first part comes slowly; the other connections must come and help.
	site := &fakeSite{rate: 128 << 10, slowStart: true}
	site.set(newData(1 << 20))
	srv := startSite(t, site)
	m := newManager(t, t.TempDir(), 4)
	id := add(t, m, srv.URL+"/f.bin")
	start := time.Now()
	d := mustFinish(t, m, id, site.data, 30*time.Second)
	t.Logf("%d parts, %v", len(d.Segments), time.Since(start))
	if len(d.Segments) <= 4 {
		t.Fatalf("no splitting happened: %d parts", len(d.Segments))
	}
}

func TestDroppedConnectionsAreRetried(t *testing.T) {
	site := &fakeSite{dropAfter: 50 << 10} // every answer is cut after 50 KB
	site.set(newData(2 << 20))
	srv := startSite(t, site)
	m := newManager(t, t.TempDir(), 8)
	id := add(t, m, srv.URL+"/f.bin")
	d := mustFinish(t, m, id, site.data, 60*time.Second)
	if d.Retries == 0 {
		t.Fatal("expected retries to be counted")
	}
}

func TestBusyServerIsRetried(t *testing.T) {
	site := &fakeSite{failFirst: 3}
	site.set(newData(300 << 10))
	srv := startSite(t, site)
	m := newManager(t, t.TempDir(), 4)
	id := add(t, m, srv.URL+"/f.bin")
	mustFinish(t, m, id, site.data, 20*time.Second)
}

func TestFrozenConnectionReconnects(t *testing.T) {
	site := &fakeSite{}
	site.set(newData(400 << 10))
	srv := startSite(t, site)
	m := newManager(t, t.TempDir(), 1)
	site.hangOnce.Store(true) // the first real download request freezes
	start := time.Now()
	id := add(t, m, srv.URL+"/f.bin")
	mustFinish(t, m, id, site.data, 20*time.Second)
	if site.hangOnce.Load() {
		t.Fatal("the frozen answer never happened")
	}
	if time.Since(start) > 4*time.Second {
		t.Fatalf("waited for the frozen connection instead of reconnecting (%v)", time.Since(start))
	}
}

func TestPauseAndResumeKeepsProgress(t *testing.T) {
	site := &fakeSite{rate: 128 << 10}
	data := newData(2 << 20)
	site.set(data)
	srv := startSite(t, site)
	m := newManager(t, t.TempDir(), 8)
	id := add(t, m, srv.URL+"/f.bin")
	waitFor(t, "30% done", 20*time.Second, func() bool { return progress(m, id) > 0.3 })
	m.Pause(id)
	d, _ := m.Wait(id, 10*time.Second)
	if d.Status != StatusPaused {
		t.Fatalf("status after pause = %s", d.Status)
	}
	have := d.Downloaded()
	time.Sleep(300 * time.Millisecond)
	if d2, _ := m.Get(id); d2.Downloaded() != have {
		t.Fatal("still downloading after pause")
	}
	servedBefore := site.served.Load()
	m.Resume(id)
	mustFinish(t, m, id, data, 30*time.Second)
	again := site.served.Load() - servedBefore
	if again > int64(len(data))-have+int64(len(data))/5 {
		t.Fatalf("resume downloaded too much again: %d bytes after having %d of %d", again, have, len(data))
	}
}

func TestCloseAndReopenCarriesOn(t *testing.T) {
	root := t.TempDir()
	site := &fakeSite{rate: 128 << 10}
	data := newData(2 << 20)
	site.set(data)
	srv := startSite(t, site)
	m1, err := New(testOptions(filepath.Join(root, "data")))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m1.SetSettings(Settings{DownloadDir: filepath.Join(root, "dl"), Connections: 8, MaxActive: 3, ScanFiles: true}); err != nil {
		t.Fatal(err)
	}
	id := add(t, m1, srv.URL+"/f.bin")
	waitFor(t, "40% done", 20*time.Second, func() bool { return progress(m1, id) > 0.4 })
	m1.Close()
	d1, _ := m1.Get(id)
	if d1.Status != StatusWaiting {
		t.Fatalf("after close status = %s, want waiting", d1.Status)
	}
	servedBefore := site.served.Load()
	m2, err := New(testOptions(filepath.Join(root, "data")))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m2.Close)
	mustFinish(t, m2, id, data, 30*time.Second)
	if again := site.served.Load() - servedBefore; again > int64(len(data))*3/4 {
		t.Fatalf("after reopening it downloaded %d of %d bytes again", again, len(data))
	}
}

// A crash: the saved list is a little older than the bytes on disk.
func TestCrashWithOlderSaveStillCorrect(t *testing.T) {
	root := t.TempDir()
	site := &fakeSite{rate: 128 << 10}
	data := newData(2 << 20)
	site.set(data)
	srv := startSite(t, site)
	dataDir := filepath.Join(root, "data")
	m1, err := New(testOptions(dataDir))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m1.SetSettings(Settings{DownloadDir: filepath.Join(root, "dl"), Connections: 8, MaxActive: 3, ScanFiles: true}); err != nil {
		t.Fatal(err)
	}
	id := add(t, m1, srv.URL+"/f.bin")
	waitFor(t, "30% done", 20*time.Second, func() bool { return progress(m1, id) > 0.3 })
	m1.saveNow()
	snapshot, err := os.ReadFile(filepath.Join(dataDir, "downloads.json"))
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "50% done", 20*time.Second, func() bool { return progress(m1, id) > 0.5 })
	m1.Close()
	// Put back the older save, as if the app had died right after it.
	if err := os.WriteFile(filepath.Join(dataDir, "downloads.json"), snapshot, 0o644); err != nil {
		t.Fatal(err)
	}
	m2, err := New(testOptions(dataDir))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m2.Close)
	mustFinish(t, m2, id, data, 30*time.Second)
}

func TestNoResumeServer(t *testing.T) {
	site := &fakeSite{noRange: true}
	site.set(newData(700 << 10))
	srv := startSite(t, site)
	m := newManager(t, t.TempDir(), 8)
	id := add(t, m, srv.URL+"/f.bin")
	d := mustFinish(t, m, id, site.data, 20*time.Second)
	if d.Resumable || len(d.Segments) != 1 {
		t.Fatalf("expected one connection without resume, got resumable=%v parts=%d", d.Resumable, len(d.Segments))
	}
}

// iLovePDF: the first answer promised parts, then every part was
// answered with the whole file. It failed; now it is fetched in one piece.
func TestSiteThatOnlyClaimsToSendParts(t *testing.T) {
	site := &fakeSite{probeOnly: true}
	site.set(newData(700 << 10))
	srv := startSite(t, site)
	m := newManager(t, t.TempDir(), 14)
	id := add(t, m, srv.URL+"/sales guide.pdf")
	d := mustFinish(t, m, id, site.data, 20*time.Second)
	if d.Resumable || len(d.Segments) != 1 || !strings.Contains(d.Note, "one piece") {
		t.Fatalf("resumable=%v parts=%d note=%q", d.Resumable, len(d.Segments), d.Note)
	}
}

// Paused half-way and resumed, the same site still gives a whole file.
func TestSiteThatOnlyClaimsToSendPartsPaused(t *testing.T) {
	site := &fakeSite{probeOnly: true, rate: 512 << 10}
	site.set(newData(1 << 20))
	srv := startSite(t, site)
	m := newManager(t, t.TempDir(), 8)
	id := add(t, m, srv.URL+"/f.bin")
	waitFor(t, "30% done", 20*time.Second, func() bool { return progress(m, id) > 0.3 })
	m.Pause(id)
	if d, _ := m.Wait(id, 10*time.Second); d.Status != StatusPaused {
		t.Fatalf("status %s", d.Status)
	}
	m.Resume(id)
	mustFinish(t, m, id, site.data, 30*time.Second)
}

// With a lot on disk already it is not thrown away: the person is told, and
// Resume carries on once the site sends parts again.
func TestMuchOnDiskIsKeptWhenPartsStop(t *testing.T) {
	old := restartMax
	restartMax = 100 << 10
	defer func() { restartMax = old }()
	site := &fakeSite{rate: 256 << 10, dropAfter: 150 << 10}
	site.set(newData(2 << 20))
	srv := startSite(t, site)
	m := newManager(t, t.TempDir(), 2)
	t.Cleanup(m.Close)
	id := add(t, m, srv.URL+"/f.bin")
	waitFor(t, "15% done", 20*time.Second, func() bool { return progress(m, id) > 0.15 })
	site.partsOff.Store(true)
	d, _ := m.Wait(id, 20*time.Second)
	if d.Status != StatusError || !strings.Contains(d.Error, "Press Resume") || d.Downloaded() < 100<<10 {
		t.Fatalf("status=%s error=%q on disk=%d", d.Status, d.Error, d.Downloaded())
	}
	site.partsOff.Store(false)
	m.Resume(id)
	mustFinish(t, m, id, site.data, 40*time.Second)
}

// A page ("this link has run out") must never be saved as the file.
func TestPageInsteadOfTheFileIsNotSaved(t *testing.T) {
	site := &fakeSite{probeOnly: true, pageAfter: 1}
	site.set(newData(700 << 10))
	srv := startSite(t, site)
	m := newManager(t, t.TempDir(), 8)
	id := add(t, m, srv.URL+"/f.pdf")
	d, _ := m.Wait(id, 20*time.Second)
	if d.Status != StatusError || d.SavedAs != "" || !strings.Contains(d.Error, "web page") {
		t.Fatalf("status=%s saved=%q error=%q", d.Status, d.SavedAs, d.Error)
	}
}

// iLovePDF again: a small file is asked for as one part, and the site answers
// with the whole file. That answer is used: one question, one answer.
func TestWholeFileForTheOnlyPartIsTaken(t *testing.T) {
	site := &fakeSite{oneGo: true}
	site.set(newData(20 << 10)) // one part
	srv := startSite(t, site)
	m := newManager(t, t.TempDir(), 14)
	id := add(t, m, srv.URL+"/small.pdf")
	mustFinish(t, m, id, site.data, 20*time.Second)
	if n := site.requests.Load(); n != 2 {
		t.Fatalf("%d requests, want 2 (the question and the file)", n)
	}
}

// Sites that allow only a few connections refuse the others in several ways.
func TestSiteAllowsOnlyAFewConnections(t *testing.T) {
	for _, code := range []int{403, 429, 503, 509} {
		for _, most := range []int32{1, 3} {
			site := &fakeSite{maxAtOnce: most, refuseWith: code, rate: 600 << 10}
			site.set(newData(1 << 20))
			srv := startSite(t, site)
			m := newManager(t, t.TempDir(), 14)
			id := add(t, m, srv.URL+"/f.bin")
			mustFinish(t, m, id, site.data, 40*time.Second)
			m.Close()
		}
	}
}

// Some sites refuse the question for a part, but give the file.
func TestSiteThatRefusesTheQuestion(t *testing.T) {
	for _, code := range []int{400, 403, 405, 416, 500, 501} {
		site := &fakeSite{noAsk: code}
		site.set(newData(300 << 10))
		srv := startSite(t, site)
		m := newManager(t, t.TempDir(), 8)
		id := add(t, m, srv.URL+"/f.bin")
		mustFinish(t, m, id, site.data, 20*time.Second)
	}
}

// SourceForge and w3.org refuse a program that calls itself a browser.
func TestSiteThatRefusesABrowserName(t *testing.T) {
	site := &fakeSite{noBrowsers: true, rate: 1 << 20}
	site.set(newData(1 << 20))
	srv := startSite(t, site)
	m := newManager(t, t.TempDir(), 8)
	id := add(t, m, srv.URL+"/f.exe")
	waitFor(t, "20% done", 20*time.Second, func() bool { return progress(m, id) > 0.2 })
	m.Pause(id)
	m.Wait(id, 10*time.Second)
	m.Resume(id)
	if d := mustFinish(t, m, id, site.data, 20*time.Second); !d.Resumable {
		t.Fatal("should still use many connections")
	}
}

// A server that packs the file though asked not to: the real file is saved.
func TestPackedAnswerIsUnpacked(t *testing.T) {
	site := &fakeSite{gzipped: true}
	site.set(bytes.Repeat([]byte("tea leaves "), 30000))
	srv := startSite(t, site)
	m := newManager(t, t.TempDir(), 8)
	id := add(t, m, srv.URL+"/notes.txt")
	mustFinish(t, m, id, site.data, 20*time.Second)
}

func TestNamesWithoutQuotes(t *testing.T) {
	for in, want := range map[string]string{
		"attachment; filename=sales guide.pdf":              "sales guide.pdf",
		"attachment; filename=sales guide (1).pdf; size=12": "sales guide (1).pdf",
		`attachment; filename="tea; leaf.pdf"`:              "tea; leaf.pdf",
		"attachment; filename=\"\u1270\u1235\u134b.pdf\"":   "\u1270\u1235\u134b.pdf",
	} {
		if got := fileNameFrom(in, "https://x.com/v1/download/abc", "application/pdf"); got != want {
			t.Errorf("%q gives %q, want %q", in, got, want)
		}
	}
}

func TestNoResumeServerPauseStartsAgain(t *testing.T) {
	site := &fakeSite{noRange: true, rate: 256 << 10}
	data := newData(1 << 20)
	site.set(data)
	srv := startSite(t, site)
	m := newManager(t, t.TempDir(), 8)
	id := add(t, m, srv.URL+"/f.bin")
	waitFor(t, "30% done", 20*time.Second, func() bool { return progress(m, id) > 0.3 })
	m.Pause(id)
	if d, _ := m.Wait(id, 10*time.Second); d.Status != StatusPaused {
		t.Fatalf("status %s", d.Status)
	}
	m.Resume(id)
	d := mustFinish(t, m, id, data, 30*time.Second)
	if !strings.Contains(d.Note, "does not allow resuming") {
		t.Fatalf("expected a note about starting again, got %q", d.Note)
	}
}

func TestUnknownSize(t *testing.T) {
	site := &fakeSite{noRange: true, noLength: true}
	site.set(newData(500 << 10))
	srv := startSite(t, site)
	m := newManager(t, t.TempDir(), 8)
	id := add(t, m, srv.URL+"/f.bin")
	d := mustFinish(t, m, id, site.data, 20*time.Second)
	if d.Size != int64(len(site.data)) {
		t.Fatalf("size %d", d.Size)
	}
}

func TestEmptyFile(t *testing.T) {
	site := &fakeSite{}
	site.set([]byte{})
	srv := startSite(t, site)
	m := newManager(t, t.TempDir(), 8)
	id := add(t, m, srv.URL+"/empty.txt")
	mustFinish(t, m, id, []byte{}, 10*time.Second)
}

func TestFileChangedOnServerStartsAgain(t *testing.T) {
	site := &fakeSite{rate: 128 << 10}
	site.set(newData(2 << 20))
	srv := startSite(t, site)
	m := newManager(t, t.TempDir(), 8)
	id := add(t, m, srv.URL+"/f.bin")
	waitFor(t, "30% done", 20*time.Second, func() bool { return progress(m, id) > 0.3 })
	m.Pause(id)
	m.Wait(id, 10*time.Second)
	newer := newData(2 << 20) // same size, different content
	site.set(newer)
	m.Resume(id)
	d := mustFinish(t, m, id, newer, 30*time.Second)
	if !strings.Contains(d.Note, "changed on the server") {
		t.Fatalf("expected a 'changed' note, got %q", d.Note)
	}
}

func TestMissingFileGivesClearError(t *testing.T) {
	site := &fakeSite{status: 404}
	srv := startSite(t, site)
	m := newManager(t, t.TempDir(), 8)
	id := add(t, m, srv.URL+"/gone.zip")
	d, _ := m.Wait(id, 10*time.Second)
	if d.Status != StatusError || !strings.Contains(d.Error, "not on the server") {
		t.Fatalf("status=%s error=%q", d.Status, d.Error)
	}
	if site.requests.Load() > 2 {
		t.Fatalf("a 404 should not be retried, got %d requests", site.requests.Load())
	}
}

func TestBadLinkRefused(t *testing.T) {
	m := newManager(t, t.TempDir(), 8)
	for _, u := range []string{"", "hello", "ftp://", "gopher://x.com/a", "file:///C:/x", "http://"} {
		if _, err := m.Add(u); err == nil {
			t.Fatalf("link %q was accepted", u)
		}
	}
}

func TestNamesFromServerAndRedirects(t *testing.T) {
	site := &fakeSite{disposition: `attachment; filename*=UTF-8''r%C3%A9sum%C3%A9.pdf`}
	site.set(newData(10 << 10))
	srv := startSite(t, site)
	m := newManager(t, t.TempDir(), 2)
	d := mustFinish(t, m, add(t, m, srv.URL+"/download?id=7"), site.data, 10*time.Second)
	if d.FileName != "résumé.pdf" || filepath.Base(d.Dir) != "Documents" {
		t.Fatalf("got %s in %s", d.FileName, d.Dir)
	}

	site2 := &fakeSite{}
	site2.set(newData(10 << 10))
	srv2 := startSite(t, site2)
	d2 := mustFinish(t, m, add(t, m, srv2.URL+"/go"), site2.data, 10*time.Second)
	if d2.FileName != "real name.bin" {
		t.Fatalf("redirect name: %q", d2.FileName)
	}
}

func TestSameNameGetsNumbered(t *testing.T) {
	site := &fakeSite{}
	site.set(newData(50 << 10))
	srv := startSite(t, site)
	m := newManager(t, t.TempDir(), 2)
	a := add(t, m, srv.URL+"/same.bin")
	b := add(t, m, srv.URL+"/same.bin")
	da := mustFinish(t, m, a, site.data, 10*time.Second)
	db := mustFinish(t, m, b, site.data, 10*time.Second)
	if da.SavedAs == db.SavedAs {
		t.Fatalf("both saved to %s", da.SavedAs)
	}
	names := []string{filepath.Base(da.SavedAs), filepath.Base(db.SavedAs)}
	if !(contains(names, "same.bin") && contains(names, "same (1).bin")) {
		t.Fatalf("names: %v", names)
	}
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

func TestChangeLinkCarriesOn(t *testing.T) {
	site := &fakeSite{rate: 128 << 10}
	data := newData(2 << 20)
	site.set(data)
	srv := startSite(t, site)
	m := newManager(t, t.TempDir(), 8)
	id := add(t, m, srv.URL+"/old-link.bin")
	waitFor(t, "30% done", 20*time.Second, func() bool { return progress(m, id) > 0.3 })
	m.Pause(id)
	m.Wait(id, 10*time.Second)

	other := &fakeSite{}
	other.set(newData(1 << 20))
	srvOther := startSite(t, other)
	if err := m.ChangeLink(id, srvOther.URL+"/x.bin"); err == nil {
		t.Fatal("a link to a different-size file was accepted")
	}
	if err := m.ChangeLink(id, srv.URL+"/fresh-link.bin"); err != nil {
		t.Fatal(err)
	}
	d := mustFinish(t, m, id, data, 30*time.Second)
	if d.FileName != "old-link.bin" {
		t.Fatalf("name changed to %s", d.FileName)
	}
}

func TestRemoveRunningDeletesPartFile(t *testing.T) {
	site := &fakeSite{rate: 64 << 10}
	site.set(newData(1 << 20))
	srv := startSite(t, site)
	m := newManager(t, t.TempDir(), 4)
	id := add(t, m, srv.URL+"/f.bin")
	waitFor(t, "started", 10*time.Second, func() bool { return progress(m, id) > 0.05 })
	d, _ := m.Get(id)
	part := filepath.Join(d.Dir, d.FileName+partSuffix)
	if !exists(part) {
		t.Fatal("part file missing while running")
	}
	m.Remove(id, true)
	if _, ok := m.Get(id); ok {
		t.Fatal("still in the list")
	}
	if exists(part) {
		t.Fatal("part file left behind")
	}
}

func TestQueueRunsOnlyMaxActive(t *testing.T) {
	site := &fakeSite{rate: 256 << 10}
	site.set(newData(300 << 10))
	srv := startSite(t, site)
	m := newManager(t, t.TempDir(), 2)
	if _, err := m.SetSettings(Settings{DownloadDir: m.Settings().DownloadDir, Connections: 2, MaxActive: 2, ScanFiles: true}); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for i := 0; i < 5; i++ {
		ids = append(ids, add(t, m, fmt.Sprintf("%s/q%d.bin", srv.URL, i)))
	}
	maxSeen := 0
	done := 0
	for end := time.Now().Add(30 * time.Second); time.Now().Before(end) && done < 5; time.Sleep(5 * time.Millisecond) {
		s := m.Snapshot()
		if s.Running > maxSeen {
			maxSeen = s.Running
		}
		done = 0
		for _, v := range s.Downloads {
			if v.Status == StatusDone {
				done++
			}
		}
	}
	if done != 5 {
		t.Fatalf("only %d of 5 finished", done)
	}
	if maxSeen > 2 {
		t.Fatalf("%d ran at once, limit is 2", maxSeen)
	}
	for _, id := range ids {
		mustFinish(t, m, id, site.data, time.Second)
	}
}

func TestPauseAllResumeAll(t *testing.T) {
	site := &fakeSite{rate: 128 << 10}
	site.set(newData(1 << 20))
	srv := startSite(t, site)
	m := newManager(t, t.TempDir(), 4)
	a := add(t, m, srv.URL+"/a.bin")
	b := add(t, m, srv.URL+"/b.bin")
	waitFor(t, "both started", 10*time.Second, func() bool { return progress(m, a) > 0.1 && progress(m, b) > 0.1 })
	m.PauseAll()
	for _, id := range []string{a, b} {
		if d, _ := m.Wait(id, 10*time.Second); d.Status != StatusPaused {
			t.Fatalf("status %s", d.Status)
		}
	}
	m.ResumeAll()
	mustFinish(t, m, a, site.data, 30*time.Second)
	mustFinish(t, m, b, site.data, 30*time.Second)
}

func TestSnapshotMapAndSpeed(t *testing.T) {
	site := &fakeSite{rate: 256 << 10}
	site.set(newData(1 << 20))
	srv := startSite(t, site)
	m := newManager(t, t.TempDir(), 4)
	var got atomic.Value
	m.mu.Lock()
	m.OnUpdate = func(s Snapshot) { got.Store(s) }
	m.mu.Unlock()
	id := add(t, m, srv.URL+"/f.bin")
	waitFor(t, "speed shown", 10*time.Second, func() bool {
		s, _ := got.Load().(Snapshot)
		return s.TotalSpeed > 0 && len(s.Downloads) == 1 && len(s.Downloads[0].Workers) > 0
	})
	s := got.Load().(Snapshot)
	v := s.Downloads[0]
	if len(v.Map) != mapCells || len(s.History) != historySize {
		t.Fatalf("map %d cells, history %d", len(v.Map), len(s.History))
	}
	mustFinish(t, m, id, site.data, 30*time.Second)
	if today := m.Snapshot().Today; today != int64(len(site.data)) {
		t.Fatalf("today shows %d bytes, downloaded %d", today, len(site.data))
	}
	v = m.Snapshot().Downloads[0]
	for _, c := range v.Map {
		if c != 2 {
			t.Fatal("finished file map is not all done")
		}
	}
}

func TestEmptyListIsNotNull(t *testing.T) {
	m := newManager(t, t.TempDir(), 2)
	b, _ := json.Marshal(m.Snapshot())
	if !strings.Contains(string(b), `"downloads":[]`) {
		t.Fatalf("empty list sent as %s", string(b)[:60])
	}
}

func TestSettingsSavedAndChecked(t *testing.T) {
	root := t.TempDir()
	m := newManager(t, root, 5)
	if _, err := m.SetSettings(Settings{DownloadDir: "relative\\path", Connections: 5}); err == nil {
		t.Fatal("relative folder accepted")
	}
	s, err := m.SetSettings(Settings{DownloadDir: filepath.Join(root, "x"), Connections: 99, MaxActive: 0, ScanFiles: false})
	if err != nil {
		t.Fatal(err)
	}
	if s.Connections != 32 || s.MaxActive != 3 {
		t.Fatalf("not limited: %+v", s)
	}
	m.Close()
	m2, err := New(testOptions(filepath.Join(root, "data")))
	if err != nil {
		t.Fatal(err)
	}
	defer m2.Close()
	if got := m2.Settings(); got.DownloadDir != filepath.Join(root, "x") || got.ScanFiles {
		t.Fatalf("settings not kept: %+v", got)
	}
}

func TestScanOffAndRiskyFlag(t *testing.T) {
	site := &fakeSite{}
	site.set(newData(20 << 10))
	srv := startSite(t, site)
	root := t.TempDir()
	m := newManager(t, root, 2)
	if _, err := m.SetSettings(Settings{DownloadDir: filepath.Join(root, "dl"), Connections: 2, MaxActive: 3, ScanFiles: false}); err != nil {
		t.Fatal(err)
	}
	before := scansDone.Load()
	d := mustFinish(t, m, add(t, m, srv.URL+"/setup.exe"), site.data, 10*time.Second)
	if d.Scan != ScanOff || scansDone.Load() != before {
		t.Fatalf("scan ran although switched off: %q", d.Scan)
	}
	if !d.Risky || filepath.Base(d.Dir) != "Programs" {
		t.Fatalf("risky=%v dir=%s", d.Risky, d.Dir)
	}
}

func TestCleanFileName(t *testing.T) {
	cases := map[string]string{
		`a<b>c:d"e/f\g|h?i*j.txt`: "a_b_c_d_e_f_g_h_i_j.txt",
		"con.txt":                 "_con.txt",
		"name. . ":                "name",
		"  spaced  ":              "spaced",
		"":                        "",
	}
	for in, want := range cases {
		if got := cleanFileName(in); got != want {
			t.Errorf("cleanFileName(%q) = %q, want %q", in, got, want)
		}
	}
	long := strings.Repeat("ሀ", 200) + ".mp4"
	if got := cleanFileName(long); len(got) > 150 || !strings.HasSuffix(got, ".mp4") {
		t.Errorf("long name not shortened well: %d bytes", len(got))
	}
	if got := fileNameFrom("", "https://x.com/", "application/pdf"); got != "download.pdf" {
		t.Errorf("fallback name %q", got)
	}
}

func TestContentRangeParsing(t *testing.T) {
	s, e, tot, ok := parseContentRange("bytes 100-199/1000")
	if !ok || s != 100 || e != 199 || tot != 1000 {
		t.Fatal("basic")
	}
	if _, _, tot, ok := parseContentRange("bytes 0-0/*"); !ok || tot != -1 {
		t.Fatal("star")
	}
	for _, bad := range []string{"", "bytes", "bytes 5-1/10", "items 0-1/2", "bytes a-b/c"} {
		if _, _, _, ok := parseContentRange(bad); ok {
			t.Fatalf("accepted %q", bad)
		}
	}
}

func TestRealDefenderScan(t *testing.T) {
	if testing.Short() {
		t.Skip("short mode")
	}
	if findDefender() == "" {
		t.Skip("Windows Defender not found")
	}
	p := filepath.Join(t.TempDir(), "hello.txt")
	if err := os.WriteFile(p, []byte("hello from SwiftGet tests"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, detail := DefenderScan(context.Background(), p)
	t.Logf("Defender: %s (%s)", res, detail)
	if res != ScanSafe {
		t.Fatalf("a harmless file was not reported safe: %s %s", res, detail)
	}
}
