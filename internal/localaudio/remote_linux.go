//go:build linux && !android

package localaudio

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"hifihub/zat"
)

// remoteCtl 是 pipeSink 与「靠命令管道控制的远端播放器」之间那一层：建 FIFO、拉起进程后
// 接上写端、把运行期指令排队送进去，再把播放器报回来的每一行交给上层判定生死。
// 出料节拍、缓冲上限和位置时钟一概不动——远端出口和本机声卡共用同一套 pump，
// 差别只在「暂停时杀进程」还是「写一行 pause」。
type remoteCtl struct {
	spec RemoteSpec

	mu   sync.Mutex
	dir  string
	fifo string
	w    *os.File
	pend []string
	done bool

	// lines 收播放器的 [STATUS]/[EVENT] 行，容量小、丢行不阻塞：读端是子进程的
	// stdout/stderr，写满时宁可丢日志也不能把播放器卡在 write 上。
	lines chan string
	// dropped 记被丢掉的行数，只用于日志，不参与判定。
	dropped int
}

// commandTimeout 一次运行期指令的写入上限。远端播放器卡在网络上时，暂停不能把整条
// 会话的锁拖住——出料节拍和 Write 都要等这把锁。
const commandTimeout = 300 * time.Millisecond

// maxPendingCommands 进程起来到它打开命令管道之间的排队长度。超过就丢最旧的：
// 排到这里的通常是音量这种会被后一条覆盖的指令。
const maxPendingCommands = 8

func newRemoteCtl(spec RemoteSpec) *remoteCtl {
	return &remoteCtl{spec: spec, lines: make(chan string, 128)}
}

// prepare 建一次命令管道。同一 sink 的每次重起复用同一个路径：sidecar 是「一个会话一个
// 进程」，进程换了但会话没换，重命名反而会让上一代进程的残留读端指向别处。
func (r *remoteCtl) prepare() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.done {
		return fmt.Errorf("远端音频输出已关闭")
	}
	if r.fifo != "" {
		return nil
	}
	dir, err := os.MkdirTemp("", "hifihub-remote-")
	if err != nil {
		return fmt.Errorf("创建远端音频命令目录失败：%w", err)
	}
	fifo := filepath.Join(dir, "cmd")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		os.RemoveAll(dir)
		return fmt.Errorf("创建远端音频命令管道失败：%w", err)
	}
	r.dir, r.fifo = dir, fifo
	return nil
}

func (r *remoteCtl) fifoPath() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.fifo
}

// attach 在子进程起来后接上写端。这里可以阻塞：调用方不持 sink 锁，而打开会等到
// 播放器真的去读命令管道为止——那通常是一两毫秒，也可能永远不来（播放器直接退出），
// 那种情况下 kill 掉进程就会让这次打开带着错误返回，协程随即结束。
func (r *remoteCtl) attach() {
	r.mu.Lock()
	fifo, done := r.fifo, r.done
	r.mu.Unlock()
	if done || fifo == "" {
		return
	}
	f, err := os.OpenFile(fifo, os.O_WRONLY, 0)
	r.mu.Lock()
	defer r.mu.Unlock()
	if done || r.done || err != nil {
		if f != nil {
			_ = f.Close()
		}
		return
	}
	r.w = f
	r.flushLocked()
}

// queue 排一条运行期指令：写端已就绪就直接写，否则排队，等 attach 补发。
func (r *remoteCtl) queue(line string) {
	if line == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.done {
		return
	}
	if r.w == nil {
		if len(r.pend) >= maxPendingCommands {
			r.pend = r.pend[1:]
		}
		r.pend = append(r.pend, line)
		return
	}
	r.pend = append(r.pend, line)
	r.flushLocked()
}

func (r *remoteCtl) flushLocked() {
	for len(r.pend) > 0 {
		line := r.pend[0]
		r.pend = r.pend[1:]
		if line == "" {
			continue
		}
		_ = r.w.SetWriteDeadline(time.Now().Add(commandTimeout))
		if _, err := r.w.WriteString(line + "\n"); err != nil {
			// 命令管道断了说明播放器已经不读指令了；PCM 那边会给出真正的死因，
			// 这里不额外判定，免得把一次正常退出说成故障。
			_ = r.w.Close()
			r.w = nil
			return
		}
	}
}

// noteLine 收一行播放器输出。满了就丢：这一路只用于把「接收端自己结束了会话」这类
// 事实变成本端可读的错误，丢一行最坏是晚一点发现，阻塞播放器是不可接受的。
func (r *remoteCtl) noteLine(line string) {
	select {
	case r.lines <- line:
	default:
		r.mu.Lock()
		r.dropped++
		r.mu.Unlock()
	}
}

