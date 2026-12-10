package library

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"hifihub/server/internal/lrclib"
	"hifihub/server/internal/media"
)

// LyricsLine is one displayable lyric line. TimeMS is zero for plain text. Start is
// the same instant under the OpenSubsonic name so a third-party client can read the
// payload without a translation layer. Words carries per-word timing when the source
// has it; a line without word tags leaves it empty.
type LyricsLine struct {
	TimeMS int64        `json:"time_ms"`
	Start  int64        `json:"start"`
	Text   string       `json:"text"`
	Words  []LyricsWord `json:"words,omitempty"`
}

// LyricsWord is one timed syllable or word, named as OpenSubsonic names it. End is
// the next word's start and is absent on the last word of a line, because no source
// the server reads carries it.
type LyricsWord struct {
	Start int64  `json:"start"`
	End   int64  `json:"end,omitempty"`
	Value string `json:"value"`
}

// Lyrics is the server-cached lyric payload for one track.
type Lyrics struct {
	TrackID   string       `json:"track_id"`
	Source    string       `json:"source"`
	Synced    bool         `json:"synced"`
	Text      string       `json:"text,omitempty"`
	Lines     []LyricsLine `json:"lines"`
	UpdatedAt int64        `json:"updated_at,omitempty"`
	// ProviderID and FetchedAt describe the online lookup: which LRCLIB entry the
	// text came from and when the last request was made. They let a rate-limited or
	// failed attempt be retried on a schedule instead of on every play.
	ProviderID string `json:"provider_id,omitempty"`
	FetchedAt  int64  `json:"fetched_at,omitempty"`
}

// Where lyric text came from. A terminal only displays the text, but the operator
// needs to tell "this song has no lyrics" from "we have not been able to ask yet".
const (
	lyricsSourceEmbedded = "embedded"
	lyricsSourceSidecar  = "sidecar"
	lyricsSourceOnline   = "lrclib"
	// lyricsSourceNone means every level was consulted and answered empty. It is
	// still a cached result: the source is not read again until the audio file
	// changes or a sidecar appears.
	lyricsSourceNone = "none"
	// lyricsSourcePending means the local levels found nothing and the online level
	// could not answer (rate limit, timeout, outage). It is deliberately not a miss:
	// a throttled request says nothing about whether the song has lyrics.
	lyricsSourcePending = "pending"
)

const (
	maxLyricsLines = 4096
	// Lyrics are read while playback is already running, so no level may hold the
	// request for long: a stalled NAS share or a slow provider yields the cached or
	// empty answer instead of a frozen terminal.
	lyricsLocalDeadline  = 6 * time.Second
	lyricsOnlineDeadline = 8 * time.Second
	// lyricsFailureRetry is how long a failed online attempt is left alone, and
	// lyricsMissRetry how long a confirmed "not in the database" result stands before
	// asking again — a community database gains entries over weeks, not minutes.
	lyricsFailureRetry = 24 * time.Hour
	lyricsMissRetry    = 30 * 24 * time.Hour
	// maxCachedLyricsBytes bounds what a provider may put into the database. Real lyrics
	// are a few dozen kilobytes; anything larger is a misconfigured mirror, and it must
	// not become permanent weight in every backup.
	maxCachedLyricsBytes = 512 << 10
)

var (
	lrcTimeRe     = regexp.MustCompile(`^\[(\d{1,3}):(\d{1,2})(?:[.:](\d{1,3}))?\]`)
	lrcOffsetRe   = regexp.MustCompile(`(?i)\[offset:\s*([+-]?\d+)\s*\]`)
	lrcMetaRe     = regexp.MustCompile(`(?i)^\[(ti|ar|al|by|re|ve|length|au|lr|offset):[^\]]*\]\s*$`)
	lrcWordTimeRe = regexp.MustCompile(`<(\d{1,3}):(\d{1,2})(?:[.:](\d{1,3}))?>`)
	// lrcAnyTimeRe strips every remaining timestamp token from the display text,
	// including inline square-bracket word tags ([00:18.70]) that enhanced LRC
	// uses between syllables, not just the angle-bracket form.
	lrcAnyTimeRe = regexp.MustCompile(`[\[<]\d{1,3}:\d{1,2}(?:[.:]\d{1,3})?[\]>]`)
	spaceRunRe   = regexp.MustCompile(`\s+`)
)

