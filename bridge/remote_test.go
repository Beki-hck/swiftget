package bridge

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"swiftget/engine"
)

// The phone remote: the page, the list, pause/resume/add; a wrong secret, a
// request from another site (no X-SwiftGet header) and a stopped remote get nothing.
func TestPhoneRemote(t *testing.T) {
	data := bytes.Repeat([]byte("remote-"), 200000)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "x.bin", time.Time{}, bytes.NewReader(data))
	}))
	defer srv.Close()
	PhoneAddr = func() (string, error) { return "127.0.0.1", nil }
	defer func() { PhoneAddr = nil }()
	a, m := newTestApp(t)
	s := m.Settings()
	s.AskWhere = false
	if _, err := m.SetSettings(s); err != nil {
		t.Fatal(err)
	}
	if a.RemoteOn() {
		t.Fatal("the remote must be off at the start")
	}
	info, err := a.StartRemote()
	if err != nil || !info.On || !strings.HasPrefix(info.QR, "data:image/png;base64,") || !strings.Contains(info.URL, "/r/") {
		t.Fatalf("StartRemote %+v %v", info, err)
	}
	again, _ := a.StartRemote()
	if again.URL != info.URL {
		t.Fatal("showing the remote again must keep the same link")
	}
	get := func(u string) (int, string) {
		resp, err := http.Get(u)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	do := func(base string, body map[string]string, header bool) (int, string) {
		b, _ := json.Marshal(body)
		req, _ := http.NewRequest("POST", base+"do", bytes.NewReader(b))
		if header {
			req.Header.Set("X-SwiftGet", "1")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		out, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(out)
	}
	if c, page := get(info.URL); c != 200 || !strings.Contains(page, "SwiftGet remote") {
		t.Fatalf("page %d", c)
	}
	// Add from the phone, then it shows in the list.
	if c, out := do(info.URL, map[string]string{"act": "add", "link": srv.URL + "/from-phone.bin"}, true); c != 200 || !strings.Contains(out, "Added 1") {
		t.Fatalf("add %d %s", c, out)
	}
	var list remoteList
	waitTrue(t, "the phone's download in the list", func() bool {
		_, b := get(info.URL + "list")
		_ = json.Unmarshal([]byte(b), &list)
		return len(list.Items) == 1 && list.Items[0].Name == "from-phone.bin"
	})
	id := list.Items[0].ID
	do(info.URL, map[string]string{"act": "pause", "id": id}, true)
	waitTrue(t, "paused from the phone", func() bool {
		d, _ := m.Get(id)
		return d.Status == engine.StatusPaused || d.Status == engine.StatusDone
	})
	do(info.URL, map[string]string{"act": "resume", "id": id}, true)
	if _, ok := m.Wait(id, 20*time.Second); !ok {
		t.Fatal("did not finish after resume from the phone")
	}
	// Another site's page cannot press buttons (no custom header).
	if c, _ := do(info.URL, map[string]string{"act": "pauseall"}, false); c != http.StatusForbidden {
		t.Fatalf("without the header: %d", c)
	}
	// A wrong secret, then a stopped remote: nothing.
	wrong := strings.Replace(info.URL, "/r/", "/r/0", 1)
	if c, _ := get(wrong + "list"); c != 404 {
		t.Fatalf("wrong secret: %d", c)
	}
	a.StopRemote()
	if c, _ := get(info.URL + "list"); c != 404 {
		t.Fatalf("stopped remote: %d", c)
	}
	if a.RemoteOn() {
		t.Fatal("still on")
	}
	next, _ := a.StartRemote()
	if next.URL == info.URL {
		t.Fatal("a new start must make a new secret")
	}
	// After a restart of SwiftGet the remote is on again, with the same link.
	b := New(m)
	ResumeRemote(b)
	if !b.RemoteOn() {
		t.Fatal("the remote must come back on after a restart")
	}
	again2, _ := b.StartRemote()
	if !strings.HasSuffix(again2.URL, next.URL[strings.Index(next.URL, "/r/"):]) {
		t.Fatalf("the link changed after a restart: %s vs %s", again2.URL, next.URL)
	}
	b.StopRemote()
	a.StopRemote()
	c := New(m)
	ResumeRemote(c)
	if c.RemoteOn() {
		t.Fatal("a stopped remote must stay off after a restart")
	}
}

func waitTrue(t *testing.T, what string, f func() bool) {
	t.Helper()
	end := time.Now().Add(15 * time.Second)
	for time.Now().Before(end) {
		if f() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("timed out: " + what)
}

// More from the phone: a link never waits for the "Save file" question, a
// finished file can be fetched (resuming works), a limit, When done, remove +
// delete; a folder or a missing file is refused in plain words.
func TestPhoneRemoteMore(t *testing.T) {
	data := bytes.Repeat([]byte("phone-file-"), 50000)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "x.bin", time.Time{}, bytes.NewReader(data))
	}))
	defer srv.Close()
	PhoneAddr = func() (string, error) { return "127.0.0.1", nil }
	defer func() { PhoneAddr = nil }()
	a, m := newTestApp(t)
	s := m.Settings()
	s.AskWhere = true // the computer would ask; the phone must not wait for that
	if _, err := m.SetSettings(s); err != nil {
		t.Fatal(err)
	}
	info, err := a.StartRemote()
	if err != nil {
		t.Fatal(err)
	}
	defer a.StopRemote()
	do := func(body map[string]any) map[string]any {
		b, _ := json.Marshal(body)
		req, _ := http.NewRequest("POST", info.URL+"do", bytes.NewReader(b))
		req.Header.Set("X-SwiftGet", "1")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return out
	}
	out := do(map[string]any{"act": "add", "link": srv.URL + "/phone-file.bin"})
	if !strings.Contains(out["msg"].(string), "Added 1") {
		t.Fatalf("add: %v", out)
	}
	if out := do(map[string]any{"act": "add", "link": "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567"}); out["need"] != "torrent" {
		t.Fatalf("a magnet needs the torrent box: %v", out)
	}
	var id string
	waitTrue(t, "added", func() bool {
		for _, v := range m.Snapshot().Downloads {
			id = v.ID
			return true
		}
		return false
	})
	if _, ok := m.Wait(id, 20*time.Second); !ok {
		t.Fatal("did not finish (did it wait for the Save file question?)")
	}
	l := remoteItems(a)
	if len(l.Items) != 1 || !l.Items[0].File || l.Items[0].Status != "done" {
		t.Fatalf("list: %+v", l)
	}
	// The file, whole and from the middle (a phone resumes a broken download).
	resp, err := http.Get(info.URL + "file/" + id)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !bytes.Equal(b, data) || !strings.Contains(resp.Header.Get("Content-Disposition"), "phone-file.bin") {
		t.Fatalf("file: %d %d bytes", resp.StatusCode, len(b))
	}
	req, _ := http.NewRequest("GET", info.URL+"file/"+id, nil)
	req.Header.Set("Range", "bytes=100-")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 206 || !bytes.Equal(b, data[100:]) {
		t.Fatalf("range: %d", resp.StatusCode)
	}
	if resp, _ := http.Get(info.URL + "file/nope"); resp.StatusCode != http.StatusGone {
		t.Fatalf("unknown id: %d", resp.StatusCode)
	}
	// When done reaches the window.
	var told string
	OnWhenDone = func(k string) { told = k }
	defer func() { OnWhenDone = nil }()
	if out := do(map[string]any{"act": "whendone", "kind": "sleep"}); told != "sleep" || a.WhenDoneNow() != "sleep" || out["error"] != nil {
		t.Fatalf("when done: %q %v", told, out)
	}
	if out := do(map[string]any{"act": "whendone", "kind": "format-disk"}); out["error"] == nil || a.WhenDoneNow() != "sleep" {
		t.Fatalf("an unknown When done must be refused: %v", out)
	}
	do(map[string]any{"act": "whendone", "kind": "none"})
	// Limit, then remove and delete the file.
	do(map[string]any{"act": "limit", "id": id, "kb": 50})
	if d, _ := m.Get(id); d.Limit != 50<<10 {
		t.Fatalf("limit %d", d.Limit)
	}
	saved := m.Snapshot().Downloads[0].SavedAs
	if out := do(map[string]any{"act": "remove", "id": id, "delete": true}); !strings.Contains(out["msg"].(string), "deleted") {
		t.Fatalf("remove: %v", out)
	}
	waitTrue(t, "file deleted", func() bool { _, err := os.Stat(saved); return os.IsNotExist(err) })
	if out := do(map[string]any{"act": "explode"}); out["error"] == nil {
		t.Fatal("an unknown act must be refused")
	}
}
