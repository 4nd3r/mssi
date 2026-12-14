package main

import "testing"

// TestSlotPromptPersisted: unsubmitted input belongs to the slot, so switching
// away and back restores the draft and cursor.
func TestSlotPromptPersisted(t *testing.T) {
	app := testApp()
	app.slots[1].target = &target{kind: channelKind, name: "one"}
	app.slots[2].target = &target{kind: channelKind, name: "two"}

	app.cur = 0
	app.input = []rune("draft zero")
	app.curPos = 3

	app.switchSlot(1)
	if len(app.input) != 0 {
		t.Fatalf("slot 1 started with %q", string(app.input))
	}
	app.input = []rune("draft one")
	app.curPos = len(app.input)

	app.switchSlot(2)
	app.input = []rune("draft two")
	app.curPos = 2

	app.switchSlot(1)
	if got := string(app.input); got != "draft one" || app.curPos != len(app.input) {
		t.Fatalf("slot 1 draft = %q@%d", got, app.curPos)
	}
	app.switchSlot(0)
	if got := string(app.input); got != "draft zero" || app.curPos != 3 {
		t.Fatalf("control draft = %q@%d", got, app.curPos)
	}
}

// TestSubmitClearsSavedPrompt: a submitted line must not come back when the
// slot is revisited.
func TestSubmitClearsSavedPrompt(t *testing.T) {
	app := testApp()
	app.slots[1].target = &target{kind: channelKind, name: "one"}
	app.cur = 0
	app.input = []rune("l")
	app.curPos = 1
	app.submit()

	app.switchSlot(1)
	app.switchSlot(0)
	if got := string(app.input); got != "" {
		t.Fatalf("submitted prompt came back: %q", got)
	}
}

// TestCloseSlotRestoresControlPrompt: closing a slot returns to the control
// slot with its own saved draft.
func TestCloseSlotRestoresControlPrompt(t *testing.T) {
	app := testApp()
	app.slots[1].target = &target{kind: channelKind, name: "one"}
	app.cur = 0
	app.input = []rune("keep me")
	app.curPos = len(app.input)

	app.switchSlot(1)
	app.input = []rune("lost")
	app.curPos = len(app.input)
	app.closeSlot(1)

	if app.cur != 0 || string(app.input) != "keep me" || app.curPos != len(app.input) {
		t.Fatalf("after close: cur=%d input=%q@%d", app.cur, string(app.input), app.curPos)
	}
}
