//go:build linux || android

package usbfs

import (
	"errors"
	"fmt"
	"io"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

// Capability bit names as <linux/usbdevice_fs.h> defines them, for the report
// the exclusive-output self test shows.
const (
	capZeroPacket        = 0x01
	capBulkContinuation  = 0x02
	capNoPacketSizeLimit = 0x04
	capBulkScatterGather = 0x08
	capReapAfterUnplug   = 0x10
	capMmap              = 0x20
	capDropPrivileges    = 0x40
	capConnInfoEx        = 0x80
	capSuspend           = 0x100
)

const pollIn = 0x0001  // POLLIN: some kernels flag a queued completion with it
const pollOut = 0x0004 // POLLOUT: others flag the reap queue with it

// pollfd is struct pollfd as poll(2) expects it: same on every ABI Go targets,
// because int and short widths do not change.
type pollfd struct {
	fd      int32
	events  int16
	revents int16
}

// Handle drives one already-opened usbfs file descriptor. It does not own the
// descriptor: Java opened it and closes it when the connection goes away, so
// Abandon here only releases the transfers still in flight.
type Handle struct {
	mu    sync.Mutex
	fd    int
	live  map[uintptr]*Transfer
	caps  uint32
	speed int
	// pumpTotals counts URB submissions, OUT completions and feedback
	// completions since New, which the player's telemetry forwards mid-run:
	// the reap cadence is the difference between a paced pump and a starved
	// socket. lastURB and lastActual remember the most recent OUT completion's
	// raw status and delivered bytes, because a retried or error-complete is
	// otherwise invisible until the run ends.
	pumpTotals [3]atomic.Int64
	lastURB    atomic.Int32
	lastActual atomic.Int32
	// pollBroken records that a full poll timeout elapsed while the reap
	// queue already held a completion: this kernel never wakes usbfs poll for
	// transfers, so waits switch to a short sleep cadence.
	pollBroken atomic.Int32
	// lastOut renders the most recent completed OUT URB packet by packet.
	// Delivered totals alone cannot distinguish a bus that only sent the
	// first packet from one that spread the window over failed slots.
	lastOut string
}

// recordOut snapshots one completed OUT URB's descriptor layout for telemetry.
func (h *Handle) recordOut(t *Transfer) {
	u := t.header()
	buf := make([]byte, 0, 24+12*len(t.Sizes))
	summary := func() string {
		var sb []byte
		for i := range t.Sizes {
			d := t.desc(i)
			sb = append(sb, fmt.Sprintf(" %d/%d:%d", d.Length, d.ActualLength, int32(d.Status))...)
		}
		return string(sb)
	}
	buf = append(buf, fmt.Sprintf("buf=%d act=%d np=%d idx=%d st=%d pkts(len/act/st):%s",
		u.BufferLength, u.ActualLength, u.NumberOfPackets, u.StartFrame, u.Status, summary())...)
	h.mu.Lock()
	h.lastOut = string(buf)
	h.mu.Unlock()
}

// Live reports the pump counters: OUT submits, OUT completions, feedback
// completions, the last OUT URB's raw status and delivered bytes, and the
// per-packet snapshot.
func (h *Handle) Live() (submitted, completed, fb int64, status int32, actual int32, detail string) {
	h.mu.Lock()
	out := h.lastOut
	h.mu.Unlock()
	return h.pumpTotals[0].Load(), h.pumpTotals[1].Load(), h.pumpTotals[2].Load(),
		h.lastURB.Load(), h.lastActual.Load(), out
}

// Transfer is one URB: the block the kernel reads (the fixed struct with its
// inline packet descriptors right behind it, exactly where proc_submiturb()
// looks), the audio buffer it points at, and the schedule it was laid out for.
//
// The block holds Go pointers, which is what the kernel wants here: an OUT
// isochronous URB is copied at submit time, so the buffer is free to reuse as
// soon as USBDEVFS_SUBMITURB returns, and REAPURB reports completions by the
// address of this block.
type Transfer struct {
	block   []byte
	payload []byte
	addr    uintptr // block address: the key SUBMIT sent and REAP returns
	Sizes   []int   // bytes carried by each packet of the current layout
	Bytes   int     // payload bytes the current layout uses, at most len(payload)
	// feedback marks the IN transfers of PumpAsync's feedback ring; the reap
	// loop decodes them instead of resupplying audio.
	feedback bool
}

// New takes the descriptor from UsbDeviceConnection.getFileDescriptor().
func New(fd int) (*Handle, error) {
	if fd < 0 {
		return nil, fmt.Errorf("usbfs: invalid descriptor %d", fd)
	}
	h := &Handle{fd: fd, live: map[uintptr]*Transfer{}, speed: -1}
	var caps uint32
	// Old kernels reject these two queries; the pump still works without them,
	// so they only enrich the report the self test shows.
	if err := h.ioctl(Capabilities, uintptr(unsafe.Pointer(&caps))); err == nil {
		h.caps = caps
	}
	if speed, err := h.ioctlValue(GetSpeed); err == nil {
		h.speed = speed
	}
	return h, nil
}

// Capabilities returns the bitmask USBDEVFS_GET_CAPABILITIES reported.
func (h *Handle) Capabilities() uint32 { return h.caps }

// CapabilityNames renders the bitmask for the UI.
func CapabilityNames(caps uint32) []string {
	table := []struct {
		bit  uint32
		name string
	}{
		{capZeroPacket, "zero-packet"},
		{capBulkContinuation, "bulk-continuation"},
		{capNoPacketSizeLimit, "no-packet-size-limit"},
		{capBulkScatterGather, "bulk-scatter-gather"},
		{capReapAfterUnplug, "reap-after-disconnect"},
		{capMmap, "mmap"},
		{capDropPrivileges, "drop-privileges"},
		{capConnInfoEx, "connect-info-ex"},
		{capSuspend, "suspend-control"},
	}
	var out []string
	for _, e := range table {
		if caps&e.bit != 0 {
			out = append(out, e.name)
		}
	}
	return out
}

// BusSpeed names the speed usbfs reported. The kernel returns its
// USB_SPEED_* enum where GET_SPEED is asked, and the pump needs it to pick the
// frame grid: full speed runs 1000 frames a second, high and super 8000.
func (h *Handle) BusSpeed() (string, bool) {
	switch h.speed {
	case 1:
		return "low", true
	case 2:
		return "full", true
	case 3:
		return "high", true
	case 4:
		return "wireless", true
	case 5:
		return "super", true
	case 6:
		return "super-plus", true
	}
	return "", false
}

// SpeedValue is the raw USB_SPEED_* number, or -1 when GET_SPEED failed.
func (h *Handle) SpeedValue() int { return h.speed }

// FramesPerSecond is the frame grid the bus speed implies.
func (h *Handle) FramesPerSecond() (int, error) {
	name, ok := h.BusSpeed()
	if !ok {
		return 0, fmt.Errorf("usbfs: bus speed %d unknown", h.speed)
	}
	if name == "full" || name == "low" {
		return 1000, nil
	}
	return 8000, nil
}

// NewTransfer allocates one slot of a replay ring: n packets of g on the OUT
// endpoint ep. The payload is sized for the largest window the schedule
// produces, because a rate that does not divide the frame grid makes otherwise
// identical URBs differ by a sample.
func (h *Handle) NewTransfer(g Geometry, ep byte, n int) (*Transfer, error) {
	if err := g.Validate(); err != nil {
		return nil, err
	}
	if n < 1 || n > MaxPacketsPerURB {
		return nil, fmt.Errorf("usbfs: %d packets per URB, kernel allows 1..%d", n, MaxPacketsPerURB)
	}
	if ep&dirIn != 0 {
		return nil, fmt.Errorf("usbfs: endpoint %#02x is an input endpoint", ep)
	}
	peak := g.URBPeakBytes(n)
	t := &Transfer{
		block:   make([]byte, int(SizeofUrb)+n*int(SizeofPacket)),
		payload: make([]byte, peak),
		Sizes:   make([]int, n),
	}
	t.addr = uintptr(unsafe.Pointer(&t.block[0]))
	u := t.header()
	u.Type = TypeISO
	u.Endpoint = ep
	u.Flags = flagISOAsap // let the host controller pick the frame, per packet
	u.NumberOfPackets = int32(n)
	u.Buffer = &t.payload[0]
	t.retime(g, 0)
	return t, nil
}

func (t *Transfer) header() *Urb { return (*Urb)(unsafe.Pointer(&t.block[0])) }

// desc returns the i-th inline packet descriptor.
func (t *Transfer) desc(i int) *PacketDesc {
	base := unsafe.Pointer(&t.block[0])
	return (*PacketDesc)(unsafe.Add(base, SizeofUrb+uintptr(i)*SizeofPacket))
}

// retime lays the transfer out for the n frames starting at frame index from
// and returns how many payload bytes that window carries.
func (t *Transfer) retime(g Geometry, from int) int {
	total := g.sizesInto(t.Sizes, from)
	for i, s := range t.Sizes {
		t.desc(i).Length = uint32(s)
	}
	u := t.header()
	u.BufferLength = int32(total)
	t.Bytes = total
	return total
}

// Payload exposes the audio buffer of the transfer so the caller can fill it.
// Only the first Bytes bytes are sent.
func (t *Transfer) Payload() []byte { return t.payload }

// Packets is how many frames one transfer of this ring covers.
func (t *Transfer) Packets() int { return len(t.Sizes) }

// Status reports the completion state after a reap: the URB error plus the
// packets that did not make it and the ones that came back short.
func (t *Transfer) Status() (urbErr error, failed, short int) {
	u := t.header()
	switch {
	case u.Status == 0:
	case u.Status == -int32(syscall.ENOENT):
		urbErr = errors.New("usbfs: transfer unlinked")
	default:
		urbErr = syscall.Errno(-u.Status)
	}
	for i := range t.Sizes {
		d := t.desc(i)
		if d.Status != 0 {
			failed++
		}
		if int(d.ActualLength) < int(d.Length) {
			short++
		}
	}
	return
}

// Delivered counts the bytes the kernel reports it handed to the device.
func (t *Transfer) Delivered() int { return int(t.header().ActualLength) }

// Submit queues the transfer for its endpoint.
func (h *Handle) Submit(t *Transfer) error {
	h.mu.Lock()
	h.live[t.addr] = t
	h.mu.Unlock()
	if err := h.ioctl(SubmitUrb, t.addr); err != nil {
		h.mu.Lock()
		delete(h.live, t.addr)
		h.mu.Unlock()
		return err
	}
	h.pumpTotals[0].Add(1)
	runtime.KeepAlive(t)
	return nil
}

// Reap waits for one finished transfer, giving up after the timeout.
func (h *Handle) Reap(timeout time.Duration) (*Transfer, error) {
	var ptr uintptr
	deadline := time.Now().Add(timeout)
	for {
		err := h.ioctl(ReapUrbNoBlock, uintptr(unsafe.Pointer(&ptr)))
		if err == nil {
			h.mu.Lock()
			t := h.live[ptr]
			delete(h.live, ptr)
			h.mu.Unlock()
			if t == nil {
				return nil, fmt.Errorf("usbfs: reaped an unknown transfer %#x", ptr)
			}
			return t, nil
		}
		if !errors.Is(err, syscall.EAGAIN) {
			return nil, err
		}
		left := time.Until(deadline)
		if left <= 0 {
			return nil, syscall.ETIMEDOUT
		}
		if !h.wait(left) {
			// A vendor kernel whose devio_poll never reports completions times
			// out here with the reap queue already non-empty: probe once, and
			// on a hit switch every later wait to a short sleep cadence.
			if err := h.ioctl(ReapUrbNoBlock, uintptr(unsafe.Pointer(&ptr))); err != nil {
				return nil, syscall.ETIMEDOUT
			}
			h.pollBroken.Store(1)
			h.mu.Lock()
			t := h.live[ptr]
			delete(h.live, ptr)
			h.mu.Unlock()
			if t == nil {
				return nil, fmt.Errorf("usbfs: reaped an unknown transfer %#x", ptr)
			}
			return t, nil
		}
	}
}

// Discard cancels a transfer the pump no longer wants to wait for. A transfer
// that already completed is not an error: it stays queued for Reap.
func (h *Handle) Discard(t *Transfer) error {
	err := h.ioctl(DiscardUrb, t.addr)
	if errors.Is(err, syscall.ENOENT) {
		return nil
	}
	return err
}

// Abandon cancels every transfer still in flight and empties the reap queue, so
// the next submit starts from a known state.
func (h *Handle) Abandon() {
	h.mu.Lock()
	list := make([]*Transfer, 0, len(h.live))
	for _, t := range h.live {
		list = append(list, t)
	}
	h.live = map[uintptr]*Transfer{}
	h.mu.Unlock()
	for _, t := range list {
		_ = h.Discard(t)
	}
	var ptr uintptr
	for {
		// EAGAIN means the queue is empty; ENODEV means the device went away
		// and there is nothing left to cancel.
		if err := h.ioctl(ReapUrbNoBlock, uintptr(unsafe.Pointer(&ptr))); err != nil {
			return
		}
		runtime.KeepAlive(ptr)
	}
}

func (h *Handle) ioctl(request, arg uintptr) error {
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(h.fd), request, arg)
	runtime.KeepAlive(h)
	if errno == 0 {
		return nil
	}
	return errno
}

