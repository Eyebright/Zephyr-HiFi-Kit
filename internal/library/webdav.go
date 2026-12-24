package library

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"

	"hifihub/server/internal/webdav"
)

// The remote (WebDAV) music source. Unlike a local folder or an SMB share this one is
// not a filesystem: there is no kernel mount, no opendir, and no path another process
// can open. The row instead carries a server address, a folder inside it, a certificate
// policy and a sealed credential, and every read is an HTTP request made here.
//
// The string is stored in the database, matched in SQL and compared in the UI, so it is
// written once.
const kindWebDAV = "webdav"

const (
	// remoteProbeTimeout bounds a human-triggered check. Someone pressing "test"
	// should get an answer in a couple of seconds, while a scan over a slow uplink is
	// allowed to take far longer per listing.
	remoteProbeTimeout = 12 * time.Second
	// remoteListTimeout is the per-request deadline a mounted source uses.
	remoteListTimeout = 60 * time.Second
	// maxRemoteAddressLen and maxRemoteFolderLen keep stored configuration inside what
	// the settings page can display and the database can hold.
	maxRemoteAddressLen = 1024
	maxRemoteFolderLen  = 900
	// maxRemoteBrowseEntries caps one browse answer. A picker showing 50,000 rows is not
	// a picker, and the cap tells the user to mount a smaller folder.
	maxRemoteBrowseEntries = 2000
)

// Range probe outcomes reported to the settings page. Kept as strings rather than a
// bool because "we could not tell" and "it does not work" lead to different advice.
const (
	rangeSupported   = "supported"
	rangeUnsupported = "unsupported"
	rangeUnknown     = "unknown"
)

// remoteTLSModes is the closed set the certificate policy may take. Anything else is
// refused at save time: an unknown mode must never fall through to "insecure" because a
// client sent a typo.
var remoteTLSModes = map[string]bool{webdav.TLSVerify: true, webdav.TLSPin: true, webdav.TLSInsecure: true}

// RemoteBrowseEntry is one folder or file inside a remote source, as the settings page's folder
// picker needs it. Distinct from the internal RemoteEntry the scan pipeline uses: this one
// carries JSON tags and unix-second mtime for the API response.
type RemoteBrowseEntry struct {
	Path  string `json:"path"`
	Name  string `json:"name"`
	IsDir bool   `json:"is_dir"`
	Size  int64  `json:"size,omitempty"`
	// MTime is seconds since the epoch, or 0 when the server omitted getlastmodified.
	// The picker shows "—" rather than a 1970 date, because an epoch default makes
	// every file look older than the library.
	MTime int64 `json:"mtime,omitempty"`
}

// RemoteListing is one browse answer. Path is the folder that was listed, relative to the
// mounted folder ("" is the mounted folder itself), so the UI can show where it is
// without reassembling a breadcrumb from names.
//
// Parent is the listed folder's parent in the same coordinates, and is "" at the mounted
// root: that empty string is the picker's only signal that it cannot go up any further, so
// it must not be normalised to "/".
//
// Dav and RangeStatus are filled by the connection test only. They describe what the
// server advertised, which is what decides whether the folder is worth indexing at all: a
// gateway that ignores Range cannot stream a FLAC.
type RemoteListing struct {
	Path      string        `json:"path"`
	Parent    string        `json:"parent,omitempty"`
	Entries   []RemoteBrowseEntry `json:"entries"`
	HasMore   bool          `json:"has_more,omitempty"`
	Truncated bool          `json:"truncated,omitempty"`
	Dav       []string      `json:"dav,omitempty"`
	// RangeStatus is "supported", "unsupported" or "unknown": a folder that holds no
	// file at all cannot be probed, and claiming it does not support Range would push
	// the user toward SMB for a server that streams fine.
	RangeStatus string `json:"range_status,omitempty"`
	// Root is the mounted folder as the user typed it, echoed so the test dialog can show
	// which address a listing belongs to without keeping it around client-side.
	Root string `json:"root,omitempty"`
}

