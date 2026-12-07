package bridge

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"swiftget/engine"
	"swiftget/video"
)

// New episodes: SwiftGet looks at news feeds (RSS or Atom: a TV show's
// torrent feed, a YouTube channel, a podcast) every so often and downloads new
// items whose title has the chosen words. The first look only remembers what
// is there already, so the old ones are not all downloaded at once.

// Feed is one followed feed (kept in <data>\feeds.json).
type Feed struct {
	ID     string    `json:"id"`
	URL    string    `json:"url"`
	Name   string    `json:"name"`
	Words  string    `json:"words"`  // all must be in the title; "-word" must not be
	Folder string    `json:"folder"` // "" = the usual folder for the kind of file
	Every  int       `json:"every"`  // minutes between looks
	On     bool      `json:"on"`
	Seen   []string  `json:"seen"`
	Got    int       `json:"got"` // downloads started from this feed
	Last   time.Time `json:"last"`
	Error  string    `json:"error"`
}

// FeedItem is one item of a feed, for the window.
type FeedItem struct {
	Title string `json:"title"`
	Link  string `json:"link"`
	Kind  string `json:"kind"` // torrent, video, file
	Match bool   `json:"match"`
	Seen  bool   `json:"seen"`
}

var (
	feedMu sync.Mutex
	// FeedMinute is how long a "minute" is for the background looks (the tests shorten it).
	FeedMinute = time.Minute
	// FeedsEvery is how often SwiftGet checks whether a feed is due.
	FeedsEvery  = 30 * time.Second
	feedClient  = &http.Client{Timeout: 30 * time.Second}
	feedEveries = map[int]bool{15: true, 30: true, 60: true, 180: true, 360: true, 1440: true}
)

func (a *App) feedsPath() string { return filepath.Join(a.m.DataDir(), "feeds.json") }

func (a *App) loadFeeds() []Feed {
	var fs []Feed
	if b, err := os.ReadFile(a.feedsPath()); err == nil {
		_ = json.Unmarshal(b, &fs)
	}
	return fs
}

func (a *App) saveFeeds(fs []Feed) error {
	if fs == nil {
		fs = []Feed{}
	}
	b, _ := json.MarshalIndent(fs, "", " ")
	tmp := a.feedsPath() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, a.feedsPath())
}

// ---------- reading a feed ----------

type rawFeed struct {
	XMLName xml.Name
	Title   string    `xml:"channel>title"`
	Items   []rawItem `xml:"channel>item"`
	ATitle  string    `xml:"title"`
	Entries []rawItem `xml:"entry"`
}

type rawItem struct {
	Title string `xml:"title"`
	GUID  string `xml:"guid"`
	ID    string `xml:"id"`
	Links []struct {
		Href string `xml:"href,attr"`
		Rel  string `xml:"rel,attr"`
		Text string `xml:",chardata"`
	} `xml:"link"`
	Enclosures []struct {
		URL  string `xml:"url,attr"`
		Type string `xml:"type,attr"`
	} `xml:"enclosure"`
	Magnet  string `xml:"magnetURI"`
	Magnet2 string `xml:"torrent>magnetURI"` // EZTV-style feeds
	Attrs   []struct {
		Name  string `xml:"name,attr"`
		Value string `xml:"value,attr"`
	} `xml:"attr"` // torznab:attr name="magneturl"
}

// pick chooses the best link of an item: a magnet, a .torrent, the attached
// file, else the item's own link (a video page, a file).
func (it rawItem) pick() string {
	for _, m := range []string{it.Magnet, it.Magnet2} {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(m)), "magnet:") {
			return strings.TrimSpace(m)
		}
	}
	for _, at := range it.Attrs {
		if strings.EqualFold(at.Name, "magneturl") && strings.HasPrefix(strings.ToLower(at.Value), "magnet:") {
			return at.Value
		}
	}
	var page, enc string
	for _, l := range it.Links {
		h := strings.TrimSpace(l.Href)
		if h == "" {
			h = strings.TrimSpace(l.Text)
		}
		if strings.HasPrefix(strings.ToLower(h), "magnet:") {
			return h
		}
		if l.Rel == "enclosure" && enc == "" {
			enc = h
		} else if page == "" && (l.Rel == "" || l.Rel == "alternate") {
			page = h
		}
	}
	for _, e := range it.Enclosures {
		if strings.TrimSpace(e.URL) != "" {
			enc = strings.TrimSpace(e.URL)
			break
		}
	}
	if enc != "" {
		return enc
	}
	return page
}

