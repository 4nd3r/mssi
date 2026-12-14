package main

import (
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
)

func TestLoadConfigOpen(t *testing.T) {
	cfg := mustConfig(t, writeConfig(t, `{"open": [" KVLT ", "", "#tartu"]}`))
	want := []string{"KVLT", "#tartu"}
	if len(cfg.open) != len(want) {
		t.Fatalf("open = %q, want %q", cfg.open, want)
	}
	for i := range want {
		if cfg.open[i] != want[i] {
			t.Fatalf("open = %q, want %q", cfg.open, want)
		}
	}
	if cfg := mustConfig(t, writeConfig(t, `{"device": "x"}`)); len(cfg.open) != 0 {
		t.Fatalf("open = %q, want empty", cfg.open)
	}
}

// TestConfigOpen: the "open" list uses the o-style fuzzy match over channels
// and contacts, opens the unique matches in list order, pins them and keeps
// focus on control.
func TestConfigOpen(t *testing.T) {
	app := listTestApp()
	app.scopes = &scopeConfig{open: []string{"mesh", "01", "zz", "u"}}
	app.openConfiguredSlots()

	if app.cur != 0 {
		t.Fatalf("focus moved to slot %d", app.cur+1)
	}
	var opened []string
	for i := 1; i < len(app.slots); i++ {
		s := app.slots[i]
		if s.target == nil {
			continue
		}
		opened = append(opened, s.title())
		if !s.pinned {
			t.Errorf("slot %d (%s) is not pinned", i+1, s.title())
		}
	}
	// "mesh" by name and alice by pubkey prefix; "zz" matches nothing and "u"
	// is ambiguous (Public and #tartu), so those open no slot - silently.
	if strings.Join(opened, ",") != "mesh,alice" {
		t.Fatalf("opened slots = %q", opened)
	}
	if texts := app.slots[0].texts(); len(texts) != 0 {
		t.Fatalf("ambiguous/unknown entries must print nothing: %q", texts)
	}
}

// TestPinnedSlotSurvivesCtrlD: a slot opened by the config cannot be closed.
func TestPinnedSlotSurvivesCtrlD(t *testing.T) {
	app := testApp()
	app.slots[1].target = &target{kind: "channel", name: "Public", chIdx: 0}
	app.slots[1].pinned = true
	app.cur = 1
	app.handleKey(tcell.NewEventKey(tcell.KeyCtrlD, 0, tcell.ModNone))
	if app.slots[1].target == nil || app.cur != 1 {
		t.Fatal("pinned slot must not close")
	}
	app.slots[1].pinned = false
	app.handleKey(tcell.NewEventKey(tcell.KeyCtrlD, 0, tcell.ModNone))
	if app.slots[1].target != nil {
		t.Fatal("unpinned slot should close")
	}
}
