package grab

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"swiftget/internal/proc"
	"syscall"
	"time"

	"golang.org/x/net/html/charset"
)

// Reader reads pages: by itself, and, for pages that build themselves with
// scripts, with a hidden Chrome or Edge.
type Reader struct {
	Client     *http.Client
	UserAgent  string // "" = BrowserAgent
	Cookie     string // login cookies, only sent to CookieHost
	CookieHost string
	Render     bool   // open script-built pages in a hidden browser
	Work       string // folder for the hidden browser's temporary files ("" = system temp)
	Browser    string // the browser to use ("" = find Chrome or Edge)
}

func (rd *Reader) client() *http.Client {
	if rd.Client != nil {
		return rd.Client
	}
	return &http.Client{Timeout: 45 * time.Second}
}

func (rd *Reader) agent() string {
	if rd.UserAgent != "" {
		return rd.UserAgent
	}
	return BrowserAgent
}

func (rd *Reader) browser() string {
	if rd.Browser != "" {
		return rd.Browser
	}
	return Browser()
}

// CanRender says whether a hidden browser is there to use.
func (rd *Reader) CanRender() bool { return rd.browser() != "" }

// ErrNotPage: the link is a file, not a web page.
var ErrNotPage = errors.New("This link is a file, not a web page. Use \"Add link\" to download it.")

// Read reads the page at pageURL and finds what is on it. A page that seems
// to build itself with scripts is read again with a hidden browser (if Render
// is on and a browser is there).
func (rd *Reader) Read(ctx context.Context, pageURL string) (*Page, error) {
	final, body, err := rd.get(ctx, pageURL)
	if err != nil {
		return nil, err
	}
	p, err := Parse(final, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	src := Source{URL: final, HTML: body}
	if (p.Thin || lockedPaste(final, body)) && rd.Render && rd.CanRender() {
		// A busy computer can make Chrome save the page before its scripts
		// have run (still "Loading..."): then it gets one more try.
		for try := 0; try < 2; try++ {
			dom, err := rd.RenderHTML(ctx, final)
			if err != nil {
				break
			}
			if p2, err := Parse(final, strings.NewReader(dom)); err == nil && p2.Words > p.Words {
				p2.Rendered = true
				p2.Thin = false // the browser ran the scripts: this is the whole page
				p = p2
				src.HTML = []byte(dom)
				break
			}
		}
	}
	src.Title = p.Title
	p.Sources = []Source{src}
	p.Pages = []PageRef{{URL: p.URL, Title: p.Title, Words: p.Words, Rendered: p.Rendered}}
	return p, nil
}

// get reads a page's HTML (as UTF-8) and where it ended up after redirects.
func (rd *Reader) get(ctx context.Context, pageURL string) (string, []byte, error) {
	pageURL = strings.TrimSpace(pageURL)
	u, err := url.Parse(pageURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", nil, errors.New("This is not a web link. Links must start with http:// or https://.")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, pageURL, nil)
	if err != nil {
		return "", nil, err
	}
	req.Header.Set("User-Agent", rd.agent())
	req.Header.Set("Accept", "text/html,application/xhtml+xml;q=0.9,*/*;q=0.5")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	if rd.Cookie != "" && strings.EqualFold(u.Hostname(), rd.CookieHost) {
		req.Header.Set("Cookie", rd.Cookie)
	}
	resp, err := rd.client().Do(req)
	if err != nil {
		return "", nil, fmt.Errorf("Could not reach the page: %s", plainNetError(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode == 401 || resp.StatusCode == 403 {
		return "", nil, errors.New("The site would not show this page to SwiftGet (it may need you to be logged in). Open the page in Chrome and use the SwiftGet button: Grab this page.")
	}
	if resp.StatusCode == 404 || resp.StatusCode == 410 {
		return "", nil, errors.New("There is no page at this link (the site says \"not found\").")
	}
	if resp.StatusCode >= 400 {
		return "", nil, fmt.Errorf("The site answered with an error (%d). Try again later.", resp.StatusCode)
	}
	ct := resp.Header.Get("Content-Type")
	mt, _, _ := mime.ParseMediaType(ct)
	if mt != "" && mt != "text/html" && mt != "application/xhtml+xml" && mt != "text/plain" {
		return "", nil, ErrNotPage
	}
	r, err := charset.NewReader(io.LimitReader(resp.Body, MaxPage), ct)
	if err != nil {
		r = io.LimitReader(resp.Body, MaxPage)
	}
	body, err := io.ReadAll(r)
	if err != nil && len(body) == 0 {
		return "", nil, fmt.Errorf("Could not read the page: %s", plainNetError(err))
	}
	return resp.Request.URL.String(), body, nil
}

// RenderHTML opens the page in a hidden browser, lets its scripts run (up to
// about 10 seconds), and returns the page as the browser then shows it.
func (rd *Reader) RenderHTML(ctx context.Context, pageURL string) (string, error) {
	exe := rd.browser()
	if exe == "" {
		return "", errors.New("reading pages built by scripts needs Chrome or Microsoft Edge, and neither was found")
	}
	// A profile of its own, so it never touches (or waits for) your open Chrome.
	if rd.Work != "" {
		_ = os.MkdirAll(rd.Work, 0o755)
	}
	prof, err := os.MkdirTemp(rd.Work, ".hidden-browser-")
	if err != nil {
		return "", err
	}
	defer func() {
		os.RemoveAll(prof)
		if rd.Work != "" {
			os.Remove(rd.Work) // only if nothing else is in it
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "--headless=new", "--disable-gpu", "--no-first-run", "--no-default-browser-check",
		"--disable-extensions", "--mute-audio", "--disable-notifications",
		"--user-data-dir="+prof, "--user-agent="+rd.agent(), "--virtual-time-budget=10000", "--dump-dom", pageURL)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // no black window
	proc.Guard(cmd)                                                                     // stopping ends every copy it started
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err = cmd.Run()
	if out.Len() > 0 && bytes.Contains(bytes.ToLower(out.Bytes()), []byte("<html")) {
		return out.String(), nil
	}
	if err == nil {
		err = errors.New("the hidden browser showed nothing")
	}
	return "", fmt.Errorf("the hidden browser could not open the page: %v", err)
}

// lockedPaste: a "paste" page whose text is locked with the key after the #
// in its link (PrivateBin, used by FitGirl and others). Only a browser can
// open it, so it is always read with the hidden browser.
func lockedPaste(link string, body []byte) bool {
	u, err := url.Parse(link)
	if err != nil {
		return false
	}
	low := bytes.ToLower(body)
	return bytes.Contains(low, []byte("privatebin")) || bytes.Contains(low, []byte("zerobin")) ||
		(u.Fragment != "" && bytes.Contains(low, []byte("ciphertext")))
}
