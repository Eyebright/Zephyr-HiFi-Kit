package airplay

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hifihub/server/internal/localaudio"
)

// readPipe drains what a job wrote and stops, so a test asserts on the bytes the sidecar would
// have received rather than on the call that produced them.
func readPipe(r *io.PipeReader, window time.Duration) string {
	done := make(chan string, 1)
	go func() {
		raw, _ := io.ReadAll(r)
		done <- string(raw)
	}()
	select {
	case got := <-done:
		return got
	case <-time.After(window):
		// Closing is what ends the read: an open pipe means the sidecar was handed exactly one
		// line and is still waiting for the next, which is the point.
		_ = r.Close()
		return <-done
	}
}

// The search order and the version floor are the two places this release decides that a binary
// may be trusted, so they are tested against seams rather than against a machine that happens to
// have cliairplay installed.

func TestVersionAtLeast(t *testing.T) {
	for _, tc := range []struct {
		version, min string
		want         bool
	}{
		{"0.5.24", "0.5.24", true},
		{"0.5.25", "0.5.24", true},
		{"0.6", "0.5.24", true},
		{"1.0.0", "0.5.24", true},
		{"0.5.23", "0.5.24", false},
		{"0.5", "0.5.24", false},
		{"0.5.24.1", "0.5.24", true},
		// A release candidate of the required version has the features this package needs, and
		// refusing it would be a worse answer than accepting it.
		{"0.5.24-rc1", "0.5.24", true},
		{"v0.5.24+build7", "0.5.24", true},
		{"", "0.5.24", false},
		{"garbage", "0.5.24", false},
	} {
		if got := VersionAtLeast(tc.version, tc.min); got != tc.want {
			t.Errorf("VersionAtLeast(%q, %q) = %v, want %v", tc.version, tc.min, got, tc.want)
		}
	}
}

// stubSidecar wires the three seams find() and probeNow() use, recording what was asked.
func stubSidecar(env, dir string, files map[string]bool, onPath map[string]string, check func(string) (string, error)) *Sidecar {
	s := NewSidecar(env, dir)
	s.exists = func(path string) bool { return files[path] }
	s.look = func(name string) (string, error) {
		if p, ok := onPath[name]; ok {
			return p, nil
		}
		return "", errors.New("not found")
	}
	s.runCheck = func(context.Context, string) (string, error) {
		if check == nil {
			return "", nil
		}
		return check("")
	}
	return s
}

func TestSidecarSearchOrder(t *testing.T) {
	envPath := filepath.Join("opt", "hifihub", "cliairplay")
	bundled := filepath.Join("srv", BinaryName)
	fromPATH := "/usr/bin/cliairplay"

	t.Run("environment path wins", func(t *testing.T) {
		s := stubSidecar(envPath, "srv", map[string]bool{envPath: true, bundled: true}, map[string]string{BinaryName: fromPATH}, nil)
		path, why := s.find()
		if path != envPath || why != "" {
			t.Fatalf("path = %q (%s)", path, why)
		}
	})
	t.Run("environment name goes through PATH", func(t *testing.T) {
		s := stubSidecar("cliairplay-custom", "srv", nil, map[string]string{"cliairplay-custom": "/usr/local/bin/cliairplay-custom"}, nil)
		path, why := s.find()
		if path != "/usr/local/bin/cliairplay-custom" || why != "" {
			t.Fatalf("path = %q (%s)", path, why)
		}
	})
	t.Run("bundled beside the binary beats PATH", func(t *testing.T) {
		s := stubSidecar("", "srv", map[string]bool{bundled: true}, map[string]string{BinaryName: fromPATH}, nil)
		path, why := s.find()
		if path != bundled || why != "" {
			t.Fatalf("path = %q (%s)", path, why)
		}
	})
	t.Run("PATH is the last resort", func(t *testing.T) {
		s := stubSidecar("", "srv", nil, map[string]string{BinaryName: fromPATH}, nil)
		path, why := s.find()
		if path != fromPATH || why != "" {
			t.Fatalf("path = %q (%s)", path, why)
		}
	})
	t.Run("nothing found names what was tried", func(t *testing.T) {
		s := stubSidecar(envPath, "srv", nil, nil, nil)
		path, why := s.find()
		if path != "" {
			t.Fatalf("path = %q with nothing installed", path)
		}
		for _, want := range []string{envPath, bundled, BinaryName, EnvOverride} {
			if !strings.Contains(why, want) {
				t.Errorf("reason %q does not name %q", why, want)
			}
		}
	})
	t.Run("a directory that exists as a file only counts", func(t *testing.T) {
		// exists is regularFile in production, so a directory named cliairplay must not be
		// treated as a binary. The stub stands in for the stat, and the assertion is that the
		// search keeps going to PATH when the file check says no.
		s := stubSidecar("", "srv", map[string]bool{bundled: false}, map[string]string{BinaryName: fromPATH}, nil)
		if path, _ := s.find(); path != fromPATH {
			t.Fatalf("path = %q", path)
		}
		if real := regularFile(t.TempDir()); real {
			t.Fatal("regularFile accepted a directory")
		}
	})
}

