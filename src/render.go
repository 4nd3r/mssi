// Rendering and scrollback: prompt construction, styled text runs, grapheme
// wrapping, chat-row drawing and the per-line tone marks.

package main

import (
	"strconv"
	"strings"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/uniseg"
)

// maxOff is the largest scroll offset for the current slot: enough to bring
// its first line to the top of the chat area.
func (a *App) maxOff() int {
	if a.scr == nil {
		return 0
	}
	w, h := a.scr.Size()
	if w < 8 || h < 2 {
		return 0
	}
	max := len(wrapLines(a.slots[a.cur].lines, w)) - (h - 1)
	if max < 0 {
		max = 0
	}
	return max
}

// scrollCur scrolls the current slot by d wrapped lines; positive goes back
// into history.
func (a *App) scrollCur(d int) {
	s := a.slots[a.cur]
	s.off += d
	if max := a.maxOff(); s.off > max {
		s.off = max
	}
	if s.off < 0 {
		s.off = 0
	}
	a.dirty = true
}

// scrollPage scrolls by one screenful of chat lines.
func (a *App) scrollPage(d int) {
	if a.scr == nil {
		return
	}
	_, h := a.scr.Size()
	a.scrollCur(d * (h - 1))
}

func (a *App) render() {
	scr := a.scr
	w, h := scr.Size()
	scr.SetStyle(tcell.StyleDefault)
	scr.Clear()
	if h < 2 || w < 8 {
		scr.Show()
		return
	}
	chatH := h - 1

	s := a.slots[a.cur]
	lines := wrapLines(s.lines, w)
	maxOff := len(lines) - chatH
	if maxOff < 0 {
		maxOff = 0
	}
	if s.off > maxOff {
		s.off = maxOff
	}
	if s.off < 0 {
		s.off = 0
	}
	end := len(lines) - s.off
	start := end - chatH
	if start < 0 {
		start = 0
	}
	hoverSrc := -1
	if a.hover > 0 {
		if idx := start + a.hover - 1; idx >= start && idx < end {
			hoverSrc = lines[idx].src
		}
	}
	for y, i := 0, start; i < end; y, i = y+1, i+1 {
		drawRow(scr, y, w, lines[i])
		if hoverSrc >= 0 && lines[i].src == hoverSrc {
			invertRow(scr, y, w)
		}
	}

	a.drawBar(h-1, w)
	scr.Show()
}

