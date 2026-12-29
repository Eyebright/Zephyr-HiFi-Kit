package remotestream

import (
	"errors"
	"io"
	"sync"
)

// Read-ahead turns the proxy from a pipe into a bank.
//
// Cloud drives — Baidu above all — answer a track with a fast burst and then throttle the
// link to a crawl, and the crawl often runs below the track's own bitrate. Served strictly
// on demand, every idle moment of the decoder (a full terminal buffer, a paused play, even
// the gaps between chunk fetches) leaves the upstream socket silent, so the burst phase is
// wasted and the crawl phase starves ffmpeg the instant the terminal drains.
//
// The bank reads ahead of the decoder instead: a few workers fetch the next blocks of the
// object as separate range requests, which on a per-connection-throttled CDN also raises
// the aggregate rate, and keep them in memory until the decoder arrives. Bursts become
// slack that rides out the crawl; when the link truly cannot sustain the bitrate, the bank
// only delays the stall, which is still what the console needs to matter.
//
// Correctness rules over speed: a read that misses the bank goes straight to the upstream,
// a failed prefetch only ever leaves a hole (never wrong bytes), and Close joins the
// workers before releasing the underlying object, so nothing reads a closed upstream.
const (
	// readAheadWorkers is how many range fetches run concurrently per request. Three
	// is the usual sweet spot against per-connection throttling without tripping the
	// CDN's parallel-connection heuristics. Hosts pick the bank size; the library uses
	// roughly twenty seconds of a cloud bitrate.
	readAheadWorkers = 3
)

// ahead wraps one opened object with the prefetching bank. One instance serves one
// request, from OpenRemote to the handler's deferred Close.
type ahead struct {
	src   ReaderAtCloser
	size  int64
	bank  int64
	block int64

	mu     sync.Mutex
	cond   *sync.Cond // workers sleep until want advances or the wrapper closes
	blocks map[int64][]byte
	cached int64
	hi     int64 // exclusive end of the prefetched region (block cursor)
	want   int64 // furthest read end the decoder has asked for
	closed bool

	wg sync.WaitGroup
}

func newAhead(src ReaderAtCloser, size, bank int64) *ahead {
	if bank <= 0 || size <= 0 {
		// A bank over the whole object would evict as fast as it fills; and an unknown
		// size has no end for the cursor to stop at. Either way the direct path is the
		// honest one.
		return nil
	}
	if bank < readChunk {
		bank = readChunk
	}
	a := &ahead{src: src, size: size, bank: bank, block: readChunk, blocks: make(map[int64][]byte)}
	a.cond = sync.NewCond(&a.mu)
	a.wg.Add(readAheadWorkers)
	for i := 0; i < readAheadWorkers; i++ {
		go a.run()
	}
	return a
}

// run is one prefetch worker. It claims the next block under the lock, fetches it without
// holding the lock (the whole point: concurrent ranges), then installs it. A failed fetch
// just moves the cursor past the hole — the decoder will re-read it directly from the
// upstream if it lands there.
func (a *ahead) run() {
	defer a.wg.Done()
	a.mu.Lock()
	for {
		for !a.closed && a.hi >= a.stopLocked() {
			a.cond.Wait()
		}
		if a.closed {
			a.mu.Unlock()
			return
		}
		off := a.hi
		stop := a.stopLocked()
		n := stop - off
		if n > a.block {
			n = a.block
		}
		a.hi = off + n
		a.mu.Unlock()

		buf := make([]byte, int(n))
		read, err := a.src.ReadAt(buf, off)
		if read <= 0 || (err != nil && !errors.Is(err, io.EOF)) {
			a.mu.Lock()
			continue // hole: the cursor already moved past this window
		}
		a.mu.Lock()
		if a.closed {
			a.mu.Unlock()
			return
		}
		if old, dup := a.blocks[off]; dup {
			a.cached -= int64(len(old))
		}
		a.blocks[off] = buf[:read]
		a.cached += int64(read)
		a.evictLocked()
	}
}

// stopLocked is how far the cursor may run: the end of the object, or a bank's length
// ahead of the decoder's furthest known read.
func (a *ahead) stopLocked() int64 {
	stop := a.want + a.bank
	if stop > a.size {
		stop = a.size
	}
	return stop
}

// evictLocked drops the oldest blocks until the bank fits. Sequential readers never ask
// for them again; a rare backward seek just refetches from the upstream.
func (a *ahead) evictLocked() {
	for a.cached > a.bank {
		oldest := int64(-1)
		for off := range a.blocks {
			if oldest < 0 || off < oldest {
				oldest = off
			}
		}
		if oldest < 0 {
			return
		}
		a.cached -= int64(len(a.blocks[oldest]))
		delete(a.blocks, oldest)
	}
}

func (a *ahead) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 || off >= a.size {
		return 0, io.EOF
	}
	end := off + int64(len(p))
	if end > a.size {
		end = a.size
	}
	a.mu.Lock()
	if a.coveredLocked(off, end) {
		var n int
		for pos := off; pos < end; {
			blk, ok := a.blocks[pos-(pos%a.block)]
			if !ok {
				break
			}
			in := pos % a.block
			take := int64(len(blk)) - in
			if pos+take > end {
				take = end - pos
			}
			n += copy(p[n:n+int(take)], blk[in:in+take])
			pos += take
		}
		a.noteLocked(end)
		a.mu.Unlock()
		if n < len(p) && end == a.size {
			return n, io.EOF
		}
		return n, nil
	}
	a.noteLocked(end)
	a.mu.Unlock()
	// Miss (or a hole left by a failed prefetch): read straight through. The prefetch
	// cursor has already passed this region, so no worker duplicates this fetch under
	// normal sequential flow.
	return a.src.ReadAt(p, off)
}

// coveredLocked reports whether every block touching [from,to) is in the bank.
func (a *ahead) coveredLocked(from, to int64) bool {
	for pos := from - from%a.block; pos < to; pos += a.block {
		blk, ok := a.blocks[pos]
		if !ok || pos+int64(len(blk)) < min64(pos+a.block, to) {
			return false
		}
		if pos >= a.size {
			return false
		}
	}
	return true
}

// noteLocked records how far the decoder wants the bank to have run ahead, and wakes the
// workers when the demand moved.
func (a *ahead) noteLocked(end int64) {
	if end > a.want {
		a.want = end
		a.cond.Broadcast()
	}
}

func (a *ahead) Close() error {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return nil
	}
	a.closed = true
	a.cond.Broadcast()
	a.mu.Unlock()
	a.wg.Wait() // no worker touches src past this point
	return a.src.Close()
}

func min64(x, y int64) int64 {
	if x < y {
		return x
	}
	return y
}
