// Package webdav is a hand-written WebDAV client for remote music sources.
//
// It is deliberately narrow: it reads (OPTIONS/PROPFIND/HEAD/GET) and never
// writes, because a music source must not be able to delete or overwrite the
// user's library through the server. Everything it returns is either a path
// relative to the mounted folder or an error from the fixed taxonomy below, so
// the API layer can map failures to stable codes without parsing strings.
//
// Credentials never reach a URL. net/http formats request failures as
// `Get "http://user:pass@host/...": ...`, so a password carried in the URL
// would end up in an error string and from there in the activity log; the
// client rejects userinfo at construction and only ever calls SetBasicAuth.
package webdav

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Stable short names returned by Kind. The API layer persists these, so adding
// a name is fine but renaming one is a breaking change for stored alerts.
const (
	KindInvalidURL          = "invalid_url"
	KindTLSConfig           = "tls_config"
	KindAuth                = "auth"
	KindNotFound            = "not_found"
	KindForbidden           = "forbidden"
	KindUnreachable         = "unreachable"
	KindTLSUntrusted        = "tls_untrusted"
	KindRateLimited         = "rate_limited"
	KindMalformed           = "malformed"
	KindRangeUnsupported    = "range_unsupported"
	KindListingTooLarge     = "listing_too_large"
	KindPathEscape          = "path_escape"
	KindInsufficientStorage = "insufficient_storage"
	KindUnknown             = "unknown"
)

// Error is the only error type this package raises for protocol work. Kind
// carries the stable bucket above; Status and RetryAfter let the caller react
// without re-reading the response (which it no longer has).
type Error struct {
	Kind       string
	Op         string
	Status     int
	RetryAfter time.Duration
	Path       string
	Message    string
	cause      error
}

func (e *Error) Error() string {
	var b strings.Builder
	b.WriteString("webdav: ")
	if e.Op != "" {
		b.WriteString(e.Op)
		b.WriteString(": ")
	}
	if e.Message != "" {
		b.WriteString(e.Message)
	} else if e.cause != nil {
		b.WriteString(e.cause.Error())
	} else {
		b.WriteString(e.Kind)
	}
	// Path is always mount-relative and never carries userinfo, so it is safe
	// to echo; the absolute URL is not.
	if e.Path != "" {
		b.WriteString(" [")
		b.WriteString(e.Path)
		b.WriteString("]")
	}
	if e.Status != 0 {
		b.WriteString(" (HTTP ")
		b.WriteString(strconv.Itoa(e.Status))
		b.WriteString(")")
	}
	return b.String()
}

// Unwrap exposes the transport failure for errors.Is on io.EOF, context.Cause
// and friends without letting the raw net/http text (which embeds the request
// URL) become the whole message.
func (e *Error) Unwrap() error { return e.cause }

// Is matches on Kind so a sentinel identifies every error of its bucket, and so
// the kind survives being wrapped again by the caller.
func (e *Error) Is(target error) bool {
	t, ok := target.(*Error)
	return ok && t.Kind == e.Kind
}

// sentinel builds the package-level error values callers compare against.
func sentinel(kind, msg string) *Error { return &Error{Kind: kind, Message: msg} }

