// Package web serves the embedded management console SPA (FR-9.2).
// The console is compiled into the binary so the server ships as a single file.
package web

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"
)

//go:embed assets
var assets embed.FS

type assetFile struct {
	data []byte
	etag string
}

// Handler returns an http.Handler serving the embedded single-page console.
// Real asset files are served directly; unknown paths fall back to the SPA shell.
// Each response carries an ETag so an upgrade revalidates cached JavaScript
// instead of silently running the previous console.
func Handler() http.Handler {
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
	indexETag := etag(index)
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
			// The SPA shell stays revalidate-always: it is the pointer to the
			// current release, and the entry point the SW pins against.
			w.Header().Set("Cache-Control", "no-cache")
			if r.Header.Get("If-None-Match") == indexETag {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("ETag", indexETag)
			_, _ = w.Write(index)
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
		if name == "manifest.webmanifest" {
			w.Header().Set("Content-Type", "application/manifest+json")
		} else if path.Ext(name) == ".svg" {
			w.Header().Set("Content-Type", "image/svg+xml")
		}
		http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(file.data))
	})
}

func etag(b []byte) string {
	sum := sha256.Sum256(b)
	return `"` + hex.EncodeToString(sum[:8]) + `"`
}
