package grab

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"html"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	xhtml "golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// Limits for an offline copy.
const (
	MaxOfflineFile  = 25 << 20  // one picture, style sheet or font
	MaxOfflineTotal = 500 << 20 // everything
	MaxOfflineFiles = 3000
)

// Offline makes a copy of the pages that opens without internet: each page
// is saved with its pictures, style sheets and fonts, and links between the
// saved pages lead to each other on disk (links to pages that were not saved
// still go to the web). Scripts are left out: the saved pages are as the
// page showed them, and scripts would only try to reach the internet.
//
// It returns the file to open first ("Start here.html" in dir).
// report (may be nil) is told how many of the files are done so far.
func Offline(ctx context.Context, c *http.Client, sources []Source, dir string, report func(done, total int)) (string, []string, error) {
	if len(sources) == 0 {
		return "", nil, fmt.Errorf("there is no page to copy")
	}
	if c == nil {
		c = &http.Client{Timeout: 45 * time.Second}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", nil, err
	}
	if report == nil {
		report = func(int, int) {}
	}
	m := &mirror{c: c, dir: dir, pages: map[string]string{}, files: map[string]string{}, referer: sources[0].URL, report: report}

	// Where each page goes.
	type doc struct {
		src  Source
		base *url.URL
		root *xhtml.Node
		file string
	}
	var docs []*doc
	for _, s := range sources {
		base, err := url.Parse(s.URL)
		if err != nil {
			continue
		}
		root, err := xhtml.Parse(bytes.NewReader(s.HTML))
		if err != nil {
			continue
		}
		d := &doc{src: s, base: base, root: root, file: localPath(base, true)}
		if b := find(root, atom.Base); b != nil {
			if u, err := base.Parse(attr(b, "href")); err == nil {
				d.base = u
			}
		}
		if _, dup := m.pages[pageKey(s.URL)]; dup {
			continue
		}
		m.pages[pageKey(s.URL)] = d.file
		docs = append(docs, d)
	}

	// Collect the pictures, style sheets and fonts of every page, then fetch them.
	for _, d := range docs {
		walk(d.root, func(n *xhtml.Node) bool {
			if n.Type != xhtml.ElementNode {
				return true
			}
			for _, a := range assetAttrs(n) {
				if a.srcset {
					// Several sizes of one picture: only the biggest is saved.
					if b := bestSrc(attr(n, a.key)); b != "" {
						m.want(resolve(d.base, b), false)
					}
					continue
				}
				if n.DataAtom == atom.Img && a.key == "src" && (attr(n, "srcset") != "" || attr(n, "data-srcset") != "") {
					continue // the browser shows the srcset picture instead
				}
				for _, u := range m.refs(d.base, n, a) {
					m.want(u, n.DataAtom == atom.Link && isStylesheet(n))
				}
			}
			if s := attr(n, "style"); s != "" {
				for _, u := range cssURLs(s) {
					m.want(resolve(d.base, u), false)
				}
			}
			if n.DataAtom == atom.Style && n.FirstChild != nil {
				for _, u := range cssURLs(n.FirstChild.Data) {
					m.want(resolve(d.base, u), false)
				}
			}
			return true
		})
	}
	m.fetchAll(ctx)

	// Write the pages with their links pointing to the saved files.
	for _, d := range docs {
		m.mu.Lock()
		m.finished++
		done, total := m.finished, len(m.order)+len(m.pages)
		m.mu.Unlock()
		m.report(done, total)
		m.rewrite(d.root, d.base, d.file)
		var b bytes.Buffer
		if err := xhtml.Render(&b, d.root); err != nil {
			m.problem(d.src.URL + ": " + err.Error())
			continue
		}
		full := filepath.Join(dir, filepath.FromSlash(d.file))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return "", m.problems, err
		}
		if err := os.WriteFile(full, b.Bytes(), 0o644); err != nil {
			return "", m.problems, err
		}
	}
	if len(docs) == 0 {
		return "", m.problems, fmt.Errorf("none of the pages could be copied")
	}

	// A page to open first, listing every saved page.
	var list strings.Builder
	for _, d := range docs {
		t := d.src.Title
		if t == "" {
			t = d.src.URL
		}
		fmt.Fprintf(&list, "<li><a href=\"%s\">%s</a> <small>%s</small></li>\n", relLink("", d.file, ""), html.EscapeString(t), html.EscapeString(d.src.URL))
	}
	start := filepath.Join(dir, "Start here.html")
	first := relLink("", docs[0].file, "")
	page := `<!doctype html><html><head><meta charset="utf-8"><title>Offline copy</title>
<style>body{font:15px/1.6 "Segoe UI",sans-serif;max-width:760px;margin:40px auto;padding:0 16px;color:#1d2330}
a{color:#1f5fbf}small{color:#7a8395;display:block;margin-bottom:6px}h1{font-weight:600}</style></head><body>
<h1>Offline copy</h1><p>Saved by SwiftGet on ` + time.Now().Format("2 January 2006") + `. These pages open without internet.</p>
<p><a href="` + first + `"><b>Open the first page</b></a></p><h2>All saved pages</h2><ul>
` + list.String() + `</ul></body></html>`
	if err := os.WriteFile(start, []byte(page), 0o644); err != nil {
		return "", m.problems, err
	}
	if m.failed > 0 {
		m.problem(fmt.Sprintf("%d pictures, style sheets or fonts for the offline copy could not be downloaded; those parts will be missing when you are offline.", m.failed))
	}
	return start, m.problems, nil
}

