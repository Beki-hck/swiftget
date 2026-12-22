package bridge

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"swiftget/engine"
	"swiftget/internal/testpage"
)

// Windows really is asked to stay awake (and let go again).
func TestKeepAwakeReal(t *testing.T) {
	state := func() uint32 {
		var s uint32
		p := syscall.NewLazyDLL("powrprof.dll").NewProc("CallNtPowerInformation")
		_, _, _ = p.Call(16 /* SystemExecutionState */, 0, 0, uintptr(unsafe.Pointer(&s)), 4)
		return s
	}
	keepAwake(true)
	// Asked from its own thread: give it a moment (it was read too early once).
	for end := time.Now().Add(2 * time.Second); state()&esSystemRequired == 0 && time.Now().Before(end); {
		time.Sleep(20 * time.Millisecond)
	}
	if state()&esSystemRequired == 0 {
		t.Fatalf("Windows was not asked to stay awake (state %#x)", state())
	}
	keepAwake(false) // others (a playing film) may still keep it awake, so no check here
}

// The computer is kept awake exactly while something downloads.
func TestKeepAwakeWhileDownloading(t *testing.T) {
	var mu sync.Mutex
	var calls []bool
	old, oldEvery, oldFull := KeepAwake, DeskEvery, FullScreenNow
	FullScreenNow = func() bool { return false } // a film on the real screen would make the download wait
	KeepAwake, DeskEvery = func(on bool) { mu.Lock(); calls = append(calls, on); mu.Unlock() }, 20*time.Millisecond
	defer func() { KeepAwake, DeskEvery, FullScreenNow = old, oldEvery, oldFull }()
	data := bytes.Repeat([]byte("x"), 1<<20)
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1048576")
		for i := 0; i < 16 && r.Context().Err() == nil; i++ { // about 1.6 s
			_, _ = w.Write(data[i<<16 : (i+1)<<16])
			w.(http.Flusher).Flush()
			time.Sleep(100 * time.Millisecond)
		}
	}))
	defer site.Close()
	a, m := newTestApp(t)
	stop := StartDesk(a, Desk{})
	defer stop()
	if _, err := m.AddWith(engine.AddOptions{URL: site.URL + "/game.part01.rar"}); err != nil {
		t.Fatal(err)
	}
	got := func() string { mu.Lock(); defer mu.Unlock(); b, _ := json.Marshal(calls); return string(b) }
	waitTrue(t, "awake while downloading", func() bool { return got() == "[true]" })
	waitTrue(t, "let go when done", func() bool { return got() == "[true,false]" })
}

// "Open on PC": the next link opens in Chrome on the computer instead of
// downloading; /open <link>; only web links; "Just open Chrome".
func TestTelegramOpenOnPC(t *testing.T) {
	var mu sync.Mutex
	var opened []string
	old := OpenOnPC
	OpenOnPC = func(l string) error { mu.Lock(); opened = append(opened, l); mu.Unlock(); return nil }
	defer func() { OpenOnPC = old }()
	fake := &testpage.Telegram{}
	tg := httptest.NewServer(fake)
	defer tg.Close()
	oldAPI, oldWait := TelegramAPI, TelegramWait
	TelegramAPI, TelegramWait = tg.URL, time.Second
	defer func() { TelegramAPI, TelegramWait = oldAPI, oldWait }()
	a, m := newTestApp(t)
	info, err := a.SetTelegramKey(tgGood)
	if err != nil {
		t.Fatal(err)
	}
	defer a.StopTelegram()
	waitMsg := func(want string) {
		t.Helper()
		waitTrue(t, "message with "+want, func() bool { got, _ := fake.LastTo(42); return strings.Contains(got, want) })
	}
	list := func() string { mu.Lock(); defer mu.Unlock(); return strings.Join(opened, "|") }
	fake.Say(42, "tester", info.Code)
	waitMsg("Paired")
	fake.Say(42, "tester", "Open on PC")
	waitMsg("Send the link to open in Chrome")
	fake.Say(42, "tester", "https://example.com/read-later")
	waitMsg("Opened in Chrome on the computer")
	if list() != "https://example.com/read-later" || len(m.Snapshot().Downloads) != 0 {
		t.Fatalf("opened %q, downloads %d", list(), len(m.Snapshot().Downloads))
	}
	// Only the next link: the one after that downloads as usual.
	fake.Say(42, "tester", "http://127.0.0.1:1/after.bin")
	waitMsg("Added 1")
	fake.Say(42, "tester", "/open https://example.com/two")
	waitTrue(t, "/open", func() bool { return strings.HasSuffix(list(), "|https://example.com/two") })
	fake.Say(42, "tester", "/open --disable-web-security")
	waitMsg("Only one web link")
	fake.Press(42, "och")
	waitTrue(t, "Chrome alone", func() bool { return strings.HasSuffix(list(), "|") })
	// The "Chrome needs you" button is a link to Chrome Remote Desktop.
	b, _ := json.Marshal(tgButton{"Open Remote Desktop", "url:" + RemoteDesktopURL})
	if string(b) != `{"text":"Open Remote Desktop","url":"https://remotedesktop.google.com/access"}` {
		t.Fatalf("link button: %s", b)
	}
	if !webLink("https://a.b/c") || webLink("https://a.b/c --x") || webLink("file:///C:/x") || webLink("-x") {
		t.Fatal("webLink")
	}
}
