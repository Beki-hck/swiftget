package bridge

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"swiftget/engine"
)

// More of the Telegram bot (user request, 5 Dec 2026): a details page per download
// (pause, retry, limit, choose files, remove), ticking a torrent's files in the
// chat, .torrent files sent into the chat, a speed limit for everything, the
// "/" menu, and messages when something goes wrong.

// commandOf is the command in a message: "/list" or "/list@TeaBot", or one of
// the keyboard's one-word buttons ("" = not a command: a link or words).
func commandOf(t string) string {
	t = strings.TrimSpace(t)
	if strings.HasPrefix(t, "/") {
		f := strings.TrimPrefix(strings.Fields(t)[0], "/")
		if i := strings.Index(f, "@"); i >= 0 {
			f = f[:i]
		}
		return strings.ToLower(f)
	}
	switch l := strings.ToLower(t); l {
	case "list", "finished", "help", "speed":
		return l
	case "open on pc":
		return "open"
	}
	return ""
}

// openLink opens a web page in Chrome on the computer (Open on PC).
func (b *tgBot) openLink(chat int64, link string) {
	link = strings.TrimSpace(link)
	if !webLink(link) {
		b.send(chat, "Only one web link (starting with http:// or https://) can be opened on the computer.", nil)
		return
	}
	if err := OpenOnPC(link); err != nil {
		b.send(chat, "Could not open it on the computer: "+err.Error(), nil)
		return
	}
	b.send(chat, "Opened in Chrome on the computer:\n"+link, nil)
}

// stateMark is a small sign for a download's state in the List.
func stateMark(v engine.View) string {
	switch v.Status {
	case engine.StatusRunning:
		if v.Size > 0 {
			return fmt.Sprintf("▶ %d%%", v.Downloaded*100/v.Size)
		}
		return "▶"
	case engine.StatusPaused:
		return "⏸"
	case engine.StatusError:
		return "⚠"
	case engine.StatusDone:
		return "✓"
	}
	return "…"
}

func (b *tgBot) setCommands(ctx context.Context, tok string) {
	type cmd struct {
		Command     string `json:"command"`
		Description string `json:"description"`
	}
	c, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	_ = b.callWith(c, tok, "setMyCommands", map[string]any{"commands": []cmd{
		{"list", "Downloads now (tap one for its details)"},
		{"finished", "Finished downloads (get small files here)"},
		{"pauseall", "Pause everything"},
		{"resumeall", "Resume everything"},
		{"speed", "A speed limit for everything"},
		{"whendone", "Sleep or shut down when all are done"},
		{"open", "Open a web page in Chrome on the computer"},
		{"help", "What I can do"},
	}}, nil)
}

func (b *tgBot) view(id string) (engine.View, bool) {
	for _, v := range b.a.m.Snapshot().Downloads {
		if v.ID == id {
			return v, true
		}
	}
	return engine.View{}, false
}

// ---- one download's details

func (b *tgBot) detail(id string) (string, [][]tgButton) {
	v, ok := b.view(id)
	if !ok {
		return "This download is not in the list any more.", [][]tgButton{{{"Back to the list", "l"}}}
	}
	var sb strings.Builder
	sb.WriteString(viewName(v) + "\n" + statusWords(v))
	if v.Size > 0 && v.Status != engine.StatusDone {
		fmt.Fprintf(&sb, "\n%d%% · %s of %s", v.Downloaded*100/v.Size, sizeWords(float64(v.Downloaded)), sizeWords(float64(v.Size)))
	}
	if v.Status == engine.StatusRunning && v.ETA > 0 {
		sb.WriteString("\nTime left: about " + leftWords(v.ETA))
	}
	if v.Limit > 0 {
		sb.WriteString("\nIts own speed limit: " + sizeWords(float64(v.Limit)) + "/s")
	}
	if t := v.Torrent; t != nil {
		fmt.Fprintf(&sb, "\nTorrent: %d of %d files ticked · %d people", t.Files, t.All, t.Peers)
	}
	if v.Host != "" {
		sb.WriteString("\nFrom: " + v.Host)
	}
	var keys [][]tgButton
	var row []tgButton
	switch v.Status {
	case engine.StatusRunning, engine.StatusWaiting, engine.StatusChecking, engine.StatusLink:
		row = append(row, tgButton{"Pause", "p2:" + id})
	case engine.StatusPaused:
		row = append(row, tgButton{"Resume", "r2:" + id})
	case engine.StatusError:
		row = append(row, tgButton{"Try again", "r2:" + id})
	case engine.StatusDone:
		if _, size, err := b.a.awayFile(id); err == nil && size <= TelegramFileMax {
			row = append(row, tgButton{"Send the file here", "f:" + id})
		}
	}
	if v.Status != engine.StatusDone {
		row = append(row, tgButton{"Limit speed", "lmo:" + id})
	}
	if len(row) > 0 {
		keys = append(keys, row)
	}
	if v.Torrent != nil {
		keys = append(keys, []tgButton{{"Choose files", "cf:" + id}})
	}
	keys = append(keys, []tgButton{{"Remove…", "rmq:" + id}}, []tgButton{{"Refresh", "d:" + id}, {"Back to the list", "l"}})
	return sb.String(), keys
}

