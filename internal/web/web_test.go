package web

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
)

func getWith(t *testing.T, h http.Handler, path string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func get(t *testing.T, h http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestServesIndex(t *testing.T) {
	h := Handler()
	rec := get(t, h, "/")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Fatalf("content-type = %q, want text/html", ct)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "Zephyr HiFi Kit") || !strings.Contains(body, "和风HiFi音乐播放套件") || !strings.Contains(body, "/app.js") {
		t.Fatalf("index shell missing expected markers")
	}
	previous := -1
	// qrcode.js is a dependency-free vendor helper: the pairing gate and the
	// connect-info card call into it while painting, so it has to precede both.
	// 阶段 D2c 子轮二（方案 §5）：spectrum.js 已从同步链里摘掉——播放器背景板的画布
	// 引擎改由 /dist/islands.js 携带（主干的 SpectrumFx.init 惰性成 plyFxHostBind()），
	// 所以这里的依赖序只剩 realtime → api → theme → app。回潮由下方 retired 断言拦截。
	for _, script := range []string{"i18n.js", "i18n-settings.js", "qrcode.js", "realtime.js", "api.js", "theme.js", "app.js", "settings-kernel.js", "experience.js", "play-access.js", "pwa.js"} {
		marker := `<script src="/` + script + `"></script>`
		at := strings.Index(body, marker)
		if at <= previous || strings.Count(body, marker) != 1 {
			t.Fatalf("script %s missing, duplicated, or out of dependency order", script)
		}
		previous = at
	}
	// 阶段 D2c（方案 §5）：曲库浏览屏（library-browser.js）已经搬进 /dist/islands.js
	// 岛包，index.html 不再同步加载它；壳与绘制都在 zephyr-library-browser 岛里。
	if strings.Contains(body, `src="/library-browser.js"`) {
		t.Fatal("index.html must not load the retired /library-browser.js classic asset")
	}
	// 阶段 D2c（方案 §5）：收藏屏引擎（favorites.js）同样搬进 /dist/islands.js 岛包，
	// 它只画主干铺好的 #ov-favorites 与「我喜欢的」页签区域，不需要自己的 classic 脚本。
	if strings.Contains(body, `src="/favorites.js"`) {
		t.Fatal("index.html must not load the retired /favorites.js classic asset")
	}
	// 阶段 D2c 子轮二（方案 §5）：频谱画布引擎（spectrum.js）同样随 /dist/islands.js
	// 岛包携带，index.html 不再同步加载它；主干的宿主别名要等岛侧调完
	// plyFxHostBind() 才有值，落刀时机与约束由 spectrum.test.cjs 逐条钉住。
	if strings.Contains(body, `src="/spectrum.js"`) {
		t.Fatal("index.html must not load the retired /spectrum.js classic asset")
	}
	// 阶段 D2a (§6): first paint loads a single per-language dictionary chunk via
	// the inline boot writer, not the three trilingual app/features/errors files.
	for _, retired := range []string{"i18n-app.js", "i18n-features.js", "i18n-errors.js"} {
		if strings.Contains(body, `src="/`+retired+`"`) {
			t.Fatalf("index must not load the trilingual %s synchronously", retired)
		}
	}
	// 阶段 D2b (§6): the terminal workspace is a lazy bundle now. Its assets must
	// not ride the synchronous shell — app.js injects them on the first 播放设备
	// visit (manifest and load order are pinned by lazy-admin.test.cjs).
	// 阶段 D2b-2: the settings console joined the lazy set as the "admin" bundle;
	// only settings-kernel.js (above) stays eager. 阶段 D2b-2b: so did the
	// console-only remainder of the settings dictionary.
	for _, deferred := range []string{"terminal-center.js", "topology.js", "terminal-install.js", "terminal-center.css", "topology.css", "settings.js", "i18n-settings-admin.js"} {
		if strings.Contains(body, `="/`+deferred+`"`) {
			t.Fatalf("index must lazy-load %s instead of referencing it synchronously", deferred)
		}
	}
	if strings.Contains(body, "服务下发") {
		t.Fatal("index must not carry the retired delivery description")
	}
	if !strings.Contains(body, `zephyr-ui-language`) || !strings.Contains(body, `="/i18n/' + locale + '.js">`) {
		t.Fatal("index must carry the single-language boot loader for /i18n/<locale>.js")
	}
	// F2: the endpoint config is inlined into the shell; the offline precache can
	// no longer miss an external /server-config.js request on cold start.
	if strings.Contains(body, `src="/server-config.js"`) || strings.Count(body, `globalThis.ZEPHYR_CONFIG = { serverBase: "" };`) != 1 {
		t.Fatal("index must inline ZEPHYR_CONFIG instead of loading /server-config.js")
	}
}

func TestIndexShellCarriesCurrentLanguage(t *testing.T) {
	language := "zh-TW"
	h := Handler(func() string { return language })
	rec := get(t, h, "/")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `<html lang="zh-TW">`) {
		t.Fatal("index shell must render the configured language")
	}
	etagTW := rec.Header().Get("ETag")
	language = "en"
	rec = get(t, h, "/")
	if !strings.Contains(rec.Body.String(), `<html lang="en">`) {
		t.Fatal("index shell must follow language changes")
	}
	if rec.Header().Get("ETag") == etagTW {
		t.Fatal("language shells must not share an ETag")
	}
	language = "zh-TW"
	rec = getWith(t, h, "/", map[string]string{"If-None-Match": etagTW})
	if rec.Code != http.StatusNotModified {
		t.Fatalf("status = %d, want 304 for the matching language shell", rec.Code)
	}
}

