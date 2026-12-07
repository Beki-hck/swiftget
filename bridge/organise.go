package bridge

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"swiftget/engine"
)

// The right-click menu, the order of the list, History, and backup / restore.

// ClipboardSet lets the test harness see what was copied.
var ClipboardSet func(text string)

// CopyText puts text on the clipboard ("Copy link").
func (a *App) CopyText(text string) error {
	if ClipboardSet != nil {
		ClipboardSet(text)
		return nil
	}
	if a.ctx == nil {
		return errors.New("The clipboard is not available.")
	}
	return runtime.ClipboardSetText(a.ctx, text)
}

// ClipboardGet lets the test harness give pretend clipboard text.
var ClipboardGet func() string

// PasteText is the clipboard text (right-click > Paste in a text box).
func (a *App) PasteText() string {
	if ClipboardGet != nil {
		return ClipboardGet()
	}
	if a.ctx == nil {
		return ""
	}
	t, _ := runtime.ClipboardGetText(a.ctx)
	return t
}

// Move puts downloads just above another one in the list ("" = at the end).
func (a *App) Move(ids []string, before string) { a.m.Move(ids, before) }

// DownloadNext makes a download start before the others waiting.
func (a *App) DownloadNext(id string) { a.m.DownloadNext(id) }

// History finds finished downloads (even ones no longer in the list).
func (a *App) History(q string) []engine.HistoryItem { return a.m.History(q, 300) }

// ClearHistory forgets every finished download (the files stay).
func (a *App) ClearHistory() error { return a.m.ClearHistory() }

// ShowFile shows a file from the history in File Explorer.
func (a *App) ShowFile(path string) error {
	if path == "" {
		return errors.New("SwiftGet does not know where this file went.")
	}
	if _, err := os.Stat(path); err != nil {
		return errors.New("The file is not there any more. It may have been moved or deleted.")
	}
	return explorer(`/select,"` + path + `"`)
}

// OpenUnpacked opens the folder a download was unpacked into.
func (a *App) OpenUnpacked(id string) error {
	d, ok := a.m.Get(id)
	if !ok || d.Unpacked == "" || d.Unpacked == "-" {
		return errors.New("This download was not unpacked.")
	}
	if _, err := os.Stat(d.Unpacked); err != nil {
		return errors.New("The unpacked folder is not there any more.")
	}
	return explorer(`"` + d.Unpacked + `"`)
}

// HasSevenZip says whether .7z and .rar files can be unpacked.
func (a *App) HasSevenZip() bool { return engine.SevenZip() != "" }

// ---------- backup and restore ----------

// Backup is what a backup file holds.
type Backup struct {
	App       string            `json:"app"` // "SwiftGet"
	Version   int               `json:"version"`
	Made      time.Time         `json:"made"`
	Settings  engine.Settings   `json:"settings"`
	Downloads []engine.Download `json:"downloads"`
}

// BackupTo writes the settings and the list into one file.
func (a *App) BackupTo(path string) (string, error) {
	path = strings.TrimSpace(path)
	if !filepath.IsAbs(path) {
		return "", errors.New("Choose where to save the backup.")
	}
	b := Backup{App: "SwiftGet", Version: 1, Made: time.Now(), Settings: a.m.Settings(), Downloads: a.m.Export()}
	data, err := json.MarshalIndent(b, "", " ")
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return "", errors.New("Could not save the backup: " + err.Error())
	}
	return fmt.Sprintf("Saved your settings and %d downloads in %s.", len(b.Downloads), filepath.Base(path)), nil
}

// RestoreFrom reads a backup file: its settings replace the ones now, and its
// downloads that are not in the list are added (unfinished ones paused).
func (a *App) RestoreFrom(path string) (string, error) {
	data, err := os.ReadFile(strings.TrimSpace(path))
	if err != nil {
		return "", errors.New("Could not open that file.")
	}
	var b Backup
	if json.Unmarshal(data, &b) != nil || b.App != "SwiftGet" {
		return "", errors.New("This is not a SwiftGet backup.")
	}
	if b.Settings.DownloadDir != "" {
		if _, err := a.m.SetSettings(b.Settings); err != nil {
			return "", errors.New("The settings in the backup could not be used: " + err.Error())
		}
	}
	added, skipped := a.m.Import(b.Downloads)
	msg := fmt.Sprintf("Restored your settings and %d downloads.", added)
	if skipped > 0 {
		msg += fmt.Sprintf(" %d were already in your list (or were unfinished torrents) and were left out.", skipped)
	}
	return msg, nil
}

// PickBackup asks where to save a backup, then saves it ("" = cancelled).
func (a *App) PickBackup() (string, error) {
	if a.ctx == nil {
		return "", nil
	}
	p, err := runtime.SaveFileDialog(a.ctx, runtime.SaveDialogOptions{
		Title: "Save a backup", DefaultFilename: "SwiftGet backup " + time.Now().Format("2006-01-02") + ".json",
		Filters: []runtime.FileFilter{{DisplayName: "SwiftGet backup (*.json)", Pattern: "*.json"}},
	})
	if err != nil || p == "" {
		return "", nil
	}
	return a.BackupTo(p)
}

// PickRestore asks for a backup file, then restores it ("" = cancelled).
func (a *App) PickRestore() (string, error) {
	if a.ctx == nil {
		return "", nil
	}
	p, err := runtime.OpenFileDialog(a.ctx, runtime.OpenDialogOptions{
		Title:   "Restore a backup",
		Filters: []runtime.FileFilter{{DisplayName: "SwiftGet backup (*.json)", Pattern: "*.json"}},
	})
	if err != nil || p == "" {
		return "", nil
	}
	return a.RestoreFrom(p)
}
