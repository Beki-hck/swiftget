package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"swiftget/catcher"
	"swiftget/video"
)

// YouTube sometimes answers "confirm you are not a robot" to programs that
// fetch videos without a signed-in browser. Then a pasted YouTube link is tried
// once more with the browser's YouTube sign-in, asked from the extension over
// the live line (only youtube.com cookies; used for that video only, kept in
// memory, never saved).

// robotCheck: the error is YouTube's "not a robot" check (video.go words).
func robotCheck(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "not a robot")
}

// signInWait is how long the extension may take to answer.
var signInWait = 5 * time.Second

var signInSeq atomic.Int64

type signInAsks struct {
	mu   sync.Mutex
	wait map[string]chan string
}

// askSignIn asks the extension for the browser's YouTube cookies.
func (p *Pages) askSignIn(link string) ([]video.Cookie, error) {
	if p == nil || !p.live.Connected() {
		return nil, catcher.ErrNoExtension
	}
	job := "yt" + strconv.FormatInt(signInSeq.Add(1), 10)
	ch := make(chan string, 1)
	p.signIn.mu.Lock()
	if p.signIn.wait == nil {
		p.signIn.wait = map[string]chan string{}
	}
	p.signIn.wait[job] = ch
	p.signIn.mu.Unlock()
	defer func() { p.signIn.mu.Lock(); delete(p.signIn.wait, job); p.signIn.mu.Unlock() }()
	if err := p.live.Send(catcher.Msg{Type: "cookies", Job: job, URL: link}); err != nil {
		return nil, err
	}
	select {
	case text := <-ch:
		var cs []video.Cookie
		if err := json.Unmarshal([]byte(text), &cs); err != nil {
			return nil, errors.New("the browser's answer could not be read")
		}
		keep := cs[:0]
		for _, c := range cs { // only YouTube's own (the extension sends only these, but check)
			d := strings.TrimPrefix(strings.ToLower(c.Domain), ".")
			if d == "youtube.com" || strings.HasSuffix(d, ".youtube.com") {
				keep = append(keep, c)
			}
		}
		return keep, nil
	case <-time.After(signInWait):
		return nil, errors.New("the browser did not answer")
	}
}

// gotSignIn is the extension's answer (live message "cookies").
func (p *Pages) gotSignIn(job, text string) {
	p.signIn.mu.Lock()
	ch := p.signIn.wait[job]
	p.signIn.mu.Unlock()
	if ch != nil {
		select {
		case ch <- text:
		default:
		}
	}
}

// LookSignedIn looks at a link with a sign-in (the test harness swaps it).
var LookSignedIn = func(ctx context.Context, t video.Tools, link string, acc video.Access) (*video.Info, error) {
	return t.LookAs(ctx, link, acc, true)
}

// lookWithBrowserSignIn: after YouTube's robot check, once more with the
// browser's sign-in. Kept like a look from Chrome, so the download uses it too.
func (a *App) lookWithBrowserSignIn(ctx context.Context, t video.Tools, link string) (*video.Info, bool) {
	cs, err := a.pages.askSignIn(link)
	if err != nil || len(cs) == 0 {
		return nil, false
	}
	acc := video.Access{Cookies: video.CookiesText(cs)}
	info, err := LookSignedIn(ctx, t, link, acc)
	if err != nil || info == nil {
		return nil, false
	}
	parts := make([]string, 0, len(cs))
	for _, c := range cs {
		parts = append(parts, c.Name+"="+c.Value)
	}
	a.keepChrome(newToken(), &chromeVideo{link: link, page: link, info: info, acc: acc, cookie: strings.Join(parts, "; "), when: time.Now()})
	return info, true
}