func TestIndexHasGlobalPlayerBarRoot(t *testing.T) {
	body := get(t, Handler(), "/").Body.String()
	for _, id := range []string{"view", "player-bar-root"} {
		if count := strings.Count(body, `id="`+id+`"`); count != 1 {
			t.Fatalf("index has %d %s roots, want exactly one", count, id)
		}
	}
	// Replacing the view must not remove playback controls.
	siblings := regexp.MustCompile(`<main\b[^>]*\bid="view"[^>]*>\s*</main>\s*<div\b[^>]*\bid="player-bar-root"[^>]*>\s*</div>`)
	if !siblings.MatchString(body) {
		t.Fatal("player-bar-root must be outside and immediately beside the empty view root")
	}
	if strings.Contains(body, `id="player-bar"`) || strings.Contains(body, `/player-bar.js`) || strings.Contains(body, `/player-bar.css`) {
		t.Fatal("index must mount one player via the existing app assets, not duplicate its shell or add an asset")
	}
}

func TestIndexMountsPairingGate(t *testing.T) {
	body := get(t, Handler(), "/").Body.String()
	if count := strings.Count(body, `id="pair-gate-root"`); count != 1 {
		t.Fatalf("index has %d pairing gate roots, want exactly one", count)
	}
	if !strings.Contains(body, `<script src="/play-access.js"></script>`) || !strings.Contains(body, `<link rel="stylesheet" href="/play-access.css">`) {
		t.Fatal("index must load the playback access tier assets")
	}
}