// normalizeRemote validates and canonicalises the address, folder, certificate policy and
// pin of a remote source, returning exactly what will be stored.
//
// The address must carry a scheme. Guessing one would turn "nas.local:5005/dav" into a TLS
// handshake against a plain HTTP port, and the error the user read would be about
// certificates rather than about what they typed.
// remoteConfigError marks a request the operator has to fix in the form, as opposed to a
// failure the remote server caused. The API layer needs the difference: one is a 400 with
// "check what you typed", the other is a 424/502 with "check your NAS", and printing a
// networked failure as a form error would send users to the wrong place.
type remoteConfigError struct{ msg string }

func (e *remoteConfigError) Error() string { return e.msg }

// IsRemoteConfigError reports whether err came from validating the form rather than from
// the WebDAV server.
func IsRemoteConfigError(err error) bool {
	var t *remoteConfigError
	return errors.As(err, &t)
}

func configErrorf(format string, args ...any) error {
	return &remoteConfigError{msg: fmt.Sprintf(format, args...)}
}

// RemoteConfigErrorf builds the error shape IsRemoteConfigError recognises, so a caller
// outside this package (a test, or an upload path that validates first) can produce a
// failure the API will report as "fix the form" rather than "fix the NAS".
func RemoteConfigErrorf(format string, args ...any) error {
	return configErrorf(format, args...)
}

func normalizeRemote(address, folder, mode, pin string) (base, cleanFolder, tlsMode, cleanPin string, err error) {
	raw := strings.TrimSpace(address)
	if raw == "" {
		return "", "", "", "", configErrorf("请填写网盘地址")
	}
	if len(raw) > maxRemoteAddressLen {
		return "", "", "", "", configErrorf("网盘地址过长")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", "", "", "", configErrorf("网盘地址格式不正确")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", "", "", "", configErrorf("网盘地址必须以 http:// 或 https:// 开头")
	}
	if u.Host == "" {
		return "", "", "", "", configErrorf("网盘地址缺少主机名")
	}
	if u.User != nil {
		return "", "", "", "", configErrorf("网盘地址不能包含账号或密码，请填写在下方对应栏位")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "", "", "", "", configErrorf("网盘地址不能包含查询参数")
	}
	// A path inside the address is legal and stays part of the server root: two people
	// can describe the same folder as "host/dav" + "Music" or "host/dav/Music" + "", and
	// both must resolve to one source rather than two.
	base = u.Scheme + "://" + u.Host + strings.TrimSuffix(u.Path, "/")

	cleanFolder, ok := cleanRemotePath(folder)
	if !ok {
		return "", "", "", "", configErrorf("音乐文件夹路径只能是网盘内的目录，不能包含 ..")
	}
	if len(cleanFolder) > maxRemoteFolderLen {
		return "", "", "", "", configErrorf("音乐文件夹路径过长")
	}

	tlsMode = strings.ToLower(strings.TrimSpace(mode))
	if tlsMode == "" {
		tlsMode = webdav.TLSVerify
	}
	if !remoteTLSModes[tlsMode] {
		return "", "", "", "", configErrorf("不支持的证书策略：%s", mode)
	}
	if tlsMode == webdav.TLSPin {
		cleanPin, err = webdav.NormalizePin(pin)
		if err != nil {
			return "", "", "", "", configErrorf("证书指纹格式不正确，应为 SHA-256 的 base64 或十六进制")
		}
		return base, cleanFolder, tlsMode, cleanPin, nil
	}
	// A pin left over from an earlier policy is dropped: keeping it would make the stored
	// row look more protected than the mode the user chose.
	return base, cleanFolder, tlsMode, "", nil
}

// cleanRemotePath turns a typed folder into a mount-relative path: forward slashes, no
// leading or trailing slash, no "." or "..". ok=false means the path tries to leave the
// share, the one input a remote source must never accept.
func cleanRemotePath(p string) (string, bool) {
	p = strings.TrimSpace(p)
	p = strings.ReplaceAll(p, "\\", "/")
	for strings.HasPrefix(p, "/") {
		p = strings.TrimPrefix(p, "/")
	}
	p = strings.TrimSuffix(p, "/")
	if p == "" {
		return "", true
	}
	if strings.ContainsAny(p, "\x00\r\n\t") {
		return "", false
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return "", false
		}
	}
	out := path.Clean("/" + p)[1:]
	if out == "." || out == ".." || out == "/" {
		return "", false
	}
	return out, true
}

