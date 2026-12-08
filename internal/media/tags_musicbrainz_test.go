package media

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The cover filler may only ask an open database about an album once it holds an identifier, and
// that identifier has to come from the listener's own tag. Three readings are load-bearing for it:
// which key spellings name an identifier, which ID3 frames carry one, and what is not an
// identifier at all.

const (
	mbReleaseID   = "a1b2c3d4-1111-2222-3333-444455556666"
	mbGroupID     = "a1b2c3d4-aaaa-bbbb-cccc-444455556666"
	mbRecordingID = "99887766-5544-3322-1100-ffeeddccbbaa"
)

func TestMBIDFieldKeySpellings(t *testing.T) {
	// Taggers disagree about separators and about the album/release wording; both have to name
	// the same field or the identifier is silently dropped.
	for _, tc := range []struct{ key, want string }{
		{"MUSICBRAINZ_ALBUMID", "release"},
		{"MusicBrainz Album Id", "release"},
		{"MUSICBRAINZ-RELEASE-ID", "release"},
		{"MUSICBRAINZ_ALBUM_RELEASE_ID", "release"},
		{"MUSICBRAINZ_RELEASEGROUPID", "releasegroup"},
		{"MusicBrainz Release Group Id", "releasegroup"},
		{"MUSICBRAINZ_TRACKID", "recording"},
		{"MUSICBRAINZ_RECORDING_ID", "recording"},
		{"MUSICBRAINZ_ARTISTID", ""},
		{"MUSICBRAINZ_RELEASE", ""},
		{"ALBUM", ""},
		{"", ""},
	} {
		if got := mbIDField(tc.key); got != tc.want {
			t.Errorf("mbIDField(%q) = %q, want %q", tc.key, got, tc.want)
		}
	}
}

func TestNormalizeMBIDAcceptsIdentifiersOnly(t *testing.T) {
	for _, tc := range []struct {
		name, in string
		ok       bool
	}{
		{"canonical", mbReleaseID, true},
		{"picard braces and capitals", "{" + strings.ToUpper(mbReleaseID) + "}", true},
		{"padded", "  " + mbReleaseID + "  ", true},
		{"empty", "", false},
		{"asin", "B00005D3SX", false},
		{"url", "https://musicbrainz.org/release/" + mbReleaseID, false},
		{"too long", mbReleaseID + "0000", false},
		{"too short", mbReleaseID[:35], false},
		{"non hex", "g1b2c3d4-1111-2222-3333-444455556666", false},
		{"shifted dashes", "a1b2c3d41-111-2222-3333-444455556666", false},
	} {
		got, ok := normalizeMBID(tc.in)
		if ok != tc.ok {
			t.Errorf("normalizeMBID(%q) ok = %v, want %v (%q)", tc.in, ok, tc.ok, tc.name)
			continue
		}
		if ok && got != mbReleaseID {
			t.Errorf("normalizeMBID(%q) = %q, want the lowercased identifier", tc.in, got)
		}
	}
}

