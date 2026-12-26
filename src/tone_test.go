package main

import (
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
)

// attrsAt returns the attributes of the cell at (x, y) of a simulation screen.
func attrsAt(scr tcell.SimulationScreen, x, y int) tcell.AttrMask {
	cells, w, _ := scr.GetContents()
	_, _, attrs := cells[y*w+x].Style.Decompose()
	return attrs
}

func testChatLine(text, sender string, m message) *line {
	m.Sender = sender
	return &line{text: text, msg: &m}
}

// TestNickBrightAndTimeDimmed is the rendering contract: the sender name is
// bright, the timestamp and the meta at the right edge are dim, everything else
// keeps the terminal's default foreground.
func TestNickBrightAndTimeDimmed(t *testing.T) {
	scr := tcell.NewSimulationScreen("UTF-8")
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	scr.SetSize(40, 3)

	app := testApp()
	app.scr = scr
	app.slots[1].target = &target{kind: "channel", name: "Public"}
	app.slots[1].lines = []*line{testChatLine("13:29:56 bob hi", "bob",
		message{Scope: "#tartu", Reps: 2})}
	app.cur = 1
	app.render()

	want := "13:29:56 bob hi" + strings.Repeat(" ", 16) + "2r #tartu"
	if got := rows(scr)[0]; got != want {
		t.Fatalf("row = %q, want %q", got, want)
	}
	// "13:29:56 bob hi": timestamp 0..7, sender "bob" at 9..11.
	for _, c := range []struct {
		x         int
		dim, bold bool
		what      string
	}{
		{0, true, false, "timestamp"},
		{7, true, false, "timestamp end"},
		{8, false, false, "space after time"},
		{9, false, true, "b"},
		{11, false, true, "b end"},
		{12, false, false, "space after name"},
		{13, false, false, "h"},
		{30, false, false, "gap"},
		// Meta "2h #tartu" is 9 columns wide, right-aligned in 40.
		{31, true, false, "2"},
		{39, true, false, "u"},
	} {
		attrs := attrsAt(scr, c.x, 0)
		if got := attrs&tcell.AttrDim != 0; got != c.dim {
			t.Errorf("cell %d (%s): dim = %v, want %v", c.x, c.what, got, c.dim)
		}
		if got := attrs&tcell.AttrBold != 0; got != c.bold {
			t.Errorf("cell %d (%s): bold = %v, want %v", c.x, c.what, got, c.bold)
		}
	}
}

// TestOnlyNickBright checks that angle brackets in the body and in the nick
// markers stay normal, and that wrapping preserves the styling.
func TestOnlyNickBright(t *testing.T) {
	l := testChatLine("13:29:56 bob a > b", "bob", message{})
	var light []string
	var text strings.Builder
	for _, r := range wrapLine(l, 10) {
		text.WriteString(r.text())
		for _, s := range r.segs {
			if s.tone == toneLight {
				light = append(light, s.text)
			}
		}
	}
	if text.String() != l.text {
		t.Fatalf("wrapped text = %q, want %q", text.String(), l.text)
	}
	if len(light) != 1 || light[0] != "bob" {
		t.Fatalf("bright segments = %q, want only the sender name", light)
	}
}

// TestPlainLinesHaveNoTone ensures command output and notices are not dimmed.
func TestPlainLinesHaveNoTone(t *testing.T) {
	for _, r := range wrapLine(&line{text: "mqtt: connected to host"}, 40) {
		for _, s := range r.segs {
			if s.tone != toneNormal {
				t.Fatalf("plain line got tone %d", s.tone)
			}
		}
	}
}

// TestToneStyles pins the terminal-native styles: dim for dark, bold for
// light, and no explicit color anywhere.
func TestToneStyles(t *testing.T) {
	for _, c := range []struct {
		tone tone
		dim  bool
		bold bool
	}{
		{toneNormal, false, false},
		{toneDark, true, false},
		{toneLight, false, true},
	} {
		fg, bg, attrs := styleOf(c.tone).Decompose()
		if fg != tcell.ColorDefault || bg != tcell.ColorDefault {
			t.Errorf("tone %d sets a color: fg=%v bg=%v", c.tone, fg, bg)
		}
		if got := attrs&tcell.AttrDim != 0; got != c.dim {
			t.Errorf("tone %d: dim = %v", c.tone, got)
		}
		if got := attrs&tcell.AttrBold != 0; got != c.bold {
			t.Errorf("tone %d: bold = %v", c.tone, got)
		}
	}
}

