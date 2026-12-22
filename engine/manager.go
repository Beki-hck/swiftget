package engine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"golang.org/x/time/rate"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"swiftget/internal/drive"
)

const (
	partSuffix  = ".sgpart"
	historySize = 120 // 60 seconds at 2 samples a second
	mapCells    = 160
)

// Options are knobs mostly used by the tests.
type Options struct {
	DataDir      string           // where downloads.json and settings.json live
	SafeStart    bool             // nothing starts by itself (SwiftGet crashed more than once in a row)
	MinSplit     int64            // smallest part worth splitting (default 1 MB)
	BufSize      int              // read buffer per connection (default 64 KB)
	StallTimeout time.Duration    // no bytes for this long = reconnect (default 30 s)
	MaxRetries   int              // tries in a row without progress before giving up (default 15)
	RetryBase    time.Duration    // first wait before retrying (default 1 s, doubles up to 30 s)
	Scanner      Scanner          // default DefenderScan
	Video        VideoTool        // yt-dlp + ffmpeg (nil = no video downloads)
	Torrent      TorrentTool      // torrents (nil = no torrents)
	Client       *http.Client     // default newClient()
	Tick         time.Duration    // how often speed is measured (default 500 ms)
	Limiter      *rate.Limiter    // the speed limit all downloads share (default NewLimiter(); give bt the same one)
	Now          func() time.Time // the clock (tests set it; default time.Now)
	Minute       time.Duration    // how long "a minute" is for "stop recording after" (tests shorten it)
}

// Manager runs all downloads.
type Manager struct {
	opt      Options
	client   *http.Client
	mu       sync.Mutex
	settings Settings
	saveMu   sync.Mutex  // one settings-file write at a time
	logins   []Login     // sites with a username and password (logins.go)
	list     []*Download // newest first
	jobs     map[string]*job
	closing  bool
	saveCh   chan struct{}
	stopCh   chan struct{}
	wg       sync.WaitGroup // background loops

	// speed figures, guarded by mu
	speeds   map[string]float64
	history  []float64
	total    float64
	today    int64
	todayDay string

	probing map[string]bool // asking downloads whose size and name are still being found

	recovered []string // saved files found damaged at the start, and what was done (readKept)

	limiter   *rate.Limiter // shared speed limit
	schedOpen bool          // downloads may run now (the schedule), mu
	hold      string        // every download waits, and why (a full-screen game), mu

	// OnUpdate, if set, is called twice a second with the latest picture.
	OnUpdate func(Snapshot)
}

// New loads saved downloads and settings and starts the background loops.
// Downloads that were running when the app closed start again by themselves.
func New(opt Options) (*Manager, error) {
	if opt.MinSplit <= 0 {
		opt.MinSplit = 1 << 20
	}
	if opt.BufSize <= 0 {
		opt.BufSize = 64 << 10
	}
	if opt.StallTimeout <= 0 {
		opt.StallTimeout = 30 * time.Second
	}
	if opt.MaxRetries <= 0 {
		opt.MaxRetries = 15
	}
	if opt.RetryBase <= 0 {
		opt.RetryBase = time.Second
	}
	if opt.Scanner == nil {
		opt.Scanner = DefenderScan
	}
	if opt.Tick <= 0 {
		opt.Tick = 500 * time.Millisecond
	}
	if opt.DataDir == "" {
		return nil, errors.New("no data folder given")
	}
	if err := os.MkdirAll(opt.DataDir, 0o755); err != nil {
		return nil, err
	}
	m := &Manager{
		opt:     opt,
		client:  opt.Client,
		jobs:    map[string]*job{},
		saveCh:  make(chan struct{}, 1),
		stopCh:  make(chan struct{}),
		speeds:  map[string]float64{},
		probing: map[string]bool{},
		history: make([]float64, historySize),
	}
	if m.client == nil {
		m.client = newClient()
	}
	m.client = m.withLogins(m.client)
	if opt.Now == nil {
		m.opt.Now = time.Now
	}
	m.limiter = opt.Limiter
	if m.limiter == nil {
		m.limiter = NewLimiter()
	}
	m.loadSettings()
	m.loadLogins()
	setRate(m.limiter, effectiveLimit(m.settings))
	m.schedOpen = scheduleOpen(m.settings, m.opt.Now())
	if err := m.loadList(); err != nil {
		return nil, err
	}
	for _, d := range m.list {
		if d.Status == StatusAsking && d.Suggested == "" {
			m.lookAhead(d)
		}
	}
	m.wg.Add(2)
	go m.saveLoop()
	go m.tickLoop()
	m.mu.Lock()
	m.scheduleLocked()
	m.mu.Unlock()
	return m, nil
}

