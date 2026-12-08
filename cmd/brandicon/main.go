// Command brandicon rasterises the Zephyr mark from one set of constants and writes every icon
// the project ships: the Windows multi-size .ico, the PWA icons, the Apple touch icons and the
// tab favicon (both the .ico and the small SVG variant).
//
// Why a generator instead of checked-in PNGs: the mark was previously hand-copied into four asset
// directories (server console, agent UI, agent Android core, docs). Those copies had already
// drifted once, and a copy that drifts is a bug nobody notices until a release ships a console
// whose icon does not match its own installer. One source, one command, no copies.
//
// The geometry is measured from the icon that was already in the console — see the comment block
// in packaging/brand/zephyr-mark.svg for the numbers and how they were obtained. The vector source
// is the human-readable statement of the same shape; this file is the thing that actually gets
// rasterised, because Go's standard library has no SVG renderer and adding a dependency to draw
// three rounded strokes would be a poor trade.
//
// Usage:
//
//	go run ./cmd/brandicon                 # write every target into the repository
//	go run ./cmd/brandicon -check          # fail if any committed icon differs from a fresh render
//	go run ./cmd/brandicon -out DIR        # render into DIR instead of the repository
//
// -check is what CI runs: it makes the drift impossible to merge rather than merely unlikely.
package main

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"flag"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"math"
	"os"
	"path/filepath"
)

// The master canvas is 512 px. Every target is a downscale of the same supersampled render, so a
// 16 px favicon is the 512 px mark and not a separately drawn small version.
const master = 512

// Geometry, in master-canvas pixels. These mirror packaging/brand/zephyr-mark.svg exactly; the SVG
// is the reviewable statement, this is the executable one. Changing either without the other is a
// mistake the -check mode cannot catch, so they are kept adjacent on purpose.
const (
	groundColour = 0x080A0E

	tileX, tileY = 16, 16
	tileW, tileH = 481, 481
	tileRadius   = 116

	gradFrom = 0xF7AD2B // top-left of the tile
	gradTo   = 0xFDCB68 // bottom-right of the tile

	inkColour = 0x080A0E

	// The Z is two round-capped bars plus a square-ended diagonal. All numbers are subpixel
	// measurements of the original console icon (coverage-weighted edge extraction, recorded in
	// the comment block in packaging/brand/zephyr-mark.svg). The bars are capsules centred on
	// y 181.5 and 332.1, spanning x 132..382: an earlier pass measured the bar centres as
	// 159.5..352.5 from a bounding-box scan that clipped at x 372, which trimmed nine pixels off
	// each end and is how the first redraw came out narrow.
	barTopCY, barTopR  = 181.5, 19.5
	barTopX1, barTopX2 = 151.7, 362.4
	barBotCY, barBotR  = 332.1, 19.15
	barBotX1, barBotX2 = 150.7, 362.7

	// The diagonal is the band between the two measured edge lines x = 581.74 - 1.4y and
	// x = 650.44 - 1.4y. The slope is exactly -1.4 px per row — about 35.5 degrees, not 45; a
	// 45-degree guess renders a visibly wrong Z, which is how the first attempt failed. The
	// horizontal cross-section is 68.7 px, which at this slope is a perpendicular width of
	// 68.7 / sqrt(1+1/1.4²) = 39.9 px — the same stroke weight as the 39 px top bar. The first
	// redraw carried 46.5 here (a 45-degree sine slipped into that conversion), an eleven-pixel
	// overshoot that made the band poke past the bar outline at both junctions.
	//
	// The band is clipped to the gap between the bars (y 201..313), where it sits flush inside
	// the bar outline: row 200 is bar only, row 201 is diagonal alone, with nothing protruding
	// past the bar's cap curve. The gap edges below fall out of the bar constants: barTopCY +
	// barTopR is exactly 201.0 and barBotCY - barBotR is 312.95.
	diagX1, diagY1 = 334.7, 201.0
	diagX2, diagY2 = 179.3, 312.0
	diagW          = 39.9
)

