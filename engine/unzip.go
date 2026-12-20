package engine

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"swiftget/internal/proc"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

// errTooBig: unpacking would fill the disk. A packed file can be made to
// grow without end ("zip bomb"), so unpacking stops before the drive is full.
var errTooBig = errors.New("unpacked, it would not fit on the drive (it keeps 1 GB free), so it was not unpacked")

// keepFree is the space unpacking always leaves on the drive.
const keepFree = 1 << 30

// unpackRoom is how many bytes may be unpacked into dest (the tests swap it).
var unpackRoom = func(dest string) int64 {
	var free uint64
	dir := dest
	for {
		p, err := windows.UTF16PtrFromString(dir)
		if err == nil && windows.GetDiskFreeSpaceEx(p, &free, nil, nil) == nil {
			break
		}
		up := filepath.Dir(dir)
		if up == dir {
			return 1 << 62 // cannot tell: no limit
		}
		dir = up
	}
	if free < keepFree {
		return 0
	}
	return int64(free - keepFree)
}

// Unzip by itself (Settings, off at first): a finished .zip / .7z / .rar is
// unpacked into a folder of the same name next to it. A file in parts
// (game.part1.rar ... part9.rar) is unpacked once, when every part of its
// group is done. .zip is unpacked by SwiftGet itself; .7z and .rar need 7-Zip.

var (
	partNum  = regexp.MustCompile(`(?i)\.part(\d+)\.rar$|\.(?:7z|zip)\.(\d+)$`)
	oldParts = regexp.MustCompile(`(?i)\.[rz]\d\d$`)
	archive  = regexp.MustCompile(`(?i)(\.part0*1\.rar|\.rar|\.7z(\.0*1)?|\.zip(\.0*1)?|\.tar|\.tar\.gz|\.tgz)$`)
)

// IsArchive says whether name is a packed file SwiftGet unpacks (the first part, for files in parts).
func IsArchive(name string) bool { return archive.MatchString(name) && !laterPart(name) }

// laterPart: part 2, 3... of a file in parts (only part 1 is unpacked).
func laterPart(name string) bool {
	if oldParts.MatchString(name) {
		return true
	}
	m := partNum.FindStringSubmatch(name)
	if m == nil {
		return false
	}
	n, _ := strconv.Atoi(m[1] + m[2])
	return n > 1
}

// unpackedName is the folder name for an archive ("Game.part1.rar" -> "Game").
func unpackedName(name string) string {
	base := archive.ReplaceAllString(name, "")
	base = strings.TrimRight(strings.TrimSpace(base), ". ")
	if base == "" {
		base = "Unpacked"
	}
	return base
}

// SevenZip finds 7z.exe (SWIFTGET_7Z, the usual folders, then the PATH).
func SevenZip() string {
	for _, p := range []string{os.Getenv("SWIFTGET_7Z"), `C:\Program Files\7-Zip\7z.exe`, `C:\Program Files (x86)\7-Zip\7z.exe`,
		`D:\Programs\7-Zip\7z.exe`, `D:\Tools\7-Zip\7z.exe`} {
		if p != "" {
			if _, err := os.Stat(p); err == nil {
				return p
			}
		}
	}
	if p, err := exec.LookPath("7z.exe"); err == nil {
		return p
	}
	return ""
}

// afterDoneLocked runs when a download has finished (m.mu held).
func (m *Manager) afterDoneLocked(d *Download) {
	m.recordHistoryLocked(d)
	if !m.settings.Unzip || d.Torrent != nil {
		return
	}
	if t := m.unpackTargetLocked(d); t != nil {
		t.Note = "Unpacking…"
		t.Unpacked = "-" // being unpacked (not twice)
		go m.unpack(t.ID, t.SavedAs, append([]string(nil), m.settings.Passwords...))
	}
}

// unpackTargetLocked finds what to unpack now that d is done: d itself, or
// the first part of its group when the whole group is done.
func (m *Manager) unpackTargetLocked(d *Download) *Download {
	if d.Set == "" {
		if d.Scan != ScanThreat && d.Unpacked == "" && d.SavedAs != "" && IsArchive(d.FileName) {
			return d
		}
		return nil
	}
	var first *Download
	for _, x := range m.list {
		if x.Set != d.Set {
			continue
		}
		if x.Status != StatusDone {
			return nil // wait for every part
		}
		if x.Scan == ScanThreat {
			return nil
		}
		if first == nil && x.Unpacked == "" && x.SavedAs != "" && IsArchive(x.FileName) {
			first = x
		}
	}
	return first
}

func (m *Manager) unpack(id, file string, passwords []string) {
	name := filepath.Base(file)
	dest := filepath.Join(filepath.Dir(file), unpackedName(name))
	if _, err := os.Stat(dest); err == nil {
		dest = filepath.Join(filepath.Dir(file), uniqueName(filepath.Dir(file), unpackedName(name), nil))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Hour)
	defer cancel()
	var err error
	if strings.EqualFold(filepath.Ext(name), ".zip") {
		err = unzipFile(file, dest, unpackRoom(dest))
		if errors.Is(err, errZipPassword) && SevenZip() != "" {
			_ = os.RemoveAll(dest)
			err = sevenZip(ctx, file, dest, passwords)
		}
	} else {
		err = sevenZip(ctx, file, dest, passwords)
	}
	if err != nil {
		_ = os.RemoveAll(dest) // a new folder made for this: only what a failed try left
	}
	m.mu.Lock()
	if d := m.find(id); d != nil {
		if err != nil {
			d.Unpacked = ""
			d.Note = "Not unpacked: " + err.Error()
		} else {
			d.Unpacked = dest
			d.Note = ""
		}
	}
	m.mu.Unlock()
	m.requestSave()
}