type mirror struct {
	c        *http.Client
	dir      string
	referer  string
	mu       sync.Mutex
	pages    map[string]string // page link -> saved file (slash path under dir)
	files    map[string]string // asset link -> saved file ("" while waiting or failed)
	order    []string
	css      map[string]bool
	total    int64
	failed   int
	problems []string
	fixOnce  sync.Once
	report   func(done, total int)
	finished int
}

func (m *mirror) problem(s string) {
	m.mu.Lock()
	m.problems = append(m.problems, s)
	m.mu.Unlock()
}

// want notes an asset to fetch.
func (m *mirror) want(u string, css bool) {
	if u == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.files[u]; ok || len(m.files) >= MaxOfflineFiles {
		return
	}
	m.files[u] = ""
	m.order = append(m.order, u)
	if css {
		if m.css == nil {
			m.css = map[string]bool{}
		}
		m.css[u] = true
	}
}

// fetchAll downloads the wanted assets, 4 at a time. Style sheets are read
// for the pictures, fonts and other style sheets they use (those are
// fetched too, a few levels deep).
func (m *mirror) fetchAll(ctx context.Context) {
	done := 0
	for round := 0; round < 4; round++ {
		m.mu.Lock()
		batch := append([]string(nil), m.order[done:]...)
		m.mu.Unlock()
		if len(batch) == 0 {
			return
		}
		done += len(batch)
		sem := make(chan struct{}, 4)
		var wg sync.WaitGroup
		for _, u := range batch {
			wg.Add(1)
			go func(u string) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				m.fetch(ctx, u)
				m.mu.Lock()
				m.finished++
				d, t := m.finished, len(m.order)+len(m.pages)
				m.mu.Unlock()
				m.report(d, t)
			}(u)
		}
		wg.Wait()
	}
}

func (m *mirror) fetch(ctx context.Context, u string) {
	pu, err := url.Parse(u)
	if err != nil || ctx.Err() != nil {
		m.fail()
		return
	}
	cctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, u, nil)
	if err != nil {
		m.fail()
		return
	}
	req.Header.Set("User-Agent", BrowserAgent)
	req.Header.Set("Referer", m.referer)
	resp, err := m.c.Do(req)
	if err != nil {
		m.fail()
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		m.fail()
		return
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxOfflineFile+1))
	if err != nil || len(data) > MaxOfflineFile {
		m.fail()
		return
	}
	m.mu.Lock()
	if m.total+int64(len(data)) > MaxOfflineTotal {
		m.mu.Unlock()
		m.fail()
		return
	}
	m.total += int64(len(data))
	isCSS := m.css[u]
	m.mu.Unlock()
	ct, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if ct == "text/css" || strings.HasSuffix(strings.ToLower(pu.Path), ".css") {
		isCSS = true
	}
	file := localPath(pu, false)
	if path.Ext(file) == "" || (isCSS && path.Ext(file) != ".css") {
		file += extFor(ct, isCSS)
	}
	if isCSS {
		// Fetch what the style sheet uses; it is rewritten when written below.
		for _, ref := range cssURLs(string(data)) {
			m.want(resolve(pu, ref), strings.HasSuffix(strings.ToLower(ref), ".css"))
		}
		m.mu.Lock()
		if m.css == nil {
			m.css = map[string]bool{}
		}
		m.css[u] = true
		m.mu.Unlock()
	}
	full := filepath.Join(m.dir, filepath.FromSlash(file))
	if os.MkdirAll(filepath.Dir(full), 0o755) != nil || os.WriteFile(full, data, 0o644) != nil {
		m.fail()
		return
	}
	m.mu.Lock()
	m.files[u] = file
	m.mu.Unlock()
}

