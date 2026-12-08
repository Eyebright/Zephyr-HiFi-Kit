package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"hifihub/server/internal/library"
	"hifihub/server/internal/remotestream"
	"hifihub/server/internal/webdav"
	"hifihub/server/internal/zatserver"
)

// TestRemoteErrorCodesAreTranslated covers the codes that remoteErrorStatus produces from
// constants rather than as call arguments, which is exactly the shape the AST scan in
// api_errors_test.go cannot see. Every bucket in the WebDAV taxonomy must arrive here.
func TestRemoteErrorCodesAreTranslated(t *testing.T) {
	dict := loadErrorDictionary(t)
	cases := []struct {
		name string
		err  error
	}{
		{"invalid url", &webdav.Error{Kind: webdav.KindInvalidURL}},
		{"tls config", &webdav.Error{Kind: webdav.KindTLSConfig}},
		{"auth", &webdav.Error{Kind: webdav.KindAuth}},
		{"not found", &webdav.Error{Kind: webdav.KindNotFound}},
		{"forbidden", &webdav.Error{Kind: webdav.KindForbidden}},
		{"path escape", &webdav.Error{Kind: webdav.KindPathEscape}},
		{"listing too large", &webdav.Error{Kind: webdav.KindListingTooLarge}},
		{"range unsupported", &webdav.Error{Kind: webdav.KindRangeUnsupported}},
		{"malformed", &webdav.Error{Kind: webdav.KindMalformed}},
		{"tls untrusted", &webdav.Error{Kind: webdav.KindTLSUntrusted}},
		{"rate limited", &webdav.Error{Kind: webdav.KindRateLimited}},
		{"unreachable", &webdav.Error{Kind: webdav.KindUnreachable}},
		{"credential unreadable", library.ErrCredentialUnreadable},
		{"foreign error", fmt.Errorf("something else")},
	}
	seen := map[string]bool{}
	for _, tc := range cases {
		status, code := remoteErrorStatus(tc.err)
		if code == "" {
			t.Fatalf("%s: no code", tc.name)
		}
		if status < 400 {
			t.Fatalf("%s: status %d is not a failure", tc.name, status)
		}
		if !strings.HasPrefix(code, "remote_") {
			t.Fatalf("%s: code %q must be namespaced remote_", tc.name, code)
		}
		if !dict[code] {
			t.Errorf("missing three-language dictionary entry: %s (%s)", code, tc.name)
		}
		seen[code] = true
	}
	// A configuration mistake is the one input the user can fix without touching the
	// NAS, so it must be distinguishable from every networked failure.
	if status, code := remoteErrorStatus(library.RemoteConfigErrorf("请填写网盘地址")); code != remoteCodeInvalidInput || status != http.StatusBadRequest {
		t.Fatalf("config error: %d %s", status, code)
	}
	// Two buckets sharing a code would silently merge "your password is wrong" with
	// "the server is down", which is the distinction this whole layer exists for.
	if len(seen) < len(cases)-1 {
		t.Fatalf("the mapping collapses distinct buckets into one code: %v", seen)
	}
}

func loadErrorDictionary(t *testing.T) map[string]bool {
	t.Helper()
	file := filepath.Join("..", "web", "assets", "i18n-errors.js")
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	entry := regexp.MustCompile(`^\s*(\w+): (\[.*\]),?$`)
	out := map[string]bool{}
	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimRight(raw, "\r")
		parts := entry.FindStringSubmatch(line)
		if parts == nil {
			continue
		}
		var messages []string
		if err := json.Unmarshal([]byte(parts[2]), &messages); err != nil || len(messages) != 3 {
			t.Fatalf("entry %s is not three languages on one line", parts[1])
		}
		for _, text := range messages {
			if strings.TrimSpace(text) == "" {
				t.Fatalf("empty translation: %s", parts[1])
			}
		}
		out[parts[1]] = true
	}
	if len(out) < 20 {
		t.Fatalf("dictionary looks unparsed: %d entries", len(out))
	}
	return out
}

// --- the endpoints against a fake WebDAV server ---

