//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// gui_windows.go is the remote in its Roon shape. It does three things and nothing
// else: discover the Zephyr servers on the LAN, pair with the chosen one through
// that server's own pairing code, then host the server's web console in a
// chromeless window. Every playback rule stays on the server, so the shell cannot
// drift from it and there is no second control surface to keep honest.
//
// Threading contract: both windows and the WebView2 callbacks live on the main OS
// thread (runtime.LockOSThread, single-threaded apartment). Background HTTP runs in
// goroutines that write under l.mu and then PostMessage; paint only reads the
// model, and heavy WebView2 work is deferred out of the COM callback with wmApp.

const (
	wmCtlColorEdit = 0x0133
	wmDpiChanged   = 0x02E0
	wsExClientEdge = 0x00000200
	wsBorder       = 0x00800000

	// wmApp payloads: the runtime telling the window what just happened.
	appWVReady = 1
	appWVFail  = 2

	// appPicked closes the picker from the UI thread: DestroyWindow only works on
	// the thread that created the window, and the pairing job runs on its own
	// goroutine, so the handshake posts this instead of tearing the window down.
	appPicked = 3

	timerCountdown = 1
	timerChrome    = 2

	launcherClass = "ZephyrRemoteLauncher"
	webClass      = "ZephyrRemoteWeb"

	toolbarH = 44 // logical px: the only chrome the embedded page gets
	maxRows  = 6  // one screenful; a /24 sweep rarely yields more than one server
)

// uiHit is one clickable region recorded during paint. Each window has a dozen
// targets, so a flat list beats per-widget state.
type uiHit struct {
	kind int
	idx  int
	r    rect
}

const (
	hitNone = iota
	hitRow
	hitScan
	hitManual
	hitCancel
	hitReload
	hitHome
	hitSwitch
	hitBrowser
)

// colors follow the console's dark theme so the shell and the page read as one app.
var (
	colBG      = rgb(17, 17, 19)
	colCard    = rgb(29, 29, 33)
	colCardSel = rgb(43, 41, 49)
	colLine    = rgb(58, 58, 66)
	colText    = rgb(236, 236, 240)
	colDim     = rgb(150, 150, 162)
	colAccent  = rgb(232, 90, 84)
	colOK      = rgb(96, 186, 130)
)

// --- entry point -------------------------------------------------------------

func runGUI(ctx context.Context, o runOpts, cfg *config) error {
	// Per-monitor v2 awareness (-3) before any window exists: created first, the
	// window is bitmap-stretched and the WebView2 bounds land a pixel off.
	procSetDpiAwareness.Call(^uintptr(2))
	runtime.LockOSThread()

	// "Remember the last pairing" is the whole startup rule: the server this machine
	// last opened goes straight back to the interface, whether it was reached with a
	// grant or with the private-LAN rule. -pick forces the picker for someone adding
	// a second server, and a remembered address that no longer answers falls back to
	// it by itself.
	forcePick := hasFlag("-pick") || o.pick || o.verb == "pick"
	var note string
	for ctx.Err() == nil {
		base := ""
		if !forcePick {
			if b := strings.TrimSpace(cfg.Last); b != "" {
				base = b
			}
		}
		if base == "" {
			var err error
			base, err = runLauncher(ctx, o, cfg, note)
			note = ""
			if base == "" {
				if err != nil && !errors.Is(err, context.Canceled) {
					return err
				}
				return nil
			}
		}
		forcePick = true
		again, err := runWebWindow(ctx, cfg, base)
		if err != nil {
			fmt.Fprintln(os.Stderr, "zephyr-remote:", err)
			if again {
				note = "上次的服务器连不上: " + decorate(err).Error()
			}
		}
		if !again {
			return nil
		}
	}
	return ctx.Err()
}

// hasFlag looks for a switch in os.Args without going through the flag package,
// which has already consumed the command line.
func hasFlag(name string) bool {
	for _, a := range os.Args[1:] {
		if a == name {
			return true
		}
	}
	return false
}

func hostOf(base string) string {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return base
	}
	return u.Host
}

func isHTTPS(base string) bool { return strings.HasPrefix(strings.ToLower(base), "https") }

// --- launcher window ---------------------------------------------------------

type launcherRow struct {
	name   string
	base   string
	sub    string
	paired bool
	known  bool
	found  bool
	// free is this machine's own verdict: the server grants playback without a
	// code. It is not the same fact as play_gate:false, which is what the health
	// probe can see from outside.
	free bool
}

