package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/OwlShack/meshcore-go"
	"github.com/OwlShack/meshcore-go/companion"
	"github.com/gdamore/tcell/v2"
)

func TestLineMeta(t *testing.T) {
	cases := []struct {
		l    line
		want string
	}{
		{line{}, ""},
		{line{msg: &message{}}, ""},
		{line{msg: &message{Reps: 3}}, "3r"},
		{line{msg: &message{Ack: true}}, "A"},
		{line{msg: &message{Queue: true}}, "Q"},
		{line{msg: &message{Queue: true, Ack: true, Scope: "#ee"}}, "#ee A Q"},
		{line{msg: &message{Ack: true, Reps: 2}}, "2r A"},
		{line{msg: &message{Scope: "tartu", Reps: 3}}, "3r tartu"},
		{line{msg: &message{Obs: 2, Reps: 3}}, "2o 3r"},
		{line{msg: &message{Scope: "#tartu", Obs: 2}}, "2o #tartu"},
		// Own messages hide all meta until ACK, repeat or observer evidence.
		{line{msg: &message{Own: true, Scope: "#tartu"}}, ""},
		{line{msg: &message{Own: true, Scope: "#tartu", Queue: true}}, ""},
		{line{msg: &message{Own: true, Scope: "#tartu", Reps: 3}}, "3r #tartu"},
		{line{msg: &message{Own: true, Scope: "#tartu", Obs: 2}}, "2o #tartu"},
		{line{msg: &message{Own: true, Scope: "#tartu", Ack: true}}, "#tartu A"},
		// Duplicates render leftmost and also reveal meta on own sends.
		{line{msg: &message{Dup: []uint32{2}}}, "2x"},
		{line{msg: &message{Own: true, Dup: []uint32{2}}}, "2x"},
		{line{msg: &message{Dup: []uint32{2}, Ack: true, Reps: 3, Obs: 4, Scope: "#tartu", Queue: true}}, "2x 4o 3r #tartu A Q"},
	}
	for _, c := range cases {
		if got := c.l.meta(); got != c.want {
			t.Errorf("meta() = %q, want %q", got, c.want)
		}
	}
}

func TestWrapLineReservesRoomForMeta(t *testing.T) {
	const width = 20
	l := &line{text: "aaaa bbbb cccc dddd eeee ffff", msg: &message{Obs: 2, Reps: 12}}
	rows := wrapLine(l, width)
	if len(rows) < 2 {
		t.Fatalf("expected wrapping, got %v", rows)
	}
	for i, r := range rows {
		if i == 0 {
			if r.meta != "2o 12r" {
				t.Fatalf("first row meta = %q", r.meta)
			}
			if got := textWidth(r.text()) + textWidth(r.meta); got > width {
				t.Fatalf("first row %q + meta overflows: %d > %d", r.text(), got, width)
			}
		} else if textWidth(r.text()) > width {
			t.Fatalf("row %q too wide", r.text())
		}
		if r.meta != "" && i != 0 {
			t.Fatalf("meta must be on the first row only: %v", rows)
		}
	}
}

func TestWrapLineMetaDroppedWhenNoRoom(t *testing.T) {
	rows := wrapLine(&line{text: "hello", msg: &message{Obs: 1}}, 2)
	for _, r := range rows {
		if r.meta != "" {
			t.Fatalf("meta should be dropped on a narrow screen: %v", rows)
		}
	}
}

func TestRenderMetaRightAligned(t *testing.T) {
	scr := tcell.NewSimulationScreen("UTF-8")
	scr.Init()
	scr.SetSize(30, 4)

	app := testApp()
	app.scr = scr
	app.slots[1].target = &target{kind: "channel", name: "Public"}
	app.slots[1].lines = []*line{{text: "13:29:56 bob hello", msg: &message{Sender: "bob", Scope: "tartu", Reps: 2}}}
	app.cur = 1
	app.render()

	// The text is wrapped narrower to leave room for the meta on the last row.
	r := rows(scr)
	if !strings.HasPrefix(r[0], "13:29:56 bob hello") || !strings.HasSuffix(r[0], "2r tartu") {
		t.Fatalf("row 0 = %q, want the text with the meta right-aligned", r[0])
	}
	if textWidth(r[0]) != 30 {
		t.Fatalf("meta should sit at the right edge, row width %d", textWidth(r[0]))
	}
}

