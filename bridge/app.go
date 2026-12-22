package bridge

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"swiftget/engine"
)

// Package bridge is the list of things the window can ask the engine to do.
// Every exported method of App becomes a JavaScript function:
// window.go.bridge.App.<Name>(...).

// App connects the window to the engine.
type App struct {
	m   *engine.Manager
	ctx context.Context // Wails window context; nil in the browser test harness

	catchPort  int    // where the browser extension reaches SwiftGet (0 = not listening)
	catchError string // why it is not listening
	pages      *Pages // parts on file host pages (nil until main starts it)

	vmu    sync.Mutex
	chrome map[string]*chromeVideo // videos looked at with the SwiftGet button in Chrome, by token

	updates *updates  // what the window was last sent (updates.go)
	start   StartInfo // how this start went (startnote.go)
}

// SetCatch records where the browser extension can reach SwiftGet (called by
// main, not by JavaScript).
func SetCatch(a *App, port int, err error) {
	a.catchPort = port
	if err != nil {
		a.catchError = err.Error()
	}
}

// Caught is called when the browser extension handed over a download: the
// window comes to the front and selects it.
func Caught(a *App, id string) {
	if a.ctx == nil {
		return
	}
	runtime.WindowUnminimise(a.ctx)
	runtime.WindowShow(a.ctx)
	runtime.EventsEmit(a.ctx, "caught", id)
}

// runtimeShow brings the window forward and tells it something.
func runtimeShow(a *App, event string, data any) {
	runtime.WindowUnminimise(a.ctx)
	runtime.WindowShow(a.ctx)
	runtime.EventsEmit(a.ctx, event, data)
}

// OpenFolderPath opens a folder in File Explorer (the tests swap it).
var OpenFolderPath = func(dir string) error { return explorer(`"` + dir + `"`) }

// OpenExtensionFolder shows the Chrome extension's folder (welcome guide, Settings > Chrome).
func (a *App) OpenExtensionFolder() error {
	f := a.ExtensionInfo().Folder
	if f == "" {
		return errors.New("The extension folder was not found next to SwiftGet. Install SwiftGet again with SwiftGet-Setup.exe.")
	}
	return OpenFolderPath(f)
}

// SetWelcomed remembers that the first-start guide was seen.
func (a *App) SetWelcomed() {
	s := a.m.Settings()
	s.Welcomed = true
	_, _ = a.m.SetSettings(s)
}

// ExtensionInfo tells the Settings box whether the browser extension can
// reach SwiftGet, and where the extension folder is.
type ExtensionInfo struct {
	Ready  bool   `json:"ready"`
	Port   int    `json:"port"`
	Error  string `json:"error"`
	Folder string `json:"folder"`
	// Connected: Chrome with the extension is on the line now; Version is its
	// version, Newest the one in Folder, Old: Chrome still runs an older one.
	Connected bool   `json:"connected"`
	Version   string `json:"version"`
	Newest    string `json:"newest"`
	Old       bool   `json:"old"`
}

func (a *App) ExtensionInfo() ExtensionInfo {
	info := ExtensionInfo{Ready: a.catchPort != 0, Port: a.catchPort, Error: a.catchError}
	info.Folder = extensionFolder()
	info.Newest = extensionVersion(info.Folder)
	if a.pages != nil && a.pages.live.Connected() {
		a.pages.mu.Lock()
		info.Version = a.pages.extVersion
		a.pages.mu.Unlock()
		info.Connected = info.Version != ""
		info.Old = info.Connected && info.Newest != "" && newer(info.Newest, info.Version)
	}
	return info
}

// New makes the bridge for a running engine.
func New(m *engine.Manager) *App { return &App{m: m, updates: newUpdates()} }

// Startup is called by main when the window opens (not by JavaScript:
// its context argument cannot come from a web page).
func Startup(a *App, ctx context.Context) {
	a.ctx = ctx
	SetSender(a, func(u Update) { runtime.EventsEmit(ctx, "snapshot", u) })
}

// Shutdown is called by main when the window closes: everything pauses
// safely, and running downloads continue next time.
func Shutdown(a *App) {
	a.stopUpdates()
	a.m.Close()
}

// Snapshot returns the current picture of all downloads.
func (a *App) Snapshot() engine.Snapshot { return a.m.Snapshot() }

// AddResult says how many links were added and what went wrong with others.
type AddResult struct {
	Added  int      `json:"added"`
	IDs    []string `json:"ids"`
	Errors []string `json:"errors"`
}

// Add adds one link, or several (one per line). A single link waits for the
// "Save file" box (if asking is on in Settings); several go straight to their
// folders, so a long list does not mean a long row of questions.
func (a *App) Add(text string) AddResult { return a.AddGrouped(text, nil) }

// BatchGroups tells the group of each link a list makes (only links made by
// a range have one), so the Add box can keep them after asking about repeats.
func (a *App) BatchGroups(text string) map[string]string {
	out := map[string]string{}
	ls, _ := ExpandGrouped(text)
	for _, l := range ls {
		if l.Group != "" {
			out[l.URL] = l.Group
		}
	}
	return out
}

