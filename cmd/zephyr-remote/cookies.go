package main

import (
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// cookieJar is a deliberately tiny http.CookieJar: the play tier uses exactly one
// cookie it cares about (zephyr_play_session) plus the short-lived pairing
// cookie, and both are scoped to /api/v1 on one host.
//
// net/http/cookiejar would work for sending, but it cannot hand a cookie back by
// name, and the whole point of persisting a session is to read the grant token
// out again after a restart.
type cookieJar struct {
	mu    sync.Mutex
	items map[string]*http.Cookie
}

func newCookieJar() *cookieJar {
	return &cookieJar{items: map[string]*http.Cookie{}}
}

func jarKey(u *url.URL, name string) string {
	host := u.Hostname()
	return strings.ToLower(host) + "|" + name
}

// SetCookies implements http.CookieJar. Expired or empty values are dropped so a
// revoke (which sets Max-Age: -1) actually removes the credential locally.
func (j *cookieJar) SetCookies(u *url.URL, cookies []*http.Cookie) {
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, c := range cookies {
		if c == nil || c.Name == "" {
			continue
		}
		key := jarKey(u, c.Name)
		if c.Value == "" || (c.MaxAge < 0) || (!c.Expires.IsZero() && c.Expires.Before(time.Now())) {
			delete(j.items, key)
			continue
		}
		j.items[key] = c
	}
}

func (j *cookieJar) Cookies(u *url.URL) []*http.Cookie {
	j.mu.Lock()
	defer j.mu.Unlock()
	var out []*http.Cookie
	for _, c := range j.items {
		if strings.EqualFold(c.Domain, u.Hostname()) || c.Domain == "" {
			out = append(out, c)
		}
	}
	return out
}

func (j *cookieJar) add(c *http.Cookie) {
	u := &url.URL{Host: c.Domain}
	j.SetCookies(u, []*http.Cookie{c})
}

func (j *cookieJar) match(u *url.URL, name string) *http.Cookie {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.items[jarKey(u, name)]
}