// TestActivityBright checks the prompt's right side: the activity slot keys
// are bright, the scope after them is not.
func TestActivityBright(t *testing.T) {
	scr := tcell.NewSimulationScreen("UTF-8")
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	scr.SetSize(40, 3)

	app := testApp()
	app.scr = scr
	app.defScope = "#ee"
	app.slots[1].target = &target{kind: "channel", name: "mesh", chIdx: 1}
	app.slots[0].activity = true
	app.slots[2].activity = true
	app.cur = 1
	app.render()

	if bar := rows(scr)[2]; !strings.HasSuffix(bar, "~,2 #ee") {
		t.Fatalf("bar = %q, want activity and scope", bar)
	}
	// "~,2 #ee" is 7 columns wide, right-aligned in 40: starts at 33.
	for _, c := range []struct {
		x    int
		bold bool
	}{
		{33, true},  // ~
		{35, true},  // 2
		{36, false}, // separator
		{37, false}, // #
		{39, false}, // e
		{0, true},   // prompt slot key
	} {
		if got := attrsAt(scr, c.x, 2)&tcell.AttrBold != 0; got != c.bold {
			t.Errorf("bar cell %d: bold = %v, want %v", c.x, got, c.bold)
		}
	}
}

// TestPromptTones covers the left prompt and the scope on the right: the slot
// key and mode symbol ("> ", "# ", "! ") are bright, the type letter is dim,
// the title is normal, a default scope is dim and an overridden scope ("!") is
// bright.
func TestPromptTones(t *testing.T) {
	scr := tcell.NewSimulationScreen("UTF-8")
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	scr.SetSize(40, 3)
	app := testApp()
	app.scr = scr
	app.defScope = "#ee"
	app.slots[1].target = &target{kind: "channel", name: "mesh", chIdx: 1}
	app.cur = 1

	check := func(x int, dim, bold bool, what string) {
		t.Helper()
		attrs := attrsAt(scr, x, 2)
		if got := attrs&tcell.AttrDim != 0; got != dim {
			t.Errorf("cell %d (%s): dim = %v, want %v", x, what, got, dim)
		}
		if got := attrs&tcell.AttrBold != 0; got != bold {
			t.Errorf("cell %d (%s): bold = %v, want %v", x, what, got, bold)
		}
	}

	// Default scope: "1 C mesh> " + right-aligned "#ee".
	app.render()
	if bar := rows(scr)[2]; !strings.HasPrefix(bar, "1 C mesh> ") || !strings.HasSuffix(bar, "#ee") {
		t.Fatalf("bar = %q", bar)
	}
	check(0, false, true, "key")
	check(2, true, false, "type letter")
	check(4, false, false, "title")
	check(8, false, true, ">")
	check(9, false, false, "space after >")
	check(37, true, false, "default scope")
	check(39, true, false, "default scope end")

	// Session override: the "!" scope is bright.
	app.slots[1].scope = "#tartu"
	app.slots[1].scopeSet = true
	app.render()
	if bar := rows(scr)[2]; !strings.HasSuffix(bar, "!#tartu") {
		t.Fatalf("bar = %q, want the override scope", bar)
	}
	for _, x := range []int{33, 34, 39} {
		check(x, false, true, "override scope")
	}
}

