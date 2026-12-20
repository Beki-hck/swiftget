package bridge

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"swiftget/engine"
	"swiftget/grab"
)

// "Grab from page": the window reads a page (by link, or as Chrome shows it
// through the extension), shows what is on it, and saves what the user ticks.

// BrowserPage is a page as the browser shows it, sent by the extension. The
// browser has already run the page's scripts and is logged in, so this is
// the full page even for sites a plain read cannot see.
type BrowserPage struct {
	URL       string `json:"url"`
	Title     string `json:"title"`
	HTML      string `json:"html"`
	Cookie    string `json:"cookie"`
	UserAgent string `json:"userAgent"`
	Mode      string `json:"mode"` // "parts" = "Download all game parts" was pressed
}

type grabSession struct {
	page        *grab.Page
	cookie      string // login cookies for the page's own site (only sent there)
	userAgent   string
	fromBrowser bool
	mode        string // what was asked in Chrome: "parts", else the whole page
	when        time.Time

	saveMu   sync.Mutex
	saving   grab.SaveProgress
	stopSave context.CancelFunc
	stopped  bool
}

var (
	grabMu sync.Mutex
	grabs  = map[*App]map[string]*grabSession{}
)

func (a *App) session(id string) (*grabSession, error) {
	grabMu.Lock()
	defer grabMu.Unlock()
	s := grabs[a][id]
	if s == nil {
		return nil, errors.New("This page is not open any more. Open it again.")
	}
	return s, nil
}

func (a *App) keep(s *grabSession) string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	id := hex.EncodeToString(b)
	grabMu.Lock()
	defer grabMu.Unlock()
	m := grabs[a]
	if m == nil {
		m = map[string]*grabSession{}
		grabs[a] = m
	}
	// Keep the last 20 pages only.
	if len(m) >= 20 {
		var ids []string
		for k := range m {
			ids = append(ids, k)
		}
		sort.Slice(ids, func(i, j int) bool { return m[ids[i]].when.Before(m[ids[j]].when) })
		for _, k := range ids[:len(m)-19] {
			delete(m, k)
		}
	}
	m[id] = s
	return id
}

// TableView is a short look at a table, for the window.
type TableView struct {
	Caption string     `json:"caption"`
	Rows    int        `json:"rows"`
	Cols    int        `json:"cols"`
	Preview [][]string `json:"preview"` // the first rows
	Header  bool       `json:"header"`
}

// GrabView is what the Grab box shows.
type GrabView struct {
	ID          string         `json:"id"`
	URL         string         `json:"url"`
	Title       string         `json:"title"`
	Host        string         `json:"host"`
	Words       int            `json:"words"`
	Thin        bool           `json:"thin"`
	FromBrowser bool           `json:"fromBrowser"`
	Mode        string         `json:"mode"` // "parts": show only the game parts
	Items       []grab.Item    `json:"items"`
	Tables      []TableView    `json:"tables"`
	Blocks      []grab.Block   `json:"blocks"` // the main text, for the preview (cut after 800 parts)
	Folder      string         `json:"folder"` // suggested folder
	CanPDF      bool           `json:"canPdf"`
	Rendered    bool           `json:"rendered"`  // read with a hidden Chrome
	CanRender   bool           `json:"canRender"` // a hidden Chrome or Edge is there
	Pages       []grab.PageRef `json:"pages"`
	Problems    []string       `json:"problems"`
	SiteLinks   int            `json:"siteLinks"` // links to other pages of this site ("Follow links" makes sense)
	Under       string         `json:"under"`     // suggested "only pages under"
	Sets        []SetView      `json:"sets"`      // groups of parts (a game in 57 parts)
	Recipe      *grab.Recipe   `json:"recipe"`    // choices remembered for this site (nil = none)
	Watched     bool           `json:"watched"`   // this page is watched for changes
}

// SetView is a group of parts the window offers to download all at once.
type SetView struct {
	Name     string `json:"name"`
	Host     string `json:"host"`
	HostPage bool   `json:"hostPage"` // each part is a file host's page, gone through in Chrome
	Items    []int  `json:"items"`
	Folder   string `json:"folder"` // suggested folder
}