// channelApp is an app with one decrypted channel (Public) and our name "me".
func channelApp(t *testing.T) (*App, []byte, meshcore.ChannelEntry, *scopeConfig) {
	t.Helper()
	psk := []byte("0123456789abcdef")
	entry, err := meshcore.NewChannelFromPSK("Public", psk)
	if err != nil {
		t.Fatal(err)
	}
	cfg := mustConfig(t, filepath.Join(t.TempDir(), "scopes"))
	cfg.known = append(cfg.known, *meshcore.NewRegion("#tartu"))

	app := testApp()
	app.self = "me"
	app.scopes = cfg
	app.channels = []chanInfo{{Idx: 0, Name: "Public", PSK: entry.PSK, Hash: entry.Hash}}
	app.slots[1].target = &target{kind: "channel", name: "Public", chIdx: 0}
	return app, psk, *entry, cfg
}

func feedLog(t *testing.T, app *App, pkt *meshcore.Packet) {
	t.Helper()
	raw, err := pkt.ToBytes()
	if err != nil {
		t.Fatal(err)
	}
	app.rxLog(companion.Response{
		Code: companion.PushLogRxData,
		Data: companion.PushLogRxDataResponse{Raw: raw},
	})
}

func TestOwnChannelRepeats(t *testing.T) {
	app, psk, entry, _ := channelApp(t)
	const ts = 1000

	l := app.addMsg(1, &message{Timestamp: ts, Sender: "me", Message: "hello"})
	app.trackSent(chanKey{ch: 0, ts: ts, sender: "me", text: "hello"}, l)

	for i := 0; i < 3; i++ {
		feedLog(t, app, scopedPacket(t, psk, entry.Hash, ts, "me", "hello", i+1, nil))
	}
	if l.msg.Reps != 3 {
		t.Fatalf("reps = %d, want 3", l.msg.Reps)
	}
	if got := l.meta(); got != "3r" {
		t.Fatalf("meta = %q", got)
	}

	// Someone else's copy must not count.
	feedLog(t, app, scopedPacket(t, psk, entry.Hash, ts+5, "bob", "hi", 1, nil))
	if l.msg.Reps != 3 {
		t.Fatalf("reps after other sender = %d", l.msg.Reps)
	}
}

func TestOwnChannelNoRepeatsNoMarker(t *testing.T) {
	app, _, _, _ := channelApp(t)
	l := app.addMsg(1, &message{Timestamp: 1000, Sender: "me", Message: "hello"})
	app.trackSent(chanKey{ch: 0, ts: 1000, sender: "me", text: "hello"}, l)
	if got := l.meta(); got != "" {
		t.Fatalf("meta = %q, want nothing when no repeats were heard", got)
	}
}

func TestIncomingScopeAndCopyLogFirst(t *testing.T) {
	app, psk, entry, _ := channelApp(t)
	const ts = 2000
	tartu := meshcore.NewRegion("#tartu")

	// The raw log arrives before the message frame does.
	feedLog(t, app, scopedPacket(t, psk, entry.Hash, ts, "bob", "hi", 3, tartu))
	app.channelMessage(0, ts, 0xFF, "bob: hi")
	l := app.slots[1].lines[len(app.slots[1].lines)-1]

	if l.msg.Scope != "#tartu" || l.msg.Reps != 1 {
		t.Fatalf("scope/reps = %q/%d, want #tartu/1", l.msg.Scope, l.msg.Reps)
	}
	if got := l.meta(); got != "1r #tartu" {
		t.Fatalf("meta = %q", got)
	}
}

