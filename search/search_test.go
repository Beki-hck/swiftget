package search

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"swiftget/internal/testpage"
	"swiftget/video"
)

func site(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !testpage.Serve(w, r) {
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

type fake struct {
	id, name string
	list     []Result
	err      error
	slow     time.Duration
}

func (f *fake) ID() string   { return f.id }
func (f *fake) Name() string { return f.name }
func (f *fake) Search(ctx context.Context, words, cat string) ([]Result, error) {
	select {
	case <-time.After(f.slow):
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return f.list, f.err
}

func TestRunMergesSameTorrentAndReportsProblems(t *testing.T) {
	mag := "magnet:?xt=urn:btih:ABCDEF0123&dn=x"
	a := &fake{id: "a", name: "A", list: []Result{{Kind: KindTorrent, Title: "Game", Link: mag, Seeds: 5}, {Title: "", Link: "x"}}}
	b := &fake{id: "b", name: "B", list: []Result{{Kind: KindTorrent, Title: "Game again", Link: strings.ToLower(mag), Seeds: 9}}}
	c := &fake{id: "c", name: "C", err: errors.New("site is down")}
	d := &fake{id: "d", name: "D", slow: time.Minute}
	r, err := Start("game", "all", []Source{a, b, c, d}, 300*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	r.Wait()
	st := r.State()
	if !st.Done || len(st.Waiting) != 0 {
		t.Fatalf("not done: %+v", st)
	}
	if len(st.Results) != 1 {
		t.Fatalf("want 1 merged result, got %+v", st.Results)
	}
	x := st.Results[0]
	if x.Seeds != 9 || x.From != "B" || len(x.Also) != 1 || x.Also[0] != "A" {
		t.Fatalf("merge kept the wrong one: %+v", x)
	}
	if len(st.Errors) != 2 {
		t.Fatalf("want 2 problems, got %+v", st.Errors)
	}
	for _, e := range st.Errors {
		if e.Source == "d" && e.Error != "It took too long to answer." {
			t.Fatalf("slow source: %q", e.Error)
		}
	}
	if _, err := Start("  ", "all", []Source{a}, time.Second); err == nil {
		t.Fatal("empty words accepted")
	}
	if _, err := Start("x", "all", nil, time.Second); err == nil {
		t.Fatal("no sources accepted")
	}
}

func TestHashOf(t *testing.T) {
	if h := HashOf("magnet:?dn=a&xt=urn:btih:ABC"); h != "abc" {
		t.Fatal(h)
	}
	if HashOf("https://x/a.torrent") != "" {
		t.Fatal("not a magnet")
	}
}

func TestArchive(t *testing.T) {
	srv := site(t)
	a := &Archive{Base: srv.URL + "/ia"}
	list, err := a.Search(context.Background(), `tea "film"`, "movies")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Title != "Tea Film (1950, public domain)" || list[0].Kind != KindTorrent {
		t.Fatalf("%+v", list)
	}
	x := list[0]
	if x.Link != srv.URL+"/ia/download/tea-film-1950/tea-film-1950_archive.torrent" || x.Uploader != "Tea Archive" || x.When != "1950-01-01" || x.Size != 6<<20 {
		t.Fatalf("%+v", x)
	}
	resp, err := http.Get(x.Link)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("torrent link: %v %v", err, resp)
	}
	resp.Body.Close()
	if l, _ := a.Search(context.Background(), "tea", "music"); len(l) != 1 || l[0].Title != "Old tea songs" {
		t.Fatalf("music: %+v", l)
	}
	if l, _ := a.Search(context.Background(), "tea", "books"); len(l) != 0 {
		t.Fatalf("books: %+v", l)
	}
}

func TestVideos(t *testing.T) {
	tools := video.Find()
	if tools.YtDlp == "" {
		t.Skip("yt-dlp not found")
	}
	srv := site(t)
	v := &Videos{Tools: tools, Target: func(w string) string { return srv.URL + "/vsearch.xml?q=" + strings.ReplaceAll(w, " ", "+") }}
	list, err := v.Search(context.Background(), "tea", "all")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 3 || list[0].Kind != KindVideo || !strings.HasSuffix(list[0].Link, "/video/Green-Tea.mpd") || list[0].Title != "Green tea" {
		t.Fatalf("%+v", list)
	}
	if l, _ := v.Search(context.Background(), "tea", "software"); len(l) != 0 {
		t.Fatal("YouTube asked for software")
	}
}

func TestParseFoundYouTube(t *testing.T) {
	// What yt-dlp prints for "ytsearch2:..." (cut down).
	out := `{"_type":"playlist","entries":[
	 {"ie_key":"Youtube","id":"abc","url":"https://www.youtube.com/watch?v=abc","title":"Tea","channel":"Tea TV","duration":61,"view_count":5,
	  "thumbnails":[{"url":"https://i/1.jpg","width":168},{"url":"https://i/2.jpg","width":336},{"url":"https://i/3.jpg","width":1280}]},
	 {"ie_key":"Youtube","id":"live1","url":"live1","title":"Live tea","live_status":"is_live"}]}`
	l, err := video.ParseFound([]byte(out))
	if err != nil {
		t.Fatal(err)
	}
	if len(l) != 2 || l[0].Thumb != "https://i/2.jpg" || l[0].Uploader != "Tea TV" || l[1].URL != "https://www.youtube.com/watch?v=live1" || !l[1].Live {
		t.Fatalf("%+v", l)
	}
}

func plugins(t *testing.T) *Plugins {
	py := Python()
	if py == "" {
		t.Skip("Python not found")
	}
	return &Plugins{Dir: filepath.Join(t.TempDir(), "search", "plugins"), Python: py}
}

func TestPlugins(t *testing.T) {
	srv := site(t)
	p := plugins(t)
	ctx := context.Background()
	if _, err := p.Add(ctx, srv.URL+"/plugins/broken.py"); err == nil || !strings.Contains(err.Error(), "no search plugin") {
		t.Fatalf("broken plugin: %v", err)
	}
	if _, err := p.Add(ctx, srv.URL+"/site/"); err == nil {
		t.Fatal("a web page was taken as a plugin")
	}
	info, err := p.Add(ctx, srv.URL+"/plugins/teatracker.py")
	if err != nil {
		t.Fatal(err)
	}
	if info.ID != "teatracker" || info.Name != "Tea Tracker" || info.Version != "1.0" || !info.Download || len(info.Cats) != 3 {
		t.Fatalf("%+v", info)
	}
	if l := p.List(ctx); len(l) != 1 || l[0].Name != "Tea Tracker" {
		t.Fatalf("list %+v", l)
	}
	if ents, _ := os.ReadDir(filepath.Dir(p.Dir)); len(ents) != 2 { // plugins + runner, no try- folder left
		t.Fatalf("left behind: %v", ents)
	}
	src := p.Source(info)
	list, err := src.Search(ctx, "tea", "games")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || HashOf(list[0].Link) == "" || list[0].Seeds != 42 || list[0].Peers != 3 || list[0].Size != int64(18.5*1024*1024) || list[0].When != "2023-11-14" {
		t.Fatalf("%+v", list)
	}
	if l, _ := src.Search(ctx, "film", "all"); len(l) != 1 || l[0].Title != "Tea Film 1080p" {
		t.Fatalf("film: %+v", l)
	}
	path, err := p.Download(ctx, "teatracker", list[1].Link)
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(path)
	if b, _ := os.ReadFile(path); len(b) == 0 || b[0] != 'd' {
		t.Fatalf("not a torrent file: %q", path)
	}
	if err := p.Remove("teatracker"); err != nil || len(p.List(ctx)) != 0 {
		t.Fatalf("remove: %v", err)
	}
}
