// Package drive helps choose between C: and D: on a new computer.
package drive

import (
	"os"

	"golang.org/x/sys/windows"
)

// Drive kinds and free space, as Windows tells them (the tests swap it).
var look = func(root string) (fixed bool, free uint64) {
	p, err := windows.UTF16PtrFromString(root)
	if err != nil || windows.GetDriveType(p) != windows.DRIVE_FIXED {
		return false, 0
	}
	if windows.GetDiskFreeSpaceEx(p, &free, nil, nil) != nil {
		return false, 0
	}
	return true, free
}

// PreferD says whether D: is the better home for SwiftGet and its downloads:
// a disk inside the computer (not a DVD drive or a USB stick, which can be
// gone tomorrow) with more free room than the Windows drive.
func PreferD() bool {
	win := os.Getenv("SystemDrive")
	if win == "" {
		win = "C:"
	}
	if fixed, free := look(`D:\`); fixed {
		_, c := look(win + `\`)
		return free > c
	}
	return false
}
