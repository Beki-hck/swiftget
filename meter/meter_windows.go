// Package meter is the small speed meter that stays on top of other windows
// while SwiftGet downloads (it can be switched off in Settings). It uses
// Windows' own functions only.
//
// Drag it to move it; double-click opens SwiftGet; right-click has a menu.
package meter

import (
	"errors"
	"image"
	"image/color"
	"runtime"
	"sync"
	"syscall"
	"unsafe"
)

// Meter is the running speed meter window.
type Meter struct {
	hwnd uintptr
	done chan struct{}

	mu      sync.Mutex
	speed   string  // "1.2 MB/s"
	line    string  // "3 downloading · 42%"
	pct     float64 // 0..100, the thin bar (<0 = none)
	visible bool

	// Open runs on a double-click or "Open SwiftGet"; Hide on "Hide the speed
	// meter"; Moved when it was dragged somewhere (x, y = top-left corner).
	Open  func()
	Hide  func()
	Moved func(x, y int)
}

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	gdi32    = syscall.NewLazyDLL("gdi32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")

	pRegisterClassExW       = user32.NewProc("RegisterClassExW")
	pCreateWindowExW        = user32.NewProc("CreateWindowExW")
	pDefWindowProcW         = user32.NewProc("DefWindowProcW")
	pGetMessageW            = user32.NewProc("GetMessageW")
	pTranslateMessage       = user32.NewProc("TranslateMessage")
	pDispatchMessageW       = user32.NewProc("DispatchMessageW")
	pPostMessageW           = user32.NewProc("PostMessageW")
	pDestroyWindow          = user32.NewProc("DestroyWindow")
	pPostQuitMessage        = user32.NewProc("PostQuitMessage")
	pShowWindow             = user32.NewProc("ShowWindow")
	pSetWindowPos           = user32.NewProc("SetWindowPos")
	pGetWindowRect          = user32.NewProc("GetWindowRect")
	pInvalidateRect         = user32.NewProc("InvalidateRect")
	pBeginPaint             = user32.NewProc("BeginPaint")
	pEndPaint               = user32.NewProc("EndPaint")
	pFillRect               = user32.NewProc("FillRect")
	pDrawTextW              = user32.NewProc("DrawTextW")
	pSetLayeredWindowAttrs  = user32.NewProc("SetLayeredWindowAttributes")
	pSystemParametersInfoW  = user32.NewProc("SystemParametersInfoW")
	pGetDpiForSystem        = user32.NewProc("GetDpiForSystem")
	pGetDpiForWindow        = user32.NewProc("GetDpiForWindow")
	pSetThreadDpiAwareness  = user32.NewProc("SetThreadDpiAwarenessContext")
	pCreatePopupMenu        = user32.NewProc("CreatePopupMenu")
	pAppendMenuW            = user32.NewProc("AppendMenuW")
	pTrackPopupMenu         = user32.NewProc("TrackPopupMenu")
	pDestroyMenu            = user32.NewProc("DestroyMenu")
	pGetCursorPos           = user32.NewProc("GetCursorPos")
	pSetForegroundWindow    = user32.NewProc("SetForegroundWindow")
	pIsWindowVisible        = user32.NewProc("IsWindowVisible")
	pGetWindowLongW         = user32.NewProc("GetWindowLongW")
	pGetDC                  = user32.NewProc("GetDC")
	pReleaseDC              = user32.NewProc("ReleaseDC")
	pLoadCursorW            = user32.NewProc("LoadCursorW")
	pCreateSolidBrush       = gdi32.NewProc("CreateSolidBrush")
	pDeleteObject           = gdi32.NewProc("DeleteObject")
	pSelectObject           = gdi32.NewProc("SelectObject")
	pSetTextColor           = gdi32.NewProc("SetTextColor")
	pSetBkMode              = gdi32.NewProc("SetBkMode")
	pCreateFontW            = gdi32.NewProc("CreateFontW")
	pCreateCompatibleDC     = gdi32.NewProc("CreateCompatibleDC")
	pCreateCompatibleBitmap = gdi32.NewProc("CreateCompatibleBitmap")
	pDeleteDC               = gdi32.NewProc("DeleteDC")
	pBitBlt                 = gdi32.NewProc("BitBlt")
	pGetDIBits              = gdi32.NewProc("GetDIBits")
	pGetModuleHandleW       = kernel32.NewProc("GetModuleHandleW")
)