// LyricsOptions turns the online level on and points it at a provider. The zero value
// keeps the server offline, which is what a test suite and any instance that has not
// opted in gets: only cmd/hifihub-server enables it, from the environment.
type LyricsOptions struct {
	Online bool
	// Base is the provider URL; empty means the public LRCLIB deployment.
	Base string
	// UserAgent identifies this server to the provider, as LRCLIB asks callers to do.
	UserAgent string
	Gap       time.Duration
	// Timeout bounds one request. Gap and Timeout clamp to the provider's documented
	// band inside lrclib; the deadline above bounds a whole lookup.
	Timeout time.Duration
	// HTTPClient is for tests only.
	HTTPClient *http.Client
}

// GetLyrics returns cached lyrics, extracting them lazily on first use so an existing
// library does not need a full rescan before the terminal can display lyrics. The
// levels are consulted in order of authority: the tags in the file, then a sidecar
// beside it, then the online database, and the answer is cached either way so a song
// is looked up once rather than once per play.
func (s *Service) GetLyrics(ctx context.Context, trackID string) (Lyrics, error) {
	t, err := s.GetTrack(trackID)
	if err != nil {
		return Lyrics{}, err
	}
	cached, state := s.cachedLyrics(t)
	switch state {
	case lyricsCached:
		return cached, nil
	case lyricsCachedOnlineDue:
		// The local levels were already read for this file and found nothing; only
		// the provider is due a question.
		return s.onlineLyrics(ctx, t, cached)
	}
	path, err := s.PlaybackPath(trackID)
	if err != nil {
		return cached, s.keepCachedLyrics(cached, err)
	}
	m, err := s.GetMount(t.SourceID)
	if err != nil {
		return cached, s.keepCachedLyrics(cached, err)
	}
	candidates := extractLyricsBounded(path, t.Container, m.TextEncoding)
	if local, ok := pickLocalLyrics(t.ID, candidates); ok {
		// The text is in hand either way: a cache write that fails (a busy WAL writer, a
		// read-only database) costs the next play one more read, not the lyrics.
		_ = s.storeLyrics(ctx, t, path, local)
		return local, nil
	}
	return s.onlineLyrics(ctx, t, Lyrics{})
}

// keepCachedLyrics decides what a read failure means for the caller: lyrics already
// on file are worth serving even though they may be stale, and only a track with
// nothing cached surfaces the error (which the API turns into a retryable 503).
func (s *Service) keepCachedLyrics(cached Lyrics, err error) error {
	if len(cached.Lines) > 0 {
		return nil
	}
	return err
}

// lyricsCacheState says whether a cached row answers the request as it stands.
type lyricsCacheState int

const (
	// lyricsNeedLookup has no usable row: read every level from scratch.
	lyricsNeedLookup lyricsCacheState = iota
	// lyricsCached serves the row.
	lyricsCached
	// lyricsCachedOnlineDue serves the row for text but the online level is due, so
	// a song that was simply missing from the database can be found later.
	lyricsCachedOnlineDue
)

