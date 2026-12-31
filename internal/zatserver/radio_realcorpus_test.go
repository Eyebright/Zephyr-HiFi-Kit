package zatserver

import (
	"fmt"
	"math/rand"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"hifihub/server/internal/library"
	"hifihub/server/internal/store"
)

// Runs the picker against a copy of a real library. The synthetic corpus in the survey
// could only say the arithmetic holds; whether the pool is big enough, whether the
// anti-cluster windows ever bind on a real artist distribution, and how much of a real
// library one session's fixed slice covers are only answerable on real rows. Skipped
// unless HIFIHUB_REAL_DB points at a snapshot, so CI never needs a library.
func TestRadioRealCorpusAudit(t *testing.T) {
	path := os.Getenv("HIFIHUB_REAL_DB")
	if path == "" {
		t.Skip("需要 HIFIHUB_REAL_DB 指向真实曲库库档副本")
	}
	st, err := store.Open(path)
	if err != nil {
		t.Fatalf("open copy: %v", err)
	}
	defer st.DB.Close()
	lib := library.New(st, nil, "", t.TempDir())

	profile := radioCorpusProfile(t, st)
	t.Logf("曲目 %d，可播候选池 %d（%.1f%%），不可解码 %d，重复行 %d，零时长 %d，未挂载源 %d",
		profile.total, profile.pool, pct(profile.pool, profile.total),
		profile.undecodable, profile.dups, profile.zeroDur, profile.unmounted)
	t.Logf("藝人 %d，專輯 %d，流派值 %d，90 天内播放史 %d 行，曲目收藏 %d 条",
		profile.artists, profile.albums, profile.genres, profile.history, profile.favorites)
	t.Logf("候选池总时长 %.1f 小时，平均曲长 %.0f 秒", float64(profile.poolMS)/3.6e6,
		float64(profile.poolMS)/max(1, float64(profile.pool))/1000)
	t.Logf("集中度：頭部藝人 %q 佔池 %.1f%%（%d 首），頭部專輯佔池 %.1f%%（%d 首）",
		profile.topArtist, pct(profile.topArtistN, profile.pool), profile.topArtistN,
		pct(profile.topAlbumN, profile.pool), profile.topAlbumN)
	t.Logf("反扎堆的盲区：池内無藝人 %d 首（%.1f%%）、無專輯 %d 首（%.1f%%）、無流派 %d 首（%.1f%%）",
		profile.noArtist, pct(profile.noArtist, profile.pool), profile.noAlbum,
		pct(profile.noAlbum, profile.pool), profile.noGenre, pct(profile.noGenre, profile.pool))

	radioResetPicks(t, st)
	cands, err := lib.RadioCandidates("audit-seed", library.RadioScope{}, library.RadioPoolMax)
	if err != nil {
		t.Fatalf("candidates: %v", err)
	}
	t.Logf("一次补队读到 %d 行（RadioPoolMax=%d），即整个会话只在候选池 %.1f%% 的固定切片里选曲",
		len(cands), library.RadioPoolMax, pct(len(cands), profile.pool))
	again, err := lib.RadioCandidates("audit-seed", library.RadioScope{}, library.RadioPoolMax)
	if err != nil || len(again) != len(cands) || again[0].ID != cands[0].ID {
		t.Fatalf("同 seed 重读应给出同一切片：%v", err)
	}
	other, err := lib.RadioCandidates("other-seed", library.RadioScope{}, library.RadioPoolMax)
	if err != nil {
		t.Fatalf("other seed: %v", err)
	}
	inSlice := map[string]bool{}
	for _, c := range cands {
		inSlice[c.ID] = true
	}
	shared := 0
	for _, c := range other {
		if inSlice[c.ID] {
			shared++
		}
	}
	t.Logf("换一个 seed 的切片只重叠 %d/%d 行：会话换种子等于换一片曲库", shared, len(other))

	radioFloat64 = rand.New(rand.NewSource(20261231)).Float64
	// The main run is shaped like production: `enqueueManyDevice` keeps the played prefix,
	// and radioScoreAll hard-excludes every id in the queue list, so a live session never
	// repeats until the slice runs out. The trimmed window is the sensitivity case below.
	report := radioRunBatches(t, st, lib, cands, auditBatches, 0, 5, true)
	t.Logf("长跑 %d 批（%d 首，覆盖播放 %.1f 小时）：不足整批 %d 批，候选见底于第 %d 批",
		report.batches, report.served, report.hours, report.shortBatches, report.emptyBatch)
	repeatLine := fmt.Sprintf("第 %d 首出现首次重复，重复共 %d 首（%.1f%%）",
		report.firstRepeatAt, report.repeats, pct(report.repeats, report.served))
	if report.repeats == 0 {
		repeatLine = "一次也没有重复——队列整段保留时已排入的行被硬排除，这是应当的结果"
	}
	t.Logf("去重：服务过 %d 个不同曲目，%s", report.distinct, repeatLine)
	t.Logf("反扎堆（只算有名有姓的行）：同藝人相邻间隔最小 %d 首、中位 %d 首，落在 %d 首间隔窗内的有 %d 次（同批内 %d 次、跨批 %d 次）；同專輯最小 %d 首；最長連續同藝人 %d 首；服务里有藝人名的 %d/%d 首、有專輯名的 %d/%d 首",
		report.artistGapMin, report.artistGapMedian, radioArtistSpacing, report.tightGaps,
		report.tightSameBatch, report.tightCrossBatch,
		report.albumGapMin, report.longestRun,
		report.served-report.noArtist, report.served, report.served-report.noAlbum, report.served)
	t.Logf("放宽标记：带 loose 的 %d 首（占服务首数 %.1f%%），即真库上反扎堆几乎不必让步",
		report.looseBatches, pct(report.looseBatches, report.served))
	t.Logf("新曲配额：目标 %d%%，按首数实际 unheard %.1f%%；冷却标记 %d 首（%.1f%%）",
		radioFreshShare, pct(report.fresh, report.served), report.cooled, pct(report.cooled, report.served))
	t.Logf("理由 token：%s", report.tokenLine())
	t.Logf("每次补队真读一次候选（池 %d 行）：%s", profile.pool, report.latency())

	// The slice is fixed for the session's life, so what matters long-run is how many of
	// its rows a listener actually reaches before the sampler starts recycling. window is
	// the queue the picker must avoid: 0 is production, where every row ever served stays in
	// the list and is therefore excluded; radioReasonKeep models a client that drops played
	// rows, which shrinks the exclusion set and lets the same rows come back around.
	t.Logf("多样性扫描（%d 批 = %d 首，切片 %d 行，真池 %d 行）：", auditBatches, auditBatches*radioBatch, len(cands), profile.pool)
	for _, novelty := range []int{0, 5, 10} {
		for _, window := range []int{radioReasonKeep, 0} {
			kind := fmt.Sprintf("裁窗 %d 行", window)
			if window == 0 {
				kind = "保留全部"
			}
			r := radioRunBatches(t, st, lib, cands, auditBatches, window, novelty, false)
			t.Logf("novelty=%d %-10s：不同曲目 %d/%d（%.1f%%），重复 %d 首（%.1f%%），冷却标记 %.1f%%，见底于第 %d 批",
				novelty, kind, r.distinct, len(cands), pct(r.distinct, len(cands)), r.repeats, pct(r.repeats, r.served),
				pct(r.cooled, r.served), r.emptyBatch)
		}
	}

	radioCorpusScopes(t, lib, cands, profile.pool)
}

