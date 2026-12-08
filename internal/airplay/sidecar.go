package airplay

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"hifihub/server/internal/localaudio"
)

// BinaryName is the sidecar executable this server runs. It is the upstream program name, kept
// as-is rather than renamed: an operator who reads the upstream docs finds the same command, and
// a distribution that ships it can be checked against upstream's own checksums.
const BinaryName = "cliairplay"

// MinVersion is the oldest sidecar this release will run. The control-line contract this package
// depends on — the verified START acknowledgement, the in-place warm flush, the NTP timing
// escape, and the metadata bundle — only settled together in 0.5.24, and a route that starts
// against an older binary fails in ways that look like a speaker fault.
const MinVersion = "0.5.24"

// EnvOverride names a sidecar binary explicitly, the same way HIFIHUB_FFMPEG names ffmpeg. A
// server that ships its own build, or runs the sidecar from a mount, needs one knob.
const EnvOverride = "HIFIHUB_CLIAIRPLAY"

// Why an AirPlay output cannot be used on this machine. The console maps these codes to its own
// strings, so the copy is translatable; Detail carries the sentence for logs and for a client
// that has no translation for the code.
const (
	// ReasonPlatform says this build has no way to drive a speaker. AirPlay is Linux-only:
	// the sidecar's published binaries cover Linux and macOS, and the Windows server installs
	// no sidecar.
	ReasonPlatform = "platform_unsupported"
	// ReasonNotFound says the binary is nowhere this server looks.
	ReasonNotFound = "sidecar_missing"
	// ReasonTooOld says a binary exists but predates MinVersion.
	ReasonTooOld = "sidecar_too_old"
	// ReasonUnusable says a binary exists but would not run: not executable, or its --check
	// never answered.
	ReasonUnusable = "sidecar_unusable"
	// ReasonDisabled says the feature is switched off in the server's own configuration.
	ReasonDisabled = "disabled"
)

// ErrSidecarUnavailable means no runnable binary could be found. Pairing and playback both
// report it rather than starting a process that cannot exist.
var ErrSidecarUnavailable = errors.New("airplay: 未找到可用的 cliairplay 可执行文件")

// checkTimeout bounds the version probe. --check prints one line and exits, so anything slower
// than this is a hung filesystem or a binary that is not the one we expect.
const checkTimeout = 5 * time.Second

// retryProbe is how long a failed probe is remembered. Finding no binary is the common case on
// a machine that will never have one, and a status poll must not spawn a process every time.
const retryProbe = 60 * time.Second

// goodProbeTTL is how long a successful probe is trusted. Longer than the failure window
// because a working sidecar is the steady state, and shorter than uptime so an uninstall or a
// replaced binary is still noticed without a restart.
const goodProbeTTL = 5 * time.Minute

// versionPattern reads the version out of `cliairplay <version> check`.
var versionPattern = regexp.MustCompile(`cliairplay\s+v?([0-9]+(?:\.[0-9]+)*)`)

// Probe is the answer to "could this machine drive a speaker right now".
type Probe struct {
	// Path is the binary that would run, empty when there is none.
	Path string
	// Version is what --check reported.
	Version string
	// Reason is one of the Reason* codes, empty when the sidecar is usable.
	Reason string
	// Detail explains the reason in words for the log and for a client that cannot translate
	// the code.
	Detail string
}

// Usable reports whether a session could be started.
func (p Probe) Usable() bool { return p.Path != "" && p.Reason == "" }

// Sidecar locates and validates the binary, caching the verdict.
//
// The search order is the one every external tool in this server uses: the environment override,
// then the directory the server executable sits in (a release bundle ships the sidecar beside
// the binary), then PATH (a distro package installs it there). Caching only the verdict — not
// the path — means installing the binary is picked up without a restart.
type Sidecar struct {
	// Env is the HIFIHUB_CLIAIRPLAY value. A bare name goes through PATH lookup, a path with
	// separators must exist as written.
	Env string
	// Dir is searched before PATH, which is how a release tarball's bundled sidecar is found.
	Dir string

	mu        sync.Mutex
	probe     *Probe
	checkedAt time.Time

	// look is the PATH seam, and existsFile the filesystem one, so the search order can be
	// tested on a machine with no sidecar installed.
	look     func(string) (string, error)
	exists   func(string) bool
	runCheck func(context.Context, string) (string, error)
}

