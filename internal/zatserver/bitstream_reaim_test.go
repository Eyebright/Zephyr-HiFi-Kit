package zatserver

import (
	"errors"
	"io"
	"testing"

	"hifihub/server/internal/decode"
	"hifihub/server/internal/library"
	"hifihub/zat"
)

// These tests pin which chain a surround disc ends up on. The machine that started this had a
// built-in sound card that only accepts 16-bit PCM, so the capability downgrade always fired, and
// the downgrade path asked the generic converter for the file. ffmpeg believed the disc's WAV
// header, and the DAC received a packed DTS stream as if it were audio. A regression here is
// inaudible in CI and loud in the room, so it is pinned at the seam instead.

// fakeDisc is a bitstream decoder as the routing sees it, recording whether it was closed.
type fakeDisc struct {
	format decode.PCMFormat
	closed bool
}

func (d *fakeDisc) Format() decode.PCMFormat { return d.format }
func (d *fakeDisc) TotalSamples() uint64     { return 22127616 }
func (d *fakeDisc) Read([]byte) (int, error) { return 0, io.EOF }
func (d *fakeDisc) Close() error             { d.closed = true; return nil }
func (d *fakeDisc) Bitstream() bool          { return true }

// fakeFile is a decoder for a source whose header describes its audio, so the generic conversion
// of it is the right answer.
type fakeFile struct{ format decode.PCMFormat }

func (d *fakeFile) Format() decode.PCMFormat { return d.format }
func (d *fakeFile) TotalSamples() uint64     { return 1000 }
func (d *fakeFile) Read([]byte) (int, error) { return 0, io.EOF }
func (d *fakeFile) Close() error             { return nil }

type conversionCall struct {
	path           string
	format         zat.Format
	rate, channels int
	start, end     uint64
}

// captureConversions stubs the two seams the downgrade can reach and returns the order they ran
// in, which is the whole assertion: a disc must never appear in the generic list.
func captureConversions(t *testing.T, out decode.PCMFormat) (generic *[]conversionCall, aims *[]decode.PCMFormat) {
	t.Helper()
	generic, aims = &[]conversionCall{}, &[]decode.PCMFormat{}
	oldWindow, oldAim := openConvertedWindow, reopenBitstream
	openConvertedWindow = func(path string, format zat.Format, rate, channels int, start, end uint64, durationMS int) (decode.Decoder, error) {
		*generic = append(*generic, conversionCall{path, format, rate, channels, start, end})
		return &fakeFile{format: out}, nil
	}
	reopenBitstream = func(dec decode.Decoder, want decode.PCMFormat) (decode.Decoder, error) {
		*aims = append(*aims, want)
		return &fakeDisc{format: want}, nil
	}
	t.Cleanup(func() { openConvertedWindow, reopenBitstream = oldWindow, oldAim })
	return generic, aims
}

var s16At441 = decode.PCMFormat{Format: zat.S16LE, Rate: 44100, Channels: 2}
var discAt441 = decode.PCMFormat{Format: zat.S24LE, Rate: 44100, Channels: 2}

// TestDowngradeOfASurroundDiscStaysOnItsChain is the bug as a sentence: the terminal cannot take
// 24-bit, so the disc chain is re-aimed at 16-bit and the generic converter is never reached.
func TestDowngradeOfASurroundDiscStaysOnItsChain(t *testing.T) {
	generic, aims := captureConversions(t, s16At441)
	disc := &fakeDisc{format: discAt441}
	dec, isBit, err := convertedSource("/music/CDImage.wav", disc, s16At441, 11700024, 22127616, 236000)
	if err != nil {
		t.Fatal(err)
	}
	if !isBit {
		t.Error("a re-aimed disc must report the disc chain, or the seek path rebuilds the wrong one")
	}
	if dec.Format() != s16At441 {
		t.Errorf("downgrade format = %+v, want %+v", dec.Format(), s16At441)
	}
	if len(*aims) != 1 || (*aims)[0] != s16At441 {
		t.Errorf("re-aims = %+v, want exactly one at the terminal's contract", *aims)
	}
	if len(*generic) != 0 {
		t.Errorf("the disc went through the header-trusting converter: %+v", *generic)
	}
}

