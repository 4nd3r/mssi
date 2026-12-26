package main

import (
	"strings"
	"testing"

	"github.com/OwlShack/meshcore-go/companion"
	"github.com/gdamore/tcell/v2"
)

func TestLoadConfigManual(t *testing.T) {
	cfg := mustConfig(t, writeConfig(t, `{"manual": [" mesh ", "", "020202020202"], "open": ["a"]}`))
	want := []string{"mesh", "020202020202"}
	if strings.Join(cfg.manual, ",") != strings.Join(want, ",") {
		t.Fatalf("manual = %q, want %q", cfg.manual, want)
	}
	if len(cfg.open) != 1 || cfg.open[0] != "a" {
		t.Fatalf("open = %q", cfg.open)
	}
}

func findSlot(app *App, kind string, chIdx int) int {
	for i := 1; i < len(app.slots); i++ {
		t := app.slots[i].target
		if t != nil && t.kind == kind && t.chIdx == chIdx {
			return i
		}
	}
	return -1
}

// TestManualChannel: a manual channel gets a background source with the
// message stored, no bound slot and no way to reach it accidentally; opening
// it explicitly binds it to the first free slot.
func TestManualChannel(t *testing.T) {
	scr := tcell.NewSimulationScreen("UTF-8")
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	scr.SetSize(40, 5)
	app := testApp()
	app.scr = scr
	app.channels = listTestApp().channels
	app.contacts = listTestApp().contacts
	app.scopes = &scopeConfig{manual: []string{"mesh"}}
	app.applyManual()

	app.channelMessage(1, 1000, 2, "dave: hi")
	if i := findSlot(app, "channel", 1); i >= 0 {
		t.Fatalf("manual traffic must not bind a visible slot (bound to %d)", i)
	}
	src := app.findSource(channelSourceKey(app.channels[1]))
	if src == nil {
		t.Fatal("manual message did not create a background source")
	}
	if len(src.lines) != 1 || src.lines[0].msg == nil {
		t.Fatalf("message not stored: %q", src.texts())
	}

	// Not reachable with alt+key or stepping.
	app.cur = 0
	app.handleKey(tcell.NewEventKey(tcell.KeyRune, '2', tcell.ModAlt))
	if app.cur != 0 {
		t.Fatalf("alt+2 entered an unbound slot %d", app.cur+1)
	}
	app.stepSlot(1)
	if app.cur != 0 {
		t.Fatalf("stepping entered an unbound slot %d", app.cur+1)
	}

	// Not listed by "o".
	app.command("o")
	if texts := app.slots[0].texts(); len(texts) != 1 {
		t.Fatalf("unbound source listed: %q", texts)
	}

	// Explicit open binds it to the first free visible slot, keeping the
	// stored message.
	app.cur = 0
	app.command("o mesh")
	if got := app.cur; got != 1 {
		t.Fatalf("o mesh focused slot %d, want 1", got+1)
	}
	opened := findSlot(app, "channel", 1)
	if opened != 1 || app.slots[opened].target == nil {
		t.Fatalf("explicit open slot = %d target=%v", opened, app.slots[opened].target)
	}
	if len(app.slots[opened].lines) != 1 {
		t.Fatal("messages lost when revealing the source")
	}
}

// TestListingShowsManual: manual rows carry a trailing MANUAL marker, others do not.
func TestListingShowsManual(t *testing.T) {
	app := listTestApp()
	app.scopes = &scopeConfig{manual: []string{"mesh", "010101010101"}}
	app.applyManual()
	app.command("l")
	var metas []string
	for _, l := range app.slots[0].lines {
		if l.listRow {
			metas = append(metas, l.text+"|"+l.meta())
		}
	}
	joined := strings.Join(metas, "\n")
	if !strings.Contains(joined, "53ECD5293AB6 C mesh|MANUAL") {
		t.Fatalf("manual channel has no MANUAL marker: %q", joined)
	}
	if !strings.Contains(joined, "010101010101 U alice|MANUAL FLOOD") {
		t.Fatalf("manual contact has no MANUAL marker: %q", joined)
	}
	if strings.Contains(joined, "Public|MANUAL") || strings.Contains(joined, "Public|FLOOD") {
		t.Fatalf("unmanual channel marked: %q", joined)
	}
}

