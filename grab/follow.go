package grab

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

// FollowOptions says how far "Follow links" goes.
type FollowOptions struct {
	Depth    int    `json:"depth"`    // 1 = the pages this page links to, 2 = and the pages they link to, up to 3
	MaxPages int    `json:"maxPages"` // stop after this many pages (1-200), the first page included
	Under    string `json:"under"`    // only pages whose link starts with this ("" = anywhere on the site)
}

// Most pages "Follow links" reads at once and in all.
const (
	MaxFollowPages = 200
	followWorkers  = 3
)

// Progress is how far "Follow links" has come.
type Progress struct {
	Read    int    `json:"read"`    // pages read so far (the first page included)
	Planned int    `json:"planned"` // pages found that will be read (read included)
	Current string `json:"current"` // the page being read now
	Failed  int    `json:"failed"`
}

// Links that change things on the site (log out, delete...): never followed.
var unsafeLink = regexp.MustCompile(`(?i)(log-?out|log-?off|sign-?out|sign-?off|unsubscribe|delete|remove|destroy|/cart|add-to-cart|checkout|action=edit|/edit$|/print/?$|/share)`)

// pageKey is a page's address without its #part, for "already read?".
func pageKey(u string) string {
	p, err := url.Parse(u)
	if err != nil {
		return u
	}
	p.Fragment = ""
	p.Host = strings.ToLower(p.Host)
	if p.Path == "" {
		p.Path = "/"
	}
	return p.String()
}

func hostOf(u string) string {
	p, err := url.Parse(u)
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(strings.ToLower(p.Hostname()), "www.")
}

// UnderOf is the suggested "only pages under" prefix for a page: its folder
// ("https://site/docs/guide/intro" -> "https://site/docs/guide/"), or "" when
// the page is at the top of the site.
func UnderOf(pageURL string) string {
	p, err := url.Parse(pageURL)
	if err != nil {
		return ""
	}
	dir := p.Path
	if i := strings.LastIndex(dir, "/"); i >= 0 {
		dir = dir[:i+1]
	}
	if dir == "" || dir == "/" {
		return ""
	}
	p.Path, p.RawPath, p.RawQuery, p.Fragment = dir, "", "", ""
	return p.String()
}

