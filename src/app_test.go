package main

import (
	"strings"
	"testing"
	"time"

	"github.com/OwlShack/meshcore-go"
	"github.com/OwlShack/meshcore-go/companion"
	"github.com/gdamore/tcell/v2"
)

func TestSlotKeys(t *testing.T) {
	if slotKey(0) != "`" || slotKey(1) != "1" || slotKey(10) != "0" || slotKey(11) != "Q" || slotKey(20) != "P" {
		t.Fatalf("unexpected key order: %q", slotKeys)
	}
	// Letter slots are displayed uppercase but selected by the letter key in
	// either case.
	app := testApp()
	app.slots[11].target = &target{kind: "contact", name: "bob"}
	app.handleKey(tcell.NewEventKey(tcell.KeyRune, 'Q', tcell.ModAlt))
	if app.cur != 11 {
		t.Fatal("alt+shift+Q must select the Q slot")
	}
	app.cur = 0
	app.handleKey(tcell.NewEventKey(tcell.KeyRune, 'q', tcell.ModAlt))
	if app.cur != 11 {
		t.Fatal("alt+q must select the Q slot")
	}
}

func TestActivityFlag(t *testing.T) {
	app := &App{slots: make([]*slot, len(slotKeys)), updates: newUpdateQueue(), stop: make(chan struct{})}
	for i := range app.slots {
		app.slots[i] = newSlot()
	}
	app.addLine(1, "x")
	if !app.slots[1].activity {
		t.Fatal("message into a non-current slot must set activity")
	}
	app.cur = 1
	app.addLine(2, "y")
	if !app.slots[2].activity {
		t.Fatal("activity expected on slot 3")
	}
	if app.slots[1].activity != true {
		t.Fatal("activity is cleared by switchSlot, not by addLine")
	}
}

func TestStepSlotSkipsEmpty(t *testing.T) {
	app := testApp()
	app.slots[1].target = &target{kind: "channel", name: "two"}
	app.slots[3].target = &target{kind: "channel", name: "four"}

	app.cur = 1
	app.stepSlot(1)
	if app.cur != 3 {
		t.Fatalf("next slot should skip empty slot 3, landed on %d", app.cur+1)
	}
	app.stepSlot(-1)
	if app.cur != 1 {
		t.Fatalf("previous slot should skip empty slot 3, landed on %d", app.cur+1)
	}
	app.stepSlot(-1)
	if app.cur != 0 {
		t.Fatalf("previous slot from slot 2 should reach the control slot, landed on %d", app.cur+1)
	}
}

// texts returns the text of a slot's lines, for assertions.
func (s *slot) texts() []string {
	if s == nil || s.source == nil {
		return nil
	}
	return s.source.texts()
}

func (s *source) texts() []string {
	out := make([]string, len(s.lines))
	for i, l := range s.lines {
		out[i] = l.text
	}
	return out
}

func testApp() *App {
	app := &App{slots: make([]*slot, len(slotKeys)), updates: newUpdateQueue(), stop: make(chan struct{})}
	for i := range app.slots {
		app.slots[i] = newSlot()
	}
	app.slots[0].target = &target{kind: "status"}
	return app
}

func pub(v byte) [32]byte {
	var p [32]byte
	for i := range p {
		p[i] = v
	}
	return p
}

func TestListCommand(t *testing.T) {
	app := testApp()
	app.contacts = []contact{
		{Name: "bob", Pub: pub(2), Flags: 1},
		{Name: "zoe", Pub: pub(3)},
		{Name: "alice", Pub: pub(1)},
		{Name: "amy", Pub: pub(4), Flags: 1},
	}
	app.command("l")

	want := []string{
		"> l",
		"? 010101010101 alice",
		"? 040404040404 amy",
		"? 020202020202 bob",
		"? 030303030303 zoe",
	}
	got := app.slots[0].texts()
	if len(got) != len(want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("line %d: got %q, want %q", i, got[i], want[i])
		}
	}
}

// f and c were removed: they are rejected like any unknown command.
func TestRemovedListCommands(t *testing.T) {
	app := testApp()
	app.contacts = []contact{{Name: "bob", Pub: pub(2), Flags: 1}}
	app.command("f")
	app.command("c")
	got := app.slots[0].texts()
	want := []string{"> f", "WARN ui unknown command: f", "> c", "WARN ui unknown command: c"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestListCommandNoFavourites(t *testing.T) {
	app := testApp()
	app.contacts = []contact{
		{Name: "bob", Pub: pub(2)},
		{Name: "alice", Pub: pub(1)},
	}
	app.command("l")

	want := []string{"> l", "? 010101010101 alice", "? 020202020202 bob"}
	got := app.slots[0].texts()
	if len(got) != len(want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("line %d: got %q, want %q", i, got[i], want[i])
		}
	}
}

func TestListCommandOnlyFavourites(t *testing.T) {
	app := testApp()
	app.contacts = []contact{
		{Name: "bob", Pub: pub(2), Flags: 1},
		{Name: "alice", Pub: pub(1), Flags: 1},
	}
	app.command("l")

	want := []string{"> l", "? 010101010101 alice", "? 020202020202 bob"}
	got := app.slots[0].texts()
	if len(got) != len(want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("line %d: got %q, want %q", i, got[i], want[i])
		}
	}
}