func rgb(v uint32) color.RGBA {
	return color.RGBA{uint8(v >> 16), uint8(v >> 8), uint8(v), 0xFF}
}

// render draws the mark at size x size. Samples are taken in the MASTER canvas coordinate
// space — output pixel p covers a (master/size)-pixel-wide span of the master mark — which is
// what makes every target a downscale of the same geometry rather than a redraw. The scale is
// not optional: the tile, bars and diagonal are all expressed in master coordinates, and
// without it any size below 512 samples nothing but the ground, producing an icon that is a
// solid dark square (the failure mode that shipped once and is the reason the probe sequence
// behind this comment exists). Supersampling by ss and box-filtering down keeps the diagonal's
// edge and the round caps smooth at 16 px; drawing directly at 16 px gives a staircase that no
// amount of care in the geometry can fix.
func render(size, ss int) *image.NRGBA {
	big := size * ss
	acc := make([]float64, 0, big*big*4)

	scale := float64(master) / float64(size)

	ground := rgb(groundColour)
	from, to := rgb(gradFrom), rgb(gradTo)
	ink := rgb(inkColour)

	// Sample the centre of each supersample rather than its corner: the result is unbiased, and
	// the offsets are exactly representable.
	inv := 1 / float64(ss)
	for py := 0; py < big; py++ {
		for px := 0; px < big; px++ {
			x := ((float64(px)+0.5)*inv - 0.5) * scale
			y := ((float64(py)+0.5)*inv - 0.5) * scale

			c := ground
			if insideTile(x, y) {
				t := clamp01(((x-tileX)/tileW + (y-tileY)/tileH) / 2)
				c = lerp(from, to, t)
				if insideZ(x, y) {
					c = ink
				}
			}
			acc = append(acc, float64(c.R), float64(c.G), float64(c.B), float64(c.A))
		}
	}

	out := image.NewNRGBA(image.Rect(0, 0, size, size))
	n := float64(ss * ss)
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			var r, g, b, a float64
			for sy := 0; sy < ss; sy++ {
				for sx := 0; sx < ss; sx++ {
					i := ((y*ss+sy)*big + (x*ss + sx)) * 4
					r += acc[i]
					g += acc[i+1]
					b += acc[i+2]
					a += acc[i+3]
				}
			}
			out.SetNRGBA(x, y, color.NRGBA{
				R: uint8(math.Round(r / n)),
				G: uint8(math.Round(g / n)),
				B: uint8(math.Round(b / n)),
				A: uint8(math.Round(a / n)),
			})
		}
	}
	return out
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func lerp(a, b color.RGBA, t float64) color.RGBA {
	mix := func(x, y uint8) uint8 {
		return uint8(math.Round(float64(x) + (float64(y)-float64(x))*t))
	}
	return color.RGBA{mix(a.R, b.R), mix(a.G, b.G), mix(a.B, b.B), 0xFF}
}

// insideTile is the rounded square: a rectangle minus the four corner regions.
func insideTile(x, y float64) bool {
	if x < tileX || y < tileY || x > tileX+tileW || y > tileY+tileH {
		return false
	}
	// Corner test: only the quadrant outside the corner circle can fail.
	cx, cy := x, y
	r := float64(tileRadius)
	switch {
	case x < tileX+r && y < tileY+r:
		cx, cy = tileX+r, tileY+r
	case x > tileX+tileW-r && y < tileY+r:
		cx, cy = tileX+tileW-r, tileY+r
	case x < tileX+r && y > tileY+tileH-r:
		cx, cy = tileX+r, tileY+tileH-r
	case x > tileX+tileW-r && y > tileY+tileH-r:
		cx, cy = tileX+tileW-r, tileY+tileH-r
	default:
		return true
	}
	dx, dy := x-cx, y-cy
	return dx*dx+dy*dy <= r*r
}

