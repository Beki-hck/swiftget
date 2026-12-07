package engine

import (
	"bytes"
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Torrents. A torrent is one download in the list: a folder (or one file)
// shared by many people at once. The TorrentTool (package bt) does the
// sharing; the engine keeps the list, the ticks (which files are wanted), the
// progress and the status, like any download.

// Torrent is what SwiftGet remembers about a torrent (saved with the list).
type Torrent struct {
	InfoHash string  `json:"infoHash"` // 40 hex letters
	Name     string  `json:"name"`
	Files    []TFile `json:"files"`
	Uploaded int64   `json:"uploaded,omitempty"` // shared with others, in all
}

// TFile is one file inside a torrent.
type TFile struct {
	Path string `json:"path"` // inside the torrent, "/" between folders
	Size int64  `json:"size"`
	Want bool   `json:"want"`
	Done int64  `json:"done,omitempty"`
	Lang string `json:"lang,omitempty"` // a language pack: "english", "french"... ("" = not one)
	Pad  bool   `json:"pad,omitempty"`  // filler the torrent needs; never shown
	// First: got before the other ticked files ("Get first" in Choose files).
	First bool `json:"first,omitempty"`
}

// firstSetter is a torrent program that can get some files first.
type firstSetter interface {
	SetFirst(infoHash string, first []bool)
}

func firstOfFiles(t *Torrent) []bool {
	out := make([]bool, len(t.Files))
	for i, f := range t.Files {
		out[i] = f.First
	}
	return out
}

// SetTorrentFirst marks the files of a torrent to get before the others.
func (m *Manager) SetTorrentFirst(id string, first []bool) error {
	m.mu.Lock()
	d := m.find(id)
	if d == nil || d.Torrent == nil || len(first) != len(d.Torrent.Files) {
		m.mu.Unlock()
		return errors.New("The list of files does not match this torrent.")
	}
	for i := range d.Torrent.Files {
		d.Torrent.Files[i].First = first[i]
	}
	hash, tool := d.Torrent.InfoHash, m.opt.Torrent
	m.mu.Unlock()
	if fs, ok := tool.(firstSetter); ok {
		fs.SetFirst(hash, first)
	}
	m.requestSave()
	return nil
}

// TorrentProgress is what the TorrentTool reports while it downloads.
type TorrentProgress struct {
	Down    int64   // data downloaded in this run so far (bytes)
	Up      int64   // data shared with others in this run so far (bytes)
	Peers   int     // people connected
	Seeders int     // of whom have the whole torrent
	Files   []int64 // bytes on disk, per file
	Map     []byte  // 160 squares: 0 still to get, 1 some of it, 2 done
}

// SeedInfo is how a finished torrent is being shared.
type SeedInfo struct {
	Seeding  bool    // still sharing
	Uploaded int64   // shared since it was added to SwiftGet this time
	Speed    float64 // bytes a second now
	Peers    int
}

// TorrentTool is what the engine needs from the torrent program (package bt).
type TorrentTool interface {
	// Run downloads the wanted files of the torrent into dir (its folder or
	// file is made inside dir). report is called about twice a second. It
	// returns nil when every wanted file is on disk (it then goes on sharing by
	// itself for a while), or the context's error when stopped.
	Run(ctx context.Context, infoHash, dir string, want []bool, report func(TorrentProgress)) error
	// SetWanted changes which files a running torrent downloads.
	SetWanted(infoHash string, want []bool)
	// Seed tells how a finished torrent is being shared.
	Seed(infoHash string) SeedInfo
	// Drop stops a torrent (also its sharing); forget also deletes what was
	// kept about it (its list of files).
	Drop(infoHash string, forget bool)
}

// TorrentView is what the window shows for a torrent.
type TorrentView struct {
	Peers    int     `json:"peers"`
	Seeders  int     `json:"seeders"`
	Up       float64 `json:"up"`       // sharing speed, bytes a second
	Uploaded int64   `json:"uploaded"` // shared in all
	Seeding  bool    `json:"seeding"`
	Files    int     `json:"files"` // files ticked
	All      int     `json:"all"`   // files in the torrent
	Media    int     `json:"media"` // ticked videos and sound files (they can be watched while downloading)
}

// IsMedia: a video or sound file (by its name).
func IsMedia(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".mp4", ".m4v", ".mkv", ".webm", ".avi", ".mov", ".wmv", ".flv", ".ts", ".m2ts", ".mpg", ".mpeg",
		".mp3", ".m4a", ".aac", ".flac", ".wav", ".ogg", ".opus":
		return true
	}
	return false
}