// cachedLyrics reads the row and decides whether it still describes the file. An
// embedded result is tied to the audio file's mtime and size; a sidecar result to the
// sidecar's; a negative result additionally yields to a sidecar added afterwards.
func (s *Service) cachedLyrics(t Track) (Lyrics, lyricsCacheState) {
	var source, text, linesJSON, providerID string
	var synced int
	var mtime, size, updated, fetched int64
	err := s.db.QueryRow(`SELECT source,synced,text,lines,source_mtime_ns,source_size,updated_at,
		provider_id,fetched_at FROM track_lyrics WHERE track_id=?`, t.ID).
		Scan(&source, &synced, &text, &linesJSON, &mtime, &size, &updated, &providerID, &fetched)
	if errors.Is(err, sql.ErrNoRows) {
		return Lyrics{}, lyricsNeedLookup
	}
	if err != nil {
		return Lyrics{}, lyricsNeedLookup
	}
	out := Lyrics{TrackID: t.ID, Source: source, Synced: synced == 1, Text: text,
		UpdatedAt: updated, ProviderID: providerID, FetchedAt: fetched}
	hasSidecar := func() bool {
		_, ok := media.SidecarLyricsPath(t.Path)
		return ok
	}
	switch source {
	case lyricsSourceEmbedded, lyricsSourceOnline:
		// The text belongs to this file, so a changed file invalidates it. A row whose
		// file identity the scan never recorded is re-read rather than trusted.
		if t.MtimeNS == 0 || t.Size == 0 || mtime != t.MtimeNS || size != t.Size {
			return Lyrics{}, lyricsNeedLookup
		}
	case lyricsSourceNone, lyricsSourcePending:
		// An empty answer is the delicate one: it must expire when the file changes or a
		// sidecar shows up, and it must not turn into a request per play for a track whose
		// identity the scan could not record (a cue split has no per-file mtime of its own).
		if t.MtimeNS != 0 && t.Size != 0 && (mtime != t.MtimeNS || size != t.Size) {
			return Lyrics{}, lyricsNeedLookup
		}
		if hasSidecar() {
			return Lyrics{}, lyricsNeedLookup
		}
		if s.lyricsRetryDue(source, fetched) {
			return out, lyricsCachedOnlineDue
		}
		out.Lines = []LyricsLine{}
		return out, lyricsCached
	case lyricsSourceSidecar:
		p, ok := media.SidecarLyricsPath(t.Path)
		if !ok {
			return Lyrics{}, lyricsNeedLookup
		}
		st, err := os.Stat(p)
		if err != nil || st.Size() != size || st.ModTime().UnixNano() != mtime {
			return Lyrics{}, lyricsNeedLookup
		}
	default:
		return Lyrics{}, lyricsNeedLookup
	}
	var lines []LyricsLine
	if err := json.Unmarshal([]byte(linesJSON), &lines); err != nil {
		return Lyrics{}, lyricsNeedLookup
	}
	if lines == nil {
		lines = []LyricsLine{}
	}
	out.Lines = lines
	return out, lyricsCached
}

// lyricsRetryDue spaces out repeat questions to the provider: a failure is retried
// after a day, a confirmed miss after a month. Without a provider there is nothing to
// retry, so a negative result simply stands until the file or a sidecar changes.
func (s *Service) lyricsRetryDue(source string, fetchedAt int64) bool {
	if !s.lyricsEnabled() || fetchedAt <= 0 {
		return false
	}
	wait := lyricsFailureRetry
	if source == lyricsSourceNone {
		wait = lyricsMissRetry
	}
	return time.Now().Unix()-fetchedAt >= int64(wait.Seconds())
}

func (s *Service) lyricsEnabled() bool {
	s.lyricsMu.Lock()
	defer s.lyricsMu.Unlock()
	return s.lyrics.Online
}

// LyricsOnlineEnabled reports whether the provider may be asked at all. The maintenance page shows it
// beside the cache so a queue of pending lookups reads as "online fetch is off" rather than a stall.
func (s *Service) LyricsOnlineEnabled() bool { return s.lyricsEnabled() }

// SetLyricsOptions configures the online level. Calling it replaces any provider built
// from the previous settings, so an operator changing the base URL or the User-Agent
// does not need a restart of the library service.
func (s *Service) SetLyricsOptions(o LyricsOptions) {
	s.lyricsMu.Lock()
	defer s.lyricsMu.Unlock()
	s.lyrics = o
	s.lyricsClient = nil
}

// lyricsProvider returns the shared client, creating it on first use so an instance
// that never plays a track without local lyrics opens no connection to anyone.
func (s *Service) lyricsProvider() (*lrclib.Client, bool) {
	s.lyricsMu.Lock()
	defer s.lyricsMu.Unlock()
	if !s.lyrics.Online {
		return nil, false
	}
	if s.lyricsClient == nil {
		s.lyricsClient = lrclib.New(lrclib.Options{
			Base: s.lyrics.Base, UserAgent: s.lyrics.UserAgent,
			Gap: s.lyrics.Gap, Timeout: s.lyrics.Timeout, HTTPClient: s.lyrics.HTTPClient,
		})
	}
	return s.lyricsClient, true
}

