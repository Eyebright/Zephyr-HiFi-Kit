//go:build windows

package main

import (
	"fmt"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

// launcher_draw_windows.go paints the picker. It is the only screen the remote owns;
// everything after it is the server's own page, so the drawing stays deliberately
// plain: a row per server, a pairing code, a countdown.

func (l *launcher) onPaint() {
	var ps paintstruct
	hdc := syscall.Handle(call2(procBeginPaint, uintptr(l.hwnd), uintptr(unsafe.Pointer(&ps))))
	var b rect
	procGetClientRect.Call(uintptr(l.hwnd), uintptr(unsafe.Pointer(&b)))
	pb := beginPaintBuffer(hdc, b.right, b.bottom)
	l.draw(pb.hdc, b)
	pb.end(hdc)
	call2(procEndPaint, uintptr(l.hwnd), uintptr(unsafe.Pointer(&ps)))
}

func (l *launcher) draw(hdc syscall.Handle, b rect) {
	l.hits = nil
	bg := brush(colBG)
	fillRect(hdc, b, bg)
	call1(procDeleteObject, uintptr(bg))

	m := l.px(22)
	text(hdc, "Zephyr 遥控器", rect{m, l.px(24), b.right - m, l.px(58)}, l.fonts[1], colText, dtLeft)
	text(hdc, "发现服务器 → 配对 → 使用服务端界面", rect{m, l.px(58), b.right - m, l.px(80)},
		l.fonts[2], colDim, dtLeft)
	l.separator(hdc, m, b.right-m)

	l.mu.Lock()
	stage, code, note, rows := l.stage, l.code, l.note, append([]launcherRow(nil), l.rows...)
	expires, scan, target := l.expires, l.scanNote, l.target
	l.mu.Unlock()

	if stage == "pairing" {
		l.drawPairing(hdc, b, m, target, code, note, expires)
		return
	}
	l.drawList(hdc, b, m, rows, scan, note)
}

func (l *launcher) separator(hdc syscall.Handle, x1, x2 int32) {
	p := pen(colLine)
	old := call2(procSelectObject, uintptr(hdc), uintptr(p))
	y := l.px(92)
	procMoveToEx.Call(uintptr(hdc), uintptr(x1), uintptr(y), 0)
	procLineTo.Call(uintptr(hdc), uintptr(x2), uintptr(y))
	call2(procSelectObject, uintptr(hdc), old)
	call1(procDeleteObject, uintptr(p))
}

func (l *launcher) drawList(hdc syscall.Handle, b rect, m int32, rows []launcherRow, scan, note string) {
	text(hdc, "选择一台服务器", rect{m, l.px(102), b.right - m, l.px(122)}, l.fonts[2], colDim, dtLeft)

	const bottomBlock = 132 // logical px reserved for the manual row, buttons and note
	y := l.px(128)
	rowH := l.px(62)
	shown := 0
	for i, r := range rows {
		if y+rowH > b.bottom-l.px(bottomBlock) {
			break
		}
		l.drawRow(hdc, rect{m, y, b.right - m, y + rowH}, i, r)
		y += rowH + l.px(8)
		shown++
	}
	switch {
	case len(rows) == 0:
		text(hdc, scan, rect{m, y, b.right - m, y + l.px(22)}, l.fonts[0], colDim, dtLeft)
	case len(rows) > shown:
		text(hdc, fmt.Sprintf("另有 %d 台未显示，可用下方手动地址连接", len(rows)-shown),
			rect{m, y, b.right - m, y + l.px(20)}, l.fonts[2], colDim, dtLeft)
	}

	text(hdc, "手动输入服务器地址（例如 http://192.168.0.6:80）", rect{m, b.bottom - l.px(bottomBlock) + l.px(2), b.right - m,
		b.bottom - l.px(bottomBlock) + l.px(22)}, l.fonts[2], colDim, dtLeft)
	// The EDIT itself is placed by (l.layout), which also runs on WM_SIZE. It stays
	// empty: a pre-filled example is a value, and Enter on a value dials it.

	btn := l.px(34)
	l.button(hdc, rect{m, b.bottom - l.px(52), m + l.px(116), b.bottom - l.px(52) + btn}, "重新扫描", hitScan, false)
	l.button(hdc, rect{b.right - m - l.px(96), b.bottom - l.px(98), b.right - m, b.bottom - l.px(98) + btn},
		"连接", hitManual, true)

	if note != "" {
		nh := l.px(20) * int32(len(strings.Split(note, "\n")))
		drawText(hdc, note, rect{m + l.px(128), b.bottom - l.px(58) - nh, b.right - m - l.px(100), b.bottom - l.px(52)},
			l.fonts[2], colAccent, dtWordBreak|dtNoPrefix)
	}
}

func (l *launcher) drawRow(hdc syscall.Handle, r rect, idx int, row launcherRow) {
	card := brush(colCard)
	ln := pen(colLine)
	roundRect(hdc, r, card, ln, l.px(12))
	call1(procDeleteObject, uintptr(card))
	call1(procDeleteObject, uintptr(ln))

	// A paired row keeps a colored spine so the ready-to-open one is findable
	// without reading.
	if row.paired {
		sb := brush(colOK)
		roundRect(hdc, rect{r.left, r.top + l.px(14), r.left + l.px(4), r.bottom - l.px(14)}, sb, sb, l.px(2))
		call1(procDeleteObject, uintptr(sb))
	}

	name := fallback(row.name, hostOf(row.base))
	text(hdc, name, rect{r.left + l.px(16), r.top + l.px(9), r.right - l.px(92), r.top + l.px(32)},
		l.fonts[1], colText, dtLeft)
	text(hdc, row.sub, rect{r.left + l.px(16), r.top + l.px(34), r.right - l.px(92), r.top + l.px(54)},
		l.fonts[2], colDim, dtLeft)

	badge, col := "需配对", colDim
	switch {
	case row.paired:
		badge, col = "已配对", colOK
	case row.free || strings.Contains(row.sub, "免配对"):
		badge, col = "免配对", colOK
	}
	text(hdc, badge, rect{r.right - l.px(92), r.top + l.px(20), r.right - l.px(16), r.top + l.px(44)},
		l.fonts[2], col, dtRight)

	l.hits = append(l.hits, uiHit{kind: hitRow, idx: idx, r: r})
}

func (l *launcher) drawPairing(hdc syscall.Handle, b rect, m int32, target, code, note string, expires time.Time) {
	card := rect{m, l.px(118), b.right - m, l.px(420)}
	f := brush(colCardSel)
	ln := pen(colLine)
	roundRect(hdc, card, f, ln, l.px(16))
	call1(procDeleteObject, uintptr(f))
	call1(procDeleteObject, uintptr(ln))

	host := hostOf(target)
	if host == "" {
		host = "服务器"
	}
	text(hdc, "为 "+host+" 配对", rect{card.left + l.px(20), card.top + l.px(18), card.right - l.px(20),
		card.top + l.px(46)}, l.fonts[1], colText, dtLeft)

	if code == "" {
		drawText(hdc, fallback(note, "正在连接…"), rect{card.left + l.px(20), card.top + l.px(150),
			card.right - l.px(20), card.top + l.px(220)}, l.fonts[0], colDim, dtCenter|dtWordBreak|dtNoPrefix)
	} else {
		text(hdc, "配对码", rect{card.left, card.top + l.px(62), card.right, card.top + l.px(84)},
			l.fonts[2], colDim, dtCenter)
		// Spaced digits: the code is read across a room and typed under a countdown.
		text(hdc, spaced(code), rect{card.left, card.top + l.px(88), card.right, card.top + l.px(150)},
			l.fonts[3], colAccent, dtCenter)
		left := time.Until(expires)
		if left < 0 {
			left = 0
		}
		text(hdc, "等待管理员批准 · 剩 "+fmtDuration(left), rect{card.left, card.top + l.px(160), card.right,
			card.top + l.px(184)}, l.fonts[0], colDim, dtCenter)
		if note != "" {
			drawText(hdc, note, rect{card.left + l.px(24), card.top + l.px(200), card.right - l.px(24),
				card.bottom - l.px(64)}, l.fonts[2], colDim, dtWordBreak|dtNoPrefix)
		}
	}

	btn := l.px(34)
	l.button(hdc, rect{card.right - l.px(124), card.bottom - btn - l.px(18), card.right - l.px(20),
		card.bottom - l.px(18)}, "取消配对", hitCancel, false)
	l.button(hdc, rect{card.left + l.px(20), card.bottom - btn - l.px(18), card.left + l.px(140),
		card.bottom - l.px(18)}, "打开浏览器版", hitBrowser, false)
}

// button draws one rounded command and records its click region.
func (l *launcher) button(hdc syscall.Handle, r rect, label string, kind int, primary bool) {
	bg, fg := colCardSel, colText
	if primary {
		bg, fg = rgb(198, 74, 68), rgb(255, 255, 255)
	}
	b := brush(bg)
	p := pen(colLine)
	roundRect(hdc, r, b, p, l.px(10))
	call1(procDeleteObject, uintptr(b))
	call1(procDeleteObject, uintptr(p))
	text(hdc, label, inflate(r, l.px(2)), l.fonts[1], fg, dtCenter)
	l.hits = append(l.hits, uiHit{kind: kind, r: r})
}

// spaced puts breathing room between the digits of a pairing code.
func spaced(s string) string { return strings.Join(strings.Split(s, ""), " ") }

func fmtDuration(d time.Duration) string {
	s := int(d.Seconds())
	if s < 60 {
		return fmt.Sprintf("%d 秒", s)
	}
	return fmt.Sprintf("%d 分 %02d 秒", s/60, s%60)
}
