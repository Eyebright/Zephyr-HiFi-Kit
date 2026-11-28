package library

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"log/slog"
	"math"
	"net/http"
	"strings"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp" // register WebP decoding for sidecar art
)

// CoverSizes whitelists the thumbnail widths served to the console. Rendering
// happens lazily on first request and is cached, so scans never pay the cost.
var CoverSizes = map[int]bool{96: true, 256: true, 384: true, 640: true}

type coverVariant struct {
	mime   string
	width  int
	height int
	data   []byte
}

// GetCoverVariant returns a cached resized cover, rendering it from the stored
// original on first use. Size must be one of CoverSizes.
//
// Variants are derived data, so they live in the artwork directory only: no
// metadata row, no blob column. Two concurrent first requests may render the
// same thumbnail, and both write identical bytes through the same atomic rename.
func (s *Service) GetCoverVariant(hash string, size int) (string, []byte, error) {
	if !CoverSizes[size] {
		return "", nil, fmt.Errorf("unsupported cover size %d", size)
	}
	if data, ok := s.art.readVariant(hash, size); ok {
		return coverVariantMIME(data), data, nil
	}
	original, err := s.OpenCover(hash)
	if err != nil {
		return "", nil, err
	}
	defer original.Body.Close()
	src, err := io.ReadAll(original.Body)
	if err != nil {
		return "", nil, err
	}
	v, err := renderCoverVariant(src, size)
	if err != nil {
		return "", nil, err
	}
	// A failed cache write only costs a re-render on the next request.
	if err := s.art.PutVariant(hash, size, v.data); err != nil {
		slog.Warn("cache cover variant", "hash", hash, "size", size, "err", err)
	}
	return v.mime, v.data, nil
}

// coverVariantMIME labels a cached thumbnail read back from disk. Rendering only
// ever emits PNG or JPEG, so sniffing is both enough and free of metadata.
func coverVariantMIME(data []byte) string {
	if mime := http.DetectContentType(data); strings.HasPrefix(mime, "image/") {
		return mime
	}
	return "image/jpeg"
}

// renderCoverVariant preserves the aspect ratio, never upscales, and re-encodes
// transparent sources as PNG so logos keep their alpha channel.
func renderCoverVariant(src []byte, size int) (coverVariant, error) {
	img, format, err := image.Decode(bytes.NewReader(src))
	if err != nil {
		return coverVariant{}, fmt.Errorf("封面解码失败：%w", err)
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return coverVariant{}, errors.New("封面尺寸无效")
	}
	long := w
	if h > long {
		long = h
	}
	scale := float64(size) / float64(long)
	if scale > 1 {
		scale = 1
	}
	nw := int(math.Max(1, math.Round(float64(w)*scale)))
	nh := int(math.Max(1, math.Round(float64(h)*scale)))
	dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
	draw.ApproxBiLinear.Scale(dst, dst.Bounds(), img, b, draw.Src, nil)
	var buf bytes.Buffer
	mime := "image/jpeg"
	if format == "png" || format == "gif" {
		mime = "image/png"
		if err := png.Encode(&buf, dst); err != nil {
			return coverVariant{}, err
		}
	} else if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: 86}); err != nil {
		return coverVariant{}, err
	}
	return coverVariant{mime: mime, width: nw, height: nh, data: buf.Bytes()}, nil
}
