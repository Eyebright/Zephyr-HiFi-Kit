package library

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

// The settings backup is the one path that moves a music source between machines, so a
// WebDAV row has to survive it: the address and folder describe an index that exists on the
// destination, and the credential deliberately does not travel. These tests keep both halves
// of that promise — a remote source that imports, and an import that can never smuggle a
// secret or rewrite a same-id source into somebody else's folder.

// maintenanceRemoteSource adds and mounts one WebDAV source on a sealed-credential service.
// The fake server only has to answer the listing probe: the backup path never reads audio.
func maintenanceRemoteSource(t *testing.T, svc *Service) Mount {
	t.Helper()
	fake := &rsFake{t: t, user: "king", pass: "hunter2",
		dirs: map[string][]string{"/dav": {"Music/"}, "/dav/Music": {"01.flac"}, "/dav/Music/Album": {}}}
	m, err := svc.AddMount(AddMountRequest{Kind: "webdav", BaseURL: fake.server().URL + "/dav",
		RemotePath: "/Music", Username: "king", Password: "hunter2", Share: "网盘音乐"})
	if err != nil {
		t.Fatal(err)
	}
	mounted, err := svc.Mount(t.Context(), m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if mounted.Status != StatusMounted {
		t.Fatalf("mount status %q, the source never became mounted", mounted.Status)
	}
	return mounted
}

func TestLibraryBackupCarriesAWebDAVSource(t *testing.T) {
	src, _, _ := newRemoteService(t)
	created := maintenanceRemoteSource(t, src)

	data, b := maintenanceExport(t, src)
	if len(b.Sources) != 1 {
		t.Fatalf("exported %d sources, want the one remote row", len(b.Sources))
	}
	got := b.Sources[0]
	if got.Kind != "webdav" || got.BaseURL != created.BaseURL || got.RemotePath != "Music" || got.TLSMode != "verify" {
		t.Fatalf("remote configuration did not survive the export: %+v", got)
	}
	// Nothing credential-shaped may ride along: not the plaintext, not the column that holds
	// it, and not the account name the plaintext belongs to.
	for _, forbidden := range []string{"hunter2", `"password"`, `"username"`, `"cred_cipher"`, `"king"`} {
		if bytes.Contains(data, []byte(forbidden)) {
			t.Fatalf("the backup carried %q", forbidden)
		}
	}

	dest, _, _ := newRemoteService(t)
	if err := dest.RestoreLibrary(t.Context(), data); err != nil {
		t.Fatalf("restore refused a WebDAV source: %v", err)
	}
	var status, detail, password, cipher, baseURL, remotePath, tlsMode string
	if err := dest.db.QueryRow(`SELECT status,detail,password,cred_cipher,base_url,remote_path,tls_mode FROM mounts WHERE id=?`, created.ID).
		Scan(&status, &detail, &password, &cipher, &baseURL, &remotePath, &tlsMode); err != nil {
		t.Fatal(err)
	}
	if status != "unmounted" || baseURL != created.BaseURL || remotePath != "Music" || tlsMode != "verify" {
		t.Fatalf("restored row is not the source that was exported: %s %s %s %s", status, baseURL, remotePath, tlsMode)
	}
	if password != "" || cipher != "plain" {
		t.Fatal("restore created a credential the backup never contained")
	}
	// The card has to say why the source cannot play yet: an unmounted row with no detail
	// reads as a glitch rather than as work left for the operator.
	if !strings.Contains(detail, "凭据") {
		t.Fatalf("restored source does not ask for the missing credential: %q", detail)
	}
	restored, err := dest.GetMount(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if restored.HasCredential {
		t.Fatal("has_credential is true for a source with no stored secret")
	}
	if restored.Target != dest.remoteDir(created.ID) {
		t.Fatalf("restored scratch path %q is not this host's", restored.Target)
	}

	// The scratch directory belongs to the importing host, so a re-export differs there and
	// only there: the identity columns are stable across the round trip.
	_, again := maintenanceExport(t, dest)
	second := again.Sources[0]
	if second.Kind != got.Kind || second.Host != got.Host || second.Share != got.Share ||
		second.BaseURL != got.BaseURL || second.RemotePath != got.RemotePath ||
		second.TLSMode != got.TLSMode || second.CertPin != got.CertPin {
		t.Fatalf("re-export changed the remote identity: %+v then %+v", got, second)
	}

	// A destination that already holds the credential for the same folder keeps it, and must
	// not be told to retype a secret that is on file.
	maintenanceExec(t, dest.db, `UPDATE mounts SET password='sealed-from-the-operator',cred_cipher='aes-gcm' WHERE id=?`, created.ID)
	if err := dest.RestoreLibrary(t.Context(), data); err != nil {
		t.Fatal(err)
	}
	if err := dest.db.QueryRow(`SELECT password,detail FROM mounts WHERE id=?`, created.ID).Scan(&password, &detail); err != nil {
		t.Fatal(err)
	}
	if password != "sealed-from-the-operator" {
		t.Fatal("restore dropped a credential the destination already had")
	}
	if detail != "" {
		t.Fatalf("a source with a stored credential was still told to supply one: %q", detail)
	}
}

func TestLibraryBackupRejectsABrokenWebDAVSource(t *testing.T) {
	src, _, _ := newRemoteService(t)
	created := maintenanceRemoteSource(t, src)
	_, b := maintenanceExport(t, src)

	// A backup file is operator-editable text, so every field the restore path trusts has to
	// be re-validated on the way in rather than assumed canonical on the way out.
	cases := []struct {
		name   string
		mutate func(*backupSource)
	}{
		{"credentials in the address", func(v *backupSource) { v.BaseURL = "http://king:hunter2@127.0.0.1/dav" }},
		{"a folder that leaves the share", func(v *backupSource) { v.RemotePath = "../private" }},
		{"a folder that is not canonical", func(v *backupSource) { v.RemotePath = "/Music" }},
		{"an unknown certificate policy", func(v *backupSource) { v.TLSMode = "trust-always" }},
		{"an address without a scheme", func(v *backupSource) { v.BaseURL = strings.TrimPrefix(v.BaseURL, "http://") }},
		{"a non-canonical address", func(v *backupSource) { v.BaseURL = created.BaseURL + "/" }},
		{"a query string on the address", func(v *backupSource) { v.BaseURL = created.BaseURL + "?share=other" }},
		{"no host to display", func(v *backupSource) { v.Host = "" }},
		{"a writable remote source", func(v *backupSource) { v.Writable = true }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := b
			c.Sources = append([]backupSource{}, c.Sources...)
			tc.mutate(&c.Sources[0])
			data, err := json.Marshal(c)
			if err != nil {
				t.Fatal(err)
			}
			dest, _, _ := newRemoteService(t)
			if err := dest.RestoreLibrary(t.Context(), data); !errors.Is(err, ErrInvalidLibraryBackup) {
				t.Fatalf("RestoreLibrary = %v, want the file refused", err)
			}
			var n int
			if err := dest.db.QueryRow(`SELECT COUNT(*) FROM mounts WHERE id=?`, created.ID).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if n != 0 {
				t.Fatal("a refused backup still wrote a source row")
			}
		})
	}
}

func TestLibraryBackupWithoutRemoteFieldsStillImports(t *testing.T) {
	src, _ := maintenanceTestService(t)
	maintenanceFixture(t, src)
	data, _ := maintenanceExport(t, src)
	// The four new keys are omitempty: an export from a server with no WebDAV source stays
	// the file this schema produced before remote sources existed, so an old archive still
	// imports and a new archive is still readable by an old server.
	for _, key := range []string{`"base_url"`, `"remote_path"`, `"tls_mode"`, `"cert_pin"`} {
		if bytes.Contains(data, []byte(key)) {
			t.Fatalf("a local/SMB backup gained %s", key)
		}
	}
	dest, _, _ := newRemoteService(t)
	if err := dest.RestoreLibrary(t.Context(), data); err != nil {
		t.Fatalf("legacy-shaped backup refused: %v", err)
	}
	after, _ := maintenanceExport(t, dest)
	// One field cannot travel: an SMB source is mounted under wherever this installation keeps its
	// mounts, so the restore recomputes the target — and every track path built from it — from the
	// destination's own root. Compare against that expectation rather than against the file's bytes,
	// which is also what makes this assertion mean the same thing on a host whose target is a UNC
	// share and never contains the root at all.
	want := bytes.ReplaceAll(data, []byte(src.mountRoot), []byte(dest.mountRoot))
	if !bytes.Equal(want, after) {
		t.Fatalf("importing an old backup into a remote-capable server changed the music data:\n%s\n%s", want, after)
	}
}

func TestWebDAVBackupNeedsTheColumnsItDescribes(t *testing.T) {
	src, _, _ := newRemoteService(t)
	maintenanceRemoteSource(t, src)
	data, _ := maintenanceExport(t, src)

	dest, _, _ := newRemoteService(t)
	// An older binary restoring a remote source: the address columns are absent, so the row it
	// could write would be a WebDAV source that can never connect.
	for _, column := range []string{"base_url", "remote_path", "tls_mode", "cert_pin"} {
		var count int
		if err := dest.db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('mounts') WHERE name=?`, column).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			maintenanceExec(t, dest.db, `ALTER TABLE mounts DROP COLUMN `+column)
		}
	}
	if err := dest.RestoreLibrary(t.Context(), data); !errors.Is(err, ErrInvalidLibraryBackup) {
		t.Fatalf("RestoreLibrary = %v, want a refusal on a schema without the address columns", err)
	}
	var n int
	if err := dest.db.QueryRow(`SELECT COUNT(*) FROM mounts`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("a remote source was written onto a schema that cannot describe it (%d rows)", n)
	}
}

func TestWebDAVBackupIdentityGuardKeepsForeignCredentials(t *testing.T) {
	src, _, _ := newRemoteService(t)
	created := maintenanceRemoteSource(t, src)
	data, _ := maintenanceExport(t, src)

	// The same id pointing at another folder: restoring over it would hand the backup's folder
	// a password that belongs to a different one.
	dest, _, _ := newRemoteService(t)
	maintenanceExec(t, dest.db, `INSERT INTO mounts (id,host,share,target,kind,version,status,base_url,remote_path,tls_mode,cred_cipher,password,created_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		created.ID, created.Host, created.Share, dest.remoteDir(created.ID), "webdav", "", "unmounted",
		created.BaseURL, "Holiday", "verify", "plain", "a-different-secret", time.Now().Unix())
	if err := dest.RestoreLibrary(t.Context(), data); !errors.Is(err, ErrInvalidLibraryBackup) {
		t.Fatalf("RestoreLibrary = %v, want the same id on another folder refused", err)
	}
	var password, remotePath string
	if err := dest.db.QueryRow(`SELECT password,remote_path FROM mounts WHERE id=?`, created.ID).Scan(&password, &remotePath); err != nil {
		t.Fatal(err)
	}
	if password != "a-different-secret" || remotePath != "Holiday" {
		t.Fatal("a refused import modified the existing source")
	}
}