// onlineLyrics asks the provider about one track and caches whatever the answer was.
// A provider error never reaches the caller: playback must not depend on a third-party
// service, so the terminal gets the empty result and the row records why.
func (s *Service) onlineLyrics(ctx context.Context, t Track, cached Lyrics) (Lyrics, error) {
	now := time.Now().Unix()
	out := Lyrics{TrackID: t.ID, Source: lyricsSourceNone, Lines: []LyricsLine{}, UpdatedAt: now}
	client, ok := s.lyricsProvider()
	if !ok || strings.TrimSpace(t.Title) == "" || lyricsArtist(t) == "" {
		// No provider, or nothing to match on: this is the final answer for now, so
		// fetched_at stays 0 and the row is not retried on a timer.
		out.FetchedAt = 0
		return out, s.storeLyrics(ctx, t, "", out)
	}
	path, err := s.PlaybackPath(t.ID)
	if err == nil {
		// Ask inside a bounded window: the request sits behind the pacing gap, and a
		// player that moved on should not wait for the answer.
		callCtx, cancel := context.WithTimeout(ctx, lyricsOnlineDeadline)
		defer cancel()
		entry, err := client.Lookup(callCtx, lrclib.Query{
			Artist: lyricsArtist(t), Title: t.Title, Album: t.Album, Duration: lrclibSeconds(t.DurationMS),
		})
		if err == nil {
			if hit, ok := pickOnlineLyrics(t.ID, entry); ok {
				hit.FetchedAt = now
				hit.ProviderID = strconv.FormatInt(entry.ID, 10)
				return hit, s.storeLyrics(ctx, t, path, hit)
			}
			err = lrclib.ErrNotFound
		}
		out.FetchedAt = now
		if errors.Is(err, lrclib.ErrNotFound) {
			return out, s.storeLyrics(ctx, t, path, out)
		}
		out.Source = lyricsSourcePending
		return out, s.storeLyrics(ctx, t, path, out)
	}
	// The share went away mid-request: keep whatever was cached rather than
	// recording a miss for a file that could not be identified.
	if len(cached.Lines) > 0 {
		return cached, nil
	}
	return out, s.storeLyrics(ctx, t, "", out)
}

// lyricsArtist names the track for the provider. A recording that carries only an album
// artist — a classical or compilation release where the performer sits on the album — is
// still findable, so the query walks the credits from most to least specific instead of
// giving up on a missing per-track artist.
func lyricsArtist(t Track) string {
	for _, cand := range []string{t.Artist, t.AlbumArtist, t.Composer} {
		if name := strings.TrimSpace(cand); name != "" {
			return name
		}
	}
	return ""
}

// lrclibSeconds rounds a container duration to whole seconds, the unit the provider
// matches on. Half-second padding avoids dropping a track the encoder reported as
// 3:59.6 while the entry says 240.
func lrclibSeconds(ms int) int {
	if ms <= 0 {
		return 0
	}
	return int((ms + 500) / 1000)
}

type lyricsVariant struct {
	source, kind, text string
	synced             bool
}

// pickOnlineLyrics takes the richest form the entry carries. Word timing is preferred,
// but a document the converter cannot read must not cost the line timing too, so each
// variant is parsed and the first usable one wins.
func pickOnlineLyrics(trackID string, entry lrclib.Lyrics) (Lyrics, bool) {
	variants := make([]lyricsVariant, 0, 3)
	if strings.TrimSpace(entry.File) != "" {
		variants = append(variants, lyricsVariant{lyricsSourceOnline, "lrclib-file", entry.File, true})
	}
	if strings.TrimSpace(entry.Synced) != "" {
		variants = append(variants, lyricsVariant{lyricsSourceOnline, "lrc", entry.Synced, true})
	}
	if strings.TrimSpace(entry.Plain) != "" {
		variants = append(variants, lyricsVariant{lyricsSourceOnline, "lrc", entry.Plain, false})
	}
	for _, v := range variants {
		if len(v.text) > maxCachedLyricsBytes {
			continue
		}
		text := v.text
		if v.kind != "lrc" {
			normalized, ok := media.NormalizeLyricsText(v.kind, v.text)
			if !ok {
				continue
			}
			text = normalized
		}
		lines, synced := parseLyricsText(text)
		if len(lines) == 0 {
			continue
		}
		return Lyrics{TrackID: trackID, Source: v.source, Synced: v.synced && synced,
			Text: text, Lines: lines, UpdatedAt: time.Now().Unix()}, true
	}
	return Lyrics{}, false
}

