package artifactmeta

import (
	"archive/tar"
	"compress/bzip2"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
)

const (
	maxMetadataBytes = 64 << 10
	maxTarEntries    = 200000
	maxTarBytes      = 2 << 30
)

func analyzeTarBz2(m *Metadata, f *os.File) error {
	zr := bzip2.NewReader(f)
	tr := tar.NewReader(zr)
	var total int64
	entries := 0
	seenUnits := map[string]struct{}{}
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("parse tar.bz2: %w", err)
		}
		entries++
		if hdr.Size < 0 || hdr.Size > maxTarBytes-total || entries > maxTarEntries {
			addUnique(&m.Warnings, "archive_scan_truncated")
			return nil
		}
		total += hdr.Size
		name := strings.TrimPrefix(path.Clean(strings.ReplaceAll(hdr.Name, `\`, "/")), "./")
		base := strings.ToLower(path.Base(name))
		if strings.HasSuffix(base, ".service") && hdr.Typeflag != tar.TypeDir {
			unit := strings.TrimSpace(path.Base(name))
			if unit != "" {
				if _, exists := seenUnits[unit]; !exists {
					seenUnits[unit] = struct{}{}
					m.Units = append(m.Units, unit)
				}
			}
		}
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA {
			continue
		}
		if hdr.Size < 0 || hdr.Size > maxMetadataBytes {
			continue
		}
		if base != "version" && base != "version.txt" && !strings.HasPrefix(base, "version-") {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(tr, hdr.Size))
		if err != nil {
			return fmt.Errorf("read version metadata: %w", err)
		}
		if version := versionFromText(string(data)); version != "" {
			m.Version = version
		}
	}
}