// fakeRemote is the smallest server that exercises the real contract: OPTIONS advertises
// the DAV classes, PROPFIND answers with escaped hrefs for the folder actually being
// listed, HEAD and a ranged GET describe one track, and a request with the wrong
// credentials gets 401 before it sees anything. A folder that is not in the tree is a 404,
// which is how a mistyped path reaches the user as "网盘上没有这个文件夹".
type fakeRemote struct {
	t    *testing.T
	user string
	pass string
	// tree maps a folder path on the server to its child names; a name ending in "/"
	// is a folder. Keyed by absolute URL path so listings stay coherent at any depth.
	tree map[string][]string
	last string
}

func (f *fakeRemote) server() *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	f.t.Cleanup(srv.Close)
	return srv
}

func (f *fakeRemote) serve(w http.ResponseWriter, r *http.Request) {
	f.last = r.URL.Path
	if f.user != "" {
		gotUser, gotPass, ok := r.BasicAuth()
		if !ok || gotUser != f.user || gotPass != f.pass {
			w.Header().Set("WWW-Authenticate", `Basic realm="dav"`)
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, "<html>nope</html>")
			return
		}
	}
	switch r.Method {
	case http.MethodOptions:
		w.Header().Set("DAV", "1, 2")
		w.Header().Set("Allow", "OPTIONS, PROPFIND, GET, HEAD")
		w.Header().Set("Accept-Ranges", "bytes")
		w.WriteHeader(http.StatusOK)
		return
	case "PROPFIND":
		p := strings.TrimSuffix(r.URL.Path, "/")
		children, ok := f.tree[p]
		if !ok {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, "<html>404</html>")
			return
		}
		rows := []string{`<d:response><d:href>` + p + `/</d:href><d:propstat><d:prop>` +
			`<d:resourcetype><d:collection/></d:resourcetype></d:prop>` +
			`<d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>`}
		for _, name := range children {
			href := p + "/" + url.PathEscape(strings.TrimSuffix(name, "/"))
			if strings.HasSuffix(name, "/") {
				rows = append(rows, davDirRow(href+"/"))
				continue
			}
			rows = append(rows, davFileRow(href, "4096"))
		}
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = io.WriteString(w, xmlPackage(rows...))
		return
	case http.MethodHead:
		if !f.exists(r.URL.Path) {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Length", "4096")
		w.Header().Set("Accept-Ranges", "bytes")
		w.WriteHeader(http.StatusOK)
		return
	case http.MethodGet:
		if !f.exists(r.URL.Path) {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Header.Get("Range") != "" {
			w.Header().Set("Content-Range", "bytes 0-0/4096")
			w.Header().Set("Content-Length", "1")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write([]byte{0xff})
			return
		}
		w.Header().Set("Content-Length", "4096")
		_, _ = io.WriteString(w, strings.Repeat("0", 4096))
		return
	}
	http.NotFound(w, r)
}

// exists reports whether a file path is reachable in the tree, so HEAD and GET agree with
// PROPFIND instead of inventing files.
func (f *fakeRemote) exists(p string) bool {
	dir, name := path.Split(strings.TrimSuffix(p, "/"))
	dir = strings.TrimSuffix(dir, "/")
	for _, child := range f.tree[dir] {
		if strings.TrimSuffix(child, "/") == name {
			return true
		}
	}
	return false
}

func xmlPackage(rows ...string) string {
	return `<?xml version="1.0" encoding="utf-8"?><d:multistatus xmlns:d="DAV:">` + strings.Join(rows, "") + `</d:multistatus>`
}

func davFileRow(href, size string) string {
	return `<d:response><d:href>` + href + `</d:href><d:propstat><d:prop><d:resourcetype/>` +
		`<d:getcontentlength>` + size + `</d:getcontentlength>` +
		`<d:getlastmodified>Mon, 02 Jan 2006 15:04:05 GMT</d:getlastmodified>` +
		`</d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>`
}

func davDirRow(href string) string {
	return `<d:response><d:href>` + href + `</d:href><d:propstat><d:prop>` +
		`<d:resourcetype><d:collection/></d:resourcetype></d:prop>` +
		`<d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>`
}

