package artifactmeta

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ulikunitz/xz"
)

const roonFixture = "QlpoOTFBWSZTWesMnCQAAQP/gcOQEABoYf+AFqmbAH/lnkAAKIAIMAEYKhpQJgJgAmjEwAAammMBoDQAAaaDQDQBoEUkmag1NMmmCaA0epoeUMhtS/h3e2Yzmoio90isgBjEip17ZyiFdkog6SWuMaTepIESSctfRbTUnFJ0N0HHsvnmy3bF7Y5VNYmmASzhZb35xLBNshOnNRk3JCQkV0pBZBNMshMKU6JTTyJGJIxm+dGGsxk5Q4hKUok0iZCJxTKyqpIhMAlTCUpo3wEEYLougbYtyTwfHX/VTwcQrF5ClHRWmExiAxIDRSExxDfMgPyLZA587UrPtYTjIZ6x0pq9f5DPWlOVL8t6bNygOxdyRThQkOsMnCQ="

func TestMetadataFromFilename(t *testing.T) {
	for _, tc := range []struct {
		name, version, arch, format string
	}{
		{"RoonBridge_linuxarmv8.tar.bz2", "", "arm64", "tar.bz2"},
		{"RoonBridge_2.70.1671_linuxarmv7hf.tar.bz2", "2.70.1671", "armhf", "tar.bz2"},
		{"NAA_v6.3.5_linuxx64.deb", "6.3.5", "amd64", "deb"},
		{"hifihub-agent_0.84_arm64.deb", "0.84", "arm64", "deb"},
		{"package.tgz", "", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			version, arch := metadataFromFilename(tc.name)
			if version != tc.version || arch != tc.arch || formatFromFilename(tc.name) != tc.format {
				t.Fatalf("got version=%q arch=%q format=%q", version, arch, formatFromFilename(tc.name))
			}
		})
	}
}

func TestAnalyzeRoonTarball(t *testing.T) {
	data, err := base64.StdEncoding.DecodeString(roonFixture)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "RoonBridge_linuxarmv8.tar.bz2")
	if err := os.WriteFile(file, data, 0o600); err != nil {
		t.Fatal(err)
	}
	m, err := Analyze("roonbridge", filepath.Base(file), file)
	if err != nil {
		t.Fatal(err)
	}
	if m.Version != "2.70.1671" || m.Arch != "arm64" || m.Format != "tar.bz2" {
		t.Fatalf("metadata: %+v", m)
	}
	if !reflect.DeepEqual(m.Units, []string{"roonbridge.service"}) || !reflect.DeepEqual(m.DepsPkgs, []string{"libasound2"}) {
		t.Fatalf("defaults: %+v", m)
	}
	if len(m.Warnings) != 0 {
		t.Fatalf("warnings: %v", m.Warnings)
	}
}

func TestAnalyzeDebControlAndUnits(t *testing.T) {
	for _, compression := range []string{"gz", "xz"} {
		t.Run(compression, func(t *testing.T) {
			deb := buildTestDeb(t, compression)
			file := filepath.Join(t.TempDir(), "Demo_9.8.7_amd64.deb")
			if err := os.WriteFile(file, deb, 0o600); err != nil {
				t.Fatal(err)
			}
			m, err := Analyze("demo", filepath.Base(file), file)
			if err != nil {
				t.Fatal(err)
			}
			if m.Version != "1:2.3.4-5" || m.Arch != "arm64" || m.Format != "deb" {
				t.Fatalf("metadata: %+v", m)
			}
			if !reflect.DeepEqual(m.Units, []string{"demo.service"}) {
				t.Fatalf("units: %v", m.Units)
			}
			wantDeps := []string{"good-pkg", "libasound2 | libasound2t64 (>= 1)"}
			if !reflect.DeepEqual(m.DepsPkgs, wantDeps) {
				t.Fatalf("deps: %v", m.DepsPkgs)
			}
		})
	}
}

func TestAnalyzeRejectsMalformedPackage(t *testing.T) {
	for _, tc := range []struct{ name, format string }{{"bad.deb", "deb"}, {"bad.tar.bz2", "tar.bz2"}} {
		t.Run(tc.name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), tc.name)
			if err := os.WriteFile(file, []byte("not an archive"), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := Analyze("demo", tc.name, file); err == nil {
				t.Fatal("expected archive parse error")
			}
		})
	}
}

