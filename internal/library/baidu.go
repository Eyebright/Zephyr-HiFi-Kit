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
	"strconv"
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
// File listing uses xpan/file?method=list (with web=web, as AList/OpenList do).
// A download link comes from the batch file-metadata call xpan/multimedia?
// method=filemetas&fsids=[<numeric fs_id>,...]&dlink=1 — the numeric fs_id every
// list entry already carries. The old path-keyed xpan/file?method=metas call is
// what surfaced as errno 31296 on very large files, so it is gone: Open resolves
// the fs_id from the listing cache (or a parent search) and asks filemetas for
// the dlink. dlinks are valid for hours, so each one is cached briefly; a dlink
// that 404s mid-stream (expired, or the token rotated) is refetched once. The
// dlink only serves content when the access_token is appended to the URL and the
// request carries the pan.baidu.com User-Agent. The dlink supports Range
// requests, which is what makes streaming possible.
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
	// baiduListLimit is the entries per list request. AList/OpenList use 1000
	// against xpan/file; a bigger value is clamped server-side and a smaller
	// page keeps memory bounded on folders with tens of thousands of files.
	baiduListLimit = 1000
	// baiduMaxListPages caps the pagination for a single directory to prevent a runaway
	// loop from a server that never returns an empty page (100 x 1000 = 100k entries,
	// the same total ceiling the previous 50 x 2000 paging allowed).
	baiduMaxListPages = 100
	// baiduListMaxRetries is how often one list page is refetched on 429/5xx
	// before the walk gives up; the delay doubles per attempt.
	baiduListMaxRetries = 3
	// baiduMetasBatch is the fsids chunk size for one filemetas (dlink) call.
	baiduMetasBatch = 100
	// baiduDlinkTTL caches an issued dlink for a while. Baidu documents hours of
	// validity; 50 minutes stays under the shortest published window and turns a
	// per-open filemetas call into a map lookup during a scan.
	baiduDlinkTTL = 50 * time.Minute
	// baiduPathCacheTTL bounds how long a listed path -> fs_id/size mapping is
	// trusted before the path must be resolved again.
	baiduPathCacheTTL = time.Hour
	// baiduPathCacheMax caps the path cache; exceeding it resets the map so a
	// scan of a huge tree cannot grow memory without bound.
	baiduPathCacheMax = 50000
)

// baiduListRetryDelay is the base backoff for a 429/5xx list retry (doubles per
// attempt). A variable so tests can shrink it.
var baiduListRetryDelay = time.Second

// baiduRangeTimeout bounds ONE Range request against the dlink, body read
// included. A Range window in this codebase is at most a few hundred kilobytes
// (the stream proxy pulls 256 KiB chunks, the tag materialiser 512 KiB); a link
// that cannot deliver that in a minute is a link the caller must see fail
// instead of a scan lock must wait on. Same order as remoteListTimeout (60s),
// which bounds one list page. A variable so tests can shrink it.
var baiduRangeTimeout = 60 * time.Second

// oauthToken is the JSON blob stored in the credential column for OAuth sources.
// Both Baidu and OneDrive share this shape; the refresh token is what survives
// access-token expiry.
type oauthToken struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresAt    int64  `json:"expires_at"`
}

// fresh reports whether the access token can be used without a proactive
// refresh. Older stored blobs have no expires_at (zero): their access token may
// still be valid for weeks, so it is used first and refreshed only after the
// API rejects it instead of forcing a refresh (and rotating the refresh token)
// on every single call.
func (t oauthToken) fresh(now time.Time) bool {
	if t.AccessToken == "" {
		return false
	}
	if t.ExpiresAt <= 0 {
		return true
	}
	return t.ExpiresAt > now.Add(baiduTokenRefreshMargin).Unix()
}