func TestIncomingCopiesAcrossRepeats(t *testing.T) {
	app, psk, entry, _ := channelApp(t)
	const ts = 3000
	tartu := meshcore.NewRegion("#tartu")

	app.channelMessage(0, ts, meshcore.MakePathLen(1, 3), "bob: hi")
	l := app.slots[1].lines[len(app.slots[1].lines)-1]
	if l.msg.Reps != 0 || l.meta() != "" {
		t.Fatalf("reps/meta = %d/%q, want no copy seen yet", l.msg.Reps, l.meta())
	}

	// Two more copies heard over the air count as 2r.
	feedLog(t, app, scopedPacket(t, psk, entry.Hash, ts, "bob", "hi", 2, tartu))
	feedLog(t, app, scopedPacket(t, psk, entry.Hash, ts, "bob", "hi", 1, tartu))
	if l.msg.Reps != 2 {
		t.Fatalf("reps = %d, want 2", l.msg.Reps)
	}
	if l.msg.Scope != "#tartu" {
		t.Fatalf("scope = %q, want #tartu", l.msg.Scope)
	}
	if got := l.meta(); got != "2r #tartu" {
		t.Fatalf("meta = %q, want 2r #tartu", got)
	}
}

func TestIncomingUnscopedChannel(t *testing.T) {
	app, psk, entry, _ := channelApp(t)
	const ts = 4000
	app.channelMessage(0, ts, meshcore.MakePathLen(1, 2), "bob: hi")
	l := app.slots[1].lines[len(app.slots[1].lines)-1]

	feedLog(t, app, scopedPacket(t, psk, entry.Hash, ts, "bob", "hi", 2, nil))
	if l.msg.Scope != "" {
		t.Fatalf("scope = %q, want none (unscoped)", l.msg.Scope)
	}
	if l.msg.Reps != 1 || l.meta() != "1r" {
		t.Fatalf("reps/meta = %d/%q, want 1r", l.msg.Reps, l.meta())
	}
}

func TestContactAck(t *testing.T) {
	app := testApp()
	l := app.addMsg(1, &message{Timestamp: 100, Sender: "me", Message: "hi bob"})
	app.markAck(l, 42)
	if l.msg.Ack {
		t.Fatal("must not be acked before the ACK arrives")
	}
	app.ackConfirmed(42)
	if !l.msg.Ack || l.meta() != "A" {
		t.Fatalf("ack = %v meta = %q", l.msg.Ack, l.meta())
	}
	if _, ok := app.pendingAck[42]; ok {
		t.Fatal("matched ACK stayed in pendingAck")
	}
	app.markAck(l, 42)
	if _, ok := app.pendingAck[42]; ok {
		t.Fatal("already-acked line was re-added to pendingAck")
	}
}

func TestContactAckBeforeEchoLine(t *testing.T) {
	app := testApp()
	app.ackConfirmed(7) // arrives before the send reply creates the line
	l := app.addMsg(1, &message{Timestamp: 100, Sender: "me", Message: "hi bob"})
	app.markAck(l, 7)
	if !l.msg.Ack {
		t.Fatal("ACK seen early must mark the line")
	}
}

// TestMarkAckEvictsOldest: at the pendingAck cap the oldest waiter is dropped,
// so newer echoes keep their chance to be confirmed.
func TestMarkAckEvictsOldest(t *testing.T) {
	app := testApp()
	for i := uint32(1); i <= 256; i++ {
		app.markAck(&line{msg: &message{Timestamp: i}}, i)
		app.pendingAckAt[i] = 1000 + i // fixed ages: code 1 is the oldest
	}
	app.markAck(&line{msg: &message{}}, 257)
	if _, ok := app.pendingAck[1]; ok {
		t.Fatal("oldest pending ACK was not evicted")
	}
	if _, ok := app.pendingAck[257]; !ok {
		t.Fatal("new pending ACK was not added")
	}
	if len(app.pendingAck) != 256 || len(app.pendingAckAt) != 256 {
		t.Fatalf("pendingAck sizes = %d/%d, want 256/256", len(app.pendingAck), len(app.pendingAckAt))
	}
}

