// Package bt downloads torrents (magnet links and .torrent files) for
// SwiftGet's engine, using the anacrolix/torrent library. It keeps each
// torrent's list of files (its "metainfo") in SwiftGet's data folder, so a
// torrent can resume after a restart without asking other people again.
package bt

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"golang.org/x/time/rate"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	g "github.com/anacrolix/generics"
	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"

	"swiftget/engine"
)

// Options say how torrents are shared.
type Options struct {
	DataDir string // SwiftGet's data folder (lists of files are kept in DataDir\torrents)
	Port    int    // where other people reach us (0 = 42069, or any free one)
	// LocalOnly: only this computer (the automatic tests): no DHT, no router
	// port opening, listening on 127.0.0.1 only.
	LocalOnly bool
	// Sharing after a torrent is finished stops when as much was shared as
	// was downloaded times SeedRatio, or after SeedTime, whichever comes
	// first (the owner's choice: 1.0 and 1 hour). SeedRatio 0 = stop at once.
	SeedRatio float64
	SeedTime  time.Duration
	// Limiter is the speed limit shared with the other downloads (nil = none).
	Limiter *rate.Limiter
}

// Client is SwiftGet's torrent program. It starts its connections only when
// the first torrent needs them.
type Client struct {
	opt Options

	mu    sync.Mutex
	cl    *torrent.Client
	pc    storage.PieceCompletion
	err   error
	runs  map[string]*active // downloading
	first map[string][]bool  // files to get before the others, per torrent
	seeds map[string]*active // finished, still sharing
	stop  chan struct{}
}

type active struct {
	t     *torrent.Torrent
	st    storage.ClientImplCloser
	start time.Time
	size  int64 // the wanted bytes
	base  int64 // bytes shared before sharing began
	last  int64 // bytes shared at the last look (for the speed)
	at    time.Time
	speed float64
	want  map[string]bool // by file path
	dir   string          // the folder it was downloaded into
}

// scraps are the bits of unticked files a finished torrent keeps (pieces
// are shared between neighbouring files, so some of an unticked file comes
// along). They are hidden while it shares, deleted when it stops. An
// unticked file that is complete (it was finished before it was unticked)
// is kept.
func (a *active) scraps() []string {
	var out []string
	for _, f := range a.t.Files() {
		if !a.want[f.DisplayPath()] && f.BytesCompleted() < f.Length() {
			out = append(out, filePath(a.t, a.dir, f))
		}
	}
	return out
}

// hideScraps hides the scraps, and folders that hold nothing else.
func (a *active) hideScraps() {
	root := a.dir
	if info := a.t.Info(); info != nil && info.IsDir() {
		root = filepath.Join(a.dir, info.BestName())
	}
	for _, p := range a.scraps() {
		if _, err := os.Stat(p); err != nil {
			continue
		}
		hide(p)
		for d := filepath.Dir(p); len(d) > len(root) && strings.HasPrefix(d, root); d = filepath.Dir(d) {
			if !allHidden(d) {
				break
			}
			hide(d)
		}
	}
}

// finish stops a finished torrent and tidies its folder: no scraps, no
// folders left empty by them.
func (a *active) finish() {
	var sc []string
	if a.t.Info() != nil {
		sc = a.scraps()
	}
	a.t.Drop()
	_ = a.st.Close()
	root := a.dir
	if info := a.t.Info(); info != nil && info.IsDir() {
		root = filepath.Join(a.dir, info.BestName())
	}
	for _, p := range sc {
		if os.Remove(p) != nil {
			continue
		}
		for d := filepath.Dir(p); len(d) > len(root) && strings.HasPrefix(d, root); d = filepath.Dir(d) {
			if os.Remove(d) != nil { // not empty
				break
			}
		}
	}
}

// sharedPC is the one progress book (which pieces are done) all torrents
// share: closing one torrent's files must not close it.
type sharedPC struct{ storage.PieceCompletion }

func (sharedPC) Close() error { return nil }

func (s sharedPC) Persistent() bool {
	p, ok := s.PieceCompletion.(storage.PieceCompletionPersistenter)
	return ok && p.Persistent()
}