func TestListDedupes(t *testing.T) {
	app := testApp()
	app.contacts = []contact{
		{Name: "alice", Pub: pub(1)},
		{Name: "alice", Pub: pub(1)},
		{Name: "alice", Pub: pub(1)},
		{Name: "bob", Pub: pub(2)},
		{Name: "bob", Pub: pub(2)},
	}
	app.command("l")

	want := []string{"> l", "? 010101010101 alice", "? 020202020202 bob"}
	got := app.slots[0].texts()
	if len(got) != len(want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("line %d: got %q, want %q", i, got[i], want[i])
		}
	}
}

func TestCtrlDClosesSlot(t *testing.T) {
	app := testApp()
	app.slots[2].target = &target{kind: "contact", name: "bob"}
	app.slots[2].lines = []*line{{text: "hi"}}
	app.slots[2].activity = true
	app.cur = 2

	app.handleKey(tcell.NewEventKey(tcell.KeyCtrlD, 0, tcell.ModNone))

	if app.slots[2].target != nil || len(app.slots[2].lines) != 0 || app.slots[2].activity {
		t.Fatal("slot was not cleared")
	}
	if app.cur != 0 {
		t.Fatalf("should fall back to the control slot, cur=%d", app.cur+1)
	}

	// channel slots are closable too
	app.slots[1].target = &target{kind: "channel", name: "Public", chIdx: 0}
	app.slots[1].lines = []*line{{text: "hi"}}
	app.cur = 1
	app.handleKey(tcell.NewEventKey(tcell.KeyCtrlD, 0, tcell.ModNone))
	if app.slots[1].target != nil || len(app.slots[1].lines) != 0 {
		t.Fatal("channel slot was not closed")
	}
	if app.cur != 0 {
		t.Fatalf("should fall back to the control slot, cur=%d", app.cur+1)
	}

	// the control slot itself cannot be closed
	app.cur = 0
	app.handleKey(tcell.NewEventKey(tcell.KeyCtrlD, 0, tcell.ModNone))
	if app.slots[0].target == nil {
		t.Fatal("control slot was closed")
	}
}

func TestOpenShortPrefix(t *testing.T) {
	app := testApp()
	app.contacts = []contact{
		{Name: "alice", Pub: pub(1)},
		{Name: "bob", Pub: pub(2)},
	}

	app.command("o 01")
	found := false
	for i := 1; i < len(app.slots); i++ {
		if tg := app.slots[i].target; tg != nil && tg.kind == "contact" {
			if tg.name != "alice" {
				t.Fatalf("opened %q, want alice", tg.name)
			}
			if app.cur != i {
				t.Fatalf("focus should follow the opened contact: cur=%d, slot=%d", app.cur+1, i+1)
			}
			found = true
		}
	}
	if !found {
		t.Fatal("short prefix did not open alice")
	}

	// reopening the same contact focuses the existing slot instead of adding one
	app.cur = 0
	app.command("o 01")
	if app.cur != 1 {
		t.Fatalf("reopen did not focus the existing slot, cur=%d", app.cur+1)
	}
	n := 0
	for i := 1; i < len(app.slots); i++ {
		if app.slots[i].target != nil && app.slots[i].target.kind == "contact" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("reopen duplicated the contact: %d contact slots", n)
	}
}

func TestOpenAmbiguousPrefixPrintsList(t *testing.T) {
	app := testApp()
	app.contacts = []contact{
		{Name: "alice", Pub: pub(1)},
		{Name: "bob", Pub: pub(2)},
	}

	app.command("o 0")
	for i := 1; i < len(app.slots); i++ {
		if app.slots[i].target != nil {
			t.Fatalf("ambiguous prefix must not open anything, slot %d has %q", i+1, app.slots[i].target.name)
		}
	}
	got := app.slots[0].texts()
	want := []string{"> o 0", "? 010101010101 alice", "? 020202020202 bob"}
	if len(got) != len(want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("line %d: got %q, want %q", i, got[i], want[i])
		}
	}
}

func TestPromptTypeLetters(t *testing.T) {
	app := testApp()
	app.slots[1].target = &target{kind: channelKind, name: "#test"}
	app.cur = 1
	if got := app.prompt(); got != "1 C #test> " {
		t.Fatalf("channel prompt = %q", got)
	}

	app.contacts = []contact{
		{Name: "user", Pub: pub(1), Type: advTypeChat},
		{Name: "rep", Pub: pub(2), Type: advTypeRepeater},
		{Name: "room", Pub: pub(3), Type: advTypeRoom},
		{Name: "sens", Pub: pub(4), Type: advTypeSensor},
	}
	for _, tc := range []struct {
		c      contact
		letter string
	}{
		{app.contacts[0], "U"},
		{app.contacts[1], "R"},
		{app.contacts[2], "M"},
		{app.contacts[3], "S"},
	} {
		app.slots[1].target = &target{kind: contactKind, name: tc.c.Name, prefix: tc.c.prefix6()}
		if got, want := app.prompt(), "1 "+tc.letter+" "+tc.c.Name+"> "; got != want {
			t.Errorf("%s prompt = %q, want %q", tc.c.Name, got, want)
		}
	}

	app.slots[1].target = &target{kind: contactKind, name: "ghost", prefix: [6]byte{9, 9, 9, 9, 9, 9}}
	if got := app.prompt(); got != "1 ? ghost> " {
		t.Fatalf("unknown contact prompt = %q", got)
	}
}