const (
	wsPopup        = 0x80000000
	wsExTopmost    = 0x00000008
	wsExToolWindow = 0x00000080
	wsExLayered    = 0x00080000
	wsExNoActivate = 0x08000000
	wmApp          = 0x8000
	wmUpdate       = wmApp + 1
	wmClose        = 0x0010
	wmDestroy      = 0x0002
	wmPaint        = 0x000F
	wmEraseBkgnd   = 0x0014
	wmNcHitTest    = 0x0084
	wmNcLButtonDbl = 0x00A3
	wmNcRButtonUp  = 0x00A5
	wmExitSizeMove = 0x0232
	wmNull         = 0
	htCaption      = 2
	swHide         = 0
	swShowNoActive = 4
	lwaAlpha       = 2
	tpmReturnCmd   = 0x0100
	mfString       = 0
	dtSingleLine   = 0x20
	dtVCenter      = 0x4
	dtLeft         = 0
	dtRight        = 2
	dtEndEllipsis  = 0x8000
	dtNoPrefix     = 0x800
	transparent    = 1
	spiGetWorkArea = 0x0030
	swpNoSize      = 0x0001
	swpNoActivate  = 0x0010
	swpNoZOrder    = 0x0004
	gwlExStyle     = -20
)

type rect struct{ l, t, r, b int32 }

type paintStruct struct {
	hdc       uintptr
	erase     int32
	rc        rect
	restore   int32
	incUpdate int32
	reserved  [32]byte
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
	className, _ = syscall.UTF16PtrFromString("SwiftGetMeter")
	meters       sync.Map // hwnd -> *Meter
)

// The "Instrument" colours (as Windows wants them: 0x00BBGGRR).
func rgb(r, g, b uint32) uintptr { return uintptr(r | g<<8 | b<<16) }

var (
	cBase   = rgb(0x19, 0x1e, 0x29)
	cLine   = rgb(0x32, 0x3a, 0x4d)
	cText   = rgb(0xe6, 0xea, 0xf2)
	cMuted  = rgb(0x8c, 0x96, 0xab)
	cAccent = rgb(0x7f, 0xb8, 0xff)
	cTrack  = rgb(0x26, 0x2d, 0x3c)
)

// Size of the meter at 100% Windows scaling.
const baseW, baseH = 178, 54

func scale() float64 {
	if pGetDpiForSystem.Find() == nil {
		if d, _, _ := pGetDpiForSystem.Call(); d > 0 {
			return float64(d) / 96
		}
	}
	return 1
}

// scale of this meter's own window (its screen's text size), so it stays
// right on a screen with bigger text and when moved to another screen.
func (mt *Meter) scale() float64 {
	if mt.hwnd != 0 && pGetDpiForWindow.Find() == nil {
		if d, _, _ := pGetDpiForWindow.Call(mt.hwnd); d > 0 {
			return float64(d) / 96
		}
	}
	return scale()
}

// fitSize makes the window the right size for its scale (called on each update).
func (mt *Meter) fitSize() {
	s := mt.scale()
	w, h := px(baseW, s), px(baseH, s)
	var r rect
	_, _, _ = pGetWindowRect.Call(mt.hwnd, uintptr(unsafe.Pointer(&r)))
	if r.r-r.l != w || r.b-r.t != h {
		_, _, _ = pSetWindowPos.Call(mt.hwnd, 0, 0, 0, uintptr(w), uintptr(h), swpNoZOrder|swpNoActivate|0x0002 /* SWP_NOMOVE */)
	}
}

func px(v int, s float64) int32 { return int32(float64(v)*s + 0.5) }