// TestSetEarlyAckEvictsOldest: at the earlyAck cap the oldest remembered ACK
// is dropped instead of wiping the whole map, so a recent ACK is never lost
// just because many arrived out of order.
func TestSetEarlyAckEvictsOldest(t *testing.T) {
	app := testApp()
	for i := uint32(1); i <= 256; i++ {
		app.setEarlyAck(i)
		app.earlyAckAt[i] = 1000 + i // fixed ages: code 1 is the oldest
	}
	app.setEarlyAck(257)
	if app.earlyAck[1] {
		t.Fatal("oldest early ACK was not evicted")
	}
	if !app.earlyAck[257] || !app.earlyAck[256] {
		t.Fatal("newest early ACKs missing after eviction")
	}
	if len(app.earlyAck) != 256 || len(app.earlyAckAt) != 256 {
		t.Fatalf("earlyAck sizes = %d/%d, want 256/256", len(app.earlyAck), len(app.earlyAckAt))
	}
}

// ctrl+s rotates the current channel through config scopes, unscoped and the
// device default; "!" marks an override that differs from the channel default.
// A device without a default flood scope: everything is unscoped, nothing is
// shown, the cycle has just the unscoped option, and sends take no override.
func TestNoDeviceScope(t *testing.T) {
	app := testApp()
	app.scopes = &scopeConfig{byChan: map[string]string{}}
	app.defScope = ""
	app.channels = []chanInfo{{Idx: 0, Name: "Public"}}
	app.slots[1].target = &target{kind: "channel", name: "Public", chIdx: 0}
	app.cur = 1

	if got := app.scopeFor(app.slots[app.cur]); got != "" {
		t.Fatalf("scope label = %q, want none", got)
	}
	if got := app.effectiveChannelScope(0); got != "" {
		t.Fatalf("effective scope = %q, want unscoped", got)
	}
	if got := app.scopeCycle(); len(got) != 1 || got[0] != "" {
		t.Fatalf("cycle = %q, want just unscoped", got)
	}
	set, err := app.setSendScope(0)
	if err != nil || set {
		t.Fatalf("unscoped device must not set a scope override: %v %v", set, err)
	}
}

func TestCtrlSCyclesScope(t *testing.T) {
	app := testApp()
	app.scopes = mustConfig(t, writeConfig(t, `{"scopes": {"#tartu": ["KVLT"], "#tallinn": []}}`))
	app.defScope = "#ee"
	app.channels = []chanInfo{{Idx: 1, Name: "KVLT"}}
	app.slots[2].target = &target{kind: "channel", name: "KVLT", chIdx: 1}
	app.cur = 2

	if got := app.scopeFor(app.slots[app.cur]); got != "#tartu" {
		t.Fatalf("default scope = %q, want #tartu", got)
	}
	steps := []struct{ scope, label string }{
		{"#tallinn", "!#tallinn"},
		{"", "!"}, // overridden to unscoped in a scoped channel
		{"#ee", "!#ee"},
		{"#tartu", "#tartu"}, // back to the channel default: no "!"
	}
	for i, st := range steps {
		app.handleKey(tcell.NewEventKey(tcell.KeyCtrlS, 0, 0))
		if got := app.slots[2].scope; got != st.scope {
			t.Fatalf("step %d scope = %q, want %q", i, got, st.scope)
		}
		if got := app.scopeFor(app.slots[app.cur]); got != st.label {
			t.Fatalf("step %d label = %q, want %q", i, got, st.label)
		}
	}
}

