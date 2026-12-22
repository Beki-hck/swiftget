package guard

import (
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The test binary doubles as the "SwiftGet" that ends: GUARD_EXIT=<code> makes
// it exit with that code at once; GUARD_PANIC=1 makes it crash like Go does,
// after writing to its crash report.
func TestMain(m *testing.M) {
	if c := os.Getenv("GUARD_EXIT"); c != "" {
		n, _ := strconv.ParseUint(c, 0, 32)
		os.Exit(int(int32(uint32(n))))
	}
	if d := os.Getenv("GUARD_PANIC"); d != "" {
		if f, err := os.Create(pendingReport(d, os.Getpid())); err == nil {
			setCrash(f)
		}
		go func() { panic("something went very wrong") }()
		time.Sleep(5 * time.Second)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func child(t *testing.T, env string) *exec.Cmd {
	t.Helper()
	c := exec.Command(os.Args[0], "-test.run=^$")
	c.Env = append(os.Environ(), env)
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestCrashedCodes(t *testing.T) {
	for code, want := range map[uint32]bool{0: false, 1: false, 2: true, 3: false, 0xC0000005: true, 0xC0000409: true, 0xFFFFFFFF: true} {
		if Crashed(code) != want {
			t.Errorf("Crashed(0x%X) = %v", code, !want)
		}
	}
}

func TestWatchRestartsOnlyAfterACrash(t *testing.T) {
	for _, tc := range []struct {
		env     string
		restart bool
	}{
		{"GUARD_EXIT=0", false},          // Quit
		{"GUARD_EXIT=1", false},          // End task in Task Manager
		{"GUARD_EXIT=2", true},           // a Go crash
		{"GUARD_EXIT=0xC0000005", true},  // a crash in Windows code
		{"GUARD_EXIT=0xFFFFFFFF", true},  // the window's WebView2 died (Wails exits -1)
	} {
		dir := t.TempDir()
		c := child(t, tc.env)
		_ = os.WriteFile(pendingReport(dir, c.Process.Pid), nil, 0o644)
		restarted := 0
		got := Watch(dir, c.Process.Pid, func() error { restarted++; return nil })
		_ = c.Wait()
		if got != tc.restart || restarted != map[bool]int{true: 1}[tc.restart] {
			t.Errorf("%s: restarted %v (%d calls), want %v", tc.env, got, restarted, tc.restart)
		}
		if _, err := os.Stat(pendingReport(dir, c.Process.Pid)); err == nil {
			t.Errorf("%s: the pending report was left behind", tc.env)
		}
		if (Report(dir) != "") != tc.restart {
			t.Errorf("%s: crash.log there = %v", tc.env, Report(dir) != "")
		}
	}
}

func TestARealGoCrashIsReportedWithItsDetails(t *testing.T) {
	dir := t.TempDir()
	c := child(t, "GUARD_PANIC="+dir)
	if !Watch(dir, c.Process.Pid, func() error { return nil }) {
		t.Fatal("a Go crash was not restarted")
	}
	_ = c.Wait()
	b, _ := os.ReadFile(Report(dir))
	s := string(b)
	if !strings.Contains(s, "SwiftGet crashed") || !strings.Contains(s, "something went very wrong") || !strings.Contains(s, "goroutine") {
		t.Fatalf("report lacks the details:\n%s", s)
	}
}

func TestNoRestartLoop(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	for i := 1; i <= MaxRestarts; i++ {
		if n := noteCrash(dir, now.Add(-time.Duration(10-i)*time.Second)); n != i {
			t.Fatalf("crash %d counted as %d", i, n)
		}
	}
	c := child(t, "GUARD_EXIT=2")
	if Watch(dir, c.Process.Pid, func() error { t.Error("started again a 4th time in 10 minutes"); return nil }) {
		t.Error("Watch says it restarted")
	}
	_ = c.Wait()
	// Old crashes do not count.
	if n := len(RecentCrashes(dir, now.Add(Window+time.Minute))); n != 0 {
		t.Errorf("crashes in the last 10 minutes, much later: %d", n)
	}
}

func TestLogKeepsItsSize(t *testing.T) {
	dir := t.TempDir()
	big := strings.Repeat("x", logMax+10)
	_ = os.WriteFile(filepath.Join(dir, logName), []byte(big), 0o644)
	OpenLog(dir)
	defer func() { restoreLog() }()
	if fi, err := os.Stat(filepath.Join(dir, oldLogName)); err != nil || fi.Size() != int64(len(big)) {
		t.Fatalf("the big log was not moved aside: %v", err)
	}
	if fi, _ := os.Stat(filepath.Join(dir, logName)); fi == nil || fi.Size() != 0 {
		t.Fatal("no fresh log")
	}
}

func TestLogKeepsItsSizeWhileRunning(t *testing.T) {
	dir := t.TempDir()
	OpenLog(dir)
	defer func() { restoreLog() }()
	line := strings.Repeat("y", 1000)
	for i := 0; i < 1100; i++ { // about 1.1 MB
		log.Print(line)
	}
	fi, err := os.Stat(filepath.Join(dir, logName))
	if err != nil || fi.Size() >= logMax {
		t.Fatalf("the log grew past 1 MB while running: %v %v", fi.Size(), err)
	}
	if _, err := os.Stat(filepath.Join(dir, oldLogName)); err != nil {
		t.Fatal("the full log was not kept as the old one")
	}
	log.Print("still writing")
	b, _ := os.ReadFile(filepath.Join(dir, logName))
	if !strings.Contains(string(b), "still writing") {
		t.Fatal("writing stopped after the log was turned over")
	}
}