// ---------- saving and loading ----------

type savedState struct {
	Downloads []*Download `json:"downloads"`
	Today     int64       `json:"today"`
	TodayDay  string      `json:"todayDay"`
}

func (m *Manager) listPath() string     { return filepath.Join(m.opt.DataDir, "downloads.json") }
func (m *Manager) settingsPath() string { return filepath.Join(m.opt.DataDir, "settings.json") }

func defaultDownloadDir() string {
	if drive.PreferD() {
		return `D:\Downloads`
	}
	if h, err := os.UserHomeDir(); err == nil {
		return filepath.Join(h, "Downloads")
	}
	return "Downloads"
}

func (m *Manager) loadSettings() {
	s := Settings{DownloadDir: defaultDownloadDir(), Connections: 8, MaxActive: 3, ScanFiles: true, AskWhere: true}
	m.readKept(m.settingsPath(), "settings", func(b []byte) error {
		t := s
		err := json.Unmarshal(b, &t)
		if err == nil {
			s = t
		}
		return err
	})
	s.normalize()
	if s.DownloadDir == "" {
		s.DownloadDir = defaultDownloadDir()
	}
	m.settings = s
}

func (m *Manager) loadList() error {
	var st savedState
	if _, err := os.Stat(m.listPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err // there, but cannot be read (not a broken file: do not touch it)
	}
	m.readKept(m.listPath(), "list", func(b []byte) error {
		var t savedState
		err := json.Unmarshal(b, &t)
		if err == nil {
			st = t
		}
		return err
	})
	for _, d := range st.Downloads {
		if d == nil || d.ID == "" {
			continue
		}
		if d.Status == StatusRunning || d.Status == StatusChecking {
			d.Status = StatusWaiting // was busy when the app closed: carry on
		}
		if m.opt.SafeStart && (d.Status == StatusWaiting || d.Status == StatusLink) {
			d.Status = StatusPaused // SwiftGet crashed more than once: nothing starts by itself
		}
		m.list = append(m.list, d)
	}
	m.today, m.todayDay = st.Today, st.TodayDay
	return nil
}

// writeKept is writeFileAtomic that keeps the copy before as <path>.bak. If the
// file is ever found broken (a disk problem, a power cut at a bad moment),
// readKept uses that copy instead of starting empty.
func writeKept(path string, data []byte) error {
	if _, err := os.Stat(path); err == nil {
		_ = os.Remove(path + ".bak")
		_ = os.Rename(path, path+".bak")
	}
	return writeFileAtomic(path, data)
}

// readKept reads a file written by writeKept with use (which says whether it
// could make sense of it). A broken file is kept as <path>.broken and the copy
// before it is used; what happened is noted for the window (Recovered). It
// returns whether something was read.
func (m *Manager) readKept(path, what string, use func([]byte) error) bool {
	b, err := os.ReadFile(path)
	if err == nil && use(b) == nil {
		return true
	}
	missing := errors.Is(err, os.ErrNotExist)
	if !missing {
		_ = os.Remove(path + ".broken")
		_ = os.Rename(path, path+".broken")
	}
	if bb, berr := os.ReadFile(path + ".bak"); berr == nil && use(bb) == nil {
		if !missing { // (missing: closed between the two renames of writeKept, nothing was lost)
			m.recovered = append(m.recovered, "Your "+what+" file was damaged, so SwiftGet used its copy from a moment before.")
		}
		_ = writeFileAtomic(path, bb)
		return true
	}
	if !missing {
		m.recovered = append(m.recovered, "Your "+what+" file was damaged and had no good copy, so SwiftGet started a new one. The damaged file is kept as "+filepath.Base(path)+".broken.")
	}
	return false
}

// Recovered says which saved files were found damaged at the start and what was done.
func (m *Manager) Recovered() []string { return append([]string(nil), m.recovered...) }