// nextLine 取一条待判定输出，没有就返回 false。
// detach 丢掉当前写端：进程被换掉后旧管道已经没有读者，留着它只会把指令写进黑洞。
func (r *remoteCtl) detach() {
	r.mu.Lock()
	defer r.mu.Unlock()
	w := r.w
	r.w = nil
	r.pend = nil
	if w != nil {
		_ = w.Close()
	}
}

func (r *remoteCtl) nextLine() (string, bool) {
	select {
	case line := <-r.lines:
		return line, true
	default:
		return "", false
	}
}

// queueAll 按顺序排一组指令，用于暂停/恢复/跳转这类必须成对出现的动作。
func (r *remoteCtl) queueAll(lines []string) bool {
	if len(lines) == 0 {
		return false
	}
	for _, line := range lines {
		r.queue(line)
	}
	return true
}

// consumeRemoteLocked 处理播放器报回来的行。调用方持 sink 锁。之所以不能等管道自己
// 报错：接收端结束会话时进程是 0 退出码的，出料节拍此时又没有数据可写，写失败这条
// 路根本不会触发，会话就会一直显示在播。
func (s *pipeSink) consumeRemoteLocked() {
	if s.remote == nil || s.err != nil || s.closed {
		return
	}
	end := s.remote.spec.SessionEnd
	if end == nil {
		return
	}
	for {
		line, ok := s.remote.nextLine()
		if !ok {
			return
		}
		if err := end(line); err != nil {
			s.failOrRetryLocked(err)
			return
		}
	}
}

// close 关掉命令通道并删掉临时目录。之后 queue 静默，attach 不再接上。
func (r *remoteCtl) close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.done {
		return
	}
	r.done = true
	w, dir := r.w, r.dir
	r.w, r.pend, r.fifo = nil, nil, ""
	if w != nil {
		_ = w.Close()
	}
	if dir != "" {
		_ = os.RemoveAll(dir)
	}
}

// remotePlayerSpec 把一个注册过的远端出口变成一档候选播放器。只有一档：
// 出口是设备本身，没有「换 aplay 再试」这种阶梯可走。
func remotePlayerSpec(spec RemoteSpec) (playerSpec, error) {
	ctl := newRemoteCtl(spec)
	return playerSpec{
		bin: spec.Bin,
		args: func(rate, channels int) []string {
			return spec.Args(ctl.fifoPath(), rate, channels)
		},
		remote: ctl,
	}, nil
}

// lineScanner 把播放器逐行输出拆出来交给 ctl，同时留末尾若干字节给错误详情。
// 播放器的 stdout 与 stderr 共用一个扫描器（exec 给每路各起一个拷贝协程），所以
// 这里必须自己上锁。
type lineScanner struct {
	mu   sync.Mutex
	ctl  *remoteCtl
	tail *tailBuffer
	buf  []byte
}

func (l *lineScanner) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.buf = append(l.buf, p...)
	for {
		i := bytes.IndexByte(l.buf, '\n')
		if i < 0 {
			break
		}
		line := strings.TrimSpace(string(l.buf[:i]))
		l.buf = l.buf[i+1:]
		if line != "" {
			l.ctl.noteLine(line)
		}
	}
	if keep := 8192; len(l.buf) > keep {
		l.buf = l.buf[len(l.buf)-keep:]
	}
	if l.tail != nil {
		_, _ = l.tail.Write(p)
	}
	return len(p), nil
}

// detail 给失败信息用：命令行的播放器话多，末尾这几 KB 才是能排查的那一句。
func (l *lineScanner) detail() string {
	if l.tail == nil {
		return ""
	}
	return l.tail.detail()
}

// openRemoteLocked 在起进程之前把远端出口需要的东西备齐：设备侧的准备（比如配对材料
// 还在不在）、命令管道本身。失败就直接把原因交出去——远端出口只有一档候选，没有
// 「换 aplay 再试」这种阶梯可走。
func (s *pipeSink) openRemoteLocked(r *remoteCtl) error {
	if r.spec.Prepare != nil {
		if err := r.spec.Prepare(); err != nil {
			return err
		}
	}
	return r.prepare()
}

// WriteMeta 把正在播放的信息交给愿意显示的出口。本机声卡没有可显示的地方，返回 nil；
// 这个方法是 Sink 的可选半边，由调用方断言，不改动接口本身。
func (s *pipeSink) WriteMeta(meta zat.TrackMeta) error {
	s.mu.Lock()
	remote := s.remote
	closed, failed := s.closed, s.err
	s.mu.Unlock()
	if remote == nil || remote.spec.MetaCmd == nil || closed || failed != nil {
		return nil
	}
	remote.queueAll(remote.spec.MetaCmd(meta))
	return nil
}
