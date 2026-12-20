package main

import (
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestXDGDirs(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "/tmp/cfg-home")
	t.Setenv("XDG_STATE_HOME", "/tmp/state-home")
	t.Setenv("XDG_RUNTIME_DIR", "/tmp/run-home")
	d := newDirs()
	if d.config != "/tmp/cfg-home/mssi" {
		t.Errorf("config = %q", d.config)
	}
	if d.state != "/tmp/state-home/mssi" {
		t.Errorf("state = %q", d.state)
	}
	if d.runtime != "/tmp/run-home/mssi" {
		t.Errorf("runtime = %q", d.runtime)
	}
	if d.configFile() != "/tmp/cfg-home/mssi/config" {
		t.Errorf("config = %q", d.configFile())
	}
	want := filepath.Join("/tmp/state-home/mssi", stateName("dev", "prompt", "abc"))
	if got := d.stateFile("dev", "prompt", "abc"); got != want {
		t.Errorf("state file = %q, want %q", got, want)
	}
}

// stateName is the file name for md5(device + kind + source).
func stateName(device, kind, source string) string {
	sum := md5.Sum([]byte(device + kind + source))
	return hex.EncodeToString(sum[:])
}

func TestStateFileNameHidesIdentity(t *testing.T) {
	const dev = "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f"
	const pub = "abba1b1111111111111111111111111111111111111111111111111111111111"
	name := stateName(dev, "prompt", pub)
	if len(name) != 32 {
		t.Fatalf("name = %q, want a 32-char md5", name)
	}
	if name != stateName(dev, "prompt", pub) {
		t.Fatal("state file name must be stable")
	}
	if strings.Contains(name, "abba1b") || strings.Contains(name, dev) {
		t.Fatalf("file name %q leaks an identity", name)
	}
	// Different source, kind or device must not collide.
	if name == stateName(dev, "prompt", "other") ||
		name == stateName(dev, "messages", pub) ||
		name == stateName(dev+"x", "prompt", pub) {
		t.Fatal("state file names collide")
	}
}

// Two companions must have separate state even for the same contact.
func TestStateFilesArePerDevice(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	d := newDirs()
	const source = "abba1b1111111111111111111111111111111111111111111111111111111111"
	a := d.stateFile("devA", "prompt", source)
	b := d.stateFile("devB", "prompt", source)
	if a == b {
		t.Fatalf("same file %q for two devices", a)
	}
}

func TestXDGDirsFallback(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("XDG_RUNTIME_DIR", "")
	d := newDirs()
	if d.config != filepath.Join(tmp, ".config", "mssi") {
		t.Errorf("config = %q", d.config)
	}
	if d.state != filepath.Join(tmp, ".local", "state", "mssi") {
		t.Errorf("state = %q", d.state)
	}
	if want := filepath.Join("/run/user", fmt.Sprint(os.Getuid()), "mssi"); d.runtime != want {
		t.Errorf("runtime = %q, want %q", d.runtime, want)
	}
}

func TestXDGDirsCreatesDirectories(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "c"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(tmp, "s"))
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(tmp, "r"))
	d := newDirs()
	if err := d.ensure(); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{d.config, d.state, d.runtime} {
		if st, err := os.Stat(p); err != nil || !st.IsDir() {
			t.Fatalf("%s not created: %v", p, err)
		}
	}
	if st, err := os.Stat(d.runtime); err != nil || st.Mode().Perm() != 0o700 {
		t.Fatalf("runtime mode = %v, %v", st.Mode().Perm(), err)
	}
}

func TestHistoryFileRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history", "id.prompt")
	if got := loadHistory(path); got != nil {
		t.Fatalf("missing file should load empty, got %v", got)
	}
	if err := writeHistory(path, []string{"hello", "second line", " hello "}); err != nil {
		t.Fatal(err)
	}
	want := []string{"hello", "second line", " hello "}
	got := loadHistory(path)
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("got %q, want %q", got, want)
	}
	if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("history file mode = %v, %v", st.Mode().Perm(), err)
	}
}

