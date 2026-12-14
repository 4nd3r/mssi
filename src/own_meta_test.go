package main

import (
	"fmt"
	"testing"
)

// TestOwnMessageCountersIndependent: repeats and observers are per message, and
// a newly sent message starts at zero even after earlier traffic was counted.
func TestOwnMessageCountersIndependent(t *testing.T) {
	app, psk, entry, _ := channelApp(t)
	app.slots[1].target = &target{kind: "channel", name: "Public", chIdx: 0}

	texts := []string{"test", "foobar", "ohoh"}
	reps := []int{3, 1, 2}
	lines := make([]*line, len(texts))
	for i, txt := range texts {
		ts := uint32(1000 + i*10)
		l := app.addMsg(1, &message{Timestamp: ts, Sender: "me", Message: txt})
		app.trackSent(chanKey{ch: 0, ts: ts, sender: "me", text: textKey(txt)}, l)
		lines[i] = l
	}

	for i, txt := range texts {
		ts := uint32(1000 + i*10)
		for k := 0; k < reps[i]; k++ {
			feedLog(t, app, scopedPacket(t, psk, entry.Hash, ts, "me", txt, k+1, nil))
		}
	}
	for i, txt := range texts {
		for o := 0; o < 6; o++ {
			app.observeChannelMessage(mqttObservation{
				key:      chanKey{ch: 0, ts: uint32(1000 + i*10), sender: "me", text: textKey(txt)},
				sender:   "me",
				text:     txt,
				observer: fmt.Sprintf("%064x", o),
			})
		}
	}

	for i := range texts {
		if got := lines[i].msg.Reps; got != reps[i] {
			t.Errorf("%s: reps = %d, want %d", texts[i], got, reps[i])
		}
		if got := lines[i].msg.Obs; got != 6 {
			t.Errorf("%s: observers = %d, want 6", texts[i], got)
		}
	}

	// A fresh message after all that must not inherit anything.
	l := app.addMsg(1, &message{Timestamp: 2000, Sender: "me", Message: "fresh"})
	app.trackSent(chanKey{ch: 0, ts: 2000, sender: "me", text: textKey("fresh")}, l)
	if l.msg.Reps != 0 || l.msg.Obs != 0 {
		t.Fatalf("fresh message inherited r=%d o=%d", l.msg.Reps, l.msg.Obs)
	}
}
