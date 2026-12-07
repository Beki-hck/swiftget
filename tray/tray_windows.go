// Package tray puts SwiftGet's icon next to the clock (the "tray"), with a
// small menu. It uses Windows' own functions only.
package tray

import (
	"errors"
	"runtime"
	"sync"
	"syscall"
	"unsafe"
)

// Item is one line of the menu ("" Label = a dividing line).
type Item struct {
	Label string
	Do    func()
}

// Tray is a running tray icon.
type Tray struct {
	hwnd  uintptr
	items []Item
	open  func()
	tip   string
	icon  uintptr
	done  chan struct{}
	mu    sync.Mutex
	nid   notifyIconData
	alive bool
}

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	shell32  = syscall.NewLazyDLL("shell32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")

	pRegisterClassExW         = user32.NewProc("RegisterClassExW")
	pCreateWindowExW          = user32.NewProc("CreateWindowExW")
	pDefWindowProcW           = user32.NewProc("DefWindowProcW")
	pGetMessageW              = user32.NewProc("GetMessageW")
	pTranslateMessage         = user32.NewProc("TranslateMessage")
	pDispatchMessageW         = user32.NewProc("DispatchMessageW")
	pPostMessageW             = user32.NewProc("PostMessageW")
	pDestroyWindow            = user32.NewProc("DestroyWindow")
	pPostQuitMessage          = user32.NewProc("PostQuitMessage")
	pCreatePopupMenu          = user32.NewProc("CreatePopupMenu")
	pAppendMenuW              = user32.NewProc("AppendMenuW")
	pTrackPopupMenu           = user32.NewProc("TrackPopupMenu")
	pDestroyMenu              = user32.NewProc("DestroyMenu")
	pGetCursorPos             = user32.NewProc("GetCursorPos")
	pSetForegroundWindow      = user32.NewProc("SetForegroundWindow")
	pCreateIconFromResourceEx = user32.NewProc("CreateIconFromResourceEx")
	pLookupIconIdFromDirEx    = user32.NewProc("LookupIconIdFromDirectoryEx")
	pRegisterWindowMessageW   = user32.NewProc("RegisterWindowMessageW")
	pShellNotifyIconW         = shell32.NewProc("Shell_NotifyIconW")
	pGetModuleHandleW         = kernel32.NewProc("GetModuleHandleW")
)

const (
	wmUser        = 0x0400
	wmTray        = wmUser + 1
	wmClose       = 0x0010
	wmDestroy     = 0x0002
	wmCommand     = 0x0111
	wmLButtonUp   = 0x0202
	wmLButtonDbl  = 0x0203
	wmRButtonUp   = 0x0205
	wmNull        = 0x0000
	nimAdd        = 0
	nimModify     = 1
	nimDelete     = 2
	nifMessage    = 1
	nifIcon       = 2
	nifTip        = 4
	mfString      = 0
	mfSeparator   = 0x800
	tpmRightAlign = 0x0008
	tpmBottomAl   = 0x0020
	tpmReturnCmd  = 0x0100
)

type notifyIconData struct {
	cbSize           uint32
	hWnd             uintptr
	uID              uint32
	uFlags           uint32
	uCallbackMessage uint32
	hIcon            uintptr
	szTip            [128]uint16
	dwState          uint32
	dwStateMask      uint32
	szInfo           [256]uint16
	uVersion         uint32
	szInfoTitle      [64]uint16
	dwInfoFlags      uint32
	guidItem         [16]byte
	hBalloonIcon     uintptr
}

type wndClassEx struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     uintptr
	hIcon         uintptr
	hCursor       uintptr
	hbrBackground uintptr
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       uintptr
}

type msg struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      struct{ x, y int32 }
}

var (
	regOnce      sync.Once
	regErr       error
	className, _ = syscall.UTF16PtrFromString("SwiftGetTray")
	trays        sync.Map // hwnd -> *Tray
	taskbarMsg   uint32   // "TaskbarCreated": Explorer restarted, add the icon again
)

func wndProc(hwnd, m, wp, lp uintptr) uintptr {
	v, ok := trays.Load(hwnd)
	if !ok {
		r, _, _ := pDefWindowProcW.Call(hwnd, m, wp, lp)
		return r
	}
	t := v.(*Tray)
	switch uint32(m) {
	case wmTray:
		switch uint32(lp) & 0xffff {
		case wmLButtonUp, wmLButtonDbl:
			if t.open != nil {
				go t.open()
			}
		case wmRButtonUp:
			t.showMenu()
		}
		return 0
	case wmClose:
		_, _, _ = pDestroyWindow.Call(hwnd)
		return 0
	case wmDestroy:
		t.mu.Lock()
		if t.alive {
			_, _, _ = pShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&t.nid)))
			t.alive = false
		}
		t.mu.Unlock()
		trays.Delete(hwnd)
		_, _, _ = pPostQuitMessage.Call(0)
		return 0
	}
	if taskbarMsg != 0 && uint32(m) == taskbarMsg {
		t.mu.Lock()
		if t.alive {
			_, _, _ = pShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&t.nid)))
		}
		t.mu.Unlock()
		return 0
	}
	r, _, _ := pDefWindowProcW.Call(hwnd, m, wp, lp)
	return r
}