func historyApp(t *testing.T) *App {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "c"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(tmp, "s"))
	app := testApp()
	app.dirs = newDirs()
	app.devKey = "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f"
	return app
}

func TestHistoryNavigation(t *testing.T) {
	app := historyApp(t)
	s := app.slots[0]
	s.histFile(t, "one", "two", "three")

	app.historyMove(1)
	if got := string(app.input); got != "three" {
		t.Fatalf("first up = %q, want three", got)
	}
	app.historyMove(1)
	app.historyMove(1)
	if got := string(app.input); got != "one" {
		t.Fatalf("third up = %q, want one", got)
	}
	app.historyMove(1) // already at the oldest
	if got := string(app.input); got != "one" {
		t.Fatalf("past the oldest = %q, want one", got)
	}
	app.historyMove(-1)
	if got := string(app.input); got != "two" {
		t.Fatalf("down = %q, want two", got)
	}
	app.historyMove(-1)
	app.historyMove(-1)
	if got := string(app.input); got != "" {
		t.Fatalf("past the newest = %q, want the empty draft", got)
	}
	app.historyMove(-1)
	if got := string(app.input); got != "" {
		t.Fatalf("down at the draft = %q, want empty", got)
	}
}

func TestHistoryDraftRestored(t *testing.T) {
	app := historyApp(t)
	app.slots[0].histFile(t, "old")
	app.input = []rune("half typed")
	app.curPos = len(app.input)

	app.historyMove(1)
	if got := string(app.input); got != "old" {
		t.Fatalf("up = %q, want old", got)
	}
	app.historyMove(-1)
	if got := string(app.input); got != "half typed" {
		t.Fatalf("down = %q, want the draft", got)
	}
}

func TestHistorySavedOnSubmit(t *testing.T) {
	app := historyApp(t)
	app.cur = 0
	app.slots[0].histSource = app.devKey
	app.input = []rune("c")
	app.curPos = 1
	app.submit()

	if len(app.slots[0].hist) != 1 || app.slots[0].hist[0] != "c" {
		t.Fatalf("history = %v", app.slots[0].hist)
	}
	path := app.dirs.stateFile(app.devKey, "prompt", app.devKey)
	got := loadHistory(path)
	if len(got) != 1 || got[0] != "c" {
		t.Fatalf("file = %v", got)
	}
	if app.slots[0].histPos != 0 {
		t.Fatalf("histPos = %d after submit", app.slots[0].histPos)
	}
}

func TestHistorySkipsConsecutiveDuplicates(t *testing.T) {
	app := historyApp(t)
	app.cur = 0
	app.slots[0].histSource = app.devKey
	for _, text := range []string{"x", "x", "y", "x"} {
		app.input = []rune(text)
		app.curPos = len(app.input)
		app.submit()
	}

	want := []string{"x", "y", "x"}
	if strings.Join(app.slots[0].hist, "|") != strings.Join(want, "|") {
		t.Fatalf("history = %v, want %v", app.slots[0].hist, want)
	}
	if got := loadHistory(app.dirs.stateFile(app.devKey, "prompt", app.devKey)); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("file = %v, want %v", got, want)
	}

	// Up-arrow walks the recorded history: the consecutive repeat is gone.
	app.input = nil
	app.curPos = 0
	app.historyMove(1)
	if got := string(app.input); got != "x" {
		t.Fatalf("up = %q, want x", got)
	}
	app.historyMove(1)
	if got := string(app.input); got != "y" {
		t.Fatalf("second up = %q, want y", got)
	}
}

func TestHistoryNotSavedWhenEmpty(t *testing.T) {
	app := historyApp(t)
	app.cur = 0
	app.slots[0].histSource = app.devKey
	app.submit()
	if len(app.slots[0].hist) != 0 {
		t.Fatalf("empty input must not be recorded: %v", app.slots[0].hist)
	}
	if got := loadHistory(app.dirs.stateFile(app.devKey, "prompt", app.devKey)); len(got) != 0 {
		t.Fatalf("file = %v", got)
	}
}

