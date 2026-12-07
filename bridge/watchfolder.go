package bridge

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"swiftget/engine"
)

// The watch folder (Settings > Torrents): a .torrent file put in it starts
// by itself, every file ticked, into the Torrents folder. The .torrent file
// is then moved into "Added" inside the watch folder (or "Could not add",
// with a note saying why), so it is never added twice.

// FolderWatchEvery is how often the watch folder is looked at.
var FolderWatchEvery = 3 * time.Second

// StartFolderWatch looks at the watch folder until stop is called.
func StartFolderWatch(a *App) (stop func()) {
	quit := make(chan struct{})
	var once sync.Once
	go func() {
		t := time.NewTicker(FolderWatchEvery)
		defer t.Stop()
		for {
			select {
			case <-quit:
				return
			case <-t.C:
				a.checkWatchFolder()
			}
		}
	}()
	return func() { once.Do(func() { close(quit) }) }
}

// checkWatchFolder adds the .torrent files in the watch folder; it says
// which were added.
func (a *App) checkWatchFolder() []string {
	dir := strings.TrimSpace(a.m.Settings().WatchFolder)
	if dir == "" {
		return nil
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var added []string
	for _, e := range ents {
		if e.IsDir() || !strings.EqualFold(filepath.Ext(e.Name()), ".torrent") {
			continue
		}
		path := filepath.Join(dir, e.Name())
		// Still being written (a browser saving it): wait for the next look.
		if fi, err := e.Info(); err != nil || time.Since(fi.ModTime()) < time.Second {
			continue
		}
		why := a.addTorrentFile(path)
		to := "Added"
		if why != "" {
			to = "Could not add"
		}
		_ = os.MkdirAll(filepath.Join(dir, to), 0o755)
		dest := filepath.Join(dir, to, e.Name())
		for i := 2; ; i++ {
			if _, err := os.Stat(dest); err != nil {
				break
			}
			dest = filepath.Join(dir, to, strings.TrimSuffix(e.Name(), filepath.Ext(e.Name()))+" ("+strconv.Itoa(i)+").torrent")
		}
		if err := os.Rename(path, dest); err != nil {
			continue // in use: tried again next time
		}
		if why != "" {
			_ = os.WriteFile(dest+" - why.txt", []byte(why+"\r\n"), 0o644)
		} else {
			added = append(added, e.Name())
		}
	}
	return added
}

// addTorrentFile adds one .torrent file with every file ticked ("" = done).
func (a *App) addTorrentFile(path string) string {
	c, err := a.torrents()
	if err != nil {
		return err.Error()
	}
	fi, err := os.Stat(path)
	if err != nil || fi.Size() > 10<<20 {
		return "This is not a torrent file (it is too big)."
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "Could not open it."
	}
	m, err := c.LookFile(data)
	if err != nil {
		return err.Error()
	}
	want := make([]bool, len(m.Files))
	for i := range want {
		want[i] = true
	}
	if _, err := a.AddTorrent(TorrentAdd{InfoHash: m.InfoHash, Want: want, Folder: a.m.FolderFor("Torrents")}); err != nil {
		return err.Error()
	}
	return ""
}

// SetTorrentFirst: "Get first" on files of a torrent in the list.
func (a *App) SetTorrentFirst(id string, first []bool) error { return a.m.SetTorrentFirst(id, first) }

// CheckLinks looks at each link of the Add box before anything downloads:
// is it there, how big, what name.
func (a *App) CheckLinks(text string) []engine.LinkCheck {
	links, err := ExpandLinks(text)
	if err != nil {
		return []engine.LinkCheck{{URL: strings.TrimSpace(text), Size: -1, Why: err.Error()}}
	}
	return a.m.CheckLinks(links)
}