func wndProc(hwnd, m, wp, lp uintptr) uintptr {
	v, ok := meters.Load(hwnd)
	if !ok {
		r, _, _ := pDefWindowProcW.Call(hwnd, m, wp, lp)
		return r
	}
	mt := v.(*Meter)
	switch uint32(m) {
	case wmNcHitTest:
		return htCaption // the whole meter can be dragged
	case wmNcLButtonDbl:
		if mt.Open != nil {
			go mt.Open()
		}
		return 0
	case wmNcRButtonUp:
		mt.menu()
		return 0
	case wmExitSizeMove:
		var r rect
		_, _, _ = pGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&r)))
		if mt.Moved != nil {
			go mt.Moved(int(r.l), int(r.t))
		}
		return 0
	case 0x02E0: // WM_DPICHANGED: moved to a screen with another text size
		mt.fitSize()
		_, _, _ = pInvalidateRect.Call(hwnd, 0, 0)
		return 0
	case wmUpdate:
		mt.fitSize()
		mt.mu.Lock()
		vis := mt.visible
		mt.mu.Unlock()
		_, _, _ = pInvalidateRect.Call(hwnd, 0, 0)
		cur, _, _ := pIsWindowVisible.Call(hwnd)
		if vis && cur == 0 {
			_, _, _ = pShowWindow.Call(hwnd, swShowNoActive)
		} else if !vis && cur != 0 {
			_, _, _ = pShowWindow.Call(hwnd, swHide)
		}
		return 0
	case wmEraseBkgnd:
		return 1
	case wmPaint:
		var ps paintStruct
		hdc, _, _ := pBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		mt.paint(hdc)
		_, _, _ = pEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		return 0
	case wmClose:
		_, _, _ = pDestroyWindow.Call(hwnd)
		return 0
	case wmDestroy:
		meters.Delete(hwnd)
		_, _, _ = pPostQuitMessage.Call(0)
		return 0
	}
	r, _, _ := pDefWindowProcW.Call(hwnd, m, wp, lp)
	return r
}

func fill(hdc uintptr, r rect, c uintptr) {
	br, _, _ := pCreateSolidBrush.Call(c)
	_, _, _ = pFillRect.Call(hdc, uintptr(unsafe.Pointer(&r)), br)
	_, _, _ = pDeleteObject.Call(br)
}

func font(size int32, weight int, face string) uintptr {
	f, _ := syscall.UTF16PtrFromString(face)
	h, _, _ := pCreateFontW.Call(uintptr(-size), 0, 0, 0, uintptr(weight), 0, 0, 0, 1, 0, 0, 5 /* CLEARTYPE */, 0, uintptr(unsafe.Pointer(f)))
	return h
}

func text(hdc uintptr, s string, r rect, flags uintptr) {
	u, _ := syscall.UTF16FromString(s)
	_, _, _ = pDrawTextW.Call(hdc, uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)-1), uintptr(unsafe.Pointer(&r)), flags|dtSingleLine|dtNoPrefix|dtEndEllipsis)
}

// paint draws the meter: the speed big, a line of words, a thin bar.
func (mt *Meter) paint(hdc uintptr) {
	mt.mu.Lock()
	speed, line, pct := mt.speed, mt.line, mt.pct
	mt.mu.Unlock()
	s := mt.scale()
	w, h := px(baseW, s), px(baseH, s)
	fill(hdc, rect{0, 0, w, h}, cLine) // a 1-pixel edge
	fill(hdc, rect{1, 1, w - 1, h - 1}, cBase)
	_, _, _ = pSetBkMode.Call(hdc, transparent)

	big := font(px(22, s), 300, "Bahnschrift")
	old, _, _ := pSelectObject.Call(hdc, big)
	_, _, _ = pSetTextColor.Call(hdc, cText)
	text(hdc, speed, rect{px(10, s), px(4, s), w - px(10, s), px(30, s)}, dtLeft|dtVCenter)
	small := font(px(12, s), 400, "Segoe UI Variable Text")
	_, _, _ = pSelectObject.Call(hdc, small)
	_, _, _ = pSetTextColor.Call(hdc, cMuted)
	text(hdc, line, rect{px(10, s), px(29, s), w - px(10, s), px(43, s)}, dtLeft|dtVCenter)
	_, _, _ = pSelectObject.Call(hdc, old)
	_, _, _ = pDeleteObject.Call(big)
	_, _, _ = pDeleteObject.Call(small)

	if pct >= 0 {
		bar := rect{px(10, s), h - px(5, s), w - px(10, s), h - px(3, s)}
		fill(hdc, bar, cTrack)
		if pct > 100 {
			pct = 100
		}
		bar.r = bar.l + int32(float64(bar.r-bar.l)*pct/100)
		if bar.r > bar.l {
			fill(hdc, bar, cAccent)
		}
	}
}

