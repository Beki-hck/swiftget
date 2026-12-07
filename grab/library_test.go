package grab

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

func pageOf(url, title string, lines ...string) *Page {
	p := &Page{URL: url, Title: title, Host: "tea.test"}
	for _, l := range lines {
		p.Blocks = append(p.Blocks, Block{Kind: KindPara, Runs: []Run{{Text: l}}})
	}
	return p
}

func TestLibrarySearch(t *testing.T) {
	dir := t.TempDir()
	l, err := OpenLibrary(dir)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	a := pageOf("http://tea.test/green", "Green tea", "Green tea is steamed.", "Brew green tea at 80 degrees for two minutes.")
	a.Tables = []Table{{Caption: "Prices", Rows: [][]string{{"Sencha", "12 birr"}}}}
	if _, err := l.Add(a, `D:\G\Green`, now); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Add(pageOf("http://tea.test/black", "Black tea", "Black tea is oxidised. Brew it hot, at 95 degrees.", "Some drink black tea with milk; others drink black tea plain."), `D:\G\Black`, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	// every word must be there, any capitals, any order
	h := l.Search("DEGREES brew", 0)
	if len(h) != 2 {
		t.Fatalf("hits %+v", h)
	}
	h = l.Search("black tea", 0)
	if len(h) != 1 || h[0].Title != "Black tea" || h[0].Count < 4 {
		t.Fatalf("hits %+v", h)
	}
	if !strings.Contains(h[0].Snippet, "Black tea is oxidised") || len(h[0].Marks) == 0 {
		t.Fatalf("snippet %q %v", h[0].Snippet, h[0].Marks)
	}
	r := []rune(h[0].Snippet)
	if m := h[0].Marks[0]; strings.ToLower(string(r[m[0]:m[1]])) != "black" {
		t.Fatalf("mark points at %q", string(r[m[0]:m[1]]))
	}
	// table cells are searched too; title words rank first
	if h = l.Search("sencha", 0); len(h) != 1 || h[0].Title != "Green tea" {
		t.Fatalf("hits %+v", h)
	}
	if h = l.Search("tea", 0); len(h) != 2 {
		t.Fatalf("hits %+v", h)
	}
	if h = l.Search("coffee", 0); len(h) != 0 {
		t.Fatalf("hits %+v", h)
	}
	if h = l.Search("  ", 0); len(h) != 0 {
		t.Fatal("empty search must find nothing")
	}
	// kept across a restart; the same page into the same folder replaces it
	l2, _ := OpenLibrary(dir)
	if len(l2.List()) != 2 || l2.List()[0].Title != "Black tea" {
		t.Fatalf("list %+v", l2.List())
	}
	if _, err := l2.Add(pageOf("http://tea.test/green", "Green tea (new)", "Fresh words"), `d:\g\green`, now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if len(l2.List()) != 2 || len(l2.Search("steamed", 0)) != 0 || len(l2.Search("fresh", 0)) != 1 {
		t.Fatalf("replace failed %+v", l2.List())
	}
	if err := l2.Forget(l2.List()[0].ID); err != nil || len(l2.List()) != 1 {
		t.Fatal("forget failed")
	}
}

func TestSnippetLongText(t *testing.T) {
	text := strings.Repeat("filler words here ", 40) + "the Needle is here " + strings.Repeat("more filler ", 40)
	s, m := snippet(text, []string{"needle"})
	if !strings.HasPrefix(s, "…") || !strings.HasSuffix(s, "…") || len([]rune(s)) > 230 {
		t.Fatalf("snippet %q", s)
	}
	r := []rune(s)
	if len(m) != 1 || string(r[m[0][0]:m[0][1]]) != "Needle" {
		t.Fatalf("marks %v in %q", m, s)
	}
}

func TestWatcher(t *testing.T) {
	dir := t.TempDir()
	var mu sync.Mutex
	now := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	lines := []string{"Price: 10 birr", "Open daily", "Contact us"}
	fail := false
	read := func(ctx context.Context, link string) (*Page, error) {
		mu.Lock()
		defer mu.Unlock()
		if fail {
			return nil, errors.New("Could not reach the site.")
		}
		return pageOf(link, "Shop", lines...), nil
	}
	w, err := OpenWatcher(dir, read)
	if err != nil {
		t.Fatal(err)
	}
	w.Now = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	p, _ := read(context.Background(), "http://tea.test/shop")
	if _, err := w.Add(p, 5); err == nil {
		t.Fatal("5 hours is not a choice")
	}
	x, err := w.Add(p, 6)
	if err != nil {
		t.Fatal(err)
	}
	if len(w.Due()) != 0 {
		t.Fatal("just added: not due")
	}
	mu.Lock()
	now = now.Add(6 * time.Hour)
	mu.Unlock()
	if d := w.Due(); len(d) != 1 || d[0] != x.ID {
		t.Fatalf("due %v", d)
	}
	// no change (spaces do not count)
	mu.Lock()
	lines = []string{"Price:  10 birr ", "Open daily", "Contact us"}
	mu.Unlock()
	x, _ = w.Check(context.Background(), x.ID)
	if x.Unseen || !x.Changed.IsZero() || len(w.Due()) != 0 {
		t.Fatalf("no change expected: %+v", x)
	}
	// a change
	mu.Lock()
	lines = []string{"Price: 12 birr", "Open daily", "Contact us", "New: green tea"}
	mu.Unlock()
	x, _ = w.Check(context.Background(), x.ID)
	if !x.Unseen || strings.Join(x.New, "|") != "Price: 12 birr|New: green tea" || strings.Join(x.Gone, "|") != "Price: 10 birr" {
		t.Fatalf("change: %+v", x)
	}
	if w.Unseen() != 1 {
		t.Fatal("unseen count")
	}
	// a failed look is noted, the last change is kept
	mu.Lock()
	fail = true
	mu.Unlock()
	x, _ = w.Check(context.Background(), x.ID)
	if x.Error == "" || !x.Unseen || len(x.New) != 2 {
		t.Fatalf("after error: %+v", x)
	}
	// kept across a restart
	w2, _ := OpenWatcher(dir, read)
	if l := w2.List(); len(l) != 1 || !l[0].Unseen || l[0].Title != "Shop" {
		t.Fatalf("reopened %+v", l)
	}
	w2.Seen(x.ID)
	if w2.Unseen() != 0 {
		t.Fatal("seen")
	}
	// adding the same page again only changes how often
	if y, _ := w2.Add(p, 24); y.ID != x.ID || y.Every != 24 || len(w2.List()) != 1 {
		t.Fatalf("re-add %+v", y)
	}
	w2.Remove(x.ID)
	if len(w2.List()) != 0 {
		t.Fatal("remove")
	}
}

func TestDiffLines(t *testing.T) {
	a, g := diffLines("x\ny\ny\nz", "y\nz\nz\nw")
	if strings.Join(a, ",") != "z,w" || strings.Join(g, ",") != "x,y" {
		t.Fatalf("added %v gone %v", a, g)
	}
}

func TestRecipes(t *testing.T) {
	dir := t.TempDir()
	r, err := OpenRecipes(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := r.For("tea.test"); ok {
		t.Fatal("no recipe yet")
	}
	x, err := r.Set(Recipe{Host: "WWW.Tea.test", Kinds: []string{"image", "bogus", "image", "document"}, Formats: []string{"md", "exe"},
		TableFormats: []string{"csv"}, Text: true, HideSmall: true})
	if err != nil {
		t.Fatal(err)
	}
	if x.Host != "tea.test" || strings.Join(x.Kinds, ",") != "image,document" || strings.Join(x.Formats, ",") != "md" {
		t.Fatalf("cleaned %+v", x)
	}
	if _, err := r.Set(Recipe{Host: "a.test", Folder: "relative\\x"}); err == nil {
		t.Fatal("a relative folder must be refused")
	}
	r2, _ := OpenRecipes(dir)
	if y, ok := r2.For("www.tea.test"); !ok || !y.Text || !y.HideSmall {
		t.Fatalf("reopened %+v", y)
	}
	if len(r2.List()) != 1 {
		t.Fatal("list")
	}
	_ = r2.Forget("tea.test")
	if _, ok := r2.For("tea.test"); ok {
		t.Fatal("forget")
	}
}
