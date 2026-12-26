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
	if !l.msg.Queue || l.meta() != "Q" {
		t.Fatalf("cached meta = %q cache=%v, want Q", l.meta(), l.msg.Queue)
	}

	app.channelMessageFrom(0, 2000, path, "bob: live", false)
	l = app.slots[1].lines[len(app.slots[1].lines)-1]
	if l.msg.Queue || l.meta() != "" {
		t.Fatalf("live meta = %q cache=%v, want nothing", l.meta(), l.msg.Queue)
	}

	// A live line that later also comes out of the queue with the same timestamp
	// is the same occurrence: Q and dup are not added.
	app.channelMessageFrom(0, 2000, path, "bob: live", true)
	l = app.slots[1].lines[len(app.slots[1].lines)-1]
	if l.msg.Queue || len(l.msg.Dup) != 0 || l.meta() != "" {
		t.Fatalf("queue duplicate meta = %q cache=%v dup=%v, want no Q or dup", l.meta(), l.msg.Queue, l.msg.Dup)
	}

	_ = entry
}

// TestCacheMetaContact: same for a contact pulled from the queue.
func TestCacheMetaContact(t *testing.T) {
	app := testApp()
	prefix := [6]byte{3, 3, 3, 3, 3, 3}
	app.contactMessageFrom(prefix, 1000, outPathUnknown, companion.TxtTypePlain, "hi", true)
	var l *line
	for i := 1; i < len(app.slots); i++ {
		if t := app.slots[i].target; t != nil && t.kind == contactKind {
			l = app.slots[i].lines[len(app.slots[i].lines)-1]
		}
	}
	if l == nil || !l.msg.Queue || l.meta() != "Q" {
		t.Fatalf("queued contact meta = %v", l)
	}
}
