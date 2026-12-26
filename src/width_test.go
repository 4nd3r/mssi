package main

import (
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
)

func TestTextWidth(t *testing.T) {
	cases := []struct {
		s string
		w int
	}{
		{"abc", 3},
		{"🤖", 2},
		{"🦫", 2},
		{"a🤖b", 4},
		{"13:29:56 Iuridicum 🤖 pong", 26},
		{"", 0},
	}
	for _, c := range cases {
		if got := textWidth(c.s); got != c.w {
			t.Errorf("textWidth(%q) = %d, want %d", c.s, got, c.w)
		}
	}
}

func TestCellCols(t *testing.T) {
	cols := cellCols([]rune("a🤖b"))
	want := []int{0, 1, 3, 4}
	if len(cols) != len(want) {
		t.Fatalf("got %v, want %v", cols, want)
	}
	for i := range want {
		if cols[i] != want[i] {
			t.Fatalf("got %v, want %v", cols, want)
		}
	}
}

func TestWrapTextWide(t *testing.T) {
	// "aaaa" + emoji fills exactly 6 columns; the rest wraps.
	got := wrapText("aaaa🤖bbbb", 6)
	want := []string{"aaaa🤖", "bbbb"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("got %q, want %q", got, want)
	}

	// A wide grapheme must not be split across lines.
	got = wrapText("🤖🤖🤖", 2)
	if len(got) != 3 {
		t.Fatalf("got %q, want three single-emoji lines", got)
	}
	for _, l := range got {
		if textWidth(l) > 2 {
			t.Fatalf("line %q is wider than 2 columns", l)
		}
	}
}

func TestDrawTextWide(t *testing.T) {
	scr := tcell.NewSimulationScreen("UTF-8")
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	scr.SetSize(10, 1)
	drawText(scr, 0, 0, 10, "a🤖b", toneNormal)
	scr.Show()

	cells, _, _ := scr.GetContents()
	cellRunes := func(x int) []rune { return cells[x].Runes }
	if got := string(cellRunes(0)); got != "a" {
		t.Errorf("cell 0 = %q, want a", got)
	}
	if got := string(cellRunes(1)); got != "🤖" {
		t.Errorf("cell 1 = %q, want 🤖", got)
	}
	if got := string(cellRunes(3)); got != "b" {
		t.Errorf("cell 3 = %q, want b (emoji takes two cells)", got)
	}
}

// TestRenderEmojiKeepsArrow is the regression test for wide emoji eating the
// character after them: the "p" in "13:29:56 Iuridicum 🤖 pong" must still be
// drawn.
func TestRenderEmojiKeepsArrow(t *testing.T) {
	scr := tcell.NewSimulationScreen("UTF-8")
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	scr.SetSize(40, 5)

	app := testApp()
	app.scr = scr
	app.slots[1].target = &target{kind: "channel", name: "Public"}
	app.slots[1].lines = []*line{{text: "13:29:56 Iuridicum 🤖 pong"}}
	app.cur = 1
	app.render()

	cells, w, _ := scr.GetContents()
	var line strings.Builder
	for x := 0; x < w; x++ {
		line.WriteString(string(cells[x].Runes))
	}
	if !strings.Contains(line.String(), "🤖 pong") {
		t.Fatalf("screen line %q lost the character after the emoji", line.String())
	}

	// The bar should show the prompt and the emoji must not shift it.
	bar := ""
	for x := 0; x < w; x++ {
		bar += string(cells[4*w+x].Runes)
	}
	if !strings.HasPrefix(bar, "1 C Public> ") {
		t.Fatalf("bar = %q, want it to start with the prompt", bar)
	}
}

// TestDrawBarWideInput checks that the cursor column accounts for a wide
// grapheme in the typed input.
func TestDrawBarWideInput(t *testing.T) {
	scr := tcell.NewSimulationScreen("UTF-8")
	scr.Init()
	scr.SetSize(20, 1)

	app := testApp()
	app.scr = scr
	app.input = []rune("a🤖")
	app.curPos = len(app.input)
	app.drawBar(0, 20)

	x, y, _ := scr.GetCursor()
	if y != 0 || x != 5 {
		t.Fatalf("cursor at %d,%d, want 5,0 (prompt 2 cells + a + emoji 2 cells)", x, y)
	}
}

// TestWrapLineHangingIndent: wrapped chat rows continue under the message text
// (after "HH:MM:SS sender "), not at column 0.
func TestWrapLineHangingIndent(t *testing.T) {
	l := &line{
		text: "13:29:56 Foo one two three four five six seven",
		msg:  &message{Sender: "Foo"},
	}
	rows := wrapLine(l, 24)
	if len(rows) < 2 {
		t.Fatalf("expected wrapping, got %d rows", len(rows))
	}
	if got := rows[0].text(); !strings.HasPrefix(got, "13:29:56 Foo one") {
		t.Fatalf("row 0 = %q", got)
	}
	for i, r := range rows[1:] {
		txt := r.text()
		if !strings.HasPrefix(txt, strings.Repeat(" ", 13)+"t") &&
			!strings.HasPrefix(txt, strings.Repeat(" ", 13)) {
			t.Errorf("row %d = %q, want 13-space hanging indent", i+1, txt)
		}
		if textWidth(txt) > 24 {
			t.Errorf("row %d too wide: %q (%d)", i+1, txt, textWidth(txt))
		}
	}

	// A line with no sender hangs after the timestamp only.
	l2 := &line{text: "13:29:56 one two three four five six", msg: &message{}}
	rows = wrapLine(l2, 20)
	if len(rows) < 2 || !strings.HasPrefix(rows[1].text(), strings.Repeat(" ", 9)) {
		t.Fatalf("no-sender continuation = %q", rows[1].text())
	}
}

