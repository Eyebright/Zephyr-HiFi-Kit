//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// webwin_windows.go is the window the remote exists for: the server's own console,
// edge to edge, with one toolbar row of the shell's. The play cookie is planted in
// the runtime's cookie store before the first navigation, which is the only way an
// HttpOnly grant can reach a page the remote did not write itself.

type webWin struct {
	hwnd  syscall.Handle
	cfg   *config
	base  string
	name  string
	shell *webShell

	mu        sync.Mutex
	phase     string // boot | live | fail
	errText   string
	lastTitle string
	started   time.Time

	hits  []uiHit
	fonts [3]syscall.Handle
	scale float64

	quitToLauncher bool
}

var webCur *webWin

func runWebWindow(ctx context.Context, cfg *config, base string) (bool, error) {
	c, err := newClient(base)
	if err != nil {
		return false, err
	}
	w := &webWin{cfg: cfg, base: c.base, name: c.base, phase: "boot", started: time.Now()}
	named := false
	if s := cfg.find(c.base); s != nil && s.Name != "" {
		w.name, named = s.Name, true
	} else {
		w.name = hostOf(c.base)
	}
	// The probe is both the name lookup and the reachability check. A remembered
	// address that no longer answers must not become a chromeless window around a
	// browser error page: report it and let the picker take over, with the reason
	// written on it.
	pctx, pcancel := context.WithTimeout(ctx, 10*time.Second)
	c.cfg = cfg
	perr := c.probe(pctx)
	pcancel()
	if perr != nil {
		return true, perr
	}
	if c.name != "" && !named {
		// The operator's own name beats the health fallback ("linux server"), but a
		// name already in the config was chosen by the user and stays.
		w.name = c.name
	}

	registerClass(webClass, syscall.NewCallback(webWndProc))
	w.hwnd = syscall.Handle(callN(procCreateWindowExW,
		0, uintptr(unsafe.Pointer(must16(webClass))), uintptr(unsafe.Pointer(must16("Zephyr 遥控器"))),
		uintptr(wsOverlapped|wsVisible), cwUseDefault, cwUseDefault, uintptr(1200), uintptr(820),
		0, 0, 0, 0))
	if w.hwnd == 0 {
		return false, errors.New("无法创建窗口")
	}
	webCur = w
	darkTitlebar(w.hwnd)
	w.scale = dpiScale(w.hwnd)
	w.fonts[0] = makeFont(-int32(14*w.scale), false)
	w.fonts[1] = makeFont(-int32(15*w.scale), true)
	w.fonts[2] = makeFont(-int32(12*w.scale), false)
	procSetWindowTextW.Call(uintptr(w.hwnd), uintptr(unsafe.Pointer(must16("Zephyr 遥控器 · "+w.name))))

	procShowWindow.Call(uintptr(w.hwnd), swShow)
	procUpdateWindow.Call(uintptr(w.hwnd))

	w.shell = startWebView(w.hwnd)
	if ck := cfg.cookieFor(w.base); ck != "" {
		// Path and flags mirror the server's own Set-Cookie (internal/api/play_access.go):
		// the page fetches /api/v1/*, and a cookie scoped any wider would leak the
		// grant to static assets and any future endpoint on the same host.
		w.shell.InjectCookie(wvCookie{
			Name: playCookieName, Value: ck, Domain: hostNameOnly(w.base),
			Path: "/api/v1", Secure: isHTTPS(w.base),
		})
	}
	procSetTimer.Call(uintptr(w.hwnd), timerChrome, 2000, 0)

	var m msg
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(ret) == 0 {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
	procKillTimer.Call(uintptr(w.hwnd), timerChrome)
	w.shell.Close()
	for _, f := range w.fonts {
		if f != 0 {
			call1(procDeleteObject, uintptr(f))
		}
	}
	webCur = nil
	return w.quitToLauncher, nil
}

func hostNameOnly(base string) string {
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" {
		return hostOf(base)
	}
	return u.Hostname()
}

func (w *webWin) px(n int) int32 { return int32(float64(n) * w.scale) }

// --- window procedure --------------------------------------------------------

