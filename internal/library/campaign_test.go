package library

import (
	"strings"
	"testing"
)

func TestMatchCampaignsReadsTheFolderDictionary(t *testing.T) {
	cases := []struct {
		name, dir string
		want      []string
	}{
		{"empty", "", nil},
		{"no word", "Chet Baker/Born to Be Blue", nil},
		{"simplified", "发烧人声精选", []string{"audiophile"}},
		{"traditional", "發燒試音天碟", []string{"test_pressing", "audiophile"}},
		// CJK path segments are not space-separated, so the words have to be found inside them.
		{"no separators", "纯音乐钢琴独奏", []string{"instrumental"}},
		{"case folded", "Reference/HQCD Collection", []string{"remaster"}},
		{"hyphenated form", "虾米虾辑/SHM-CD/disc1", []string{"remaster"}},
		// A pure-letter form needs a word boundary: 现场/live must not fire inside a longer word,
		// and an album series called "Delivery" is not a live recording.
		{"boundary miss", "Delivery/01", nil},
		{"boundary hit", "Chet Baker/Live at Ronnie Scott's", []string{"live"}},
		// "instrumental" is a prefix of the Spanish plural, so the boundary test rejects it and
		// the explicit form below has to be listed; both map to the same label.
		{"longer form", "Piano Instrumentales/01", []string{"instrumental"}},
		{"two labels only", "試音現場發燒录音/01", []string{"test_pressing", "live"}},
		// A source-scoped folder key starts with an identifier. Dropping it is what stops a mount
		// named "live-set" from marking every track under it as a live recording.
		{"source prefix dropped", "live-set\x00Chet Baker/01", nil},
		{"source prefix kept around", "src-1\x00发烧/Chet Baker/01", []string{"audiophile"}},
		// libraryDir keeps every ancestor, so a series folder marks the discs filed under it.
		{"ancestor segment", "audiophile/Jazz/Chet Baker", []string{"audiophile"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := MatchCampaigns(c.dir)
			if len(got) != len(c.want) {
				t.Fatalf("MatchCampaigns(%q) = %v want %v", c.dir, got, c.want)
			}
			for i := range got {
				if got[i] != c.want[i] {
					t.Fatalf("MatchCampaigns(%q) = %v want %v", c.dir, got, c.want)
				}
			}
		})
	}
}

// campaignRows reads the table the way a rescan leaves it, ordered so the assertions below stay
// readable regardless of insert order.
func campaignRows(t *testing.T, s *Service) []string {
	t.Helper()
	rows, err := s.db.Query(`SELECT track_id,campaign,source FROM track_campaign ORDER BY track_id,campaign`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var listed []string
	for rows.Next() {
		var id, campaign, source string
		if err := rows.Scan(&id, &campaign, &source); err != nil {
			t.Fatal(err)
		}
		if source != CampaignSource {
			t.Fatalf("campaign %s/%s carries source %q, want %q", id, campaign, source, CampaignSource)
		}
		listed = append(listed, id+"="+campaign)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return listed
}

func campaignFixture(t *testing.T) *Service {
	t.Helper()
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	m := insertMounted(t, s, t.TempDir())
	seed := func(id, rel, genre string) {
		t.Helper()
		seedGroupedTrack(t, s, Track{ID: id, SourceID: m.ID, Title: id, Artist: "Chet Baker", Album: "Born",
			RelPath: rel, Genre: genre, DurationMS: 3000, AddedAt: 50, MtimeNS: 500, Decodable: true,
			AlbumGroupArtist: "Chet Baker", AlbumGroupKind: AlbumGroupSingle})
	}
	seed("plain", "Chet Baker/Born/01.wav", "Jazz")
	seed("test", "Chet Baker/試音天碟/01.wav", "")
	// A tagged row is marked too: the campaign axis says what the release is, which is a
	// different question from the genre the tagger wrote.
	seed("both", "发烧录音/Chet Baker/02.wav", "Jazz")
	seed("nopath", "Chet Baker/Other/03.wav", "")
	if err := s.RebuildTrackKeys(t.Context()); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestRebuildTrackKeysMaterializesCampaigns(t *testing.T) {
	s := campaignFixture(t)
	got := strings.Join(campaignRows(t, s), ",")
	if got != "both=audiophile,test=test_pressing" {
		t.Fatalf("campaign rows = %q", got)
	}
	// The pass is wholesale, so a second rebuild is a no-op rather than a doubling.
	if err := s.RebuildTrackKeys(t.Context()); err != nil {
		t.Fatal(err)
	}
	if again := strings.Join(campaignRows(t, s), ","); again != got {
		t.Fatalf("second rebuild changed campaign rows to %q", again)
	}
}

// Moving a file out of the folder takes the label with it: a campaign is a claim about the path,
// and a stale one would keep describing a release the listener can no longer check.
func TestCampaignsFollowRenamedFolders(t *testing.T) {
	s := campaignFixture(t)
	if _, err := s.db.Exec(`UPDATE tracks SET rel_path='Chet Baker/Born/05.wav' WHERE id='test'`); err != nil {
		t.Fatal(err)
	}
	if err := s.RebuildTrackKeys(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(campaignRows(t, s), ","); got != "both=audiophile" {
		t.Fatalf("campaign rows after the move = %q", got)
	}
}

// The radio reads campaigns off the same row it reads its other features from, so the picker
// needs no second query to know a candidate is a 发烧 release.
func TestRadioCandidatesCarryCampaigns(t *testing.T) {
	s := campaignFixture(t)
	cands, err := s.RadioCandidates("seed", RadioScope{}, 100)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]RadioCandidate{}
	for _, c := range cands {
		byID[c.ID] = c
	}
	for id, want := range map[string]string{"test": "test_pressing", "both": "audiophile"} {
		c, ok := byID[id]
		if !ok {
			t.Fatalf("%s was not offered as a candidate at all", id)
		}
		if len(c.Campaigns) != 1 || c.Campaigns[0] != want {
			t.Fatalf("%s campaigns = %v, want [%s]", id, c.Campaigns, want)
		}
	}
	for _, id := range []string{"plain", "nopath"} {
		if c, ok := byID[id]; ok && len(c.Campaigns) != 0 {
			t.Fatalf("%s has no campaign word in its path: %v", id, c.Campaigns)
		}
	}
}
