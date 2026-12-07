//go:build linux && !android

package localaudio

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Linux 服务端的本机输出实现：把 S16LE 裸 PCM 灌进系统命令行播放器的标准输入，
// 而不是链接 libasound。发布版服务端用 CGO_ENABLED=0 交叉编译（scripts/build-release.sh），
// 链不进 ALSA，子进程方案因此不需要新增构建依赖，也顺带让「这台机器装了哪套音频栈」
// 推迟到真正播放时才决定。
const (
	// 出料节拍。每个 tick 只交给播放器「到此刻应当播完」的量，播放器的缓冲就不会越积越多，
	// 暂停能立刻静音，交给播放器的样本数也就能直接当播放时钟用。
	drainTick = 20 * time.Millisecond
	// 比时钟略微提前出料，避免服务端调度抖动让设备断粮。
	leadTime = 40 * time.Millisecond
	// 播放器打不开设备会立刻退出。这段时间之内死掉算「这一档出口打不开」，换下一档候选；
	// 之后死算运行期故障，直接报错。只用来给死亡分类，不是 newSink 的等待——阻塞等它会把
	// SETUP 拖住，换曲时多出半秒空白。
	settleWait = 300 * time.Millisecond
	// 在途窗口上限，与 Windows 实现的三缓冲同量级：写满即阻塞解码泵，防止整首曲子堆进内存。
	bufferCeil = 256 * 1024
	// aplay 只接受 2000–192000 Hz，更高的采样率在这里拒绝，由回退阶梯降到支持的一档。
	maxLocalRate = 192000
	// 单次写入的超时：播放器卡死时不能把暂停/停止一起拖住。
	writeTimeout = 500 * time.Millisecond
)

type playerSpec struct {
	bin  string
	args func(rate, channels int) []string
}

// The command-line players this sink knows. Variables so a test can point them
// at a stub; production leaves them alone.
var (
	aplayBin  = "aplay"
	pwPlayBin = "pw-play"
	paplayBin = "paplay"
)

// 候选按优先级排列：ALSA 直出最通用（PipeWire 主机上 pipewire-alsa 也吃这一套），其后是
// 纯 PipeWire、纯 PulseAudio 的客户端。末位是不带延迟参数的 aplay，供不认 --buffer-time
// 的老版本 alsa-utils 兜底。打开时逐个试，先起来的那个胜出并被记住。
func defaultCandidates() []playerSpec {
	return []playerSpec{
		{aplayBin, func(r, c int) []string {
			return []string{"-q", "-t", "raw", "-f", "S16_LE", "-c", strconv.Itoa(c), "-r", strconv.Itoa(r),
				"--buffer-time=100000", "-"}
		}},
		{pwPlayBin, func(r, c int) []string {
			return []string{"--rate=" + strconv.Itoa(r), "--channels=" + strconv.Itoa(c),
				"--format=s16", "--latency=50ms", "-"}
		}},
		{paplayBin, func(r, c int) []string {
			return []string{"--raw", "--format=s16le", "--rate=" + strconv.Itoa(r), "--channels=" + strconv.Itoa(c), "-"}
		}},
		{aplayBin, func(r, c int) []string {
			return []string{"-q", "-t", "raw", "-f", "S16_LE", "-c", strconv.Itoa(c), "-r", strconv.Itoa(r), "-"}
		}},
	}
}

// aplaySpec is `aplay` aimed at one ALSA name. bufferTime keeps the device
// latency the default ladder uses.
func aplaySpec(device string, bufferTime bool) playerSpec {
	return playerSpec{aplayBin, func(r, c int) []string {
		args := []string{"-q"}
		if device != "" {
			args = append(args, "-D", device)
		}
		args = append(args, "-t", "raw", "-f", "S16_LE", "-c", strconv.Itoa(c), "-r", strconv.Itoa(r))
		if bufferTime {
			args = append(args, "--buffer-time=100000")
		}
		return append(args, "-")
	}}
}

func pwPlaySpec() playerSpec {
	return playerSpec{pwPlayBin, func(r, c int) []string {
		return []string{"--rate=" + strconv.Itoa(r), "--channels=" + strconv.Itoa(c), "--format=s16", "--latency=50ms", "-"}
	}}
}

func paplaySpec() playerSpec {
	return playerSpec{paplayBin, func(r, c int) []string {
		return []string{"--raw", "--format=s16le", "--rate=" + strconv.Itoa(r), "--channels=" + strconv.Itoa(c), "-"}
	}}
}

var deviceIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:/=,-]{0,127}$`)

// candidates maps one enumerated device id onto the players that can reach it.
// A hw: device gets ALSA only — quietly falling back to the machine default would
// play on an output nobody chose — while the sound-server ids use that server's
// own client, which is the only way to reach it when ALSA has no plugin.
func candidates(device string) ([]playerSpec, error) {
	if device == "" || device == defaultDeviceID {
		return defaultCandidates(), nil
	}
	// id 会变成命令行参数，所以任何写法都先过同一套字符集，hw: 前缀也不例外。
	if !deviceIDPattern.MatchString(device) {
		return nil, fmt.Errorf("%w（%s）", ErrUnknownDevice, device)
	}
	switch {
	case strings.HasPrefix(device, "hw:"):
		// 兜底那一档只能写成 plughw:C,D：plug 的参数位是卡号，所以 plug:hw:0,0 和
		// plug:0,0 在真机上都是 Unknown PCM，只有 plughw:0,0 是 ALSA 认的「带转换的 hw」，
		// 与终端 agent 的 alsaDeviceArgs 同一口径。
		plug := "plughw:" + strings.TrimPrefix(device, "hw:")
		return []playerSpec{aplaySpec(device, true), aplaySpec(device, false),
			aplaySpec(plug, true), aplaySpec(plug, false)}, nil
	case device == pipewireDeviceID:
		return []playerSpec{pwPlaySpec(), aplaySpec(device, true)}, nil
	case device == pulseDeviceID:
		return []playerSpec{paplaySpec(), aplaySpec(device, true)}, nil
	default:
		return []playerSpec{aplaySpec(device, true), aplaySpec(device, false)}, nil
	}
}

func deviceLabel(device string) string {
	if device == "" {
		return defaultDeviceName
	}
	return device
}

func available() bool { return len(resolvedPlayers(defaultCandidates())) > 0 }

// resolvedPlayers 每次开机都重新查 PATH：音频工具链完全可能在服务端装好之后才补上，
// 而这条路只在建立播放会话时走一次，不值得缓存。
func resolvedPlayers(specs []playerSpec) []playerSpec {
	out := make([]playerSpec, 0, len(specs))
	for _, p := range specs {
		if path, err := exec.LookPath(p.bin); err == nil {
			p.bin = path
			out = append(out, p)
		}
	}
	return out
}

type pipeSink struct {
	rate     int
	channels int
	align    int
	lead     int64
	cands    []playerSpec

	mu        sync.Mutex
	cond      *sync.Cond
	idx       int
	openFails int
	cmd       *exec.Cmd
	pipeW     *os.File
	reaped    chan struct{}
	stderr    *tailBuffer
	gen       uint64

	buf     []byte
	handed  int64
	base    int64
	clock   time.Time
	started time.Time
	volume  int
	paused  bool
	closed  bool
	err     error
	done    chan struct{}
}

func newSink(device string, rate, channels, volume int) (Sink, error) {
	if rate <= 0 || channels <= 0 || channels > 2 {
		return nil, fmt.Errorf("无效的本地音频参数：%d Hz/%d ch", rate, channels)
	}
	if rate > maxLocalRate {
		return nil, fmt.Errorf("本地音频输出最高支持 %d Hz", maxLocalRate)
	}
	wanted, err := candidates(device)
	if err != nil {
		return nil, err
	}
	cands := resolvedPlayers(wanted)
	if len(cands) == 0 {
		return nil, fmt.Errorf("未找到 %s 可用的播放器（aplay/pw-play/paplay），服务端无法在本机出声", deviceLabel(device))
	}
	s := &pipeSink{
		rate: rate, channels: channels, align: channels * 2,
		lead:  int64(rate) * int64(leadTime) / int64(time.Second),
		cands: cands, volume: clampVolume(volume), buf: make([]byte, 0, bufferCeil),
		done: make(chan struct{}),
	}
	s.cond = sync.NewCond(&s.mu)
	s.idx = -1
	if err := s.startLocked(); err != nil {
		return nil, err
	}
	go s.pacer()
	return s, nil
}

func clampVolume(volume int) int {
	if volume < 0 {
		return 0
	}
	if volume > 100 {
		return 100
	}
	return volume
}

// startLocked 拉起一个播放器子进程。调用方持锁；成功后时钟不起算，等第一批数据进缓冲再走，
// 免得空转的等待被算成已播放。
func (s *pipeSink) startLocked() error {
	var last error
	for i := 0; i < len(s.cands); i++ {
		j := (s.idx + 1 + i) % len(s.cands)
		spec := s.cands[j]
		pr, pw, err := os.Pipe()
		if err != nil {
			return fmt.Errorf("创建本地音频管道失败：%w", err)
		}
		cmd := exec.Command(spec.bin, spec.args(s.rate, s.channels)...)
		tails := &tailBuffer{}
		cmd.Stdin, cmd.Stdout, cmd.Stderr = pr, nil, tails
		gen := s.gen + 1
		if err := cmd.Start(); err != nil {
			pr.Close()
			pw.Close()
			last = fmt.Errorf("启动 %s 失败：%w", spec.bin, err)
			continue
		}
		// 父进程这份读端要马上关掉：留着播放器永远看不到 EOF，也白占一个 fd。
		pr.Close()
		reaped := make(chan struct{})
		go func() {
			werr := cmd.Wait()
			s.mu.Lock()
			if gen == s.gen {
				// 进程已经没了，本代的句柄就地回收。不先摘掉 cmd 的话，下面 failLocked 里的
				// killLocked 会来等这个 goroutine 稍后才 close 的 reaped：等自己 = 死锁，
				// 播放器每自行退出一次就漏一个管道 fd 和一个 goroutine。
				s.cmd, s.stderr = nil, nil
				if s.pipeW == pw {
					s.pipeW = nil
					_ = pw.Close()
				}
				if s.reaped == reaped {
					s.reaped = nil
				}
				if werr != nil {
					s.failOrRetryLocked(fmt.Errorf("%s：%v%s", spec.bin, werr, tails.detail()))
				}
			}
			s.mu.Unlock()
			close(reaped)
		}()
		s.cmd, s.pipeW, s.stderr, s.reaped, s.gen = cmd, pw, tails, reaped, gen
		s.started = time.Now()
		s.idx = j
		return nil
	}
	if last == nil {
		last = errors.New("未找到可用的本机音频输出")
	}
	return last
}

func (s *pipeSink) pacer() {
	defer close(s.done)
	ticker := time.NewTicker(drainTick)
	defer ticker.Stop()
	for range ticker.C {
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return
		}
		s.drainLocked()
		s.mu.Unlock()
	}
}

// drainLocked 按真实时钟出料。调用方持锁。
func (s *pipeSink) drainLocked() {
	if s.paused || s.err != nil {
		return
	}
	if len(s.buf) == 0 {
		// 断料期间不记账：源卡住时若让时钟继续跑，数据回来那一刻就要把欠下的几秒
		// 一次性灌进管道，写不进去便撞上 writeTimeout，整条会话以「写入本机音频失败」
		// 收场。重起时钟，最多缺一个 tick。
		if !s.clock.IsZero() {
			s.clock, s.base = time.Now(), s.handed
		}
		return
	}
	if s.cmd == nil {
		if err := s.startLocked(); err != nil {
			s.failLocked(err)
			return
		}
	}
	if s.clock.IsZero() {
		s.clock, s.base = time.Now(), s.handed
	}
	want := s.base + int64(time.Since(s.clock))*int64(s.rate)/int64(time.Second) + s.lead
	frames := want - s.handed
	if frames <= 0 {
		return
	}
	n := int(frames) * s.align
	if n > len(s.buf) {
		n = len(s.buf)
	}
	n -= n % s.align
	if n <= 0 {
		return
	}
	chunk := append([]byte(nil), s.buf[:n]...)
	pipe, gen := s.pipeW, s.gen
	s.mu.Unlock()
	_ = pipe.SetWriteDeadline(time.Now().Add(writeTimeout))
	_, werr := pipe.Write(chunk)
	s.mu.Lock()
	if s.closed || gen != s.gen {
		return
	}
	if werr != nil {
		s.failOrRetryLocked(fmt.Errorf("写入本机音频失败：%w", werr))
		return
	}
	s.buf = append(s.buf[:0], s.buf[n:]...)
	s.handed += int64(n / s.align)
	// 活过 open 窗口才算这一档真的通了：打不开出口的播放器也会先把标准输入收满 64 KB
	// 再退出，用「写进去了」当信号会把阶梯计数一次次清零，阶梯永远走不完。
	if time.Since(s.started) >= settleWait {
		s.openFails = 0
	}
	s.cond.Broadcast()
}

func (s *pipeSink) failLocked(err error) {
	if s.err == nil {
		s.err = err
	}
	s.killLocked()
	s.cond.Broadcast()
}

// failOrRetryLocked 给一次播放器死亡分类，调用方持锁：刚起来就死（settleWait 之内）说明
// 这一档出口打不开——多半是终端中心选的这台设备不吃这个格式——换下一档候选继续，阶梯走完
// 才把原因交给会话。分类放在这里而不是让 newSink 等一场必然的失败，SETUP 才不会多拖半秒，
// 换曲时不会凭空多出一段空白。主动 Kill（暂停、跳转、停止）带回来的退出码不算故障。
func (s *pipeSink) failOrRetryLocked(err error) {
	if s.err != nil || s.closed || s.paused {
		return
	}
	if time.Since(s.started) >= settleWait || s.openFails >= len(s.cands)-1 {
		s.failLocked(err)
		return
	}
	s.openFails++
	s.gen++ // 这一档作废，它自己的收割协程不能再计入一次死亡
	s.killLocked()
	s.cond.Broadcast()
}

// killLocked 停掉当前播放器并等它确实退出。进程一死，管道和设备缓冲里没播出去的数据
// 一起丢掉——这与终端 agent 的 ALSA 后端一致：暂停是 drop 而不是排队等待。
// 播放器自己退出的时候 cmd 已经被收割协程摘掉，管道仍要在这里关掉，否则每次重启漏一个 fd。
func (s *pipeSink) killLocked() {
	pipe, reaped := s.pipeW, s.reaped
	var proc *os.Process
	if s.cmd != nil {
		proc = s.cmd.Process
	}
	s.cmd, s.pipeW, s.stderr = nil, nil, nil
	if proc != nil {
		_ = proc.Kill()
	}
	if reaped != nil {
		s.mu.Unlock()
		<-reaped
		s.mu.Lock()
	}
	if pipe != nil {
		_ = pipe.Close()
	}
}

func (s *pipeSink) Write(pcm []byte) error {
	if len(pcm) == 0 {
		return nil
	}
	if len(pcm)%s.align != 0 {
		return errors.New("本地音频 PCM 帧不完整")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrStopped
	}
	if s.err != nil {
		return s.err
	}
	volume := s.volume
	for len(s.buf)+len(pcm) > bufferCeil {
		if s.closed || s.err != nil {
			if s.err != nil {
				return s.err
			}
			return ErrStopped
		}
		s.drainLocked()
		if len(s.buf)+len(pcm) > bufferCeil {
			s.cond.Wait()
		}
	}
	if volume != 100 {
		scaled := append([]byte(nil), pcm...)
		for off := 0; off+1 < len(scaled); off += 2 {
			v := int32(int16(binary.LittleEndian.Uint16(scaled[off:])))
			binary.LittleEndian.PutUint16(scaled[off:], uint16(int16(v*int32(volume)/100)))
		}
		pcm = scaled
	}
	s.buf = append(s.buf, pcm...)
	return nil
}

func (s *pipeSink) Pause() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrStopped
	}
	if s.paused {
		return nil
	}
	s.paused = true
	// 停表并杀掉播放器：handed 就是恢复播放的起点，位置从这一刻冻住。
	s.clock = time.Time{}
	s.killLocked()
	return nil
}

func (s *pipeSink) Resume() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrStopped
	}
	if !s.paused {
		return nil
	}
	s.paused = false
	s.cond.Broadcast()
	return nil
}

func (s *pipeSink) SetVolume(volume int) {
	s.mu.Lock()
	s.volume = clampVolume(volume)
	s.mu.Unlock()
}

func (s *pipeSink) Position() (uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return 0, ErrStopped
	}
	if s.err != nil {
		return 0, s.err
	}
	return uint64(s.handedNow()), nil
}

// handedNow 取「已经出声」的保守估计：既不超过交给播放器的量，也不超过时钟推算的量。
// 调用方持锁。
func (s *pipeSink) handedNow() int64 {
	pos := s.handed
	if !s.clock.IsZero() {
		if clocked := s.base + int64(time.Since(s.clock))*int64(s.rate)/int64(time.Second); clocked < pos {
			pos = clocked
		}
	}
	if pos < 0 {
		return 0
	}
	return pos
}

func (s *pipeSink) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.gen++
	s.buf = s.buf[:0]
	s.handed, s.base = 0, 0
	s.openFails = 0
	s.clock = time.Time{}
	s.paused = false
	s.err = nil
	s.killLocked()
	s.cond.Broadcast()
}

func (s *pipeSink) Close() error {
	s.mu.Lock()
	if s.closed {
		done := s.done
		s.mu.Unlock()
		<-done
		return nil
	}
	s.closed = true
	s.gen++
	done := s.done
	s.killLocked()
	s.cond.Broadcast()
	s.mu.Unlock()
	<-done
	return nil
}

// tailBuffer 只留 stderr 的末尾若干字节，够拼出一句能排查的中文错误，
// 又不会被话多的播放器撑爆内存。
type tailBuffer struct {
	buf []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.buf = append(t.buf, p...)
	if keep := 4096; len(t.buf) > keep {
		t.buf = append(t.buf[:0], t.buf[len(t.buf)-keep:]...)
	}
	return len(p), nil
}

func (t *tailBuffer) detail() string {
	msg := strings.TrimSpace(string(t.buf))
	if msg == "" {
		return ""
	}
	return "（" + msg + "）"
}