// New makes the client (nothing starts yet).
func New(opt Options) *Client {
	if opt.SeedTime == 0 {
		opt.SeedTime = time.Hour
	}
	return &Client{opt: opt, runs: map[string]*active{}, seeds: map[string]*active{}, first: map[string][]bool{}, stop: make(chan struct{})}
}

func (c *Client) metaDir() string { return filepath.Join(c.opt.DataDir, "torrents") }

// client starts the connections (once).
func (c *Client) client() (*torrent.Client, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cl != nil || c.err != nil {
		return c.cl, c.err
	}
	if err := os.MkdirAll(c.metaDir(), 0o755); err != nil {
		c.err = err
		return nil, err
	}
	pc, err := storage.NewDefaultPieceCompletionForDir(c.metaDir())
	if err != nil {
		c.err = fmt.Errorf("could not open the torrent progress file: %w", err)
		return nil, c.err
	}
	cfg := torrent.NewDefaultClientConfig()
	cfg.Slogger = slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg.DataDir = c.metaDir()
	cfg.DefaultStorage = storage.NewFileOpts(storage.NewFileClientOpts{ClientBaseDir: filepath.Join(c.metaDir(), "unused"), PieceCompletion: sharedPC{pc}})
	cfg.Seed = true
	cfg.DisableWebtorrent = true
	// More people at once, found faster (the library's own numbers are modest;
	// qBittorrent allows about 100 per torrent).
	cfg.EstablishedConnsPerTorrent = 100
	cfg.HalfOpenConnsPerTorrent = 40
	cfg.TotalHalfOpenConns = 150
	cfg.TorrentPeersHighWater = 1000
	cfg.DialRateLimiter = rate.NewLimiter(30, 30)
	if c.opt.Limiter != nil {
		cfg.DownloadRateLimiter = c.opt.Limiter
	}
	if c.opt.LocalOnly {
		cfg.ListenHost = func(string) string { return "127.0.0.1" }
		cfg.NoDHT = true
		cfg.NoDefaultPortForwarding = true
		cfg.DisableIPv6 = true
		cfg.DisableUTP = true
		cfg.LocalServiceDiscovery = nil
	}
	ports := []int{c.opt.Port}
	if c.opt.Port == 0 {
		ports = []int{42069, 0}
	}
	var cl *torrent.Client
	for _, p := range ports {
		cfg.ListenPort = p
		cl, err = torrent.NewClient(cfg)
		if err == nil {
			break
		}
	}
	if err != nil {
		_ = pc.Close()
		c.err = fmt.Errorf("could not start sharing torrents: %w", err)
		return nil, c.err
	}
	c.cl, c.pc = cl, pc
	go c.seedLoop()
	return cl, nil
}

// Port is where other people reach this computer (0 = not started).
func (c *Client) Port() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cl == nil {
		return 0
	}
	return c.cl.LocalPort()
}

// Close stops everything.
func (c *Client) Close() {
	c.mu.Lock()
	cl := c.cl
	all := []*active{}
	for _, a := range c.runs {
		all = append(all, a)
	}
	seeds := []*active{}
	for _, a := range c.seeds {
		seeds = append(seeds, a)
	}
	c.runs, c.seeds = map[string]*active{}, map[string]*active{}
	if c.cl != nil {
		close(c.stop)
	}
	c.cl = nil
	pc := c.pc
	c.mu.Unlock()
	for _, a := range all {
		a.t.Drop()
		_ = a.st.Close()
	}
	for _, a := range seeds {
		a.finish()
	}
	if cl != nil {
		cl.Close()
	}
	if pc != nil {
		_ = pc.Close()
	}
}

// ---------- what a torrent holds ----------

// Meta is what a torrent holds.
type Meta struct {
	InfoHash string         `json:"infoHash"`
	Name     string         `json:"name"`
	Size     int64          `json:"size"`
	Files    []engine.TFile `json:"files"`
	Private  bool           `json:"private"`
}

func (c *Client) metaPath(hash string) string { return filepath.Join(c.metaDir(), hash+".torrent") }