// NewSidecar builds the locator. An empty Dir means "do not look beside the binary".
func NewSidecar(env, dir string) *Sidecar {
	return &Sidecar{
		Env: strings.TrimSpace(env), Dir: strings.TrimSpace(dir),
		look:   exec.LookPath,
		exists: regularFile,
		runCheck: func(ctx context.Context, path string) (string, error) {
			out, err := exec.CommandContext(ctx, path, "--check").CombinedOutput()
			return string(out), err
		},
	}
}

func regularFile(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.Mode().IsRegular()
}

// Resolve returns the validated sidecar, probing at most once per retryProbe interval when the
// answer is bad. A platform with no remote sink is answered without looking at all: there is
// nothing there to run the binary.
func (s *Sidecar) Resolve(ctx context.Context) Probe {
	if !localaudio.RemoteSupported {
		return Probe{
			Reason: ReasonPlatform,
			Detail: "AirPlay 输出仅在 Linux 服务端可用（Windows 与安卓终端没有可用的 cliairplay 构建）",
		}
	}
	s.mu.Lock()
	cached := s.probe
	// A good answer is trusted longer than a bad one: re-probing a working binary every minute
	// buys nothing but a process spawn on a machine that is already known to be able to play.
	trust := retryProbe
	if cached != nil && cached.Usable() {
		trust = goodProbeTTL
	}
	if cached != nil && time.Since(s.checkedAt) < trust {
		s.mu.Unlock()
		return *cached
	}
	s.mu.Unlock()
	found := s.probeNow(ctx)
	s.mu.Lock()
	s.probe = &found
	s.checkedAt = time.Now()
	s.mu.Unlock()
	return found
}

// Invalidate forgets the cached verdict, so an operator who just installed the binary and
// clicked 重新搜索 gets a real answer.
func (s *Sidecar) Invalidate() {
	s.mu.Lock()
	s.probe = nil
	s.checkedAt = time.Time{}
	s.mu.Unlock()
}

// Path returns the binary to run, or the reason there is none. Callers that build a command line
// take this rather than re-resolving, so a session never starts on an unvalidated path.
func (s *Sidecar) Path(ctx context.Context) (string, error) {
	p := s.Resolve(ctx)
	if p.Usable() {
		return p.Path, nil
	}
	// The code travels in the probe and the words travel here: a play request that fails because
	// no sidecar exists has to say which of the four reasons it is, because only two of them are
	// fixable by installing something.
	if p.Detail == "" {
		return "", ErrSidecarUnavailable
	}
	return "", fmt.Errorf("%w：%s", ErrSidecarUnavailable, p.Detail)
}

func (s *Sidecar) probeNow(ctx context.Context) Probe {
	path, why := s.find()
	if path == "" {
		return Probe{Reason: ReasonNotFound, Detail: why}
	}
	if s.runCheck == nil {
		return Probe{Path: path, Reason: ReasonUnusable, Detail: "无法校验 cliairplay 版本"}
	}
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	out, err := s.runCheck(ctx, path)
	if err != nil {
		return Probe{Path: path, Reason: ReasonUnusable,
			Detail: "cliairplay --check 未通过：" + firstLine(cleanOutput(out)) + "（" + err.Error() + "）"}
	}
	version := ""
	if m := versionPattern.FindStringSubmatch(out); len(m) == 2 {
		version = m[1]
	}
	if version == "" {
		// Output we cannot read is not proof of anything. Saying which line came back is what
		// makes a wrong binary (a wrapper, a stub) identifiable without running it by hand.
		return Probe{Path: path, Reason: ReasonUnusable,
			Detail: "cliairplay --check 输出无法识别：" + firstLine(cleanOutput(out))}
	}
	if !VersionAtLeast(version, MinVersion) {
		return Probe{Path: path, Version: version, Reason: ReasonTooOld,
			Detail: fmt.Sprintf("cliairplay %s 低于要求的 %s，请更新服务端自带的 sidecar", version, MinVersion)}
	}
	return Probe{Path: path, Version: version}
}

