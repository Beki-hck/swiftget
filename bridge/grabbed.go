package bridge

import (
	"context"
	"errors"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"swiftget/grab"
)

// Everything grabbed: site recipes (choices remembered per site), search
// across all saved grabs, and pages watched for changes.

type grabStores struct {
	once    sync.Once
	err     error
	lib     *grab.Library
	recipes *grab.Recipes
	changes *grab.Watcher
}

var (
	storesMu sync.Mutex
	stores   = map[*App]*grabStores{}
)

func (a *App) stores() (*grabStores, error) {
	storesMu.Lock()
	st := stores[a]
	if st == nil {
		st = &grabStores{}
		stores[a] = st
	}
	storesMu.Unlock()
	st.once.Do(func() {
		dir := filepath.Join(a.m.DataDir(), "grabbed")
		if st.lib, st.err = grab.OpenLibrary(dir); st.err != nil {
			return
		}
		if st.recipes, st.err = grab.OpenRecipes(dir); st.err != nil {
			return
		}
		st.changes, st.err = grab.OpenWatcher(dir, func(ctx context.Context, link string) (*grab.Page, error) {
			return a.reader(nil).Read(ctx, link)
		})
	})
	if st.err != nil {
		return nil, errors.New("SwiftGet could not open its list of grabbed pages: " + st.err.Error())
	}
	return st, nil
}

// ---------- site recipes ----------

func (a *App) recipeFor(host string) *grab.Recipe {
	st, err := a.stores()
	if err != nil {
		return nil
	}
	if r, ok := st.recipes.For(host); ok {
		return &r
	}
	return nil
}

// SaveRecipe remembers the choices for a site (used next time a page of it is grabbed).
func (a *App) SaveRecipe(r grab.Recipe) (grab.Recipe, error) {
	st, err := a.stores()
	if err != nil {
		return grab.Recipe{}, err
	}
	return st.recipes.Set(r)
}

// ForgetRecipe forgets the choices for a site.
func (a *App) ForgetRecipe(host string) error {
	st, err := a.stores()
	if err != nil {
		return err
	}
	return st.recipes.Forget(host)
}

// Recipes lists the sites with remembered choices.
func (a *App) Recipes() []grab.Recipe {
	st, err := a.stores()
	if err != nil {
		return []grab.Recipe{}
	}
	return st.recipes.List()
}

// ---------- search ----------

// remember keeps a saved grab's text for searching.
func (a *App) remember(p *grab.Page, folder string) {
	if st, err := a.stores(); err == nil {
		_, _ = st.lib.Add(p, folder, time.Now())
	}
}

// SearchGrabbed finds saved grabs with all the words (best first, 100 at most).
func (a *App) SearchGrabbed(q string) []grab.Hit {
	st, err := a.stores()
	if err != nil {
		return []grab.Hit{}
	}
	h := st.lib.Search(q, 100)
	if h == nil {
		h = []grab.Hit{}
	}
	return h
}

// GrabbedList lists every saved grab, newest first.
func (a *App) GrabbedList() []grab.Entry {
	st, err := a.stores()
	if err != nil {
		return []grab.Entry{}
	}
	l := st.lib.List()
	if l == nil {
		l = []grab.Entry{}
	}
	return l
}

// ForgetGrabbed takes a grab out of the search (its files stay).
func (a *App) ForgetGrabbed(id string) error {
	st, err := a.stores()
	if err != nil {
		return err
	}
	return st.lib.Forget(id)
}

// OpenedLinks lets the test harness see web pages the window asked to open.
var OpenedLinks func(link string)

// OpenWebPage opens a page in the normal web browser.
func (a *App) OpenWebPage(link string) error {
	u, err := url.Parse(strings.TrimSpace(link))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return errors.New("That is not a web page link.")
	}
	if OpenedLinks != nil {
		OpenedLinks(u.String())
		return nil
	}
	if a.ctx != nil {
		runtime.BrowserOpenURL(a.ctx, u.String())
	}
	return nil
}

// ---------- watched pages ----------

// WatchPage starts watching a grabbed page for changes (every = hours).
func (a *App) WatchPage(id string, every int) (grab.Watched, error) {
	s, err := a.session(id)
	if err != nil {
		return grab.Watched{}, err
	}
	if len(s.page.Pages) > 1 {
		return grab.Watched{}, errors.New("Watch one page at a time: grab the page again without Follow links.")
	}
	if s.fromBrowser && s.cookie != "" {
		// A logged-in page: SwiftGet itself cannot see it later.
		return grab.Watched{}, errors.New("This page needs you to be logged in, so SwiftGet cannot look at it by itself later.")
	}
	st, err := a.stores()
	if err != nil {
		return grab.Watched{}, err
	}
	return st.changes.Add(s.page, every)
}

// WatchedPages lists the watched pages (changed ones first).
func (a *App) WatchedPages() []grab.Watched {
	st, err := a.stores()
	if err != nil {
		return []grab.Watched{}
	}
	l := st.changes.List()
	if l == nil {
		l = []grab.Watched{}
	}
	return l
}

// WatchedUnseen counts watched pages that changed and were not looked at yet.
func (a *App) WatchedUnseen() int {
	st, err := a.stores()
	if err != nil {
		return 0
	}
	return st.changes.Unseen()
}

// CheckWatched looks at a watched page now.
func (a *App) CheckWatched(id string) (grab.Watched, error) {
	st, err := a.stores()
	if err != nil {
		return grab.Watched{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	return st.changes.Check(ctx, id)
}

// SeenWatched marks a page's change as looked at.
func (a *App) SeenWatched(id string) {
	if st, err := a.stores(); err == nil {
		st.changes.Seen(id)
	}
}

// StopWatching stops watching a page.
func (a *App) StopWatching(id string) {
	if st, err := a.stores(); err == nil {
		st.changes.Remove(id)
	}
}

// StartChangeWatch looks at due watched pages every minute (stop ends it).
func StartChangeWatch(a *App) (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		st, err := a.stores()
		if err != nil {
			return
		}
		st.changes.Run(ctx, time.Minute)
	}()
	return cancel
}

// SetWatchEvery changes how often a watched page is looked at (hours).
func (a *App) SetWatchEvery(id string, every int) error {
	st, err := a.stores()
	if err != nil {
		return err
	}
	return st.changes.SetEvery(id, every)
}