// writeFileAtomic writes to a temporary file and then swaps it in, so a crash
// in the middle never leaves a half-written file.
func writeFileAtomic(path string, data []byte) error {
	tmp := path + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// saveNow writes the list to disk. The copy is taken first, then every open
// download file is flushed to disk, then the copy is written: so the saved
// progress never claims bytes that are not really on the disk.
func (m *Manager) saveNow() {
	m.mu.Lock()
	st := savedState{Today: m.today, TodayDay: m.todayDay}
	for _, d := range m.list {
		c := d.copy()
		st.Downloads = append(st.Downloads, &c)
	}
	var files []*os.File
	for _, j := range m.jobs {
		if j.file != nil {
			files = append(files, j.file)
		}
	}
	m.mu.Unlock()
	for _, f := range files {
		_ = f.Sync() // may fail if the job just closed it; harmless
	}
	b, err := json.MarshalIndent(st, "", " ")
	if err == nil {
		_ = writeKept(m.listPath(), b)
	}
}

func (m *Manager) requestSave() {
	select {
	case m.saveCh <- struct{}{}:
	default:
	}
}

func (m *Manager) saveLoop() {
	defer m.wg.Done()
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-m.stopCh:
			return
		case <-m.saveCh:
			m.saveNow()
		case <-t.C:
			m.mu.Lock()
			busy := len(m.jobs) > 0
			m.mu.Unlock()
			if busy {
				m.saveNow()
			}
		}
	}
}

// ---------- speed ----------

func (m *Manager) tickLoop() {
	defer m.wg.Done()
	t := time.NewTicker(m.opt.Tick)
	defer t.Stop()
	last := time.Now()
	for {
		select {
		case <-m.stopCh:
			return
		case now := <-t.C:
			secs := now.Sub(last).Seconds()
			last = now
			if secs <= 0 {
				continue
			}
			m.mu.Lock()
			m.checkScheduleLocked(m.opt.Now())
			day := now.Format("2006-01-02")
			if day != m.todayDay {
				m.todayDay, m.today = day, 0
			}
			total := 0.0
			for id, j := range m.jobs {
				n := j.bytes.Swap(0)
				m.today += n
				inst := float64(n) / secs
				// Smooth the number so it does not jump around.
				sp := m.speeds[id]*0.6 + inst*0.4
				m.speeds[id] = sp
				total += sp
				for _, w := range j.workers {
					wn := w.bytes.Swap(0)
					w.speed = w.speed*0.6 + float64(wn)/secs*0.4
				}
			}
			for id := range m.speeds {
				if _, ok := m.jobs[id]; !ok {
					delete(m.speeds, id)
				}
			}
			m.total = total
			m.learnPeakLocked(total)
			copy(m.history, m.history[1:])
			m.history[len(m.history)-1] = total
			cb := m.OnUpdate
			var snap Snapshot
			if cb != nil {
				snap = m.snapshotLocked()
			}
			m.mu.Unlock()
			if cb != nil {
				cb(snap)
			}
		}
	}
}

// ---------- the picture for the window ----------

// SetOnUpdate sets the function called twice a second with the latest picture.
func (m *Manager) SetOnUpdate(f func(Snapshot)) {
	m.mu.Lock()
	m.OnUpdate = f
	m.mu.Unlock()
}

// Snapshot returns the current picture.
func (m *Manager) Snapshot() Snapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.snapshotLocked()
}

func (m *Manager) snapshotLocked() Snapshot {
	// Empty lists must be [] (not null) for the window.
	s := Snapshot{Downloads: []View{}, TotalSpeed: m.total, History: append([]float64(nil), m.history...), Today: m.today,
		SpeedLimit: effectiveLimit(m.settings), SpeedMode: m.settings.SpeedMode, Outside: !m.schedOpen, Held: m.hold}
	if m.settings.ScheduleOn {
		s.Schedule = m.settings.ScheduleFrom + "-" + m.settings.ScheduleTo
	}
	for _, d := range m.list {
		s.Downloads = append(s.Downloads, m.viewLocked(d))
		switch d.Status {
		case StatusRunning, StatusChecking:
			s.Running++
		case StatusWaiting, StatusLink:
			s.Waiting++
		}
	}
	return s
}

