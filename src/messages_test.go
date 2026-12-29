package main

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/OwlShack/meshcore-go"
	"github.com/OwlShack/meshcore-go/companion"
	"github.com/gdamore/tcell/v2"
)

// stateApp is an app with XDG state under a temp dir and one channel slot.
func stateApp(t *testing.T) (*App, string) {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("XDG_STATE_HOME", filepath.Join(tmp, "state"))
	app := testApp()
	app.dirs = newDirs()
	app.devKey = "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f"
	psk := []byte("0123456789abcdef")
	app.channels = []chanInfo{{Idx: 0, Name: "Public", PSK: psk}}
	app.slots[1].target = &target{kind: "channel", name: "Public", chIdx: 0}
	src := hex.EncodeToString(psk)
	app.loadSourceState(app.slots[1].source, src)
	return app, src
}

// reload builds a second app on the same state and opens the same slot.
func reloadState(t *testing.T, app *App, src string) *App {
	t.Helper()
	next := testApp()
	next.dirs = app.dirs
	next.devKey = app.devKey
	next.channels = app.channels
	next.slots[1].target = app.slots[1].target
	next.loadSourceState(next.slots[1].source, src)
	return next
}

func mustReadMessages(t *testing.T, path string) []*message {
	t.Helper()
	msgs, err := readMessages(path)
	if err != nil {
		t.Fatal(err)
	}
	return msgs
}

func TestMessagesRoundTrip(t *testing.T) {
	app, src := stateApp(t)
	app.addMsg(1, &message{Timestamp: 1700000000, Sender: "bob", Message: "hello", Scope: "tartu", Reps: 2})
	app.addMsg(1, &message{Timestamp: 1700000005, Sender: "me", Message: "hi bob", Reps: 3})
	app.addMsg(1, &message{Timestamp: 1700000010, Sender: "bob", Message: "no scope here"})

	got := reloadState(t, app, src)
	want := []string{
		app.slots[1].texts()[0],
		app.slots[1].texts()[1],
		app.slots[1].texts()[2],
	}
	if strings.Join(got.slots[1].texts(), "\n") != strings.Join(want, "\n") {
		t.Fatalf("restored lines = %q, want %q", got.slots[1].texts(), want)
	}
	metas := []string{
		got.slots[1].lines[0].meta(),
		got.slots[1].lines[1].meta(),
		got.slots[1].lines[2].meta(),
	}
	wantMeta := []string{"2r tartu", "3r", ""}
	if strings.Join(metas, "|") != strings.Join(wantMeta, "|") {
		t.Fatalf("restored metadata = %q, want %q", metas, wantMeta)
	}
}

// A JSON null entry in persisted history is skipped instead of becoming a nil
// message that panics when rendered.
func TestReadMessagesSkipsNullEntries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "messages")
	writeFile(t, path, `[null,{"message":"hi","sender":"bob","timestamp":100},null]`)
	msgs := mustReadMessages(t, path)
	if len(msgs) != 1 || msgs[0] == nil || msgs[0].Message != "hi" {
		t.Fatalf("messages = %+v, want only the non-null entry", msgs)
	}
}

// TestMessageConfirmFieldPersists: plain contact chat own lines store the evidence
// fields that can confirm them so they stay dim after reload; request echoes
// without a confirmation path omit the list.
func TestMessageConfirmFieldPersists(t *testing.T) {
	app, src := stateApp(t)
	app.slots[1].target = &target{kind: contactKind, name: "bob", prefix: [6]byte{2, 2, 2, 2, 2, 2}}
	app.addMsg(1, &message{
		Timestamp: 1700000000, Sender: "me", Message: "hi", Own: true,
		Confirm: []string{confirmAck},
	})
	app.addMsg(1, &message{Timestamp: 1700000001, Sender: "me", Message: "!status", Own: true})
	raw, err := os.ReadFile(app.dirs.stateFile(app.devKey, "messages", src))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `{"confirm":["ack"],"message":"hi"`) {
		t.Fatalf("history JSON lacks sorted confirm field: %s", raw)
	}
	if strings.Contains(string(raw), `"confirm":["ack"],"message":"!status"`) {
		t.Fatalf("request echo must not carry an ACK expectation: %s", raw)
	}
	got := reloadState(t, app, src)
	if !got.slots[1].lines[0].unconfirmed() {
		t.Fatal("plain contact chat must still be unconfirmed after reload")
	}
	if got.slots[1].lines[1].unconfirmed() {
		t.Fatal("request echo must not be unconfirmed after reload")
	}
}