// auditBatches is five tracks a batch over roughly four days of continuous listening —
// long enough to see whether the session keeps finding new rows.
const auditBatches = 240

type radioCorpusStats struct {
	total, pool, undecodable, dups, zeroDur, unmounted int
	artists, albums, genres, history, favorites        int
	noArtist, noAlbum, noGenre                         int
	poolMS                                             int64
	topArtist                                          string
	topArtistN, topAlbumN                              int
}

const radioPoolWhere = `decodable=1 AND dup_of='' AND duration_ms>0
	AND COALESCE((SELECT m.status FROM mounts m WHERE m.id=tracks.source_id),'')<>'unmounted'`

func radioCorpusProfile(t *testing.T, st *store.Store) radioCorpusStats {
	t.Helper()
	var p radioCorpusStats
	scan := func(dst any, q string, args ...any) {
		if err := st.DB.QueryRow(q, args...).Scan(dst); err != nil {
			t.Fatalf("profile %q: %v", q, err)
		}
	}
	scan(&p.total, `SELECT COUNT(*) FROM tracks`)
	scan(&p.pool, `SELECT COUNT(*) FROM tracks WHERE `+radioPoolWhere)
	scan(&p.poolMS, `SELECT COALESCE(SUM(duration_ms),0) FROM tracks WHERE `+radioPoolWhere)
	scan(&p.undecodable, `SELECT COUNT(*) FROM tracks WHERE decodable=0`)
	scan(&p.dups, `SELECT COUNT(*) FROM tracks WHERE dup_of<>''`)
	scan(&p.zeroDur, `SELECT COUNT(*) FROM tracks WHERE duration_ms=0`)
	scan(&p.unmounted, `SELECT COUNT(*) FROM tracks WHERE COALESCE((SELECT m.status FROM mounts m WHERE m.id=tracks.source_id),'')='unmounted'`)
	scan(&p.artists, `SELECT COUNT(DISTINCT album_artist) FROM tracks WHERE album_artist<>'' AND `+radioPoolWhere)
	scan(&p.albums, `SELECT COUNT(DISTINCT album) FROM tracks WHERE album<>'' AND `+radioPoolWhere)
	scan(&p.genres, `SELECT COUNT(DISTINCT genre) FROM tracks WHERE genre<>'' AND `+radioPoolWhere)
	// The blind spots of the anti-cluster rules: a row with no artist name cannot be held
	// apart from the next row by that artist, so its share of the pool is the share the
	// spacing rule is silent about.
	scan(&p.noArtist, `SELECT COUNT(*) FROM tracks WHERE album_artist='' AND `+radioPoolWhere)
	scan(&p.noAlbum, `SELECT COUNT(*) FROM tracks WHERE album='' AND `+radioPoolWhere)
	scan(&p.noGenre, `SELECT COUNT(*) FROM tracks WHERE genre='' AND `+radioPoolWhere)
	scan(&p.history, `SELECT COUNT(*) FROM play_history WHERE started_at>=?`, time.Now().Add(-90*24*time.Hour).Unix())
	scan(&p.favorites, `SELECT COUNT(*) FROM favorites WHERE kind='track'`)
	scan(&p.topArtistN, `SELECT COUNT(*) FROM tracks WHERE album_artist=(
		SELECT album_artist FROM tracks WHERE album_artist<>'' AND `+radioPoolWhere+`
		GROUP BY album_artist ORDER BY COUNT(*) DESC LIMIT 1) AND `+radioPoolWhere)
	scan(&p.topArtist, `SELECT album_artist FROM tracks WHERE album_artist<>'' AND `+radioPoolWhere+`
		GROUP BY album_artist ORDER BY COUNT(*) DESC LIMIT 1`)
	scan(&p.topAlbumN, `SELECT COUNT(*) FROM tracks WHERE album=(
		SELECT album FROM tracks WHERE album<>'' AND `+radioPoolWhere+`
		GROUP BY album ORDER BY COUNT(*) DESC LIMIT 1) AND `+radioPoolWhere)
	return p
}