// Control runs a class or vendor control transfer through USBDEVFS_CONTROL, the
// way the Java USB host API pokes a claimed DAC from userspace: bit 7 of
// bmRequestType picks the direction — an OUT request sends data, an IN request
// answers with at most expectLen bytes. It returns the bytes actually moved.
func (h *Handle) Control(bmRequestType, bRequest byte, wValue, wIndex uint16, data []byte, expectLen int) ([]byte, error) {
	out := bmRequestType&0x80 == 0
	buf, n := data, len(data)
	if !out {
		buf = make([]byte, expectLen)
		n = expectLen
	}
	req := ControlRequest{
		BMRequestType: bmRequestType,
		BRequest:      bRequest,
		WValue:        wValue,
		WIndex:        wIndex,
		WLength:       uint16(n),
		Timeout:       1000,
	}
	if len(buf) > 0 {
		req.Data = uintptr(unsafe.Pointer(&buf[0]))
	}
	r1, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(h.fd), Control, uintptr(unsafe.Pointer(&req)))
	runtime.KeepAlive(h)
	runtime.KeepAlive(buf)
	runtime.KeepAlive(req)
	if errno != 0 {
		return nil, errno
	}
	if out {
		return nil, nil
	}
	if int(r1) > len(buf) {
		return buf, nil
	}
	return buf[:r1], nil
}

