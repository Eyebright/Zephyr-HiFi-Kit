package library

import (
	"context"
	"database/sql"
	"strings"
	"time"
)

// The campaign axis (企划) is the second derivation of §14, and it is deliberately not a
// genre axis. §14.1 found 4,046 untagged rows whose *folder name* says something about them —
// 試音 / 發燒 / HQCD / 演唱会 / 纯音乐. Those words are not genres: they name how a disc was
// produced or what a series was for, and they sit in the path, so a listener can open the
// folder and check. Writing them into the genre facet would put a category next to "Jazz" in a
// panel whose contract is filterable membership (F.8.2), and inventing a genre out of a folder
// word is what §14.3's "不发明流派" rules out. So the lexical pass yields a campaign label and
// nothing else: radio scoring and the disclosure may read it, the browse facet never does.

// campaignRule is one dictionary entry: the campaign it identifies, and the words that name it.
// The list is explicit on purpose (§14.3 forbids a LIKE sweep). A word not here rescues
// nothing, and a row is only ever described by a label a reader can find in its path.
type campaignRule struct {
	// key is the stored identity and the reason token the console maps to its three display
	// names. It stays ASCII so a rename of the copy never invalidates a derived row.
	key string
	// words are match forms, all lowercase. An ASCII form matches only at a word boundary —
	// "live" must not fire on "Delivery" — while a non-ASCII form matches as a substring,
	// because CJK path segments are not space-separated ("发烧试音人声").
	words []string
}

// The campaign keys the dictionary can emit. Exported because the radio's reason tokens name
// them one by one, and a stored key the console has no wording for would show up as a chip with
// no text.
const (
	CampaignTestPressing = "test_pressing"
	CampaignLive         = "live"
	CampaignAudiophile   = "audiophile"
	CampaignInstrumental = "instrumental"
	CampaignRemaster     = "remaster"
)

// campaignRules is the dictionary, and the keys are the whole closed set: 试音碟 / 现场演出 /
// 发烧录音 / 纯器乐 / 发烧重制. Order is the tie-break when a row matches more than one rule,
// and it is the order a reader checks them in: what the disc is (a test pressing, a live
// recording) before how it was mastered (HQCD, K2HD).
var campaignRules = []campaignRule{
	{key: CampaignTestPressing, words: []string{"試音", "试音", "test tone", "test sound", "tuning notes"}},
	{key: CampaignLive, words: []string{"演唱會", "演唱会", "演奏會", "演奏会", "現場", "现场", "live", "concert", "unplugged"}},
	{key: CampaignAudiophile, words: []string{"發燒", "发烧", "audiophile", "人聲試音", "人声试音"}},
	{key: CampaignInstrumental, words: []string{"純音樂", "纯音乐", "instrumental", "instrumentales"}},
	{key: CampaignRemaster, words: []string{"hqcd", "xrcd", "hdcd", "k2hd", "ucecd", "shm-cd", "shmcd", "mapping"}},
}

// campaignMax bounds how many labels one row carries. Two folders in a path can be honest and
// still say nothing useful, and the disclosure line is one chip, not a list.
const campaignMax = 2

// MatchCampaigns reads a row's folder path and returns the campaign keys it carries, in
// dictionary order. dir is a folder path (libraryDir of rel_path, which keeps every ancestor
// segment, so a word in the top-level series folder marks the tracks below it); an empty one
// matches nothing.
func MatchCampaigns(dir string) []string {
	if dir == "" {
		return nil
	}
	hay := strings.ToLower(dir)
	// A source-scoped folder key ("sourceID\x00dir", the form the genre hints group by) starts
	// with an identifier, not copy. Dropping the prefix stops a mount id from spelling a
	// campaign out of the word list.
	if i := strings.IndexByte(hay, '\x00'); i >= 0 {
		hay = hay[i+1:]
	}
	out := make([]string, 0, campaignMax)
	for _, rule := range campaignRules {
		for _, w := range rule.words {
			if campaignHit(hay, w) {
				out = append(out, rule.key)
				break
			}
		}
		if len(out) == campaignMax {
			break
		}
	}
	return out
}

// campaignHit matches one lowercase word against a lowercase path.
func campaignHit(hay, word string) bool {
	if isASCIILetterWord(word) {
		return containsASCIIIWord(hay, word)
	}
	return strings.Contains(hay, word)
}

// isASCIILetterWord reports whether a match form is pure ASCII letters, the case where a word
// boundary is meaningful. Forms with a digit, a hyphen or a space ("shm-cd", "test tone") are
// matched as substrings: they are already specific enough that a boundary test would only
// exclude the spelling with a trailing paren, which is the common case in these paths.
func isASCIILetterWord(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') {
			return false
		}
	}
	return s != ""
}

// containsASCIIIWord finds word inside hay with ASCII letters on neither side.
func containsASCIIIWord(hay, word string) bool {
	for at := 0; ; {
		i := strings.Index(hay[at:], word)
		if i < 0 {
			return false
		}
		at += i
		leftOK := at == 0 || !isASCIILetter(hay[at-1])
		rightOK := at+len(word) >= len(hay) || !isASCIILetter(hay[at+len(word)])
		if leftOK && rightOK {
			return true
		}
		at++
	}
}

func isASCIILetter(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// MatchCampaignsFor is the entry point for a caller outside this package: it takes a track's
// rel_path, so nothing outside the library has to know how a folder key is built.
func MatchCampaignsFor(relPath string) []string {
	return MatchCampaigns(libraryDir(relPath))
}

// CampaignSource is the source marker stored beside every label. It names where the claim came
// from, which is the whole point of the axis: the words are in the path, not in a tag.
const CampaignSource = "lexical"

// writeCampaigns refreshes the campaign table in the same pass that rebuilds the browse keys.
//
// Unlike a genre hint this is not a statement about neighbours: the word is in the row's own
// path, so a scan that renames a folder changes one row and nothing beside it. It is still
// rebuilt wholesale for the same reason the hint table is — the pass already holds every row in
// memory, and a partial refresh would have to know which paths moved.
//
// Tagged rows get campaigns too. The axes are orthogonal: a jazz album in a 发烧 folder is a
// jazz album and a 发烧 release, and a reader that only wanted the second one is exactly what
// the 企划 marker is for.
func (s *Service) writeCampaigns(ctx context.Context, tx *sql.Tx, rows []trackKeyRow) error {
	type entry struct {
		id, key string
	}
	var listed []entry
	for _, r := range rows {
		for _, key := range MatchCampaignsFor(r.relPath) {
			listed = append(listed, entry{id: r.id, key: key})
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM track_campaign`); err != nil {
		return err
	}
	if len(listed) == 0 {
		return nil
	}
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO track_campaign(track_id,campaign,source,derived_at) VALUES(?,?,?,?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	now := time.Now().Unix()
	for _, e := range listed {
		if _, err := stmt.ExecContext(ctx, e.id, e.key, CampaignSource, now); err != nil {
			return err
		}
	}
	return nil
}
