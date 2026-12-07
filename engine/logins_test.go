package engine

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"swiftget/internal/testpage"
)

func TestFTPLinks(t *testing.T) {
	l, err := testpage.ServeFTP("127.0.0.1:0", 512<<10)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	base := "ftp://" + l.Addr().String()
	root := t.TempDir()
	m := newManager(t, root, 4)

	// A public file, with several connections.
	id := add(t, m, base+"/pub/1572864/tea-box.bin")
	d := mustFinish(t, m, id, testpage.FTPData(1572864), 30*time.Second)
	if !d.Resumable || len(d.Segments) < 2 {
		t.Fatalf("resumable=%v parts=%d, want many connections", d.Resumable, len(d.Segments))
	}

	// A private one: no login yet -> a plain message, then it works with one.
	id = add(t, m, base+"/private/65536/secret.bin")
	d, _ = m.Wait(id, 20*time.Second)
	if d.Status != StatusError || !strings.Contains(d.Error, "username and password") {
		t.Fatalf("status %s error %q", d.Status, d.Error)
	}
	if err := m.SetLogins([]Login{{Host: "127.0.0.1", User: testpage.FTPUser, Pass: testpage.FTPPass}}); err != nil {
		t.Fatal(err)
	}
	m.Resume(id)
	mustFinish(t, m, id, testpage.FTPData(65536), 20*time.Second)

	// The window never gets the password; the file has it only locked.
	ls := m.Logins()
	if len(ls) != 1 || ls[0].Pass != "" || !ls[0].HasPass || ls[0].User != "tea" {
		t.Fatalf("logins for the window: %+v", ls)
	}
	b, _ := os.ReadFile(filepath.Join(root, "data", "logins.json"))
	if len(b) == 0 || strings.Contains(string(b), testpage.FTPPass) {
		t.Fatalf("logins.json shows the password or is empty: %s", b)
	}
	// Keep = the saved password stays when the window sends none.
	if err := m.SetLogins([]Login{{Host: "127.0.0.1", User: "tea", Keep: true}}); err != nil || m.loginFor("127.0.0.1") == nil {
		t.Fatal("Keep lost the password", err)
	}
	if p, _ := m.loginFor("127.0.0.1").Password(); p != testpage.FTPPass {
		t.Fatalf("kept password %q", p)
	}
	// It comes back after a restart (unlocked by Windows).
	m.Close()
	m2, err := New(testOptions(filepath.Join(root, "data")))
	if err != nil {
		t.Fatal(err)
	}
	defer m2.Close()
	if u := m2.loginFor("127.0.0.1"); u == nil || u.Username() != "tea" {
		t.Fatal("login not kept after a restart")
	}

	// A link with the login in it: the login is kept locked, the link without it.
	if err := m2.SetLogins(nil); err != nil {
		t.Fatal(err)
	}
	id = add(t, m2, "ftp://tea:leaf@"+l.Addr().String()+"/private/32768/in-link.bin")
	d = mustFinish(t, m2, id, testpage.FTPData(32768), 20*time.Second)
	if strings.Contains(d.URL, "leaf") {
		t.Fatalf("the password is in the kept link %s", d.URL)
	}
	m2.Close()
	list, _ := os.ReadFile(filepath.Join(root, "data", "downloads.json"))
	if strings.Contains(string(list), ":leaf@") {
		t.Fatal("downloads.json holds the password")
	}

	// Nothing there: a plain "not on the server".
	m3 := newManager(t, t.TempDir(), 2)
	id = add(t, m3, base+"/pub/x/none.bin")
	d, _ = m3.Wait(id, 20*time.Second)
	if d.Status != StatusError || !strings.Contains(d.Error, "not on the server") {
		t.Fatalf("missing file: %s %q", d.Status, d.Error)
	}
	if c := m3.CheckLinks([]string{base + "/pub/4096/ok.bin"}); !c[0].OK || c[0].Size != 4096 {
		t.Fatalf("check an FTP link: %+v", c[0])
	}
}

func TestSiteLoginOnlyGoesToItsSite(t *testing.T) {
	data := newData(200000)
	var otherAuth atomic.Value
	otherAuth.Store("")
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		otherAuth.Store(r.Header.Get("Authorization"))
		http.ServeContent(w, r, "x.bin", time.Time{}, strings.NewReader(string(data)))
	}))
	defer other.Close()
	otherURL := strings.Replace(other.URL, "127.0.0.1", "localhost", 1) // another host name
	private := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		if !ok || u != "ann" || p != "pw 1" {
			w.Header().Set("WWW-Authenticate", `Basic realm="files"`)
			w.WriteHeader(401)
			return
		}
		if r.URL.Path == "/away.bin" {
			http.Redirect(w, r, otherURL+"/away.bin", http.StatusFound)
			return
		}
		http.ServeContent(w, r, "x.bin", time.Time{}, strings.NewReader(string(data)))
	}))
	defer private.Close()
	m := newManager(t, t.TempDir(), 4)
	id := add(t, m, private.URL+"/report.bin")
	d, _ := m.Wait(id, 20*time.Second)
	if d.Status != StatusError || !strings.Contains(d.Error, "Settings > Sites and folders > Logins") {
		t.Fatalf("no login: %s %q", d.Status, d.Error)
	}
	if err := m.SetLogins([]Login{{Host: "http://127.0.0.1/", User: "ann", Pass: "pw 1"}}); err != nil {
		t.Fatal(err)
	}
	m.Resume(id)
	mustFinish(t, m, id, data, 20*time.Second)
	id = add(t, m, private.URL+"/away.bin")
	mustFinish(t, m, id, data, 20*time.Second)
	if a := otherAuth.Load().(string); a != "" {
		t.Fatalf("the login went to another site: %q", a)
	}
	for _, bad := range [][]Login{{{Host: "", User: "x", Pass: "y"}}, {{Host: "a.com", User: ""}}, {{Host: "a.com", User: "x"}, {Host: "www.a.com", User: "y"}}} {
		if err := m.SetLogins(bad); err == nil {
			t.Fatalf("SetLogins(%+v) should be refused", bad)
		}
	}
	_ = fmt.Sprint()
}
