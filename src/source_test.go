package main

import (
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSourceLookupReusesAndRegisters(t *testing.T) {
	app := listTestApp()

	visible := app.setSlotSource(1, &target{kind: channelKind, name: "mesh", chIdx: 1})
	if got := app.sourceForChannel(1); got != visible {
		t.Fatal("sourceForChannel did not reuse the visible source")
	}
	if app.sources[channelSourceKey(app.channels[1])] != visible {
		t.Fatal("visible source was not registered")
	}
	if again := app.sourceForChannel(1); again != visible {
		t.Fatal("sourceForChannel returned a different source")
	}

	background := app.sourceForChannel(2)
	if background == nil || background == visible {
		t.Fatal("background channel source was not created")
	}
	if app.sources[channelSourceKey(app.channels[2])] != background {
		t.Fatal("background channel source was not registered")
	}
	if again := app.sourceForChannel(2); again != background {
		t.Fatal("background channel source was recreated")
	}

	c := app.contacts[0]
	contactSrc := app.sourceForContactPrefix(c.prefix6())
	if contactSrc == nil || app.sources[contactSourceKey(c.Pub)] != contactSrc {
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
	if app.findSource(channelSourceKey(app.channels[0])) != src {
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
	if got := app.channelName(7); got != "channel:7" {
		t.Fatalf("unknown channel fallback = %q, want channel:7", got)
	}
	if got := app.sourceForChannel(7).target.name; got != "channel:7" {
		t.Fatalf("unknown channel source name = %q, want channel:7", got)
	}
}

func TestChannelSourceIdentitySurvivesIndexReuse(t *testing.T) {
	app, cmds := scopeTestApp(t)
	pskA := make([]byte, 16)
	pskB := make([]byte, 16)
	for i := range pskA {
		pskA[i] = byte(0x10 + i)
		pskB[i] = byte(0x80 + i)
	}
	app.channels = []chanInfo{{Idx: 0, Name: "#old", PSK: pskA}}
	app.openChannel(0)
	oldSrc := app.slots[1].source
	if oldSrc == nil || oldSrc.target.id != channelSourceKey(app.channels[0]).id {
		t.Fatalf("old channel target = %+v", oldSrc)
	}

	// Reusing the same companion index with a different PSK must not reuse the
	// old source, history or slot binding.
	app.channels = []chanInfo{{Idx: 0, Name: "#new", PSK: pskB}}
	app.channelMessage(0, 1000, 0xFF, "bob: new")
	newSrc := app.sourceForChannel(0)
	if newSrc == oldSrc {
		t.Fatal("channel index reuse reused the old source")
	}
	if newSrc.target.name != "#new" || newSrc.target.id != channelSourceKey(app.channels[0]).id {
		t.Fatalf("new channel target = %+v", newSrc.target)
	}

	// A stale slot for the removed channel must refuse to send by the stale
	// index, not transmit on the newly created channel.
	app.send(1, "stale")
	runUpdates(t, app)
	if got := cmds(); len(got) != 0 {
		t.Fatalf("stale channel send emitted %d commands, want none", len(got))
	}
	lines := oldSrc.texts()
	if len(lines) == 0 || !strings.Contains(lines[len(lines)-1], "channel not configured") {
		t.Fatalf("stale channel send failure = %q", lines)
	}

	// The same PSK moved to another index keeps its source and resolves to the
	// current companion index.
	app.channels = []chanInfo{{Idx: 2, Name: "#old", PSK: pskA}}
	moved := app.sourceForChannel(2)
	if moved != oldSrc {
		t.Fatal("same PSK at a new index did not reuse the source")
	}
	ch, ok := app.channelForTarget(oldSrc.target)
	if !ok || ch.Idx != 2 {
		t.Fatalf("moved channel resolved to %+v, %v; want index 2", ch, ok)
	}
}

func TestContactSourceIdentityUsesFullPubkey(t *testing.T) {
	app := testApp()
	pubA := pub(1)
	pubB := pub(1)
	pubB[31] = 2
	a := contact{Name: "alice", Pub: pubA, Type: advTypeChat}
	b := contact{Name: "bob", Pub: pubB, Type: advTypeChat}
	app.contacts = []contact{a, b}
	srcA := app.sourceForContact(a)
	srcB := app.sourceForContact(b)
	if srcA == srcB {
		t.Fatal("contacts sharing a 6-byte prefix shared one source")
	}
	if srcA.target.id != contactSourceKey(pubA).id || srcB.target.id != contactSourceKey(pubB).id {
		t.Fatalf("contact source ids = %q/%q", srcA.target.id, srcB.target.id)
	}
	if got, ok := app.contactForTarget(srcB.target); !ok || got.Pub != pubB {
		t.Fatalf("contactForTarget = %+v, %v; want full bob", got, ok)
	}
	app.contacts = []contact{b}
	if got, ok := app.contactForTarget(srcA.target); ok {
		t.Fatalf("missing full contact %x resolved through prefix to %+v", pubA[:6], got)
	}
	app.contacts = []contact{a, b}

	// The unknown-prefix source is adopted under the full pubkey.
	prefix := [6]byte{0x77, 0x77, 0x77, 0x77, 0x77, 0x77}
	unknown := app.sourceForContactPrefix(prefix)
	c := contact{Name: "later", Pub: pub(0x77), Type: advTypeChat}
	app.contacts = append(app.contacts, c)
	adopted := app.sourceForContact(c)
	if adopted != unknown {
		t.Fatal("known contact did not adopt its unknown-prefix source")
	}
	if adopted.target.id != contactSourceKey(c.Pub).id {
		t.Fatalf("adopted contact id = %q, want %q", adopted.target.id, contactSourceKey(c.Pub).id)
	}
	if app.findSource(contactSourceKey(c.Pub)) != adopted {
		t.Fatal("adopted source not registered under its full pubkey")
	}
}

func TestAdoptUnknownContactMigratesState(t *testing.T) {
	app, _ := stateApp(t)
	prefix := [6]byte{0x77, 0x77, 0x77, 0x77, 0x77, 0x77}
	unknown := app.sourceForContactPrefix(prefix)
	oldID := unknown.histSource
	app.addMsgSrc(unknown, &message{Timestamp: 100, Sender: "later", Message: "old hello"})
	unknown.hist = []string{"old prompt"}
	oldPrompt := app.dirs.stateFile(app.devKey, "prompt", oldID)
	if err := writeHistory(oldPrompt, unknown.hist); err != nil {
		t.Fatal(err)
	}
	c := contact{Name: "later", Pub: pub(0x77), Type: advTypeChat}
	app.contacts = append(app.contacts, c)
	adopted := app.sourceForContact(c)
	if adopted != unknown {
		t.Fatal("known contact did not adopt its unknown-prefix source")
	}
	newID := contactSourceKey(c.Pub).id
	if adopted.target.id != newID || adopted.histSource != newID {
		t.Fatalf("adopted ids = %q/%q, want %q", adopted.target.id, adopted.histSource, newID)
	}
	if _, err := os.Stat(oldPrompt); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old prompt state still present: %v", err)
	}
	if got, err := readHistoryFile(app.dirs.stateFile(app.devKey, "prompt", newID)); err != nil ||
		len(got) != 1 || got[0] != "old prompt" {
		t.Fatalf("migrated prompt = %q, %v", got, err)
	}
	msgs, err := readMessages(app.dirs.stateFile(app.devKey, "messages", newID))
	if err != nil || len(msgs) != 1 || msgs[0].Message != "old hello" {
		t.Fatalf("migrated messages = %+v, %v", msgs, err)
	}

	next := testApp()
	next.dirs = app.dirs
	next.devKey = app.devKey
	next.contacts = []contact{c}
	reloaded := next.sourceForContact(c)
	if reloaded.histSource != newID || len(reloaded.lines) != 1 ||
		len(reloaded.hist) != 1 || reloaded.hist[0] != "old prompt" {
		t.Fatalf("reloaded known contact = hist=%q lines=%q", reloaded.hist, reloaded.texts())
	}
}

func TestKnownContactMigratesFallbackStateOnFreshLoad(t *testing.T) {
	app, _ := stateApp(t)
	prefix := [6]byte{0x66, 0x66, 0x66, 0x66, 0x66, 0x66}
	unknown := app.sourceForContactPrefix(prefix)
	oldID := unknown.histSource
	app.addMsgSrc(unknown, &message{Timestamp: 100, Sender: "bob", Message: "fallback hello"})
	unknown.hist = []string{"fallback prompt"}
	oldPrompt := app.dirs.stateFile(app.devKey, "prompt", oldID)
	if err := writeHistory(oldPrompt, unknown.hist); err != nil {
		t.Fatal(err)
	}

	c := contact{Name: "bob", Pub: pub(0x66), Type: advTypeChat}
	next := testApp()
	next.dirs = app.dirs
	next.devKey = app.devKey
	next.contacts = []contact{c}
	src := next.sourceForContact(c)
	newID := contactSourceKey(c.Pub).id
	if src.histSource != newID || len(src.lines) != 1 || len(src.hist) != 1 ||
		src.hist[0] != "fallback prompt" {
		t.Fatalf("fresh known contact = histSource=%q hist=%q lines=%q", src.histSource, src.hist, src.texts())
	}
	if _, err := os.Stat(oldPrompt); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("fallback prompt state still present: %v", err)
	}
}

func TestKnownContactMergesFallbackAndKnownState(t *testing.T) {
	app, _ := stateApp(t)
	c := contact{Name: "bob", Pub: pub(0x66), Type: advTypeChat}
	newID := contactSourceKey(c.Pub).id
	oldID := unknownContactSourceKey(c.prefix6()).id
	if err := writeHistory(app.dirs.stateFile(app.devKey, "prompt", newID), []string{"known prompt"}); err != nil {
		t.Fatal(err)
	}
	if err := writeHistory(app.dirs.stateFile(app.devKey, "prompt", oldID), []string{"fallback prompt"}); err != nil {
		t.Fatal(err)
	}
	if err := writeMessages(app.dirs.stateFile(app.devKey, "messages", newID), []*message{
		{Timestamp: 2000, Sender: "bob", Message: "known old"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := writeMessages(app.dirs.stateFile(app.devKey, "messages", oldID), []*message{
		{Timestamp: 1000, Sender: "bob", Message: "fallback old"},
	}); err != nil {
		t.Fatal(err)
	}

	next := testApp()
	next.dirs = app.dirs
	next.devKey = app.devKey
	next.contacts = []contact{c}
	src := next.sourceForContact(c)
	if src.histSource != newID || len(src.lines) != 2 || len(src.hist) != 2 {
		t.Fatalf("merged source = histSource=%q hist=%q lines=%q", src.histSource, src.hist, src.texts())
	}
	if src.lines[0].msg.Timestamp != 1000 || src.lines[1].msg.Timestamp != 2000 {
		t.Fatalf("merged line order = %q", src.texts())
	}
	if _, err := os.Stat(app.dirs.stateFile(app.devKey, "prompt", oldID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("fallback prompt state still present: %v", err)
	}
}

func TestKnownChannelMigratesFallbackStateOnFreshLoad(t *testing.T) {
	app, _ := stateApp(t)
	unknown := app.sourceForChannel(7)
	oldID := unknown.histSource
	app.addMsgSrc(unknown, &message{Timestamp: 100, Sender: "bob", Message: "channel fallback"})
	oldMessages := app.dirs.stateFile(app.devKey, "messages", oldID)
	if _, err := os.Stat(oldMessages); err != nil {
		t.Fatal(err)
	}

	psk := make([]byte, 16)
	for i := range psk {
		psk[i] = byte(0x20 + i)
	}
	ch := chanInfo{Idx: 7, Name: "#test", PSK: psk}
	next := testApp()
	next.dirs = app.dirs
	next.devKey = app.devKey
	next.channels = []chanInfo{ch}
	src := next.sourceForChannel(7)
	newID := channelSourceKey(ch).id
	if src.histSource != newID || len(src.lines) != 1 || src.lines[0].msg.Message != "channel fallback" {
		t.Fatalf("fresh known channel = histSource=%q lines=%q", src.histSource, src.texts())
	}
	if _, err := os.Stat(oldMessages); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("fallback channel state still present: %v", err)
	}
}

func TestFallbackTargetSlotKey(t *testing.T) {
	app := testApp()
	c := contact{Name: "bob", Pub: pub(2)}
	app.contacts = []contact{c}
	prefix := c.prefix6()
	app.slots[1].target = &target{
		kind: contactKind, name: "020202020202",
		id: unknownContactID(prefix), prefix: prefix,
	}
	app.command("l")
	lines := app.slots[0].lines
	l := lines[len(lines)-1]
	if got := l.meta(); got != "FLOOD 1" {
		t.Fatalf("listing meta = %q, want FLOOD 1", got)
	}
}

func TestUnknownContactPromptShowsFlood(t *testing.T) {
	app := testApp()
	prefix := [6]byte{2, 2, 2, 2, 2, 2}
	unknown := newContactTarget(prefix, "020202020202", unknownContactID(prefix))
	unknownSlot := newSlot()
	unknownSlot.target = unknown
	if got := app.promptInfo(unknownSlot); got != "FLOOD" {
		t.Fatalf("unknown contact prompt info = %q, want FLOOD", got)
	}
}

func TestKnownContactMigrationMergesMetadataAndDedupes(t *testing.T) {
	app, _ := stateApp(t)
	c := contact{Name: "bob", Pub: pub(0x66), Type: advTypeChat}
	newID := contactSourceKey(c.Pub).id
	oldID := unknownContactSourceKey(c.prefix6()).id
	newPath := app.dirs.stateFile(app.devKey, "messages", newID)
	oldPath := app.dirs.stateFile(app.devKey, "messages", oldID)
	if err := writeMessages(newPath, []*message{
		{Timestamp: 1000, Sender: "bob", Message: "same", Own: true, Scope: "#x",
			Confirm: []string{"obs"}, Obs: 1},
		{Timestamp: 1000, Sender: "alice", Message: "other"},
		{Timestamp: 2000, Sender: "bob", Message: "later"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := writeMessages(oldPath, []*message{
		{Timestamp: 1000, Sender: "bob", Message: "same", Ack: true,
			Confirm: []string{"reps"}, Dup: []uint32{900}, Reps: 2, Obs: 3},
		{Timestamp: 1000, Sender: "alice", Message: "other"},
		{Timestamp: 2000, Sender: "bob", Message: "later"},
	}); err != nil {
		t.Fatal(err)
	}

	next := testApp()
	next.dirs = app.dirs
	next.devKey = app.devKey
	next.contacts = []contact{c}
	src := next.sourceForContact(c)
	if len(src.lines) != 3 {
		t.Fatalf("merged lines = %d, want 3: %q", len(src.lines), src.texts())
	}
	m := src.lines[0].msg
	if !m.Own || !m.Ack || m.Obs != 3 || m.Reps != 2 || m.Scope != "#x" ||
		strings.Join(m.Confirm, ",") != "obs,reps" ||
		len(m.Dup) != 1 || m.Dup[0] != 900 {
		t.Fatalf("merged metadata = %+v", m)
	}
	if src.lines[1].msg.Message != "other" || src.lines[2].msg.Message != "later" {
		t.Fatalf("merged order = %q", src.texts())
	}
}

func TestCorruptFallbackStateQuarantinedDuringMigration(t *testing.T) {
	app, _ := stateApp(t)
	c := contact{Name: "bob", Pub: pub(0x77), Type: advTypeChat}
	newID := contactSourceKey(c.Pub).id
	oldID := unknownContactSourceKey(c.prefix6()).id
	newPath := app.dirs.stateFile(app.devKey, "messages", newID)
	oldPath := app.dirs.stateFile(app.devKey, "messages", oldID)
	if err := writeMessages(newPath, []*message{
		{Timestamp: 2000, Sender: "bob", Message: "known"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(oldPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(oldPath, []byte(`[{"timestamp":"bad"}]`), 0o600); err != nil {
		t.Fatal(err)
	}

	next := testApp()
	next.dirs = app.dirs
	next.devKey = app.devKey
	next.contacts = []contact{c}
	src := next.sourceForContact(c)
	if len(src.lines) != 1 || src.lines[0].msg.Message != "known" {
		t.Fatalf("migrated lines = %q", src.texts())
	}
	if _, err := os.Stat(oldPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("corrupt fallback state still present: %v", err)
	}
	base := filepath.Base(oldPath)
	entries, err := os.ReadDir(filepath.Dir(oldPath))
	if err != nil {
		t.Fatal(err)
	}
	backup := false
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), base+".") {
			backup = true
		}
	}
	if !backup {
		t.Fatal("corrupt fallback state was not quarantined")
	}
	if !strings.Contains(strings.Join(next.slots[0].texts(), "|"), "WARN state corrupted state file") {
		t.Fatalf("control slot = %q, want corruption warning", next.slots[0].texts())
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
