package engine

import (
	"errors"
	"net/url"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Folder rules and per-site options: where a file goes and how many
// connections it gets, chosen by its site and its name.

// HostOf gives a link's site without "www." ("" = not a link).
func HostOf(link string) string {
	u, err := url.Parse(strings.TrimSpace(link))
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
}

// siteFor finds the options for host (example.com also covers dl.example.com).
func siteFor(s Settings, host string) *SiteRule {
	host = strings.TrimPrefix(strings.ToLower(host), "www.")
	var best *SiteRule
	for i := range s.Sites {
		r := &s.Sites[i]
		if host == r.Host || strings.HasSuffix(host, "."+r.Host) {
			if best == nil || len(r.Host) > len(best.Host) {
				best = r
			}
		}
	}
	return best
}

var episode = regexp.MustCompile(`(?i)^(.+?)[ ._\-\[\(]+s(\d{1,2})[ ._\-]?e(\d{1,3})`)

// ShowOf finds the show of an episode's file name ("The.Tea.Show.S01E02.mkv"
// -> "The Tea Show"); "" when it is not an episode.
func ShowOf(name string) string {
	m := episode.FindStringSubmatch(name)
	if m == nil {
		return ""
	}
	show := strings.Map(func(r rune) rune {
		if r == '.' || r == '_' {
			return ' '
		}
		return r
	}, m[1])
	show = strings.Join(strings.Fields(show), " ")
	return cleanFileName(strings.Trim(show, " -"))
}

// pickDir is where a new file goes: a site's folder, then a name rule, then
// TV shows, then the usual folder for its type.
func pickDir(s Settings, name, link string) string {
	if r := siteFor(s, HostOf(link)); r != nil && r.Folder != "" {
		return r.Folder
	}
	low := strings.ToLower(name)
	for _, r := range s.Rules {
		if r.Contains != "" && strings.Contains(low, strings.ToLower(r.Contains)) {
			return r.Folder
		}
	}
	cat := Category(name)
	if s.TVShows && cat == "Videos" {
		if show := ShowOf(name); show != "" {
			return filepath.Join(s.DownloadDir, "TV Shows", show)
		}
	}
	return folderFor(s.DownloadDir, s.Folders, cat)
}

// connsFor is how many connections a download from link gets.
func connsFor(s Settings, link string) int {
	if r := siteFor(s, HostOf(link)); r != nil && r.Connections > 0 {
		return r.Connections
	}
	return s.Connections
}

// cleanRules checks the sites and rules of new settings.
func cleanRules(s *Settings) error {
	seen := map[string]bool{}
	var sites []SiteRule
	for _, r := range s.Sites {
		h := strings.TrimSpace(strings.ToLower(r.Host))
		if strings.Contains(h, "://") {
			h = HostOf(h)
		}
		h = strings.TrimPrefix(strings.Trim(h, "/ "), "www.")
		if h == "" {
			continue
		}
		if strings.ContainsAny(h, " /\\?#") {
			return errors.New("\"" + r.Host + "\" is not a site. Write it like example.com")
		}
		if seen[h] {
			continue
		}
		seen[h] = true
		if r.Connections < 0 || r.Connections > 32 {
			return errors.New("Connections for " + h + " must be from 1 to 32 (or empty).")
		}
		r.Folder = strings.TrimSpace(r.Folder)
		if r.Folder != "" && !filepath.IsAbs(r.Folder) {
			return errors.New("The folder for " + h + " must be a full path, like D:\\Downloads\\" + h + ".")
		}
		if r.Folder != "" {
			r.Folder = filepath.Clean(r.Folder)
		}
		if r.Connections == 0 && r.Folder == "" {
			continue
		}
		r.Host = h
		sites = append(sites, r)
	}
	sort.Slice(sites, func(i, j int) bool { return sites[i].Host < sites[j].Host })
	s.Sites = sites
	var rules []FolderRule
	for _, r := range s.Rules {
		r.Contains = strings.TrimSpace(r.Contains)
		r.Folder = strings.TrimSpace(r.Folder)
		if r.Contains == "" && r.Folder == "" {
			continue
		}
		if r.Contains == "" {
			return errors.New("A folder rule needs the words to look for in the file name.")
		}
		if !filepath.IsAbs(r.Folder) {
			return errors.New("The folder for \"" + r.Contains + "\" must be a full path, like D:\\Downloads\\Work.")
		}
		r.Folder = filepath.Clean(r.Folder)
		rules = append(rules, r)
	}
	s.Rules = rules
	s.WatchFolder = strings.TrimSpace(s.WatchFolder)
	if s.WatchFolder != "" {
		if !filepath.IsAbs(s.WatchFolder) {
			return errors.New("The watch folder must be a full path, like D:\\Downloads\\Torrent files.")
		}
		s.WatchFolder = filepath.Clean(s.WatchFolder)
	}
	return nil
}

// ---------- the order of the list ----------

// Move puts downloads just above another one in the list ("" = at the end).
// Lower in the list starts sooner.
func (m *Manager) Move(ids []string, before string) {
	m.mu.Lock()
	moving := map[string]bool{}
	for _, id := range ids {
		moving[id] = true
	}
	if moving[before] {
		m.mu.Unlock()
		return
	}
	var keep, moved []*Download
	for _, d := range m.list {
		if moving[d.ID] {
			moved = append(moved, d)
		} else {
			keep = append(keep, d)
		}
	}
	at := len(keep)
	for i, d := range keep {
		if d.ID == before {
			at = i
			break
		}
	}
	out := append([]*Download{}, keep[:at]...)
	out = append(out, moved...)
	m.list = append(out, keep[at:]...)
	m.mu.Unlock()
	m.requestSave()
}

// DownloadNext makes a waiting or paused download start before the others.
func (m *Manager) DownloadNext(id string) {
	m.mu.Lock()
	if d := m.find(id); d != nil && d.Status != StatusDone {
		d.Next = time.Now()
		if d.Status == StatusPaused || d.Status == StatusError {
			d.Status = d.queued()
			d.Error = ""
		}
		m.scheduleLocked()
	}
	m.mu.Unlock()
	m.requestSave()
}

func firstOf(s ...string) string {
	for _, x := range s {
		if x != "" {
			return x
		}
	}
	return ""
}

// SetOpenWhenDone chooses whether a download opens by itself when it is done.
func (m *Manager) SetOpenWhenDone(id string, on bool) {
	m.mu.Lock()
	if d := m.find(id); d != nil {
		d.OpenWhenDone = on
	}
	m.mu.Unlock()
	m.requestSave()
}