// TestManualContact: same for a manual contact.
func TestManualContact(t *testing.T) {
	app := testApp()
	app.contacts = listTestApp().contacts
	app.scopes = &scopeConfig{manual: []string{"010101010101"}}
	app.applyManual()

	prefix := [6]byte{1, 1, 1, 1, 1, 1}
	app.contactMessage(prefix, 1000, 0xFF, companion.TxtTypePlain, "hi")
	src := app.findSource(contactSourceKey(pub(1)))
	if src == nil {
		t.Fatal("manual contact created no background source")
	}
	for j := 1; j < len(app.slots); j++ {
		if tg := app.slots[j].target; tg != nil && tg.kind == contactKind && tg.prefix == prefix {
			t.Fatalf("manual contact bound to visible slot %d", j)
		}
	}
	if len(src.lines) != 1 {
		t.Fatalf("message not stored: %q", src.texts())
	}

	// Config "open" wins over manual: it reveals and pins the slot.
	app2 := testApp()
	app2.contacts = listTestApp().contacts
	app2.scopes = &scopeConfig{open: []string{"010101010101"}, manual: []string{"010101010101"}}
	app2.openConfiguredSlots()
	app2.applyManual()
	j := -1
	for k := 1; k < len(app2.slots); k++ {
		if t := app2.slots[k].target; t != nil && t.kind == "contact" {
			j = k
		}
	}
	if j < 0 || !app2.slots[j].pinned {
		t.Fatalf("configured open+manual slot: %+v", app2.slots[j])
	}

	// A channel manual and opened by the config is visible and pinned, so it
	// behaves like any open slot: activity is flagged.
	app3 := testApp()
	app3.channels = listTestApp().channels
	app3.scopes = &scopeConfig{open: []string{"mesh"}, manual: []string{"mesh"}}
	app3.openConfiguredSlots()
	app3.applyManual()
	app3.channelMessage(1, 1000, 2, "dave: hi")
	var ch *slot
	for k := 1; k < len(app3.slots); k++ {
		if app3.slots[k].target != nil && app3.slots[k].target.kind == "channel" {
			ch = app3.slots[k]
		}
	}
	if ch == nil || !ch.activity {
		t.Fatalf("open+manual slot: %+v", ch)
	}
	if len(ch.lines) != 1 {
		t.Fatalf("open+manual message not stored: %q", ch.texts())
	}

	// Explicitly opening a manual channel makes it a normal slot: activity
	// works again.
	app4 := testApp()
	app4.channels = listTestApp().channels
	app4.scopes = &scopeConfig{manual: []string{"mesh"}}
	app4.applyManual()
	app4.cur = 0
	app4.command("o mesh")
	app4.cur = 0
	app4.channelMessage(1, 2000, 2, "dave: again")
	for k := 1; k < len(app4.slots); k++ {
		if tg := app4.slots[k].target; tg != nil && tg.kind == "channel" && !app4.slots[k].activity {
			t.Fatal("explicitly opened manual channel must flag activity")
		}
	}
}

// TestManualTrafficDoesNotReserveKeys: unbound manual traffic must not consume
// early slot keys. Test channel, then contact, then manual channel, then manual
// contact; explicit opens take keys 1, 2, 3 and keep the buffered messages.
func TestManualTrafficDoesNotReserveKeys(t *testing.T) {
	app := listTestApp()
	app.scopes = &scopeConfig{manual: []string{"mesh", "010101010101"}}
	app.applyManual()

	app.channelMessage(1, 1000, 2, "dave: hi")
	prefix := [6]byte{1, 1, 1, 1, 1, 1}
	app.contactMessage(prefix, 1001, 0xFF, companion.TxtTypePlain, "yo")

	app.command("o Public")
	if app.cur != 1 {
		t.Fatalf("o Public focused slot %d, want 1", app.cur+1)
	}
	app.cur = 0
	app.command("o mesh")
	if app.cur != 2 {
		t.Fatalf("o mesh focused slot %d, want 2", app.cur+1)
	}
	if len(app.slots[app.cur].lines) == 0 || app.slots[app.cur].lines[0].msg == nil ||
		app.slots[app.cur].lines[0].msg.Message != "hi" {
		t.Fatalf("buffered manual channel message lost: %q", app.slots[app.cur].texts())
	}
	app.cur = 0
	app.command("o 01")
	if app.cur != 3 {
		t.Fatalf("o 01 focused slot %d, want 3", app.cur+1)
	}
	if len(app.slots[app.cur].lines) == 0 || app.slots[app.cur].lines[0].msg == nil ||
		app.slots[app.cur].lines[0].msg.Message != "yo" {
		t.Fatalf("buffered manual contact message lost: %q", app.slots[app.cur].texts())
	}
}

// TestFullSlotsKeepTrafficInSource: when all keyboard slots are occupied,
// traffic still lands in the channel source and can be shown after a slot is
// freed; conversation storage is not limited by slot capacity.
func TestFullSlotsKeepTrafficInSource(t *testing.T) {
	app := listTestApp()
	for i := 1; i < len(app.slots); i++ {
		app.setSlotSource(i, &target{kind: contactKind, name: "dummy", prefix: [6]byte{byte(i)}})
	}
	app.channelMessage(0, 1000, 2, "bob: stored")
	src := app.findSource(channelSourceKey(app.channels[0]))
	if src == nil || len(src.lines) != 1 || src.lines[0].msg == nil || src.lines[0].msg.Message != "stored" {
		t.Fatalf("channel message was not kept in source: %+v", src)
	}
	app.slots[1] = newSlot()
	app.channelMessage(0, 2000, 2, "bob: two")
	if app.slots[1].source != src {
		t.Fatal("new traffic did not bind the background source after a slot freed")
	}
	if len(src.lines) != 2 {
		t.Fatalf("source lines = %d, want 2", len(src.lines))
	}
	app.cur = 0
	app.openChannel(0)
	if app.cur != 1 {
		t.Fatalf("openChannel focused %d, want 1", app.cur)
	}
	if len(app.slots[1].lines) != 2 {
		t.Fatalf("buffered lines missing after open: %q", app.slots[1].texts())
	}
}
