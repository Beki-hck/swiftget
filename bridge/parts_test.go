package bridge

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"swiftget/catcher"
	"swiftget/engine"
)

// A fake extension on the live line: it answers "resolve" with the file's
// link (or with "failed" for pages named in fail), and remembers the order
// and how many pages were open at once.
type fakeExt struct {
	c       *websocket.Conn
	mu      sync.Mutex
	order   []string
	open    int
	maxOpen int
}

func TestPartsGetTheirLinksThroughChrome(t *testing.T) {
	root := t.TempDir()
	files := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		http.ServeContent(w, r, "", time.Time{}, strings.NewReader(strings.Repeat(filepath.Base(r.URL.Path), 5000)))
	}))
	t.Cleanup(files.Close)
	m, err := engine.New(engine.Options{DataDir: filepath.Join(root, "data")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	if _, err := m.SetSettings(engine.Settings{DownloadDir: filepath.Join(root, "dl"), Connections: 2, MaxActive: 3}); err != nil {
		t.Fatal(err)
	}
	a := New(m)
	live := &catcher.Live{}
	p := StartPages(a, live)
	t.Cleanup(p.Stop)
	door := httptest.NewServer((&catcher.Server{Live: live, Version: "t"}).Handler())
	t.Cleanup(door.Close)

	dir := filepath.Join(root, "Games", "Tea Quest")
	var ids []string
	for _, n := range []string{"1", "2", "3", "4", "5", "6"} {
		id, err := m.AddWith(engine.AddOptions{URL: "https://datanodes.to/x" + n + "/tea.part" + n + ".rar", HostPage: true,
			Set: "Tea Quest", Dir: dir, FileName: "tea.part" + n + ".rar"})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
		time.Sleep(3 * time.Millisecond)
	}
	time.Sleep(700 * time.Millisecond)
	if st := a.PartsStatus(); st.Chrome {
		t.Fatal("Chrome said to be connected before it was")
	}
	if d, _ := m.Get(ids[0]); d.Status != engine.StatusLink {
		t.Fatalf("started without Chrome: %s", d.Status)
	}

	h := http.Header{}
	h.Set("Origin", "chrome-extension://"+catcher.ExtensionID)
	c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(door.URL, "http")+"/live", h)
	if err != nil {
		t.Fatal(err)
	}
	ext := &fakeExt{c: c}
	var wmu sync.Mutex
	send := func(m catcher.Msg) { wmu.Lock(); _ = c.WriteJSON(m); wmu.Unlock() }
	asked := 0
	go func() {
		for {
			var in catcher.Msg
			if c.ReadJSON(&in) != nil {
				return
			}
			if in.Type != "resolve" {
				continue
			}
			ext.mu.Lock()
			ext.order = append(ext.order, in.Name)
			ext.open++
			if ext.open > ext.maxOpen {
				ext.maxOpen = ext.open
			}
			asked++
			n := asked
			ext.mu.Unlock()
			go func(in catcher.Msg, n int) {
				time.Sleep(150 * time.Millisecond)
				send(catcher.Msg{Type: "note", Job: in.Job, Text: "Waiting out the countdown…"})
				time.Sleep(150 * time.Millisecond)
				ext.mu.Lock()
				ext.open--
				ext.mu.Unlock()
				if in.Name == "tea.part3.rar" && n == 3 { // the first try at part 3: the host says wait
					send(catcher.Msg{Type: "failed", Job: in.Job, Again: true, Wait: 1, Text: "wait a bit"})
					return
				}
				if in.Name == "tea.part6.rar" {
					send(catcher.Msg{Type: "failed", Job: in.Job, Text: "The file is no longer on datanodes.to (it was removed)."})
					return
				}
				send(catcher.Msg{Type: "link", Job: in.Job, URL: files.URL + "/dl/" + in.Name, Referrer: in.Page})
			}(in, n)
		}
	}()

	for end := time.Now().Add(30 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		done := 0
		for _, id := range ids[:5] {
			if d, _ := m.Get(id); d.Status == engine.StatusDone {
				done++
			}
		}
		d6, _ := m.Get(ids[5])
		if done == 5 && d6.Status == engine.StatusError {
			break
		}
		if time.Now().After(end) {
			for _, id := range ids {
				d, _ := m.Get(id)
				t.Logf("%s %s %q %q", d.FileName, d.Status, d.Note, d.Error)
			}
			t.Fatal("parts did not finish")
		}
	}
	ext.mu.Lock()
	order := strings.Join(ext.order, " ")
	maxOpen := ext.maxOpen
	ext.mu.Unlock()
	if !strings.HasPrefix(order, "tea.part1.rar tea.part2.rar tea.part3.rar") {
		t.Fatalf("pages not asked for in order: %s", order)
	}
	if maxOpen > 3 {
		t.Fatalf("%d pages open at once (most 3)", maxOpen)
	}
	for i := 0; i < 5; i++ {
		b, err := os.ReadFile(filepath.Join(dir, "tea.part"+string(rune('1'+i))+".rar"))
		if err != nil || !strings.HasPrefix(string(b), "tea.part") {
			t.Fatalf("part %d: %v", i+1, err)
		}
	}
	if d, _ := m.Get(ids[5]); !strings.Contains(d.Error, "removed") {
		t.Fatalf("part 6 error %q", d.Error)
	}
	// Chrome goes away: nothing is lost, parts wait for it.
	c.Close()
	for end := time.Now().Add(5 * time.Second); a.PartsStatus().Chrome; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("still connected after Chrome went away")
		}
	}
}