// save keeps a torrent's metainfo so it can resume later.
func (c *Client) save(mi *metainfo.MetaInfo) error {
	if err := os.MkdirAll(c.metaDir(), 0o755); err != nil {
		return err
	}
	var b bytes.Buffer
	if err := mi.Write(&b); err != nil {
		return err
	}
	p := c.metaPath(mi.HashInfoBytes().HexString())
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b.Bytes(), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

func (c *Client) load(hash string) (*metainfo.MetaInfo, error) {
	mi, err := metainfo.LoadFromFile(c.metaPath(hash))
	if err != nil {
		return nil, engine.Fatal("SwiftGet lost this torrent's list of files. Remove it from the list and add the torrent again.")
	}
	return mi, nil
}

// metaOf lists the files of a torrent.
func metaOf(mi *metainfo.MetaInfo) (*Meta, error) {
	info, err := mi.UnmarshalInfo()
	if err != nil {
		return nil, errors.New("This torrent file is damaged.")
	}
	m := &Meta{InfoHash: mi.HashInfoBytes().HexString(), Name: info.BestName(), Private: info.Private != nil && *info.Private}
	for _, fi := range info.UpvertedFiles() {
		path := fi.DisplayPath(&info)
		pad := strings.Contains(fi.Attr, "p")
		m.Files = append(m.Files, engine.TFile{Path: path, Size: fi.Length, Want: !pad, Pad: pad, Lang: Language(path)})
		if !pad {
			m.Size += fi.Length
		}
	}
	if len(m.Files) == 0 {
		return nil, errors.New("This torrent has no files.")
	}
	return m, nil
}

// LookFile reads a .torrent file's contents.
func (c *Client) LookFile(data []byte) (*Meta, error) {
	mi, err := metainfo.Load(bytes.NewReader(data))
	if err != nil {
		return nil, errors.New("This is not a torrent file (or it is damaged).")
	}
	m, err := metaOf(mi)
	if err != nil {
		return nil, err
	}
	if err := c.save(mi); err != nil {
		return nil, fmt.Errorf("could not keep the torrent's list of files: %w", err)
	}
	return m, nil
}

// LookSaved is a torrent SwiftGet already has the list of files of.
func (c *Client) LookSaved(hash string) (*Meta, error) {
	mi, err := c.load(strings.ToLower(hash))
	if err != nil {
		return nil, err
	}
	return metaOf(mi)
}

// HashOfMagnet is a magnet link's info hash ("" = not a magnet link SwiftGet can use).
func HashOfMagnet(link string) string {
	spec, err := torrent.TorrentSpecFromMagnetUri(strings.TrimSpace(link))
	if err != nil {
		return ""
	}
	var zero metainfo.Hash
	if spec.InfoHash == zero {
		return ""
	}
	return spec.InfoHash.HexString()
}

// LookMagnet asks the people sharing a magnet link's torrent for its list of
// files. people is called now and then with how many were found.
func (c *Client) LookMagnet(ctx context.Context, link string, people func(n int)) (*Meta, error) {
	spec, err := torrent.TorrentSpecFromMagnetUri(strings.TrimSpace(link))
	if err != nil {
		return nil, errors.New("This magnet link is not complete. Copy it again.")
	}
	var zero metainfo.Hash
	if spec.InfoHash == zero {
		return nil, errors.New("This magnet link has no torrent fingerprint (info hash).")
	}
	hash := spec.InfoHash.HexString()
	if m, err := c.LookSaved(hash); err == nil {
		return m, nil // already known
	}
	cl, err := c.client()
	if err != nil {
		return nil, err
	}
	if !c.opt.LocalOnly {
		spec.Trackers = append(spec.Trackers, PublicTrackers)
	}
	spec.DeferStorageOpen = true
	spec.DisallowDataDownload = true
	spec.DisallowDataUpload = true
	t, isNew, err := cl.AddTorrentSpec(spec)
	if err != nil {
		return nil, err
	}
	if isNew {
		defer t.Drop()
	}
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-t.GotInfo():
			mi := t.Metainfo()
			if len(mi.AnnounceList) == 0 && mi.Announce == "" {
				mi.AnnounceList = spec.Trackers
			}
			m, err := metaOf(&mi)
			if err != nil {
				return nil, err
			}
			if err := c.save(&mi); err != nil {
				return nil, fmt.Errorf("could not keep the torrent's list of files: %w", err)
			}
			return m, nil
		case <-ctx.Done():
			return nil, errors.New("Nobody sharing this torrent sent its list of files in time. Try again later; torrents few people share can take a while.")
		case <-tick.C:
			if people != nil {
				people(t.Stats().ActivePeers)
			}
		}
	}
}

