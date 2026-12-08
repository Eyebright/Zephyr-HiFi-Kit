//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// webview2_windows.go hosts Microsoft's WebView2 runtime with nothing but the Go
// standard library: the loader DLL is loaded by hand, and every COM call goes
// through a vtable index read straight out of the official WebView2.idl. That
// costs a few hundred lines and buys the two things the remote actually needs —
// the server's own web console with no browser chrome, and a play cookie the page
// can use but JavaScript could never write (it is HttpOnly).
//
// The vtable indices below are declaration order plus the three IUnknown slots.
// They were verified against this machine's runtime by navigating, resizing and
// injecting a cookie end to end; put_Bounds in particular must be given a
// *pointer* to the RECT, the by-value packing the C++ header implies crashes
// inside Edge.

var (
	ole32 = syscall.NewLazyDLL("ole32.dll")

	procCoInitializeEx = ole32.NewProc("CoInitializeEx")
	procCoTaskMemFree  = ole32.NewProc("CoTaskMemFree")

	procLoadLibraryExW = kernel32.NewProc("LoadLibraryExW")
	procGetProcAddress = kernel32.NewProc("GetProcAddress")
)

const (
	coinitApartmentThreaded = 2
	loadWithAlteredSearch   = 0x00000008
)

// vtable slots, grouped by interface.
const (
	envCreateController = 3

	ctrlPutIsVisible = 4
	ctrlGetBounds    = 5
	ctrlPutBounds    = 6
	ctrlClose        = 24
	ctrlGetWebView   = 25

	wvGetSettings    = 3
	wvGetSource      = 4
	wvNavigate       = 5
	wvReload         = 31
	wvDocumentTitle  = 48
	wv2CookieManager = 66 // ICoreWebView2_2::get_CookieManager

	setPutStatusBar = 10

	ckCreate    = 3
	ckAddUpdate = 6

	ckPutHttpOnly = 11
	ckPutSameSite = 13
	ckPutSecure   = 15

	sameSiteStrict = 1
)

// --- minimal COM -------------------------------------------------------------

type comHandler struct {
	vtbl  uintptr
	slots [4]uintptr
}

// keep holds every callback object for the process lifetime. Release is a no-op
// by design: Go cannot safely free memory a COM object may still call into, and
// the count is a handful per window.
var keep []*comHandler

func comQueryInterface(this, iid, obj uintptr) uintptr {
	*(*uintptr)(unsafe.Pointer(obj)) = this
	return 0
}

func comAddRef(this uintptr) uintptr  { return 1 }
func comRelease(this uintptr) uintptr { return 0 }

func newHandler(invoke uintptr) *comHandler {
	h := &comHandler{}
	h.slots[0] = uintptr(syscall.NewCallback(comQueryInterface))
	h.slots[1] = uintptr(syscall.NewCallback(comAddRef))
	h.slots[2] = uintptr(syscall.NewCallback(comRelease))
	h.slots[3] = invoke
	h.vtbl = uintptr(unsafe.Pointer(&h.slots[0]))
	keep = append(keep, h)
	return h
}

// comCall invokes vtable slot index on obj. SyscallN passes as many arguments as
// asked for; the tail is zero-padded because a callee may still read the shadow
// space of slots it does not use.
func comCall(obj uintptr, index int, args ...uintptr) uintptr {
	vt := *(*uintptr)(unsafe.Pointer(obj))
	fp := *(*uintptr)(unsafe.Pointer(vt + uintptr(index)*unsafe.Sizeof(uintptr(0))))
	full := append([]uintptr{obj}, args...)
	for len(full) < 6 {
		full = append(full, 0)
	}
	r, _, _ := syscall.SyscallN(fp, full...)
	return r
}

// comGet calls a getter that returns its object through the last out pointer.
func comGet(obj uintptr, index int) uintptr {
	var p uintptr
	if comCall(obj, index, uintptr(unsafe.Pointer(&p))) != 0 {
		return 0
	}
	return p
}

