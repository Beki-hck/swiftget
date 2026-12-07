package bridge

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestNewerVersion(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{{"0.10.0", "0.9.2", true}, {"1.0", "0.99.9", true}, {"0.9.0", "0.9.0", false}, {"v0.9.1", "0.9.0", true}, {"0.8.9", "0.9.0", false}} {
		if newer(c.a, c.b) != c.want {
			t.Errorf("newer(%s, %s) != %v", c.a, c.b, c.want)
		}
	}
}

func TestUpdate(t *testing.T) {
	a, _ := newTestApp(t)
	setup := []byte("pretend setup program")
	sum := sha256.Sum256(setup)
	good := hex.EncodeToString(sum[:])
	feed := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest.json":
			fmt.Fprint(w, feed)
		case "/SwiftGet-Setup.exe":
			w.Write(setup)
		}
	}))
	defer srv.Close()
	oldFeed, oldVer, oldStart, oldQuit := UpdateFeed, Version, startSetup, QuitApp
	defer func() { UpdateFeed, Version, startSetup, QuitApp = oldFeed, oldVer, oldStart, oldQuit }()
	QuitApp = func(*App) {}
	var started string
	startSetup = func(path string, pid int) error { started = path; return nil }
	Version = "0.9.0"

	UpdateFeed = ""
	if info, err := a.CheckUpdate(); err != nil || info.On {
		t.Fatalf("not set up: %+v %v", info, err)
	}
	UpdateFeed = srv.URL + "/latest.json"
	rel := func(v, sha string) string {
		return fmt.Sprintf(`{"version":%q,"url":%q,"sha256":%q,"notes":"Faster."}`, v, srv.URL+"/SwiftGet-Setup.exe", sha)
	}
	feed = rel("0.9.0", good)
	if info, err := a.CheckUpdate(); err != nil || info.Newer {
		t.Fatalf("same version offered: %+v %v", info, err)
	}
	if err := a.InstallUpdate(); err == nil || !strings.Contains(err.Error(), "newest") {
		t.Fatalf("%v", err)
	}
	feed = rel("0.10.0", strings.Repeat("0", 64)) // a wrong fingerprint
	if info, _ := a.CheckUpdate(); !info.Newer || info.Latest != "0.10.0" || info.Notes != "Faster." {
		t.Fatalf("%+v", info)
	}
	if err := a.InstallUpdate(); err == nil || !strings.Contains(err.Error(), "fingerprint") || started != "" {
		t.Fatalf("a wrong file was started: %v %q", err, started)
	}
	feed = rel("0.10.0", good)
	if err := a.InstallUpdate(); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(started); string(b) != string(setup) {
		t.Fatalf("started %q", started)
	}
	feed = "not json"
	if _, err := a.CheckUpdate(); err == nil {
		t.Fatal("broken feed accepted")
	}
}
