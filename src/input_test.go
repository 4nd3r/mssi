package main

import (
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
)

func typeRune(app *App, r rune) {
	app.handleKey(tcell.NewEventKey(tcell.KeyRune, r, 0))
}

// TestInputLimit: contact/CLI repeat-visible budget is 153 bytes; a channel
// body budget is 153 - len(node name) for the "<name>: " prefix; control has
// none.
func TestInputLimit(t *testing.T) {
	app := testApp()
	app.self = "ES5KVLT" // 7 bytes
	app.slots[1].target = &target{kind: channelKind, name: "mesh"}
	app.slots[2].target = &target{kind: contactKind, name: "bob", prefix: [6]byte{2, 2, 2, 2, 2, 2}}
	app.slots[3].target = &target{kind: contactKind, name: "room", prefix: [6]byte{3, 3, 3, 3, 3, 3}}

	if got := app.inputLimitFor(1); got != 146 {
		t.Errorf("channel limit = %d, want 146 (153-len(name))", got)
	}
	if got := app.inputLimitFor(2); got != 153 {
		t.Errorf("contact limit = %d, want 153 (RX-log visible)", got)
	}
	if got := app.inputLimitFor(3); got != 153 {
		t.Errorf("room contact limit = %d, want 153", got)
	}
	if got := app.inputLimitFor(0); got != noInputLimit {
		t.Errorf("control limit = %d, want %d (none)", got, noInputLimit)
	}
	app.cur = 1
	if got := app.inputLimit(); got != 146 {
		t.Errorf("focused limit = %d, want 146", got)
	}
	app.self = ""
	if got := app.inputLimitFor(1); got != 153 {
		t.Errorf("empty-name channel limit = %d, want 153", got)
	}
	app.self = strings.Repeat("x", maxTextLen)
	if got := app.inputLimitFor(1); got != 0 {
		t.Errorf("overlong-name channel limit = %d, want 0", got)
	}
}

// TestInputCounter: remaining bytes (no maximum) appear inline after the
// cursor only once over half the budget is used, on data slots only.
func TestInputCounter(t *testing.T) {
	scr := tcell.NewSimulationScreen("UTF-8")
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	scr.SetSize(220, 3)
	app := testApp()
	app.scr = scr
	app.self = "ES5KVLT"
	app.defScope = "#ee"
	app.slots[1].target = &target{kind: channelKind, name: "mesh"}
	app.slots[2].target = &target{kind: channelKind, name: "other"}
	app.slots[3].target = &target{kind: contactKind, name: "bob", prefix: [6]byte{2, 2, 2, 2, 2, 2}}
	app.cur = 1
	app.slots[2].activity = true

	// Half of 146 is 73: at 73 bytes nothing yet, at 74 the remaining 72 shows.
	app.input = []rune(strings.Repeat("a", 73))
	app.curPos = len(app.input)
	app.render()
	if bar := rows(scr)[2]; !strings.HasPrefix(bar, "1 C mesh> "+strings.Repeat("a", 73)+"   ") {
		t.Fatalf("bar at half budget = %q, want no counter yet", bar)
	}
	app.input = []rune(strings.Repeat("a", 74))
	app.curPos = len(app.input)
	app.render()
	bar := rows(scr)[2]
	if !strings.HasPrefix(bar, "1 C mesh> "+strings.Repeat("a", 74)+" 72") || !strings.HasSuffix(bar, "2 #ee") {
		t.Fatalf("bar = %q, want remaining 72 after cursor and activity/scope right", bar)
	}
	x := strings.Index(bar, " 72")
	if x < 0 || attrsAt(scr, x+1, 2)&tcell.AttrBold == 0 {
		t.Fatalf("counter must be bright: %q", bar)
	}

	// The counter follows the cursor: with the cursor on the 41st char it
	// inserts right after that char, before the rest of the text.
	app.curPos = 40
	app.render()
	wantMid := "1 C mesh> " + strings.Repeat("a", 41) + "72" + strings.Repeat("a", 33)
	if bar := rows(scr)[2]; !strings.HasPrefix(bar, wantMid) {
		t.Fatalf("mid-cursor bar = %q, want counter after cursor", bar)
	}

	// Only one space is reserved before the right-side activity/scope.
	scr.SetSize(60, 3)
	app.curPos = len(app.input)
	app.render()
	if bar := rows(scr)[2]; !strings.HasSuffix(bar, "72 2 #ee") || strings.Contains(bar, "72  2") {
		t.Fatalf("narrow bar = %q, want one space before right side", bar)
	}
	scr.SetSize(220, 3)

	// Hidden when empty.
	app.input = nil
	app.curPos = 0
	app.render()
	if bar := rows(scr)[2]; strings.HasPrefix(bar, "1 C mesh> ") &&
		strings.HasPrefix(strings.TrimPrefix(bar, "1 C mesh> "), "2 ") {
		t.Fatalf("empty input must hide the counter: %q", bar)
	}

	// contact: 153-byte budget; 77 bytes used leaves 76.
	app.slots[2].activity = false
	app.cur = 3
	app.input = []rune(strings.Repeat("a", 77))
	app.curPos = len(app.input)
	app.render()
	if bar := rows(scr)[2]; !strings.HasPrefix(bar, "3 ? bob> "+strings.Repeat("a", 77)+" 76") {
		t.Fatalf("contact bar = %q, want remaining 76", bar)
	}

	// Control: never a counter.
	app.cur = 0
	app.input = []rune("abc")
	app.curPos = 3
	app.render()
	if bar := rows(scr)[2]; bar != "> abc" {
		t.Fatalf("control bar = %q, want no counter", bar)
	}
}

