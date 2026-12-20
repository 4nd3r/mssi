package main

import (
	"strings"
	"testing"

	"github.com/OwlShack/meshcore-go"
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
	if got := l.meta(); got != "2x 1h 6o #tartu" {
		t.Fatalf("meta = %q, want 2x plus the delivery's hops and the restored scope/observers", got)
	}
}

// A delivery merging into restored history must not overwrite scope or a
// shorter hop count already learned from RX/delivery data.
func TestChannelDeliveryMergePreservesKnownMeta(t *testing.T) {
	app := testApp()
	app.channels = []chanInfo{{Idx: 0, Name: "YKNchan"}}
	app.slots[1].target = &target{kind: "channel", name: "YKNchan", chIdx: 0}
	storedHops := 3
	app.slots[1].lines = []*line{{
		text: "t <YKN> hello",
		msg: &message{Timestamp: 1000, Sender: "YKN", Message: "hello",
			Hops: &storedHops},
		owner: app.slots[1].source,
	}}
	app.cur = 1
	key := chanKey{ch: 0, ts: 1000, sender: "YKN", text: textKey("hello")}
	rec := app.chanRec(key)
	rec.scope = "#ee"
	rec.hops = 1
	rec.haveHops = true

	app.channelMessage(0, 1000, meshcore.MakePathLen(1, 2), "YKN: hello")

	if n := len(app.slots[1].lines); n != 1 {
		t.Fatalf("lines = %d, want merged line", n)
	}
	if got := app.slots[1].lines[0].meta(); got != "2x 1h #ee" {
		t.Fatalf("meta = %q, want 2x plus preserved scope and shortest hops", got)
	}
	rec = app.chanRec(key)
	if rec.scope != "#ee" || rec.hops != 1 || !rec.haveHops {
		t.Fatalf("rec = %+v, want scope #ee and shortest hops 1", rec)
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
		Timestamp: 100, Sender: "me", Message: "hi", Own: true, Acked: true,
		Confirm: []string{confirmObs}, Hops: hp(3), Obs: 1, Reps: 2,
		Scope: "#tartu", Queued: true,
	})
	app.addMsg(1, &message{
		Timestamp: 200, Sender: "me", Message: "hi", Own: true,
		Confirm: []string{confirmReps, confirmReplied}, Hops: hp(1), Obs: 4,
		Reps: 3, Scope: "#ee", Replied: true,
	})

	lines := app.slots[1].lines
	if len(lines) != 1 {
		t.Fatalf("lines = %d, want one merged line", len(lines))
	}
	l := lines[0]
	m := l.msg
	if m.Dup != 2 || m.Timestamp != 100 {
		t.Fatalf("dup/timestamp = %d/%d, want 2/100 (first line kept)", m.Dup, m.Timestamp)
	}
	if !m.Acked || m.Replied || !m.Own || !m.Queued {
		t.Fatalf("booleans = %+v, want first line values, duplicate's replied ignored", m)
	}
	if got := strings.Join(m.Confirm, ","); got != "obs" {
		t.Fatalf("confirm = %q, want first line's obs only", got)
	}
	if !m.heard() || m.hops() != 3 || m.Obs != 1 || m.Reps != 2 || m.Scope != "#tartu" {
		t.Fatalf("meta = %+v, want first line's 3h 1o 2r #tartu unchanged", m)
	}
	if got := l.meta(); got != "2x A 3h 2r 1o #tartu Q" {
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
		if l.msg.Dup != 0 || l.meta() != "" {
			t.Fatalf("line %d = %+v, want no dup or meta", i, l.msg)
		}
	}

	// Now the last line is bob/hi, so another one merges into it.
	app.addMsg(1, &message{Timestamp: 6, Sender: "bob", Message: "hi"})
	if n := len(app.slots[1].lines); n != 5 {
		t.Fatalf("lines = %d, want adjacent duplicate merged into last", n)
	}
	last := app.slots[1].lines[4]
	if last.msg.Dup != 2 || last.msg.Timestamp != 5 || last.meta() != "2x" {
		t.Fatalf("last = %+v meta %q, want dup 2 and first timestamp kept", last.msg, last.meta())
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
	if got := second.meta(); got != "2x 1r 1o" {
		t.Fatalf("after observer meta = %q, want 2x 1r 1o", got)
	}
}

// Dedupe works across every source type, including request-mode lines.
func TestConsecutiveDedupeRequestMode(t *testing.T) {
	app := testApp()
	app.slots[1].target = &target{kind: "dm", name: "rpt", prefix: [6]byte{2, 2, 2, 2, 2, 2}}

	app.addSlotMessage(1, "me", "!login", true)
	app.addSlotMessage(1, "me", "!login", true)
	if n := len(app.slots[1].lines); n != 1 {
		t.Fatalf("lines = %d, want consecutive !login merged", n)
	}
	if l := app.slots[1].lines[0]; l.msg.Dup != 2 || l.meta() != "2x" {
		t.Fatalf("line = %+v meta %q, want dup 2 rendered 2x", l.msg, l.meta())
	}

	// An intervening result breaks the consecutive match.
	app.addSlotMessage(1, "rpt", "login OK", false)
	app.addSlotMessage(1, "me", "!login", true)
	if n := len(app.slots[1].lines); n != 3 {
		t.Fatalf("lines = %d, want the separated !login kept as its own line", n)
	}
	if l := app.slots[1].lines[2]; l.msg.Dup != 0 || l.meta() != "" {
		t.Fatalf("separated line = %+v meta %q, want no dup", l.msg, l.meta())
	}
}
