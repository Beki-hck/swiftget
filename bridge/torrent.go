package bridge

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"swiftget/bt"
	"swiftget/catcher"
	"swiftget/engine"
)

// Torrents: the window's "Download a torrent" box (list of files with ticks)
// and the "Choose files" button of a torrent in the list.

var (
	tmu     sync.Mutex
	torTool = map[*App]*bt.Client{}
	looking = map[*App]context.CancelFunc{}
)

// SetTorrents gives the window the torrent program (called by main).
func SetTorrents(a *App, c *bt.Client) {
	tmu.Lock()
	torTool[a] = c
	tmu.Unlock()
}

func (a *App) torrents() (*bt.Client, error) {
	tmu.Lock()
	defer tmu.Unlock()
	if c := torTool[a]; c != nil {
		return c, nil
	}
	return nil, errors.New("Torrents are not available in this copy of SwiftGet.")
}

// IsTorrentLink says whether a pasted link is a torrent (magnet link or a
// link to a .torrent file).
func (a *App) IsTorrentLink(link string) bool { return isTorrentLink(link) }

func isTorrentLink(link string) bool {
	l := strings.TrimSpace(link)
	if strings.HasPrefix(strings.ToLower(l), "magnet:") {
		return true
	}
	if strings.HasPrefix(l, "saved:") {
		return true
	}
	u, err := url.Parse(l)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	return strings.HasSuffix(strings.ToLower(u.Path), ".torrent")
}

// TorrentLook is what the torrent box shows.
type TorrentLook struct {
	*bt.Meta
	Folder string `json:"folder"` // where it goes unless another is picked
}

// LookTorrent finds a torrent's list of files: a magnet link asks the people
// sharing it (up to 3 minutes), a link to a .torrent file is fetched,
// "saved:<hash>" is one SwiftGet already has (from Chrome or Open file).
func (a *App) LookTorrent(link string) (TorrentLook, error) {
	c, err := a.torrents()
	if err != nil {
		return TorrentLook{}, err
	}
	link = strings.TrimSpace(link)
	var m *bt.Meta
	switch {
	case strings.HasPrefix(link, "saved:"):
		m, err = c.LookSaved(strings.TrimPrefix(link, "saved:"))
	case strings.HasPrefix(strings.ToLower(link), "magnet:"):
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		tmu.Lock()
		if old := looking[a]; old != nil {
			old()
		}
		looking[a] = cancel
		tmu.Unlock()
		m, err = c.LookMagnet(ctx, link, nil)
		cancel()
	default:
		var data []byte
		data, err = fetchTorrent(link, "")
		if err == nil {
			m, err = c.LookFile(data)
		}
	}
	if err != nil {
		return TorrentLook{}, err
	}
	return TorrentLook{Meta: m, Folder: a.m.FolderFor("Torrents")}, nil
}

// StopLookTorrent stops asking for a magnet link's list of files (the box was closed).
func (a *App) StopLookTorrent() {
	tmu.Lock()
	if c := looking[a]; c != nil {
		c()
		delete(looking, a)
	}
	tmu.Unlock()
}

// fetchTorrent downloads a .torrent file (10 MB at most). cookie goes only
// to the site of the link.
func fetchTorrent(link, cookie string) ([]byte, error) {
	req, err := http.NewRequest(http.MethodGet, link, nil)
	if err != nil {
		return nil, errors.New("This link is not complete.")
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) SwiftGet")
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	cl := &http.Client{Timeout: 60 * time.Second}
	host := req.URL.Hostname()
	cl.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		if len(via) > 10 {
			return errors.New("too many redirects")
		}
		if r.URL.Hostname() != host {
			r.Header.Del("Cookie")
		}
		return nil
	}
	resp, err := cl.Do(req)
	if err != nil {
		return nil, errors.New("Could not reach the site to get the torrent file.")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New("The site did not give the torrent file (" + resp.Status + ").")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 10<<20+1))
	if err != nil {
		return nil, errors.New("The torrent file did not arrive whole. Try again.")
	}
	if len(data) > 10<<20 {
		return nil, errors.New("This is too big to be a torrent file.")
	}
	return data, nil
}