func (a *App) view(id string, s *grabSession) GrabView {
	p := s.page
	v := GrabView{ID: id, URL: p.URL, Title: p.Title, Host: p.Host, Words: p.Words, Thin: p.Thin && !s.fromBrowser,
		FromBrowser: s.fromBrowser, Mode: s.mode, Items: p.Items, Blocks: p.Blocks, CanPDF: grab.Browser() != "",
		Rendered: p.Rendered, CanRender: grab.Browser() != "", Pages: p.Pages, Problems: p.Problems, Under: grab.UnderOf(p.URL)}
	if v.Pages == nil {
		v.Pages = []grab.PageRef{}
	}
	if v.Problems == nil {
		v.Problems = []string{}
	}
	host := strings.TrimPrefix(strings.ToLower(p.Host), "www.")
	for _, it := range p.Items {
		if it.Kind == grab.ItemLink {
			if u, err := url.Parse(it.URL); err == nil && strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.") == host {
				v.SiteLinks++
			}
		}
	}
	if v.Items == nil {
		v.Items = []grab.Item{}
	}
	if len(v.Blocks) > 800 {
		v.Blocks = v.Blocks[:800]
	}
	for _, t := range p.Tables {
		tv := TableView{Caption: t.Caption, Rows: len(t.Rows), Header: t.Header}
		for _, r := range t.Rows {
			if len(r) > tv.Cols {
				tv.Cols = len(r)
			}
		}
		for i, r := range t.Rows {
			if i == 6 {
				break
			}
			row := make([]string, len(r))
			for k, c := range r {
				if len([]rune(c)) > 40 {
					c = string([]rune(c)[:39]) + "…"
				}
				row[k] = c
			}
			tv.Preview = append(tv.Preview, row)
		}
		v.Tables = append(v.Tables, tv)
	}
	if v.Tables == nil {
		v.Tables = []TableView{}
	}
	name := grab.SafeName(p.Title, 60)
	if p.Host != "" {
		name += " - " + grab.SafeName(p.Host, 40)
	}
	v.Folder = filepath.Join(a.m.Settings().DownloadDir, "Grabbed", name)
	v.Recipe = a.recipeFor(p.Host)
	if st, err := a.stores(); err == nil {
		for _, w := range st.changes.List() {
			if w.URL == p.URL {
				v.Watched = true
			}
		}
	}
	v.Sets = []SetView{}
	for _, st := range p.Sets {
		v.Sets = append(v.Sets, SetView{Name: st.Name, Host: st.Host, HostPage: st.HostPage, Items: st.Items,
			Folder: filepath.Join(a.m.Settings().DownloadDir, "Games", grab.SafeName(st.Name, 80))})
	}
	return v
}

// DownloadSet adds the ticked parts of a set (indexes in the page's items) to
// the download list, all into one folder. Parts on a file host's pages wait
// for their real link, which the extension gets in Chrome, a few at a time.
func (a *App) DownloadSet(id string, set int, items []int, folder string) (int, error) {
	s, err := a.session(id)
	if err != nil {
		return 0, err
	}
	p := s.page
	if set < 0 || set >= len(p.Sets) {
		return 0, errors.New("that group of parts is no longer there")
	}
	folder = strings.TrimSpace(folder)
	if folder == "" || !filepath.IsAbs(folder) {
		return 0, errors.New(`Choose a full folder path, like D:\Downloads\Games\My game.`)
	}
	folder = filepath.Clean(folder)
	ticked := map[int]bool{}
	for _, i := range items {
		ticked[i] = true
	}
	added := 0
	for _, i := range p.Sets[set].Items { // in part order, whatever order the ticks came in
		if !ticked[i] {
			continue
		}
		it := p.Items[i]
		if err := a.queueItem(s, it, folder, p.MirrorsOf(i)...); err != nil {
			return added, err
		}
		added++
	}
	if added == 0 {
		return 0, errors.New("Tick at least one part.")
	}
	return added, nil
}

// queueItem adds one grabbed file to the download list.
func (a *App) queueItem(s *grabSession, it grab.Item, dir string, mirrors ...string) error {
	page := s.page
	o := engine.AddOptions{URL: it.URL, Referer: page.URL, UserAgent: s.userAgent, Dir: dir, HostPage: it.HostPage, Set: it.Set, Mirrors: mirrors}
	if o.Set == "" { // the files of one grabbed page are one group
		o.Set = strings.TrimSpace(page.Title)
		if o.Set == "" {
			o.Set = pu(page.URL)
		}
	}
	if it.HostPage {
		o.FileName = grab.SafeName(it.Name, 200)
	} else if u, err := url.Parse(it.URL); err == nil && pu(page.URL) != "" && strings.EqualFold(u.Hostname(), pu(page.URL)) {
		// Login cookies only go back to the site they came from.
		o.Cookie = s.cookie
	}
	_, err := a.m.AddWith(o)
	return err
}