// pickLocalLyrics applies the same preference between the embedded and sidecar texts:
// synchronised beats plain, and an earlier level wins over a later one when both are
// the same kind, because the file the user shipped is more trustworthy than a guess.
func pickLocalLyrics(trackID string, candidates []lyricCandidate) (Lyrics, bool) {
	var plain *Lyrics
	for i := range candidates {
		lines, synced := parseLyricsText(candidates[i].text)
		if len(lines) == 0 {
			continue
		}
		out := Lyrics{TrackID: trackID, Source: candidates[i].source, Synced: synced,
			Text: candidates[i].text, Lines: lines, UpdatedAt: time.Now().Unix()}
		if synced {
			return out, true
		}
		if plain == nil {
			plain = &out
		}
	}
	if plain != nil {
		return *plain, true
	}
	return Lyrics{}, false
}

type lyricCandidate struct{ source, text string }

// extractLyricsBounded reads embedded and sidecar lyrics off the source mount with a
// hard deadline so a stalled network share cannot hang the request (and pile up
// goroutines) indefinitely. A late read is simply discarded.
func extractLyricsBounded(path, container, encoding string) []lyricCandidate {
	done := make(chan []lyricCandidate, 1)
	go func() {
		var c []lyricCandidate
		if text, err := media.ReadEmbeddedLyrics(path, container, encoding); err == nil && strings.TrimSpace(text) != "" {
			c = append(c, lyricCandidate{"embedded", text})
		}
		if text, err := media.ReadSidecarLyrics(path, encoding); err == nil && strings.TrimSpace(text) != "" {
			c = append(c, lyricCandidate{"sidecar", text})
		}
		done <- c
	}()
	select {
	case c := <-done:
		return c
	case <-time.After(lyricsLocalDeadline):
		return nil
	}
}