func TestAnalyzeRejectsCraftedDebExtendedName(t *testing.T) {
	var buf bytes.Buffer
	buf.WriteString("!<arch>\n")
	fmt.Fprintf(&buf, "%-16s%-12d%-6d%-6d%-8s%-10d`\n", "#1/1073741824", 1700000000, 0, 0, "100644", 1073741824)
	file := filepath.Join(t.TempDir(), "crafted.deb")
	if err := os.WriteFile(file, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Analyze("demo", filepath.Base(file), file); err == nil {
		t.Fatal("expected crafted deb rejection")
	}
}

func TestScanLimitWarning(t *testing.T) {
	var buf bytes.Buffer
	writer := tar.NewWriter(&buf)
	if err := writer.WriteHeader(&tar.Header{Name: "oversized", Mode: 0o644, Size: maxTarBytes + 1, Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	headerOnly := buf.Bytes()
	m := Metadata{}
	if err := scanDataTar("data.tar", bytes.NewReader(headerOnly), &m); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(m.Warnings, []string{"archive_scan_truncated"}) {
		t.Fatalf("warnings: %v", m.Warnings)
	}
	if _, err := parseControlTar("control.tar", bytes.NewReader(headerOnly)); err == nil {
		t.Fatal("expected truncated control archive error")
	}
}

type testTarEntry struct {
	name string
	data string
	mode int64
}

func buildTestTar(t *testing.T, entries []testTarEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, entry := range entries {
		mode := entry.mode
		if mode == 0 {
			mode = 0o644
		}
		hdr := &tar.Header{Name: entry.name, Mode: mode, Size: int64(len(entry.data)), Typeflag: tar.TypeReg, ModTime: time.Unix(1700000000, 0)}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(tw, entry.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func buildTestDeb(t *testing.T, compression string) []byte {
	t.Helper()
	control := buildTestTar(t, []testTarEntry{{name: "./control", data: "Package: demo\nVersion: 1:2.3.4-5\nArchitecture: arm64\nDepends: libasound2 | libasound2t64 (>= 1), good-pkg, --option, bad;touch\nDescription: demo package\n continuation\n"}})
	data := buildTestTar(t, []testTarEntry{
		{name: "./lib/systemd/system/demo.service", data: "[Service]\nExecStart=/usr/bin/demo\n"},
		{name: "./usr/bin/demo", data: "binary", mode: 0o755},
	})
	var buf bytes.Buffer
	buf.WriteString("!<arch>\n")
	writeARMember(&buf, "debian-binary", []byte("2.0\n"))
	writeARMember(&buf, "control.tar."+compression, compressTestTar(t, control, compression))
	writeARMember(&buf, "data.tar."+compression, compressTestTar(t, data, compression))
	return buf.Bytes()
}

func compressTestTar(t *testing.T, data []byte, compression string) []byte {
	t.Helper()
	var buf bytes.Buffer
	var writer io.WriteCloser
	switch compression {
	case "gz":
		writer = gzip.NewWriter(&buf)
	case "xz":
		var err error
		writer, err = xz.NewWriter(&buf)
		if err != nil {
			t.Fatal(err)
		}
	default:
		t.Fatalf("unsupported test compression %q", compression)
	}
	if _, err := writer.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func writeARMember(buf *bytes.Buffer, name string, data []byte) {
	fmt.Fprintf(buf, "%-16s%-12d%-6d%-6d%-8s%-10d`\n", name, 1700000000, 0, 0, "100644", len(data))
	buf.Write(data)
	if len(data)%2 == 1 {
		buf.WriteByte('\n')
	}
}

func TestVersionFromText(t *testing.T) {
	for input, want := range map[string]string{
		"2.70.1671\n":       "2.70.1671",
		"2.70 (build 1671)": "2.70.1671",
		"version 5.1.5-67":  "5.1.5-67",
		"Roon 2.70\nBridge": "2.70",
		"unknown":           "",
	} {
		if got := versionFromText(input); got != want {
			t.Errorf("versionFromText(%q)=%q want %q", input, got, want)
		}
	}
}

func TestSafeDependency(t *testing.T) {
	values := []string{}
	for _, value := range []string{"libfoo | libbar (>= 1)", "--option", "bad;touch", "good-pkg"} {
		addDependency(&values, value)
	}
	if got := strings.Join(values, ","); got != "libfoo | libbar (>= 1),good-pkg" {
		t.Fatalf("dependencies: %s", got)
	}
}