type launcher struct {
	ctx  context.Context
	o    runOpts
	cfg  *config
	hwnd syscall.Handle
	edit syscall.Handle

	mu       sync.Mutex
	scanNote string
	rows     []launcherRow
	stage    string // browse | pairing
	code     string
	expires  time.Time
	note     string
	target   string
	pick     string

	hits  []uiHit
	fonts [5]syscall.Handle // body, bold, small, code, header
	scale float64
	brush syscall.Handle

	// freeBases remembers which servers answered "this machine needs no code", so
	// a rescan or a merge does not erase a verdict the health probe cannot see.
	freeBases map[string]bool

	jobCancel context.CancelFunc
}

// launcherCur is the only launcher that can exist: the remote shows one window at a
// time, and the window procedure needs a way back to its model.
var launcherCur *launcher

func runLauncher(ctx context.Context, o runOpts, cfg *config, note string) (string, error) {
	l := &launcher{ctx: ctx, o: o, cfg: cfg, stage: "browse", scale: 1, freeBases: map[string]bool{}}
	registerClass(launcherClass, syscall.NewCallback(launcherWndProc))

	l.hwnd = syscall.Handle(callN(procCreateWindowExW,
		0, uintptr(unsafe.Pointer(must16(launcherClass))),
		uintptr(unsafe.Pointer(must16("Zephyr 遥控器 · 选择服务器"))),
		uintptr(wsOverlapped|wsVisible), cwUseDefault, cwUseDefault, uintptr(500), uintptr(660),
		0, 0, 0, 0))
	if l.hwnd == 0 {
		return "", errors.New("无法创建窗口")
	}
	launcherCur = l
	darkTitlebar(l.hwnd)
	l.scale = dpiScale(l.hwnd)
	l.createFonts()

	l.edit = syscall.Handle(callN(procCreateWindowExW,
		wsExClientEdge, uintptr(unsafe.Pointer(must16("EDIT"))), uintptr(unsafe.Pointer(must16(""))),
		uintptr(wsChild|wsVisible|wsTabStop|esAutoHScroll),
		0, 0, 0, 0, uintptr(l.hwnd), 0, 0, 0))
	sendFont(l.edit, l.fonts[0])
	call1(procSetFocus, uintptr(l.edit))

	procShowWindow.Call(uintptr(l.hwnd), swShow)
	procUpdateWindow.Call(uintptr(l.hwnd))
	procSetTimer.Call(uintptr(l.hwnd), timerCountdown, 1000, 0)
	l.layout()
	l.startScan(false)
	if note != "" {
		l.appendNote(note)
	}

	var m msg
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(ret) == 0 {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
	procKillTimer.Call(uintptr(l.hwnd), timerCountdown)
	if l.jobCancel != nil {
		l.jobCancel()
	}
	l.cleanup()
	launcherCur = nil

	l.mu.Lock()
	defer l.mu.Unlock()
	if l.pick == "" {
		return "", context.Canceled
	}
	return l.pick, nil
}

func registerClass(name string, wndProc uintptr) {
	procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wndclassex{
		cbSize:        uint32(unsafe.Sizeof(wndclassex{})),
		style:         csHRedraw,
		lpfnWndProc:   wndProc,
		hCursor:       call2(procLoadCursorW, 0, idcArrow),
		lpszClassName: must16(name),
	})))
}

func sendFont(h syscall.Handle, font syscall.Handle) {
	procSendMessageW.Call(uintptr(h), wmSetFont, uintptr(font), 1)
}

func (l *launcher) px(n int) int32 { return int32(float64(n) * l.scale) }

func (l *launcher) createFonts() {
	l.fonts[0] = makeFont(-l.px(14), false)
	l.fonts[1] = makeFont(-l.px(15), true)
	l.fonts[2] = makeFont(-l.px(12), false)
	l.fonts[3] = makeFont(-l.px(40), true)
	l.fonts[4] = makeFont(-l.px(20), true)
}

func (l *launcher) cleanup() {
	for i, f := range l.fonts {
		if f != 0 {
			call1(procDeleteObject, uintptr(f))
			l.fonts[i] = 0
		}
	}
	if l.brush != 0 {
		call1(procDeleteObject, uintptr(l.brush))
		l.brush = 0
	}
}

