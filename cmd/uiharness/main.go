// uiharness runs the real SwiftGet engine and the real window code
// (frontend/dist) in a normal browser, for the automatic window tests.
// It answers the same calls the Wails window would:
//
//	POST /api/<Method>   body: JSON list of arguments
//	GET  /events         the "snapshot" updates (Server-Sent Events)
//	POST /quit           close the engine safely and exit (like closing the window)
//
//	uiharness -port 8790 -data <folder> -front frontend/dist [-catch 7791]
//
// With -catch it also opens the browser-extension door (see package catcher)
// on that port, so the tests can drive the real extension against it.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"time"

	"swiftget/bridge"
	"swiftget/bt"
	"swiftget/catcher"
	"swiftget/engine"
	"swiftget/grab"
	"swiftget/video"
)

const shim = `<script>
(function () {
  function call(name) {
    return function () {
      var args = Array.prototype.slice.call(arguments);
      return fetch('/api/' + name, { method: 'POST', body: JSON.stringify(args) })
        .then(function (r) { return r.json(); })
        .then(function (j) { if (j.error != null) throw j.error; return j.result; });
    };
  }
  var App = {};
  %s.forEach(function (n) { App[n] = call(n); });
  window.go = { bridge: { App: App } };
  var handlers = {};
  window.runtime = { EventsOn: function (name, fn) { (handlers[name] = handlers[name] || []).push(fn); } };
  var es = new EventSource('/events');
  ['snapshot', 'caught', 'grab', 'video', 'torrent', 'clip', 'whendone'].forEach(function (n) {
    es.addEventListener(n, function (e) { (handlers[n] || []).forEach(function (f) { f(JSON.parse(e.data)); }); });
  });
})();
</script>`

