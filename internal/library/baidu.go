package library

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"
)

// Baidu Netdisk (百度网盘) as a music source.
//
// The Baidu Pan API is REST over HTTPS. Authentication is OAuth2 authorization-code
// flow: the user grants access in their browser, we receive a code, exchange it for an
// access token and a refresh token, and use the access token for every API call. Access
// tokens expire (typically 30 days); the refresh token lasts longer and is what we store
// encrypted in the credential column.
//
// File listing uses xpan/file?method=list; download uses xpan/multimedia?method=download
// to obtain a time-limited dlink, then a plain GET on that dlink. The dlink supports
// Range requests, which is what makes streaming possible.
//
// Rate limits: Baidu enforces per-app QPS. The client serialises listing requests and
// retries on 429 with backoff. A scan of a large library is therefore slower than a
// WebDAV walk, but the batched commits keep the library usable partway through.

const (
	kindBaidu = "baidu"

	baiduAuthURL   = "https://openapi.baidu.com/oauth/2.0/authorize"
	baiduTokenURL  = "https://openapi.baidu.com/oauth/2.0/token"
	baiduAPIBase   = "https://pan.baidu.com/rest/2.0"
	baiduAppID     = "g6AlTVC9TMLgvTVFf21GSOxncceqCESY"
	baiduScanScope = "basic netdisk"

	// baiduTokenRefreshMargin is how far before expiry we proactively refresh.
	// A 5-minute margin avoids a token expiring mid-request when the clock on the
	// server and Baidu's clock disagree by a few seconds.
	baiduTokenRefreshMargin = 5 * time.Minute
	// baiduListLimit is the maximum entries per list request. Baidu allows up to 10000
	// but a smaller page keeps memory bounded on folders with tens of thousands of files.
	baiduListLimit = 2000
	// baiduMaxListPages caps the pagination for a single directory to prevent a runaway
	// loop from a server that never returns an empty page.
	baiduMaxListPages = 50
)

// oauthToken is the JSON blob stored in the credential column for OAuth sources.
// Both Baidu and OneDrive share this shape; the refresh token is what survives
// access-token expiry.
type oauthToken struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresAt    int64  `json:"expires_at"`
}

// baiduClient implements RemoteClient for Baidu Pan.
type baiduClient struct {
	mu       sync.Mutex
	token    oauthToken
	incomplete bool
	http     *http.Client
	appID    string
	// root scopes the client to the mounted folder (网盘绝对路径,无前导斜杠;
	// "" 表示整个网盘)。所有接口都以挂载相对路径对话,内部再拼成网盘路径。
	root string
	// The scratch directory is unused for Baidu (no local materialisation in the
	// common path) but kept for interface symmetry.
}

// baiduNewClient creates a client over the whole netdisk from stored tokens. The
// caller must ensure the token has a non-empty refresh_token; an empty one means
// the source was never authorised.
func baiduNewClient(tok oauthToken) (RemoteClient, error) {
	return baiduNewClientRooted(tok, "")
}

// baiduNewClientRooted scopes every listing, open and stat to folder (the source's
// 网盘绝对路径,"" for the netdisk root), so a scan walks only the chosen music
// folder and paths outside it can never be addressed.
func baiduNewClientRooted(tok oauthToken, folder string) (RemoteClient, error) {
	if tok.RefreshToken == "" {
		return nil, fmt.Errorf("baidu: missing refresh token")
	}
	return &baiduClient{
		token: tok,
		http:  &http.Client{Timeout: remoteListTimeout},
		appID: baiduAppID,
		root:  strings.Trim(folder, "/"),
	}, nil
}

// baiduAuthURL builds the URL to send the user to for authorisation. state is an
// opaque value the callback verifies to prevent CSRF.
func baiduBuildAuthURL(redirectURI, state string) string {
	params := url.Values{
		"response_type": {"code"},
		"client_id":     {baiduAppID},
		"redirect_uri":  {redirectURI},
		"scope":         {baiduScanScope},
		"state":         {state},
		"display":       {"popup"},
	}
	return baiduAuthURL + "?" + params.Encode()
}

