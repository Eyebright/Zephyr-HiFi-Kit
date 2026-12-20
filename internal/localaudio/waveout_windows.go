//go:build windows

package localaudio

import (
	"encoding/binary"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var (
	winmm                  = syscall.NewLazyDLL("winmm.dll")
	kernel32               = syscall.NewLazyDLL("kernel32.dll")
	waveOutOpen            = winmm.NewProc("waveOutOpen")
	waveOutPrepareHeader   = winmm.NewProc("waveOutPrepareHeader")
	waveOutUnprepareHeader = winmm.NewProc("waveOutUnprepareHeader")
	waveOutWrite           = winmm.NewProc("waveOutWrite")
	waveOutPause           = winmm.NewProc("waveOutPause")
	waveOutRestart         = winmm.NewProc("waveOutRestart")
	waveOutReset           = winmm.NewProc("waveOutReset")
	waveOutClose           = winmm.NewProc("waveOutClose")
	waveOutGetPosition     = winmm.NewProc("waveOutGetPosition")
	waveOutGetNumDevs      = winmm.NewProc("waveOutGetNumDevs")
	waveOutGetDevCaps      = winmm.NewProc("waveOutGetDevCapsW")
	createEvent            = kernel32.NewProc("CreateEventW")
	setEvent               = kernel32.NewProc("SetEvent")
	closeHandle            = kernel32.NewProc("CloseHandle")
	waitForSingleObject    = kernel32.NewProc("WaitForSingleObject")
)

const (
	waveMapper        = ^uintptr(0)
	waveCallbackEvent = 0x00050000
	waveHeaderDone    = 0x00000001
	timeSamples       = 2
	waveBufferCount   = 3
	waveReapInterval  = 5 * time.Millisecond
	// MMSYSERR codes that mean the device behind a live handle stopped being a
	// device: NOTENABLED (driver unloaded under the handle) and NODRIVER (the
	// index is gone or the endpoint was disabled mid-stream).
	mmsysNotEnabled = 2
	mmsysNoDriver   = 6
)

// waveOutWatchInterval bounds how long a removal can go unnoticed between the
// polling probes. 2s matches the server's local hotplug ticker; a lighter
// cadence would win nothing because the demotion itself starts a new stream.
// A var so tests shrink it.
var waveOutWatchInterval = 2 * time.Second

// waveOutDeviceAlive probes the live device table for one resolved index: the
// count still covers it and its capability read succeeds.
func waveOutDeviceAlive(index uintptr) bool {
	if index == waveMapper {
		return true // machine routing has no index to vanish; a write error surfaces it
	}
	if int(index) >= waveOutCount() {
		return false
	}
	var buf [waveCapsSize]byte
	code, _, _ := waveOutGetDevCaps.Call(index, uintptr(unsafe.Pointer(&buf[0])), waveCapsSize)
	return code == 0
}

type waveformatex struct {
	formatTag      uint16
	channels       uint16
	samplesPerSec  uint32
	avgBytesPerSec uint32
	blockAlign     uint16
	bitsPerSample  uint16
	cbSize         uint16
}

type wavehdr struct {
	data          uintptr
	bufferLength  uint32
	bytesRecorded uint32
	user          uintptr
	flags         uint32
	loops         uint32
	next          uintptr
	reserved      uintptr
}

type mmtime struct {
	kind    uint32
	samples uint32
}

type queuedWaveBuffer struct {
	pcm    []byte
	header wavehdr
}

type waveOutSink struct {
	handle uintptr
	event  uintptr
	align  uint16
	rate   int

	mu          sync.Mutex
	slots       chan struct{}
	queued      []*queuedWaveBuffer
	queuedBytes int
	closedCh    chan struct{}
	reaperDone  chan struct{}
	resetDone   chan struct{}
	generation  uint64
	closed      bool
	paused      bool
	volume      int
	// primed marks that at least one buffer has been written since open/reset;
	// an underrun is a Write that finds every buffer already consumed, which
	// only means something once the stream has started feeding.
	primed    bool
	underruns uint64
	// T13 device-gone watch: the resolved waveOut index plus a poll of the live
	// device table. winmm delivers no device-change notification to a shared
	// CALLBACK_EVENT sink (DBT_*/MSDEV_* reach only window callbacks), so the
	// poll is the sanctioned fallback: it marks the sink gone ahead of the next
	// write, and writes failing with NODRIVER/NOTENABLED mark it gone too.
	devIndex uintptr
	devLabel string
	gone     bool
	goneCh   chan struct{}
	watch    *goneWatcher
}

func available() bool { return true }

func newSink(device string, rate, channels, volume int) (Sink, error) {
	if rate <= 0 || channels <= 0 || channels > 2 {
		return nil, fmt.Errorf("无效的本地音频参数：%d Hz/%d ch", rate, channels)
	}
	if volume < 0 {
		volume = 0
	}
	if volume > 100 {
		volume = 100
	}
	align := uint16(channels * 2)
	event, _, err := createEvent.Call(0, 0, 0, 0)
	if event == 0 {
		return nil, fmt.Errorf("创建本地音频事件失败：%w", err)
	}
	format := waveformatex{
		formatTag: 1, channels: uint16(channels), samplesPerSec: uint32(rate),
		avgBytesPerSec: uint32(rate) * uint32(align), blockAlign: align, bitsPerSample: 16,
	}
	index, label, err := waveOutIndex(device)
	if err != nil {
		_, _, _ = closeHandle.Call(event)
		return nil, err
	}
	var handle uintptr
	code, _, _ := waveOutOpen.Call(uintptr(unsafe.Pointer(&handle)), index,
		uintptr(unsafe.Pointer(&format)), event, 0, waveCallbackEvent)
	if code != 0 {
		_, _, _ = closeHandle.Call(event)
		return nil, fmt.Errorf("打开音频输出「%s」失败（winmm %d）", label, code)
	}
	s := &waveOutSink{
		handle: handle, event: event, align: align, rate: rate, volume: volume,
		slots: make(chan struct{}, waveBufferCount), reaperDone: make(chan struct{}),
		closedCh: make(chan struct{}), goneCh: make(chan struct{}),
		devIndex: index, devLabel: label,
	}
	for i := 0; i < waveBufferCount; i++ {
		s.slots <- struct{}{}
	}
	if index != waveMapper {
		s.watch = startGoneWatcher(waveOutWatchInterval,
			func() bool { return waveOutDeviceAlive(index) }, s.markGone)
	}
	go s.reap()
	return s, nil
}

// markGone records that the output vanished and wakes every writer parked on
// the buffer slots, so the demotion sees the report on the next frame instead
// of one that blocks forever behind a dead device.
func (s *waveOutSink) markGone() {
	s.mu.Lock()
	s.markGoneLocked()
	s.mu.Unlock()
}

func (s *waveOutSink) markGoneLocked() {
	if !s.gone {
		s.gone = true
		close(s.goneCh)
	}
}

// waveOutGoneCode maps the winmm failures that mean the output device itself
// is gone, as opposed to a transient buffer problem on a live device.
func waveOutGoneCode(code uintptr) bool {
	return code == mmsysNotEnabled || code == mmsysNoDriver
}

func (s *waveOutSink) deviceGoneError() error {
	s.mu.Lock()
	label := s.devLabel
	s.mu.Unlock()
	if label == "" {
		label = "默认输出"
	}
	return fmt.Errorf("本地音频输出「%s」已被移除（设备拔出或系统重新枚举）：%w", label, ErrDeviceGone)
}

func (s *waveOutSink) Write(pcm []byte) error {
	if len(pcm) == 0 {
		return nil
	}
	if len(pcm)%int(s.align) != 0 {
		return errors.New("本地音频 PCM 帧不完整")
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrStopped
	}
	if s.gone {
		s.mu.Unlock()
		return s.deviceGoneError()
	}
	generation := s.generation
	volume := s.volume
	s.mu.Unlock()

	select {
	case <-s.slots:
	case <-s.closedCh:
		return ErrStopped
	case <-s.goneCh:
		return s.deviceGoneError()
	}

	if volume != 100 {
		scaled := append([]byte(nil), pcm...)
		for off := 0; off < len(scaled); off += 2 {
			v := int32(int16(binary.LittleEndian.Uint16(scaled[off:])))
			v = v * int32(volume) / 100
			binary.LittleEndian.PutUint16(scaled[off:], uint16(int16(v)))
		}
		pcm = scaled
	} else {
		pcm = append([]byte(nil), pcm...)
	}
	buffer := &queuedWaveBuffer{pcm: pcm}
	header := &buffer.header
	header.data = uintptr(unsafe.Pointer(&pcm[0]))
	header.bufferLength = uint32(len(pcm))

	s.mu.Lock()
	if s.gone && !s.closed && generation == s.generation {
		s.mu.Unlock()
		s.slots <- struct{}{}
		return s.deviceGoneError()
	}
	if s.closed || generation != s.generation {
		s.mu.Unlock()
		s.slots <- struct{}{}
		return ErrStopped
	}
	if s.starvedLocked() {
		s.underruns++
	}
	s.primed = true
	code, _, _ := waveOutPrepareHeader.Call(s.handle, uintptr(unsafe.Pointer(header)), uintptr(unsafe.Sizeof(*header)))
	if code != 0 {
		gone := waveOutGoneCode(code)
		if gone {
			s.markGoneLocked()
		}
		s.mu.Unlock()
		s.slots <- struct{}{}
		if gone {
			return s.deviceGoneError()
		}
		return fmt.Errorf("准备本地音频缓冲区失败（winmm %d）", code)
	}
	code, _, _ = waveOutWrite.Call(s.handle, uintptr(unsafe.Pointer(header)), uintptr(unsafe.Sizeof(*header)))
	runtime.KeepAlive(pcm)
	if code != 0 {
		gone := waveOutGoneCode(code)
		if gone {
			s.markGoneLocked()
		}
		_, _, _ = waveOutUnprepareHeader.Call(s.handle, uintptr(unsafe.Pointer(header)), uintptr(unsafe.Sizeof(*header)))
		s.mu.Unlock()
		s.slots <- struct{}{}
		if gone {
			return s.deviceGoneError()
		}
		return fmt.Errorf("写入本地音频失败（winmm %d）", code)
	}
	s.queued = append(s.queued, buffer)
	s.queuedBytes += len(pcm)
	s.mu.Unlock()
	_, _, _ = setEvent.Call(s.event)
	return nil
}

func (s *waveOutSink) reap() {
	defer close(s.reaperDone)
	for {
		_, _, _ = waitForSingleObject.Call(s.event, uintptr(waveReapInterval/time.Millisecond))
		s.mu.Lock()
		keep := s.queued[:0]
		var done []*queuedWaveBuffer
		for _, buffer := range s.queued {
			if buffer.header.flags&waveHeaderDone != 0 {
				done = append(done, buffer)
				s.queuedBytes -= len(buffer.pcm)
			} else {
				keep = append(keep, buffer)
			}
		}
		if s.queuedBytes < 0 {
			s.queuedBytes = 0
		}
		s.queued = keep
		resetDone := s.resetDone
		var flushed chan struct{}
		if resetDone != nil && len(s.queued) == 0 {
			s.resetDone = nil
			flushed = resetDone
		}
		closed := s.closed
		empty := len(s.queued) == 0
		s.mu.Unlock()

		for _, buffer := range done {
			_, _, _ = waveOutUnprepareHeader.Call(s.handle, uintptr(unsafe.Pointer(&buffer.header)), uintptr(unsafe.Sizeof(buffer.header)))
			s.slots <- struct{}{}
		}
		if flushed != nil {
			close(flushed)
		}
		if closed && empty {
			_, _, _ = waveOutClose.Call(s.handle)
			_, _, _ = closeHandle.Call(s.event)
			return
		}
	}
}

func (s *waveOutSink) Pause() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrStopped
	}
	if s.paused {
		return nil
	}
	if code, _, _ := waveOutPause.Call(s.handle); code != 0 {
		return fmt.Errorf("暂停本地音频失败（winmm %d）", code)
	}
	s.paused = true
	return nil
}

