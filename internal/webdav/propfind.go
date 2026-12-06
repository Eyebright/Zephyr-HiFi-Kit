package webdav

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Entry is one resource as the server described it.
//
// Path is mount-relative (no leading slash; "" is the mounted folder itself) so
// the caller can hand it to filepath.Join under a cache root: an absolute server
// path or one containing ".." is rejected before it ever reaches here.
type Entry struct {
	Path  string
	Name  string
	IsDir bool
	// Size is getcontentlength; 0 for directories and when the server omits it.
	Size int64
	// Mtime is getlastmodified at second resolution, or the zero time when the
	// server omitted it or sent something unparseable.
	Mtime time.Time
	ETag  string
}

// row is a parsed <response> plus the two verdicts callers branch on.
type row struct {
	entry   Entry
	rel     string
	failed  bool // row-level Status is not 2xx
	escaped bool // href resolves outside the mount
}

type multistatus struct {
	XMLName   xml.Name     `xml:"multistatus"`
	Responses []xsResponse `xml:"response"`
}

type xsResponse struct {
	Href     string       `xml:"href"`
	Status   string       `xml:"status"`
	PropStat []xsPropStat `xml:"propstat"`
	// Prop covers the servers that put properties straight under <response>. That
	// is non-standard, but rejecting it would read a real folder as empty.
	Prop xsProp `xml:"prop"`
}

type xsPropStat struct {
	Status string `xml:"status"`
	Prop   xsProp `xml:"prop"`
}

// The tags carry no namespace, which in encoding/xml means "match this local name
// under any namespace". WebDAV requires DAV: and servers emit it inconsistently;
// a qualified tag would silently match nothing on the ones that differ, and the
// symptom is an album with no tracks rather than an error.
type xsProp struct {
	ContentLength string         `xml:"getcontentlength"`
	ContentType   string         `xml:"getcontenttype"`
	LastModified  string         `xml:"getlastmodified"`
	ETag          string         `xml:"getetag"`
	DisplayName   string         `xml:"displayname"`
	ResourceType  xsResourceType `xml:"resourcetype"`
}

// xsResourceType keeps the child element names rather than declaring one field per
// type: only the presence of <collection/> matters, and a bool cannot distinguish
// "absent" from "present and empty".
type xsResourceType struct {
	Members []xml.Name `xml:",any"`
}

func (t xsResourceType) isCollection() bool {
	for _, m := range t.Members {
		if strings.EqualFold(m.Local, "collection") {
			return true
		}
	}
	return false
}

// List returns the children of dir sorted by Path. dir "" is the mounted folder.
//
// The directory's own row is dropped so the result is exactly "what is inside": an
// empty folder is an empty slice and a missing folder is ErrNotFound, which are two
// different things to a library scan.
func (c *Client) List(ctx context.Context, dir string) ([]Entry, error) {
	entries, _, err := c.listOne(ctx, dir, true)
	return entries, err
}

// Tree walk budgets. ListingMax bounds one directory; these bound the whole walk,
// because a source mounted on an entire disk would otherwise keep the scan loop
// running for hours and materialise millions of rows. Hitting a budget marks the
// walk incomplete, which is the same signal a failed folder gives: the caller may
// add and update rows but must not delete anything.
const (
	maxTreeDirs  = 20000
	maxTreeFiles = 200000
)

