package media

import (
	"encoding/xml"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode"
)

// The lyric text the library caches is one format: LRC, optionally enhanced with
// per-word <mm:ss.mmm> tags. Everything else — a .ttml sidecar, the YAML lyric
// document an LRCLIB entry with word timing carries — is normalised into it here, so
// one parser (library.parseLyricsText) decides line order, deduplication and the
// synced flag for every source instead of each format inventing its own model.

// sidecarLyricsExts are the sidecar spellings a same-name lyric file may use, in the
// order they win: the plain LRC everyone expects, then TTML (which word-synced rips
// ship), then enhanced LRC (word tags already inside).
var sidecarLyricsExts = []string{".lrc", ".ttml", ".elrc"}

// SidecarLyricsFormat names the format of a lyric file by its extension, so a reader
// knows whether the bytes are LRC text or something that needs normalising first.
func SidecarLyricsFormat(path string) string {
	lower := strings.ToLower(path)
	switch {
	case strings.HasSuffix(lower, ".ttml"):
		return "ttml"
	default:
		return "lrc"
	}
}

// NormalizeLyricsText converts a lyric payload to the cached LRC form. kind names the
// format the bytes are in ("lrc", "ttml", "lrclib-file"); an unchanged LRC text is
// returned as it came, and a converter that cannot make sense of its input reports
// false so the caller can fall back to a coarser text of the same song.
func NormalizeLyricsText(kind, text string) (string, bool) {
	switch kind {
	case "ttml":
		return TTMLToLRC(text)
	case "lrclib-file":
		return LyricsFileToLRC(text)
	case "lrc", "":
		return text, strings.TrimSpace(text) != ""
	}
	return "", false
}

// TTMLToLRC turns a Timed Text lyric document into enhanced LRC. Each <p> becomes one
// line; when it is built from <span> children, each span keeps its own start time as a
// word tag so the terminal can highlight syllables. Frames in a time value resolve
// against the document frame rate, defaulting to 30 when the file does not say.
func TTMLToLRC(doc string) (string, bool) {
	root, ok := decodeTTML(doc)
	if !ok {
		return "", false
	}
	fps := ttmlFrameRate(root)
	var out strings.Builder
	var walk func(node *ttmlNode)
	walk = func(node *ttmlNode) {
		if node.Name == "p" {
			if line, ok := ttmlParagraph(node, fps); ok {
				fmt.Fprint(&out, line)
			}
			return
		}
		for i := range node.Children {
			walk(&node.Children[i])
		}
	}
	for i := range root.Children {
		walk(&root.Children[i])
	}
	return out.String(), out.Len() > 0
}

// ttmlNode is the subset of an XML tree a lyric file needs: the element name, its
// timing attributes, its own text and its children.
type ttmlNode struct {
	Name     string
	Attrs    []xml.Attr
	Text     string
	Children []ttmlNode
}

func (n *ttmlNode) attr(names ...string) string {
	for _, a := range n.Attrs {
		for _, want := range names {
			if a.Name.Local == want {
				return a.Value
			}
		}
	}
	return ""
}

func decodeTTML(doc string) (*ttmlNode, bool) {
	dec := xml.NewDecoder(strings.NewReader(doc))
	dec.Strict = false
	root := &ttmlNode{}
	stack := []*ttmlNode{root}
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, false
		}
		switch v := tok.(type) {
		case xml.StartElement:
			node := ttmlNode{Name: v.Name.Local}
			node.Attrs = append(node.Attrs, v.Attr...)
			parent := stack[len(stack)-1]
			parent.Children = append(parent.Children, node)
			stack = append(stack, &parent.Children[len(parent.Children)-1])
		case xml.EndElement:
			if len(stack) > 1 {
				stack = stack[:len(stack)-1]
			}
		case xml.CharData:
			// Appending to the slice element behind the stack pointer keeps text with
			// the element it belongs to, which a plain value copy would lose.
			cur := stack[len(stack)-1]
			cur.Text += string(v)
		}
	}
	return root, len(root.Children) > 0
}

func ttmlFrameRate(root *ttmlNode) float64 {
	var found func(*ttmlNode) string
	found = func(n *ttmlNode) string {
		if v := n.attr("frameRate", "tt:frameRate"); v != "" {
			return v
		}
		for i := range n.Children {
			if v := found(&n.Children[i]); v != "" {
				return v
			}
		}
		return ""
	}
	if v := found(root); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil && f > 0 {
			return f
		}
	}
	return 30
}

