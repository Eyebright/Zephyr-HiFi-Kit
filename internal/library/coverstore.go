package library

import (
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// hasCoverBlobColumn reports whether the pre-offload covers.data column is
// still present. Fresh databases never get it; older ones keep it until
// MigrateCovers offloads the bytes and rebuilds the table.
func hasCoverBlobColumn(db *sql.DB) (bool, error) {
	rows, err := db.Query(`PRAGMA table_info(covers)`)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var cid, notNull, pk int
		var name, colType string
		var dflt any
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); err != nil {
			return false, err
		}
		if name == "data" {
			return true, rows.Err()
		}
	}
	return false, rows.Err()
}

// coverInsert is the only writer of the covers table. While a legacy database
// still has the data column it mirrors the bytes there, so an unfinished
// migration can be reverted without losing artwork.
func (s *Service) coverInsert(hash, mime string, data []byte, now int64) (string, []any) {
	if s.keepCoverBlob {
		return `INSERT OR IGNORE INTO covers (hash,mime,data,created_at) VALUES(?,?,?,?)`,
			[]any{hash, mime, data, now}
	}
	return `INSERT OR IGNORE INTO covers (hash,mime,created_at) VALUES(?,?,?)`,
		[]any{hash, mime, now}
}

// Album art lives outside SQLite as content-addressed files:
//
//	<artwork>/<hash[0:2]>/<hash>         original, mime comes from covers.mime
//	<artwork>/<hash[0:2]>/<hash>@<size>  rendered variant, mime sniffed
//
// The hash is the sha256 of the bytes, so the filename is simultaneously an
// integrity check and an immutable HTTP cache key. Two hex digits of sharding
// keeps directories small enough for a NAS filesystem to stat quickly. Serving a
// 700 KB picture from disk is also what stops cover requests from queueing
// behind the single pooled database connection.
type coverStore struct{ root string }

func newCoverStore(root string) *coverStore { return &coverStore{root: root} }

var errCoverHash = errors.New("invalid cover hash")

