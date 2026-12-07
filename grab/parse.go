package grab

import (
	"io"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"swiftget/engine"
)

// Parse reads a page's HTML. pageURL is where it came from (relative links
// are taken from it).
func Parse(pageURL string, r io.Reader) (*Page, error) {
	base, err := url.Parse(pageURL)
	if err != nil {
		return nil, err
	}
	// Scripting off: <noscript> contents (often the real pictures of
	// lazy-loading pages) are read as normal HTML.
	doc, err := html.ParseWithOptions(r, html.ParseOptionEnableScripting(false))
	if err != nil {
		return nil, err
	}
	p := &Page{URL: pageURL, Host: strings.TrimPrefix(base.Hostname(), "www.")}
	ps := &parser{page: p, base: base, seen: map[string]int{}}
	if b := find(doc, atom.Base); b != nil {
		if u, err := base.Parse(attr(b, "href")); err == nil {
			ps.base = u
		}
	}

	root := ps.contentRoot(doc)
	ps.root = root
	ps.collectItems(doc)
	ps.collectTables(doc)

	// Main text. The page's main heading may sit outside the part with the
	// text (above it, in a header): bring it along.
	if h1 := find(doc, atom.H1); h1 != nil && !inside(h1, root) && !ps.skip(h1) {
		if t := ps.inline(h1, style{}, nil); len(t) > 0 {
			p.Blocks = append(p.Blocks, Block{Kind: KindHeading, Level: 1, Runs: t})
		}
	}
	ps.blocks(root, 0, false)
	ps.tidy()

	p.Title = pageTitle(doc, p.Blocks)
	words, scripts := 0, 0
	for _, b := range p.Blocks {
		words += len(strings.Fields(b.PlainText()))
	}
	walk(doc, func(n *html.Node) bool {
		if n.DataAtom == atom.Script {
			scripts++
		}
		return true
	})
	p.Words = words
	p.Thin = words < 60 && scripts >= 3
	p.markHostsAndSets()
	return p, nil
}

type parser struct {
	page    *Page
	base    *url.URL
	root    *html.Node
	seen    map[string]int // item URL -> index in page.Items
	list    int            // lists numbered so far
	tableOf map[*html.Node]int
}

// ---------- small helpers ----------

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func walk(n *html.Node, fn func(*html.Node) bool) {
	if !fn(n) {
		return
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		walk(c, fn)
	}
}

func find(n *html.Node, a atom.Atom) *html.Node {
	var out *html.Node
	walk(n, func(x *html.Node) bool {
		if out != nil {
			return false
		}
		if x.Type == html.ElementNode && x.DataAtom == a {
			out = x
			return false
		}
		return true
	})
	return out
}

func inside(n, root *html.Node) bool {
	for x := n; x != nil; x = x.Parent {
		if x == root {
			return true
		}
	}
	return false
}

var spaces = regexp.MustCompile(`\s+`)

func squash(s string) string { return spaces.ReplaceAllString(s, " ") }

// textOf is all the text inside n, squashed.
func textOf(n *html.Node) string {
	var b strings.Builder
	walk(n, func(x *html.Node) bool {
		if x.Type == html.ElementNode && (x.DataAtom == atom.Script || x.DataAtom == atom.Style || x.DataAtom == atom.Template) {
			return false
		}
		if x.Type == html.TextNode {
			b.WriteString(x.Data)
			b.WriteByte(' ')
		}
		return true
	})
	return strings.TrimSpace(squash(b.String()))
}

// abs makes a link absolute. "" for links that are not web addresses.
func (ps *parser) abs(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.HasPrefix(raw, "#") {
		return ""
	}
	u, err := ps.base.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ""
	}
	if !IsFileHost(u.String()) { // file hosts like FuckingFast put the file name after the #
		u.Fragment = ""
	}
	return u.String()
}

// boilerplate names menus, footers, ads and the like by their class or id.
var boilerplate = regexp.MustCompile(`(?i)(^|[-_\s])(nav|navbar|navigation|menu|menubar|footer|sidebar|side-bar|widget|comment|comments|share|sharing|social|cookie|cookies|consent|gdpr|banner|advert|advertisement|ads|ad|sponsor|sponsored|promo|related|breadcrumb|breadcrumbs|newsletter|subscribe|popup|modal|skip-link|toolbar)([-_\s]|$)`)