// remoteMount fills the remote-specific fields, plus the two shared columns the rest of
// the application reads for display.
//
// Host and Share stay populated because the library groups by host and the settings card
// shows a name: for a remote source Host is the bare server name and Share is the folder's
// last segment (or the host when the whole share was mounted).
func remoteMount(id, dir, base, folder, mode, pin string) Mount {
	host := ""
	if u, err := url.Parse(base); err == nil {
		host = u.Hostname()
	}
	label := path.Base("/" + folder)
	if label == "." || label == "/" || label == "" {
		label = host
	}
	return Mount{
		ID: id, Kind: kindWebDAV, Host: host, Share: label,
		BaseURL: base, RemotePath: folder, TLSMode: mode, CertPin: pin, CredCipher: cipherPlain,
		// Target is the scratch directory, not a mount point. Keeping it in the column
		// preserves the invariant "a track path begins with its source's target" for
		// remote rows too; playback never reads that directory.
		Target: dir,
	}
}

// remoteClientRaw builds the underlying webdav.Client. TestRemoteConnection needs the
// raw client for Options and SupportsRange; every other caller uses remoteClient which
// wraps it behind RemoteClient.
func (s *Service) remoteClientRaw(m Mount, secret string) (*webdav.Client, error) {
	timeout := remoteProbeTimeout
	if m.Status == StatusMounted {
		timeout = remoteListTimeout
	}
	return webdav.New(webdav.Config{
		BaseURL:    m.BaseURL,
		RemotePath: "/" + m.RemotePath,
		Username:   m.Username,
		Password:   secret,
		TLSMode:    m.TLSMode,
		CertPin:    m.CertPin,
		Timeout:    timeout,
		MaxConns:   s.remoteConcurrency(),
		ListingMax: maxRemoteBrowseEntries * 10,
	})
}

// remoteClient builds a client for a stored row without touching its credential, so the
// caller decides how the secret is obtained (a saved row decrypts, a form does not need
// to).
func (s *Service) remoteClient(m Mount, secret string) (RemoteClient, error) {
	c, err := s.remoteClientRaw(m, secret)
	if err != nil {
		return nil, err
	}
	return newWebdavClient(c), nil
}

// mountedRemote reads a stored source's credential and opens a client for it. The caller
// must Close the client.
func (s *Service) mountedRemote(m Mount) (RemoteClient, error) {
	secret, err := s.openCredential(m)
	if err != nil {
		return nil, err
	}
	return s.remoteClient(m, secret)
}

// mountedRemoteRaw is the playback path's version of mountedRemote: it returns the
// underlying *webdav.Client so the stream can call SupportsRange and embed the object
// for ReadAt. Baidu and OneDrive will have their own playback paths.
func (s *Service) mountedRemoteRaw(m Mount) (*webdav.Client, error) {
	secret, err := s.openCredential(m)
	if err != nil {
		return nil, err
	}
	return s.remoteClientRaw(m, secret)
}

func (s *Service) remoteConcurrency() int {
	if s.webdavConcurrency > 0 {
		return s.webdavConcurrency
	}
	return 4
}

// remoteFromRequest builds an unsaved mount from a request body, so the test and browse
// endpoints accept exactly what the settings page submits.
func remoteFromRequest(req AddMountRequest) Mount {
	return Mount{Kind: kindWebDAV, Username: strings.TrimSpace(req.Username),
		BaseURL: req.BaseURL, RemotePath: req.RemotePath, TLSMode: req.TLSMode, CertPin: req.CertPin}
}