// comString reads an LPWSTR property and returns it to COM's allocator.
func comString(obj uintptr, index int) string {
	p := comGet(obj, index)
	if p == 0 {
		return ""
	}
	defer procCoTaskMemFree.Call(p)
	return utf16At(unsafe.Pointer(p))
}

func iidWebView2_2() syscall.GUID {
	return syscall.GUID{Data1: 0x9E8F0CF8, Data2: 0xE670, Data3: 0x4B5E,
		Data4: [8]byte{0xB2, 0xBC, 0x73, 0xE0, 0x61, 0xE3, 0x18, 0x4C}}
}

// --- runtime and loader discovery --------------------------------------------

// browserRuntimeVersion sorts installed WebView2 runtimes newest first; the
// loader does the same thing through the registry, so this exists only to tell a
// missing runtime apart from a missing loader DLL in the error message.
func browserRuntimeDir() (string, error) {
	roots := []string{
		`C:\Program Files (x86)\Microsoft\EdgeWebView\Application`,
		`C:\Program Files\Microsoft\EdgeWebView\Application`,
	}
	var vers []string
	for _, root := range roots {
		ents, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, e := range ents {
			if e.IsDir() {
				vers = append(vers, filepath.Join(root, e.Name()))
			}
		}
	}
	sort.Slice(vers, func(i, j int) bool {
		a, b := parseVersion(filepath.Base(vers[i])), parseVersion(filepath.Base(vers[j]))
		for k := 0; k < 4; k++ {
			if a[k] != b[k] {
				return a[k] > b[k]
			}
		}
		return filepath.Base(vers[i]) > filepath.Base(vers[j])
	})
	arch := "x64"
	switch runtime.GOARCH {
	case "arm64":
		arch = "arm64"
	case "386":
		arch = "x86"
	}
	for _, v := range vers {
		if _, err := os.Stat(filepath.Join(v, "EBWebView", arch, "EmbeddedBrowserWebView.dll")); err != nil {
			continue
		}
		if _, err := os.Stat(filepath.Join(v, "msedgewebview2.exe")); err != nil {
			continue
		}
		return v, nil
	}
	return "", errors.New("未找到 WebView2 Runtime")
}

func parseVersion(s string) [4]int {
	var out [4]int
	idx, part := 0, 0
	for i := 0; i < len(s) && idx < 4; i++ {
		c := s[i]
		switch {
		case c >= '0' && c <= '9':
			part = part*10 + int(c-'0')
		case c == '.':
			out[idx] = part
			idx++
			part = 0
		}
	}
	if idx < 4 {
		out[idx] = part
	}
	return out
}

// loaderProc resolves CreateCoreWebView2EnvironmentWithOptions. The official
// loader DLL is what exports it — the runtime's own EmbeddedBrowserWebView.dll
// only exposes an internal, undocumented entry point — so the shipped folder
// carries WebView2Loader.dll next to the exe.
func loaderProc() (uintptr, error) {
	var last error
	for _, cand := range loaderCandidates() {
		if _, err := os.Stat(cand); err != nil {
			// The usual case is a copied exe without its DLL, which reads much
			// better as a sentence than as a CreateFile error.
			last = errors.New("没有找到 WebView2Loader.dll")
			continue
		}
		p, _, e := procLoadLibraryExW.Call(uintptr(unsafe.Pointer(must16(cand))), 0, loadWithAlteredSearch)
		if p == 0 {
			last = fmt.Errorf("加载 %s 失败: %w", filepath.Base(cand), e)
			continue
		}
		// GetProcAddress takes an ANSI name, not UTF-16.
		name := append([]byte("CreateCoreWebView2EnvironmentWithOptions"), 0)
		fn, _, _ := procGetProcAddress.Call(p, uintptr(unsafe.Pointer(&name[0])))
		runtime.KeepAlive(name)
		if fn == 0 {
			last = fmt.Errorf("%s 里没有 CreateCoreWebView2EnvironmentWithOptions", filepath.Base(cand))
			continue
		}
		return fn, nil
	}
	if last == nil {
		last = errors.New("缺少 WebView2Loader.dll")
	}
	return 0, last
}

