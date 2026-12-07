package bridge

import (
	"bytes"
	"encoding/base64"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"swiftget/engine"
)

// A finished file is offered to the phone with a QR code; the link gives
// exactly the file (also in pieces), a wrong or old link gives nothing.
func TestSendToPhone(t *testing.T) {
	data := bytes.Repeat([]byte("phone-test-"), 5000)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "song.mp3", time.Time{}, bytes.NewReader(data))
	}))
	defer srv.Close()
	PhoneAddr = func() (string, error) { return "127.0.0.1", nil }
	defer func() { PhoneAddr = nil }()

	a, m := newTestApp(t)
	r := a.Add(srv.URL + "/song.mp3")
	if r.Added != 1 {
		t.Fatalf("add %+v", r)
	}
	id := r.IDs[0]
	if _, err := a.SendToPhone(id); err == nil {
		// it may already be done on a fast PC; only an unfinished one must refuse
		if d, _ := m.Get(id); d.Status != engine.StatusDone {
			t.Fatal("an unfinished download must not be sent")
		}
	}
	_ = a.Confirm(id, "song.mp3", "", false, true) // the Save box (asking is on by default)
	end := time.Now().Add(20 * time.Second)
	for {
		if d, _ := m.Get(id); d.Status == engine.StatusDone {
			break
		}
		if time.Now().After(end) {
			d, _ := m.Get(id)
			t.Fatalf("not done: %+v", d.Status)
		}
		time.Sleep(50 * time.Millisecond)
	}
	s, err := a.SendToPhone(id)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(s.URL, "http://127.0.0.1:") || s.Name != "song.mp3" || s.Size != int64(len(data)) || s.Minutes != 30 {
		t.Fatalf("share %+v", s)
	}
	pic, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(s.QR, "data:image/png;base64,"))
	if err != nil {
		t.Fatal(err)
	}
	if img, err := png.Decode(bytes.NewReader(pic)); err != nil || img.Bounds().Dx() < 200 {
		t.Fatalf("QR picture: %v", err)
	}
	get := func(u, rng string) (*http.Response, []byte) {
		req, _ := http.NewRequest("GET", u, nil)
		if rng != "" {
			req.Header.Set("Range", rng)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp, b
	}
	resp, b := get(s.URL, "")
	if resp.StatusCode != 200 || !bytes.Equal(b, data) || !strings.Contains(resp.Header.Get("Content-Disposition"), "song.mp3") {
		t.Fatalf("got %d, %d bytes", resp.StatusCode, len(b))
	}
	if resp, b = get(s.URL, "bytes=11-21"); resp.StatusCode != 206 || string(b) != "phone-test-" {
		t.Fatalf("piece: %d %q", resp.StatusCode, b)
	}
	bad := s.URL[:strings.Index(s.URL, "/p/")+3] + strings.Repeat("0", 32) + "/song.mp3"
	if resp, _ = get(bad, ""); resp.StatusCode != 404 {
		t.Fatalf("wrong secret gave %d", resp.StatusCode)
	}
	// 31 minutes later the link has run out.
	phoneNow = func() time.Time { return time.Now().Add(31 * time.Minute) }
	defer func() { phoneNow = time.Now }()
	if resp, b = get(s.URL, ""); resp.StatusCode != 404 || !strings.Contains(string(b), "run out") {
		t.Fatalf("old link gave %d", resp.StatusCode)
	}
	phoneNow = time.Now
	s2, _ := a.SendToPhone(id)
	a.StopPhone()
	if resp, _ = get(s2.URL, ""); resp.StatusCode != 404 {
		t.Fatal("Stop sharing must end the link")
	}
}

func TestLiveTitle(t *testing.T) {
	now := time.Date(2026, 12, 4, 2, 35, 0, 0, time.UTC)
	for in, want := range map[string]string{
		"Tea garden":                  "Tea garden 2026-12-04 02-35",
		"Tea garden 2026-12-04 02:35": "Tea garden 2026-12-04 02:35", // yt-dlp's own date: not twice
		"  ":                          "2026-12-04 02-35",
	} {
		if got := LiveTitle(in, now); got != want {
			t.Errorf("LiveTitle(%q) = %q, want %q", in, got, want)
		}
	}
}