// insideZ is the union of the two capsule bars and a square-ended diagonal. The diagonal is
// deliberately not round-capped: in the original the stroke runs into the bars and the junction is
// flush (measured: row 200 is the full bar, row 201 is the diagonal alone, with no cap protruding
// past the bar's outline), so a round cap would add a bump the real mark does not have.
func insideZ(x, y float64) bool {
	if inCapsule(x, y, barTopX1, barTopCY, barTopX2, barTopCY, barTopR) ||
		inCapsule(x, y, barBotX1, barBotCY, barBotX2, barBotCY, barBotR) {
		return true
	}
	return inParallelogram(x, y)
}

// inParallelogram is the diagonal stroke: a band of width diagW around the line through
// (diagX1,diagY1)-(diagX2,diagY2), clipped to the gap between the two bars.
//
// The clip matters. The measured diagonal exists only for y 201..312 — row 200 is the full top bar
// and row 313 is the full bottom bar — so the stroke's two ends sit exactly on the bars' inner
// edges and are flush with them. Letting the band run through the bars instead of stopping at
// their inner edges makes a spike stick out past the bar's right end at the top and past its left
// end at the bottom, because the band's horizontal run (68.7 px) is wider than the bar's cap.
func inParallelogram(x, y float64) bool {
	// Inner edges of the bars: the diagonal lives strictly between them.
	gapTop := barTopCY + barTopR
	gapBottom := barBotCY - barBotR
	if y < gapTop || y > gapBottom {
		return false
	}
	dx, dy := diagX2-diagX1, diagY2-diagY1
	l2 := dx*dx + dy*dy
	// Perpendicular distance from the line, compared against half the stroke width.
	cross := (x-diagX1)*dy - (y-diagY1)*dx
	dist := math.Abs(cross) / math.Sqrt(l2)
	return dist <= diagW/2
}

// inCapsule reports whether the point lies within r of the segment (x1,y1)-(x2,y2).
func inCapsule(px, py, x1, y1, x2, y2, r float64) bool {
	dx, dy := x2-x1, y2-y1
	l2 := dx*dx + dy*dy
	if l2 == 0 {
		return (px-x1)*(px-x1)+(py-y1)*(py-y1) <= r*r
	}
	t := ((px-x1)*dx + (py-y1)*dy) / l2
	if t < 0 {
		t = 0
	} else if t > 1 {
		t = 1
	}
	nx, ny := x1+t*dx, y1+t*dy
	ex, ey := px-nx, py-ny
	return ex*ex+ey*ey <= r*r
}

// encodePNG writes img as a truecolour PNG with an explicit alpha channel (colour type 6,
// 8 bits per channel). The alpha channel is not optional here even though the mark is fully
// opaque: Windows decodes PNG-compressed .ico entries with a decoder that expects 32bpp RGBA,
// and Go's image/png encoder silently downgrades a fully-opaque image to 24-bit RGB (colour
// type 2). That downgrade renders as a solid dark square everywhere the shell loads the icon —
// Explorer, shortcuts, the installer exe — while the same bytes stay fine in browsers, which
// is exactly the kind of breakage nobody notices until the icon ships. Writing the chunks by
// hand (the same stance as buildICO below) keeps the channel: filter 0 on every scanline,
// zlib at BestCompression, deterministic byte-for-byte so -check can compare.
func encodePNG(img image.Image) ([]byte, error) {
	b := img.Bounds()
	var raw bytes.Buffer
	for y := b.Min.Y; y < b.Max.Y; y++ {
		raw.WriteByte(0) // filter type: None
		for x := b.Min.X; x < b.Max.X; x++ {
			r, g, bl, a := img.At(x, y).RGBA()
			raw.WriteByte(byte(r >> 8))
			raw.WriteByte(byte(g >> 8))
			raw.WriteByte(byte(bl >> 8))
			raw.WriteByte(byte(a >> 8))
		}
	}
	var z bytes.Buffer
	zw, err := zlib.NewWriterLevel(&z, zlib.BestCompression)
	if err != nil {
		return nil, err
	}
	if _, err := zw.Write(raw.Bytes()); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}

	var out bytes.Buffer
	out.Write([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	writeChunk := func(kind string, data []byte) {
		var head [8]byte
		binary.BigEndian.PutUint32(head[:4], uint32(len(data)))
		copy(head[4:], kind)
		out.Write(head[:])
		out.Write(data)
		var sum [4]byte
		binary.BigEndian.PutUint32(sum[:], crc32.ChecksumIEEE(append([]byte(kind), data...)))
		out.Write(sum[:])
	}
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:4], uint32(b.Dx()))
	binary.BigEndian.PutUint32(ihdr[4:8], uint32(b.Dy()))
	ihdr[8] = 8 // bit depth
	ihdr[9] = 6 // colour type: truecolour with alpha
	writeChunk("IHDR", ihdr)
	writeChunk("IDAT", z.Bytes())
	writeChunk("IEND", nil)
	return out.Bytes(), nil
}

