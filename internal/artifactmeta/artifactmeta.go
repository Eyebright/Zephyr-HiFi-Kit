package artifactmeta

import (
	"fmt"
	"os"
	"path"
	"regexp"
	"sort"
	"strings"
)

type Metadata struct {
	Version  string   `json:"version"`
	Arch     string   `json:"arch"`
	Format   string   `json:"format"`
	Units    []string `json:"units"`
	DepsPkgs []string `json:"deps_pkgs"`
	Warnings []string `json:"warnings"`
}

var filenameVersion = regexp.MustCompile(`(?i)(?:^|[^0-9])v?([0-9]+(?:\.[0-9]+){1,3}(?:[-+~][0-9A-Za-z.+~_-]+)?)`)
var textVersion = regexp.MustCompile(`(?i)(?:^|[^0-9])v?([0-9]+(?:\.[0-9]+){1,3}(?:[-+~][0-9A-Za-z.+~_-]+)?)`)
var buildVersion = regexp.MustCompile(`(?i)\bv?([0-9]+(?:\.[0-9]+){1,3})\s*\(\s*build\s+([0-9]+)\s*\)`)

func Analyze(appID, filename, filePath string) (Metadata, error) {
	m := Metadata{Format: formatFromFilename(filename)}
	if m.Format == "" {
		return m, fmt.Errorf("unsupported package format %q", filename)
	}
	m.Version, m.Arch = metadataFromFilename(filename)
	f, err := os.Open(filePath)
	if err != nil {
		return m, err
	}
	defer f.Close()

	switch m.Format {
	case "tar.bz2":
		err = analyzeTarBz2(&m, f)
	case "deb":
		err = analyzeDeb(&m, f)
	}
	if err != nil {
		return m, err
	}
	applyKnownDefaults(appID, &m)
	if m.Version == "" {
		m.Warnings = append(m.Warnings, "version_unrecognized")
	}
	if m.Arch == "" {
		m.Warnings = append(m.Warnings, "arch_unrecognized")
	}
	sort.Strings(m.Units)
	sort.Strings(m.DepsPkgs)
	return m, nil
}

func formatFromFilename(filename string) string {
	name := strings.ToLower(filename)
	switch {
	case strings.HasSuffix(name, ".tar.bz2"), strings.HasSuffix(name, ".tbz2"):
		return "tar.bz2"
	case strings.HasSuffix(name, ".deb"):
		return "deb"
	default:
		return ""
	}
}

func metadataFromFilename(filename string) (string, string) {
	base := strings.ToLower(path.Base(strings.ReplaceAll(filename, `\`, "/")))
	arch := ""
	for _, token := range []struct {
		names []string
		value string
	}{
		{[]string{"linuxarmv8", "aarch64", "arm64"}, "arm64"},
		{[]string{"linuxarmv7hf", "armv7hf", "armhf", "armv7"}, "armhf"},
		{[]string{"linuxx64", "x86_64", "amd64"}, "amd64"},
	} {
		for _, name := range token.names {
			if strings.Contains(base, name) {
				arch = token.value
				break
			}
		}
		if arch != "" {
			break
		}
	}
	stem := strings.TrimSuffix(base, path.Ext(base))
	if strings.HasSuffix(stem, ".tar") {
		stem = strings.TrimSuffix(stem, ".tar")
	}
	version := ""
	if match := filenameVersion.FindStringSubmatch(stem); len(match) == 2 {
		version = strings.TrimRight(match[1], "._-+~")
	}
	return version, arch
}

func versionFromText(text string) string {
	text = strings.TrimSpace(text)
	if match := buildVersion.FindStringSubmatch(text); len(match) == 3 {
		return strings.TrimRight(match[1], "._-+~") + "." + match[2]
	}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if match := buildVersion.FindStringSubmatch(line); len(match) == 3 {
			return strings.TrimRight(match[1], "._-+~") + "." + match[2]
		}
		if match := textVersion.FindStringSubmatch(line); len(match) == 2 {
			return strings.TrimRight(match[1], "._-+~")
		}
	}
	return ""
}

func applyKnownDefaults(appID string, m *Metadata) {
	if appID != "roonbridge" || m.Format != "tar.bz2" {
		return
	}
	addUnique(&m.Units, "roonbridge.service")
	addUnique(&m.DepsPkgs, "libasound2")
}

func addUnique(values *[]string, value string) {
	value = strings.TrimSpace(value)
	if value == "" {
		return
	}
	for _, existing := range *values {
		if existing == value {
			return
		}
	}
	*values = append(*values, value)
}