func (s *waveOutSink) Resume() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrStopped
	}
	if !s.paused {
		return nil
	}
	if code, _, _ := waveOutRestart.Call(s.handle); code != 0 {
		return fmt.Errorf("继续本地音频失败（winmm %d）", code)
	}
	s.paused = false
	// A resume with an empty queue must not read as a starvation gap.
	s.primed = len(s.queued) > 0
	return nil
}

func (s *waveOutSink) SetVolume(volume int) {
	if volume < 0 {
		volume = 0
	}
	if volume > 100 {
		volume = 100
	}
	s.mu.Lock()
	s.volume = volume
	s.mu.Unlock()
}

func (s *waveOutSink) Position() (uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return 0, ErrStopped
	}
	var pos mmtime
	pos.kind = timeSamples
	if code, _, _ := waveOutGetPosition.Call(s.handle, uintptr(unsafe.Pointer(&pos))); code != 0 {
		return 0, fmt.Errorf("读取本地音频位置失败（winmm %d）", code)
	}
	return uint64(pos.samples), nil
}

func (s *waveOutSink) Reset() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.generation++
	_, _, _ = waveOutReset.Call(s.handle)
	s.paused = false
	s.primed = false
	done := make(chan struct{})
	s.resetDone = done
	s.mu.Unlock()
	_, _, _ = setEvent.Call(s.event)
	<-done
}