// TestContactPromptTones: the contact name is the normal title, the type letter
// is dim, and the slot key and "> " mode symbol are bright.
func TestContactPromptTones(t *testing.T) {
	scr := tcell.NewSimulationScreen("UTF-8")
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	scr.SetSize(40, 3)
	app := testApp()
	app.scr = scr
	app.contacts = []contact{{Name: "bob", Pub: pub(2), Type: advTypeChat}}
	app.slots[3].target = &target{kind: "contact", name: "bob", prefix: [6]byte{2, 2, 2, 2, 2, 2}}
	app.cur = 3
	app.render()

	// "3 U bob> "
	if bar := rows(scr)[2]; !strings.HasPrefix(bar, "3 U bob>") {
		t.Fatalf("bar = %q", bar)
	}
	for _, c := range []struct {
		x    int
		bold bool
	}{
		{0, true},  // slot key (bright)
		{2, false}, // type letter (dim)
		{4, false}, // name
		{6, false}, // name end
		{7, true},  // ">"
	} {
		if got := attrsAt(scr, c.x, 2)&tcell.AttrBold != 0; got != c.bold {
			t.Errorf("cell %d: bold = %v, want %v", c.x, got, c.bold)
		}
	}
	if attrsAt(scr, 2, 2)&tcell.AttrDim == 0 {
		t.Error("type letter must be dim")
	}
	if attrsAt(scr, 0, 2)&tcell.AttrBold == 0 {
		t.Error("slot key must be bright")
	}
}

// TestIncomingObserverMetaDim: an incoming broker-only channel line keeps
// normal text and its observer count is never specially brightened; chat meta
// is always dim.
func TestIncomingObserverMetaDim(t *testing.T) {
	scr := tcell.NewSimulationScreen("UTF-8")
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	scr.SetSize(40, 3)
	app := testApp()
	app.scr = scr
	app.slots[1].target = &target{kind: channelKind, name: "mesh", chIdx: 0}
	app.cur = 1

	m := &message{
		Timestamp: 1000, Sender: "bob", Message: "hi",
		Scope: "#ee", Obs: 2,
	}
	l := app.addMsg(1, m)
	app.render()
	if got := rows(scr)[0]; !strings.HasPrefix(got, messageText(m)) {
		t.Fatalf("row = %q", got)
	}
	// Text keeps the normal styling: dim timestamp, bright sender, normal body.
	if attrsAt(scr, 0, 0)&tcell.AttrDim == 0 {
		t.Error("timestamp must be dim")
	}
	if attrsAt(scr, 9, 0)&tcell.AttrBold == 0 {
		t.Error("sender must be bright")
	}
	if a := attrsAt(scr, 13, 0); a&(tcell.AttrDim|tcell.AttrBold) != 0 {
		t.Error("message body must use the normal styling")
	}
	// meta = "2o #ee", width 6, starts at 34; both parts are dim, never bright.
	for _, x := range []int{34, 35, 37} {
		if attrsAt(scr, x, 0)&tcell.AttrDim == 0 || attrsAt(scr, x, 0)&tcell.AttrBold != 0 {
			t.Errorf("meta cell %d must be dim and not bright", x)
		}
	}

	// A received copy adds the repeat count; meta is still all dim.
	l.msg.Reps = 1
	app.render()
	// meta = "2o 1r #ee", width 9, starts at 31.
	for _, x := range []int{31, 34, 37} {
		if attrsAt(scr, x, 0)&tcell.AttrDim == 0 || attrsAt(scr, x, 0)&tcell.AttrBold != 0 {
			t.Errorf("meta cell %d must stay dim", x)
		}
	}
	if a := attrsAt(scr, 13, 0); a&(tcell.AttrDim|tcell.AttrBold) != 0 {
		t.Error("message body must keep the normal styling")
	}
}

// TestContactWithoutHopsNotDimmed: received contact messages have no path meta
// but are not dimmed.
func TestContactWithoutHopsNotDimmed(t *testing.T) {
	scr := tcell.NewSimulationScreen("UTF-8")
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	scr.SetSize(40, 3)
	app := testApp()
	app.scr = scr
	app.slots[1].target = &target{kind: "contact", name: "bob", prefix: [6]byte{2, 2, 2, 2, 2, 2}}
	app.cur = 1
	app.addMsg(1, &message{Timestamp: 1000, Sender: "bob", Message: "hi"})
	app.render()
	if attrsAt(scr, 13, 0)&tcell.AttrDim != 0 {
		t.Error("contact line without hops must not be dim")
	}
}

