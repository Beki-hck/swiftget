package grab

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
)

// The library: every grabbed page that was saved keeps its text (in the
// app's data folder), so "Search" can find a word across everything grabbed.

// Entry is one saved grab.
type Entry struct {
	ID     string    `json:"id"`
	Title  string    `json:"title"`
	URL    string    `json:"url"`
	Host   string    `json:"host"`
	Folder string    `json:"folder"` // where its files were saved
	When   time.Time `json:"when"`
	Pages  int       `json:"pages"`
	Words  int       `json:"words"`
}

// Library keeps the entries in <dir>\index.json and each text in <dir>\<id>.txt.
type Library struct {
	dir  string
	mu   sync.Mutex
	list []Entry
}

// MaxLibraryText is the most text kept of one grab (the rest is not searched).
const MaxLibraryText = 2 << 20

// OpenLibrary opens (or starts) the library in dir.
func OpenLibrary(dir string) (*Library, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	l := &Library{dir: dir}
	if b, err := os.ReadFile(filepath.Join(dir, "index.json")); err == nil {
		_ = json.Unmarshal(b, &l.list)
	}
	return l, nil
}

func (l *Library) saveLocked() error {
	b, err := json.MarshalIndent(l.list, "", " ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(l.dir, "index.json.tmp")
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(l.dir, "index.json"))
}

// PageText is all the words of a page (text, then tables), for searching.
func PageText(p *Page) string {
	var b strings.Builder
	for _, bl := range p.Blocks {
		if t := strings.TrimSpace(bl.PlainText()); t != "" {
			b.WriteString(t)
			b.WriteString("\n")
		}
		if bl.Caption != "" {
			b.WriteString(bl.Caption + "\n")
		}
	}
	for _, t := range p.Tables {
		if t.Caption != "" {
			b.WriteString(t.Caption + "\n")
		}
		for _, r := range t.Rows {
			b.WriteString(strings.Join(r, " | "))
			b.WriteString("\n")
		}
	}
	s := b.String()
	if len(s) > MaxLibraryText {
		s = s[:MaxLibraryText]
	}
	return s
}

// Add keeps a saved grab. The same page saved into the same folder again
// replaces the older one.
func (l *Library) Add(p *Page, folder string, when time.Time) (Entry, error) {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	e := Entry{ID: hex.EncodeToString(b), Title: p.Title, URL: p.URL, Host: p.Host, Folder: folder, When: when,
		Pages: len(p.Pages), Words: p.Words}
	if e.Pages == 0 {
		e.Pages = 1
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := os.WriteFile(filepath.Join(l.dir, e.ID+".txt"), []byte(p.Title+"\n"+PageText(p)), 0o644); err != nil {
		return Entry{}, err
	}
	keep := l.list[:0]
	for _, x := range l.list {
		if x.URL == e.URL && strings.EqualFold(x.Folder, e.Folder) {
			_ = os.Remove(filepath.Join(l.dir, x.ID+".txt"))
			continue
		}
		keep = append(keep, x)
	}
	l.list = append(keep, e)
	return e, l.saveLocked()
}

// List gives the saved grabs, newest first.
func (l *Library) List() []Entry {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := append([]Entry(nil), l.list...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].When.After(out[j].When) })
	return out
}

// Forget takes a grab out of the library (its saved files stay).
func (l *Library) Forget(id string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	for i, x := range l.list {
		if x.ID == id {
			l.list = append(l.list[:i], l.list[i+1:]...)
			_ = os.Remove(filepath.Join(l.dir, id+".txt"))
			return l.saveLocked()
		}
	}
	return errors.New("not in the list any more")
}

// Hit is one search result.
type Hit struct {
	Entry
	Snippet string   `json:"snippet"` // a piece of text around the first match
	Marks   [][2]int `json:"marks"`   // where the words are in Snippet (rune positions)
	Count   int      `json:"count"`   // how often the words appear
	score   int
}

func words(q string) []string {
	var out []string
	for _, w := range strings.FieldsFunc(strings.ToLower(q), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if w != "" {
			out = append(out, w)
		}
	}
	return out
}

// Search finds the grabs that have every word of q (in any order, any
// capitals). Best matches first: words in the title, then how often.
func (l *Library) Search(q string, max int) []Hit {
	ws := words(q)
	if len(ws) == 0 {
		return nil
	}
	var hits []Hit
	for _, e := range l.List() {
		b, err := os.ReadFile(filepath.Join(l.dir, e.ID+".txt"))
		if err != nil {
			continue
		}
		text := string(b)
		low := strings.ToLower(text)
		ok, count := true, 0
		for _, w := range ws {
			n := strings.Count(low, w)
			if n == 0 {
				ok = false
				break
			}
			count += n
		}
		if !ok {
			continue
		}
		score := count
		lt := strings.ToLower(e.Title)
		for _, w := range ws {
			if strings.Contains(lt, w) {
				score += 1000
			}
		}
		h := Hit{Entry: e, Count: count, score: score}
		// The snippet: around the first match after the title line.
		body := text
		if i := strings.IndexByte(text, '\n'); i >= 0 {
			body = text[i+1:]
		}
		h.Snippet, h.Marks = snippet(body, ws)
		hits = append(hits, h)
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].score > hits[j].score })
	if max > 0 && len(hits) > max {
		hits = hits[:max]
	}
	return hits
}

// snippet cuts about 200 letters around the first word found and marks the words.
func snippet(text string, ws []string) (string, [][2]int) {
	r := []rune(strings.ReplaceAll(text, "\n", " · "))
	lr := []rune(strings.ToLower(string(r)))
	first := -1
	for _, w := range ws {
		if i := indexRunes(lr, []rune(w), 0); i >= 0 && (first < 0 || i < first) {
			first = i
		}
	}
	start := 0
	if first > 80 {
		start = first - 80
	}
	end := start + 220
	if end > len(r) {
		end = len(r)
	}
	pre, post := "", ""
	if start > 0 {
		pre = "…"
	}
	if end < len(r) {
		post = "…"
	}
	cut := lr[start:end]
	var marks [][2]int
	for _, w := range ws {
		wr := []rune(w)
		for i := indexRunes(cut, wr, 0); i >= 0; i = indexRunes(cut, wr, i+len(wr)) {
			marks = append(marks, [2]int{i + len([]rune(pre)), i + len([]rune(pre)) + len(wr)})
		}
	}
	sort.Slice(marks, func(i, j int) bool { return marks[i][0] < marks[j][0] })
	// drop overlaps
	var clean [][2]int
	for _, m := range marks {
		if len(clean) > 0 && m[0] < clean[len(clean)-1][1] {
			continue
		}
		clean = append(clean, m)
	}
	return pre + string(r[start:end]) + post, clean
}

func indexRunes(s, sub []rune, from int) int {
	for i := from; i+len(sub) <= len(s); i++ {
		match := true
		for j := range sub {
			if s[i+j] != sub[j] {
				match = false
				break
			}
		}
		if match {
			return i
		}
	}
	return -1
}