func (m *mirror) fail() {
	m.mu.Lock()
	m.failed++
	m.mu.Unlock()
}

// fixStyleSheets points the links inside saved style sheets to saved files.
func (m *mirror) fixStyleSheets() {
	m.mu.Lock()
	var list []string
	for u := range m.css {
		if m.files[u] != "" {
			list = append(list, u)
		}
	}
	m.mu.Unlock()
	for _, u := range list {
		file := m.files[u]
		full := filepath.Join(m.dir, filepath.FromSlash(file))
		b, err := os.ReadFile(full)
		if err != nil {
			continue
		}
		base, _ := url.Parse(u)
		out := m.rewriteCSS(string(b), base, file)
		_ = os.WriteFile(full, []byte(out), 0o644)
	}
}

// ---------- rewriting ----------

type attrRef struct {
	key    string
	srcset bool
}

func isStylesheet(n *xhtml.Node) bool {
	return strings.Contains(" "+strings.ToLower(attr(n, "rel"))+" ", " stylesheet ")
}

// assetAttrs: the attributes of n that point to a picture, style sheet, font...
func assetAttrs(n *xhtml.Node) []attrRef {
	switch n.DataAtom {
	case atom.Img:
		return []attrRef{{"src", false}, {"srcset", true}, {"data-src", false}, {"data-srcset", true}}
	case atom.Source:
		return []attrRef{{"src", false}, {"srcset", true}}
	case atom.Video:
		return []attrRef{{"poster", false}}
	case atom.Input:
		if strings.EqualFold(attr(n, "type"), "image") {
			return []attrRef{{"src", false}}
		}
	case atom.Link:
		rel := " " + strings.ToLower(attr(n, "rel")) + " "
		if strings.Contains(rel, " stylesheet ") || strings.Contains(rel, "icon") {
			return []attrRef{{"href", false}}
		}
	case atom.Image:
		return []attrRef{{"href", false}, {"xlink:href", false}}
	}
	return nil
}

func (m *mirror) refs(base *url.URL, n *xhtml.Node, a attrRef) []string {
	v := attr(n, a.key)
	if v == "" {
		return nil
	}
	if !a.srcset {
		if u := resolve(base, v); u != "" {
			return []string{u}
		}
		return nil
	}
	var out []string
	for _, part := range strings.Split(v, ",") {
		if f := strings.Fields(part); len(f) > 0 {
			if u := resolve(base, f[0]); u != "" {
				out = append(out, u)
			}
		}
	}
	return out
}

func resolve(base *url.URL, ref string) string {
	ref = strings.TrimSpace(html.UnescapeString(ref))
	if ref == "" || strings.HasPrefix(ref, "#") {
		return ""
	}
	low := strings.ToLower(ref)
	if strings.HasPrefix(low, "data:") || strings.HasPrefix(low, "javascript:") || strings.HasPrefix(low, "blob:") || strings.HasPrefix(low, "about:") {
		return ""
	}
	u, err := base.Parse(ref)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	u.Fragment = ""
	return u.String()
}

func setAttr(n *xhtml.Node, key, val string) {
	for i := range n.Attr {
		if n.Attr[i].Key == key {
			n.Attr[i].Val = val
			return
		}
	}
	n.Attr = append(n.Attr, xhtml.Attribute{Key: key, Val: val})
}

func delAttr(n *xhtml.Node, keys ...string) {
	out := n.Attr[:0]
	for _, a := range n.Attr {
		drop := false
		for _, k := range keys {
			if a.Key == k {
				drop = true
			}
		}
		if !drop {
			out = append(out, a)
		}
	}
	n.Attr = out
}

// asset: the link to use for an asset from a page saved as file.
func (m *mirror) asset(u, fromFile string) string {
	m.mu.Lock()
	f := m.files[u]
	m.mu.Unlock()
	if f == "" {
		return u // not saved: keep the web address
	}
	return relLink(fromFile, f, "")
}

