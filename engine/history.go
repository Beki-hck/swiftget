package engine

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// History: every finished download, kept even after it leaves the list
// (<data>\history.jsonl, one line each), so it can be found and downloaded again.

// HistoryItem is one finished download.
type HistoryItem struct {
	Name     string    `json:"name"`
	Link     string    `json:"link"` // what "Download again" adds (page of a video, magnet of a torrent)
	Page     string    `json:"page,omitempty"`
	SavedAs  string    `json:"savedAs"`
	Size     int64     `json:"size"`
	Finished time.Time `json:"finished"`
	Kind     string    `json:"kind"` // "video", "torrent" or "file"
	Group    string    `json:"group,omitempty"`
	Exists   bool      `json:"exists"` // the file is still there (filled in when listed)
}

var histMu sync.Mutex

func (m *Manager) historyPath() string { return filepath.Join(m.opt.DataDir, "history.jsonl") }

// recordHistoryLocked writes a finished download to the history (m.mu held).
func (m *Manager) recordHistoryLocked(d *Download) {
	it := HistoryItem{Name: d.FileName, Link: d.URL, Page: d.Page, SavedAs: d.SavedAs, Size: d.Size, Finished: d.Finished, Kind: "file", Group: d.Set}
	if d.Video != nil {
		it.Kind = "video"
	}
	if d.Torrent != nil {
		it.Kind = "torrent"
		it.Size = 0
		for _, f := range d.Torrent.Files {
			if f.Want {
				it.Size += f.Size
			}
		}
	}
	if it.Finished.IsZero() {
		it.Finished = time.Now()
	}
	b, err := json.Marshal(it)
	if err != nil {
		return
	}
	path := m.historyPath()
	go func() {
		histMu.Lock()
		defer histMu.Unlock()
		f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			return
		}
		_, _ = f.Write(append(b, '\n'))
		_ = f.Close()
	}()
}

// History finds finished downloads whose name, link or group hold every word
// of q (all of them when q is empty), newest first, at most max.
func (m *Manager) History(q string, max int) []HistoryItem {
	histMu.Lock()
	f, err := os.Open(m.historyPath())
	var all []HistoryItem
	if err == nil {
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		for sc.Scan() {
			var it HistoryItem
			if json.Unmarshal(sc.Bytes(), &it) == nil && it.Name != "" {
				all = append(all, it)
			}
		}
		_ = f.Close()
	}
	histMu.Unlock()
	words := strings.Fields(strings.ToLower(q))
	seen := map[string]bool{}
	out := []HistoryItem{}
	for i := len(all) - 1; i >= 0; i-- {
		it := all[i]
		key := it.SavedAs + "|" + it.Link
		if seen[key] {
			continue // downloaded again: shown once, newest
		}
		seen[key] = true
		hay := strings.ToLower(it.Name + " " + it.Link + " " + it.Group + " " + it.Page)
		ok := true
		for _, w := range words {
			if !strings.Contains(hay, w) {
				ok = false
				break
			}
		}
		if !ok {
			continue
		}
		if it.SavedAs != "" {
			_, err := os.Stat(it.SavedAs)
			it.Exists = err == nil
		}
		out = append(out, it)
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].Finished.After(out[b].Finished) })
	if max > 0 && len(out) > max {
		out = out[:max]
	}
	return out
}

// ClearHistory forgets every finished download (the files stay).
func (m *Manager) ClearHistory() error {
	histMu.Lock()
	defer histMu.Unlock()
	err := os.Remove(m.historyPath())
	if os.IsNotExist(err) {
		return nil
	}
	return err
}