func TestRemoteTestAndBrowseEndpoints(t *testing.T) {
	base := setup(t, "dev")
	fake := &fakeRemote{
		t: t, user: "king", pass: "hunter2",
		tree: map[string][]string{
			"/dav/音乐":     {"Jay/", "night.flac"},
			"/dav/音乐/Jay": {"01.flac"},
		},
	}
	root := fake.server()
	body := map[string]any{
		"kind": "webdav", "base_url": root.URL + "/dav", "remote_path": "/音乐",
		"username": "king", "password": "hunter2",
	}

	status, raw := doJSON(t, "POST", base+"/mounts/remote/test", body)
	if status != http.StatusOK {
		t.Fatalf("test connection: %d %s", status, raw)
	}
	got := mustJSON(t, raw)
	if got["ok"] != true {
		t.Fatalf("ok flag: %s", raw)
	}
	if strings.Contains(string(raw), "hunter2") {
		t.Fatalf("credential echoed in the listing: %s", raw)
	}
	entries, _ := got["entries"].([]any)
	if len(entries) != 2 {
		t.Fatalf("entries: %s", raw)
	}
	// The escaped folder name has to come back decoded, or the picker shows percent soup.
	first, _ := entries[0].(map[string]any)
	if first["path"] != "Jay" || first["is_dir"] != true {
		t.Fatalf("directory entry: %v", first)
	}
	file, _ := entries[1].(map[string]any)
	if file["name"] != "night.flac" || file["size"] != float64(4096) || file["mtime"] == nil {
		t.Fatalf("file entry lost its metadata: %v", file)
	}
	if got["range_status"] != "supported" {
		t.Fatalf("range probe: %v", got["range_status"])
	}
	dav, _ := got["dav"].([]any)
	if len(dav) == 0 || dav[0] != "1" {
		t.Fatalf("dav classes: %v", got["dav"])
	}

	// Browse descends into a subfolder of the same unsaved source.
	browseBody := map[string]any{
		"kind": "webdav", "base_url": root.URL + "/dav", "remote_path": "/音乐",
		"username": "king", "password": "hunter2", "dir": "Jay",
	}
	status, raw = doJSON(t, "POST", base+"/mounts/remote/browse", browseBody)
	if status != http.StatusOK {
		t.Fatalf("browse: %d %s", status, raw)
	}
	listing := mustJSON(t, raw)
	if listing["path"] != "Jay" {
		t.Fatalf("browse path: %s", raw)
	}
	// The picker reads an empty parent as "this is the mounted root"; Jay's parent is
	// the root, so it must be exactly that and not "/".
	if parent, ok := listing["parent"]; ok && parent != "" {
		t.Fatalf("parent of a top folder must be empty: %v", parent)
	}
	if strings.Contains(string(raw), "hunter2") {
		t.Fatalf("browse leaked the credential: %s", raw)
	}

	// Path escape is refused client-side: the library never sends ".." to a server.
	status, raw = doJSON(t, "POST", base+"/mounts/remote/browse", map[string]any{
		"kind": "webdav", "base_url": root.URL + "/dav", "remote_path": "/", "dir": "../etc",
	})
	if status != http.StatusBadRequest || !strings.Contains(string(raw), remoteCodeInvalidInput) {
		t.Fatalf("escape attempt: %d %s", status, raw)
	}
}

