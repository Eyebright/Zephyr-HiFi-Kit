package executor

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type pkgFakeRunner struct{ calls [][]string }

func (r *pkgFakeRunner) Run(_ context.Context, name string, args ...string) (string, error) {
	r.calls = append(r.calls, append([]string{name}, args...))
	return "", nil
}

func TestDpkgPackagesMissingDpkg(t *testing.T) {
	run := &pkgFakeRunner{}
	p := DpkgPackages{
		Run:      run,
		LookPath: func(string) (string, error) { return "", errors.New("not found") },
	}
	if err := p.Install(context.Background(), "/tmp/app.deb", []string{"dep"}); err == nil || !strings.Contains(err.Error(), "dpkg") {
		t.Fatalf("missing dpkg error=%v", err)
	}
	if err := p.InstallDeps(context.Background(), nil); err != nil {
		t.Fatalf("empty deps should be a no-op: %v", err)
	}
	if err := p.InstallDeps(context.Background(), []string{"dep"}); err == nil || !strings.Contains(err.Error(), "apt-get") {
		t.Fatalf("missing apt-get error=%v", err)
	}
	if err := p.Remove(context.Background(), "app"); err == nil || !strings.Contains(err.Error(), "apt-get") {
		t.Fatalf("missing apt-get remove error=%v", err)
	}
	if len(run.calls) != 0 {
		t.Fatalf("runner called without package managers: %v", run.calls)
	}
}

func TestDpkgPackagesMissingAptGet(t *testing.T) {
	run := &pkgFakeRunner{}
	p := DpkgPackages{
		Run: run,
		LookPath: func(name string) (string, error) {
			if name == "dpkg" {
				return "/usr/bin/dpkg", nil
			}
			return "", errors.New("not found")
		},
	}
	if err := p.InstallDeps(context.Background(), []string{"dep"}); err == nil || !strings.Contains(err.Error(), "apt-get") {
		t.Fatalf("missing apt-get error=%v", err)
	}
	if err := p.Remove(context.Background(), "app"); err == nil || !strings.Contains(err.Error(), "apt-get") {
		t.Fatalf("missing apt-get remove error=%v", err)
	}
	if len(run.calls) != 0 {
		t.Fatalf("runner called without apt-get: %v", run.calls)
	}
}