// ---------- downloading (engine.TorrentTool) ----------

func wantSet(t *torrent.Torrent, want []bool) map[string]bool {
	w := map[string]bool{}
	for i, f := range t.Files() {
		if i < len(want) && want[i] {
			w[f.DisplayPath()] = true
		}
	}
	return w
}

func (c *Client) apply(t *torrent.Torrent, want map[string]bool) {
	c.mu.Lock()
	first := c.first[strings.ToLower(t.InfoHash().HexString())]
	c.mu.Unlock()
	for i, f := range t.Files() {
		if want[f.DisplayPath()] {
			if i < len(first) && first[i] {
				f.SetPriority(torrent.PiecePriorityHigh) // "Get first"
			} else {
				f.SetPriority(torrent.PiecePriorityNormal)
			}
		} else {
			f.SetPriority(torrent.PiecePriorityNone)
		}
	}
}

// Run downloads the ticked files (see engine.TorrentTool).
func (c *Client) Run(ctx context.Context, hash, dir string, want []bool, report func(engine.TorrentProgress)) error {
	hash = strings.ToLower(hash)
	if _, err := hex.DecodeString(hash); err != nil || len(hash) != 40 {
		return engine.Fatal("This torrent's fingerprint is not valid.")
	}
	mi, err := c.load(hash)
	if err != nil {
		return err
	}
	cl, err := c.client()
	if err != nil {
		return err
	}
	c.Drop(hash, false) // it may still be sharing from before: start afresh
	c.mu.Lock()
	pc := c.pc
	c.mu.Unlock()
	// Files are written under their real names (no "<name>.part"): pieces are
	// shared between neighbouring files, and re-fetching such a piece next to
	// a finished file must not make a second copy of that file.
	st := storage.NewFileOpts(storage.NewFileClientOpts{ClientBaseDir: dir, PieceCompletion: sharedPC{pc}, UsePartFiles: g.Some(false)})
	var t *torrent.Torrent
	for tries := 0; ; tries++ {
		var isNew bool
		t, isNew = cl.AddTorrentOpt(torrent.AddTorrentOpts{InfoHash: mi.HashInfoBytes(), InfoBytes: mi.InfoBytes, Storage: st})
		if isNew {
			break
		}
		// An earlier copy of it is still in the client (stopping, or being
		// looked at): wait until it is gone, then add it afresh.
		if tries >= 20 {
			_ = st.Close()
			return errors.New("the torrent could not be restarted; press Resume")
		}
		t.Drop()
		select {
		case <-t.Closed():
		case <-time.After(3 * time.Second):
		case <-ctx.Done():
			_ = st.Close()
			return ctx.Err()
		}
	}
	t.AddTrackers(mi.UpvertedAnnounceList())
	if !c.opt.LocalOnly {
		t.AddTrackers([][]string{PublicTrackers})
		var nodes []string
		for _, n := range mi.Nodes {
			nodes = append(nodes, string(n))
		}
		cl.AddDhtNodes(nodes)
	}
	select {
	case <-t.GotInfo():
	case <-ctx.Done():
		t.Drop()
		_ = st.Close()
		return ctx.Err()
	}
	a := &active{t: t, st: st, start: time.Now(), want: wantSet(t, want), dir: dir}
	recheckMissing(ctx, t, dir, a.want)
	c.apply(t, a.want)
	c.mu.Lock()
	c.runs[hash] = a
	c.mu.Unlock()
	stopRun := func() {
		c.mu.Lock()
		if c.runs[hash] == a {
			delete(c.runs, hash)
		}
		c.mu.Unlock()
	}

	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			stopRun()
			t.Drop()
			_ = st.Close()
			return ctx.Err()
		case <-tick.C:
		}
		c.mu.Lock()
		w := a.want
		c.mu.Unlock()
		p, size, done := progress(t, w, dir)
		report(p)
		if done {
			stopRun()
			c.startSeeding(hash, a, size)
			return nil
		}
	}
}