// isCoverHash guards every path built from a hash that arrived over HTTP.
func isCoverHash(hash string) bool {
	if len(hash) != 64 {
		return false
	}
	for i := 0; i < len(hash); i++ {
		if c := hash[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// IsCoverHash reports whether s is a bare sha256 hex digest. Cover URLs name a
// file under the artwork directory, so HTTP handlers must reject anything else
// before a path is built from it.
func IsCoverHash(s string) bool { return isCoverHash(s) }

func (c *coverStore) originalPath(hash string) (string, error) {
	if !isCoverHash(hash) {
		return "", errCoverHash
	}
	return filepath.Join(c.root, hash[:2], hash), nil
}

func (c *coverStore) variantPath(hash string, size int) (string, error) {
	base, err := c.originalPath(hash)
	if err != nil {
		return "", err
	}
	if !CoverSizes[size] {
		return "", fmt.Errorf("unsupported cover size %d", size)
	}
	return base + "@" + strconv.Itoa(size), nil
}

// put commits data atomically. An existing file of the same length is kept, so
// rescans and an interrupted migration both skip finished work.
func (c *coverStore) put(full string, data []byte) error {
	if fi, err := os.Stat(full); err == nil && fi.Mode().IsRegular() && fi.Size() == int64(len(data)) {
		return nil
	}
	dir := filepath.Dir(full)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create artwork dir: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".part-*")
	if err != nil {
		return fmt.Errorf("create artwork temp: %w", err)
	}
	name := tmp.Name()
	defer os.Remove(name) // no-op once renamed
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("write artwork: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close artwork: %w", err)
	}
	fi, err := os.Stat(name)
	if err != nil {
		return fmt.Errorf("stat artwork: %w", err)
	}
	if fi.Size() != int64(len(data)) {
		return fmt.Errorf("short artwork write: %d of %d bytes", fi.Size(), len(data))
	}
	if err := os.Rename(name, full); err != nil {
		return fmt.Errorf("commit artwork: %w", err)
	}
	return nil
}

// PutOriginal stores an extracted picture under its own hash.
func (c *coverStore) PutOriginal(hash string, data []byte) error {
	full, err := c.originalPath(hash)
	if err != nil {
		return err
	}
	return c.put(full, data)
}

// PutVariant stores a rendered thumbnail.
func (c *coverStore) PutVariant(hash string, size int, data []byte) error {
	full, err := c.variantPath(hash, size)
	if err != nil {
		return err
	}
	return c.put(full, data)
}

func (c *coverStore) Exists(hash string) bool {
	full, err := c.originalPath(hash)
	if err != nil {
		return false
	}
	fi, err := os.Stat(full)
	return err == nil && fi.Mode().IsRegular() && fi.Size() > 0
}

// openOriginal returns the stored picture for streaming. A missing file yields
// an error satisfying errors.Is(err, fs.ErrNotExist).
func (c *coverStore) openOriginal(hash string) (*os.File, int64, time.Time, error) {
	full, err := c.originalPath(hash)
	if err != nil {
		return nil, 0, time.Time{}, err
	}
	return openCoverFile(full)
}

func (c *coverStore) openVariant(hash string, size int) (*os.File, int64, time.Time, error) {
	full, err := c.variantPath(hash, size)
	if err != nil {
		return nil, 0, time.Time{}, err
	}
	return openCoverFile(full)
}

func openCoverFile(full string) (*os.File, int64, time.Time, error) {
	f, err := os.Open(full)
	if err != nil {
		return nil, 0, time.Time{}, err
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, 0, time.Time{}, err
	}
	if !fi.Mode().IsRegular() || fi.Size() == 0 {
		f.Close()
		return nil, 0, time.Time{}, fs.ErrNotExist
	}
	return f, fi.Size(), fi.ModTime(), nil
}

func (c *coverStore) readVariant(hash string, size int) ([]byte, bool) {
	full, err := c.variantPath(hash, size)
	if err != nil {
		return nil, false
	}
	data, err := os.ReadFile(full)
	if err != nil || len(data) == 0 {
		return nil, false
	}
	return data, true
}

// Remove unlinks an original and every variant rendered from it. Missing files
// are not an error: callers delete rows and disk contents independently.
func (c *coverStore) Remove(hashes []string) {
	for _, hash := range hashes {
		full, err := c.originalPath(hash)
		if err != nil {
			continue
		}
		if siblings, err := filepath.Glob(full + "@*"); err == nil {
			for _, sibling := range siblings {
				_ = os.Remove(sibling)
			}
		}
		_ = os.Remove(full)
	}
}

// OriginalBytes sums the originals behind the given hashes. The orphan preview
// needs it: a cleanup row is only worth confirming when the operator can see how
// much disk it frees. A file the database still lists but the disk lost counts as
// zero, matching what Remove will report after the fact.
func (c *coverStore) OriginalBytes(hashes []string) int64 {
	var total int64
	for _, hash := range hashes {
		full, err := c.originalPath(hash)
		if err != nil {
			continue
		}
		if fi, err := os.Stat(full); err == nil && fi.Mode().IsRegular() {
			total += fi.Size()
		}
	}
	return total
}

// Usage reports the bytes and files currently held on disk. Variants count too:
// the tile answers "how much disk does album art take".
func (c *coverStore) Usage() (int64, int64) {
	var bytes, files int64
	_ = filepath.WalkDir(c.root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // a half-written tree is reported by Missing, not here
		}
		if d.IsDir() {
			return nil
		}
		// A crash between write and rename leaves .part-* files behind.
		if len(d.Name()) > 0 && d.Name()[0] == '.' {
			return nil
		}
		if fi, err := d.Info(); err == nil && fi.Mode().IsRegular() {
			bytes += fi.Size()
			files++
		}
		return nil
	})
	return bytes, files
}

// Missing counts indexed covers whose file is gone, which happens when the
// artwork directory is lost while the database survives. The scan backfill
// re-extracts them, so this is a reporting number rather than a repair path.
func (c *coverStore) Missing(hashes []string) int64 {
	var missing int64
	for _, hash := range hashes {
		if !c.Exists(hash) {
			missing++
		}
	}
	return missing
}
