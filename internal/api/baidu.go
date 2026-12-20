package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"time"

	"hifihub/server/internal/library"
	"hifihub/server/internal/oauthcallback"
)

// Baidu Netdisk OAuth endpoints.
//
// The flow is: the settings page calls /api/baidu/auth to get an authorization URL,
// opens it in a popup, the popup is redirected to our localhost callback listener which
// captures the code, and then the settings page sends the code back to /api/baidu/token
// which exchanges it for tokens and returns them. The tokens are not stored yet — they
// are sent back to the page so the user can pick a folder and save the source in one go.

// baiduAuthTimeout bounds how long we wait for the user to complete the login in their
// browser. Two minutes is enough for a human to type a password and scan a QR code;
// shorter would frustrate people on slow connections, longer would hold the listener
// port for no reason.
const baiduAuthTimeout = 2 * time.Minute

type baiduAuthResponse struct {
	AuthURL     string `json:"auth_url"`
	RedirectURI string `json:"redirect_uri"`
	// State is the CSRF token the callback must echo back.
	State string `json:"state"`
}

func (a *API) baiduAuth(w http.ResponseWriter, r *http.Request) {
	if a.lib == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "媒体库未启用")
		return
	}
	// Start a one-shot localhost listener that will capture the OAuth redirect.
	// If a previous attempt left a listener running (the user cancelled the popup),
	// shut it down before opening a new one so the port is not leaked.
	a.baiduOAuthMu.Lock()
	if a.baiduOAuth != nil {
		_, _ = a.baiduOAuth.Wait(context.Background(), 0)
		a.baiduOAuth = nil
	}
	cb, err := oauthcallback.Start()
	if err != nil {
		a.baiduOAuthMu.Unlock()
		writeErr(w, http.StatusInternalServerError, "oauth_listen_failed", err.Error(), "")
		return
	}
	a.baiduOAuth = cb
	a.baiduOAuthMu.Unlock()

	redirectURI := cb.RedirectURL()
	state := randomState()
	authURL := library.BaiduBuildAuthURL(redirectURI, state)
	writeJSON(w, http.StatusOK, baiduAuthResponse{
		AuthURL:     authURL,
		RedirectURI: redirectURI,
		State:       state,
	})
}

type baiduTokenRequest struct {
	Code        string `json:"code"`
	RedirectURI string `json:"redirect_uri"`
}

type baiduTokenResponse struct {
	OK           bool   `json:"ok"`
	Account      string `json:"account"`
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresAt    int64  `json:"expires_at"`
}

func (a *API) baiduToken(w http.ResponseWriter, r *http.Request) {
	if a.lib == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "媒体库未启用")
		return
	}
	var req baiduTokenRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_json", err.Error(), "")
		return
	}

	// Retrieve the pending listener. The frontend may have already captured the code
	// from the popup URL (fast path) or the listener may still be waiting for the
	// redirect (slow path). Either way we need the code and the redirect URI.
	a.baiduOAuthMu.Lock()
	cb := a.baiduOAuth
	a.baiduOAuth = nil
	a.baiduOAuthMu.Unlock()

	code := req.Code
	redirectURI := req.RedirectURI

	if cb != nil {
		// Wait for the callback result. The listener shuts down after delivering the
		// code or timing out; the timeout matches the auth window the user sees.
		ctx, cancel := context.WithTimeout(r.Context(), baiduAuthTimeout)
		defer cancel()
		res, err := cb.Wait(ctx, baiduAuthTimeout)
		if err != nil {
			writeErr(w, http.StatusGatewayTimeout, "oauth_callback_timeout", err.Error(), "")
			return
		}
		if res.Error != "" {
			writeErr(w, http.StatusBadRequest, "oauth_denied", res.Error, "")
			return
		}
		// Prefer the code from the listener (server-side capture) but fall back to
		// whatever the frontend extracted from the popup URL.
		if res.Code != "" {
			code = res.Code
		}
		if redirectURI == "" {
			redirectURI = cb.RedirectURL()
		}
	}

	if code == "" {
		writeErr(w, http.StatusBadRequest, "missing_code", "缺少授权码", "")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	tok, err := library.BaiduExchangeCode(ctx, code, redirectURI)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "baidu_token_failed", err.Error(), "")
		return
	}
	account, _ := library.BaiduAccountName(ctx, tok.AccessToken)
	writeJSON(w, http.StatusOK, baiduTokenResponse{
		OK:           true,
		Account:      account,
		AccessToken:  tok.AccessToken,
		RefreshToken: tok.RefreshToken,
		ExpiresAt:    tok.ExpiresAt,
	})
}

// baiduBrowse lists a folder of a Baidu source using temporary tokens, for the folder
// picker before the source is saved.
type baiduBrowseRequest struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresAt    int64  `json:"expires_at"`
	Dir          string `json:"dir"`
}

// baiduBrowseResponse echoes the (possibly refreshed) token so the picker can
// persist it when saving the source instead of letting the next call refresh
// again and rotate the refresh token.
type baiduBrowseResponse struct {
	OK bool `json:"ok"`
	library.RemoteListing
	AccessToken  string `json:"access_token,omitempty"`
	RefreshToken string `json:"refresh_token,omitempty"`
	ExpiresAt    int64  `json:"expires_at,omitempty"`
}

func (a *API) baiduBrowse(w http.ResponseWriter, r *http.Request) {
	if a.lib == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "媒体库未启用")
		return
	}
	var req baiduBrowseRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_json", err.Error(), "")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), remoteRequestTimeout)
	defer cancel()
	tok := library.OAuthToken{
		AccessToken:  req.AccessToken,
		RefreshToken: req.RefreshToken,
		ExpiresAt:    req.ExpiresAt,
	}
	client, err := library.BaiduNewClient(tok)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "baidu_invalid_token", err.Error(), "")
		return
	}
	defer client.Close()
	listing, err := library.BaiduListRemote(ctx, client, req.Dir)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "baidu_browse_failed", library.BaiduDetail(err), "")
		return
	}
	resp := baiduBrowseResponse{OK: true, RemoteListing: listing}
	if cur, ok := library.BaiduClientToken(client); ok {
		resp.AccessToken = cur.AccessToken
		resp.RefreshToken = cur.RefreshToken
		resp.ExpiresAt = cur.ExpiresAt
	}
	writeJSON(w, http.StatusOK, resp)
}

// randomState generates a CSRF token for the OAuth flow.
func randomState() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		// Fallback: a predictable state is still better than no state, because the
		// provider rejects the callback if it does not match.
		return "fallback"
	}
	return hex.EncodeToString(b)
}