// starvedLocked reports that every wave buffer was consumed and nothing is
// queued, meaning the device ran dry before the arriving chunk landed. The
// stream tail at end of track never reads as starvation because no further
// write arrives to observe it.
func (s *waveOutSink) starvedLocked() bool {
	return s.primed && !s.paused && len(s.queued) == 0 && len(s.slots) == waveBufferCount-1
}

// BufferMS is the queued-but-not-yet-played PCM in wall-clock ms.
func (s *waveOutSink) BufferMS() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.rate <= 0 {
		return 0
	}
	return s.queuedBytes * 1000 / (s.rate * int(s.align))
}

// Underruns counts writes that found every wave buffer already consumed. The
// stream tail at end of track never counts because no further write arrives.
func (s *waveOutSink) Underruns() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.underruns
}

var _ BufferSink = (*waveOutSink)(nil)

func (s *waveOutSink) Close() error {
	s.watch.stop()
	s.mu.Lock()
	if s.closed {
		done := s.reaperDone
		s.mu.Unlock()
		<-done
		return nil
	}
	s.closed = true
	s.generation++
	close(s.closedCh)
	_, _, _ = waveOutReset.Call(s.handle)
	done := s.reaperDone
	s.mu.Unlock()
	_, _, _ = setEvent.Call(s.event)
	<-done
	return nil
}