func pu(link string) string {
	u, err := url.Parse(link)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

// GrabPage reads the page at link (SwiftGet reads it by itself).
func (a *App) GrabPage(link string) (GrabView, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	p, err := a.reader(nil).Read(ctx, link)
	if err != nil {
		return GrabView{}, err
	}
	s := &grabSession{page: p, userAgent: grab.BrowserAgent, when: time.Now()}
	id := a.keep(s)
	return a.view(id, s), nil
}

// GetGrab returns a page grabbed earlier (the window asks for it after the
// extension sent a page).
func (a *App) GetGrab(id string) (GrabView, error) {
	s, err := a.session(id)
	if err != nil {
		return GrabView{}, err
	}
	return a.view(id, s), nil
}

// StoreBrowserPage keeps a page sent by the extension and returns its id
// (called by main, not by JavaScript).
func StoreBrowserPage(a *App, in BrowserPage) (string, error) {
	u, err := url.Parse(in.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return "", errors.New("only web pages (http or https) can be read")
	}
	if strings.TrimSpace(in.HTML) == "" {
		return "", errors.New("the page was empty")
	}
	p, err := grab.Parse(in.URL, strings.NewReader(in.HTML))
	if err != nil {
		return "", err
	}
	if p.Title == "Web page" && strings.TrimSpace(in.Title) != "" {
		p.Title = strings.TrimSpace(in.Title)
	}
	ua := in.UserAgent
	if ua == "" || len(ua) > 512 {
		ua = grab.BrowserAgent
	}
	cookie := in.Cookie
	if len(cookie) > 32768 || strings.ContainsAny(cookie, "\r\n") {
		cookie = ""
	}
	p.Sources = []grab.Source{{URL: p.URL, Title: p.Title, HTML: []byte(in.HTML)}}
	p.Pages = []grab.PageRef{{URL: p.URL, Title: p.Title, Words: p.Words, Rendered: true}}
	return a.keep(&grabSession{page: p, cookie: cookie, userAgent: ua, fromBrowser: true, mode: in.Mode, when: time.Now()}), nil
}

// ShowGrab brings the window forward with the Grab box for a page.
func ShowGrab(a *App, id string) {
	if a.ctx == nil {
		return
	}
	runtime.WindowUnminimise(a.ctx)
	runtime.WindowShow(a.ctx)
	runtime.EventsEmit(a.ctx, "grab", id)
}

// SaveGrab saves what the user ticked: files join the download list (into
// sub-folders of the chosen folder), text and tables are written now.
func (a *App) SaveGrab(id string, c grab.Choice) (grab.Result, error) {
	s, err := a.session(id)
	if err != nil {
		return grab.Result{}, err
	}
	c.Folder = strings.TrimSpace(c.Folder)
	if c.Folder == "" || !filepath.IsAbs(c.Folder) {
		return grab.Result{}, errors.New("Choose a full folder path, like D:\\Downloads\\Grabbed.")
	}
	c.Folder = filepath.Clean(c.Folder)
	page := s.page
	queue := func(it grab.Item, dir string) error { return a.queueItem(s, it, dir) }
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Minute)
	defer cancel()
	s.saveMu.Lock()
	s.stopSave, s.stopped, s.saving = cancel, false, grab.SaveProgress{Stage: "Starting"}
	s.saveMu.Unlock()
	c.OnProgress = func(p grab.SaveProgress) {
		s.saveMu.Lock()
		s.saving = p
		s.saveMu.Unlock()
	}
	r := grab.Save(ctx, &http.Client{Timeout: 60 * time.Second}, page, c, queue)
	s.saveMu.Lock()
	stopped := s.stopped
	s.stopSave = nil
	s.saveMu.Unlock()
	if stopped {
		r.Problems = []string{"You stopped the saving before the end, so some parts are missing (pictures that were not saved still show from the web when you are online)."}
	}
	if !stopped && (len(r.Saved) > 0 || r.Queued > 0) {
		a.remember(page, r.Folder) // for "Search" in Grabbed
	}
	if r.Saved == nil {
		r.Saved = []string{}
	}
	if r.Problems == nil {
		r.Problems = []string{}
	}
	return r, nil
}

// OpenGrabFolder shows a folder made by Grab in File Explorer.
func (a *App) OpenGrabFolder(folder string) error {
	folder = filepath.Clean(strings.TrimSpace(folder))
	if st, err := os.Stat(folder); err != nil || !st.IsDir() || !filepath.IsAbs(folder) {
		return errors.New("That folder is not there any more.")
	}
	return explorer(`"` + folder + `"`)
}