// SetInterface moves the claimed interface to an alternate setting through
// the dedicated usbfs ioctl. It, unlike a raw control SET_INTERFACE, also
// updates the kernel's alternate-setting record: isochronous submits look
// the endpoint up in that record and answer ENOENT when it is stale.
func (h *Handle) SetInterface(iface, alt int) error {
	v := struct{ iface, alt int32 }{int32(iface), int32(alt)}
	return h.ioctl(SetInterface, uintptr(unsafe.Pointer(&v)))
}

// ioctlValue runs an argument-free ioctl that answers through the return value,
// which is how USBDEVFS_GET_SPEED reports the bus speed.
func (h *Handle) ioctlValue(request uintptr) (int, error) {
	r1, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(h.fd), request, 0)
	runtime.KeepAlive(h)
	if errno != 0 {
		return 0, errno
	}
	return int(r1), nil
}

// wait blocks until usbfs reports a queued completion or timeout passes.
// ppoll is the call to make here: arm64 has no bare poll syscall, and the
// stdlib exposes neither on Linux, so the eight-byte struct pollfd and the
// timespec are described by hand rather than pulled in through x/sys. Once a
// timeout has revealed a queued completion (broken-poll kernels), waits become
// short sleeps capped below the ring's worst-case completion latency, so the
// reap loop keeps the isochronous ring fed instead of stalling per timeout.
func (h *Handle) wait(timeout time.Duration) bool {
	if h.pollBroken.Load() != 0 {
		if timeout > 300*time.Microsecond {
			timeout = 300 * time.Microsecond
		}
		time.Sleep(timeout)
		return true
	}
	ts := syscall.NsecToTimespec(int64(timeout))
	p := pollfd{fd: int32(h.fd), events: pollIn | pollOut}
	for {
		r1, _, errno := syscall.Syscall6(syscall.SYS_PPOLL,
			uintptr(unsafe.Pointer(&p)), 1, uintptr(unsafe.Pointer(&ts)), 0, 0, 0)
		runtime.KeepAlive(p)
		runtime.KeepAlive(ts)
		switch {
		case errno == syscall.EINTR:
			continue
		case errno != 0:
			return false
		}
		return r1 > 0
	}
}

