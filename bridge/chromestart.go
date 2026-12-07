package bridge

import (
	"os/exec"
	"path/filepath"
	"strings"
	"swiftget/internal/proc"
	"time"
)

// Game parts get their links in Chrome (SwiftGet's extension goes through the
// host pages). When parts wait and Chrome is not open, SwiftGet starts Chrome
// by itself, without a window (user request, 7 Dec: parts stalled while he was
// away). The extension then opens the pages in one minimized window of its own.

// ChromeWait is how long parts wait for Chrome before SwiftGet starts it
// (Chrome that is already open reconnects by itself within 30 s).
var ChromeWait = 20 * time.Second

// ChromeAgain is how long before SwiftGet tries to start Chrome again.
var ChromeAgain = 5 * time.Minute

// StartChrome starts Chrome without a window. It does nothing when Chrome is
// already running (it reconnects by itself). The tests swap it.
var StartChrome = func() error { return startChromeHidden(chromeExe(), nil) }

// StartChromeWith is StartChrome for another browser (the tests).
func StartChromeWith(exe string, extra []string) error { return startChromeHidden(exe, extra) }

func startChromeHidden(exe string, extra []string) error {
	if exe == "" {
		return errNoChrome
	}
	if processRunning(filepath.Base(exe)) {
		return nil
	}
	return exec.Command(exe, append(append([]string{}, extra...), "--no-startup-window")...).Start()
}

type chromeErr string

func (e chromeErr) Error() string { return string(e) }

const errNoChrome = chromeErr("Chrome is not installed on the computer.")

// processRunning says whether a program with this file name runs.
func processRunning(name string) bool {
	for _, e := range proc.List() {
		if strings.EqualFold(e.Name, name) {
			return true
		}
	}
	return false
}

// chromeStarter decides when to start Chrome (called by the parts loop while
// the extension is not connected).
type chromeStarter struct {
	waitSince, last time.Time
}

func (c *chromeStarter) check(waiting int, off bool, now time.Time) bool {
	if waiting == 0 || off {
		c.waitSince = time.Time{}
		return false
	}
	if c.waitSince.IsZero() {
		c.waitSince = now
	}
	if now.Sub(c.waitSince) < ChromeWait || (!c.last.IsZero() && now.Sub(c.last) < ChromeAgain) {
		return false
	}
	c.last = now
	return true
}

// connected: Chrome is there, so the next time it is missing waits again.
func (c *chromeStarter) connected() { c.waitSince = time.Time{} }
