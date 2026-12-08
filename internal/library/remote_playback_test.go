package library

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hifihub/server/internal/remotestream"
)

// The play entry point is the only place a WebDAV track is asked "can this be decoded right
// now?", so these tests hold two promises at once: a local or SMB source must keep answering
// with exactly the path it always returned, and a remote source must answer with a stream URL
// that genuinely serves the bytes — or with a refusal that names the fix.
//
// Everything here runs against the same fake share the source tests use, plus a real HTTP
// request through the loopback proxy, because a URL that mints but never serves is the failure
// mode a unit test of the dealer would miss.

// rsMountedService indexes one WebDAV album and returns the service with its two tracks.
func rsMountedService(t *testing.T, files int) (*Service, *rsFake, string, []Track) {
	t.Helper()
	svc, _, _ := newRemoteService(t)
	flac := rsFLAC(t)
	names := make([]string, 0, files)
	for i := 1; i <= files; i++ {
		names = append(names, fmt.Sprintf("%02d.flac", i))
	}
	fake := &rsFake{t: t, user: "king", pass: "pw",
		dirs:  map[string][]string{"/dav/Music": {"Album/"}, "/dav/Music/Album": names},
		blobs: map[string][]byte{}}
	for _, n := range names {
		fake.blobs["/dav/Music/Album/"+n] = flac
	}
	base := fake.server()
	m, err := svc.AddMount(AddMountRequest{Kind: "webdav", BaseURL: base.URL + "/dav",
		RemotePath: "/Music", Username: "king", Password: "pw"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Mount(context.Background(), m.ID); err != nil {
		t.Fatalf("mount: %v", err)
	}
	if _, err := svc.ScanChanges(context.Background(), m.ID, true); err != nil {
		t.Fatalf("scan: %v", err)
	}
	tracks, err := svc.ListTracks(m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(tracks) != files {
		t.Fatalf("indexed %d tracks, want %d", len(tracks), files)
	}
	return svc, fake, m.ID, tracks
}

// rsGet reads one URL with an optional Range header and reports status, headers and body.
func rsGet(t *testing.T, url, rangeHeader string) (int, http.Header, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	if rangeHeader != "" {
		req.Header.Set("Range", rangeHeader)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("get %s: %v", url, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		t.Fatalf("read %s: %v", url, err)
	}
	return resp.StatusCode, resp.Header, body
}

// TestPlaybackSourceServesRemoteBytesEndToEnd is the whole feature in one test: a WebDAV row
// becomes a loopback URL, the proxy turns the decoder's range into a range against the share,
// and the release takes that authorisation away again.
func TestPlaybackSourceServesRemoteBytesEndToEnd(t *testing.T) {
	svc, _, sourceID, tracks := rsMountedService(t, 1)
	track := tracks[0]
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	url, remote, release, err := svc.PlaybackSource(ctx, track.ID)
	if err != nil {
		t.Fatalf("PlaybackSource: %v", err)
	}
	if !remote {
		t.Fatalf("a webdav source must report remote, got path %q", url)
	}
	if !strings.HasPrefix(url, "http://127.0.0.1:") {
		t.Errorf("stream url %q is not loopback", url)
	}
	if strings.Contains(url, track.RelPath) || strings.Contains(url, "pw") {
		t.Errorf("stream url leaks the share path or credential: %q", url)
	}
	if release == nil {
		t.Fatal("a remote source must hand back a release")
	}
	broker := svc.RemoteBroker()
	if broker == nil {
		t.Fatal("no broker was started for the first remote play")
	}
	if n := broker.Sessions(); n != 1 {
		t.Fatalf("broker sessions = %d, want 1", n)
	}
	// The bytes the share holds, from the bytes the decoder asked for. This is the promise the
	// whole design rests on: a range in, the same range out.
	flac := rsFLAC(t)
	status, header, body := rsGet(t, url, "bytes=4-9")
	if status != http.StatusPartialContent {
		t.Fatalf("ranged get: status %d, want 206", status)
	}
	if got := header.Get("Content-Range"); got != fmt.Sprintf("bytes 4-9/%d", len(flac)) {
		t.Errorf("Content-Range = %q, want bytes 4-9/%d", got, len(flac))
	}
	if string(body) != string(flac[4:10]) {
		t.Errorf("body = %d bytes %q, want the share's bytes 4-9", len(body), body)
	}
	if ct := header.Get("Content-Type"); ct != "audio/flac" {
		t.Errorf("Content-Type = %q, want audio/flac", ct)
	}
	// A second read at a different offset must still work: a seek reopens the decoder against
	// the same session rather than minting a new authorisation.
	if status, _, body := rsGet(t, url, "bytes=0-3"); status != http.StatusPartialContent || string(body) != string(flac[:4]) {
		t.Errorf("second range: status %d body %q", status, body)
	}
	// The play owns the session: releasing it ends the URL and frees the slot.
	release()
	release() // idempotent — the play teardown and a deferred close can both reach it
	if status, _, _ := rsGet(t, url, "bytes=0-1"); status != http.StatusNotFound {
		t.Errorf("released session: status %d, want 404", status)
	}
	if n := broker.Sessions(); n != 0 {
		t.Errorf("broker sessions = %d after release, want 0", n)
	}
	if _, err := svc.GetMount(sourceID); err != nil {
		t.Fatal(err)
	}
}

// TestPlaybackSourceKeepsLocalPathsUntouched protects what already worked: a local folder (and
// by the same branch an SMB share) still gets the real path back, with a release that does
// nothing, and no stream proxy is ever started for it.
func TestPlaybackSourceKeepsLocalPathsUntouched(t *testing.T) {
	svc, _, _ := newRemoteService(t)
	dir := t.TempDir()
	buildWAV(t, filepath.Join(dir, "a.wav"))
	m, err := svc.AddMount(AddMountRequest{Kind: "local", Path: dir})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Mount(context.Background(), m.ID); err != nil {
		t.Fatalf("mount a local source: %v", err)
	}
	if _, err := svc.ScanChanges(context.Background(), m.ID, true); err != nil {
		t.Fatalf("scan: %v", err)
	}
	tracks, err := svc.ListTracks(m.ID)
	if err != nil || len(tracks) == 0 {
		t.Fatalf("tracks: %v (%+v)", err, tracks)
	}
	ctx := context.Background()
	url, remote, release, err := svc.PlaybackSource(ctx, tracks[0].ID)
	if err != nil {
		t.Fatalf("PlaybackSource on a local track: %v", err)
	}
	if remote {
		t.Fatalf("a local source must not report remote: %q", url)
	}
	want, err := svc.PlaybackPath(tracks[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if url != want {
		t.Errorf("playback path changed for a local source: %q, want %q", url, want)
	}
	if _, err := os.Stat(url); err != nil {
		t.Errorf("the path handed to the decoder is not openable: %v", err)
	}
	release()
	if broker := svc.RemoteBroker(); broker != nil {
		t.Error("a server that never played a remote source must not bind the loopback port")
	}
}

// TestPlaybackSourceRefusals is the honest-refusal contract: every way a visible remote track
// can be unplayable must arrive as its own sentinel, before a decoder is started.
func TestPlaybackSourceRefusals(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name string
		set  string
		want error
	}{
		{"dsd stream", `rel_path='Album/01.dsf'`, ErrRemoteDSD},
		{"dff container", `rel_path='Album/01.dff'`, ErrRemoteDSD},
		{"wavpack", `rel_path='Album/01.wv'`, ErrRemoteCodec},
		{"coded as dsd", `codec='dsd', container='dsf'`, ErrRemoteDSD},
		{"mqa", `mqa=1`, RemoteMQAError},
		{"no decoder for it", `decodable=0`, ErrRemoteCodec},
		{"cue window", `cue_start=1000, cue_end=9000`, ErrRemotePath},
		{"escaping rel path", `rel_path='../secret.flac'`, ErrRemotePath},
		{"empty rel path", `rel_path=''`, ErrRemotePath},
		{"control byte in path", `rel_path='Album/'||CHAR(9)||'01.flac'`, ErrRemotePath},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, _, _, tracks := rsMountedService(t, 1)
			id := tracks[0].ID
			if _, err := svc.db.Exec(`UPDATE tracks SET `+tc.set+` WHERE id=?`, id); err != nil {
				t.Fatal(err)
			}
			url, remote, release, err := svc.PlaybackSource(ctx, id)
			if release != nil {
				release()
			}
			if err == nil {
				t.Fatalf("refused nothing: %q remote=%v", url, remote)
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("error = %v, want %v", err, tc.want)
			}
			if remote || url != "" {
				t.Errorf("a refusal must not hand back a source: %q remote=%v", url, remote)
			}
			if !IsRemotePlayback(err) {
				t.Errorf("%v is not classified as a remote playback refusal", err)
			}
			// Refusing before a decoder is started also means refusing before a port is bound:
			// the whole point of doing the checks here is that nothing downstream runs.
			if broker := svc.RemoteBroker(); broker != nil {
				t.Errorf("a refused play started the stream proxy (%d sessions)", broker.Sessions())
			}
		})
	}
}

// TestPlaybackSourceRefusesASourceThatIsNotThere covers the three states a source can be in
// when someone presses play: not mounted, asleep behind a rotated password, or a share that
// answers a range request with the whole file.
func TestPlaybackSourceRefusesASourceThatIsNotThere(t *testing.T) {
	ctx := context.Background()

	t.Run("offline", func(t *testing.T) {
		svc, _, sourceID, tracks := rsMountedService(t, 1)
		if _, err := svc.Unmount(context.Background(), sourceID); err != nil {
			t.Fatalf("unmount: %v", err)
		}
		_, remote, release, err := svc.PlaybackSource(ctx, tracks[0].ID)
		if release != nil {
			release()
		}
		if !errors.Is(err, ErrRemoteOffline) || remote {
			t.Fatalf("unmounted source: %v remote=%v, want ErrRemoteOffline", err, remote)
		}
		if !IsRemotePlayback(err) {
			t.Error("an offline source must be classified as a remote refusal")
		}
		if unsupported, _ := UnsupportedRemotePlayback(err); unsupported {
			t.Error("a sleeping NAS is not an unsupported format — it must not be reported as permanent")
		}
	})

	t.Run("credential rotated", func(t *testing.T) {
		svc, fake, _, tracks := rsMountedService(t, 1)
		fake.mu.Lock()
		fake.pass = "rotated-by-the-nas"
		fake.mu.Unlock()
		_, _, release, err := svc.PlaybackSource(ctx, tracks[0].ID)
		if release != nil {
			release()
		}
		if !errors.Is(err, ErrRemoteAuth) {
			t.Fatalf("rotated password: %v, want ErrRemoteAuth", err)
		}
		// The message has to say what to do, and must not repeat the secret it was given.
		if !strings.Contains(err.Error(), "密码") {
			t.Errorf("auth refusal does not name the fix: %v", err)
		}
		if strings.Contains(err.Error(), "rotated-by-the-nas") {
			t.Errorf("auth refusal echoed a password: %v", err)
		}
	})

	t.Run("share ignores ranges", func(t *testing.T) {
		fake := &rsFake{t: t, ignoreRanges: true,
			dirs:  map[string][]string{"/dav/Music": {"Album/"}, "/dav/Music/Album": {"01.flac"}},
			blobs: map[string][]byte{"/dav/Music/Album/01.flac": rsFLAC(t)}}
		base := fake.server()
		dav, _, _ := newRemoteService(t)
		m, err := dav.AddMount(AddMountRequest{Kind: "webdav", BaseURL: base.URL + "/dav", RemotePath: "/Music"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := dav.Mount(ctx, m.ID); err != nil {
			t.Fatalf("mount: %v", err)
		}
		if _, err := dav.ScanChanges(ctx, m.ID, true); err != nil {
			t.Fatalf("scan: %v", err)
		}
		tracks, err := dav.ListTracks(m.ID)
		if err != nil || len(tracks) == 0 {
			t.Fatalf("tracks: %v (%+v)", err, tracks)
		}
		_, _, release, err := dav.PlaybackSource(ctx, tracks[0].ID)
		if release != nil {
			release()
		}
		if !errors.Is(err, ErrRemoteNoRange) {
			t.Fatalf("range-less share: %v, want ErrRemoteNoRange", err)
		}
		if ok, _ := UnsupportedRemotePlayback(err); !ok {
			t.Error("a share that cannot stream must be reported as permanent, not retried")
		}
	})
}

// TestPlaybackSourceBoundsConcurrentStreams is the cap the broker enforces becoming a message
// the console can show: the queue keeps playing, and the tenth stream is refused outright.
func TestPlaybackSourceBoundsConcurrentStreams(t *testing.T) {
	svc, _, _, tracks := rsMountedService(t, remoteStreamMaxSessions+1)
	ctx := context.Background()
	var releases []func()
	t.Cleanup(func() {
		for _, r := range releases {
			r()
		}
	})
	for i, tr := range tracks[:remoteStreamMaxSessions] {
		_, remote, release, err := svc.PlaybackSource(ctx, tr.ID)
		if err != nil {
			t.Fatalf("play %d: %v", i, err)
		}
		if !remote {
			t.Fatalf("play %d reported a local source", i)
		}
		releases = append(releases, release)
	}
	_, _, release, err := svc.PlaybackSource(ctx, tracks[remoteStreamMaxSessions].ID)
	if release != nil {
		release()
	}
	if !errors.Is(err, ErrRemoteTooMany) {
		t.Fatalf("over the cap: %v, want ErrRemoteTooMany", err)
	}
	if ok, _ := UnsupportedRemotePlayback(err); ok {
		t.Error("a full cap is temporary; reporting it as unsupported tells the user to give up")
	}
	// Freeing one slot lets the next track in, which is what a queue needs.
	releases[0]()
	releases = releases[1:]
	if _, _, release, err := svc.PlaybackSource(ctx, tracks[remoteStreamMaxSessions].ID); err != nil {
		t.Fatalf("after one release: %v", err)
	} else {
		release()
	}
}

// TestCloseRemoteSourcesStopsTheProxy is the process-lifecycle half: the loopback listener has
// to die with the server, and a service that never played a remote source must not mind.
func TestCloseRemoteSourcesStopsTheProxy(t *testing.T) {
	svc, _, _, tracks := rsMountedService(t, 1)
	ctx := context.Background()
	url, _, release, err := svc.PlaybackSource(ctx, tracks[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	broker := svc.RemoteBroker()
	if broker == nil {
		t.Fatal("no broker to close")
	}
	if status, _, _ := rsGet(t, url, "bytes=0-1"); status != http.StatusPartialContent {
		t.Fatalf("live session: status %d, want 206", status)
	}
	if err := svc.CloseRemoteSources(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if svc.RemoteBroker() != nil {
		t.Error("RemoteBroker still reports a broker after close")
	}
	if err := svc.CloseRemoteSources(); err != nil {
		t.Errorf("second close: %v, want nil", err)
	}
	// The port is gone rather than merely empty: http reports a refused connection, which the
	// helper surfaces as a transport failure.
	req, _ := http.NewRequest(http.MethodGet, url, nil)
	if resp, err := http.DefaultClient.Do(req); err == nil {
		_ = resp.Body.Close()
		t.Errorf("the closed proxy still answers on %s: status %d", url, resp.StatusCode)
	}
	// A later play starts its own proxy, so one close does not disable the feature.
	url2, remote2, release2, err := svc.PlaybackSource(ctx, tracks[0].ID)
	if err != nil || !remote2 {
		t.Fatalf("replay after close: %v remote=%v", err, remote2)
	}
	defer release2()
	if url2 == url {
		t.Error("the new proxy minted the same url")
	}
	if status, _, _ := rsGet(t, url2, "bytes=0-1"); status != http.StatusPartialContent {
		t.Errorf("session on the restarted proxy: status %d, want 206", status)
	}
}

// TestRemotePlayErrorClassification holds the two predicates to their contract, because the
// API layer picks an HTTP status and a retry policy from them alone.
func TestRemotePlayErrorClassification(t *testing.T) {
	permanent := []error{ErrRemoteDSD, RemoteDSDRefusal(nil, "album.dsf"), RemoteMQAError,
		ErrRemoteCodec, RemoteCodecRefusal("wv"), ErrRemoteNoRange, ErrRemotePath,
		remotestream.ErrNotFound}
	transient := []error{ErrRemoteOffline, ErrRemoteAuth, ErrRemoteTooMany, ErrRemoteUnavailable,
		ErrCredentialUnreadable, ErrNotMounted}
	for _, err := range permanent {
		if !IsRemotePlayback(err) {
			t.Errorf("%v is a remote refusal", err)
		}
		ok, text := UnsupportedRemotePlayback(err)
		if !ok || strings.TrimSpace(text) == "" {
			t.Errorf("UnsupportedRemotePlayback(%v) = %v %q, want a message to show", err, ok, text)
		}
	}
	for _, err := range transient {
		if !IsRemotePlayback(err) {
			t.Errorf("%v is a remote refusal", err)
		}
		if ok, _ := UnsupportedRemotePlayback(err); ok {
			t.Errorf("UnsupportedRemotePlayback(%v) claims a retry would never help", err)
		}
	}
	// A wrapped refusal keeps its identity; a foreign error keeps its silence.
	if !IsRemotePlayback(fmt.Errorf("playback: %w", ErrRemoteNoRange)) {
		t.Error("wrapping lost the remote classification")
	}
	if IsRemotePlayback(errors.New("disk on fire")) {
		t.Error("an unrelated error was reported as a remote refusal")
	}
	if ok, text := UnsupportedRemotePlayback(nil); ok || text != "" {
		t.Errorf("UnsupportedRemotePlayback(nil) = %v %q", ok, text)
	}
}
