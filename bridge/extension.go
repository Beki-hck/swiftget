package bridge

import (
	"encoding/json"
	"os"
	"path/filepath"

	"swiftget/catcher"
)

// The Chrome extension's folder sits next to SwiftGet.exe. Chrome loads it
// from there ("Load unpacked"), but looks at the files again only when told
// to. So when a newer extension is in the folder than the one Chrome runs
// (after an update), SwiftGet asks the extension to load itself again: nobody
// has to press Reload in chrome://extensions.

// extensionFolder finds the folder ("" = not there; the tests swap it).
var extensionFolder = func() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	// build\SwiftGet.exe -> <project>\extension
	for _, cand := range []string{
		filepath.Join(filepath.Dir(exe), "extension"),
		filepath.Join(filepath.Dir(filepath.Dir(exe)), "extension"),
	} {
		if _, err := os.Stat(filepath.Join(cand, "manifest.json")); err == nil {
			return cand
		}
	}
	return ""
}

// extensionVersion reads the version of the extension in a folder.
func extensionVersion(folder string) string {
	if folder == "" {
		return ""
	}
	b, err := os.ReadFile(filepath.Join(folder, "manifest.json"))
	var m struct {
		Version string `json:"version"`
	}
	if err != nil || json.Unmarshal(b, &m) != nil {
		return ""
	}
	return m.Version
}

// hello: the extension came on the line and said its version. An older one is
// told once to take the newer one. (When Chrome loaded it from another folder
// it comes back just as old; then the window says what to do.)
func (p *Pages) hello(version string) {
	newest := extensionVersion(extensionFolder())
	p.mu.Lock()
	p.extVersion = version
	ask := version != "" && newest != "" && newer(newest, version) && !p.extAsked[version]
	if ask {
		p.extAsked[version] = true
	}
	p.mu.Unlock()
	if ask {
		_ = p.live.Send(catcher.Msg{Type: "reload", Version: newest})
	}
}

// OpenChromeExtensions copies chrome://extensions and opens Chrome, where it
// only has to be pasted (Chrome lets no program open that page by itself).
func (a *App) OpenChromeExtensions() error {
	if err := a.CopyText("chrome://extensions"); err != nil {
		return err
	}
	return OpenOnPC("")
}