func TestPrompt(t *testing.T) {
	app := testApp()
	if got := app.prompt(); got != "> " {
		t.Fatalf("control prompt = %q, want %q", got, "> ")
	}

	app.slots[2].target = &target{kind: "channel", name: "mesh"}
	app.cur = 2
	if got := app.prompt(); got != "2 C mesh> " {
		t.Fatalf("channel prompt = %q", got)
	}

	app.slots[3].target = &target{kind: "contact", name: "bob", prefix: [6]byte{0x02, 0x02, 0x02, 0x02, 0x02, 0x02}}
	app.cur = 3
	if got := app.prompt(); got != "3 ? bob> " {
		t.Fatalf("contact prompt = %q", got)
	}
}

func TestListContactsColumns(t *testing.T) {
	app := testApp()
	app.contacts = []contact{
		{Name: "ES5TV-R1", Pub: pub(0x52), Type: 2, OutPathLen: meshcore.MakePathLen(3, 3),
			OutPath:      []byte{0x72, 0xbb, 0xa4, 0x63, 0xae, 0x1c, 0x25, 0xa6, 0xb4},
			OutPathKnown: true},
		{Name: "bob", Pub: pub(2), Type: 1}, // path unknown: no marker
		{Name: "chat", Pub: pub(3), Type: 1, OutPathLen: meshcore.MakePathLen(1, 2),
			OutPath: []byte{0xaa, 0xbb}, OutPathKnown: true},
		{Name: "near", Pub: pub(6), Type: 1, OutPathLen: meshcore.MakePathLen(1, 0), OutPathKnown: true},
		{Name: "room", Pub: pub(4), Type: 3},
		{Name: "sens", Pub: pub(5), Type: 4},
	}
	app.command("l")

	want := []string{
		"> l",
		"U 020202020202 bob",
		"U 030303030303 chat",
		"R 525252525252 ES5TV-R1",
		"U 060606060606 near",
		"M 040404040404 room",
		"S 050505050505 sens",
	}
	wantMeta := []string{"", "FLOOD", "AA,BB", "72BBA4,63AE1C,25A6B4", "0HOP", "FLOOD", "FLOOD"}
	got := app.slots[0].texts()
	if len(got) != len(want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("line %d: got %q, want %q", i, got[i], want[i])
		}
		if m := app.slots[0].lines[i].meta(); m != wantMeta[i] {
			t.Fatalf("line %d meta: got %q, want %q", i, m, wantMeta[i])
		}
	}
}

func TestListSortIgnoresLeadingSymbols(t *testing.T) {
	app := testApp()
	app.contacts = []contact{
		{Name: "🦫Bebra kurvis", Pub: pub(1)},
		{Name: "🪐k/observer", Pub: pub(2)},
		{Name: "alpha", Pub: pub(3)},
		{Name: "zed", Pub: pub(4)},
	}
	app.command("l")

	want := []string{
		"> l",
		"? 030303030303 alpha",
		"? 010101010101 🦫Bebra kurvis",
		"? 020202020202 🪐k/observer",
		"? 040404040404 zed",
	}
	got := app.slots[0].texts()
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("sorted list = %q, want %q", got, want)
	}
}

func TestListContactsNameCap(t *testing.T) {
	app := testApp()
	long := "abcdefghijklmnopqrstuvwxyz0123" // 30 characters
	app.contacts = []contact{
		{Name: long, Pub: pub(1)},
		{Name: "bob", Pub: pub(2)},
	}
	app.command("l")

	want := []string{
		"> l",
		"? 010101010101 " + long[:maxContactName-1] + "…",
		"? 020202020202 bob",
	}
	got := app.slots[0].texts()
	if len(got) != len(want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("line %d: got %q, want %q", i, got[i], want[i])
		}
	}
}

func TestPubkeyPrefixUppercase(t *testing.T) {
	app := testApp()
	app.contacts = []contact{{Name: "carol", Pub: pub(0xab)}}

	app.command("l")
	got := app.slots[0].texts()
	if len(got) != 2 || got[1] != "? ABABABABABAB carol" {
		t.Fatalf("listing = %q, want ABABABABABAB carol", got)
	}

	// Matching stays case-insensitive in both directions.
	for _, query := range []string{"abab", "ABAB", "AbAb"} {
		app.cur = 0
		app.command("o " + query)
		if app.cur == 0 || app.slots[app.cur].target == nil {
			t.Fatalf("query %q did not open carol", query)
		}
		if title := app.slots[app.cur].title(); title != "carol" {
			t.Fatalf("title = %q, want uppercase prefix", title)
		}
	}
}

func TestMQTTBackoff(t *testing.T) {
	want := []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second, 5 * time.Minute, 5 * time.Minute}
	for i, d := range want {
		if got := mqttBackoff(i + 1); got != d {
			t.Errorf("attempt %d = %v, want %v", i+1, got, d)
		}
	}
}