// baiduClient implements RemoteClient for Baidu Pan.
type baiduClient struct {
	mu         sync.Mutex
	token      oauthToken
	incomplete bool
	http       *http.Client
	appID      string
	// walkRoot is the mount's remote_path: the only folder ListTree descends from.
	// A Baidu mount points at one collection inside the account, and a walk that
	// started at the account root indexed the courses and software sitting beside
	// the music. Empty keeps the whole-account walk, which is what a mount with no
	// remote_path asks for. Every other call (List, Open, Stat, ListPage) still
	// speaks account-relative paths, because rel_path was recorded against the
	// account root and the live view resolves its prefix from there.
	walkRoot string
	// The scratch directory is unused for Baidu (no local materialisation in the
	// common path) but kept for interface symmetry.

	// cacheMu guards the two caches below. The path cache remembers the numeric
	// fs_id and size that every list call already returns, so Open/Stat resolve a
	// path without the errno-31296-prone path metas or a full parent scan; the
	// dlink cache keeps one filemetas batch per file per baiduDlinkTTL.
	cacheMu    sync.Mutex
	pathCache  map[string]baiduPathMeta
	dlinkCache map[int64]baiduFileLink
}

// baiduPathMeta is one cached path resolution.
type baiduPathMeta struct {
	entry    RemoteEntry
	fsID     int64
	cachedAt time.Time
}

// baiduFileLink is one cached dlink plus the size filemetas reports for it
// (filemetas carries size too, used when the listing did not).
type baiduFileLink struct {
	url      string
	size     int64
	cachedAt time.Time
}

// baiduNewClient creates a Baidu client from stored tokens. The caller must ensure
// the token has a non-empty refresh_token; an empty one means the source was never
// authorised. The client walks the whole account; a mount's scanner uses
// baiduNewClientRooted so it only indexes that mount's remote_path.
func baiduNewClient(tok oauthToken) (RemoteClient, error) {
	return baiduNewClientRooted(tok, "")
}

// baiduNewClientRooted creates a Baidu client whose ListTree starts inside
// walkRoot. A root that cannot be read as a folder-relative path (an escape, a
// control character) degrades to the whole account rather than failing the mount:
// the stored value is normalized when the source is saved, so this only guards
// against a row written by hand.
func baiduNewClientRooted(tok oauthToken, walkRoot string) (RemoteClient, error) {
	if tok.RefreshToken == "" {
		return nil, fmt.Errorf("baidu: missing refresh token")
	}
	return &baiduClient{
		token:      tok,
		http:       &http.Client{Timeout: remoteListTimeout},
		appID:      baiduAppID,
		walkRoot:   baiduWalkRoot(walkRoot),
		pathCache:  make(map[string]baiduPathMeta),
		dlinkCache: make(map[int64]baiduFileLink),
	}, nil
}

// baiduWalkRoot normalizes a mount's remote_path into the directory ListTree
// descends from. cleanRemotePath drops the surrounding slashes and the backslashes
// Windows-style rows carry, which is the same normalization live browse and
// on-demand indexing apply to the prefix, so one folder answers all three.
func baiduWalkRoot(remotePath string) string {
	if rel, ok := cleanRemotePath(remotePath); ok {
		return rel
	}
	return ""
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
	if o.token.fresh(time.Now()) {
		return nil
	}
	return o.refreshLocked(ctx)
}

// refreshToken forces a refresh regardless of the local expiry, used when the
// API rejects an access token whose expiry was unknown.
func (o *baiduClient) refreshToken(ctx context.Context) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.refreshLocked(ctx)
}