// TestRemoteConnection checks an unsaved remote source and lists the top level of the
// folder it points at. This is the "test connection" button, and its whole job is to
// separate a wrong address from a wrong password from a missing folder: three mistakes,
// three different fixes.
//
// It also reports what the server advertised (DAV classes, and whether a real Range
// request returns 206) because a source that cannot do ranges cannot be streamed from,
// and the user needs to know that before they index 4,000 tracks.
func (s *Service) TestRemoteConnection(ctx context.Context, req AddMountRequest) (RemoteListing, error) {
	base, folder, mode, pin, err := normalizeRemote(req.BaseURL, req.RemotePath, req.TLSMode, req.CertPin)
	if err != nil {
		return RemoteListing{}, err
	}
	m := remoteMount("preview", "", base, folder, mode, pin)
	m.Username = strings.TrimSpace(req.Username)
	raw, err := s.remoteClientRaw(m, req.Password)
	if err != nil {
		return RemoteListing{}, err
	}
	defer raw.Close()
	client := newWebdavClient(raw)
	probeCtx, cancel := context.WithTimeout(ctx, remoteListTimeout)
	defer cancel()
	listing, err := listRemote(probeCtx, client, "", folder)
	if err != nil {
		return RemoteListing{}, err
	}
	listing.Dav, _ = raw.Options(probeCtx)
	listing.RangeStatus = rangeStatus(probeCtx, raw, listing.Entries)
	return listing, nil
}

// rangeStatus probes one real file from the listing. A folder with no files at all is
// reported as unknown rather than unsupported: an empty directory says nothing about the
// server's Range handling, and a false "unsupported" would send the user away from a
// source that works.
func rangeStatus(ctx context.Context, client *webdav.Client, entries []RemoteBrowseEntry) string {
	for _, e := range entries {
		if e.IsDir || e.Size <= 0 {
			continue
		}
		ok, err := client.SupportsRange(ctx, e.Path)
		if err != nil {
			return rangeUnknown
		}
		if ok {
			return rangeSupported
		}
		return rangeUnsupported
	}
	return rangeUnknown
}

// BrowseRemote lists a folder of an unsaved remote source, for the picker that runs before
// a row exists and the password only ever lives inside this request.
func (s *Service) BrowseRemote(ctx context.Context, req AddMountRequest, rel string) (RemoteListing, error) {
	return s.previewRemote(ctx, req, rel)
}

func (s *Service) previewRemote(ctx context.Context, req AddMountRequest, rel string) (RemoteListing, error) {
	base, folder, mode, pin, err := normalizeRemote(req.BaseURL, req.RemotePath, req.TLSMode, req.CertPin)
	if err != nil {
		return RemoteListing{}, err
	}
	m := remoteMount("preview", "", base, folder, mode, pin)
	m.Username = strings.TrimSpace(req.Username)
	client, err := s.remoteClient(m, req.Password)
	if err != nil {
		return RemoteListing{}, err
	}
	defer client.Close()
	return listRemote(ctx, client, rel, folder)
}

// BrowseMount lists a saved remote source without the caller resending the password, which
// is what lets the library page show what a source actually contains.
func (s *Service) BrowseMount(ctx context.Context, id, rel string) (RemoteListing, error) {
	m, err := s.GetMount(id)
	if err != nil {
		return RemoteListing{}, err
	}
	if m.Kind != kindWebDAV {
		return RemoteListing{}, configErrorf("该音乐源不是网盘源")
	}
	client, err := s.mountedRemote(m)
	if err != nil {
		return RemoteListing{}, err
	}
	defer client.Close()
	return listRemote(ctx, client, rel, m.RemotePath)
}

// listRemote performs one directory listing in the shape a picker wants: folders first,
// then files, each alphabetically. The server's own order is arbitrary and a picker that
// inherits it looks broken.
//
// root is the mounted folder, echoed so the dialog can label the listing; it is never
// used to build a request.
func listRemote(ctx context.Context, client RemoteClient, rel, root string) (RemoteListing, error) {
	clean, ok := cleanRemotePath(rel)
	if !ok {
		return RemoteListing{}, configErrorf("浏览路径不合法")
	}
	entries, err := client.List(ctx, clean)
	if err != nil {
		return RemoteListing{}, err
	}
	out := RemoteListing{Path: clean, Root: root, Parent: parentRel(clean), Entries: make([]RemoteBrowseEntry, 0, len(entries))}
	for _, e := range entries {
		item := RemoteBrowseEntry{Path: e.Path, Name: e.Name, IsDir: e.IsDir, Size: e.Size}
		if !e.Mtime.IsZero() {
			item.MTime = e.Mtime.Unix()
		}
		out.Entries = append(out.Entries, item)
	}
	// Order the whole listing before the cap, not after: a directory whose files
	// sort ahead of the folders would otherwise push every folder past the cap and
	// the picker would show an empty room with no way in.
	sort.Slice(out.Entries, func(i, j int) bool {
		a, b := out.Entries[i], out.Entries[j]
		if a.IsDir != b.IsDir {
			return a.IsDir
		}
		return strings.ToLower(a.Name) < strings.ToLower(b.Name)
	})
	if len(out.Entries) > maxRemoteBrowseEntries {
		out.Entries = out.Entries[:maxRemoteBrowseEntries]
		out.HasMore = true
		out.Truncated = true
	}
	return out, nil
}

