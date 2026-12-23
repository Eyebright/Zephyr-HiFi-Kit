package main

// Asset discovery. The names below are the ones scripts/build-release.sh writes,
// expressed as an ordered table rather than a glob so that adding a platform is
// one line and a mis-named file simply produces no entry instead of a wrong one.
// Anything in the release directory that does not match is ignored: that
// directory legitimately holds notes, checksums and other release trivia.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"hifihub/server/internal/update"
)

type finder struct {
	re     *regexp.Regexp
	kind   string
	goos   string
	format string
	archAt int // capture group holding the arch; 0 means "assume -native"
	flavor string
}

// finders builds the table for one version. Order matters: the audio-flavored
// agent names are suffixes of the plain ones, so they must be tried first.
func finders(version, native string) []finder {
	v := regexp.QuoteMeta(version)
	tar := `([a-z0-9]+)\.tar\.gz$`
	deb := `([a-z0-9]+)\.deb$`
	return []finder{
		// The audio-flavored server tarball from build-release.sh is deliberately
		// absent: it is a host installer, and ServerBundle picks the first
		// linux/arch/tar.gz entry it finds, so listing both would make the
		// auto-update bundle ambiguous. Only Zephyr-HiFi-Kit-server-<ver>.tar.gz
		// (and its per-arch names) are the upgradable artifact.
		{regexp.MustCompile(`^Zephyr-HiFi-Kit-server-` + v + `-windows-([a-z0-9]+)\.zip$`), "server", "windows", "zip", 1, ""},
		{regexp.MustCompile(`^Zephyr-HiFi-Kit-server-` + v + `-([a-z0-9]+)\.tar\.gz$`), "server", "linux", update.FormatTarGz, 1, ""},
		{regexp.MustCompile(`^Zephyr-HiFi-Kit-server-` + v + `\.tar\.gz$`), "server", "linux", update.FormatTarGz, 0, ""},

		{regexp.MustCompile(`^Zephyr-HiFi-Kit-terminal-` + v + `-linux-` + deb), "terminal", "linux", update.FormatDeb, 1, ""},
		{regexp.MustCompile(`^Zephyr-HiFi-Kit-terminal-` + v + `-linux-` + tar), "terminal", "linux", update.FormatTarGz, 1, ""},
		{regexp.MustCompile(`^Zephyr-HiFi-Kit-terminal-` + v + `-linux\.tar\.gz$`), "terminal", "linux", update.FormatTarGz, 0, ""},
		// The audio-flavored agent tarball is published under this name by
		// build-release.sh; the hifihub-agent_* rows below cover the same content
		// under its /dl/ name, so both spellings land on one matrix entry.
		{regexp.MustCompile(`^Zephyr-HiFi-Kit-terminal-` + v + `-audio-` + tar), "terminal", "linux", update.FormatTarGz, 1, update.FlavorAudio},

		{regexp.MustCompile(`^hifihub-agent_` + v + `_([a-z0-9]+)_audio\.deb$`), "terminal", "linux", update.FormatDeb, 1, update.FlavorAudio},
		{regexp.MustCompile(`^hifihub-agent_` + v + deb), "terminal", "linux", update.FormatDeb, 1, ""},
		{regexp.MustCompile(`^hifihub-agent_` + v + `_linux_([a-z0-9]+)_audio\.tar\.gz$`), "terminal", "linux", update.FormatTarGz, 1, update.FlavorAudio},
		{regexp.MustCompile(`^hifihub-agent_` + v + `_linux_` + tar), "terminal", "linux", update.FormatTarGz, 1, ""},
	}
}

// archAliases maps the machine spellings that show up in filenames and node
// reports onto the manifest vocabulary the server compares against.
var archAliases = map[string]string{
	"x86_64": "amd64", "amd64": "amd64",
	"aarch64": "arm64", "arm64": "arm64",
	"armv7hf": "armhf", "armv7": "armhf", "armhf": "armhf", "arm": "armhf",
}

func archToken(s, native string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		s = native
	}
	if a, ok := archAliases[s]; ok {
		return a
	}
	return s
}

func scanRelease(o options) ([]entryPair, error) {
	files, err := filepath.Glob(filepath.Join(o.releaseDir, "*"))
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("%s 不存在或为空", o.releaseDir)
	}
	var out []entryPair
	for _, path := range files {
		name := filepath.Base(path)
		info, err := os.Stat(path)
		if err != nil || info.IsDir() {
			continue
		}
		for _, f := range finders(o.version, o.native) {
			m := f.re.FindStringSubmatch(name)
			if m == nil {
				continue
			}
			arch := archToken("", o.native)
			if f.archAt > 0 {
				arch = archToken(m[f.archAt], o.native)
			}
			sum, size, err := hashFile(path)
			if err != nil {
				return nil, err
			}
			if size == 0 {
				return nil, fmt.Errorf("制品 %s 为空文件", name)
			}
			art := update.ManifestArtifact{
				Name: name, OS: f.goos, Arch: arch, Format: f.format,
				URL: o.downloadBase + "/" + name, Mirrors: mirrorURLs(o.mirrors, name),
				Size: size, SHA256: sum,
			}
			out = append(out, entryPair{art: art, kind: f.kind, flavor: f.flavor})
			break
		}
	}
	return out, nil
}

