package grab

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// The change watcher: pages the person asked SwiftGet to keep an eye on are
// read again now and then; when their text changed, the window shows a quiet
// mark and what is new. Nothing pops up.

// Watched is one page being watched.
type Watched struct {
	ID      string    `json:"id"`
	URL     string    `json:"url"`
	Title   string    `json:"title"`
	Host    string    `json:"host"`
	Every   int       `json:"every"` // hours between looks (1, 6, 24, 168)
	Added   time.Time `json:"added"`
	Checked time.Time `json:"checked"` // last look
	Changed time.Time `json:"changed"` // last time the text changed (zero = never)
	Unseen  bool      `json:"unseen"`  // changed and not looked at yet
	New     []string  `json:"new"`     // lines that appeared in the last change
	Gone    []string  `json:"gone"`    // lines that went away in the last change
	Error   string    `json:"error"`   // last look did not work
	Hash    string    `json:"hash"`
}

// MaxChangeLines is the most new/gone lines kept of one change.
const MaxChangeLines = 200

// Watcher keeps the list in <dir>\watched.json and each page's last text in
// <dir>\watched\<id>.txt.
type Watcher struct {
	dir string
	// Read reads a page (a plain read, with a hidden Chrome when needed).
	Read func(ctx context.Context, link string) (*Page, error)
	Now  func() time.Time

	mu   sync.Mutex
	list []Watched
	busy map[string]bool
}

// OpenWatcher opens (or starts) the list of watched pages in dir.
func OpenWatcher(dir string, read func(ctx context.Context, link string) (*Page, error)) (*Watcher, error) {
	if err := os.MkdirAll(filepath.Join(dir, "watched"), 0o755); err != nil {
		return nil, err
	}
	w := &Watcher{dir: dir, Read: read, Now: time.Now, busy: map[string]bool{}}
	if b, err := os.ReadFile(filepath.Join(dir, "watched.json")); err == nil {
		_ = json.Unmarshal(b, &w.list)
	}
	return w, nil
}

func (w *Watcher) saveLocked() error {
	b, err := json.MarshalIndent(w.list, "", " ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(w.dir, "watched.json.tmp")
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(w.dir, "watched.json"))
}

func (w *Watcher) textPath(id string) string { return filepath.Join(w.dir, "watched", id+".txt") }

// ValidEvery are the choices for how often to look.
var ValidEvery = map[int]bool{1: true, 6: true, 24: true, 168: true}

// Add starts watching a page (p is how it looks now). The same link is only
// watched once: adding it again changes how often it is looked at.
func (w *Watcher) Add(p *Page, every int) (Watched, error) {
	if !ValidEvery[every] {
		return Watched{}, errors.New("Choose how often to look: every hour, 6 hours, day or week.")
	}
	text := PageText(p)
	w.mu.Lock()
	defer w.mu.Unlock()
	for i, x := range w.list {
		if x.URL == p.URL {
			w.list[i].Every = every
			return w.list[i], w.saveLocked()
		}
	}
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	now := w.Now()
	x := Watched{ID: hex.EncodeToString(b), URL: p.URL, Title: p.Title, Host: p.Host, Every: every, Added: now, Checked: now, Hash: hashText(text)}
	if err := os.WriteFile(w.textPath(x.ID), []byte(text), 0o644); err != nil {
		return Watched{}, err
	}
	w.list = append(w.list, x)
	return x, w.saveLocked()
}

// List gives the watched pages, changed ones first, then newest added.
func (w *Watcher) List() []Watched {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := append([]Watched(nil), w.list...)
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && before(out[j], out[j-1]); j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

func before(a, b Watched) bool {
	if a.Unseen != b.Unseen {
		return a.Unseen
	}
	return a.Added.After(b.Added)
}

// Unseen counts pages that changed since they were last looked at.
func (w *Watcher) Unseen() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := 0
	for _, x := range w.list {
		if x.Unseen {
			n++
		}
	}
	return n
}

// Seen marks a page's change as looked at.
func (w *Watcher) Seen(id string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for i := range w.list {
		if w.list[i].ID == id && w.list[i].Unseen {
			w.list[i].Unseen = false
			_ = w.saveLocked()
		}
	}
}