// parentRel is the listed folder's parent in mount-relative coordinates, with "" meaning
// there is none above it inside this source. The picker reads the empty string as
// "cannot go up", so it must not become "/" or ".".
func parentRel(p string) string {
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		return p[:i]
	}
	return ""
}

// probeRemote is what "mount" means for a remote folder: the server answers a listing of
// it. There is no kernel object to create, so a successful probe is the entire mount and
// an unmounted source is simply one whose probe we are not holding.
func (s *Service) probeRemote(ctx context.Context, m Mount) error {
	client, err := s.mountedRemote(m)
	if err != nil {
		return err
	}
	defer client.Close()
	probeCtx, cancel := context.WithTimeout(ctx, remoteProbeTimeout)
	defer cancel()
	if _, err := client.Stat(probeCtx, ""); err != nil {
		return err
	}
	return nil
}

// RemoteDetail is the exported form of the operator-facing one-liner for a WebDAV
// failure, for the API layer to put in an error response. The package-internal
// remoteDetail stays as the card text so both surfaces phrase a failure identically.
func RemoteDetail(err error) string { return remoteDetail(err) }

// urlUserinfo matches "scheme://user:secret@host" inside free-form error text.
//
// webdav.Error is safe by construction — the client rejects userinfo at New and only ever
// calls SetBasicAuth — but remoteDetail also returns err.Error() verbatim for the kinds
// that come from outside the client (a config mistake, an unexpected transport failure),
// and net/http quotes the request URL in those messages. This is the last gate before that
// text reaches a browser or the activity log, so it runs over every free-text branch.
var urlUserinfo = regexp.MustCompile(`(?i)([a-z][a-z0-9+.\-]*://)[^\s/@:]*:[^\s@/]*@`)

func redactCredential(text string) string {
	return urlUserinfo.ReplaceAllString(text, "${1}[已隐藏凭据]@")
}

// remoteDetail turns a WebDAV failure into the one-line text a source card shows.
//
// The credential is never part of it. webdav.Error carries a mount-relative path and a
// purpose-built message precisely so the raw net/http text — which quotes the request URL
// and, for a misconfigured address, could carry a username — never has to be.
func remoteDetail(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, ErrCredentialUnreadable) {
		return err.Error()
	}
	switch webdav.Kind(err) {
	case webdav.KindAuth:
		return "网盘拒绝了账号或密码（HTTP 401/403）"
	case webdav.KindNotFound:
		return "网盘上没有这个文件夹，请检查路径"
	case webdav.KindTLSUntrusted:
		return "网盘证书未通过校验，可改为固定指纹或忽略证书"
	case webdav.KindUnreachable:
		return "无法连接网盘地址，请检查地址、端口与网络"
	case webdav.KindRateLimited:
		return "网盘正在限流，请稍后重试"
	case webdav.KindMalformed:
		return "网盘返回的不是 WebDAV 内容（可能被登录页或网关拦截）"
	case webdav.KindListingTooLarge:
		return "该文件夹条目过多，请改为挂载更小的目录"
	case webdav.KindInvalidURL, webdav.KindTLSConfig, webdav.KindPathEscape:
		return redactCredential("网盘配置不正确：" + err.Error())
	case webdav.KindRangeUnsupported:
		return "该网盘不支持分段读取，无法在线播放"
	case webdav.KindForbidden:
		return "网盘拒绝了这个操作"
	default:
		return redactCredential(err.Error())
	}
}