func loaderCandidates() []string {
	var out []string
	if exe, err := os.Executable(); err == nil {
		out = append(out, filepath.Join(filepath.Dir(exe), "WebView2Loader.dll"))
	}
	// A dev build run as `go run` has the loader in the package directory, and a
	// user who drops the DLL into the remote's folder gets the same benefit.
	if abs, err := filepath.Abs("WebView2Loader.dll"); err == nil {
		out = append(out, abs)
	}
	out = append(out, "WebView2Loader.dll") // let the system search PATH
	return out
}

// webView2Readiness is the honest answer to "can we embed?", phrased so the shell
// can show it and offer the browser fallback instead of failing with a blank
// window.
func webView2Readiness() error {
	if _, err := loaderProc(); err != nil {
		return fmt.Errorf("内嵌浏览器不可用: %w", err)
	}
	if _, err := browserRuntimeDir(); err != nil {
		return errors.New("本机没有 WebView2 Runtime。Windows 10/11 通常已随 Edge 预装；" +
			"可在服务端页面右上角用系统浏览器打开，或安装 Microsoft Edge WebView2 Runtime 后重试")
	}
	return nil
}

// userDataDir keeps the console's own preferences (theme, sidebar state) across
// launches without touching the server.
func userDataDir() string {
	base := strings.TrimSpace(os.Getenv("LOCALAPPDATA"))
	if base == "" {
		if d, err := os.UserConfigDir(); err == nil {
			base = d
		} else {
			base = os.TempDir()
		}
	}
	return filepath.Join(base, "zephyr-remote", "webview2")
}

// --- the hosted page ---------------------------------------------------------

type wvCookie struct {
	Name, Value, Domain, Path string
	Secure                    bool
}

// webShell is one embedded window's worth of WebView2 state. Creation is
// asynchronous: the environment callback runs on the UI thread's message loop, so
// every method here is safe to call before ready and simply defers the work.
type webShell struct {
	hwnd syscall.Handle

	mu         sync.Mutex
	controller uintptr
	core       uintptr
	cookies    uintptr
	ready      bool
	fail       error

	wantURL    string
	wantCookie []wvCookie
	readyHook  func(*webShell)
}

// activeShell is the single in-flight webview. WebView2 delivers its completion
// callbacks to free functions, and the remote shows one embedded window at a
// time, so a package variable is the cheapest way to route them back.
var activeShell *webShell

// initCOM must run once per UI thread before any environment is created; a
// WebView2 controller attached to a thread that never called CoInitializeEx
// produces a null vtable on the first property access.
func initCOM() error {
	r, _, _ := procCoInitializeEx.Call(0, coinitApartmentThreaded)
	// S_OK (0) and S_FALSE (1) both mean "apartment is usable"; only the failure
	// codes matter, and RPC_E_CHANGED_MODE means something else already chose MTA.
	if r != 0 && r != 1 {
		return fmt.Errorf("CoInitializeEx 失败: %#x", r)
	}
	return nil
}

// startWebView asks for an environment. parent must already exist and its message
// loop must be running, otherwise the completion handler never fires.
func startWebView(parent syscall.Handle) *webShell {
	w := &webShell{hwnd: parent}
	activeShell = w
	if err := webView2Readiness(); err != nil {
		w.markFail(err)
		postTo(parent, wmApp, 2, 0)
		return w
	}
	if err := initCOM(); err != nil {
		w.markFail(err)
		postTo(parent, wmApp, 2, 0)
		return w
	}
	fn, err := loaderProc()
	if err != nil {
		w.markFail(err)
		postTo(parent, wmApp, 2, 0)
		return w
	}
	if err := os.MkdirAll(userDataDir(), 0700); err != nil {
		w.markFail(fmt.Errorf("无法创建缓存目录: %w", err))
		postTo(parent, wmApp, 2, 0)
		return w
	}
	udp := must16(userDataDir())
	h := newHandler(syscall.NewCallback(envInvoke))
	r, _, _ := syscall.SyscallN(fn, 0, uintptr(unsafe.Pointer(udp)), 0, uintptr(unsafe.Pointer(h)))
	runtime.KeepAlive(udp)
	if r != 0 {
		w.markFail(fmt.Errorf("CreateCoreWebView2EnvironmentWithOptions 返回 %#x", r))
		postTo(parent, wmApp, 2, 0)
	}
	return w
}

