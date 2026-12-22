package bridge

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"time"

	"swiftget/catcher"
	"swiftget/engine"
	"swiftget/video"
)

// The SwiftGet button on videos in Chrome. Nothing happens on a page until
// the button is clicked: then Chrome sends the page (and the video links the
// tab played, and the sign-in for the site), SwiftGet finds the qualities,
// and the chosen one is downloaded.

// chromeVideo is a video looked at from Chrome, kept a while so the window's
// video box ("More choices") and the download use the same sign-in.
type chromeVideo struct {
	link   string // what yt-dlp was given (the page, or a stream the page played)
	page   string // the page in Chrome
	info   *video.Info
	acc    video.Access
	cookie string // the sign-in as a Cookie header (for the stream downloads)
	when   time.Time
}

// How long a look from Chrome is remembered.
const chromeKeep = 6 * time.Hour

// ButtonView is what the menu under the button shows.
type ButtonView struct {
	Token    string         `json:"token"`
	Title    string         `json:"title"`
	Site     string         `json:"site"`
	Duration float64        `json:"duration"`
	Choices  []video.Choice `json:"choices"`
	Default  string         `json:"default"`
}

func newToken() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func realLink(s string) bool {
	u, err := url.Parse(strings.TrimSpace(s))
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" && len(s) < 8192
}

// candidates are the links tried, in order: the page itself (yt-dlp knows
// 1,000+ sites), then what the page played: stream lists (.m3u8/.mpd, a
// "master" list first), the video's own link, video files.
func candidates(ask catcher.VideoAsk) []string {
	var lists, files []string
	for i := len(ask.Streams) - 1; i >= 0; i-- { // newest first
		s := ask.Streams[i]
		if !realLink(s) {
			continue
		}
		low := strings.ToLower(s)
		if q := strings.IndexAny(low, "?#"); q >= 0 {
			low = low[:q]
		}
		if strings.HasSuffix(low, ".m3u8") || strings.HasSuffix(low, ".mpd") {
			if strings.Contains(low, "master") || strings.Contains(low, "manifest") {
				lists = append([]string{s}, lists...)
			} else {
				lists = append(lists, s)
			}
		} else {
			files = append(files, s)
		}
	}
	out := []string{ask.Page}
	out = append(out, lists...)
	if realLink(ask.Src) {
		out = append(out, ask.Src)
	}
	out = append(out, files...)
	seen := map[string]bool{}
	var uniq []string
	for _, c := range out {
		if c == "" || seen[c] || !realLink(c) {
			continue
		}
		seen[c] = true
		uniq = append(uniq, c)
		if len(uniq) == 5 {
			break
		}
	}
	return uniq
}

// ButtonLook finds the video behind a clicked button.
func ButtonLook(a *App, ask catcher.VideoAsk) (ButtonView, error) {
	t := video.Find()
	if t.YtDlp == "" || t.FFmpeg == "" {
		return ButtonView{}, errors.New("SwiftGet needs yt-dlp and ffmpeg for videos. Open SwiftGet > Settings > Videos.")
	}
	if !realLink(ask.Page) {
		return ButtonView{}, errors.New("This video is not on a web page SwiftGet can read.")
	}
	var cs []video.Cookie
	if len(ask.Cookies) > 0 {
		_ = json.Unmarshal(ask.Cookies, &cs)
	}
	cookie := ask.Cookie
	if len(cookie) > 32768 || strings.ContainsAny(cookie, "\r\n") {
		cookie = ""
	}
	ua := ask.UserAgent
	if len(ua) > 512 {
		ua = ""
	}
	cookies := video.CookiesText(cs)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	var firstErr error
	for n, link := range candidates(ask) {
		acc := video.Access{Cookies: cookies, UserAgent: ua}
		if n > 0 {
			acc.Referer = ask.Page // a stream the page played: the site may check where it is played
		}
		var info *video.Info
		var err error
		if isYouTube(link) && acc.Cookies != "" {
			// yt-dlp's makers warn that downloading with your Google sign-in can
			// get the account flagged: use it only when a video needs it.
			plain := acc
			plain.Cookies = ""
			if info, err = t.LookAs(ctx, link, plain, true); err == nil || !needsSignIn(err) {
				acc = plain
			} else {
				info, err = t.LookAs(ctx, link, acc, true)
			}
		} else {
			info, err = t.LookAs(ctx, link, acc, true)
		}
		if err == nil && info.Live {
			return ButtonView{}, errLive
		}
		if err == nil && len(info.Choices) > 0 {
			if pt := strings.TrimSpace(ask.Title); pt != "" && (n > 0 || strings.HasPrefix(info.Title, pt)) {
				// A stream's own name says little ("master.m3u8"), and some sites add
				// " (1)" to the page's title.
				info.Title = pageTitle(pt)
			}
			tok := newToken()
			a.keepChrome(tok, &chromeVideo{link: link, page: ask.Page, info: info, acc: acc, cookie: cookie, when: time.Now()})
			v := a.viewOf(info)
			return ButtonView{Token: tok, Title: info.Title, Site: info.Site, Duration: info.Duration, Choices: info.Choices, Default: v.Default}, nil
		}
		if err == nil {
			err = errors.New("SwiftGet found no video on this page.")
		}
		if firstErr == nil {
			firstErr = err
		}
		if ctx.Err() != nil {
			break
		}
		// Only "no video here" is worth another try with what the page played;
		// anything else (private, removed, not a robot...) is the answer.
		if n == 0 && !strings.Contains(err.Error(), "found no video") {
			return ButtonView{}, err
		}
	}
	if firstErr == nil {
		firstErr = errors.New("SwiftGet found no video on this page.")
	}
	if strings.Contains(firstErr.Error(), "found no video") {
		firstErr = errors.New("SwiftGet found no video it can download here. Play the video for a few seconds, then click again.")
	}
	return ButtonView{}, firstErr
}

