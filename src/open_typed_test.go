package main

import "testing"

func listTestApp() *App {
	app := testApp()
	app.channels = []chanInfo{
		{Idx: 0, Name: "Public", PSK: []byte{0x10, 0x20, 0x30, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}, Hash: 0xaf},
		{Idx: 1, Name: "mesh", PSK: []byte{0x40, 0x50, 0x60, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}, Hash: 0x5c},
		{Idx: 2, Name: "#tartu", PSK: []byte{0x70, 0x80, 0x90, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}, Hash: 0xaa},
	}
	app.contacts = []contact{
		{Name: "alice", Pub: pub(1), Type: advTypeChat},
		{Name: "rep", Pub: pub(2), Type: advTypeRepeater},
		{Name: "room", Pub: pub(3), Type: advTypeRoom},
		{Name: "sens", Pub: pub(4), Type: advTypeSensor},
	}
	return app
}

// TestListCommand: l lists channels and contacts with 12-hex contact prefixes
// and 6-hex channel identifiers.
func TestListCommandMixed(t *testing.T) {
	app := listTestApp()
	app.command("l")
	want := []string{
		"> l",
		"U 010101010101 alice",
		"C 53ECD5293AB6 mesh",
		"C 3DBA564B8BB3 Public",
		"R 020202020202 rep",
		"M 030303030303 room",
		"S 040404040404 sens",
		"C 7C06F5AC6C33 #tartu",
	}
	got := app.slots[0].texts()
	if len(got) != len(want) {
		t.Fatalf("l = %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("l line %d = %q, want %q", i, got[i], want[i])
		}
	}
}

// TestOpenByQuery: o opens a unique channel or contact match, using the
// 12-hex contact prefix; a query with no/ambiguous matches does nothing/list.
func TestOpenByQuery(t *testing.T) {
	app := listTestApp()

	app.command("o mesh")
	if s := app.slots[app.cur]; s.target == nil || s.title() != "mesh" {
		t.Fatalf("o mesh opened %v %q", s.target, s.title())
	}

	app.cur = 0
	app.command("o alice")
	if s := app.slots[app.cur]; s.target == nil || s.title() != "alice" {
		t.Fatalf("o alice opened %v %q", s.target, s.title())
	}

	app.cur = 0
	app.command("o 020202020202")
	if s := app.slots[app.cur]; s.target == nil || s.title() != "rep" {
		t.Fatalf("o prefix opened %v %q", s.target, s.title())
	}

	app.cur = 0
	app.command("o 7C06F5")
	if s := app.slots[app.cur]; s.target == nil || s.title() != "#tartu" {
		t.Fatalf("o channel id opened %v %q", s.target, s.title())
	}
}

// TestNaturalSort orders digit runs by value, the way relay names are numbered.
func TestNaturalSort(t *testing.T) {
	app := testApp()
	app.contacts = []contact{
		{Name: "xenos_heltec", Pub: pub(1), Type: advTypeChat},
		{Name: "Ylenurme Base", Pub: pub(2), Type: advTypeRepeater},
		{Name: "Zeno", Pub: pub(3), Type: advTypeChat},
		{Name: "zentek home repeater", Pub: pub(4), Type: advTypeRepeater},
		{Name: "Zentek Sea Link 1", Pub: pub(5), Type: advTypeRepeater},
		{Name: "Zentek Sea Link 10", Pub: pub(6), Type: advTypeRepeater},
		{Name: "Zentek Sea Link 11", Pub: pub(7), Type: advTypeRepeater},
		{Name: "Zentek Sea Link 12", Pub: pub(8), Type: advTypeRepeater},
		{Name: "Zentek Sea Link 2", Pub: pub(9), Type: advTypeRepeater},
		{Name: "Zentek Sea Link 3", Pub: pub(10), Type: advTypeRepeater},
		{Name: "Zentek Sea Link 4", Pub: pub(11), Type: advTypeRepeater},
		{Name: "Zentek Sea Link 5", Pub: pub(12), Type: advTypeRepeater},
		{Name: "Zentek Sea link 6", Pub: pub(13), Type: advTypeRepeater},
		{Name: "Zentek Sea Link 7", Pub: pub(14), Type: advTypeRepeater},
		{Name: "Zentek Sea Link 8", Pub: pub(15), Type: advTypeRepeater},
		{Name: "Zentek Sea Link 9", Pub: pub(16), Type: advTypeRepeater},
	}
	app.command("l")
	got := app.slots[0].texts()
	want := []string{
		"> l",
		"U 010101010101 xenos_heltec",
		"R 020202020202 Ylenurme Base",
		"U 030303030303 Zeno",
		"R 040404040404 zentek home repeater",
		"R 050505050505 Zentek Sea Link 1",
		"R 090909090909 Zentek Sea Link 2",
		"R 0A0A0A0A0A0A Zentek Sea Link 3",
		"R 0B0B0B0B0B0B Zentek Sea Link 4",
		"R 0C0C0C0C0C0C Zentek Sea Link 5",
		"R 0D0D0D0D0D0D Zentek Sea link 6",
		"R 0E0E0E0E0E0E Zentek Sea Link 7",
		"R 0F0F0F0F0F0F Zentek Sea Link 8",
		"R 101010101010 Zentek Sea Link 9",
		"R 060606060606 Zentek Sea Link 10",
		"R 070707070707 Zentek Sea Link 11",
		"R 080808080808 Zentek Sea Link 12",
	}
	if len(got) != len(want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("line %d: got %q, want %q", i, got[i], want[i])
		}
	}
}
