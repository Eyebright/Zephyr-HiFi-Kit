//go:build windows

package main

import (
	"strings"
	"syscall"
	"unsafe"
)

// win32_windows.go holds the thin Win32 layer the remote's own window needs:
// window classes, the message loop, GDI text, and a dark caption. It is deliberately
// small — everything the remote shows beyond this shell is the server's own web
// console, hosted by webview2_windows.go. Nothing here pulls a third-party
// dependency: the shipped artifact stays one Go exe plus WebView2Loader.dll.

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	gdi32    = syscall.NewLazyDLL("gdi32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
	dwmapi   = syscall.NewLazyDLL("dwmapi.dll")

	procRegisterClassExW = user32.NewProc("RegisterClassExW")
	procCreateWindowExW  = user32.NewProc("CreateWindowExW")
	procDefWindowProcW   = user32.NewProc("DefWindowProcW")
	procShowWindow       = user32.NewProc("ShowWindow")
	procUpdateWindow     = user32.NewProc("UpdateWindow")
	procGetMessageW      = user32.NewProc("GetMessageW")
	procTranslateMessage = user32.NewProc("TranslateMessage")
	procDispatchMessageW = user32.NewProc("DispatchMessageW")
	procPostQuitMessage  = user32.NewProc("PostQuitMessage")
	procPostMessageW     = user32.NewProc("PostMessageW")
	procInvalidateRect   = user32.NewProc("InvalidateRect")
	procBeginPaint       = user32.NewProc("BeginPaint")
	procEndPaint         = user32.NewProc("EndPaint")
	procGetClientRect    = user32.NewProc("GetClientRect")
	procGetDC            = user32.NewProc("GetDC")
	procReleaseDC        = user32.NewProc("ReleaseDC")
	procDestroyWindow    = user32.NewProc("DestroyWindow")
	procSetFocus         = user32.NewProc("SetFocus")
	procSetTimer         = user32.NewProc("SetTimer")
	procKillTimer        = user32.NewProc("KillTimer")
	procFillRect         = user32.NewProc("FillRect")
	procDrawTextW        = user32.NewProc("DrawTextW")
	procLoadCursorW      = user32.NewProc("LoadCursorW")
	procSetCursor        = user32.NewProc("SetCursor")
	procGetWindowTextW   = user32.NewProc("GetWindowTextW")
	procSetWindowTextW   = user32.NewProc("SetWindowTextW")
	procSendMessageW     = user32.NewProc("SendMessageW")
	procMoveWindow       = user32.NewProc("MoveWindow")
	procGetFocus         = user32.NewProc("GetFocus")
	procGetDpiForWindow  = user32.NewProc("GetDpiForWindow")
	procSetDpiAwareness  = user32.NewProc("SetProcessDpiAwarenessContext")

	procCreateFontW            = gdi32.NewProc("CreateFontW")
	procCreateSolidBrush       = gdi32.NewProc("CreateSolidBrush")
	procCreatePen              = gdi32.NewProc("CreatePen")
	procSelectObject           = gdi32.NewProc("SelectObject")
	procDeleteObject           = gdi32.NewProc("DeleteObject")
	procSetBkMode              = gdi32.NewProc("SetBkMode")
	procSetBkColor             = gdi32.NewProc("SetBkColor")
	procSetTextColor           = gdi32.NewProc("SetTextColor")
	procGetTextExtentPoint32W  = gdi32.NewProc("GetTextExtentPoint32W")
	procCreateCompatibleDC     = gdi32.NewProc("CreateCompatibleDC")
	procCreateCompatibleBitmap = gdi32.NewProc("CreateCompatibleBitmap")
	procBitBlt                 = gdi32.NewProc("BitBlt")
	procMoveToEx               = gdi32.NewProc("MoveToEx")
	procLineTo                 = gdi32.NewProc("LineTo")
	procDeleteDC               = gdi32.NewProc("DeleteDC")
	procRoundRect              = gdi32.NewProc("RoundRect")

	procDwmSetWindowAttribute = dwmapi.NewProc("DwmSetWindowAttribute")
)

