package search

import (
	"bufio"
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"swiftget/internal/proc"
	"sync"
	"syscall"
	"time"
)

// Plugins are qBittorrent search plugins (small Python files) the person
// added. They run with Python, through SwiftGet's own runner.

//go:embed py/*.py
var pyFiles embed.FS

// Python finds python.exe: SWIFTGET_PYTHON, the PATH (not the Microsoft Store
// stand-in, which only opens the Store), then the usual install folders.
func Python() string {
	if p := os.Getenv("SWIFTGET_PYTHON"); p != "" {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	if p, err := exec.LookPath("python.exe"); err == nil && !strings.Contains(strings.ToLower(p), `\windowsapps\`) {
		return p
	}
	var cands []string
	for _, pat := range []string{
		filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", "Python", "Python3*", "python.exe"),
		filepath.Join(os.Getenv("ProgramFiles"), "Python3*", "python.exe"),
		`C:\Python3*\python.exe`, `D:\Python3*\python.exe`, `D:\Tools\Python*\python.exe`, `D:\Programs\Python*\python.exe`,
	} {
		m, _ := filepath.Glob(pat)
		cands = append(cands, m...)
	}
	sort.Sort(sort.Reverse(sort.StringSlice(cands)))
	if len(cands) > 0 {
		return cands[0]
	}
	return ""
}

func hide(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
}

// PluginInfo is what a plugin says about itself.
type PluginInfo struct {
	ID       string   `json:"id"`       // file name without .py
	Name     string   `json:"name"`     //
	URL      string   `json:"url"`      // the site it searches
	Version  string   `json:"version"`  // from "#VERSION: 1.2"
	Cats     []string `json:"cats"`     //
	Download bool     `json:"download"` // turns its links into .torrent files itself
}

// Plugins keeps the plugin files in one folder.
type Plugins struct {
	Dir    string // <data>\search\plugins
	Python string // python.exe ("" = not found)

	mu   sync.Mutex
	info map[string]PluginInfo
	once sync.Once
	rdir string
	rerr error
}

var plugName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)
var versionLine = regexp.MustCompile(`(?m)^#\s*VERSION:\s*([0-9.]+)`)

// runnerDir writes SwiftGet's runner next to the plugins (once).
func (p *Plugins) runnerDir() (string, error) {
	p.once.Do(func() {
		p.rdir = filepath.Join(filepath.Dir(p.Dir), "runner")
		if p.rerr = os.MkdirAll(p.rdir, 0o755); p.rerr != nil {
			return
		}
		ents, _ := pyFiles.ReadDir("py")
		for _, e := range ents {
			b, _ := pyFiles.ReadFile("py/" + e.Name())
			if p.rerr = os.WriteFile(filepath.Join(p.rdir, e.Name()), b, 0o644); p.rerr != nil {
				return
			}
		}
	})
	return p.rdir, p.rerr
}

// run runs the runner; lines is told each line it prints.
func (p *Plugins) run(ctx context.Context, lines func(string), args ...string) error {
	if p.Python == "" {
		return errors.New("Search plugins need Python, which was not found. Install it from python.org (tick \"Add python.exe to PATH\"), then open SwiftGet again.")
	}
	dir, err := p.runnerDir()
	if err != nil {
		return errors.New("SwiftGet could not set up plugins: " + err.Error())
	}
	cmd := exec.CommandContext(ctx, p.Python, append([]string{"-I", "-X", "utf8", filepath.Join(dir, "runner.py")}, args...)...)
	proc.Guard(cmd) // stopping ends every copy it started
	hide(cmd)
	cmd.Dir = os.TempDir()
	var errb bytes.Buffer
	cmd.Stderr = &errb
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return errors.New("Python did not start: " + err.Error())
	}
	sc := bufio.NewScanner(out)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		lines(sc.Text())
	}
	err = cmd.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return errors.New(pyError(errb.String()))
	}
	return nil
}

// pyError turns Python's error text into one line.
func pyError(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndex(s, "ERR "); i >= 0 {
		return strings.TrimSpace(s[i+4:])
	}
	lines := strings.Split(s, "\n")
	last := strings.TrimSpace(lines[len(lines)-1])
	if last == "" {
		return "The plugin stopped with an error."
	}
	if len(last) > 200 {
		last = last[:200] + "…"
	}
	return "The plugin stopped with an error: " + last
}