// skip reports parts that are never main text.
func (ps *parser) skip(n *html.Node) bool {
	if n.Type != html.ElementNode {
		return false
	}
	switch n.DataAtom {
	case atom.Script, atom.Style, atom.Noscript, atom.Template, atom.Svg, atom.Iframe, atom.Form, atom.Button,
		atom.Input, atom.Select, atom.Textarea, atom.Nav, atom.Aside, atom.Head, atom.Object, atom.Embed, atom.Canvas, atom.Dialog:
		return true
	case atom.Header, atom.Footer:
		// Page-wide header and footer; an article's own header (with its title) stays.
		if ps.root == nil || !inside(n, ps.root) || n == ps.root {
			return true
		}
		return n.DataAtom == atom.Footer
	}
	if _, hidden := attrOK(n, "hidden"); hidden || attr(n, "aria-hidden") == "true" {
		return true
	}
	st := strings.ReplaceAll(strings.ToLower(attr(n, "style")), " ", "")
	if strings.Contains(st, "display:none") || strings.Contains(st, "visibility:hidden") {
		return true
	}
	switch attr(n, "role") {
	case "navigation", "banner", "contentinfo", "complementary", "dialog", "search":
		return true
	}
	if n == ps.root {
		return false
	}
	return boilerplate.MatchString(attr(n, "class")) || boilerplate.MatchString(attr(n, "id"))
}

func attrOK(n *html.Node, key string) (string, bool) {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val, true
		}
	}
	return "", false
}

// ---------- where is the main text? ----------

// contentRoot finds the element that holds the main text: the place where
// most paragraph text sits (a light version of browser "reading view").
func (ps *parser) contentRoot(doc *html.Node) *html.Node {
	body := find(doc, atom.Body)
	if body == nil {
		body = doc
	}
	score := map[*html.Node]int{}
	var best *html.Node
	walk(body, func(n *html.Node) bool {
		if ps.skip(n) {
			return false
		}
		if n.Type == html.ElementNode && (n.DataAtom == atom.P || n.DataAtom == atom.Pre || n.DataAtom == atom.Blockquote) {
			l := len(textOf(n))
			if l < 25 {
				return false
			}
			if par := n.Parent; par != nil {
				score[par] += l
				if gp := par.Parent; gp != nil {
					score[gp] += l / 2
				}
			}
			return false
		}
		return true
	})
	for n, s := range score {
		if best == nil || s > score[best] {
			best = n
		}
	}
	if best == nil || score[best] < 200 {
		// Little running text: take the whole page (without menus and footers).
		if m := find(body, atom.Main); m != nil {
			return m
		}
		return body
	}
	// Prefer the whole article (it has the title and the pictures around the text).
	for x := best; x != nil && x != body; x = x.Parent {
		if x.Type == html.ElementNode && (x.DataAtom == atom.Article || x.DataAtom == atom.Main || attr(x, "role") == "main") {
			return x
		}
	}
	return best
}

// ---------- main text ----------

type style struct{ bold, italic, code bool }

func isInline(n *html.Node) bool {
	if n.Type == html.TextNode {
		return true
	}
	if n.Type != html.ElementNode {
		return false
	}
	switch n.DataAtom {
	case atom.A, atom.Abbr, atom.B, atom.Strong, atom.I, atom.Em, atom.U, atom.Code, atom.Span, atom.Small,
		atom.Sub, atom.Sup, atom.Mark, atom.Time, atom.Label, atom.Cite, atom.Q, atom.S, atom.Del, atom.Ins,
		atom.Kbd, atom.Br, atom.Font, atom.Var, atom.Samp, atom.Bdi, atom.Bdo, atom.Data, atom.Wbr:
		return true
	}
	return false
}