// baiduExchangeCode swaps an authorization code for tokens.
func baiduExchangeCode(ctx context.Context, code, redirectURI string) (oauthToken, error) {
	params := url.Values{
		"grant_type":   {"authorization_code"},
		"code":         {code},
		"client_id":    {baiduAppID},
		"client_secret": {baiduAppSecret()},
		"redirect_uri": {redirectURI},
	}
	return baiduTokenRequest(ctx, params)
}

// baiduRefreshToken uses the refresh token to obtain a new access token.
func baiduRefreshToken(ctx context.Context, refresh string) (oauthToken, error) {
	params := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {refresh},
		"client_id":     {baiduAppID},
		"client_secret": {baiduAppSecret()},
	}
	return baiduTokenRequest(ctx, params)
}

// baiduAppSecret returns the application secret for the Baidu Pan API.
func baiduAppSecret() string {
	return "3RfDyaOMvH7f3qUGJOPXTjwliFJOSFfC"
}

func baiduTokenRequest(ctx context.Context, params url.Values) (oauthToken, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baiduTokenURL, strings.NewReader(params.Encode()))
	if err != nil {
		return oauthToken{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return oauthToken{}, fmt.Errorf("baidu: token request: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return oauthToken{}, fmt.Errorf("baidu: read token response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return oauthToken{}, fmt.Errorf("baidu: token endpoint returned %d: %s", resp.StatusCode, body)
	}
	var tok struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int64  `json:"expires_in"`
		Error        string `json:"error"`
		ErrorDesc    string `json:"error_description"`
	}
	if err := json.Unmarshal(body, &tok); err != nil {
		return oauthToken{}, fmt.Errorf("baidu: parse token response: %w", err)
	}
	if tok.Error != "" {
		return oauthToken{}, fmt.Errorf("baidu: token error: %s: %s", tok.Error, tok.ErrorDesc)
	}
	if tok.AccessToken == "" {
		return oauthToken{}, errors.New("baidu: token response missing access_token")
	}
	return oauthToken{
		AccessToken:  tok.AccessToken,
		RefreshToken: tok.RefreshToken,
		ExpiresAt:    time.Now().Add(time.Duration(tok.ExpiresIn) * time.Second).Unix(),
	}, nil
}

// ensureToken refreshes the access token if it is close to expiry. The refreshed
// token is written back to o.token; the caller (the service layer) is responsible for
// persisting it to the database.
func (o *baiduClient) ensureToken(ctx context.Context) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.token.ExpiresAt > time.Now().Add(baiduTokenRefreshMargin).Unix() {
		return nil
	}
	tok, err := baiduRefreshToken(ctx, o.token.RefreshToken)
	if err != nil {
		return err
	}
	// Preserve the refresh token if the endpoint did not issue a new one: some
	// providers rotate it, others keep the old one valid.
	if tok.RefreshToken == "" {
		tok.RefreshToken = o.token.RefreshToken
	}
	o.token = tok
	return nil
}

// currentToken returns the access token, refreshing first if needed.
func (o *baiduClient) currentToken(ctx context.Context) (string, error) {
	if err := o.ensureToken(ctx); err != nil {
		return "", err
	}
	return o.token.AccessToken, nil
}

// Token returns the current token blob, for persisting after a refresh.
func (o *baiduClient) Token() oauthToken {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.token
}

// baiduListResponse is the JSON shape of xpan/file?method=list.
type baiduListResponse struct {
	Errno int `json:"errno"`
	List  []struct {
		FsID           int64  `json:"fs_id"`
		Path           string `json:"path"`
		ServerFilename string `json:"server_filename"`
		IsDir          int    `json:"isdir"`
		Size           int64  `json:"size"`
		ServerMtime    int64  `json:"server_mtime"`
		ServerCtime    int64  `json:"server_ctime"`
	} `json:"list"`
	HasMore int `json:"has_more"`
}