func (mt *Meter) menu() {
	menu, _, _ := pCreatePopupMenu.Call()
	if menu == 0 {
		return
	}
	defer pDestroyMenu.Call(menu)
	for i, s := range []string{"Open SwiftGet", "Hide the speed meter"} {
		u, _ := syscall.UTF16PtrFromString(s)
		_, _, _ = pAppendMenuW.Call(menu, mfString, uintptr(i+1), uintptr(unsafe.Pointer(u)))
	}
	var pt struct{ x, y int32 }
	_, _, _ = pGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	_, _, _ = pSetForegroundWindow.Call(mt.hwnd)
	cmd, _, _ := pTrackPopupMenu.Call(menu, tpmReturnCmd, uintptr(pt.x), uintptr(pt.y), 0, mt.hwnd, 0)
	_, _, _ = pPostMessageW.Call(mt.hwnd, wmNull, 0, 0)
	switch cmd {
	case 1:
		if mt.Open != nil {
			go mt.Open()
		}
	case 2:
		if mt.Hide != nil {
			go mt.Hide()
		}
	}
}

// Start makes the meter window (hidden until Set shows it). x, y = where it
// was left (0, 0 = bottom right, above the taskbar).
func Start(x, y int) (*Meter, error) {
	mt := &Meter{done: make(chan struct{}), pct: -1}
	ready := make(chan error, 1)
	go mt.loop(x, y, ready)
	if err := <-ready; err != nil {
		return nil, err
	}
	return mt, nil
}

func (mt *Meter) loop(x, y int, ready chan<- error) {
	runtime.LockOSThread()
	defer close(mt.done)
	// This window handles the screen's text size itself (SwiftGet tells
	// Windows so only later, after this window may already exist).
	if pSetThreadDpiAwareness.Find() == nil {
		_, _, _ = pSetThreadDpiAwareness.Call(^uintptr(3)) // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 (-4)
	}
	inst, _, _ := pGetModuleHandleW.Call(0)
	regOnce.Do(func() {
		cur, _, _ := pLoadCursorW.Call(0, 32512) // the arrow
		wc := wndClassEx{style: 0x0008 /* CS_DBLCLKS */, lpfnWndProc: syscall.NewCallback(wndProc), hInstance: inst, hCursor: cur, lpszClassName: className}
		wc.cbSize = uint32(unsafe.Sizeof(wc))
		if r, _, e := pRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
			regErr = errors.New("meter: " + e.Error())
		}
	})
	if regErr != nil {
		ready <- regErr
		return
	}
	s := scale()
	w, h := px(baseW, s), px(baseH, s)
	var wa rect
	_, _, _ = pSystemParametersInfoW.Call(spiGetWorkArea, 0, uintptr(unsafe.Pointer(&wa)), 0)
	if x == 0 && y == 0 || int32(x) > wa.r-20 || int32(y) > wa.b-20 || int32(x)+w < 20 || int32(y)+h < 20 {
		x, y = int(wa.r-w-px(16, s)), int(wa.b-h-px(16, s))
	}
	title, _ := syscall.UTF16PtrFromString("SwiftGet speed")
	hwnd, _, e := pCreateWindowExW.Call(wsExTopmost|wsExToolWindow|wsExLayered|wsExNoActivate, uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(title)), wsPopup, uintptr(x), uintptr(y), uintptr(w), uintptr(h), 0, 0, inst, 0)
	if hwnd == 0 {
		ready <- errors.New("meter: " + e.Error())
		return
	}
	mt.hwnd = hwnd
	meters.Store(hwnd, mt)
	_, _, _ = pSetLayeredWindowAttrs.Call(hwnd, 0, 240, lwaAlpha)
	ready <- nil
	var m msg
	for {
		r, _, _ := pGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if r == 0 || int32(r) == -1 {
			return
		}
		_, _, _ = pTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		_, _, _ = pDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
}