// inline turns the text inside n into runs. Pictures met on the way are put
// in *after, to follow the paragraph.
func (ps *parser) inline(n *html.Node, st style, after *[]Block) []Run {
	var kids []*html.Node
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		kids = append(kids, c)
	}
	return ps.inlineNodes(kids, st, after)
}

// inlineNodes is inline for a row of nodes.
func (ps *parser) inlineNodes(nodes []*html.Node, st style, after *[]Block) []Run {
	var runs []Run
	var href string
	var rec func(x *html.Node, st style)
	rec = func(x *html.Node, st style) {
		if x.Type == html.TextNode {
			t := squash(x.Data)
			if t != "" {
				runs = append(runs, Run{Text: t, Href: href, Bold: st.bold, Italic: st.italic, Code: st.code})
			}
			return
		}
		if x.Type != html.ElementNode || ps.skip(x) {
			return
		}
		switch x.DataAtom {
		case atom.Br:
			runs = append(runs, Run{Text: "\n"})
			return
		case atom.Img:
			if after != nil {
				if b, ok := ps.image(x); ok {
					*after = append(*after, b)
				}
			}
			return
		case atom.B, atom.Strong:
			st.bold = true
		case atom.I, atom.Em, atom.Cite:
			st.italic = true
		case atom.Code, atom.Kbd, atom.Samp:
			st.code = true
		case atom.Ul, atom.Ol, atom.Table, atom.Pre:
			return // handled as blocks by the caller
		}
		old := href
		if x.DataAtom == atom.A {
			if u := ps.abs(attr(x, "href")); u != "" {
				href = u
			}
		}
		for c := x.FirstChild; c != nil; c = c.NextSibling {
			rec(c, st)
		}
		href = old
	}
	for _, c := range nodes {
		rec(c, st)
	}
	return tidyRuns(runs)
}

// tidyRuns joins neighbours that look the same, fixes spaces and drops
// empty pieces.
func tidyRuns(in []Run) []Run {
	var out []Run
	for _, r := range in {
		if n := len(out); n > 0 && out[n-1].Href == r.Href && out[n-1].Bold == r.Bold && out[n-1].Italic == r.Italic && out[n-1].Code == r.Code {
			out[n-1].Text = joinText(out[n-1].Text, r.Text)
			continue
		}
		out = append(out, r)
	}
	// Trim the start and end of the paragraph, and spaces around line breaks.
	for len(out) > 0 && strings.TrimSpace(out[0].Text) == "" {
		out = out[1:]
	}
	for len(out) > 0 && strings.TrimSpace(out[len(out)-1].Text) == "" {
		out = out[:len(out)-1]
	}
	if len(out) == 0 {
		return nil
	}
	out[0].Text = strings.TrimLeft(out[0].Text, " ")
	out[len(out)-1].Text = strings.TrimRight(out[len(out)-1].Text, " ")
	for i := range out {
		out[i].Text = strings.ReplaceAll(strings.ReplaceAll(out[i].Text, " \n", "\n"), "\n ", "\n")
	}
	// Collapse double spaces between runs.
	for i := 1; i < len(out); i++ {
		if strings.HasSuffix(out[i-1].Text, " ") && strings.HasPrefix(out[i].Text, " ") {
			out[i].Text = strings.TrimLeft(out[i].Text, " ")
		}
	}
	return out
}

func joinText(a, b string) string {
	if strings.HasSuffix(a, " ") && strings.HasPrefix(b, " ") {
		return a + strings.TrimLeft(b, " ")
	}
	return a + b
}

func (ps *parser) addPara(kind string, runs []Run) {
	if len(runs) == 0 {
		return
	}
	ps.page.Blocks = append(ps.page.Blocks, Block{Kind: kind, Runs: runs})
}