// drawBar draws the prompt and the input, with the activity indicator and the
// scope/out-path right-aligned.
func (a *App) drawBar(row, w int) {
	scr := a.scr
	left := a.prompt()

	var act []string
	for i := 0; i < len(a.slots); i++ {
		if a.slots[i].activity {
			act = append(act, activityKey(i))
		}
	}
	counter := ""
	if lim := a.inputLimit(); lim > 0 && len(a.input) > 0 {
		if used := inputBytes(a.input); used*2 > lim {
			rem := lim - used
			if rem < 0 {
				rem = 0
			}
			counter = strconv.Itoa(rem)
		}
	}
	var parts []string
	actText := strings.Join(act, ",")
	if actText != "" {
		parts = append(parts, actText)
	}
	cur := a.slots[a.cur]
	info := a.promptInfo(cur)
	infoTone := toneNormal
	if cur.target != nil {
		switch cur.target.kind {
		case channelKind:
			// The scope is dimmed when it is the channel's default; an override
			// (labelled with "!") is bright.
			infoTone = toneDark
			if strings.HasPrefix(info, "!") {
				infoTone = toneLight
			}
		case dmKind:
			infoTone = toneDark // the contact's out path
		}
	}
	if info != "" {
		parts = append(parts, info)
	}
	right := strings.Join(parts, " ")

	col := 0
	for _, s := range a.promptSegs() {
		col = drawText(scr, col, row, w-col, s.text, s.tone)
	}
	x := textWidth(left)
	rightW := textWidth(right)
	limit := w - rightW
	if rightW > 0 {
		limit--
	}
	if limit > w || limit < x {
		limit = w
	}
	avail := limit - x

	// Scroll the input by display columns, not runes: wide graphemes take
	// two cells. cols[i] is the column where rune i starts. The counter is
	// drawn inline right after the cursor, so reserve its width plus one cell.
	cols := cellCols(a.input)
	start, end := 0, 0
	showCounter := false
	if avail > 0 {
		textAvail := avail
		if counter != "" {
			// At the end the cursor cell sits between text and counter; with
			// the cursor on a character the counter inserts directly after it.
			ins := textWidth(counter)
			if a.curPos >= len(a.input) {
				ins++
			}
			if textAvail-ins >= 1 {
				textAvail -= ins
				showCounter = true
			}
		}
		for start < a.curPos && cols[a.curPos]-cols[start] > textAvail {
			start++
		}
		end = start
		for end < len(a.input) && cols[end+1]-cols[start] <= textAvail {
			end++
		}
		preEnd := a.curPos
		if preEnd > end {
			preEnd = end
		}
		col := drawText(scr, x, row, textAvail, string(a.input[start:preEnd]), toneNormal)
		if !showCounter {
			drawText(scr, col, row, textAvail, string(a.input[preEnd:end]), toneNormal)
		} else if a.curPos < end {
			// Cursor sits on a character: draw it, put the counter right after
			// it, and continue the remaining text after the counter.
			col = drawText(scr, col, row, textAvail, string(a.input[a.curPos:a.curPos+1]), toneNormal)
			cw := textWidth(counter)
			drawText(scr, col, row, cw, counter, toneLight)
			drawText(scr, col+cw, row, limit-(col+cw), string(a.input[a.curPos+1:end]), toneNormal)
		} else {
			// Cursor at the end: counter runs ahead of the cursor cell.
			cxAt := x + cols[a.curPos] - cols[start]
			drawText(scr, cxAt+1, row, textWidth(counter), counter, toneLight)
		}
	}
	if rightW > 0 {
		// Activity keys are bright, the scope/path after them is dim (or
		// bright for a scope override).
		rx := w - rightW
		if actText != "" {
			aw := textWidth(actText)
			drawText(scr, rx, row, aw, actText, toneLight)
			rx += aw + 1
		}
		if info != "" {
			drawText(scr, rx, row, textWidth(info), info, infoTone)
		}
	}

	cx := x
	if avail > 0 {
		cx = x + cols[a.curPos] - cols[start]
	}
	if cx >= w {
		cx = w - 1
	}
	if cx < 0 {
		cx = 0
	}
	scr.ShowCursor(cx, row)
}

// promptSegs is the left prompt split into styled runs: the slot key and the
// "> "/"# " suffix are dim, the title is bright, the scroll offset stays plain.
// Control is just the suffix.
func (a *App) promptSegs() []seg {
	s := a.slots[a.cur]
	var out []seg
	add := func(text string, t tone) {
		if text != "" {
			out = append(out, seg{text: text, tone: t})
		}
	}
	if a.cur != 0 {
		add(slotKey(a.cur)+" ", toneLight)
		add(s.title(), toneNormal)
	}
	if s.off > 0 {
		if len(out) > 0 {
			add(" ", toneNormal)
		}
		add("-"+strconv.Itoa(s.off), toneNormal)
	}
	suffix := "> "
	if s.target != nil && (s.target.kind == dmKind || s.target.kind == statusKind) {
		switch s.target.mode {
		case modeCLI:
			suffix = "# "
		case modeRequest:
			suffix = "! "
		}
	}
	// The mode symbol is bright, the trailing space normal.
	add(suffix[:1], toneLight)
	add(suffix[1:], toneNormal)
	return out
}

// prompt is the left prompt as plain text.
func (a *App) prompt() string {
	var b strings.Builder
	for _, s := range a.promptSegs() {
		b.WriteString(s.text)
	}
	return b.String()
}

// tone is a foreground intensity using the terminal's own colour: normal,
// dark (dim) or light (bold). No colour value is ever chosen here.
type tone int

