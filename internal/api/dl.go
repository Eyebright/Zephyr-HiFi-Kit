package api

import (
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// distNameRE whitelists the exact distributable file names; anything else
// (including path traversal attempts) is a 404. SHA256SUMS.asc is listed beside
// the manifest so an install script on a terminal can verify the cache's own
// manifest without shell access to the server's data directory.
var distNameRE = regexp.MustCompile(`^(hifihub-agent_[0-9.]+_(amd64|arm64|armhf)(_audio)?\.deb|hifihub-agent_[0-9.]+_linux_(amd64|arm64|armhf)(_audio)?\.tar\.gz|agent-install\.sh|SHA256SUMS(\.asc)?)$`)

func (a *API) downloadDist(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !distNameRE.MatchString(name) {
		writeErrorCode(w, http.StatusNotFound, "file_not_found", "文件不存在")
		return
	}
	f, err := os.Open(filepath.Join(a.cfg.DistDir, name))
	if err != nil {
		writeErrorCode(w, http.StatusNotFound, "file_not_found", "文件不存在")
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || fi.IsDir() {
		writeErrorCode(w, http.StatusNotFound, "file_not_found", "文件不存在")
		return
	}
	switch {
	case strings.HasSuffix(name, ".deb"):
		w.Header().Set("Content-Type", "application/vnd.debian.binary-package")
	case strings.HasSuffix(name, ".tar.gz"):
		w.Header().Set("Content-Type", "application/gzip")
	case strings.HasSuffix(name, ".sh"):
		w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	case strings.HasSuffix(name, ".asc"):
		w.Header().Set("Content-Type", "application/pgp-signature; charset=utf-8")
	default:
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	}
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	http.ServeContent(w, r, name, fi.ModTime(), f)
}
