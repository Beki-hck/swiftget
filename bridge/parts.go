package bridge

import (
	"strings"
	"sync"
	"time"

	"swiftget/catcher"
	"swiftget/engine"
)

// Parts on file host pages (a game in 57 parts on DataNodes) get their real
// link through the extension: the app hands out the pages in order, a few at
// a time, over the live line; the extension goes through each page in Chrome
// and sends back the file link (or why it could not).
const (
	pagesPerHost  = 2               // pages of one host open (or downloading) at once
	pagesAtOnce   = 3               // Chrome tabs open at once
	pageTimeLimit = 3 * time.Minute // longest a page may take (unless it waits for you)
	youTimeLimit  = 30 * time.Minute
)

type pageRun struct {
	job      engine.LinkJob
	deadline time.Time
	needYou  string
}

// Pages runs the hand-out loop.
type Pages struct {
	m    *engine.Manager
	live *catcher.Live

	mu   sync.Mutex
	runs map[string]*pageRun
	stop chan struct{}
	once sync.Once

	chrome chromeStarter // only the loop uses it

	extVersion string          // the extension on the line ("" = none)
	extAsked   map[string]bool // versions already told to take the newer one

	signIn signInAsks // YouTube sign-in asked from the browser (ytsignin.go)
}

// StartPages connects the live line to the download list (called by main).
func StartPages(a *App, live *catcher.Live) *Pages {
	p := &Pages{m: a.m, live: live, runs: map[string]*pageRun{}, extAsked: map[string]bool{}, stop: make(chan struct{})}
	live.OnMessage = p.message
	live.OnChange = func(on bool) {
		if !on {
			p.mu.Lock()
			p.extVersion = ""
			p.mu.Unlock()
			p.dropAll("Waiting for Chrome with the SwiftGet extension (it carries on when Chrome is open).")
		}
	}
	a.pages = p
	go p.loop()
	return p
}

// Stop ends the loop.
func (p *Pages) Stop() { p.once.Do(func() { close(p.stop) }) }

func (p *Pages) dropAll(why string) {
	p.mu.Lock()
	runs := p.runs
	p.runs = map[string]*pageRun{}
	p.mu.Unlock()
	for id := range runs {
		p.m.LinkFailed(id, why, true)
	}
}

func (p *Pages) loop() {
	t := time.NewTicker(500 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-p.stop:
			return
		case <-t.C:
			p.tick()
		}
	}
}

func (p *Pages) tick() {
	if !p.live.Connected() {
		if p.chrome.check(p.m.LinkWaiting(), p.m.Settings().NoAutoChrome, time.Now()) {
			go func() { _ = StartChrome() }()
		}
		return
	}
	p.chrome.connected()
	now := time.Now()
	p.mu.Lock()
	var late []string
	for id, r := range p.runs {
		if now.After(r.deadline) {
			late = append(late, id)
			delete(p.runs, id)
		}
	}
	n := len(p.runs)
	p.mu.Unlock()
	for _, id := range late {
		_ = p.live.Send(catcher.Msg{Type: "cancel", Job: id})
		p.m.LinkLater(id, "The page did not give the file in time; SwiftGet tries again in a minute.", time.Minute)
	}
	for n < pagesAtOnce {
		j, ok := p.m.TakeLinkJob(pagesPerHost)
		if !ok {
			return
		}
		if err := p.live.Send(catcher.Msg{Type: "resolve", Job: j.ID, Page: j.Page, Name: j.Name}); err != nil {
			p.m.LinkFailed(j.ID, "Waiting for Chrome with the SwiftGet extension.", true)
			return
		}
		p.mu.Lock()
		p.runs[j.ID] = &pageRun{job: j, deadline: time.Now().Add(pageTimeLimit)}
		n = len(p.runs)
		p.mu.Unlock()
	}
}

func (p *Pages) message(msg catcher.Msg) {
	if msg.Type == "hello" {
		p.hello(limitText(msg.Version, 20))
		return
	}
	if msg.Type == "cookies" {
		p.gotSignIn(msg.Job, msg.Text)
		return
	}
	p.mu.Lock()
	r := p.runs[msg.Job]
	if r != nil && (msg.Type == "link" || msg.Type == "failed") {
		delete(p.runs, msg.Job)
	}
	if r != nil && msg.Type == "needYou" {
		r.needYou = msg.Text
		r.deadline = time.Now().Add(youTimeLimit)
	}
	if r != nil && msg.Type == "note" {
		r.needYou = ""
	}
	p.mu.Unlock()
	if r == nil {
		return // not one we are waiting for (an old tab)
	}
	text := limitText(msg.Text, 300)
	switch msg.Type {
	case "note":
		p.m.LinkNote(msg.Job, text)
	case "needYou":
		p.m.LinkNote(msg.Job, "Waiting for you in Chrome: "+text)
	case "link":
		err := p.m.GiveLink(msg.Job, engine.AddOptions{URL: msg.URL, Referer: msg.Referrer, Cookie: msg.Cookie,
			UserAgent: msg.UserAgent, FileName: msg.FileName})
		if err != nil {
			p.m.LinkLater(msg.Job, err.Error(), time.Minute)
		}
	case "failed":
		if text == "" {
			text = "The page could not be gone through."
		}
		if msg.Again {
			wait := time.Duration(msg.Wait) * time.Second
			if wait < 10*time.Second {
				wait = 10 * time.Second
			}
			if wait > 6*time.Hour {
				wait = 6 * time.Hour
			}
			p.m.LinkLater(msg.Job, text, wait)
		} else {
			p.m.LinkFailed(msg.Job, text, false)
		}
	}
}

func limitText(s string, n int) string {
	s = strings.TrimSpace(s)
	if len([]rune(s)) > n {
		return string([]rune(s)[:n-1]) + "…"
	}
	return s
}

// PartsInfo is what the window shows about parts that need Chrome.
type PartsInfo struct {
	Chrome  bool   `json:"chrome"`  // the extension is on the live line
	NeedYou string `json:"needYou"` // a page waits for a person check ("" = none)
}

// PartsStatus tells the window whether Chrome is connected and whether a
// page waits for you.
func (a *App) PartsStatus() PartsInfo {
	if a.pages == nil {
		return PartsInfo{}
	}
	p := a.pages
	info := PartsInfo{Chrome: p.live.Connected()}
	p.mu.Lock()
	for _, r := range p.runs {
		if r.needYou != "" {
			info.NeedYou = r.needYou
		}
	}
	p.mu.Unlock()
	return info
}