// ListTree walks the mounted folder with one Depth:1 PROPFIND per directory,
// calling fn for every non-directory entry, and returns how many it visited.
//
// The walk is breadth-first and sequential on purpose: a NAS behind a gigabit LAN
// serves a serial PROPFIND per folder happily, while unbounded parallel listings on
// a spinning-disk box turn a scan into a self-inflicted outage.
//
// A folder that cannot be listed does not abort the walk. Its subtree is skipped,
// Incomplete becomes true, and the returned error carries the first failure's kind
// so the caller still maps it correctly. An error from fn stops the walk at once
// and is returned unwrapped, so the caller's own error survives errors.Is.
func (c *Client) ListTree(ctx context.Context, fn func(Entry) error) (int, error) {
	c.mu.Lock()
	c.incomplete = false
	c.mu.Unlock()

	visited := 0
	dirs := 0
	problems := 0
	var firstKind string
	queue := []string{""}
	// A server that exports symlinks can present a folder as its own ancestor.
	// Without this guard the walk never ends and the library scan hangs forever.
	seen := map[string]bool{"": true}

	for head := 0; head < len(queue); head++ {
		if err := ctx.Err(); err != nil {
			return visited, wrapError(KindUnreachable, "walk", queue[head], "walk cancelled", err)
		}
		dir := queue[head]
		entries, incomplete, err := c.listOne(ctx, dir, false)
		if err != nil {
			problems++
			if firstKind == "" {
				firstKind = Kind(err)
			}
			c.markIncomplete()
			continue
		}
		if incomplete {
			problems++
			c.markIncomplete()
		}
		dirs++
		for _, e := range entries {
			if e.IsDir {
				if seen[e.Path] {
					continue
				}
				seen[e.Path] = true
				queue = append(queue, e.Path)
				continue
			}
			visited++
			if ferr := fn(e); ferr != nil {
				return visited, ferr
			}
			if visited >= maxTreeFiles {
				c.markIncomplete()
				return visited, nil
			}
		}
		if dirs >= maxTreeDirs {
			c.markIncomplete()
			return visited, nil
		}
	}
	if problems > 0 {
		return visited, walkIncompleteError(firstKind, problems)
	}
	return visited, nil
}

// listOne lists one directory. In strict mode (List) a bad row fails the call,
// because the caller asked for this folder specifically. In walk mode (ListTree) the
// row is dropped and incomplete is reported, so one unreadable subfolder does not
// cost the rest of the tree.
func (c *Client) listOne(ctx context.Context, dir string, strict bool) (entries []Entry, incomplete bool, err error) {
	want, ok := cleanRel(dir)
	if !ok {
		return nil, false, newError(KindPathEscape, "list", dir, "path escapes the mounted folder")
	}
	rows, perr := c.propfindRows(ctx, "list", want, "1", true)
	if perr != nil {
		if isDepthRejection(perr) {
			recovered, recIncomplete, derr := c.degradeDepth0(ctx, want, nil, perr)
			if derr != nil {
				return nil, false, derr
			}
			return recovered, recIncomplete, nil
		}
		return nil, false, perr
	}
	var dropped []row
	for _, r := range rows {
		switch {
		case r.escaped:
			if strict {
				return nil, false, newError(KindPathEscape, "list", want, "server returned a path outside the mounted folder")
			}
			incomplete = true
		case r.failed:
			// The href is still usable, which is what the Depth:0 degrade needs.
			dropped = append(dropped, r)
		case r.rel == want:
			// the directory itself
		default:
			entries = append(entries, r.entry)
		}
	}
	if len(dropped) > 0 {
		recovered, recIncomplete, derr := c.degradeDepth0(ctx, want, dropped, nil)
		if derr != nil {
			if strict {
				return nil, false, derr
			}
			incomplete = true
		} else {
			entries = append(entries, recovered...)
			incomplete = incomplete || recIncomplete
		}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })
	return entries, incomplete, nil
}

// propfindRows issues one PROPFIND and parses its multistatus.
func (c *Client) propfindRows(ctx context.Context, op, rel, depth string, dir bool) ([]row, error) {
	resp, err := c.send(ctx, request{
		op:       op,
		method:   "PROPFIND",
		rel:      rel,
		dir:      dir,
		depth:    depth,
		body:     propfindBody,
		keepBody: true,
	})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	// One byte above the cap, so an over-sized body is detected instead of being
	// parsed as a truncated document that looks complete.
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxListingBody+1))
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, wrapError(KindUnreachable, op, rel, "listing interrupted", ctxErr)
		}
		return nil, wrapError(KindUnreachable, op, rel, "reading listing failed", err)
	}
	if int64(len(data)) > maxListingBody {
		return nil, newError(KindListingTooLarge, op, rel, "listing body exceeds the 64 MiB cap")
	}
	if resp.StatusCode >= 400 {
		// A rejected Depth:1 may still carry the child hrefs. If it does not parse,
		// report the status rather than the parse error: the status is the truth.
		rows, perr := c.rowsFrom(op, rel, data)
		if perr != nil || len(rows) == 0 {
			return nil, statusError(op, resp.StatusCode, resp.Header, rel)
		}
		return rows, nil
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusMultiStatus {
		return nil, statusError(op, resp.StatusCode, resp.Header, rel)
	}
	return c.rowsFrom(op, rel, data)
}