// blocks turns the element n (and everything inside it) into blocks.
// depth is the list depth, quote is true inside a quotation.
func (ps *parser) blocks(n *html.Node, depth int, quote bool) {
	para := KindPara
	if quote {
		para = KindQuote
	}
	// Loose text and inline tags between block elements make a paragraph.
	var loose []*html.Node
	flush := func() {
		if len(loose) == 0 {
			return
		}
		var after []Block
		ps.addPara(para, ps.inlineNodes(loose, style{}, &after))
		ps.page.Blocks = append(ps.page.Blocks, after...)
		loose = nil
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if ps.skip(c) {
			continue
		}
		if c.Type == html.ElementNode && c.DataAtom == atom.Img {
			flush()
			if b, ok := ps.image(c); ok {
				ps.page.Blocks = append(ps.page.Blocks, b)
			}
			continue
		}
		if isInline(c) {
			// A link wrapping a picture is a picture, not text.
			if c.DataAtom == atom.A && find(c, atom.Img) != nil && textOf(c) == "" {
				flush()
				ps.blocks(c, depth, quote)
				continue
			}
			loose = append(loose, c)
			continue
		}
		if c.Type != html.ElementNode {
			continue
		}
		flush()
		switch c.DataAtom {
		case atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6:
			lvl, _ := strconv.Atoi(c.Data[1:])
			var after []Block
			if runs := ps.inline(c, style{}, &after); len(runs) > 0 {
				for i := range runs {
					runs[i].Bold = false // headings are bold anyway
				}
				ps.page.Blocks = append(ps.page.Blocks, Block{Kind: KindHeading, Level: lvl, Runs: runs})
			}
			ps.page.Blocks = append(ps.page.Blocks, after...)
		case atom.P:
			var after []Block
			ps.addPara(para, ps.inline(c, style{}, &after))
			ps.page.Blocks = append(ps.page.Blocks, after...)
			// Lists or tables wrongly put inside a paragraph still count.
			for x := c.FirstChild; x != nil; x = x.NextSibling {
				if x.Type == html.ElementNode && (x.DataAtom == atom.Ul || x.DataAtom == atom.Ol) {
					ps.list++
					ps.listItems(x, depth+1, x.DataAtom == atom.Ol, ps.list)
				}
			}
		case atom.Ul, atom.Ol:
			ps.list++
			ps.listItems(c, depth+1, c.DataAtom == atom.Ol, ps.list)
		case atom.Blockquote:
			ps.blocks(c, depth, true)
		case atom.Pre:
			t := preText(c)
			if strings.TrimSpace(t) != "" {
				ps.page.Blocks = append(ps.page.Blocks, Block{Kind: KindCode, Text: t})
			}
		case atom.Table:
			if i, ok := ps.tableOf[c]; ok {
				ps.page.Blocks = append(ps.page.Blocks, Block{Kind: KindTable, Table: i})
			} else {
				ps.blocks(c, depth, quote) // a table used for layout: read what is in it
			}
		case atom.Hr:
			ps.page.Blocks = append(ps.page.Blocks, Block{Kind: KindRule})
		case atom.Figcaption:
			cap := textOf(c)
			if k := len(ps.page.Blocks) - 1; k >= 0 && ps.page.Blocks[k].Kind == KindImage && ps.page.Blocks[k].Caption == "" {
				ps.page.Blocks[k].Caption = cap
			} else {
				ps.addPara(para, []Run{{Text: cap, Italic: true}})
			}
		case atom.Picture:
			if img := find(c, atom.Img); img != nil {
				if b, ok := ps.image(img); ok {
					ps.page.Blocks = append(ps.page.Blocks, b)
				}
			}
		case atom.Video, atom.Audio, atom.Source, atom.Track, atom.Map, atom.Area:
			// listed as items, not part of the document
		case atom.Dl:
			for x := c.FirstChild; x != nil; x = x.NextSibling {
				if x.Type == html.ElementNode && x.DataAtom == atom.Dt {
					runs := ps.inline(x, style{bold: true}, nil)
					ps.addPara(para, runs)
				} else if x.Type == html.ElementNode && x.DataAtom == atom.Dd {
					ps.blocks(x, depth, quote)
				}
			}
		default:
			ps.blocks(c, depth, quote)
		}
	}
	flush()
}

