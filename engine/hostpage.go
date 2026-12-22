package engine

import (
	"errors"
	"net/url"
	"sort"
	"strings"
	"time"
)

// Downloads from file hosts: the link is a page (datanodes.to/abc/x.rar)
// that gives the real file link only after a wait, a button and sometimes a
// check that you are a person. Those pages are gone through in your Chrome
// (by the extension). Until then the download waits with status "link".

// queued is the status a download goes back to when it is resumed.
func (d *Download) queued() Status {
	if d.Page != "" && !d.Linked {
		return StatusLink
	}
	return StatusWaiting
}

func pageHost(d *Download) string {
	u, err := url.Parse(d.Page)
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
}

// LinkJob is a file host page to go through.
type LinkJob struct {
	ID   string `json:"id"`
	Page string `json:"page"`
	Name string `json:"name"` // the file name expected
	Set  string `json:"set"`
}

// TakeLinkJob picks the next download that needs its link, in the order
// they were added, if its host has fewer than perHost downloads busy
// (getting a link, waiting or downloading). It is marked as being got.
func (m *Manager) TakeLinkJob(perHost int) (LinkJob, bool) {
	if perHost < 1 {
		perHost = 1
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closing {
		return LinkJob{}, false
	}
	busy := map[string]int{}
	var want []*Download
	for _, d := range m.list {
		if d.Page == "" {
			continue
		}
		switch {
		case d.resolving, d.Status == StatusWaiting, d.Status == StatusRunning, d.Status == StatusChecking:
			busy[pageHost(d)]++
		case d.Status == StatusLink && time.Now().After(d.linkAfter):
			want = append(want, d)
		}
	}
	sort.SliceStable(want, func(a, b int) bool { return want[a].Added.Before(want[b].Added) })
	for _, d := range want {
		h := pageHost(d)
		if busy[h] >= perHost {
			continue
		}
		d.resolving = true
		d.Note = "Getting the download link in Chrome…"
		name := d.FileName
		if name == "" {
			name = cleanFileName(d.NameHint)
		}
		return LinkJob{ID: d.ID, Page: d.Page, Name: name, Set: d.Set}, true
	}
	return LinkJob{}, false
}

// LinkWaiting counts downloads whose link is due to be got in Chrome now.
func (m *Manager) LinkWaiting() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, d := range m.list {
		if d.Page != "" && d.Status == StatusLink && !d.resolving && time.Now().After(d.linkAfter) {
			n++
		}
	}
	return n
}

// LinkNote shows what is happening with a page (for the list).
func (m *Manager) LinkNote(id, note string) {
	m.mu.Lock()
	if d := m.find(id); d != nil && d.resolving {
		d.Note = note
	}
	m.mu.Unlock()
}

// GiveLink sets the real file link found on the page. A download already
// partly saved carries on from where it stopped (if the file is the same
// size).
func (m *Manager) GiveLink(id string, o AddOptions) error {
	u, err := url.Parse(strings.TrimSpace(o.URL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return errors.New("the page did not give a web link")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.find(id)
	if d == nil {
		return errors.New("That download is not in the list any more.")
	}
	d.resolving = false
	d.URL = u.String()
	d.Linked = true
	d.Referer = strings.TrimSpace(o.Referer)
	d.UserAgent = strings.TrimSpace(o.UserAgent)
	d.Cookie, d.CookieHost = "", ""
	if c := strings.TrimSpace(o.Cookie); c != "" && !strings.ContainsAny(c, "\r\n") && len(c) <= 32768 {
		d.Cookie, d.CookieHost = c, strings.ToLower(u.Hostname())
	}
	if d.FileName == "" && o.FileName != "" {
		d.NameHint = o.FileName
	}
	d.relinked = d.Downloaded() > 0
	d.Error = ""
	Logf("#%s got its file link from Chrome: %s", d.ID, d.URL)
	if d.relinked {
		d.Note = "Got a fresh link. It carries on from where it stopped."
	} else {
		d.Note = ""
	}
	if d.Status == StatusLink {
		d.Status = StatusWaiting
	}
	m.scheduleLocked()
	m.requestSave()
	return nil
}

// LinkFailed: the page could not be gone through. With again it waits for
// another try (it is offered again later); otherwise it stops with msg.
func (m *Manager) LinkFailed(id, msg string, again bool) {
	m.mu.Lock()
	if d := m.find(id); d != nil {
		d.resolving = false
		Logf("#%s host page %s did not give the file: %s (try again later: %v)", d.ID, d.Page, msg, again)
		if again && d.Status == StatusLink {
			d.Note = msg
		} else if d.Status == StatusLink && m.nextMirrorLocked(d, msg) {
			// trying the same file on another host
		} else if d.Status == StatusLink {
			d.Status = StatusError
			d.Error = msg
			d.Note = ""
		}
	}
	m.mu.Unlock()
	m.requestSave()
}

// LinkLater: the host said to wait (a free-download limit, a busy server):
// it is offered again after wait, with msg shown meanwhile.
func (m *Manager) LinkLater(id, msg string, wait time.Duration) {
	m.mu.Lock()
	if d := m.find(id); d != nil {
		d.resolving = false
		if d.Status == StatusLink {
			Logf("#%s host says wait %s: %s", d.ID, wait.Round(time.Second), msg)
			d.Note = msg
			d.linkAfter = time.Now().Add(wait)
		}
	}
	m.mu.Unlock()
}

// relinkLocked: a file host link that stopped working (they run out after
// a while) is got again from its page, up to 3 times, instead of failing.
func (m *Manager) relinkLocked(d *Download, err error) bool {
	if d.Page == "" {
		return false
	}
	if d.Relinks >= 3 {
		return m.nextMirrorLocked(d, "Its links kept failing.")
	}
	var he *httpError
	var fe *fatalError
	if !(errors.As(err, &he) && (he.Code == 401 || he.Code == 403 || he.Code == 404 || he.Code == 410 || he.Code == 416)) &&
		!(errors.As(err, &fe) && fe == errNotFile) {
		return false
	}
	d.Relinks++
	d.Linked = false
	d.Status = StatusLink
	d.Error = ""
	d.Note = "The link ran out; getting a fresh one from the page."
	return true
}

// errNotFile: the link opened a web page instead of the file.
var errNotFile = &fatalError{"This link opens a web page (probably a file host's page with a download button), not the file itself. Use \"Grab page\" on the page that lists the links, or open it in Chrome."}

// nextMirrorLocked moves a download to the same file on the next file host
// (FitGirl and others list each part on several hosts). why is what went
// wrong on the host it leaves. False when there is no other host left.
func (m *Manager) nextMirrorLocked(d *Download, why string) bool {
	if d.Page == "" || len(d.Mirrors) == 0 {
		return false
	}
	from := pageHost(d)
	Logf("#%s moves from %s to another host (%s)", d.ID, from, why)
	d.Page, d.Mirrors = d.Mirrors[0], d.Mirrors[1:]
	d.Linked, d.Relinks, d.resolving = false, 0, false
	d.Status, d.Error = StatusLink, ""
	d.linkAfter = time.Time{}
	why = strings.TrimRight(strings.TrimSpace(why), ".")
	if why != "" {
		why = " (" + why + ")"
	}
	d.Note = from + " could not give this part" + why + ". Trying " + pageHost(d) + " instead."
	return true
}
