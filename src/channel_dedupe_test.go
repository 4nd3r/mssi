package main

import (
	"strings"
	"testing"

	"github.com/OwlShack/meshcore-go"
	"github.com/gdamore/tcell/v2"
)

// A channel message seen on the broker (and persisted) must not be duplicated
// when the companion later delivers the same message from its queue.
func TestChannelDeliveryMergesRestored(t *testing.T) {
	app := testApp()
	app.channels = []chanInfo{{Idx: 0, Name: "YKNchan"}}
	app.slots[1].target = &target{kind: "channel", name: "YKNchan", chIdx: 0}
	app.slots[1].lines = []*line{{
		text: "21:19:47 <YKN> hello",
		msg: &message{Timestamp: 1000, Sender: "YKN", Message: "hello",
			Scope: "#tartu", Obs: 6},
		owner: app.slots[1].source,
	}}
	app.cur = 1

	app.channelMessage(0, 1000, meshcore.MakePathLen(1, 1), "YKN: hello")

	if n := len(app.slots[1].lines); n != 1 {
		t.Fatalf("lines = %d, want the delivery merged into the restored one", n)
	}
	l := app.slots[1].lines[0]
	if got := l.meta(); got != "6o #tartu" {
		t.Fatalf("meta = %q, want restored meta kept with no dup for the same timestamp", got)
	}
}

// A duplicate delivery merging into restored history must not overwrite the
// restored line's meta.
func TestChannelDeliveryMergePreservesKnownMeta(t *testing.T) {
	app := testApp()
	app.channels = []chanInfo{{Idx: 0, Name: "YKNchan"}}
	app.slots[1].target = &target{kind: "channel", name: "YKNchan", chIdx: 0}
	app.slots[1].lines = []*line{{
		text: "t <YKN> hello",
		msg: &message{Timestamp: 1000, Sender: "YKN", Message: "hello",
			Scope: "#tartu"},
		owner: app.slots[1].source,
	}}
	app.cur = 1
	key := chanKey{ch: 0, ts: 1000, sender: "YKN", text: textKey("hello")}
	rec := app.chanRec(key)
	rec.scope = "#ee"

	app.channelMessage(0, 1000, meshcore.MakePathLen(1, 2), "YKN: hello")

	if n := len(app.slots[1].lines); n != 1 {
		t.Fatalf("lines = %d, want merged line", n)
	}
	if got := app.slots[1].lines[0].meta(); got != "#tartu" {
		t.Fatalf("meta = %q, want stored scope kept with no dup for the same timestamp", got)
	}
	rec = app.chanRec(key)
	if rec.scope != "#ee" || !rec.skipMeta {
		t.Fatalf("rec = %+v, want scope #ee and skipped meta", rec)
	}
}

// A merged duplicate's later RX copies still increment repeats and observers
// still increment the observer count, but they must not change the previous
// line's scope.
func TestChannelDuplicateKeepsMetaAcrossLaterRXAndObservers(t *testing.T) {
	app, psk, entry, _ := channelApp(t)
	const ts1, ts2 = 1000, 2000
	tartu := meshcore.NewRegion("#tartu")

	app.channelMessage(0, ts1, meshcore.MakePathLen(1, 2), "bob: hi")
	l := app.slots[1].lines[0]
	feedLog(t, app, scopedPacket(t, psk, entry.Hash, ts1, "bob", "hi", 2, tartu))
	key1 := chanKey{ch: 0, ts: ts1, sender: "bob", text: textKey("hi")}
	app.observeChannelMessage(mqttObservation{
		key: key1, sender: "bob", text: "hi", observer: strings.Repeat("b", 64),
	})
	if got := l.meta(); got != "1o 1r #tartu" {
		t.Fatalf("first meta = %q, want 1o 1r #tartu", got)
	}

	app.channelMessage(0, ts2, meshcore.MakePathLen(1, 1), "bob: hi")
	if len(app.slots[1].lines) != 1 || len(l.msg.Dup) != 1 {
		t.Fatalf("after duplicate lines = %d dup = %v, want one line dup 2", len(app.slots[1].lines), l.msg.Dup)
	}
	feedLog(t, app, scopedPacket(t, psk, entry.Hash, ts2, "bob", "hi", 0, nil))
	key := chanKey{ch: 0, ts: ts2, sender: "bob", text: textKey("hi")}
	observer := strings.Repeat("a", 64)
	app.observeChannelMessage(mqttObservation{
		key: key, sender: "bob", text: "hi", scope: "#ee", observer: observer,
	})
	if len(app.slots[1].lines) != 1 || len(l.msg.Dup) != 1 {
		t.Fatalf("after observer lines = %d dup = %v, want one line dup 2", len(app.slots[1].lines), l.msg.Dup)
	}
	if got := l.meta(); got != "2x 2o 2r #tartu" {
		t.Fatalf("meta = %q, want duplicate scope ignored but repeats and observer count incremented", got)
	}
	// The same observer publishing the duplicate packet again is not counted twice.
	app.observeChannelMessage(mqttObservation{
		key: key, sender: "bob", text: "hi", scope: "#ee", observer: observer,
	})
	if got := l.meta(); got != "2x 2o 2r #tartu" {
		t.Fatalf("after repeated observer meta = %q, want 2x 2o 2r #tartu", got)
	}
}

