package main

import "testing"

func TestSourceLookupReusesAndRegisters(t *testing.T) {
	app := listTestApp()

	visible := app.setSlotSource(1, &target{kind: channelKind, name: "mesh", chIdx: 1})
	if got := app.sourceForChannel(1); got != visible {
		t.Fatal("sourceForChannel did not reuse the visible source")
	}
	if app.sources[channelSourceKey(1)] != visible {
		t.Fatal("visible source was not registered")
	}
	if again := app.sourceForChannel(1); again != visible {
		t.Fatal("sourceForChannel returned a different source")
	}

	background := app.sourceForChannel(2)
	if background == nil || background == visible {
		t.Fatal("background channel source was not created")
	}
	if app.sources[channelSourceKey(2)] != background {
		t.Fatal("background channel source was not registered")
	}
	if again := app.sourceForChannel(2); again != background {
		t.Fatal("background channel source was recreated")
	}

	c := app.contacts[0]
	dm := app.sourceForDM(c.prefix6())
	if dm == nil || app.sources[dmSourceKey(c.prefix6())] != dm {
		t.Fatal("DM source was not created and registered")
	}
	if again := app.sourceForDM(c.prefix6()); again != dm {
		t.Fatal("DM source was recreated")
	}
	if again := app.sourceForContact(c); again != dm {
		t.Fatal("sourceForContact returned a different DM source")
	}
}

func TestClosedNonManualSourceRebindsAndPreservesTranscript(t *testing.T) {
	app := testApp()
	app.channels = []chanInfo{{Idx: 0, Name: "Public"}}
	app.openChannel(0)
	src := app.slots[1].source
	app.addMsg(1, &message{Timestamp: 1000, Sender: "bob", Message: "one"})
	app.closeSlot(1)
	if app.findSource(channelSourceKey(0)) != src {
		t.Fatal("closed source was not kept in the registry")
	}
	if len(src.lines) != 1 {
		t.Fatalf("closed source lines = %d, want 1", len(src.lines))
	}

	app.channelMessage(0, 2000, 2, "bob: two")
	if app.slots[1].source != src {
		t.Fatal("incoming traffic did not rebind the existing source")
	}
	if len(src.lines) != 2 {
		t.Fatalf("source lines = %d, want 2", len(src.lines))
	}
	if app.slots[1].lines[0].msg.Message != "one" || app.slots[1].lines[1].msg.Message != "two" {
		t.Fatalf("transcript = %q", app.slots[1].texts())
	}
}

func TestFullSlotBackgroundSourceBindsWhenSlotFrees(t *testing.T) {
	app := listTestApp()
	for i := 1; i < len(app.slots); i++ {
		app.slots[i].target = &target{kind: dmKind, name: "dummy", prefix: [6]byte{byte(i)}}
	}
	app.channelMessage(0, 1000, 2, "bob: one")
	src := app.findSource(channelSourceKey(0))
	if src == nil || len(src.lines) != 1 {
		t.Fatal("full slot table dropped the background message")
	}
	if findSlot(app, channelKind, 0) >= 0 {
		t.Fatal("background source unexpectedly claimed a visible slot")
	}

	app.slots[1] = newSlot()
	app.channelMessage(0, 2000, 2, "bob: two")
	if app.slots[1].source != src {
		t.Fatal("new traffic did not bind the background source after a slot freed")
	}
	if len(src.lines) != 2 {
		t.Fatalf("source lines = %d, want 2", len(src.lines))
	}
}

func TestManualBackgroundSourceOpensInPlace(t *testing.T) {
	app := listTestApp()
	app.scopes = &scopeConfig{manual: []string{"mesh"}}
	app.applyManual()
	app.channelMessage(1, 1000, 2, "dave: hi")
	src := app.findSource(channelSourceKey(1))
	if src == nil || len(src.lines) != 1 {
		t.Fatal("manual message was not stored in a background source")
	}
	if findSlot(app, channelKind, 1) >= 0 {
		t.Fatal("manual source auto-bound to a visible slot")
	}
	app.openChannel(1)
	if app.slots[app.cur].source != src {
		t.Fatal("explicit open created a different source")
	}
	if app.sources[channelSourceKey(1)] != src {
		t.Fatal("source registry changed on open")
	}
	if len(app.slots[app.cur].lines) != 1 {
		t.Fatalf("buffered transcript lost: %q", app.slots[app.cur].texts())
	}
}