// layout pins the address row to the bottom of the client area. The EDIT is a real
// control: caret, IME and paste come free, which no amount of GDI drawing buys.
func (l *launcher) layout() {
	var b rect
	procGetClientRect.Call(uintptr(l.hwnd), uintptr(unsafe.Pointer(&b)))
	if l.edit != 0 {
		procMoveWindow.Call(uintptr(l.edit), uintptr(l.px(22)), uintptr(b.bottom-l.px(96)),
			uintptr(b.right-l.px(160)), uintptr(l.px(32)), 1)
	}
}

// startScan refreshes the list. Saved servers always show first: discovery can
// legitimately fail on a network that filters multicast, and pairing still works
// from a remembered address.
func (l *launcher) startScan(rescan bool) {
	l.mu.Lock()
	if l.stage == "pairing" {
		l.mu.Unlock()
		return
	}
	l.stage = "browse"
	l.code = ""
	l.expires = time.Time{}
	l.note = ""
	l.scanNote = "正在发现服务器…"
	if rescan {
		l.rows = nil
	}
	l.mu.Unlock()
	l.redraw()

	ctx, cancel := context.WithCancel(l.ctx)
	l.jobCancel = cancel
	cfg := l.cfg
	go func() {
		defer cancel()
		var rows []launcherRow
		for _, s := range cfg.Servers {
			if s.Base == "" {
				continue
			}
			sub := s.Base
			if s.NodeID != "" {
				sub += " · 已选终端"
			}
			rows = append(rows, launcherRow{
				name: fallback(s.Name, hostOf(s.Base)), base: s.Base, sub: sub,
				paired: cfg.cookieFor(s.Base) != "", known: true,
			})
		}
		l.setRows(rows, "已记住 "+fmt.Sprint(len(rows))+" 台，正在发现局域网服务器…")

		// A remembered row gets its own verdict, in parallel with discovery:
		// play_gate:true only says outsiders must pair, so the health answer cannot
		// tell "needs a code" from "this machine is exempt on this LAN".
		for _, r := range rows {
			if !r.paired {
				go l.checkFree(r.base)
			}
		}

		found, err := discover(ctx, l.o.dopts())
		if err != nil {
			l.appendNote("发现提示: " + err.Error())
		}
		// A copy, because checkFree relabels l.rows under the lock while this job
		// still works on the rows it built.
		merged := append([]launcherRow{}, rows...)
		for _, s := range found {
			sub := s.base
			if s.version != "" {
				sub += " · v" + s.version
			}
			if s.playGate {
				sub += " · 需配对"
			} else {
				sub += " · 局域网免配对"
			}
			hit := false
			for i := range merged {
				if sameHost(merged[i].base, s.base) {
					merged[i].sub, merged[i].found = sub, true
					if s.name != "" && (merged[i].name == "" || merged[i].name == hostOf(merged[i].base)) {
						// A saved row keeps the name the user gave this server. The
						// discovery label is only a fallback, and the health probe
						// answers "linux server" whenever the profile endpoint is
						// not reachable — that must not overwrite a real name.
						merged[i].name = s.name
					}
					hit = true
					break
				}
			}
			if !hit {
				merged = append(merged, launcherRow{
					name: fallback(s.name, hostOf(s.base)), base: s.base, sub: sub,
					paired: cfg.cookieFor(s.base) != "", found: true,
				})
			}
		}
		note := "点一台服务器进入界面"
		if len(merged) == 0 {
			note = discoveryNote()
		}
		l.setRows(merged, note)
	}()
}

var procGetUserDefaultLocaleName = kernel32.NewProc("GetUserDefaultLocaleName")

// launcherLocale maps the user-profile locale to one of the three console
// languages. An unreadable locale stays zh-CN, which is what the launcher is
// authored in.
func launcherLocale() string {
	buf := make([]uint16, 85) // LOCALE_NAME_MAX_LENGTH
	r, _, _ := procGetUserDefaultLocaleName.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if r == 0 {
		return "zh-CN"
	}
	name := strings.ToLower(syscall.UTF16ToString(buf))
	switch {
	case strings.HasPrefix(name, "zh-tw"), strings.HasPrefix(name, "zh-hk"), strings.HasPrefix(name, "zh-mo"):
		return "zh-TW"
	case strings.HasPrefix(name, "zh"):
		return "zh-CN"
	default:
		return "en"
	}
}