type radioRunReport struct {
	batches, served, shortBatches, emptyBatch  int
	artistGapMin, artistGapMedian, albumGapMin int
	looseBatches, cooled, repeats, longestRun  int
	tightGaps, firstRepeatAt, distinct         int
	tightSameBatch, tightCrossBatch            int
	noArtist, noAlbum, fresh                   int
	hours                                      float64
	tokens                                     map[string]int
	readMS, chainMS                            []int64
}

// radioLatency summarizes the cost of one top-up the way the console pays it: the
// candidate read, then scoring and sampling on top of it. Only a real library answers
// whether ORDER BY library_shuffle over tens of thousands of rows is cheap enough to run
// on every fill.
func (r radioRunReport) latency() string {
	format := func(list []int64) string {
		if len(list) == 0 {
			return "无取样"
		}
		copied := append([]int64(nil), list...)
		sort.Slice(copied, func(i, j int) bool { return copied[i] < copied[j] })
		var sum int64
		for _, v := range copied {
			sum += v
		}
		return fmt.Sprintf("中位 %dms、p95 %dms、最大 %dms、均值 %dms", copied[len(copied)/2],
			copied[(len(copied)-1)*95/100], copied[len(copied)-1], sum/int64(len(copied)))
	}
	return fmt.Sprintf("候选读取 %s；打分与抽样 %s", format(r.readMS), format(r.chainMS))
}

