package library

import (
	"context"
	"io"
	"time"
)

// RemoteEntry is one file or directory from a cloud music source. It is the
// common shape that Baidu, OneDrive and WebDAV all present to the scanner, so
// scanRemoteChanges can walk any of them without knowing which protocol is
// underneath.
//
// Path is mount-relative (no leading slash; "" is the mounted folder itself),
// matching the convention the WebDAV client already established.
type RemoteEntry struct {
	Path  string
	Name  string
	IsDir bool
	Size  int64
	Mtime time.Time
}

// RemoteObject is an opened remote file. It is the common shape that Baidu,
// OneDrive and WebDAV all present for reading file content.
type RemoteObject interface {
	io.ReadCloser
	// ReadAt reads len(b) bytes starting at off.
	ReadAt(p []byte, off int64) (int, error)
	// Size reports the advertised length in bytes.
	Size() int64
}

// RemoteClient is the contract a cloud music source must satisfy. The scan
// pipeline calls ListTree to walk the mounted folder and Open to read each
// file; everything else is source-specific setup.
//
// Implementations must be safe for concurrent use within a single scan (the
// scanner is sequential, but the client may be shared across goroutines for
// future parallel walks).
type RemoteClient interface {
	// List returns the children of dir. dir "" is the mounted folder.
	List(ctx context.Context, dir string) ([]RemoteEntry, error)

	// ListTree walks the mounted folder with one listing per directory, calling
	// fn for every non-directory entry. It returns how many entries were visited.
	// A folder that cannot be listed does not abort the walk; Incomplete reports
	// whether at least one folder failed.
	ListTree(ctx context.Context, fn func(RemoteEntry) error) (int, error)

	// Open describes a file and returns something readable. The returned object
	// must be closed after use.
	Open(ctx context.Context, path string) (RemoteObject, error)

	// Stat describes one resource.
	Stat(ctx context.Context, path string) (RemoteEntry, error)

	// Incomplete reports whether the last ListTree could not read at least one
	// folder. The caller must then treat the catalogue as partial.
	Incomplete() bool

	// Close releases resources. The client must not be used afterwards.
	Close()
}