// TestConfirmEvidenceAny: any listed confirmation field clears unconfirmed.
func TestConfirmEvidenceAny(t *testing.T) {
	line := func(m *message) *line { return &line{msg: m} }
	ch := &message{Own: true, Confirm: []string{confirmObs, confirmReps}}
	if !line(ch).unconfirmed() {
		t.Fatal("channel send with no evidence must be unconfirmed")
	}
	ch.Obs = 1
	if line(ch).unconfirmed() {
		t.Fatal("observer evidence must confirm channel send")
	}
	ch.Obs, ch.Reps = 0, 1
	if line(ch).unconfirmed() {
		t.Fatal("repeat evidence must confirm channel send")
	}
	ack := &message{Own: true, Confirm: []string{confirmAck}}
	if !line(ack).unconfirmed() {
		t.Fatal("unacked contact chat must be unconfirmed")
	}
	ack.Ack = true
	if line(ack).unconfirmed() {
		t.Fatal("ACK must confirm contact chat")
	}
	reply := &message{Own: true, Confirm: []string{confirmReply}}
	if !line(reply).unconfirmed() {
		t.Fatal("unreplied request must be unconfirmed")
	}
	reply.Reply = true
	if line(reply).unconfirmed() {
		t.Fatal("reply must confirm request")
	}
	none := &message{Own: true}
	if line(none).unconfirmed() {
		t.Fatal("empty confirm list must never dim")
	}
}

func TestMessageMetaUpdatesPersist(t *testing.T) {
	app, src := stateApp(t)
	l := app.addMsg(1, &message{Timestamp: 100, Sender: "me", Message: "hi bob"})
	app.markAck(l, 9)
	app.ackConfirmed(9)

	rec := app.chanRec(chanKey{ch: 0, ts: 100, sender: "me", text: "hi bob"})
	rec.line = l
	rec.scope = "tartu"
	app.applyChanRec(rec)

	got := reloadState(t, app, src)
	if m := got.slots[1].lines[0].meta(); m != "tartu A" {
		t.Fatalf("restored meta = %q", m)
	}
}

// Consecutive duplicates persist dup, keep the first timestamp and render as
// Nx after reload.
func TestConsecutiveDupPersists(t *testing.T) {
	app, src := stateApp(t)
	app.addMsg(1, &message{Timestamp: 100, Sender: "bob", Message: "hi"})
	app.addMsg(1, &message{Timestamp: 105, Sender: "bob", Message: "hi"})
	app.addMsg(1, &message{Timestamp: 103, Sender: "bob", Message: "hi"})

	lines := app.slots[1].lines
	if len(lines) != 1 {
		t.Fatalf("lines = %d, want one merged line", len(lines))
	}
	l := lines[0]
	if len(l.msg.Dup) != 2 || l.msg.Timestamp != 100 || l.meta() != "3x" {
		t.Fatalf("line = %+v meta %q, want dup 3 and first timestamp 100", l.msg, l.meta())
	}
	if l.text != chatLine(100, "bob", "hi") {
		t.Fatalf("line text = %q, want first timestamp kept", l.text)
	}
	raw, err := os.ReadFile(app.dirs.stateFile(app.devKey, "messages", src))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `{"dup":[105,103],"message":"hi"`) ||
		strings.Contains(string(raw), `"timestamps"`) {
		t.Fatalf("history JSON lacks sorted dup timestamps list or has timestamps key: %s", raw)
	}

	got := reloadState(t, app, src)
	if n := len(got.slots[1].lines); n != 1 {
		t.Fatalf("restored lines = %d, want one", n)
	}
	if rl := got.slots[1].lines[0]; len(rl.msg.Dup) != 2 || rl.meta() != "3x" || rl.msg.Timestamp != 100 {
		t.Fatalf("restored line = %+v meta %q, want dup 3 rendered 3x", rl.msg, rl.meta())
	}
	// A sighting of any already merged timestamp does not increment dup; a new
	// timestamp does.
	got.addMsg(1, &message{Timestamp: 105, Sender: "bob", Message: "hi"})
	if rl := got.slots[1].lines[0]; len(rl.msg.Dup) != 2 || rl.meta() != "3x" {
		t.Fatalf("already merged timestamp changed dup: %+v meta %q", rl.msg, rl.meta())
	}
	got.addMsg(1, &message{Timestamp: 110, Sender: "bob", Message: "hi"})
	if rl := got.slots[1].lines[0]; len(rl.msg.Dup) != 3 || rl.meta() != "4x" {
		t.Fatalf("new timestamp did not advance dup: %+v meta %q", rl.msg, rl.meta())
	}
}