// Set changes what the meter says; show=false hides it. pct < 0 = no bar.
func (mt *Meter) Set(show bool, speed, line string, pct float64) {
	if mt == nil {
		return
	}
	mt.mu.Lock()
	same := mt.visible == show && mt.speed == speed && mt.line == line && mt.pct == pct
	mt.visible, mt.speed, mt.line, mt.pct = show, speed, line, pct
	mt.mu.Unlock()
	if !same {
		_, _, _ = pPostMessageW.Call(mt.hwnd, wmUpdate, 0, 0)
	}
}

// Visible says whether the meter is on the screen now.
func (mt *Meter) Visible() bool {
	if mt == nil {
		return false
	}
	r, _, _ := pIsWindowVisible.Call(mt.hwnd)
	return r != 0
}

// OnTop says whether the meter stays above other windows.
func (mt *Meter) OnTop() bool {
	r, _, _ := pGetWindowLongW.Call(mt.hwnd, uintptr(0xFFFFFFEC)) // GWL_EXSTYLE (-20)
	return r&wsExTopmost != 0
}

// Place says where the meter is (top-left corner) and its size.
func (mt *Meter) Place() (x, y, w, h int) {
	var r rect
	_, _, _ = pGetWindowRect.Call(mt.hwnd, uintptr(unsafe.Pointer(&r)))
	return int(r.l), int(r.t), int(r.r - r.l), int(r.b - r.t)
}

// Picture draws the meter into an image (for the tests to look at).
func (mt *Meter) Picture() (image.Image, error) {
	s := mt.scale()
	w, h := px(baseW, s), px(baseH, s)
	screen, _, _ := pGetDC.Call(0)
	defer pReleaseDC.Call(0, screen)
	dc, _, _ := pCreateCompatibleDC.Call(screen)
	defer pDeleteDC.Call(dc)
	bmp, _, _ := pCreateCompatibleBitmap.Call(screen, uintptr(w), uintptr(h))
	if bmp == 0 {
		return nil, errors.New("meter: no picture")
	}
	defer pDeleteObject.Call(bmp)
	old, _, _ := pSelectObject.Call(dc, bmp)
	mt.paint(dc)
	_, _, _ = pSelectObject.Call(dc, old)
	type bmi struct {
		size                          uint32
		w, h                          int32
		planes, bits                  uint16
		comp, sizeImg                 uint32
		xppm, yppm, clrUsed, clrImpor int32
		colors                        [4]byte
	}
	info := bmi{w: w, h: -h, planes: 1, bits: 32}
	info.size = 40
	buf := make([]byte, w*h*4)
	if r, _, _ := pGetDIBits.Call(dc, bmp, 0, uintptr(h), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&info)), 0); r == 0 {
		return nil, errors.New("meter: no picture")
	}
	img := image.NewRGBA(image.Rect(0, 0, int(w), int(h)))
	for i := 0; i < int(w*h); i++ {
		img.Set(i%int(w), i/int(w), color.RGBA{buf[i*4+2], buf[i*4+1], buf[i*4], 255})
	}
	return img, nil
}

// Close removes the meter (safe to call more than once).
func (mt *Meter) Close() {
	if mt == nil {
		return
	}
	_, _, _ = pPostMessageW.Call(mt.hwnd, wmClose, 0, 0)
	<-mt.done
}
