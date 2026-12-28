package library

import (
	"errors"
	"fmt"
	"path"
	"strings"
)

// A music source is often pointed at a folder that holds more than music: the same
// share carries a "Sample" preview tree, a backup copy of an album that is already
// indexed elsewhere, download leftovers, or a 740 GB 母带 archive nobody streams.
// mounts.ignore_dirs lists the directories one source must not index, so the walk
// can pass them by instead of the operator having to re-mount a narrower folder.
//
// The column holds entries separated by newlines, each one a directory written
// relative to the source root. An entry without a slash is a directory name that is
// skipped wherever it appears; an entry with a slash is one exact position under the
// root. Comparison ignores letter case because a NAS share answers "Music" and
// "music" as the same folder and the point of the list is to be forgiving, not to
// model each backend's case policy.
//
// Skipping is not deleting. An ignored directory's files stay exactly where they are
// on disk; only their index rows are dropped, by the same statement a vanished file
// is dropped with, so favourites, playlists and play history behave exactly as they
// already do for a removed file, and mounts.ignore_dirs can be emptied to have the
// same track ids back (track_identities outlives the rows; see rememberTrackIdentities).
const (
	ignoreLineSep = "\n"
	// MaxIgnoreEntries bounds the list rather than the walk: a matcher built from$
	// two thousand lines would be a text file pretending to be a setting.
	MaxIgnoreEntries = 2000
	// MaxIgnoreEntryChars is generous for a nested folder path, and MaxIgnoreDirsChars
	// has to hold a full page of deep netdisk trees: Chinese folder names cost three
	// UTF-8 bytes each, so a full netdisk-archive duplicate sweep needs well over a hundred kilobytes.
	MaxIgnoreEntryChars = 300
	MaxIgnoreDirsChars  = 256000
)

// ErrIgnoreDirs marks a refused exclusion list, so the API can answer it with the one
// dictionary entry for "that list is not a list of folders" while the message keeps the
// precise reason — which entry, and what about it — in the operator's language.
var ErrIgnoreDirs = errors.New("忽略目录清单不合法")

// ignoreDirsErrorf wraps a reason in the sentinel.
func ignoreDirsErrorf(format string, args ...any) error {
	return fmt.Errorf("%w：%s", ErrIgnoreDirs, fmt.Sprintf(format, args...))
}

// NormalizeIgnoreDirs validates a client-supplied exclusion list and returns the
// canonical string to store: entries trimmed, folded to forward slashes, cleared of
// surrounding slashes, and de-duplicated ignoring case, in the order given. It is the
// only writer of the column, so an empty result always means "ignore nothing".
func NormalizeIgnoreDirs(raw string) (string, error) {
	if len(raw) > MaxIgnoreDirsChars {
		return "", ignoreDirsErrorf("清单过长（最多 %d 字符）", MaxIgnoreDirsChars)
	}
	seen := map[string]bool{}
	out := []string{}
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(strings.ReplaceAll(line, "\r", " "))
		if line == "" {
			continue
		}
		entry, err := normalizeIgnoreEntry(line)
		if err != nil {
			return "", err
		}
		if entry == "" || seen[strings.ToLower(entry)] {
			continue
		}
		seen[strings.ToLower(entry)] = true
		out = append(out, entry)
		if len(out) > MaxIgnoreEntries {
			return "", ignoreDirsErrorf("最多 %d 条", MaxIgnoreEntries)
		}
	}
	return strings.Join(out, ignoreLineSep), nil
}

// normalizeIgnoreEntry rejects the entries that would make the list mean something
// other than "this folder under this source": the root itself, anything that climbs
// out of it, absolute paths, and control characters a folder name cannot carry.
func normalizeIgnoreEntry(line string) (string, error) {
	bad := func(why string) (string, error) {
		return "", ignoreDirsErrorf("「%s」%s", strings.TrimSpace(line), why)
	}
	if strings.ContainsAny(line, "\x00\r\n\t") {
		return bad("包含非法字符")
	}
	if strings.ContainsAny(line, ":*?\"<>|") {
		return bad("包含目录名里不会出现的字符，请填写相对于音乐源根目录的路径")
	}
	if strings.HasPrefix(line, "/") || strings.HasPrefix(line, "\\") {
		return bad("必须是相对于音乐源根目录的路径，不能是绝对路径或网络路径")
	}
	// Folded separators stay inside the same source, so a Windows-style folder written
	// by hand still matches; a leading one was refused above.
	entry := strings.TrimSpace(strings.ReplaceAll(line, "\\", "/"))
	entry = strings.TrimRight(entry, "/")
	if entry == "" {
		return bad("不能只是一个斜杠")
	}
	if len(entry) > MaxIgnoreEntryChars {
		return bad(fmt.Sprintf("过长（最多 %d 字符）", MaxIgnoreEntryChars))
	}
	parts := strings.Split(entry, "/")
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return bad("必须是音乐源根目录之下的路径，不能包含空层级或 ..")
		}
	}
	return path.Clean(entry), nil
}

// ignoreDirs is one parsed mounts.ignore_dirs value. The zero value, and any value
// parsed from an empty column, matches nothing: a source that never set the list
// walks exactly as it did before the feature existed.
type ignoreDirs struct {
	// paths holds slash-carrying entries (full positions under the root), names holds
	// single-directory entries that match at any depth. Both are keyed lowercase.
	paths map[string]struct{}
	names map[string]struct{}
}

func parseIgnoreDirs(raw string) ignoreDirs {
	var g ignoreDirs
	for _, line := range strings.Split(raw, ignoreLineSep) {
		entry := strings.ToLower(strings.TrimSpace(strings.Trim(line, "/")))
		if entry == "" {
			continue
		}
		if strings.Contains(entry, "/") {
			if g.paths == nil {
				g.paths = map[string]struct{}{}
			}
			g.paths[entry] = struct{}{}
			continue
		}
		if g.names == nil {
			g.names = map[string]struct{}{}
		}
		g.names[entry] = struct{}{}
	}
	return g
}

// empty reports whether the walk may skip its checks entirely, which is the common
// case: the overwhelming majority of sources never list a directory.
func (g ignoreDirs) empty() bool {
	return len(g.paths) == 0 && len(g.names) == 0
}

// dir reports whether rel, a directory path relative to the source root, sits in an
// excluded directory — including below one, since ignoring a folder ignores its whole
// tree whatever depth the walk reached it at.
func (g ignoreDirs) dir(rel string) bool {
	clean := strings.ToLower(strings.Trim(rel, "/"))
	for clean != "" && clean != "." {
		if _, ok := g.paths[clean]; ok {
			return true
		}
		base := clean
		if i := strings.LastIndexByte(base, '/'); i >= 0 {
			base = base[i+1:]
		}
		if _, ok := g.names[base]; ok {
			return true
		}
		cut := strings.LastIndexByte(clean, '/')
		if cut <= 0 {
			return false
		}
		clean = clean[:cut]
	}
	return false
}

// file reports whether rel, a file path relative to the source root, sits in an
// excluded directory. A remote listing answers files rather than folders, so this is
// how a remote walk applies the same rule as filepath.SkipDir does locally.
func (g ignoreDirs) file(rel string) bool {
	cut := strings.LastIndexByte(rel, '/')
	if cut <= 0 {
		return false
	}
	return g.dir(rel[:cut])
}
