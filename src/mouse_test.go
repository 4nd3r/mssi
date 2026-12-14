package main

import (
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
)

// TestWheelSwitchesSlots: in the lower half of the screen the wheel moves to
// the previous/next occupied slot, like Alt+Tab/Tab.
func TestWheelSwitchesSlots(t *testing.T) {
	scr := tcell.NewSimulationScreen("UTF-8")
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	scr.SetSize(40, 10)
	app := testApp()
	app.scr = scr
	app.slots[1].target = &target{kind: channelKind, name: "one"}
	app.slots[3].target = &target{kind: channelKind, name: "three"}
	app.cur = 1

	app.handleMouse(tcell.NewEventMouse(0, 5, tcell.WheelDown, 0))
	if app.cur != 3 {
		t.Fatalf("wheel down -> slot %d, want 3", app.cur+1)
	}
	app.handleMouse(tcell.NewEventMouse(0, 9, tcell.WheelUp, 0))
	if app.cur != 1 {
		t.Fatalf("wheel up -> slot %d, want 1", app.cur+1)
	}
}

// TestWheelScrollsOutsideBottom: in the upper half the wheel scrolls the
// current transcript instead of switching slots.
func TestWheelScrollsOutsideBottom(t *testing.T) {
	scr := tcell.NewSimulationScreen("UTF-8")
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	scr.SetSize(40, 12) // bottom half starts at y=6
	app := testApp()
	app.scr = scr
	app.slots[1].target = &target{kind: channelKind, name: "one"}
	app.slots[3].target = &target{kind: channelKind, name: "three"}
	for i := 0; i < 20; i++ {
		app.slots[1].lines = append(app.slots[1].lines, &line{text: "line"})
	}
	app.cur = 1

	app.handleMouse(tcell.NewEventMouse(5, 5, tcell.WheelUp, 0))
	if app.cur != 1 || app.slots[1].off != 5 {
		t.Fatalf("wheel up in upper half: cur=%d off=%d, want cur=1 off=5", app.cur, app.slots[1].off)
	}
	app.handleMouse(tcell.NewEventMouse(5, 0, tcell.WheelDown, 0))
	if app.cur != 1 || app.slots[1].off != 0 {
		t.Fatalf("wheel down in upper half: cur=%d off=%d, want cur=1 off=0", app.cur, app.slots[1].off)
	}
	app.handleMouse(tcell.NewEventMouse(5, 6, tcell.WheelDown, 0))
	if app.cur != 3 {
		t.Fatalf("wheel down in lower half: cur=%d, want 3", app.cur+1)
	}
}

// TestWheelHalfSplitResize: the upper/lower half split follows screen resizes.
func TestWheelHalfSplitResize(t *testing.T) {
	scr := tcell.NewSimulationScreen("UTF-8")
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	scr.SetSize(40, 10) // lower half starts at y=5
	app := testApp()
	app.scr = scr
	app.slots[1].target = &target{kind: channelKind, name: "one"}
	app.slots[3].target = &target{kind: channelKind, name: "three"}
	for i := 0; i < 20; i++ {
		app.slots[1].lines = append(app.slots[1].lines, &line{text: "line"})
	}
	app.cur = 1

	app.handleMouse(tcell.NewEventMouse(5, 4, tcell.WheelUp, 0))
	if app.cur != 1 || app.slots[1].off != 5 {
		t.Fatalf("y=4 at h=10: cur=%d off=%d, want scroll", app.cur, app.slots[1].off)
	}
	scr.SetSize(40, 8) // lower half now starts at y=4
	app.handleMouse(tcell.NewEventMouse(5, 4, tcell.WheelDown, 0))
	if app.cur != 3 {
		t.Fatalf("y=4 after resize: cur=%d, want switch to 3", app.cur+1)
	}
	app.cur = 1
	app.handleMouse(tcell.NewEventMouse(5, 3, tcell.WheelDown, 0))
	if app.cur != 1 || app.slots[1].off != 0 {
		t.Fatalf("y=3 after resize: cur=%d off=%d, want scroll", app.cur, app.slots[1].off)
	}
}