const (
	wmDestroy     = 0x0002
	wmSize        = 0x0005
	wmClose       = 0x0010
	wmPaint       = 0x000F
	wmSetCursor   = 0x0020
	wmEraseBkgnd  = 0x0014
	wmKeydown     = 0x0100
	wmLButtonDown = 0x0201
	wmLButtonUp   = 0x0202
	wmMouseMove   = 0x0200
	wmSetFocusMsg = 0x0007
	wmCommand     = 0x0111
	wmTimer       = 0x0113
	wmSetFont     = 0x0030
	wmApp         = 0x8000 // reserved: webview callbacks ask the loop to do work
	wmAppRedraw   = 0x8001 // reserved: a background job updated the model

	csHRedraw = 0x0002

	wsChild       = 0x40000000
	wsVisible     = 0x10000000
	wsOverlapped  = 0x00CF0000
	wsTabStop     = 0x00010000
	esAutoHScroll = 0x00000200

	swShow = 5
	// CW_USEDEFAULT is 0x80000000, which is int32 -2147483648; the API wants that
	// bit pattern in an int, so it is spelled as an unsigned literal here.
	cwUseDefault = uintptr(0x80000000)

	wmSetFocus = 0x0007
	wmSetText  = 0x000C

	dtLeft        = 0x0000
	dtCenter      = 0x0001
	dtRight       = 0x0002
	dtVCenter     = 0x0004
	dtWordBreak   = 0x0010
	dtSingleLine  = 0x0020
	dtNoPrefix    = 0x0800
	dtEndEllipsis = 0x8000

	transparent = 1
	srccopy     = 0x00CC0077
	gbCharset   = 0x86
	clearTypeQ  = 4
	faceModern  = 0x30

	idcArrow = 32512
	idcHand  = 32649

	vkEscape = 0x1B
	vkF5     = 0x74
	vkReturn = 0x0D
)

type rect struct{ left, top, right, bottom int32 }

type msg struct {
	hwnd    syscall.Handle
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	ptX     int32
	ptY     int32
}

type paintstruct struct {
	hdc         syscall.Handle
	fErase      int32
	rcPaint     rect
	fRestore    int32
	fIncUpdate  int32
	rgbReserved [32]byte
}

type sizestruct struct{ cx, cy int32 }

type wndclassex struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     syscall.Handle
	hIcon         uintptr
	hCursor       uintptr
	hbrBackground uintptr
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       uintptr
}

// --- small helpers -----------------------------------------------------------

func defProc(h syscall.Handle, m uint32, w, l uintptr) uintptr {
	r, _, _ := procDefWindowProcW.Call(uintptr(h), uintptr(m), w, l)
	return r
}

// invalidate asks for a full repaint. bErase is FALSE because both windows answer
// WM_ERASEBKGND themselves; erasing first is exactly the flicker being avoided.
func invalidate(h syscall.Handle) {
	procInvalidateRect.Call(uintptr(h), 0, 0)
}

// invalidateRectTop repaints only the top strip, which is what the embedded window
// needs: invalidating the webview's rectangle would flash the parent's background
// behind a page that is already drawn.
func invalidateRectTop(h syscall.Handle, bottom int32) {
	r := rect{0, 0, 0x7fff, bottom}
	procInvalidateRect.Call(uintptr(h), uintptr(unsafe.Pointer(&r)), 0)
}

func call0(p *syscall.LazyProc) uintptr {
	r, _, _ := p.Call()
	return r
}

func callN(p *syscall.LazyProc, a ...uintptr) uintptr {
	r, _, _ := p.Call(a...)
	return r
}

func call1(p *syscall.LazyProc, a uintptr) uintptr {
	r, _, _ := p.Call(a)
	return r
}

func call2(p *syscall.LazyProc, a, b uintptr) uintptr {
	r, _, _ := p.Call(a, b)
	return r
}

func call4(p *syscall.LazyProc, a, b, c, d uintptr) uintptr {
	r, _, _ := p.Call(a, b, c, d)
	return r
}

func must16(s string) *uint16 {
	buf, err := syscall.UTF16FromString(s)
	if err != nil {
		// UTF16FromString only fails on an embedded NUL, which no caller here
		// produces. Fall back to the sanitized form rather than panicking a window.
		buf, _ = syscall.UTF16FromString(strings.ReplaceAll(s, "\x00", ""))
	}
	return &buf[0]
}

func utf16At(p unsafe.Pointer) string {
	if p == nil {
		return ""
	}
	n := 0
	for n < 8192 {
		if *(*uint16)(unsafe.Add(p, n*2)) == 0 {
			break
		}
		n++
	}
	return syscall.UTF16ToString(unsafe.Slice((*uint16)(p), n))
}

func windowText(h syscall.Handle) string {
	buf := make([]uint16, 512)
	call2(procGetWindowTextW, uintptr(h), uintptr(unsafe.Pointer(&buf[0])))
	return strings.TrimSpace(syscall.UTF16ToString(buf))
}

func rgb(r, g, b int) uint32 { return uint32(r) | uint32(g)<<8 | uint32(b)<<16 }

func brush(c uint32) syscall.Handle {
	return syscall.Handle(call1(procCreateSolidBrush, uintptr(c)))
}

func pen(c uint32) syscall.Handle {
	// PS_SOLID = 0, width 1
	r, _, _ := procCreatePen.Call(0, 1, uintptr(c))
	return syscall.Handle(r)
}