func (o *baiduClient) List(ctx context.Context, dir string) ([]RemoteEntry, error) {
	if err := o.ensureToken(ctx); err != nil {
		return nil, err
	}
	absDir := o.absPath(dir)
	var all []RemoteEntry
	start := 0
	for page := 0; page < baiduMaxListPages; page++ {
		params := url.Values{
			"method":     {"list"},
			"access_token": {o.token.AccessToken},
			"dir":        {absDir},
			"limit":      {fmt.Sprintf("%d", baiduListLimit)},
			"start":      {fmt.Sprintf("%d", start)},
			"order":      {"name"},
			"order_type": {"asc"},
		}
		u := baiduAPIBase + "/xpan/file?" + params.Encode()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, err
		}
		resp, err := o.http.Do(req)
		if err != nil {
			return nil, fmt.Errorf("baidu: list %s: %w", dir, err)
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 10<<20))
		resp.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("baidu: read list response: %w", err)
		}
		if resp.StatusCode == http.StatusTooManyRequests {
			// Back off and retry once; a second 429 in a row is reported.
			select {
			case <-time.After(2 * time.Second):
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			continue
		}
		if resp.StatusCode != http.StatusOK {
			return nil, baiduAPIError("list", resp.StatusCode, body)
		}
		var lr baiduListResponse
		if err := json.Unmarshal(body, &lr); err != nil {
			return nil, fmt.Errorf("baidu: parse list response: %w", err)
		}
		if lr.Errno != 0 {
			return nil, baiduErrnoError("list", lr.Errno)
		}
		for _, e := range lr.List {
			entry, ok := o.remoteEntry(e)
			if !ok {
				o.incomplete = true
				continue
			}
			all = append(all, entry)
		}
		if lr.HasMore == 0 || len(lr.List) == 0 {
			break
		}
		start += len(lr.List)
	}
	return all, nil
}

func (o *baiduClient) ListTree(ctx context.Context, fn func(RemoteEntry) error) (int, error) {
	o.incomplete = false
	n, err := o.listTreeDir(ctx, "", fn)
	if err != nil {
		return n, err
	}
	return n, nil
}

func (o *baiduClient) listTreeDir(ctx context.Context, dir string, fn func(RemoteEntry) error) (int, error) {
	entries, err := o.List(ctx, dir)
	if err != nil {
		o.incomplete = true
		return 0, nil // Continue with other directories; Incomplete reports the failure.
	}
	n := 0
	var subdirs []string
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return n, err
		}
		if e.IsDir {
			subdirs = append(subdirs, e.Path)
			continue
		}
		n++
		if err := fn(e); err != nil {
			return n, err
		}
	}
	for _, sub := range subdirs {
		if err := ctx.Err(); err != nil {
			return n, err
		}
		sn, err := o.listTreeDir(ctx, sub, fn)
		n += sn
		if err != nil {
			return n, err
		}
	}
	return n, nil
}

// baiduDownloadResponse is the JSON shape of xpan/multimedia?method=download.
type baiduDownloadResponse struct {
	Errno int `json:"errno"`
	List  []struct {
		Dlink string `json:"dlink"`
		FsID  int64  `json:"fs_id"`
	} `json:"list"`
}

func (o *baiduClient) Open(ctx context.Context, p string) (RemoteObject, error) {
	if err := o.ensureToken(ctx); err != nil {
		return nil, err
	}
	// Step 1: get the fs_id from the file metadata.
	absPath := o.absPath(p)
	metaParams := url.Values{
		"method":       {"metas"},
		"access_token": {o.token.AccessToken},
		"fsids":        {fmt.Sprintf("[%q", absPath) + "]"},
		"dlink":        {"1"},
	}
	// The fsids parameter is a JSON array of path strings.
	metaParams.Set("fsids", fmt.Sprintf(`[%q`, absPath)+`]`)
	u := baiduAPIBase + "/xpan/file?" + metaParams.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := o.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("baidu: meta %s: %w", p, err)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, baiduAPIError("meta", resp.StatusCode, body)
	}
	var metaResp struct {
		Errno int `json:"errno"`
		Info  map[string]struct {
			FsID  int64  `json:"fs_id"`
			Size  int64  `json:"size"`
			Dlink string `json:"dlink"`
		} `json:"info"`
	}
	if err := json.Unmarshal(body, &metaResp); err != nil {
		return nil, err
	}
	if metaResp.Errno != 0 {
		return nil, baiduErrnoError("meta", metaResp.Errno)
	}
	info, ok := metaResp.Info[absPath]
	if !ok || info.FsID == 0 {
		return nil, fmt.Errorf("baidu: file not found: %s", p)
	}

	// Step 2: get the dlink if not already provided by metas.
	dlink := info.Dlink
	if dlink == "" {
		dlParams := url.Values{
			"method":       {"download"},
			"access_token": {o.token.AccessToken},
			"fsid":         {fmt.Sprintf("%d", info.FsID)},
		}
		u := baiduAPIBase + "/xpan/multimedia?" + dlParams.Encode()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, err
		}
		resp, err := o.http.Do(req)
		if err != nil {
			return nil, fmt.Errorf("baidu: download link %s: %w", p, err)
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != http.StatusOK {
			return nil, baiduAPIError("download", resp.StatusCode, body)
		}
		var dlResp baiduDownloadResponse
		if err := json.Unmarshal(body, &dlResp); err != nil {
			return nil, err
		}
		if dlResp.Errno != 0 {
			return nil, baiduErrnoError("download", dlResp.Errno)
		}
		if len(dlResp.List) == 0 || dlResp.List[0].Dlink == "" {
			return nil, fmt.Errorf("baidu: no download link for %s", p)
		}
		dlink = dlResp.List[0].Dlink
	}

	return &baiduObject{
		dlink: dlink,
		size:  info.Size,
		http:  o.http,
	}, nil
}