func TestServesAssets(t *testing.T) {
	h := Handler()
	// A7: the asset list is derived from what index.html actually references
	// instead of a hand-maintained copy that drifts every time the shell gains
	// or drops a file. The floor plus the core-membership checks keep the
	// extraction from becoming vacuous if references disappear by accident.
	body := get(t, h, "/").Body.String()
	seen := map[string]bool{}
	for _, re := range []*regexp.Regexp{
		regexp.MustCompile(`<link rel="stylesheet" href="(/[^"?]+)(?:\?[^"]*)?"`),
		regexp.MustCompile(`<script src="(/[^"?]+)(?:\?[^"]*)?"`),
	} {
		for _, m := range re.FindAllStringSubmatch(body, -1) {
			seen[m[1]] = true
		}
	}
	for _, core := range []string{"/style.css", "/app.js", "/i18n.js", "/dist/islands.js", "/dist/islands.css", "/experience.js", "/controller.css"} {
		if !seen[core] {
			t.Fatalf("index.html no longer references %s", core)
		}
	}
	if !strings.Contains(body, `href="/manifest.webmanifest"`) {
		t.Fatal("index.html no longer references /manifest.webmanifest")
	}
	// manifest is not a css/js asset; serve-ability of it is covered elsewhere.
	paths := make([]string, 0, len(seen))
	for p := range seen {
		if strings.HasSuffix(p, ".css") || strings.HasSuffix(p, ".js") {
			paths = append(paths, p)
		}
	}
	if len(paths) < 20 {
		t.Fatalf("index references only %d css/js assets, want the full shell set", len(paths))
	}
	// 阶段 D2a: the per-language chunks are referenced only from the inline boot
	// writer (whose string hides them from these regexes on purpose), so check
	// their serve-ability explicitly here.
	// 阶段 D2b: same for the lazy terminal bundle — the shell no longer references
	// the files, but the served assets must stay intact for the loader.
	paths = append(paths, "/i18n/zh-CN.js", "/i18n/zh-TW.js", "/i18n/en.js",
		"/terminal-center.css", "/terminal-center.js", "/topology.css", "/topology.js", "/terminal-install.js", "/settings.js", "/i18n-settings-admin.js")
	sort.Strings(paths)
	for _, p := range paths {
		rec := get(t, h, p)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d, want 200", p, rec.Code)
		}
		if rec.Body.Len() == 0 {
			t.Fatalf("%s empty body", p)
		}
		ct := rec.Header().Get("Content-Type")
		if (strings.HasSuffix(p, ".css") && !strings.Contains(ct, "text/css")) ||
			(strings.HasSuffix(p, ".js") && !strings.Contains(ct, "javascript")) {
			t.Fatalf("%s content-type = %q, expected asset rather than SPA fallback", p, ct)
		}
	}
	css := get(t, h, "/style.css")
	if !strings.Contains(css.Header().Get("Content-Type"), "text/css") {
		t.Fatalf("css content-type = %q", css.Header().Get("Content-Type"))
	}
	js := get(t, h, "/app.js")
	if !strings.Contains(js.Body.String(), "/api/v1") {
		t.Fatalf("app.js missing real API wiring")
	}
}

func TestConsoleSharesTheWebsiteBrandIcon(t *testing.T) {
	h := Handler()
	body := get(t, h, "/").Body.String()
	for _, want := range []string{
		`<link rel="icon" href="/favicon.svg" type="image/svg+xml">`,
		`<link rel="icon" href="/favicon.ico" sizes="any">`,
		`<link rel="apple-touch-icon" href="/apple-touch-icon.png">`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("index head missing %s", want)
		}
	}
	if strings.Contains(body, "data:image/svg+xml,%3Csvg") {
		t.Fatal("the console must reference the brand icon files instead of an inline copy")
	}
	for _, p := range []string{"/favicon.svg", "/favicon.ico", "/apple-touch-icon.png"} {
		rec := get(t, h, p)
		if rec.Code != http.StatusOK || rec.Body.Len() == 0 {
			t.Fatalf("%s status = %d length = %d", p, rec.Code, rec.Body.Len())
		}
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "image/") {
			t.Fatalf("%s content-type = %q, want an image rather than the SPA shell", p, ct)
		}
	}
	svg := get(t, h, "/favicon.svg").Body.String()
	if !strings.Contains(svg, "url(#brandg)") {
		t.Fatal("the served favicon must be the gradient gold mark")
	}
	shared, err := os.ReadFile("../../docs/favicon.svg")
	if err != nil {
		t.Skip("website brand icon not available")
	}
	if string(shared) != svg {
		t.Fatal("the console icon has drifted from the website favicon")
	}
}