// TestHoverInvertRow: hovering a row inverts the whole screen row (reverse
// video); no leader dots are drawn and the text/meta stay identical.
func TestHoverInvertRow(t *testing.T) {
	scr := tcell.NewSimulationScreen("UTF-8")
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	scr.SetSize(60, 4)
	app := testApp()
	app.scr = scr
	app.slots[1].target = &target{kind: channelKind, name: "mesh"}
	app.cur = 1
	hops := 2
	app.addMsg(1, &message{Timestamp: 1000, Sender: "bob", Message: "hi",
		Hops: &hops, Scope: "#ee"})

	app.render()
	plain := rows(scr)[0]
	if attrsAt(scr, 5, 0)&tcell.AttrReverse != 0 {
		t.Fatalf("unhovered row is inverted: %q", plain)
	}
	if !strings.HasSuffix(plain, "2h #ee") {
		t.Fatalf("row = %q", plain)
	}

	// Hover the first chat row (y=0).
	app.handleMouse(tcell.NewEventMouse(5, 0, tcell.ButtonNone, 0))
	app.render()
	row := rows(scr)[0]
	if row != plain {
		t.Fatalf("hover changed the row text: %q, want %q", row, plain)
	}
	if strings.Contains(row, ".") {
		t.Fatalf("hover must not draw leader dots: %q", row)
	}
	for x := 0; x < 60; x++ {
		a := attrsAt(scr, x, 0)
		if a&tcell.AttrReverse == 0 {
			t.Fatalf("cell %d not reversed on hovered row: %q", x, row)
		}
		if a&(tcell.AttrDim|tcell.AttrBold) != 0 {
			t.Fatalf("cell %d keeps dim/bold on hovered row: %q", x, row)
		}
	}

	// Moving onto the prompt row clears the hover.
	app.handleMouse(tcell.NewEventMouse(5, 3, tcell.ButtonNone, 0))
	app.render()
	if attrsAt(scr, 5, 0)&tcell.AttrReverse != 0 {
		t.Fatal("prompt-row hover must clear the row inversion")
	}
}

// TestHoverPlainRowInverts: meta-less rows (command output) invert too.
func TestHoverPlainRowInverts(t *testing.T) {
	scr := tcell.NewSimulationScreen("UTF-8")
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	scr.SetSize(60, 4)
	app := testApp()
	app.scr = scr
	app.cur = 0
	app.control("plain output line")
	app.handleMouse(tcell.NewEventMouse(5, 0, tcell.ButtonNone, 0))
	app.render()
	if row := rows(scr)[0]; !strings.HasPrefix(row, "plain output line") {
		t.Fatalf("plain row = %q", row)
	}
	for x := 0; x < 60; x++ {
		if attrsAt(scr, x, 0)&tcell.AttrReverse == 0 {
			t.Fatalf("cell %d of plain hovered row not reversed", x)
		}
	}
}

// TestMouseEventDispatch: mouse events reach handleMouse through the normal
// event dispatcher (Run's path), not just direct calls.
func TestMouseEventDispatch(t *testing.T) {
	scr := tcell.NewSimulationScreen("UTF-8")
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	scr.SetSize(40, 4)
	app := testApp()
	app.scr = scr
	app.slots[1].target = &target{kind: channelKind, name: "one"}
	app.slots[2].target = &target{kind: channelKind, name: "two"}
	app.cur = 1

	app.handleEvent(tcell.NewEventMouse(0, 2, tcell.WheelDown, 0))
	if app.cur != 2 {
		t.Fatalf("dispatch: wheel down -> slot %d, want 2", app.cur+1)
	}
	app.handleEvent(tcell.NewEventMouse(7, 1, tcell.ButtonNone, 0))
	if app.hover != 2 { // row 1 -> hover stores row+1
		t.Fatalf("dispatch: hover = %d, want 2", app.hover)
	}
}

// TestShiftDisablesHover: holding Shift suppresses the hover inversion (for
// terminal text selection).
func TestShiftDisablesHover(t *testing.T) {
	scr := tcell.NewSimulationScreen("UTF-8")
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	scr.SetSize(40, 4)
	app := testApp()
	app.scr = scr
	app.slots[1].target = &target{kind: channelKind, name: "mesh"}
	app.cur = 1
	app.addLine(1, "hello")
	app.render()

	app.handleMouse(tcell.NewEventMouse(5, 0, tcell.ButtonNone, 0))
	if app.hover == 0 {
		t.Fatal("hover not set without Shift")
	}
	app.render()
	if attrsAt(scr, 5, 0)&tcell.AttrReverse == 0 {
		t.Fatal("hover row not inverted without Shift")
	}
	app.handleMouse(tcell.NewEventMouse(5, 0, tcell.ButtonNone, tcell.ModShift))
	if app.hover != 0 {
		t.Fatalf("Shift kept hover = %d", app.hover)
	}
	app.render()
	if attrsAt(scr, 5, 0)&tcell.AttrReverse != 0 {
		t.Fatal("Shift hover still inverted")
	}
	app.handleMouse(tcell.NewEventMouse(5, 0, tcell.ButtonNone, tcell.ModShift))
	if app.hover != 0 {
		t.Fatalf("Shift set hover = %d", app.hover)
	}
}

