package bridge

import (
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	qrcode "github.com/skip2/go-qrcode"

	"swiftget/engine"
	"swiftget/video"
)

// Phone remote: a small page on the home network (opened by the phone's camera
// from a QR code) that shows the list and can pause, resume and add links.
// Only someone with the secret link, on the same Wi-Fi, can use it. It stays on
// until "Stop the remote" or SwiftGet closes; each start makes a new secret.

// RemoteInfo is what Settings > Phone shows.
type RemoteInfo struct {
	On  bool   `json:"on"`
	URL string `json:"url"`
	QR  string `json:"qr"`
}

// StartRemote switches the phone remote on (or shows the link again).
func (a *App) StartRemote() (RemoteInfo, error) {
	p, host, err := a.phone()
	if err != nil {
		return RemoteInfo{}, err
	}
	p.mu.Lock()
	if p.remote == "" {
		// The same secret after a restart (kept in remote.key), so the phone's
		// bookmark keeps working; "Stop the remote" throws it away.
		key := filepath.Join(a.m.DataDir(), "remote.key")
		if b, err := os.ReadFile(key); err == nil && len(strings.TrimSpace(string(b))) == 32 {
			p.remote = strings.TrimSpace(string(b))
		} else {
			b := make([]byte, 16)
			_, _ = rand.Read(b)
			p.remote = hex.EncodeToString(b)
			_ = os.WriteFile(key, []byte(p.remote), 0o600)
		}
	}
	link := fmt.Sprintf("http://%s:%d/r/%s/", host, p.port, p.remote)
	p.mu.Unlock()
	png, err := qrcode.Encode(link, qrcode.Medium, 320)
	if err != nil {
		return RemoteInfo{}, errors.New("SwiftGet could not make the QR code: " + err.Error())
	}
	return RemoteInfo{On: true, URL: link, QR: "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)}, nil
}

// RemoteOn says whether the phone remote is on.
func (a *App) RemoteOn() bool {
	phoneMu.Lock()
	p := phones[a]
	phoneMu.Unlock()
	if p == nil {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.remote != ""
}

// StopRemote switches the phone remote off; its link stops working at once.
func (a *App) StopRemote() {
	phoneMu.Lock()
	p := phones[a]
	phoneMu.Unlock()
	if p == nil {
		_ = os.Remove(filepath.Join(a.m.DataDir(), "remote.key"))
		return
	}
	p.mu.Lock()
	p.remote = ""
	p.mu.Unlock()
	_ = os.Remove(filepath.Join(a.m.DataDir(), "remote.key"))
}

// ResumeRemote switches the remote back on at start when it was on before.
func ResumeRemote(a *App) {
	if _, err := os.Stat(filepath.Join(a.m.DataDir(), "remote.key")); err == nil {
		_, _ = a.StartRemote()
	}
	// Wi-Fi often connects after SwiftGet starts, and addresses change: look again
	// now and then so the remote listens where the phone can reach it.
	go func() {
		for range time.Tick(RemoteRecheck) {
			if a.RemoteOn() {
				_, _, _ = a.phone()
			}
		}
	}()
}

// RemoteRecheck is how often the remote looks for new home addresses.
var RemoteRecheck = 20 * time.Second

type remoteItem struct {
	ID     string  `json:"id"`
	Name   string  `json:"name"`
	Status string  `json:"status"`
	Words  string  `json:"words"`
	Pct    float64 `json:"pct"` // -1 = not known
	Group  string  `json:"group,omitempty"`
	Kind   string  `json:"kind"`            // "video", "torrent" or the file type ("Music"...)
	Limit  int64   `json:"limit,omitempty"` // its own speed limit, bytes a second
	File   bool    `json:"file"`            // the phone can download the finished file
	Size   int64   `json:"size"`
}

type remoteList struct {
	Speed   string       `json:"speed"`
	Running int          `json:"running"`
	When    string       `json:"when"` // "When done": none, sleep, shutdown, close
	Items   []remoteItem `json:"items"`
}

func remoteItems(a *App) remoteList {
	s := a.m.Snapshot()
	out := remoteList{Speed: sizeWords(s.TotalSpeed) + "/s", Running: s.Running, When: a.WhenDoneNow(), Items: []remoteItem{}}
	for _, v := range s.Downloads {
		it := remoteItem{ID: v.ID, Name: viewName(v), Status: string(v.Status), Words: statusWords(v), Pct: -1, Group: v.Set,
			Kind: v.Category, Limit: v.Limit, Size: v.Size}
		switch {
		case v.Torrent != nil:
			it.Kind = "torrent"
		case v.Video:
			it.Kind = "video"
		}
		if v.Size > 0 {
			it.Pct = float64(v.Downloaded) * 100 / float64(v.Size)
		}
		if v.Status == engine.StatusDone && v.Scan != engine.ScanThreat {
			if fi, err := os.Stat(v.SavedAs); err == nil && !fi.IsDir() {
				it.File = true
			}
		}
		out.Items = append(out.Items, it)
	}
	// A very long list: the newest 300 (the page shows them newest first).
	if len(out.Items) > 300 {
		out.Items = out.Items[len(out.Items)-300:]
	}
	return out
}

// remoteReq is everything the phone page sends (each act uses some of it).
type remoteReq struct {
	Act      string        `json:"act"`
	ID       string        `json:"id"`
	Link     string        `json:"link"`
	Delete   bool          `json:"delete"`
	KB       int64         `json:"kb"` // speed limit, KB a second (0 = none)
	Kind     string        `json:"kind"`
	Words    string        `json:"words"`
	Cat      string        `json:"cat"`
	I        int           `json:"i"`
	Title    string        `json:"title"`
	Quality  string        `json:"quality"`
	Playlist bool          `json:"playlist"`
	Entries  []video.Entry `json:"entries"`
	Live     bool          `json:"live"`
	Minutes  int           `json:"minutes"`
	Subs     []string      `json:"subs"`
	Hash     string        `json:"hash"`
	Want     []bool        `json:"want"`
}

// phoneVideo is the phone's video box.
type phoneVideo struct {
	Title    string         `json:"title"`
	Uploader string         `json:"uploader"`
	Site     string         `json:"site"`
	Thumb    string         `json:"thumb"`
	Duration float64        `json:"duration"`
	Live     bool           `json:"live"`
	Playlist bool           `json:"playlist"`
	Entries  []video.Entry  `json:"entries"`
	Choices  []video.Choice `json:"choices"`
	Default  string         `json:"default"`
	Subs     []video.Sub    `json:"subs"`
}

// phoneTorrent is the phone's torrent box.
type phoneTorrent struct {
	Hash  string         `json:"hash"`
	Name  string         `json:"name"`
	Size  int64          `json:"size"`
	Files []engine.TFile `json:"files"`
}

// phoneResult is one search result on the phone.
type phoneResult struct {
	I        int     `json:"i"`
	Kind     string  `json:"kind"`
	Title    string  `json:"title"`
	From     string  `json:"from"`
	Size     int64   `json:"size"`
	Seeds    int     `json:"seeds"`
	Duration float64 `json:"duration"`
	Uploader string  `json:"uploader"`
	Live     bool    `json:"live"`
}

func (p *phoneServer) serveRemote(w http.ResponseWriter, r *http.Request, parts []string) {
	p.mu.Lock()
	secret, a := p.remote, p.app
	p.mu.Unlock()
	if secret == "" || subtle.ConstantTimeCompare([]byte(parts[1]), []byte(secret)) != 1 {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `<!doctype html><meta name="viewport" content="width=device-width"><body style="font:18px sans-serif;padding:24px;background:#111214;color:#efeff1">The remote is off. In SwiftGet on the computer: Settings &gt; Phone &gt; Use the phone as a remote.</body>`)
		return
	}
	what := ""
	if len(parts) == 3 {
		what = parts[2]
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
	reply := func(v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	switch {
	case what == "" && r.Method == http.MethodGet:
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		// Video pictures come from the video sites themselves (img-src https:).
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src 'self' https: data:")
		_, _ = w.Write(remotePage)
	case what == "list" && r.Method == http.MethodGet:
		reply(remoteItems(a))
	case strings.HasPrefix(what, "file/") && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		path, _, err := a.awayFile(strings.TrimPrefix(what, "file/"))
		if err != nil {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusGone)
			fmt.Fprint(w, err.Error())
			return
		}
		sendFile(w, r, path, filepath.Base(path))
	case strings.HasPrefix(what, "search/") && r.Method == http.MethodGet:
		st, err := a.SearchStatus(strings.TrimPrefix(what, "search/"))
		if err != nil {
			reply(map[string]any{"error": err.Error()})
			return
		}
		res := []phoneResult{}
		for i, x := range st.Results {
			res = append(res, phoneResult{I: i, Kind: x.Kind, Title: x.Title, From: x.From, Size: x.Size, Seeds: x.Seeds,
				Duration: x.Duration, Uploader: x.Uploader, Live: x.Live})
		}
		reply(map[string]any{"results": res, "waiting": st.Waiting, "done": st.Done})
	case what == "do" && r.Method == http.MethodPost:
		// Only the page itself: a custom header cannot be sent by another site
		// without asking first (and nobody answers that question here).
		if r.Header.Get("X-SwiftGet") != "1" {
			http.Error(w, "no", http.StatusForbidden)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
		var req remoteReq
		if json.NewDecoder(r.Body).Decode(&req) != nil {
			http.Error(w, "bad", http.StatusBadRequest)
			return
		}
		out, err := remoteDo(a, req)
		if err != nil {
			reply(map[string]any{"error": err.Error()})
			return
		}
		reply(out)
	default:
		http.NotFound(w, r)
	}
}

// remoteDo does one thing asked by the phone page.
func remoteDo(a *App, req remoteReq) (map[string]any, error) {
	msg := func(s string) map[string]any { return map[string]any{"msg": s} }
	switch req.Act {
	case "pause":
		a.m.Pause(req.ID)
	case "resume":
		a.m.Resume(req.ID)
	case "pauseall":
		a.m.PauseAll()
	case "resumeall":
		a.m.ResumeAll()
	case "remove":
		d, ok := a.m.Get(req.ID)
		if !ok {
			return nil, errors.New("This download is not in the list any more.")
		}
		a.m.Remove(req.ID, req.Delete)
		if req.Delete {
			return msg("Removed, and its file deleted: " + d.FileName), nil
		}
		return msg("Removed from the list (the file stays): " + d.FileName), nil
	case "limit":
		if req.KB < 0 || req.KB > 10<<20 {
			return nil, errors.New("Write a speed in KB/s, or 0 for no limit.")
		}
		a.m.SetLimit(req.ID, req.KB<<10)
		if req.KB == 0 {
			return msg("No speed limit."), nil
		}
		return msg(fmt.Sprintf("Limited to %d KB/s.", req.KB)), nil
	case "whendone":
		if err := whenDoneAway(a, req.Kind); err != nil {
			return nil, err
		}
		if req.Kind == "none" {
			return msg("When done: do nothing."), nil
		}
		return msg("When everything is done: " + strings.ToLower(WhenWords[req.Kind]) + ". It waits one minute first, and can be cancelled at the computer."), nil
	case "add":
		link := strings.TrimSpace(req.Link)
		if k := linkKind(a, link); k != "" && !strings.Contains(link, "\n") {
			return map[string]any{"need": k}, nil // the phone opens its video or torrent box
		}
		n, err := awayAdd(a, link)
		if err != nil {
			return nil, err
		}
		return msg("Added " + plural(n, "download", "downloads") + "."), nil
	case "video":
		v, err := a.LookVideo(req.Link)
		if err != nil {
			return nil, err
		}
		return map[string]any{"video": phoneVideo{Title: v.Title, Uploader: v.Uploader, Site: v.Site, Thumb: v.Thumb, Duration: v.Duration,
			Live: v.Live, Playlist: v.Playlist, Entries: v.Entries, Choices: v.Choices, Default: v.Default, Subs: v.Subs}}, nil
	case "videoadd":
		n, err := a.AddVideo(VideoRequest{Link: req.Link, Title: req.Title, Quality: req.Quality, Subs: req.Subs,
			Playlist: req.Playlist, Entries: req.Entries, Live: req.Live, Minutes: req.Minutes})
		if err != nil {
			return nil, err
		}
		if req.Live {
			return msg("Recording started."), nil
		}
		return msg("Added " + plural(n, "video", "videos") + "."), nil
	case "torrent":
		t, err := a.LookTorrent(req.Link)
		if err != nil {
			return nil, err
		}
		files := []engine.TFile{}
		for _, f := range t.Files {
			files = append(files, engine.TFile{Path: f.Path, Size: f.Size, Lang: f.Lang, Pad: f.Pad, Want: !f.Pad})
		}
		return map[string]any{"torrent": phoneTorrent{Hash: t.InfoHash, Name: t.Name, Size: t.Size, Files: files}}, nil
	case "torrentadd":
		if _, err := a.AddTorrent(TorrentAdd{InfoHash: req.Hash, Want: req.Want}); err != nil {
			return nil, err
		}
		return msg("The torrent was added."), nil
	case "search":
		id, err := a.StartSearch(req.Words, req.Cat)
		if err != nil {
			return nil, err
		}
		return map[string]any{"search": id}, nil
	case "pick":
		link, err := a.SearchPick(req.ID, req.I)
		if err != nil {
			return nil, err
		}
		k := linkKind(a, link)
		if strings.HasPrefix(link, "saved:") {
			k = "torrent"
		}
		if k == "" {
			k = "video"
		}
		return map[string]any{"link": link, "need": k}, nil
	default:
		return nil, errors.New("SwiftGet on the computer does not know that. Update SwiftGet.")
	}
	return map[string]any{}, nil
}

//go:embed remote.html
var remotePage []byte