func TestConsoleResourcesRevalidateAfterUpgrade(t *testing.T) {
	h := Handler()
	// The shell is the release pointer and must always revalidate.
	for _, path := range []string{"/", "/some/deep/link"} {
		if got := get(t, h, path).Header().Get("Cache-Control"); got != "no-cache" {
			t.Fatalf("%s cache-control = %q", path, got)
		}
	}
	// Named assets carry a content-hash ETag, so a short freshness window
	// costs at most the TTL after an upgrade and spares the 15s polls a
	// revalidation storm (they must still answer 304 after the TTL).
	for _, path := range []string{"/app.js", "/i18n.js", "/i18n-app.js"} {
		if got := get(t, h, path).Header().Get("Cache-Control"); got != "public, max-age=300" {
			t.Fatalf("%s cache-control = %q", path, got)
		}
	}
}

func TestUnknownPathFallsBackToShell(t *testing.T) {
	h := Handler()
	rec := get(t, h, "/some/deep/link")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (SPA fallback)", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "Zephyr HiFi Kit") {
		t.Fatalf("fallback did not serve index shell")
	}
}

func TestAssetETagReturnsNotModified(t *testing.T) {
	h := Handler()
	req := httptest.NewRequest(http.MethodGet, "/app.js", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	tag := rec.Header().Get("ETag")
	if tag == "" {
		t.Fatal("missing ETag")
	}
	req = httptest.NewRequest(http.MethodGet, "/app.js", nil)
	req.Header.Set("If-None-Match", tag)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotModified {
		t.Fatalf("revalidation status = %d", rec.Code)
	}
}

func TestControllerAssets(t *testing.T) {
	h := Handler()
	for _, asset := range []struct{ path, mime string }{
		{"/manifest.webmanifest", "application/manifest+json"},
		{"/favicon.svg", "image/svg+xml"},
		{"/sw.js", "javascript"},
		{"/pwa.js", "javascript"},
		{"/dist/islands.js", "javascript"}, // 阶段 D3：手机底栏随岛包出屏，不再有 /controller.js
		{"/dist/island-player.js", "javascript"}, // 阶段 island-player 切块：播放器引擎第二岛，仅经 islands.js 动态导入出网
		{"/dist/island-favorites.js", "javascript"}, // favorites 推广轮：收藏引擎第三岛，同款动态导入
		{"/dist/island-library.js", "javascript"},  // library 推广轮：曲库引擎+壳第四岛，首次进曲库视图才抓
		{"/controller.css", "text/css"},
	} {
		rec := get(t, h, asset.path)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), asset.mime) {
			t.Fatalf("%s: status %d, type %s", asset.path, rec.Code, rec.Header().Get("Content-Type"))
		}
		// Assets revalidate within the short max-age window via their ETag;
		// the SPA shell itself (no-cache) is checked separately.
		if got := rec.Header().Get("Cache-Control"); got != "public, max-age=300" && got != "no-cache" {
			t.Fatalf("%s cache-control = %q", asset.path, got)
		}
		if rec.Header().Get("ETag") == "" {
			t.Fatalf("%s must carry an ETag for upgrade revalidation", asset.path)
		}
	}
	body := get(t, h, "/").Body.String()
	for _, marker := range []string{`rel="manifest"`, `id="controller-nav"`, `id="controller-offline"`, `id="controller-install-hint"`} {
		if !strings.Contains(body, marker) {
			t.Fatalf("controller shell missing %s", marker)
		}
	}
	// 阶段 D3：底栏内容由 zephyr-controller-nav 岛渲染，外层 nav 是它的宿主接缝。
	// 空壳标签必须在首屏 HTML 里就出现，否则岛无从挂载，底栏会是空白。
	for _, marker := range []string{`<nav id="controller-nav"`, `<zephyr-controller-nav></zephyr-controller-nav></nav>`} {
		if !strings.Contains(body, marker) {
			t.Fatalf("controller nav must stay the island mount seam, missing %s", marker)
		}
	}
}

