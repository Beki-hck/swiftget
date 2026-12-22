package engine

import (
	"bytes"
	"log"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestScrubKeepsOnlySiteAndPath(t *testing.T) {
	cases := map[string]string{
		"get https://user:pw@dl.example.com/a/b.zip?token=SECRET#x now": "get https://dl.example.com/a/b.zip now",
		"http://127.0.0.1:8765/file.bin?sig=abc":                        "http://127.0.0.1:8765/file.bin",
		"ftp://tea:leaf@ftp.example.org/pub/x.iso":                      "ftp://ftp.example.org/pub/x.iso",
		"magnet:?xt=urn:btih:abc&dn=Tea+Quest&tr=udp://t":               "magnet:(Tea Quest)",
		`Get "https://x.com/f%20one.zip?k=1": EOF`:                       `Get "https://x.com/f one.zip": EOF`,
		"no links here":                                                 "no links here",
	}
	for in, want := range cases {
		if got := Scrub(in); got != want {
			t.Errorf("Scrub(%q) = %q, want %q", in, got, want)
		}
	}
	long := "https://x.com/" + strings.Repeat("a", 300)
	if got := SafeLink(long); len([]rune(got)) > 140 {
		t.Errorf("a long path is not cut: %d letters", len(got))
	}
}

// logBuf catches what the engine writes to the log during a test.
type logBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuf) Write(p []byte) (int, error) { l.mu.Lock(); defer l.mu.Unlock(); return l.b.Write(p) }
func (l *logBuf) String() string              { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

func catchLog(t *testing.T) *logBuf {
	lb := &logBuf{}
	log.SetOutput(lb)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return lb
}

func TestTheLogSaysWhyADownloadStopped(t *testing.T) {
	lb := catchLog(t)
	site := &fakeSite{status: 404}
	srv := startSite(t, site)
	m := newManager(t, t.TempDir(), 8)
	id := add(t, m, srv.URL+"/gone.zip?token=SECRET123")
	if d, _ := m.Wait(id, 10*time.Second); d.Status != StatusError {
		t.Fatalf("status %s", d.Status)
	}
	waitFor(t, "the FAILED line", 2*time.Second, func() bool { return strings.Contains(lb.String(), "FAILED #"+id) })
	out := lb.String()
	for _, want := range []string{"start #" + id + " file", "/gone.zip", "not on the server"} {
		if !strings.Contains(out, want) {
			t.Errorf("the log has no %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "SECRET123") || strings.Contains(out, "token=") {
		t.Fatalf("the log kept the secret part of the link:\n%s", out)
	}
}

func TestTheLogSaysWhenADownloadIsDone(t *testing.T) {
	lb := catchLog(t)
	body := bytes.Repeat([]byte("tea"), 200000)
	srv := startSite(t, &fakeSite{data: body})
	m := newManager(t, t.TempDir(), 4)
	id := add(t, m, srv.URL+"/leaf.bin")
	mustFinish(t, m, id, body, 20*time.Second)
	waitFor(t, "the done line", 2*time.Second, func() bool { return strings.Contains(lb.String(), "done #"+id) })
	if !strings.Contains(lb.String(), `"leaf.bin"`) {
		t.Fatalf("the done line has no name:\n%s", lb.String())
	}
}
