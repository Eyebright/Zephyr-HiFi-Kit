package zatserver

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"strconv"
	"strings"

	"hifihub/server/internal/decode"
	"hifihub/server/internal/dlna"
	"hifihub/server/internal/library"
	"hifihub/zat"
)

// A renderer pulls bytes, so what a DLNA play offers has to be readable out of a URL with no
// session, no cookie and no codec negotiation beyond one Content-Type. Two shapes are servable,
// and choosing between them is the whole decision:
//
//   - the file as it sits on the share, when the device said it takes that format. Nothing is
//     decoded, so a FLAC or MP3 arrives exactly as its owner encoded it.
//   - linear PCM, inside a WAV header or raw as LPCM, when it did not. Every renderer takes
//     PCM by the DLNA spec, so this branch always works — and it is the only one that can carry
//     a CUE segment.
//
// What is never servable is a stream of unknown length: a device derives its timeline and its
// seek bounds from Content-Length, so a chunked body plays with no duration and cannot seek.

// wavHeaderBytes is the canonical 44-byte RIFF/WAVE header holding one PCM data chunk.
const wavHeaderBytes = 44

// opener reopens the decoded source. A pull request starts at a byte offset, so each request
// needs its own decoder; the probed one is closed before the URL is handed out.
type opener func() (decode.Decoder, error)

// pullFormat is one audio shape a pull stream can carry.
type pullFormat struct {
	// Token is the capability name the renderer's advertised list is matched against.
	Token string
	// Mime goes into Content-Type and into the DIDL resource's protocolInfo.
	Mime string
	// Container is "file" (bytes as stored), "wav" (RIFF plus PCM) or "lpcm" (raw PCM).
	Container string
	Format    zat.Format
	Rate      int
	Channels  int
	Samples   uint64
	// Bytes is the served length when it is not made of PCM frames — a native FLAC file
	// has one and only one honest size, and it is the file's.
	Bytes int64
	// Open decodes from the beginning. It is nil for the native file path, which reopens
	// the stored file instead of a decoder.
	Open opener
}

// pcmBytes is the audio payload length, header excluded.
func (f pullFormat) pcmBytes() int64 {
	return int64(f.Samples) * int64(f.Format.BytesPerSample()) * int64(f.Channels)
}

// length is what Content-Length promises.
func (f pullFormat) length() int64 {
	switch f.Container {
	case "file":
		return f.Bytes
	case "wav":
		return wavHeaderBytes + f.pcmBytes()
	default:
		return f.pcmBytes()
	}
}

// protocolInfo is the DLNA source descriptor: transport, negotiation, format, extra info.
// ORG_OP=01 states that byte ranges work, which is what a device wants to hear before it will
// bother seeking instead of restarting the track.
func (f pullFormat) protocolInfo() string {
	return "http-get:*:" + f.Mime + ":DLNA.ORG_OP=01"
}

// codecContainer maps a library codec onto its mime name and capability token. The tokens are
// the ones the discovery loop stores, so a capability match and a Content-Type cannot drift.
var codecContainer = map[string][2]string{
	"flac": {"audio/flac", "flac"},
	"mp3":  {"audio/mpeg", "mp3"},
	"ogg":  {"audio/ogg", "ogg"},
	"m4a":  {"audio/mp4", "m4a"},
	"aac":  {"audio/aac", "aac"},
	"wav":  {"audio/wav", "wav"},
	"dsf":  {"audio/x-dsf", "dsf"},
	"dff":  {"audio/x-dff", "dff"},
}

// passthrough reports the file-as-stored shape when the renderer will take it and nothing about
// this track asks for the decoder. A CUE segment is the loud exception: the file on disk is the
// whole side of an album, so handing it over plays the wrong music.
func passthrough(track library.Track, path string, formats []string) (pullFormat, bool) {
	codec := track.Codec
	// The library names PCM files by their sample format (pcm_s16le …), but on disk
	// they are WAVs, and the capability token the renderer advertised is "wav". A
	// mastering-grade WAV often carries non-standard chunks; the device's own
	// demuxer reads those correctly while a decode-and-rewrap round trip risks
	// misaligned data, so the stored bytes go out untouched whenever the extension
	// agrees.
	if strings.HasPrefix(codec, "pcm_") {
		if !strings.HasSuffix(strings.ToLower(path), ".wav") {
			return pullFormat{}, false
		}
		codec = "wav"
	}
	cm, ok := codecContainer[codec]
	if !ok || track.CueEnd > track.CueStart {
		return pullFormat{}, false
	}
	if !dlna.SupportsFormat(formats, cm[1]) {
		return pullFormat{}, false
	}
	if track.Size <= 0 {
		// A scan that never recorded a size cannot promise a Content-Length either.
		return pullFormat{}, false
	}
	return pullFormat{
		Token: cm[1], Mime: cm[0], Container: "file", Bytes: track.Size,
		Rate: track.Rate, Channels: track.Channels, Samples: track.TotalSamples,
	}, true
}