// Remove stops watching a page.
func (w *Watcher) Remove(id string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for i, x := range w.list {
		if x.ID == id {
			w.list = append(w.list[:i], w.list[i+1:]...)
			_ = os.Remove(w.textPath(id))
			_ = w.saveLocked()
			return
		}
	}
}

// Due gives the pages whose time to look has come.
func (w *Watcher) Due() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	now := w.Now()
	var ids []string
	for _, x := range w.list {
		if !w.busy[x.ID] && now.Sub(x.Checked) >= time.Duration(x.Every)*time.Hour {
			ids = append(ids, x.ID)
		}
	}
	return ids
}

// Check reads a page again now and notes whether its text changed.
func (w *Watcher) Check(ctx context.Context, id string) (Watched, error) {
	w.mu.Lock()
	var x *Watched
	for i := range w.list {
		if w.list[i].ID == id {
			x = &w.list[i]
		}
	}
	if x == nil {
		w.mu.Unlock()
		return Watched{}, errors.New("This page is not watched any more.")
	}
	if w.busy[id] {
		cur := *x
		w.mu.Unlock()
		return cur, nil
	}
	w.busy[id] = true
	link := x.URL
	w.mu.Unlock()

	p, err := w.Read(ctx, link)

	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.busy, id)
	x = nil
	for i := range w.list {
		if w.list[i].ID == id {
			x = &w.list[i]
		}
	}
	if x == nil {
		return Watched{}, errors.New("This page is not watched any more.")
	}
	x.Checked = w.Now()
	if err != nil {
		x.Error = err.Error()
		_ = w.saveLocked()
		return *x, nil
	}
	x.Error = ""
	text := PageText(p)
	h := hashText(text)
	if h != x.Hash {
		old, _ := os.ReadFile(w.textPath(id))
		added, gone := diffLines(string(old), text)
		if len(added)+len(gone) > 0 { // not only spaces or order of equal lines
			x.New, x.Gone = added, gone
			x.Changed = x.Checked
			x.Unseen = true
		}
		x.Hash = h
		if p.Title != "" {
			x.Title = p.Title
		}
		_ = os.WriteFile(w.textPath(id), []byte(text), 0o644)
	}
	_ = w.saveLocked()
	return *x, nil
}

func hashText(s string) string {
	sum := sha256.Sum256([]byte(normLines(s)))
	return hex.EncodeToString(sum[:8])
}

func normLines(s string) string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.Join(strings.Fields(l), " "); l != "" {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

// diffLines says which lines are new in b and which of a are gone (each line
// counted as often as it appears; order does not matter).
func diffLines(a, b string) (added, gone []string) {
	count := map[string]int{}
	for _, l := range strings.Split(normLines(a), "\n") {
		if l != "" {
			count[l]++
		}
	}
	for _, l := range strings.Split(normLines(b), "\n") {
		if l == "" {
			continue
		}
		if count[l] > 0 {
			count[l]--
			continue
		}
		if len(added) < MaxChangeLines {
			added = append(added, l)
		}
	}
	for _, l := range strings.Split(normLines(a), "\n") {
		if l != "" && count[l] > 0 {
			count[l]--
			if len(gone) < MaxChangeLines {
				gone = append(gone, l)
			}
		}
	}
	return added, gone
}

// Run looks at due pages every minute until ctx ends (2 at a time).
func (w *Watcher) Run(ctx context.Context, tick time.Duration) {
	t := time.NewTicker(tick)
	defer t.Stop()
	sem := make(chan struct{}, 2)
	for {
		for _, id := range w.Due() {
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			go func(id string) {
				defer func() { <-sem }()
				c, cancel := context.WithTimeout(ctx, 2*time.Minute)
				defer cancel()
				_, _ = w.Check(c, id)
			}(id)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// SetEvery changes how often a page is looked at (hours).
func (w *Watcher) SetEvery(id string, every int) error {
	if !ValidEvery[every] {
		return errors.New("Choose how often to look: every hour, 6 hours, day or week.")
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for i := range w.list {
		if w.list[i].ID == id {
			w.list[i].Every = every
			return w.saveLocked()
		}
	}
	return errors.New("This page is not watched any more.")
}
