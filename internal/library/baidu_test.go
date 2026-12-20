package library

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func okJSON(body string) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(body)),
		Header:     make(http.Header),
	}
}

func TestOAuthTokenFresh(t *testing.T) {
	now := time.Now()
	cases := []struct {
		name string
		tok  oauthToken
		want bool
	}{
		{"legacy blob without expiry trusts access token", oauthToken{AccessToken: "a"}, true},
		{"missing access token", oauthToken{RefreshToken: "r"}, false},
		{"expired", oauthToken{AccessToken: "a", ExpiresAt: now.Add(-time.Minute).Unix()}, false},
		{"inside refresh margin", oauthToken{AccessToken: "a", ExpiresAt: now.Add(2 * time.Minute).Unix()}, false},
		{"comfortably valid", oauthToken{AccessToken: "a", ExpiresAt: now.Add(time.Hour).Unix()}, true},
	}
	for _, tc := range cases {
		if got := tc.tok.fresh(now); got != tc.want {
			t.Errorf("%s: fresh=%v want %v", tc.name, got, tc.want)
		}
	}
}

func TestBaiduDetailClassification(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{fmt.Errorf(`baidu: token request: Post "https://openapi.baidu.com/oauth/2.0/token": dial tcp: i/o timeout`), "无法连接百度网盘，请检查网络"},
		{fmt.Errorf(`baidu: token request: Post "https://openapi.baidu.com/oauth/2.0/token": dial tcp: connect: connection refused`), "无法连接百度网盘，请检查网络"},
		{fmt.Errorf("baidu: list errno 31045: token expired"), "百度网盘授权已过期，请重新授权"},
		{fmt.Errorf("baidu: token error: invalid_grant: refresh token is invalid"), "百度网盘授权已过期，请重新授权"},
		{fmt.Errorf("baidu: list returned 401: unauthorized"), "百度网盘授权已过期，请重新授权"},
		{fmt.Errorf("baidu: list errno -7: permission denied"), "百度网盘返回错误：baidu: list errno -7: permission denied"},
	}
	for _, tc := range cases {
		if got := baiduDetail(tc.err); got != tc.want {
			t.Errorf("baiduDetail(%q)=%q want %q", tc.err, got, tc.want)
		}
	}
}

func TestBaiduListRefreshesAuthFailureAndListsRoot(t *testing.T) {
	old := http.DefaultTransport
	var listDirs []string
	refreshes := 0
	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case strings.Contains(req.URL.Path, "/oauth/2.0/token"):
			refreshes++
			return okJSON(`{"access_token":"new-access","refresh_token":"new-refresh","expires_in":3600}`), nil
		case strings.Contains(req.URL.Path, "xpan/file"):
			listDirs = append(listDirs, req.URL.Query().Get("dir"))
			if req.URL.Query().Get("access_token") == "old-access" {
				return okJSON(`{"errno":31045,"list":[]}`), nil
			}
			return okJSON(`{"errno":0,"list":[{"fs_id":1,"path":"/Music","server_filename":"Music","isdir":1,"size":0,"server_mtime":1700000000,"server_ctime":1700000000}],"has_more":0}`), nil
		default:
			return nil, fmt.Errorf("unexpected request %s", req.URL)
		}
	})
	t.Cleanup(func() { http.DefaultTransport = old })

	rc, err := baiduNewClient(oauthToken{AccessToken: "old-access", RefreshToken: "refresh", ExpiresAt: 0})
	if err != nil {
		t.Fatal(err)
	}
	entries, err := rc.List(t.Context(), "")
	if err != nil {
		t.Fatalf("List after auth refresh: %v", err)
	}
	if refreshes != 1 {
		t.Fatalf("expected one forced refresh, got %d", refreshes)
	}
	if len(listDirs) != 2 || listDirs[0] != "/" || listDirs[1] != "/" {
		t.Fatalf("expected both attempts to list root '/', got %q", listDirs)
	}
	if len(entries) != 1 || entries[0].Name != "Music" || !entries[0].IsDir {
		t.Fatalf("unexpected entries: %+v", entries)
	}
	tok, ok := BaiduClientToken(rc)
	if !ok || tok.AccessToken != "new-access" || tok.RefreshToken != "new-refresh" || tok.ExpiresAt <= time.Now().Unix() {
		t.Fatalf("refreshed token not exposed: %+v %v", tok, ok)
	}
}