// ttmlParagraph renders one <p>. A paragraph made of spans needs every span to carry a
// time: a half-timed line would put words at the wrong moment, and an untimed tail
// would silently inherit the line start, so such a paragraph falls back to plain
// line timing rather than guessing.
func ttmlParagraph(p *ttmlNode, fps float64) (string, bool) {
	begin, ok := parseTTMLTime(p.attr("begin"), fps)
	if !ok {
		return "", false
	}
	var lineEnd int64 = -1
	if end, ok := parseTTMLTime(p.attr("end"), fps); ok {
		lineEnd = end
	} else if dur, ok := parseTTMLTime(p.attr("dur"), fps); ok {
		lineEnd = begin + dur
	}
	text := strings.TrimSpace(collapseSpace(p.Text))
	var words []string
	if len(p.Children) > 0 {
		spans := make([]*ttmlNode, 0, len(p.Children))
		for i := range p.Children {
			if p.Children[i].Name == "span" || p.Children[i].Name == "br" {
				spans = append(spans, &p.Children[i])
			}
		}
		if len(spans) > 0 {
			parts := make([]string, 0, len(spans))
			for _, s := range spans {
				if s.Name == "br" {
					parts = append(parts, "\n")
					continue
				}
				start, ok := parseTTMLTime(s.attr("begin"), fps)
				word := strings.TrimSpace(collapseSpace(s.Text))
				if !ok || word == "" {
					return lineOnly(begin, text)
				}
				parts = append(parts, fmt.Sprintf("<%s>%s", formatLRCStamp(start), word))
			}
			if text == "" {
				text = strings.Join(wordsOf(parts), "")
			}
			words = parts
			_ = lineEnd
		}
	}
	if text == "" {
		return "", false
	}
	if len(words) > 0 {
		return fmt.Sprintf("[%s]%s\n", formatLRCStamp(begin), strings.Join(words, " ")), true
	}
	return lineOnly(begin, text)
}

func lineOnly(begin int64, text string) (string, bool) {
	if text == "" {
		return "", false
	}
	return fmt.Sprintf("[%s]%s\n", formatLRCStamp(begin), text), true
}

func wordsOf(parts []string) []string {
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if i := strings.Index(p, ">"); i >= 0 {
			out = append(out, p[i+1:])
		}
	}
	return out
}

// parseTTMLTime reads the two forms a lyric file uses: a clock (with either a
// fraction or a frame count) and an offset with a unit suffix.
func parseTTMLTime(value string, fps float64) (int64, bool) {
	v := strings.TrimSpace(value)
	if v == "" {
		return 0, false
	}
	if strings.Contains(v, ":") {
		parts := strings.Split(v, ":")
		if len(parts) < 2 || len(parts) > 4 {
			return 0, false
		}
		var total float64
		for i, part := range parts {
			n, err := strconv.ParseFloat(part, 64)
			if err != nil || n < 0 {
				return 0, false
			}
			switch len(parts) - i {
			case 4:
				total += n * 3600
			case 3:
				total += n * 60
			case 2:
				total += n
			case 1:
				if i == len(parts)-1 && !strings.Contains(part, ".") {
					// The trailing field of a four-part clock counts frames.
					if len(parts) == 4 {
						if fps <= 0 {
							return 0, false
						}
						total += n / fps
						continue
					}
					total += n
					continue
				}
				total += n
			}
		}
		return int64(total*1000 + 0.5), true
	}
	for _, unit := range []struct {
		suffix string
		scale  float64
	}{{"ms", 1}, {"s", 1000}, {"m", 60000}, {"h", 3600000}} {
		if strings.HasSuffix(v, unit.suffix) {
			n, err := strconv.ParseFloat(strings.TrimSuffix(v, unit.suffix), 64)
			if err != nil || n < 0 {
				return 0, false
			}
			return int64(n*unit.scale + 0.5), true
		}
	}
	return 0, false
}

// formatLRCStamp writes milliseconds as the enhanced-LRC stamp the parser reads back.
func formatLRCStamp(ms int64) string {
	if ms < 0 {
		ms = 0
	}
	return fmt.Sprintf("%02d:%02d.%03d", ms/60000, (ms/1000)%60, ms%1000)
}

