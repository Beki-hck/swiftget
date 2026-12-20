package engine

import (
	"archive/zip"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// A "zip bomb" (a small packed file that grows huge) is not unpacked: it
// would fill the drive. Neither SwiftGet's own unzip nor 7-Zip writes more
// than there is room for, and nothing is left behind.
func TestZipBomb(t *testing.T) {
	oldRoom, oldEvery := unpackRoom, sizeWatchEvery
	defer func() { unpackRoom, sizeWatchEvery = oldRoom, oldEvery }()
	unpackRoom = func(string) int64 { return 1 << 20 } // 1 MB of room
	sizeWatchEvery = 20 * time.Millisecond
	root := t.TempDir()
	bomb := filepath.Join(root, "Bomb.zip")
	os.WriteFile(bomb, zipOf(t, map[string]string{"zeros.bin": string(make([]byte, 8<<20))}), 0o644)
	if fi, _ := os.Stat(bomb); fi.Size() > 200<<10 {
		t.Fatalf("the test zip is not small: %d", fi.Size())
	}
	m := newManager(t, filepath.Join(root, "data"), 1)
	m.unpack("x", bomb, nil)
	if _, err := os.Stat(filepath.Join(root, "Bomb")); err == nil {
		t.Fatal("a folder was left after refusing a zip bomb")
	}
	if err := unzipFile(bomb, filepath.Join(root, "b"), 1<<20); !errors.Is(err, errTooBig) {
		t.Fatalf("declared size: %v", err)
	}
	// A .zip whose sizes lie: the writing itself stops at the room left.
	r, err := zip.OpenReader(bomb)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	n, err := writeZipped(r.File[0], filepath.Join(root, "one.bin"), 1<<20)
	if !errors.Is(err, errTooBig) || n > 1<<20+1 {
		t.Fatalf("wrote %d: %v", n, err)
	}
	// 7-Zip is stopped too.
	if SevenZip() == "" {
		t.Skip("7-Zip not found")
	}
	dest := filepath.Join(root, "seven")
	if err := sevenZip(context.Background(), bomb, dest, nil); !errors.Is(err, errTooBig) {
		t.Fatalf("7-Zip: %v", err)
	}
	// The room on a real drive is what is free, less 1 GB.
	unpackRoom = oldRoom
	if room := unpackRoom(filepath.Join(root, "not-made-yet")); room <= 0 {
		t.Logf("room %d (the drive is nearly full?)", room)
	}
}

// Passwords are typed into 7-Zip, never put on its command line (which any
// program on the computer can read).
func TestSevenZipPasswordNotOnCommandLine(t *testing.T) {
	for _, a := range sevenZipArgs(`D:\x\Locked.7z`, `D:\x\Locked`, "fitgirl") {
		if strings.Contains(a, "fitgirl") || strings.HasPrefix(a, "-p") {
			t.Fatalf("the password is on the command line: %v", a)
		}
	}
	if !slices.Contains(sevenZipArgs("a.7z", "a", ""), "-p-") {
		t.Fatal("without a password 7-Zip must be told not to wait for one")
	}
}
