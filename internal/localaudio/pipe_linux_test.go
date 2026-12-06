//go:build linux && !android

package localaudio

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 这些用例把 playerCandidates 换成临时目录里的脚本，因此不依赖测试机上装的是
// ALSA、PipeWire 还是 PulseAudio；时间边界都留了余量，慢机器上也不会翻车。

// useFakePlayer 用一个 shell 脚本冒充命令行播放器：参数按真实调用收下，数据从标准输入走。
func useFakePlayer(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "aplay")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := playerCandidates
	playerCandidates = []playerSpec{{bin: path, args: func(int, int) []string { return nil }}}
	t.Cleanup(func() { playerCandidates = old })
	return dir
}

func written(t *testing.T, path string) int {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return 0
		}
		t.Fatal(err)
	}
	return len(b)
}

// waitFor 轮询到条件成立为止；播放器是独立进程，断言只能跟着它的节奏走。
func waitFor(t *testing.T, timeout time.Duration, what string, cond func() bool) bool {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Logf("timed out waiting for %s", what)
	return false
}

func TestAvailableAndOpenNeedAPlayer(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if available() {
		t.Fatal("no command-line player exists on this PATH, so local output must stay unavailable")
	}
	if _, err := newSink(44100, 2, 80); err == nil {
		t.Fatal("opening local output without a player must fail")
	}
}

func TestNewSinkSurfacesPlayerOpenFailure(t *testing.T) {
	useFakePlayer(t, `echo "aplay: main: audio open error: Permission denied" >&2; exit 1`)
	if !available() {
		t.Fatal("the fake player is on PATH")
	}
	s, err := newSink(44100, 2, 100)
	if err == nil {
		s.Close()
		t.Fatal("a player that dies on open must fail SETUP, otherwise the rate fallback never runs")
	}
	if !strings.Contains(err.Error(), "Permission denied") {
		t.Fatalf("the player's own reason must reach the log: %v", err)
	}
}

func TestSinkRejectsRatesThePlayerCannotTake(t *testing.T) {
	useFakePlayer(t, "cat")
	for _, rate := range []int{352800, 768000} {
		if _, err := newSink(rate, 2, 100); err == nil {
			t.Fatalf("%d Hz must be refused so the fallback ladder resamples it", rate)
		}
	}
	if _, err := newSink(44100, 6, 100); err == nil {
		t.Fatal("local output is stereo at most")
	}
}

func TestSinkFeedsThePlayerWithGainApplied(t *testing.T) {
	dir := useFakePlayer(t, `cat >> "$ZEPHYR_FAKE_OUT"`)
	out := filepath.Join(dir, "out")
	t.Setenv("ZEPHYR_FAKE_OUT", out)

	const rate, frames = 8000, 8000
	s, err := newSink(rate, 1, 50) // 50% 音量：增益必须在服务端做完
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	pcm := make([]byte, frames*2)
	for i := range frames {
		binary.LittleEndian.PutUint16(pcm[i*2:], uint16(2000))
	}
	if err := s.Write(pcm); err != nil {
		t.Fatal(err)
	}
	if !waitFor(t, 5*time.Second, "the player to start consuming", func() bool { return written(t, out) > 0 }) {
		t.Fatal("nothing reached the player")
	}
	if got := written(t, out); got%2 != 0 {
		t.Fatalf("partial frames handed to a 16-bit stream: %d bytes", got)
	}
	for _, sample := range decode(t, out) {
		if sample != 1000 {
			t.Fatalf("volume 50 must halve every sample, got %d", sample)
		}
	}
	pos, err := s.Position()
	if err != nil {
		t.Fatal(err)
	}
	if pos == 0 || pos > frames {
		t.Fatalf("position %d outside the %d frames handed over", pos, frames)
	}

	if err := s.Pause(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(150 * time.Millisecond)
	stopped := written(t, out)
	time.Sleep(400 * time.Millisecond)
	if written(t, out) != stopped {
		t.Fatalf("paused local output kept playing: %d -> %d bytes", stopped, written(t, out))
	}
	if pos, err := s.Position(); err != nil || pos == 0 {
		t.Fatalf("a paused sink must hold its position, got %d (%v)", pos, err)
	}
	held := pos

	if err := s.Resume(); err != nil {
		t.Fatal(err)
	}
	if err := s.Write(pcm); err != nil {
		t.Fatal(err)
	}
	if !waitFor(t, 5*time.Second, "the restarted player to drain", func() bool { return written(t, out) > stopped }) {
		t.Fatal("resume did not continue playback")
	}
	if next, _ := s.Position(); next < held {
		t.Fatalf("position went backwards across pause/resume: %d -> %d", held, next)
	}
}

func TestSinkResetDropsWhatWasNotPlayed(t *testing.T) {
	dir := useFakePlayer(t, `cat >> "$ZEPHYR_FAKE_OUT"`)
	out := filepath.Join(dir, "out")
	t.Setenv("ZEPHYR_FAKE_OUT", out)

	s, err := newSink(8000, 1, 100)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	pcm := make([]byte, 80000*2) // 十秒，绝对写不完
	if err := s.Write(pcm); err != nil {
		t.Fatal(err)
	}
	s.Reset()
	if pos, err := s.Position(); err != nil || pos != 0 {
		t.Fatalf("a seek restarts the sink clock, got %d (%v)", pos, err)
	}
	quiet := written(t, out)
	time.Sleep(200 * time.Millisecond)
	if written(t, out) != quiet {
		t.Fatalf("Reset left buffered audio playing: %d -> %d bytes", quiet, written(t, out))
	}
	next := make([]byte, 2)
	binary.LittleEndian.PutUint16(next, 7)
	if err := s.Write(next); err != nil {
		t.Fatal(err)
	}
	if !waitFor(t, 5*time.Second, "post-seek audio to reach the player", func() bool { return written(t, out) > quiet }) {
		t.Fatal("nothing was played after Reset")
	}
}

func decode(t *testing.T, path string) []int16 {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(b)%2 != 0 {
		t.Fatalf("odd byte count: %d", len(b))
	}
	out := make([]int16, len(b)/2)
	for i := range out {
		out[i] = int16(binary.LittleEndian.Uint16(b[i*2:]))
	}
	return out
}