func (m *Manager) viewLocked(d *Download) View {
	v := View{
		ID: d.ID, URL: d.URL, FileName: d.FileName, Dir: d.Dir, SavedAs: d.SavedAs,
		Size: d.Size, Downloaded: d.Downloaded(), Status: d.Status, Error: d.Error, Note: d.Note, Limit: d.Limit,
		Resumable: d.Resumable, SHA256: d.SHA256, Scan: d.Scan, ScanDetail: d.ScanDetail,
		Risky: d.Risky, Retries: d.Retries, Added: d.Added, Finished: d.Finished, ETA: -1,
	}
	if v.FileName == "" && d.NameHint != "" {
		v.FileName = cleanFileName(d.NameHint)
	}
	if v.FileName == "" && d.Suggested != "" {
		v.FileName = d.Suggested
	}
	if v.FileName == "" {
		v.FileName = fileNameFrom("", d.URL, "")
	}
	v.FromBrowser = d.FromBrowser
	v.Page, v.Set, v.Unpacked, v.OpenWhenDone = d.Page, d.Set, d.Unpacked, d.OpenWhenDone
	if d.Video != nil {
		videoView(d, &v)
	}
	if d.Torrent != nil {
		m.torrentView(d, &v)
		return v
	}
	v.Category = Category(v.FileName)
	if u, err := url.Parse(d.URL); err == nil {
		v.Host = strings.TrimPrefix(u.Hostname(), "www.")
	}
	j := m.jobs[d.ID]
	if j != nil {
		v.Speed = m.speeds[d.ID]
		if v.Speed > 1 && v.Size > 0 {
			v.ETA = int64(float64(v.Size-v.Downloaded) / v.Speed)
		}
		for i, w := range j.workers {
			if w.seg < 0 || w.seg >= len(d.Segments) {
				continue
			}
			sg := d.Segments[w.seg]
			v.Workers = append(v.Workers, WorkerView{N: i + 1, Speed: w.speed, From: sg.Next(), To: sg.End, Retries: w.retries})
		}
	}
	v.Map = buildMap(d, j)
	return v
}

// buildMap squeezes the file into 160 squares: 2 = done, 1 = a connection is
// filling it now, 0 = still to get.
func buildMap(d *Download, j *job) []byte {
	cells := make([]byte, mapCells)
	if d.Status == StatusDone {
		for i := range cells {
			cells[i] = 2
		}
		return cells
	}
	if d.Size <= 0 || len(d.Segments) == 0 {
		return cells
	}
	per := float64(d.Size) / mapCells
	// done bytes per cell
	doneIn := make([]float64, mapCells)
	addRange := func(a, b int64) { // [a, b)
		for a < b {
			c := int(float64(a) / per)
			if c >= mapCells {
				c = mapCells - 1
			}
			cellEnd := int64(float64(c+1) * per)
			if c == mapCells-1 {
				cellEnd = d.Size
			}
			if cellEnd <= a {
				cellEnd = a + 1
			}
			hi := b
			if cellEnd < hi {
				hi = cellEnd
			}
			doneIn[c] += float64(hi - a)
			a = hi
		}
	}
	for _, s := range d.Segments {
		addRange(s.Start, s.Start+s.Done)
	}
	for c := range cells {
		if doneIn[c] >= per-1 {
			cells[c] = 2
		}
	}
	if j != nil {
		for _, w := range j.workers {
			if w.seg < 0 || w.seg >= len(d.Segments) {
				continue
			}
			sg := d.Segments[w.seg]
			if sg.Remaining() <= 0 {
				continue
			}
			c := int(float64(sg.Next()) / per)
			if c >= 0 && c < mapCells && cells[c] != 2 {
				cells[c] = 1
			}
		}
	}
	return cells
}

// ---------- actions from the window ----------

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Add puts a new link in the queue and returns its id.
func (m *Manager) Add(rawURL string) (string, error) {
	return m.AddWith(AddOptions{URL: rawURL})
}

