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

// TestManualChannel: a manual channel gets a hidden slot with the message stored,
// no activity and no way to reach it accidentally; opening it explicitly
// reveals it.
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
	i := findSlot(app, "channel", 1)
	if i < 0 {
		t.Fatal("manual message created no slot at all")
	}
	s := app.slots[i]
	if !s.hidden {
		t.Fatal("manual slot must be hidden")
	}
	if s.activity {
		t.Fatal("manual slot must not flag activity")
	}
	if len(s.lines) != 1 || s.lines[0].msg == nil {
		t.Fatalf("message not stored: %q", s.texts())
	}

	// Not reachable with alt+key or stepping.
	app.cur = 0
	app.handleKey(tcell.NewEventKey(tcell.KeyRune, '2', tcell.ModAlt))
	if app.cur != 0 {
		t.Fatalf("alt+2 entered a hidden slot %d", app.cur+1)
	}
	app.stepSlot(1)
	if app.cur != 0 {
		t.Fatalf("stepping entered a hidden slot %d", app.cur+1)
	}

	// Not listed by "o".
	app.command("o")
	if texts := app.slots[0].texts(); len(texts) != 1 {
		t.Fatalf("hidden slot listed: %q", texts)
	}

	// Explicit open reveals it, keeping the stored message.
	app.cur = 0
	app.command("o mesh")
	if got := app.cur; got != i {
		t.Fatalf("o mesh focused slot %d, want %d", got+1, i+1)
	}
	if app.slots[i].hidden || app.slots[i].target == nil {
		t.Fatal("explicit open must reveal the slot")
	}
	if len(app.slots[i].lines) != 1 {
		t.Fatal("messages lost when revealing the slot")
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
	if !strings.Contains(joined, "C 53ECD5293AB6 mesh|MANUAL") {
		t.Fatalf("manual channel has no MANUAL marker: %q", joined)
	}
	if !strings.Contains(joined, "U 010101010101 alice|MANUAL FLOOD") {
		t.Fatalf("manual contact has no MANUAL marker: %q", joined)
	}
	if strings.Contains(joined, "Public|MANUAL") || strings.Contains(joined, "Public|FLOOD") {
		t.Fatalf("unmanual channel marked: %q", joined)
	}
}

// TestManualContact: same for a manual DM contact.
func TestManualContact(t *testing.T) {
	app := testApp()
	app.contacts = listTestApp().contacts
	app.scopes = &scopeConfig{manual: []string{"010101010101"}}
	app.applyManual()

	prefix := [6]byte{1, 1, 1, 1, 1, 1}
	app.contactMessage(prefix, 1000, 0xFF, companion.TxtTypePlain, "hi")
	i := -1
	for j := 1; j < len(app.slots); j++ {
		if t := app.slots[j].target; t != nil && t.kind == "dm" && t.prefix == prefix {
			i = j
		}
	}
	if i < 0 {
		t.Fatal("manual DM created no slot")
	}
	if !app.slots[i].hidden || app.slots[i].activity {
		t.Fatalf("manual DM slot hidden=%v activity=%v", app.slots[i].hidden, app.slots[i].activity)
	}
	if len(app.slots[i].lines) != 1 {
		t.Fatalf("message not stored: %q", app.slots[i].texts())
	}

	// Config "open" wins over manual: it reveals and pins the slot.
	app2 := testApp()
	app2.contacts = listTestApp().contacts
	app2.scopes = &scopeConfig{open: []string{"010101010101"}, manual: []string{"010101010101"}}
	app2.openConfiguredSlots()
	app2.applyManual()
	j := -1
	for k := 1; k < len(app2.slots); k++ {
		if t := app2.slots[k].target; t != nil && t.kind == "dm" {
			j = k
		}
	}
	if j < 0 || app2.slots[j].hidden || !app2.slots[j].pinned {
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
	if ch == nil || ch.hidden || !ch.activity {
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
