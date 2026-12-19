package library

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeMountTable points the /proc/mounts seam at a canned table for one test.
func fakeMountTable(t *testing.T, lines ...string) {
	t.Helper()
	prev := procMountsPath
	dir := t.TempDir()
	p := filepath.Join(dir, "mounts")
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	procMountsPath = p
	t.Cleanup(func() { procMountsPath = prev })
}

// linuxSMB makes the SMB path logic deterministic on a Windows dev host: kernel
// mount points are the non-Windows model the tests exercise.
func linuxSMB(t *testing.T) {
	t.Helper()
	prev := onWindows
	onWindows = false
	t.Cleanup(func() { onWindows = prev })
}

func resolvedPath(t *testing.T, p string) string {
	t.Helper()
	real, err := filepath.EvalSymlinks(filepath.Clean(p))
	if err != nil {
		t.Fatal(err)
	}
	return real
}

// noMountCommands asserts the SMB backend never mounted or unmounted anything:
// read-only liveness probes (findmnt) during a scan are expected on the kernel
// mount model and are not state changes.
func noMountCommands(t *testing.T, calls []string, msg string) {
	t.Helper()
	for _, c := range calls {
		if strings.HasPrefix(c, "mount ") || strings.HasPrefix(c, "umount") {
			t.Fatalf("%s: %v", msg, calls)
		}
	}
}

func TestSMBSourceAdoptsSystemMount(t *testing.T) {
	run := &fakeRunner{}
	s, _ := newService(t, run, t.TempDir())
	linuxSMB(t)
	mp := t.TempDir()
	want := resolvedPath(t, mp)
	fakeMountTable(t, `//NAS/Music `+want+` cifs ro,vers=3.0 0 0`)

	m, err := s.AddMount(AddMountRequest{Kind: "smb", Host: "NAS", Share: "Music", Path: mp, Username: "reader", Password: "secret"})
	if err != nil || m.Kind != "smb" || m.Target != want || !m.External {
		t.Fatalf("system-mounted SMB source: %+v %v", m, err)
	}
	m, err = s.Mount(context.Background(), m.ID)
	if err != nil || m.Status != StatusMounted {
		t.Fatalf("adopt existing mount: %+v %v", m, err)
	}
	if len(run.calls) != 0 {
		t.Fatalf("system mount touched mount.cifs: %v", run.calls)
	}
	// The scanner reads the mount point like any folder: scan without SMB calls.
	if n, err := s.Scan(context.Background(), m.ID); err != nil || n != 0 {
		t.Fatalf("scan empty share: %d %v", n, err)
	}
	// Unmount is a status flip: the fstab/systemd mount stays where it is.
	m, err = s.Unmount(context.Background(), m.ID)
	if err != nil || m.Status != StatusUnmounted {
		t.Fatalf("unmount system mount: %+v %v", m, err)
	}
	noMountCommands(t, run.calls, "unmount released the system mount")
	// With the kernel entry gone, Mount reports the missing system mount instead
	// of attempting mount.cifs as an unprivileged user.
	fakeMountTable(t, `//elsewhere/other `+want+` cifs ro 0 0`)
	m, err = s.Mount(context.Background(), m.ID)
	if err != nil || m.Status != StatusError || !strings.Contains(m.Detail, "系统挂载点") {
		t.Fatalf("stale system mount: %+v %v", m, err)
	}
	noMountCommands(t, run.calls, "stale mount fell through to mount.cifs")
	// Editing the mount point of a system-mounted row moves the same share in
	// place: the submitted directory must again be a live kernel mount of it.
	alt := t.TempDir()
	altWant := resolvedPath(t, alt)
	fakeMountTable(t, `//NAS/Music `+altWant+` cifs ro 0 0`, `//elsewhere/other `+want+` cifs ro 0 0`)
	m, err = s.UpdateMount(m.ID, AddMountRequest{Kind: "smb", Host: "NAS", Share: "Music", Username: "reader", Password: "secret", Path: alt})
	if err != nil || m.Kind != "smb" || m.Target != altWant || m.Status != StatusMounted || !m.External {
		t.Fatalf("move system mount point: %+v %v", m, err)
	}
	// A directory that no longer carries this share's mount is refused.
	if _, err := s.UpdateMount(m.ID, AddMountRequest{Kind: "smb", Host: "NAS", Share: "Music", Username: "reader", Password: "secret", Path: want}); err == nil {
		t.Fatal("mount point edit accepted without a live system mount")
	}
	noMountCommands(t, run.calls, "mount point edit invoked the SMB backend")
	// Delete must not release the system mount either.
	if err := s.DeleteMount(context.Background(), m.ID); err != nil {
		t.Fatal(err)
	}
	noMountCommands(t, run.calls, "delete released the system mount")
}