func TestConsoleSecurityHeaders(t *testing.T) {
	h := Handler()
	for _, path := range []string{"/", "/app.js", "/no-shell-route"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
			t.Fatalf("%s nosniff: %q", path, got)
		}
		if got := rec.Header().Get("X-Frame-Options"); got != "DENY" {
			t.Fatalf("%s frame options: %q", path, got)
		}
		if got := rec.Header().Get("Content-Security-Policy"); got != "frame-ancestors 'none'" {
			t.Fatalf("%s csp: %q", path, got)
		}
	}
}

// TestGzipKeepsContentETag pins the deployment contract: the compression
// layer may add Content-Encoding and Vary, but the ETag must stay the raw
// blob's sha256 short hash (ops verifies releases by comparing it), a plain
// client must get the identical bytes, and a revalidation with If-None-Match
// must still answer 304 through the gzip wrapper.
func TestGzipKeepsContentETag(t *testing.T) {
	plain := Gzip(Handler())
	rec := getWith(t, Handler(), "/app.js", nil)
	wantTag := rec.Header().Get("ETag")
	wantBody := rec.Body.Bytes()
	if wantTag == "" {
		t.Fatal("baseline ETag missing")
	}
	// Client that announces gzip: encoded body, same ETag, Vary present.
	gz := getWith(t, plain, "/app.js", map[string]string{"Accept-Encoding": "gzip"})
	if gz.Code != http.StatusOK {
		t.Fatalf("gzip status = %d", gz.Code)
	}
	if got := gz.Header().Get("Content-Encoding"); got != "gzip" {
		t.Fatalf("content-encoding = %q, want gzip", got)
	}
	if got := gz.Header().Get("ETag"); got != wantTag {
		t.Fatalf("gzipped ETag = %q, want the raw blob hash %q", got, wantTag)
	}
	if got := gz.Header().Get("Vary"); !strings.Contains(got, "Accept-Encoding") {
		t.Fatalf("vary = %q, must include Accept-Encoding", got)
	}
	if gz.Header().Get("Content-Length") != "" {
		t.Fatal("gzipped response must not advertise the uncompressed Content-Length")
	}
	zr, err := gzip.NewReader(bytes.NewReader(gz.Body.Bytes()))
	if err != nil {
		t.Fatalf("body is not valid gzip: %v", err)
	}
	out, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("gzip read: %v", err)
	}
	if !bytes.Equal(out, wantBody) {
		t.Fatal("decompressed body differs from the raw asset")
	}
	// Client without gzip support: same ETag, plain bytes, still Vary.
	id := getWith(t, plain, "/app.js", nil)
	if id.Code != http.StatusOK || id.Header().Get("Content-Encoding") != "" {
		t.Fatalf("plain client got status %d, encoding %q", id.Code, id.Header().Get("Content-Encoding"))
	}
	if id.Header().Get("ETag") != wantTag {
		t.Fatalf("plain ETag = %q, want %q", id.Header().Get("ETag"), wantTag)
	}
	if !bytes.Equal(id.Body.Bytes(), wantBody) {
		t.Fatal("plain client body differs from the raw asset")
	}
	// Conditional revalidation stays a 304 through the wrapper.
	nm := getWith(t, plain, "/app.js", map[string]string{"Accept-Encoding": "gzip", "If-None-Match": wantTag})
	if nm.Code != http.StatusNotModified {
		t.Fatalf("revalidation status = %d, want 304", nm.Code)
	}
	// Range reads (covers) must never be compressed.
	rng := getWith(t, plain, "/favicon.svg", map[string]string{"Accept-Encoding": "gzip", "Range": "bytes=0-8"})
	if rng.Code != http.StatusPartialContent {
		t.Fatalf("range status = %d, want 206", rng.Code)
	}
	if rng.Header().Get("Content-Encoding") != "" {
		t.Fatal("range response must not be compressed")
	}
}