// discoveryNote is the empty-scan line. The rest of the launcher stays authored
// in Simplified Chinese; this is the one sentence read before any server exists
// to negotiate a language with, so it also carries zh-TW and en guidance toward
// the connect-info card (Wave 1 P2-7).
func discoveryNote() string {
	switch launcherLocale() {
	case "zh-TW":
		return "沒有發現伺服器，可在下方手動輸入位址。也可以在電腦瀏覽器打開管理控制台：設定 → 管理員與偏好 → 「怎麼連線」卡列出了所有可訪問位址與配對 QR Code。"
	case "en":
		return "No Zephyr server found. Type an address below, or open the console in a browser on this machine: Settings, Administrator & preferences, the How to connect card lists every reachable address with a pairing QR code."
	default:
		return "没有发现服务器，可在下方手动输入地址。也可以在电脑浏览器打开管理控制台：设置 → 管理员与偏好 → 「怎么连接」卡列出了全部可访问地址与配对二维码。"
	}
}

// sameHost compares two spellings of one target. A remembered row may carry the
// port the mDNS TXT hinted at while the discovery row dropped the default one.
func sameHost(a, b string) bool {
	if a == b {
		return true
	}
	ua, ea := url.Parse(a)
	ub, eb := url.Parse(b)
	if ea != nil || eb != nil {
		return false
	}
	return strings.EqualFold(ua.Hostname(), ub.Hostname()) &&
		(ua.Port() == ub.Port() ||
			ua.Port() == "" && ub.Port() == "80" ||
			ub.Port() == "" && ua.Port() == "80")
}

func (l *launcher) setRows(rows []launcherRow, note string) {
	l.mu.Lock()
	for i := range rows {
		l.applyFree(&rows[i])
	}
	// Paired machines first: the one the user wants at the top is the one that opens
	// without any ceremony.
	sortLauncherRows(rows)
	l.rows = rows
	l.scanNote = note
	l.mu.Unlock()
	l.redraw()
}

// applyFree relabels one row from the verdicts collected so far, so neither a
// rescan nor a discovery merge can lose one. Callers hold l.mu.
func (l *launcher) applyFree(r *launcherRow) {
	for base := range l.freeBases {
		if sameHost(base, r.base) {
			r.free = true
			r.sub = strings.Replace(r.sub, "· 需配对", "· 局域网免配对", 1)
			return
		}
	}
}

// checkFree asks one remembered server, on its own budget, whether this machine
// still has to type a code. Only a "no" is worth recording: the default label is
// already the cautious one.
func (l *launcher) checkFree(base string) {
	c, err := newClient(base)
	if err != nil {
		return
	}
	c.cfg = l.cfg
	if ck := l.cfg.cookieFor(c.base); ck != "" {
		c.setPlayCookie(ck)
	}
	// l.ctx, not the scan's: discovery usually answers first, and its cancel would
	// kill these probes before the server had replied.
	pctx, pcancel := context.WithTimeout(l.ctx, 8*time.Second)
	perr := c.probe(pctx)
	pcancel()
	if perr != nil {
		return
	}
	sctx, scancel := context.WithTimeout(l.ctx, 6*time.Second)
	sess, serr := c.session(sctx)
	scancel()
	if serr != nil || !sess.Play {
		return
	}
	l.mu.Lock()
	l.freeBases[c.base] = true
	for i := range l.rows {
		l.applyFree(&l.rows[i])
	}
	l.mu.Unlock()
	l.redraw()
}

func sortLauncherRows(rows []launcherRow) {
	rank := func(r launcherRow) int {
		switch {
		case r.paired && r.found:
			return 0
		case r.paired:
			return 1
		case r.found:
			return 2
		default:
			return 3
		}
	}
	for i := 1; i < len(rows); i++ {
		for j := i; j > 0 && rank(rows[j]) < rank(rows[j-1]); j-- {
			rows[j], rows[j-1] = rows[j-1], rows[j]
		}
	}
}

func (l *launcher) appendNote(s string) {
	l.mu.Lock()
	if l.note != "" {
		l.note += "\n" + s
	} else {
		l.note = s
	}
	l.mu.Unlock()
	l.redraw()
}

func (l *launcher) redraw() {
	if l.hwnd != 0 {
		postTo(l.hwnd, wmAppRedraw, 0, 0)
	}
}