func TestSidecarProbeReasons(t *testing.T) {
	ctx := context.Background()
	bin := "/usr/bin/cliairplay"
	found := map[string]bool{bin: true}

	t.Run("check failure is unusable", func(t *testing.T) {
		s := stubSidecar(bin, "", found, nil, func(string) (string, error) {
			return "cliairplay: fatal: no ALSA\n", errors.New("exit status 1")
		})
		p := s.probeNow(ctx)
		if p.Reason != ReasonUnusable || p.Path != bin {
			t.Fatalf("probe = %+v", p)
		}
		if !strings.Contains(p.Detail, "no ALSA") {
			t.Fatalf("detail lost the binary's own words: %q", p.Detail)
		}
	})
	t.Run("unreadable output proves nothing", func(t *testing.T) {
		s := stubSidecar(bin, "", found, nil, func(string) (string, error) { return "usage: cliairplay [options]", nil })
		p := s.probeNow(ctx)
		if p.Reason != ReasonUnusable || !strings.Contains(p.Detail, "usage") {
			t.Fatalf("probe = %+v", p)
		}
	})
	t.Run("old binary says which version", func(t *testing.T) {
		s := stubSidecar(bin, "", found, nil, func(string) (string, error) { return "cliairplay v0.4.9 check ok\n", nil })
		p := s.probeNow(ctx)
		if p.Reason != ReasonTooOld || p.Version != "0.4.9" {
			t.Fatalf("probe = %+v", p)
		}
		if p.Usable() {
			t.Fatal("an old binary is not usable")
		}
	})
	t.Run("missing binary says so", func(t *testing.T) {
		s := stubSidecar("/nowhere/cliairplay", "", nil, nil, nil)
		p := s.probeNow(ctx)
		if p.Reason != ReasonNotFound || p.Path != "" {
			t.Fatalf("probe = %+v", p)
		}
	})
	t.Run("good binary is usable with no reason", func(t *testing.T) {
		s := stubSidecar(bin, "", found, nil, func(string) (string, error) {
			return "cliairplay v0.5.30\nbuild: linux-amd64\n", nil
		})
		p := s.probeNow(ctx)
		if !p.Usable() || p.Version != "0.5.30" || p.Reason != "" {
			t.Fatalf("probe = %+v", p)
		}
	})
	t.Run("no check function never guesses", func(t *testing.T) {
		s := NewSidecar(bin, "")
		s.exists = func(string) bool { return true }
		s.runCheck = nil
		if p := s.probeNow(ctx); p.Reason != ReasonUnusable {
			t.Fatalf("probe = %+v", p)
		}
	})
}

func TestSidecarResolveAndCaching(t *testing.T) {
	if !localaudio.RemoteSupported {
		// On a platform with no remote sink the answer is the platform reason, and it must come
		// without touching the filesystem at all.
		s := NewSidecar("", t.TempDir())
		p := s.Resolve(context.Background())
		if p.Reason != ReasonPlatform || p.Usable() || p.Path != "" {
			t.Fatalf("probe = %+v", p)
		}
		if !strings.Contains(p.Detail, "Linux") {
			t.Fatalf("detail does not name the supported platform: %q", p.Detail)
		}
		return
	}
	probes := 0
	s := stubSidecar("/usr/bin/cliairplay", "", map[string]bool{"/usr/bin/cliairplay": true}, nil, func(string) (string, error) {
		probes++
		return "cliairplay v0.5.24\n", nil
	})
	ctx := context.Background()
	if p := s.Resolve(ctx); !p.Usable() {
		t.Fatalf("probe = %+v", p)
	}
	for i := 0; i < 3; i++ {
		s.Resolve(ctx)
	}
	if probes != 1 {
		t.Fatalf("a working binary was re-probed %d times", probes)
	}
	s.Invalidate()
	s.Resolve(ctx)
	if probes != 2 {
		t.Fatalf("Invalidate did not force a re-probe: %d", probes)
	}
}