func TestMessagesAndPromptUseDifferentFiles(t *testing.T) {
	app, src := stateApp(t)
	app.addMsg(1, &message{Timestamp: 100, Sender: "bob", Message: "hi"})
	app.recordHistory(app.slots[1], "typed line")

	prompt := app.dirs.stateFile(app.devKey, "prompt", src)
	msgs := app.dirs.stateFile(app.devKey, "messages", src)
	if prompt == msgs {
		t.Fatalf("prompt and message files collide: %q", prompt)
	}
	if got := loadHistory(prompt); len(got) != 1 || got[0] != "typed line" {
		t.Fatalf("prompt file = %v", got)
	}
	if got := mustReadMessages(t, msgs); len(got) != 1 || got[0].Message != "hi" || got[0].Sender != "bob" {
		t.Fatalf("message file = %+v", got)
	}
}

// TestCtrlLClearsViewKeepsHistory: ctrl+l clears only the active slot's
// visible lines; persisted message and prompt history stay intact, new lines
// append after the clear, and reopening the slot restores everything.
func TestCtrlLClearsViewKeepsHistory(t *testing.T) {
	app, src := stateApp(t)
	app.addMsg(1, &message{Timestamp: 100, Sender: "bob", Message: "one"})
	app.addMsg(1, &message{Timestamp: 101, Sender: "bob", Message: "two"})
	app.recordHistory(app.slots[1], "remember")
	app.slots[2].target = &target{kind: channelKind, name: "other", chIdx: 1}
	app.addMsg(2, &message{Timestamp: 102, Sender: "carol", Message: "elsewhere"})
	app.cur = 1

	app.handleKey(key(tcell.KeyCtrlL, 0, 0))
	if len(app.slots[1].lines) != 0 {
		t.Fatalf("cleared slot lines = %q", app.slots[1].texts())
	}
	if len(app.slots[2].lines) != 1 {
		t.Fatalf("other slot cleared: %q", app.slots[2].texts())
	}
	if got := len(mustReadMessages(t, app.dirs.stateFile(app.devKey, "messages", src))); got != 2 {
		t.Fatalf("clearing changed persisted history: %d entries", got)
	}
	if len(app.slots[1].hist) != 1 || app.slots[1].hist[0] != "remember" {
		t.Fatalf("prompt history changed: %q", app.slots[1].hist)
	}

	// New messages after the clear are visible and still append to history.
	app.addMsg(1, &message{Timestamp: 103, Sender: "bob", Message: "three"})
	if lines := app.slots[1].texts(); len(lines) != 1 || !strings.HasSuffix(lines[0], "bob three") {
		t.Fatalf("visible after clear = %q", lines)
	}
	msgs := mustReadMessages(t, app.dirs.stateFile(app.devKey, "messages", src))
	if len(msgs) != 3 || msgs[0].Message != "one" || msgs[1].Message != "two" || msgs[2].Message != "three" {
		t.Fatalf("persisted after clear = %+v", msgs)
	}

	// Closing and reopening restores full history and prompt history.
	app.closeSlot(1)
	app.openChannel(0)
	got := app.slots[1].texts()
	if len(got) != 3 || !strings.HasSuffix(got[0], "bob one") ||
		!strings.HasSuffix(got[1], "bob two") || !strings.HasSuffix(got[2], "bob three") {
		t.Fatalf("reopened lines = %q", got)
	}
	if len(app.slots[1].hist) != 1 || app.slots[1].hist[0] != "remember" {
		t.Fatalf("reopened prompt history = %q", app.slots[1].hist)
	}
}