// Writing to the control slot while another slot is focused flags activity,
// shown as "~" in the prompt.
func TestControlActivity(t *testing.T) {
	app := testApp()
	app.slots[1].target = &target{kind: "channel", name: "mesh"}
	app.cur = 1

	app.logInfo("mqtt", "something")
	if !app.slots[0].activity {
		t.Fatal("a log line must flag the control slot")
	}
	app.slots[0].activity = false
	app.logInfo("test", "output") // any control output counts (but cur is 1)
	if !app.slots[0].activity {
		t.Fatal("command output must flag the control slot")
	}

	app.switchSlot(0)
	if app.slots[0].activity {
		t.Fatal("focusing the control slot clears its activity")
	}
	app.control("while focused")
	if app.slots[0].activity {
		t.Fatal("writing while focused must not flag activity")
	}
}

func TestControlActivityPrompt(t *testing.T) {
	scr := tcell.NewSimulationScreen("UTF-8")
	scr.Init()
	scr.SetSize(30, 3)
	app := testApp()
	app.scr = scr
	app.slots[1].target = &target{kind: "channel", name: "mesh"}
	app.slots[2].target = &target{kind: "channel", name: "other"}
	app.slots[0].activity = true
	app.slots[2].activity = true
	app.cur = 1
	app.render()

	bar := rows(scr)[2]
	if !strings.HasSuffix(bar, "~,2") {
		t.Fatalf("bar = %q, want activity ~,2", bar)
	}
}

func TestListSlotsCommand(t *testing.T) {
	app := testApp()
	app.scopes = &scopeConfig{byChan: map[string]string{"Public": "", "KVLT": "#tartu"}}
	app.defScope = "#ee"
	app.channels = []chanInfo{{Idx: 0, Name: "Public"}, {Idx: 1, Name: "mesh"}, {Idx: 2, Name: "KVLT"}}
	app.slots[1].target = &target{kind: "channel", name: "Public", chIdx: 0} // unscoped
	app.slots[2].target = &target{kind: "channel", name: "mesh", chIdx: 1}   // device default
	app.contacts = []contact{{Name: "bob", Pub: pub(2)}, {Name: "carol", Pub: pub(3)}}
	app.slots[4].target = &target{kind: "contact", name: "bob", prefix: [6]byte{2, 2, 2, 2, 2, 2}}
	app.slots[5].target = &target{kind: "channel", name: "KVLT", chIdx: 2} // ctrl+s override
	app.slots[5].scope = "#tallinn"
	app.slots[5].scopeSet = true
	app.slots[11].target = &target{kind: "contact", name: "carol", prefix: [6]byte{3, 3, 3, 3, 3, 3}}

	id := channelID(app.channels[0])
	app.command("o")
	got := app.slots[0].texts()
	want := []string{
		"> o",
		"C " + id + " Public",
		"C " + id + " mesh",
		"? 020202020202 bob",
		"C " + id + " KVLT",
		"? 030303030303 carol",
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("slots = %q, want %q", got, want)
	}
	// The slot key is the rightmost meta field, ordered by slot key.
	wantMeta := []string{"", "1", "2", "FLOOD 4", "5", "FLOOD Q"}
	for i := range got {
		if m := app.slots[0].lines[i].meta(); m != wantMeta[i] {
			t.Fatalf("o line %d meta = %q, want %q", i, m, wantMeta[i])
		}
	}

	// l includes the same rows in name order, with slot keys for open entries.
	app.command("l")
	lines := app.slots[0].lines
	got = app.slots[0].texts()
	lWant := []string{
		"? 020202020202 bob",
		"? 030303030303 carol",
		"C " + id + " KVLT",
		"C " + id + " mesh",
		"C " + id + " Public",
	}
	tail := got[len(got)-len(lWant):]
	if strings.Join(tail, "|") != strings.Join(lWant, "|") {
		t.Fatalf("l rows = %q, want %q", tail, lWant)
	}
	lMeta := []string{"FLOOD 4", "FLOOD Q", "5", "2", "1"}
	tailLines := lines[len(lines)-len(lWant):]
	for i := range tailLines {
		if m := tailLines[i].meta(); m != lMeta[i] {
			t.Fatalf("l line %d meta = %q, want %q", i, m, lMeta[i])
		}
	}

}

func TestListMetaOrder(t *testing.T) {
	app := testApp()
	app.contacts = []contact{{Name: "bob", Pub: pub(2), Flags: 1}}
	app.scopes = &scopeConfig{manual: []string{"020202020202"}}
	app.applyManual()
	app.slots[11].target = &target{kind: "contact", name: "bob", prefix: [6]byte{2, 2, 2, 2, 2, 2}}
	app.command("l")
	lines := app.slots[0].lines
	l := lines[len(lines)-1]
	if got := l.meta(); got != "MANUAL FLOOD F Q" {
		t.Fatalf("meta = %q, want MANUAL FLOOD F Q", got)
	}
	if len(l.listBright) != 2 || l.listBright[0] != [2]int{13, 14} || l.listBright[1] != [2]int{15, 16} {
		t.Fatalf("bright ranges = %v, want F and Q", l.listBright)
	}
}

