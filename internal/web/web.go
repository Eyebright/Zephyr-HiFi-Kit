// Package web serves the embedded management console SPA (FR-9.2).
// The console is compiled into the binary so the server ships as a single file.
package web

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"
)

//go:embed assets
var assets embed.FS

type assetFile struct {
	data []byte
	etag string
}

// assetGzip caches the compressed bytes of the text-like embedded assets.
// The assets are compiled into the binary and immutable, so one entry per
// path lives for the process; only the whitelisted text extensions are
// cached (~1.4 MB of source, a few hundred KB encoded), keeping the memory
// ceiling tied to the release size instead of the request volume.
var (
	assetGzipMu   sync.Mutex
	assetGzipSeen = map[string][]byte{}
)

// gzipAsset returns the cached gzip encoding of the asset, compressing it
// once under the mutex. Concurrent cold misses serialise here, which is the
// cheap end compared to per-request deflate on a megabyte of JavaScript.
func gzipAsset(name string, raw []byte) []byte {
	assetGzipMu.Lock()
	defer assetGzipMu.Unlock()
	if b, ok := assetGzipSeen[name]; ok {
		return b
	}
	var buf bytes.Buffer
	gw, _ := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
	_, _ = gw.Write(raw)
	_ = gw.Close()
	assetGzipSeen[name] = buf.Bytes()
	return buf.Bytes()
}

// gzipCacheable lists the asset extensions worth precompressing: the console
// sources. Images and the icon stay raw.
func gzipCacheable(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".js", ".mjs", ".css", ".html", ".htm", ".svg", ".json", ".webmanifest", ".txt":
		return true
	}
	return false
}

// assetContentType mirrors what http.ServeContent would derive for the raw
// body (explicit overrides first, then the extension map, then sniffing,
// charset appended for text), so the precompressed path advertises exactly
// the same Content-Type.
func assetContentType(name string, raw []byte) string {
	var ctype string
	switch {
	case name == "manifest.webmanifest":
		ctype = "application/manifest+json"
	case path.Ext(name) == ".svg":
		ctype = "image/svg+xml"
	default:
		ctype = mime.TypeByExtension(strings.ToLower(path.Ext(name)))
		if ctype == "" {
			sniff := raw
			if len(sniff) > sniffLen {
				sniff = sniff[:sniffLen]
			}
			ctype = http.DetectContentType(sniff)
		}
	}
	if strings.HasPrefix(ctype, "text/") && !strings.Contains(ctype, "charset") {
		ctype += "; charset=utf-8"
	}
	return ctype
}

// Handler returns an http.Handler serving the embedded single-page console.
// Real asset files are served directly; unknown paths fall back to the SPA shell.
// Each response carries an ETag so an upgrade revalidates cached JavaScript
// instead of silently running the previous console.
func Handler(locale ...func() string) http.Handler {
	sub, err := fs.Sub(assets, "assets")
	if err != nil {
		panic(err)
	}
	index, err := fs.ReadFile(sub, "index.html")
	if err != nil {
		panic(err)
	}
	files := map[string]assetFile{}
	_ = fs.WalkDir(sub, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		name := strings.TrimPrefix(p, "./")
		raw, err := fs.ReadFile(sub, name)
		if err != nil {
			return nil
		}
		files[name] = assetFile{data: raw, etag: etag(raw)}
		return nil
	})
	// The shell carries the server default language before any script runs, so
	// the first paint is already localized and the async settings refresh cannot
	// flash a different language.
	indexes := map[string]assetFile{"zh-CN": {data: index, etag: etag(index)}}
	for _, loc := range []string{"zh-TW", "en"} {
		rendered := bytes.Replace(index, []byte(`<html lang="zh-CN">`), []byte(`<html lang="`+loc+`">`), 1)
		indexes[loc] = assetFile{data: rendered, etag: etag(rendered)}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if name == "" {
			name = "index.html"
		}
		file, ok := files[name]
		// index.html lives in the asset map but is the release pointer the SW
		// pins against, so it keeps the shell's revalidate-always policy.
		if name == "index.html" {
			ok = false
		}
		if !ok {
			shell := indexes["zh-CN"]
			if len(locale) > 0 && locale[0] != nil {
				if selected, exists := indexes[locale[0]()]; exists {
					shell = selected
				}
			}
			// The SPA shell stays revalidate-always: it is the pointer to the
			// current release, and the entry point the SW pins against.
			w.Header().Set("Cache-Control", "no-cache")
			if r.Header.Get("If-None-Match") == shell.etag {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("ETag", shell.etag)
			_, _ = w.Write(shell.data)
			return
		}
		// Named-but-unhashed assets get short freshness instead of no-cache:
		// the ETag is the content hash, so a stale copy costs at most the TTL
		// and a release costs zero revalidation storms on the 15s polls.
		w.Header().Set("Cache-Control", "public, max-age=300")
		if r.Header.Get("If-None-Match") == file.etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", file.etag)
		w.Header().Set("Content-Type", assetContentType(name, file.data))
		// Text-like assets go out precompressed for gzip clients: the ETag
		// stays the raw blob's sha256 short hash (the deployment contract),
		// no Content-Length is advertised (matching what the Gzip layer
		// emits), and Range reads keep falling through to ServeContent so
		// the byte-exact 206 semantics survive.
		if gzipCacheable(name) &&
			r.Header.Get("Range") == "" &&
			strings.Contains(strings.ToLower(r.Header.Get("Accept-Encoding")), "gzip") {
			w.Header().Set("Content-Encoding", "gzip")
			// The Gzip wrapper may have already added Vary: never duplicate it.
			if v := w.Header().Get("Vary"); !strings.Contains(v, "Accept-Encoding") {
				if v != "" {
					w.Header().Add("Vary", "Accept-Encoding")
				} else {
					w.Header().Set("Vary", "Accept-Encoding")
				}
			}
			_, _ = w.Write(gzipAsset(name, file.data))
			return
		}
		http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(file.data))
	})
}

func etag(b []byte) string {
	sum := sha256.Sum256(b)
	return `"` + hex.EncodeToString(sum[:8]) + `"`
}