func (ps *parser) listItems(list *html.Node, depth int, ordered bool, id int) {
	for li := list.FirstChild; li != nil; li = li.NextSibling {
		if li.Type != html.ElementNode || ps.skip(li) {
			continue
		}
		if li.DataAtom != atom.Li {
			if li.DataAtom == atom.Ul || li.DataAtom == atom.Ol { // badly nested list
				ps.list++
				ps.listItems(li, depth+1, li.DataAtom == atom.Ol, ps.list)
			}
			continue
		}
		var after []Block
		runs := ps.inline(li, style{}, &after)
		// Paragraphs inside the item are part of it.
		if len(runs) == 0 {
			for x := li.FirstChild; x != nil; x = x.NextSibling {
				if x.Type == html.ElementNode && (x.DataAtom == atom.P || x.DataAtom == atom.Div || x.DataAtom == atom.Span) {
					runs = append(runs, ps.inline(x, style{}, &after)...)
					runs = append(runs, Run{Text: " "})
				}
			}
			runs = tidyRuns(runs)
		}
		if len(runs) > 0 {
			ps.page.Blocks = append(ps.page.Blocks, Block{Kind: KindItem, Level: depth, Ordered: ordered, List: id, Runs: runs})
		}
		ps.page.Blocks = append(ps.page.Blocks, after...)
		for x := li.FirstChild; x != nil; x = x.NextSibling {
			if x.Type != html.ElementNode || ps.skip(x) {
				continue
			}
			switch x.DataAtom {
			case atom.Ul, atom.Ol:
				ps.list++
				ps.listItems(x, depth+1, x.DataAtom == atom.Ol, ps.list)
			case atom.Pre:
				ps.page.Blocks = append(ps.page.Blocks, Block{Kind: KindCode, Text: preText(x)})
			case atom.Table:
				if i, ok := ps.tableOf[x]; ok {
					ps.page.Blocks = append(ps.page.Blocks, Block{Kind: KindTable, Table: i})
				}
			}
		}
	}
}

func preText(n *html.Node) string {
	var b strings.Builder
	walk(n, func(x *html.Node) bool {
		if x.Type == html.TextNode {
			b.WriteString(x.Data)
		}
		if x.Type == html.ElementNode && x.DataAtom == atom.Br {
			b.WriteByte('\n')
		}
		return true
	})
	return strings.Trim(strings.ReplaceAll(b.String(), "\r\n", "\n"), "\n")
}

// tidy removes repeats that pages often have (the same heading twice when the
// page title is also inside the article).
func (ps *parser) tidy() {
	bs := ps.page.Blocks
	var out []Block
	for i, b := range bs {
		if i > 0 && b.Kind == KindHeading && bs[i-1].Kind == KindHeading && b.PlainText() == bs[i-1].PlainText() {
			continue
		}
		if b.Kind == KindHeading && b.Level == 1 && i > 0 {
			dup := false
			for _, o := range out {
				if o.Kind == KindHeading && o.Level == 1 && o.PlainText() == b.PlainText() {
					dup = true
				}
			}
			if dup {
				continue
			}
		}
		out = append(out, b)
	}
	ps.page.Blocks = out
}

// ---------- pictures ----------

var srcsetPart = regexp.MustCompile(`^\s*(\S+)(?:\s+(\d+(?:\.\d+)?)([wx]))?\s*$`)

// bestSrc picks the largest picture from a srcset list.
func bestSrc(srcset string) string {
	best, bestN := "", -1.0
	for _, part := range strings.Split(srcset, ",") {
		m := srcsetPart.FindStringSubmatch(part)
		if m == nil {
			continue
		}
		n := 1.0
		if m[2] != "" {
			n, _ = strconv.ParseFloat(m[2], 64)
		}
		if n > bestN {
			best, bestN = m[1], n
		}
	}
	return best
}