func TestListSlotsKeyboardOrder(t *testing.T) {
	app := testApp()
	app.contacts = []contact{
		{Name: "a", Pub: pub(1)},
		{Name: "b", Pub: pub(2)},
		{Name: "c", Pub: pub(3)},
		{Name: "d", Pub: pub(4)},
		{Name: "e", Pub: pub(5)},
	}
	keys := []int{22, 13, 11, 10, 1} // S E Q 0 1
	for i, slot := range keys {
		app.slots[slot].target = &target{kind: "contact", name: app.contacts[i].Name, prefix: [6]byte{byte(i + 1), byte(i + 1), byte(i + 1), byte(i + 1), byte(i + 1), byte(i + 1)}}
	}
	app.command("o")
	got := app.slots[0].texts()[1:]
	wantNames := []string{"e", "d", "c", "b", "a"} // keys 1, 0, Q, E, S
	for i, want := range wantNames {
		if !strings.HasSuffix(got[i], " "+want) {
			t.Fatalf("row %d = %q, want name %q; all rows: %q", i, got[i], want, got)
		}
	}
}

// A contact send retry is a new packet (the attempt byte changes the payload),
// so the device delivers it again; the consecutive duplicate merges into the
// first line, counts in dup and ignores the duplicate's meta and timestamp.
func TestContactMessageDedupesRetries(t *testing.T) {
	app := testApp()
	app.contacts = []contact{{Name: "malmi", Pub: pub(3)}}
	p := [6]byte{3, 3, 3, 3, 3, 3}
	const ts = 1700000000

	app.contactMessage(p, ts, meshcore.MakePathLen(1, 2), companion.TxtTypePlain, "tere")
	app.contactMessage(p, ts, 0xFF, companion.TxtTypePlain, "tere") // retry, direct/unknown route

	lines := app.slots[1].lines
	if len(lines) != 1 {
		t.Fatalf("lines = %d, want the retry folded into the first", len(lines))
	}
	if len(lines[0].msg.Dup) != 0 || lines[0].meta() != "" {
		t.Fatalf("meta = %q dup = %v, want no dup for the same timestamp", lines[0].meta(), lines[0].msg.Dup)
	}

	// Same sender and content with a different timestamp is a new duplicate;
	// the first line's timestamp stays as it was.
	app.contactMessage(p, ts+1, 0xFF, companion.TxtTypePlain, "tere")
	if len(app.slots[1].lines) != 1 {
		t.Fatalf("consecutive duplicate was not merged: %d lines", len(app.slots[1].lines))
	}
	if got := lines[0].msg.Timestamp; got != ts {
		t.Fatalf("timestamp = %d, want first timestamp %d", got, ts)
	}
	if len(lines[0].msg.Dup) != 1 || lines[0].meta() != "2x" {
		t.Fatalf("meta = %q dup = %v, want 2x", lines[0].meta(), lines[0].msg.Dup)
	}
}

// A direct copy followed by a flood retry with the same timestamp merges
// without counting as a duplicate send.
func TestContactMessageDirectThenFlood(t *testing.T) {
	app := testApp()
	app.contacts = []contact{{Name: "malmi", Pub: pub(3)}}
	p := [6]byte{3, 3, 3, 3, 3, 3}
	const ts = 1700000100

	app.contactMessage(p, ts, 0xFF, companion.TxtTypePlain, "hi")
	l := app.slots[1].lines[0]
	if l.meta() != "" {
		t.Fatalf("direct meta = %q, want nothing", l.meta())
	}
	app.contactMessage(p, ts, meshcore.MakePathLen(1, 1), companion.TxtTypePlain, "hi")
	if len(l.msg.Dup) != 0 || l.meta() != "" {
		t.Fatalf("after flood retry meta = %q dup = %v, want no dup", l.meta(), l.msg.Dup)
	}
}

func TestCLIReplyPrefixStripped(t *testing.T) {
	app := testApp()
	app.contacts = []contact{
		{Name: "rep", Pub: pub(2), Type: advTypeRepeater},
		{Name: "bob", Pub: pub(3), Type: advTypeChat},
		{Name: "cm", Pub: pub(4), Type: advTypeChat},
	}

	app.contactMessage([6]byte{2, 2, 2, 2, 2, 2}, 1700000000, 0xFF, companion.TxtTypeCLIData, "> stats")
	app.contactMessage([6]byte{3, 3, 3, 3, 3, 3}, 1700000000, 0xFF, companion.TxtTypePlain, "> hi")
	// A companion's command-mode reply is a CLI message too: same cleaning.
	app.contactMessage([6]byte{4, 4, 4, 4, 4, 4}, 1700000000, 0xFF, companion.TxtTypeCLIData, "> pong")
	replines := app.slots[1].texts()
	if len(replines) != 1 || !strings.HasSuffix(replines[0], " rep stats") {
		t.Fatalf("CLI reply not stripped: %q", replines)
	}
	boblines := app.slots[2].texts()
	if len(boblines) != 1 || !strings.HasSuffix(boblines[0], "bob > hi") {
		t.Fatalf("plain chat must keep its text: %q", boblines)
	}
	cmlines := app.slots[3].texts()
	if len(cmlines) != 1 || !strings.HasSuffix(cmlines[0], "cm pong") {
		t.Fatalf("companion CLI reply not stripped: %q", cmlines)
	}
}

