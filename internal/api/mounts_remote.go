package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"hifihub/server/internal/library"
	"hifihub/server/internal/remotestream"
	"hifihub/server/internal/webdav"
	"hifihub/server/internal/zatserver"
)

// Remote source endpoints: the settings page's "test connection" and folder picker.
//
// Two rules shape every handler here. Credentials go in and never come out — the browse
// answers carry paths and sizes only — and a failure is reported with a stable code, so
// the page can explain a wrong password differently from a dead NAS instead of showing
// one red box that says "failed".

// remoteRequestTimeout bounds a human-triggered remote call. The client itself retries a
// failed listing with backoff, so without this a hung gateway could occupy the handler for
// minutes; 45 seconds is long enough for a slow cloud drive to answer once and short enough
// that the dialog still feels live.
const remoteRequestTimeout = 45 * time.Second

// remoteListingBody is the browse/test answer: the listing plus an explicit ok, so the
// page never has to infer success from an empty entries array (an empty folder is a
// perfectly good folder).
type remoteListingBody struct {
	OK bool `json:"ok"`
	library.RemoteListing
}

// remoteBrowseRequest accepts the same fields as adding a source, plus the directory to
// list. The password is read from here and used for exactly one request; it is never
// stored, echoed, or logged.
type remoteBrowseRequest struct {
	library.AddMountRequest
	Dir string `json:"dir"`
}

func (a *API) testRemoteMount(w http.ResponseWriter, r *http.Request) {
	if a.lib == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "媒体库未启用")
		return
	}
	var req remoteBrowseRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_json", err.Error(), "")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), remoteRequestTimeout)
	defer cancel()
	listing, err := a.lib.TestRemoteConnection(ctx, req.AddMountRequest)
	if err != nil {
		writeRemoteError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, remoteListingBody{OK: true, RemoteListing: listing})
}

func (a *API) browseRemoteMount(w http.ResponseWriter, r *http.Request) {
	if a.lib == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "媒体库未启用")
		return
	}
	var req remoteBrowseRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_json", err.Error(), "")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), remoteRequestTimeout)
	defer cancel()
	listing, err := a.lib.BrowseRemote(ctx, req.AddMountRequest, req.Dir)
	if err != nil {
		writeRemoteError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, remoteListingBody{OK: true, RemoteListing: listing})
}

// browseMount lists a saved source, which is what lets the settings page check what an
// existing WebDAV music folder contains without the user retyping the password.
func (a *API) browseMount(w http.ResponseWriter, r *http.Request) {
	if a.lib == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "媒体库未启用")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), remoteRequestTimeout)
	defer cancel()
	listing, err := a.lib.BrowseMount(ctx, r.PathValue("id"), r.URL.Query().Get("dir"))
	if err != nil {
		writeRemoteError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, remoteListingBody{OK: true, RemoteListing: listing})
}

// writeRemoteError maps a remote failure onto an HTTP status, a stable code, and the one
// Chinese sentence the library already wrote for the operator.
func writeRemoteError(w http.ResponseWriter, err error) {
	status, code := remoteErrorStatus(err)
	writeErrorCode(w, status, code, library.RemoteDetail(err))
}

// remoteErrorStatus is the classification table. Codes are matched one-for-one against
// i18n-errors.js by TestRemoteErrorCodesAreTranslated, so adding a case here without the
// dictionary entry fails the build.
func remoteErrorStatus(err error) (int, string) {
	if library.IsRemoteConfigError(err) {
		return http.StatusBadRequest, remoteCodeInvalidInput
	}
	switch webdav.Kind(err) {
	case webdav.KindInvalidURL:
		return http.StatusBadRequest, remoteCodeInvalidURL
	case webdav.KindTLSConfig:
		return http.StatusBadRequest, remoteCodeTLSConfig
	case webdav.KindAuth:
		// 400 rather than 401: 401 would describe this server's own authentication,
		// and a client that retried with a prompt would loop.
		return http.StatusBadRequest, remoteCodeAuth
	case webdav.KindNotFound:
		return http.StatusNotFound, remoteCodeNotFound
	case webdav.KindForbidden:
		return http.StatusBadRequest, remoteCodeForbidden
	case webdav.KindPathEscape:
		return http.StatusBadGateway, remoteCodePathEscape
	case webdav.KindListingTooLarge:
		return http.StatusBadRequest, remoteCodeListingTooLarge
	case webdav.KindRangeUnsupported:
		return http.StatusBadRequest, remoteCodeRangeUnsupported
	case webdav.KindMalformed:
		return http.StatusBadGateway, remoteCodeMalformed
	case webdav.KindTLSUntrusted:
		return http.StatusBadGateway, remoteCodeTLSUntrusted
	case webdav.KindRateLimited:
		return http.StatusTooManyRequests, remoteCodeRateLimited
	case webdav.KindInsufficientStorage:
		return http.StatusInsufficientStorage, remoteCodeInsufficientStorage
	case webdav.KindUnreachable:
		return http.StatusBadGateway, remoteCodeUnreachable
	}
	if errors.Is(err, library.ErrCredentialUnreadable) {
		return http.StatusConflict, remoteCodeCredentialUnreadable
	}
	return http.StatusBadGateway, remoteCodeFailed
}

