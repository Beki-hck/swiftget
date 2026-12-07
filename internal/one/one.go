// Package one keeps a single SwiftGet running (user request, 7 Dec: starting it
// again made a second copy and a second icon by the clock, and the window did
// not come back).
//
// The first SwiftGet takes a named lock BEFORE anything else starts (list,
// icon, door). Starting it again only rings a named bell that tells the first
// one to show its window ("/quit" rings another one: close for real), then
// exits. Bells never wait for an answer, so a busy first copy cannot freeze
// the second one.
package one

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"syscall"
	"unsafe"
)

var (
	kernel32         = syscall.NewLazyDLL("kernel32.dll")
	pCreateMutex     = kernel32.NewProc("CreateMutexW")
	pCreateEvent     = kernel32.NewProc("CreateEventW")
	pOpenEvent       = kernel32.NewProc("OpenEventW")
	pSetEvent        = kernel32.NewProc("SetEvent")
	pWaitForMultiple = kernel32.NewProc("WaitForMultipleObjects")
	pAllowForeground = syscall.NewLazyDLL("user32.dll").NewProc("AllowSetForegroundWindow")
)

const errorAlreadyExists = 183

// Lock is held by the running SwiftGet.
type Lock struct {
	mutex, show, quit, stop syscall.Handle
}

func names(dataDir string) (mutex, show, quit string) {
	h := sha256.Sum256([]byte(strings.ToLower(dataDir)))
	id := "SwiftGet-" + hex.EncodeToString(h[:6])
	return `Local\` + id + "-one", `Local\` + id + "-show", `Local\` + id + "-quit"
}

// Take takes the lock for this data folder. first is false when another
// SwiftGet already has it: then ask that one with Ring and exit.
func Take(dataDir string) (l *Lock, first bool, err error) {
	mn, sn, qn := names(dataDir)
	m, _, e := pCreateMutex.Call(0, 0, ptr(mn))
	if m == 0 {
		return nil, false, e
	}
	if errors.Is(e, syscall.Errno(errorAlreadyExists)) {
		_ = syscall.CloseHandle(syscall.Handle(m))
		return nil, false, nil
	}
	l = &Lock{mutex: syscall.Handle(m)}
	l.show = event(sn)
	l.quit = event(qn)
	l.stop = event("")
	if l.show == 0 || l.quit == 0 || l.stop == 0 {
		return nil, false, errors.New("could not make the SwiftGet bells")
	}
	return l, true, nil
}

func event(name string) syscall.Handle {
	var n uintptr
	if name != "" {
		n = ptr(name)
	}
	h, _, _ := pCreateEvent.Call(0, 0 /* auto reset */, 0, n)
	return syscall.Handle(h)
}

// Ring asks the running SwiftGet to show its window (quit = close for real).
func Ring(dataDir string, quit bool) error {
	_, sn, qn := names(dataDir)
	name := sn
	if quit {
		name = qn
	}
	h, _, e := pOpenEvent.Call(0x0002 /* EVENT_MODIFY_STATE */, 0, ptr(name))
	if h == 0 {
		return e
	}
	defer syscall.CloseHandle(syscall.Handle(h))
	_, _, _ = pAllowForeground.Call(^uintptr(0)) // ASFW_ANY: the running one may come to the front
	_, _, _ = pSetEvent.Call(h)
	return nil
}

// Listen calls show or quit each time another start rings, until Close.
func (l *Lock) Listen(show, quit func()) {
	go func() {
		hs := [3]syscall.Handle{l.show, l.quit, l.stop}
		for {
			r, _, _ := pWaitForMultiple.Call(3, uintptr(unsafe.Pointer(&hs[0])), 0, 0xFFFFFFFF)
			switch r {
			case 0:
				show()
			case 1:
				quit()
			default:
				return
			}
		}
	}()
}

// Close stops listening (the lock itself goes when SwiftGet ends).
func (l *Lock) Close() {
	if l != nil {
		_, _, _ = pSetEvent.Call(uintptr(l.stop))
	}
}

func ptr(s string) uintptr {
	p, _ := syscall.UTF16PtrFromString(s)
	return uintptr(unsafe.Pointer(p))
}