const (
	toneNormal tone = iota
	toneDark
	toneLight
)

func styleOf(t tone) tcell.Style {
	s := tcell.StyleDefault
	switch t {
	case toneDark:
		s = s.Dim(true)
	case toneLight:
		s = s.Bold(true)
	}
	return s
}

// cluster is one grapheme cluster with its display width and tone.
type cluster struct {
	s    string
	w    int
	tone tone
}

// seg is a run of text drawn in one tone.
type seg struct {
	text string
	tone tone
}

// row is one drawn chat row: styled text plus its right-aligned meta. brights
// lists meta byte ranges drawn bright: the observer field of a channel message
// with no evidence of being on the air yet, or a listing row's F and slot key.
type row struct {
	segs    []seg
	meta    string
	brights [][2]int
	src     int // source line index, so hover can invert all wrapped rows
}

// text is the row's plain text.
func (r row) text() string {
	var b strings.Builder
	for _, s := range r.segs {
		b.WriteString(s.text)
	}
	return b.String()
}

// wrapLines renders every chat line; the metadata goes right-aligned on the
// first wrapped row of its line, and the text is wrapped narrow enough to leave
// room for it.
func wrapLines(in []*line, width int) []row {
	var out []row
	for n, l := range in {
		rows := wrapLine(l, width)
		for i := range rows {
			rows[i].src = n
		}
		out = append(out, rows...)
	}
	return out
}

func wrapLine(l *line, width int) []row {
	meta, brights := l.metaParts()
	reserve := 0
	if meta != "" {
		reserve = textWidth(meta) + 1
		if reserve >= width {
			meta, reserve = "", 0
		}
	}
	// Wrapped continuation rows hang under the message text, so a long message
	// reads as one block under its sender instead of spilling to column 0. The
	// meta sits on the first row (with the timestamp and sender), so follow-on
	// rows get the full width minus the hang indent.
	indent := hangIndent(l)
	firstW := width - reserve
	contW := width - indent
	if contW < 1 {
		indent = 0
		contW = width
	}
	if firstW < 1 {
		firstW = 1
	}
	wrapped := wrapHang(lineClusters(l), firstW, contW, indent)
	rows := make([]row, len(wrapped))
	for i, cs := range wrapped {
		rows[i].segs = mergeSegs(cs)
	}
	if meta != "" {
		first := &rows[0]
		first.meta = meta
		if l.listRow || l.unheard() {
			first.brights = brights
		}
	}
	return rows
}

// hangIndent is the display column where a line's message body starts: after
// "HH:MM:SS " and, for chat messages with a sender, "sender ". Plain lines
// without a timestamp start at column 0.
func hangIndent(l *line) int {
	if len(l.text) <= 8 || l.text[2] != ':' || l.text[5] != ':' {
		return 0
	}
	ind := 9 // "HH:MM:SS "
	if s := l.lineSender(); s != "" && len(l.text) >= 9+len(s) &&
		l.text[8] == ' ' && l.text[9:9+len(s)] == s {
		ind += textWidth(s) + 1
	}
	return ind
}

// wrapHang wraps clusters like wrapClusters, but continuation rows are
// narrower by indent columns and prefixed with indent spaces. firstW is the
// width available to the first row (meta reservation included in both).
func wrapHang(cs []cluster, firstW, contW, indent int) [][]cluster {
	if firstW < 1 {
		return [][]cluster{cs}
	}
	var out [][]cluster
	for row := 0; ; row++ {
		limit := firstW
		if row > 0 {
			limit = contW
		}
		if limit < 1 {
			limit = 1
		}
		w, cut := 0, 0
		for cut < len(cs) && w+cs[cut].w <= limit {
			w += cs[cut].w
			cut++
		}
		if cut == len(cs) {
			if row > 0 && indent > 0 {
				cs = append(indentClusters(indent), cs...)
			}
			return append(out, cs)
		}
		if cut == 0 {
			cut = 1 // the first grapheme alone is wider than a row
		}
		brk := cut
		for i := cut; i > 0; i-- {
			if cs[i-1].s == " " {
				brk = i
				break
			}
		}
		// Never leave the first row as just "HH:MM:SS sender": if the next
		// word is longer than the space left, break it at the row edge instead
		// of breaking at the space before it.
		if row == 0 && indent > 0 && brk <= indent {
			brk = cut
		}
		chunk := cs[:brk]
		if row > 0 && indent > 0 {
			chunk = append(indentClusters(indent), chunk...)
		}
		out = append(out, chunk)
		cs = cs[brk:]
		for len(cs) > 0 && cs[0].s == " " {
			cs = cs[1:]
		}
		if len(cs) == 0 {
			return append(out, nil)
		}
	}
}