// Same timestamp and sender but different text: a different message.
func TestChannelDeliverySameSecondDifferentText(t *testing.T) {
	app := testApp()
	app.channels = []chanInfo{{Idx: 0, Name: "YKNchan"}}
	app.slots[1].target = &target{kind: "channel", name: "YKNchan", chIdx: 0}
	app.slots[1].lines = []*line{{
		text:  "t <YKN> one",
		msg:   &message{Timestamp: 2000, Sender: "YKN", Message: "one"},
		owner: app.slots[1].source,
	}}
	app.cur = 1

	app.channelMessage(0, 2000, meshcore.MakePathLen(1, 1), "YKN: two")
	if n := len(app.slots[1].lines); n != 2 {
		t.Fatalf("lines = %d, want two distinct messages", n)
	}
}

// Dedupe matches sender and content exactly; a truncated copy is not merged.
func TestChannelDeliveryTruncatedText(t *testing.T) {
	app := testApp()
	app.channels = []chanInfo{{Idx: 0, Name: "YKNchan"}}
	app.slots[1].target = &target{kind: "channel", name: "YKNchan", chIdx: 0}
	app.slots[1].lines = []*line{{
		text:  "t <YKN> Mammastesse on midagi tekkinud?",
		msg:   &message{Timestamp: 3000, Sender: "YKN", Message: "Mammastesse on midagi tekkinud?"},
		owner: app.slots[1].source,
	}}
	app.cur = 1

	app.channelMessage(0, 3000, meshcore.MakePathLen(1, 1), "YKN: Mammastesse on")
	if n := len(app.slots[1].lines); n != 2 {
		t.Fatalf("lines = %d, want the truncated copy kept separate", n)
	}
	if !strings.HasSuffix(app.slots[1].texts()[0], "tekkinud?") {
		t.Fatalf("the stored (full) text must be kept: %q", app.slots[1].texts()[0])
	}
}

// Consecutive duplicates keep the previous line's timestamp and meta untouched
// and only count the occurrences in dup; the duplicate's meta is ignored.
func TestConsecutiveDedupeIgnoresDuplicateMeta(t *testing.T) {
	app := testApp()
	app.slots[1].target = &target{kind: "channel", name: "Public", chIdx: 0}

	app.addMsg(1, &message{
		Timestamp: 100, Sender: "me", Message: "hi", Own: true, Ack: true,
		Confirm: []string{confirmObs}, Obs: 1, Reps: 2,
		Scope: "#tartu", Queue: true,
	})
	app.addMsg(1, &message{
		Timestamp: 200, Sender: "me", Message: "hi", Own: true,
		Confirm: []string{confirmReps, confirmReply}, Obs: 4,
		Reps: 3, Scope: "#ee", Reply: true,
	})

	lines := app.slots[1].lines
	if len(lines) != 1 {
		t.Fatalf("lines = %d, want one merged line", len(lines))
	}
	l := lines[0]
	m := l.msg
	if len(m.Dup) != 1 || m.Timestamp != 100 {
		t.Fatalf("dup/timestamp = %v/%d, want 2/100 (first line kept)", m.Dup, m.Timestamp)
	}
	if !m.Ack || m.Reply || !m.Own || !m.Queue {
		t.Fatalf("booleans = %+v, want first line values, duplicate's replied ignored", m)
	}
	if got := strings.Join(m.Confirm, ","); got != "obs" {
		t.Fatalf("confirm = %q, want first line's obs only", got)
	}
	if m.Obs != 1 || m.Reps != 2 || m.Scope != "#tartu" {
		t.Fatalf("meta = %+v, want first line's 1o 2r #tartu unchanged", m)
	}
	if got := l.meta(); got != "2x 1o 2r #tartu A Q" {
		t.Fatalf("meta = %q", got)
	}
	if l.text != chatLine(100, "me", "hi") {
		t.Fatalf("line text = %q, want first timestamp kept", l.text)
	}
}

