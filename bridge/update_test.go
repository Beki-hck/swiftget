package bridge

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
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
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest.json":
			fmt.Fprint(w, feed)
		case "/SwiftGet-Setup.exe":
			w.Write(setup)
		}
	}))
	defer srv.Close()
	oldFeed, oldVer, oldStart, oldQuit, oldKey, oldClient := UpdateFeed, Version, startSetup, QuitApp, UpdateKey, updateClient
	defer func() {
		UpdateFeed, Version, startSetup, QuitApp, UpdateKey, updateClient = oldFeed, oldVer, oldStart, oldQuit, oldKey, oldClient
	}()
	updateClient = srv.Client()
	pub, priv, _ := ed25519.GenerateKey(nil)
	_, otherKey, _ := ed25519.GenerateKey(nil)
	UpdateKey = pub
	QuitApp = func(*App) {}
	var started string
	startSetup = func(path string, pid int) error { started = path; return nil }
	Version = "0.9.0"

	UpdateFeed = ""
	if info, err := a.CheckUpdate(); err != nil || info.On {
		t.Fatalf("not set up: %+v %v", info, err)
	}
	UpdateFeed = srv.URL + "/latest.json"
	signed := func(r Release, key ed25519.PrivateKey) string {
		b, _ := json.Marshal(SignRelease(r, key))
		return string(b)
	}
	rel := func(v, sha string) string {
		return signed(Release{Version: v, URL: srv.URL + "/SwiftGet-Setup.exe", SHA256: sha, Notes: "Faster."}, priv)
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
	// Not signed, signed with another key, or changed after signing: ignored.
	started = ""
	good10 := Release{Version: "0.11.0", URL: srv.URL + "/SwiftGet-Setup.exe", SHA256: good, Notes: "Faster."}
	b, _ := json.Marshal(good10)
	changed := SignRelease(good10, priv)
	changed.Version = "0.12.0"
	c, _ := json.Marshal(changed)
	for name, f := range map[string]string{"no signature": string(b), "another key": signed(good10, otherKey), "changed": string(c)} {
		feed = f
		if info, err := a.CheckUpdate(); err == nil || !strings.Contains(err.Error(), "not signed") || info.Newer {
			t.Errorf("%s: %+v %v", name, info, err)
		}
		if err := a.InstallUpdate(); err == nil || started != "" {
			t.Errorf("%s: installed: %v", name, err)
		}
	}
	// The setup program must come over https, the feed too.
	feed = signed(Release{Version: "0.11.0", URL: strings.Replace(srv.URL, "https://", "http://", 1) + "/SwiftGet-Setup.exe", SHA256: good}, priv)
	if err := a.InstallUpdate(); err == nil || !strings.Contains(err.Error(), "https") || started != "" {
		t.Errorf("http setup program: %v", err)
	}
	feed = rel("0.11.0", good)
	UpdateFeed = strings.Replace(UpdateFeed, "https://", "http://", 1)
	if _, err := a.CheckUpdate(); err == nil || !strings.Contains(err.Error(), "https") {
		t.Errorf("http feed: %v", err)
	}
	UpdateFeed = srv.URL + "/latest.json"
	// No key: updates are not set up.
	UpdateKey = nil
	if info, _ := a.CheckUpdate(); info.On {
		t.Error("updates on without a key")
	}
	UpdateKey = pub
	feed = "not json"
	if _, err := a.CheckUpdate(); err == nil {
		t.Fatal("broken feed accepted")
	}
}