func TestMessageJSONSchema(t *testing.T) {
	app, src := stateApp(t)
	app.addMsg(1, &message{
		Timestamp: 1700000000,
		Sender:    "bob",
		Message:   "hi there",
		Reps:      2, Obs: 3, Ack: true, Scope: "#tartu", Queue: true, Own: true,
		Confirm: []string{confirmAck}, Reply: true,
	})
	app.addMsg(1, &message{Timestamp: 1700000005, Sender: "carol", Message: "broker only"})

	path := app.dirs.stateFile(app.devKey, "messages", src)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var got []map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	first := got[0]
	if first["timestamp"] != float64(1700000000) || first["sender"] != "bob" || first["message"] != "hi there" {
		t.Fatalf("fields = %+v", first)
	}
	if _, ok := first["meta"]; ok {
		t.Fatalf("message must be flat, found meta: %+v", first)
	}
	if first["scope"] != "#tartu" ||
		first["reps"] != float64(2) || first["obs"] != float64(3) || first["ack"] != true ||
		first["queue"] != true || first["own"] != true || first["reply"] != true {
		t.Fatalf("fields = %+v", first)
	}
	wantJSON := `{"ack":true,"confirm":["ack"],"message":"hi there","obs":3,"own":true,"queue":true,"reply":true,"reps":2,"scope":"#tartu","sender":"bob","timestamp":1700000000}`
	if !strings.Contains(string(raw), wantJSON) {
		t.Fatalf("object JSON = %s, want keys sorted: %s", raw, wantJSON)
	}
	if strings.Contains(string(raw), `"hops"`) {
		t.Fatalf("message history still contains hops: %s", raw)
	}
	// A message only seen on MQTT has no queue key.
	second := got[1]
	if _, ok := second["queue"]; ok {
		t.Fatalf("live message has queued: %+v", second)
	}

	back := mustReadMessages(t, path)
	if back[0].Reps != 2 || back[1].Reps != 0 {
		t.Fatalf("reps lost in round trip: %+v", back)
	}
}

func TestMalformedMessagesFile(t *testing.T) {
	app, src := stateApp(t)
	path := app.dirs.stateFile(app.devKey, "messages", src)
	writeFile(t, path, "{not json")
	if _, err := readMessages(path); err == nil {
		t.Fatal("malformed file must return an error")
	}

	app.loadSourceMessages(app.slots[1].source)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("corrupt file still at original path: %v", err)
	}
	base := filepath.Base(path)
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	var backup string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), base+".") {
			backup = filepath.Join(filepath.Dir(path), e.Name())
		}
	}
	if backup == "" {
		t.Fatal("corrupt state file was not renamed")
	}
	if filepath.Base(backup) != base+backupSuffix {
		t.Fatalf("backup name = %q, want %q", filepath.Base(backup), base+backupSuffix)
	}
	if data, err := os.ReadFile(backup); err != nil || string(data) != "{not json" {
		t.Fatalf("backup content = %q, %v", data, err)
	}
	ctl := strings.Join(app.slots[0].texts(), "|")
	if !strings.Contains(ctl, "WARN state corrupted state file") || !strings.Contains(ctl, backup) {
		t.Fatalf("control slot = %q, want corruption warning naming backup", ctl)
	}

	// A second corruption overwrites the same backup: still exactly one.
	writeFile(t, path, "{broken again")
	app.loadSourceMessages(app.slots[1].source)
	if data, err := os.ReadFile(backup); err != nil || string(data) != "{broken again" {
		t.Fatalf("backup was not overwritten: %q, %v", data, err)
	}

	// A fresh state file can now be written.
	app.addMsg(1, &message{Timestamp: 100, Sender: "bob", Message: "fresh"})
	msgs := mustReadMessages(t, path)
	if len(msgs) != 1 || msgs[0].Message != "fresh" {
		t.Fatalf("new state file = %+v, want fresh message", msgs)
	}
}

// TestWarnStateBackups: startup warns about every leftover .backup file in the
// state directory, and only about those.
func TestWarnStateBackups(t *testing.T) {
	app, _ := stateApp(t)
	dir := app.dirs.state
	writeFile(t, filepath.Join(dir, "abc"+backupSuffix), "old")
	writeFile(t, filepath.Join(dir, "def"), "live")

	app.warnStateBackups()
	ctl := strings.Join(app.slots[0].texts(), "|")
	if !strings.Contains(ctl, "abc"+backupSuffix) {
		t.Fatalf("control slot = %q, want backup warning", ctl)
	}
	if strings.Contains(ctl, "def") {
		t.Fatalf("control slot = %q, mentions a live state file", ctl)
	}
}

func countMessages(s *slot) int {
	n := 0
	for _, l := range s.lines {
		if l.msg != nil {
			n++
		}
	}
	return n
}

func TestMessageHistoryLimit(t *testing.T) {
	app, src := stateApp(t)
	for i := 0; i < maxMessageHistory+5; i++ {
		app.addMsg(1, &message{Timestamp: uint32(1700000000 + i), Sender: "bob", Message: fmt.Sprintf("m%d", i)})
	}
	if n := countMessages(app.slots[1]); n != maxMessageHistory {
		t.Fatalf("in-memory messages = %d, want %d", n, maxMessageHistory)
	}
	if got := app.slots[1].lines[0].msg.Message; got != "m5" {
		t.Fatalf("oldest kept = %q, want m5", got)
	}
	msgs := mustReadMessages(t, app.dirs.stateFile(app.devKey, "messages", src))
	if len(msgs) != maxMessageHistory || msgs[0].Message != "m5" {
		t.Fatalf("file = %d entries, first %q", len(msgs), msgs[0].Message)
	}
}