// filePath is where a file of a torrent is on disk.
func filePath(t *torrent.Torrent, dir string, f *torrent.File) string {
	info := t.Info()
	if info.IsDir() {
		return filepath.Join(dir, info.BestName(), filepath.FromSlash(f.DisplayPath()))
	}
	return filepath.Join(dir, filepath.FromSlash(f.DisplayPath()))
}

// recheckMissing: a ticked file that is not on disk (deleted, or the scraps
// of a file that was not ticked before were cleaned away) may still have
// pieces remembered as done. Those pieces are checked again, so they are
// fetched again.
func recheckMissing(ctx context.Context, t *torrent.Torrent, dir string, want map[string]bool) {
	for _, f := range t.Files() {
		if !want[f.DisplayPath()] || f.BytesCompleted() == 0 {
			continue
		}
		p := filePath(t, dir, f)
		if _, err := os.Stat(p); err == nil {
			unhide(p) // bits kept hidden while it shared, wanted now
			continue
		}
		// Gone (deleted, or the bits of an unticked file were cleared away):
		// check its pieces again so they are fetched again.
		for i := f.BeginPieceIndex(); i < f.EndPieceIndex() && ctx.Err() == nil; i++ {
			_ = t.Piece(i).VerifyDataContext(ctx)
		}
	}
}

// progress is how far a torrent is; done = every wanted file is on disk.
func progress(t *torrent.Torrent, want map[string]bool, dir string) (p engine.TorrentProgress, size int64, done bool) {
	s := t.Stats()
	p.Down = s.BytesReadUsefulData.Int64()
	p.Up = s.BytesWrittenData.Int64()
	p.Peers, p.Seeders = s.ActivePeers, s.ConnectedSeeders
	done = true
	for _, f := range t.Files() {
		n := f.BytesCompleted()
		p.Files = append(p.Files, n)
		if want[f.DisplayPath()] {
			size += f.Length()
			if n < f.Length() {
				done = false
			} else if done {
				// Complete, and really on disk at its full size.
				if fi, err := os.Stat(filePath(t, dir, f)); err != nil || fi.Size() != f.Length() {
					done = false
				}
			}
		}
	}
	p.Map = pieceMap(t)
	return p, size, done
}

// pieceMap squeezes the torrent's pieces into 160 squares.
func pieceMap(t *torrent.Torrent) []byte {
	n := t.NumPieces()
	out := make([]byte, 160)
	if n == 0 {
		return out
	}
	state := make([]byte, 0, n)
	for _, r := range t.PieceStateRuns() {
		v := byte(0)
		switch {
		case r.Complete:
			v = 2
		case r.Partial:
			v = 1
		}
		for i := 0; i < r.Length; i++ {
			state = append(state, v)
		}
	}
	for cell := range out {
		from, to := cell*len(state)/160, (cell+1)*len(state)/160
		if to <= from {
			to = from + 1
		}
		if from >= len(state) {
			out[cell] = out[max(cell-1, 0)]
			continue
		}
		all, some := true, false
		for _, v := range state[from:min(to, len(state))] {
			all = all && v == 2
			some = some || v > 0
		}
		switch {
		case all:
			out[cell] = 2
		case some:
			out[cell] = 1
		}
	}
	return out
}

// SetWanted changes the ticked files of a running torrent.
func (c *Client) SetWanted(hash string, want []bool) {
	c.mu.Lock()
	a := c.runs[strings.ToLower(hash)]
	c.mu.Unlock()
	if a == nil {
		return
	}
	w := wantSet(a.t, want)
	c.mu.Lock()
	a.want = w
	c.mu.Unlock()
	c.apply(a.t, w)
}

// SetFirst marks the files to get before the others ("Get first"), also
// while it runs.
func (c *Client) SetFirst(hash string, first []bool) {
	hash = strings.ToLower(hash)
	c.mu.Lock()
	c.first[hash] = append([]bool(nil), first...)
	a := c.runs[hash]
	var w map[string]bool
	if a != nil {
		w = a.want
	}
	c.mu.Unlock()
	if a != nil {
		c.apply(a.t, w)
	}
}

// ---------- sharing after it is finished ----------