// Stall is what the pump reports when the endpoint stopped answering.
var ErrStall = errors.New("usbfs: no completions from the endpoint")

// Pump keeps depth transfers in flight on ep until src returns io.EOF, stop
// closes or a transfer fails. The ring starts silent so the endpoint never sees
// a gap while the source warms up.
func (h *Handle) Pump(ep byte, g Geometry, packets, depth int, src Source, stop <-chan struct{}) (*Stats, error) {
	if err := g.Validate(); err != nil {
		return nil, err
	}
	if packets < 1 || packets > MaxPacketsPerURB {
		return nil, fmt.Errorf("usbfs: %d packets per URB, kernel allows 1..%d", packets, MaxPacketsPerURB)
	}
	if depth < 2 {
		depth = 2
	}
	ring := make([]*Transfer, depth)
	for i := range ring {
		t, err := h.NewTransfer(g, ep, packets)
		if err != nil {
			h.Abandon()
			return nil, err
		}
		t.retime(g, i*packets)
		ring[i] = t
	}
	stats := &Stats{}
	for _, t := range ring {
		if err := h.Submit(t); err != nil {
			h.Abandon()
			return stats, fmt.Errorf("usbfs: submit: %w", err)
		}
		stats.Submitted++
	}
	defer h.Abandon()

	frame := depth * packets
	outstanding := depth
	sourceEOF := false
	last := time.Now()
	for {
		select {
		case <-stop:
			return stats, nil
		default:
		}
		if sourceEOF && outstanding == 0 {
			return stats, nil
		}
		t, err := h.Reap(200 * time.Millisecond)
		if err != nil {
			if errors.Is(err, syscall.ETIMEDOUT) {
				if time.Since(last) > 2*time.Second {
					return stats, ErrStall
				}
				continue // give the UI a chance to ask us to stop
			}
			return stats, fmt.Errorf("usbfs: reap: %w", err)
		}
		last = time.Now()
		stats.Completed++
		h.pumpTotals[1].Add(1)
		h.lastURB.Store(t.header().Status)
		h.lastActual.Store(int32(t.Delivered()))
		h.recordOut(t)
		outstanding--
		urbErr, failed, short := t.Status()
		if urbErr != nil {
			if errors.Is(urbErr, syscall.ENODEV) {
				return stats, fmt.Errorf("usbfs: device gone: %w", urbErr)
			}
			stats.Failures++
		}
		stats.Failures += failed
		stats.ShortSlots += short
		stats.Bytes += t.Delivered()
		stats.Frames += t.Packets()

		total := t.retime(g, frame)
		frame += t.Packets()
		if n, err := src(t.Payload()[:total]); err != nil {
			if errors.Is(err, io.EOF) {
				sourceEOF = true
				continue
			}
			return stats, err
		} else if n < total {
			clear(t.Payload()[n:total]) // keep the endpoint fed with silence
		}
		if err := h.Submit(t); err != nil {
			return stats, fmt.Errorf("usbfs: resubmit: %w", err)
		}
		stats.Submitted++
		outstanding++
	}
}