func (it rawItem) key() string {
	for _, k := range []string{it.GUID, it.ID} {
		if k = strings.TrimSpace(k); k != "" {
			return k
		}
	}
	return it.pick()
}

func kindOf(link string) string {
	switch {
	case isTorrentLink(link):
		return "torrent"
	case video.IsVideoLink(link):
		return "video"
	}
	return "file"
}

// wordsMatch: every word is in the title, no "-word" is.
func wordsMatch(words, title string) bool {
	t := strings.ToLower(title)
	for _, w := range strings.Fields(strings.ToLower(words)) {
		if strings.HasPrefix(w, "-") && len(w) > 1 {
			if strings.Contains(t, w[1:]) {
				return false
			}
		} else if !strings.Contains(t, w) {
			return false
		}
	}
	return true
}

func readFeed(link string) (name string, items []rawItem, err error) {
	u, err := url.Parse(strings.TrimSpace(link))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", nil, errors.New("Paste the feed's link (it starts with http:// or https://).")
	}
	req, _ := http.NewRequest("GET", u.String(), nil)
	req.Header.Set("User-Agent", "Mozilla/5.0 SwiftGet")
	resp, err := feedClient.Do(req)
	if err != nil {
		return "", nil, errors.New("Could not reach the feed (no internet?).")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", nil, errors.New("The feed's site answered " + resp.Status + ".")
	}
	var f rawFeed
	d := xml.NewDecoder(io.LimitReader(resp.Body, 8<<20))
	d.Strict = false
	if err := d.Decode(&f); err != nil || (f.XMLName.Local != "rss" && f.XMLName.Local != "feed" && f.XMLName.Local != "RDF") {
		return "", nil, errors.New("This link is not a news feed (RSS or Atom).")
	}
	items, name = f.Items, f.Title
	if len(items) == 0 {
		items, name = f.Entries, f.ATitle
	}
	if name == "" {
		name = u.Host
	}
	return strings.TrimSpace(name), items, nil
}

// ---------- what the window calls ----------

// Feeds lists the followed feeds.
func (a *App) Feeds() []Feed {
	feedMu.Lock()
	defer feedMu.Unlock()
	fs := a.loadFeeds()
	for i := range fs {
		fs[i].Seen = nil // not needed in the window
	}
	if fs == nil {
		fs = []Feed{}
	}
	return fs
}

// AddFeed follows a feed. What is in it now counts as seen.
func (a *App) AddFeed(link, words, folder string) (Feed, error) {
	name, items, err := readFeed(link)
	if err != nil {
		return Feed{}, err
	}
	folder = strings.TrimSpace(folder)
	if folder != "" && !filepath.IsAbs(folder) {
		return Feed{}, errors.New(`Choose a full folder path, like D:\Downloads\TV Shows.`)
	}
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	f := Feed{ID: hex.EncodeToString(b), URL: strings.TrimSpace(link), Name: name, Words: strings.TrimSpace(words), Folder: folder,
		Every: 60, On: true, Last: time.Now()}
	for _, it := range items {
		f.Seen = append(f.Seen, it.key())
	}
	feedMu.Lock()
	defer feedMu.Unlock()
	fs := a.loadFeeds()
	for _, x := range fs {
		if x.URL == f.URL {
			return Feed{}, errors.New("You already follow this feed.")
		}
	}
	fs = append(fs, f)
	if err := a.saveFeeds(fs); err != nil {
		return Feed{}, err
	}
	f.Seen = nil
	return f, nil
}

// SetFeed changes a feed's words, folder, how often, on/off.
func (a *App) SetFeed(id, words, folder string, every int, on bool) error {
	folder = strings.TrimSpace(folder)
	if folder != "" && !filepath.IsAbs(folder) {
		return errors.New(`Choose a full folder path, like D:\Downloads\TV Shows.`)
	}
	if !feedEveries[every] {
		every = 60
	}
	feedMu.Lock()
	defer feedMu.Unlock()
	fs := a.loadFeeds()
	for i := range fs {
		if fs[i].ID == id {
			fs[i].Words, fs[i].Folder, fs[i].Every, fs[i].On = strings.TrimSpace(words), folder, every, on
			return a.saveFeeds(fs)
		}
	}
	return errors.New("This feed is not followed any more.")
}

// RemoveFeed stops following a feed (what it downloaded stays).
func (a *App) RemoveFeed(id string) error {
	feedMu.Lock()
	defer feedMu.Unlock()
	fs := a.loadFeeds()
	out := fs[:0]
	for _, f := range fs {
		if f.ID != id {
			out = append(out, f)
		}
	}
	return a.saveFeeds(out)
}