// TestRenderHangingIndent: the screen shows the continuation under the text.
func TestRenderHangingIndent(t *testing.T) {
	scr := tcell.NewSimulationScreen("UTF-8")
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	scr.SetSize(30, 4)
	app := testApp()
	app.scr = scr
	app.slots[1].target = &target{kind: "channel", name: "Public"}
	app.slots[1].lines = []*line{{text: "13:29:56 Foo one two three four five six seven",
		msg: &message{Sender: "Foo"}}}
	app.cur = 1
	app.render()
	r := rows(scr)
	if !strings.HasPrefix(r[0], "13:29:56 Foo ") {
		t.Fatalf("row 0 = %q", r[0])
	}
	if !strings.HasPrefix(r[1], strings.Repeat(" ", 13)) {
		t.Fatalf("row 1 = %q, want hanging indent", r[1])
	}
}

// TestWrapLineLongWord: a single long word with no spaces must not leave the
// first row as just "HH:MM:SS sender"; it breaks at the row edge and the meta
// stays on the first row.
func TestWrapLineLongWord(t *testing.T) {
	body := strings.Repeat("a", 100)
	l := &line{
		text: "15:59:36 ES5KVLT " + body,
		msg:  &message{Sender: "ES5KVLT", Obs: 1, Scope: "#tartu"},
	}
	const width = 60
	rows := wrapLine(l, width)
	if len(rows) < 2 {
		t.Fatalf("expected wrapping, got %d rows", len(rows))
	}
	r0 := rows[0].text()
	if !strings.HasPrefix(r0, "15:59:36 ES5KVLT aaaaa") {
		t.Fatalf("row 0 = %q, want message text after sender", r0)
	}
	if rows[0].meta == "" {
		t.Fatal("meta must be on the first row")
	}
	if got := textWidth(r0) + textWidth(rows[0].meta); got > width {
		t.Fatalf("row 0 + meta overflows: %d > %d", got, width)
	}
	for i, r := range rows[1:] {
		if !strings.HasPrefix(r.text(), strings.Repeat(" ", 17)) {
			t.Errorf("row %d = %q, want 17-space hanging indent", i+1, r.text())
		}
		if r.meta != "" {
			t.Errorf("row %d must not carry meta", i+1)
		}
		if textWidth(r.text()) > width {
			t.Errorf("row %d too wide: %d > %d", i+1, textWidth(r.text()), width)
		}
	}
	// All body characters survive.
	var got strings.Builder
	got.WriteString(strings.TrimLeft(r0, " "))
	got.WriteString(" ") // row 0 ends mid-word; the next row continues it
	for _, r := range rows[1:] {
		got.WriteString(strings.TrimLeft(r.text(), " "))
	}
	if strings.Count(got.String(), "a") != 100 {
		t.Fatalf("body lost characters: %d", strings.Count(got.String(), "a"))
	}
}

func TestWrapDoesNotAddTrailingEmptyRow(t *testing.T) {
	rows := wrapText("abc ", 3)
	if len(rows) != 1 || rows[0] != "abc" {
		t.Fatalf("wrapText = %q, want one row [abc]", rows)
	}
	cs := wrapLine(&line{text: "abc "}, 3)
	if len(cs) != 1 || cs[0].text() != "abc" {
		t.Fatalf("wrapLine = %v, want one row", cs)
	}
}

func TestNarrowBarOmitsRightInsteadOfOverwritingInput(t *testing.T) {
	scr := tcell.NewSimulationScreen("UTF-8")
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	scr.SetSize(16, 3)
	app := testApp()
	app.scr = scr
	app.self = "ES5KVLT"
	app.defScope = "#tartu"
	app.slots[1].target = &target{kind: channelKind, name: "Public"}
	app.slots[1].activity = true
	app.cur = 1
	app.input = []rune("abc")
	app.curPos = 3
	app.render()
	bar := rows(scr)[2]
	if !strings.HasPrefix(bar, "1 C Public> abc") {
		t.Fatalf("bar = %q, want input visible without right indicator overlap", bar)
	}
	if strings.Contains(bar, "#tartu") {
		t.Fatalf("bar = %q, right indicator must be omitted when it does not fit", bar)
	}
}

func TestNarrowContinuationKeepsWideGrapheme(t *testing.T) {
	l := &line{text: "12:34:56 a🤖b🤖c"}
	rows := wrapLine(l, 10)
	var all strings.Builder
	var text strings.Builder
	for _, r := range rows {
		if textWidth(r.text()) > 10 {
			t.Fatalf("row %q width %d exceeds 10", r.text(), textWidth(r.text()))
		}
		all.WriteString(strings.TrimLeft(r.text(), " "))
		text.WriteString(r.text())
	}
	if !strings.Contains(all.String(), "🤖") || strings.Count(all.String(), "🤖") != 2 {
		t.Fatalf("wrapped rows lost wide graphemes: %q", text.String())
	}
}