// Closing and reopening a channel slot resets its session scope override.
func TestScopeOverrideResetsOnCloseReopen(t *testing.T) {
	app := testApp()
	app.scopes = mustConfig(t, writeConfig(t, `{"scopes": {"#tartu": ["KVLT"], "#tallinn": []}}`))
	app.defScope = "#ee"
	app.channels = []chanInfo{{Idx: 1, Name: "KVLT"}}
	app.openChannel(1)
	if app.cur != 1 {
		t.Fatalf("openChannel focused slot %d, want 1", app.cur)
	}
	if got := app.effectiveChannelScope(1); got != "#tartu" {
		t.Fatalf("initial scope = %q, want #tartu", got)
	}
	app.handleKey(tcell.NewEventKey(tcell.KeyCtrlS, 0, 0))
	if got := app.effectiveChannelScope(1); got != "#tallinn" {
		t.Fatalf("overridden scope = %q, want #tallinn", got)
	}
	app.closeSlot(app.cur)
	if app.cur != 0 {
		t.Fatalf("closeSlot left focus on %d", app.cur)
	}
	if got := app.effectiveChannelScope(1); got != "#tartu" {
		t.Fatalf("closed-channel scope = %q, want default #tartu", got)
	}
	app.cur = 0
	app.openChannel(1)
	if app.slots[app.cur].scopeSet {
		t.Fatal("reopened channel kept scope override")
	}
	if got := app.effectiveChannelScope(1); got != "#tartu" {
		t.Fatalf("reopened scope = %q, want default #tartu", got)
	}
}

func TestCtrlSNoopOutsideChannels(t *testing.T) {
	app := testApp()
	app.scopes = mustConfig(t, writeConfig(t, `{"scopes": {"#tartu": []}}`))
	app.cur = 0
	app.handleKey(tcell.NewEventKey(tcell.KeyCtrlS, 0, 0))
	if app.slots[0].scope != "" {
		t.Fatal("control slot must not cycle scopes")
	}

	app.slots[3].target = &target{kind: "contact", name: "bob"}
	app.cur = 3
	app.handleKey(tcell.NewEventKey(tcell.KeyCtrlS, 0, 0))
	if app.slots[3].scope != "" {
		t.Fatal("contact slot must not cycle scopes")
	}
}

func TestIncomingContactHasNoPathMeta(t *testing.T) {
	app := testApp()
	app.contacts = []contact{{Name: "bob", Pub: pub(3)}}
	app.contactMessage([6]byte{3, 3, 3, 3, 3, 3}, 1700000000, meshcore.MakePathLen(1, 2), companion.TxtTypePlain, "hi")
	if l := app.slots[1].lines[0]; l.meta() != "" || l.msg.Reps != 0 {
		t.Fatalf("flood contact meta/reps = %q/%d, want no path meta", l.meta(), l.msg.Reps)
	}

	app.contactMessage([6]byte{3, 3, 3, 3, 3, 3}, 1700000100, 0xFF, companion.TxtTypePlain, "bye")
	if l := app.slots[1].lines[1]; l.meta() != "" || l.msg.Reps != 0 {
		t.Fatalf("direct contact meta/reps = %q/%d, want no path meta", l.meta(), l.msg.Reps)
	}
}