func TestOpenByNameMiddle(t *testing.T) {
	app := testApp()
	app.contacts = []contact{
		{Name: "alice", Pub: pub(1)},
		{Name: "bob", Pub: pub(2)},
	}
	app.command("o lic")
	if app.cur == 0 || app.slots[app.cur].target == nil || app.slots[app.cur].target.name != "alice" {
		t.Fatalf("middle-of-name match did not open alice")
	}
}

func TestOpenNoMatchSilent(t *testing.T) {
	app := testApp()
	app.contacts = []contact{{Name: "alice", Pub: pub(1)}}
	app.command("o zzz")
	if app.cur != 0 {
		t.Fatalf("no match must not open anything, cur=%d", app.cur)
	}
	got := app.slots[0].texts()
	if len(got) != 1 || got[0] != "> o zzz" {
		t.Fatalf("output = %q, want only the command echo", got)
	}
}

func TestOpenCaseInsensitive(t *testing.T) {
	app := testApp()
	app.contacts = []contact{{Name: "Alice", Pub: pub(0xAB)}}
	app.command("o ALI")
	if app.cur == 0 || app.slots[app.cur].target == nil || app.slots[app.cur].target.name != "Alice" {
		t.Fatalf("case-insensitive name match failed")
	}
}

func TestOpenUnionMatchesPrintList(t *testing.T) {
	app := testApp()
	app.contacts = []contact{
		{Name: "relay 22", Pub: pub(9)},
		{Name: "bob", Pub: pub(0x22)},
	}
	app.command("l 22")
	for i := 1; i < len(app.slots); i++ {
		if app.slots[i].target != nil {
			t.Fatalf("multiple matches must not open anything")
		}
	}
	got := app.slots[0].texts()
	want := []string{"> l 22", "? 222222222222 bob", "? 090909090909 relay 22"}
	if len(got) != len(want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("line %d: got %q, want %q", i, got[i], want[i])
		}
	}
}

func TestListSpacedQueryTypeLetter(t *testing.T) {
	app := listTestApp()
	app.command("l mesh")
	got := app.slots[0].texts()
	want := []string{"> l mesh", "C 53ECD5293AB6 mesh"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("l mesh = %q, want %q", got, want)
	}
}

func TestListFilters(t *testing.T) {
	app := listTestApp()
	app.contacts[0].Flags = contactFlagFavourite // alice
	app.command("lc")
	if got := app.slots[0].texts(); len(got) != 4 || !strings.Contains(got[1], " mesh") {
		t.Fatalf("lc = %q", got)
	}
	app2 := listTestApp()
	app2.contacts[0].Flags = contactFlagFavourite
	app2.command("lf")
	if got := app2.slots[0].texts(); len(got) != 2 || !strings.Contains(got[1], " alice") {
		t.Fatalf("lf = %q", got)
	}
	app3 := listTestApp()
	app3.command("lr")
	if got := app3.slots[0].texts(); len(got) != 2 || !strings.Contains(got[1], " rep") {
		t.Fatalf("lr = %q", got)
	}
	app4 := listTestApp()
	app4.command("lr rep")
	if got := app4.slots[0].texts(); len(got) != 2 || !strings.Contains(got[1], " rep") {
		t.Fatalf("lr rep = %q", got)
	}
	app5 := listTestApp()
	app5.command("l al")
	if got := app5.slots[0].texts(); len(got) != 2 || !strings.Contains(got[1], " alice") {
		t.Fatalf("l al = %q", got)
	}
	app6 := listTestApp()
	app6.command("lr zz")
	if got := app6.slots[0].texts(); len(got) != 1 {
		t.Fatalf("lr zz = %q, want just echo", got)
	}

	// Type selectors attach to the command; queries need a space.
	app7 := listTestApp()
	app7.command("lr")
	if got := app7.slots[0].texts(); len(got) != 2 || !strings.Contains(got[1], " rep") {
		t.Fatalf("lr = %q", got)
	}
	app8 := listTestApp()
	app8.contacts[0].Flags = contactFlagFavourite
	app8.command("lf")
	if got := app8.slots[0].texts(); len(got) != 2 || !strings.Contains(got[1], " alice") {
		t.Fatalf("lf = %q", got)
	}
	app9 := listTestApp()
	app9.command("lr rep")
	if got := app9.slots[0].texts(); len(got) != 2 || !strings.Contains(got[1], " rep") {
		t.Fatalf("lr rep = %q", got)
	}
	app10 := listTestApp()
	app10.command("lmesh")
	if got := app10.slots[0].texts(); len(got) != 2 || !strings.Contains(got[1], "unknown command: lmesh") {
		t.Fatalf("lmesh = %q, want unknown command", got)
	}
}