func TestMessageHistoryEmptyWriteClearsStaleFile(t *testing.T) {
	app, src := stateApp(t)
	app.addMsg(1, &message{Timestamp: 1700000000, Sender: "bob", Message: "hello"})
	path := app.dirs.stateFile(app.devKey, "messages", src)
	if got := mustReadMessages(t, path); len(got) != 1 {
		t.Fatalf("initial file entries = %d, want 1", len(got))
	}

	app.slots[1].lines = nil
	app.saveSourceMessages(app.slots[1].source)
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "[]" {
		t.Fatalf("empty history file = %q, want []", string(b))
	}
	if next := reloadState(t, app, src); len(next.slots[1].lines) != 0 {
		t.Fatalf("reloaded lines = %q, want none", next.slots[1].texts())
	}
}

func TestMessageHistoryLoadTrims(t *testing.T) {
	app, src := stateApp(t)
	path := app.dirs.stateFile(app.devKey, "messages", src)
	var msgs []*message
	for i := 0; i < maxMessageHistory+10; i++ {
		msgs = append(msgs, &message{Timestamp: uint32(1700000000 + i), Sender: "bob", Message: fmt.Sprintf("m%d", i)})
	}
	if err := writeMessages(path, msgs); err != nil {
		t.Fatal(err)
	}

	next := reloadState(t, app, src)
	if n := countMessages(next.slots[1]); n != maxMessageHistory {
		t.Fatalf("loaded messages = %d, want %d", n, maxMessageHistory)
	}
	if got := next.slots[1].lines[0].msg.Message; got != "m10" {
		t.Fatalf("oldest loaded = %q, want m10", got)
	}
	if got := mustReadMessages(t, path); len(got) != maxMessageHistory || got[0].Message != "m10" {
		t.Fatalf("file not trimmed: %d entries, first %q", len(got), got[0].Message)
	}
}

// fakeCompanion answers every command with RESP_OK and records the payloads.
func fakeCompanion(t *testing.T) (*Link, func() [][]byte) {
	t.Helper()
	host, dev := net.Pipe()
	link := NewLink(host)
	go link.Run()
	var mu sync.Mutex
	var got [][]byte
	go func() {
		parser := companion.NewFrameParser()
		buf := make([]byte, 512)
		for {
			n, err := dev.Read(buf)
			if err != nil {
				return
			}
			for _, f := range parser.Feed(buf[:n]) {
				mu.Lock()
				got = append(got, append([]byte(nil), f.Data...))
				mu.Unlock()
				switch {
				case len(f.Data) > 0 && f.Data[0] == companion.CmdSendTxtMsg:
					// contact sends are answered with the 10-byte SENT frame.
					sent := []byte{companion.RespSent, 0, 0, 0, 0, 0, 0, 0, 0, 0}
					dev.Write(mustFrame(companion.FrameTypeIncoming, sent))
				case len(f.Data) > 0 && f.Data[0] == companion.CmdSyncNextMessage:
					dev.Write(mustFrame(companion.FrameTypeIncoming, []byte{companion.RespNoMoreMessages}))
				default:
					dev.Write(mustFrame(companion.FrameTypeIncoming, []byte{companion.RespOk}))
				}
			}
		}
	}()
	t.Cleanup(func() {
		host.Close()
		dev.Close()
	})
	return link, func() [][]byte {
		mu.Lock()
		defer mu.Unlock()
		return append([][]byte(nil), got...)
	}
}

