package library

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hifihub/server/internal/media"
)

// neverEOFObject is the regression stand-in for the 2026-12 Baidu bug: a remote
// object whose reads never advance to EOF. Two flavours matter — one that always
// fills the buffer (an infinite body), one that returns zero bytes with no error
// (a stuck socket). Both must be stopped by the bounded copy, not trusted.
type neverEOFObject struct {
	size    int64
	fillAll bool // true: always fill and return nil; false: always return 0,nil
	readAt  func(p []byte, off int64) (int, error)
	closed  bool
}

func (o *neverEOFObject) Size() int64 { return o.size }
func (o *neverEOFObject) Close() error {
	o.closed = true
	return nil
}
func (o *neverEOFObject) Read(p []byte) (int, error) {
	if o.readAt != nil {
		return o.readAt(p, 0)
	}
	if o.fillAll {
		for i := range p {
			p[i] = 'x'
		}
		return len(p), nil
	}
	return 0, nil
}
func (o *neverEOFObject) ReadAt(p []byte, off int64) (int, error) {
	if o.readAt != nil {
		return o.readAt(p, off)
	}
	if o.fillAll {
		for i := range p {
			p[i] = 'x'
		}
		return len(p), nil // never io.EOF, the exact production shape
	}
	return 0, nil // zero progress, no error
}

// neverEOFClient opens every path as the given object.
type neverEOFClient struct{ obj RemoteObject }

func (c *neverEOFClient) List(context.Context, string) ([]RemoteEntry, error) { return nil, nil }
func (c *neverEOFClient) ListTree(context.Context, func(RemoteEntry) error) (int, error) {
	return 0, nil
}
func (c *neverEOFClient) Open(context.Context, string) (RemoteObject, error) { return c.obj, nil }
func (c *neverEOFClient) Stat(context.Context, string) (RemoteEntry, error) {
	return RemoteEntry{}, nil
}
func (c *neverEOFClient) Incomplete() bool { return false }
func (c *neverEOFClient) Close()           {}

// scratchTagsFiles lists leftover tags-* files under root, the residue the hang
// left behind and the cleanup every failure path must guarantee.
func scratchTagsFiles(t *testing.T, root string) []string {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasPrefix(e.Name(), "tags-") {
			out = append(out, e.Name())
		}
	}
	return out
}

// TestCopyRemoteBoundedStopsNeverEOFObject is the core regression: a body that
// never returns EOF must be stopped at the byte limit, not copied forever.
func TestCopyRemoteBoundedStopsNeverEOFObject(t *testing.T) {
	obj := &neverEOFObject{size: 1 << 20, fillAll: true}
	var dst countingWriter
	done := make(chan struct{})
	var n int64
	var err error
	go func() {
		n, err = copyRemoteBounded(context.Background(), &dst, obj, 4096)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("bounded copy against a never-EOF object did not terminate (the 2026-12 hang)")
	}
	if err != nil {
		t.Fatalf("bounded copy: %v", err)
	}
	if n != 4096 {
		t.Fatalf("wrote %d bytes, want exactly the limit 4096", n)
	}
}

// TestCopyRemoteBoundedRejectsZeroProgress proves a stuck read that returns no
// bytes and no error cannot spin the loop.
func TestCopyRemoteBoundedRejectsZeroProgress(t *testing.T) {
	obj := &neverEOFObject{size: 1 << 20, fillAll: false}
	var dst countingWriter
	_, err := copyRemoteBounded(context.Background(), &dst, obj, 4096)
	if !errors.Is(err, io.ErrNoProgress) {
		t.Fatalf("zero-progress copy: err = %v, want io.ErrNoProgress", err)
	}
}

// TestCopyRemoteBoundedHonoursContext proves a cancellation interrupts the copy
// between chunks.
func TestCopyRemoteBoundedHonoursContext(t *testing.T) {
	// A read that blocks until the context dies, then reports the cancellation.
	obj := &neverEOFObject{size: 1 << 20}
	obj.readAt = func(p []byte, off int64) (int, error) {
		return 0, io.ErrNoProgress // force the loop to re-check ctx each round
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var dst countingWriter
	_, err := copyRemoteBounded(ctx, &dst, obj, 1<<20)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled copy: err = %v, want context.Canceled", err)
	}
}