// find applies the search order and reports why nothing was found, naming what was tried.
func (s *Sidecar) find() (path, reason string) {
	look, exists := s.look, s.exists
	if look == nil {
		look = exec.LookPath
	}
	if exists == nil {
		exists = regularFile
	}
	tried := make([]string, 0, 3)
	if s.Env != "" {
		if strings.ContainsAny(s.Env, `/\`) {
			tried = append(tried, s.Env+"（"+EnvOverride+"）")
			if exists(s.Env) {
				return s.Env, ""
			}
		} else {
			tried = append(tried, s.Env+"（"+EnvOverride+" 经 PATH）")
			if p, err := look(s.Env); err == nil {
				return p, ""
			}
		}
	}
	if s.Dir != "" {
		candidate := filepath.Join(s.Dir, BinaryName)
		tried = append(tried, candidate)
		if exists(candidate) {
			return candidate, ""
		}
	}
	tried = append(tried, BinaryName+"（PATH）")
	if p, err := look(BinaryName); err == nil {
		return p, ""
	}
	return "", "未找到 cliairplay，已尝试：" + strings.Join(tried, "、")
}

// cleanOutput drops NULs a stray build may print, so a detail string is safe to store in a
// database column and show in a console.
func cleanOutput(s string) string { return strings.ToValidUTF8(s, "") }

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i > 0 {
		s = s[:i]
	}
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

// VersionAtLeast compares dotted numeric versions, highest component first.
//
// Missing components count as zero and non-numeric suffixes stop the comparison, so "0.5.24",
// "0.5.24-rc1" and "v0.5.24+build7" all satisfy a 0.5.24 requirement. Pre-release ordering is
// deliberately not modelled: this comparison guards a floor, not an upgrade policy, and reading
// "0.5.24-rc1" as older than "0.5.24" would refuse a binary that has the features.
func VersionAtLeast(version, min string) bool {
	a, b := versionFields(version), versionFields(min)
	for i := 0; i < len(a) || i < len(b); i++ {
		var x, y int
		if i < len(a) {
			x = a[i]
		}
		if i < len(b) {
			y = b[i]
		}
		if x != y {
			return x > y
		}
	}
	return true
}

func versionFields(v string) []int {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	out := []int{}
	for _, part := range strings.Split(v, ".") {
		digits := part
		for i, r := range part {
			if r < '0' || r > '9' {
				digits = part[:i]
				break
			}
		}
		n, err := strconv.Atoi(digits)
		if err != nil {
			break
		}
		out = append(out, n)
		if len(out) == 4 {
			break
		}
	}
	return out
}

// Pairing modes. Both run the sidecar in a mode that produces a credential rather than audio,
// and both need a human at the speaker, so they run as jobs the console polls.
const (
	// PairHomeKit runs the AirPlay 2 PIN pairing: the receiver shows a PIN, the credential
	// printed on stdout becomes the --auth argument of every later session.
	PairHomeKit = "pair-setup"
	// PairLegacy runs the RAOP pairing a legacy Apple TV needs, producing --secret.
	PairLegacy = "pair"
)

// PairTimeout is how long a pairing job may wait. A PIN has to be read at the speaker and typed
// in, so this is a human budget, not a network one; past it the process is killed and the job
// reports the output it collected, which is how a receiver that never showed a PIN gets explained.
const PairTimeout = 180 * time.Second

// maxPairLines bounds what a job keeps for the console. cliairplay with default verbosity is
// quiet; the cap only matters for a binary that spams, and a truncated tail is still readable
// because the oldest lines go first.
const maxPairLines = 400

var (
	credentialPattern = regexp.MustCompile(`(?i)credentials?\s*[:=]\s*([0-9a-fA-F]{64,512})`)
	secretPattern     = regexp.MustCompile(`(?i)secret\s*[:=]\s*([0-9a-fA-F]{16,512})`)
	secretPatterns    = []*regexp.Regexp{credentialPattern, secretPattern}
	// bareHexPattern is the belt to the two labels' braces: a sidecar release that prints the
	// credential without the word "credentials" still cannot reach a client, because nothing that long
	// and that hex-shaped is ever the line an operator needs in order to fix a failed pairing.
	bareHexPattern = regexp.MustCompile(`[0-9a-fA-F]{64,512}`)
)

// secretMask replaces the bytes of a credential inside a log line. The words around it stay, because
// "the receiver printed a credential" is the part an operator can act on; the value never is.
const secretMask = "[已省略]"

// redactSecret masks every credential in one sidecar line. Pairing prints its result on stdout, and
// that same line is kept for the console's job log and written to the debug log, so masking happens
// once at the point of capture rather than in each reader: a secret that never enters the job cannot
// leak through the next endpoint, the next log line, or the next crash dump.
func redactSecret(line string) string {
	for _, re := range secretPatterns {
		line = re.ReplaceAllStringFunc(line, func(match string) string {
			loc := re.FindStringSubmatchIndex(match)
			if loc == nil {
				return secretMask
			}
			return match[:loc[2]] + secretMask + match[loc[3]:]
		})
	}
	return bareHexPattern.ReplaceAllString(line, secretMask)
}

// PairJob is one pairing attempt, kept so the console can poll it and show the sidecar's own
// words when it fails.
type PairJob struct {
	// Speaker is the device id this job pairs with.
	Speaker string
	// Mode is PairHomeKit or PairLegacy.
	Mode string
	// Kind names what the job produced: "auth" for the AirPlay 2 credential, "secret" for the
	// legacy one, empty until it does.
	Kind string
	// State is running, done or failed.
	State string

	mu      sync.Mutex
	lines   []string
	detail  string
	started time.Time
	done    chan struct{}
	stdin   io.WriteCloser
	cancel  context.CancelFunc
}

// done states.
const (
	JobRunning = "running"
	JobDone    = "done"
	JobFailed  = "failed"
)

// Snapshot is what the console may see: progress without the credential, which never leaves the
// server. An operator watching a pairing does not need the secret, and a response body is the
// wrong place for one. The lines are already masked when they were captured, so a reader of a job
// never has to remember to filter them.
type Snapshot struct {
	Speaker string   `json:"speaker"`
	Mode    string   `json:"mode"`
	State   string   `json:"state"`
	Kind    string   `json:"kind,omitempty"`
	Lines   []string `json:"lines,omitempty"`
	Detail  string   `json:"detail,omitempty"`
	Seconds int64    `json:"seconds"`
}

// View renders the job for a client.
func (j *PairJob) View() Snapshot {
	j.mu.Lock()
	defer j.mu.Unlock()
	out := Snapshot{Speaker: j.Speaker, Mode: j.Mode, State: j.State, Kind: j.Kind,
		Lines: append([]string(nil), j.lines...), Detail: j.detail,
		Seconds: int64(time.Since(j.started).Seconds())}
	if out.State == JobRunning {
		// The prompt is the actionable line, so it is what the console shows next to the input
		// box. Nothing else in the log tells the operator what the receiver is asking for.
		for i := len(out.Lines) - 1; i >= 0; i-- {
			if strings.Contains(strings.ToLower(out.Lines[i]), "pin") {
				out.Detail = out.Lines[i]
				break
			}
		}
	}
	return out
}

// Send writes one line to the sidecar's standard input, which is how a typed PIN reaches it.
func (j *PairJob) Send(line string) error {
	j.mu.Lock()
	stdin, state := j.stdin, j.State
	j.mu.Unlock()
	if state != JobRunning || stdin == nil {
		return errors.New("airplay: 配对任务已结束")
	}
	line = strings.ReplaceAll(strings.ReplaceAll(line, "\r", ""), "\n", "")
	if _, err := io.WriteString(stdin, line+"\n"); err != nil {
		return fmt.Errorf("airplay: 写入配对输入失败：%w", err)
	}
	return nil
}

// Running reports whether a sidecar is still waiting for this job's input, which is the only state a
// typed PIN can reach. A finished job stays readable for a while so the console can show what happened;
// it is not a pairing that can still be answered.
func (j *PairJob) Running() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.State == JobRunning
}

// Cancel stops a job the operator walked away from.
func (j *PairJob) Cancel() {
	j.mu.Lock()
	cancel := j.cancel
	j.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// Wait blocks until the job leaves the running state. Tests use it; the console polls.
func (j *PairJob) Wait(ctx context.Context) error {
	select {
	case <-j.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Pairer runs pairing jobs, one per speaker.
type Pairer struct {
	sidecar *Sidecar
	// identity supplies the DACP id, which is part of the pairing: credentials are derived from
	// it, so a later session must use the same one.
	identity func() Identity

	mu   sync.Mutex
	jobs map[string]*PairJob
	// save persists a produced credential. It is a callback rather than an import: this package
	// must not reach the device registry, and a pairing that cannot be stored is worthless.
	save func(id, kind, credential string) error
	// now is the seam for expiring finished jobs.
	now func() time.Time
	// pairTimeout is overridable so a test does not inherit the human budget.
	pairTimeout time.Duration
}

// NewPairer builds the runner over a sidecar locator and the server's LAN identity.
func NewPairer(sidecar *Sidecar, identity func() Identity) *Pairer {
	return &Pairer{sidecar: sidecar, identity: identity, jobs: map[string]*PairJob{},
		now: time.Now, pairTimeout: PairTimeout}
}

// Start launches a pairing job. A second call while one is running returns the running job:
// pairing twice would put two prompts on the receiver, and the operator would be left deciding
// which one to answer.
func (p *Pairer) Start(ctx context.Context, sp Speaker, mode string) (*PairJob, error) {
	if p == nil || p.sidecar == nil {
		return nil, ErrSidecarUnavailable
	}
	if sp.ID == "" || sp.Address == "" {
		return nil, ErrNotFound
	}
	switch mode {
	case PairHomeKit, PairLegacy:
	default:
		return nil, fmt.Errorf("airplay: 未知配对模式 %q", mode)
	}
	bin, err := p.sidecar.Path(ctx)
	if err != nil {
		return nil, err
	}
	timeout := p.pairTimeout
	if timeout <= 0 {
		timeout = PairTimeout
	}
	p.mu.Lock()
	if p.jobs == nil {
		p.jobs = map[string]*PairJob{}
	}
	if running := p.jobs[sp.ID]; running != nil && running.State == JobRunning {
		// Pairing twice would put two prompts on the receiver, and leave the operator deciding
		// which one to answer. A finished job is deliberately not returned: retrying after a
		// failure must start a real attempt, not report the old one forever.
		p.mu.Unlock()
		return running, nil
	}
	id := Identity{}
	if p.identity != nil {
		id = p.identity()
	}
	args := append([]string{"--" + mode}, pairingArgs(sp, id, mode)...)
	args = append(args, sp.Address)
	job := &PairJob{Speaker: sp.ID, Mode: mode, State: JobRunning,
		started: p.clock(), done: make(chan struct{})}
	p.jobs[sp.ID] = job
	p.mu.Unlock()

	runCtx, cancel := context.WithTimeout(context.Background(), timeout)
	job.mu.Lock()
	job.cancel = cancel
	job.mu.Unlock()
	go p.run(runCtx, cancel, bin, args, job, timeout)
	return job, nil
}

// pairingArgs is the command line a pairing mode takes: the identity the credential will be
// derived from, and nothing about audio.
func pairingArgs(sp Speaker, id Identity, mode string) []string {
	args := []string{"--port", strconv.Itoa(sp.Port)}
	if id.DACP != "" {
		args = append(args, "--dacp", id.DACP)
	}
	if name := cleanText(id.ClientName, 64); name != "" {
		args = append(args, "--client-name", name)
	}
	if mode == PairHomeKit && sp.AirPlay2 && len(sp.Text) > 0 {
		// A receiver that advertises its features on _airplay._tcp can be read without a
		// second browse; handing the TXT through keeps pairing and streaming consistent.
		for _, pair := range sp.Text {
			args = append(args, "--txt", pair)
		}
	}
	return args
}

func (p *Pairer) run(ctx context.Context, cancel context.CancelFunc, bin string, args []string, job *PairJob, timeout time.Duration) {
	defer cancel()
	defer close(job.done)
	cmd := exec.CommandContext(ctx, bin, args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		p.finish(job, JobFailed, "", err.Error())
		return
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		p.finish(job, JobFailed, "", err.Error())
		return
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		p.finish(job, JobFailed, "", fmt.Sprintf("无法启动 %s：%v", BinaryName, err))
		return
	}
	job.mu.Lock()
	job.stdin = stdin
	job.mu.Unlock()

	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 0, 4096), 64*1024)
	credential := ""
	kind := ""
	for scanner.Scan() {
		raw := cleanText(scanner.Text(), 500)
		if raw == "" {
			continue
		}
		// The credential is read from the line as printed and masked before anything else sees it,
		// so the job and the log carry the event without the material.
		line := redactSecret(raw)
		job.mu.Lock()
		job.lines = append(job.lines, line)
		if len(job.lines) > maxPairLines {
			job.lines = job.lines[len(job.lines)-maxPairLines:]
		}
		job.mu.Unlock()
		slog.Debug("airplay pairing", "speaker", job.Speaker, "line", line)
		if credential == "" {
			if m := credentialPattern.FindStringSubmatch(raw); len(m) == 2 {
				credential, kind = strings.ToLower(m[1]), CredentialAuth
			} else if m := secretPattern.FindStringSubmatch(raw); len(m) == 2 {
				credential, kind = strings.ToLower(m[1]), CredentialSecret
			}
		}
	}
	waitErr := cmd.Wait()
	// A reader that hit the context deadline reports an error here; the credential may still
	// have arrived before it, and a pairing that produced one succeeded regardless of how the
	// process was finally reaped.
	if credential != "" {
		p.finish(job, JobDone, kind, "已获取凭据")
		p.storeCredential(job.Speaker, kind, credential)
		return
	}
	detail := "配对未完成"
	if waitErr != nil {
		detail = "配对失败：" + waitErr.Error()
	}
	if ctx.Err() == context.DeadlineExceeded {
		detail = fmt.Sprintf("配对超时（%d 秒内未获得凭据）", int(timeout.Seconds()))
	}
	p.finish(job, JobFailed, "", detail)
}

// storeCredential hands the result to the server's persistence. The pairer must not import the
// registry, so the callback is installed by the wiring layer; without one the credential is only
// reported through the job, which is right for a test and useless for an operator.
func (p *Pairer) storeCredential(id, kind, credential string) {
	p.mu.Lock()
	save := p.save
	p.mu.Unlock()
	if save == nil {
		slog.Warn("airplay pairing produced no store", "speaker", id)
		return
	}
	if err := save(id, kind, credential); err != nil {
		slog.Warn("airplay store credential", "speaker", id, "err", err)
		p.mu.Lock()
		job := p.jobs[id]
		p.mu.Unlock()
		if job != nil {
			job.mu.Lock()
			// The credential was real and is lost: saying only "failed" would send the operator
			// to pair again for a problem that is on this server's disk, not on the speaker.
			job.detail = "已获取凭据但无法保存：" + err.Error()
			job.mu.Unlock()
		}
		return
	}
	p.mu.Lock()
	job := p.jobs[id]
	p.mu.Unlock()
	if job != nil {
		job.mu.Lock()
		job.detail = "凭据已保存"
		job.mu.Unlock()
	}
}

// SetCredentialStore installs the persistence callback.
func (p *Pairer) SetCredentialStore(save func(id, kind, credential string) error) {
	p.mu.Lock()
	p.save = save
	p.mu.Unlock()
}

func (p *Pairer) finish(job *PairJob, state, kind, detail string) {
	job.mu.Lock()
	job.State = state
	job.Kind = kind
	if detail != "" {
		job.detail = detail
	}
	if job.stdin != nil {
		_ = job.stdin.Close()
		job.stdin = nil
	}
	job.mu.Unlock()
}

// clock is the pairer's notion of now, injectable for the retention window.
func (p *Pairer) clock() time.Time {
	if p.now != nil {
		return p.now()
	}
	return time.Now()
}

// Get returns a job the console is still entitled to see.
func (p *Pairer) Get(id string) (*PairJob, bool) {
	p.prune(p.clock())
	p.mu.Lock()
	job, ok := p.jobs[id]
	p.mu.Unlock()
	return job, ok
}

// Keep finished jobs long enough for a client that polled at the wrong moment, and no longer:
// pairing output can name a device the operator has since dismissed.
const pairJobRetention = 10 * time.Minute

// prune drops finished jobs older than the retention window.
func (p *Pairer) prune(now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for id, job := range p.jobs {
		job.mu.Lock()
		state, started := job.State, job.started
		job.mu.Unlock()
		if state != JobRunning && now.Sub(started) > pairJobRetention {
			delete(p.jobs, id)
		}
	}
}

// Forget drops a speaker's job record, used when the device itself is removed.
func (p *Pairer) Forget(id string) {
	p.mu.Lock()
	job, ok := p.jobs[id]
	delete(p.jobs, id)
	p.mu.Unlock()
	if ok {
		job.Cancel()
	}
}
