package catcher

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// The live line: only the extension may open it (a web page cannot), messages
// go both ways, and a newer connection replaces an older one.
func TestLiveLine(t *testing.T) {
	var mu sync.Mutex
	var got []Msg
	var changes []bool
	live := &Live{
		OnMessage: func(m Msg) { mu.Lock(); got = append(got, m); mu.Unlock() },
		OnChange:  func(on bool) { mu.Lock(); changes = append(changes, on); mu.Unlock() },
	}
	s := &Server{Version: "test", Live: live}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	ws := "ws" + strings.TrimPrefix(ts.URL, "http") + "/live"
	dial := func(origin, host string) (*websocket.Conn, int) {
		h := http.Header{}
		if origin != "" {
			h.Set("Origin", origin)
		}
		d := websocket.Dialer{HandshakeTimeout: 3 * time.Second}
		u := ws
		if host != "" {
			h.Set("Host", host)
		}
		c, resp, err := d.Dial(u, h)
		code := 0
		if resp != nil {
			code = resp.StatusCode
		}
		if err != nil {
			return nil, code
		}
		return c, code
	}
	if c, code := dial("https://evil.example", ""); c != nil || code != 403 {
		t.Fatalf("a web page opened the live line (code %d)", code)
	}
	if c, code := dial("", ""); c != nil || code != 403 {
		t.Fatalf("no origin opened the live line (code %d)", code)
	}
	c1, code := dial(extOrigin, "")
	if c1 == nil {
		t.Fatalf("the extension could not connect: %d", code)
	}
	waitUntil(t, "connected", live.Connected)
	if err := live.Send(Msg{Type: "resolve", Job: "j1", Page: "https://datanodes.to/x/a.rar", Name: "a.rar"}); err != nil {
		t.Fatal(err)
	}
	var in Msg
	_ = c1.SetReadDeadline(time.Now().Add(3 * time.Second))
	if err := c1.ReadJSON(&in); err != nil || in.Type != "resolve" || in.Job != "j1" || in.Name != "a.rar" {
		t.Fatalf("extension got %+v %v", in, err)
	}
	_ = c1.WriteJSON(Msg{Type: "pong"})
	_ = c1.WriteJSON(Msg{Type: "link", Job: "j1", URL: "https://dl.example/a.rar"})
	waitUntil(t, "the link message", func() bool { mu.Lock(); defer mu.Unlock(); return len(got) == 1 })
	if got[0].Type != "link" || got[0].URL != "https://dl.example/a.rar" {
		t.Fatalf("app got %+v (pongs must not be passed on)", got)
	}
	// A second Chrome connects: it takes over, the first is closed.
	c2, _ := dial(extOrigin, "")
	if c2 == nil {
		t.Fatal("second connection refused")
	}
	_ = c1.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, _, err := c1.ReadMessage(); err == nil {
		t.Fatal("the old connection was not closed")
	}
	_ = live.Send(Msg{Type: "ping"})
	_ = c2.SetReadDeadline(time.Now().Add(3 * time.Second))
	if err := c2.ReadJSON(&in); err != nil || in.Type != "ping" {
		t.Fatalf("new connection got %+v %v", in, err)
	}
	c2.Close()
	waitUntil(t, "disconnected", func() bool { return !live.Connected() })
	if err := live.Send(Msg{Type: "ping"}); err != ErrNoExtension {
		t.Fatalf("send with nobody there: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(changes) < 2 || changes[len(changes)-1] {
		t.Fatalf("changes %v", changes)
	}
}

func waitUntil(t *testing.T, what string, f func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if f() {
			return
		}
	}
	t.Fatal("timed out waiting for " + what)
}