// The tab favicon is a second, deliberately lighter variant of the same mark, measured from the
// favicon.svg the project has always served. It differs from the master on three points, all
// intentional: no dark ground (the corners outside the tile stay transparent so the browser
// chrome shows through), a slightly warmer gradient ramp, and the whole Z drawn as one round-
// jointed stroke so the three joins render cleanly at tab size. The geometry still mirrors the
// master — the same -1.4 slope, the same cap positions and stroke weight scaled to the 34 px
// viewBox — so the two files cannot tell different stories. As a generated target it stops being
// the one brand asset still hand-copied into three trees.
const (
	smallViewBox             = 34
	smallTileXY, smallTileWH = 1, 32
	smallTileRadius          = 9

	smallGradFrom = 0xF6A821
	smallGradTo   = 0xFFD479

	smallBarX1, smallBarX2     = 10, 24
	smallBarTopY, smallBarBotY = 12, 22
	smallDiagDX, smallDiagDY   = -14, 10 // matches the master's slope: -14/10 = -1.4
	smallStroke                = 2.6
)

func buildSmallSVG() []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "<svg xmlns=\"http://www.w3.org/2000/svg\" viewBox=\"0 0 %d %d\" width=\"%d\" height=\"%d\">\n",
		smallViewBox, smallViewBox, smallViewBox, smallViewBox)
	fmt.Fprintf(&b, "  <defs>\n    <linearGradient id=\"brandg\" x1=\"0\" y1=\"0\" x2=\"1\" y2=\"1\">\n"+
		"      <stop offset=\"0\" stop-color=\"#%06x\"/><stop offset=\"1\" stop-color=\"#%06x\"/>\n"+
		"    </linearGradient>\n  </defs>\n", smallGradFrom, smallGradTo)
	fmt.Fprintf(&b, "  <rect x=\"%v\" y=\"%v\" width=\"%v\" height=\"%v\" rx=\"%v\" fill=\"url(#brandg)\"/>\n",
		smallTileXY, smallTileXY, smallTileWH, smallTileWH, smallTileRadius)
	fmt.Fprintf(&b, "  <path d=\"M%v %vh%vl%v %vh%v\" stroke=\"#%06x\" stroke-width=\"%v\" fill=\"none\""+
		" stroke-linecap=\"round\" stroke-linejoin=\"round\"/>\n",
		smallBarX1, smallBarTopY, smallBarX2-smallBarX1, smallDiagDX, smallDiagDY,
		smallBarX2-smallBarX1, inkColour, smallStroke)
	fmt.Fprintf(&b, "</svg>\n")
	return []byte(b.String())
}