func writeID3File(t *testing.T, tag []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "song.mp3")
	if err := os.WriteFile(p, tag, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestReadTagsVorbisMusicBrainzKeys(t *testing.T) {
	p := writeFLAC(t, flacHead()[4:], flacBlock(4, true, vorbisComments(
		"ARTIST=The Beatles", "ALBUM=Abbey Road",
		"MUSICBRAINZ_ALBUMID="+strings.ToUpper(mbReleaseID),
		"MUSICBRAINZ_RELEASEGROUPID="+mbGroupID,
		"MUSICBRAINZ_TRACKID="+mbRecordingID,
	)))
	tags, err := ReadTags(p)
	if err != nil {
		t.Fatal(err)
	}
	if tags.MusicBrainzAlbumID != mbReleaseID {
		t.Errorf("release id = %q, want %q", tags.MusicBrainzAlbumID, mbReleaseID)
	}
	if tags.MusicBrainzReleaseGroupID != mbGroupID {
		t.Errorf("release group id = %q, want %q", tags.MusicBrainzReleaseGroupID, mbGroupID)
	}
	if tags.MusicBrainzRecordingID != mbRecordingID {
		t.Errorf("recording id = %q, want %q", tags.MusicBrainzRecordingID, mbRecordingID)
	}
}

func TestReadTagsVorbisIgnoresNonIdentifiers(t *testing.T) {
	// A release page pasted into the comment is not a key: handing it to the web service can only
	// fail, and the filler would spend a rate-limited request finding that out.
	p := writeFLAC(t, flacHead()[4:], flacBlock(4, true, vorbisComments(
		"ALBUM=Abbey Road",
		"MUSICBRAINZ_ALBUMID=https://musicbrainz.org/release/"+mbReleaseID,
		"MUSICBRAINZ_RELEASEGROUPID=B00005D3SX",
		"MUSICBRAINZ_TRACKID=",
		"MUSICBRAINZ_ARTISTID="+mbGroupID,
	)))
	tags, err := ReadTags(p)
	if err != nil {
		t.Fatal(err)
	}
	if tags.MusicBrainzAlbumID != "" || tags.MusicBrainzReleaseGroupID != "" || tags.MusicBrainzRecordingID != "" {
		t.Fatalf("non-identifiers were read as ids: %+v", tags)
	}
	if tags.Album != "Abbey Road" {
		t.Fatalf("the album must still read normally, got %q", tags.Album)
	}
}

func TestReadTagsVorbisKeepsTheFirstIdentifier(t *testing.T) {
	const other = "b2c3d4e5-2222-3333-4444-555566667777"
	p := writeFLAC(t, flacHead()[4:], flacBlock(4, true, vorbisComments(
		"MUSICBRAINZ_ALBUMID="+mbReleaseID,
		"MUSICBRAINZ_RELEASEID="+other,
	)))
	tags, err := ReadTags(p)
	if err != nil {
		t.Fatal(err)
	}
	if tags.MusicBrainzAlbumID != mbReleaseID {
		t.Fatalf("two spellings of the same field must not overwrite each other, got %q", tags.MusicBrainzAlbumID)
	}
}

func TestReadTagsID3MusicBrainzFrames(t *testing.T) {
	userText := func(desc, value string) []byte {
		return id3Frame(3, "TXXX", append([]byte{0}, []byte(desc+"\x00"+value+"\x00")...))
	}
	uniqueID := func(owner, id string) []byte {
		return id3Frame(3, "UFID", append([]byte(owner+"\x00"), []byte(id)...))
	}
	p := writeID3File(t, id3Tag(3, 0,
		userText("MusicBrainz Album Id", mbReleaseID),
		uniqueID(musicBrainzOwner, mbRecordingID),
		// Amazon shares the UFID frame; only the MusicBrainz owner names a lookup key.
		uniqueID("http://www.amazon.com/G000NXVPUY", "B00005D3SX"),
		// A pasted page instead of an identifier yields nothing, so the filler has to search.
		userText("MusicBrainz Release Group Id", "https://musicbrainz.org/release-group/"+mbGroupID),
	))
	tags, err := ReadTags(p)
	if err != nil {
		t.Fatal(err)
	}
	if tags.MusicBrainzAlbumID != mbReleaseID {
		t.Errorf("TXXX album id = %q, want %q", tags.MusicBrainzAlbumID, mbReleaseID)
	}
	if tags.MusicBrainzRecordingID != mbRecordingID {
		t.Errorf("UFID recording id = %q, want %q", tags.MusicBrainzRecordingID, mbRecordingID)
	}
	if tags.MusicBrainzReleaseGroupID != "" {
		t.Errorf("a URL in a MusicBrainz frame read as %q", tags.MusicBrainzReleaseGroupID)
	}
	if strings.Contains(tags.MusicBrainzRecordingID, "amazon") || tags.MusicBrainzRecordingID == "B00005D3SX" {
		t.Fatal("the ASIN owner's identifier leaked into the recording id")
	}
}

func TestReadTagsID3v22MusicBrainzFrame(t *testing.T) {
	// v2.2 shortens the frame id to three characters, which is the only difference the reader has
	// to remember.
	p := writeID3File(t, id3Tag(2, 0,
		id3Frame(2, "TXX", append([]byte{0}, []byte("MusicBrainz Album Id\x00"+mbReleaseID)...)),
	))
	tags, err := ReadTags(p)
	if err != nil {
		t.Fatal(err)
	}
	if tags.MusicBrainzAlbumID != mbReleaseID {
		t.Fatalf("TXX album id = %q, want %q", tags.MusicBrainzAlbumID, mbReleaseID)
	}
}
