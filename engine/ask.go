package engine

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// "Where to save" for new downloads.
//
// When "Ask where to save" is on, a new download from the browser or the Add
// box waits in StatusAsking. Meanwhile SwiftGet asks the site for the file's
// size and name (lookAhead), so the box can show them. The user then picks a
// name and folder (Plan shows what will happen, Confirm starts it). SwiftGet
// can remember the folder for that type of file, so next time the box already
// suggests it, and with asking switched off files go straight there.

// SavePlan is what the "Save file" box shows.
type SavePlan struct {
	ID         string `json:"id"`
	Name       string `json:"name"`       // the name to save as (what the user typed, or the best guess)
	Dir        string `json:"dir"`        // the folder (what the user chose, or the remembered one)
	Category   string `json:"category"`   // the type of file: Documents, Videos...
	Host       string `json:"host"`       // the site it comes from
	Size       int64  `json:"size"`       // -1 = not known (yet)
	Checking   bool   `json:"checking"`   // still asking the site for the size and name
	SaveAs     string `json:"saveAs"`     // the name it will really get (differs if Name is taken)
	Exists     bool   `json:"exists"`     // a file called Name is already in Dir
	Remembered bool   `json:"remembered"` // Dir is the remembered folder for this type
}

// folderFor is where a type of file goes: its remembered folder, or a
// sub-folder of the main download folder.
func folderFor(base string, folders map[string]string, cat string) string {
	if f := folders[cat]; f != "" {
		return f
	}
	return filepath.Join(base, cat)
}

// lookAhead finds the size and name of an asking download in the background.
// Called with m.mu held.
func (m *Manager) lookAhead(d *Download) {
	if m.probing[d.ID] {
		return
	}
	m.probing[d.ID] = true
	hdr, u := d.extra(), d.URL
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		info, err := probe(ctx, m.client, u, hdr)
		m.mu.Lock()
		defer m.mu.Unlock()
		delete(m.probing, d.ID)
		if err != nil || d.Status != StatusAsking || m.find(d.ID) == nil {
			return // not found (the download itself will say why), or already decided
		}
		d.Size = info.Size
		d.FinalURL = info.FinalURL
		d.Suggested = info.FileName
		if !m.closing {
			m.requestSave()
		}
	}()
}

// bestName is the name to suggest: the browser's choice, then the site's,
// then the end of the link. Called with m.mu held.
func bestName(d *Download) string {
	if n := cleanFileName(d.NameHint); n != "" {
		return n
	}
	if d.Suggested != "" {
		return d.Suggested
	}
	return fileNameFrom("", d.URL, "")
}

// takenLocked lists the paths other downloads in the list will use.
func (m *Manager) takenLocked(except *Download) map[string]bool {
	taken := map[string]bool{}
	for _, o := range m.list {
		if o != except && o.FileName != "" && o.Dir != "" {
			taken[strings.ToLower(filepath.Join(o.Dir, o.FileName))] = true
		}
	}
	return taken
}

// Plan shows what saving an asking download would do. Empty name or dir mean
// "suggest one".
func (m *Manager) Plan(id, name, dir string) (SavePlan, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.find(id)
	if d == nil {
		return SavePlan{}, errors.New("That download is not in the list any more.")
	}
	p := SavePlan{ID: id, Size: d.Size, Checking: m.probing[id]}
	if u, err := url.Parse(d.URL); err == nil {
		p.Host = strings.TrimPrefix(u.Hostname(), "www.")
	}
	p.Name = cleanFileName(name)
	if p.Name == "" {
		p.Name = bestName(d)
	}
	p.Category = Category(p.Name)
	p.Dir = strings.TrimSpace(dir)
	if p.Dir == "" {
		p.Dir = folderFor(m.settings.DownloadDir, m.settings.Folders, p.Category)
	}
	p.Remembered = m.settings.Folders[p.Category] != "" && strings.EqualFold(filepath.Clean(p.Dir), m.settings.Folders[p.Category])
	p.SaveAs = p.Name
	if filepath.IsAbs(p.Dir) {
		p.SaveAs = uniqueName(p.Dir, p.Name, m.takenLocked(d))
	}
	p.Exists = p.SaveAs != p.Name
	return p, nil
}

// Confirm saves an asking download under name in dir. With remember, dir
// becomes the folder for this type of file from now on. With start it starts
// (or joins the queue); without, it waits paused for Resume.
func (m *Manager) Confirm(id, name, dir string, remember, start bool) error {
	name = cleanFileName(name)
	if name == "" {
		return errors.New("Type a name for the file.")
	}
	dir = strings.TrimSpace(dir)
	if dir == "" || !filepath.IsAbs(dir) {
		return errors.New("Choose a full folder path, like D:\\Downloads\\Documents.")
	}
	dir = filepath.Clean(dir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return errors.New("Cannot use that folder: " + err.Error())
	}
	m.mu.Lock()
	d := m.find(id)
	if d == nil {
		m.mu.Unlock()
		return errors.New("That download is not in the list any more.")
	}
	if d.Status != StatusAsking {
		m.mu.Unlock()
		return errors.New("This download has already started.")
	}
	d.Dir = dir
	d.FileName = uniqueName(dir, name, m.takenLocked(d))
	if start {
		d.Status = StatusWaiting
	} else {
		d.Status = StatusPaused
	}
	var newSettings *Settings
	if remember {
		cat := Category(name)
		folders := map[string]string{} // a new map: running jobs may be reading the old one
		for k, v := range m.settings.Folders {
			folders[k] = v
		}
		if strings.EqualFold(dir, filepath.Join(m.settings.DownloadDir, cat)) {
			delete(folders, cat) // the usual place: nothing to remember
		} else {
			folders[cat] = dir
		}
		m.settings.Folders = folders
		s := m.settings
		newSettings = &s
	}
	m.scheduleLocked()
	m.mu.Unlock()
	m.requestSave()
	if newSettings != nil {
		return m.saveSettings(*newSettings)
	}
	return nil
}

// saveSettings writes the settings file. It always writes the newest
// settings (not the copy a caller took): two saves at once could otherwise
// finish in the wrong order and an older copy would win (seen in a test:
// "welcomed" was lost).
func (m *Manager) saveSettings(Settings) error {
	m.saveMu.Lock()
	defer m.saveMu.Unlock()
	s := m.Settings()
	b, _ := json.MarshalIndent(s, "", " ")
	if err := writeFileAtomic(m.settingsPath(), b); err != nil {
		return errors.New("Could not save settings: " + err.Error())
	}
	return nil
}

// FolderFor is where files of a type ("Videos", "Music"...) go now.
func (m *Manager) FolderFor(cat string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return folderFor(m.settings.DownloadDir, m.settings.Folders, cat)
}