// unzipFile unpacks a .zip into dest (nothing may land outside dest).
// No more than room bytes are written, whatever sizes the .zip claims.
func unzipFile(file, dest string, room int64) error {
	r, err := zip.OpenReader(file)
	if err != nil {
		return errors.New("the .zip file could not be read (it may be broken)")
	}
	defer r.Close()
	var claimed uint64
	for _, f := range r.File {
		claimed += f.UncompressedSize64
	}
	if claimed > uint64(room) {
		return errTooBig
	}
	root, _ := filepath.Abs(dest)
	for _, f := range r.File {
		p := filepath.Join(root, filepath.FromSlash(f.Name))
		if p != root && !strings.HasPrefix(p, root+string(os.PathSeparator)) {
			return errors.New("the .zip file holds a name that points outside its folder, so it was not unpacked")
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(p, 0o755); err != nil {
				return err
			}
			continue
		}
		if f.Flags&0x1 != 0 {
			return errZipPassword
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		n, err := writeZipped(f, p, room)
		if err != nil {
			return err
		}
		room -= n
	}
	return nil
}

// writeZipped writes one file of a .zip, at most room bytes, and says how
// many it wrote.
func writeZipped(f *zip.File, p string, room int64) (int64, error) {
	rc, err := f.Open()
	if err != nil {
		return 0, errors.New("a file inside the .zip could not be read")
	}
	defer rc.Close()
	out, err := os.Create(p)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(out, io.LimitReader(rc, room+1))
	if err == nil && n > room {
		err = errTooBig
	}
	if err != nil {
		out.Close()
		if err == errTooBig {
			return n, err
		}
		return n, errors.New("a file inside the .zip is broken")
	}
	return n, out.Close()
}

var errZipPassword = errors.New("it has a password (add it in Settings > General > Passwords; 7-Zip is needed for .zip files with a password)")

// sevenZip unpacks .7z / .rar / .tar / .zip with 7-Zip, trying no password
// first, then each saved password.
func sevenZip(ctx context.Context, file, dest string, passwords []string) error {
	exe := SevenZip()
	if exe == "" {
		return errors.New("unpacking " + filepath.Ext(file) + " files needs 7-Zip (free, from 7-zip.org)")
	}
	tries := append([]string{""}, passwords...)
	var err error
	for i, pw := range tries {
		if strings.TrimSpace(pw) == "" && i > 0 {
			continue
		}
		if i > 0 {
			_ = os.RemoveAll(dest) // what a wrong password left (dest was new and empty)
		}
		err = sevenZipOnce(ctx, exe, file, dest, pw)
		if err == nil || err != errWrongPassword {
			return err
		}
	}
	if len(passwords) > 0 {
		return errors.New("it has a password, and none of your saved passwords fit (add it in Settings > General > Passwords)")
	}
	return errors.New("it has a password (add it in Settings > General > Passwords, then download it again)")
}

var errWrongPassword = errors.New("wrong password")

// A password is typed into 7-Zip's input, never put on its command line,
// where other programs on the computer could read it. 7-Zip is stopped if
// what it unpacks grows past the room on the drive.
func sevenZipOnce(ctx context.Context, exe, file, dest, pw string) error {
	args := sevenZipArgs(file, dest, pw)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...)
	proc.Guard(cmd) // stopping ends every copy it started
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	if pw != "" {
		cmd.Stdin = strings.NewReader(pw + "\n")
	}
	var errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = io.Discard, &errb
	room := unpackRoom(dest)
	var tooBig atomic.Bool
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		t := time.NewTicker(sizeWatchEvery)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if dirSize(dest) > room {
					tooBig.Store(true)
					cancel()
					return
				}
			}
		}
	}()
	err := cmd.Run()
	cancel()
	<-watchDone
	if tooBig.Load() ||(err == nil && dirSize(dest) > room) {
		return errTooBig
	}
	if err != nil {
		msg := strings.ToLower(errb.String())
		switch {
		case strings.Contains(msg, "password") || strings.Contains(msg, "data error in encrypted"):
			return errWrongPassword
		case strings.Contains(msg, "missing volume") || strings.Contains(msg, "unexpected end"):
			return errors.New("a part is missing or not complete")
		case strings.Contains(msg, "can not open the file as archive") || strings.Contains(msg, "headers error"):
			return errors.New("the file is broken or not really a packed file")
		}
		return errors.New("7-Zip could not unpack it")
	}
	return nil
}

// sevenZipArgs is 7-Zip's command line: never the password itself.
func sevenZipArgs(file, dest, pw string) []string {
	if pw == "" {
		return []string{"x", "-y", "-p-", "-bd", "-o" + dest, file} // never wait for a password (a file with one fails instead)
	}
	return []string{"x", "-y", "-bd", "-o" + dest, file}
}

// sizeWatchEvery is how often the size of what 7-Zip unpacked is looked at.
var sizeWatchEvery = 500 * time.Millisecond

// dirSize adds up the sizes of the files under dir.
func dirSize(dir string) int64 {
	var n int64
	_ = filepath.WalkDir(dir, func(_ string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if fi, err := d.Info(); err == nil {
				n += fi.Size()
			}
		}
		return nil
	})
	return n
}