package engine

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const userAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

// ownName is how SwiftGet introduces itself to a site that refuses it under a
// browser's name (SourceForge and w3.org do, and welcome a download tool).
const ownName = "SwiftGet/1.0"

// newClient makes the HTTP client. HTTP/2 is switched off on purpose: HTTP/2
// would squeeze all parts into ONE connection, and the whole speed trick is
// to use many separate connections.
func newClient() *http.Client {
	tr := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   20 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		TLSHandshakeTimeout:   20 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		ExpectContinueTimeout: time.Second,
		IdleConnTimeout:       60 * time.Second,
		MaxIdleConns:          200,
		MaxIdleConnsPerHost:   64,
		DisableCompression:    true, // byte ranges must be of the real file, not a compressed copy
		TLSNextProto:          map[string]func(string, *tls.Conn) http.RoundTripper{},
	}
	return &http.Client{
		Transport: tr,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 20 {
				return errors.New("too many redirects")
			}
			return nil
		},
	}
}

// extraHeaders come from the browser: where the link was clicked, the login
// cookies of that site, and the browser's name.
type extraHeaders struct {
	Referer, Cookie, CookieHost, UserAgent string
}

func newRequest(ctx context.Context, rawURL string, h extraHeaders) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	ua := userAgent
	if h.UserAgent != "" {
		ua = h.UserAgent
	}
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Accept", "*/*")
	req.Header.Set("Accept-Encoding", "identity")
	if h.Referer != "" {
		req.Header.Set("Referer", h.Referer)
	}
	// Login cookies go only to the site they belong to. (Go itself drops
	// them when a redirect leads to another site.)
	if h.Cookie != "" && strings.EqualFold(req.URL.Hostname(), h.CookieHost) {
		req.Header.Set("Cookie", h.Cookie)
	}
	return req, nil
}

// probeInfo is what we learn about a file before downloading it.
type probeInfo struct {
	FinalURL     string
	Size         int64 // -1 unknown
	Resumable    bool
	ETag         string
	LastModified string
	FileName     string
	HTML         bool // the server sent a web page
	OwnName      bool // the site only answers to SwiftGet under its own name
}

func askFirstByte(ctx context.Context, c *http.Client, rawURL string, h extraHeaders, part bool) (*http.Response, error) {
	req, err := newRequest(ctx, rawURL, h)
	if err != nil {
		return nil, err
	}
	if part {
		req.Header.Set("Range", "bytes=0-0")
	}
	return c.Do(req)
}

// packed: the server packed the answer (gzip) though we asked for it as it
// is. A file that is itself a .gz is no such case.
func packed(resp *http.Response) bool {
	if ce := strings.ToLower(resp.Header.Get("Content-Encoding")); ce != "gzip" && ce != "x-gzip" {
		return false
	}
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	p := strings.ToLower(resp.Request.URL.Path)
	return !strings.Contains(ct, "gzip") && !strings.Contains(ct, "x-tar") && !strings.HasSuffix(p, "gz")
}

// probe asks the server for the first byte. A "206 Partial Content" answer
// means the server can send parts, so we can use many connections and resume.
func probe(ctx context.Context, c *http.Client, rawURL string, h extraHeaders) (probeInfo, error) {
	var info probeInfo
	resp, err := askFirstByte(ctx, c, rawURL, h, true)
	if err != nil {
		return info, err
	}
	if resp.StatusCode == 403 && h.UserAgent != ownName {
		own := h
		own.UserAgent = ownName
		if r2, err := askFirstByte(ctx, c, rawURL, own, true); err == nil {
			if (r2.StatusCode == 200 || r2.StatusCode == 206) && !isWebPage(r2.Header) {
				resp.Body.Close()
				resp = r2
				info.OwnName = true
			} else {
				r2.Body.Close()
			}
		}
	}
	switch resp.StatusCode {
	case 400, 403, 405, 406, 416, 500, 501:
		// Some sites refuse only the question for a part: ask for the file.
		if r2, err := askFirstByte(ctx, c, rawURL, h, false); err == nil {
			if r2.StatusCode == 200 {
				resp.Body.Close()
				resp = r2
			} else {
				r2.Body.Close()
			}
		}
	}
	defer resp.Body.Close()

	info.FinalURL = resp.Request.URL.String()
	info.ETag = resp.Header.Get("ETag")
	info.LastModified = resp.Header.Get("Last-Modified")
	info.FileName = fileNameFrom(resp.Header.Get("Content-Disposition"), info.FinalURL, resp.Header.Get("Content-Type"))
	info.HTML = isWebPage(resp.Header)

	switch resp.StatusCode {
	case http.StatusPartialContent:
		start, _, total, ok := parseContentRange(resp.Header.Get("Content-Range"))
		if ok && start == 0 && total > 0 {
			info.Size = total
			info.Resumable = true
		} else {
			info.Size = -1
		}
	case http.StatusOK:
		info.Size = resp.ContentLength // -1 if the server did not say
	case http.StatusRequestedRangeNotSatisfiable:
		// Usually an empty file.
		_, _, total, ok := parseContentRange(resp.Header.Get("Content-Range"))
		if ok && total == 0 {
			info.Size = 0
			return info, nil
		}
		return info, &httpError{Code: resp.StatusCode}
	default:
		return info, &httpError{Code: resp.StatusCode}
	}
	if packed(resp) {
		info.Size, info.Resumable = -1, false // sizes and parts are of the packed copy
	}
	return info, nil
}

// isWebPage: the answer is a page to look at, not a file to save.
func isWebPage(h http.Header) bool {
	ct := strings.ToLower(h.Get("Content-Type"))
	return (strings.HasPrefix(ct, "text/html") || strings.HasPrefix(ct, "application/xhtml")) &&
		!strings.Contains(strings.ToLower(h.Get("Content-Disposition")), "attachment")
}

// parseContentRange reads "bytes 0-99/1000". total is -1 for "*".
func parseContentRange(h string) (start, end, total int64, ok bool) {
	h = strings.TrimSpace(h)
	if !strings.HasPrefix(h, "bytes ") {
		return 0, 0, 0, false
	}
	h = strings.TrimSpace(strings.TrimPrefix(h, "bytes "))
	slash := strings.IndexByte(h, '/')
	if slash < 0 {
		return 0, 0, 0, false
	}
	rng, tot := h[:slash], h[slash+1:]
	if tot == "*" {
		total = -1
	} else {
		t, err := strconv.ParseInt(tot, 10, 64)
		if err != nil || t < 0 {
			return 0, 0, 0, false
		}
		total = t
	}
	if rng == "*" {
		return -1, -1, total, true
	}
	dash := strings.IndexByte(rng, '-')
	if dash < 0 {
		return 0, 0, 0, false
	}
	s, err1 := strconv.ParseInt(rng[:dash], 10, 64)
	e, err2 := strconv.ParseInt(rng[dash+1:], 10, 64)
	if err1 != nil || err2 != nil || s < 0 || e < s {
		return 0, 0, 0, false
	}
	return s, e, total, true
}

// httpError is an unexpected answer from the server.
type httpError struct{ Code int }

func (e *httpError) Error() string { return fmt.Sprintf("server answered %d", e.Code) }

// fatalError stops the download at once (retrying would not help).
type fatalError struct{ msg string }

func (e *fatalError) Error() string { return e.msg }

var (
	errNoResume = &fatalError{"The site did not carry on from where this file stopped. Press Resume to try again. If it keeps failing, remove it and add the link again."}
	errShort    = errors.New("the server closed the connection early")
)

// isFatal reports errors that retrying cannot fix.
func isFatal(err error) bool {
	var fe *fatalError
	if errors.As(err, &fe) {
		return true
	}
	var he *httpError
	if errors.As(err, &he) {
		switch he.Code {
		case 400, 401, 403, 404, 405, 410, 416, 451:
			return true
		}
		return false
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		if strings.Contains(ue.Err.Error(), "unsupported protocol") || strings.Contains(ue.Err.Error(), "too many redirects") {
			return true
		}
	}
	return false
}

// friendly turns an error into a short sentence for the window.
func friendly(err error) string {
	if err == nil {
		return ""
	}
	var fe *fatalError
	if errors.As(err, &fe) {
		return fe.msg
	}
	var he *httpError
	if errors.As(err, &he) {
		switch he.Code {
		case 401:
			return "The site asks for a username and password (401). If you have one, add it in Settings > Sites and folders > Logins, then press Resume."
		case 403:
			return fmt.Sprintf("The site refused the download (%d). The link may have expired: use Change link with a fresh one.", he.Code)
		case 404, 410:
			return fmt.Sprintf("The file is not on the server any more (%d). Check the link, or use Change link.", he.Code)
		case 416:
			return "The server could not send the missing part (416). Use Change link with a fresh link."
		case 429:
			return "The site says too many requests (429). Wait a few minutes, then press Resume, or lower Connections in Settings."
		}
		if he.Code >= 500 {
			return fmt.Sprintf("The site has a problem right now (%d). Press Resume to try again later.", he.Code)
		}
		return fmt.Sprintf("The site gave an unexpected answer (%d).", he.Code)
	}
	var de *net.DNSError
	if errors.As(err, &de) {
		return "Could not find the website. Check your internet connection and the link, then press Resume."
	}
	var ue *url.Error
	if errors.As(err, &ue) && strings.Contains(ue.Err.Error(), "unsupported protocol") {
		return "This is not a download link. Links must start with http://, https:// or ftp://."
	}
	return "Connection lost. Check your internet, then press Resume. (" + err.Error() + ")"
}

// looksLikeFile: the name or link ends like a file that is not a web page
// (.rar, .zip, .exe, .iso, .mp4...).
func looksLikeFile(s string) bool {
	for _, part := range strings.Fields(s) {
		p := part
		if u, err := url.Parse(part); err == nil && u.Path != "" {
			p = u.Path
		}
		ext := strings.ToLower(path.Ext(p))
		if ext == "" || ext == ".html" || ext == ".htm" || ext == ".php" || ext == ".asp" || ext == ".aspx" || ext == ".jsp" || ext == ".cgi" {
			continue
		}
		if Category("x"+ext) != "Other" || rarPart.MatchString(ext) || ext == ".bin" || ext == ".iso" || ext == ".7z" {
			return true
		}
	}
	return false
}

var rarPart = regexp.MustCompile(`^\.r\d\d$`)