func webWndProc(h syscall.Handle, m uint32, wp, lp uintptr) uintptr {
	ww := webCur
	if ww == nil || ww.hwnd != h {
		return defProc(h, m, wp, lp)
	}
	switch m {
	case wmEraseBkgnd:
		// Only the toolbar strip is ours; answering for the whole client area would
		// fight the webview's own painting. The DC is released here because, unlike
		// BeginPaint's, GetDC's cache is finite.
		hdc := syscall.Handle(call1(procGetDC, uintptr(h)))
		ww.paintStrip(hdc)
		call2(procReleaseDC, uintptr(h), uintptr(hdc))
		return 1
	case wmPaint:
		var ps paintstruct
		hdc := syscall.Handle(call2(procBeginPaint, uintptr(h), uintptr(unsafe.Pointer(&ps))))
		ww.paintStrip(hdc)
		ww.paintState(hdc)
		call2(procEndPaint, uintptr(h), uintptr(unsafe.Pointer(&ps)))
		return 0
	case wmSize:
		ww.resize()
		invalidateRectTop(h, ww.px(toolbarH))
		return 0
	case wmDpiChanged:
		ww.scale = dpiScale(h)
		ww.rebuildFonts()
		ww.resize()
		invalidate(h)
		return 0
	case wmApp:
		switch wp {
		case appWVReady:
			ww.mu.Lock()
			ww.phase = "live"
			ww.mu.Unlock()
			ww.shell.QuietChrome()
			ww.resize()
			ww.shell.Navigate(ww.base + "/")
			invalidateRectTop(h, ww.px(toolbarH))
		case appWVFail:
			ww.mu.Lock()
			ww.phase = "fail"
			if err := ww.shell.Failure(); err != nil {
				ww.errText = err.Error()
			} else {
				ww.errText = "内嵌浏览器未能启动"
			}
			ww.mu.Unlock()
			invalidate(h)
		}
		return 0
	case wmAppRedraw:
		invalidateRectTop(h, ww.px(toolbarH))
		return 0
	case wmTimer:
		if wp == timerChrome {
			ww.tickChrome()
		}
		return 0
	case wmLButtonUp:
		ww.onClick(int32(int16(lp&0xffff)), int32(int16((lp>>16)&0xffff)))
		return 0
	case wmMouseMove:
		ww.onCursor(int32(int16(lp&0xffff)), int32(int16((lp>>16)&0xffff)))
		return 0
	case wmKeydown:
		switch uint32(wp) {
		case vkF5:
			ww.shell.Reload()
			return 0
		}
	case wmClose:
		ww.shell.Hide()
		call1(procDestroyWindow, uintptr(h))
		return 0
	case wmDestroy:
		procKillTimer.Call(uintptr(h), timerChrome)
		call1(procPostQuitMessage, 0)
		return 0
	}
	return defProc(h, m, wp, lp)
}

// paintStrip draws the toolbar: three commands and the state the user needs to trust
// the window with no address bar — where this is and that it is authorized.
func (ww *webWin) paintStrip(hdc syscall.Handle) {
	var b rect
	procGetClientRect.Call(uintptr(ww.hwnd), uintptr(unsafe.Pointer(&b)))
	h := ww.px(toolbarH)
	if h <= 0 {
		return
	}
	ww.hits = nil
	bg := brush(colBG)
	fillRect(hdc, rect{b.left, b.top, b.right, h}, bg)
	call1(procDeleteObject, uintptr(bg))
	p := pen(colLine)
	old := call2(procSelectObject, uintptr(hdc), uintptr(p))
	procMoveToEx.Call(uintptr(hdc), uintptr(b.left), uintptr(h), 0)
	procLineTo.Call(uintptr(hdc), uintptr(b.right), uintptr(h))
	call2(procSelectObject, uintptr(hdc), old)
	call1(procDeleteObject, uintptr(p))

	m := ww.px(12)
	btnH := ww.px(28)
	y0 := (h - btnH) / 2
	x := m
	for _, spec := range []struct {
		label string
		kind  int
	}{
		{"刷新", hitReload},
		{"主页", hitHome},
		{"切换服务器", hitSwitch},
	} {
		wid := ww.textWidth(spec.label, ww.fonts[1]) + ww.px(26)
		r := rect{x, y0, x + wid, y0 + btnH}
		bgr := brush(colCard)
		pn := pen(colLine)
		roundRect(hdc, r, bgr, pn, ww.px(8))
		call1(procDeleteObject, uintptr(bgr))
		call1(procDeleteObject, uintptr(pn))
		text(hdc, spec.label, inflate(r, ww.px(2)), ww.fonts[1], colText, dtCenter)
		ww.hits = append(ww.hits, uiHit{kind: spec.kind, r: r})
		x += wid + ww.px(8)
	}

	ww.mu.Lock()
	phase, errText := ww.phase, ww.errText
	ww.mu.Unlock()
	status := ww.base
	switch phase {
	case "live":
		status = hostOf(ww.base) + " · 已配对"
		if ck := ww.cfg.cookieFor(ww.base); ck == "" {
			status = hostOf(ww.base) + " · 服务端免配对"
		}
	case "boot":
		status = "正在启动内嵌浏览器…"
	case "fail":
		status = errText
	}
	text(hdc, status, rect{x + ww.px(8), b.top, b.right - m, h}, ww.fonts[2], colDim, dtRight)
}