// imgURLs gives the picture shown (small) and the best full-size one.
func (ps *parser) imgURLs(img *html.Node) (shown, full string) {
	for _, k := range []string{"src", "data-src", "data-original", "data-lazy-src", "data-url"} {
		if u := ps.abs(attr(img, k)); u != "" {
			shown = u
			if k == "src" && !strings.Contains(attr(img, "src"), "data:") {
				break
			}
		}
	}
	full = shown
	for _, k := range []string{"srcset", "data-srcset"} {
		if s := bestSrc(attr(img, k)); s != "" {
			if u := ps.abs(s); u != "" {
				full = u
				if shown == "" {
					shown = u
				}
			}
		}
	}
	if pic := img.Parent; pic != nil && pic.DataAtom == atom.Picture {
		for s := pic.FirstChild; s != nil; s = s.NextSibling {
			if s.DataAtom == atom.Source {
				if u := ps.abs(bestSrc(attr(s, "srcset"))); u != "" && full == shown {
					full = u
				}
			}
		}
	}
	// A small picture that links to a big one (a "thumbnail"): take the big one.
	for a := img.Parent; a != nil && a.DataAtom != atom.Body; a = a.Parent {
		if a.DataAtom == atom.A {
			if u := ps.abs(attr(a, "href")); u != "" && kindOf(u) == ItemImage {
				full = u
			}
			break
		}
	}
	return shown, full
}

func (ps *parser) image(img *html.Node) (Block, bool) {
	_, full := ps.imgURLs(img)
	if full == "" || smallImage(img, full) {
		return Block{}, false
	}
	return Block{Kind: KindImage, Src: full, Alt: strings.TrimSpace(squash(attr(img, "alt")))}, true
}

var iconName = regexp.MustCompile(`(?i)(icon|logo|sprite|avatar|emoji|pixel|spacer|badge|blank|loader|spinner|1x1|tracking)`)

// smallImage reports icons, logos and invisible tracking pictures.
func smallImage(img *html.Node, u string) bool {
	w, _ := strconv.Atoi(strings.TrimSuffix(attr(img, "width"), "px"))
	h, _ := strconv.Atoi(strings.TrimSuffix(attr(img, "height"), "px"))
	if (w > 0 && w <= 48) || (h > 0 && h <= 48) {
		return true
	}
	return iconName.MatchString(path.Base(urlPath(u))) || strings.HasSuffix(strings.ToLower(urlPath(u)), ".ico")
}

func urlPath(u string) string {
	p, err := url.Parse(u)
	if err != nil {
		return u
	}
	return p.Path
}

// ---------- items ----------

// kindOf sorts a link by its file type.
func kindOf(u string) string {
	p := strings.ToLower(urlPath(u))
	ext := path.Ext(p)
	if ext == "" {
		return ItemLink
	}
	switch engine.Category("x" + ext) {
	case "Pictures":
		return ItemImage
	case "Videos", "Music":
		return ItemVideo
	case "Documents":
		return ItemDocument
	case "Programs", "Compressed":
		return ItemFile
	}
	switch ext {
	case ".torrent", ".dmg", ".deb", ".rpm", ".pkg", ".jar", ".bin", ".m3u8", ".mpd", ".srt", ".vtt", ".ttf", ".otf", ".woff2":
		return ItemFile
	}
	return ItemLink
}

func nameOf(u string) string {
	p := urlPath(u)
	n, err := url.PathUnescape(path.Base(p))
	if err != nil {
		n = path.Base(p)
	}
	if n == "/" || n == "." || n == "" {
		pu, _ := url.Parse(u)
		if pu != nil {
			return pu.Hostname()
		}
		return u
	}
	return n
}

func (ps *parser) addItem(u, kind, text, thumb string, n *html.Node, small bool) {
	if u == "" {
		return
	}
	if strings.EqualFold(strings.TrimSuffix(u, "/"), strings.TrimSuffix(ps.pageNoFrag(), "/")) {
		return // a link to this same page
	}
	inContent := ps.root != nil && inside(n, ps.root)
	if i, ok := ps.seen[u]; ok {
		it := &ps.page.Items[i]
		if inContent {
			it.InContent = true
		}
		if it.Text == "" {
			it.Text = text
		}
		if it.Thumb == "" && thumb != u {
			it.Thumb = thumb
		}
		if !small {
			it.Small = false
		}
		return
	}
	pu, _ := url.Parse(u)
	host := ""
	if pu != nil {
		host = strings.TrimPrefix(pu.Hostname(), "www.")
	}
	if thumb == u {
		thumb = ""
	}
	ps.seen[u] = len(ps.page.Items)
	ps.page.Items = append(ps.page.Items, Item{
		URL: u, Kind: kind, Name: nameOf(u), Text: limit(text, 200), Thumb: thumb, Host: host,
		Same: sameSite(host, ps.page.Host), InContent: inContent, Small: small,
	})
}