// Stable codes for the remote-source taxonomy. Declared as constants rather than inline
// strings because they appear in two places (the table above and the dictionary) and a
// typo must be a compile error, not a mystery untranslated message.
const (
	remoteCodeInvalidURL           = "remote_invalid_url"
	remoteCodeTLSConfig            = "remote_tls_config"
	remoteCodeAuth                 = "remote_auth_failed"
	remoteCodeNotFound             = "remote_not_found"
	remoteCodeForbidden            = "remote_forbidden"
	remoteCodePathEscape           = "remote_path_escape"
	remoteCodeListingTooLarge      = "remote_listing_too_large"
	remoteCodeRangeUnsupported     = "remote_range_unsupported"
	remoteCodeMalformed            = "remote_malformed"
	remoteCodeTLSUntrusted         = "remote_tls_untrusted"
	remoteCodeRateLimited          = "remote_rate_limited"
	remoteCodeInsufficientStorage  = "remote_insufficient_storage"
	remoteCodeUnreachable          = "remote_unreachable"
	remoteCodeCredentialUnreadable = "remote_credential_unreadable"
	remoteCodeFailed               = "remote_source_failed"
	remoteCodeInvalidInput         = "remote_invalid_input"
	// Play-side only: a source that works for browsing but cannot deliver this track, and the
	// two conditions that are about this server rather than the NAS.
	remoteCodeFormatUnsupported = "remote_format_unsupported"
	remoteCodePathInvalid       = "remote_path_invalid"
	remoteCodeStreamLimit       = "remote_stream_limit"
	remoteCodeFFmpegMissing     = "remote_ffmpeg_missing"
)

// remotePlayError maps a refused *play* onto a status and a stable code, reporting whether
// this table owns the error at all.
//
// The play path is where an unclassified refusal hurts most. A DSD file on a WebDAV share is
// a deliberate refusal with a fix the user can take (use SMB), but it reaches this layer as a
// plain error value — without a code the console renders it as a 500 and the operator is told
// the server broke. Codes overlap the browse table on purpose: the same sentence in the
// dictionary covers "test connection" and "play" for a dead NAS, so the two never drift.
func remotePlayError(err error) (int, string, bool) {
	switch {
	case err == nil:
		return 0, "", false
	case errors.Is(err, zatserver.ErrRemoteNoFFmpeg):
		// Checked before the format bucket because the message is about this machine: an
		// ffmpeg that is not installed is not the track's fault, and 503 says "fix the server".
		return http.StatusServiceUnavailable, remoteCodeFFmpegMissing, true
	case errors.Is(err, library.ErrRemoteNoRange):
		return http.StatusBadRequest, remoteCodeRangeUnsupported, true
	case errors.Is(err, library.ErrRemoteDSD), errors.Is(err, library.RemoteMQAError),
		errors.Is(err, library.ErrRemoteCodec):
		return http.StatusBadRequest, remoteCodeFormatUnsupported, true
	case errors.Is(err, library.ErrRemotePath):
		return http.StatusConflict, remoteCodePathInvalid, true
	case errors.Is(err, library.ErrRemoteTooMany):
		return http.StatusTooManyRequests, remoteCodeStreamLimit, true
	case errors.Is(err, library.ErrRemoteAuth):
		return http.StatusBadRequest, remoteCodeAuth, true
	case errors.Is(err, library.ErrCredentialUnreadable):
		return http.StatusConflict, remoteCodeCredentialUnreadable, true
	case errors.Is(err, library.ErrRemoteOffline):
		return http.StatusBadGateway, remoteCodeUnreachable, true
	case errors.Is(err, remotestream.ErrNotFound):
		return http.StatusNotFound, remoteCodeNotFound, true
	case errors.Is(err, library.ErrRemoteUnavailable):
		return http.StatusBadGateway, remoteCodeFailed, true
	}
	// Anything else that the library classifies as a permanent remote refusal still gets a
	// remote_ code rather than a bare 500: a new sentinel added upstream without a bucket here
	// should read as "the source could not deliver this", not as a server bug.
	if library.IsRemotePlayback(err) {
		return http.StatusBadGateway, remoteCodeFailed, true
	}
	return 0, "", false
}

// remoteControlFail answers a play/seek/pause failure that came from a remote source, and
// reports whether it did. The message is the library's own one-line Chinese sentence, already
// stripped of anything that could name a credential.
func remoteControlFail(w http.ResponseWriter, err error) bool {
	status, code, ok := remotePlayError(err)
	if !ok {
		return false
	}
	writeErrorCode(w, status, code, library.RemoteDetail(err))
	return true
}