func TestRemoteTestFailureCodes(t *testing.T) {
	base := setup(t, "dev")
	guarded := (&fakeRemote{
		t: t, user: "king", pass: "right",
		tree: map[string][]string{"/dav": {"a.flac"}},
	}).server()

	cases := []struct {
		name       string
		body       map[string]any
		wantStatus int
		wantCode   string
	}{
		{
			name:       "wrong password",
			body:       map[string]any{"kind": "webdav", "base_url": guarded.URL + "/dav", "username": "king", "password": "wrong"},
			wantStatus: http.StatusBadRequest,
			wantCode:   remoteCodeAuth,
		},
		{
			name:       "missing folder",
			body:       map[string]any{"kind": "webdav", "base_url": guarded.URL + "/nope", "username": "king", "password": "right"},
			wantStatus: http.StatusNotFound,
			wantCode:   remoteCodeNotFound,
		},
		{
			name:       "no scheme",
			body:       map[string]any{"kind": "webdav", "base_url": "nas.local:5005/dav"},
			wantStatus: http.StatusBadRequest,
			wantCode:   remoteCodeInvalidInput,
		},
		{
			name:       "credentials in the address",
			body:       map[string]any{"kind": "webdav", "base_url": "https://king:secret@nas.local/dav"},
			wantStatus: http.StatusBadRequest,
			wantCode:   remoteCodeInvalidInput,
		},
		{
			name:       "dead host",
			body:       map[string]any{"kind": "webdav", "base_url": "http://127.0.0.1:1/dav"},
			wantStatus: http.StatusBadGateway,
			wantCode:   remoteCodeUnreachable,
		},
	}
	for _, tc := range cases {
		status, raw := doJSON(t, "POST", base+"/mounts/remote/test", tc.body)
		if status != tc.wantStatus {
			t.Errorf("%s: status %d, want %d (%s)", tc.name, status, tc.wantStatus, raw)
		}
		if !strings.Contains(string(raw), tc.wantCode) {
			t.Errorf("%s: code %q missing from %s", tc.name, tc.wantCode, raw)
		}
		for _, leak := range []string{"secret", "hunter2", "wrong"} {
			if strings.Contains(string(raw), leak) {
				t.Errorf("%s: credential %q leaked into %s", tc.name, leak, raw)
			}
		}
	}
}

func TestMountBrowseUsesStoredCredential(t *testing.T) {
	base := setup(t, "dev")
	fake := &fakeRemote{
		t: t, user: "king", pass: "stored-pass",
		tree: map[string][]string{"/dav": {"Albums/", "01.flac"}, "/dav/Albums": {"02.flac"}},
	}
	root := fake.server()
	status, raw := doJSON(t, "POST", base+"/mounts", map[string]any{
		"kind": "webdav", "base_url": root.URL + "/dav", "remote_path": "/",
		"username": "king", "password": "stored-pass", "share": "网盘",
	})
	if status != http.StatusCreated {
		t.Fatalf("add webdav source: %d %s", status, raw)
	}
	id := mustJSON(t, raw)["id"].(string)
	if strings.Contains(string(raw), "stored-pass") {
		t.Fatalf("saved source response leaked the password: %s", raw)
	}
	if mustJSON(t, raw)["has_credential"] != true {
		t.Fatalf("stored credential not reported: %s", raw)
	}
	// A saved source is browsable without resending anything secret.
	status, raw = doJSON(t, "GET", base+"/mounts/"+id+"/browse?dir=Albums", nil)
	if status != http.StatusOK {
		t.Fatalf("browse saved source: %d %s", status, raw)
	}
	got := mustJSON(t, raw)
	if got["ok"] != true {
		t.Fatalf("browse body: %s", raw)
	}
	if strings.Contains(string(raw), "stored-pass") {
		t.Fatalf("browse leaked the password: %s", raw)
	}
	// A local source is not browsable this way, and saying so must not look like a
	// network failure.
	status, raw = doJSON(t, "POST", base+"/mounts", map[string]any{"kind": "local", "path": t.TempDir()})
	if status != http.StatusCreated {
		t.Fatalf("add local source: %d %s", status, raw)
	}
	localID := mustJSON(t, raw)["id"].(string)
	status, raw = doJSON(t, "GET", base+"/mounts/"+localID+"/browse", nil)
	if status != http.StatusBadRequest || !strings.Contains(string(raw), remoteCodeInvalidInput) {
		t.Fatalf("browse a local source: %d %s", status, raw)
	}
}

func TestRemoteRoutesRequireAdmin(t *testing.T) {
	_, _, _, a := setupFullAPI(t, "dev")
	for _, tc := range []struct{ method, path string }{
		{"POST", "/mounts/remote/test"},
		{"POST", "/mounts/remote/browse"},
		{"GET", "/mounts/1/browse"},
	} {
		if code := remoteGateCall(t, a, tc.method, tc.path, "{}"); code != http.StatusUnauthorized {
			t.Fatalf("unguarded %s %s: %d", tc.method, tc.path, code)
		}
	}
}