func TestSidecarPathCarriesTheReason(t *testing.T) {
	if !localaudio.RemoteSupported {
		t.Skip("a platform with no remote sink answers with the platform reason, not a search failure")
	}
	s := stubSidecar("/nowhere/cliairplay", "", nil, nil, nil)
	_, err := s.Path(context.Background())
	if !errors.Is(err, ErrSidecarUnavailable) {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(err.Error(), "未找到") {
		t.Fatalf("err text lost what was tried: %v", err)
	}
}

func TestPairingArgs(t *testing.T) {
	id := Identity{DACP: "0123456789abcdef", ClientName: "Zephyr\nHiFi"}
	sp := drivableSpeaker()
	homeKit := strings.Join(pairingArgs(sp, id, PairHomeKit), " ")
	if !strings.Contains(homeKit, "--port 7000") || !strings.Contains(homeKit, "--dacp 0123456789abcdef") {
		t.Fatalf("args = %q", homeKit)
	}
	// A newline in a client name would inject a second control line into the pairing.
	if !strings.Contains(homeKit, "--client-name ZephyrHiFi") || strings.Contains(homeKit, "Zephyr\n") {
		t.Fatalf("client name was not cleaned: %q", homeKit)
	}
	for _, pair := range sp.Text {
		if !strings.Contains(homeKit, "--txt "+pair) {
			t.Errorf("feature record %q never reached the sidecar: %q", pair, homeKit)
		}
	}
	// A legacy receiver has no AirPlay 2 record to read, and passing an empty --txt list is how a
	// pairing mode starts guessing about a device it cannot see.
	legacy := strings.Join(pairingArgs(Speaker{ID: "x", Port: 7000, Text: sp.Text}, id, PairLegacy), " ")
	if strings.Contains(legacy, "--txt") {
		t.Fatalf("legacy pairing sent feature records: %q", legacy)
	}
	if empty := strings.Join(pairingArgs(Speaker{ID: "x"}, Identity{}, PairHomeKit), " "); strings.Contains(empty, "--dacp") || strings.Contains(empty, "--client-name") {
		t.Fatalf("absent identity produced flags: %q", empty)
	}
}

func TestPairJobViewAndSend(t *testing.T) {
	job := &PairJob{Speaker: "airplay:00:11:32:0a:1b:2c", Mode: PairHomeKit, State: JobRunning,
		started: time.Now().Add(-9 * time.Second), done: make(chan struct{}),
		lines: []string{"cliairplay v0.5.24", "Enter PIN on the receiver: ", "waiting"}}
	// The prompt is the actionable line: an operator staring at a modal needs to know the
	// receiver is showing a code, not that some log line mentioned a PIN.
	snap := job.View()
	if !strings.Contains(snap.Detail, "PIN") {
		t.Fatalf("detail = %q", snap.Detail)
	}
	if snap.Seconds < 9 {
		t.Fatalf("seconds = %d", snap.Seconds)
	}
	// A finished job takes no input, and a line with a newline in it would be two commands.
	if err := job.Send(" 39\n42 "); err == nil {
		t.Fatal("Send accepted input on a running job with no stdin")
	}
	r, w := io.Pipe()
	job.stdin = w
	// The reader has to be in place before the write: a pipe hands bytes over on the read, and a
	// Send that nobody is waiting on is the deadlock, not the finding.
	reads := make(chan string, 1)
	go func() { reads <- readPipe(r, 50*time.Millisecond) }()
	if err := job.Send("39\r\n42\n"); err != nil {
		t.Fatal(err)
	}
	got := <-reads
	if got != "3942\n" {
		t.Fatalf("sidecar received %q, want one newline-free line", got)
	}
	_ = w.Close()
	fin := &PairJob{State: JobDone, started: time.Now()}
	if err := fin.Send("1234"); err == nil {
		t.Fatal("a finished job accepted input")
	}
}

func TestPairerPrunesFinishedJobs(t *testing.T) {
	base := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	now := base
	p := NewPairer(NewSidecar("", ""), func() Identity { return Identity{} })
	p.now = func() time.Time { return now }
	p.jobs = map[string]*PairJob{
		"fresh":   {Speaker: "fresh", State: JobDone, started: base.Add(-time.Minute), done: make(chan struct{})},
		"stale":   {Speaker: "stale", State: JobFailed, started: base.Add(-pairJobRetention - time.Minute), done: make(chan struct{})},
		"running": {Speaker: "running", State: JobRunning, started: base.Add(-time.Hour), done: make(chan struct{})},
	}
	if _, ok := p.Get("stale"); ok {
		t.Fatal("a job past the retention window was still listed")
	}
	if _, ok := p.Get("fresh"); !ok {
		t.Fatal("a recently finished job vanished, and a client that polled late lost its answer")
	}
	if _, ok := p.Get("running"); !ok {
		t.Fatal("prune removed a running job")
	}
	// Forgetting is what a device removal calls, and the process has to go with the record.
	var cancelled bool
	run := &PairJob{Speaker: "running", State: JobRunning, started: now, done: make(chan struct{}),
		cancel: func() { cancelled = true }}
	p.mu.Lock()
	p.jobs["running"] = run
	p.mu.Unlock()
	p.Forget("running")
	if !cancelled {
		t.Fatal("Forget dropped the record without stopping the pairing process")
	}
	if _, ok := p.Get("running"); ok {
		t.Fatal("Forget left the job behind")
	}
}

func TestPairerRefusesWithoutABinary(t *testing.T) {
	p := NewPairer(NewSidecar("/nowhere/cliairplay", ""), func() Identity { return Identity{} })
	if _, err := p.Start(context.Background(), drivableSpeaker(), PairHomeKit); !errors.Is(err, ErrSidecarUnavailable) {
		t.Fatalf("err = %v", err)
	}
	// A bad speaker id must not be reported as a missing binary.
	if _, err := p.Start(context.Background(), Speaker{}, PairHomeKit); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
	if _, err := p.Start(context.Background(), drivableSpeaker(), "pair-please"); err == nil ||
		!strings.Contains(err.Error(), "pair-please") {
		t.Fatalf("unknown mode err = %v", err)
	}
}

// fakeSidecar writes an executable that answers --check with the pinned version and then runs the
// body, which is how one test covers Start, the credential patterns, and persistence together.
func fakeSidecar(t *testing.T, body string) *Sidecar {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, BinaryName)
	script := "#!/bin/sh\nif [ \"$1\" = \"--check\" ]; then echo \"cliairplay v" + MinVersion + " check\"; exit 0; fi\n" + body + "\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return NewSidecar("", dir)
}