type countingWriter struct{ n int64 }

func (w *countingWriter) Write(p []byte) (int, error) {
	w.n += int64(len(p))
	return len(p), nil
}

// TestDescribeRemoteMaterializedCleansUpOnNeverEOF drives the full path: a
// never-EOF object under the size cap must terminate, and no tags-* residue may
// survive in the scratch directory afterwards.
func TestDescribeRemoteMaterializedCleansUpOnNeverEOF(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	root := t.TempDir()
	obj := &neverEOFObject{size: 8192, fillAll: true}
	client := &neverEOFClient{obj: obj}
	e := RemoteEntry{Path: "M/a.m4a", Name: "a.m4a", Size: 8192}

	done := make(chan struct{})
	go func() {
		_, _, _ = s.describeRemoteMaterialized(context.Background(), client, root, "M/a.m4a", e, media.ProbeResult{}, 8192, "auto")
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("describeRemoteMaterialized against a never-EOF object did not terminate")
	}
	if !obj.closed {
		t.Error("remote object was not closed")
	}
	if left := scratchTagsFiles(t, root); len(left) != 0 {
		t.Fatalf("scratch residue after materialize: %v", left)
	}
}

// TestDescribeRemoteMaterializedSkipsOversize proves the size cap is enforced
// before any temp file is created.
func TestDescribeRemoteMaterializedSkipsOversize(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	root := t.TempDir()
	client := &neverEOFClient{obj: &neverEOFObject{size: maxRemoteTagFetch + 1, fillAll: true}}
	e := RemoteEntry{Path: "M/big.m4a", Name: "big.m4a", Size: maxRemoteTagFetch + 1}
	_, _, err := s.describeRemoteMaterialized(context.Background(), client, root, "M/big.m4a", e, media.ProbeResult{}, maxRemoteTagFetch+1, "auto")
	if err != nil {
		t.Fatalf("oversize should be skipped, not errored: %v", err)
	}
	if left := scratchTagsFiles(t, root); len(left) != 0 {
		t.Fatalf("oversize materialize created residue: %v", left)
	}
}

// TestDescribeRemoteMaterializedCleansUpOnIncompleteCopy proves a body shorter
// than declared is treated as a failure and still leaves no residue.
func TestDescribeRemoteMaterializedCleansUpOnIncompleteCopy(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	root := t.TempDir()
	// ReadAt returns EOF after 10 bytes while size declares 8192.
	body := []byte("0123456789")
	obj := &neverEOFObject{size: 8192}
	obj.readAt = func(p []byte, off int64) (int, error) {
		if off >= int64(len(body)) {
			return 0, io.EOF
		}
		n := copy(p, body[off:])
		return n, nil
	}
	client := &neverEOFClient{obj: obj}
	e := RemoteEntry{Path: "M/a.ogg", Name: "a.ogg", Size: 8192}
	_, _, err := s.describeRemoteMaterialized(context.Background(), client, root, "M/a.ogg", e, media.ProbeResult{}, 8192, "auto")
	if err == nil || !strings.Contains(err.Error(), "不完整") {
		t.Fatalf("short copy: err = %v, want an incomplete-download error", err)
	}
	if left := scratchTagsFiles(t, root); len(left) != 0 {
		t.Fatalf("scratch residue after incomplete copy: %v", left)
	}
}

// scratchRootIsPerMount documents the directory shape the janitor relies on:
// <webdavDir>/<mountID>/tags-*.
func TestScratchRootIsPerMount(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	got := s.remoteDir("mnt-1")
	want := filepath.Join(s.webdavDir, "mnt-1")
	if got != want {
		t.Fatalf("remoteDir = %q, want %q", got, want)
	}
}