// TestOwnChannelUnconfirmedDimmed: our own channel send is dimmed as a whole
// until a repeat or an observer is seen; then it returns to normal styling.
func TestOwnChannelUnconfirmedDimmed(t *testing.T) {
	scr := tcell.NewSimulationScreen("UTF-8")
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	scr.SetSize(40, 3)
	app := testApp()
	app.scr = scr
	app.slots[1].target = &target{kind: channelKind, name: "mesh", chIdx: 0}
	app.cur = 1
	l := app.addMsg(1, &message{
		Timestamp: 1000, Sender: "me", Message: "hi", Scope: "#ee", Own: true,
		Confirm: []string{confirmObs, confirmReps},
	})
	app.render()
	// "HH:MM:SS me hi": sender at 9, body at 12.
	if attrsAt(scr, 9, 0)&tcell.AttrDim == 0 || attrsAt(scr, 9, 0)&tcell.AttrBold != 0 {
		t.Error("sender of an unconfirmed own channel send must be dim, not bright")
	}
	if attrsAt(scr, 12, 0)&tcell.AttrDim == 0 {
		t.Error("body of an unconfirmed own channel send must be dim")
	}

	// An observer confirms it even when our radio never heard a copy.
	l.msg.Obs = 2
	app.render()
	row := rows(scr)[0]
	if !strings.HasSuffix(row, "2o #ee") {
		t.Fatalf("row = %q, want observer meta", row)
	}
	if attrsAt(scr, 12, 0)&(tcell.AttrDim|tcell.AttrBold) != 0 {
		t.Error("body must be normal once an observer confirms the send")
	}
	if attrsAt(scr, 9, 0)&tcell.AttrBold == 0 {
		t.Error("sender must be bright once confirmed")
	}
	// meta = "2o #ee" width 6, starts at 34; the observer field is not bright.
	if attrsAt(scr, 34, 0)&tcell.AttrBold != 0 || attrsAt(scr, 34, 0)&tcell.AttrDim == 0 {
		t.Error("observer meta must be dim once the send is confirmed")
	}

	// A heard repeat is confirmation too.
	l.msg.Obs = 0
	l.msg.Reps = 1
	app.render()
	if attrsAt(scr, 12, 0)&(tcell.AttrDim|tcell.AttrBold) != 0 {
		t.Error("body must be normal once a repeat is heard")
	}
}

// TestOwnContactChatUnconfirmedDimmed: a plain contact chat send to a companion
// or room server is dimmed until its ACK arrives; CLI/request lines are not
// dimmed.
func TestOwnContactChatUnconfirmedDimmed(t *testing.T) {
	scr := tcell.NewSimulationScreen("UTF-8")
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	scr.SetSize(40, 3)
	app := testApp()
	app.scr = scr
	app.slots[1].target = &target{kind: contactKind, name: "room", prefix: [6]byte{4, 4, 4, 4, 4, 4}}
	app.cur = 1
	l := app.addMsg(1, &message{
		Timestamp: 1000, Sender: "me", Message: "hi", Own: true, Confirm: []string{confirmAck},
	})
	app.render()
	if attrsAt(scr, 9, 0)&tcell.AttrDim == 0 || attrsAt(scr, 9, 0)&tcell.AttrBold != 0 {
		t.Error("sender of an unconfirmed contact chat must be dim, not bright")
	}
	if attrsAt(scr, 12, 0)&tcell.AttrDim == 0 {
		t.Error("body of an unconfirmed contact chat must be dim")
	}

	app.markAck(l, 7)
	app.ackConfirmed(7)
	app.render()
	if !strings.HasSuffix(rows(scr)[0], "A") {
		t.Fatalf("row = %q, want ACK meta", rows(scr)[0])
	}
	if attrsAt(scr, 12, 0)&(tcell.AttrDim|tcell.AttrBold) != 0 {
		t.Error("body must be normal once ACKed")
	}
	if attrsAt(scr, 9, 0)&tcell.AttrBold == 0 {
		t.Error("sender must be bright once ACKed")
	}
	// ACK meta is right-aligned at column 39 and dim.
	if attrsAt(scr, 39, 0)&tcell.AttrDim == 0 {
		t.Error("ACK meta must be dim")
	}

	// Request echoes dim until a reply; CLI lines have no confirmation path.
	req := app.addMsg(1, &message{
		Timestamp: 1001, Sender: "me", Message: "!status", Own: true,
		Confirm: []string{confirmReply},
	})
	app.slots[1].target = &target{kind: contactKind, name: "room", prefix: [6]byte{4, 4, 4, 4, 4, 4}}
	app.slots[1].lines = []*line{req}
	app.render()
	if attrsAt(scr, 12, 0)&tcell.AttrDim == 0 {
		t.Error("unreplied request echo must be dimmed")
	}
	req.msg.Reply = true
	app.render()
	if attrsAt(scr, 12, 0)&(tcell.AttrDim|tcell.AttrBold) != 0 {
		t.Error("replied request echo must be normal")
	}

	cli := app.addMsg(1, &message{
		Timestamp: 1002, Sender: "me", Message: "status", Own: true,
	})
	app.slots[1].lines = []*line{cli}
	app.render()
	if attrsAt(scr, 12, 0)&tcell.AttrDim != 0 {
		t.Error("CLI command line must not be dimmed")
	}
}