func leftWords(sec int64) string {
	switch {
	case sec < 60:
		return "a minute"
	case sec < 3600:
		return fmt.Sprintf("%d min", (sec+59)/60)
	case sec < 48*3600:
		return fmt.Sprintf("%d h %d min", sec/3600, sec%3600/60)
	}
	return fmt.Sprintf("%d days", sec/86400)
}

// ---- speed limit for everything

var speedChoices = []int64{0, 100, 300, 500, 1024, 2048}

func kbWords(kb int64) string {
	if kb == 0 {
		return "No limit"
	}
	if kb >= 1024 {
		return fmt.Sprintf("%g MB/s", float64(kb)/1024)
	}
	return fmt.Sprintf("%d KB/s", kb)
}

func (b *tgBot) speedText() (string, [][]tgButton) {
	lim := b.a.m.Settings().SpeedLimit
	now := "none"
	if lim > 0 {
		now = sizeWords(float64(lim)) + "/s"
	}
	var keys [][]tgButton
	var row []tgButton
	for _, kb := range speedChoices {
		label := kbWords(kb)
		if kb<<10 == lim {
			label = "• " + label
		}
		row = append(row, tgButton{label, fmt.Sprintf("sl:%d", kb)})
		if len(row) == 3 {
			keys = append(keys, row)
			row = nil
		}
	}
	return "Speed limit for all downloads together (now: " + now + "). Torrents count too.", keys
}

// ---- ticking a torrent's files in the chat

type tgGroup struct {
	name string
	idx  []int
	size int64
	lang string
}

// groupsOf puts a torrent's files in groups: each file or folder right
// under the torrent's own folder (a game's language packs are files there).
func groupsOf(files []engine.TFile) []tgGroup {
	root := ""
	for i, f := range files {
		if f.Pad {
			continue
		}
		first, _, more := strings.Cut(f.Path, "/")
		if !more {
			root = ""
			break
		}
		if i == 0 || root == "" {
			root = first
		}
		if first != root {
			root = ""
			break
		}
	}
	var out []tgGroup
	at := map[string]int{}
	for i, f := range files {
		if f.Pad {
			continue
		}
		p := f.Path
		if root != "" {
			p = strings.TrimPrefix(p, root+"/")
		}
		key, _, folder := strings.Cut(p, "/")
		if folder {
			key += "/"
		}
		g, ok := at[key]
		if !ok {
			g = len(out)
			at[key] = g
			out = append(out, tgGroup{name: key, lang: f.Lang})
		}
		out[g].idx = append(out[g].idx, i)
		out[g].size += f.Size
		if out[g].lang != f.Lang {
			out[g].lang = ""
		}
	}
	return out
}

const chooserPage = 15

