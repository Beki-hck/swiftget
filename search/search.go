// Package search finds videos and torrents from inside SwiftGet: YouTube (via
// yt-dlp), the Internet Archive (free, legal films, music, books and software)
// and search plugins the person adds (the same Python plugins qBittorrent uses).
package search

import (
	"context"
	"errors"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

// Kinds of result.
const (
	KindVideo   = "video"   // a page yt-dlp can download (opens the video box)
	KindTorrent = "torrent" // a magnet link or a .torrent file (opens the torrent box)
)

// Categories a search can be narrowed to (the same words qBittorrent plugins use).
var Categories = []string{"all", "movies", "tv", "music", "games", "software", "books", "anime"}

// ValidCategory says whether c is one of Categories.
func ValidCategory(c string) bool {
	for _, x := range Categories {
		if x == c {
			return true
		}
	}
	return false
}

// Result is one thing a search found.
type Result struct {
	Source   string   `json:"source"`   // id of the source that found it
	From     string   `json:"from"`     // its name, for the window
	Kind     string   `json:"kind"`     // KindVideo or KindTorrent
	Title    string   `json:"title"`    //
	Link     string   `json:"link"`     // what is downloaded (video page, magnet, .torrent link, or a link the plugin turns into a .torrent)
	Page     string   `json:"page"`     // a page about it ("" = none)
	Size     int64    `json:"size"`     // bytes, -1 = not known
	Seeds    int      `json:"seeds"`    // people sharing all of it, -1 = not known
	Peers    int      `json:"peers"`    // people still downloading it, -1 = not known
	Duration float64  `json:"duration"` // seconds (videos)
	Uploader string   `json:"uploader"` //
	Views    int64    `json:"views"`    //
	When     string   `json:"when"`     // date it was put up (2024-05-01), "" = not known
	Thumb    string   `json:"thumb"`    // small picture (videos)
	Live     bool     `json:"live"`     // a live stream now
	Also     []string `json:"also"`     // other sources that found the same torrent
}

// Source is somewhere to search.
type Source interface {
	ID() string
	Name() string
	// Search finds things matching words; cat is one of Categories.
	Search(ctx context.Context, words, cat string) ([]Result, error)
}

// Limit is the most results kept from one source.
const Limit = 50

// HashOf gives the info hash of a magnet link in lower case ("" = not a magnet).
func HashOf(link string) string {
	if !strings.HasPrefix(strings.ToLower(link), "magnet:?") {
		return ""
	}
	q, err := url.ParseQuery(link[len("magnet:?"):])
	if err != nil {
		return ""
	}
	for _, xt := range q["xt"] {
		if h, ok := strings.CutPrefix(strings.ToLower(xt), "urn:btih:"); ok && h != "" {
			return h
		}
	}
	return ""
}

// SourceError says why a source gave nothing.
type SourceError struct {
	Source string `json:"source"`
	Name   string `json:"name"`
	Error  string `json:"error"`
}

// Run is one search going on in the background.
type Run struct {
	mu      sync.Mutex
	results []Result
	byHash  map[string]int
	waiting map[string]string // id -> name of sources still searching
	errs    []SourceError
	cancel  context.CancelFunc
	done    chan struct{}
}

// State is what a search has found so far.
type State struct {
	Results []Result      `json:"results"`
	Waiting []string      `json:"waiting"` // names of sources still searching
	Errors  []SourceError `json:"errors"`
	Done    bool          `json:"done"`
}

// Start searches all sources at once; each has up to wait to answer.
func Start(words, cat string, sources []Source, wait time.Duration) (*Run, error) {
	words = strings.TrimSpace(words)
	if words == "" {
		return nil, errors.New("Type what you are looking for first.")
	}
	if len([]rune(words)) > 200 {
		return nil, errors.New("That is too long to search for. Use a few words.")
	}
	if !ValidCategory(cat) {
		cat = "all"
	}
	if len(sources) == 0 {
		return nil, errors.New("Every place to search is switched off. Switch one on under Places to search.")
	}
	ctx, cancel := context.WithCancel(context.Background())
	r := &Run{byHash: map[string]int{}, waiting: map[string]string{}, cancel: cancel, done: make(chan struct{})}
	for _, s := range sources { // all of them before any answers
		r.waiting[s.ID()] = s.Name()
	}
	var wg sync.WaitGroup
	for _, s := range sources {
		wg.Add(1)
		go func(s Source) {
			defer wg.Done()
			sctx, scancel := context.WithTimeout(ctx, wait)
			list, err := s.Search(sctx, words, cat)
			timedOut := sctx.Err() == context.DeadlineExceeded
			scancel()
			r.add(s, list, err, timedOut, ctx.Err() != nil)
		}(s)
	}
	go func() { wg.Wait(); cancel(); close(r.done) }()
	return r, nil
}

func (r *Run) add(s Source, list []Result, err error, timedOut, stopped bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.waiting, s.ID())
	if stopped {
		return
	}
	if err != nil && len(list) == 0 {
		msg := err.Error()
		if timedOut {
			msg = "It took too long to answer."
		}
		r.errs = append(r.errs, SourceError{Source: s.ID(), Name: s.Name(), Error: msg})
		return
	}
	if len(list) > Limit {
		list = list[:Limit]
	}
	for _, x := range list {
		x.Source, x.From = s.ID(), s.Name()
		x.Title = strings.TrimSpace(x.Title)
		if x.Title == "" || x.Link == "" {
			continue
		}
		if x.Also == nil {
			x.Also = []string{}
		}
		// The same torrent from two places: keep one, with the most people sharing.
		if h := HashOf(x.Link); h != "" {
			if i, ok := r.byHash[h]; ok {
				old := &r.results[i]
				if x.Seeds > old.Seeds {
					x.Also = append(append([]string{}, old.Also...), old.From)
					r.results[i] = x
				} else {
					old.Also = append(old.Also, x.From)
				}
				continue
			}
			r.byHash[h] = len(r.results)
		}
		r.results = append(r.results, x)
	}
}

// State says what was found so far.
func (r *Run) State() State {
	r.mu.Lock()
	defer r.mu.Unlock()
	st := State{Results: append([]Result{}, r.results...), Waiting: []string{}, Errors: append([]SourceError{}, r.errs...)}
	for _, n := range r.waiting {
		st.Waiting = append(st.Waiting, n)
	}
	sort.Strings(st.Waiting)
	select {
	case <-r.done:
		st.Done = true
	default:
	}
	return st
}

// Result gives one result by its number.
func (r *Run) Result(i int) (Result, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if i < 0 || i >= len(r.results) {
		return Result{}, false
	}
	return r.results[i], true
}

// Stop ends the search; what was found stays.
func (r *Run) Stop() { r.cancel() }

// Wait waits until every source has answered (tests).
func (r *Run) Wait() { <-r.done }
