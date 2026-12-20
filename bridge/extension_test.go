package bridge

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"swiftget/catcher"
)

// After an update Chrome still runs the old extension: it is told once to
// take the newer one, and the window knows what Chrome runs.
func TestOldExtensionIsToldToReload(t *testing.T) {
	dir := t.TempDir()
	write := func(s string) {
		if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"version":"0.8.0"}`)
	old := extensionFolder
	extensionFolder = func() string { return dir }
	defer func() { extensionFolder = old }()
	a, _ := newTestApp(t)
	live := &catcher.Live{}
	p := StartPages(a, live)
	t.Cleanup(p.Stop)
	door := httptest.NewServer((&catcher.Server{Live: live, Version: "t"}).Handler())
	t.Cleanup(door.Close)

	// connect says hello with a version and returns what SwiftGet answers within half a second.
	connect := func(version string) (string, *websocket.Conn) {
		t.Helper()
		c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(door.URL, "http")+"/live",
			http.Header{"Origin": {"chrome-extension://" + catcher.ExtensionID}})
		if err != nil {
			t.Fatal(err)
		}
		_ = c.WriteJSON(catcher.Msg{Type: "hello", Version: version})
		_ = c.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
		var m catcher.Msg
		if c.ReadJSON(&m) != nil {
			return "", c
		}
		return m.Type + " " + m.Version, c
	}
	if i := a.ExtensionInfo(); i.Connected || i.Old || i.Newest != "0.8.0" || i.Folder != dir {
		t.Fatalf("nothing connected: %+v", i)
	}
	got, c := connect("0.7.1")
	if got != "reload 0.8.0" {
		t.Fatalf("old extension got %q", got)
	}
	if i := a.ExtensionInfo(); !i.Connected || !i.Old || i.Version != "0.7.1" {
		t.Fatalf("old one: %+v", i)
	}
	c.Close()
	// It comes back just as old (Chrome loaded it from another folder): not told again and again.
	got, c = connect("0.7.1")
	if got != "" {
		t.Fatalf("told twice: %q", got)
	}
	c.Close()
	// The newest, or a newer one: left alone.
	for _, v := range []string{"0.8.0", "0.10.0"} {
		got, c = connect(v)
		if i := a.ExtensionInfo(); got != "" || !i.Connected || i.Old {
			t.Fatalf("%s: %q %+v", v, got, i)
		}
		c.Close()
	}
	for end := time.Now().Add(5 * time.Second); a.ExtensionInfo().Connected; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("still connected after Chrome closed")
		}
	}
	// A broken or missing manifest never asks for anything.
	write(`{`)
	if got, c = connect("0.6.0"); got != "" {
		t.Fatalf("broken manifest: %q", got)
	}
	c.Close()
}