// TestAssetGzipCacheKeepsETagContract pins the precompressed asset path: a
// gzip client gets the cached encoding straight from Handler(), the ETag is
// still the raw blob hash, gunzip reproduces the plain body byte-for-byte,
// and repeated (even concurrent) hits never drift or double-encode.
func TestAssetGzipCacheKeepsETagContract(t *testing.T) {
	h := Handler()
	plain := getWith(t, h, "/app.js", nil)
	wantTag := plain.Header().Get("ETag")
	wantBody := plain.Body.Bytes()
	first := getWith(t, h, "/app.js", map[string]string{"Accept-Encoding": "gzip"})
	if first.Header().Get("Content-Encoding") != "gzip" {
		t.Fatal("gzip client not served the precompressed asset")
	}
	if got := first.Header().Get("ETag"); got != wantTag {
		t.Fatalf("cached ETag = %q, want the raw blob hash %q", got, wantTag)
	}
	if got := first.Header().Get("Vary"); !strings.Contains(got, "Accept-Encoding") {
		t.Fatalf("vary = %q", got)
	}
	if got := first.Header().Get("Content-Type"); got != plain.Header().Get("Content-Type") {
		t.Fatalf("cached content-type = %q, want the raw path type %q", got, plain.Header().Get("Content-Type"))
	}
	if got := gunzipBytes(t, first.Body.Bytes()); !bytes.Equal(got, wantBody) {
		t.Fatal("precompressed body differs from the raw asset")
	}
	second := getWith(t, h, "/app.js", map[string]string{"Accept-Encoding": "gzip"})
	if !bytes.Equal(second.Body.Bytes(), first.Body.Bytes()) {
		t.Fatal("cache hit must be byte-stable across requests")
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec := getWith(t, Gzip(h), "/app.js", map[string]string{"Accept-Encoding": "gzip"})
			if rec.Header().Get("Content-Encoding") != "gzip" {
				t.Error("concurrent gzip client lost the encoding")
			}
			if !bytes.Equal(gunzipBytes(t, rec.Body.Bytes()), wantBody) {
				t.Error("concurrent body mismatch")
			}
		}()
	}
	wg.Wait()
	// Range reads stay on the raw ServeContent path even for cached assets.
	rng := getWith(t, h, "/app.js", map[string]string{"Accept-Encoding": "gzip", "Range": "bytes=0-9"})
	if rng.Code != http.StatusPartialContent || rng.Header().Get("Content-Encoding") != "" {
		t.Fatalf("range through cache: status %d encoding %q", rng.Code, rng.Header().Get("Content-Encoding"))
	}
	// Binary assets never enter the cache whitelist.
	icon := getWith(t, h, "/pwa-icon-192.png", map[string]string{"Accept-Encoding": "gzip"})
	if icon.Header().Get("Content-Encoding") != "" {
		t.Fatal("binary asset must not be precompressed")
	}
	// The wrapper must not double-encode the precompressed body.
	under := getWith(t, Gzip(h), "/app.js", map[string]string{"Accept-Encoding": "gzip"})
	if !bytes.Equal(gunzipBytes(t, under.Body.Bytes()), wantBody) {
		t.Fatal("Gzip over a precompressed asset corrupted the stream")
	}
	if n := strings.Count(under.Header().Get("Vary"), "Accept-Encoding"); n != 1 {
		t.Fatalf("vary = %q, Accept-Encoding must appear once", under.Header().Get("Vary"))
	}
}

func gunzipBytes(t *testing.T, raw []byte) []byte {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	out, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("gunzip: %v", err)
	}
	return out
}