// TestDowngradeOfAPlainFileTakesTheGenericWindow keeps the fix additive: an ordinary file has a
// truthful header, so it must still reach the conversion every other format change uses, with the
// cue window intact.
func TestDowngradeOfAPlainFileTakesTheGenericWindow(t *testing.T) {
	generic, aims := captureConversions(t, decode.PCMFormat{Format: zat.S16LE, Rate: 44100, Channels: 2})
	dec, isBit, err := convertedSource("/music/a.wav", &fakeFile{format: discAt441}, s16At441, 11700024, 22127616, 236000)
	if err != nil {
		t.Fatal(err)
	}
	if isBit || len(*aims) != 0 {
		t.Errorf("a plain file was treated as a disc (isBit=%v, aims=%+v)", isBit, *aims)
	}
	if dec.Format() != s16At441 {
		t.Errorf("conversion format = %+v", dec.Format())
	}
	if len(*generic) != 1 {
		t.Fatalf("generic conversions = %+v, want one", *generic)
	}
	got := (*generic)[0]
	if got.path != "/music/a.wav" || got.format != zat.S16LE || got.rate != 44100 || got.channels != 2 {
		t.Errorf("generic conversion target = %+v", got)
	}
	if got.start != 11700024 || got.end != 22127616 {
		t.Errorf("generic conversion window = %d-%d, want the cue bounds", got.start, got.end)
	}
}

// TestDowngradeRefusalDoesNotFallThrough guards the direction of failure. If the disc chain
// cannot serve the target, the answer is an error: routing around it would produce the hiss this
// whole path exists to remove, and it would do it quietly.
func TestDowngradeRefusalDoesNotFallThrough(t *testing.T) {
	generic, _ := captureConversions(t, s16At441)
	want := decode.PCMFormat{Format: zat.S16LE, Rate: 48000, Channels: 2}
	oldAim := reopenBitstream
	refused := errors.New("cannot be served")
	reopenBitstream = func(decode.Decoder, decode.PCMFormat) (decode.Decoder, error) { return nil, refused }
	t.Cleanup(func() { reopenBitstream = oldAim })
	_, isBit, err := convertedSource("/music/CDImage.wav", &fakeDisc{format: discAt441}, want, 0, 0, 1000)
	if !isBit || !errors.Is(err, refused) {
		t.Fatalf("refused downgrade = (%v, %v), want the refusal reported", isBit, err)
	}
	if len(*generic) != 0 {
		t.Errorf("a refused disc fell back to the generic converter: %+v", *generic)
	}
}

// TestSeekReopenKeepsTheDiscChain covers the other half: after a seek there is no decoder in
// hand, only the contract the session stored, and rebuilding must use it. ps.converted is true
// for a re-aimed disc too, so if the two branches were ever swapped the first seek would move the
// play onto the generic path.
func TestSeekReopenKeepsTheDiscChain(t *testing.T) {
	generic, _ := captureConversions(t, s16At441)
	var seekAims []decode.PCMFormat
	var seekWindow [2]uint64
	oldSource := reopenBitstreamSource
	reopenBitstreamSource = func(path string, start, end uint64, target decode.PCMFormat) (decode.Decoder, error) {
		seekAims = append(seekAims, target)
		seekWindow = [2]uint64{start, end}
		return &fakeDisc{format: target}, nil
	}
	t.Cleanup(func() { reopenBitstreamSource = oldSource })

	track := library.Track{ID: "trk-9", CueStart: 11700024, CueEnd: 22127616, DurationMS: 236000}
	ps := &playState{converted: true, bitstream: s16At441, format: zat.S16LE, rate: 44100, channels: 2}
	dec, err := reopenLocalSource("/music/CDImage.wav", track, ps)
	if err != nil {
		t.Fatal(err)
	}
	if len(seekAims) != 1 || seekAims[0] != s16At441 {
		t.Fatalf("seek re-aims = %+v, want the stored contract", seekAims)
	}
	if seekWindow != [2]uint64{11700024, 22127616} {
		t.Errorf("seek window = %+v, want the cue bounds", seekWindow)
	}
	if !decode.IsBitstream(dec) {
		t.Error("the rebuilt seek source is no longer a bitstream decoder")
	}
	if len(*generic) != 0 {
		t.Errorf("the seek rebuilt the disc through the generic converter: %+v", *generic)
	}
}