// AddWith is Add with the extra details a browser sends (login cookies,
// the page the link was on, the browser's chosen file name).
func (m *Manager) AddWith(o AddOptions) (string, error) {
	if o.Torrent != nil {
		return m.addTorrent(o)
	}
	rawURL := strings.TrimSpace(o.URL)
	u, err := url.Parse(rawURL)
	if err != nil || !WebLink(u) {
		return "", errors.New("This is not a download link. Links must start with http://, https:// or ftp://.")
	}
	if p, ok := u.User.Password(); ok && u.User.Username() != "" {
		// Keep the login locked away, not in the list.
		m.rememberLogin(u.Hostname(), u.User.Username(), p)
		u.User = nil
		rawURL = u.String()
		o.URL = rawURL
	}
	clean := func(s string, max int) string {
		s = strings.Map(func(r rune) rune {
			if r == '\r' || r == '\n' || r == 0 {
				return -1 // no header tricks
			}
			return r
		}, strings.TrimSpace(s))
		if len(s) > max {
			return ""
		}
		return s
	}
	d := &Download{ID: newID(), URL: rawURL, Size: -1, Status: StatusWaiting, Added: time.Now(),
		Referer: clean(o.Referer, 4096), Cookie: clean(o.Cookie, 32768), UserAgent: clean(o.UserAgent, 512),
		NameHint: clean(o.FileName, 1024), From: clean(o.From, 4096)}
	if d.Cookie != "" {
		d.CookieHost = strings.ToLower(u.Hostname())
	}
	d.FromBrowser = d.Referer != "" || d.Cookie != "" || d.UserAgent != "" || d.NameHint != ""
	if strings.HasPrefix(strings.ToLower(d.Referer), "javascript:") {
		d.Referer = ""
	}
	m.mu.Lock()
	if m.closing {
		m.mu.Unlock()
		return "", errors.New("SwiftGet is closing")
	}
	if dir := strings.TrimSpace(o.Dir); dir != "" {
		if !filepath.IsAbs(dir) {
			m.mu.Unlock()
			return "", errors.New("The folder must be a full path, like D:\\Downloads.")
		}
		d.Dir = filepath.Clean(dir)
	}
	if o.HostPage {
		d.Page, d.Set, d.Status = rawURL, clean(o.Set, 200), StatusLink
		for _, mu := range o.Mirrors {
			if x, err := url.Parse(strings.TrimSpace(mu)); err == nil && (x.Scheme == "https" || x.Scheme == "http") && x.Host != "" && len(d.Mirrors) < 10 {
				d.Mirrors = append(d.Mirrors, x.String())
			}
		}
		d.Note = "Waiting for its turn to get the link from " + strings.TrimPrefix(u.Hostname(), "www.") + "."
	}
	if o.Video != nil {
		v := *o.Video
		v.Page, v.Formats, v.Streams, v.Step, v.Whole = rawURL, "", nil, 0, false
		v.Title = clean(v.Title, 500)
		ext := ".mp4"
		switch v.Audio {
		case "mp3":
			ext = ".mp3"
		case "m4a":
			ext = ".m4a"
		case "":
		default:
			m.mu.Unlock()
			return "", errors.New("unknown sound format " + v.Audio)
		}
		name := cleanFileName(strings.TrimSpace(d.NameHint))
		if name == "" {
			name = cleanFileName(v.Title)
		}
		if name == "" {
			name = "Video"
		}
		name = strings.TrimSuffix(name, filepath.Ext(name)) + ext
		if d.Dir == "" {
			d.Dir = pickDir(m.settings, name, rawURL)
		}
		taken := map[string]bool{}
		for _, x := range m.list {
			if x.FileName != "" {
				taken[strings.ToLower(filepath.Join(x.Dir, x.FileName))] = true
			}
		}
		d.FileName = uniqueName(d.Dir, name, taken)
		d.NameHint = ""
		d.Set = clean(o.Set, 200)
		d.Video = &v
		d.FromBrowser = false
	}
	if d.Set == "" {
		d.Set = clean(o.Set, 200)
	}
	if o.Ask && m.settings.AskWhere && d.Dir == "" && !o.HostPage {
		d.Status = StatusAsking
		m.lookAhead(d)
	}
	m.list = append([]*Download{d}, m.list...)
	m.scheduleLocked()
	m.mu.Unlock()
	m.requestSave()
	return d.ID, nil
}

func (m *Manager) find(id string) *Download {
	for _, d := range m.list {
		if d.ID == id {
			return d
		}
	}
	return nil
}

// Pause stops a download; it keeps what it has and can resume later.
func (m *Manager) Pause(id string) {
	m.mu.Lock()
	d := m.find(id)
	if d != nil {
		switch d.Status {
		case StatusWaiting, StatusLink:
			d.Status = StatusPaused
		case StatusRunning:
			if j := m.jobs[id]; j != nil {
				if d.Video != nil && d.Video.Live {
					j.stopRecording() // a live stream: end the recording and keep it
					d.Note = "Finishing the recording…"
				} else {
					j.stop(stopPause)
				}
			}
		}
	}
	m.mu.Unlock()
	m.requestSave()
}

// Resume puts a paused or failed download back in the queue.
func (m *Manager) Resume(id string) {
	m.mu.Lock()
	d := m.find(id)
	if d != nil && (d.Status == StatusPaused || d.Status == StatusError) {
		d.Status = d.queued()
		d.Error = ""
		m.scheduleLocked()
	}
	m.mu.Unlock()
	m.requestSave()
}

// PauseAll pauses every download that is running or waiting.
func (m *Manager) PauseAll() {
	m.mu.Lock()
	ids := []string{}
	for _, d := range m.list {
		if d.Status == StatusRunning || d.Status == StatusWaiting || d.Status == StatusLink {
			ids = append(ids, d.ID)
		}
	}
	m.mu.Unlock()
	for _, id := range ids {
		m.Pause(id)
	}
}