// TestCommandEchoPromptDim: the control slot's shell-style echo of a typed
// command ("<b>> </b>c") draws the "> " prompt dim and the command normal.
func TestCommandEchoPromptDim(t *testing.T) {
	scr := tcell.NewSimulationScreen("UTF-8")
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	scr.SetSize(40, 3)
	app := testApp()
	app.scr = scr
	app.cur = 0
	app.command("l")
	app.render()

	if got := rows(scr)[0]; got != "> l" {
		t.Fatalf("echo row = %q", got)
	}
	for _, c := range []struct {
		x   int
		dim bool
	}{
		{0, true},  // >
		{1, true},  // space
		{2, false}, // c
	} {
		if got := attrsAt(scr, c.x, 0)&tcell.AttrDim != 0; got != c.dim {
			t.Errorf("cell %d: dim = %v, want %v", c.x, got, c.dim)
		}
	}
}

// TestListRowTones: in a listing row only the type letter is dim; the key
// prefix, name and out-path remain normal.
func TestListRowTones(t *testing.T) {
	scr := tcell.NewSimulationScreen("UTF-8")
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	scr.SetSize(40, 4)
	app := testApp()
	app.scr = scr
	app.cur = 0
	app.channels = []chanInfo{{Idx: 0, Name: "Public",
		PSK: []byte{0x10, 0x20, 0x30, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}}}
	app.contacts = []contact{{Name: "bob", Pub: pub(2), Type: advTypeChat, OutPathKnown: true, OutPathLen: 2,
		OutPath: []byte{0xaa, 0xbb}}}
	app.command("l")
	app.render()

	lines := rows(scr)
	if !strings.HasPrefix(lines[1], "020202020202 U bob") ||
		!strings.HasSuffix(lines[1], "AA,BB") || textWidth(lines[1]) != 40 ||
		lines[2] != "3DBA564B8BB3 C Public" {
		t.Fatalf("listing rows = %q", lines)
	}
	for _, c := range []struct {
		y, x      int
		dim, bold bool
		what      string
	}{
		{1, 0, false, false, "key start"},
		{1, 11, false, false, "key end"},
		{1, 13, true, false, "type letter"},
		{1, 15, false, false, "name"},
		{1, 35, true, false, "right meta path start"},
		{1, 39, true, false, "right meta path end"},
		{2, 0, false, false, "channel key start"},
		{2, 11, false, false, "channel key end"},
		{2, 13, true, false, "channel type letter"},
		{2, 15, false, false, "channel name"},
	} {
		attrs := attrsAt(scr, c.x, c.y)
		if got := attrs&tcell.AttrDim != 0; got != c.dim {
			t.Errorf("%s at (%d,%d): dim = %v, want %v", c.what, c.x, c.y, got, c.dim)
		}
		if got := attrs&tcell.AttrBold != 0; got != c.bold {
			t.Errorf("%s at (%d,%d): bold = %v, want %v", c.what, c.x, c.y, got, c.bold)
		}
	}
}

