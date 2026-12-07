package bt

import (
	"os"
	"path/filepath"
	"syscall"
)

// hide gives a file or folder Windows' "hidden" mark, so Explorer does not show it.
func hide(p string) {
	name, err := syscall.UTF16PtrFromString(p)
	if err != nil {
		return
	}
	attr, err := syscall.GetFileAttributes(name)
	if err != nil {
		return
	}
	_ = syscall.SetFileAttributes(name, attr|syscall.FILE_ATTRIBUTE_HIDDEN)
}

func hidden(p string) bool {
	name, err := syscall.UTF16PtrFromString(p)
	if err != nil {
		return false
	}
	attr, err := syscall.GetFileAttributes(name)
	return err == nil && attr&syscall.FILE_ATTRIBUTE_HIDDEN != 0
}

// allHidden: everything in the folder is hidden (an empty folder counts).
func allHidden(dir string) bool {
	es, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range es {
		if !hidden(filepath.Join(dir, e.Name())) {
			return false
		}
	}
	return true
}

// unhide takes the "hidden" mark off a file and the folders above it that
// were hidden with it.
func unhide(p string) {
	for d := p; ; d = filepath.Dir(d) {
		if !hidden(d) {
			if d != p {
				return
			}
		} else {
			name, err := syscall.UTF16PtrFromString(d)
			if err != nil {
				return
			}
			attr, err := syscall.GetFileAttributes(name)
			if err != nil {
				return
			}
			_ = syscall.SetFileAttributes(name, attr&^syscall.FILE_ATTRIBUTE_HIDDEN)
		}
		if filepath.Dir(d) == d {
			return
		}
	}
}