// wavFormat is PCM inside the container every device already parses. A RIFF header states its
// own rate and depth, so a server guessing a device's taste guesses safest with this one.
func wavFormat(format zat.Format, rate, channels int, samples uint64, open opener) pullFormat {
	return pullFormat{
		Token: "wav", Mime: "audio/wav", Container: "wav",
		Format: format, Rate: rate, Channels: channels, Samples: samples, Open: open,
	}
}

// lpcmFormat is the same PCM as the raw form DLNA names audio/L16 and audio/L24. It is
// big-endian on the wire, the opposite of everything this server decodes to, hence the swap.
func lpcmFormat(format zat.Format, rate, channels int, samples uint64, open opener) (pullFormat, bool) {
	var mime string
	switch format {
	case zat.S16LE:
		mime = "audio/L16;rate=" + strconv.Itoa(rate) + ";channels=" + strconv.Itoa(channels)
	case zat.S24LE:
		mime = "audio/L24;rate=" + strconv.Itoa(rate) + ";channels=" + strconv.Itoa(channels)
	default:
		return pullFormat{}, false
	}
	return pullFormat{
		Token: "lpcm", Mime: mime, Container: "lpcm",
		Format: format, Rate: rate, Channels: channels, Samples: samples, Open: open,
	}, true
}

// dlnaStreamFor decides what one renderer pulls for one track.
//
// The probe decoder is opened here and closed before returning, because the byte count has to
// be known before the URL goes out — a Content-Length written after the first byte is not
// possible. Reopening per request is the price of that, and a renderer asks for one or two
// windows per track.
func (s *Server) dlnaStreamFor(o *dlnaOutput, track library.Track, path string, remote bool) (dlna.Stream, pullFormat, error) {
	if remote {
		// A WebDAV track has no file on this machine: its bytes come from a loopback URL that
		// only this process may open, and a renderer cannot dial it. Handing the device a URL it
		// cannot reach would play silence, so this says no.
		return dlna.Stream{}, pullFormat{}, ErrRendererRemoteSource
	}
	formats, maxRate := o.capabilities()
	if f, ok := passthrough(track, path, formats); ok {
		info, err := os.Stat(path)
		if err != nil {
			return dlna.Stream{}, pullFormat{}, err
		}
		if info.Size() != track.Size {
			// The scan and the disk disagree, so the size in the database cannot be the
			// promise a renderer builds a timeline from. Take the file's own length.
			slog.Debug("dlna track size drift", "track", track.ID, "scanned", track.Size, "disk", info.Size())
			f.Bytes = info.Size()
		}
		stream := fileStream(path, info.Size())
		stream.ContentType = f.Mime
		return stream, f, nil
	}
	f, err := s.pcmFormatFor(path, track, formats, maxRate)
	if err != nil {
		return dlna.Stream{}, pullFormat{}, err
	}
	return dlna.Stream{ContentType: f.Mime, Length: f.length(), Open: f.openAt}, f, nil
}

// pcmFormatFor opens the track once to learn what its PCM looks like.
func (s *Server) pcmFormatFor(path string, track library.Track, formats []string, maxRate int) (pullFormat, error) {
	if track.Codec == "dsd" {
		// DSD over a pull stream means DoP, which no capability list advertises and few
		// bridges unpack. A device that names dsf or dff is served the file above.
		return pullFormat{}, errors.New("DLNA 设备不支持 DSD 曲目，除非它直接接受 DSF/DFF")
	}
	dec, err := openTrackFile(path, track)
	if err != nil {
		return pullFormat{}, err
	}
	format := dec.Format()
	samples := dec.TotalSamples()
	if cerr := dec.Close(); cerr != nil {
		slog.Debug("dlna probe close", "err", cerr)
	}
	if format.Channels <= 0 || format.Rate <= 0 || samples == 0 {
		return pullFormat{}, fmt.Errorf("zat: cannot size the audio for %s", track.ID)
	}
	native := func() (decode.Decoder, error) { return openTrackFile(path, track) }
	// A device that named a ceiling is not sent more than it asked for. Saying nothing at all
	// leaves the ordinary ladder, because nothing was ruled out.
	if maxRate > 0 && format.Rate > maxRate {
		return s.downsample(path, track, format, maxRate)
	}
	// A renderer that listed PCM but not WAV is asked for the raw form it named rather than a
	// container it may not look inside.
	if !dlna.SupportsFormat(formats, "wav") {
		if f, ok := lpcmFormat(format.Format, format.Rate, format.Channels, samples, native); ok {
			return f, nil
		}
	}
	return wavFormat(format.Format, format.Rate, format.Channels, samples, native), nil
}