var errNoTorrentTool = &fatalError{"Torrents are not available in this copy of SwiftGet."}

// MagnetOf is a magnet link for a torrent.
func MagnetOf(infoHash, name string) string {
	// The usual form: the fingerprint first, written plainly ("urn:btih:..."),
	// so other torrent programs and people can read it.
	s := "magnet:?xt=urn:btih:" + infoHash
	if name != "" {
		s += "&dn=" + url.QueryEscape(name)
	}
	return s
}

func wantOf(t *Torrent) []bool {
	w := make([]bool, len(t.Files))
	for i, f := range t.Files {
		w[i] = f.Want && !f.Pad
	}
	return w
}

func wantedSize(t *Torrent) int64 {
	var n int64
	for _, f := range t.Files {
		if f.Want && !f.Pad {
			n += f.Size
		}
	}
	return n
}

func wantedDone(t *Torrent) int64 {
	var n int64
	for _, f := range t.Files {
		if f.Want && !f.Pad {
			n += min(f.Done, f.Size)
		}
	}
	return n
}

// torrentPath is where a file of the torrent is on disk.
func torrentPath(d *Download, f TFile) string {
	parts := strings.Split(f.Path, "/")
	if len(d.Torrent.Files) == 1 && len(parts) == 1 && parts[0] == d.Torrent.Name {
		return filepath.Join(d.Dir, cleanFileName(parts[0]))
	}
	out := []string{d.Dir, d.Torrent.Name}
	out = append(out, parts...)
	return filepath.Join(out...)
}

// runTorrent downloads the ticked files of a torrent.
func (j *job) runTorrent() error {
	m, d := j.m, j.d
	tool := m.opt.Torrent
	if tool == nil {
		return errNoTorrentTool
	}
	m.mu.Lock()
	ctx := j.ctx
	hash, dir := d.Torrent.InfoHash, d.Dir
	want := wantOf(d.Torrent)
	first := firstOfFiles(d.Torrent)
	d.SavedAs = ""
	d.Size = wantedSize(d.Torrent)
	d.Note = "Looking for people who share it…"
	m.mu.Unlock()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return &fatalError{"Could not make the folder: " + err.Error()}
	}
	if fs, ok := tool.(firstSetter); ok {
		fs.SetFirst(hash, first) // (not while holding m.mu)
	}

	var lastDown, lastUp int64
	start := time.Now()
	err := tool.Run(ctx, hash, dir, want, func(p TorrentProgress) {
		m.mu.Lock()
		defer m.mu.Unlock()
		if p.Down > lastDown {
			j.bytes.Add(p.Down - lastDown)
			lastDown = p.Down
		}
		if p.Up > lastUp {
			d.Torrent.Uploaded += p.Up - lastUp
			lastUp = p.Up
		}
		for i := range d.Torrent.Files {
			if i < len(p.Files) {
				d.Torrent.Files[i].Done = p.Files[i]
			}
		}
		d.Size = wantedSize(d.Torrent)
		done := wantedDone(d.Torrent)
		d.Segments = []Segment{{Start: 0, End: max(d.Size-1, 0), Done: done}}
		j.tmap = append(j.tmap[:0], p.Map...)
		j.peers, j.seeders = p.Peers, p.Seeders
		switch {
		case p.Peers == 0 && time.Since(start) > 45*time.Second:
			d.Note = "Nobody sharing it was found yet. SwiftGet keeps looking; torrents that few people share can take a while."
		case p.Peers == 0:
			d.Note = "Looking for people who share it…"
		default:
			d.Note = ""
		}
	})
	if err != nil {
		return err
	}
	m.mu.Lock()
	d.SavedAs = torrentTarget(d)
	d.Size = wantedSize(d.Torrent)
	d.Segments = []Segment{{Start: 0, End: max(d.Size-1, 0), Done: d.Size}}
	d.Note = ""
	// (The bits of unticked files are cleared by the TorrentTool when it stops sharing.)
	m.mu.Unlock()
	m.requestSave()
	return nil
}