// bytesObject is a well-behaved in-memory RemoteObject: reads terminate at EOF
// like a real body, unlike neverEOFObject.
type bytesObject struct {
	data   []byte
	closed bool
	off    int64
}

func (o *bytesObject) Size() int64 { return int64(len(o.data)) }
func (o *bytesObject) Close() error {
	o.closed = true
	return nil
}
func (o *bytesObject) Read(p []byte) (int, error) {
	if o.off >= int64(len(o.data)) {
		return 0, io.EOF
	}
	n := copy(p, o.data[o.off:])
	o.off += int64(n)
	return n, nil
}
func (o *bytesObject) ReadAt(p []byte, off int64) (int, error) {
	return bytes.NewReader(o.data).ReadAt(p, off)
}

// mp4Box builds one MP4 atom from concatenated payloads.
func mp4Box(kind string, payload ...[]byte) []byte {
	body := bytes.Join(payload, nil)
	b := make([]byte, 8+len(body))
	binary.BigEndian.PutUint32(b[:4], uint32(8+len(body)))
	copy(b[4:8], kind)
	copy(b[8:], body)
	return b
}

// taggedMP4Bytes assembles a minimal M4A: ftyp + moov(udta(meta(ilst(©nam)))).
func taggedMP4Bytes(title string) []byte {
	data := make([]byte, 8+len(title))
	binary.BigEndian.PutUint32(data[:4], 1) // type 1 = UTF-8 text
	copy(data[8:], title)
	ilst := mp4Box("ilst", mp4Box("\xA9nam", mp4Box("data", data)))
	meta := mp4Box("meta", []byte{0, 0, 0, 0}, ilst)
	moov := mp4Box("moov", mp4Box("udta", meta))
	ftyp := mp4Box("ftyp", []byte("M4A "), []byte{0, 0, 0, 0}, []byte("M4A isom"))
	return append(ftyp, moov...)
}

// TestDescribeRemotePrefersRangeTags proves an MP4-family file is described
// through Range-only parsing: tags come back, the object is closed, and the
// scratch directory is never touched (no materialisation, no download).
func TestDescribeRemotePrefersRangeTags(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	root := t.TempDir()
	data := taggedMP4Bytes("Range 标题")
	obj := &bytesObject{data: data}
	client := &neverEOFClient{obj: obj}
	e := RemoteEntry{Path: "M/a.m4a", Name: "a.m4a", Size: int64(len(data))}

	_, tags, err := s.describeRemote(context.Background(), client, root, "M/a.m4a", e, "auto")
	if err != nil {
		t.Fatalf("describeRemote: %v", err)
	}
	if tags.Title != "Range 标题" {
		t.Fatalf("Title = %q, want Range 标题", tags.Title)
	}
	if !obj.closed {
		t.Error("remote object was not closed")
	}
	if left := scratchTagsFiles(t, root); len(left) != 0 {
		t.Fatalf("range-tag path materialized a temp file: %v", left)
	}
}

// TestDescribeRemoteFallsBackToMaterializeOnCorruptRange proves a container the
// range parser rejects still gets described via the (bounded) materialise path,
// again without residue.
func TestDescribeRemoteFallsBackToMaterializeOnCorruptRange(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	root := t.TempDir()
	data := taggedMP4Bytes("损坏标题")
	data = data[:len(data)-12] // moov now claims bytes past EOF
	obj := &bytesObject{data: data}
	client := &neverEOFClient{obj: obj}
	e := RemoteEntry{Path: "M/bad.m4a", Name: "bad.m4a", Size: int64(len(data))}

	_, _, err := s.describeRemote(context.Background(), client, root, "M/bad.m4a", e, "auto")
	if err != nil {
		t.Fatalf("describeRemote should fall back, not fail: %v", err)
	}
	if !obj.closed {
		t.Error("remote object was not closed")
	}
	if left := scratchTagsFiles(t, root); len(left) != 0 {
		t.Fatalf("materialize fallback left residue: %v", left)
	}
}