func mirrorURLs(bases []string, name string) []string {
	var out []string
	for _, b := range bases {
		out = append(out, strings.TrimRight(b, "/")+"/"+name)
	}
	return out
}

func hashFile(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// androidEntry folds the APK document that agent/android builds into a terminal
// row. The APK is universal, so the arch records the primary published ABI
// (arm64 when the list is absent); the server looks Android up without naming an
// arch, so the field is documentation rather than a selection key.
func androidEntry(o options) (*entryPair, error) {
	raw, err := os.ReadFile(o.androidJSON)
	if err != nil {
		return nil, fmt.Errorf("读取 %s 失败：%w", o.androidJSON, err)
	}
	var doc struct {
		VersionName       string   `json:"version_name"`
		VersionCode       int64    `json:"version_code"`
		APKName           string   `json:"apk_name"`
		SHA256            string   `json:"sha256"`
		Size              int64    `json:"size"`
		SigningCertSHA256 string   `json:"signing_cert_sha256"`
		ABIs              []string `json:"abis"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("解析 %s 失败：%w", o.androidJSON, err)
	}
	if !update.ValidVersion(doc.VersionName) {
		return nil, fmt.Errorf("%s 的 version_name %q 非法", o.androidJSON, doc.VersionName)
	}
	name := firstNonEmpty(doc.APKName, fmt.Sprintf("Zephyr-HiFi-Kit-terminal-%s.apk", doc.VersionName))
	arch := "arm64"
	for _, abi := range doc.ABIs {
		if a, ok := abiArch[abi]; ok {
			arch = a
			break
		}
	}
	t := update.TerminalRelease{
		Platform: "android", Arch: arch, Format: "apk", Version: doc.VersionName,
		MinServer: terminalMin(o), MaxServer: o.version,
		Name:              name,
		URL:               firstNonEmpty(o.androidURL, o.downloadBase+"/"+name),
		Mirrors:           mirrorURLs(o.mirrors, name),
		Size:              doc.Size,
		SHA256:            doc.SHA256,
		VersionCode:       doc.VersionCode,
		SigningCertSHA256: doc.SigningCertSHA256,
		ABIs:              doc.ABIs,
	}
	return &entryPair{term: &t, kind: "terminal"}, nil
}

var abiArch = map[string]string{
	"arm64-v8a":   "arm64",
	"armeabi-v7a": "armhf",
	"x86_64":      "amd64",
}

// buildIndex lists every channel document found in the output directory. The
// server does not read it — it exists so a mirror operator or a human can see
// which channels a tree publishes and how fresh each one is.
type channelRef struct {
	Channel     string `json:"channel"`
	File        string `json:"file"`
	URL         string `json:"url"`
	Recommended string `json:"recommended"`
	Sequence    int64  `json:"sequence"`
	GeneratedAt int64  `json:"generated_at"`
	NotAfter    int64  `json:"not_after"`
}

type channelIndex struct {
	Schema      string       `json:"schema"`
	GeneratedAt int64        `json:"generated_at"`
	Channels    []channelRef `json:"channels"`
}

const IndexSchema = "update-index/v1"

func buildIndex(dir, pagesBase string, now time.Time) (channelIndex, error) {
	idx := channelIndex{Schema: IndexSchema, GeneratedAt: now.Unix()}
	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return idx, err
	}
	for _, path := range files {
		name := filepath.Base(path)
		if name == "index.json" {
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return idx, err
		}
		var m update.Manifest
		if err := json.Unmarshal(raw, &m); err != nil || m.Channel == "" {
			continue
		}
		idx.Channels = append(idx.Channels, channelRef{
			Channel: m.Channel, File: name,
			URL:         strings.TrimRight(pagesBase, "/") + "/update/v1/" + name,
			Recommended: m.Server.Recommended, Sequence: m.Sequence,
			GeneratedAt: m.GeneratedAt, NotAfter: m.NotAfter,
		})
	}
	sort.SliceStable(idx.Channels, func(i, j int) bool { return idx.Channels[i].Channel < idx.Channels[j].Channel })
	return idx, nil
}