func postTo(h syscall.Handle, m uint32, wp, lp uintptr) {
	procPostMessageW.Call(uintptr(h), uintptr(m), wp, lp)
}

func envInvoke(this, hr, env uintptr) uintptr {
	w := activeShell
	if w == nil {
		return 0
	}
	if hr != 0 || env == 0 {
		w.markFail(fmt.Errorf("WebView2 环境创建失败: %#x", hr))
		postTo(w.hwnd, wmApp, 2, 0)
		return 0
	}
	h := newHandler(syscall.NewCallback(ctrlInvoke))
	if r := comCall(env, envCreateController, uintptr(w.hwnd), uintptr(unsafe.Pointer(h))); r != 0 {
		w.markFail(fmt.Errorf("CreateCoreWebView2Controller 返回 %#x", r))
		postTo(w.hwnd, wmApp, 2, 0)
	}
	return 0
}

func ctrlInvoke(this, hr, ctrl uintptr) uintptr {
	w := activeShell
	if w == nil {
		return 0
	}
	if hr != 0 || ctrl == 0 {
		w.markFail(fmt.Errorf("WebView2 控制器创建失败: %#x", hr))
		postTo(w.hwnd, wmApp, 2, 0)
		return 0
	}
	// The callback hands us an unretained reference: without our own AddRef the
	// controller dies when the environment releases it and the next call walks off
	// a freed vtable.
	comCall(ctrl, 1)
	core := comGet(ctrl, ctrlGetWebView)
	if core == 0 {
		w.markFail(errors.New("无法取得 CoreWebView2"))
		postTo(w.hwnd, wmApp, 2, 0)
		return 0
	}
	var cookies uintptr
	if wv2 := comQueryInterfaceOrNil(core, iidWebView2_2()); wv2 != 0 {
		cookies = comGet(wv2, wv2CookieManager)
	}
	w.mu.Lock()
	w.controller, w.core, w.cookies, w.ready = ctrl, core, cookies, true
	cookie := w.wantCookie
	w.mu.Unlock()
	for _, c := range cookie {
		if err := w.addCookie(c); err != nil {
			w.markFail(fmt.Errorf("注入播放凭据失败: %w", err))
			break
		}
	}
	// Everything that touches the layout happens in the window procedure, not here:
	// the runtime is mid-callback and resizing from inside it re-enters Edge.
	postTo(w.hwnd, wmApp, 1, 0)
	return 0
}

func comQueryInterfaceOrNil(obj uintptr, iid syscall.GUID) uintptr {
	var p uintptr
	if comCall(obj, 0, uintptr(unsafe.Pointer(&iid)), uintptr(unsafe.Pointer(&p))) != 0 {
		return 0
	}
	return p
}

func (w *webShell) markFail(err error) {
	w.mu.Lock()
	if w.fail == nil {
		w.fail = err
	}
	w.mu.Unlock()
}

func (w *webShell) Failure() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.fail
}

func (w *webShell) Ready() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.ready
}

// OnReady runs once the page object exists, on the UI thread.
func (w *webShell) OnReady(fn func(*webShell)) {
	w.mu.Lock()
	ready := w.ready
	w.readyHook = fn
	w.mu.Unlock()
	if ready {
		fn(w)
	}
}

// Navigate loads url, or remembers it when the runtime is still starting.
func (w *webShell) Navigate(url string) {
	w.mu.Lock()
	w.wantURL = url
	core := w.core
	w.mu.Unlock()
	if core != 0 {
		w.doNavigate(url)
	}
}

func (w *webShell) doNavigate(url string) {
	if url == "" {
		return
	}
	if r := comCall(w.core, wvNavigate, uintptr(unsafe.Pointer(must16(url)))); r != 0 {
		w.markFail(fmt.Errorf("Navigate 返回 %#x", r))
	}
}