// ResumeAll resumes every paused or failed download.
func (m *Manager) ResumeAll() {
	m.mu.Lock()
	for _, d := range m.list {
		if d.Status == StatusPaused || d.Status == StatusError {
			d.Status = d.queued()
			d.Error = ""
		}
	}
	m.scheduleLocked()
	m.mu.Unlock()
	m.requestSave()
}

// Remove takes a download off the list. With deleteFile it also deletes the
// file (finished or not). Without it, an unfinished part file is deleted
// anyway, because it is useless on its own.
func (m *Manager) Remove(id string, deleteFile bool) {
	m.mu.Lock()
	d := m.find(id)
	if d == nil {
		m.mu.Unlock()
		return
	}
	j := m.jobs[id]
	if j != nil {
		j.stop(stopRemove)
	}
	m.mu.Unlock()
	if j != nil {
		<-j.finished
	}
	m.mu.Lock()
	for i, x := range m.list {
		if x.ID == id {
			m.list = append(m.list[:i], m.list[i+1:]...)
			break
		}
	}
	var parts []string
	if d.FileName != "" && d.Dir != "" && d.Torrent == nil {
		parts = allParts(d)
	}
	saved := d.SavedAs
	tor := d.Torrent != nil
	m.scheduleLocked()
	m.mu.Unlock()
	if tor {
		if m.opt.Torrent != nil {
			m.opt.Torrent.Drop(d.Torrent.InfoHash, true)
		}
		removeTorrentFiles(d, deleteFile)
		m.requestSave()
		return
	}
	for _, p := range parts {
		_ = os.Remove(p)
	}
	if deleteFile && saved != "" {
		_ = os.Remove(saved)
	}
	m.requestSave()
}

// ChangeLink gives a download a fresh link (for example when the old one
// expired). The new link must be for a file of the same size; then the
// download carries on from where it stopped.
func (m *Manager) ChangeLink(id, newURL string) error {
	return m.ChangeLinkWith(id, AddOptions{URL: newURL})
}

// fromChrome: the extension sent it (it always says which browser it is).
func (o AddOptions) fromChrome() bool { return o.UserAgent != "" }

var copyNumber = regexp.MustCompile(` ?\(\d+\)$`)

// sameName: one of these names is the download's own, apart from a "(1)".
func sameName(d *Download, names ...string) bool {
	plain := func(s string) string {
		s = strings.ToLower(cleanFileName(s))
		ext := filepath.Ext(s)
		return copyNumber.ReplaceAllString(strings.TrimSuffix(s, ext), "") + ext
	}
	for _, have := range []string{d.FileName, d.NameHint, d.Suggested} {
		for _, n := range names {
			if have != "" && n != "" && plain(have) == plain(n) {
				return true
			}
		}
	}
	return false
}