// torrentTarget is the torrent's folder (or its one file) on disk.
func torrentTarget(d *Download) string {
	t := d.Torrent
	if len(t.Files) == 1 && !strings.Contains(t.Files[0].Path, "/") && t.Files[0].Path == t.Name {
		return torrentPath(d, t.Files[0])
	}
	return filepath.Join(d.Dir, t.Name)
}

// torrentView fills in what the window shows for a torrent. Called with m.mu held.
func (m *Manager) torrentView(d *Download, v *View) {
	t := d.Torrent
	tv := &TorrentView{Uploaded: t.Uploaded}
	for _, f := range t.Files {
		if f.Pad {
			continue
		}
		tv.All++
		if f.Want {
			tv.Files++
			if IsMedia(f.Path) {
				tv.Media++
			}
		}
	}
	v.Size = wantedSize(t)
	v.Downloaded = wantedDone(t)
	if j := m.jobs[d.ID]; j != nil {
		tv.Peers, tv.Seeders = j.peers, j.seeders
		if len(j.tmap) == 160 {
			v.Map = append([]byte(nil), j.tmap...)
		}
	} else if d.Status == StatusDone {
		v.Map = bytes.Repeat([]byte{2}, 160)
	} else {
		v.Map = fileMap(t)
	}
	if j := m.jobs[d.ID]; j == nil && d.Status == StatusDone && m.opt.Torrent != nil {
		s := m.opt.Torrent.Seed(t.InfoHash)
		tv.Seeding, tv.Up, tv.Peers = s.Seeding, s.Speed, s.Peers
	}
	v.Torrent = tv
	v.URL = MagnetOf(t.InfoHash, t.Name)
	v.Host = "torrent"
	v.Category = "Torrents"
}

// fileMap is the parts map of a torrent that is not running (paused,
// waiting): the files laid end to end, each square 2 when its ticked bytes are
// all on disk, 1 when some are.
func fileMap(t *Torrent) []byte {
	var total int64
	for _, f := range t.Files {
		total += f.Size
	}
	out := make([]byte, 160)
	if total <= 0 {
		return out
	}
	have := make([]int64, 160) // ticked bytes done per square
	need := make([]int64, 160) // ticked bytes per square
	var at int64
	for _, f := range t.Files {
		if f.Want && !f.Pad && f.Size > 0 {
			// Done bytes counted from the file's start (close enough for a picture).
			for off := int64(0); off < f.Size; {
				c := int((at + off) * 160 / total)
				if c > 159 {
					c = 159
				}
				end := (int64(c) + 1) * total / 160
				n := min(end-(at+off), f.Size-off)
				if n <= 0 {
					n = f.Size - off
				}
				need[c] += n
				if d := f.Done - off; d > 0 {
					have[c] += min(d, n)
				}
				off += n
			}
		}
		at += f.Size
	}
	for i := range out {
		switch {
		case need[i] > 0 && have[i] >= need[i]:
			out[i] = 2
		case have[i] > 0:
			out[i] = 1
		}
	}
	return out
}

// TorrentFilePath is where file i of a torrent in the list is (or will be) on disk.
func (m *Manager) TorrentFilePath(id string, i int) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.find(id)
	if d == nil || d.Torrent == nil || i < 0 || i >= len(d.Torrent.Files) {
		return "", errors.New("This is not a file of a torrent in the list.")
	}
	return torrentPath(d, d.Torrent.Files[i]), nil
}

// TorrentFiles is the list of files of a torrent in the download list.
func (m *Manager) TorrentFiles(id string) (*Torrent, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.find(id)
	if d == nil || d.Torrent == nil {
		return nil, errors.New("This is not a torrent.")
	}
	c := *d.Torrent
	c.Files = append([]TFile(nil), d.Torrent.Files...)
	return &c, nil
}