// InjectCookie plants a play grant for the server's origin. This is the whole
// reason the remote embeds rather than launches a browser: zephyr_play_session is
// HttpOnly, so the console cannot read it from anywhere the remote controls, but
// the cookie manager can write it.
func (w *webShell) InjectCookie(c wvCookie) error {
	w.mu.Lock()
	ready := w.ready
	if !ready {
		w.wantCookie = append(w.wantCookie, c)
	}
	w.mu.Unlock()
	if !ready {
		return nil
	}
	return w.addCookie(c)
}

func (w *webShell) addCookie(c wvCookie) error {
	w.mu.Lock()
	mgr := w.cookies
	w.mu.Unlock()
	if mgr == 0 {
		return errors.New("CookieManager 不可用")
	}
	var ck uintptr
	r := comCall(mgr, ckCreate,
		uintptr(unsafe.Pointer(must16(c.Name))), uintptr(unsafe.Pointer(must16(c.Value))),
		uintptr(unsafe.Pointer(must16(c.Domain))), uintptr(unsafe.Pointer(must16(c.Path))),
		uintptr(unsafe.Pointer(&ck)))
	if r != 0 || ck == 0 {
		return fmt.Errorf("CreateCookie 返回 %#x", r)
	}
	comCall(ck, ckPutHttpOnly, 1)
	comCall(ck, ckPutSameSite, sameSiteStrict)
	if c.Secure {
		comCall(ck, ckPutSecure, 1)
	}
	if r := comCall(mgr, ckAddUpdate, ck); r != 0 {
		return fmt.Errorf("AddOrUpdateCookie 返回 %#x", r)
	}
	return nil
}

// SetBounds places the page. The rectangle is in device pixels relative to the
// parent's client area, so the caller decides where the shell's toolbar stops and
// the page starts; the pointer form is the one the runtime accepts.
func (w *webShell) SetBounds(r rect) {
	w.mu.Lock()
	ctrl := w.controller
	w.mu.Unlock()
	if ctrl == 0 {
		return
	}
	b := r
	if r := comCall(ctrl, ctrlPutBounds, uintptr(unsafe.Pointer(&b))); r != 0 {
		w.markFail(fmt.Errorf("put_Bounds 返回 %#x", r))
	}
}

func (w *webShell) Reload() {
	w.mu.Lock()
	core := w.core
	w.mu.Unlock()
	if core != 0 {
		comCall(core, wvReload)
	}
}

// Hide stops painting while the window is being torn down, which is how the shell
// avoids a white flash between "切换服务器" and the launcher.
func (w *webShell) Hide() {
	w.mu.Lock()
	ctrl := w.controller
	w.mu.Unlock()
	if ctrl != 0 {
		comCall(ctrl, ctrlPutIsVisible, 0)
	}
}

func (w *webShell) Source() string {
	w.mu.Lock()
	core := w.core
	w.mu.Unlock()
	if core == 0 {
		return ""
	}
	return comString(core, wvGetSource)
}

func (w *webShell) Title() string {
	w.mu.Lock()
	core := w.core
	w.mu.Unlock()
	if core == 0 {
		return ""
	}
	return comString(core, wvDocumentTitle)
}

// QuietChrome drops the status bar the runtime shows for hovering links; the
// toolbar already carries the address, and the status bar is the one visible seam
// between the shell and a browser.
func (w *webShell) QuietChrome() {
	w.mu.Lock()
	core := w.core
	w.mu.Unlock()
	if core == 0 {
		return
	}
	if settings := comGet(core, wvGetSettings); settings != 0 {
		comCall(settings, setPutStatusBar, 0)
	}
}

func (w *webShell) Close() {
	w.mu.Lock()
	ctrl := w.controller
	w.controller, w.core, w.cookies, w.ready = 0, 0, 0, false
	w.mu.Unlock()
	if activeShell == w {
		activeShell = nil
	}
	if ctrl != 0 {
		comCall(ctrl, ctrlClose)
	}
}

// waitUntil blocks until cond is true or the deadline passes, without touching the
// message loop. Used only by the fallback paths that need to know whether the
// runtime came up at all.
func waitUntil(cond func() bool, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return cond()
}