func TestPairerStoresTheCredentialItReads(t *testing.T) {
	if !localaudio.RemoteSupported {
		t.Skip("the pairing runner execs a POSIX script, and this platform refuses AirPlay anyway")
	}
	for _, tc := range []struct{ name, printed, kind string }{
		{"airplay2", "echo 'Credentials: " + strings.Repeat("ab", 40) + "'", CredentialAuth},
		{"legacy", "echo 'secret: " + strings.Repeat("cd", 20) + "'", CredentialSecret},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := NewPairer(fakeSidecar(t, tc.printed), testIdentity)
			saved := make(chan string, 1)
			p.SetCredentialStore(func(id, kind, credential string) error {
				saved <- id + "|" + kind + "|" + credential
				return nil
			})
			p.pairTimeout = 10 * time.Second
			job, err := p.Start(context.Background(), drivableSpeaker(), PairHomeKit)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			if err := job.Wait(ctx); err != nil {
				t.Fatalf("job never finished: %v (lines %v)", err, job.View().Lines)
			}
			snap := job.View()
			if snap.State != JobDone || snap.Kind != tc.kind {
				t.Fatalf("snapshot = %+v", snap)
			}
			select {
			case got := <-saved:
				if !strings.HasPrefix(got, "airplay:00:11:32:0a:1b:2c|"+tc.kind+"|") {
					t.Fatalf("stored %q", got)
				}
			case <-time.After(time.Second):
				t.Fatal("a produced credential was never handed to the store")
			}
		})
	}
}

