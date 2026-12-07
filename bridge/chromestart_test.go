package bridge

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Chrome is started only when parts wait (and keep waiting), not again right
// away, never when switched off, and the wait starts over once Chrome is back.
func TestChromeStarterWhen(t *testing.T) {
	oldWait, oldAgain := ChromeWait, ChromeAgain
	ChromeWait, ChromeAgain = 20*time.Second, 5*time.Minute
	defer func() { ChromeWait, ChromeAgain = oldWait, oldAgain }()
	var c chromeStarter
	t0 := time.Now()
	if c.check(0, false, t0) || c.check(3, false, t0) || c.check(3, false, t0.Add(19*time.Second)) {
		t.Fatal("started too soon")
	}
	if !c.check(3, false, t0.Add(20*time.Second)) {
		t.Fatal("not started after 20 s of waiting parts")
	}
	if c.check(3, false, t0.Add(2*time.Minute)) {
		t.Fatal("started again within 5 minutes")
	}
	if !c.check(3, false, t0.Add(20*time.Second+5*time.Minute)) {
		t.Fatal("not tried again after 5 minutes")
	}
	var off chromeStarter
	if off.check(3, true, t0) || off.check(3, true, t0.Add(time.Hour)) {
		t.Fatal("started although switched off")
	}
	var back chromeStarter
	back.check(3, false, t0)
	back.connected()
	if back.check(3, false, t0.Add(25*time.Second)) {
		t.Fatal("the wait did not start over after Chrome connected")
	}
}

// A program that runs is found by its file name; Chrome is not started twice.
func TestProcessRunning(t *testing.T) {
	me := filepath.Base(os.Args[0])
	if !processRunning(me) {
		t.Fatalf("%s runs but was not found", me)
	}
	if processRunning("no-such-program-swiftget.exe") {
		t.Fatal("found a program that does not run")
	}
	if err := StartChromeWith(os.Args[0], nil); err != nil { // already running: nothing started
		t.Fatal(err)
	}
	if err := StartChromeWith("", nil); err == nil {
		t.Fatal("no Chrome should be an error")
	}
}
