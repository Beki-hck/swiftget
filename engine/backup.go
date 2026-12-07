package engine

import "time"

// Backup and restore: the list of downloads goes in a backup file with the
// settings; restoring adds the downloads that are not in the list already.

// Export gives a copy of the list for a backup (login cookies left out).
func (m *Manager) Export() []Download {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Download, 0, len(m.list))
	for _, d := range m.list {
		c := d.copy()
		c.Cookie, c.CookieHost = "", ""
		out = append(out, c)
	}
	return out
}

// Import adds downloads from a backup that are not in the list yet (by id or
// by link and folder). Unfinished ones come back paused; unfinished torrents
// are left out (their list of pieces is not in the backup). It says how many
// were added and how many were left out.
func (m *Manager) Import(list []Download) (added, skipped int) {
	m.mu.Lock()
	have := map[string]bool{}
	for _, d := range m.list {
		have[d.ID] = true
		have[d.URL+"|"+d.Dir+"|"+d.FileName] = true
	}
	for _, x := range list {
		if x.ID == "" || x.URL == "" || have[x.ID] || have[x.URL+"|"+x.Dir+"|"+x.FileName] {
			skipped++
			continue
		}
		if x.Torrent != nil && x.Status != StatusDone {
			skipped++
			continue
		}
		d := x
		d.Cookie, d.CookieHost = "", ""
		if d.Status != StatusDone {
			d.Status = StatusPaused
			d.Note = "Restored from a backup. Press Resume."
		}
		if d.Added.IsZero() {
			d.Added = time.Now()
		}
		d.resolving, d.relinked = false, false
		have[d.ID] = true
		m.list = append(m.list, &d) // older ones go at the bottom
		added++
	}
	m.mu.Unlock()
	if added > 0 {
		m.requestSave()
	}
	return added, skipped
}
