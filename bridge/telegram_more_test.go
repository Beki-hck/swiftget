package bridge

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"swiftget/engine"
	"swiftget/internal/testpage"
)

func TestTelegramWords(t *testing.T) {
	for in, want := range map[string]string{"/list": "list", "/list@TeaBot": "list", "List": "list", "Speed": "speed",
		"speed racer": "", "/whendone": "whendone", "https://x.com/a": "", "": ""} {
		if got := commandOf(in); got != want {
			t.Errorf("commandOf(%q) = %q, want %q", in, got, want)
		}
	}
	long := "Phantom_Blade_Zero_--_fitgirl-repacks.site_--_.part57.rar"
	if c := clipName(long, 34); !strings.HasSuffix(c, "part57.rar") || len([]rune(c)) > 34 {
		t.Errorf("clipName must keep the part number: %q", c)
	}
	v := engine.View{Status: engine.StatusPaused, Size: 2000 << 20, Downloaded: 500 << 20}
	if w := statusWords(v); !strings.Contains(w, "25%") || !strings.Contains(w, "500.0 MB of 2.0 GB") {
		t.Errorf("paused words must show progress: %q", w)
	}
	// A game torrent: one row per file or folder under its own folder.
	files := []engine.TFile{
		{Path: "Tea Quest/setup.exe", Size: 10},
		{Path: "Tea Quest/fg-01.bin", Size: 1000},
		{Path: "Tea Quest/fg-selective-french.bin", Size: 300, Lang: "french"},
		{Path: "Tea Quest/MD5/a.md5", Size: 1},
		{Path: "Tea Quest/MD5/b.md5", Size: 1},
		{Path: "Tea Quest/pad", Size: 5, Pad: true},
	}
	gs := groupsOf(files)
	var names []string
	for _, g := range gs {
		names = append(names, g.name)
	}
	if strings.Join(names, "|") != "setup.exe|fg-01.bin|fg-selective-french.bin|MD5/" || gs[2].lang != "french" || gs[3].size != 2 {
		t.Fatalf("groups: %q %+v", names, gs)
	}
	b := &tgBot{looks: map[string]*tgLook{}}
	l := &tgLook{title: "Tea Quest", hash: "abc", files: files, want: []bool{true, true, true, true, true, false}}
	text, keys := b.chooser("1", l)
	kb, _ := json.Marshal(keys)
	if !strings.Contains(text, "Ticked 5 of 5 files") || !strings.Contains(string(kb), "Only English") || !strings.Contains(string(kb), "☑ MD5/") {
		t.Fatalf("chooser: %s %s", text, kb)
	}
}

