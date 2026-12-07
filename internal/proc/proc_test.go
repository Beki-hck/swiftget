package proc

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"testing"
	"time"
)

// The test program plays yt-dlp: as "parent" it starts a "child" that keeps
// the output open and sleeps (like yt-dlp's second copy of itself).
func TestMain(m *testing.M) {
	switch os.Getenv("PROC_TEST_ROLE") {
	case "parent":
		c := exec.Command(os.Args[0], "-test.run=^$")
		c.Env = append(os.Environ(), "PROC_TEST_ROLE=child")
		c.Stdout = os.Stdout
		_ = c.Start()
		_ = os.WriteFile(os.Getenv("PROC_TEST_PID"), []byte(strconv.Itoa(c.Process.Pid)), 0o644)
		_ = c.Wait()
		os.Exit(0)
	case "child":
		time.Sleep(5 * time.Minute)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// Stopping ends both copies and Wait returns quickly (it used to wait forever).
func TestGuardEndsTheWholeFamily(t *testing.T) {
	pidFile := t.TempDir() + `\child.pid`
	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), "PROC_TEST_ROLE=parent", "PROC_TEST_PID="+pidFile)
	Guard(cmd)
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var child int
	for end := time.Now().Add(20 * time.Second); child == 0 && time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		b, _ := os.ReadFile(pidFile)
		child, _ = strconv.Atoi(string(b))
	}
	if child == 0 {
		t.Fatal("the child did not start")
	}
	cancel()
	done := make(chan struct{})
	go func() {
		buf := make([]byte, 64)
		for {
			if _, err := out.Read(buf); err != nil {
				break
			}
		}
		_ = cmd.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("still waiting for the program 10 s after stopping it")
	}
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		alive := false
		for _, e := range List() {
			alive = alive || e.PID == uint32(child)
		}
		if !alive {
			break
		}
		if time.Now().After(end) {
			KillTree(uint32(child))
			t.Fatal("the second copy is still running")
		}
	}
}