func (r radioRunReport) tokenLine() string {
	type kv struct {
		n int
		k string
	}
	list := make([]kv, 0, len(r.tokens))
	for k, v := range r.tokens {
		list = append(list, kv{v, k})
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].n != list[j].n {
			return list[i].n > list[j].n
		}
		return list[i].k < list[j].k
	})
	parts := make([]string, 0, len(list))
	for _, e := range list {
		parts = append(parts, fmt.Sprintf("%s=%d", e.k, e.n))
	}
	return strings.Join(parts, " ")
}

// radioRunBatches replays radioTopUp's chain batch after batch. window is how much of the
// queue the picker has to avoid: 0 keeps every row served so far, which is what the device
// queue does, and a smaller number models a client that drops played rows. The clock
// advances by the served rows' real durations, so the cooldown curve sees the time a
// listener would spend.
func radioRunBatches(t *testing.T, st *store.Store, lib *library.Service, slice []library.RadioCandidate, batches, window, novelty int, refetch bool) radioRunReport {
	t.Helper()
	// A production snapshot has never served radio, and a rerun must not inherit the
	// previous pass's cooldown marks — otherwise the next config measures the last one.
	radioResetPicks(t, st)
	// The same applies to a slice held in memory instead of refetched: production reads
	// last_radio_pick_at back on every fill, so a reused slice has to carry its own marks or
	// the cooldown curve stays invisible for the whole run.
	rowIndex := map[string]int{}
	for i := range slice {
		slice[i].LastPicked = 0
		rowIndex[slice[i].ID] = i
	}
	sess := radioSessionFor(radioAnchor{
		SourceID: slice[0].SourceID, Artist: slice[0].Artist, Album: slice[0].Album,
		Genres: slice[0].Genre, DurMS: slice[0].DurationMS,
	})
	sess.AnchorID, sess.Novelty, sess.Seed = slice[0].ID, novelty, "audit-seed"
	now := time.Now().Unix()
	var played int64
	queued := []string{slice[0].ID}
	out := radioRunReport{tokens: map[string]int{}, batches: batches}
	artistAt := map[string][]radioPos{}
	albumAt := map[string][]radioPos{}
	seen := map[string]bool{}
	var artists []string
	for b := 0; b < batches; b++ {
		pool := slice
		if refetch {
			started := time.Now()
			got, err := lib.RadioCandidates(sess.Seed, library.RadioScope{}, library.RadioPoolMax)
			if err != nil {
				t.Fatalf("refetch: %v", err)
			}
			out.readMS = append(out.readMS, time.Since(started).Milliseconds())
			pool = got
		}
		chain := time.Now()
		scored := radioScoreAll(pool, sess, queued, now)
		if len(scored) == 0 {
			out.emptyBatch = b + 1
			out.batches = b
			break
		}
		picked := radioSample(scored, radioBatch, radioArtistCap(radioBatch, sess.Frac), sess, radioFloat64)
		if refetch {
			out.chainMS = append(out.chainMS, time.Since(chain).Milliseconds())
		}
		if len(picked) == 0 {
			out.emptyBatch = b + 1
			out.batches = b
			break
		}
		if len(picked) < radioBatch {
			out.shortBatches++
		}
		ids := make([]string, 0, len(picked))
		var batchMS int64
		for _, p := range picked {
			ids = append(ids, p.ID)
			out.served++
			batchMS += int64(p.DurationMS)
			played += int64(p.DurationMS)
			if p.Fresh {
				out.fresh++
			}
			for _, tok := range strings.Split(p.Reason, "|") {
				if tok != "" {
					out.tokens[tok]++
				}
			}
			if strings.Contains(p.Reason, "cooling") {
				out.cooled++
			}
			if strings.Contains(p.Reason, "loose") {
				out.looseBatches++
			}
			if seen[p.ID] {
				out.repeats++
				if out.firstRepeatAt == 0 {
					out.firstRepeatAt = out.served
				}
			} else {
				out.distinct++
			}
			if p.Artist == "" {
				out.noArtist++
			}
			if p.Album == "" {
				out.noAlbum++
			}
			seen[p.ID] = true
			artists = append(artists, p.Artist)
			artistAt[p.Artist] = append(artistAt[p.Artist], radioPos{at: out.served, batch: b})
			albumAt[p.Album] = append(albumAt[p.Album], radioPos{at: out.served, batch: b})
		}
		if err := lib.MarkRadioPicks(ids, now); err != nil {
			t.Fatalf("mark picks: %v", err)
		}
		if !refetch {
			for _, p := range picked {
				if i, ok := rowIndex[p.ID]; ok {
					slice[i].LastPicked = now
				}
			}
		}
		sess.Served += len(picked)
		sess.LastArtists = radioTailWindow(sess.LastArtists, picked, radioArtistSpacing, func(p radioPick) string { return p.Artist })
		sess.LastAlbums = radioTailWindow(sess.LastAlbums, picked, radioGap, func(p radioPick) string { return p.Album })
		radioRecordReasons(sess, picked)
		sess.LastTopUp, sess.UpdatedAt, sess.LastErr = now, now, ""
		queued = append(queued, ids...)
		if window > 0 && len(queued) > window {
			queued = queued[len(queued)-window:]
		}
		now += batchMS / 1000
	}
	out.hours = float64(played) / 3.6e6
	out.artistGapMin, out.artistGapMedian, out.tightGaps, out.tightSameBatch, out.tightCrossBatch = radioGapStats(artistAt, radioArtistSpacing)
	out.albumGapMin, _, _, _, _ = radioGapStats(albumAt, radioGap)
	out.longestRun = radioLongestRun(artists)
	return out
}

