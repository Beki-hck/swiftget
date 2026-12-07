package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"swiftget/search"
	"swiftget/video"
)

// The in-app Search: one box that looks on YouTube, the Internet Archive and
// the search plugins the person added (qBittorrent's kind).

// For the tests: a fake Internet Archive and a fake video search.
var (
	SearchArchiveBase string
	SearchVideoTarget func(words string) string
)

type searchState struct {
	once    sync.Once
	plugins *search.Plugins
	mu      sync.Mutex
	off     map[string]bool
	runs    map[string]*search.Run
	next    int
}

var (
	searchMu  sync.Mutex
	searchFor = map[*App]*searchState{}
)

func (a *App) searchState() *searchState {
	searchMu.Lock()
	s := searchFor[a]
	if s == nil {
		s = &searchState{off: map[string]bool{}, runs: map[string]*search.Run{}}
		searchFor[a] = s
	}
	searchMu.Unlock()
	s.once.Do(func() {
		s.plugins = &search.Plugins{Dir: filepath.Join(a.m.DataDir(), "search", "plugins"), Python: search.Python()}
		if b, err := os.ReadFile(a.placesFile()); err == nil {
			var f struct {
				Off map[string]bool `json:"off"`
			}
			if json.Unmarshal(b, &f) == nil && f.Off != nil {
				s.off = f.Off
			}
		}
	})
	return s
}

func (a *App) placesFile() string { return filepath.Join(a.m.DataDir(), "search", "places.json") }

// Place is one place to search, for the "Places to search" list.
type Place struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	About   string   `json:"about"`
	Plugin  bool     `json:"plugin"`
	On      bool     `json:"on"`
	Version string   `json:"version"`
	Cats    []string `json:"cats"`
}

// Places is what the Search box shows about where it looks.
type Places struct {
	Places []Place `json:"places"`
	Python string  `json:"python"` // python.exe ("" = not found: plugins cannot run)
}

func (a *App) builtins() []search.Source {
	return []search.Source{
		&search.Videos{Tools: video.Find(), Target: SearchVideoTarget},
		&search.Archive{Base: SearchArchiveBase},
	}
}

// SearchPlaces lists the places to search and whether each is on.
func (a *App) SearchPlaces() Places {
	s := a.searchState()
	s.mu.Lock()
	off := map[string]bool{}
	for k, v := range s.off {
		off[k] = v
	}
	s.mu.Unlock()
	out := Places{Python: s.plugins.Python, Places: []Place{
		{ID: "youtube", Name: "YouTube", About: "Videos (opens the video box)", On: !off["youtube"], Cats: []string{}},
		{ID: "archive", Name: "Internet Archive", About: "Free films, music, books and old software, shared legally", On: !off["archive"], Cats: []string{}},
	}}
	for _, p := range s.plugins.List(context.Background()) {
		about := "Search plugin"
		if p.URL != "" {
			about = "Search plugin for " + hostOf(p.URL)
		}
		out.Places = append(out.Places, Place{ID: "plugin:" + p.ID, Name: p.Name, About: about, Plugin: true,
			On: !off["plugin:"+p.ID], Version: p.Version, Cats: p.Cats})
	}
	return out
}

func hostOf(l string) string {
	l = strings.TrimPrefix(strings.TrimPrefix(l, "https://"), "http://")
	if i := strings.IndexAny(l, "/?#"); i >= 0 {
		l = l[:i]
	}
	return strings.TrimPrefix(l, "www.")
}

// SetPlaceOn switches a place to search on or off (kept for next time).
func (a *App) SetPlaceOn(id string, on bool) error {
	s := a.searchState()
	s.mu.Lock()
	if on {
		delete(s.off, id)
	} else {
		s.off[id] = true
	}
	b, _ := json.MarshalIndent(map[string]any{"off": s.off}, "", "  ")
	s.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(a.placesFile()), 0o755); err != nil {
		return err
	}
	return os.WriteFile(a.placesFile(), b, 0o644)
}