// downsample converts to the highest rate the device will take. ffmpeg's swresample graph is
// what the ZAT path already uses for this job, so one conversion routine serves both instead
// of two that can drift.
func (s *Server) downsample(path string, track library.Track, format decode.PCMFormat, maxRate int) (pullFormat, error) {
	rate := selectRate(maxRate, zat.Caps{Rates: serverPCMRates})
	if rate <= 0 || rate >= format.Rate || rate > maxRate {
		return pullFormat{}, fmt.Errorf("zat: no output rate at or below %d Hz", maxRate)
	}
	if track.DurationMS <= 0 {
		return pullFormat{}, fmt.Errorf("zat: cannot size the converted audio for %s", track.ID)
	}
	// The sample count comes from the clock, not from the decoder: conversion changes how many
	// frames there are, and the byte count has to be exact.
	samples := uint64(track.DurationMS) * uint64(rate) / 1000
	open := func() (decode.Decoder, error) {
		return decode.OpenFFmpegPCMFormat(path, format.Format, rate, format.Channels, track.DurationMS)
	}
	return wavFormat(format.Format, rate, format.Channels, samples, open), nil
}

// fileStream serves the stored file. The seek is the point of a stream this cheap: a renderer
// that rewinds reopens the same URL at a byte offset.
func fileStream(path string, size int64) dlna.Stream {
	return dlna.Stream{
		Length: size,
		Open: func(offset int64) (io.ReadCloser, error) {
			f, err := os.Open(path)
			if err != nil {
				return nil, err
			}
			if _, err := f.Seek(offset, io.SeekStart); err != nil {
				_ = f.Close()
				return nil, err
			}
			return f, nil
		},
	}
}

// openAt positions one reader at a byte offset.
//
// Decoders seek to a sample, not to a byte, so the offset is floored onto a frame boundary and
// the remainder discarded. A device asking for a mid-sample offset gets whole samples: fewer
// bytes than promised would shift the phase of everything after it, which is noise rather than
// a skip.
func (f pullFormat) openAt(offset int64) (io.ReadCloser, error) {
	if f.Open == nil {
		return nil, errors.New("zat: stream has no opener")
	}
	bpf := int64(f.Format.BytesPerSample()) * int64(f.Channels)
	if bpf <= 0 {
		return nil, fmt.Errorf("zat: invalid PCM frame width %s channels=%d", f.Format, f.Channels)
	}
	var prelude []byte
	payload := offset
	if f.Container == "wav" {
		header := f.wavHeader()
		if offset < wavHeaderBytes {
			prelude = append([]byte(nil), header[:offset]...)
			payload = 0
		} else {
			prelude = header
			payload = offset - wavHeaderBytes
		}
	}
	dec, err := f.Open()
	if err != nil {
		return nil, err
	}
	body, err := f.skipTo(dec, uint64(payload/bpf), payload%bpf)
	if err != nil {
		_ = dec.Close()
		return nil, err
	}
	if f.Container == "lpcm" {
		body = &byteSwapped{r: body, width: f.Format.BytesPerSample()}
	}
	if len(prelude) > 0 {
		body = io.MultiReader(bytes.NewReader(prelude), body)
	}
	return &decodeCloser{Reader: body, dec: dec}, nil
}

// skipTo advances a decoder to a sample, discarding a sub-sample remainder afterwards.
func (f pullFormat) skipTo(dec decode.Decoder, sample uint64, discard int64) (io.Reader, error) {
	if sample > 0 {
		if sk, ok := dec.(interface{ SeekSample(uint64) error }); ok {
			if err := sk.SeekSample(sample); err != nil {
				return nil, err
			}
		} else {
			bpf := int64(f.Format.BytesPerSample()) * int64(f.Channels)
			if _, err := io.CopyN(io.Discard, dec, int64(sample)*bpf); err != nil {
				return nil, fmt.Errorf("zat: seek to sample %d: %w", sample, err)
			}
		}
	}
	if discard > 0 {
		if _, err := io.CopyN(io.Discard, dec, discard); err != nil {
			return nil, fmt.Errorf("zat: aligning to a sample frame: %w", err)
		}
	}
	return dec, nil
}