func (m *mirror) rewrite(root *xhtml.Node, base *url.URL, file string) {
	m.fixOnce.Do(m.fixStyleSheets)
	var drop []*xhtml.Node
	walk(root, func(n *xhtml.Node) bool {
		if n.Type != xhtml.ElementNode {
			return true
		}
		switch n.DataAtom {
		case atom.Script, atom.Base:
			drop = append(drop, n)
			return false
		case atom.Meta:
			if strings.EqualFold(attr(n, "http-equiv"), "refresh") || strings.EqualFold(attr(n, "http-equiv"), "content-security-policy") {
				drop = append(drop, n)
				return false
			}
		case atom.Link:
			rel := strings.ToLower(attr(n, "rel"))
			if strings.Contains(rel, "preload") || strings.Contains(rel, "modulepreload") || strings.Contains(rel, "prefetch") || strings.Contains(rel, "preconnect") || strings.Contains(rel, "dns-prefetch") || strings.Contains(rel, "manifest") {
				drop = append(drop, n)
				return false
			}
		case atom.A, atom.Area:
			if h := attr(n, "href"); h != "" && !strings.HasPrefix(h, "#") {
				if u, err := base.Parse(strings.TrimSpace(h)); err == nil && (u.Scheme == "http" || u.Scheme == "https") {
					frag := u.Fragment
					if f, ok := m.pages[pageKey(u.String())]; ok {
						setAttr(n, "href", relLink(file, f, frag))
					} else {
						setAttr(n, "href", u.String())
					}
				}
			}
		case atom.Form:
			if a := attr(n, "action"); a != "" {
				if u, err := base.Parse(a); err == nil {
					setAttr(n, "action", u.String())
				}
			}
		case atom.Iframe:
			if s := attr(n, "src"); s != "" {
				if u, err := base.Parse(s); err == nil {
					setAttr(n, "src", u.String())
				}
			}
		case atom.Style:
			if n.FirstChild != nil && n.FirstChild.Type == xhtml.TextNode {
				n.FirstChild.Data = m.rewriteCSS(n.FirstChild.Data, base, file)
			}
		}
		for _, a := range assetAttrs(n) {
			v := attr(n, a.key)
			if v == "" {
				continue
			}
			if !a.srcset {
				if u := resolve(base, v); u != "" {
					setAttr(n, a.key, m.asset(u, file))
				}
				continue
			}
			if best := resolve(base, bestSrc(v)); best != "" {
				if local := m.asset(best, file); local != best {
					if n.DataAtom == atom.Img {
						setAttr(n, "src", local)
						delAttr(n, a.key, "sizes")
					} else {
						setAttr(n, a.key, local)
					}
					continue
				}
			}
			parts := strings.Split(v, ",")
			for i, part := range parts {
				f := strings.Fields(part)
				if len(f) == 0 {
					continue
				}
				if u := resolve(base, f[0]); u != "" {
					f[0] = m.asset(u, file)
				}
				parts[i] = strings.Join(f, " ")
			}
			setAttr(n, a.key, strings.Join(parts, ", "))
		}
		// Lazy pictures: show the real picture without the page's script.
		if n.DataAtom == atom.Img {
			if ds := attr(n, "data-src"); ds != "" && (attr(n, "src") == "" || strings.HasPrefix(attr(n, "src"), "data:")) {
				setAttr(n, "src", ds)
			}
			if ds := attr(n, "data-srcset"); ds != "" && attr(n, "srcset") == "" {
				setAttr(n, "srcset", ds)
			}
			delAttr(n, "loading")
		}
		if s := attr(n, "style"); s != "" {
			setAttr(n, "style", m.rewriteCSS(s, base, file))
		}
		delAttr(n, "integrity", "crossorigin", "nonce")
		return true
	})
	for _, n := range drop {
		if n.Parent != nil {
			n.Parent.RemoveChild(n)
		}
	}
}

var cssURL = regexp.MustCompile(`url\(\s*(?:"([^"]*)"|'([^']*)'|([^)'"\s]*))\s*\)|@import\s+(?:"([^"]*)"|'([^']*)')`)

// cssURLs: the links inside CSS text.
func cssURLs(css string) []string {
	var out []string
	for _, m := range cssURL.FindAllStringSubmatch(css, -1) {
		for _, g := range m[1:] {
			if g != "" {
				out = append(out, g)
				break
			}
		}
	}
	return out
}

