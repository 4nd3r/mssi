package main

import (
	"fmt"
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
)

// scrolledApp returns an app with a 40x6 simulation screen (5 chat rows) and a
// channel slot 1 holding lines "l0".."l9".
func scrolledApp(t *testing.T) (tcell.SimulationScreen, *App) {
	t.Helper()
	scr := tcell.NewSimulationScreen("UTF-8")
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	scr.SetSize(40, 6)
	app := testApp()
	app.scr = scr
	app.slots[1].target = &target{kind: "channel", name: "Public"}
	for i := 0; i < 10; i++ {
		app.slots[1].lines = append(app.slots[1].lines, &line{text: fmt.Sprintf("l%d", i)})
	}
	app.cur = 1
	return scr, app
}

// rows returns the drawn text of every screen row, trailing blanks trimmed.
func rows(scr tcell.SimulationScreen) []string {
	cells, w, h := scr.GetContents()
	out := make([]string, h)
	for y := 0; y < h; y++ {
		var b strings.Builder
		for x := 0; x < w; x++ {
			b.WriteString(string(cells[y*w+x].Runes))
		}
		out[y] = strings.TrimRight(b.String(), " ")
	}
	return out
}

func key(k tcell.Key, r rune, mod tcell.ModMask) *tcell.EventKey {
	return tcell.NewEventKey(k, r, mod)
}

func TestScrollBackAndForth(t *testing.T) {
	scr, app := scrolledApp(t)
	app.render()
	if got := rows(scr)[4]; got != "l9" {
		t.Fatalf("live view bottom row = %q, want l9", got)
	}

	app.scrollCur(1)
	app.render()
	r := rows(scr)
	if r[0] != "l4" || r[4] != "l8" {
		t.Fatalf("after scrolling one line rows are %q..%q, want l4..l8", r[0], r[4])
	}
	if !strings.HasPrefix(r[5], "1 C Public -1>") {
		t.Fatalf("bar = %q, want the -1 indicator after the slot name", r[5])
	}

	app.scrollCur(-1)
	app.render()
	if r := rows(scr); r[4] != "l9" || !strings.HasPrefix(r[5], "1 C Public>") {
		t.Fatalf("scrolling back should return to live: bottom %q bar %q", r[4], r[5])
	}
}

// Up/Down walk the prompt history; slots are selected with alt+key or
// Tab/Alt+Tab.
func TestArrowKeysHistory(t *testing.T) {
	app := testApp()
	app.slots[0].hist = []string{"one", "two"}
	app.handleKey(key(tcell.KeyUp, 0, 0))
	if got := string(app.input); got != "two" {
		t.Fatalf("up = %q, want two", got)
	}
	app.handleKey(key(tcell.KeyUp, 0, 0))
	if got := string(app.input); got != "one" {
		t.Fatalf("second up = %q, want one", got)
	}
	app.handleKey(key(tcell.KeyDown, 0, 0))
	if got := string(app.input); got != "two" {
		t.Fatalf("down = %q, want two", got)
	}
}

func TestScrollClampsAtTop(t *testing.T) {
	scr, app := scrolledApp(t)
	for i := 0; i < 20; i++ {
		app.scrollCur(1)
	}
	if app.slots[1].off != 5 {
		t.Fatalf("off = %d, want clamped to 5 (10 lines - 5 rows)", app.slots[1].off)
	}
	app.render()
	if r := rows(scr); r[0] != "l0" || r[4] != "l4" {
		t.Fatalf("top of history shows %q..%q, want l0..l4", r[0], r[4])
	}
	app.scrollCur(-100)
	if app.slots[1].off != 0 {
		t.Fatalf("off = %d, want 0", app.slots[1].off)
	}
}

func TestScrollPage(t *testing.T) {
	_, app := scrolledApp(t)
	app.handleKey(key(tcell.KeyPgUp, 0, 0))
	if app.slots[1].off != 5 {
		t.Fatalf("PgUp off = %d, want 5 (one chat page)", app.slots[1].off)
	}
	app.handleKey(key(tcell.KeyPgDn, 0, 0))
	if app.slots[1].off != 0 {
		t.Fatalf("PgDn off = %d, want 0", app.slots[1].off)
	}
}