func fillRect(hdc syscall.Handle, r rect, b syscall.Handle) {
	procFillRect.Call(uintptr(hdc), uintptr(unsafe.Pointer(&r)), uintptr(b))
}

func text(hdc syscall.Handle, s string, r rect, font syscall.Handle, color uint32, align uint32) {
	drawText(hdc, s, r, font, color, align|dtNoPrefix|dtEndEllipsis|dtSingleLine)
}

// drawText is the shared path: the shell needs both the single-line rows and the
// wrapped pairing hint, and DrawTextW is the only call that does either.
func drawText(hdc syscall.Handle, s string, r rect, font syscall.Handle, color uint32, flags uint32) {
	old := call2(procSelectObject, uintptr(hdc), uintptr(font))
	procSetBkMode.Call(uintptr(hdc), transparent)
	procSetTextColor.Call(uintptr(hdc), uintptr(color))
	procDrawTextW.Call(uintptr(hdc), uintptr(unsafe.Pointer(must16(s))), ^uintptr(0),
		uintptr(unsafe.Pointer(&r)), uintptr(flags))
	procSelectObject.Call(uintptr(hdc), old)
}

func inflate(r rect, n int32) rect {
	r.left += n
	r.top += n
	r.right -= n
	r.bottom -= n
	return r
}

// darkTitlebar asks DWM for the dark caption and the dark border color. Attribute
// 20 is DWMWA_USE_IMMERSIVE_DARK_MODE (Windows 10 2004+); 19 is the older build's
// spelling of the same thing, so both are attempted and the failures ignored.
func darkTitlebar(h syscall.Handle) {
	on := int32(1)
	for _, attr := range []uintptr{20, 19} {
		procDwmSetWindowAttribute.Call(uintptr(h), attr, uintptr(unsafe.Pointer(&on)), 4)
	}
}

// dpiScale reads the window's current DPI. The call is made after the window
// exists, so a per-monitor-aware process reports the monitor it landed on rather
// than the primary one.
func dpiScale(h syscall.Handle) float64 {
	r, _, _ := procGetDpiForWindow.Call(uintptr(h))
	if r == 0 {
		return 1
	}
	return float64(r) / 96
}

// makeFont builds one font with the quality flags the console uses: ClearType and
// the modern face, so the shell and the embedded page do not look like two eras.
func makeFont(px int32, bold bool) syscall.Handle {
	weight := int32(400)
	if bold {
		weight = 700
	}
	r, _, _ := procCreateFontW.Call(
		uintptr(px), 0, 0, 0, uintptr(weight), 0, 0, 0, uintptr(gbCharset),
		uintptr(clearTypeQ), 0, faceModern, 0, uintptr(unsafe.Pointer(must16("Microsoft YaHei UI"))))
	return syscall.Handle(r)
}

// paintBuffer draws into an offscreen bitmap and blits it, which is what keeps the
// launcher from flickering while the pairing countdown repaints once a second.
type paintBuffer struct {
	hdc  syscall.Handle
	bmp  syscall.Handle
	old  syscall.Handle
	w, h int32
}

func beginPaintBuffer(hdc syscall.Handle, w, h int32) *paintBuffer {
	mem := call1(procCreateCompatibleDC, uintptr(hdc))
	bmp := callN(procCreateCompatibleBitmap, uintptr(hdc), uintptr(w), uintptr(h))
	old := call2(procSelectObject, mem, bmp)
	return &paintBuffer{hdc: syscall.Handle(mem), bmp: syscall.Handle(bmp), old: syscall.Handle(old), w: w, h: h}
}

func (p *paintBuffer) end(hdc syscall.Handle) {
	procBitBlt.Call(uintptr(hdc), 0, 0, uintptr(p.w), uintptr(p.h), uintptr(p.hdc), 0, 0, srccopy)
	call2(procSelectObject, uintptr(p.hdc), uintptr(p.old))
	call1(procDeleteObject, uintptr(p.bmp))
	call1(procDeleteDC, uintptr(p.hdc))
}

// roundRect draws a filled, outlined card.
func roundRect(hdc syscall.Handle, r rect, fill, line syscall.Handle, radius int32) {
	oldF := call2(procSelectObject, uintptr(hdc), uintptr(fill))
	oldP := call2(procSelectObject, uintptr(hdc), uintptr(line))
	procRoundRect.Call(uintptr(hdc), uintptr(r.left), uintptr(r.top), uintptr(r.right), uintptr(r.bottom),
		uintptr(radius), uintptr(radius))
	call2(procSelectObject, uintptr(hdc), oldF)
	call2(procSelectObject, uintptr(hdc), oldP)
}