func (ps *parser) pageNoFrag() string {
	u, err := url.Parse(ps.page.URL)
	if err != nil {
		return ps.page.URL
	}
	u.Fragment = ""
	return u.String()
}

// sameSite: example.com, www.example.com and img.example.com count as one site.
func sameSite(a, b string) bool {
	return a == b || strings.HasSuffix(a, "."+b) || strings.HasSuffix(b, "."+a) || siteOf(a) == siteOf(b)
}

func siteOf(h string) string {
	parts := strings.Split(h, ".")
	if len(parts) <= 2 {
		return h
	}
	// example.co.uk style names: keep three parts.
	if len(parts[len(parts)-2]) <= 3 && len(parts[len(parts)-1]) == 2 {
		return strings.Join(parts[len(parts)-3:], ".")
	}
	return strings.Join(parts[len(parts)-2:], ".")
}

func limit(s string, n int) string {
	s = strings.TrimSpace(s)
	if len([]rune(s)) <= n {
		return s
	}
	return string([]rune(s)[:n-1]) + "…"
}

func (ps *parser) collectItems(doc *html.Node) {
	walk(doc, func(n *html.Node) bool {
		if n.Type != html.ElementNode {
			return true
		}
		switch n.DataAtom {
		case atom.Script, atom.Style, atom.Template:
			return false
		case atom.Meta:
			if p := attr(n, "property"); p == "og:image" || p == "og:image:url" || attr(n, "name") == "twitter:image" {
				ps.addItem(ps.abs(attr(n, "content")), ItemImage, "Picture shown when the page is shared", "", n, false)
			}
			if p := attr(n, "property"); p == "og:video" || p == "og:video:url" {
				if u := ps.abs(attr(n, "content")); u != "" && kindOf(u) == ItemVideo {
					ps.addItem(u, ItemVideo, "", "", n, false)
				}
			}
		case atom.Img:
			shown, full := ps.imgURLs(n)
			ps.addItem(full, ItemImage, attr(n, "alt"), shown, n, smallImage(n, full))
		case atom.Video, atom.Audio:
			poster := ps.abs(attr(n, "poster"))
			if u := ps.abs(attr(n, "src")); u != "" {
				ps.addItem(u, ItemVideo, attr(n, "title"), poster, n, false)
			}
			for s := n.FirstChild; s != nil; s = s.NextSibling {
				if s.DataAtom == atom.Source {
					ps.addItem(ps.abs(attr(s, "src")), ItemVideo, attr(n, "title"), poster, n, false)
				}
			}
		case atom.Source:
			if p := n.Parent; p != nil && (p.DataAtom == atom.Video || p.DataAtom == atom.Audio) {
				return true // handled with its video
			}
		case atom.A, atom.Area:
			u := ps.abs(attr(n, "href"))
			if u == "" {
				return true
			}
			k := kindOf(u)
			text := textOf(n)
			if k == ItemImage {
				var thumb string
				if img := find(n, atom.Img); img != nil {
					thumb, _ = ps.imgURLs(img)
					if text == "" {
						text = attr(img, "alt")
					}
				}
				ps.addItem(u, k, text, thumb, n, false)
				return true
			}
			if _, dl := attrOK(n, "download"); dl && k == ItemLink {
				k = ItemFile
			}
			if text == "" {
				text = attr(n, "title")
			}
			ps.addItem(u, k, text, "", n, false)
		}
		return true
	})
}

// ---------- tables ----------

func (ps *parser) collectTables(doc *html.Node) {
	ps.tableOf = map[*html.Node]int{}
	walk(doc, func(n *html.Node) bool {
		if n.Type != html.ElementNode {
			return true
		}
		if n.DataAtom == atom.Script || n.DataAtom == atom.Style || n.DataAtom == atom.Template {
			return false
		}
		if n.DataAtom != atom.Table {
			return true
		}
		if t, ok := readTable(n); ok {
			ps.tableOf[n] = len(ps.page.Tables)
			ps.page.Tables = append(ps.page.Tables, t)
			return false
		}
		return true // a layout table: look inside for real ones
	})
}