func (c *Client) startSeeding(hash string, a *active, size int64) {
	if c.opt.SeedRatio <= 0 {
		a.finish()
		return
	}
	a.hideScraps()
	st := a.t.Stats()
	up := st.BytesWrittenData.Int64()
	c.mu.Lock()
	a.start, a.size, a.base, a.last, a.at = time.Now(), size, up, up, time.Now()
	c.seeds[hash] = a
	c.mu.Unlock()
}

func (c *Client) seedLoop() {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-c.stop:
			return
		case <-tick.C:
		}
		var drop []*active
		c.mu.Lock()
		for h, a := range c.seeds {
			st := a.t.Stats()
			up := st.BytesWrittenData.Int64()
			if secs := time.Since(a.at).Seconds(); secs > 0 {
				a.speed = a.speed*0.5 + float64(up-a.last)/secs*0.5
			}
			a.last, a.at = up, time.Now()
			shared := up - a.base
			if float64(shared) >= float64(a.size)*c.opt.SeedRatio || time.Since(a.start) >= c.opt.SeedTime {
				delete(c.seeds, h)
				drop = append(drop, a)
			}
		}
		c.mu.Unlock()
		for _, a := range drop {
			a.finish()
		}
	}
}

// Seed tells how a finished torrent is being shared.
func (c *Client) Seed(hash string) engine.SeedInfo {
	c.mu.Lock()
	defer c.mu.Unlock()
	a := c.seeds[strings.ToLower(hash)]
	if a == nil {
		return engine.SeedInfo{}
	}
	s := a.t.Stats()
	return engine.SeedInfo{Seeding: true, Uploaded: s.BytesWrittenData.Int64() - a.base, Speed: a.speed, Peers: s.ActivePeers}
}

// Drop stops a torrent; forget also deletes its kept list of files.
func (c *Client) Drop(hash string, forget bool) {
	hash = strings.ToLower(hash)
	c.mu.Lock()
	a := c.seeds[hash]
	delete(c.seeds, hash)
	r := c.runs[hash]
	delete(c.runs, hash)
	c.mu.Unlock()
	if a != nil {
		a.finish()
	}
	if r != nil {
		r.t.Drop()
		_ = r.st.Close()
	}
	if forget && len(hash) == 40 {
		_ = os.Remove(c.metaPath(hash))
	}
}

// LocalAddr is this computer's address for other people on it (the tests).
func (c *Client) LocalAddr() string {
	return net.JoinHostPort("127.0.0.1", fmt.Sprint(c.Port()))
}

// ---------- watching while it downloads ----------

// ErrNotRunning: the torrent is not downloading or sharing right now.
var ErrNotRunning = errors.New("Start this torrent to watch it while it downloads.")

// Open reads one file of a running (or sharing) torrent from its start, even
// before it is all downloaded: the parts just ahead of where it is read are
// fetched first, so a video can play while the rest still comes. Reads wait
// for parts that are not there yet.
func (c *Client) Open(ctx context.Context, hash, path string) (io.ReadSeekCloser, int64, error) {
	hash = strings.ToLower(hash)
	c.mu.Lock()
	a := c.runs[hash]
	if a == nil {
		a = c.seeds[hash]
	}
	c.mu.Unlock()
	if a == nil {
		return nil, 0, ErrNotRunning
	}
	for _, f := range a.t.Files() {
		if f.DisplayPath() == path {
			r := f.NewReader()
			r.SetContext(ctx)
			r.SetResponsive()
			r.SetReadahead(4 << 20)
			return r, f.Length(), nil
		}
	}
	return nil, 0, errors.New("This torrent has no such file.")
}

// PublicTrackers are big, free, long-running trackers ("phone books" of who
// shares what). They are added to every torrent, like many qBittorrent users
// do by hand: more places to find people = more people = more speed.
var PublicTrackers = []string{
	"udp://tracker.opentrackr.org:1337/announce",
	"udp://open.stealth.si:80/announce",
	"udp://tracker.torrent.eu.org:451/announce",
	"udp://exodus.desync.com:6969/announce",
	"udp://open.demonii.com:1337/announce",
	"udp://explodie.org:6969/announce",
	"udp://tracker.dler.org:6969/announce",
	"udp://opentracker.io:6969/announce",
	"udp://tracker.qu.ax:6969/announce",
	"https://tracker.tamersunion.org:443/announce",
}
