// Package proc runs helper programs (yt-dlp, ffmpeg, 7-Zip, Chrome...) so
// that stopping them really stops them.
//
// yt-dlp.exe is a "one-file" program: it starts a second copy of itself that
// does the work. Go's normal stop only ends the first copy; the second one
// keeps the output open, so SwiftGet waited for it forever (a video that
// could not be paused or removed, and a SwiftGet that never finished closing).
// Guard ends the whole family and never waits more than a few seconds.
package proc

import (
	"os/exec"
	"syscall"
	"time"
	"unsafe"
)

// Guard makes cancelling the command's context end the program and every
// program it started, and makes Wait return soon after.
func Guard(cmd *exec.Cmd) {
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		KillTree(uint32(cmd.Process.Pid))
		return nil
	}
	cmd.WaitDelay = 3 * time.Second
}

var (
	kernel32         = syscall.NewLazyDLL("kernel32.dll")
	pSnapshot        = kernel32.NewProc("CreateToolhelp32Snapshot")
	pProcess32First  = kernel32.NewProc("Process32FirstW")
	pProcess32Next   = kernel32.NewProc("Process32NextW")
	pOpenProcess     = kernel32.NewProc("OpenProcess")
	pTerminateProces = kernel32.NewProc("TerminateProcess")
)

type entry struct {
	Size, Usage, PID        uint32
	HeapID                  uintptr
	ModuleID, Threads, PPID uint32
	PriClassBase            int32
	Flags                   uint32
	ExeFile                 [260]uint16
}

// Entry is one running program.
type Entry struct {
	PID, Parent uint32
	Name        string
}

// List lists the running programs.
func List() []Entry {
	snap, _, _ := pSnapshot.Call(2 /* TH32CS_SNAPPROCESS */, 0)
	if snap == 0 || snap == ^uintptr(0) {
		return nil
	}
	defer syscall.CloseHandle(syscall.Handle(snap))
	var e entry
	e.Size = uint32(unsafe.Sizeof(e))
	var out []Entry
	for r, _, _ := pProcess32First.Call(snap, uintptr(unsafe.Pointer(&e))); r != 0; r, _, _ = pProcess32Next.Call(snap, uintptr(unsafe.Pointer(&e))) {
		out = append(out, Entry{PID: e.PID, Parent: e.PPID, Name: syscall.UTF16ToString(e.ExeFile[:])})
	}
	return out
}

// KillTree ends a program and everything it started (children first found,
// then all ended).
func KillTree(pid uint32) {
	list := List()
	kids := map[uint32][]uint32{}
	for _, e := range list {
		if e.PID != e.Parent {
			kids[e.Parent] = append(kids[e.Parent], e.PID)
		}
	}
	family := []uint32{pid}
	seen := map[uint32]bool{pid: true}
	for i := 0; i < len(family); i++ {
		for _, k := range kids[family[i]] {
			if !seen[k] {
				seen[k] = true
				family = append(family, k)
			}
		}
	}
	for _, p := range family {
		h, _, _ := pOpenProcess.Call(0x0001 /* PROCESS_TERMINATE */, 0, uintptr(p))
		if h != 0 {
			_, _, _ = pTerminateProces.Call(h, 1)
			_ = syscall.CloseHandle(syscall.Handle(h))
		}
	}
}