// An indicator is only drawn when there is something scrolled off below, and
// it follows the activity indicator with one space.
func TestScrollIndicator(t *testing.T) {
	scr, app := scrolledApp(t)
	app.slots[1].activity = true
	app.cur = 2
	app.slots[2].target = &target{kind: "channel", name: "mesh"}
	for i := 0; i < 10; i++ {
		app.slots[2].lines = append(app.slots[2].lines, &line{text: fmt.Sprintf("m%d", i)})
	}
	app.slots[2].off = 3
	app.render()
	bar := rows(scr)[5]
	if !strings.HasPrefix(bar, "2 C mesh -3> ") || !strings.HasSuffix(bar, "1") {
		t.Fatalf("bar = %q, want scroll after the name and activity on the right", bar)
	}

	app.slots[2].off = 0
	app.render()
	bar = rows(scr)[5]
	if !strings.HasPrefix(bar, "2 C mesh> ") || !strings.HasSuffix(bar, "1") || strings.Contains(bar, "-3") {
		t.Fatalf("bar = %q, want no scroll indicator at live", bar)
	}
}

// A message arriving while the view is scrolled up must not shift the text.
func TestScrollAnchorOnNewLine(t *testing.T) {
	_, app := scrolledApp(t)
	app.scrollCur(2)
	app.addLine(1, "l10")
	if app.slots[1].off != 3 {
		t.Fatalf("off = %d, want 3 (2 + the new line)", app.slots[1].off)
	}
	app.render()
	if r := rows(app.scr.(tcell.SimulationScreen)); r[4] != "l7" {
		t.Fatalf("bottom row = %q, want l7 (view stayed put)", r[4])
	}
}

// TestScrollAnchorUsesRenderedLineWrapping: a message line with meta and hang
// indentation must advance the offset by its rendered row count.
func TestScrollAnchorUsesRenderedLineWrapping(t *testing.T) {
	scr, app := scrolledApp(t)
	scr.SetSize(20, 6)
	app.scrollCur(2)
	l := app.addMsg(1, &message{
		Timestamp: 1700000000, Sender: "bob",
		Message: "this is a long enough message to wrap several times",
		Obs:     3, Scope: "#tartu",
	})
	w, _ := scr.Size()
	wantOff := 2 + len(wrapLine(l, w))
	if app.slots[1].off != wantOff {
		t.Fatalf("off = %d, want %d (rendered line height)", app.slots[1].off, wantOff)
	}
	if len(wrapText(l.text, w)) == len(wrapLine(l, w)) {
		t.Fatalf("test line does not exercise meta/hang wrapping difference: %q", l.text)
	}
	app.render()
	if bottom := rows(scr)[4]; bottom != "l7" {
		t.Fatalf("bottom row = %q, want l7 (view stayed put)", bottom)
	}
}

// Sending snaps back to the live view so the echo is visible.
func TestSubmitResetsScroll(t *testing.T) {
	_, app := scrolledApp(t)
	app.cur = 0
	app.slots[0].off = 3
	app.input = []rune("c")
	app.curPos = 1
	app.submit()
	if app.slots[0].off != 0 {
		t.Fatalf("off = %d after submit, want 0", app.slots[0].off)
	}
}

// Each slot keeps its own offset.
func TestScrollIsPerSlot(t *testing.T) {
	_, app := scrolledApp(t)
	app.slots[2].target = &target{kind: "channel", name: "mesh"}
	for i := 0; i < 10; i++ {
		app.slots[2].lines = append(app.slots[2].lines, &line{text: fmt.Sprintf("m%d", i)})
	}
	app.cur = 1
	app.scrollCur(3)
	app.cur = 2
	app.scrollCur(1)
	app.cur = 1
	if app.slots[1].off != 3 || app.slots[2].off != 1 {
		t.Fatalf("offsets = %d and %d, want 3 and 1", app.slots[1].off, app.slots[2].off)
	}
}

func TestScrollAnchorObserverMetaChange(t *testing.T) {
	scr, app := scrolledApp(t)
	scr.SetSize(20, 6)
	app.cur = 1
	body := strings.Repeat("x", 40)
	l := app.addMsg(1, &message{Timestamp: 1700000000, Sender: "bob", Message: body})
	oldRows := app.lineRows(l)
	app.slots[1].off = 2
	if !app.addLineObs(l, 1) {
		t.Fatal("addLineObs did not update line")
	}
	if newRows := app.lineRows(l); newRows != oldRows+1 {
		t.Fatalf("wrapped rows = %d, want %d", newRows, oldRows+1)
	}
	if app.slots[1].off != 3 {
		t.Fatalf("scroll offset = %d, want 3 after observer meta grew", app.slots[1].off)
	}
}
