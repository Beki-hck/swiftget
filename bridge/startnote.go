package bridge

import (
	"errors"
	"strings"
)

// StartInfo is how this start went: after a crash (internal/guard started
// SwiftGet again) and/or with a saved file found damaged.
type StartInfo struct {
	Restarted bool     // started again by the crash watcher
	Crashes   int      // crashes in the last 10 minutes
	Report    string   // the crash report (crash.log), "" when none
	Recovered []string // damaged saved files, and what was done (engine.Recovered)
}

// SetStartInfo is called by main once, before the window opens.
func SetStartInfo(a *App, s StartInfo) { a.start = s }

// StartNote is the quiet bar the window shows once at the start ("" = none).
type StartNote struct {
	Text   string `json:"text"`
	Report bool   `json:"report"` // "Show the report" opens the crash report
}

// StartNote says what happened before this start, in plain words.
func (a *App) StartNote() StartNote {
	var parts []string
	n := StartNote{}
	if a.start.Restarted {
		if a.start.Crashes >= 2 {
			parts = append(parts, "SwiftGet closed because of an error more than once, so it started again with every download paused. Resume them when you are ready.")
		} else {
			parts = append(parts, "SwiftGet closed because of an error and started again by itself. Your downloads carry on where they stopped.")
		}
		n.Report = a.start.Report != ""
	}
	parts = append(parts, a.start.Recovered...)
	n.Text = strings.Join(parts, " ")
	return n
}

// OpenReport opens a file with its usual program (the tests swap it).
var OpenReport = func(path string) error { return explorer(`"` + path + `"`) }

// ShowCrashReport opens the last crash report (to send with a bug report).
func (a *App) ShowCrashReport() error {
	if a.start.Report == "" {
		return errors.New("There is no crash report.")
	}
	return OpenReport(a.start.Report)
}