func TestOpenTypeFilter(t *testing.T) {
	app := listTestApp()
	app.channels = append(app.channels, chanInfo{Idx: 3, Name: "test",
		PSK: []byte{0xa0, 0xb0, 0xc0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}})

	app.command("oc test")
	if app.cur == 0 || app.slots[app.cur].target == nil || app.slots[app.cur].target.kind != channelKind ||
		app.slots[app.cur].target.name != "test" {
		t.Fatalf("oc test opened %+v", app.slots[app.cur].target)
	}
	app.cur = 0
	app.command("or rep")
	if app.cur == 0 || app.slots[app.cur].target == nil || app.slots[app.cur].target.kind != contactKind ||
		app.slots[app.cur].target.name != "rep" {
		t.Fatalf("or rep opened %+v", app.slots[app.cur].target)
	}
	app.cur = 0
	app.command("om room")
	if app.cur == 0 || app.slots[app.cur].target == nil || app.slots[app.cur].target.name != "room" {
		t.Fatalf("om room opened %+v", app.slots[app.cur].target)
	}
	app.cur = 0
	app.contacts[0].Flags = contactFlagFavourite // alice
	app.command("ou alice")
	if app.cur == 0 || app.slots[app.cur].target == nil || app.slots[app.cur].target.name != "alice" {
		t.Fatalf("ou alice opened %+v", app.slots[app.cur].target)
	}
}

func TestOpenQuery(t *testing.T) {
	app := listTestApp()
	app.contacts = []contact{{Name: "bob", Pub: pub(0x72)}, {Name: "alice", Pub: pub(1)}}
	app.command("o 72")
	if s := app.slots[app.cur]; app.cur == 0 || s.target == nil || s.title() != "bob" {
		t.Fatalf("o 72 did not open bob: cur=%d target=%v", app.cur, s.target)
	}

	// Identifier matching starts at the beginning of the key.
	app2 := listTestApp()
	mid := pub(0x11)
	mid[1] = 0x72
	app2.contacts = []contact{{Name: "bob", Pub: mid}}
	app2.command("o 72")
	if app2.cur != 0 {
		t.Fatalf("o 72 matched 72 inside the key, want prefix only")
	}
}

// Commands are echoed like a shell prompt ("> l"), with output right after and
// no blank separators. Async notes are not echoed.
func TestCommandEcho(t *testing.T) {
	app := testApp()
	app.contacts = []contact{{Name: "alice", Pub: pub(1)}}

	app.command("l")
	app.command("o")
	got := app.slots[0].texts()
	want := []string{"> l", "? 010101010101 alice", "> o"}
	if len(got) != len(want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("line %d: got %q, want %q", i, got[i], want[i])
		}
	}

	app.control("async")
	if got := app.slots[0].texts(); got[len(got)-1] != "async" {
		t.Fatalf("control line not appended: %q", got)
	}
}

func TestChannelMessageSenderSplit(t *testing.T) {
	app := testApp()
	app.channels = []chanInfo{{Idx: 0, Name: "mesh"}}
	app.slots[1].target = &target{kind: "channel", name: "mesh", chIdx: 0}

	app.channelMessage(0, 1700000000, 0xFF, "alice: hello there")
	app.channelMessage(0, 1700000000, 0xFF, "no sender here")
	app.channelMessage(0, 1700000000, 0xFF, "a:b: c")

	lines := app.slots[1].texts()
	if len(lines) != 3 {
		t.Fatalf("got %d lines", len(lines))
	}
	if !strings.HasSuffix(lines[0], " alice hello there") {
		t.Fatalf("nick not split: %q", lines[0])
	}
	if !strings.HasSuffix(lines[1], " no sender here") || strings.Contains(lines[1], "<") {
		t.Fatalf("colon-less text should stand alone: %q", lines[1])
	}
	if !strings.HasSuffix(lines[2], " a b: c") {
		t.Fatalf("split must happen at the first colon: %q", lines[2])
	}
	if len(lines[0]) < 8 || lines[0][2] != ':' || lines[0][5] != ':' {
		t.Fatalf("timestamp should be HH:MM:SS: %q", lines[0])
	}
}