// radioResetPicks clears the cooldown markers the picker writes, so a run starts from the
// state a fresh production library is in. It has to happen before a slice is read as well:
// RadioCandidates carries last_radio_pick_at into the row, so a slice fetched after an
// earlier pass would spend the whole run pretending it was just queued.
func radioResetPicks(t *testing.T, st *store.Store) {
	t.Helper()
	if _, err := st.DB.Exec(`UPDATE tracks SET last_radio_pick_at=0`); err != nil {
		t.Fatalf("reset pick markers: %v", err)
	}
}

// radioPos is one served row's place in the run: its index and which top-up put it there.
// The split matters because the artist spacing window is seeded from the tail of what was
// served *before* the batch, so same-artist picks inside one batch answer to the per-batch
// quota instead; counting them as spacing breaks would blame the wrong rule.
type radioPos struct {
	at, batch int
}

// radioGapStats returns the smallest and median distance between two picks of the same
// key, in served rows, plus how many of those distances fall inside the spacing rule,
// split by whether the pair came from one top-up or from two.
// Keys served once are excluded: they say nothing about spacing. Empty keys are excluded
// too, because the sampler only holds apart named artists — counting the nameless rows as
// one shared key would read as a spacing violation the rule never claimed to prevent.
func radioGapStats(at map[string][]radioPos, spacing int) (int, int, int, int, int) {
	var gaps []int
	lowest, tight, sameBatch, crossBatch := 1<<30, 0, 0, 0
	for key, pos := range at {
		if key == "" {
			continue
		}
		for i := 1; i < len(pos); i++ {
			gap := pos[i].at - pos[i-1].at
			gaps = append(gaps, gap)
			lowest = min(lowest, gap)
			if gap < spacing {
				tight++
				if pos[i].batch == pos[i-1].batch {
					sameBatch++
				} else {
					crossBatch++
				}
			}
		}
	}
	if len(gaps) == 0 {
		return 0, 0, 0, 0, 0
	}
	sort.Ints(gaps)
	return lowest, gaps[len(gaps)/2], tight, sameBatch, crossBatch
}