// ChangeLinkWith is ChangeLink with what Chrome sent along (page, cookies,
// browser name), as IDM's "Refresh download address" does: the person opens
// the page again and clicks the download there. A running download is paused
// first.
func (m *Manager) ChangeLinkWith(id string, o AddOptions) error {
	if d, ok := m.Get(id); ok && d.Torrent != nil {
		return errors.New("A torrent has no link to change.")
	}
	newURL := strings.TrimSpace(o.URL)
	u, err := url.Parse(newURL)
	if err != nil || !WebLink(u) {
		return errors.New("This is not a download link. Links must start with http://, https:// or ftp://.")
	}
	m.mu.Lock()
	d := m.find(id)
	if d == nil {
		m.mu.Unlock()
		return errors.New("That download is not in the list any more.")
	}
	if d.Video != nil {
		m.mu.Unlock()
		return errors.New("A video gets fresh links from its page by itself: just press Resume.")
	}
	if d.Status == StatusDone {
		m.mu.Unlock()
		return errors.New("This download is already finished.")
	}
	if !o.fromChrome() && newURL == d.URL {
		m.mu.Unlock()
		return errors.New("This is the link it already has. Open the page the download came from, copy a new link there and paste it here.")
	}
	wasRunning := d.Status == StatusRunning || d.Status == StatusChecking
	if wasRunning {
		j := m.jobs[id]
		m.mu.Unlock()
		m.Pause(id)
		if j != nil {
			select {
			case <-j.finished:
			case <-time.After(20 * time.Second):
				return errors.New("The download did not stop in time; pause it and try again.")
			}
		}
		m.mu.Lock()
		d = m.find(id)
		if d == nil {
			m.mu.Unlock()
			return errors.New("That download is not in the list any more.")
		}
		if d.Status == StatusDone {
			m.mu.Unlock()
			return errors.New("This download is already finished.")
		}
	}
	if d.Status != StatusPaused && d.Status != StatusError && d.Status != StatusWaiting && d.Status != StatusLink {
		m.mu.Unlock()
		return errors.New("Pause the download first, then change its link.")
	}
	before := d.Status
	d.Status = StatusPaused // keep the queue from starting it while we check
	oldSize := d.Size
	hdr := d.extra()
	if o.Referer != "" {
		hdr.Referer = o.Referer
	}
	if o.UserAgent != "" {
		hdr.UserAgent = o.UserAgent
	}
	if o.Cookie != "" {
		hdr.Cookie, hdr.CookieHost = o.Cookie, u.Hostname()
	}
	m.mu.Unlock()

	putBack := func() {
		if d.Status != StatusPaused {
			return // started, paused or removed by the person meanwhile
		}
		d.Status = before
		if wasRunning {
			d.Status = StatusWaiting // it was running: it goes on with the old link
		}
		m.scheduleLocked()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	info, err := probe(ctx, m.client, newURL, hdr)
	m.mu.Lock()
	defer m.mu.Unlock()
	if err != nil {
		putBack()
		return errors.New(friendly(err))
	}
	if m.find(id) == nil {
		return errors.New("That download is not in the list any more.")
	}
	if d.Status != StatusPaused {
		return errors.New("The download was started while the link was being checked. Pause it and try again.")
	}
	if info.HTML {
		putBack()
		return errors.New("This link opens a web page, not the file. Copy the link of the download button itself, or use Open the page in Chrome.")
	}
	done := d.Downloaded()
	switch {
	case oldSize > 0 && info.Size == oldSize:
	case done == 0 || oldSize <= 0:
		// Nothing to carry on with, so a new copy of the file may have another
		// size (a site that makes the file again). A click in Chrome could be
		// any download, so there the name has to be the same.
		if o.fromChrome() && !sameName(d, info.FileName, o.FileName) {
			putBack()
			return errors.New("This is a different file (the name does not match).")
		}
		d.Segments, d.Size = nil, -1
		done = 0
	case info.Size < 0:
		putBack()
		return errors.New("This site does not say how big the file is, so SwiftGet cannot be sure it is the same one. Add it as a new download instead.")
	default:
		putBack()
		return errors.New("This link is for a different file (the size does not match), so it cannot continue the old download. Add it as a new download instead.")
	}
	if !info.Resumable && done > restartMax {
		putBack()
		return errors.New("This link can only start the file from the beginning, and a lot of it is already here. Add it as a new download if you want that.")
	}
	Logf("#%s got a fresh link: %s (%s of it is here)", d.ID, newURL, sizeLog(done))
	d.URL = newURL
	d.relinked = done > 0 // the size is enough: a fresh link often has new marks (ETag, date)
	d.FinalURL = info.FinalURL
	d.ETag = info.ETag
	d.LastModified = info.LastModified
	d.Resumable = info.Resumable
	d.Referer, d.UserAgent, d.Cookie, d.CookieHost = hdr.Referer, hdr.UserAgent, hdr.Cookie, hdr.CookieHost
	d.Error = ""
	d.Note = "Got a fresh link. It starts from the beginning."
	if done > 0 && info.Resumable {
		d.Note = "Got a fresh link. It carries on from where it stopped."
	}
	if o.From != "" {
		d.From = o.From
	}
	d.Status = StatusWaiting
	m.scheduleLocked()
	m.requestSave()
	return nil
}

// Settings returns the current settings.
// DataDir is the folder of SwiftGet's own files (list, settings).
func (m *Manager) DataDir() string { return m.opt.DataDir }

func (m *Manager) Settings() Settings {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.settings
}

// SetSettings saves new settings. They apply to downloads that start after this.
func (m *Manager) SetSettings(s Settings) (Settings, error) {
	s.normalize()
	s.DownloadDir = strings.TrimSpace(s.DownloadDir)
	if s.DownloadDir == "" || !filepath.IsAbs(s.DownloadDir) {
		return m.Settings(), errors.New("Choose a full folder path, like D:\\Downloads.")
	}
	if err := os.MkdirAll(s.DownloadDir, 0o755); err != nil {
		return m.Settings(), errors.New("Cannot use that folder: " + err.Error())
	}
	if s.ScheduleOn && (!ValidClock(s.ScheduleFrom) || !ValidClock(s.ScheduleTo)) {
		return m.Settings(), errors.New("Write the times like 01:00 and 07:00.")
	}
	if s.SpeedLimit < 0 {
		s.SpeedLimit = 0
	}
	if err := cleanRules(&s); err != nil {
		return m.Settings(), err
	}
	m.mu.Lock()
	if s.LinePeak < m.settings.LinePeak {
		s.LinePeak = m.settings.LinePeak // measured here, not chosen
	}
	m.settings = s
	setRate(m.limiter, effectiveLimit(s))
	m.schedOpen = !scheduleOpen(s, m.opt.Now()) // so the check below acts
	m.checkScheduleLocked(m.opt.Now())
	m.mu.Unlock()
	if err := m.saveSettings(s); err != nil {
		return s, err
	}
	return s, nil
}

// Get returns a copy of one download (used by the window and the tests).
func (m *Manager) Get(id string) (Download, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.find(id)
	if d == nil {
		return Download{}, false
	}
	return d.copy(), true
}

// Wait blocks until the download is done, failed or paused, or the timeout passes.
func (m *Manager) Wait(id string, timeout time.Duration) (Download, bool) {
	end := time.Now().Add(timeout)
	for time.Now().Before(end) {
		d, ok := m.Get(id)
		if !ok {
			return d, false
		}
		if d.Status == StatusDone || d.Status == StatusError || d.Status == StatusPaused {
			return d, true
		}
		time.Sleep(20 * time.Millisecond)
	}
	d, _ := m.Get(id)
	return d, false
}

// Close pauses everything safely and saves. Downloads that were running are
// saved as "waiting", so they start again by themselves next time.
func (m *Manager) Close() {
	m.mu.Lock()
	if m.closing {
		m.mu.Unlock()
		return
	}
	m.closing = true
	var js []*job
	for _, j := range m.jobs {
		j.stop(stopClose)
		js = append(js, j)
	}
	m.mu.Unlock()
	for _, j := range js {
		<-j.finished
	}
	close(m.stopCh)
	m.wg.Wait()
	m.saveNow()
	_ = m.saveSettings(m.Settings()) // the best speed seen
}

// scheduleLocked starts waiting downloads while there are free slots.
// Oldest waiting first.
func (m *Manager) scheduleLocked() {
	if m.closing {
		return
	}
	if !m.schedOpen || m.hold != "" {
		note := m.hold
		if !m.schedOpen {
			note = scheduleNote(m.settings)
		}
		for _, d := range m.list {
			if d.Status == StatusWaiting {
				d.Note = note
			}
		}
		return
	}
	for _, d := range m.list {
		if d.Status == StatusWaiting && (strings.HasPrefix(d.Note, "Waiting for the time you set") || strings.HasPrefix(d.Note, holdWords)) {
			d.Note = ""
		}
	}
	running := len(m.jobs)
	var waiting []*Download
	for _, d := range m.list {
		if d.Status == StatusWaiting {
			waiting = append(waiting, d)
		}
	}
	// "Download next" first; then lower in the list first (the list shows the newest on top).
	pos := map[*Download]int{}
	for i, d := range m.list {
		pos[d] = i
	}
	sort.SliceStable(waiting, func(a, b int) bool {
		x, y := waiting[a], waiting[b]
		if !x.Next.Equal(y.Next) {
			return x.Next.After(y.Next)
		}
		return pos[x] > pos[y]
	})
	for _, d := range waiting {
		if running >= m.settings.MaxActive {
			break
		}
		m.startLocked(d)
		running++
	}
}

// SetGroup puts downloads in a group ("" takes them out of their group).
func (m *Manager) SetGroup(ids []string, name string) {
	name = groupName(name)
	m.mu.Lock()
	for _, id := range ids {
		if d := m.find(id); d != nil {
			d.Set = name
		}
	}
	m.mu.Unlock()
	m.requestSave()

}

// RenameGroup gives every download of a group a new group name.
func (m *Manager) RenameGroup(old, name string) {
	name = groupName(name)
	if old == "" || name == "" {
		return
	}
	m.mu.Lock()
	for _, d := range m.list {
		if d.Set == old {
			d.Set = name
		}
	}
	m.mu.Unlock()
	m.requestSave()

}

// groupName cleans a group's name (one line, at most 200 bytes).
func groupName(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 32 {
			return -1
		}
		return r
	}, strings.TrimSpace(s))
	if len(s) > 200 {
		s = strings.ToValidUTF8(s[:200], "")
	}
	return s
}
