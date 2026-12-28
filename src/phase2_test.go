package main

import (
	"strings"
	"testing"
	"time"

	"github.com/OwlShack/meshcore-go/companion"
)

// TestPlanSendScope covers the UI-thread half of the scoped send: the goroutine
// only applies a precomputed plan.
func TestPlanSendScope(t *testing.T) {
	app, _ := scopeTestApp(t)

	// Unscoped channel with a device default: an explicit unscoped override.
	p := app.planSendScope(0)
	if !p.set || !p.unscoped || p.label != "" {
		t.Fatalf("unscoped plan = %+v", p)
	}
	// Configured region: key override.
	p = app.planSendScope(1)
	if !p.set || p.unscoped || p.label != "#tartu" || p.unresolved {
		t.Fatalf("region plan = %+v", p)
	}
	// Channel already on the device default: no override.
	p = app.planSendScope(2)
	if p.set || p.label != "#ee" || p.unresolved {
		t.Fatalf("default plan = %+v", p)
	}
	// A private region without a derivable key must fail, not silently fall back.
	app.scopes.byChan["KVLT"] = "$secret"
	p = app.planSendScope(1)
	if !p.unresolved || p.set {
		t.Fatalf("unresolved plan = %+v", p)
	}
}

// TestSendUnresolvedScopeFails: a "$region" send is refused with a visible
// error instead of going out with the wrong (device default) scope.
func TestSendUnresolvedScopeFails(t *testing.T) {
	app, cmds := scopeTestApp(t)
	app.scopes.byChan["KVLT"] = "$secret"
	app.slots[1].target = &target{kind: channelKind, name: "KVLT", chIdx: 1}
	app.send(1, "hi")

	runUpdates(t, app)
	last := app.slots[1].lines[len(app.slots[1].lines)-1]
	if !strings.Contains(last.text, `not sent: scope: cannot resolve "$secret"`) {
		t.Fatalf("line = %q, want the scope error", last.text)
	}
	if n := len(cmds()); n != 0 {
		t.Fatalf("commands = %d, want none (send refused)", n)
	}
}

// TestEchoSurvivesClosedSlot: if the slot is closed while the send is in
// flight, the echo is kept in the source without reserving a visible slot.
func TestEchoSurvivesClosedSlot(t *testing.T) {
	app, _ := scopeTestApp(t)
	app.setSlotSource(1, &target{kind: channelKind, name: "KVLT", chIdx: 1})
	app.send(1, "hi")

	app.closeSlot(1) // user closes the slot before the echo is posted
	runUpdates(t, app)

	if i := findSlot(app, "channel", 1); i >= 0 {
		t.Fatalf("echo popped up in visible slot %d", i)
	}
	src := app.findSource(channelSourceKey(app.channels[1]))
	if src == nil {
		t.Fatal("echo was lost with the closed slot")
	}
	if src.target.kind != channelKind || src.target.chIdx != 1 {
		t.Fatalf("echo source target = %+v", src.target)
	}
	if len(src.lines) == 0 || !strings.Contains(src.lines[len(src.lines)-1].text, "hi") {
		t.Fatalf("echo missing: %q", src.texts())
	}
}

// TestCloseSlotRetainsSourceState: closing a channel slot unbinds the slot but
// keeps the conversation and its per-message metadata available in the source,
// without stealing focus when another slot is active.
func TestCloseSlotRetainsSourceState(t *testing.T) {
	app := testApp()
	app.channels = []chanInfo{{Idx: 1, Name: "KVLT"}}
	app.slots[1].target = &target{kind: channelKind, name: "KVLT", chIdx: 1}
	app.slots[2].target = &target{kind: contactKind, name: "bob", prefix: [6]byte{2, 2, 2, 2, 2, 2}}
	app.cur = 2
	l := app.addMsg(1, &message{Timestamp: 100, Sender: "me", Message: "hi"})
	key := chanKey{ch: 1, ts: 100, sender: "me", text: textKey("hi")}
	rec := app.chanRec(key)
	rec.line = l
	app.trackSent(key, l)
	app.markAck(l, 7)
	app.observers = map[chanKey]map[string]bool{key: {"obs": true}}

	app.closeSlot(1)

	if app.cur != 2 {
		t.Fatalf("cur = %d, want focus kept on slot 2", app.cur)
	}
	if app.slots[1].target != nil {
		t.Fatal("closed slot still has a target")
	}
	src := app.findSource(channelSourceKey(app.channels[0]))
	if src == nil || len(src.lines) != 1 || src.lines[0] != l {
		t.Fatal("closed slot source/lines were lost")
	}
	if app.chanMeta[key] == nil || app.sentChan[key] != l || app.pendingAck[7] != l || app.observers[key] == nil {
		t.Fatal("closed slot metadata was dropped while its source still exists")
	}
}