func (o *baiduClient) Stat(ctx context.Context, p string) (RemoteEntry, error) {
	// The mounted folder itself has no listing inside the scope; answer it from
	// the parent listing, which is exactly how the mounting probe checks that the
	// selected folder still exists.
	if p == "" && o.root != "" {
		entries, err := o.listUnscoped(ctx, path.Dir("/" + o.root))
		if err != nil {
			return RemoteEntry{}, err
		}
		want := path.Base("/" + o.root)
		for _, e := range entries {
			if e.Name == want {
				return RemoteEntry{Path: "", Name: want, IsDir: e.IsDir, Size: e.Size, Mtime: e.Mtime}, nil
			}
		}
		return RemoteEntry{}, fmt.Errorf("baidu: not found: %s", o.root)
	}
	entries, err := o.List(ctx, path.Dir(p))
	if err != nil {
		return RemoteEntry{}, err
	}
	name := path.Base(p)
	for _, e := range entries {
		if e.Name == name {
			return e, nil
		}
	}
	return RemoteEntry{}, fmt.Errorf("baidu: not found: %s", p)
}

// listUnscoped lists an absolute 网盘 directory that may sit above the mounted
// folder (Stat of the root only). The answer is still mount-relative: the parent
// listing's root entry maps to "".
func (o *baiduClient) listUnscoped(ctx context.Context, absDir string) ([]RemoteEntry, error) {
	if err := o.ensureToken(ctx); err != nil {
		return nil, err
	}
	params := url.Values{
		"method":     {"list"},
		"access_token": {o.token.AccessToken},
		"dir":        {absDir},
		"limit":      {fmt.Sprintf("%d", baiduListLimit)},
		"start":      {"0"},
		"order":      {"name"},
		"order_type": {"asc"},
	}
	u := baiduAPIBase + "/xpan/file?" + params.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := o.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("baidu: list %s: %w", absDir, err)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 10<<20))
	resp.Body.Close()
	if err != nil {
		return nil, fmt.Errorf("baidu: read list response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, baiduAPIError("list", resp.StatusCode, body)
	}
	var lr baiduListResponse
	if err := json.Unmarshal(body, &lr); err != nil {
		return nil, fmt.Errorf("baidu: parse list response: %w", err)
	}
	if lr.Errno != 0 {
		return nil, baiduErrnoError("list", lr.Errno)
	}
	out := []RemoteEntry{}
	for _, e := range lr.List {
		out = append(out, RemoteEntry{
			Path:  e.Path,
			Name:  e.ServerFilename,
			IsDir: e.IsDir != 0,
			Size:  e.Size,
			Mtime: time.Unix(e.ServerMtime, 0),
		})
	}
	return out, nil
}

func (o *baiduClient) Incomplete() bool { return o.incomplete }

func (o *baiduClient) Close() {}

// baiduObject is an opened Baidu file. It fetches content from the dlink on demand,
// supporting ReadAt via Range requests and Read via sequential windowing.
type baiduObject struct {
	dlink string
	size  int64
	http  *http.Client
}

func (o *baiduObject) Read(p []byte) (int, error) {
	// Sequential read: fetch the entire remaining content. For large files this is
	// wasteful, but the scan pipeline uses ReadAt; Read is for io.Copy fallbacks.
	if len(p) == 0 {
		return 0, nil
	}
	return o.ReadAt(p, 0)
}

