package engine

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fileHost hands out links that work only while their token is valid, like
// real file hosts (their links run out after a while).
type fileHost struct {
	mu    sync.Mutex
	valid map[string]bool
	data  []byte
	rate  int // bytes per second per answer (0 = full speed)
}

func (h *fileHost) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) >= 2 && parts[0] == "page" {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html><body><button>Free download</button></body></html>"))
		return
	}
	if len(parts) != 3 || parts[0] != "dl" {
		http.NotFound(w, r)
		return
	}
	h.mu.Lock()
	ok, data, rate := h.valid[parts[1]], h.data, h.rate
	h.mu.Unlock()
	if !ok {
		w.WriteHeader(403)
		return
	}
	http.ServeContent(&hostWriter{ResponseWriter: w, h: h, token: parts[1], rate: rate}, r, "", time.Time{}, bytes.NewReader(data))
}

// hostWriter sends slowly and cuts the connection when the link runs out.
type hostWriter struct {
	http.ResponseWriter
	h     *fileHost
	token string
	rate  int
}

func (w *hostWriter) Write(p []byte) (int, error) {
	total := 0
	for len(p) > 0 {
		w.h.mu.Lock()
		ok := w.h.valid[w.token]
		w.h.mu.Unlock()
		if !ok {
			panic(http.ErrAbortHandler)
		}
		c := p
		if w.rate > 0 && len(c) > w.rate/20 {
			c = c[:w.rate/20]
		}
		n, err := w.ResponseWriter.Write(c)
		total += n
		if err != nil {
			return total, err
		}
		p = p[n:]
		if w.rate > 0 {
			time.Sleep(50 * time.Millisecond)
		}
	}
	return total, nil
}

func (h *fileHost) token(t string, on bool) {
	h.mu.Lock()
	if h.valid == nil {
		h.valid = map[string]bool{}
	}
	h.valid[t] = on
	h.mu.Unlock()
}

// Parts from a file host wait for their link, are handed out in order and
// at most N at a time per host, then download normally into their folder.
func TestHostPagePartsInOrder(t *testing.T) {
	root := t.TempDir()
	h := &fileHost{data: newData(200 << 10)}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	m := askManager(t, root) // asking is on: parts never ask
	dir := filepath.Join(root, "Game")
	var ids []string
	for _, n := range []string{"01", "02", "03"} {
		id, err := m.AddWith(AddOptions{URL: srv.URL + "/page/x" + n + "/game.part" + n + ".rar", HostPage: true, Set: "Game", Dir: dir, FileName: "game.part" + n + ".rar", Ask: true})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
		time.Sleep(5 * time.Millisecond) // keeps the order clear
	}
	time.Sleep(300 * time.Millisecond)
	for _, id := range ids {
		if s := status(m, id); s != StatusLink {
			t.Fatalf("status %s, want link (nothing may start without its real link)", s)
		}
	}
	j1, ok1 := m.TakeLinkJob(2)
	j2, ok2 := m.TakeLinkJob(2)
	_, ok3 := m.TakeLinkJob(2)
	if !ok1 || !ok2 || ok3 || j1.ID != ids[0] || j2.ID != ids[1] || j1.Name != "game.part01.rar" || j1.Set != "Game" {
		t.Fatalf("jobs %+v %v, %+v %v, third %v", j1, ok1, j2, ok2, ok3)
	}
	h.token("a", true)
	if err := m.GiveLink(j1.ID, AddOptions{URL: srv.URL + "/dl/a/file", Referer: j1.Page}); err != nil {
		t.Fatal(err)
	}
	d := mustFinish(t, m, ids[0], h.data, 20*time.Second)
	if d.SavedAs != filepath.Join(dir, "game.part01.rar") {
		t.Fatalf("saved as %s", d.SavedAs)
	}
	// Part 1 is done: part 3 may now get its link.
	j3, ok := m.TakeLinkJob(2)
	if !ok || j3.ID != ids[2] {
		t.Fatalf("after part 1: %+v %v", j3, ok)
	}
	// A page that could not be gone through: tried again later, or stopped.
	m.LinkFailed(j3.ID, "Chrome is not open.", true)
	if s := status(m, j3.ID); s != StatusLink {
		t.Fatalf("after a failure to try again: %s", s)
	}
	if j, ok := m.TakeLinkJob(2); !ok || j.ID != ids[2] {
		t.Fatal("it was not offered again")
	}
	// The host says "wait": not offered again until the wait is over.
	m.LinkLater(ids[2], "Free downloads are limited; trying again soon.", 400*time.Millisecond)
	if _, ok := m.TakeLinkJob(2); ok {
		t.Fatal("offered again before the wait was over")
	}
	if d, _ := m.Get(ids[2]); !strings.Contains(d.Note, "limited") {
		t.Fatalf("note %q", d.Note)
	}
	time.Sleep(500 * time.Millisecond)
	if j, ok := m.TakeLinkJob(2); !ok || j.ID != ids[2] {
		t.Fatal("not offered again after the wait")
	}
	m.LinkFailed(ids[2], "The file was removed from the host.", false)
	if d, _ := m.Get(ids[2]); d.Status != StatusError || !strings.Contains(d.Error, "removed") {
		t.Fatalf("after a final failure: %s %q", d.Status, d.Error)
	}
	// Pause and resume keep it waiting for its link.
	m.Pause(j2.ID)
	m.Resume(j2.ID)
	if s := status(m, j2.ID); s != StatusLink {
		t.Fatalf("after pause+resume: %s", s)
	}
}

