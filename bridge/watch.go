package bridge

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"swiftget/bt"
	"swiftget/engine"
)

// Watching a torrent's video while it downloads. A small web server inside
// SwiftGet (only on this computer, behind a secret in every link) hands the
// video to the player in order: the parts just ahead of what is playing are
// fetched first. A finished file is read from the disk.

type watchServer struct {
	once   sync.Once
	err    error
	port   int
	secret string
}

var watch = map[*App]*watchServer{}
var wmu sync.Mutex

func (a *App) watcher() (*watchServer, error) {
	wmu.Lock()
	w := watch[a]
	if w == nil {
		w = &watchServer{}
		watch[a] = w
	}
	wmu.Unlock()
	w.once.Do(func() {
		b := make([]byte, 16)
		_, _ = rand.Read(b)
		w.secret = hex.EncodeToString(b)
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			w.err = errors.New("SwiftGet could not start its player: " + err.Error())
			return
		}
		w.port = ln.Addr().(*net.TCPAddr).Port
		srv := &http.Server{Handler: http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) { a.serveWatch(w, rw, r) }), ReadHeaderTimeout: 10 * time.Second}
		go func() { _ = srv.Serve(ln) }()
	})
	return w, w.err
}

// WatchFile is a video or sound file of a torrent that can be played.
type WatchFile struct {
	Index int    `json:"index"`
	Path  string `json:"path"`
	Size  int64  `json:"size"`
	Done  int64  `json:"done"`
	URL   string `json:"url"`
}

// WatchList lists the ticked videos and sound files of a torrent (biggest
// first) with the links the player uses. A paused torrent is started.
func (a *App) WatchList(id string) ([]WatchFile, error) {
	t, err := a.m.TorrentFiles(id)
	if err != nil {
		return nil, err
	}
	w, err := a.watcher()
	if err != nil {
		return nil, err
	}
	var out []WatchFile
	for i, f := range t.Files {
		if !f.Want || f.Pad || !engine.IsMedia(f.Path) {
			continue
		}
		u := fmt.Sprintf("http://127.0.0.1:%d/w/%s/%s/%d/%s", w.port, w.secret, id, i, urlName(f.Path))
		out = append(out, WatchFile{Index: i, Path: f.Path, Size: f.Size, Done: f.Done, URL: u})
	}
	if len(out) == 0 {
		return nil, errors.New("This torrent has no ticked video or sound file.")
	}
	for i := 1; i < len(out); i++ { // biggest first (the film, not the sample)
		for j := i; j > 0 && out[j].Size > out[j-1].Size; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	if d, ok := a.m.Get(id); ok && (d.Status == engine.StatusPaused || d.Status == engine.StatusError) {
		a.m.Resume(id)
	}
	return out, nil
}

func urlName(p string) string {
	n := filepath.Base(filepath.FromSlash(p))
	var b strings.Builder
	for _, r := range n {
		if r < 128 && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune(".-_", r)) {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

var mediaTypes = map[string]string{
	".mp4": "video/mp4", ".m4v": "video/mp4", ".mkv": "video/x-matroska", ".webm": "video/webm", ".avi": "video/x-msvideo",
	".mov": "video/quicktime", ".wmv": "video/x-ms-wmv", ".flv": "video/x-flv", ".ts": "video/mp2t", ".m2ts": "video/mp2t",
	".mpg": "video/mpeg", ".mpeg": "video/mpeg", ".mp3": "audio/mpeg", ".m4a": "audio/mp4", ".aac": "audio/aac",
	".flac": "audio/flac", ".wav": "audio/wav", ".ogg": "audio/ogg", ".opus": "audio/ogg",
}

func (a *App) serveWatch(w *watchServer, rw http.ResponseWriter, r *http.Request) {
	// /w/<secret>/<id>/<index>/<name>
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if len(parts) < 4 || parts[0] != "w" || parts[1] != w.secret || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
		http.NotFound(rw, r)
		return
	}
	id := parts[2]
	i, err := strconv.Atoi(parts[3])
	if err != nil {
		http.NotFound(rw, r)
		return
	}
	t, err := a.m.TorrentFiles(id)
	if err != nil || i < 0 || i >= len(t.Files) {
		http.NotFound(rw, r)
		return
	}
	f := t.Files[i]
	rw.Header().Set("Cache-Control", "no-store")
	if ct := mediaTypes[strings.ToLower(filepath.Ext(f.Path))]; ct != "" {
		rw.Header().Set("Content-Type", ct)
	}
	// Finished: from the disk. (The file has its full size from the start,
	// with holes where parts are still missing: only "all of it is done" counts.)
	if p, err := a.m.TorrentFilePath(id, i); err == nil && f.Done >= f.Size {
		if fi, err := os.Stat(p); err == nil && fi.Size() == f.Size {
			http.ServeFile(rw, r, p)
			return
		}
	}
	c, err := a.torrents()
	if err != nil {
		http.Error(rw, err.Error(), http.StatusServiceUnavailable)
		return
	}
	// Still coming: through the torrent, in order. It may take a moment to
	// start (just resumed, or waiting for a free slot).
	var rd io.ReadSeekCloser
	end := time.Now().Add(45 * time.Second)
	for {
		rd, _, err = c.Open(r.Context(), t.InfoHash, f.Path)
		if err == nil || !errors.Is(err, bt.ErrNotRunning) || time.Now().After(end) {
			break
		}
		select {
		case <-r.Context().Done():
			return
		case <-time.After(250 * time.Millisecond):
		}
	}
	if err != nil {
		http.Error(rw, err.Error(), http.StatusServiceUnavailable)
		return
	}
	defer rd.Close()
	http.ServeContent(rw, r, filepath.Base(f.Path), time.Time{}, rd)
}

// ---------- VLC ----------

// vlcPath finds VLC media player ("" = not installed).
func vlcPath() string {
	var c []string
	for _, env := range []string{"ProgramFiles", "ProgramFiles(x86)", "ProgramW6432"} {
		if d := os.Getenv(env); d != "" {
			c = append(c, filepath.Join(d, "VideoLAN", "VLC", "vlc.exe"))
		}
	}
	c = append(c, `D:\Programs\VideoLAN\VLC\vlc.exe`, `D:\Programs\VLC\vlc.exe`, `D:\Tools\VLC\vlc.exe`)
	for _, p := range c {
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p
		}
	}
	if p, err := exec.LookPath("vlc"); err == nil {
		return p
	}
	return ""
}

// HasVLC says whether VLC media player is installed (it plays every kind of video).
func (a *App) HasVLC() bool { return vlcPath() != "" }

// WatchInVLC plays a link from WatchList in VLC.
func (a *App) WatchInVLC(link string) error {
	w, err := a.watcher()
	if err != nil {
		return err
	}
	if !strings.HasPrefix(link, fmt.Sprintf("http://127.0.0.1:%d/w/%s/", w.port, w.secret)) {
		return errors.New("not a SwiftGet player link")
	}
	p := vlcPath()
	if p == "" {
		return errors.New("VLC media player is not installed. Get it free from videolan.org, or watch here in SwiftGet.")
	}
	cmd := exec.Command(p, link)
	if err := cmd.Start(); err != nil {
		return errors.New("VLC did not start: " + err.Error())
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