// rowsFrom parses a multistatus body into rows and applies the entry-count cap. The
// requested rel is needed because an href that does not start under the mount is only
// usable when it is an alias of the resource we asked about.
func (c *Client) rowsFrom(op, rel string, data []byte) ([]row, error) {
	responses, err := parseMultistatus(op, data)
	if err != nil {
		return nil, err
	}
	if len(responses) > c.listMax {
		return nil, newError(KindListingTooLarge, op, "", "listing reports more than "+strconv.Itoa(c.listMax)+" entries")
	}
	rows := make([]row, 0, len(responses))
	for _, xr := range responses {
		rows = append(rows, c.buildRow(xr, rel))
	}
	return rows, nil
}

// parseMultistatus accepts a <multistatus> document and the single <response> body
// that some servers return for a Depth:0 PROPFIND with status 200.
func parseMultistatus(op string, data []byte) ([]xsResponse, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, newError(KindMalformed, op, "", "PROPFIND body is empty")
	}
	root, err := xmlRootName(data)
	if err != nil {
		return nil, wrapError(KindMalformed, op, "", "PROPFIND body is not XML", err)
	}
	switch root.Local {
	case "multistatus":
		var ms multistatus
		if err := xml.Unmarshal(data, &ms); err != nil {
			return nil, wrapError(KindMalformed, op, "", "malformed multistatus", err)
		}
		return ms.Responses, nil
	case "response":
		var one xsResponse
		if err := xml.Unmarshal(data, &one); err != nil {
			return nil, wrapError(KindMalformed, op, "", "malformed PROPFIND response", err)
		}
		return []xsResponse{one}, nil
	default:
		// A captive portal or a sign-in page parses cleanly and would otherwise be
		// reported as a healthy, empty folder: the most destructive misreading
		// this client could make.
		return nil, newError(KindMalformed, op, "", "PROPFIND body root is <"+root.Local+">, not multistatus")
	}
}

func xmlRootName(data []byte) (xml.Name, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	for {
		tok, err := dec.Token()
		if err != nil {
			return xml.Name{}, err
		}
		if se, ok := tok.(xml.StartElement); ok {
			return se.Name, nil
		}
	}
}

// buildRow decides the directory question from three independent signals.
//
// None of them can be trusted alone: mod_dav and many Android clients omit
// <resourcetype/>, several gateways strip the trailing slash from hrefs, and some
// backends report "httpd/unix-directory" as the only clue. The OR is cheap because a
// false directory just means listing an empty folder, while a false file stops the
// walk and loses a subtree.
func (c *Client) buildRow(xr xsResponse, want string) row {
	r := row{}
	if code, ok := statusOf(xr.Status); ok && (code < 200 || code > 299) {
		r.failed = true
	}
	rel, dirSlash, ok := c.toRel(xr.Href, want)
	if !ok {
		r.escaped = true
		return r
	}
	r.rel = rel
	props := mergeProps(xr)
	e := Entry{Path: rel}
	e.IsDir = dirSlash || props.ResourceType.isCollection() ||
		strings.EqualFold(strings.TrimSpace(props.ContentType), "httpd/unix-directory")
	if rel == "" {
		if base := path.Base(c.mount); base != "/" && base != "." {
			e.Name = base
		}
	} else {
		e.Name = path.Base(rel)
	}
	if e.Name == "" {
		e.Name = strings.TrimSpace(props.DisplayName)
	}
	if e.IsDir {
		// Servers report a directory's length as 1 or as the entry count; either
		// way it is meaningless and would look like a one-byte track.
		return r.with(e)
	}
	if n, err := strconv.ParseInt(strings.TrimSpace(props.ContentLength), 10, 64); err == nil && n > 0 {
		e.Size = n
	}
	e.Mtime = parseHTTPDate(props.LastModified)
	e.ETag = normalizeETag(props.ETag)
	return r.with(e)
}

func (r row) with(e Entry) row { r.entry = e; return r }

// mergeProps unions the properties of every 2xx <propstat>, earliest value winning.
// A server that splits allprop across two propstat blocks (one 200, one 404 for a
// name it does not support) must not lose the properties that did come back.
func mergeProps(xr xsResponse) xsProp {
	var out xsProp
	take := func(p xsProp) {
		if out.ContentLength == "" {
			out.ContentLength = p.ContentLength
		}
		if out.ContentType == "" {
			out.ContentType = p.ContentType
		}
		if out.LastModified == "" {
			out.LastModified = p.LastModified
		}
		if out.ETag == "" {
			out.ETag = p.ETag
		}
		if out.DisplayName == "" {
			out.DisplayName = p.DisplayName
		}
		if len(out.ResourceType.Members) == 0 && len(p.ResourceType.Members) > 0 {
			out.ResourceType.Members = p.ResourceType.Members
		}
	}
	for _, ps := range xr.PropStat {
		if code, ok := statusOf(ps.Status); ok && (code < 200 || code > 299) {
			continue
		}
		take(ps.Prop)
	}
	take(xr.Prop)
	return out
}