func waitCommands(t *testing.T, cmds func() [][]byte, n int) [][]byte {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if got := cmds(); len(got) >= n {
			return got
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %d commands, got %d", n, len(cmds()))
	return nil
}

func scopeTestApp(t *testing.T) (*App, func() [][]byte) {
	t.Helper()
	link, cmds := fakeCompanion(t)
	app := testApp()
	app.link = link
	app.channels = []chanInfo{
		{Idx: 0, Name: "Public"},
		{Idx: 1, Name: "KVLT"},
		{Idx: 2, Name: "mesh"},
		{Idx: 3, Name: "other"},
	}
	app.scopes = &scopeConfig{byChan: map[string]string{
		"Public": "",
		"KVLT":   "#tartu",
		"mesh":   "#ee",
	}}
	key := meshcore.DeriveRegionKey("#ee")
	app.defScope = "#ee"
	app.defKey = key[:]
	return app, cmds
}

func TestSetSendScope(t *testing.T) {
	app, cmds := scopeTestApp(t)

	set, err := app.setSendScope(1) // KVLT -> #tartu, differs from default
	if err != nil || !set {
		t.Fatalf("set/unscoped scope: %v %v", set, err)
	}
	key := meshcore.DeriveRegionKey("#tartu")
	cmd := waitCommands(t, cmds, 1)[0]
	want := append([]byte{companion.CmdSetFloodScopeKey, 0}, key[:]...)
	if string(cmd) != string(want) {
		t.Fatalf("scope command = %x, want %x", cmd, want)
	}

	set, err = app.setSendScope(0) // Public -> unscoped
	if err != nil || !set {
		t.Fatalf("unscoped: %v %v", set, err)
	}
	cmd = cmds()[1]
	if string(cmd) != string([]byte{companion.CmdSetFloodScopeKey, 1}) {
		t.Fatalf("unscoped command = %x", cmd)
	}

	// mesh uses the device default scope, other has no assignment: no command.
	if set, err := app.setSendScope(2); err != nil || set {
		t.Fatalf("default scope must not be set: %v %v", set, err)
	}
	if set, err := app.setSendScope(3); err != nil || set {
		t.Fatalf("unassigned channel must not be set: %v %v", set, err)
	}
	if n := len(cmds()); n != 2 {
		t.Fatalf("commands = %d, want 2", n)
	}

	app.clearSendScope()
	cmd = cmds()[2]
	if string(cmd) != string([]byte{companion.CmdSetFloodScopeKey, 0}) {
		t.Fatalf("clear command = %x", cmd)
	}
}

func TestSetSendScopeUnscopedDefault(t *testing.T) {
	app, cmds := scopeTestApp(t)
	app.defScope = "" // device sends unscoped anyway
	app.defKey = nil
	set, err := app.setSendScope(0)
	if err != nil || set {
		t.Fatalf("unscoped default must not set an override: %v %v", set, err)
	}
	if n := len(cmds()); n != 0 {
		t.Fatalf("commands = %d, want 0", n)
	}
}

func TestChannelSendAppliesScopeAndClears(t *testing.T) {
	app, cmds := scopeTestApp(t)
	app.slots[1].target = &target{kind: "channel", name: "KVLT", chIdx: 1}
	app.send(1, "hi")

	got := waitCommands(t, cmds, 3)
	if got[0][0] != companion.CmdSetFloodScopeKey || len(got[0]) != 18 {
		t.Fatalf("first command = %x, want the scope key", got[0])
	}
	if got[1][0] != companion.CmdSendChannelTxtMsg {
		t.Fatalf("second command = %x, want the channel send", got[1])
	}
	if string(got[2]) != string([]byte{companion.CmdSetFloodScopeKey, 0}) {
		t.Fatalf("third command = %x, want the scope clear", got[2])
	}
}

func TestChannelSendUsesScopeOverride(t *testing.T) {
	app, cmds := scopeTestApp(t)
	app.slots[1].target = &target{kind: "channel", name: "KVLT", chIdx: 1}
	app.slots[1].scope = "" // ctrl+s override: unscoped
	app.slots[1].scopeSet = true
	app.send(1, "hi")

	got := waitCommands(t, cmds, 3)
	if string(got[0]) != string([]byte{companion.CmdSetFloodScopeKey, 1}) {
		t.Fatalf("first command = %x, want the unscoped override", got[0])
	}
	if got[1][0] != companion.CmdSendChannelTxtMsg {
		t.Fatalf("second command = %x, want the channel send", got[1])
	}
	if string(got[2]) != string([]byte{companion.CmdSetFloodScopeKey, 0}) {
		t.Fatalf("third command = %x, want the scope clear", got[2])
	}
}

func TestRFRequestWaitsForSendLock(t *testing.T) {
	app, cmds := scopeTestApp(t)
	app.sendMu.Lock()
	done := make(chan error, 1)
	go func() {
		_, err := app.rfRequest([]byte{companion.CmdLogout}, time.Second, companion.RespOk, companion.RespErr)
		done <- err
	}()
	select {
	case err := <-done:
		app.sendMu.Unlock()
		t.Fatalf("rfRequest returned while send lock held: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	if got := len(cmds()); got != 0 {
		app.sendMu.Unlock()
		t.Fatalf("request command sent while send lock held: %d", got)
	}
	app.sendMu.Unlock()
	if err := <-done; err != nil {
		t.Fatalf("rfRequest error = %v", err)
	}
	if got := waitCommands(t, cmds, 1); len(got) != 1 {
		t.Fatalf("commands = %d, want 1", len(got))
	}
}

func TestChannelSendDefaultScopeNoCommands(t *testing.T) {
	app, cmds := scopeTestApp(t)
	app.slots[1].target = &target{kind: "channel", name: "mesh", chIdx: 2}
	app.send(1, "hi")

	got := waitCommands(t, cmds, 1)
	if got[0][0] != companion.CmdSendChannelTxtMsg {
		t.Fatalf("command = %x, want the channel send directly", got[0])
	}
	drainPost(t, app) // echo is posted after the request; no extra commands follow
	if n := len(cmds()); n != 1 {
		t.Fatalf("extra commands = %d", n-1)
	}
}

// TestChannelSendScopeClearFailureReported: a failed temporary-scope clear is
// logged as a WARN while the send itself remains successful.
func TestChannelSendScopeClearFailureReported(t *testing.T) {
	host, dev := net.Pipe()
	t.Cleanup(func() { host.Close(); dev.Close() })
	link := NewLink(host)
	go link.Run()
	var mu sync.Mutex
	var got [][]byte
	go func() {
		parser := companion.NewFrameParser()
		buf := make([]byte, 512)
		for {
			n, err := dev.Read(buf)
			if err != nil {
				return
			}
			for _, f := range parser.Feed(buf[:n]) {
				mu.Lock()
				got = append(got, append([]byte(nil), f.Data...))
				mu.Unlock()
				if len(f.Data) == 2 && f.Data[0] == companion.CmdSetFloodScopeKey && f.Data[1] == 0 {
					dev.Write(mustFrame(companion.FrameTypeIncoming,
						companion.ErrResponse{HasErrorCode: true, ErrorCode: companion.ErrCodeIllegalArg}.ToBytes()))
					continue
				}
				dev.Write(mustFrame(companion.FrameTypeIncoming, []byte{companion.RespOk}))
			}
		}
	}()
	app := testApp()
	app.link = link
	app.channels = []chanInfo{{Idx: 0, Name: "Public"}, {Idx: 1, Name: "KVLT"}}
	app.scopes = &scopeConfig{byChan: map[string]string{"KVLT": "#tartu"}}
	key := meshcore.DeriveRegionKey("#ee")
	app.defScope = "#ee"
	app.defKey = key[:]
	app.slots[1].target = &target{kind: "channel", name: "KVLT", chIdx: 1}
	app.send(1, "hi")

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(got)
		mu.Unlock()
		if n >= 3 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	mu.Lock()
	n := len(got)
	mu.Unlock()
	if n != 3 {
		t.Fatalf("commands = %d, want 3 (set, send, clear)", n)
	}
	for time.Now().Before(deadline) {
		select {
		case <-app.updates.wake:
			for _, f := range app.updates.take() {
				f()
			}
		case <-time.After(10 * time.Millisecond):
		}
		if strings.Contains(strings.Join(app.slots[0].texts(), "|"), "WARN scope clear failed:") {
			return
		}
	}
	t.Fatalf("control slot = %q, want scope clear warning", app.slots[0].texts())
}

// drainPost runs closures posted by a goroutine (send completion).
func drainPost(t *testing.T, app *App) { runUpdates(t, app) }

// TestOwnChannelMessageScope: our own channel messages record the scope they
// went out on, so the meta and the stored history show it.
func TestOwnChannelMessageScope(t *testing.T) {
	app, cmds := scopeTestApp(t)
	app.slots[1].target = &target{kind: "channel", name: "KVLT", chIdx: 1}

	app.send(1, "hi")
	waitCommands(t, cmds, 3)
	drainPost(t, app)
	last := app.slots[1].lines[len(app.slots[1].lines)-1]
	if last.msg == nil || last.msg.Scope != "#tartu" {
		t.Fatalf("own message scope = %+v, want #tartu", last.msg)
	}
	if got := last.meta(); got != "" {
		t.Fatalf("own meta without evidence = %q, want empty", got)
	}
	last.msg.Reps = 1
	if got := last.meta(); got != "1r #tartu" {
		t.Fatalf("own meta with repeat = %q, want the stored scope", got)
	}

	// ctrl+s override to unscoped: the message records no scope.
	app.slots[1].scope = ""
	app.slots[1].scopeSet = true
	app.send(1, "bye")
	waitCommands(t, cmds, 6)
	drainPost(t, app)
	last = app.slots[1].lines[len(app.slots[1].lines)-1]
	if last.msg == nil || last.msg.Scope != "" {
		t.Fatalf("unscoped override scope = %q, want none", last.msg.Scope)
	}

	// Device default channel: records the device's default scope name.
	app.slots[2].target = &target{kind: "channel", name: "mesh", chIdx: 2}
	app.send(2, "tere")
	waitCommands(t, cmds, 7)
	drainPost(t, app)
	last = app.slots[2].lines[len(app.slots[2].lines)-1]
	if last.msg == nil || last.msg.Scope != "#ee" {
		t.Fatalf("default scope = %q, want #ee", last.msg.Scope)
	}
}

// TestRequestLinesPersist: request-mode input echoes and replies/errors in a
// data slot are persisted to the slot's message history like chat messages.
func TestRequestLinesPersist(t *testing.T) {
	app, _ := stateApp(t)
	key := pub(9)
	app.self = "me"
	app.contacts = []contact{{Name: "rpt", Pub: key, Type: advTypeRepeater}}
	app.slots[1].target = &target{kind: contactKind, name: "rpt", prefix: [6]byte{9, 9, 9, 9, 9, 9}}
	app.slots[1].mode = modeRequest
	app.slots[1].lines = nil
	src := hex.EncodeToString(key[:])
	app.loadSourceState(app.slots[1].source, src)
	app.cur = 1

	app.input = []rune("zz") // unknown request: canonical echo line only
	app.curPos = 2
	app.submit()
	app.handlePush(companion.Response{
		Code: companion.PushStatusResponse,
		Data: companion.PushStatusResp{
			PubKeyPrefix: [6]byte{9, 9, 9, 9, 9, 9}, StatusData: []byte{1, 2, 3}},
	})

	want := app.slots[1].texts()
	back := reloadState(t, app, src)
	if strings.Join(back.slots[1].texts(), "|") != strings.Join(want, "|") {
		t.Fatalf("restored = %q, want %q", back.slots[1].texts(), want)
	}
	msgs := mustReadMessages(t, app.dirs.stateFile(app.devKey, "messages", src))
	if len(msgs) != 2 || msgs[0].Message != "!zz" || !msgs[0].Own ||
		msgs[1].Message != "010203" || msgs[1].Own {
		t.Fatalf("history = %+v", msgs)
	}
}

func TestSendFailureText(t *testing.T) {
	if got := sendFailureText(timeoutError{cmd: 0x03}); !strings.HasPrefix(got, "send result unknown: timeout waiting for reply") {
		t.Fatalf("timeout text = %q", got)
	}
	if got := sendFailureText(fmt.Errorf("scope: cannot resolve")); got != "not sent: scope: cannot resolve" {
		t.Fatalf("failure text = %q", got)
	}
}

func TestDupTimestampsCapped(t *testing.T) {
	app := testApp()
	app.slots[1].target = &target{kind: "channel", name: "Public"}
	for i := 0; i < 12; i++ {
		app.addMsg(1, &message{Timestamp: uint32(100 + i), Sender: "bob", Message: "hi"})
	}
	l := app.slots[1].lines[0]
	if len(l.msg.Dup) != maxDupTimes || l.msg.Dup[0] != 101 || l.msg.Dup[maxDupTimes-1] != 108 {
		t.Fatalf("dup list = %v, want 101..108", l.msg.Dup)
	}
	if got := l.meta(); got != "9x" {
		t.Fatalf("meta = %q, want 9x capped", got)
	}
	app.addMsg(1, &message{Timestamp: 200, Sender: "bob", Message: "hi"})
	if len(l.msg.Dup) != maxDupTimes || l.meta() != "9x" {
		t.Fatalf("after cap dup = %v meta = %q, want unchanged", l.msg.Dup, l.meta())
	}
}

func TestRapidSendsPreserveOrder(t *testing.T) {
	app, cmds := scopeTestApp(t)
	app.defScope = ""
	app.defKey = nil
	app.slots[1].target = &target{kind: channelKind, name: "Public", chIdx: 0}
	app.cur = 1
	app.send(1, "first")
	app.send(1, "second")
	got := waitCommands(t, cmds, 2)
	if !strings.Contains(string(got[0]), "first") || !strings.Contains(string(got[1]), "second") {
		t.Fatalf("commands out of order: %x %x", got[0], got[1])
	}
}