// Only adjacent messages with the same sender and content merge; an intervening
// message resets the comparison and different sender/content never match.
func TestConsecutiveDedupeOnlyAdjacentMatching(t *testing.T) {
	app := testApp()
	app.slots[1].target = &target{kind: "channel", name: "Public", chIdx: 0}

	app.addMsg(1, &message{Timestamp: 1, Sender: "bob", Message: "hi"})
	app.addMsg(1, &message{Timestamp: 2, Sender: "alice", Message: "hi"})
	app.addMsg(1, &message{Timestamp: 3, Sender: "bob", Message: "hi"})
	app.addMsg(1, &message{Timestamp: 4, Sender: "bob", Message: "bye"})
	app.addMsg(1, &message{Timestamp: 5, Sender: "bob", Message: "hi"})
	if n := len(app.slots[1].lines); n != 5 {
		t.Fatalf("lines = %d, want all five kept separate", n)
	}
	for i, l := range app.slots[1].lines {
		if len(l.msg.Dup) != 0 || l.meta() != "" {
			t.Fatalf("line %d = %+v, want no dup or meta", i, l.msg)
		}
	}

	// Now the last line is bob/hi, so another one merges into it.
	app.addMsg(1, &message{Timestamp: 6, Sender: "bob", Message: "hi"})
	if n := len(app.slots[1].lines); n != 5 {
		t.Fatalf("lines = %d, want adjacent duplicate merged into last", n)
	}
	last := app.slots[1].lines[4]
	if len(last.msg.Dup) != 1 || last.msg.Timestamp != 5 || last.meta() != "2x" {
		t.Fatalf("last = %+v meta %q, want dup 2 and first timestamp kept", last.msg, last.meta())
	}
}

// An observer for a repeated own send arriving before its echo closure is no
// longer suppressed by sender name: it merges into the previous line as the
// duplicate send, and the later echo merges with that same timestamp.
func TestObserverBeforeOwnEchoForRepeatedSend(t *testing.T) {
	app, _, _, _ := channelApp(t)
	const ts1, ts2 = 1000, 2000
	old := app.addMsg(1, &message{
		Timestamp: ts1, Sender: "me", Message: "hello", Own: true,
		Scope: "#tartu", Confirm: []string{confirmObs, confirmReps},
	})
	key2 := chanKey{ch: 0, ts: ts2, sender: "me", text: "hello"}
	app.observeChannelMessage(mqttObservation{
		key: key2, sender: "me", text: "hello", observer: strings.Repeat("b", 64),
	})
	if len(app.slots[1].lines) != 1 || len(old.msg.Dup) != 1 || old.meta() != "2x 1o #tartu" {
		t.Fatalf("after early observer lines = %d dup = %v meta = %q",
			len(app.slots[1].lines), old.msg.Dup, old.meta())
	}

	l, merged := app.addMsgSrcMerged(app.slots[1].source, &message{
		Timestamp: ts2, Sender: "me", Message: "hello", Own: true,
		Scope: "#tartu", Confirm: []string{confirmObs, confirmReps},
	})
	if !merged || l != old || len(l.msg.Dup) != 1 {
		t.Fatalf("echo merge = %v line same = %v dup = %v, want same line", merged, l == old, l.msg.Dup)
	}
	// Matching by name here is the accepted early-echo ambiguity: the echo
	// closure's observer count add can double-count when the broker beat it.
	app.trackSent(key2, l)
	app.addLineObs(l, app.observerCount(key2))
	if l.unconfirmed() || l.msg.Obs != 2 || l.meta() != "2x 2o #tartu" {
		t.Fatalf("after echo obs = %d meta = %q, want accepted double count 2o", l.msg.Obs, l.meta())
	}
}