// indentClusters is a fresh run of indent normal-tone space clusters.
func indentClusters(indent int) []cluster {
	cs := make([]cluster, indent)
	for i := range cs {
		cs[i] = cluster{s: " ", w: 1}
	}
	return cs
}

// lineClusters splits a line into grapheme clusters, dimming the timestamp and
// brightening the sender of a chat message. The message text itself is never
// dimmed; a channel message with no evidence of being on the air is marked by a
// bright observer meta field instead (see drawRow).
func lineClusters(l *line) []cluster {
	type mark struct {
		start, end int // byte range
		tone       tone
	}
	var marks []mark
	// Data-slot lines start with "HH:MM:SS ", the timestamp is the first 8
	// bytes and the name column starts at byte 9.
	if len(l.text) > 8 && l.text[2] == ':' && l.text[5] == ':' {
		marks = append(marks, mark{0, 8, toneDark})
		if s := l.lineSender(); s != "" && len(l.text) >= 9+len(s) &&
			l.text[8] == ' ' && l.text[9:9+len(s)] == s {
			marks = append(marks, mark{9, 9 + len(s), toneLight})
		}
	}
	if l.cmdEcho {
		marks = append(marks, mark{0, 2, toneDark})
	}
	if l.logLine && l.levelEnd > 0 && l.moduleEnd > l.levelEnd && len(l.text) >= l.moduleEnd {
		marks = append(marks,
			mark{0, l.levelEnd, toneLight},
			mark{l.levelEnd + 1, l.moduleEnd, toneDark})
	}
	if l.dimPrefix > 0 && len(l.text) >= l.dimPrefix {
		marks = append(marks, mark{0, l.dimPrefix, toneDark})
	}
	if l.listRow && l.idEnd > l.idStart && len(l.text) >= l.idEnd {
		// "<letter> <identifier> <name>" with right-aligned tail: the
		// identifier is dim; the type letter and name stay normal (meta draws
		// dim itself, with F and the slot key bright).
		marks = append(marks, mark{l.idStart, l.idEnd, toneDark})
	}
	var cs []cluster
	gr := uniseg.NewGraphemes(l.text)
	pos := 0
	for gr.Next() {
		s := gr.Str()
		t := toneNormal
		for _, m := range marks {
			if pos >= m.start && pos+len(s) <= m.end {
				t = m.tone
			}
		}
		cs = append(cs, cluster{s: s, w: gr.Width(), tone: t})
		pos += len(s)
	}
	return cs
}

// mergeSegs joins adjacent clusters that share a tone.
func mergeSegs(cs []cluster) []seg {
	out := make([]seg, 0, len(cs))
	for _, c := range cs {
		if n := len(out); n > 0 && out[n-1].tone == c.tone {
			out[n-1].text += c.s
			continue
		}
		out = append(out, seg{text: c.s, tone: c.tone})
	}
	return out
}