// LyricsFileToLRC converts the YAML lyric document an LRCLIB entry with word
// synchronisation carries. The subset is the one the service emits — a flat map, then
// a list of lines with start_ms/end_ms and an optional list of words with start_ms —
// so it is read as indentation rather than with a YAML dependency, and any document
// that needs more than that reports false so the caller uses the line-synced text.
func LyricsFileToLRC(doc string) (string, bool) {
	var (
		out      strings.Builder
		inLines  bool
		inWords  bool
		parts    []string
		lineText string
		lineStar int64 = -1
		wordText string
		wordStar int64 = -1
		wroteAny bool
	)
	// A word's text and its start arrive on separate lines, in either order, so they are
	// buffered until the item ends and only then written as one "<stamp>text" pair.
	commitWord := func() {
		if wordText == "" && wordStar < 0 {
			return
		}
		if wordStar >= 0 {
			parts = append(parts, fmt.Sprintf("<%s>%s", formatLRCStamp(wordStar), wordText))
		} else {
			parts = append(parts, wordText)
		}
		wordText, wordStar = "", -1
	}
	commitLine := func() {
		commitWord()
		text := strings.Join(parts, "")
		switch {
		case lineStar >= 0 && text != "":
			fmt.Fprintf(&out, "[%s]%s\n", formatLRCStamp(lineStar), text)
			wroteAny = true
		case lineStar >= 0 && lineText != "":
			fmt.Fprintf(&out, "[%s]%s\n", formatLRCStamp(lineStar), lineText)
			wroteAny = true
		case lineText != "":
			// Text the document never timed still belongs on screen; the caller reads it
			// as an unsynchronised line rather than losing it. The synced flag comes from
			// the parsed result, so a document of only untimed text is not mistaken for
			// word timing.
			fmt.Fprintf(&out, "%s\n", lineText)
			wroteAny = true
		}
		parts, lineText, lineStar, inWords = nil, "", -1, false
	}
	for _, raw := range strings.Split(doc, "\n") {
		line := strings.TrimRight(raw, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		if !inLines {
			if strings.TrimSpace(line) == "lines:" {
				inLines = true
			}
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " "))
		trimmed := strings.TrimSpace(line)
		if indent == 0 && trimmed == "lines:" {
			continue
		}
		// A top-level key after the list means the document ended.
		if indent == 0 && !strings.HasPrefix(trimmed, "-") {
			break
		}
		if strings.HasPrefix(trimmed, "- ") {
			if indent > 0 {
				// An indented item is a word of the line being read.
				commitWord()
				inWords = true
			} else {
				commitLine()
			}
			trimmed = strings.TrimSpace(strings.TrimPrefix(trimmed, "-"))
		}
		key, value, kind := parseYAMLLine(trimmed)
		switch kind {
		case yamlLineNested:
			// "words:" opens the word list of the line being read; anything else the
			// document nests is not something this reader needs.
			if key == "words" {
				inWords = true
			}
			continue
		case yamlLineUnreadable:
			// A block scalar, a flow collection or a bare scalar is more YAML than this
			// reader claims. Guessing would silently drop text, so the caller is told to
			// use the line-synced form instead.
			return "", false
		}
		switch key {
		case "text":
			if inWords {
				wordText = value
			} else {
				lineText = value
			}
		case "start_ms":
			ms, err := strconv.ParseInt(value, 10, 64)
			if err != nil {
				return "", false
			}
			if inWords {
				wordStar = ms
			} else {
				lineStar = ms
			}
		case "end_ms", "type", "syllable_type", "language":
			// Line end times are implied by the next line, and the annotation fields
			// are not something the display model carries.
		default:
			// An unrecognised field inside a word item means the document is shaped
			// differently than the subset this reader knows.
			if inWords {
				return "", false
			}
		}
	}
	commitLine()
	return out.String(), wroteAny
}

// yamlLineKind separates the three shapes a lyric document's line can have.
type yamlLineKind int

const (
	yamlLineScalar     yamlLineKind = iota // "key: value"
	yamlLineNested                         // "key:" — a nested mapping with no value
	yamlLineUnreadable                     // block scalar, flow collection, anchor, no colon
)

// parseYAMLLine splits "key: value" and removes the quoting a YAML scalar may use.
func parseYAMLLine(trimmed string) (key, value string, kind yamlLineKind) {
	i := strings.Index(trimmed, ":")
	if i <= 0 {
		return "", "", yamlLineUnreadable
	}
	key = strings.TrimSpace(trimmed[:i])
	value = strings.TrimSpace(trimmed[i+1:])
	if value == "" {
		if key == "" {
			return "", "", yamlLineUnreadable
		}
		return key, "", yamlLineNested
	}
	switch {
	case strings.HasPrefix(value, "|"), strings.HasPrefix(value, ">"),
		strings.HasPrefix(value, "["), strings.HasPrefix(value, "{"),
		strings.HasPrefix(value, "&"), strings.HasPrefix(value, "*"), strings.HasPrefix(value, "!"):
		return "", "", yamlLineUnreadable
	case strings.HasPrefix(value, "'") && strings.HasSuffix(value, "'") && len(value) > 1:
		return key, strings.ReplaceAll(strings.Trim(value, "'"), "''", "'"), yamlLineScalar
	case strings.HasPrefix(value, `"`) && strings.HasSuffix(value, `"`) && len(value) > 1:
		unquoted, err := strconv.Unquote(value)
		if err != nil {
			return "", "", yamlLineUnreadable
		}
		return key, unquoted, yamlLineScalar
	}
	return key, value, yamlLineScalar
}

func collapseSpace(s string) string {
	return strings.Join(strings.FieldsFunc(s, func(r rune) bool {
		return unicode.IsSpace(r)
	}), " ")
}
