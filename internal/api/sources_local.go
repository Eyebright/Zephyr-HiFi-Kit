package api

import (
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// browseLocalDirectory lists the subdirectories of a server-side path for the
// add-source wizard. It respects the configured allowed_roots: when set, the
// requested path must fall within one of them. Dot-directories and OS system
// directories are hidden. Symlinks are not followed out of the allowed root.
func (a *API) browseLocalDirectory(w http.ResponseWriter, r *http.Request) {
	if a.lib == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "媒体库未启用")
		return
	}
	var req struct {
		Path string `json:"path"`
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_json", err.Error(), "")
		return
	}
	if req.Path == "" {
		// No path yet: return the allowed roots themselves (or "/" if none).
		roots := a.lib.AllowedRoots()
		if len(roots) == 0 {
			if runtime.GOOS == "windows" {
				roots = listWindowsDrives()
			} else {
				roots = []string{"/"}
			}
		}
		entries := make([]dirEntry, 0, len(roots))
		for _, r := range roots {
			entries = append(entries, dirEntry{Name: filepath.Base(r), Path: r, IsDir: true})
		}
		writeJSON(w, http.StatusOK, map[string]any{"entries": entries, "root": true})
		return
	}
	resolved, err := a.lib.BrowseLocalDirectory(req.Path)
	if err != nil {
		code := "local_source_invalid"
		fail(w, err, code)
		return
	}
	f, err := os.Open(resolved)
	if err != nil {
		fail(w, err, "local_source_invalid")
		return
	}
	defer f.Close()
	items, err := f.ReadDir(-1)
	if err != nil {
		fail(w, err, "local_source_invalid")
		return
	}
	entries := make([]dirEntry, 0, len(items))
	for _, item := range items {
		name := item.Name()
		if isHiddenOrSystemDir(name) {
			continue
		}
		if !item.IsDir() {
			continue
		}
		entries = append(entries, dirEntry{
			Name:  name,
			Path:  filepath.Join(resolved, name),
			IsDir: true,
		})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
	writeJSON(w, http.StatusOK, map[string]any{"entries": entries, "path": resolved})
}

type dirEntry struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	IsDir bool   `json:"is_dir"`
}

func isHiddenOrSystemDir(name string) bool {
	if strings.HasPrefix(name, ".") {
		return true
	}
	if runtime.GOOS == "windows" {
		lower := strings.ToLower(name)
		switch lower {
		case "$recycle.bin", "system volume information", "recovery", "windows", "programdata":
			return true
		}
	}
	return false
}

func listWindowsDrives() []string {
	var drives []string
	for c := 'A'; c <= 'Z'; c++ {
		root := string(c) + `:\`
		if info, err := os.Stat(root); err == nil && info.IsDir() {
			drives = append(drives, root)
		}
	}
	return drives
}