// paintState covers the client area while the runtime is starting or unavailable.
// Once the page is up, the webview owns those pixels and nothing is drawn.
func (ww *webWin) paintState(hdc syscall.Handle) {
	ww.mu.Lock()
	phase, errText := ww.phase, ww.errText
	ww.mu.Unlock()
	if phase == "live" {
		return
	}
	var b rect
	procGetClientRect.Call(uintptr(ww.hwnd), uintptr(unsafe.Pointer(&b)))
	b.top = ww.px(toolbarH)
	bg := brush(colBG)
	fillRect(hdc, b, bg)
	call1(procDeleteObject, uintptr(bg))

	cx := (b.left + b.right) / 2
	if phase == "boot" {
		text(hdc, "正在启动内嵌浏览器…", rect{cx - ww.px(200), b.top + ww.px(120), cx + ww.px(200),
			b.top + ww.px(160)}, ww.fonts[1], colDim, dtCenter)
		return
	}
	text(hdc, "无法在本机内嵌浏览器窗口", rect{cx - ww.px(300), b.top + ww.px(80), cx + ww.px(300),
		b.top + ww.px(120)}, ww.fonts[1], colText, dtCenter)
	drawText(hdc, fallback(errText, "WebView2 不可用"),
		rect{cx - ww.px(320), b.top + ww.px(130), cx + ww.px(320), b.top + ww.px(210)},
		ww.fonts[2], colDim, dtCenter|dtWordBreak|dtNoPrefix)
	drawText(hdc, "可以直接用系统浏览器打开服务端页面；配对仍在本遥控器完成，凭据由服务端下发。",
		rect{cx - ww.px(320), b.top + ww.px(220), cx + ww.px(320), b.top + ww.px(280)},
		ww.fonts[0], colDim, dtCenter|dtWordBreak|dtNoPrefix)

	btnW, btnH := ww.px(180), ww.px(38)
	y := b.top + ww.px(320)
	for _, spec := range []struct {
		label string
		kind  int
	}{
		{"在浏览器中打开", hitBrowser},
		{"重试内嵌", hitReload},
		{"换一台服务器", hitSwitch},
	} {
		r := rect{cx - btnW/2, y, cx + btnW/2, y + btnH}
		bgr := brush(colCard)
		pn := pen(colLine)
		roundRect(hdc, r, bgr, pn, ww.px(10))
		call1(procDeleteObject, uintptr(bgr))
		call1(procDeleteObject, uintptr(pn))
		text(hdc, spec.label, inflate(r, ww.px(2)), ww.fonts[1], colText, dtCenter)
		ww.hits = append(ww.hits, uiHit{kind: spec.kind, r: r})
		y += btnH + ww.px(12)
	}
}

func (ww *webWin) resize() {
	var b rect
	procGetClientRect.Call(uintptr(ww.hwnd), uintptr(unsafe.Pointer(&b)))
	// The page starts under the strip. Handing the runtime the whole client rect is
	// how the toolbar ends up covered by the webview's own surface.
	strip := ww.px(toolbarH)
	ww.shell.SetBounds(rect{0, strip, b.right - b.left, b.bottom - b.top})
}

func (ww *webWin) rebuildFonts() {
	for _, f := range ww.fonts {
		if f != 0 {
			call1(procDeleteObject, uintptr(f))
		}
	}
	ww.fonts[0] = makeFont(-int32(14*ww.scale), false)
	ww.fonts[1] = makeFont(-int32(15*ww.scale), true)
	ww.fonts[2] = makeFont(-int32(12*ww.scale), false)
}

func (ww *webWin) textWidth(s string, font syscall.Handle) int32 {
	// Measuring needs a DC and a selected font, and the strip is painted with one
	// already in hand; the caller passes it through ww.measure.
	return ww.measure(s, font)
}