func (b *tgBot) chooser(id string, l *tgLook) (string, [][]tgButton) {
	gs := groupsOf(l.files)
	var n, all int
	var size int64
	langs := false
	for i, f := range l.files {
		if f.Pad {
			continue
		}
		all++
		if l.want[i] {
			n++
			size += f.Size
		}
		if f.Lang != "" && f.Lang != "english" {
			langs = true
		}
	}
	pages := (len(gs) + chooserPage - 1) / chooserPage
	if l.page >= pages {
		l.page = pages - 1
	}
	if l.page < 0 {
		l.page = 0
	}
	text := fmt.Sprintf("%s\nTicked %d of %d files · %s\nTap a line to tick or untick it:", l.title, n, all, sizeWords(float64(size)))
	var keys [][]tgButton
	for gi := l.page * chooserPage; gi < len(gs) && gi < (l.page+1)*chooserPage; gi++ {
		g := gs[gi]
		on := 0
		for _, i := range g.idx {
			if l.want[i] {
				on++
			}
		}
		mark := "☐"
		if on == len(g.idx) {
			mark = "☑"
		} else if on > 0 {
			mark = "◐"
		}
		label := mark + " " + clip(g.name, 32) + " · " + sizeWords(float64(g.size))
		if g.lang != "" {
			label += " · " + strings.ToUpper(g.lang[:1]) + g.lang[1:]
		}
		keys = append(keys, []tgButton{{label, fmt.Sprintf("tc:%s:%d", id, gi)}})
	}
	if pages > 1 {
		nav := []tgButton{}
		if l.page > 0 {
			nav = append(nav, tgButton{"◀ Back", fmt.Sprintf("tp:%s:%d", id, l.page-1)})
		}
		nav = append(nav, tgButton{fmt.Sprintf("Page %d of %d", l.page+1, pages), fmt.Sprintf("tp:%s:%d", id, l.page)})
		if l.page < pages-1 {
			nav = append(nav, tgButton{"Next ▶", fmt.Sprintf("tp:%s:%d", id, l.page+1)})
		}
		keys = append(keys, nav)
	}
	quick := []tgButton{{"Tick all", "ta:" + id + ":all"}, {"Tick none", "ta:" + id + ":none"}}
	if langs {
		quick = append(quick, tgButton{"Only English", "ta:" + id + ":en"})
	}
	keys = append(keys, quick)
	if l.dlID != "" {
		keys = append(keys, []tgButton{{"Save the ticks", "tgo:" + id}})
	} else {
		keys = append(keys, []tgButton{{"Download " + sizeWords(float64(size)), "tgo:" + id}})
	}
	return text, keys
}

// ---- .torrent files sent into the chat

func (b *tgBot) onTorrentFile(chat int64, fileID, name string, size int64) {
	if !strings.HasSuffix(strings.ToLower(name), ".torrent") {
		b.send(chat, "I can only take .torrent files. For anything else, send its link.", nil)
		return
	}
	if size > 10<<20 {
		b.send(chat, "This is too big to be a torrent file.", nil)
		return
	}
	var f struct {
		FilePath string `json:"file_path"`
	}
	if err := b.call("getFile", map[string]any{"file_id": fileID}, &f); err != nil || f.FilePath == "" {
		b.send(chat, "Could not get the file from Telegram. Send it again.", nil)
		return
	}
	b.mu.Lock()
	tok := b.token
	b.mu.Unlock()
	resp, err := b.client.Get(TelegramAPI + "/file/bot" + tok + "/" + f.FilePath)
	if err != nil {
		b.send(chat, "Could not get the file from Telegram. Send it again.", nil)
		return
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 10<<20+1))
	resp.Body.Close()
	if err != nil || resp.StatusCode != http.StatusOK {
		b.send(chat, "Could not get the file from Telegram. Send it again.", nil)
		return
	}
	c, err := b.a.torrents()
	if err != nil {
		b.send(chat, err.Error(), nil)
		return
	}
	m, err := c.LookFile(data)
	if err != nil {
		b.send(chat, err.Error(), nil)
		return
	}
	b.torrentLook(chat, "saved:"+m.InfoHash)
}

// ---- the buttons