// TestHoverClearedOnKey: keyboard input drops the hover leaders, since the
// pointer may have left the terminal without another event.
func TestHoverClearedOnKey(t *testing.T) {
	scr := tcell.NewSimulationScreen("UTF-8")
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	scr.SetSize(40, 4)
	app := testApp()
	app.scr = scr
	app.handleMouse(tcell.NewEventMouse(5, 0, tcell.ButtonNone, 0))
	if app.hover == 0 {
		t.Fatal("hover not set")
	}
	app.handleEvent(tcell.NewEventKey(tcell.KeyRune, 'x', tcell.ModNone))
	if app.hover != 0 {
		t.Fatalf("hover = %d after a key, want cleared", app.hover)
	}
}

// TestFocusOutClearsHover: losing terminal focus clears the leader dots, since
// no further mouse motion is to be expected.
func TestFocusOutClearsHover(t *testing.T) {
	scr := tcell.NewSimulationScreen("UTF-8")
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	scr.SetSize(40, 4)
	app := testApp()
	app.scr = scr
	app.handleMouse(tcell.NewEventMouse(5, 1, tcell.ButtonNone, 0))
	if app.hover == 0 {
		t.Fatal("hover not set")
	}
	app.handleEvent(tcell.NewEventFocus(false))
	if app.hover != 0 {
		t.Fatalf("hover = %d after focus loss, want cleared", app.hover)
	}
	app.handleMouse(tcell.NewEventMouse(5, 1, tcell.ButtonNone, 0))
	app.handleEvent(tcell.NewEventFocus(true)) // focus back keeps the hover
	if app.hover == 0 {
		t.Fatal("focus-in should not clear a fresh hover")
	}
}

// TestHoverListingInverts: a listing row inverts on hover, keeping its
// right-aligned path/MANUAL meta.
func TestHoverListingInverts(t *testing.T) {
	scr := tcell.NewSimulationScreen("UTF-8")
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	scr.SetSize(60, 4)
	app := testApp()
	app.scr = scr
	app.cur = 0
	app.contacts = []contact{{Name: "bob", Pub: pub(2), Type: advTypeChat,
		OutPathKnown: true, OutPathLen: 2, OutPath: []byte{0xaa, 0xbb}}}
	app.command("l")
	app.render()

	row := rows(scr)[1]
	if !strings.HasPrefix(row, "U 020202020202 bob") || !strings.HasSuffix(row, "AA,BB") {
		t.Fatalf("listing row = %q", row)
	}
	if attrsAt(scr, 5, 1)&tcell.AttrReverse != 0 {
		t.Fatalf("unhovered listing is reversed: %q", row)
	}
	app.handleMouse(tcell.NewEventMouse(5, 1, tcell.ButtonNone, 0))
	app.render()
	if got := rows(scr)[1]; got != row {
		t.Fatalf("hover changed listing row: %q, want %q", got, row)
	}
	for x := 0; x < 60; x++ {
		if attrsAt(scr, x, 1)&tcell.AttrReverse == 0 {
			t.Fatalf("cell %d of hovered listing not reversed: %q", x, row)
		}
	}
}

// TestHoverInvertsWholeMessage: hovering any wrapped row of a multiline message
// inverts all visible rows of that message, not just the physical row, and
// leaves other messages alone.
func TestHoverInvertsWholeMessage(t *testing.T) {
	scr := tcell.NewSimulationScreen("UTF-8")
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	const width = 24
	scr.SetSize(width, 8)
	app := testApp()
	app.scr = scr
	app.slots[1].target = &target{kind: channelKind, name: "mesh"}
	app.cur = 1
	long := &message{Timestamp: 1000, Sender: "bob", Message: "aaaa bbbb cccc dddd eeee ffff"}
	other := &message{Timestamp: 1000, Sender: "carol", Message: "ok"}
	app.addMsg(1, long)
	app.addMsg(1, other)
	n := len(wrapLine(app.slots[1].lines[0], width))
	if n < 2 {
		t.Fatalf("test message did not wrap: %d rows", n)
	}

	check := func(hoverY int) {
		t.Helper()
		app.handleMouse(tcell.NewEventMouse(2, hoverY, tcell.ButtonNone, 0))
		app.render()
		for y := 0; y < n; y++ {
			if attrsAt(scr, 2, y)&tcell.AttrReverse == 0 {
				t.Fatalf("hover y=%d: row %d of message not inverted", hoverY, y)
			}
		}
		if attrsAt(scr, 2, n)&tcell.AttrReverse != 0 {
			t.Fatalf("hover y=%d: following message row inverted", hoverY)
		}
	}
	check(0)
	check(1) // hovering a continuation row inverts the whole message too
}