// toRel resolves an href to a mount-relative path, also reporting the
// trailing-slash hint and whether the href tried to leave the mount.
//
// The strip is anchored on the client's own mount path, not on "/": Nextcloud and
// ownCloud answer "/remote.php/dav/files/user/音乐/..." while the configured BaseURL
// already carries "/remote.php/dav/files/user". Assuming a root of "/" would turn
// every real path into a bogus escape, and trusting the href blindly would hand the
// caller a server-absolute path that escapes the cache root on the next Join.
//
// want is the mount-relative path this response was asked about; it is what makes an
// aliased href usable, and it is never taken from the server.
func (c *Client) toRel(href, want string) (rel string, dirSlash, ok bool) {
	s := strings.TrimSpace(href)
	if s == "" {
		return "", false, false
	}
	// Escapes belong to the server, so decode before comparing: an href of
	// "/%2E%2E/x" is traversal that a text prefix match would wave through.
	if dec, err := url.PathUnescape(s); err == nil {
		s = dec
	}
	if i := strings.Index(s, "://"); i >= 0 {
		if u, err := url.Parse(s); err == nil && u.Path != "" {
			s = u.Path
		}
	} else if strings.HasPrefix(s, "//") {
		j := strings.IndexByte(s[2:], '/')
		if j < 0 {
			return "", false, false
		}
		s = s[2+j:]
	}
	dirSlash = strings.HasSuffix(s, "/")
	s = strings.TrimRight(s, "/")
	if s == "" {
		s = "/"
	}
	if !strings.HasPrefix(s, "/") {
		// A relative href can only be relative to the folder we asked about.
		s = joinAbs(c.mount, s)
	}
	if tail, hit := stripPathPrefix(s, c.mount); hit {
		clean, valid := cleanRel(tail)
		return clean, dirSlash, valid
	}
	// Alias case: the server answers under a second name for the same resource, which
	// happens when a reverse proxy exposes an internal path. Anchor on the last segment
	// of what was asked for, not of the mount: a Nextcloud instance mounted at
	// "/music" can describe "/music/album" as "/remote.php/dav/files/u/album", and the
	// segment an alias always keeps is the one the request named.
	if anchor := path.Base(joinAbs(c.mount, want)); anchor != "" && anchor != "/" && anchor != "." {
		if i := strings.Index(s, "/"+anchor+"/"); i >= 0 {
			clean, valid := cleanRel(joinRel(want, s[i+len(anchor)+2:]))
			return clean, dirSlash, valid
		}
		if strings.HasSuffix(s, "/"+anchor) {
			return want, dirSlash, true
		}
	}
	return "", dirSlash, false
}

// joinRel appends a listing remainder to the requested path, keeping both in
// mount-relative form.
func joinRel(want, rest string) string {
	if want == "" {
		return rest
	}
	if rest == "" {
		return want
	}
	return want + "/" + rest
}

// stripPathPrefix removes an absolute path prefix on a segment boundary, so
// "/dav/music" does not match "/dav/musicbox".
func stripPathPrefix(s, prefix string) (string, bool) {
	prefix = strings.TrimSuffix(prefix, "/")
	if prefix == "" {
		return strings.TrimPrefix(s, "/"), true
	}
	if s == prefix {
		return "", true
	}
	if strings.HasPrefix(s, prefix+"/") {
		return s[len(prefix)+1:], true
	}
	return "", false
}

// statusOf reads the numeric code from "HTTP/1.1 424 Failed Dependency" and
// tolerates the bare "424" a couple of servers emit.
// The status line has three fields ("HTTP/1.1 424 Failed Dependency") and a few
// servers write only the code, so the code is taken as the field after "HTTP/..."
// rather than by position from the end: trimming from the front is what turns
// "HTTP/1.0 424 Failed Dependency" into 424 instead of into the word "HTTP".
func statusOf(status string) (int, bool) {
	fields := strings.Fields(status)
	if len(fields) == 0 {
		return 0, false
	}
	code := fields[0]
	if strings.HasPrefix(strings.ToLower(code), "http/") {
		if len(fields) < 2 {
			return 0, false
		}
		code = fields[1]
	}
	n, err := strconv.Atoi(code)
	if err != nil || n < 100 || n > 599 {
		return 0, false
	}
	return n, true
}