// TestRedactSecret covers the two spellings a credential reaches stdout in, and the case the labels
// do not: a long hex run printed without the word "credential" next to it is still a secret.
func TestRedactSecret(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"Credentials: " + strings.Repeat("AB", 40), "Credentials: " + secretMask},
		{"secret: " + strings.Repeat("cd", 20), "secret: " + secretMask},
		{"saved auth " + strings.Repeat("ef", 40) + " ok", "saved auth " + secretMask + " ok"},
		{"Enter PIN: ", "Enter PIN: "},
		{"raop: c8:0d:12:34:56:78 port 7000", "raop: c8:0d:12:34:56:78 port 7000"},
	} {
		if got := redactSecret(tc.in); got != tc.want {
			t.Errorf("redactSecret(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	if got := redactSecret("one " + strings.Repeat("11", 40) + " two " + strings.Repeat("22", 40)); strings.Contains(got, strings.Repeat("11", 40)) || strings.Contains(got, strings.Repeat("22", 40)) {
		t.Errorf("only the first run on a line was masked: %q", got)
	}
}

// TestPairJobLinesNeverCarryTheCredential is the sealing rule at its source: the line that produced a
// stored credential is the same line the console polls, so it has to arrive masked.
func TestPairJobLinesNeverCarryTheCredential(t *testing.T) {
	if !localaudio.RemoteSupported {
		t.Skip("pairing needs a runnable sidecar, and this platform has none")
	}
	blob := strings.Repeat("9f", 48)
	p := NewPairer(fakeSidecar(t, "echo 'Enter PIN: '; echo 'Credentials: "+blob+"'"), testIdentity)
	p.SetCredentialStore(func(string, string, string) error { return nil })
	p.pairTimeout = 10 * time.Second
	job, err := p.Start(context.Background(), drivableSpeaker(), PairHomeKit)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if err := job.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	snap := job.View()
	if snap.State != JobDone {
		t.Fatalf("snapshot = %+v", snap)
	}
	for _, line := range append(snap.Lines, snap.Detail) {
		if strings.Contains(line, blob) || strings.Contains(line, strings.ToUpper(blob)) {
			t.Fatalf("job output carried the credential: %q", line)
		}
	}
	if !strings.Contains(strings.Join(snap.Lines, "\n"), secretMask) {
		t.Fatalf("the credential line disappeared instead of being masked: %v", snap.Lines)
	}
}

func TestPairerReportsAStoreThatRefused(t *testing.T) {
	if !localaudio.RemoteSupported {
		t.Skip("pairing needs a runnable sidecar, and this platform has none")
	}
	p := NewPairer(fakeSidecar(t, "echo 'credential: "+strings.Repeat("ef", 32)+"'"), testIdentity)
	p.SetCredentialStore(func(string, string, string) error { return errors.New("disk full") })
	p.pairTimeout = 10 * time.Second
	job, err := p.Start(context.Background(), drivableSpeaker(), PairHomeKit)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if err := job.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	// The credential was real and is lost: "failed" alone would send the operator back to the
	// speaker for a problem that is on this server's disk.
	if detail := job.View().Detail; !strings.Contains(detail, "无法保存") {
		t.Fatalf("detail = %q", detail)
	}
}

func TestPairerFailsALineThatNeverProducedACredential(t *testing.T) {
	if !localaudio.RemoteSupported {
		t.Skip("pairing needs a runnable sidecar, and this platform has none")
	}
	p := NewPairer(fakeSidecar(t, "echo 'refused: receiver busy'; exit 1"), testIdentity)
	p.pairTimeout = 10 * time.Second
	job, err := p.Start(context.Background(), drivableSpeaker(), PairHomeKit)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if err := job.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	snap := job.View()
	if snap.State != JobFailed {
		t.Fatalf("snapshot = %+v", snap)
	}
	if !strings.Contains(snap.Detail, "配对失败") || !strings.Contains(strings.Join(snap.Lines, "\n"), "receiver busy") {
		t.Fatalf("the failure lost the sidecar's own words: %+v", snap)
	}
}