// PickTorrentFile opens Windows' file picker for a .torrent file and reads it.
// Returns "" when cancelled, else "saved:<hash>" for LookTorrent.
func (a *App) PickTorrentFile() (string, error) {
	if a.ctx == nil {
		return "", nil
	}
	p, err := runtime.OpenFileDialog(a.ctx, runtime.OpenDialogOptions{
		Title:   "Open a torrent file",
		Filters: []runtime.FileFilter{{DisplayName: "Torrent files (*.torrent)", Pattern: "*.torrent"}},
	})
	if err != nil || p == "" {
		return "", nil
	}
	return a.OpenTorrentFile(p)
}

// OpenTorrentFile reads a .torrent file on this computer (also used by the
// window tests, which cannot click Windows' file picker).
func (a *App) OpenTorrentFile(path string) (string, error) {
	c, err := a.torrents()
	if err != nil {
		return "", err
	}
	fi, err := os.Stat(path)
	if err != nil {
		return "", errors.New("Could not open that file.")
	}
	if fi.Size() > 10<<20 {
		return "", errors.New("This is too big to be a torrent file.")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", errors.New("Could not open that file.")
	}
	m, err := c.LookFile(data)
	if err != nil {
		return "", err
	}
	return "saved:" + m.InfoHash, nil
}

// TorrentAdd is what the box sends when Download is pressed.
type TorrentAdd struct {
	InfoHash string `json:"infoHash"`
	Want     []bool `json:"want"`
	Folder   string `json:"folder"`
}

// AddTorrent puts a torrent in the list with the ticked files.
func (a *App) AddTorrent(t TorrentAdd) (string, error) {
	c, err := a.torrents()
	if err != nil {
		return "", err
	}
	m, err := c.LookSaved(t.InfoHash)
	if err != nil {
		return "", err
	}
	if len(t.Want) != len(m.Files) {
		return "", errors.New("The list of files changed. Close this box and open the torrent again.")
	}
	for i := range m.Files {
		m.Files[i].Want = t.Want[i] && !m.Files[i].Pad
	}
	return a.m.AddWith(engine.AddOptions{
		Torrent: &engine.Torrent{InfoHash: m.InfoHash, Name: m.Name, Files: m.Files},
		Dir:     strings.TrimSpace(t.Folder),
	})
}

// TorrentFiles is the list of files of a torrent in the list (with ticks and progress).
func (a *App) TorrentFiles(id string) (*engine.Torrent, error) { return a.m.TorrentFiles(id) }

// SetTorrentFiles changes which files of a torrent in the list are downloaded.
func (a *App) SetTorrentFiles(id string, want []bool) error { return a.m.SetTorrentFiles(id, want) }

// OnTorrentBox lets the test harness see "open the torrent box" (the real
// window gets an event instead).
var OnTorrentBox func(link string)

func showTorrentBox(a *App, link string) {
	if OnTorrentBox != nil {
		OnTorrentBox(link)
	}
	if a.ctx == nil {
		return
	}
	runtimeShow(a, "torrent", link)
}

// TorrentFromChrome is a magnet link clicked in Chrome, or a .torrent file
// Chrome was about to download: the window opens the torrent box.
func TorrentFromChrome(a *App) func(catcher.TorrentAsk) error {
	return func(t catcher.TorrentAsk) error {
		c, err := a.torrents()
		if err != nil {
			return err
		}
		link := strings.TrimSpace(t.Link)
		if strings.HasPrefix(strings.ToLower(link), "magnet:") {
			if bt.HashOfMagnet(link) == "" {
				return errors.New("This magnet link is not complete.")
			}
			showTorrentBox(a, link)
			return nil
		}
		if !realLink(link) {
			return errors.New("not a torrent link")
		}
		data, err := fetchTorrent(link, t.Cookie)
		if err != nil {
			return err
		}
		m, err := c.LookFile(data)
		if err != nil {
			return err
		}
		showTorrentBox(a, "saved:"+m.InfoHash)
		return nil
	}
}