// TestSeekReopenOfAPlainConvertedTrack still uses the generic window, and an unconverted track
// still opens its file: the disc branch must not swallow either of them.
func TestSeekReopenOfAPlainConvertedTrack(t *testing.T) {
	generic, _ := captureConversions(t, s16At441)
	oldSource := reopenBitstreamSource
	bitUsed := false
	reopenBitstreamSource = func(string, uint64, uint64, decode.PCMFormat) (decode.Decoder, error) {
		bitUsed = true
		return nil, errors.New("unexpected")
	}
	t.Cleanup(func() { reopenBitstreamSource = oldSource })

	track := library.Track{ID: "trk-1", CueStart: 0, CueEnd: 44100, DurationMS: 1000}
	if _, err := reopenLocalSource("/music/a.wav", track, &playState{converted: true, format: zat.S16LE, rate: 44100, channels: 2}); err != nil {
		t.Fatal(err)
	}
	if bitUsed {
		t.Error("a converted file without a stored disc contract was treated as a bitstream")
	}
	if len(*generic) != 1 {
		t.Errorf("generic conversions = %+v, want the seek to rebuild through them", *generic)
	}
	// Nothing stored and nothing converted: the file itself, which does not exist here, so the
	// decode error is the proof that no conversion seam was reached.
	if _, err := reopenLocalSource(filepathMissing, track, &playState{format: zat.S24LE, rate: 44100, channels: 2}); err == nil {
		t.Fatal("an unconverted track opened a decoder for a file that is not there")
	}
	if len(*generic) != 1 || bitUsed {
		t.Errorf("plain play rebuild = generic %+v, disc %v, want neither", *generic, bitUsed)
	}
}

const filepathMissing = "Z:/definitely/not/a/file.flac"

// TestSeekReopenOfAFormatFallbackPlay is what the format fallback depends on after the first
// seek: nothing DSD-specific was stored, so the only thing keeping the play alive is
// ps.converted. If that flag were lost, or the branch reordered, the reopen would ask
// decode.Open for a format it has no decoder for and the song would die mid-play with
// "unsupported format" after playing fine.
func TestSeekReopenOfAFormatFallbackPlay(t *testing.T) {
	generic, _ := captureConversions(t, s16At441)
	track := library.Track{ID: "trk-ogg", Codec: "vorbis", Rate: 44100, Channels: 2, DurationMS: 4000}
	ps := &playState{converted: true, format: zat.S16LE, rate: 44100, channels: 2}
	if _, err := reopenLocalSource(vorbisFile(t), track, ps); err != nil {
		t.Fatalf("seek reopen of a format fallback play: %v", err)
	}
	if len(*generic) != 1 || (*generic)[0].path == "" {
		t.Fatalf("generic conversions = %+v, want the seek to rebuild through the converter", *generic)
	}
	// The counter-proof: the same file without the flag goes to the native door, and the native
	// door has no answer for it. This is the failure the flag prevents.
	if _, err := reopenLocalSource(vorbisFile(t), track, &playState{format: zat.S16LE, rate: 44100, channels: 2}); !errors.Is(err, decode.ErrUnsupported) {
		t.Errorf("unconverted reopen = %v, want decode.ErrUnsupported", err)
	}
	if len(*generic) != 1 {
		t.Errorf("the refused reopen still reached the converter: %+v", *generic)
	}
}
