package main

import (
	"testing"

	"github.com/OwlShack/meshcore-go"
	"github.com/OwlShack/meshcore-go/companion"
)

// TestCacheMetaChannel: a channel message pulled from the companion queue is
// marked Q and stored as queued; a live delivery is not.
func TestCacheMetaChannel(t *testing.T) {
	app, _, entry, _ := channelApp(t)
	app.slots[1].target = &target{kind: channelKind, name: "Public", chIdx: 0}

	path := meshcore.MakePathLen(1, 2)
	app.channelMessageFrom(0, 1000, path, "bob: queued", true)
	l := app.slots[1].lines[len(app.slots[1].lines)-1]
	if !l.msg.Queued || l.meta() != "2h Q" {
		t.Fatalf("cached meta = %q cache=%v, want \"2h C\"", l.meta(), l.msg.Queued)
	}

	app.channelMessageFrom(0, 2000, path, "bob: live", false)
	l = app.slots[1].lines[len(app.slots[1].lines)-1]
	if l.msg.Queued || l.meta() != "2h" {
		t.Fatalf("live meta = %q cache=%v, want \"2h\"", l.meta(), l.msg.Queued)
	}

	// A live line that later also comes out of the queue only counts as a
	// consecutive duplicate; the duplicate's Q meta is ignored.
	app.channelMessageFrom(0, 2000, path, "bob: live", true)
	l = app.slots[1].lines[len(app.slots[1].lines)-1]
	if l.msg.Queued || l.msg.Dup != 2 || l.meta() != "2x 2h" {
		t.Fatalf("queue duplicate meta = %q cache=%v dup=%d, want 2x 2h without Q", l.meta(), l.msg.Queued, l.msg.Dup)
	}

	_ = entry
}

// TestCacheMetaDM: same for a DM pulled from the queue.
func TestCacheMetaDM(t *testing.T) {
	app := testApp()
	prefix := [6]byte{3, 3, 3, 3, 3, 3}
	app.contactMessageFrom(prefix, 1000, outPathUnknown, companion.TxtTypePlain, "hi", true)
	var l *line
	for i := 1; i < len(app.slots); i++ {
		if t := app.slots[i].target; t != nil && t.kind == dmKind {
			l = app.slots[i].lines[len(app.slots[i].lines)-1]
		}
	}
	if l == nil || !l.msg.Queued || l.meta() != "Q" {
		t.Fatalf("queued DM meta = %v", l)
	}
}