// TestRemotePlayErrorCodesAreTranslated covers the play-side table. It shares the browse
// dictionary but not its buckets: a refusal to stream one track must arrive as a code the
// console can show ("this source cannot deliver this format"), never as a 500 that reads like
// a server bug and invites a retry that can never succeed.
func TestRemotePlayErrorCodesAreTranslated(t *testing.T) {
	dict := loadErrorDictionary(t)
	cases := []struct {
		name   string
		err    error
		code   string
		status int
	}{
		{"dsd file", fmt.Errorf("%w（album.dsf）", library.ErrRemoteDSD), remoteCodeFormatUnsupported, http.StatusBadRequest},
		{"mqa", library.RemoteMQAError, remoteCodeFormatUnsupported, http.StatusBadRequest},
		{"no decoder for it", library.RemoteCodecRefusal("wv"), remoteCodeFormatUnsupported, http.StatusBadRequest},
		{"share ignores ranges", library.ErrRemoteNoRange, remoteCodeRangeUnsupported, http.StatusBadRequest},
		{"stale row", fmt.Errorf("%w：Album/../x", library.ErrRemotePath), remoteCodePathInvalid, http.StatusConflict},
		{"cap reached", library.ErrRemoteTooMany, remoteCodeStreamLimit, http.StatusTooManyRequests},
		{"asleep nas", fmt.Errorf("%w（nas01）", library.ErrRemoteOffline), remoteCodeUnreachable, http.StatusBadGateway},
		{"rejected credential", fmt.Errorf("%w：401", library.ErrRemoteAuth), remoteCodeAuth, http.StatusBadRequest},
		{"key ring replaced", library.ErrCredentialUnreadable, remoteCodeCredentialUnreadable, http.StatusConflict},
		{"file gone upstream", fmt.Errorf("%w：album.flac", remotestream.ErrNotFound), remoteCodeNotFound, http.StatusNotFound},
		{"read failed", fmt.Errorf("%w：connection reset", library.ErrRemoteUnavailable), remoteCodeFailed, http.StatusBadGateway},
		{"ffmpeg missing", zatserver.ErrRemoteNoFFmpeg, remoteCodeFFmpegMissing, http.StatusServiceUnavailable},
		// A sentinel the table has no bucket for still gets a remote_ code rather than a bare
		// 500, because the alternative is telling the user their server is broken.
		{"unclassified remote", library.ErrNotMounted, remoteCodeFailed, http.StatusBadGateway},
	}
	for _, tc := range cases {
		status, code, ok := remotePlayError(tc.err)
		if !ok {
			t.Errorf("%s: remotePlayError claimed nothing", tc.name)
			continue
		}
		if code != tc.code || status != tc.status {
			t.Errorf("%s: (%d, %s), want (%d, %s)", tc.name, status, code, tc.status, tc.code)
		}
		if !dict[code] {
			t.Errorf("missing three-language dictionary entry: %s (%s)", code, tc.name)
		}
	}
	// The table must not swallow the transport failures it shares zatControlFail with, and a
	// local decode error must stay a local decode error.
	for _, err := range []error{nil, errors.New("disk on fire"), zatserver.ErrNotConnected,
		zatserver.ErrNoSession, zatserver.ErrAudioBackendUnavailable} {
		if _, _, ok := remotePlayError(err); ok {
			t.Errorf("%v was classified as a remote refusal", err)
		}
	}
}

// TestRemotePlayFailureEnvelope checks what a browser actually receives: the stable code, the
// library's own one-line Chinese sentence, and no credential in either.
func TestRemotePlayFailureEnvelope(t *testing.T) {
	w := httptest.NewRecorder()
	if !remoteControlFail(w, fmt.Errorf("%w：%s", library.ErrRemoteAuth, "http://king:hunter2@dav.example/share")) {
		t.Fatal("an auth refusal was not handled")
	}
	body := errorBody(t, w, http.StatusBadRequest)
	if body["code"] != remoteCodeAuth || body["message_code"] != "errors."+remoteCodeAuth {
		t.Fatalf("envelope: %v", body)
	}
	if strings.Contains(w.Body.String(), "hunter2") {
		t.Errorf("the response echoed a credential: %s", w.Body.String())
	}
	w2 := httptest.NewRecorder()
	if remoteControlFail(w2, errors.New("something local")) {
		t.Fatal("a local error must fall through to the ordinary handler")
	}
}