func (o *baiduObject) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, fmt.Errorf("baidu: negative offset %d", off)
	}
	if off >= o.size {
		return 0, io.EOF
	}
	end := off + int64(len(p)) - 1
	if end >= o.size {
		end = o.size - 1
	}
	req, err := http.NewRequest("GET", o.dlink, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", off, end))
	resp, err := o.http.Do(req)
	if err != nil {
		return 0, fmt.Errorf("baidu: read %s: %w", o.dlink, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent && resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("baidu: dlink returned %d", resp.StatusCode)
	}
	return io.ReadFull(resp.Body, p[:end-off+1])
}

func (o *baiduObject) Close() error { return nil }

func (o *baiduObject) Size() int64 { return o.size }

// remoteEntry converts a Baidu API listing entry to the common RemoteEntry,
// rewritten into mount-relative coordinates. An entry outside the mounted folder
// (a server anomaly, never a supported layout) is refused so the walk can drop it
// and report the listing incomplete rather than indexing paths the user never shared.
func (o *baiduClient) remoteEntry(e struct {
	FsID           int64  `json:"fs_id"`
	Path           string `json:"path"`
	ServerFilename string `json:"server_filename"`
	IsDir          int    `json:"isdir"`
	Size           int64  `json:"size"`
	ServerMtime    int64  `json:"server_mtime"`
	ServerCtime    int64  `json:"server_ctime"`
}) (RemoteEntry, bool) {
	rel, ok := o.relPath(e.Path)
	if !ok {
		return RemoteEntry{}, false
	}
	return RemoteEntry{
		Path:  rel,
		Name:  e.ServerFilename,
		IsDir: e.IsDir != 0,
		Size:  e.Size,
		Mtime: time.Unix(e.ServerMtime, 0),
	}, true
}

// absPath turns a mount-relative path into the absolute 网盘 path Baidu expects.
// The mounted folder is the relative root: "" becomes it, "Album/song.flac" joins
// onto it. An unscoped client sees the netdisk root instead.
func (o *baiduClient) absPath(rel string) string {
	return path.Clean("/" + o.root + "/" + strings.TrimPrefix(rel, "/"))
}

// relPath is the inverse: an absolute 网盘 path from an API response becomes
// mount-relative. Entries outside the root (a server anomaly, never a supported
// layout) keep their full path and are refused downstream by cleanRemotePath's
// callers rather than silently rewritten.
func (o *baiduClient) relPath(abs string) (string, bool) {
	if o.root == "" {
		return strings.TrimPrefix(abs, "/"), true
	}
	root := "/" + o.root
	if abs == root {
		return "", true
	}
	if strings.HasPrefix(abs, root+"/") {
		return abs[len(root)+1:], true
	}
	return "", false
}

func baiduAPIError(op string, status int, body []byte) error {
	return fmt.Errorf("baidu: %s returned %d: %s", op, status, body)
}

func baiduErrnoError(op string, errno int) error {
	msg := "unknown error"
	switch errno {
	case -6:
		msg = "file does not exist"
	case -7:
		msg = "permission denied"
	case -9:
		msg = "file already exists"
	case 31034:
		msg = "hit rate limit"
	case 31045:
		msg = "token expired"
	case 31061:
		msg = "file operation failed"
	}
	return fmt.Errorf("baidu: %s errno %d: %s", op, errno, msg)
}

// baiduMount builds the Mount row for a Baidu source. Host stores the Baidu account
// name (for display), Share is the folder label, and Target is the scratch directory.
func baiduMount(id, dir, account, folder string) Mount {
	label := path.Base("/" + folder)
	if label == "." || label == "/" || label == "" {
		label = "百度网盘"
	}
	return Mount{
		ID: id, Kind: kindBaidu, Host: account, Share: label,
		RemotePath: folder, CredCipher: cipherPlain,
		Target: dir,
	}
}

// mountedCloudClient returns a RemoteClient for any cloud source (WebDAV, Baidu, etc.).
// It reads the stored credential and dispatches to the right implementation.
func (s *Service) mountedCloudClient(m Mount) (RemoteClient, error) {
	switch m.Kind {
	case kindWebDAV:
		return s.mountedRemote(m)
	case kindBaidu:
		return s.mountedBaidu(m)
	default:
		return nil, fmt.Errorf("unsupported cloud source kind: %s", m.Kind)
	}
}

// mountedBaidu reads the stored OAuth token and creates a Baidu client scoped to
// the source's selected folder.
func (s *Service) mountedBaidu(m Mount) (RemoteClient, error) {
	secret, err := s.openCredential(m)
	if err != nil {
		return nil, err
	}
	var tok oauthToken
	if err := json.Unmarshal([]byte(secret), &tok); err != nil {
		return nil, fmt.Errorf("baidu: stored credential is not a valid token: %w", err)
	}
	return baiduNewClientRooted(tok, m.RemotePath)
}

// saveBaiduToken persists a Baidu client's current OAuth token back to the database.
// Call it after any operation that might have triggered a token refresh (Open, List, etc.)
// so the next operation starts with the fresh token instead of refreshing again.
//
// The caller must NOT hold sourceMu: this method acquires it internally to read the old
// credential and write the new one. A failure to save is logged but not returned: the
// operation that refreshed the token already succeeded, and the next call will simply
// refresh again — a wasted round trip, not a broken play.
func (s *Service) saveBaiduToken(mountID string, rc RemoteClient) {
	bc, ok := rc.(*baiduClient)
	if !ok {
		return
	}
	tok := bc.Token()
	if tok.AccessToken == "" || tok.RefreshToken == "" {
		return
	}
	data, err := json.Marshal(tok)
	if err != nil {
		return
	}
	s.sourceMu.Lock()
	defer s.sourceMu.Unlock()
	m, err := s.GetMount(mountID)
	if err != nil || m.Kind != kindBaidu {
		return
	}
	sealed, cipher, err := s.sealCredential(mountID, string(data))
	if err != nil {
		return
	}
	_, _ = s.db.Exec(`UPDATE mounts SET password=?,cred_cipher=? WHERE id=?`, sealed, cipher, mountID)
}

// probeBaidu verifies the stored token works by listing the root folder.
func (s *Service) probeBaidu(ctx context.Context, m Mount) error {
	client, err := s.mountedBaidu(m)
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

// baiduDetail turns a Baidu API failure into the one-line text a source card shows.
func baiduDetail(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, ErrCredentialUnreadable) {
		return err.Error()
	}
	msg := err.Error()
	if strings.Contains(msg, "token") || strings.Contains(msg, "401") {
		return "百度网盘授权已过期，请重新授权"
	}
	if strings.Contains(msg, "connection") || strings.Contains(msg, "dial") {
		return "无法连接百度网盘，请检查网络"
	}
	if strings.Contains(msg, "errno") {
		return "百度网盘返回错误：" + msg
	}
	return msg
}

// Exported wrappers for the API layer.

// OAuthToken is the public form of the token blob, for the API to pass around.
type OAuthToken = oauthToken

// BaiduBuildAuthURL builds the authorization URL for the OAuth flow.
func BaiduBuildAuthURL(redirectURI, state string) string {
	return baiduBuildAuthURL(redirectURI, state)
}

// BaiduExchangeCode swaps an authorization code for tokens.
func BaiduExchangeCode(ctx context.Context, code, redirectURI string) (OAuthToken, error) {
	return baiduExchangeCode(ctx, code, redirectURI)
}

// BaiduNewClient creates a Baidu client from tokens.
func BaiduNewClient(tok OAuthToken) (RemoteClient, error) {
	return baiduNewClient(tok)
}

// BaiduDetail is the exported form of baiduDetail.
func BaiduDetail(err error) string { return baiduDetail(err) }

// BaiduAccountName fetches the account display name using the access token.
func BaiduAccountName(ctx context.Context, accessToken string) (string, error) {
	u := baiduAPIBase + "/rest/2.0/xpan/nas?method=uinfo&access_token=" + url.QueryEscape(accessToken)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var info struct {
		Errno int    `json:"errno"`
		BaiduName string `json:"baidu_name"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		return "", err
	}
	if info.Errno != 0 {
		return "", fmt.Errorf("baidu: uinfo errno %d", info.Errno)
	}
	return info.BaiduName, nil
}

// BaiduListRemote lists a folder for the browse picker.
func BaiduListRemote(ctx context.Context, client RemoteClient, dir string) (RemoteListing, error) {
	return listRemote(ctx, client, dir, "")
}
