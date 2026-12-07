package grab

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"swiftget/internal/testpage"
)

func titles(p *Page) []string {
	var out []string
	for _, r := range p.Pages {
		out = append(out, strings.TrimSuffix(r.Title, " | Tea"))
	}
	return out
}

func follow(t *testing.T, srv string, opts FollowOptions) *Page {
	t.Helper()
	rd := &Reader{}
	start, err := rd.Read(context.Background(), srv+"/site/")
	if err != nil {
		t.Fatal(err)
	}
	p, err := Follow(context.Background(), rd, start, opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// "Follow links": the right pages for each depth, never another site, never
// a log-out link, the limit and "only under" kept, everything put together.
func TestFollowLinksDepthAndLimits(t *testing.T) {
	srv := site(t)
	testpage.ResetVisits()

	p := follow(t, srv.URL, FollowOptions{Depth: 1, MaxPages: 50})
	want := []string{"Tea Handbook", "Green tea", "Black tea", "Oolong", "Elsewhere"}
	if got := titles(p); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("depth 1 read %v, want %v", got, want)
	}
	if n := testpage.Visits()["/site/logout"]; n != 0 {
		t.Fatalf("the log-out link was visited %d times", n)
	}
	if got := titles(follow(t, srv.URL, FollowOptions{Depth: 2, MaxPages: 50})); len(got) != 7 || got[5] != "Matcha" || got[6] != "Assam" {
		t.Fatalf("depth 2 read %v", got)
	}
	under := UnderOf(srv.URL + "/site/")
	if under != srv.URL+"/site/" {
		t.Fatalf("UnderOf = %q", under)
	}
	p3 := follow(t, srv.URL, FollowOptions{Depth: 3, MaxPages: 50, Under: under})
	want3 := []string{"Tea Handbook", "Green tea", "Black tea", "Oolong", "Matcha", "Assam", "Deeper"}
	if got := titles(p3); strings.Join(got, ",") != strings.Join(want3, ",") {
		t.Fatalf("depth 3 under /site/ read %v, want %v", got, want3)
	}
	if n := testpage.Visits()["/other/page"]; n != 2 { // only the two runs without "under"
		t.Fatalf("/other/page read %d times, want 2", n)
	}
	if got := titles(follow(t, srv.URL, FollowOptions{Depth: 3, MaxPages: 3})); len(got) != 3 {
		t.Fatalf("with at most 3 pages it read %v", got)
	}
	if n := testpage.Visits()["/site/logout"]; n != 0 {
		t.Fatalf("the log-out link was visited %d times", n)
	}

	// Put together: each page's text in turn, the table found by its number,
	// each file once.
	var heads []string
	for _, b := range p3.Blocks {
		if b.Kind == KindHeading && b.Level == 1 {
			heads = append(heads, b.PlainText())
		}
		if b.Kind == KindTable && (b.Table < 0 || b.Table >= len(p3.Tables)) {
			t.Fatalf("a table block points to table %d of %d", b.Table, len(p3.Tables))
		}
	}
	if strings.Join(heads, ",") != "Tea Handbook,Green tea,Black tea,Oolong | Tea,Matcha,Assam,Deeper" { // Oolong: read without the hidden browser, so only its title
		t.Fatalf("headings in the text: %v", heads)
	}
	if len(p3.Tables) != 1 || p3.Tables[0].Caption != "Brewing" {
		t.Fatalf("tables = %+v", p3.Tables)
	}
	n := 0
	for _, it := range p3.Items {
		if strings.HasSuffix(it.URL, "green-guide.pdf") {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("the PDF is listed %d times", n)
	}
	if len(p3.Sources) != 7 || p3.Words < 100 {
		t.Fatalf("sources %d, words %d", len(p3.Sources), p3.Words)
	}
}

// Stopping keeps what was read so far; a page that cannot be read is
// mentioned, not fatal.
func TestFollowStopsAndReportsProblems(t *testing.T) {
	srv := site(t)
	rd := &Reader{}
	start, err := rd.Read(context.Background(), srv.URL+"/site/")
	if err != nil {
		t.Fatal(err)
	}
	start.Items = append(start.Items, Item{URL: srv.URL + "/site/missing-page", Kind: ItemLink, Host: start.Host, Same: true})
	p, err := Follow(context.Background(), rd, start, FollowOptions{Depth: 1, MaxPages: 50, Under: srv.URL + "/site/"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Problems) != 1 || !strings.Contains(p.Problems[0], "missing-page") || !strings.Contains(p.Problems[0], "not found") {
		t.Fatalf("problems = %v", p.Problems)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var calls int
	t0 := time.Now()
	p, err = Follow(ctx, rd, start, FollowOptions{Depth: 3, MaxPages: 50}, func(pr Progress) {
		calls++
		if pr.Read >= 2 {
			cancel()
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Pages) < 1 || len(p.Pages) > 5 || time.Since(t0) > 10*time.Second || calls == 0 {
		t.Fatalf("after stopping: %d pages, %v, %d progress calls", len(p.Pages), time.Since(t0), calls)
	}
}

// Pages built by scripts are read with a hidden Chrome or Edge.
func TestHiddenBrowserReadsScriptPages(t *testing.T) {
	if Browser() == "" {
		t.Skip("no Chrome or Edge on this computer")
	}
	srv := site(t)
	plain, err := (&Reader{}).Read(context.Background(), srv.URL+"/site/js")
	if err != nil {
		t.Fatal(err)
	}
	if !plain.Thin || plain.Rendered || strings.Contains(texts2(plain), "partly oxidised") {
		t.Fatalf("plain read: thin=%v rendered=%v", plain.Thin, plain.Rendered)
	}
	work := t.TempDir()
	p, err := (&Reader{Render: true, Work: work}).Read(context.Background(), srv.URL+"/site/js")
	if err != nil {
		t.Fatal(err)
	}
	if !p.Rendered || p.Thin || !strings.Contains(texts2(p), "Oolong is partly oxidised") || p.Title != "Oolong tea" {
		t.Fatalf("hidden browser read: rendered=%v thin=%v title=%q text=%q", p.Rendered, p.Thin, p.Title, texts2(p))
	}
	if left, _ := os.ReadDir(work); len(left) != 0 {
		t.Fatalf("the hidden browser left files behind: %v", left)
	}
	// A normal page is not opened in the browser (it would only be slower).
	n, _ := (&Reader{Render: true, Work: work}).Read(context.Background(), srv.URL+"/site/green")
	if n.Rendered {
		t.Fatal("a normal page was opened in the hidden browser")
	}
}

func texts2(p *Page) string {
	var b strings.Builder
	for _, x := range p.Blocks {
		b.WriteString(x.PlainText() + "\n")
	}
	return b.String()
}

// The offline copy: pages link to each other on disk, pictures, style sheets
// (and what they use) are saved next to them, scripts are gone, links to
// pages that were not copied still go to the web.
func TestOfflineCopy(t *testing.T) {
	srv := site(t)
	p := follow(t, srv.URL, FollowOptions{Depth: 2, MaxPages: 50, Under: srv.URL + "/site/"})
	dir := t.TempDir()
	start, probs, err := Offline(context.Background(), nil, p.Sources, dir, nil)
	if err != nil || len(probs) != 0 {
		t.Fatalf("err %v problems %v", err, probs)
	}
	if filepath.Base(start) != "Start here.html" {
		t.Fatalf("start = %s", start)
	}
	u, _ := url.Parse(srv.URL)
	host := strings.ReplaceAll(u.Host, ":", "_")
	read := func(rel string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(dir, host, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("missing %s: %v", rel, err)
		}
		return string(b)
	}
	idx := read("site/index.html")
	for _, want := range []string{`href="./green.html"`, `href="./black.html"`, `href="./js.html"`, `src="../img/200x100/tea-field.png"`,
		`href="./style.css"`, `href="../img/32x32/favicon.png"`, `url(&#34;../img/16x16/dot.png&#34;)`,
		`href="` + srv.URL + `/other/page"`, `href="https://elsewhere.example/tea"`, `href="` + srv.URL + `/site/logout"`} {
		if !strings.Contains(idx, want) {
			t.Errorf("index.html lacks %s", want)
		}
	}
	for _, bad := range []string{"<script", "integrity=", "crossorigin="} {
		if strings.Contains(idx, bad) {
			t.Errorf("index.html still has %s", bad)
		}
	}
	if s := read("site/black.html"); !strings.Contains(s, `href="./deep/assam.html#history"`) || !strings.Contains(s, `src="../img/300x150/black-leaves.jpg"`) {
		t.Errorf("black.html links: %s", s)
	}
	if s := read("site/deep/matcha.html"); !strings.Contains(s, `href="../../site/index.html"`) && !strings.Contains(s, `href="../index.html"`) {
		t.Errorf("matcha.html does not link back home: %s", s)
	}
	if s := read("site/deep/matcha.html"); !strings.Contains(s, `href="`+srv.URL+`/site/deep/deeper"`) {
		t.Errorf("matcha.html should link to the page that was not copied on the web")
	}
	if s := read("site/js.html"); !strings.Contains(s, "Loading") { // read without the hidden browser here
		t.Errorf("js.html: %s", s)
	}
	css := read("site/style.css")
	if !strings.Contains(css, `@import "./fonts.css"`) || !strings.Contains(css, `url("../img/10x10/paper.png")`) {
		t.Errorf("style.css not pointed to the saved files: %s", css)
	}
	if f := read("site/fonts.css"); !strings.Contains(f, `url("../img/12x12/leaf.png")`) {
		t.Errorf("fonts.css: %s", f)
	}
	for _, f := range []string{"img/12x12/leaf.png", "img/10x10/paper.png", "img/200x100/tea-field.png", "img/300x150/black-leaves.jpg"} {
		if st, err := os.Stat(filepath.Join(dir, host, filepath.FromSlash(f))); err != nil || st.Size() == 0 {
			t.Errorf("%s not saved", f)
		}
	}
	// Several sizes of one picture: only the biggest is saved and shown.
	if s := read("site/green.html"); !strings.Contains(s, `src="../img/400x200/matcha-l.jpg"`) || strings.Contains(s, "srcset") || strings.Contains(s, "sizes=") {
		t.Errorf("green.html picture sizes: %s", s)
	}
	for _, f := range []string{"img/100x50/matcha-s.jpg", "img/200x100/matcha-m.jpg"} {
		if _, err := os.Stat(filepath.Join(dir, host, filepath.FromSlash(f))); err == nil {
			t.Errorf("%s was saved although a bigger size was", f)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, host, "site", "app.js")); err == nil {
		t.Error("the script was saved")
	}
	sh, _ := os.ReadFile(start)
	if !regexp.MustCompile(`href="\./`+regexp.QuoteMeta(host)+`/site/index\.html"`).Match(sh) || !strings.Contains(string(sh), "Assam") {
		t.Errorf("Start here.html: %s", sh)
	}
}

// File names on disk stay safe and short for any link.
func TestOfflineFileNames(t *testing.T) {
	cases := map[string]string{
		"https://Ex.com/":                    "ex.com/index.html",
		"https://ex.com/a/b":                 "ex.com/a/b.html",
		"https://ex.com/a/b/":                "ex.com/a/b/index.html",
		"https://ex.com/page.php?id=3":       "ex.com/page_",
		"https://ex.com:8080/con":            "ex.com_8080/_con.html",
		"https://ex.com/we%20ird:na*me.html": "ex.com/we ird_na_me.html",
	}
	for in, want := range cases {
		u, _ := url.Parse(in)
		got := localPath(u, true)
		if !strings.HasPrefix(got, want) {
			t.Errorf("localPath(%s) = %s, want %s...", in, got, want)
		}
	}
	if got := relLink("a/b/c.html", "a/d/e.png", ""); got != "../d/e.png" {
		t.Errorf("relLink = %s", got)
	}
	if got := relLink("a/b.html", "a/x y.html", "top"); got != "./x%20y.html#top" {
		t.Errorf("relLink = %s", got)
	}
}

// Saving says how it goes, and Stop ends it quickly.
func TestSaveReportsProgressAndStops(t *testing.T) {
	srv := site(t)
	p, err := (&Reader{}).Read(context.Background(), srv.URL+"/site/gallery")
	if err != nil {
		t.Fatal(err)
	}
	var stages []SaveProgress
	var mu sync.Mutex
	r := Save(context.Background(), nil, p, Choice{Folder: t.TempDir(), Offline: true, OnProgress: func(s SaveProgress) {
		mu.Lock()
		stages = append(stages, s)
		mu.Unlock()
	}}, func(Item, string) error { return nil })
	if r.Start == "" || len(r.Problems) != 0 {
		t.Fatalf("start %q problems %v", r.Start, r.Problems)
	}
	last := stages[len(stages)-1]
	if last.Stage != "Offline copy" || last.Done != last.Total || last.Total < 41 {
		t.Fatalf("last progress %+v (of %d)", last, len(stages))
	}

	ctx, cancel := context.WithCancel(context.Background())
	t0 := time.Now()
	r = Save(ctx, nil, p, Choice{Folder: t.TempDir(), Offline: true, OnProgress: func(s SaveProgress) {
		if s.Done >= 4 {
			cancel()
		}
	}}, func(Item, string) error { return nil })
	if took := time.Since(t0); took > 3*time.Second {
		t.Fatalf("stopping took %v", took)
	}
	if r.Start == "" {
		t.Fatal("after Stop the pages saved so far should still open")
	}
}