// measure asks GDI for the real advance width, so a button hugs its label at any
// DPI instead of reserving a guess worth of space.
func (ww *webWin) measure(s string, font syscall.Handle) int32 {
	hdc := syscall.Handle(call1(procGetDC, uintptr(ww.hwnd)))
	if hdc == 0 {
		return int32(8 * len([]rune(s)))
	}
	old := call2(procSelectObject, uintptr(hdc), uintptr(font))
	var size struct{ x, y int32 }
	buf := must16(s)
	procGetTextExtentPoint32W.Call(uintptr(hdc), uintptr(unsafe.Pointer(buf)), uintptr(len([]rune(s))),
		uintptr(unsafe.Pointer(&size)))
	call2(procSelectObject, uintptr(hdc), old)
	procReleaseDC.Call(uintptr(ww.hwnd), uintptr(hdc))
	return size.x
}

func (ww *webWin) onClick(x, y int32) {
	if y <= ww.px(toolbarH) {
		ww.stripClick(x, y)
		return
	}
	ww.stateClick(x, y)
}

func (ww *webWin) stripClick(x, y int32) {
	for _, h := range ww.hits {
		if x < h.r.left || x >= h.r.right || y < h.r.top || y >= h.r.bottom {
			continue
		}
		switch h.kind {
		case hitReload:
			ww.shell.Reload()
		case hitHome:
			ww.shell.Navigate(ww.base + "/")
		case hitSwitch:
			ww.quitToLauncher = true
			call1(procDestroyWindow, uintptr(ww.hwnd))
		case hitBrowser:
			openInBrowser(ww.base + "/")
		}
		return
	}
}

// stateClick serves the fallback panel, where the same three words mean different
// things because there is no page to reload.
func (ww *webWin) stateClick(x, y int32) {
	ww.mu.Lock()
	phase := ww.phase
	ww.mu.Unlock()
	if phase == "live" {
		return
	}
	for _, h := range ww.hits {
		if x < h.r.left || x >= h.r.right || y < h.r.top || y >= h.r.bottom {
			continue
		}
		switch h.kind {
		case hitBrowser:
			openInBrowser(ww.base + "/")
		case hitReload:
			ww.shell.Close()
			ww.mu.Lock()
			ww.phase, ww.errText = "boot", ""
			ww.mu.Unlock()
			ww.shell = startWebView(ww.hwnd)
			if ck := ww.cfg.cookieFor(ww.base); ck != "" {
				ww.shell.InjectCookie(wvCookie{Name: playCookieName, Value: ck,
					Domain: hostNameOnly(ww.base), Path: "/api/v1", Secure: isHTTPS(ww.base)})
			}
		case hitSwitch:
			ww.quitToLauncher = true
			call1(procDestroyWindow, uintptr(ww.hwnd))
		}
		return
	}
}

func (ww *webWin) onCursor(x, y int32) {
	id := uintptr(idcArrow)
	for _, h := range ww.hits {
		if x >= h.r.left && x < h.r.right && y >= h.r.top && y < h.r.bottom {
			id = idcHand
			break
		}
	}
	call1(procSetCursor, call2(procLoadCursorW, 0, id))
}

// tickChrome is the boot watchdog and the caption sync. The console renames its
// document per page, so the title bar can say where the user actually is even
// though the window has no address bar.
func (ww *webWin) tickChrome() {
	ww.mu.Lock()
	phase := ww.phase
	ww.mu.Unlock()
	if phase == "boot" {
		if time.Since(ww.started) > 20*time.Second {
			ww.mu.Lock()
			ww.phase, ww.errText = "fail", "内嵌浏览器超时未响应，可重试内嵌或改用系统浏览器"
			ww.mu.Unlock()
			invalidate(ww.hwnd)
		}
		return
	}
	if phase != "live" {
		return
	}
	t := strings.TrimSpace(ww.shell.Title())
	if t == "" {
		return
	}
	if len([]rune(t)) > 40 {
		t = string([]rune(t)[:40]) + "…"
	}
	ww.mu.Lock()
	changed := t != ww.lastTitle
	if changed {
		ww.lastTitle = t
	}
	ww.mu.Unlock()
	if changed {
		procSetWindowTextW.Call(uintptr(ww.hwnd), uintptr(unsafe.Pointer(must16("Zephyr 遥控器 · "+t))))
	}
}

// openInBrowser is the degradation path: no extra install, and the server's page
// still works for a guest on a private LAN. The play cookie cannot follow the
// grant into another browser, so this is a fallback, not a feature.
func openInBrowser(url string) {
	cmd := exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err := cmd.Start(); err != nil {
		fmt.Fprintln(os.Stderr, "zephyr-remote: 无法打开浏览器:", err)
	}
}
