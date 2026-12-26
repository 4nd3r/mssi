package main

import (
	"encoding/hex"
	"testing"
)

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
	contactSrc := app.sourceForContactPrefix(c.prefix6())
	if contactSrc == nil || app.sources[contactSourceKey(c.prefix6())] != contactSrc {
		t.Fatal("contact source was not created and registered")
	}
	if again := app.sourceForContactPrefix(c.prefix6()); again != contactSrc {
		t.Fatal("contact source was recreated")
	}
	if again := app.sourceForContact(c); again != contactSrc {
		t.Fatal("sourceForContact returned a different contact source")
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

func TestFallbackDisplayNames(t *testing.T) {
	app := testApp()
	psk := make([]byte, 16)
	for i := range psk {
		psk[i] = byte(i + 1)
	}
	app.channels = []chanInfo{{Idx: 0, PSK: psk}}
	ch := app.channels[0]
	wantCh := channelID(ch)
	if got := ch.displayName(); got != wantCh {
		t.Fatalf("channel displayName = %q, want %q", got, wantCh)
	}
	if got := app.channelName(0); got != wantCh {
		t.Fatalf("channelName = %q, want %q", got, wantCh)
	}
	if got := app.sourceForChannel(0).target.name; got != wantCh {
		t.Fatalf("channel target name = %q, want %q", got, wantCh)
	}

	app.contacts = []contact{{Pub: pub(7), Type: advTypeChat}}
	c := app.contacts[0]
	wantC := c.prefixHex()
	if got := c.displayName(); got != wantC {
		t.Fatalf("contact displayName = %q, want %q", got, wantC)
	}
	if got := app.contactName(c.prefix6()); got != wantC {
		t.Fatalf("contactName = %q, want %q", got, wantC)
	}
	if got := app.sourceForContact(c).target.name; got != wantC {
		t.Fatalf("contact target name = %q, want %q", got, wantC)
	}
}

func TestUnknownSourceHistoryPersists(t *testing.T) {
	app, _ := stateApp(t)
	prefix := [6]byte{0xde, 0xad, 0xbe, 0xef, 0x01, 0x02}
	contactSrc := app.sourceForContactPrefix(prefix)
	wantHist := "contact:" + hex.EncodeToString(prefix[:])
	if contactSrc.histSource != wantHist {
		t.Fatalf("unknown contact histSource = %q, want %q", contactSrc.histSource, wantHist)
	}
	app.addMsgSrc(contactSrc, &message{Timestamp: 100, Sender: "unknown", Message: "hello"})

	ch := app.sourceForChannel(7)
	if ch.histSource != "channel:7" {
		t.Fatalf("unknown channel histSource = %q, want channel:7", ch.histSource)
	}
	app.addMsgSrc(ch, &message{Timestamp: 200, Sender: "bob", Message: "chan hello"})

	next := testApp()
	next.dirs = app.dirs
	next.devKey = app.devKey
	gotContact := next.sourceForContactPrefix(prefix)
	if len(gotContact.lines) != 1 || gotContact.lines[0].msg.Message != "hello" {
		t.Fatalf("reloaded unknown contact lines = %q", gotContact.texts())
	}
	gotCh := next.sourceForChannel(7)
	if len(gotCh.lines) != 1 || gotCh.lines[0].msg.Message != "chan hello" {
		t.Fatalf("reloaded unknown channel lines = %q", gotCh.texts())
	}
}