// drawRow draws the text and, if present, its metadata at the right edge.
func drawRow(scr tcell.Screen, y, w int, r row) {
	col := 0
	for _, s := range r.segs {
		col = drawText(scr, col, y, w-col, s.text, s.tone)
	}
	if r.meta == "" {
		return
	}
	mw := textWidth(r.meta)
	if mw+1 > w {
		return
	}
	x := w - mw
	pos := 0
	for _, br := range r.brights {
		start, end := br[0], br[1]
		if start < pos || end <= start || end > len(r.meta) {
			continue
		}
		if start > pos {
			part := r.meta[pos:start]
			x = drawText(scr, x, y, textWidth(part), part, toneDark)
		}
		part := r.meta[start:end]
		x = drawText(scr, x, y, textWidth(part), part, toneLight)
		pos = end
	}
	if pos < len(r.meta) {
		part := r.meta[pos:]
		drawText(scr, x, y, textWidth(part), part, toneDark)
	}
}

// invertRow reverses every cell in a screen row (mouse hover highlight) with
// one uniform style: all text the same colour, no bold/dim.
func invertRow(scr tcell.Screen, y, w int) {
	st := styleOf(toneNormal).Reverse(true)
	for x := 0; x < w; x++ {
		mainc, combc, _, width := scr.GetContent(x, y)
		if mainc == 0 {
			// trailing cell of a wide grapheme: the main cell carries the style
			continue
		}
		scr.SetContent(x, y, mainc, combc, st)
		if width > 1 {
			x += width - 1
		}
	}
}

// wrapText breaks text into lines of at most width display columns,
// preferring to break at a space. Wide graphemes (emoji, CJK) count as two
// columns, so the cut can land between two runes of one grapheme.
func wrapText(text string, width int) []string {
	wrapped := wrapClusters(textClusters(text), width)
	out := make([]string, len(wrapped))
	for i, cs := range wrapped {
		var b strings.Builder
		for _, c := range cs {
			b.WriteString(c.s)
		}
		out[i] = b.String()
	}
	return out
}

func textClusters(text string) []cluster {
	var cs []cluster
	gr := uniseg.NewGraphemes(text)
	for gr.Next() {
		cs = append(cs, cluster{s: gr.Str(), w: gr.Width(), tone: toneNormal})
	}
	return cs
}

// wrapClusters breaks clusters into rows of at most width display columns,
// preferring to break at a space.
func wrapClusters(cs []cluster, width int) [][]cluster {
	if width < 1 {
		return [][]cluster{cs}
	}
	var out [][]cluster
	for {
		w, cut := 0, 0
		for cut < len(cs) && w+cs[cut].w <= width {
			w += cs[cut].w
			cut++
		}
		if cut == len(cs) {
			return append(out, cs)
		}
		if cut == 0 {
			cut = 1 // the first grapheme alone is wider than a line
		}
		brk := cut
		for i := cut; i > 0; i-- {
			if cs[i-1].s == " " {
				brk = i
				break
			}
		}
		out = append(out, cs[:brk])
		cs = cs[brk:]
		for len(cs) > 0 && cs[0].s == " " {
			cs = cs[1:]
		}
		if len(cs) == 0 {
			return append(out, nil)
		}
	}
}

// textWidth is the number of terminal cells s occupies.
func textWidth(s string) int { return uniseg.StringWidth(s) }

// cellCols maps every rune index of r to the display column at which it
// starts, plus a final entry for the end of the string. All runes of a wide or
// joined grapheme share the same starting column.
func cellCols(r []rune) []int {
	cols := make([]int, len(r)+1)
	i, col := 0, 0
	gr := uniseg.NewGraphemes(string(r))
	for gr.Next() {
		n := len(gr.Runes())
		for k := 0; k < n && i+k < len(r); k++ {
			cols[i+k] = col
		}
		i += n
		col += gr.Width()
	}
	cols[len(r)] = col
	return cols
}

func drawText(scr tcell.Screen, x, y, max int, s string, t tone) int {
	col := x
	st := styleOf(t)
	gr := uniseg.NewGraphemes(s)
	for gr.Next() {
		w := gr.Width()
		if col+w > x+max {
			return col
		}
		rs := gr.Runes()
		scr.SetContent(col, y, rs[0], rs[1:], st)
		col += w
	}
	return col
}
