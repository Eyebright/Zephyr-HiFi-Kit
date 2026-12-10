package media

import "testing"

// A sheet is the track list of an image album, so a row lost here is a song the user
// cannot select. Two ways this file used to lose one: an INDEX written as ":75" (one frame
// past the second, which CDDB and several rippers emit) failed the range check, and the
// pass that drops index-less tracks wrote its result through a range copy, so the stored
// slice kept its length and the compacted tail left the last track of the sheet duplicated.
func TestParseCueKeepsTracksWhoseIndexRollsOverAndDropsIndexlessOnes(t *testing.T) {
	text := "TITLE \"Rollover\"\nFILE \"image.wav\" WAVE\n" +
		"  TRACK 01 AUDIO\n    TITLE \"One\"\n    INDEX 01 00:00:00\n" +
		"  TRACK 02 AUDIO\n    TITLE \"Two\"\n    INDEX 01 00:01:75\n" +
		"  TRACK 03 AUDIO\n    TITLE \"Three\"\n" +
		"  TRACK 04 AUDIO\n    TITLE \"Four\"\n    INDEX 01 00:03:00\n"
	sheet, err := ParseCue(text)
	if err != nil {
		t.Fatal(err)
	}
	tracks := sheet.Files[0].Tracks
	if len(tracks) != 3 {
		t.Fatalf("tracks = %+v, want the three that declare an index", tracks)
	}
	for i, want := range []int{1, 2, 4} {
		if tracks[i].Number != want {
			t.Fatalf("tracks[%d] = %+v, want track %02d", i, tracks[i], want)
		}
	}
	// 00:01:75 is the frame after the last of one second, which is 00:02:00 = 150 frames.
	if tracks[1].StartFrames != 150 {
		t.Fatalf("rollover start = %d, want 150", tracks[1].StartFrames)
	}
	if tracks[2].StartFrames != 225 || tracks[2].Title != "Four" {
		t.Fatalf("last track = %+v, the tail must not be duplicated or shifted", tracks[2])
	}
	seen := map[int]bool{}
	for _, tr := range tracks {
		if seen[tr.Number] {
			t.Fatalf("track %d appears twice in %+v", tr.Number, tracks)
		}
		seen[tr.Number] = true
	}
}

func TestCueTimeBounds(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want int
		ok   bool
	}{
		{"00:00:00", 0, true},
		{"00:02:37", 187, true},
		{"00:01:75", 150, true}, // tolerated rollover, not a dropped track
		{"00:01:76", 0, false},  // past the rollover there is no sane reading
		{"01:59:74", 8999, true},
		{"01:60:00", 0, false},
		{"00:02", 0, false},
	} {
		got, ok := cueTime(tc.in)
		if ok != tc.ok || (ok && got != tc.want) {
			t.Errorf("cueTime(%q) = %d, %v want %d, %v", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}