// connect runs the handshake for one server: probe, reuse any existing grant, and
// ask for a pairing code only when the server actually requires one.
func (l *launcher) connect(base string) {
	base = strings.TrimSpace(base)
	if base == "" {
		l.appendNote("先在下面输入服务器地址，例如 http://192.168.0.6")
		return
	}
	l.mu.Lock()
	if l.stage == "pairing" {
		l.mu.Unlock()
		return
	}
	l.stage = "pairing"
	l.target = base
	l.code = ""
	l.expires = time.Time{}
	l.note = "正在连接…"
	l.mu.Unlock()
	l.redraw()

	if l.jobCancel != nil {
		l.jobCancel()
	}
	ctx, cancel := context.WithCancel(l.ctx)
	l.jobCancel = cancel
	go func() {
		defer cancel()
		c, err := newClient(base)
		if err != nil {
			l.backToBrowse(err)
			return
		}
		c.cfg = l.cfg
		c.noSave = l.o.noSave
		if ck := l.cfg.cookieFor(c.base); ck != "" {
			c.setPlayCookie(ck)
		}
		// Every call gets its own budget. The first request of a process can take
		// seconds on Windows, and one shared deadline let a slow probe spend the
		// pairing request's whole window: the user then saw a connect error on a
		// server that answers in 10 ms.
		pctx, pcancel := context.WithTimeout(ctx, 12*time.Second)
		perr := c.probe(pctx)
		pcancel()
		if debugOn() {
			fmt.Fprintf(os.Stderr, "[debug] probe %s err=%v\n", c.base, perr)
		}
		if perr != nil {
			l.backToBrowse(perr)
			return
		}
		sctx, scancel := context.WithTimeout(ctx, 6*time.Second)
		sess, serr := c.session(sctx)
		scancel()
		if debugOn() {
			fmt.Fprintf(os.Stderr, "[debug] session %s play=%v err=%v\n", c.base, sess.Play, serr)
		}
		if serr == nil && sess.Play {
			// The server already treats this machine as authorized — the private-LAN
			// rule, or a grant the jar replayed — so there is nothing to type in.
			l.granted(c, c.playCookie())
			return
		}
		qctx, qcancel := context.WithTimeout(ctx, 12*time.Second)
		code, err := c.requestPair(qctx)
		qcancel()
		if debugOn() {
			fmt.Fprintf(os.Stderr, "[debug] requestPair %s code=%q err=%v\n", c.base, code, err)
		}
		if err != nil {
			l.backToBrowse(err)
			return
		}
		l.mu.Lock()
		l.code = code
		// The server's own TTL is ten minutes; the countdown mirrors it rather than
		// arbitrating, and the poll ends on the server's "expired" either way.
		l.expires = time.Now().Add(10 * time.Minute)
		l.note = "请在服务端控制台的「播放授权」页输入此配对码"
		l.mu.Unlock()
		l.redraw()

		deadline := time.Now().Add(pairPollTimeout)
		for time.Now().Before(deadline) && ctx.Err() == nil {
			select {
			case <-ctx.Done():
				return
			case <-time.After(2 * time.Second):
			}
			pctx, c2 := context.WithTimeout(context.Background(), 8*time.Second)
			state, err := c.pollPair(pctx)
			c2()
			if debugOn() {
				fmt.Fprintf(os.Stderr, "[debug] poll state=%q err=%v\n", state, err)
			}
			if err != nil {
				l.backToBrowse(err)
				return
			}
			switch state {
			case "granted":
				l.granted(c, c.playCookie())
				return
			case "expired":
				l.backToBrowse(errors.New("配对码已过期，请重新点选服务器"))
				return
			}
			l.redraw()
		}
		l.backToBrowse(errors.New("等待配对超时"))
	}()
}

// granted stores the credential and ends the picker's loop. The token is a
// playback-only bearer credential, which is what makes a 0600 plaintext config the
// same trade the server makes by storing only its digest.
func (l *launcher) granted(c *client, token string) {
	if token == "" {
		token = c.playCookie()
	}
	if token != "" {
		_ = l.cfg.saveCookie(c.base, token)
	}
	_ = l.cfg.remember(c.base, c.name, "", "")
	l.mu.Lock()
	l.pick = c.base
	l.mu.Unlock()
	postTo(l.hwnd, wmApp, appPicked, 0)
}

func (l *launcher) backToBrowse(err error) {
	l.mu.Lock()
	l.stage = "browse"
	l.code = ""
	l.expires = time.Time{}
	l.note = decorate(err).Error()
	l.mu.Unlock()
	l.redraw()
}