// TestInputCounterScrolledMidCursor: a horizontally scrolled input with the
// counter visible keeps the cursor character and the full counter on screen.
func TestInputCounterScrolledMidCursor(t *testing.T) {
	scr := tcell.NewSimulationScreen("UTF-8")
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	scr.SetSize(20, 3)
	app := testApp()
	app.scr = scr
	app.self = "ES5KVLT"
	app.slots[1].target = &target{kind: channelKind, name: "mesh"}
	app.cur = 1
	app.input = []rune(strings.Repeat("a", 100))
	app.curPos = 60
	app.render()

	bar := rows(scr)[2]
	want := "1 C mesh> " + strings.Repeat("a", 8) + "46"
	if bar != want {
		t.Fatalf("scrolled bar = %q, want %q", bar, want)
	}
	if x, y, _ := scr.GetCursor(); y != 2 || x != 17 {
		t.Fatalf("cursor at %d,%d, want 17,2", x, y)
	}
}

// TestInputLimiter: typing is refused once the byte budget would be exceeded,
// including multi-byte runes; the control slot has no limit.
func TestInputLimiter(t *testing.T) {
	app := testApp()
	app.self = "ES5KVLT"
	app.slots[1].target = &target{kind: channelKind, name: "mesh"}
	app.cur = 1

	app.input = []rune(strings.Repeat("a", 146))
	app.curPos = 146
	typeRune(app, 'b')
	if inputBytes(app.input) != 146 {
		t.Fatalf("147 bytes should be refused, got %d", inputBytes(app.input))
	}
	typeRune(app, 'a') // over limit
	if inputBytes(app.input) != 146 {
		t.Fatalf("over-limit rune was accepted: %d", inputBytes(app.input))
	}
	typeRune(app, '🤖') // 4 bytes, still over limit (146 < 150)
	if inputBytes(app.input) != 146 {
		t.Fatalf("over-limit emoji was accepted: %d", inputBytes(app.input))
	}

	// Backspace frees one byte: a 2-byte rune still does not fit, but after
	// another backspace it does.
	app.handleKey(tcell.NewEventKey(tcell.KeyBackspace2, 0, 0))
	typeRune(app, 'é')
	if inputBytes(app.input) != 145 {
		t.Fatalf("2-byte rune should not fit at 145/146: %d", inputBytes(app.input))
	}
	app.handleKey(tcell.NewEventKey(tcell.KeyBackspace2, 0, 0))
	typeRune(app, 'é')
	if inputBytes(app.input) != 146 {
		t.Fatalf("2-byte rune should fit at 144/146: %d", inputBytes(app.input))
	}

	// contact budget 153 (RX-log visible).
	app.slots[2].target = &target{kind: contactKind, name: "bob"}
	app.cur = 2
	app.input = []rune(strings.Repeat("x", 153))
	app.curPos = 153
	typeRune(app, 'y')
	typeRune(app, 'z')
	if inputBytes(app.input) != 153 {
		t.Fatalf("contact input = %d, want 153", inputBytes(app.input))
	}

	// Control has no limit.
	app.cur = 0
	app.input = []rune(strings.Repeat("c", 200))
	app.curPos = 200
	typeRune(app, 'd')
	if len(app.input) != 201 {
		t.Fatalf("control input = %d, want 201", len(app.input))
	}
}

// TestInputClampedOnRecall: recalled history longer than the budget is cut to
// fit bytes.
func TestInputClampedOnRecall(t *testing.T) {
	app := testApp()
	app.self = "ES5KVLT"
	app.slots[1].target = &target{kind: channelKind, name: "mesh"}
	app.slots[1].hist = []string{strings.Repeat("a", 200)}
	app.cur = 1
	app.historyMove(1)
	if inputBytes(app.input) != 146 || app.curPos != 146 {
		t.Fatalf("recalled input = %d bytes @%d, want 146@146", inputBytes(app.input), app.curPos)
	}
}

