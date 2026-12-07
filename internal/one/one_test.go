package one

import (
	"testing"
	"time"
)

// A second start finds the lock, rings, and the first one hears show / quit.
func TestOneSwiftGet(t *testing.T) {
	dir := t.TempDir()
	l, first, err := Take(dir)
	if err != nil || !first {
		t.Fatalf("first start: first=%v err=%v", first, err)
	}
	defer l.Close()
	if _, again, err := Take(dir); err != nil || again {
		t.Fatalf("second start must find the first: first=%v err=%v", again, err)
	}
	if _, other, _ := Take(t.TempDir()); !other {
		t.Fatal("another data folder is another SwiftGet")
	}
	shown, quit := make(chan bool, 4), make(chan bool, 4)
	l.Listen(func() { shown <- true }, func() { quit <- true })
	if err := Ring(dir, false); err != nil {
		t.Fatal(err)
	}
	select {
	case <-shown:
	case <-time.After(5 * time.Second):
		t.Fatal("the running one was not asked to show its window")
	}
	_ = Ring(dir, true)
	select {
	case <-quit:
	case <-time.After(5 * time.Second):
		t.Fatal("the running one was not asked to quit")
	}
	if err := Ring(t.TempDir(), false); err == nil {
		t.Fatal("ringing when nothing runs should say so")
	}
}