// TestManualMarkerDimmed: the trailing MANUAL marker is dim, the name normal.
func TestManualMarkerDimmed(t *testing.T) {
	scr := tcell.NewSimulationScreen("UTF-8")
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	scr.SetSize(40, 4)
	app := testApp()
	app.scr = scr
	app.cur = 0
	app.channels = []chanInfo{{Idx: 1, Name: "mesh",
		PSK: []byte{0x40, 0x50, 0x60, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}}}
	app.scopes = &scopeConfig{manual: []string{"mesh"}}
	app.applyManual()
	app.command("l")
	app.render()

	want := "53ECD5293AB6 C mesh" + strings.Repeat(" ", 40-19-6) + "MANUAL"
	if got := rows(scr)[1]; got != want {
		t.Fatalf("row = %q, want %q", got, want)
	}
	for _, c := range []struct {
		x   int
		dim bool
	}{
		{0, false},  // key
		{13, true},  // type letter
		{15, false}, // name
		{34, true},  // M (right-aligned)
		{35, true},  // A
		{39, true},  // L
	} {
		if got := attrsAt(scr, c.x, 1)&tcell.AttrDim != 0; got != c.dim {
			t.Errorf("cell %d: dim = %v, want %v", c.x, got, c.dim)
		}
	}
}

// TestListFavoriteTones: in the right-aligned tail MANUAL and the path are
// dim, while the F favourite flag and the slot key are bright.
func TestListFavoriteTones(t *testing.T) {
	scr := tcell.NewSimulationScreen("UTF-8")
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	scr.SetSize(50, 4)
	app := testApp()
	app.scr = scr
	app.cur = 0
	app.contacts = []contact{{Name: "bob", Pub: pub(2), Type: advTypeChat, Flags: contactFlagFavourite}}
	app.scopes = &scopeConfig{manual: []string{"020202020202"}}
	app.applyManual()
	app.slots[4].target = &target{kind: "contact", name: "bob", prefix: [6]byte{2, 2, 2, 2, 2, 2}}
	app.command("l")
	app.render()

	meta := "MANUAL FLOOD F 4"
	if row := rows(scr)[1]; !strings.HasSuffix(row, meta) {
		t.Fatalf("row = %q, want tail %q", row, meta)
	}
	base := 50 - len(meta)
	for _, c := range []struct {
		off       int
		dim, bold bool
		what      string
	}{
		{0, true, false, "MANUAL"},
		{7, true, false, "path"},
		{13, false, true, "F favourite flag"},
		{15, false, true, "slot key"},
	} {
		attrs := attrsAt(scr, base+c.off, 1)
		if got := attrs&tcell.AttrDim != 0; got != c.dim {
			t.Errorf("%s: dim = %v, want %v", c.what, got, c.dim)
		}
		if got := attrs&tcell.AttrBold != 0; got != c.bold {
			t.Errorf("%s: bold = %v, want %v", c.what, got, c.bold)
		}
	}
}

// TestListSlotsTones: "o" uses the "l" row columns with a bright slot key
// prefix; the key prefix and name are normal and only the type letter is dim.
func TestListSlotsTones(t *testing.T) {
	scr := tcell.NewSimulationScreen("UTF-8")
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	scr.SetSize(40, 4)
	app := testApp()
	app.scr = scr
	app.cur = 0
	app.channels = []chanInfo{{Idx: 0, Name: "Public"}}
	app.slots[1].target = &target{kind: "channel", name: "Public", chIdx: 0}
	app.command("o")
	app.render()

	id := channelID(app.channels[0])
	left := id + " C Public"
	want := left + strings.Repeat(" ", 40-textWidth(left)-1) + "1"
	if got := rows(scr)[1]; got != want {
		t.Fatalf("slot row = %q, want %q", got, want)
	}
	for _, c := range []struct {
		x         int
		dim, bold bool
		what      string
	}{
		{0, false, false, "channel key start"},
		{len(id) - 1, false, false, "channel key end"},
		{len(id) + 1, true, false, "type letter"},
		{len(id) + 3, false, false, "name"},
		{39, false, true, "slot key (rightmost)"},
	} {
		attrs := attrsAt(scr, c.x, 1)
		if got := attrs&tcell.AttrDim != 0; got != c.dim {
			t.Errorf("cell %d (%s): dim = %v, want %v", c.x, c.what, got, c.dim)
		}
		if got := attrs&tcell.AttrBold != 0; got != c.bold {
			t.Errorf("cell %d (%s): bold = %v, want %v", c.x, c.what, got, c.bold)
		}
	}
}
