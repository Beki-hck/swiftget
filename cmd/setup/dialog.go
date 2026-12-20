package main

import (
	"encoding/binary"
	"runtime"
	"syscall"
	"unsafe"
)

// The setup program's boxes: Windows' own "task dialogs" (a clear title, the
// SwiftGet icon, buttons that say what they do, a moving bar while it works).

var (
	comctl32            = syscall.NewLazyDLL("comctl32.dll")
	user32              = syscall.NewLazyDLL("user32.dll")
	pTaskDialogIndirect = comctl32.NewProc("TaskDialogIndirect")
	pMessageBoxW        = user32.NewProc("MessageBoxW")
	pSendMessageW       = user32.NewProc("SendMessageW")
	pGetModuleHandleW   = syscall.NewLazyDLL("kernel32.dll").NewProc("GetModuleHandleW")
)

const (
	idCancel = 2
	idGo     = 100

	tdfCancellable = 0x8
	tdfMarquee     = 0x400
	tdfTimer       = 0x800

	tdnCreated       = 0
	tdnButtonClicked = 2
	tdnTimer         = 4

	tdmClickButton  = 0x400 + 102
	tdmMarquee      = 0x400 + 107
	tdmEnableButton = 0x400 + 111
)

type dialog struct {
	title, text string
	goBtn       string // the main button ("" = only the other one)
	otherBtn    string
	work        func() // runs behind a moving bar; the box closes when it ends
}

// show shows the box and says whether the main button was pressed.
func (d dialog) show() bool {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if pTaskDialogIndirect.Find() != nil {
		return d.plain()
	}
	u := func(s string) *uint16 {
		if s == "" {
			return nil
		}
		p, _ := syscall.UTF16PtrFromString(s)
		return p
	}
	caption, title, text, goT, otherT := u("SwiftGet setup"), u(d.title), u(d.text), u(d.goBtn), u(d.otherBtn)
	le := binary.LittleEndian
	ptr := func(p *uint16) uint64 { return uint64(uintptr(unsafe.Pointer(p))) }

	btns := make([]byte, 24) // two {int id, text} without gaps
	n := 0
	add := func(id uint32, t *uint16) {
		le.PutUint32(btns[12*n:], id)
		le.PutUint64(btns[12*n+4:], ptr(t))
		n++
	}
	def := uint32(idCancel)
	if goT != nil {
		add(idGo, goT)
		def = idGo
	}
	add(idCancel, otherT)

	flags := uint32(tdfCancellable)
	var cb uintptr
	done := make(chan struct{})
	if d.work != nil {
		flags = tdfMarquee | tdfTimer
		finished := false
		cb = syscall.NewCallback(func(hwnd, msg, w, l, data uintptr) uintptr {
			switch msg {
			case tdnCreated:
				_, _, _ = pSendMessageW.Call(hwnd, tdmMarquee, 1, 0)
				_, _, _ = pSendMessageW.Call(hwnd, tdmEnableButton, idCancel, 0)
				go func() { d.work(); close(done) }()
			case tdnTimer:
				select {
				case <-done:
					if !finished {
						finished = true
						_, _, _ = pSendMessageW.Call(hwnd, tdmEnableButton, idCancel, 1)
						_, _, _ = pSendMessageW.Call(hwnd, tdmClickButton, idCancel, 0)
					}
				default:
				}
			case tdnButtonClicked:
				if !finished {
					return 1 // not before the work is done
				}
			}
			return 0
		})
	}

	// TASKDIALOGCONFIG, 160 bytes without gaps.
	mod, _, _ := pGetModuleHandleW.Call(0)
	c := make([]byte, 160)
	le.PutUint32(c[0:], 160)
	le.PutUint64(c[12:], uint64(mod))
	le.PutUint32(c[20:], flags)
	le.PutUint64(c[28:], ptr(caption))
	le.PutUint64(c[36:], 3) // our icon (cmd/mkappicon)
	le.PutUint64(c[44:], ptr(title))
	le.PutUint64(c[52:], ptr(text))
	le.PutUint32(c[60:], uint32(n))
	le.PutUint64(c[64:], uint64(uintptr(unsafe.Pointer(&btns[0]))))
	le.PutUint32(c[72:], def)
	le.PutUint64(c[140:], uint64(cb))
	le.PutUint32(c[156:], 240) // width
	var pressed int32
	r, _, _ := pTaskDialogIndirect.Call(uintptr(unsafe.Pointer(&c[0])), uintptr(unsafe.Pointer(&pressed)), 0, 0)
	runtime.KeepAlive([]*uint16{caption, title, text, goT, otherT})
	runtime.KeepAlive(btns)
	if r != 0 {
		return d.plain()
	}
	return pressed == idGo
}

// plain is the old Windows message box, should the better one ever fail.
func (d dialog) plain() bool {
	if d.work != nil {
		d.work()
		return false
	}
	flags, text := uintptr(0x40), d.title+"\n\n"+d.text
	if d.goBtn != "" {
		flags = 0x4 | 0x20 // Yes / No
		text += "\n\n" + d.goBtn + "?"
	}
	t, _ := syscall.UTF16PtrFromString(text)
	c, _ := syscall.UTF16PtrFromString("SwiftGet setup")
	r, _, _ := pMessageBoxW.Call(0, uintptr(unsafe.Pointer(t)), uintptr(unsafe.Pointer(c)), flags)
	return r == 6
}