func TestLocalToSMBConversionKeepsCatalog(t *testing.T) {
	run := &fakeRunner{}
	s, _ := newService(t, run, t.TempDir())
	linuxSMB(t)
	root := t.TempDir()
	file := filepath.Join(root, "song.wav")
	buildWAV(t, file)
	m, err := s.AddMount(AddMountRequest{Kind: "local", Path: root})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Mount(context.Background(), m.ID); err != nil {
		t.Fatal(err)
	}
	if n, err := s.Scan(context.Background(), m.ID); err != nil || n != 1 {
		t.Fatalf("scan: %d %v", n, err)
	}
	before, _ := s.ListTracks(m.ID)

	// The directory is in fact a system CIFS mount of this share: converting the
	// row relabels how it is reached and must not touch the index.
	want := resolvedPath(t, root)
	fakeMountTable(t, `//192.168.0.138/music `+want+` cifs ro,vers=3.0 0 0`)
	m, err = s.UpdateMount(m.ID, AddMountRequest{Kind: "smb", Host: "192.168.0.138", Share: "music"})
	if err != nil || m.Kind != "smb" || m.Status != StatusMounted || m.Target != want || m.RootPath != "" || !m.External {
		t.Fatalf("convert local to SMB: %+v %v", m, err)
	}
	if n, err := s.Scan(context.Background(), m.ID); err != nil || n != 1 {
		t.Fatalf("scan after conversion: %d %v", n, err)
	}
	after, _ := s.ListTracks(m.ID)
	if len(after) != 1 || after[0].ID != before[0].ID || after[0].AddedAt != before[0].AddedAt {
		t.Fatalf("conversion changed identity: %+v %+v", before, after)
	}
	noMountCommands(t, run.calls, "conversion used the SMB backend")
	// A second local source over a directory that is not this share's mount
	// cannot convert: the claimed host+share must match the live mount table.
	other, err := s.AddMount(AddMountRequest{Kind: "local", Path: t.TempDir()})
	if err != nil || other.Reused {
		t.Fatalf("second local source: %+v %v", other, err)
	}
	if _, err := s.UpdateMount(other.ID, AddMountRequest{Kind: "smb", Host: "192.168.0.138", Share: "music"}); err == nil {
		t.Fatal("conversion without a matching system mount accepted")
	}
	// Conversion never deletes the media either.
	if _, err := os.Stat(file); err != nil {
		t.Fatalf("conversion deleted files: %v", err)
	}
}

func TestSystemMountTableUnescapesPaths(t *testing.T) {
	run := &fakeRunner{}
	s, _ := newService(t, run, t.TempDir())
	linuxSMB(t)
	mp := filepath.Join(t.TempDir(), "Music Files")
	if err := os.Mkdir(mp, 0o755); err != nil {
		t.Fatal(err)
	}
	want := resolvedPath(t, mp)
	// /proc/mounts escapes the space as \040; the adopted path must still match.
	fakeMountTable(t, `//NAS/music `+strings.ReplaceAll(want, " ", `\040`)+` cifs ro 0 0`)
	m, err := s.AddMount(AddMountRequest{Kind: "smb", Host: "NAS", Share: "music", Path: mp})
	if err != nil || m.Target != want {
		t.Fatalf("escaped mount point: %+v %v", m, err)
	}
}

func TestSMBMountPointRejectedOnWindows(t *testing.T) {
	run := &fakeRunner{}
	s, _ := newService(t, run, t.TempDir())
	prev := onWindows
	onWindows = true
	t.Cleanup(func() { onWindows = prev })
	if _, err := s.AddMount(AddMountRequest{Kind: "smb", Host: "nas", Share: "music", Path: `C:\shares\music`}); err == nil {
		t.Fatal("Windows accepted an explicit SMB mount point")
	}
}