func TestPromptScopeLabel(t *testing.T) {
	app := testApp()
	app.scopes = &scopeConfig{byChan: map[string]string{"KVLT": "#tartu", "Public": ""}}
	app.defScope = "#ee"
	app.channels = []chanInfo{{Idx: 0, Name: "Public"}, {Idx: 1, Name: "KVLT"}, {Idx: 2, Name: "mesh"}}

	app.slots[1].target = &target{kind: "channel", name: "Public", chIdx: 0}
	app.slots[2].target = &target{kind: "channel", name: "KVLT", chIdx: 1}
	app.slots[3].target = &target{kind: "channel", name: "mesh", chIdx: 2}

	app.cur = 1
	if got := app.scopeFor(app.slots[app.cur]); got != "" {
		t.Errorf("Public = %q, want *", got)
	}
	app.cur = 2
	if got := app.scopeFor(app.slots[app.cur]); got != "#tartu" {
		t.Errorf("KVLT = %q, want #tartu", got)
	}
	app.cur = 3
	if got := app.scopeFor(app.slots[app.cur]); got != "#ee" {
		t.Errorf("unassigned channel = %q, want the device default #ee", got)
	}
	app.cur = 0
	if got := app.scopeFor(app.slots[app.cur]); got != "" {
		t.Errorf("control slot = %q, want nothing", got)
	}
}

// contact slots show the contact's outbound path at the right edge: prefixes,
// 0HOP for a zero-hop path, FLOOD when the path is unknown (flood).
func TestPromptContactPath(t *testing.T) {
	scr := tcell.NewSimulationScreen("UTF-8")
	scr.Init()
	scr.SetSize(40, 3)
	app := testApp()
	app.scr = scr
	app.contacts = []contact{
		{Name: "bob", Pub: pub(2), OutPathKnown: true, OutPathLen: meshcore.MakePathLen(1, 2),
			OutPath: []byte{0xaa, 0xbb}},
		{Name: "near", Pub: pub(3), OutPathKnown: true, OutPathLen: meshcore.MakePathLen(1, 0)},
		{Name: "far", Pub: pub(4)}, // path unknown -> flood
	}

	app.slots[1].target = &target{kind: "contact", name: "bob", prefix: [6]byte{2, 2, 2, 2, 2, 2}}
	app.cur = 1
	app.render()
	if bar := rows(scr)[2]; !strings.HasSuffix(bar, "AA,BB") {
		t.Fatalf("bar = %q, want the path on the right", bar)
	}
	// The path info is dim, like a default scope.
	for _, x := range []int{35, 39} {
		if attrsAt(scr, x, 2)&tcell.AttrDim == 0 {
			t.Errorf("path cell %d is not dim", x)
		}
	}

	app.slots[1].target = &target{kind: "contact", name: "near", prefix: [6]byte{3, 3, 3, 3, 3, 3}}
	app.render()
	if bar := rows(scr)[2]; !strings.HasSuffix(bar, "0HOP") {
		t.Fatalf("bar = %q, want 0HOP", bar)
	}

	app.slots[1].target = &target{kind: "contact", name: "far", prefix: [6]byte{4, 4, 4, 4, 4, 4}}
	app.render()
	if bar := rows(scr)[2]; !strings.HasPrefix(bar, "1 ? far>") || !strings.HasSuffix(bar, "FLOOD") {
		t.Fatalf("bar = %q, want FLOOD for an unknown path", bar)
	}
}

func TestPromptScopeRightSide(t *testing.T) {
	scr := tcell.NewSimulationScreen("UTF-8")
	scr.Init()
	scr.SetSize(40, 3)
	app := testApp()
	app.scr = scr
	app.scopes = &scopeConfig{byChan: map[string]string{"KVLT": "#tartu"}}
	app.channels = []chanInfo{{Idx: 1, Name: "KVLT"}}
	app.slots[2].target = &target{kind: "channel", name: "KVLT", chIdx: 1}
	app.slots[3].target = &target{kind: "channel", name: "mesh", chIdx: 2}
	app.slots[3].activity = true
	for i := 0; i < 10; i++ {
		app.slots[2].lines = append(app.slots[2].lines, &line{text: "x"})
	}
	app.cur = 2
	app.slots[2].off = 2
	app.render()

	bar := rows(scr)[2]
	if !strings.HasPrefix(bar, "2 C KVLT -2> ") || !strings.HasSuffix(bar, "3 #tartu") {
		t.Fatalf("bar = %q, want activity then the scope rightmost", bar)
	}
}