func (m *mirror) rewriteCSS(css string, base *url.URL, file string) string {
	return cssURL.ReplaceAllStringFunc(css, func(s string) string {
		sub := cssURL.FindStringSubmatch(s)
		ref := ""
		for _, g := range sub[1:] {
			if g != "" {
				ref = g
				break
			}
		}
		u := resolve(base, ref)
		if u == "" {
			return s
		}
		to := m.asset(u, file)
		if strings.HasPrefix(s, "@import") {
			return `@import "` + to + `"`
		}
		return `url("` + to + `")`
	})
}

// ---------- file names ----------

var unsafeSeg = regexp.MustCompile(`[<>:"\\|?*\x00-\x1f%]`)

func segName(s string) string {
	if d, err := url.PathUnescape(s); err == nil {
		s = d
	}
	s = unsafeSeg.ReplaceAllString(s, "_")
	s = strings.TrimRight(s, ". ")
	if r := []rune(s); len(r) > 80 {
		ext := path.Ext(s)
		if len(ext) > 10 {
			ext = ""
		}
		s = string(r[:80-len([]rune(ext))]) + ext
	}
	switch strings.ToUpper(strings.SplitN(s, ".", 2)[0]) {
	case "CON", "PRN", "AUX", "NUL", "COM1", "COM2", "COM3", "COM4", "LPT1", "LPT2", "LPT3":
		s = "_" + s
	}
	if s == "" {
		s = "_"
	}
	return s
}

func shortHash(s string) string {
	h := sha1.Sum([]byte(s))
	return hex.EncodeToString(h[:4])
}

// localPath is where a page (page=true) or a file from u is saved, as a
// slash path under the copy's folder: <site>/<path>, pages ending in .html.
func localPath(u *url.URL, page bool) string {
	host := segName(strings.ReplaceAll(strings.ToLower(u.Host), ":", "_"))
	p := u.Path
	if p == "" || strings.HasSuffix(p, "/") {
		p += "index"
		if page {
			p += ".html"
		}
	}
	var segs []string
	for _, s := range strings.Split(strings.Trim(p, "/"), "/") {
		if s == "" || s == "." || s == ".." {
			continue
		}
		segs = append(segs, segName(s))
	}
	if len(segs) > 12 { // very deep paths: keep Windows paths short
		segs = append(segs[:11], shortHash(strings.Join(segs[11:], "/"))+path.Ext(segs[len(segs)-1]))
	}
	if len(segs) == 0 {
		segs = []string{"index"}
	}
	last := segs[len(segs)-1]
	ext := path.Ext(last)
	stem := strings.TrimSuffix(last, ext)
	if u.RawQuery != "" {
		stem += "_" + shortHash(u.RawQuery)
	}
	if page {
		if e := strings.ToLower(ext); e != ".html" && e != ".htm" {
			stem, ext = stem+ext, ".html"
		}
	}
	segs[len(segs)-1] = stem + ext
	return host + "/" + strings.Join(segs, "/")
}

func extFor(ct string, css bool) string {
	if css {
		return ".css"
	}
	switch ct {
	case "image/jpeg":
		return ".jpg"
	case "image/png":
		return ".png"
	case "image/gif":
		return ".gif"
	case "image/webp":
		return ".webp"
	case "image/svg+xml":
		return ".svg"
	case "image/avif":
		return ".avif"
	case "image/x-icon", "image/vnd.microsoft.icon":
		return ".ico"
	case "font/woff2":
		return ".woff2"
	case "font/woff":
		return ".woff"
	case "font/ttf":
		return ".ttf"
	}
	return ""
}

// relLink is a link from the saved file from to the saved file to (both
// slash paths under the copy's folder), escaped for use in HTML.
func relLink(from, to, frag string) string {
	fromDir := path.Dir(from)
	if from == "" {
		fromDir = "."
	}
	up := 0
	d := fromDir
	for d != "." && !strings.HasPrefix(to+"/", d+"/") {
		d = path.Dir(d)
		up++
	}
	rest := to
	if d != "." {
		rest = strings.TrimPrefix(to, d+"/")
	}
	r := strings.Repeat("../", up) + rest
	link := (&url.URL{Path: r}).EscapedPath()
	if !strings.HasPrefix(link, "../") {
		link = "./" + link
	}
	if frag != "" {
		link += "#" + url.PathEscape(frag)
	}
	return link
}