// retimeWith lays the transfer out for explicit per-packet byte sizes, which
// is what the async pump needs: the pacer, not the nominal geometry, decides
// what each frame carries.
func (t *Transfer) retimeWith(sizes []int) (int, error) {
	if len(sizes) != len(t.Sizes) {
		return 0, fmt.Errorf("usbfs: %d sizes for a %d-packet transfer", len(sizes), len(t.Sizes))
	}
	total := 0
	for i, s := range sizes {
		if s > len(t.payload)-total {
			return 0, fmt.Errorf("usbfs: window exceeds the transfer payload")
		}
		t.desc(i).Length = uint32(s)
		t.Sizes[i] = s
		total += s
	}
	t.header().BufferLength = int32(total)
	t.Bytes = total
	return total, nil
}

// NewTransferSlack is NewTransfer with room for the pacer to add one whole
// sample to every packet: a feedback-paced window can run a sample per frame
// above nominal without needing a re-alloc mid-run.
func (h *Handle) NewTransferSlack(g Geometry, ep byte, n int) (*Transfer, error) {
	t, err := h.NewTransfer(g, ep, n)
	if err != nil {
		return nil, err
	}
	t.payload = make([]byte, g.URBPeakBytes(n)+n*g.SampleBytes())
	t.header().Buffer = &t.payload[0]
	return t, nil
}