// A link that runs out in the middle: a fresh one is got from the page and
// the download carries on from where it stopped (not from the start).
func TestHostLinkRunsOutAndIsReplaced(t *testing.T) {
	root := t.TempDir()
	h := &fileHost{data: newData(1 << 20), rate: 128 << 10}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	m := newManager(t, root, 4)
	id, err := m.AddWith(AddOptions{URL: srv.URL + "/page/p1/big.rar", HostPage: true, Dir: root, FileName: "big.rar"})
	if err != nil {
		t.Fatal(err)
	}
	j, _ := m.TakeLinkJob(1)
	h.token("old", true)
	if err := m.GiveLink(j.ID, AddOptions{URL: srv.URL + "/dl/old/f"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "some bytes", 10*time.Second, func() bool { d, _ := m.Get(id); return d.Downloaded() > 200<<10 })
	h.token("old", false) // the link runs out
	waitFor(t, "asking for a fresh link", 15*time.Second, func() bool { return status(m, id) == StatusLink })
	d, _ := m.Get(id)
	got := d.Downloaded()
	if got == 0 || d.Relinks != 1 || !strings.Contains(d.Note, "fresh") {
		t.Fatalf("after the link ran out: %d bytes kept, relinks %d, note %q", got, d.Relinks, d.Note)
	}
	j, ok := m.TakeLinkJob(1)
	if !ok || j.ID != id {
		t.Fatal("not offered for a fresh link")
	}
	h.mu.Lock()
	h.rate = 0
	h.mu.Unlock()
	h.token("new", true)
	if err := m.GiveLink(id, AddOptions{URL: srv.URL + "/dl/new/f"}); err != nil {
		t.Fatal(err)
	}
	d = mustFinish(t, m, id, h.data, 20*time.Second)
	if strings.Contains(d.Note, "started again from the beginning") {
		t.Fatalf("it started again instead of carrying on: %q", d.Note)
	}
}

// A file link that opens a web page (a file host's page) is not saved as
// the file: it says what happened.
func TestPageInsteadOfFileIsExplained(t *testing.T) {
	root := t.TempDir()
	h := &fileHost{}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	m := newManager(t, root, 4)
	id := add(t, m, srv.URL+"/page/abc/Game.part01.rar")
	waitFor(t, "an error", 10*time.Second, func() bool { return status(m, id) == StatusError })
	d, _ := m.Get(id)
	if !strings.Contains(d.Error, "opens a web page") {
		t.Fatalf("error = %q", d.Error)
	}
	if d.SavedAs != "" {
		t.Fatal("the web page was saved as the file")
	}
}