// SetTorrentFiles changes which files of a torrent are downloaded, even while
// it downloads. Ticking more files of a finished torrent starts it again.
func (m *Manager) SetTorrentFiles(id string, want []bool) error {
	m.mu.Lock()
	// Just finishing (being checked): wait until it is done, then start it again.
	for {
		d := m.find(id)
		j := m.jobs[id]
		if d == nil || j == nil || (d.Status != StatusChecking && d.Status != StatusDone) {
			break
		}
		m.mu.Unlock()
		<-j.finished
		m.mu.Lock()
	}
	d := m.find(id)
	if d == nil || d.Torrent == nil {
		m.mu.Unlock()
		return errors.New("This is not a torrent.")
	}
	t := d.Torrent
	if len(want) != len(t.Files) {
		m.mu.Unlock()
		return errors.New("The list of files does not match this torrent.")
	}
	any := false
	for i, w := range want {
		any = any || (w && !t.Files[i].Pad)
	}
	if !any {
		m.mu.Unlock()
		return errors.New("Tick at least one file.")
	}
	more := false
	for i := range t.Files {
		if want[i] && !t.Files[i].Want && t.Files[i].Done < t.Files[i].Size {
			more = true
		}
		t.Files[i].Want = want[i]
	}
	d.Size = wantedSize(t)
	running := m.jobs[id] != nil
	if !running && more && d.Status == StatusDone {
		d.Status = StatusWaiting
		d.SavedAs = ""
		m.scheduleLocked()
	}
	tool := m.opt.Torrent
	hash := t.InfoHash
	w := wantOf(t)
	m.mu.Unlock()
	if running && tool != nil {
		tool.SetWanted(hash, w)
	}
	m.requestSave()
	return nil
}

// removeTorrentFiles deletes a torrent's files from disk: all of them
// (everything), or only the unfinished ones.
func removeTorrentFiles(d *Download, everything bool) {
	var dirs []string
	for _, f := range d.Torrent.Files {
		p := torrentPath(d, f)
		if everything || f.Done < f.Size {
			_ = os.Remove(p) // all of it, or only what was not finished
		}
		for dir := filepath.Dir(p); len(dir) > len(d.Dir); dir = filepath.Dir(dir) {
			dirs = append(dirs, dir)
		}
	}
	// Folders left empty, deepest first.
	sort.Slice(dirs, func(a, b int) bool { return len(dirs[a]) > len(dirs[b]) })
	for _, dir := range dirs {
		_ = os.Remove(dir) // only removes empty folders
	}
}

var hexHash = func(s string) bool {
	if len(s) != 40 {
		return false
	}
	for _, r := range s {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return false
		}
	}
	return true
}

// addTorrent puts a torrent in the list (AddWith with o.Torrent).
func (m *Manager) addTorrent(o AddOptions) (string, error) {
	t := *o.Torrent
	t.InfoHash = strings.ToLower(strings.TrimSpace(t.InfoHash))
	t.Files = append([]TFile(nil), o.Torrent.Files...)
	t.Uploaded = 0
	if !hexHash(t.InfoHash) {
		return "", errors.New("This torrent's fingerprint (info hash) is not valid.")
	}
	t.Name = cleanFileName(strings.TrimSpace(t.Name))
	if t.Name == "" {
		t.Name = t.InfoHash
	}
	if len(t.Files) == 0 {
		return "", errors.New("This torrent has no files.")
	}
	any := false
	for i := range t.Files {
		f := &t.Files[i]
		f.Done = 0
		if strings.Contains(f.Path, "..") || strings.HasPrefix(f.Path, "/") || strings.Contains(f.Path, `\`) || strings.Contains(f.Path, ":") {
			return "", errors.New("This torrent has a file with a dangerous name (" + f.Path + "). SwiftGet does not download it.")
		}
		any = any || (f.Want && !f.Pad)
	}
	if !any {
		return "", errors.New("Tick at least one file.")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closing {
		return "", errors.New("SwiftGet is closing")
	}
	for _, x := range m.list {
		if x.Torrent != nil && x.Torrent.InfoHash == t.InfoHash {
			return "", errors.New("This torrent is already in the list (" + x.FileName + ").")
		}
	}
	d := &Download{ID: newID(), URL: MagnetOf(t.InfoHash, t.Name), Status: StatusWaiting, Added: time.Now(), Torrent: &t}
	if dir := strings.TrimSpace(o.Dir); dir != "" {
		if !filepath.IsAbs(dir) {
			return "", errors.New("The folder must be a full path, like D:\\Downloads.")
		}
		d.Dir = filepath.Clean(dir)
	} else {
		d.Dir = folderFor(m.settings.DownloadDir, m.settings.Folders, "Torrents")
	}
	d.FileName = t.Name
	d.Size = wantedSize(&t)
	d.Set = strings.TrimSpace(o.Set)
	m.list = append([]*Download{d}, m.list...)
	m.scheduleLocked()
	go m.requestSave()
	return d.ID, nil
}
