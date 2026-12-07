package engine

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// guardedSite only gives the file to someone logged in (cookie) who came
// from its own page (Referer) with a real browser name, like many file hosts.
type guardedSite struct {
	data      []byte
	mu        sync.Mutex
	sawCookie []string // every Cookie header that arrived
}

func (s *guardedSite) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.sawCookie = append(s.sawCookie, r.Header.Get("Cookie"))
	s.mu.Unlock()
	if r.Header.Get("Cookie") != "session=abc" || r.Header.Get("Referer") != "https://files.example/page" ||
		r.Header.Get("User-Agent") != "TestBrowser/1" {
		http.Error(w, "log in first", http.StatusForbidden)
		return
	}
	w.Header().Set("Content-Disposition", `attachment; filename="server-name.bin"`)
	http.ServeContent(w, r, "", time.Unix(1700000000, 0), bytes.NewReader(s.data))
}

func TestBrowserDetailsLetLoginDownloadsWork(t *testing.T) {
	s := &guardedSite{data: newData(3 << 20)}
	srv := httptest.NewServer(s)
	defer srv.Close()
	m := newManager(t, t.TempDir(), 8)

	// Without the browser's details the site refuses.
	plain := add(t, m, srv.URL+"/f")
	d, _ := m.Wait(plain, 10*time.Second)
	if d.Status != StatusError || !strings.Contains(d.Error, "403") && !strings.Contains(strings.ToLower(d.Error), "refused") && !strings.Contains(strings.ToLower(d.Error), "not allowed") {
		t.Fatalf("without cookies: status=%s error=%q", d.Status, d.Error)
	}

	id, err := m.AddWith(AddOptions{URL: srv.URL + "/f", Referer: "https://files.example/page", Cookie: "session=abc", UserAgent: "TestBrowser/1"})
	if err != nil {
		t.Fatal(err)
	}
	d = mustFinish(t, m, id, s.data, 20*time.Second)
	if d.FileName != "server-name.bin" {
		t.Fatalf("name %q", d.FileName)
	}
	if d.Cookie != "" {
		t.Fatal("login cookie still kept after the download finished")
	}
	m.saveNow()
	saved, _ := os.ReadFile(m.listPath())
	if bytes.Contains(saved, []byte("session=abc")) {
		t.Fatal("login cookie written to downloads.json after finishing")
	}
	v := m.Snapshot()
	found := false
	for _, x := range v.Downloads {
		if x.ID == id {
			found = x.FromBrowser
		}
	}
	if !found {
		t.Fatal("not marked as coming from the browser")
	}
}

func TestBrowserNameIsUsed(t *testing.T) {
	s := &guardedSite{data: newData(100 << 10)}
	srv := httptest.NewServer(s)
	defer srv.Close()
	m := newManager(t, t.TempDir(), 4)
	id, err := m.AddWith(AddOptions{URL: srv.URL + "/f?id=7", Referer: "https://files.example/page", Cookie: "session=abc",
		UserAgent: "TestBrowser/1", FileName: `My Report: final?.pdf`})
	if err != nil {
		t.Fatal(err)
	}
	d := mustFinish(t, m, id, s.data, 20*time.Second)
	if d.FileName != "My Report_ final_.pdf" {
		t.Fatalf("name %q", d.FileName)
	}
	if !strings.HasSuffix(d.Dir, "Documents") {
		t.Fatalf("sorted into %q, want Documents", d.Dir)
	}
}

// Login cookies of one site must never be sent to another site, even when
// the first site redirects there (for example to a download mirror).
func TestCookiesNeverGoToAnotherSite(t *testing.T) {
	data := newData(2 << 20)
	var mu sync.Mutex
	var leaked []string
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		if c := r.Header.Get("Cookie"); c != "" {
			leaked = append(leaked, c)
		}
		mu.Unlock()
		http.ServeContent(w, r, "", time.Unix(1700000000, 0), bytes.NewReader(data))
	}))
	defer other.Close()
	// "localhost" and "127.0.0.1" are different sites as far as cookies go.
	otherURL := strings.Replace(other.URL, "127.0.0.1", "localhost", 1)
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, otherURL+"/mirror.bin", http.StatusFound)
	}))
	defer first.Close()

	m := newManager(t, t.TempDir(), 8)
	id, err := m.AddWith(AddOptions{URL: first.URL + "/get", Cookie: "secret=1"})
	if err != nil {
		t.Fatal(err)
	}
	mustFinish(t, m, id, data, 20*time.Second)
	mu.Lock()
	defer mu.Unlock()
	if len(leaked) > 0 {
		t.Fatalf("login cookie sent to another site: %v", leaked)
	}
}

func TestBrowserDetailsCannotInjectHeaders(t *testing.T) {
	var got http.Header
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		got = r.Header.Clone()
		mu.Unlock()
		w.Write([]byte("ok"))
	}))
	defer srv.Close()
	m := newManager(t, t.TempDir(), 1)
	id, err := m.AddWith(AddOptions{URL: srv.URL + "/x.txt", Referer: "https://a.example/\r\nX-Evil: 1", UserAgent: "UA\nX-Evil: 2"})
	if err != nil {
		t.Fatal(err)
	}
	mustFinish(t, m, id, []byte("ok"), 10*time.Second)
	mu.Lock()
	defer mu.Unlock()
	if got.Get("X-Evil") != "" {
		t.Fatal("a header was smuggled in")
	}
}