// AddGrouped is Add, with groups for some links (from BatchGroups).
func (a *App) AddGrouped(text string, groups map[string]string) AddResult {
	var r AddResult
	links, err := ExpandGrouped(text) // also file[001-200].zip ranges (one group each)
	if err != nil {
		r.Errors = append(r.Errors, err.Error())
		return r
	}
	for _, l := range links {
		if g := groups[l.URL]; g != "" && l.Group == "" {
			l.Group = g
		}
		id, err := a.m.AddWith(engine.AddOptions{URL: l.URL, Ask: len(links) == 1, Set: l.Group})
		if err != nil {
			r.Errors = append(r.Errors, shorten(l.URL)+": "+err.Error())
			continue
		}
		r.Added++
		r.IDs = append(r.IDs, id)
	}
	if r.Added == 0 && len(r.Errors) == 0 {
		r.Errors = append(r.Errors, "Paste a link first.")
	}
	return r
}

func shorten(s string) string {
	if len(s) > 60 {
		return s[:57] + "..."
	}
	return s
}

func (a *App) Pause(id string)  { a.m.Pause(id) }
func (a *App) Resume(id string) { a.m.Resume(id) }
func (a *App) PauseAll()        { a.m.PauseAll() }
func (a *App) ResumeAll()       { a.m.ResumeAll() }

// Remove takes a download off the list; deleteFile also deletes the saved file.
func (a *App) Remove(id string, deleteFile bool) { a.m.Remove(id, deleteFile) }

// ChangeLink gives a stopped download a fresh link.
func (a *App) ChangeLink(id, url string) error { return a.m.ChangeLink(id, url) }

// Plan shows what saving an asking download would do (see engine.SavePlan).
func (a *App) Plan(id, name, dir string) (engine.SavePlan, error) { return a.m.Plan(id, name, dir) }

// Confirm saves an asking download under name in dir; remember keeps dir for
// this type of file; start = download now, otherwise it waits paused.
func (a *App) Confirm(id, name, dir string, remember, start bool) error {
	return a.m.Confirm(id, name, dir, remember, start)
}

// Categories are the types of file, for the remembered-folders list.
func (a *App) Categories() []string { return engine.Categories }

func (a *App) GetSettings() engine.Settings { return a.m.Settings() }

func (a *App) SaveSettings(s engine.Settings) (engine.Settings, error) { return a.m.SetSettings(s) }

// ChooseFolder opens Windows' folder picker. Returns "" if cancelled.
func (a *App) ChooseFolder(current string) string {
	if a.ctx == nil {
		return ""
	}
	dir, err := runtime.OpenDirectoryDialog(a.ctx, runtime.OpenDialogOptions{
		Title: "Choose a folder", DefaultDirectory: current,
	})
	if err != nil {
		return ""
	}
	return dir
}

// SelfTestLink is only used by the automatic check of the real window: when
// SWIFTGET_SELFTEST holds a link, the window downloads it by itself.
func (a *App) SelfTestLink() string { return os.Getenv("SWIFTGET_SELFTEST") }

// SelfTestReport lets the window say what it shows, during that check only.
func (a *App) SelfTestReport(text string) {
	if os.Getenv("SWIFTGET_SELFTEST") == "" || os.Getenv("SWIFTGET_DATA") == "" {
		return
	}
	_ = os.WriteFile(filepath.Join(os.Getenv("SWIFTGET_DATA"), "selftest.txt"), []byte(text), 0o644)
}

// ClipboardLink returns the clipboard text if it looks like a web link.
func (a *App) ClipboardLink() string {
	if a.ctx == nil {
		return ""
	}
	t, err := runtime.ClipboardGetText(a.ctx)
	if err != nil {
		return ""
	}
	t = strings.TrimSpace(t)
	if strings.HasPrefix(t, "http://") || strings.HasPrefix(t, "https://") || strings.HasPrefix(t, "ftp://") || strings.HasPrefix(strings.ToLower(t), "magnet:?") {
		return t
	}
	return ""
}

// OpenFile opens a finished file with its usual program.
func (a *App) OpenFile(id string) error {
	d, ok := a.m.Get(id)
	if !ok || d.SavedAs == "" {
		return errors.New("The file is not ready yet.")
	}
	if d.Scan == engine.ScanThreat {
		return errors.New("Windows Defender found a threat in this file, so SwiftGet will not open it.")
	}
	if _, err := os.Stat(d.SavedAs); err != nil {
		return errors.New("The file is not there any more. It may have been moved or deleted.")
	}
	return explorer(`"` + d.SavedAs + `"`)
}

// OpenFolder shows the file in File Explorer.
func (a *App) OpenFolder(id string) error {
	d, ok := a.m.Get(id)
	if !ok {
		return errors.New("That download is not in the list any more.")
	}
	if d.SavedAs != "" {
		if _, err := os.Stat(d.SavedAs); err == nil {
			return explorer(`/select,"` + d.SavedAs + `"`)
		}
	}
	dir := d.Dir
	if dir == "" {
		dir = a.m.Settings().DownloadDir
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return errors.New("Cannot open the folder: " + err.Error())
	}
	return explorer(`"` + dir + `"`)
}

// explorer starts File Explorer with an exact command line (explorer.exe is
// picky about quotes, so Go's automatic quoting is not used).
func explorer(args string) error {
	cmd := exec.Command("explorer.exe")
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: "explorer.exe " + args}
	if err := cmd.Start(); err != nil {
		return errors.New("Could not open File Explorer: " + err.Error())
	}
	go cmd.Wait() // explorer.exe often exits with a non-zero code; ignore it
	return nil
}

// Logins lists the sites with a saved username and password (no passwords).
func (a *App) Logins() []engine.Login { return a.m.Logins() }

// SetLogins saves the logins (Settings > Sites and folders).
func (a *App) SetLogins(list []engine.Login) error { return a.m.SetLogins(list) }