// An own resend merges into the previous line: dup makes 2x visible while the
// line stays unconfirmed (dimmed), and later repeats/observers update its meta.
func TestConsecutiveDedupeOwnSendEvidenceLater(t *testing.T) {
	app, psk, entry, _ := channelApp(t)
	const ts1, ts2 = 1000, 2000
	own := func(ts uint32) *message {
		return &message{
			Timestamp: ts, Sender: "me", Message: "hello", Own: true,
			Confirm: []string{confirmObs, confirmReps},
		}
	}

	first := app.addMsg(1, own(ts1))
	app.trackSent(chanKey{ch: 0, ts: ts1, sender: "me", text: "hello"}, first)
	if first.meta() != "" || !first.unconfirmed() {
		t.Fatalf("first send meta = %q unconfirmed = %v, want no meta and dimmed", first.meta(), first.unconfirmed())
	}

	second := app.addMsg(1, own(ts2))
	app.trackSent(chanKey{ch: 0, ts: ts2, sender: "me", text: "hello"}, second)
	if len(app.slots[1].lines) != 1 || second != first {
		t.Fatalf("lines = %d, want resend merged into the first line", len(app.slots[1].lines))
	}
	if got := second.meta(); got != "2x" || !second.unconfirmed() {
		t.Fatalf("after resend meta = %q unconfirmed = %v, want 2x still dimmed", got, second.unconfirmed())
	}
	if second.msg.Timestamp != ts1 {
		t.Fatalf("timestamp = %d, want first send time %d", second.msg.Timestamp, ts1)
	}

	// A repeat of the second send confirms the merged line.
	feedLog(t, app, scopedPacket(t, psk, entry.Hash, ts2, "me", "hello", 1, nil))
	if got := second.meta(); got != "2x 1r" || second.unconfirmed() {
		t.Fatalf("after repeat meta = %q unconfirmed = %v, want 2x 1r confirmed", got, second.unconfirmed())
	}

	// An observer of the second send is added to the same merged line.
	app.observeChannelMessage(mqttObservation{
		key:      chanKey{ch: 0, ts: ts2, sender: "me", text: "hello"},
		sender:   "me",
		text:     "hello",
		observer: strings.Repeat("o", 64),
	})
	if got := second.meta(); got != "2x 1o 1r" {
		t.Fatalf("after observer meta = %q, want 2x 1o 1r", got)
	}
}

// Dedupe works across every source type, including request-mode lines.
func TestConsecutiveDedupeRequestMode(t *testing.T) {
	app := testApp()
	app.slots[1].target = &target{kind: "contact", name: "rpt", prefix: [6]byte{2, 2, 2, 2, 2, 2}}

	app.addMsg(1, &message{Timestamp: 100, Sender: "me", Message: "!login", Own: true})
	app.addMsg(1, &message{Timestamp: 101, Sender: "me", Message: "!login", Own: true})
	if n := len(app.slots[1].lines); n != 1 {
		t.Fatalf("lines = %d, want consecutive !login merged", n)
	}
	if l := app.slots[1].lines[0]; len(l.msg.Dup) != 1 || l.meta() != "2x" {
		t.Fatalf("line = %+v meta %q, want dup 2 rendered 2x", l.msg, l.meta())
	}

	// An intervening result breaks the consecutive match.
	app.addMsg(1, &message{Timestamp: 102, Sender: "rpt", Message: "login OK"})
	app.addMsg(1, &message{Timestamp: 103, Sender: "me", Message: "!login", Own: true})
	if n := len(app.slots[1].lines); n != 3 {
		t.Fatalf("lines = %d, want the separated !login kept as its own line", n)
	}
	if l := app.slots[1].lines[2]; len(l.msg.Dup) != 0 || l.meta() != "" {
		t.Fatalf("separated line = %+v meta %q, want no dup", l.msg, l.meta())
	}
}

// A merged duplicate flags activity and keeps the scroll position anchored when
// making dup visible changes the line's wrapped height.
func TestConsecutiveDedupeMarksActivityAndAnchorsScroll(t *testing.T) {
	scr := tcell.NewSimulationScreen("UTF-8")
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	scr.SetSize(20, 6)
	app := testApp()
	app.scr = scr
	app.cur = 0
	app.slots[1].target = &target{kind: "channel", name: "Public", chIdx: 0}
	body := strings.Repeat("x", 40)
	app.addMsg(1, &message{Timestamp: 100, Sender: "bob", Message: body})
	app.slots[1].activity = false
	oldRows := app.lineRows(app.slots[1].lines[0])
	app.slots[1].off = 2

	app.addMsg(1, &message{Timestamp: 101, Sender: "bob", Message: body})
	if len(app.slots[1].lines) != 1 || len(app.slots[1].lines[0].msg.Dup) != 1 {
		t.Fatalf("duplicate was not merged into one line with dup 2")
	}
	if !app.slots[1].activity {
		t.Fatal("duplicate in background slot did not flag activity")
	}
	if newRows := app.lineRows(app.slots[1].lines[0]); newRows != oldRows+1 {
		t.Fatalf("wrapped rows = %d, want %d for scroll anchoring test", newRows, oldRows+1)
	}
	if app.slots[1].off != 3 {
		t.Fatalf("scroll offset = %d, want 3 after row count grew by one", app.slots[1].off)
	}
}
