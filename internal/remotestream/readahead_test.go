package remotestream

import (
	"bytes"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeUpstream is a metered stand-in for an opened object: it serves content of a
// deterministic pattern, counts every ReadAt, and can be told to lag or fail windows.
type fakeUpstream struct {
	data []byte

	mu       sync.Mutex
	reads    int64          // ReadAt calls so far
	lag      time.Duration  // sleep inside each ReadAt
	failFrom int64          // fail (no bytes) fetches starting at this offset, once
	failed   map[int64]bool // consumed failures
	closed   int32
}

func newFake(size int) *fakeUpstream {
	data := make([]byte, size)
	for i := range data {
		data[i] = byte(i*31 + i/readChunk)
	}
	return &fakeUpstream{data: data, failFrom: -1, failed: map[int64]bool{}}
}

func (f *fakeUpstream) ReadAt(p []byte, off int64) (int, error) {
	atomic.AddInt64(&f.reads, 1)
	if f.lag > 0 {
		time.Sleep(f.lag)
	}
	f.mu.Lock()
	fail := f.failFrom >= 0 && off == f.failFrom && !f.failed[off]
	if fail {
		f.failed[off] = true
	}
	f.mu.Unlock()
	if fail {
		return 0, errors.New("fake: window rejected")
	}
	if off >= int64(len(f.data)) {
		return 0, io.EOF
	}
	n := copy(p, f.data[off:])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

func (f *fakeUpstream) Close() error {
	atomic.StoreInt32(&f.closed, 1)
	return nil
}

func (f *fakeUpstream) readsCount() int64 { return atomic.LoadInt64(&f.reads) }

func readAll(t *testing.T, r io.ReaderAt, size int) []byte {
	t.Helper()
	out := make([]byte, size)
	var off int
	for off < size {
		n, err := r.ReadAt(out[off:], int64(off))
		if n <= 0 {
			if errors.Is(err, io.EOF) {
				break
			}
			t.Fatalf("ReadAt(%d): n=%d err=%v", off, n, err)
		}
		off += n
		if errors.Is(err, io.EOF) {
			break
		}
	}
	if off != size {
		t.Fatalf("read %d of %d bytes", off, size)
	}
	return out
}

func TestReadAheadServesTheWholeObject(t *testing.T) {
	size := 3*readChunk + 1234
	src := newFake(size)
	a := newAhead(src, int64(size), readChunk*2)
	if a == nil {
		t.Fatal("newAhead returned nil for a positive bank and size")
	}
	defer a.Close()
	got := readAll(t, a, size)
	if !bytes.Equal(got, src.data) {
		t.Fatal("read-ahead changed bytes")
	}
}

func TestReadAheadHitsAreServedFromTheBank(t *testing.T) {
	src := newFake(2 * readChunk)
	a := newAhead(src, int64(len(src.data)), readChunk*4)
	defer a.Close()
	// First pass primes the bank (through direct misses or prefetch), second pass must
	// not add upstream reads for ranges that stayed cached.
	readAll(t, a, 2*readChunk)
	time.Sleep(50 * time.Millisecond) // let workers settle
	before := src.readsCount()
	if again := readAll(t, a, 2*readChunk); !bytes.Equal(again, src.data) {
		t.Fatal("second pass corrupted")
	}
	if after := src.readsCount(); after != before {
		t.Fatalf("cached window refetched: reads %d -> %d", before, after)
	}
}

func TestReadAheadRunsAheadOfTheConsumer(t *testing.T) {
	src := newFake(8 * readChunk)
	src.lag = 5 * time.Millisecond
	a := newAhead(src, int64(len(src.data)), readChunk*2)
	defer a.Close()
	// Consume exactly one block: reads beyond the consumer's window prove the prefetch
	// cursor runs toward want+bank on its own.
	out := make([]byte, readChunk)
	if n, err := a.ReadAt(out, 0); n != readChunk || err != nil {
		t.Fatalf("first block: n=%d err=%v", n, err)
	}
	if !bytes.Equal(out, src.data[:readChunk]) {
		t.Fatal("first block corrupted")
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && src.readsCount() < 4 {
		time.Sleep(10 * time.Millisecond)
	}
	if src.readsCount() < 4 {
		t.Fatalf("prefetch stalled at %d upstream reads without consumer demand", src.readsCount())
	}
	// And the bank must not run away past want+bank (size cap minus the tail): with
	// bank=2 chunks the cursor stops at want+bank.
	time.Sleep(100 * time.Millisecond)
	high := src.readsCount()
	if high > 5 {
		t.Fatalf("bank overran want+bank: %d reads for a 2-chunk bank", high)
	}
}

func TestReadAheadSkipsHolesAndStillServes(t *testing.T) {
	src := newFake(4 * readChunk)
	src.failFrom = readChunk // the second block's prefetch attempt fails once
	a := newAhead(src, int64(len(src.data)), readChunk*8)
	defer a.Close()
	// Give the workers a beat to take the bait and record the hole.
	if _, err := a.ReadAt(make([]byte, readChunk), 0); err != nil {
		t.Fatalf("prime read: %v", err)
	}
	time.Sleep(80 * time.Millisecond)
	got := readAll(t, a, 4*readChunk)
	if !bytes.Equal(got, src.data) {
		t.Fatal("hole not repaired by the direct path")
	}
}

func TestReadAheadCloseJoinsWorkersAndReleasesUpstream(t *testing.T) {
	src := newFake(16 * readChunk)
	src.lag = 20 * time.Millisecond // workers will be mid-fetch at Close time
	a := newAhead(src, int64(len(src.data)), readChunk*8)
	if _, err := a.ReadAt(make([]byte, readChunk), 0); err != nil {
		t.Fatalf("read: %v", err)
	}
	time.Sleep(30 * time.Millisecond)
	if err := a.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if atomic.LoadInt32(&src.closed) != 1 {
		t.Fatal("upstream not released")
	}
	quiet := src.readsCount()
	time.Sleep(150 * time.Millisecond)
	if moved := src.readsCount() - quiet; moved != 0 {
		t.Fatalf("%d upstream reads after Close", moved)
	}
	if err := a.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
}

func TestReadAheadDisabledForUnknownSize(t *testing.T) {
	src := newFake(readChunk)
	if a := newAhead(src, 0, readChunk*2); a != nil {
		a.Close()
		t.Fatal("bank opened for a size the upstream would not state")
	}
	if a := newAhead(src, int64(readChunk), 0); a != nil {
		a.Close()
		t.Fatal("bank opened for a zero budget")
	}
}