// readTable reads a table of data. Tables used only to place things on the
// page (with tables inside, or a single cell) are not data.
func readTable(t *html.Node) (Table, bool) {
	var tab Table
	nested := false
	walk(t, func(n *html.Node) bool {
		if n != t && n.DataAtom == atom.Table {
			nested = true
			return false
		}
		return true
	})
	if nested {
		return tab, false
	}
	if c := find(t, atom.Caption); c != nil {
		tab.Caption = textOf(c)
	}
	cells := 0
	var rows []*html.Node
	walk(t, func(n *html.Node) bool {
		if n.DataAtom == atom.Tr {
			rows = append(rows, n)
			return false
		}
		return true
	})
	for i, tr := range rows {
		var row []string
		allTh := true
		for c := tr.FirstChild; c != nil; c = c.NextSibling {
			if c.Type != html.ElementNode || (c.DataAtom != atom.Td && c.DataAtom != atom.Th) {
				continue
			}
			if c.DataAtom != atom.Th {
				allTh = false
			}
			txt := cellText(c)
			row = append(row, txt)
			cells++
			// A cell that spans several columns fills them, so columns line up.
			if span, _ := strconv.Atoi(attr(c, "colspan")); span > 1 && span <= 50 {
				for k := 1; k < span; k++ {
					row = append(row, "")
				}
			}
		}
		if len(row) == 0 {
			continue
		}
		if i == 0 && (allTh || (tr.Parent != nil && tr.Parent.DataAtom == atom.Thead)) {
			tab.Header = true
		}
		tab.Rows = append(tab.Rows, row)
	}
	if len(tab.Rows) < 2 || cells < 4 {
		return tab, false
	}
	return tab, true
}

func cellText(c *html.Node) string {
	var b strings.Builder
	walk(c, func(x *html.Node) bool {
		if x.Type == html.ElementNode && (x.DataAtom == atom.Script || x.DataAtom == atom.Style) {
			return false
		}
		if x.Type == html.TextNode {
			b.WriteString(x.Data)
		}
		if x.Type == html.ElementNode && (x.DataAtom == atom.Br || x.DataAtom == atom.P || x.DataAtom == atom.Li) {
			b.WriteByte(' ')
		}
		return true
	})
	return strings.TrimSpace(squash(b.String()))
}

// ---------- title ----------

func pageTitle(doc *html.Node, blocks []Block) string {
	for _, b := range blocks {
		if b.Kind == KindHeading && b.Level == 1 {
			if t := strings.TrimSpace(b.PlainText()); t != "" {
				return limit(t, 150)
			}
		}
	}
	var og string
	walk(doc, func(n *html.Node) bool {
		if n.DataAtom == atom.Meta && attr(n, "property") == "og:title" && og == "" {
			og = attr(n, "content")
		}
		return true
	})
	if og = strings.TrimSpace(og); og != "" {
		return limit(og, 150)
	}
	if t := find(doc, atom.Title); t != nil {
		if s := textOf(t); s != "" {
			return limit(s, 150)
		}
	}
	return "Web page"
}

// SafeName makes text usable as a file or folder name on Windows.
func SafeName(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		switch r {
		case '<', '>', ':', '"', '/', '\\', '|', '?', '*':
			return ' '
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	s = strings.TrimSpace(squash(s))
	if r := []rune(s); len(r) > max {
		s = strings.TrimSpace(string(r[:max]))
	}
	s = strings.TrimRight(s, ". ")
	switch strings.ToUpper(strings.SplitN(s, ".", 2)[0]) {
	case "CON", "PRN", "AUX", "NUL", "COM1", "COM2", "COM3", "COM4", "LPT1", "LPT2", "LPT3":
		s = "_" + s
	}
	if s == "" {
		s = "page"
	}
	return s
}
