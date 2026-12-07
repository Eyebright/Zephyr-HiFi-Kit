//go:build linux && !android

package localaudio

import (
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 这些用例把 aplayBin 指向临时目录里的脚本，因此不依赖测试机上装的是
// ALSA、PipeWire 还是 PulseAudio；时间边界都留了余量，慢机器上也不会翻车。

// useFakePlayer 用一个 shell 脚本冒充命令行播放器：参数按真实调用收下，数据从标准输入走。
func useFakePlayer(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "aplay")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := aplayBin
	aplayBin = path
	t.Cleanup(func() { aplayBin = old })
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
	if _, err := newSink("", 44100, 2, 80); err == nil {
		t.Fatal("opening local output without a player must fail")
	}
}

func TestNewSinkSurfacesPlayerOpenFailure(t *testing.T) {
	useFakePlayer(t, `echo "aplay: main: audio open error: Permission denied" >&2; exit 1`)
	if !available() {
		t.Fatal("the fake player is on PATH")
	}
	s, err := newSink("", 44100, 2, 100)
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
		if _, err := newSink("", rate, 2, 100); err == nil {
			t.Fatalf("%d Hz must be refused so the fallback ladder resamples it", rate)
		}
	}
	if _, err := newSink("", 44100, 6, 100); err == nil {
		t.Fatal("local output is stereo at most")
	}
}

func TestSinkFeedsThePlayerWithGainApplied(t *testing.T) {
	dir := useFakePlayer(t, `cat >> "$ZEPHYR_FAKE_OUT"`)
	out := filepath.Join(dir, "out")
	t.Setenv("ZEPHYR_FAKE_OUT", out)

	const rate, frames = 8000, 8000
	s, err := newSink("", rate, 1, 50) // 50% 音量：增益必须在服务端做完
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

	s, err := newSink("", 8000, 1, 100)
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

// TestCandidatesMapsDeviceToPlayer 覆盖「枚举出的 id 必须真的能打开对应出口」这条口径：
// hw 设备只能用自己的 ALSA 名字（悄悄回退到机器默认会在没人选的输出上出声），声音服务
// 用自己的客户端，杂七杂八的插件名只能原样传给 -D。
func TestCandidatesMapsDeviceToPlayer(t *testing.T) {
	cases := []struct {
		device string
		want   []string // 第一条候选必须出现的参数
	}{
		{"", nil},
		{defaultDeviceID, nil},
		{"hw:1,0", []string{"-D", "hw:1,0"}},
		{"plug:hw:1,0", []string{"-D", "plug:hw:1,0"}},
		{"iec958", []string{"-D", "iec958"}},
		{pulseDeviceID, []string{"--raw"}},
	}
	for _, tc := range cases {
		specs, err := candidates(tc.device)
		if err != nil {
			t.Fatalf("%q: %v", tc.device, err)
		}
		if len(specs) == 0 {
			t.Fatalf("%q: no player can reach it", tc.device)
		}
		if tc.want == nil {
			continue
		}
		args := specs[0].args(44100, 2)
		for _, want := range tc.want {
			if !contains(args, want) {
				t.Fatalf("%q -> %s %v, want %q", tc.device, specs[0].bin, args, want)
			}
		}
	}
	if _, err := candidates(pipewireDeviceID); err != nil {
		t.Fatal(err)
	}
}

func TestCandidatesRejectsUnknownDeviceNames(t *testing.T) {
	// id 会变成命令行参数，所以只接受 ALSA 名字用得上的字符集。
	for _, device := range []string{"hw:0;rm -rf /", "$(id)", " -Dfoo", "plug:hw:0,0\nX-Token", "卡"} {
		if _, err := candidates(device); !errors.Is(err, ErrUnknownDevice) {
			t.Fatalf("%q must be refused, got %v", device, err)
		}
	}
}

func contains(haystack []string, needle string) bool {
	for _, s := range haystack {
		if s == needle {
			return true
		}
	}
	return false
}
