package catcher

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"swiftget/engine"
)

const extOrigin = "chrome-extension://" + ExtensionID

func newTestServer(t *testing.T) (*httptest.Server, *[]engine.AddOptions, *[]string) {
	var added []engine.AddOptions
	var caught []string
	s := &Server{
		Version: "test",
		Add: func(o engine.AddOptions) (string, error) {
			if !strings.HasPrefix(o.URL, "http") {
				return "", errFake
			}
			added = append(added, o)
			return "id1", nil
		},
		OnCaught: func(id string) { caught = append(caught, id) },
	}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return ts, &added, &caught
}

type fakeErr string

func (e fakeErr) Error() string { return string(e) }

const errFake = fakeErr("This is not a web link.")

func post(t *testing.T, url, origin, body string) (int, map[string]string) {
	t.Helper()
	req, _ := http.NewRequest("POST", url, strings.NewReader(body))
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var m map[string]string
	_ = json.NewDecoder(resp.Body).Decode(&m)
	return resp.StatusCode, m
}

func TestExtensionCanAddWithAllDetails(t *testing.T) {
	ts, added, caught := newTestServer(t)
	code, m := post(t, ts.URL+"/add", extOrigin,
		`{"url":"https://example.com/a.zip","referrer":"https://example.com/page","cookie":"s=1","userAgent":"UA","fileName":"nice.zip"}`)
	if code != 200 || m["id"] != "id1" {
		t.Fatalf("got %d %v", code, m)
	}
	want := engine.AddOptions{URL: "https://example.com/a.zip", Referer: "https://example.com/page", Cookie: "s=1", UserAgent: "UA", FileName: "nice.zip"}
	if len(*added) != 1 || !reflect.DeepEqual((*added)[0], want) {
		t.Fatalf("added %+v", *added)
	}
	if len(*caught) != 1 || (*caught)[0] != "id1" {
		t.Fatalf("window not told: %v", *caught)
	}
}

func TestHelloSaysSwiftGet(t *testing.T) {
	ts, _, _ := newTestServer(t)
	code, m := post(t, ts.URL+"/hello", extOrigin, "")
	if code != 200 || m["app"] != "SwiftGet" {
		t.Fatalf("got %d %v", code, m)
	}
}

// A web page (or another extension, or a program without an Origin) must not
// be able to start downloads or even find out SwiftGet is running.
func TestStrangersAreRefused(t *testing.T) {
	ts, added, _ := newTestServer(t)
	for _, o := range []string{"", "https://evil.example", "null", "chrome-extension://aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", extOrigin + ".evil.com"} {
		for _, p := range []string{"/add", "/hello"} {
			code, _ := post(t, ts.URL+p, o, `{"url":"https://example.com/a.zip"}`)
			if code != http.StatusForbidden {
				t.Errorf("origin %q path %s: got %d, want 403", o, p, code)
			}
		}
	}
	if len(*added) != 0 {
		t.Fatalf("a stranger added a download: %+v", *added)
	}
}

func TestWrongHostRefused(t *testing.T) {
	ts, added, _ := newTestServer(t)
	req, _ := http.NewRequest("POST", ts.URL+"/add", strings.NewReader(`{"url":"https://example.com/a.zip"}`))
	req.Host = "evil.example:7810" // a web site pointing its own name at 127.0.0.1
	req.Header.Set("Origin", extOrigin)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden || len(*added) != 0 {
		t.Fatalf("got %d, added %v", resp.StatusCode, *added)
	}
}

func TestBadLinksAndBadRequests(t *testing.T) {
	ts, _, caught := newTestServer(t)
	code, m := post(t, ts.URL+"/add", extOrigin, `{"url":"ftp://x"}`)
	if code != 400 || !strings.Contains(m["error"], "not a web link") {
		t.Fatalf("got %d %v", code, m)
	}
	code, _ = post(t, ts.URL+"/add", extOrigin, `not json`)
	if code != 400 {
		t.Fatalf("got %d", code)
	}
	req, _ := http.NewRequest("GET", ts.URL+"/add", nil)
	req.Header.Set("Origin", extOrigin)
	resp, _ := http.DefaultClient.Do(req)
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("GET got %d", resp.StatusCode)
	}
	if len(*caught) != 0 {
		t.Fatal("window told about a failed add")
	}
}

func TestListenSkipsTakenPort(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	busy := taken.Addr().(*net.TCPAddr).Port
	free, _ := net.Listen("tcp", "127.0.0.1:0")
	freePort := free.Addr().(*net.TCPAddr).Port
	free.Close()

	srv, port, err := Listen(http.NotFoundHandler(), []int{busy, freePort})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	if port != freePort {
		t.Fatalf("used %d, want %d", port, freePort)
	}
	if _, _, err := Listen(http.NotFoundHandler(), []int{busy}); err == nil {
		t.Fatal("no error when every port is taken")
	}
}

// The extension sends a whole page for "Grab from page": it is passed on;
// strangers cannot; a too-big page is refused; an app without Grab says 404.
func TestGrabPage(t *testing.T) {
	var got []Page
	s := &Server{Version: "test", Add: func(engine.AddOptions) (string, error) { return "", nil },
		Grab: func(p Page) (string, error) {
			if p.HTML == "" {
				return "", fakeErr("the page was empty")
			}
			got = append(got, p)
			return "g1", nil
		}}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)

	body := `{"url":"https://news.example/a","title":"A","html":"<p>hi</p>","cookie":"s=1","userAgent":"UA"}`
	code, m := post(t, ts.URL+"/grab", extOrigin, body)
	if code != 200 || m["id"] != "g1" || len(got) != 1 || got[0].Cookie != "s=1" || got[0].URL != "https://news.example/a" {
		t.Fatalf("code %d reply %v got %+v", code, m, got)
	}
	for _, o := range []string{"", "https://evil.example", "chrome-extension://aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"} {
		if code, _ := post(t, ts.URL+"/grab", o, body); code != http.StatusForbidden {
			t.Errorf("origin %q: got %d, want 403", o, code)
		}
	}
	if code, m := post(t, ts.URL+"/grab", extOrigin, `{"url":"https://x.example","html":""}`); code != 400 || m["error"] == "" {
		t.Errorf("empty page: %d %v", code, m)
	}
	big := `{"url":"https://x.example","html":"` + strings.Repeat("a", MaxPage) + `"}`
	if code, _ := post(t, ts.URL+"/grab", extOrigin, big); code != 400 {
		t.Errorf("a page over the limit: got %d, want 400", code)
	}
	if len(got) != 1 {
		t.Fatalf("pages passed on: %d, want 1", len(got))
	}
	ts2, _, _ := newTestServer(t) // no Grab
	if code, _ := post(t, ts2.URL+"/grab", extOrigin, body); code != 404 {
		t.Errorf("without Grab: got %d, want 404", code)
	}
}
