//go:build linux && !android

package localaudio

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"reflect"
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

// TestSinkWalksCandidatesWhenThePlayerDiesOnOpen 覆盖「终端中心选中的出口打不开」：
// 播放器一起来就退出。SETUP 不能为一次必然的失败先卡住半秒（换曲就成了一段空白），
// 但候选阶梯必须一档档走完，最后把播放器自己那句 ALSA 原因交给会话——悄悄停在打不开
// 的那一档，或者无限重起，都是回归。
func TestSinkWalksCandidatesWhenThePlayerDiesOnOpen(t *testing.T) {
	dir := useFakePlayer(t, `echo x >> "$ZEPHYR_FAKE_LOG"; echo "aplay: main: audio open error: Permission denied" >&2; exit 1`)
	logPath := filepath.Join(dir, "tries")
	t.Setenv("ZEPHYR_FAKE_LOG", logPath)
	// 只留 aplay 那两档，尝试次数才好数：真机上装没装 pw-play/paplay 与本用例无关。
	pw, pa := pwPlayBin, paplayBin
	pwPlayBin, paplayBin = filepath.Join(dir, "no-pw-play"), filepath.Join(dir, "no-paplay")
	t.Cleanup(func() { pwPlayBin, paplayBin = pw, pa })
	want := len(resolvedPlayers(defaultCandidates()))
	if want < 2 {
		t.Fatalf("the ladder has %d rungs, nothing to walk", want)
	}
	s, err := newSink("", 44100, 2, 100)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Write(make([]byte, 4096)); err != nil {
		t.Fatal(err)
	}
	var werr error
	if !waitFor(t, 8*time.Second, "every candidate refused and the reason surfaced", func() bool {
		werr = s.Write(make([]byte, 4096))
		return werr != nil && strings.Contains(werr.Error(), "Permission denied")
	}) {
		t.Fatalf("%d candidates, %d players started, session error %v", want, attempts(t, logPath), werr)
	}
	if got := attempts(t, logPath); got < want {
		t.Fatalf("the ladder stopped early: %d players started for %d candidates", got, want)
	}
	time.Sleep(300 * time.Millisecond)
	if got := attempts(t, logPath); got > want {
		t.Fatalf("the ladder never stops: %d players started for %d candidates", got, want)
	}
}

// TestSinkStillFailsWhenThePlayerOutlivesThePipe 覆盖让路的另一头：播放器不起来却也不退出，
// 收割协程永远等不到，写端的原因也就永远没人来交。此时只能由写端在有界的等待之后自己定论，
// 否则会话一直显示在播、解码泵一直堵在缓冲上限。
// 本用例首跑抓到一处真挂死：判决在 Write 自己的出料步里落下，之后没人再唤醒条件变量，解码泵
// 带着已有原因睡到超时——断言的不只是「会失败」，还有「失败要传出来」。脚本用 exec 起睡进程：
// 一旦 shell 为 sleep 另起子进程，孙子进程会攥着标准错误的写端，cmd.Wait 收不回来，
// killLocked 只能等它自己退出，看到的就不再是本用例要测的那条有界等待。
func TestSinkStillFailsWhenThePlayerOutlivesThePipe(t *testing.T) {
	useFakePlayer(t, `exec sleep 30`)
	pw, pa := pwPlayBin, paplayBin
	pwPlayBin, paplayBin = filepath.Join(t.TempDir(), "no-pw-play"), filepath.Join(t.TempDir(), "no-paplay")
	t.Cleanup(func() { pwPlayBin, paplayBin = pw, pa })
	s, err := newSink("", 44100, 2, 100)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	began := time.Now()
	var werr error
	if !waitFor(t, 8*time.Second, "a stalled player still ends the session", func() bool {
		werr = s.Write(make([]byte, 4096))
		return werr != nil
	}) {
		t.Fatalf("the write side never decided: session error %v after %s", werr, time.Since(began))
	}
	if !strings.Contains(werr.Error(), "写入本机音频失败") {
		t.Fatalf("a player that never reports anything must fall back to the write failure, got %v", werr)
	}
	if spent := time.Since(began); spent > 6*time.Second {
		t.Fatalf("waiting for the reaper is bounded, but the session took %s to fail", spent)
	}
}