func (t *Tray) showMenu() {
	menu, _, _ := pCreatePopupMenu.Call()
	if menu == 0 {
		return
	}
	defer pDestroyMenu.Call(menu)
	for i, it := range t.items {
		if it.Label == "" {
			_, _, _ = pAppendMenuW.Call(menu, mfSeparator, 0, 0)
			continue
		}
		s, _ := syscall.UTF16PtrFromString(it.Label)
		_, _, _ = pAppendMenuW.Call(menu, mfString, uintptr(i+1), uintptr(unsafe.Pointer(s)))
	}
	var pt struct{ x, y int32 }
	_, _, _ = pGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	// Needed so the menu closes when clicking elsewhere.
	_, _, _ = pSetForegroundWindow.Call(t.hwnd)
	cmd, _, _ := pTrackPopupMenu.Call(menu, tpmRightAlign|tpmBottomAl|tpmReturnCmd, uintptr(pt.x), uintptr(pt.y), 0, t.hwnd, 0)
	_, _, _ = pPostMessageW.Call(t.hwnd, wmNull, 0, 0)
	if cmd >= 1 && int(cmd) <= len(t.items) {
		if f := t.items[cmd-1].Do; f != nil {
			go f()
		}
	}
}

// iconFrom turns the bytes of an .ico file into an icon of the tray's size.
func iconFrom(ico []byte) uintptr {
	if len(ico) < 22 {
		return 0
	}
	off, _, _ := pLookupIconIdFromDirEx.Call(uintptr(unsafe.Pointer(&ico[0])), 1, 16, 16, 0)
	if off == 0 || int(off) >= len(ico) {
		return 0
	}
	h, _, _ := pCreateIconFromResourceEx.Call(uintptr(unsafe.Pointer(&ico[off])), uintptr(len(ico)-int(off)), 1, 0x00030000, 16, 16, 0)
	return h
}

// Start shows the icon. open runs on a click on the icon; the menu (right
// click) has items. ico is an .ico file. Close removes the icon.
func Start(tip string, ico []byte, open func(), items []Item) (*Tray, error) {
	t := &Tray{items: items, open: open, tip: tip, done: make(chan struct{})}
	ready := make(chan error, 1)
	go t.loop(ico, ready)
	if err := <-ready; err != nil {
		return nil, err
	}
	return t, nil
}

func (t *Tray) loop(ico []byte, ready chan<- error) {
	runtime.LockOSThread() // a window's messages come to the thread that made it
	defer close(t.done)
	inst, _, _ := pGetModuleHandleW.Call(0)
	regOnce.Do(func() {
		wc := wndClassEx{lpfnWndProc: syscall.NewCallback(wndProc), hInstance: inst, lpszClassName: className}
		wc.cbSize = uint32(unsafe.Sizeof(wc))
		if r, _, e := pRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
			regErr = errors.New("tray: " + e.Error())
		}
		name, _ := syscall.UTF16PtrFromString("TaskbarCreated")
		r, _, _ := pRegisterWindowMessageW.Call(uintptr(unsafe.Pointer(name)))
		taskbarMsg = uint32(r)
	})
	if regErr != nil {
		ready <- regErr
		return
	}
	// A normal (hidden) window, not message-only: it must hear "TaskbarCreated".
	hwnd, _, e := pCreateWindowExW.Call(0, uintptr(unsafe.Pointer(className)), 0, 0, 0, 0, 0, 0, 0, 0, inst, 0)
	if hwnd == 0 {
		ready <- errors.New("tray: " + e.Error())
		return
	}
	t.hwnd = hwnd
	t.icon = iconFrom(ico)
	t.nid.cbSize = uint32(unsafe.Sizeof(t.nid))
	t.nid.hWnd = hwnd
	t.nid.uID = 1
	t.nid.uFlags = nifMessage | nifTip
	if t.icon != 0 {
		t.nid.uFlags |= nifIcon
		t.nid.hIcon = t.icon
	}
	t.nid.uCallbackMessage = wmTray
	tip, _ := syscall.UTF16FromString(t.tip)
	copy(t.nid.szTip[:len(t.nid.szTip)-1], tip)
	trays.Store(hwnd, t)
	if r, _, e := pShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&t.nid))); r == 0 {
		trays.Delete(hwnd)
		_, _, _ = pDestroyWindow.Call(hwnd)
		ready <- errors.New("tray: " + e.Error())
		return
	}
	t.alive = true
	ready <- nil
	var m msg
	for {
		r, _, _ := pGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			return
		}
		_, _, _ = pTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		_, _, _ = pDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
}

// SetTip changes the words shown when the mouse rests on the icon.
func (t *Tray) SetTip(tip string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.alive || tip == t.tip {
		return
	}
	t.tip = tip
	for i := range t.nid.szTip {
		t.nid.szTip[i] = 0
	}
	u, _ := syscall.UTF16FromString(tip)
	copy(t.nid.szTip[:len(t.nid.szTip)-1], u)
	_, _, _ = pShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&t.nid)))
}

// Close removes the icon (safe to call more than once).
func (t *Tray) Close() {
	if t == nil {
		return
	}
	_, _, _ = pPostMessageW.Call(t.hwnd, wmClose, 0, 0)
	<-t.done
}

// Notify shows a Windows message by the clock (it goes to the notification
// centre too). Windows keeps it quiet while the person is busy (full screen,
// focus assist).
func (t *Tray) Notify(title, text string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.alive {
		return
	}
	n := t.nid
	n.uFlags = 0x10 // NIF_INFO
	n.dwInfoFlags = 0x1 | 0x80 // NIIF_INFO | NIIF_RESPECT_QUIET_TIME
	ti, _ := syscall.UTF16FromString(title)
	tx, _ := syscall.UTF16FromString(text)
	copy(n.szInfoTitle[:len(n.szInfoTitle)-1], ti)
	copy(n.szInfo[:len(n.szInfo)-1], tx)
	_, _, _ = pShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&n)))
}