// dateLayouts covers what servers actually send. RFC1123 is the only one the
// protocol requires; the rest keep a listing usable instead of discarding a folder
// because one date was ISO 8601.
var dateLayouts = []string{
	time.RFC1123,
	"Mon, 2 Jan 2006 15:04:05 MST",
	time.RFC1123Z,
	time.RFC3339Nano,
	time.RFC3339,
	"2006-01-02T15:04:05",
	"2006-01-02 15:04:05",
	"2006-01-02",
}

// parseHTTPDate returns the zero time rather than an error: a missing or broken
// mtime must not fail a listing, it only costs the scanner its mtime shortcut and
// forces one re-probe of that file.
func parseHTTPDate(v string) time.Time {
	v = strings.TrimSpace(v)
	if v == "" {
		return time.Time{}
	}
	// http.ParseTime is the protocol's own RFC1123/RFC850/asctime reader.
	if t, err := http.ParseTime(v); err == nil {
		return t.UTC()
	}
	for _, layout := range dateLayouts {
		if t, err := time.Parse(layout, v); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}

// normalizeETag strips quotes and the weak prefix so a stored ETag still matches
// what the server will accept in If-Match later.
func normalizeETag(v string) string {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "W/")
	return strings.Trim(v, `"`)
}

// isDepthRejection recognises the ways a server says "I will not do Depth:1" while
// still telling us what it contains: a failed dependency on the child properties (424)
// and the storage guard some appliances use when a listing would be large (507).
//
// A 403 is deliberately absent. When the refused body carried the child hrefs they come
// back as rows and are re-probed individually; when it carried an HTML error page
// instead, the only reading that fits is "you are not allowed here", and sending a second
// request of a different shape to a locked account is how a home NAS ends up rate
// limiting the whole server.
func isDepthRejection(err error) bool {
	var e *Error
	return errors.As(err, &e) &&
		(e.Status == http.StatusFailedDependency || e.Status == http.StatusInsufficientStorage)
}

// degradeDepth0 rebuilds a listing without a working Depth:1.
//
// First the folder is confirmed with a Depth:0 request: without that, a vanished
// folder would be reported as a capability problem and the source would look healthy
// while returning nothing. Then the member hrefs that the refused response still
// carried are re-probed one at a time, bounded by depth0ChildLimit, because a
// 50000-entry folder would otherwise convert one failed PROPFIND into 50000 requests
// against a server that has already said it is struggling.
func (c *Client) degradeDepth0(ctx context.Context, want string, dropped []row, cause error) (entries []Entry, incomplete bool, err error) {
	if _, serr := c.Stat(ctx, want); serr != nil {
		return nil, false, serr
	}
	if len(dropped) == 0 {
		if cause != nil {
			return nil, false, cause
		}
		return nil, false, nil
	}
	if len(dropped) > depth0ChildLimit {
		dropped, incomplete = dropped[:depth0ChildLimit], true
	}
	for _, r := range dropped {
		if cerr := ctx.Err(); cerr != nil {
			return entries, true, wrapError(KindUnreachable, "list", want, "listing interrupted", cerr)
		}
		rows, perr := c.propfindRows(ctx, "list-child", r.rel, "0", false)
		if perr != nil {
			incomplete = true
			continue
		}
		found := false
		for _, cr := range rows {
			if cr.failed || cr.escaped || cr.rel != r.rel {
				continue
			}
			entries = append(entries, cr.entry)
			found = true
			break
		}
		if !found {
			incomplete = true
		}
	}
	return entries, incomplete, nil
}

// walkIncompleteError keeps the first failure's kind so the API layer still maps a
// partially scanned tree to "auth" or "unreachable" instead of a code nobody knows.
func walkIncompleteError(kind string, problems int) *Error {
	if kind == "" || kind == KindUnknown {
		kind = KindForbidden
	}
	return &Error{
		Kind:    kind,
		Op:      "walk",
		Message: "listing incomplete: " + strconv.Itoa(problems) + " folder(s) could not be read",
	}
}