func main() {
	port := flag.Int("port", 8790, "port")
	data := flag.String("data", "", "data folder")
	front := flag.String("front", "frontend/dist", "window files")
	catchPort := flag.Int("catch", 0, "port for the browser extension (0 = none)")
	hosts := flag.String("filehosts", "", "more host names to treat as file hosts (comma-separated; tests)")
	vhosts := flag.String("videohosts", "", "more host names to treat as video sites (comma-separated; tests)")
	searchSite := flag.String("searchsite", "", "fake site for the in-app Search (Internet Archive + video search; tests)")
	tgAPI := flag.String("telegram", "", "address of a pretend Telegram (tests)")
	startChrome := flag.String("startchrome", "", "browser SwiftGet starts when game parts wait: exe|arg|arg... (tests)")
	crashes := flag.Int("restarted", 0, "pretend SwiftGet was started again after this many crashes (tests)")
	flag.Parse()
	if *tgAPI != "" {
		bridge.TelegramAPI = *tgAPI
	}
	if *hosts != "" {
		grab.ExtraFileHosts = strings.Split(*hosts, ",")
	}
	if *searchSite != "" {
		bridge.SearchArchiveBase = *searchSite + "/ia"
		bridge.SearchVideoTarget = func(w string) string { return *searchSite + "/vsearch.xml?q=" + url.QueryEscape(w) }
	}
	if *vhosts != "" {
		video.ExtraSites = strings.Split(*vhosts, ",")
	}

	var vt engine.VideoTool
	if t := video.Find(); t.YtDlp != "" {
		vt = &video.Engine{Tools: t}
	}
	// Torrents only on this computer (the fake swarm of the test site).
	limit := engine.NewLimiter()
	tor := bt.New(bt.Options{DataDir: *data, LocalOnly: true, SeedRatio: 1, SeedTime: time.Hour, Limiter: limit})
	m, err := engine.New(engine.Options{DataDir: *data, Video: vt, Torrent: tor, Limiter: limit, SafeStart: *crashes >= 2,
		Minute: 4 * time.Second}) // "stop recording after 1 minute" waits 4 s in the tests
	if err != nil {
		log.Fatal(err)
	}
	app := bridge.New(m)
	bridge.SetTorrents(app, tor)
	av := reflect.ValueOf(app)
	var names []string
	for i := 0; i < av.NumMethod(); i++ {
		names = append(names, av.Type().Method(i).Name)
	}
	namesJSON, _ := json.Marshal(names)

	var (
		mu   sync.Mutex
		subs = map[chan []byte]bool{}
	)
	broadcast := func(b []byte) {
		mu.Lock()
		for c := range subs {
			select {
			case c <- b:
			default:
			}
		}
		mu.Unlock()
	}
	bridge.OnWhenDone = func(kind string) {
		b, _ := json.Marshal(kind)
		broadcast(append([]byte("whendone\n"), b...))
	}
	// A pretend YouTube channel on the test site: its own uploads (two videos)
	// and one playlist (the site's feed, looked at when opened in the box).
	oldLook := bridge.LookInfo
	bridge.LookInfo = func(ctx context.Context, t video.Tools, link string) (*video.Info, error) {
		u, err := url.Parse(link)
		if err == nil && u.Host == "www.youtube.com" && u.Query().Get("v") == "robotcheck1" {
			// Pretend YouTube's "not a robot" check (it lets the browser's sign-in through).
			return nil, errors.New("YouTube asks to confirm you are not a robot. Sign in to YouTube in your browser (with the SwiftGet extension), then try again; or try again in a while.")
		}
		if err != nil || u.Path != "/channel/@tea" {
			return oldLook(ctx, t, link)
		}
		base := u.Scheme + "://" + u.Host + "/video/"
		return &video.Info{URL: link, Title: "Tea Channel", Site: u.Host, Uploader: "Tea Channel", Playlist: true, Channel: true,
			Choices: video.StandardChoices(), Subs: []video.Sub{},
			Entries: []video.Entry{
				{URL: link + "/videos", Title: "Videos", List: true, Count: 2, Entries: []video.Entry{
					{URL: base + "Green-Tea.mpd", Title: "Green tea", Duration: 6}, {URL: base + "Oolong.mpd", Title: "Oolong", Duration: 6}}},
				{URL: base + "feed.xml", Title: "Tea videos", List: true},
			}}, nil
	}
	bridge.LookSignedIn = func(ctx context.Context, t video.Tools, link string, acc video.Access) (*video.Info, error) {
		if strings.Contains(link, "robotcheck1") {
			if strings.Contains(acc.Cookies, "BANK") {
				return nil, errors.New("another site's cookie was sent with the YouTube sign-in")
			}
			if !strings.Contains(acc.Cookies, "\tSID\ttest-sid") {
				return nil, errors.New("YouTube asks to confirm you are not a robot (no sign-in came)")
			}
			return &video.Info{URL: link, Title: "Signed in past the robot check", Site: "youtube.com", Duration: 6, Choices: video.StandardChoices(), Subs: []video.Sub{}}, nil
		}
		return t.LookAs(ctx, link, acc, true)
	}
	if *startChrome != "" {
		parts := strings.Split(*startChrome, "|")
		bridge.ChromeWait = 2 * time.Second
		bridge.StartChrome = func() error { return bridge.StartChromeWith(parts[0], parts[1:]) }
	}
	// A pretend clipboard (POST /clip sets it) and pretend power actions
	// (GET /power lists what the window asked for).
	var (
		clipMu  sync.Mutex
		clip    string
		powered []string
		opened  []string
	)
	if *catchPort != 0 {
		live := &catcher.Live{}
		bridge.StartPages(app, live)
		caught := func(id string) {
			b, _ := json.Marshal(id)
			broadcast(append([]byte("caught\n"), b...))
		}
		cs := &catcher.Server{Show: func() { clipMu.Lock(); opened = append(opened, "(shown)"); clipMu.Unlock() }, Live: live, Add: bridge.FromChrome(app, func(o engine.AddOptions) (string, error) { o.Ask = true; return m.AddWith(o) }, caught), Version: "harness", OnCaught: caught, Grab: func(p catcher.Page) (string, error) {
			id, err := bridge.StoreBrowserPage(app, bridge.BrowserPage(p))
			if err == nil {
				b, _ := json.Marshal(id)
				broadcast(append([]byte("grab\n"), b...))
			}
			return id, err
		}}
		cs.Video = bridge.VideoButton(app)
		cs.Torrent = bridge.TorrentFromChrome(app)
		bridge.OnTorrentBox = func(link string) {
			b, _ := json.Marshal(link)
			broadcast(append([]byte("torrent\n"), b...))
		}
		bridge.OnVideoBox = func(link string) {
			b, _ := json.Marshal(link)
			broadcast(append([]byte("video\n"), b...))
		}
		_, p, err := catcher.Listen(cs.Handler(), []int{*catchPort})
		bridge.SetCatch(app, p, err)
		if err != nil {
			log.Fatal(err)
		}
	}
	bridge.SupportCard = "https://example.com/coffee"
	bridge.SupportWallet = bridge.Wallet{Coin: "USDT", Network: "Tron (TRC20)", Address: "TTestOnlyDoNotSendAnything00000000", Min: "1"}
	bridge.OpenedLinks = func(link string) { clipMu.Lock(); opened = append(opened, link); clipMu.Unlock() }
	bridge.OpenOnPC = func(link string) error {
		clipMu.Lock()
		opened = append(opened, "(chrome) "+link)
		clipMu.Unlock()
		return nil
	}
	if *crashes > 0 {
		report := filepath.Join(*data, "crash.log")
		_ = os.WriteFile(report, []byte("SwiftGet crashed (test)."), 0o644)
		bridge.SetStartInfo(app, bridge.StartInfo{Restarted: true, Crashes: *crashes, Report: report, Recovered: m.Recovered()})
	} else if r := m.Recovered(); len(r) > 0 {
		bridge.SetStartInfo(app, bridge.StartInfo{Recovered: r})
	}
	bridge.OpenReport = func(path string) error {
		clipMu.Lock()
		opened = append(opened, "(report) "+path)
		clipMu.Unlock()
		return nil
	}
	bridge.ReportDir = func() string { return filepath.Join(*data, "Desktop") }
	bridge.ShowReportFile = func(path string) error {
		clipMu.Lock()
		opened = append(opened, "(problem report) "+path)
		clipMu.Unlock()
		return nil
	}
	bridge.OpenFolderPath = func(dir string) error {
		clipMu.Lock()
		opened = append(opened, "(folder) "+dir)
		clipMu.Unlock()
		return nil
	}
	copied := ""
	bridge.ClipboardSet = func(t string) { clipMu.Lock(); copied = t; clipMu.Unlock() }
	bridge.ClipboardGet = func() string { clipMu.Lock(); defer clipMu.Unlock(); return clip }
	bridge.StartChangeWatch(app)
	bridge.PhoneAddr = func() (string, error) { return "127.0.0.1", nil } // the tests stay on this PC
	bridge.StartClipWatch(app, func() string { clipMu.Lock(); defer clipMu.Unlock(); return clip }, func(link string) {
		b, _ := json.Marshal(link)
		broadcast(append([]byte("clip"+string(rune(10))), b...))
	})
	bridge.PowerHook = func(kind string) error {
		clipMu.Lock()
		powered = append(powered, kind)
		clipMu.Unlock()
		return nil
	}
	// The desktop: a pretend full-screen game, and what the messages and the meter said.
	var (
		fullOn   bool
		notified []string
		meterNow []any
	)
	bridge.FullScreenNow = func() bool { clipMu.Lock(); defer clipMu.Unlock(); return fullOn }
	bridge.DeskEvery = 200 * time.Millisecond
	bridge.FolderWatchEvery = 300 * time.Millisecond
	bridge.StartFolderWatch(app)
	bridge.StartFeeds(app)
	bridge.DonePing = func() { clipMu.Lock(); notified = append(notified, "(sound)"); clipMu.Unlock() }
	bridge.OpenWhenDone = func(_ *bridge.App, id string) {
		d, _ := m.Get(id)
		clipMu.Lock()
		notified = append(notified, "(opened) "+d.FileName)
		clipMu.Unlock()
	}
	bridge.StartDesk(app, bridge.Desk{
		Notify: func(title, text string) { clipMu.Lock(); notified = append(notified, text); clipMu.Unlock() },
		Meter: func(show bool, speed, line string, pct float64) {
			clipMu.Lock()
			meterNow = []any{show, speed, line}
			clipMu.Unlock()
		},
	})
	bridge.SetSender(app, func(u bridge.Update) {
		b, _ := json.Marshal(u)
		broadcast(append([]byte("snapshot\n"), b...))
	})

	mux := http.NewServeMux()
	mux.HandleFunc("/clip", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		clipMu.Lock()
		clip = string(b)
		clipMu.Unlock()
	})
	mux.HandleFunc("/copied", func(w http.ResponseWriter, r *http.Request) {
		clipMu.Lock()
		defer clipMu.Unlock()
		_, _ = io.WriteString(w, copied)
	})
	mux.HandleFunc("/opened", func(w http.ResponseWriter, r *http.Request) {
		clipMu.Lock()
		defer clipMu.Unlock()
		_ = json.NewEncoder(w).Encode(opened)
	})
	mux.HandleFunc("/fullscreen", func(w http.ResponseWriter, r *http.Request) {
		clipMu.Lock()
		fullOn = r.URL.Query().Get("on") == "1"
		clipMu.Unlock()
	})
	mux.HandleFunc("/notified", func(w http.ResponseWriter, r *http.Request) {
		clipMu.Lock()
		defer clipMu.Unlock()
		_ = json.NewEncoder(w).Encode(notified)
	})
	mux.HandleFunc("/meter", func(w http.ResponseWriter, r *http.Request) {
		clipMu.Lock()
		defer clipMu.Unlock()
		_ = json.NewEncoder(w).Encode(meterNow)
	})
	mux.HandleFunc("/power", func(w http.ResponseWriter, r *http.Request) {
		clipMu.Lock()
		defer clipMu.Unlock()
		_ = json.NewEncoder(w).Encode(powered)
	})
	mux.HandleFunc("/events", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		c := make(chan []byte, 4)
		mu.Lock()
		subs[c] = true
		mu.Unlock()
		bridge.ResetUpdates(app) // a window that just connected knows nothing yet
		app.Watching(true)       // and someone looks at it
		defer func() { mu.Lock(); delete(subs, c); mu.Unlock() }()
		fl := w.(http.Flusher)
		for {
			select {
			case <-r.Context().Done():
				return
			case b := <-c:
				name, body, _ := strings.Cut(string(b), "\n")
				fmt.Fprintf(w, "event: %s\ndata: %s\n\n", name, body)
				fl.Flush()
			}
		}
	})
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/api/")
		meth := av.MethodByName(name)
		reply := func(v any, e any) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"result": v, "error": e})
		}
		if !meth.IsValid() || name == "OpenFile" || name == "OpenFolder" || name == "OpenGrabFolder" || name == "OpenGrabFile" || name == "UpdateYtDlp" || name == "WatchInVLC" {
			reply(nil, "not available in the test harness: "+name)
			return
		}
		var raw []json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
			reply(nil, err.Error())
			return
		}
		mt := meth.Type()
		if len(raw) != mt.NumIn() {
			reply(nil, fmt.Sprintf("%s wants %d arguments, got %d", name, mt.NumIn(), len(raw)))
			return
		}
		in := make([]reflect.Value, len(raw))
		for i := range raw {
			p := reflect.New(mt.In(i))
			if err := json.Unmarshal(raw[i], p.Interface()); err != nil {
				reply(nil, err.Error())
				return
			}
			in[i] = p.Elem()
		}
		out := meth.Call(in)
		var result, errv any
		for _, o := range out {
			if o.Type().Implements(reflect.TypeOf((*error)(nil)).Elem()) {
				if !o.IsNil() {
					errv = o.Interface().(error).Error()
				}
			} else {
				result = o.Interface()
			}
		}
		reply(result, errv)
	})
	srv := &http.Server{Addr: fmt.Sprintf("127.0.0.1:%d", *port), Handler: mux}
	mux.HandleFunc("/quit", func(w http.ResponseWriter, r *http.Request) {
		bridge.Shutdown(app)
		tor.Close()
		fmt.Fprint(w, "bye")
		go func() { time.Sleep(100 * time.Millisecond); os.Exit(0) }()
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if p == "/" {
			p = "/index.html"
		}
		full := filepath.Join(*front, filepath.FromSlash(strings.TrimPrefix(p, "/")))
		if p == "/index.html" {
			b, err := os.ReadFile(full)
			if err != nil {
				http.Error(w, err.Error(), 500)
				return
			}
			page := strings.Replace(string(b), "</head>", fmt.Sprintf(shim, namesJSON)+"</head>", 1)
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, page)
			return
		}
		http.ServeFile(w, r, full)
	})
	log.Printf("uiharness on http://%s", srv.Addr)
	log.Fatal(srv.ListenAndServe())
}