// Look runs a plugin file to learn its name and categories.
func (p *Plugins) Look(ctx context.Context, path string) (PluginInfo, error) {
	id := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	var info PluginInfo
	found := false
	err := p.run(ctx, func(l string) {
		if j, ok := strings.CutPrefix(l, "SGI "); ok && json.Unmarshal([]byte(j), &info) == nil {
			found = true
		}
	}, "info", path)
	if err != nil {
		return info, err
	}
	if !found {
		return info, errors.New("This does not look like a search plugin.")
	}
	info.ID = id
	if strings.TrimSpace(info.Name) == "" {
		info.Name = id
	}
	if b, err := os.ReadFile(path); err == nil {
		if m := versionLine.FindSubmatch(b); m != nil {
			info.Version = string(m[1])
		}
	}
	if info.Cats == nil {
		info.Cats = []string{}
	}
	return info, nil
}

// List gives the added plugins (their info is read once and kept).
func (p *Plugins) List(ctx context.Context) []PluginInfo {
	ents, _ := os.ReadDir(p.Dir)
	var out []PluginInfo
	for _, e := range ents {
		if e.IsDir() || !strings.EqualFold(filepath.Ext(e.Name()), ".py") {
			continue
		}
		id := strings.TrimSuffix(e.Name(), filepath.Ext(e.Name()))
		p.mu.Lock()
		info, ok := p.info[id]
		p.mu.Unlock()
		if !ok {
			var err error
			info, err = p.Look(ctx, filepath.Join(p.Dir, e.Name()))
			if err != nil {
				info = PluginInfo{ID: id, Name: id, Cats: []string{}}
			}
			p.remember(info)
		}
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out
}

func (p *Plugins) remember(info PluginInfo) {
	p.mu.Lock()
	if p.info == nil {
		p.info = map[string]PluginInfo{}
	}
	p.info[info.ID] = info
	p.mu.Unlock()
}

// Add copies a plugin from a file on this computer or a web link (.py).
func (p *Plugins) Add(ctx context.Context, from string) (PluginInfo, error) {
	from = strings.Trim(strings.TrimSpace(from), `"`)
	var data []byte
	name := ""
	if u, err := url.Parse(from); err == nil && (u.Scheme == "http" || u.Scheme == "https") {
		name = filepath.Base(u.Path)
		b, err := fetchText(ctx, from)
		if err != nil {
			return PluginInfo{}, err
		}
		data = b
	} else {
		name = filepath.Base(from)
		fi, err := os.Stat(from)
		if err != nil || fi.IsDir() {
			return PluginInfo{}, errors.New("Could not open that file.")
		}
		if fi.Size() > 1<<20 {
			return PluginInfo{}, errors.New("This file is too big to be a search plugin.")
		}
		if data, err = os.ReadFile(from); err != nil {
			return PluginInfo{}, errors.New("Could not open that file.")
		}
	}
	if !strings.EqualFold(filepath.Ext(name), ".py") {
		return PluginInfo{}, errors.New("A search plugin is a file ending in .py (like the ones qBittorrent uses).")
	}
	id := strings.TrimSuffix(name, filepath.Ext(name))
	if !plugName.MatchString(id) || id == "runner" || id == "helpers" || id == "novaprinter" {
		return PluginInfo{}, errors.New("This plugin's file name cannot be used: " + name)
	}
	if bytes.Contains(data, []byte("<html")) || bytes.Contains(data, []byte("<!DOCTYPE")) {
		return PluginInfo{}, errors.New("That link gave a web page, not the plugin file. Use the link of the raw .py file.")
	}
	// Try it in a folder of its own first; only a working plugin is kept.
	tmp, err := os.MkdirTemp(filepath.Dir(p.Dir), "try-")
	if err != nil {
		if err := os.MkdirAll(filepath.Dir(p.Dir), 0o755); err != nil {
			return PluginInfo{}, err
		}
		if tmp, err = os.MkdirTemp(filepath.Dir(p.Dir), "try-"); err != nil {
			return PluginInfo{}, err
		}
	}
	defer os.RemoveAll(tmp)
	try := filepath.Join(tmp, id+".py")
	if err := os.WriteFile(try, data, 0o644); err != nil {
		return PluginInfo{}, err
	}
	info, err := p.Look(ctx, try)
	if err != nil {
		return PluginInfo{}, err
	}
	if err := os.MkdirAll(p.Dir, 0o755); err != nil {
		return PluginInfo{}, err
	}
	if err := os.WriteFile(filepath.Join(p.Dir, id+".py"), data, 0o644); err != nil {
		return PluginInfo{}, err
	}
	p.remember(info)
	return info, nil
}

// Remove deletes a plugin.
func (p *Plugins) Remove(id string) error {
	if !plugName.MatchString(id) {
		return errors.New("No such plugin.")
	}
	p.mu.Lock()
	delete(p.info, id)
	p.mu.Unlock()
	err := os.Remove(filepath.Join(p.Dir, id+".py"))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func fetchText(ctx context.Context, link string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return nil, errors.New("This link is not complete.")
	}
	req.Header.Set("User-Agent", "SwiftGet (download manager)")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, errors.New("Could not reach that site.")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New("The site did not give the file (" + resp.Status + ").")
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20+1))
	if err != nil {
		return nil, errors.New("The file did not arrive whole. Try again.")
	}
	if len(b) > 1<<20 {
		return nil, errors.New("This file is too big to be a search plugin.")
	}
	return b, nil
}