// AddSearchPlugin adds a plugin from a web link to a .py file or a file on this computer.
func (a *App) AddSearchPlugin(from string) (Place, error) {
	s := a.searchState()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	p, err := s.plugins.Add(ctx, from)
	if err != nil {
		return Place{}, err
	}
	return Place{ID: "plugin:" + p.ID, Name: p.Name, Plugin: true, On: true, Version: p.Version, Cats: p.Cats}, nil
}

// PickSearchPlugin opens Windows' file picker for a plugin (.py). "" = cancelled.
func (a *App) PickSearchPlugin() (Place, error) {
	if a.ctx == nil {
		return Place{}, nil
	}
	p, err := runtime.OpenFileDialog(a.ctx, runtime.OpenDialogOptions{
		Title:   "Add a search plugin",
		Filters: []runtime.FileFilter{{DisplayName: "Search plugins (*.py)", Pattern: "*.py"}},
	})
	if err != nil || p == "" {
		return Place{}, nil
	}
	return a.AddSearchPlugin(p)
}

// RemoveSearchPlugin deletes a plugin.
func (a *App) RemoveSearchPlugin(id string) error {
	s := a.searchState()
	return s.plugins.Remove(strings.TrimPrefix(id, "plugin:"))
}

// StartSearch starts looking in every place that is on; returns the search's id.
func (a *App) StartSearch(words, cat string) (string, error) {
	s := a.searchState()
	s.mu.Lock()
	off := s.off
	s.mu.Unlock()
	var srcs []search.Source
	for _, b := range a.builtins() {
		if !off[b.ID()] {
			srcs = append(srcs, b)
		}
	}
	for _, p := range s.plugins.List(context.Background()) {
		if !off["plugin:"+p.ID] {
			srcs = append(srcs, s.plugins.Source(p))
		}
	}
	r, err := search.Start(words, cat, srcs, 60*time.Second)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, old := range s.runs { // only the newest search is kept
		old.Stop()
		delete(s.runs, id)
	}
	s.next++
	id := "s" + itoa(s.next)
	s.runs[id] = r
	return id, nil
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func (a *App) run(id string) (*search.Run, error) {
	s := a.searchState()
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.runs[id]
	if r == nil {
		return nil, errors.New("This search is over. Search again.")
	}
	return r, nil
}

// SearchStatus gives what a search found so far.
func (a *App) SearchStatus(id string) (search.State, error) {
	r, err := a.run(id)
	if err != nil {
		return search.State{}, err
	}
	return r.State(), nil
}

// StopSearch stops a search (what was found stays).
func (a *App) StopSearch(id string) {
	if r, err := a.run(id); err == nil {
		r.Stop()
	}
}

// SearchPick turns a result into a link the window can open: a video page
// (video box), a magnet or .torrent link, or "saved:<hash>" when a plugin
// first had to fetch the .torrent file (torrent box).
func (a *App) SearchPick(id string, i int) (string, error) {
	r, err := a.run(id)
	if err != nil {
		return "", err
	}
	x, ok := r.Result(i)
	if !ok {
		return "", errors.New("That result is not there any more. Search again.")
	}
	if x.Kind == search.KindVideo || isTorrentLink(x.Link) {
		return x.Link, nil
	}
	c, err := a.torrents()
	if err != nil {
		return "", err
	}
	var data []byte
	pid, isPlugin := strings.CutPrefix(x.Source, "plugin:")
	s := a.searchState()
	if info, ok := s.plugins.Info(pid); isPlugin && ok && info.Download {
		path, err := s.plugins.Download(context.Background(), pid, x.Link)
		if err != nil {
			return "", err
		}
		if strings.HasPrefix(strings.ToLower(path), "magnet:") {
			return path, nil
		}
		data, err = os.ReadFile(path)
		_ = os.Remove(path)
		if err != nil {
			return "", errors.New("The plugin's torrent file could not be read.")
		}
	} else if data, err = fetchTorrent(x.Link, ""); err != nil {
		return "", err
	}
	m, err := c.LookFile(data)
	if err != nil {
		return "", err
	}
	return "saved:" + m.InfoHash, nil
}