// Follow reads start's same-site links, and theirs, up to opts.Depth steps
// away and opts.MaxPages pages, and puts everything found together into one
// Page (the text of each page in turn, all items and tables). progress is
// called as it goes. Stopping (ctx cancelled) keeps what was read so far.
func Follow(ctx context.Context, rd *Reader, start *Page, opts FollowOptions, progress func(Progress)) (*Page, error) {
	if start == nil {
		return nil, errors.New("no page to start from")
	}
	if opts.Depth < 1 {
		opts.Depth = 1
	}
	if opts.Depth > 3 {
		opts.Depth = 3
	}
	if opts.MaxPages < 1 {
		opts.MaxPages = 20
	}
	if opts.MaxPages > MaxFollowPages {
		opts.MaxPages = MaxFollowPages
	}
	under := strings.TrimSpace(opts.Under)
	site := hostOf(start.URL)
	if progress == nil {
		progress = func(Progress) {}
	}

	type slot struct {
		url   string
		depth int
		page  *Page
	}
	seen := map[string]bool{pageKey(start.URL): true}
	slots := []*slot{{url: start.URL, page: start}}
	var mu sync.Mutex
	pr := Progress{Read: 1, Planned: 1}
	var problems []string

	// links of a page that may be followed, in page order.
	next := func(p *Page, depth int) []*slot {
		var out []*slot
		for _, it := range p.Items {
			if it.Kind != ItemLink || hostOf(it.URL) != site {
				continue
			}
			u, err := url.Parse(it.URL)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
				continue
			}
			k := pageKey(it.URL)
			if seen[k] || unsafeLink.MatchString(u.Path+"?"+u.RawQuery) || unsafeLink.MatchString(" "+it.Text) {
				continue
			}
			if under != "" && !strings.HasPrefix(strings.ToLower(k), strings.ToLower(under)) {
				continue
			}
			if len(slots)+len(out) >= opts.MaxPages {
				break
			}
			seen[k] = true
			out = append(out, &slot{url: k, depth: depth})
		}
		return out
	}

	level := next(start, 1)
	slots = append(slots, level...)
	pr.Planned = len(slots)
	progress(pr)
	for depth := 1; depth <= opts.Depth && len(level) > 0 && ctx.Err() == nil; depth++ {
		// Read this level, a few pages at a time.
		jobs := make(chan *slot)
		var wg sync.WaitGroup
		for w := 0; w < followWorkers; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for s := range jobs {
					mu.Lock()
					pr.Current = s.url
					progress(pr)
					mu.Unlock()
					pctx, cancel := context.WithTimeout(ctx, 90*time.Second)
					p, err := rd.Read(pctx, s.url)
					cancel()
					mu.Lock()
					if err != nil {
						if ctx.Err() == nil && !errors.Is(err, ErrNotPage) {
							pr.Failed++
							problems = append(problems, fmt.Sprintf("%s: %s", s.url, err.Error()))
						}
					} else {
						s.page = p
					}
					pr.Read++
					progress(pr)
					mu.Unlock()
				}
			}()
		}
		for _, s := range level {
			if ctx.Err() != nil {
				break
			}
			jobs <- s
		}
		close(jobs)
		wg.Wait()
		if depth == opts.Depth || ctx.Err() != nil {
			break
		}
		var more []*slot
		for _, s := range level {
			if s.page != nil {
				n := next(s.page, depth+1)
				more = append(more, n...)
				slots = append(slots, n...)
			}
		}
		level = more
		mu.Lock()
		pr.Planned = len(slots)
		progress(pr)
		mu.Unlock()
	}

	var pages []*Page
	for _, s := range slots {
		if s.page != nil {
			pages = append(pages, s.page)
		}
	}
	out := Merge(pages)
	out.Problems = append(out.Problems, problems...)
	pr.Current = ""
	progress(pr)
	return out, nil
}

// Merge puts several pages together: the text of each in turn (each new page
// starts with its title), every item once, every table.
func Merge(pages []*Page) *Page {
	if len(pages) == 0 {
		return &Page{Items: []Item{}, Tables: []Table{}, Blocks: []Block{}}
	}
	if len(pages) == 1 {
		return pages[0]
	}
	first := pages[0]
	out := &Page{URL: first.URL, Title: first.Title, Host: first.Host, Rendered: first.Rendered}
	seen := map[string]int{}
	for n, p := range pages {
		if n > 0 {
			out.Blocks = append(out.Blocks, Block{Kind: KindRule})
			if len(p.Blocks) == 0 || p.Blocks[0].Kind != KindHeading || p.Blocks[0].Level != 1 {
				out.Blocks = append(out.Blocks, Block{Kind: KindHeading, Level: 1, Runs: []Run{{Text: p.Title}}})
			}
		}
		off := len(out.Tables)
		for _, b := range p.Blocks {
			if b.Kind == KindTable {
				b.Table += off
			}
			out.Blocks = append(out.Blocks, b)
		}
		out.Tables = append(out.Tables, p.Tables...)
		for _, it := range p.Items {
			if i, ok := seen[it.URL]; ok {
				o := &out.Items[i]
				o.InContent = o.InContent || it.InContent
				o.Small = o.Small && it.Small
				if o.Text == "" {
					o.Text = it.Text
				}
				if o.Thumb == "" {
					o.Thumb = it.Thumb
				}
				continue
			}
			seen[it.URL] = len(out.Items)
			out.Items = append(out.Items, it)
		}
		out.Words += p.Words
		out.Pages = append(out.Pages, p.Pages...)
		out.Sources = append(out.Sources, p.Sources...)
		out.Problems = append(out.Problems, p.Problems...)
	}
	if out.Items == nil {
		out.Items = []Item{}
	}
	out.markHostsAndSets()
	if out.Tables == nil {
		out.Tables = []Table{}
	}
	return out
}