// OpenGrabFile opens a document Grab just saved (Word, PDF, Excel...).
func (a *App) OpenGrabFile(file string) error {
	file = filepath.Clean(strings.TrimSpace(file))
	switch strings.ToLower(filepath.Ext(file)) {
	case ".docx", ".pdf", ".md", ".xlsx", ".csv", ".html":
	default:
		return errors.New("SwiftGet only opens the documents it made here.")
	}
	if st, err := os.Stat(file); err != nil || st.IsDir() || !filepath.IsAbs(file) {
		return errors.New("That file is not there any more.")
	}
	return explorer(`"` + file + `"`)
}

// reader reads pages for the window: as a browser would, script-built pages
// in a hidden Chrome or Edge, with the login cookies of s (if any) for its
// own site only.
func (a *App) reader(s *grabSession) *grab.Reader {
	rd := &grab.Reader{Client: &http.Client{Timeout: 50 * time.Second}, Render: true,
		Work: filepath.Join(a.m.Settings().DownloadDir, ".swiftget-temp")}
	if s != nil {
		rd.UserAgent = s.userAgent
		rd.Cookie = s.cookie
		if u, err := url.Parse(s.page.URL); err == nil {
			rd.CookieHost = u.Hostname()
		}
	}
	return rd
}

// ---------- Follow links ----------

type followJob struct {
	cancel context.CancelFunc
	mu     sync.Mutex
	pr     grab.Progress
	done   bool
	result string // id of the page put together
	err    string
}

var (
	followMu sync.Mutex
	follows  = map[string]*followJob{}
)

// FollowView is how far "Follow links" has come.
type FollowView struct {
	Read    int    `json:"read"`
	Planned int    `json:"planned"`
	Current string `json:"current"`
	Failed  int    `json:"failed"`
	Done    bool   `json:"done"`
	Result  string `json:"result"` // when done: the id to open with GetGrab
	Error   string `json:"error"`
}

// StartFollow starts reading the pages that page id links to (in the
// background). Ask FollowStatus how it goes; StopFollow keeps what was read.
func (a *App) StartFollow(id string, opts grab.FollowOptions) (string, error) {
	s, err := a.session(id)
	if err != nil {
		return "", err
	}
	if opts.Under != "" {
		if u, err := url.Parse(opts.Under); err != nil || (u.Scheme != "http" && u.Scheme != "https") {
			return "", errors.New("\"Only pages under\" must be a web address.")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	job := &followJob{cancel: cancel}
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	jid := hex.EncodeToString(b)
	followMu.Lock()
	follows[jid] = job
	followMu.Unlock()
	go func() {
		defer cancel()
		p, err := grab.Follow(ctx, a.reader(s), s.page, opts, func(pr grab.Progress) {
			job.mu.Lock()
			job.pr = pr
			job.mu.Unlock()
		})
		job.mu.Lock()
		defer job.mu.Unlock()
		if err != nil {
			job.err = err.Error()
		} else {
			job.result = a.keep(&grabSession{page: p, cookie: s.cookie, userAgent: s.userAgent, fromBrowser: s.fromBrowser, when: time.Now()})
		}
		job.done = true
	}()
	return jid, nil
}

// FollowStatus says how far a "Follow links" has come.
func (a *App) FollowStatus(job string) (FollowView, error) {
	followMu.Lock()
	j := follows[job]
	followMu.Unlock()
	if j == nil {
		return FollowView{}, errors.New("This is not running any more.")
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	v := FollowView{Read: j.pr.Read, Planned: j.pr.Planned, Current: j.pr.Current, Failed: j.pr.Failed, Done: j.done, Result: j.result, Error: j.err}
	if j.done {
		followMu.Lock()
		delete(follows, job)
		followMu.Unlock()
	}
	return v, nil
}

// StopFollow stops reading more pages; what was read is kept.
func (a *App) StopFollow(job string) {
	followMu.Lock()
	j := follows[job]
	followMu.Unlock()
	if j != nil {
		j.cancel()
	}
}

// SaveStatus says how the saving of page id goes.
func (a *App) SaveStatus(id string) (grab.SaveProgress, error) {
	s, err := a.session(id)
	if err != nil {
		return grab.SaveProgress{}, err
	}
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	return s.saving, nil
}

// StopSave ends the saving of page id quickly; what was saved is kept.
func (a *App) StopSave(id string) {
	s, err := a.session(id)
	if err != nil {
		return
	}
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	if s.stopSave != nil {
		s.stopped = true
		s.stopSave()
	}
}
