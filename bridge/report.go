package bridge

// "Make a problem report" (Settings > General): one small .zip on the
// Desktop with SwiftGet's log, crash reports and a list of downloads that are
// not finished, so the person can send it to whoever helps them. It is made
// only when they press the button and is never sent anywhere by SwiftGet.
// No passwords, cookies, logins, Telegram key or settings go in, and links
// keep only their site and path (engine.Scrub).

import (
	"archive/zip"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"golang.org/x/sys/windows"

	"swiftget/engine"
)

// ReportDir is where the report is saved (the Desktop; tests swap it).
var ReportDir = func() string {
	if p, err := windows.KnownFolderPath(windows.FOLDERID_Desktop, 0); err == nil && p != "" {
		return p
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, "Desktop")
}

// ShowReportFile shows the saved report in File Explorer (tests swap it).
var ShowReportFile = func(path string) error { return explorer(`/select,"` + path + `"`) }

// reportLogs are the files from the data folder that go in, as they are
// (they are SwiftGet's own log lines, made safe again on the way).
var reportLogs = []string{"swiftget.log", "swiftget.old.log", "crash.log", "crashes.txt"}

// MakeReport saves the problem report and shows it. It returns its path.
func (a *App) MakeReport() (string, error) {
	dir := ReportDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("Could not save the report: %v", err)
	}
	name := "SwiftGet problem report " + time.Now().Format("2006-01-02 15.04") + ".zip"
	p := filepath.Join(dir, name)
	if err := a.writeReport(p); err != nil {
		_ = os.Remove(p)
		return "", fmt.Errorf("Could not save the report: %v", err)
	}
	engine.Logf("problem report saved")
	_ = ShowReportFile(p)
	return p, nil
}

func (a *App) writeReport(p string) error {
	f, err := os.Create(p)
	if err != nil {
		return err
	}
	z := zip.NewWriter(f)
	add := func(name, text string) error {
		w, err := z.Create(name)
		if err != nil {
			return err
		}
		_, err = w.Write([]byte(engine.Scrub(text)))
		return err
	}
	if err := add("About this report.txt", a.reportSummary()); err != nil {
		f.Close()
		return err
	}
	data := a.m.DataDir()
	for _, n := range reportLogs {
		b, err := os.ReadFile(filepath.Join(data, n))
		if err != nil {
			continue
		}
		if len(b) > 4<<20 { // keep the end, where the problem is
			b = b[len(b)-4<<20:]
		}
		if err := add(n, string(b)); err != nil {
			f.Close()
			return err
		}
	}
	if err := z.Close(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// reportSummary: versions, the extension, and every download that is not
// finished (with its error), newest first.
func (a *App) reportSummary() string {
	var b strings.Builder
	w := func(format string, args ...any) { fmt.Fprintf(&b, format+"\r\n", args...) }
	w("SwiftGet problem report")
	w("Made: %s", time.Now().Format("2 Jan 2006 15:04:05 -0700"))
	w("SwiftGet: %s", Version)
	v := windows.RtlGetVersion()
	w("Windows: %d.%d build %d (%s)", v.MajorVersion, v.MinorVersion, v.BuildNumber, runtime.GOARCH)
	ext := a.ExtensionInfo()
	if ext.Connected {
		w("Browser extension: connected, version %s (newest in the folder: %s)", ext.Version, ext.Newest)
	} else {
		w("Browser extension: not connected now (version in the folder: %s)", ext.Newest)
	}
	if a.start.Restarted {
		w("This start: after a crash (%d crashes in the last 10 minutes)", a.start.Crashes)
	}
	for _, r := range a.start.Recovered {
		w("This start: %s", r)
	}
	snap := a.m.Snapshot()
	count := map[engine.Status]int{}
	for _, d := range snap.Downloads {
		count[d.Status]++
	}
	var keys []string
	for s, n := range count {
		keys = append(keys, fmt.Sprintf("%s %d", s, n))
	}
	sort.Strings(keys)
	w("Downloads: %d (%s)", len(snap.Downloads), strings.Join(keys, ", "))
	if snap.Held != "" {
		w("All downloads wait: %s", snap.Held)
	}
	if snap.Schedule != "" {
		w("Schedule: %s (outside it now: %v)", snap.Schedule, snap.Outside)
	}
	if snap.SpeedLimit > 0 {
		w("Speed limit: %d KB/s", snap.SpeedLimit>>10)
	}
	w("")
	w("Not finished (newest first):")
	open := []engine.View{}
	for _, d := range snap.Downloads {
		if d.Status != engine.StatusDone {
			open = append(open, d)
		}
	}
	sort.Slice(open, func(i, j int) bool { return open[i].Added.After(open[j].Added) })
	if len(open) == 0 {
		w("  (none)")
	}
	for i, d := range open {
		if i == 200 {
			w("  ... and %d more", len(open)-200)
			break
		}
		w("  #%s %s %q", d.ID, d.Status, d.FileName)
		w("     from %s, %d of %d bytes, %d retries, added %s", firstNonEmpty(d.URL, d.Page), d.Downloaded, d.Size, d.Retries, d.Added.Format("2 Jan 15:04"))
		if d.Page != "" && d.Page != d.URL {
			w("     page %s", d.Page)
		}
		if d.Error != "" {
			w("     error: %s", d.Error)
		}
		if d.Note != "" {
			w("     note: %s", d.Note)
		}
	}
	return b.String()
}

func firstNonEmpty(s ...string) string {
	for _, x := range s {
		if x != "" {
			return x
		}
	}
	return ""
}
