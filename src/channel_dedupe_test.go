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
		slot: 1,
	}}
	app.cur = 1

	app.channelMessage(0, 1000, meshcore.MakePathLen(1, 1), "YKN: hello")

	if n := len(app.slots[1].lines); n != 1 {
		t.Fatalf("lines = %d, want the delivery merged into the restored one", n)
	}
	l := app.slots[1].lines[0]
	if got := l.meta(); got != "1h 6o #tartu" {
		t.Fatalf("meta = %q, want the delivery's hops and the restored scope/observers", got)
	}
}

// Same timestamp and sender but different text: a different message.
func TestChannelDeliverySameSecondDifferentText(t *testing.T) {
	app := testApp()
	app.channels = []chanInfo{{Idx: 0, Name: "YKNchan"}}
	app.slots[1].target = &target{kind: "channel", name: "YKNchan", chIdx: 0}
	app.slots[1].lines = []*line{{
		text: "t <YKN> one",
		msg:  &message{Timestamp: 2000, Sender: "YKN", Message: "one"},
		slot: 1,
	}}
	app.cur = 1

	app.channelMessage(0, 2000, meshcore.MakePathLen(1, 1), "YKN: two")
	if n := len(app.slots[1].lines); n != 2 {
		t.Fatalf("lines = %d, want two distinct messages", n)
	}
}

// The delivered text may be truncated; a prefix must still match.
func TestChannelDeliveryTruncatedText(t *testing.T) {
	app := testApp()
	app.channels = []chanInfo{{Idx: 0, Name: "YKNchan"}}
	app.slots[1].target = &target{kind: "channel", name: "YKNchan", chIdx: 0}
	app.slots[1].lines = []*line{{
		text: "t <YKN> Mammastesse on midagi tekkinud?",
		msg:  &message{Timestamp: 3000, Sender: "YKN", Message: "Mammastesse on midagi tekkinud?"},
		slot: 1,
	}}
	app.cur = 1

	app.channelMessage(0, 3000, meshcore.MakePathLen(1, 1), "YKN: Mammastesse on")
	if n := len(app.slots[1].lines); n != 1 {
		t.Fatalf("lines = %d, want the truncated copy merged", n)
	}
	if !strings.HasSuffix(app.slots[1].texts()[0], "tekkinud?") {
		t.Fatalf("the stored (full) text must be kept: %q", app.slots[1].texts()[0])
	}
}