// onMore handles the buttons of the details page, the file chooser and the
// speed choices; false = not one of these.
func (b *tgBot) onMore(c *tgCallback, chat int64, msg int, parts []string) bool {
	arg := func(i int) string {
		if i < len(parts) {
			return parts[i]
		}
		return ""
	}
	show := func(note, id string) {
		b.answer(c, note)
		t, k := b.detail(id)
		b.edit(chat, msg, t, k)
	}
	switch parts[0] {
	case "och": // just Chrome, so parts waiting for it can go on
		b.mu.Lock()
		b.openNext = time.Time{}
		b.mu.Unlock()
		if err := OpenOnPC(""); err != nil {
			b.answer(c, err.Error())
			return true
		}
		b.answer(c, "Chrome is opening on the computer.")
		b.send(chat, "Opened Chrome on the computer. Parts that wait for Chrome go on in a moment.", nil)
	case "d":
		show("", arg(1))
	case "p2":
		b.a.m.Pause(arg(1))
		show("Paused.", arg(1))
	case "r2":
		b.a.m.Resume(arg(1))
		show("Started again.", arg(1))
	case "lmo":
		id := arg(1)
		var keys [][]tgButton
		var row []tgButton
		for _, kb := range speedChoices {
			row = append(row, tgButton{kbWords(kb), fmt.Sprintf("lm:%s:%d", id, kb)})
			if len(row) == 3 {
				keys = append(keys, row)
				row = nil
			}
		}
		keys = append(keys, []tgButton{{"Back", "d:" + id}})
		b.answer(c, "")
		v, _ := b.view(id)
		b.edit(chat, msg, "A speed limit for "+viewName(v)+" only:", keys)
	case "lm":
		var kb int64
		if _, err := fmt.Sscan(arg(2), &kb); err != nil || kb < 0 {
			b.answer(c, "")
			return true
		}
		b.a.m.SetLimit(arg(1), kb<<10)
		show("Limit: "+strings.ToLower(kbWords(kb))+".", arg(1))
	case "rmq":
		id := arg(1)
		v, ok := b.view(id)
		if !ok {
			show("", id)
			return true
		}
		b.answer(c, "")
		b.edit(chat, msg, "Remove "+viewName(v)+" from the list?", [][]tgButton{
			{{"Remove, keep the file", "rm:" + id + ":0"}},
			{{"Remove and delete the file", "rm:" + id + ":1"}},
			{{"Back", "d:" + id}}})
	case "rm":
		id := arg(1)
		v, ok := b.view(id)
		if !ok {
			show("", id)
			return true
		}
		del := arg(2) == "1"
		b.a.m.Remove(id, del)
		b.answer(c, "Removed.")
		what := "Removed from the list (the file stays): " + viewName(v)
		if del {
			what = "Removed, and its file deleted: " + viewName(v)
		}
		b.edit(chat, msg, what, [][]tgButton{{{"Back to the list", "l"}}})
	case "cf":
		id := arg(1)
		t, err := b.a.m.TorrentFiles(id)
		if err != nil {
			b.answer(c, err.Error())
			return true
		}
		l := &tgLook{title: t.Name, dlID: id, files: t.Files}
		l.want = make([]bool, len(t.Files))
		for i, f := range t.Files {
			l.want[i] = f.Want && !f.Pad
		}
		tok := b.keep(l)
		b.answer(c, "")
		tx, k := b.chooser(tok, l)
		b.edit(chat, msg, tx, k)
	case "tch":
		l := b.look(arg(1))
		if l == nil || l.hash == "" {
			b.answer(c, "This button is too old. Send the link again.")
			return true
		}
		b.mu.Lock()
		if l.want == nil {
			l.want = make([]bool, len(l.files))
			for i, f := range l.files {
				l.want[i] = !f.Pad
			}
		}
		b.mu.Unlock()
		b.answer(c, "")
		tx, k := b.chooser(arg(1), l)
		b.edit(chat, msg, tx, k)
	case "tc", "tp", "ta":
		l := b.look(arg(1))
		if l == nil || l.want == nil {
			b.answer(c, "This button is too old. Send the link again.")
			return true
		}
		b.mu.Lock()
		switch parts[0] {
		case "tc":
			var g int
			gs := groupsOf(l.files)
			if _, err := fmt.Sscan(arg(2), &g); err == nil && g >= 0 && g < len(gs) {
				all := true
				for _, i := range gs[g].idx {
					all = all && l.want[i]
				}
				for _, i := range gs[g].idx {
					l.want[i] = !all
				}
			}
		case "tp":
			_, _ = fmt.Sscan(arg(2), &l.page)
		case "ta":
			for i, f := range l.files {
				switch arg(2) {
				case "all":
					l.want[i] = !f.Pad
				case "none":
					l.want[i] = false
				case "en":
					l.want[i] = !f.Pad && (f.Lang == "" || f.Lang == "english")
				}
			}
		}
		b.mu.Unlock()
		b.answer(c, "")
		tx, k := b.chooser(arg(1), l)
		b.edit(chat, msg, tx, k)
	case "tgo":
		l := b.look(arg(1))
		if l == nil || l.want == nil {
			b.answer(c, "This button is too old. Send the link again.")
			return true
		}
		b.mu.Lock()
		want := append([]bool(nil), l.want...)
		b.mu.Unlock()
		any := false
		for _, w := range want {
			any = any || w
		}
		if !any {
			b.answer(c, "Tick at least one file.")
			return true
		}
		if l.dlID != "" {
			if err := b.a.m.SetTorrentFiles(l.dlID, want); err != nil {
				b.answer(c, "")
				b.send(chat, err.Error(), nil)
				return true
			}
			show("Saved.", l.dlID)
			return true
		}
		if _, err := b.a.AddTorrent(TorrentAdd{InfoHash: l.hash, Want: want}); err != nil {
			b.answer(c, "")
			b.send(chat, err.Error(), nil)
			return true
		}
		b.answer(c, "Added.")
		b.edit(chat, msg, "Downloading the torrent "+l.title+" (the files you ticked). I will tell you when it is done.", nil)
	case "sl":
		var kb int64
		if _, err := fmt.Sscan(arg(1), &kb); err != nil || kb < 0 {
			b.answer(c, "")
			return true
		}
		s := b.a.m.Settings()
		s.SpeedLimit = kb << 10
		if _, err := b.a.m.SetSettings(s); err != nil {
			b.answer(c, err.Error())
			return true
		}
		b.answer(c, "Speed limit: "+strings.ToLower(kbWords(kb))+".")
		t, k := b.speedText()
		b.edit(chat, msg, t, k)
	case "rea":
		n := 0
		for _, v := range b.a.m.Snapshot().Downloads {
			if v.Status == engine.StatusError {
				b.a.m.Resume(v.ID)
				n++
			}
		}
		b.answer(c, fmt.Sprintf("Started %d again.", n))
	default:
		return false
	}
	return true
}