func radioLongestRun(artists []string) int {
	best, run := 0, 0
	var prev string
	for _, a := range artists {
		if radioSameName(a, prev) {
			run++
		} else {
			run = 1
		}
		prev = a
		best = max(best, run)
	}
	return best
}

// radioCorpusScopes checks the panel's five tiers against metadata as it really is stored:
// a tier the anchor cannot fill is disabled in the console, so the share of anchors missing
// each field is what the listener actually meets.
func radioCorpusScopes(t *testing.T, lib *library.Service, slice []library.RadioCandidate, pool int) {
	t.Helper()
	step := max(1, len(slice)/30)
	// Per tier: anchors that can fill it, anchors missing the field, and the candidate
	// counts the tier yields. A tier pinned at RadioPoolMax narrows nothing visible.
	stats := make([][3]int, 4)
	counts := make([][]int, 4)
	labels := [4]string{"source", "artist", "album", "genre"}
	names := make([][]string, 4)
	for i := 0; i < len(slice); i += step {
		c := slice[i]
		genre := library.RadioGenres(c.Genre)
		first := ""
		if len(genre) > 0 {
			first = genre[0]
		}
		cases := []library.RadioScope{
			{SourceID: c.SourceID}, {Artist: c.Artist}, {Album: c.Album}, {Genre: first},
		}
		for k, scope := range cases {
			if radioFirstNonEmpty(scope.SourceID, scope.Artist, scope.Album, scope.Genre) == "" {
				stats[k][1]++
				continue
			}
			n, err := lib.RadioCandidates("audit-seed", scope, library.RadioPoolMax)
			if err != nil {
				t.Fatalf("scope %s: %v", labels[k], err)
			}
			if len(n) == 0 {
				t.Errorf("档位 %s 有字段却读到空候选： %+v", labels[k], scope)
				continue
			}
			stats[k][0]++
			counts[k] = append(counts[k], len(n))
			names[k] = append(names[k], radioFirstNonEmpty(scope.SourceID, scope.Artist, scope.Album, scope.Genre))
		}
	}
	for k, list := range counts {
		sort.Ints(list)
		capped := 0
		for _, n := range list {
			if n >= library.RadioPoolMax {
				capped++
			}
		}
		t.Logf("範圍档 %s：%d 个锚点可用、%d 个缺字段禁用；候选数中位 %d 首（占真池 %.2f%%），最小 %d，最大 %d，%d 个锚点读满 %d 行上限即该档实际不收窄",
			labels[k], stats[k][0], stats[k][1], list[len(list)/2], pct(list[len(list)/2], pool),
			list[0], list[len(list)-1], capped, library.RadioPoolMax)
	}
	t.Logf("锚点字段缺失率：音樂源 %d/%d，藝人 %d/%d，專輯 %d/%d，流派 %d/%d（缺即面板禁用该档）",
		stats[0][1], stats[0][0]+stats[0][1], stats[1][1], stats[1][0]+stats[1][1],
		stats[2][1], stats[2][0]+stats[2][1], stats[3][1], stats[3][0]+stats[3][1])
	seen := map[string]bool{}
	var odd []string
	for _, n := range names[3] {
		if seen[n] {
			continue
		}
		seen[n] = true
		if strings.ContainsAny(n, "0123456789") || strings.Contains(n, "QQ") {
			odd = append(odd, n)
		}
	}
	if len(odd) > 0 {
		t.Logf("流派档里出现的非音乐性标签（真库把分享群号写进了 genre）：%s", strings.Join(odd, "、"))
	}
}

func pct(part, whole int) float64 {
	if whole <= 0 {
		return 0
	}
	return 100 * float64(part) / float64(whole)
}