// The details page, a speed limit (one download and all), remove, problem
// messages, the "/" menu.
func TestTelegramMore(t *testing.T) {
	data := bytes.Repeat([]byte("x"), 4<<20)
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "gone") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Length", "4194304")
		w.WriteHeader(200)
		for i := 0; i < 64 && r.Context().Err() == nil; i++ { // slow: about 64 KB a 50 ms
			_, _ = w.Write(data[i<<16 : (i+1)<<16])
			w.(http.Flusher).Flush()
			time.Sleep(50 * time.Millisecond)
		}
	}))
	defer site.Close()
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
	// Every message since the last one waited for counts (on a busy PC the next
	// message, like "Stopped", can come before the test looks).
	from := 0
	waitMsg := func(want string) string {
		t.Helper()
		var got string
		waitTrue(t, "message with "+want, func() bool {
			all := fake.Sent()
			for i := from; i < len(all); i++ {
				if strings.Contains(all[i], want) {
					got, from = all[i], i+1
					return true
				}
			}
			return false
		})
		return got
	}
	fake.Say(42, "tester", info.Code)
	waitMsg("Paired")
	if len(fake.Commands()) != 8 {
		t.Fatalf("the / menu: %v", fake.Commands())
	}
	AwayWatch(a, m.Snapshot()) // the first look only remembers
	fake.Say(42, "tester", site.URL+"/Tea_Quest_--_repack_--_.part23.rar")
	waitMsg("Added 1")
	var id string
	waitTrue(t, "running", func() bool {
		for _, v := range m.Snapshot().Downloads {
			id = v.ID
			return v.Status == engine.StatusRunning
		}
		return false
	})
	fake.Say(42, "tester", "List")
	waitMsg("Tap a download")
	_, keys := fake.LastTo(42)
	if kb, _ := json.Marshal(keys); !strings.Contains(string(kb), "d:"+id) || !strings.Contains(string(kb), "part23.rar") {
		t.Fatalf("the list's buttons must open details and show the part number: %s", kb)
	}
	fake.Press(42, "d:"+id)
	waitMsg("% · ")
	fake.Press(42, "lm:"+id+":100")
	waitTrue(t, "limit", func() bool { d, _ := m.Get(id); return d.Limit == 100<<10 })
	waitMsg("Its own speed limit: 100 KB/s")
	fake.Press(42, "p2:"+id)
	waitTrue(t, "paused", func() bool { d, _ := m.Get(id); return d.Status == engine.StatusPaused })
	fake.Press(42, "rm:"+id+":1")
	waitMsg("file deleted")
	if _, ok := m.Get(id); ok {
		t.Fatal("not removed")
	}
	// Speed for everything; words that start with "speed" are a search, not the command.
	fake.Say(42, "tester", "Speed")
	waitMsg("Speed limit for all downloads")
	fake.Press(42, "sl:500")
	waitTrue(t, "speed limit", func() bool { return m.Settings().SpeedLimit == 500<<10 })
	fake.Press(42, "sl:0")
	waitTrue(t, "no limit", func() bool { return m.Settings().SpeedLimit == 0 })
	// A download that stops gives one message with Try again.
	fake.Say(42, "tester", site.URL+"/gone.bin")
	waitMsg("Added 1")
	var gone string
	waitTrue(t, "stopped", func() bool {
		for _, v := range m.Snapshot().Downloads {
			if v.Status == engine.StatusError {
				gone = v.ID
				return true
			}
		}
		return false
	})
	AwayWatch(a, m.Snapshot())
	got := waitMsg("⚠ Stopped")
	keys = fake.KeysOf(42, "⚠ Stopped") // the answer to the speed button may come after it
	if kb, _ := json.Marshal(keys); !strings.Contains(string(kb), "r2:"+gone) || !strings.Contains(got, "gone.bin") {
		t.Fatalf("stop message: %s %s", got, kb)
	}
	n := len(fake.Sent())
	AwayWatch(a, m.Snapshot()) // the same stop is told once
	time.Sleep(200 * time.Millisecond)
	if len(fake.Sent()) != n {
		t.Fatal("a stop was told twice")
	}
	// Quiet = no problem messages either.
	a.SetTelegramQuiet(true)
	fake.Press(42, "r2:"+gone)
	waitTrue(t, "stopped again", func() bool { d, _ := m.Get(gone); return d.Status == engine.StatusError })
	n = len(fake.Sent())
	AwayWatch(a, m.Snapshot())
	time.Sleep(200 * time.Millisecond)
	for _, s := range fake.Sent()[n:] {
		if strings.Contains(s, "⚠") {
			t.Fatal("told while quiet")
		}
	}
}

// The List shows 12 at a time with Back / More buttons, so all 57 game parts
// can be reached (it used to say "…and 45 more" with no way to see them).
func TestTelegramListPages(t *testing.T) {
	a, m := newTestApp(t)
	for i := 1; i <= 30; i++ {
		if _, err := m.AddWith(engine.AddOptions{URL: fmt.Sprintf("http://127.0.0.1:1/Game.part%02d.rar", i)}); err != nil {
			t.Fatal(err)
		}
	}
	b := &tgBot{a: a, looks: map[string]*tgLook{}}
	text, keys := b.listText(0)
	kb, _ := json.Marshal(keys)
	if !strings.Contains(text, "Showing 1–12 of 30") || !strings.Contains(string(kb), `"l:1"`) || !strings.Contains(string(kb), "Page 1 of 3") || strings.Contains(string(kb), "◂ Back") {
		t.Fatalf("first page: %s %s", text, kb)
	}
	text, keys = b.listText(2)
	kb, _ = json.Marshal(keys)
	if !strings.Contains(text, "Showing 25–30 of 30") || !strings.Contains(string(kb), "◂ Back") || strings.Contains(string(kb), "More ▸") {
		t.Fatalf("last page: %s %s", text, kb)
	}
	seen := map[string]bool{}
	for p := 0; p < 3; p++ {
		_, keys := b.listText(p)
		for _, row := range keys {
			for _, k := range row {
				if strings.HasPrefix(k.Data, "d:") {
					seen[k.Data] = true
				}
			}
		}
	}
	if len(seen) != 30 {
		t.Fatalf("the pages together show %d of 30 downloads", len(seen))
	}
}