// wavHeader writes the RIFF header for this format. The size fields count the payload only,
// which is what the format demands: the header is not part of itself.
func (f pullFormat) wavHeader() []byte {
	blockAlign := f.Format.BytesPerSample() * f.Channels
	dataLen := uint32(f.pcmBytes())
	var b bytes.Buffer
	b.Grow(wavHeaderBytes)
	b.WriteString("RIFF")
	le32(&b, 36+dataLen)
	b.WriteString("WAVEfmt ")
	le32(&b, 16)
	le16(&b, 1) // PCM, uncompressed
	le16(&b, uint16(f.Channels))
	le32(&b, uint32(f.Rate))
	le32(&b, uint32(f.Rate*blockAlign))
	le16(&b, uint16(blockAlign))
	le16(&b, uint16(f.Format.BytesPerSample()*8))
	b.WriteString("data")
	le32(&b, dataLen)
	return b.Bytes()
}

func le16(b *bytes.Buffer, v uint16) {
	b.WriteByte(byte(v))
	b.WriteByte(byte(v >> 8))
}

func le32(b *bytes.Buffer, v uint32) {
	b.WriteByte(byte(v))
	b.WriteByte(byte(v >> 8))
	b.WriteByte(byte(v >> 16))
	b.WriteByte(byte(v >> 24))
}

// byteSwapped turns this server's little-endian PCM into the big-endian LPCM that the DLNA
// audio/L16 and audio/L24 names promise.
type byteSwapped struct {
	r     io.Reader
	width int
	carry []byte
}

func (b *byteSwapped) Read(p []byte) (int, error) {
	if b.width <= 1 {
		return b.r.Read(p)
	}
	n := copy(p, b.carry)
	b.carry = b.carry[n:]
	if n == len(p) {
		return n, nil
	}
	want := ((len(p) - n) / b.width) * b.width
	if want == 0 {
		// The caller's buffer cannot hold one sample; keep the carry for the next call.
		return n, nil
	}
	buf := p[n : n+want]
	read, err := io.ReadFull(b.r, buf)
	if read < 0 {
		read = 0
	}
	read -= read % b.width
	for i := 0; i < read; i += b.width {
		for lo, hi := i, i+b.width-1; lo < hi; lo, hi = lo+1, hi-1 {
			buf[lo], buf[hi] = buf[hi], buf[lo]
		}
	}
	if short := (read+b.width) <= len(buf) && err != nil; short {
		tail := buf[read:]
		tn, terr := b.r.Read(tail)
		if tn > 0 {
			b.carry = append(b.carry[:0], tail[:tn]...)
		} else if terr != nil {
			return n + read, io.EOF
		}
	}
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return n + read, err
	}
	if read == 0 && len(b.carry) == 0 && err != nil {
		return n, io.EOF
	}
	return n + read, nil
}

// decodeCloser ties a decoder's lifetime to the HTTP body reading it.
type decodeCloser struct {
	io.Reader
	dec decode.Decoder
}

func (c *decodeCloser) Close() error { return c.dec.Close() }

// dlnaHost is this server's address as one renderer can reach it. Both URLs a play hands the
// device — the audio pull and the cover — are built from it, so they cannot name different
// interfaces of a multi-homed host.
//
// The configured override wins, because an operator behind a second NIC or a known alias knows
// better than a route lookup; otherwise the kernel's route to the device's own address is the
// answer, which is the only address worth naming: a URL pointing at 127.0.0.1 or at an
// interface the speaker cannot see plays as silence.
func (s *Server) dlnaHost(o *dlnaOutput) (string, error) {
	pull, override, _ := s.dlnaStreamSettings()
	if pull == nil {
		return "", errors.New("zat: no DLNA audio pull endpoint is listening")
	}
	if override != "" {
		return override, nil
	}
	address := o.hostAddress()
	if address == "" {
		return "", errors.New("zat: renderer has no address")
	}
	return dlna.LocalAddressFor(address)
}

// dlnaArtworkURL is the cover a renderer should show. Best effort and deliberately not part of
// the play decision: a missing picture is cosmetic, a failed stream is not.
func (s *Server) dlnaArtworkURL(host string, track library.Track) string {
	_, _, artPort := s.dlnaStreamSettings()
	if track.CoverHash == "" || artPort <= 0 || host == "" {
		return ""
	}
	return "http://" + net.JoinHostPort(host, strconv.Itoa(artPort)) + "/api/v1/covers/" + track.CoverHash
}