func isYouTube(link string) bool {
	u, err := url.Parse(link)
	if err != nil {
		return false
	}
	h := strings.ToLower(u.Hostname())
	for _, d := range []string{"youtube.com", "youtu.be", "youtube-nocookie.com"} {
		if h == d || strings.HasSuffix(h, "."+d) {
			return true
		}
	}
	return false
}

// needsSignIn: the error says the video is only for some signed-in people.
func needsSignIn(err error) bool {
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "signed-in") || strings.Contains(low, "members") || strings.Contains(low, "private") || strings.Contains(low, "sign in") ||
		strings.Contains(low, "not a robot") // YouTube's robot check: the browser's sign-in gets past it
}

// pageTitle is a page's title without the site's name after it.
func pageTitle(t string) string {
	t = strings.TrimSpace(t)
	for _, sep := range []string{" | ", " - ", " — ", " – "} {
		if i := strings.LastIndex(t, sep); i > 0 {
			t = t[:i]
		}
	}
	if t == "" {
		t = "Video"
	}
	return t
}

func (a *App) keepChrome(tok string, c *chromeVideo) {
	a.vmu.Lock()
	defer a.vmu.Unlock()
	if a.chrome == nil {
		a.chrome = map[string]*chromeVideo{}
	}
	for k, v := range a.chrome {
		if time.Since(v.when) > chromeKeep {
			delete(a.chrome, k)
		}
	}
	if len(a.chrome) >= 100 { // forget the oldest
		old := ""
		for k, v := range a.chrome {
			if old == "" || v.when.Before(a.chrome[old].when) {
				old = k
			}
		}
		delete(a.chrome, old)
	}
	a.chrome[tok] = c
}

func (a *App) chromeByToken(tok string) *chromeVideo {
	a.vmu.Lock()
	defer a.vmu.Unlock()
	c := a.chrome[tok]
	if c == nil || time.Since(c.when) > chromeKeep {
		return nil
	}
	return c
}

// chromeFor is the newest look from Chrome for a link (nil = none).
func (a *App) chromeFor(link string) *chromeVideo {
	a.vmu.Lock()
	defer a.vmu.Unlock()
	var best *chromeVideo
	for _, c := range a.chrome {
		if c.link == link && time.Since(c.when) <= chromeKeep && (best == nil || c.when.After(best.when)) {
			best = c
		}
	}
	return best
}

// addOne adds one video, with Chrome's sign-in when it was looked at from Chrome.
func (a *App) addOne(link, title string, v engine.Video, folder string) (string, error) {
	v.Title = title
	o := engine.AddOptions{URL: link, Video: &v, Dir: folder}
	if c := a.chromeFor(link); c != nil {
		v.Cookies, v.Referer, v.UserAgent, v.Cookie = c.acc.Cookies, c.acc.Referer, c.acc.UserAgent, c.cookie
		o.Cookie, o.UserAgent = c.cookie, c.acc.UserAgent
		if c.page != link {
			o.Referer = c.page
		}
		if v.Title == "" {
			v.Title = c.info.Title
		}
	}
	return a.m.AddWith(o)
}

// ButtonAdd downloads the quality chosen in the menu under the button.
func ButtonAdd(a *App, tok, quality string) (string, error) {
	c := a.chromeByToken(tok)
	if c == nil {
		return "", errors.New("That was a while ago. Click the button again.")
	}
	ok := false
	for _, ch := range c.info.Choices {
		ok = ok || ch.ID == quality
	}
	if !ok {
		return "", errors.New("Choose a quality.")
	}
	var v engine.Video
	switch quality {
	case "mp3", "m4a":
		v.Audio = quality
	case "best":
	default:
		v.Height = atoi(quality)
	}
	return a.addOne(c.link, c.info.Title, v, "")
}

func atoi(s string) int {
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0
		}
		n = n*10 + int(r-'0')
	}
	return n
}

// ButtonBox opens the full video box in SwiftGet's window (subtitles, a
// piece of the video, the folder...).
func ButtonBox(a *App, tok string) error {
	c := a.chromeByToken(tok)
	if c == nil {
		return errors.New("That was a while ago. Click the button again.")
	}
	showVideoBox(a, c.link)
	return nil
}

// VideoButton is the door's part for the button (used by main and the test harness).
func VideoButton(a *App) *catcher.VideoButton {
	return &catcher.VideoButton{
		Look: func(ask catcher.VideoAsk) (any, error) { return ButtonLook(a, ask) },
		Add:  func(tok, q string) (string, error) { return ButtonAdd(a, tok, q) },
		Box:  func(tok string) error { return ButtonBox(a, tok) },
		Open: func(page string) error {
			if !realLink(page) {
				return errors.New("This is not a web page SwiftGet can read.")
			}
			showVideoBox(a, page)
			return nil
		},
	}
}

// OnVideoBox lets the test harness see "open the video box" (the real
// window gets an event instead).
var OnVideoBox func(link string)

func showVideoBox(a *App, link string) {
	if OnVideoBox != nil {
		OnVideoBox(link)
	}
	if a.ctx == nil {
		return
	}
	runtimeShow(a, "video", link)
}

// errLive: the button's quick menu has no recording; the window's box has.
var errLive = errors.New("This is a live stream. To record it, copy the page's link and paste it in SwiftGet with + Add link.")