func TestHistoryReloadedOnOpen(t *testing.T) {
	app := historyApp(t)
	app.contacts = []contact{{Name: "bob", Pub: pub(7)}}
	id := "0707070707070707070707070707070707070707070707070707070707070707"
	if err := writeHistory(app.dirs.stateFile(app.devKey, "prompt", id), []string{"hi bob"}); err != nil {
		t.Fatal(err)
	}

	app.command("o bob")
	if app.cur == 0 || app.slots[app.cur].target == nil {
		t.Fatal("bob did not open")
	}
	slot := app.slots[app.cur]
	if slot.histSource != id {
		t.Fatalf("histSource = %q, want %q", slot.histSource, id)
	}
	if len(slot.hist) != 1 || slot.hist[0] != "hi bob" {
		t.Fatalf("history = %v", slot.hist)
	}
}

func TestPromptHistoryLimit(t *testing.T) {
	app := historyApp(t)
	app.cur = 0
	app.slots[0].histSource = app.devKey
	for i := 0; i < maxPromptHistory+5; i++ {
		text := fmt.Sprintf("cmd %d", i)
		app.input = []rune(text)
		app.curPos = len(app.input)
		app.submit()
	}

	if len(app.slots[0].hist) != maxPromptHistory {
		t.Fatalf("history = %d entries, want %d", len(app.slots[0].hist), maxPromptHistory)
	}
	if got := app.slots[0].hist[0]; got != "cmd 5" {
		t.Fatalf("oldest kept = %q, want cmd 5", got)
	}
	file := loadHistory(app.dirs.stateFile(app.devKey, "prompt", app.devKey))
	if len(file) != maxPromptHistory || file[0] != "cmd 5" {
		t.Fatalf("file = %d entries, first %q", len(file), file[0])
	}
}

func TestPromptHistoryLoadTrims(t *testing.T) {
	path := filepath.Join(t.TempDir(), "h.prompt")
	var lines []string
	for i := 0; i < maxPromptHistory+20; i++ {
		lines = append(lines, fmt.Sprintf("line %d", i))
	}
	if err := writeHistory(path, lines); err != nil {
		t.Fatal(err)
	}
	got := loadHistory(path)
	if len(got) != maxPromptHistory || got[0] != "line 20" {
		t.Fatalf("loaded %d entries, first %q", len(got), got[0])
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(raw), "\n"); n != maxPromptHistory {
		t.Fatalf("file has %d lines, want %d", n, maxPromptHistory)
	}
}

func TestNoteStateErrReportsAgainAfterRecovery(t *testing.T) {
	app := testApp()
	err := fmt.Errorf("disk full")
	app.noteStateErr(err)
	app.noteStateErr(nil)
	app.noteStateErr(err)
	got := strings.Join(app.slots[0].texts(), "\n")
	if n := strings.Count(got, "disk full"); n != 2 {
		t.Fatalf("error reported %d times, want once before and once after recovery: %q", n, got)
	}
}

// histFile seeds a slot with in-memory history.
func (s *slot) histFile(t *testing.T, entries ...string) {
	t.Helper()
	s.hist = entries
}

func TestCorruptPromptHistoryQuarantined(t *testing.T) {
	app, src := stateApp(t)
	path := app.dirs.stateFile(app.devKey, "prompt", src)
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
	app.loadHistorySource(app.slots[1].source, src)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("unreadable prompt file still present: %v", err)
	}
	base := filepath.Base(path)
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	backup := ""
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), base+".") {
			backup = filepath.Join(filepath.Dir(path), e.Name())
		}
	}
	if backup == "" {
		t.Fatal("corrupt prompt file was not renamed")
	}
	ctl := strings.Join(app.slots[0].texts(), "|")
	if !strings.Contains(ctl, "WARN state corrupted state file") || !strings.Contains(ctl, backup) {
		t.Fatalf("control slot = %q, want corruption warning naming backup", ctl)
	}
	app.slots[1].histSource = src
	app.recordHistory(app.slots[1], "fresh")
	if got := loadHistory(path); len(got) != 1 || got[0] != "fresh" {
		t.Fatalf("fresh prompt history = %v, want [fresh]", got)
	}
}
