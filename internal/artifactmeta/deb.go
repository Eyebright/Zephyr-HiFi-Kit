package artifactmeta

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/bzip2"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/ulikunitz/xz"
)

const maxControlArchive = 32 << 20

var safeDependency = regexp.MustCompile(`^[a-z0-9][a-z0-9+.:~|()<>=! -]*$`)

func analyzeDeb(m *Metadata, f *os.File) error {
	controlFound := false
	dataFound := false
	err := walkAR(f, func(name string, r io.Reader, size int64) error {
		lower := strings.ToLower(name)
		switch {
		case strings.HasPrefix(lower, "control.tar"):
			if size > maxControlArchive {
				return fmt.Errorf("deb control archive is too large")
			}
			data, err := io.ReadAll(r)
			if err != nil {
				return fmt.Errorf("read deb control archive: %w", err)
			}
			fields, err := parseControlTar(lower, bytes.NewReader(data))
			if err != nil {
				return err
			}
			controlFound = true
			if version := strings.TrimSpace(fields["version"]); version != "" {
				m.Version = version
			}
			if arch := normalizeArch(fields["architecture"]); arch != "" {
				m.Arch = arch
			}
			for _, key := range []string{"depends", "pre-depends"} {
				for _, dep := range strings.Split(fields[key], ",") {
					addDependency(&m.DepsPkgs, dep)
				}
			}
		case strings.HasPrefix(lower, "data.tar"):
			dataFound = true
			return scanDataTar(lower, r, m)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if !controlFound {
		return fmt.Errorf("deb control archive not found")
	}
	if !dataFound {
		m.Warnings = append(m.Warnings, "data_archive_missing")
	}
	return nil
}

func walkAR(f *os.File, visit func(string, io.Reader, int64) error) error {
	magic := make([]byte, 8)
	if _, err := io.ReadFull(f, magic); err != nil {
		return fmt.Errorf("read deb archive: %w", err)
	}
	if string(magic) != "!<arch>\n" {
		return fmt.Errorf("invalid deb archive signature")
	}
	var longNames []byte
	info, err := f.Stat()
	if err != nil {
		return fmt.Errorf("stat deb archive: %w", err)
	}
	fileSize := info.Size()
	for {
		header := make([]byte, 60)
		if _, err := io.ReadFull(f, header); err != nil {
			if err == io.EOF {
				return nil
			}
			return fmt.Errorf("read deb member header: %w", err)
		}
		if string(header[58:]) != "`\n" {
			return fmt.Errorf("invalid deb member header")
		}
		size, err := strconv.ParseInt(strings.TrimSpace(string(header[48:58])), 10, 64)
		if err != nil || size < 0 {
			return fmt.Errorf("invalid deb member size")
		}
		offset, err := f.Seek(0, io.SeekCurrent)
		if err != nil {
			return err
		}
		if size > fileSize-offset {
			return fmt.Errorf("invalid deb member size")
		}
		rawName := strings.TrimSpace(string(header[:16]))
		if rawName == "//" {
			if size > maxControlArchive {
				return fmt.Errorf("deb long-name table is too large")
			}
			longNames, err = io.ReadAll(io.LimitReader(f, size))
			if err != nil {
				return err
			}
		} else if rawName != "/" && rawName != "/SYM64/" {
			name := rawName
			if strings.HasPrefix(rawName, "/") {
				if start, err := strconv.Atoi(strings.TrimPrefix(rawName, "/")); err == nil && start >= 0 && start < len(longNames) {
					if end := strings.IndexByte(string(longNames[start:]), '\n'); end >= 0 {
						name = strings.TrimSuffix(string(longNames[start:start+end]), "/")
					}
				}
			}
			memberOffset, memberSize := offset, size
			if strings.HasPrefix(name, "#1/") {
				nameLen, err := strconv.Atoi(strings.TrimPrefix(name, "#1/"))
				if err != nil || nameLen < 0 || nameLen > maxMetadataBytes || int64(nameLen) > size {
					return fmt.Errorf("invalid deb extended member name")
				}
				nameData := make([]byte, nameLen)
				if _, err := io.ReadFull(io.NewSectionReader(f, offset, int64(nameLen)), nameData); err != nil {
					return err
				}
				name = strings.TrimRight(string(nameData), "\x00")
				memberOffset += int64(nameLen)
				memberSize -= int64(nameLen)
			}
			if err := visit(strings.TrimSuffix(name, "/"), io.NewSectionReader(f, memberOffset, memberSize), memberSize); err != nil {
				return err
			}
		}
		if _, err := f.Seek(offset+size+(size&1), io.SeekStart); err != nil {
			return err
		}
	}
}

func parseControlTar(name string, r io.Reader) (map[string]string, error) {
	fields := map[string]string{}
	truncated, err := scanTar(name, r, maxControlArchive, func(hdr *tar.Header, tr *tar.Reader, base string) error {
		if base != "control" || (hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA) || hdr.Size > maxMetadataBytes {
			return nil
		}
		data, err := io.ReadAll(io.LimitReader(tr, hdr.Size))
		if err != nil {
			return err
		}
		scanner := bufio.NewScanner(bytes.NewReader(data))
		current := ""
		for scanner.Scan() {
			line := strings.TrimRight(scanner.Text(), "\r")
			if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
				if current != "" {
					fields[current] += " " + strings.TrimSpace(line)
				}
				continue
			}
			key, value, ok := strings.Cut(line, ":")
			if !ok {
				current = ""
				continue
			}
			current = strings.ToLower(strings.TrimSpace(key))
			fields[current] = strings.TrimSpace(value)
		}
		return scanner.Err()
	})
	if err != nil {
		return fields, err
	}
	if truncated {
		return fields, fmt.Errorf("deb control archive scan truncated")
	}
	return fields, nil
}

func scanDataTar(name string, r io.Reader, m *Metadata) error {
	seenUnits := map[string]struct{}{}
	truncated, err := scanTar(name, r, maxTarBytes, func(hdr *tar.Header, _ *tar.Reader, base string) error {
		if strings.HasSuffix(base, ".service") && hdr.Typeflag != tar.TypeDir {
			unit := strings.TrimSpace(path.Base(hdr.Name))
			if unit != "" {
				if _, exists := seenUnits[unit]; !exists {
					seenUnits[unit] = struct{}{}
					m.Units = append(m.Units, unit)
				}
			}
		}
		return nil
	})
	if truncated {
		addUnique(&m.Warnings, "archive_scan_truncated")
	}
	return err
}

func scanTar(name string, r io.Reader, limit int64, visit func(*tar.Header, *tar.Reader, string) error) (bool, error) {
	decoded, closer, err := decompressTar(name, r)
	if err != nil {
		return false, fmt.Errorf("open %s: %w", name, err)
	}
	if closer != nil {
		defer closer.Close()
	}
	tr := tar.NewReader(decoded)
	var total int64
	entries := 0
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("parse %s: %w", name, err)
		}
		entries++
		if hdr.Size < 0 || hdr.Size > limit-total || entries > maxTarEntries {
			return true, nil
		}
		total += hdr.Size
		base := strings.ToLower(path.Base(strings.ReplaceAll(hdr.Name, `\`, "/")))
		if err := visit(hdr, tr, base); err != nil {
			return false, err
		}
	}
}

func decompressTar(name string, r io.Reader) (io.Reader, io.Closer, error) {
	switch {
	case strings.HasSuffix(name, ".gz"):
		zr, err := gzip.NewReader(r)
		return zr, zr, err
	case strings.HasSuffix(name, ".xz"):
		zr, err := xz.NewReader(r)
		return zr, nil, err
	case strings.HasSuffix(name, ".bz2"):
		return bzip2.NewReader(r), nil, nil
	default:
		return r, nil, nil
	}
}

func addDependency(values *[]string, value string) {
	value = strings.Join(strings.Fields(value), " ")
	if value == "" || !safeDependency.MatchString(value) {
		return
	}
	addUnique(values, value)
}

func normalizeArch(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "amd64", "x86_64":
		return "amd64"
	case "arm64", "aarch64":
		return "arm64"
	case "armhf", "armv7hf", "armv7":
		return "armhf"
	case "all":
		return "all"
	default:
		return strings.TrimSpace(value)
	}
}