// TestTabSlotSwitching: Ctrl+Tab moves to the next non-empty slot and
// Ctrl+Shift+Tab to the previous one; plain Tab/Shift+Tab and the old
// Alt+Left/Right/Alt+Tab bindings do not step.
func TestTabSlotSwitching(t *testing.T) {
	app := testApp()
	app.slots[1].target = &target{kind: channelKind, name: "one"}
	app.slots[2].target = &target{kind: channelKind, name: "two"}
	// slot 3 stays empty and must be skipped
	app.cur = 0
	app.handleKey(key(tcell.KeyTab, 0, 0))
	if app.cur != 0 {
		t.Fatalf("plain Tab -> slot %d, want control", app.cur+1)
	}
	app.handleKey(key(tcell.KeyTab, 0, tcell.ModCtrl))
	if app.cur != 1 {
		t.Fatalf("Ctrl+Tab from control -> slot %d, want 1", app.cur+1)
	}
	app.handleKey(key(tcell.KeyTab, 0, tcell.ModCtrl))
	if app.cur != 2 {
		t.Fatalf("Ctrl+Tab -> slot %d, want 2", app.cur+1)
	}
	app.handleKey(key(tcell.KeyTab, 0, tcell.ModCtrl))
	if app.cur != 0 {
		t.Fatalf("Ctrl+Tab wraps -> %d, want control", app.cur+1)
	}
	app.handleKey(key(tcell.KeyTab, 0, tcell.ModCtrl|tcell.ModShift))
	if app.cur != 2 {
		t.Fatalf("Ctrl+Shift+Tab wraps back -> slot %d, want 2", app.cur+1)
	}
	app.handleKey(key(tcell.KeyBacktab, 0, 0))
	if app.cur != 2 {
		t.Fatalf("plain Backtab -> slot %d, want 2", app.cur+1)
	}
	app.handleKey(key(tcell.KeyTab, 0, tcell.ModShift))
	if app.cur != 2 {
		t.Fatalf("Shift+Tab -> slot %d, want 2", app.cur+1)
	}
	// Ctrl+Shift+Tab may arrive as Backtab with Ctrl set.
	app.handleKey(key(tcell.KeyBacktab, 0, tcell.ModCtrl))
	if app.cur != 1 {
		t.Fatalf("Ctrl+Backtab -> slot %d, want 1", app.cur+1)
	}
	// Alt+Tab, Alt+Left and Alt+Right must no longer step slots.
	app.handleKey(key(tcell.KeyTab, 0, tcell.ModAlt))
	app.handleKey(key(tcell.KeyRight, 0, tcell.ModAlt))
	app.handleKey(key(tcell.KeyLeft, 0, tcell.ModAlt))
	if app.cur != 1 {
		t.Fatalf("old Alt bindings changed slot to %d", app.cur+1)
	}
}

// TestAltSlotTogglesBack: Alt+slot key on the active slot returns to the
// previous slot, and repeating it toggles between the two.
func TestAltSlotTogglesBack(t *testing.T) {
	app := testApp()
	app.slots[1].target = &target{kind: channelKind, name: "one"}

	// No previous slot yet: Alt+` on the active control slot is a no-op.
	app.handleKey(key(tcell.KeyRune, '`', tcell.ModAlt))
	if app.cur != 0 {
		t.Fatalf("Alt+` with no previous slot moved to %d", app.cur+1)
	}
	// Go to slot 1, then peek at control with Alt+` and return with Alt+`.
	app.handleKey(key(tcell.KeyRune, '1', tcell.ModAlt))
	if app.cur != 1 {
		t.Fatalf("Alt+1 -> slot %d, want 1", app.cur+1)
	}
	app.handleKey(key(tcell.KeyRune, '`', tcell.ModAlt))
	if app.cur != 0 {
		t.Fatalf("Alt+` -> slot %d, want control", app.cur+1)
	}
	app.handleKey(key(tcell.KeyRune, '`', tcell.ModAlt))
	if app.cur != 1 {
		t.Fatalf("Alt+` again -> slot %d, want 1", app.cur+1)
	}
	// Pressing the active slot key itself also toggles back.
	app.handleKey(key(tcell.KeyRune, '1', tcell.ModAlt))
	if app.cur != 0 {
		t.Fatalf("Alt+1 on active slot -> slot %d, want control", app.cur+1)
	}
}

// TestAltSlotBackSkipsClosed: a closed previous slot is no longer a valid
// return target.
func TestAltSlotBackSkipsClosed(t *testing.T) {
	app := testApp()
	app.slots[1].target = &target{kind: channelKind, name: "one"}
	app.handleKey(key(tcell.KeyRune, '1', tcell.ModAlt))
	app.handleKey(key(tcell.KeyRune, '`', tcell.ModAlt))
	if app.cur != 0 {
		t.Fatalf("Alt+` -> slot %d, want control", app.cur+1)
	}
	app.closeSlot(1)
	app.handleKey(key(tcell.KeyRune, '`', tcell.ModAlt))
	if app.cur != 0 {
		t.Fatalf("Alt+` after closing previous slot moved to %d", app.cur+1)
	}
}

// TestAltSlotSelectionOnly: Alt+slot key selects a slot; Alt with a non-slot
// key is consumed and does nothing; Ctrl+characters are not text input.
func TestAltSlotSelectionOnly(t *testing.T) {
	app := testApp()
	app.slots[1].target = &target{kind: channelKind, name: "one"}
	app.slots[2].target = &target{kind: channelKind, name: "two"}
	app.cur = 0
	app.handleKey(key(tcell.KeyRune, '2', tcell.ModAlt))
	if app.cur != 2 {
		t.Fatalf("Alt+2 -> slot %d, want 2", app.cur+1)
	}
	app.handleKey(key(tcell.KeyRune, '1', tcell.ModAlt))
	if app.cur != 1 {
		t.Fatalf("Alt+1 -> slot %d, want 1", app.cur+1)
	}
	// Alt with a non-slot character must not type into the input.
	app.input = []rune("a")
	app.curPos = 1
	app.handleKey(key(tcell.KeyRune, '-', tcell.ModAlt))
	if string(app.input) != "a" {
		t.Fatalf("Alt+- typed into input: %q", string(app.input))
	}
	// Ctrl+character is not text input either.
	app.handleKey(key(tcell.KeyRune, 'z', tcell.ModCtrl))
	if string(app.input) != "a" {
		t.Fatalf("Ctrl+z typed into input: %q", string(app.input))
	}
}