func (o *baiduClient) refreshLocked(ctx context.Context) error {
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

// baiduAuthFailure reports whether err is an authentication rejection rather
// than a transport or permission error, so callers can refresh and retry once.
func baiduAuthFailure(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, needle := range []string{"errno 31045", "returned 401", "invalid_token", "invalid_grant", "token expired"} {
		if strings.Contains(msg, needle) {
			return true
		}
	}
	return false
}

func (o *baiduClient) accessToken() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.token.AccessToken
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
	Errno     int         `json:"errno"`
	ShowMsg   string      `json:"show_msg"`
	RequestID json.Number `json:"request_id"`
	List      []struct {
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
	entries, err := o.listPages(ctx, dir)
	if err != nil && baiduAuthFailure(err) {
		// The access token may have expired without a stored expiry (legacy
		// credential blob): refresh once and retry before asking to reauthorise.
		if rerr := o.refreshToken(ctx); rerr != nil {
			return nil, rerr
		}
		return o.listPages(ctx, dir)
	}
	return entries, err
}

func (o *baiduClient) listPages(ctx context.Context, dir string) ([]RemoteEntry, error) {
	absDir := baiduAbsPath(dir)
	token := o.accessToken()
	var all []RemoteEntry
	start := 0
	for page := 0; page < baiduMaxListPages; page++ {
		params := url.Values{
			"method":       {"list"},
			"access_token": {token},
			"dir":          {absDir},
			"limit":        {strconv.Itoa(baiduListLimit)},
			"start":        {strconv.Itoa(start)},
			"order":        {"name"},
			"order_type":   {"asc"},
			// web=web mirrors AList/OpenList's list call; without it Baidu serves
			// the legacy limited view for some folders.
			"web": {"web"},
		}
		lr, err := o.listPageWithBackoff(ctx, params)
		if err != nil {
			return nil, err
		}
		for _, e := range lr.List {
			entry := baiduEntryToRemote(e)
			o.rememberPath(e.Path, e.FsID, entry)
			all = append(all, entry)
		}
		if lr.HasMore == 0 || len(lr.List) == 0 {
			break
		}
		start += len(lr.List)
	}
	return all, nil
}

// ListPage answers one raw listing window (start/limit on xpan/file) for live
// folder browsing: drilling a directory must cost one request, not a walk of
// every entry, and the visited entries still feed the fs_id cache Open reads.
func (o *baiduClient) ListPage(ctx context.Context, dir string, offset, limit int) ([]RemoteEntry, bool, error) {
	if err := o.ensureToken(ctx); err != nil {
		return nil, false, err
	}
	entries, hasMore, err := o.listWindow(ctx, dir, offset, limit)
	if err != nil && baiduAuthFailure(err) {
		// Same stale-access-token retry List applies to its walk.
		if rerr := o.refreshToken(ctx); rerr != nil {
			return nil, false, rerr
		}
		return o.listWindow(ctx, dir, offset, limit)
	}
	return entries, hasMore, err
}

func (o *baiduClient) listWindow(ctx context.Context, dir string, offset, limit int) ([]RemoteEntry, bool, error) {
	if offset < 0 {
		offset = 0
	}
	if limit <= 0 || limit > baiduListLimit {
		limit = baiduListLimit
	}
	params := url.Values{
		"method":       {"list"},
		"access_token": {o.accessToken()},
		"dir":          {baiduAbsPath(dir)},
		"limit":        {strconv.Itoa(limit)},
		"start":        {strconv.Itoa(offset)},
		"order":        {"name"},
		"order_type":   {"asc"},
		"web":          {"web"},
	}
	lr, err := o.listPageWithBackoff(ctx, params)
	if err != nil {
		return nil, false, err
	}
	out := make([]RemoteEntry, 0, len(lr.List))
	for _, e := range lr.List {
		entry := baiduEntryToRemote(e)
		o.rememberPath(e.Path, e.FsID, entry)
		out = append(out, entry)
	}
	// has_more describes the window just served: entries remain beyond it.
	return out, lr.HasMore != 0 && len(lr.List) > 0, nil
}

// listPageWithBackoff fetches one list page, retrying 429 and 5xx (transient
// under Baidu's per-app QPS pressure) with a doubling delay. Previously a 5xx
// aborted the whole directory walk; other non-200 statuses still fail fast.
func (o *baiduClient) listPageWithBackoff(ctx context.Context, params url.Values) (baiduListResponse, error) {
	u := baiduAPIBase + "/xpan/file?" + params.Encode()
	var lastErr error
	for attempt := 0; attempt <= baiduListMaxRetries; attempt++ {
		if attempt > 0 {
			select {
			case <-time.After(baiduListRetryDelay << uint(attempt-1)):
			case <-ctx.Done():
				return baiduListResponse{}, ctx.Err()
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return baiduListResponse{}, err
		}
		resp, err := o.http.Do(req)
		if err != nil {
			return baiduListResponse{}, fmt.Errorf("baidu: list %s: %w", params.Get("dir"), err)
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 10<<20))
		resp.Body.Close()
		if err != nil {
			return baiduListResponse{}, fmt.Errorf("baidu: read list response: %w", err)
		}
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= http.StatusInternalServerError {
			lastErr = baiduAPIError("list", resp.StatusCode, body)
			continue
		}
		if resp.StatusCode != http.StatusOK {
			return baiduListResponse{}, baiduAPIError("list", resp.StatusCode, body)
		}
		var lr baiduListResponse
		if err := json.Unmarshal(body, &lr); err != nil {
			return baiduListResponse{}, fmt.Errorf("baidu: parse list response: %w", err)
		}
		if lr.Errno != 0 {
			return baiduListResponse{}, baiduErrnoError("list", lr.Errno, lr.ShowMsg, lr.RequestID)
		}
		return lr, nil
	}
	return baiduListResponse{}, lastErr
}

// rememberPath caches a path -> (fs_id, entry) mapping gathered from a list call.
func (o *baiduClient) rememberPath(absPath string, fsID int64, entry RemoteEntry) {
	if fsID == 0 {
		return
	}
	o.cacheMu.Lock()
	defer o.cacheMu.Unlock()
	if len(o.pathCache) >= baiduPathCacheMax {
		// Coarse reset beats an unbounded map on a multi-hundred-gigabyte tree.
		o.pathCache = make(map[string]baiduPathMeta)
	}
	o.pathCache[absPath] = baiduPathMeta{entry: entry, fsID: fsID, cachedAt: time.Now()}
}

// cachedPath returns a fresh cached resolution for absPath, if any.
func (o *baiduClient) cachedPath(absPath string) (RemoteEntry, int64, bool) {
	o.cacheMu.Lock()
	defer o.cacheMu.Unlock()
	m, ok := o.pathCache[absPath]
	if !ok || time.Since(m.cachedAt) > baiduPathCacheTTL {
		return RemoteEntry{}, 0, false
	}
	return m.entry, m.fsID, true
}

func (o *baiduClient) ListTree(ctx context.Context, fn func(RemoteEntry) error) (int, error) {
	o.incomplete = false
	// The walk starts at the mount folder, but entries keep the account-absolute
	// path Baidu reports: rewriting them to mount-relative would move every already
	// indexed file to a new rel_path, and with it its track id, favourites and play
	// history. Scoping the walk is enough to scope the index.
	n, err := o.listTreeDir(ctx, o.walkRoot, fn)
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

// baiduFileMetasResponse is the JSON shape of xpan/multimedia?method=filemetas
// with dlink=1 (批量获取文件详情). The request_id is a large integer, hence
// json.Number.
type baiduFileMetasResponse struct {
	Errno     int         `json:"errno"`
	ShowMsg   string      `json:"show_msg"`
	RequestID json.Number `json:"request_id"`
	List      []struct {
		FsID  int64  `json:"fs_id"`
		Dlink string `json:"dlink"`
		Size  int64  `json:"size"`
	} `json:"list"`
}

func (o *baiduClient) Open(ctx context.Context, p string) (RemoteObject, error) {
	if err := o.ensureToken(ctx); err != nil {
		return nil, err
	}
	absPath := baiduAbsPath(p)
	entry, fsID, ok := o.cachedPath(absPath)
	if !ok {
		// Never listed (playback reopens with a bare track path on a fresh
		// client): resolve through Stat, which searches the parent folder and
		// populates the cache. The old path-keyed metas call on this route is
		// what surfaced as errno 31296 on very large files.
		var err error
		entry, err = o.Stat(ctx, p)
		if err != nil {
			return nil, err
		}
		_, fsID, ok = o.cachedPath(absPath)
		if !ok || fsID == 0 {
			return nil, fmt.Errorf("baidu: file not found: %s", p)
		}
	}
	link, err := o.dlinkFor(ctx, fsID)
	if err != nil {
		return nil, err
	}
	size := entry.Size
	if size == 0 {
		size = link.size
	}
	return &baiduObject{
		client: o,
		fsID:   fsID,
		dlink:  link.url,
		size:   size,
		http:   o.http,
		// The object outlives this Open call only inside the caller's own
		// operation, never across operations (see baiduObject.baseCtx).
		baseCtx: ctx,
	}, nil
}

// dlinkFor returns a cached dlink for the numeric fs_id, fetching one via a
// batched filemetas call when the cache entry is absent or older than
// baiduDlinkTTL.
func (o *baiduClient) dlinkFor(ctx context.Context, fsID int64) (baiduFileLink, error) {
	o.cacheMu.Lock()
	if l, ok := o.dlinkCache[fsID]; ok && time.Since(l.cachedAt) < baiduDlinkTTL {
		o.cacheMu.Unlock()
		return l, nil
	}
	o.cacheMu.Unlock()
	links, err := o.fetchDlinks(ctx, []int64{fsID})
	if err != nil {
		return baiduFileLink{}, err
	}
	link, ok := links[fsID]
	if !ok || link.url == "" {
		return baiduFileLink{}, fmt.Errorf("baidu: no download link for fs_id %d", fsID)
	}
	return link, nil
}

// fetchDlinks resolves dlinks for many fs_ids at once, chunked to
// baiduMetasBatch per request. A stale access token rejected mid-batch is
// refreshed and the batch retried once, like List does.
func (o *baiduClient) fetchDlinks(ctx context.Context, fsIDs []int64) (map[int64]baiduFileLink, error) {
	out := make(map[int64]baiduFileLink, len(fsIDs))
	for start := 0; start < len(fsIDs); start += baiduMetasBatch {
		end := start + baiduMetasBatch
		if end > len(fsIDs) {
			end = len(fsIDs)
		}
		links, err := o.fetchDlinkBatch(ctx, fsIDs[start:end])
		if err != nil && baiduAuthFailure(err) {
			if rerr := o.refreshToken(ctx); rerr != nil {
				return nil, rerr
			}
			links, err = o.fetchDlinkBatch(ctx, fsIDs[start:end])
		}
		if err != nil {
			return nil, err
		}
		for id, l := range links {
			out[id] = l
		}
	}
	return out, nil
}

// fetchDlinkBatch performs one filemetas call for a chunk of numeric fs_ids and
// caches every dlink it returns.
func (o *baiduClient) fetchDlinkBatch(ctx context.Context, fsIDs []int64) (map[int64]baiduFileLink, error) {
	ids := make([]string, len(fsIDs))
	for i, id := range fsIDs {
		ids[i] = strconv.FormatInt(id, 10)
	}
	params := url.Values{
		"method":       {"filemetas"},
		"access_token": {o.accessToken()},
		// fsids is a JSON array of NUMERIC ids, not path strings.
		"fsids": {"[" + strings.Join(ids, ",") + "]"},
		"dlink": {"1"},
	}
	u := baiduAPIBase + "/xpan/multimedia?" + params.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := o.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("baidu: filemetas: %w", err)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 10<<20))
	resp.Body.Close()
	if err != nil {
		return nil, fmt.Errorf("baidu: read filemetas response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, baiduAPIError("filemetas", resp.StatusCode, body)
	}
	var fr baiduFileMetasResponse
	if err := json.Unmarshal(body, &fr); err != nil {
		return nil, fmt.Errorf("baidu: parse filemetas response: %w", err)
	}
	if fr.Errno != 0 {
		return nil, baiduErrnoError("filemetas", fr.Errno, fr.ShowMsg, fr.RequestID)
	}
	now := time.Now()
	links := make(map[int64]baiduFileLink, len(fr.List))
	o.cacheMu.Lock()
	for _, e := range fr.List {
		if e.FsID == 0 || e.Dlink == "" {
			continue
		}
		link := baiduFileLink{url: e.Dlink, size: e.Size, cachedAt: now}
		o.dlinkCache[e.FsID] = link
		links[e.FsID] = link
	}
	o.cacheMu.Unlock()
	return links, nil
}

// invalidateDlink drops the cached dlink for an fs_id whose download just
// failed with a bad status (expired link or rotated token).
func (o *baiduClient) invalidateDlink(fsID int64) {
	o.cacheMu.Lock()
	delete(o.dlinkCache, fsID)
	o.cacheMu.Unlock()
}

func (o *baiduClient) Stat(ctx context.Context, p string) (RemoteEntry, error) {
	absPath := baiduAbsPath(p)
	if entry, _, ok := o.cachedPath(absPath); ok {
		return entry, nil
	}
	if err := o.ensureToken(ctx); err != nil {
		return RemoteEntry{}, err
	}
	name := path.Base(absPath)
	if name == "" || name == "/" || name == "." {
		return RemoteEntry{}, fmt.Errorf("baidu: not found: %s", p)
	}
	parent := path.Dir(absPath)
	// Fast path: one list request filtered by name, instead of paging (and
	// linearly scanning) an entire parent folder.
	entries, serr := o.searchDir(ctx, parent, name)
	if serr != nil && baiduAuthFailure(serr) {
		if rerr := o.refreshToken(ctx); rerr != nil {
			return RemoteEntry{}, rerr
		}
		entries, serr = o.searchDir(ctx, parent, name)
	}
	if serr == nil {
		for _, e := range entries {
			if e.Name == name {
				return e, nil
			}
		}
	}
	// The search matched nothing or the filtered call failed: keep the previous
	// full-parent paging as the authoritative fallback so Stat never regresses
	// on folders where the search parameter behaves oddly.
	entries, lerr := o.listPages(ctx, strings.TrimPrefix(parent, "/"))
	if lerr != nil {
		if serr != nil {
			return RemoteEntry{}, serr
		}
		return RemoteEntry{}, lerr
	}
	for _, e := range entries {
		if e.Name == name {
			return e, nil
		}
	}
	if serr != nil {
		return RemoteEntry{}, serr
	}
	return RemoteEntry{}, fmt.Errorf("baidu: not found: %s", p)
}

// searchDir asks the list endpoint for one folder filtered by a name keyword.
// Like listPages it caches every returned entry's fs_id.
func (o *baiduClient) searchDir(ctx context.Context, absParent, keyword string) ([]RemoteEntry, error) {
	params := url.Values{
		"method":       {"list"},
		"access_token": {o.accessToken()},
		"dir":          {absParent},
		"search":       {keyword},
		"limit":        {strconv.Itoa(baiduListLimit)},
		"start":        {"0"},
		"order":        {"name"},
		"order_type":   {"asc"},
		"web":          {"web"},
	}
	lr, err := o.listPageWithBackoff(ctx, params)
	if err != nil {
		return nil, err
	}
	out := make([]RemoteEntry, 0, len(lr.List))
	for _, e := range lr.List {
		entry := baiduEntryToRemote(e)
		o.rememberPath(e.Path, e.FsID, entry)
		out = append(out, entry)
	}
	return out, nil
}

func (o *baiduClient) Incomplete() bool { return o.incomplete }

func (o *baiduClient) Close() {}

// baiduObject is an opened Baidu file. It fetches content from the dlink on demand,
// supporting ReadAt via Range requests and Read as a sequential cursor over ReadAt.
type baiduObject struct {
	client *baiduClient
	fsID   int64
	mu     sync.Mutex // guards dlink across a refetch-on-expiry, and readOff
	dlink  string
	// readOff is the sequential-read cursor Read advances. The 2026-12 production
	// hang was a Read implemented as ReadAt(p, 0): io.Copy never saw progress or
	// EOF and downloaded the same head window into a scratch file forever.
	readOff int64
	size    int64
	http    *http.Client
	// baseCtx is the context Open was called with, and the cancellation root of
	// every Range request this object makes.
	//
	// Lifecycle audit (2026-12): a baiduObject never outlives the operation that
	// opened it. Playback goes through remotestream.Broker.ServeHTTP, which calls
	// dealer.OpenRemote(r.Context(), ...) — one fresh object per decoder range
	// request, streamed and Closed inside that same handler; r.Context() dies
	// exactly when the decoder disconnects, which is when the upstream reads MUST
	// stop. Scans and live indexing open per-file objects with the scan/request
	// context and describe the file within the same call, so propagating that
	// context is what lets a cancelled scan interrupt an in-flight Range at all
	// (the old http.NewRequest ignored cancellation entirely). Storing the raw
	// context is therefore correct for every caller; context.WithoutCancel would
	// only resurrect the hang this object exists to prevent. Each Range request
	// additionally layers its own baiduRangeTimeout, so a caller context without
	// a deadline can still not pin a socket open forever.
	baseCtx context.Context
}

// base returns the cancellation root for Range requests, tolerating objects
// built without Open (older tests) by falling back to Background.
func (o *baiduObject) base() context.Context {
	if o.baseCtx != nil {
		return o.baseCtx
	}
	return context.Background()
}

// baiduBadStatus marks a dlink rejection so ReadAt can tell "the link went stale"
// apart from a transport failure.
type baiduBadStatus struct{ code int }

func (e *baiduBadStatus) Error() string { return fmt.Sprintf("baidu: dlink returned %d", e.code) }

func (o *baiduObject) Read(p []byte) (int, error) {
	// Sequential cursor over ReadAt. The previous body was `return o.ReadAt(p, 0)`,
	// which never advanced and never returned io.EOF: every io.Copy against a Baidu
	// object looped forever on the head window. That was the 2026-12 production hang
	// (scratch tags-*.mp4 grew past 1 GiB while the goroutine sat in io.Copy).
	if len(p) == 0 {
		return 0, nil
	}
	o.mu.Lock()
	off := o.readOff
	o.mu.Unlock()
	if off >= o.size {
		return 0, io.EOF
	}
	// ReadAt fetches at most to size-1 and returns io.EOF once the window reaches the
	// end, so a read can never run past the object or loop.
	n, err := o.ReadAt(p, off)
	if n > 0 {
		o.mu.Lock()
		// Advance only from the offset this call read: concurrent Read calls are a
		// misuse of io.Reader, but the cursor must never rewind or double-count.
		if o.readOff == off {
			o.readOff = off + int64(n)
		}
		o.mu.Unlock()
	}
	return n, err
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
	n, err := o.tryRange(p, off, end)
	var bad *baiduBadStatus
	if errors.As(err, &bad) {
		// The dlink expired between Open and this read, or the access token was
		// rotated (Baidu rejects with 404/403): refetch the dlink once and retry.
		o.client.invalidateDlink(o.fsID)
		// Rooted at the object's base context so a cancelled operation stops the
		// refetch too; the retry below then rides the same root via tryRange.
		ctx, cancel := context.WithTimeout(o.base(), remoteListTimeout)
		link, rerr := o.client.dlinkFor(ctx, o.fsID)
		cancel()
		if rerr != nil {
			return n, fmt.Errorf("baidu: dlink rejected and refetch failed: %w (refetch: %v)", err, rerr)
		}
		o.mu.Lock()
		o.dlink = link.url
		o.mu.Unlock()
		return o.tryRange(p, off, end)
	}
	return n, err
}

// tryRange performs one Range request against the current dlink. Baidu only
// serves the content when the access_token rides along in the query string and
// the request identifies itself with the pan.baidu.com User-Agent.
//
// The request rides the object's base context (cancellation from the operation
// that opened it) plus a per-request baiduRangeTimeout: the old
// http.NewRequest bound neither, so a cancelled scan or a stalled CDN socket
// could not interrupt a read in flight — one leg of the 2026-12 hang.
func (o *baiduObject) tryRange(p []byte, off, end int64) (int, error) {
	ctx, cancel := context.WithTimeout(o.base(), baiduRangeTimeout)
	defer cancel()
	o.mu.Lock()
	dlink := o.dlink
	o.mu.Unlock()
	sep := "?"
	if strings.Contains(dlink, "?") {
		sep = "&"
	}
	u := dlink + sep + "access_token=" + url.QueryEscape(o.client.accessToken())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", off, end))
	req.Header.Set("User-Agent", "pan.baidu.com")
	resp, err := o.http.Do(req)
	if err != nil {
		return 0, fmt.Errorf("baidu: read %s: %w", dlink, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent && resp.StatusCode != http.StatusOK {
		return 0, &baiduBadStatus{code: resp.StatusCode}
	}
	return io.ReadFull(resp.Body, p[:end-off+1])
}

func (o *baiduObject) Close() error { return nil }

func (o *baiduObject) Size() int64 { return o.size }

// baiduEntryToRemote converts a Baidu API listing entry to the common RemoteEntry.
func baiduEntryToRemote(e struct {
	FsID           int64  `json:"fs_id"`
	Path           string `json:"path"`
	ServerFilename string `json:"server_filename"`
	IsDir          int    `json:"isdir"`
	Size           int64  `json:"size"`
	ServerMtime    int64  `json:"server_mtime"`
	ServerCtime    int64  `json:"server_ctime"`
}) RemoteEntry {
	return RemoteEntry{
		Path:  strings.TrimPrefix(e.Path, "/"),
		Name:  e.ServerFilename,
		IsDir: e.IsDir != 0,
		Size:  e.Size,
		Mtime: time.Unix(e.ServerMtime, 0),
	}
}

// baiduAbsPath prepends the root slash Baidu expects. The mount-relative path ""
// becomes "/", and "Music/Album" becomes "/Music/Album".
func baiduAbsPath(rel string) string {
	if rel == "" {
		return "/"
	}
	return "/" + rel
}

// baiduAPIError reports a non-200 answer. The body is usually a JSON error blob
// carrying errno (or error_code) / show_msg / request_id, surfaced verbatim so a
// failure can be matched against Baidu upstream logs; it is rune-truncated to
// keep audit lines sane.
func baiduAPIError(op string, status int, body []byte) error {
	text := strings.TrimSpace(string(body))
	if r := []rune(text); len(r) > 600 {
		text = string(r[:600]) + "…(truncated)"
	}
	return fmt.Errorf("baidu: %s returned %d: %s", op, status, text)
}

func baiduErrnoError(op string, errno int, showMsg string, requestID json.Number) error {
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
	case 31296:
		msg = "upstream internal error"
	}
	err := fmt.Errorf("baidu: %s errno %d: %s", op, errno, msg)
	// Carry the upstream fields verbatim when present: the 31296 forensics on
	// 2026-12-22 could only be pinned because show_msg/request_id survived.
	if showMsg != "" || requestID != "" {
		err = fmt.Errorf("%w; show_msg=%s, request_id=%s", err, showMsg, requestID)
	}
	return err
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

// mountedBaidu reads the stored OAuth token and creates a Baidu client. The client
// is rooted at the mount's remote_path, which is what makes a cloud scan index the
// picked folder instead of everything else in the account. Callers that work with
// explicit account-relative paths — live browse, on-demand indexing, the probe's
// root listing — are unaffected, since only ListTree consults the root.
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
	s.sourceMu.Lock()
	defer s.sourceMu.Unlock()
	s.saveBaiduTokenLocked(mountID, rc)
}

// saveBaiduTokenLocked is saveBaiduToken for callers that already hold sourceMu
// (Mount and TestMount run the probe under that lock).
func (s *Service) saveBaiduTokenLocked(mountID string, rc RemoteClient) {
	bc, ok := rc.(*baiduClient)
	if !ok {
		return
	}
	s.saveBaiduTokenValueLocked(mountID, bc.Token())
}

// persistBaiduTokenAsync schedules a token write taken from a snapshot the caller
// read outside any lock, off the response path: live browsing must not wait on
// sourceMu (a scan's commit phase holds it), and a token that lands late is
// merely refreshed again by the next operation.
func (s *Service) persistBaiduTokenAsync(mountID string, tok oauthToken) {
	go func() {
		s.sourceMu.Lock()
		defer s.sourceMu.Unlock()
		s.saveBaiduTokenValueLocked(mountID, tok)
	}()
}

// saveBaiduTokenValueLocked is saveBaiduTokenLocked for an already-decoded
// token; the caller must hold sourceMu.
func (s *Service) saveBaiduTokenValueLocked(mountID string, tok oauthToken) {
	if tok.AccessToken == "" || tok.RefreshToken == "" {
		return
	}
	data, err := json.Marshal(tok)
	if err != nil {
		return
	}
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
// Listing "" is the root: Stat("") used to pass path.Dir("") == "." to the
// API, which asks Baidu for "/." and is rejected with errno -7. The caller
// holds sourceMu (see Mount and TestMount), so the refreshed token is written
// back with the lock-free saver.
func (s *Service) probeBaidu(ctx context.Context, m Mount) error {
	client, err := s.mountedBaidu(m)
	if err != nil {
		return err
	}
	defer client.Close()
	defer s.saveBaiduTokenLocked(m.ID, client)
	probeCtx, cancel := context.WithTimeout(ctx, remoteProbeTimeout)
	defer cancel()
	if _, err := client.List(probeCtx, ""); err != nil {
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
	lower := strings.ToLower(msg)
	for _, needle := range []string{"connection", "dial", "timeout", "deadline exceeded", "no such host", "network is unreachable", "eof"} {
		if strings.Contains(lower, needle) {
			return "无法连接百度网盘，请检查网络"
		}
	}
	for _, needle := range []string{"invalid_grant", "invalid_token", "token expired", "token error", "missing access_token", "missing refresh token", "returned 401", "errno 31045", "unauthorized"} {
		if strings.Contains(lower, needle) {
			return "百度网盘授权已过期，请重新授权"
		}
	}
	if strings.Contains(lower, "errno") {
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

// BaiduClientToken returns the client's current token blob, including any
// refresh performed during a browse so the caller can persist it.
func BaiduClientToken(rc RemoteClient) (OAuthToken, bool) {
	bc, ok := rc.(*baiduClient)
	if !ok {
		return OAuthToken{}, false
	}
	return bc.Token(), true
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
