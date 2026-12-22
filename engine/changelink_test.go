package engine

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// halfDone gives a paused download that is partly here.
func halfDone(t *testing.T, m *Manager, link string) string {
	t.Helper()
	id := add(t, m, link)
	waitFor(t, "30% done", 20*time.Second, func() bool { return progress(m, id) > 0.3 })
	m.Pause(id)
	m.Wait(id, 10*time.Second)
	return id
}

func wantRefused(t *testing.T, err error, words string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), words) {
		t.Fatalf("error %v, want one with %q", err, words)
	}
}

// Sites that make a file on the spot give it a new ETag and date each time:
// a fresh link to the same size carries on, it does not start again.
func TestFreshLinkWithNewMarksKeepsProgress(t *testing.T) {
	site := &fakeSite{rate: 256 << 10}
	site.set(newData(2 << 20))
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/fresh.bin" {
			site.mu.Lock()
			n++
			site.etag = fmt.Sprintf(`"new-%d"`, n)
			site.mu.Unlock()
		}
		site.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	m := newManager(t, t.TempDir(), 4)
	id := halfDone(t, m, srv.URL+"/old.bin")
	before := site.served.Load()
	if err := m.ChangeLink(id, srv.URL+"/fresh.bin"); err != nil {
		t.Fatal(err)
	}
	d := mustFinish(t, m, id, site.data, 30*time.Second)
	if got := site.served.Load() - before; got > int64(len(site.data))*8/10 {
		t.Fatalf("started again: %d bytes came after the fresh link (note %q)", got, d.Note)
	}
}

func TestSameOldLinkIsRefused(t *testing.T) {
	site := &fakeSite{rate: 128 << 10}
	site.set(newData(1 << 20))
	srv := startSite(t, site)
	m := newManager(t, t.TempDir(), 2)
	id := halfDone(t, m, srv.URL+"/f.bin")
	wantRefused(t, m.ChangeLink(id, " "+srv.URL+"/f.bin "), "already has")
	if d, _ := m.Get(id); d.Status != StatusPaused {
		t.Fatalf("status %s", d.Status)
	}
}

// A web page (the copied address of the page, not of the file) says so.
func TestPageAsFreshLinkIsRefused(t *testing.T) {
	site := &fakeSite{rate: 128 << 10}
	site.set(newData(1 << 20))
	srv := startSite(t, site)
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html>Download</html>"))
	}))
	t.Cleanup(page.Close)
	m := newManager(t, t.TempDir(), 2)
	id := halfDone(t, m, srv.URL+"/f.bin")
	wantRefused(t, m.ChangeLink(id, page.URL+"/download"), "web page")
}

// A wrong link for a running download: it goes on with the link it had.
func TestWrongFreshLinkLeavesItRunning(t *testing.T) {
	site := &fakeSite{rate: 256 << 10}
	site.set(newData(1 << 20))
	srv := startSite(t, site)
	other := &fakeSite{}
	other.set(newData(50 << 10))
	srv2 := startSite(t, other)
	m := newManager(t, t.TempDir(), 2)
	id := add(t, m, srv.URL+"/f.bin")
	waitFor(t, "20% done", 20*time.Second, func() bool { return progress(m, id) > 0.2 })
	wantRefused(t, m.ChangeLink(id, srv2.URL+"/f.bin"), "different file")
	mustFinish(t, m, id, site.data, 30*time.Second)
}

// Nothing is here yet, and the site made the file again with another size
// (iLovePDF): the fresh link is taken. From Chrome only with the same name.
func TestFreshLinkWithNothingHereTakesANewSize(t *testing.T) {
	gone := &fakeSite{status: 410}
	gone.set(newData(10))
	srv := startSite(t, gone)
	site := &fakeSite{}
	site.set(newData(300 << 10))
	srv2 := startSite(t, site)
	m := newManager(t, t.TempDir(), 4)
	stopped := func(name string) string {
		id, err := m.AddWith(AddOptions{URL: srv.URL + "/v1/abc", FileName: name, UserAgent: "Chrome"})
		if err != nil {
			t.Fatal(err)
		}
		m.Wait(id, 10*time.Second)
		m.mu.Lock()
		m.find(id).Size = 12345 // it was known before the link ran out
		m.mu.Unlock()
		return id
	}
	id := stopped("sales guide.pdf")
	err := m.ChangeLinkWith(id, AddOptions{URL: srv2.URL + "/v1/x", FileName: "holiday.jpg", UserAgent: "Chrome"})
	wantRefused(t, err, "name does not match")
	if err := m.ChangeLinkWith(id, AddOptions{URL: srv2.URL + "/v1/x", FileName: "sales guide (3).pdf", UserAgent: "Chrome"}); err != nil {
		t.Fatal(err)
	}
	mustFinish(t, m, id, site.data, 20*time.Second)
	id = stopped("report.pdf")
	if err := m.ChangeLink(id, srv2.URL+"/v1/y"); err != nil { // pasted: the person says it is the one
		t.Fatal(err)
	}
	mustFinish(t, m, id, site.data, 20*time.Second)
}