// ---- messages when something goes wrong

// TelegramChromeWait: parts waiting for Chrome this long, with Chrome not
// connected, give one message.
var TelegramChromeWait = 2 * time.Minute

type tgWatch struct {
	started   bool
	said      map[string]string // download id -> the stop reason already told
	needYou   string
	linkSince time.Time
	linkTold  bool
}

// AwayWatch looks for problems to tell the paired Telegram chat about
// (called with each new picture of the list, from StartDesk).
func AwayWatch(a *App, snap engine.Snapshot) {
	tgMu.Lock()
	b := tgBots[a]
	tgMu.Unlock()
	if b == nil {
		return
	}
	b.mu.Lock()
	chat, on := b.chat, b.token != "" && !b.quiet
	w := &b.watch
	b.mu.Unlock()
	if !on || chat == 0 {
		return
	}
	if w.said == nil {
		w.said = map[string]string{}
	}
	var fresh []engine.View
	links := 0
	for _, v := range snap.Downloads {
		switch v.Status {
		case engine.StatusError:
			if w.said[v.ID] != v.Error {
				w.said[v.ID] = v.Error
				if w.started {
					fresh = append(fresh, v)
				}
			}
		case engine.StatusLink:
			links++
			delete(w.said, v.ID)
		default:
			delete(w.said, v.ID)
		}
	}
	first := !w.started
	w.started = true
	switch {
	case len(fresh) == 1:
		v := fresh[0]
		go b.send(chat, "⚠ Stopped: "+viewName(v)+"\n"+v.Error, [][]tgButton{{{"Try again", "r2:" + v.ID}, {"Details", "d:" + v.ID}}})
	case len(fresh) > 1:
		var sb strings.Builder
		fmt.Fprintf(&sb, "⚠ %d downloads stopped:", len(fresh))
		for i, v := range fresh {
			if i == 5 {
				fmt.Fprintf(&sb, "\n…and %d more", len(fresh)-5)
				break
			}
			sb.WriteString("\n• " + clipName(viewName(v), 60) + ": " + clip(v.Error, 80))
		}
		go b.send(chat, sb.String(), [][]tgButton{{{"Try them all again", "rea"}, {"List", "l"}}})
	}
	p := a.PartsStatus()
	if p.NeedYou != w.needYou {
		w.needYou = p.NeedYou
		if p.NeedYou != "" && !first {
			go b.send(chat, "Chrome needs you on the computer: a page asks if you are a person ("+p.NeedYou+"). Click it at the computer, or from your phone with Chrome Remote Desktop; the other parts keep going.",
				[][]tgButton{{{"Open Remote Desktop", "url:" + RemoteDesktopURL}}})
		}
	}
	if links > 0 && !p.Chrome {
		if w.linkSince.IsZero() {
			w.linkSince = time.Now()
		}
		if !w.linkTold && time.Since(w.linkSince) >= TelegramChromeWait {
			w.linkTold = true
			go b.send(chat, fmt.Sprintf("%s wait for Chrome, but Chrome (with SwiftGet's extension) is not open on the computer. They continue when Chrome is opened there.",
				plural(links, "download", "downloads")), [][]tgButton{{{"Open Chrome on the PC", "och"}}})
		}
	} else {
		w.linkSince, w.linkTold = time.Time{}, false
	}
}