// buildICO writes a Windows icon. The directory stores PNG entries for every size, which Windows
// has read since Vista and which keeps the file a fraction of the BMP-payload size. Every payload
// must be 32bpp RGBA — the shell's PNG-entry decoder assumes it, and an RGB (colour type 2)
// payload decodes as a solid dark square; encodePNG above exists to guarantee exactly that.
// The 256 px entry is PNG by requirement — a 256 px BMP entry is read as a broken image on
// some shells.
func buildICO(sizes []int, images [][]byte) ([]byte, error) {
	if len(sizes) != len(images) {
		return nil, fmt.Errorf("brandicon: %d sizes but %d images", len(sizes), len(images))
	}
	var buf bytes.Buffer
	// ICONDIR
	if err := binary.Write(&buf, binary.LittleEndian, uint16(0)); err != nil {
		return nil, err
	}
	if err := binary.Write(&buf, binary.LittleEndian, uint16(1)); err != nil {
		return nil, err
	}
	if err := binary.Write(&buf, binary.LittleEndian, uint16(len(sizes))); err != nil {
		return nil, err
	}
	offset := 6 + 16*len(sizes)
	for i, s := range sizes {
		// ICONDIRENTRY: width and height are single bytes, and 0 means 256.
		w, h := uint8(s), uint8(s)
		if s >= 256 {
			w, h = 0, 0
		}
		buf.WriteByte(w)
		buf.WriteByte(h)
		buf.WriteByte(0)                                                           // palette size, 0 for truecolour
		buf.WriteByte(0)                                                           // reserved
		if err := binary.Write(&buf, binary.LittleEndian, uint16(1)); err != nil { // colour planes
			return nil, err
		}
		if err := binary.Write(&buf, binary.LittleEndian, uint16(32)); err != nil { // bits per pixel
			return nil, err
		}
		if err := binary.Write(&buf, binary.LittleEndian, uint32(len(images[i]))); err != nil {
			return nil, err
		}
		if err := binary.Write(&buf, binary.LittleEndian, uint32(offset)); err != nil {
			return nil, err
		}
		offset += len(images[i])
	}
	for _, data := range images {
		buf.Write(data)
	}
	return buf.Bytes(), nil
}

// target is one output file. repoPath is where it belongs in the tree.
type target struct {
	repoPath string
	kind     string // "png", "ico" or "svg"
	size     int    // png only
	sizes    []int  // ico only
}

func targets() []target {
	// The tab favicon (favicon.svg) and the apple touch icon ship wherever the raster favicons
	// do: the server console, the agent UI, the agent Android core and the docs site all
	// reference exactly this set. The PWA icons are the console's alone — the manifest and the
	// service worker that fetch them exist only in internal/web, so the other trees deliberately
	// do not carry copies nothing references.
	return []target{
		// The Windows installer and the remote client share one icon: they are the same product.
		{repoPath: "packaging/brand/app.ico", kind: "ico", sizes: []int{16, 32, 48, 64, 128, 256}},

		// Server console.
		{repoPath: "internal/web/assets/favicon.ico", kind: "ico", sizes: []int{16, 32}},
		{repoPath: "internal/web/assets/favicon.svg", kind: "svg"},
		{repoPath: "internal/web/assets/pwa-icon-192.png", kind: "png", size: 192},
		{repoPath: "internal/web/assets/pwa-icon-512.png", kind: "png", size: 512},
		{repoPath: "internal/web/assets/apple-touch-icon.png", kind: "png", size: 180},

		// Agent UI.
		{repoPath: "agent/internal/ui/assets/favicon.ico", kind: "ico", sizes: []int{16, 32}},
		{repoPath: "agent/internal/ui/assets/favicon.svg", kind: "svg"},
		{repoPath: "agent/internal/ui/assets/apple-touch-icon.png", kind: "png", size: 180},

		// Agent Android core.
		{repoPath: "agent/internal/androidcore/assets/favicon.ico", kind: "ico", sizes: []int{16, 32}},
		{repoPath: "agent/internal/androidcore/assets/favicon.svg", kind: "svg"},
		{repoPath: "agent/internal/androidcore/assets/apple-touch-icon.png", kind: "png", size: 180},

		// Public docs site.
		{repoPath: "docs/favicon.ico", kind: "ico", sizes: []int{16, 32}},
		{repoPath: "docs/favicon.svg", kind: "svg"},
		{repoPath: "docs/apple-touch-icon.png", kind: "png", size: 180},
	}
}