// TestSingleDrain: a burst of MSG_WAITING pushes coalesces into one rerun of
// the active drain.
func TestSingleDrain(t *testing.T) {
	app, cmds := scopeTestApp(t)
	for i := 0; i < 5; i++ {
		app.handlePush(companion.Response{Code: companion.PushMsgWaiting})
	}
	waitCommands(t, cmds, 1)
	deadline := time.After(2 * time.Second)
	for app.draining {
		select {
		case <-app.updates.wake:
			for _, f := range app.updates.take() {
				f()
			}
		case <-deadline:
			t.Fatal("drain did not finish")
		}
	}
	n := 0
	for _, cmd := range cmds() {
		if len(cmd) > 0 && cmd[0] == companion.CmdSyncNextMessage {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("sync commands = %d, want 2 (initial drain + coalesced rerun)", n)
	}
}

// TestBrokerMergesRestoredLine: a broker publication of a message restored from
// history (foreign or our own) updates that line instead of adding a duplicate.
func TestBrokerMergesRestoredLine(t *testing.T) {
	for _, sender := range []string{"bob", "me"} {
		app, _, _, _ := channelApp(t)
		app.slots[1].target = &target{kind: channelKind, name: "Public", chIdx: 0}
		const ts = 4242
		app.addMsg(1, &message{Timestamp: ts, Sender: sender, Message: "hi"})

		app.observeChannelMessage(mqttObservation{
			key:      chanKey{ch: 0, ts: ts, sender: sender, text: "hi"},
			sender:   sender,
			text:     "hi",
			observer: strings.Repeat("ab", 32),
		})
		app.observeChannelMessage(mqttObservation{
			key:      chanKey{ch: 0, ts: ts, sender: sender, text: "hi"},
			sender:   sender,
			text:     "hi",
			observer: strings.Repeat("cd", 32),
		})

		if n := len(app.slots[1].lines); n != 1 {
			t.Fatalf("%s: %d lines, want 1 (no duplicate)", sender, n)
		}
		if obs := app.slots[1].lines[0].msg.Obs; obs != 2 {
			t.Fatalf("%s: observers = %d, want 2", sender, obs)
		}
	}
}

// TestTrimForgetsLineReferences: when history trimming drops a line, the maps
// that could mutate it later forget it too.
func TestTrimForgetsLineReferences(t *testing.T) {
	app := testApp()
	app.slots[1].target = &target{kind: channelKind, name: "X", chIdx: 0}

	first := app.addMsg(1, &message{Timestamp: 1, Sender: "me", Message: "first"})
	key := chanKey{ch: 0, ts: 1, sender: "me", text: "first"}
	app.trackSent(key, first)
	app.chanMeta = make(map[chanKey]*chanRec)
	app.chanMeta[key] = &chanRec{line: first}
	p := [6]byte{1, 2, 3, 4, 5, 6}
	app.pathApply = map[[6]byte]pathApplyRequest{p: {line: first}}
	if app.pendingAck == nil {
		app.pendingAck = make(map[uint32]*line)
	}
	app.pendingAck[7] = first

	for i := 0; i < maxMessageHistory; i++ {
		app.addMsg(1, &message{Timestamp: uint32(i + 2), Sender: "me", Message: strings.Repeat("m", i+1)})
	}

	if _, ok := app.sentChan[key]; ok {
		t.Error("sentChan still references a trimmed line")
	}
	if _, ok := app.sentAt[key]; ok {
		t.Error("sentAt still references a trimmed line")
	}
	if _, ok := app.pathApply[p]; ok {
		t.Error("pathApply still references a trimmed line")
	}
	if _, ok := app.chanMeta[key]; ok {
		t.Error("chanMeta still references a trimmed line")
	}
	if _, ok := app.pendingAck[7]; ok {
		t.Error("pendingAck still references a trimmed line")
	}
	if n := len(app.slots[1].lines); n != maxMessageHistory {
		t.Fatalf("lines = %d, want %d", n, maxMessageHistory)
	}
}