var (
	// ErrInvalidURL rejects a BaseURL that could not be used safely: no scheme,
	// no host, or a userinfo/query/fragment that would leak into logs.
	ErrInvalidURL = sentinel(KindInvalidURL, "invalid WebDAV endpoint configuration")
	// ErrTLSConfig covers a TLS mode the client refuses to guess, most often a
	// pin that is not base64 of 32 raw bytes.
	ErrTLSConfig = sentinel(KindTLSConfig, "invalid TLS mode or certificate pin")
	// ErrAuth is 401/403: credentials are wrong or absent. Never retried, so a
	// locked-out account is not provoked by our backoff.
	ErrAuth = sentinel(KindAuth, "authentication failed")
	// ErrNotFound is 404; 409 is folded in because several gateways answer
	// PROPFIND on a vanished collection with Conflict instead.
	ErrNotFound = sentinel(KindNotFound, "path not found on the server")
	// ErrForbidden is a live server refusing the operation itself, such as a
	// Depth:1 PROPFIND the gateway will not serve.
	ErrForbidden = sentinel(KindForbidden, "operation not allowed by the server")
	// ErrUnreachable is a dial, TLS or timeout failure, plus the 5xx family:
	// to the library scanner an offline NAS and a 502 gateway look the same.
	ErrUnreachable = sentinel(KindUnreachable, "server unreachable or timed out")
	// ErrTLSUntrusted is an x509 failure or a certificate pin mismatch; the user
	// must decide to re-pin, so we never downgrade on our own.
	ErrTLSUntrusted = sentinel(KindTLSUntrusted, "server certificate not trusted")
	// ErrRateLimited is 429 or 503 with a Retry-After hint.
	ErrRateLimited = sentinel(KindRateLimited, "server is rate limiting requests")
	// ErrMalformed is a body we could not parse as WebDAV XML, or a status line
	// that contradicts the protocol.
	ErrMalformed = sentinel(KindMalformed, "malformed WebDAV response")
	// ErrRangeUnsupported means the server ignored a Range request. Accepting
	// the truncated body instead would hand the decoder a short FLAC/WAV stream
	// and produce silent corruption, so it is a hard error.
	ErrRangeUnsupported = sentinel(KindRangeUnsupported, "server does not support byte ranges")
	// ErrListingTooLarge guards memory: a share that points at a whole disk
	// would otherwise materialise millions of entries in one listing.
	ErrListingTooLarge = sentinel(KindListingTooLarge, "directory listing too large")
	// ErrPathEscape means the server answered with something outside the mounted
	// folder. We later feed the relative path to filepath.Join on our side, so
	// an unvalidated ".." here is a write-outside-the-cache bug, not cosmetic.
	ErrPathEscape = sentinel(KindPathEscape, "server returned a path outside the mounted folder")
	// ErrInsufficientStorage is 507: the server refused the listing because it would
	// exceed its own storage or memory quota. Distinct from a generic 500 so the
	// operator can see "the NAS is full" rather than "server error".
	ErrInsufficientStorage = sentinel(KindInsufficientStorage, "server has insufficient storage")
)

// newError builds a classified error carrying the operation and mount-relative
// path for the operator-facing message.
func newError(kind, op, path, message string) *Error {
	return &Error{Kind: kind, Op: op, Path: path, Message: message}
}

// wrapError keeps the cause for errors.Is/As chains while replacing the text;
// the cause of a transport failure embeds the URL, so Message must be set.
func wrapError(kind, op, path, message string, cause error) *Error {
	return &Error{Kind: kind, Op: op, Path: path, Message: message, cause: cause}
}

// statusError maps an HTTP status to the taxonomy. op and path describe the
// request for the message only.
func statusError(op string, status int, header http.Header, path string) *Error {
	e := &Error{Op: op, Status: status, Path: path}
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		// 403 also means "Depth:1 refused"; callers that care inspect Status
		// through errors.As before deciding to degrade.
		e.Kind = KindAuth
		e.Message = "server rejected the credentials"
	case status == http.StatusNotFound || status == http.StatusConflict || status == http.StatusGone:
		e.Kind = KindNotFound
		e.Message = "no such file or collection"
	case status == http.StatusRequestedRangeNotSatisfiable:
		e.Kind = KindRangeUnsupported
		e.Message = "requested range is not satisfiable"
	case status == http.StatusTooManyRequests || status == http.StatusServiceUnavailable:
		e.Kind = KindRateLimited
		e.Message = "server asked us to back off"
		e.RetryAfter = parseRetryAfter(header, time.Now())
	case status == http.StatusInsufficientStorage:
		e.Kind = KindInsufficientStorage
		e.Message = "server has insufficient storage"
	case status >= 500:
		e.Kind = KindUnreachable
		e.Message = "server error"
	case status >= 400:
		e.Kind = KindForbidden
		e.Message = "request refused"
	default:
		e.Kind = KindMalformed
		e.Message = "unexpected status"
	}
	return e
}

// parseRetryAfter accepts both RFC 7231 forms. Values above maxRetryWait are
// clamped: a NAS that says "retry in 3600s" would otherwise park a scan.
func parseRetryAfter(h http.Header, now time.Time) time.Duration {
	const maxRetryWait = 10 * time.Second
	v := strings.TrimSpace(h.Get("Retry-After"))
	if v == "" {
		return 0
	}
	if secs, err := strconv.ParseInt(v, 10, 64); err == nil {
		if secs < 0 {
			return 0
		}
		return clampWait(time.Duration(secs)*time.Second, maxRetryWait)
	}
	if when, err := http.ParseTime(v); err == nil {
		if d := when.Sub(now); d > 0 {
			return clampWait(d, maxRetryWait)
		}
	}
	return 0
}

func clampWait(d, max time.Duration) time.Duration {
	if d > max {
		return max
	}
	return d
}

// Kind reports the stable bucket name for err. It returns "" for a nil error so
// callers can pass whatever they have, and KindUnknown for errors from outside
// this package rather than inventing a code for someone else's failure.
func Kind(err error) string {
	if err == nil {
		return ""
	}
	var e *Error
	if errors.As(err, &e) && e.Kind != "" {
		return e.Kind
	}
	return KindUnknown
}
