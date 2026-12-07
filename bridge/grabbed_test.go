package bridge

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"swiftget/grab"
	"swiftget/internal/testpage"
)

// A saved grab can be searched; a watched page shows what changed; the
// choices remembered for a site come back with its next page.
func TestGrabbedSearchWatchRecipe(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !testpage.Serve(w, r) {
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	_, _ = http.Get(srv.URL + "/news-set?v=1")
	a, m := newTestApp(t)

	v, err := a.GrabPage(srv.URL + "/news")
	if err != nil {
		t.Fatal(err)
	}
	if v.Recipe != nil || v.Watched {
		t.Fatalf("fresh page: %+v %v", v.Recipe, v.Watched)
	}
	folder := filepath.Join(m.Settings().DownloadDir, "Grabbed", "News")
	r, err := a.SaveGrab(v.ID, grab.Choice{Folder: folder, Text: true, Formats: []string{"md"}})
	if err != nil || len(r.Saved) == 0 {
		t.Fatalf("save %v %+v", err, r)
	}
	h := a.SearchGrabbed("HARVEST march")
	if len(h) != 1 || h[0].Title != "Tea news" || !strings.Contains(h[0].Snippet, "harvest starts in March") {
		t.Fatalf("search %+v", h)
	}
	if len(a.SearchGrabbed("coffee")) != 0 || len(a.GrabbedList()) != 1 {
		t.Fatal("search found too much")
	}

	// Watch it; the page changes; "Look now" shows what is new.
	wd, err := a.WatchPage(v.ID, 24)
	if err != nil {
		t.Fatal(err)
	}
	if x, _ := a.CheckWatched(wd.ID); x.Unseen {
		t.Fatalf("no change yet: %+v", x)
	}
	_, _ = http.Get(srv.URL + "/news-set?v=2")
	x, err := a.CheckWatched(wd.ID)
	if err != nil || !x.Unseen || a.WatchedUnseen() != 1 {
		t.Fatalf("change not seen: %v %+v", err, x)
	}
	if strings.Join(x.New, "|") != "Green tea harvest starts in April.|New: white tea from Yunnan." || strings.Join(x.Gone, "|") != "Green tea harvest starts in March." {
		t.Fatalf("what changed: new %q gone %q", x.New, x.Gone)
	}
	a.SeenWatched(wd.ID)
	if a.WatchedUnseen() != 0 {
		t.Fatal("seen")
	}
	if err := a.SetWatchEvery(wd.ID, 3); err == nil {
		t.Fatal("3 hours is not a choice")
	}

	// Remember the choices for the site; the next page of it gets them.
	if _, err := a.SaveRecipe(grab.Recipe{Host: v.Host, Kinds: []string{"image"}, Text: true, Formats: []string{"md"}}); err != nil {
		t.Fatal(err)
	}
	v2, err := a.GrabPage(srv.URL + "/article")
	if err != nil {
		t.Fatal(err)
	}
	if v2.Recipe == nil || strings.Join(v2.Recipe.Formats, ",") != "md" {
		t.Fatalf("recipe not offered: %+v", v2.Recipe)
	}
	v3, _ := a.GrabPage(srv.URL + "/news")
	if !v3.Watched {
		t.Fatal("watched page not marked")
	}
	a.StopWatching(wd.ID)
	_ = a.ForgetRecipe(v.Host)
	if len(a.WatchedPages()) != 0 || len(a.Recipes()) != 0 {
		t.Fatal("not forgotten")
	}
}