func attempts(t *testing.T, path string) int {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return 0
		}
		t.Fatal(err)
	}
	return bytes.Count(b, []byte("\n"))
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
	dir := useFakePlayer(t, `exec cat >> "$ZEPHYR_FAKE_OUT"`)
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
	// 位置从 0 起步是设计如此：handedNow 取「交给播放器的量」与「按时钟推算的量」里较小的
	// 那个，首拍出料刚把时钟落下的那一瞬，两者都可能还是 0——8kHz 下这个窗口只有 125µs，
	// 跑测机器快起来完全撞得上。所以要断的不是「此刻一定大于 0」，而是时钟确实开始走、
	// 并且始终不超过交给播放器的总量：真卡住不涨，这里等满窗口后照样红。
	var pos uint64
	var perr error
	if !waitFor(t, 3*time.Second, "the sink clock to start advancing", func() bool {
		pos, perr = s.Position()
		return perr != nil || pos > 0
	}) {
		t.Fatalf("position stayed at %d while the player was already consuming", pos)
	}
	if perr != nil {
		t.Fatal(perr)
	}
	if pos > uint64(frames) {
		t.Fatalf("position %d beyond the %d frames handed over", pos, frames)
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
	dir := useFakePlayer(t, `exec cat >> "$ZEPHYR_FAKE_OUT"`)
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

func TestSinkDoesNotBankFeedCreditWhileStarved(t *testing.T) {
	// 源断料两秒（网络挂载卡住、解码慢）之后数据回来：欠下的时间不能变成一次灌进
	// 管道的爆发，爆发写不完就是「写入本机音频失败」，整条会话跟着没。
	dir := useFakePlayer(t, `exec cat >> "$ZEPHYR_FAKE_OUT"`)
	out := filepath.Join(dir, "out")
	t.Setenv("ZEPHYR_FAKE_OUT", out)

	const rate = 8000
	s, err := newSink("", rate, 1, 100)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Write(make([]byte, rate)); err != nil { // 半秒，让时钟起算
		t.Fatal(err)
	}
	if !waitFor(t, 5*time.Second, "the first half second to reach the player", func() bool {
		return written(t, out) >= rate
	}) {
		t.Fatal("nothing reached the player")
	}
	time.Sleep(2 * time.Second)
	fed := written(t, out)
	if err := s.Write(make([]byte, rate*2)); err != nil { // 一秒的新数据
		t.Fatalf("audio arriving after a stall must keep playing, not fail the session: %v", err)
	}
	time.Sleep(150 * time.Millisecond)
	if got := written(t, out); got > fed+rate {
		t.Fatalf("%d bytes landed at once after a stall; the feed stays paced", got-fed)
	}
	pos, err := s.Position()
	if err != nil {
		t.Fatalf("a starved sink reported %v", err)
	}
	if pos > uint64(fed/2)+rate/2 {
		t.Fatalf("position counted the stalled seconds as played: %d frames", pos)
	}
	// 断粮后源恢复供数：这一刻补记且只补记一次欠载，水位也从零回升。
	ps := s.(*pipeSink)
	if got := ps.Underruns(); got != 1 {
		t.Fatalf("a starve-then-refill gap counts once, got %d underruns", got)
	}
	if got := ps.BufferMS(); got <= 0 {
		t.Fatalf("buffer level after refill = %d ms", got)
	}
}

// TestSinkReportsBufferLevelAndNoFalseUnderrun 覆盖两个验收口径：暂停中的满缓冲要报出
// 真实水位；数据从未断过的会话欠载必须恒为零——「正常场景不误报」是这套遥测能被信任的前提。
func TestSinkReportsBufferLevelAndNoFalseUnderrun(t *testing.T) {
	useFakePlayer(t, `exec cat >> "$ZEPHYR_FAKE_OUT"`)
	dir := t.TempDir()
	t.Setenv("ZEPHYR_FAKE_OUT", filepath.Join(dir, "out"))
	pw, pa := pwPlayBin, paplayBin
	pwPlayBin, paplayBin = filepath.Join(dir, "no-pw-play"), filepath.Join(dir, "no-paplay")
	t.Cleanup(func() { pwPlayBin, paplayBin = pw, pa })

	const rate = 8000
	s, err := newSink("", rate, 1, 100)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ps := s.(*pipeSink)
	// 一秒数据一次写入后立刻暂停，出料停在暂停拍上，缓冲保持接近满水位。
	if err := s.Write(make([]byte, rate*2)); err != nil {
		t.Fatal(err)
	}
	if err := s.Pause(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if got := ps.Underruns(); got != 0 {
		t.Fatalf("a continuously fed sink reported %d underruns", got)
	}
	if got := ps.BufferMS(); got < 800 || got > 1000 {
		t.Fatalf("one buffered second reads as %d ms; the lead drain may only shave a little", got)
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
		specs, err := candidates(tc.device, 44100, 2)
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
	if _, err := candidates(pipewireDeviceID, 44100, 2); err != nil {
		t.Fatal(err)
	}
	names := deviceArgs(t, mustSpecs(t, "hw:1,0"))
	if want := []string{"hw:1,0", "hw:1,0", "plughw:1,0", "plughw:1,0"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("hw:1,0 ladder opens %v, want %v", names, want)
	}
}

func mustSpecs(t *testing.T, device string) []playerSpec {
	t.Helper()
	specs, err := candidates(device, 44100, 2)
	if err != nil {
		t.Fatal(err)
	}
	return specs
}

// deviceArgs 取每一档候选真正交给 aplay 的 -D 名字： ALSA 的插件名有固定写法，
// plug:hw:1,0 与 plug:1,0 在真机上都是「Unknown PCM」，只有 plughw:1,0 打得开。
func deviceArgs(t *testing.T, specs []playerSpec) []string {
	t.Helper()
	var names []string
	for _, spec := range specs {
		args := spec.args(44100, 2)
		for i, arg := range args {
			if arg == "-D" && i+1 < len(args) {
				names = append(names, args[i+1])
			}
		}
	}
	return names
}

func TestCandidatesRejectsUnknownDeviceNames(t *testing.T) {
	// id 会变成命令行参数，所以只接受 ALSA 名字用得上的字符集。
	for _, device := range []string{"hw:0;rm -rf /", "$(id)", " -Dfoo", "plug:hw:0,0\nX-Token", "卡"} {
		if _, err := candidates(device, 44100, 2); !errors.Is(err, ErrUnknownDevice) {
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