// NewFeedbackTransfer allocates one IN slot that reads the feedback endpoint:
// a single 4-byte isochronous packet carrying the UAC2 16.16 samples-per-frame
// value. The kernel paces these to the endpoint's own bRefresh interval, so the
// ring only has to keep a few in flight to stay current.
func (h *Handle) NewFeedbackTransfer(ep byte) (*Transfer, error) {
	if ep&dirIn == 0 {
		return nil, fmt.Errorf("usbfs: feedback endpoint %#02x is an output", ep)
	}
	t := &Transfer{
		block:    make([]byte, int(SizeofUrb)+int(SizeofPacket)),
		payload:  make([]byte, 4),
		Sizes:    []int{4},
		feedback: true,
	}
	t.addr = uintptr(unsafe.Pointer(&t.block[0]))
	u := t.header()
	u.Type = TypeISO
	u.Endpoint = ep
	u.Flags = flagISOAsap
	u.NumberOfPackets = 1
	u.Buffer = &t.payload[0]
	u.BufferLength = 4
	t.desc(0).Length = 4
	t.Bytes = 4
	return t, nil
}

// PumpAsync keeps an asynchronous isochronous OUT endpoint fed at the device's
// own clock. It is Pump with one addition: a small ring of IN transfers on the
// feedback endpoint, whose 16.16 readings drive a Pacer that sizes every OUT
// window. Without it an async DAC hears the host crystal instead of its own,
// and a 30 ppm difference eats its buffer in under a minute of playback.
func (h *Handle) PumpAsync(epOut, epFB byte, g Geometry, packets, depth int, src Source, stop <-chan struct{}) (*Stats, error) {
	if err := g.Validate(); err != nil {
		return nil, err
	}
	if packets < 1 || packets > MaxPacketsPerURB {
		return nil, fmt.Errorf("usbfs: %d packets per URB, kernel allows 1..%d", packets, MaxPacketsPerURB)
	}
	if depth < 2 {
		depth = 2
	}
	pacer := NewPacer(g)
	ring := make([]*Transfer, depth)
	for i := range ring {
		t, err := h.NewTransferSlack(g, epOut, packets)
		if err != nil {
			h.Abandon()
			return nil, err
		}
		sizes, _ := pacer.WindowBytes(i*packets, packets)
		if _, err := t.retimeWith(sizes); err != nil {
			h.Abandon()
			return nil, err
		}
		ring[i] = t
	}
	// Three feedback reads in flight cover a missed refresh without stalling.
	fbs := make([]*Transfer, 0, 3)
	for i := 0; i < 3; i++ {
		t, err := h.NewFeedbackTransfer(epFB)
		if err != nil {
			h.Abandon()
			return nil, err
		}
		fbs = append(fbs, t)
	}
	stats := &Stats{}
	for _, t := range ring {
		if err := h.Submit(t); err != nil {
			h.Abandon()
			return stats, fmt.Errorf("usbfs: submit: %w", err)
		}
		stats.Submitted++
	}
	for _, t := range fbs {
		if err := h.Submit(t); err != nil {
			h.Abandon()
			return stats, fmt.Errorf("usbfs: submit feedback: %w", err)
		}
	}
	defer func() {
		stats.Feedback = pacer.Updates()
		h.Abandon()
	}()

	frame := depth * packets
	outstanding := depth
	sourceEOF := false
	last := time.Now()
	for {
		select {
		case <-stop:
			return stats, nil
		default:
		}
		if sourceEOF && outstanding == 0 {
			return stats, nil
		}
		t, err := h.Reap(200 * time.Millisecond)
		if err != nil {
			if errors.Is(err, syscall.ETIMEDOUT) {
				// A silent feedback endpoint is survivable (nominal pacing
				// continues); a silent data endpoint is not.
				if time.Since(last) > 2*time.Second {
					return stats, ErrStall
				}
				continue
			}
			return stats, fmt.Errorf("usbfs: reap: %w", err)
		}
		if t.feedback {
			h.pumpTotals[2].Add(1)
			if v, ok := decodeFeedback(t); ok {
				pacer.SetFeedback(frame, v)
			}
			if err := h.Submit(t); err != nil {
				return stats, fmt.Errorf("usbfs: resubmit feedback: %w", err)
			}
			continue
		}
		last = time.Now()
		stats.Completed++
		h.pumpTotals[1].Add(1)
		h.lastURB.Store(t.header().Status)
		h.lastActual.Store(int32(t.Delivered()))
		h.recordOut(t)
		outstanding--
		urbErr, failed, short := t.Status()
		if urbErr != nil {
			if errors.Is(urbErr, syscall.ENODEV) {
				return stats, fmt.Errorf("usbfs: device gone: %w", urbErr)
			}
			stats.Failures++
		}
		stats.Failures += failed
		stats.ShortSlots += short
		stats.Bytes += t.Delivered()
		stats.Frames += t.Packets()

		sizes, total := pacer.WindowBytes(frame, t.Packets())
		if _, err := t.retimeWith(sizes); err != nil {
			return stats, err
		}
		frame += t.Packets()
		if n, err := src(t.Payload()[:total]); err != nil {
			if errors.Is(err, io.EOF) {
				sourceEOF = true
				continue
			}
			return stats, err
		} else if n < total {
			clear(t.Payload()[n:total]) // keep the endpoint fed with silence
		}
		if err := h.Submit(t); err != nil {
			return stats, fmt.Errorf("usbfs: resubmit: %w", err)
		}
		stats.Submitted++
		outstanding++
	}
}

// decodeFeedback pulls the 16.16 samples-per-frame value out of a completed
// feedback read. Short and garbage replies are dropped, not chased: the pacer
// has a tolerance window for the rest.
func decodeFeedback(t *Transfer) (uint64, bool) {
	d := t.desc(0)
	if int(d.ActualLength) < 4 || d.Status != 0 {
		return 0, false
	}
	v := uint32(t.payload[0]) | uint32(t.payload[1])<<8 | uint32(t.payload[2])<<16 | uint32(t.payload[3])<<24
	return uint64(v), true
}