func (s *Service) storeLyrics(ctx context.Context, t Track, path string, l Lyrics) error {
	mtime, size := t.MtimeNS, t.Size
	if l.Source == lyricsSourceSidecar {
		if p, ok := media.SidecarLyricsPath(path); ok {
			if st, err := os.Stat(p); err == nil {
				mtime, size = st.ModTime().UnixNano(), st.Size()
			}
		}
	}
	lines, err := json.Marshal(l.Lines)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO track_lyrics
		(track_id,source,synced,text,lines,source_mtime_ns,source_size,updated_at,provider_id,fetched_at)
		VALUES(?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(track_id) DO UPDATE SET source=excluded.source,synced=excluded.synced,
		text=excluded.text,lines=excluded.lines,source_mtime_ns=excluded.source_mtime_ns,
		source_size=excluded.source_size,updated_at=excluded.updated_at,
		provider_id=excluded.provider_id,fetched_at=excluded.fetched_at`,
		t.ID, l.Source, boolInt(l.Synced), l.Text, string(lines), mtime, size, l.UpdatedAt,
		l.ProviderID, l.FetchedAt)
	return err
}

// parseLyricsText turns LRC (optionally enhanced with per-word tags) into display
// lines. The second result reports whether any timestamp was found: a text with no
// timing is still worth showing, but the terminal scrolls it instead of following the
// song.
func parseLyricsText(raw string) ([]LyricsLine, bool) {
	raw = strings.TrimPrefix(raw, "\ufeff")
	offset := 0
	if m := lrcOffsetRe.FindStringSubmatch(raw); m != nil {
		offset, _ = strconv.Atoi(m[1])
	}
	var timed []LyricsLine
	var plain []string
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "" || lrcMetaRe.MatchString(line) {
			continue
		}
		var times []int64
		rest := line
		for {
			m := lrcTimeRe.FindStringSubmatch(rest)
			if m == nil {
				break
			}
			rest = rest[len(m[0]):]
			ms, ok := lrcStampMS(m[1], m[2], m[3], offset)
			if !ok {
				continue
			}
			times = append(times, ms)
		}
		words, wordTimes := parseLyricsWords(rest, offset)
		text := lrcWordTimeRe.ReplaceAllString(rest, "")
		text = lrcAnyTimeRe.ReplaceAllString(text, "")
		text = strings.TrimSpace(spaceRunRe.ReplaceAllString(text, " "))
		if len(times) > 0 {
			for j, ms := range times {
				// Word timing belongs to one rendering of the line. A line tagged twice
				// ("[00:01.00][00:03.50]") is the same text in two places, and the word
				// stamps only describe the first, so the repeat carries line timing alone
				// rather than a list of instants that never happened.
				line := LyricsLine{TimeMS: ms, Start: ms, Text: text}
				if j == 0 {
					line.Words = words
				}
				timed = append(timed, line)
			}
		} else if len(wordTimes) > 0 {
			// A word-tagged line whose line tag was missing still has timing.
			timed = append(timed, LyricsLine{TimeMS: wordTimes[0], Start: wordTimes[0], Text: text, Words: words})
		} else if text != "" && !strings.HasPrefix(text, "[") {
			plain = append(plain, text)
		}
	}
	if len(timed) > 0 {
		sort.SliceStable(timed, func(i, j int) bool { return timed[i].TimeMS < timed[j].TimeMS })
		if len(timed) > maxLyricsLines {
			timed = timed[:maxLyricsLines]
		}
		return timed, true
	}
	lines := make([]LyricsLine, 0, len(plain))
	for _, text := range plain {
		lines = append(lines, LyricsLine{Text: text})
	}
	if len(lines) > maxLyricsLines {
		lines = lines[:maxLyricsLines]
	}
	return lines, false
}

// lrcStampMS converts one timestamp tag to milliseconds. A one-digit fraction is
// tenths and a two-digit one hundredths, which is how both LRC dialects are written in
// the wild; seconds over 59 mark a malformed tag and the line is skipped instead of
// shifting every later line.
func lrcStampMS(minutesRaw, secondsRaw, fracRaw string, offset int) (int64, bool) {
	minutes, err := strconv.Atoi(minutesRaw)
	if err != nil {
		return 0, false
	}
	seconds, err := strconv.Atoi(secondsRaw)
	if err != nil || seconds > 59 {
		return 0, false
	}
	frac := 0
	if fracRaw != "" {
		frac, err = strconv.Atoi(fracRaw)
		if err != nil {
			return 0, false
		}
		switch len(fracRaw) {
		case 1:
			frac *= 100
		case 2:
			frac *= 10
		}
	}
	ms := int64(minutes)*60000 + int64(seconds)*1000 + int64(frac) + int64(offset)
	if ms < 0 {
		ms = 0
	}
	return ms, true
}

// parseLyricsWords reads the enhanced-LRC word tags of one line. Each word runs until
// the next tag and inherits that tag's instant as its end, which is the only end time
// the format implies; the last word is left open. The starts are returned as well
// because a line carrying several line-level timestamps shares one word list.
func parseLyricsWords(rest string, offset int) ([]LyricsWord, []int64) {
	locs := lrcWordTimeRe.FindAllStringSubmatchIndex(rest, -1)
	if len(locs) == 0 {
		return nil, nil
	}
	starts := make([]int64, 0, len(locs))
	words := make([]LyricsWord, 0, len(locs))
	for i, loc := range locs {
		ms, ok := lrcStampMS(rest[loc[2]:loc[3]], rest[loc[4]:loc[5]], sliceRange(rest, loc[6], loc[7]), offset)
		if !ok {
			continue
		}
		if len(starts) > 0 {
			words[len(words)-1].End = ms
		}
		end := len(rest)
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		value := rest[loc[1]:end]
		if value == "" {
			continue
		}
		starts = append(starts, ms)
		words = append(words, LyricsWord{Start: ms, Value: value})
	}
	if len(words) == 0 {
		return nil, nil
	}
	return words, starts
}

// sliceRange reads an optional capture group, which is reported as -1 indexes when the
// fraction was absent.
func sliceRange(s string, from, to int) string {
	if from < 0 || to < 0 {
		return ""
	}
	return s[from:to]
}
