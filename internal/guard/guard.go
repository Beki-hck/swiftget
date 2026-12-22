// Package guard keeps SwiftGet's log, writes a report when SwiftGet crashes,
// and starts SwiftGet again after a crash, so downloads carry on even when
// nobody is at the PC.
//
// A small watcher (SwiftGet.exe /watch <pid> <data folder>) waits for SwiftGet
// to end. Only a real crash starts it again: a Go crash ends with code 2, a
// crash in Windows code (or of the window's WebView2) with a code from
// 0xC0000000 up. Quit, "/quit", the installer and End task in Task Manager
// (code 1) are left alone. After 3 crashes in 10 minutes it stops trying.
package guard

import (
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// WatchArg starts the watcher: SwiftGet.exe /watch <pid> <data folder>.
	WatchArg = "/watch"
	// RestartedArg is given to a SwiftGet started again after a crash.
	RestartedArg = "/restarted"

	logName    = "swiftget.log"
	oldLogName = "swiftget.old.log"
	reportName = "crash.log"
	crashList  = "crashes.txt"
	logMax     = 1 << 20

	// Window and MaxRestarts: no more than this many crashes in that time are
	// followed by a restart (a crash that comes back at once is not looped).
	Window      = 10 * time.Minute
	MaxRestarts = 3
)

// OpenLog sends the log to <dir>\swiftget.log (a log over 1 MB is kept as
// swiftget.old.log and a new one begun).
func OpenLog(dir string) {
	p := filepath.Join(dir, logName)
	if fi, err := os.Stat(p); err == nil && fi.Size() > logMax {
		_ = os.Remove(filepath.Join(dir, oldLogName))
		_ = os.Rename(p, filepath.Join(dir, oldLogName))
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	lw := &capped{f: f, dir: dir}
	if fi, err := f.Stat(); err == nil {
		lw.size = fi.Size()
	}
	log.SetOutput(lw)
	log.SetFlags(log.Ldate | log.Ltime)
	logFile = f
}

var logFile *os.File

// capped is the log file; past 1 MB it becomes swiftget.old.log and a new one
// is begun, so a long run never fills the disk.
type capped struct {
	mu   sync.Mutex
	f    *os.File
	dir  string
	size int64
}

func (c *capped) Write(b []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.size+int64(len(b)) > logMax && c.size > 0 {
		p := filepath.Join(c.dir, logName)
		old := filepath.Join(c.dir, oldLogName)
		_ = c.f.Close()
		_ = os.Remove(old)
		_ = os.Rename(p, old)
		f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if err != nil {
			return len(b), nil // no log is better than a stuck SwiftGet
		}
		c.f, c.size, logFile = f, 0, f
	}
	n, err := c.f.Write(b)
	c.size += int64(n)
	return n, err
}

func pendingReport(dir string, pid int) string {
	return filepath.Join(dir, "crash-"+strconv.Itoa(pid)+".tmp")
}

// Protect makes a crash write its details into a report the watcher keeps,
// and starts the watcher.
func Protect(dir string) {
	if f, err := os.Create(pendingReport(dir, os.Getpid())); err == nil {
		setCrash(f)
	}
	exe, err := os.Executable()
	if err != nil {
		return
	}
	if err := exec.Command(exe, WatchArg, strconv.Itoa(os.Getpid()), dir).Start(); err != nil {
		log.Print("crash watcher: ", err)
	}
}

func setCrash(f *os.File) {
	if err := debug.SetCrashOutput(f, debug.CrashOptions{}); err != nil {
		log.Print("crash report: ", err)
	}
	f.Close() // SetCrashOutput keeps its own copy
}

// restoreLog sends the log back to the standard error (tests).
func restoreLog() {
	log.SetOutput(os.Stderr)
	if logFile != nil {
		logFile.Close()
		logFile = nil
	}
}

// Crashed says whether an exit code means a crash.
func Crashed(code uint32) bool { return code == 2 || code >= 0xC0000000 }

// Watch waits for the SwiftGet with this pid to end. After a crash it keeps
// the report and calls restart (unless it crashed too often lately). It
// returns whether it restarted.
func Watch(dir string, pid int, restart func() error) bool {
	code, err := waitExit(pid)
	pending := pendingReport(dir, pid)
	if err != nil {
		_ = os.Remove(pending)
		return false
	}
	if !Crashed(code) {
		_ = os.Remove(pending)
		return false
	}
	keepReport(dir, pending, code)
	n := noteCrash(dir, time.Now())
	if n > MaxRestarts {
		log.Printf("SwiftGet crashed %d times in %s: not started again", n, Window)
		return false
	}
	if err := restart(); err != nil {
		log.Print("could not start SwiftGet again: ", err)
		return false
	}
	return true
}

// keepReport makes the crash's details <dir>\crash.log (the last crash only).
func keepReport(dir, pending string, code uint32) {
	b, _ := os.ReadFile(pending)
	_ = os.Remove(pending)
	head := fmt.Sprintf("SwiftGet crashed %s (exit code 0x%X).\r\n", time.Now().Format("2 Jan 2006 15:04:05"), code)
	if len(b) == 0 {
		head += "No details were written (the crash was outside SwiftGet's own code, e.g. in the window's WebView2).\r\n"
	}
	_ = os.WriteFile(filepath.Join(dir, reportName), append([]byte(head+"\r\n"), b...), 0o644)
	log.Printf("SwiftGet crashed (exit code 0x%X); report in %s", code, reportName)
}

// noteCrash adds a crash to crashes.txt and returns how many there were in
// the last Window (this one counted).
func noteCrash(dir string, now time.Time) int {
	times := RecentCrashes(dir, now)
	times = append(times, now)
	var b strings.Builder
	for _, t := range times {
		b.WriteString(t.Format(time.RFC3339) + "\n")
	}
	_ = os.WriteFile(filepath.Join(dir, crashList), []byte(b.String()), 0o644)
	return len(times)
}

// RecentCrashes lists the crashes in the last Window.
func RecentCrashes(dir string, now time.Time) []time.Time {
	b, _ := os.ReadFile(filepath.Join(dir, crashList))
	var out []time.Time
	for _, l := range strings.Fields(string(b)) {
		if t, err := time.Parse(time.RFC3339, l); err == nil && now.Sub(t) < Window && !t.After(now) {
			out = append(out, t)
		}
	}
	return out
}

// Report is the path of the last crash report ("" when there is none).
func Report(dir string) string {
	p := filepath.Join(dir, reportName)
	if _, err := os.Stat(p); err != nil {
		return ""
	}
	return p
}

// Leftovers removes crash reports of SwiftGets that ended without a watcher
// (e.g. the PC lost power): they are empty or useless now.
func Leftovers(dir string) {
	m, _ := filepath.Glob(filepath.Join(dir, "crash-*.tmp"))
	for _, p := range m {
		if p != pendingReport(dir, os.Getpid()) {
			_ = os.Remove(p)
		}
	}
}