func main() {
	check := flag.Bool("check", false, "fail if a committed icon differs from a fresh render")
	outDir := flag.String("out", "", "render into this directory instead of the repository")
	flag.Parse()

	root, err := repoRoot()
	if err != nil {
		fail(err)
	}

	// Cache renders by size: several targets want the same 192 and 512 px PNG.
	cache := map[int][]byte{}
	pngFor := func(size int) ([]byte, error) {
		if data, ok := cache[size]; ok {
			return data, nil
		}
		// Supersample so every target covers the master canvas at roughly the same density
		// (size*ss >= 512): the diagonal's edge is the sensitive part and the 16/32 px ico
		// entries are the ones users actually see, so small sizes get the densest grid.
		// 4x at 512 was already past the point where extra samples change the output.
		ss := 32
		switch {
		case size >= 256:
			ss = 4
		case size >= 128:
			ss = 8
		}
		data, err := encodePNG(render(size, ss))
		if err != nil {
			return nil, err
		}
		cache[size] = data
		return data, nil
	}

	var stale []string
	for _, t := range targets() {
		var data []byte
		switch t.kind {
		case "png":
			data, err = pngFor(t.size)
			if err != nil {
				fail(fmt.Errorf("%s: %w", t.repoPath, err))
			}
		case "svg":
			data = buildSmallSVG()
		case "ico":
			var images [][]byte
			for _, s := range t.sizes {
				p, err := pngFor(s)
				if err != nil {
					fail(fmt.Errorf("%s: %w", t.repoPath, err))
				}
				images = append(images, p)
			}
			data, err = buildICO(t.sizes, images)
			if err != nil {
				fail(fmt.Errorf("%s: %w", t.repoPath, err))
			}
		default:
			fail(fmt.Errorf("%s: unknown kind %q", t.repoPath, t.kind))
		}

		path := filepath.Join(root, filepath.FromSlash(t.repoPath))
		if *outDir != "" {
			path = filepath.Join(*outDir, filepath.FromSlash(t.repoPath))
		}

		if *check {
			have, err := os.ReadFile(path)
			if err != nil {
				stale = append(stale, fmt.Sprintf("%s: %v", t.repoPath, err))
				continue
			}
			if !bytes.Equal(have, data) {
				stale = append(stale, fmt.Sprintf("%s: differs from a fresh render", t.repoPath))
			}
			continue
		}

		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			fail(err)
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			fail(err)
		}
		kind := t.kind
		switch kind {
		case "ico":
			kind = fmt.Sprintf("ico[%v]", t.sizes)
		case "png":
			kind = fmt.Sprintf("png %d", t.size)
		}
		fmt.Printf("wrote %-56s %-22s %6d bytes\n", t.repoPath, kind, len(data))
	}

	if *check {
		if len(stale) > 0 {
			fmt.Fprintln(os.Stderr, "brandicon: committed icons do not match the brand source:")
			for _, s := range stale {
				fmt.Fprintln(os.Stderr, "  "+s)
			}
			fmt.Fprintln(os.Stderr, "run: go run ./cmd/brandicon")
			os.Exit(1)
		}
		fmt.Println("brandicon: every committed icon matches a fresh render")
	}
}

// repoRoot walks up from the working directory to the directory holding go.mod, so the command
// works from anywhere in the module.
func repoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("brandicon: no go.mod above %s", dir)
		}
		dir = parent
	}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "brandicon:", err)
	os.Exit(1)
}