func TestAddMountBaiduReuseReplacesCredentialForExistingID(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	s.SetRemoteSources(t.TempDir(), "", 0)
	req := func(tok string) AddMountRequest {
		return AddMountRequest{Kind: kindBaidu, Host: "acct", RemotePath: "apps/HibyMusic/MUSIC", Share: "MUSIC", Password: tok}
	}
	first, err := s.AddMount(req(`{"access_token":"a1","refresh_token":"r1"}`))
	if err != nil || first.Reused {
		t.Fatalf("first add: %+v %v", first, err)
	}
	second, err := s.AddMount(req(`{"access_token":"a2","refresh_token":"r2","expires_at":123}`))
	if err != nil || !second.Reused || second.ID != first.ID {
		t.Fatalf("second add must reuse row: %+v %v", second, err)
	}
	cred, err := s.openCredential(second)
	if err != nil || !strings.Contains(cred, `"access_token":"a2"`) {
		t.Fatalf("reused row credential not replaced/readable: %q %v", cred, err)
	}
	if second.Status != StatusUnmounted {
		t.Fatalf("reused row status=%q want unmounted", second.Status)
	}
	// Archive clears the stored secret; re-adding must reseal the new token
	// against the archived row's id, not the freshly generated one.
	if _, err := s.ArchiveMount(t.Context(), first.ID); err != nil {
		t.Fatalf("archive: %v", err)
	}
	third, err := s.AddMount(req(`{"access_token":"a3","refresh_token":"r3"}`))
	if err != nil || !third.Reused || third.ID != first.ID {
		t.Fatalf("re-add archived row: %+v %v", third, err)
	}
	cred, err = s.openCredential(third)
	if err != nil || !strings.Contains(cred, `"access_token":"a3"`) {
		t.Fatalf("archived row credential unreadable after reseal: %q %v", cred, err)
	}
}

func TestBaiduTestMountListsRootAndPersistsRefresh(t *testing.T) {
	old := http.DefaultTransport
	listDirs := []string{}
	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case strings.Contains(req.URL.Path, "/oauth/2.0/token"):
			return okJSON(`{"access_token":"fresh-access","refresh_token":"fresh-refresh","expires_in":3600}`), nil
		case strings.Contains(req.URL.Path, "xpan/file"):
			listDirs = append(listDirs, req.URL.Query().Get("dir"))
			if req.URL.Query().Get("access_token") == "stale-access" {
				return okJSON(`{"errno":31045,"list":[]}`), nil
			}
			return okJSON(`{"errno":0,"list":[],"has_more":0}`), nil
		default:
			return nil, fmt.Errorf("unexpected request %s", req.URL)
		}
	})
	t.Cleanup(func() { http.DefaultTransport = old })

	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	s.SetRemoteSources(t.TempDir(), "", 0)
	m, err := s.AddMount(AddMountRequest{
		Kind: kindBaidu, Host: "acct", RemotePath: "apps/HibyMusic/MUSIC", Share: "MUSIC",
		Password: `{"access_token":"stale-access","refresh_token":"old-refresh"}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.TestMount(t.Context(), m.ID); err != nil {
		t.Fatalf("TestMount must probe Baidu root and succeed: %v", err)
	}
	for _, d := range listDirs {
		if d != "/" {
			t.Fatalf("baidu probe listed %q, want '/' (must not probe '/.')", d)
		}
	}
	after, err := s.GetMount(m.ID)
	if err != nil {
		t.Fatal(err)
	}
	cred, err := s.openCredential(after)
	if err != nil {
		t.Fatalf("open refreshed credential: %v", err)
	}
	var tok oauthToken
	if err := json.Unmarshal([]byte(cred), &tok); err != nil {
		t.Fatalf("stored credential is not token JSON: %v", err)
	}
	if tok.AccessToken != "fresh-access" || tok.RefreshToken != "fresh-refresh" || tok.ExpiresAt <= time.Now().Unix() {
		t.Fatalf("refreshed token was not persisted: %+v", tok)
	}
}