// FeedItems reads a feed now and lists its items (newest first, as the feed has them).
func (a *App) FeedItems(id string) ([]FeedItem, error) {
	feedMu.Lock()
	var f *Feed
	fs := a.loadFeeds()
	for i := range fs {
		if fs[i].ID == id {
			f = &fs[i]
		}
	}
	feedMu.Unlock()
	if f == nil {
		return nil, errors.New("This feed is not followed any more.")
	}
	_, items, err := readFeed(f.URL)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, k := range f.Seen {
		seen[k] = true
	}
	out := []FeedItem{}
	for _, it := range items {
		l := it.pick()
		if l == "" {
			continue
		}
		out = append(out, FeedItem{Title: strings.TrimSpace(it.Title), Link: l, Kind: kindOf(l), Match: wordsMatch(f.Words, it.Title), Seen: seen[it.key()]})
		if len(out) >= 100 {
			break
		}
	}
	return out, nil
}

// GetFeedItem downloads one item now (the Download button by an item).
func (a *App) GetFeedItem(id, link, title string) error {
	feedMu.Lock()
	var f Feed
	for _, x := range a.loadFeeds() {
		if x.ID == id {
			f = x
		}
	}
	feedMu.Unlock()
	if f.ID == "" {
		return errors.New("This feed is not followed any more.")
	}
	return a.getItem(f, link, title)
}

// getItem starts the download of one item: torrents with every file ticked,
// videos in the remembered quality, files in the feed's group.
func (a *App) getItem(f Feed, link, title string) error {
	switch kindOf(link) {
	case "torrent":
		look, err := a.LookTorrent(link)
		if err != nil {
			return err
		}
		want := make([]bool, len(look.Files))
		for i := range want {
			want[i] = true
		}
		folder := f.Folder
		if folder == "" {
			folder = look.Folder
		}
		_, err = a.AddTorrent(TorrentAdd{InfoHash: look.InfoHash, Want: want, Folder: folder})
		return err
	case "video":
		q := a.m.Settings().VideoQuality
		if q == "" || q == "ask" {
			q = "1080"
		}
		_, err := a.AddVideo(VideoRequest{Link: link, Title: strings.TrimSpace(title), Quality: q, Folder: f.Folder})
		return err
	}
	_, err := a.m.AddWith(engine.AddOptions{URL: link, Set: f.Name, Dir: f.Folder})
	return err
}

// LookFeed looks at one feed now and downloads its new matching items.
// It says how many downloads it started.
func (a *App) LookFeed(id string) (int, error) {
	feedMu.Lock()
	var f Feed
	for _, x := range a.loadFeeds() {
		if x.ID == id {
			f = x
		}
	}
	feedMu.Unlock()
	if f.ID == "" {
		return 0, errors.New("This feed is not followed any more.")
	}
	_, items, err := readFeed(f.URL)
	seen := map[string]bool{}
	for _, k := range f.Seen {
		seen[k] = true
	}
	got, why := 0, ""
	if err != nil {
		why = err.Error()
	}
	var fresh []string
	for i := len(items) - 1; i >= 0; i-- { // oldest new one first
		it := items[i]
		k := it.key()
		if k == "" || seen[k] {
			continue
		}
		fresh = append(fresh, k)
		if !wordsMatch(f.Words, it.Title) {
			continue
		}
		if e := a.getItem(f, it.pick(), it.Title); e != nil {
			if !strings.Contains(e.Error(), "already") {
				why = strings.TrimSpace(it.Title) + ": " + e.Error()
			}
			continue
		}
		got++
	}
	feedMu.Lock()
	defer feedMu.Unlock()
	fs := a.loadFeeds()
	for i := range fs {
		if fs[i].ID == id {
			fs[i].Seen = append(fs[i].Seen, fresh...)
			if n := len(fs[i].Seen); n > 500 {
				fs[i].Seen = fs[i].Seen[n-500:]
			}
			fs[i].Got += got
			fs[i].Last = time.Now()
			fs[i].Error = why
		}
	}
	_ = a.saveFeeds(fs)
	return got, nil
}

// StartFeeds looks at the feeds that are due, in the background.
func StartFeeds(a *App) (stop func()) {
	quit := make(chan struct{})
	var once sync.Once
	every, minute := FeedsEvery, FeedMinute
	go func() {
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-quit:
				return
			case <-t.C:
			}
			for _, f := range a.Feeds() {
				if f.On && time.Since(f.Last) >= time.Duration(f.Every)*minute {
					_, _ = a.LookFeed(f.ID)
				}
			}
		}
	}()
	return func() { once.Do(func() { close(quit) }) }
}