// TestSubmitRejectsTooLong: defensive guard if an over-limit line reaches
// submit anyway (no send attempted).
func TestSubmitRejectsTooLong(t *testing.T) {
	app := testApp()
	app.self = "ES5KVLT"
	app.slots[1].target = &target{kind: channelKind, name: "mesh"}
	app.cur = 1
	app.input = []rune(strings.Repeat("a", 200))
	app.curPos = 200
	app.submit()
	got := app.slots[0].texts()
	if len(got) != 1 || got[0] != "WARN ui message too long: 200/146 bytes" {
		t.Fatalf("control = %q", got)
	}
	if len(app.slots[1].lines) != 0 {
		t.Fatalf("over-limit message produced lines: %q", app.slots[1].texts())
	}
}

// TestInputBinds: ctrl+c clears the whole input line; ctrl+w deletes the word
// before the cursor (and whitespace immediately before it), keeping text after
// the cursor.
func TestInputBinds(t *testing.T) {
	app := testApp()
	app.slots[1].target = &target{kind: channelKind, name: "mesh"}
	app.cur = 1
	app.input = []rune("foo bar baz")
	app.curPos = 11
	app.handleKey(key(tcell.KeyCtrlW, 0, 0))
	if got := string(app.input); got != "foo bar " || app.curPos != 8 {
		t.Fatalf("ctrl+w = %q pos %d, want %q pos 8", got, app.curPos, "foo bar ")
	}
	// From the end, whitespace before the cursor is consumed too.
	app.handleKey(key(tcell.KeyCtrlW, 0, 0))
	if got := string(app.input); got != "foo " || app.curPos != 4 {
		t.Fatalf("second ctrl+w = %q pos %d, want %q pos 4", got, app.curPos, "foo ")
	}
	// In the middle, the suffix after the cursor is preserved.
	app.input = []rune("one two three")
	app.curPos = 7 // after "two"
	app.handleKey(key(tcell.KeyCtrlW, 0, 0))
	if got := string(app.input); got != "one  three" || app.curPos != 4 {
		t.Fatalf("mid ctrl+w = %q pos %d, want %q pos 4", got, app.curPos, "one  three")
	}
	// At the start nothing changes.
	app.curPos = 0
	app.handleKey(key(tcell.KeyCtrlW, 0, 0))
	if got := string(app.input); got != "one  three" || app.curPos != 0 {
		t.Fatalf("start ctrl+w changed input: %q pos %d", got, app.curPos)
	}
	// Ctrl+C clears the line and history browsing state.
	app.slots[1].histPos = 2
	app.slots[1].draft = "old"
	app.handleKey(key(tcell.KeyCtrlC, 0, 0))
	if len(app.input) != 0 || app.curPos != 0 || app.slots[1].histPos != 0 || app.slots[1].draft != "" {
		t.Fatalf("ctrl+c left input=%q pos=%d histPos=%d draft=%q",
			string(app.input), app.curPos, app.slots[1].histPos, app.slots[1].draft)
	}
}

func TestSubmitBlocksSameSecondRepeat(t *testing.T) {
	app := testApp()
	app.slots[1].target = &target{kind: contactKind, name: "bob", prefix: [6]byte{2, 2, 2, 2, 2, 2}}
	app.slots[1].mode = modeRequest
	app.cur = 1
	app.slots[1].lastSendSec = uint32(time.Now().Unix())
	app.slots[1].lastSendText = "same"
	app.input = []rune("same")
	app.curPos = 4
	app.submit()
	if string(app.input) != "same" || len(app.slots[1].lines) != 0 || len(app.slots[0].lines) != 0 {
		t.Fatalf("same-second repeat was not ignored: input=%q lines=%q control=%q",
			string(app.input), app.slots[1].texts(), app.slots[0].texts())
	}

	// Different text in the same second is still accepted.
	app.input = []rune("other")
	app.curPos = 5
	app.submit()
	if string(app.input) != "" || len(app.slots[1].lines) != 1 {
		t.Fatalf("different text was blocked: input=%q lines=%q", string(app.input), app.slots[1].texts())
	}
}

// TestSubmitBlocksSameSecondControlRepeat: the same-second guard applies to the
// control slot too, in every mode, and a different line still goes through.
func TestSubmitBlocksSameSecondControlRepeat(t *testing.T) {
	app := testApp()
	app.cur = 0
	now := uint32(time.Now().Unix())
	app.slots[0].lastSendSec = now
	app.slots[0].lastSendText = "l"
	app.input = []rune("l")
	app.curPos = 1
	app.submit()
	if string(app.input) != "l" || len(app.slots[0].lines) != 0 {
		t.Fatalf("same-second control repeat was not ignored: input=%q lines=%q",
			string(app.input), app.slots[0].texts())
	}

	// A different control line in the same second is still submitted.
	app.input = []rune("h")
	app.curPos = 1
	app.submit()
	if string(app.input) != "" {
		t.Fatalf("different control line did not consume the input: %q", string(app.input))
	}
	if n := len(app.slots[0].lines); n == 0 || app.slots[0].lines[0].text != "> h" {
		t.Fatalf("control submission = %q lines, want echo \"> h\" first", app.slots[0].texts())
	}
}
