package bridge

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"swiftget/engine"
)

// Chrome waits 1.5 seconds for an answer and then downloads the file too, so
// a refresh answers at once however slow the site is; a file that turns out
// to be another one becomes its own download.
func TestRefreshFromChromeAnswersAtOnce(t *testing.T) {
	a, m := newTestApp(t)
	defer m.Close()
	body := strings.Repeat("tea", 100000)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/gone") {
			w.WriteHeader(410)
			return
		}
		time.Sleep(1800 * time.Millisecond)
		http.ServeContent(w, r, "", time.Time{}, strings.NewReader(body))
	}))
	defer srv.Close()
	old := OpenOnPC
	page := ""
	OpenOnPC = func(l string) error { page = l; return nil }
	defer func() { OpenOnPC = old }()

	id, err := m.AddWith(engine.AddOptions{URL: srv.URL + "/gone/tea.pdf", FileName: "tea.pdf", UserAgent: "Chrome",
		Referer: srv.URL + "/", From: srv.URL + "/download/task-12"})
	if err != nil {
		t.Fatal(err)
	}
	if d, _ := m.Wait(id, 10*time.Second); d.Status != engine.StatusError {
		t.Fatalf("status %s", d.Status)
	}
	caught := make(chan string, 1)
	door := FromChrome(a, m.AddWith, func(id string) { caught <- id })
	if _, err := a.RefreshFromPage(id); err != nil {
		t.Fatal(err)
	}
	defer a.CancelRefresh()
	if page != srv.URL+"/download/task-12" {
		t.Fatalf("opened %q, not the page the download was clicked on", page)
	}
	send := func(link, name string) string {
		t.Helper()
		start := time.Now()
		got, err := door(engine.AddOptions{URL: srv.URL + link, FileName: name, UserAgent: "Chrome"})
		if err != nil {
			t.Fatal(err)
		}
		if d := time.Since(start); d > 500*time.Millisecond {
			t.Fatalf("Chrome waited %s", d)
		}
		return got
	}
	send("/other", "holiday.jpg")
	if !a.RefreshStatus(id).Looking {
		t.Fatal("does not say that it is checking")
	}
	select {
	case n := <-caught:
		if n == id {
			t.Fatal("the other file was put into the old download")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the other file was lost")
	}
	if s := a.RefreshStatus(id); !s.Waiting || s.Done || s.Error == "" {
		t.Fatalf("after the wrong file: %+v", s)
	}
	if got := send("/fresh", "tea (1).pdf"); got != id {
		t.Fatalf("taken as %s", got)
	}
	waitTrue(t, "fresh link taken", func() bool { return a.RefreshStatus(id).Done })
	if d, _ := m.Wait(id, 20*time.Second); d.Status != engine.StatusDone || d.Size != int64(len(body)) {
		t.Fatalf("%s %d %s", d.Status, d.Size, d.Error)
	}
}