func (l *launcher) cancelPair() {
	l.mu.Lock()
	base := l.target
	l.stage = "browse"
	l.code = ""
	l.expires = time.Time{}
	l.note = "已取消本次配对"
	l.mu.Unlock()
	if l.jobCancel != nil {
		l.jobCancel()
	}
	l.redraw()
	if base == "" {
		return
	}
	go func() {
		c, err := newClient(base)
		if err != nil {
			return
		}
		cctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = c.cancelPair(cctx)
	}()
}

// --- launcher window procedure -----------------------------------------------

func launcherWndProc(h syscall.Handle, m uint32, w, lp uintptr) uintptr {
	l := launcherCur
	if l == nil || l.hwnd != h {
		return defProc(h, m, w, lp)
	}
	switch m {
	case wmEraseBkgnd:
		return 1
	case wmCtlColorEdit:
		hdc := uintptr(w)
		procSetTextColor.Call(hdc, uintptr(colText))
		procSetBkColor.Call(hdc, uintptr(colCard))
		if l.brush == 0 {
			l.brush = brush(colCard)
		}
		return uintptr(l.brush)
	case wmPaint:
		l.onPaint()
		return 0
	case wmSize:
		if w != 1 { // not minimized
			l.layout()
			invalidate(h)
		}
		return 0
	case wmDpiChanged:
		l.scale = dpiScale(h)
		l.dropFonts()
		l.createFonts()
		l.layout()
		if l.edit != 0 {
			sendFont(l.edit, l.fonts[0])
		}
		invalidate(h)
		return 0
	case wmApp:
		if w == appPicked {
			call1(procDestroyWindow, uintptr(h))
			return 0
		}
		invalidate(h)
		return 0
	case wmAppRedraw:
		invalidate(h)
		return 0
	case wmTimer:
		l.mu.Lock()
		live := l.stage == "pairing" && !l.expires.IsZero()
		l.mu.Unlock()
		if live {
			invalidate(h)
		}
		return 0
	case wmLButtonUp:
		l.onClick(int32(int16(lp&0xffff)), int32(int16((lp>>16)&0xffff)))
		return 0
	case wmMouseMove:
		l.onCursor(int32(int16(lp&0xffff)), int32(int16((lp>>16)&0xffff)))
		return 0
	case wmKeydown:
		switch uint32(w) {
		case vkEscape:
			if l.pairing() {
				l.cancelPair()
			} else {
				call1(procDestroyWindow, uintptr(h))
			}
			return 0
		case vkReturn:
			if call0(procGetFocus) == uintptr(l.edit) {
				l.connect(windowText(l.edit))
				return 0
			}
		}
	case wmClose:
		call1(procDestroyWindow, uintptr(h))
		return 0
	case wmDestroy:
		procKillTimer.Call(uintptr(h), timerCountdown)
		call1(procPostQuitMessage, 0)
		return 0
	}
	return defProc(h, m, w, lp)
}

func (l *launcher) dropFonts() {
	for i, f := range l.fonts {
		if f != 0 {
			call1(procDeleteObject, uintptr(f))
			l.fonts[i] = 0
		}
	}
}

func (l *launcher) pairing() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.stage == "pairing"
}

func (l *launcher) onClick(x, y int32) {
	hit := l.hitAt(x, y)
	switch hit.kind {
	case hitRow:
		l.mu.Lock()
		var base string
		if hit.idx >= 0 && hit.idx < len(l.rows) {
			base = l.rows[hit.idx].base
		}
		l.mu.Unlock()
		l.connect(base)
	case hitScan:
		l.startScan(true)
	case hitManual:
		l.connect(windowText(l.edit))
	case hitCancel:
		l.cancelPair()
	case hitBrowser:
		// Pairing needs the embedded cookie store, but browsing does not: a runtime
		// that will not start should still leave the server reachable.
		l.mu.Lock()
		base := l.target
		if base == "" && len(l.rows) > 0 {
			base = l.rows[0].base
		}
		l.mu.Unlock()
		if base != "" {
			openInBrowser(base + "/")
		}
	}
}

func (l *launcher) onCursor(x, y int32) {
	id := uintptr(idcArrow)
	if l.hitAt(x, y).kind != hitNone {
		id = idcHand
	}
	call1(procSetCursor, call2(procLoadCursorW, 0, id))
}

func (l *launcher) hitAt(x, y int32) uiHit {
	for _, h := range l.hits {
		if x >= h.r.left && x < h.r.right && y >= h.r.top && y < h.r.bottom {
			return h
		}
	}
	return uiHit{}
}