// Source makes one plugin a place to search.
func (p *Plugins) Source(info PluginInfo) Source { return &pluginSource{p: p, info: info} }

type pluginSource struct {
	p    *Plugins
	info PluginInfo
}

func (s *pluginSource) ID() string   { return "plugin:" + s.info.ID }
func (s *pluginSource) Name() string { return s.info.Name }

func (s *pluginSource) Search(ctx context.Context, words, cat string) ([]Result, error) {
	var out []Result
	err := s.p.run(ctx, func(l string) {
		j, ok := strings.CutPrefix(l, "SGR ")
		if !ok || len(out) >= Limit {
			return
		}
		var r struct {
			Link    string `json:"link"`
			Name    string `json:"name"`
			Size    int64  `json:"size"`
			Seeds   int    `json:"seeds"`
			Leech   int    `json:"leech"`
			Desc    string `json:"desc_link"`
			PubDate int64  `json:"pub_date"`
		}
		if json.Unmarshal([]byte(j), &r) != nil || !okLink(r.Link) {
			return
		}
		x := Result{Kind: KindTorrent, Title: r.Name, Link: r.Link, Size: r.Size, Seeds: r.Seeds, Peers: r.Leech}
		if okWeb(r.Desc) {
			x.Page = r.Desc
		}
		if r.PubDate > 0 {
			x.When = time.Unix(r.PubDate, 0).UTC().Format("2006-01-02")
		}
		out = append(out, x)
	}, "search", filepath.Join(s.p.Dir, s.info.ID+".py"), cat, words)
	if err != nil && len(out) == 0 {
		return nil, err
	}
	return out, nil
}

func okWeb(l string) bool {
	u, err := url.Parse(l)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

func okLink(l string) bool { return HashOf(l) != "" || okWeb(l) }

// Download asks a plugin to turn one of its links into a .torrent file on
// this computer (for plugins that have download_torrent). The caller deletes it.
func (p *Plugins) Download(ctx context.Context, id, link string) (string, error) {
	if !plugName.MatchString(id) {
		return "", errors.New("No such plugin.")
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	path := ""
	err := p.run(ctx, func(l string) {
		f := strings.Fields(l)
		if len(f) >= 2 && path == "" {
			// "<path> <link>": the path may hold spaces, the link does not.
			cand := strings.TrimSpace(strings.TrimSuffix(l, f[len(f)-1]))
			if _, err := os.Stat(cand); err == nil {
				path = cand
			}
		} else if len(f) == 1 && strings.HasPrefix(strings.ToLower(f[0]), "magnet:") {
			path = f[0]
		}
	}, "download", filepath.Join(p.Dir, id+".py"), link)
	if err != nil {
		return "", err
	}
	if path == "" {
		return "", errors.New("The plugin did not give a torrent for this.")
	}
	return path, nil
}

// Info gives what is known about one plugin.
func (p *Plugins) Info(id string) (PluginInfo, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	i, ok := p.info[id]
	return i, ok
}
