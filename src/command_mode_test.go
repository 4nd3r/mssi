package main

import (
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
)

// Repeaters and sensors default to request mode; rooms and companions default
// to chat.
func TestContactCommandDefaults(t *testing.T) {
	app := testApp()
	app.contacts = []contact{
		{Name: "rep", Pub: pub(2), Type: advTypeRepeater},
		{Name: "sens", Pub: pub(3), Type: advTypeSensor},
		{Name: "room", Pub: pub(4), Type: advTypeRoom},
		{Name: "chat", Pub: pub(5), Type: advTypeChat},
	}
	for _, tc := range []struct {
		c    contact
		want int
	}{
		{app.contacts[0], modeRequest},
		{app.contacts[1], modeRequest},
		{app.contacts[2], modeChat},
		{app.contacts[3], modeChat},
	} {
		app.cur = 0
		app.openContact(tc.c)
		if got := app.slots[app.cur].mode; got != tc.want {
			t.Fatalf("%s: mode = %v, want %v", tc.c.Name, got, tc.want)
		}
	}
}

func TestCtrlSpaceTogglesMode(t *testing.T) {
	app := testApp()
	app.contacts = []contact{
		{Name: "room", Pub: pub(4), Type: advTypeRoom},
		{Name: "rep", Pub: pub(2), Type: advTypeRepeater},
	}
	app.openContact(app.contacts[0]) // room opens in slot 1, focused, in chat mode
	if got := app.prompt(); got != "1 M room> " {
		t.Fatalf("chat prompt = %q", got)
	}
	app.handleKey(key(tcell.KeyCtrlE, 0, tcell.ModCtrl))
	if got := app.prompt(); got != "1 M room! " {
		t.Fatalf("request prompt = %q", got)
	}
	app.handleKey(key(tcell.KeyCtrlE, 0, tcell.ModCtrl))
	if got := app.prompt(); got != "1 M room# " {
		t.Fatalf("command prompt = %q", got)
	}
	app.handleKey(key(tcell.KeyCtrlE, 0, tcell.ModCtrl))
	if got := app.prompt(); got != "1 M room> " {
		t.Fatalf("chat prompt after full cycle = %q", got)
	}

	// A repeater starts in request mode; ctrl+e cycles request <-> CLI.
	app.cur = 0
	app.openContact(app.contacts[1])
	if app.slots[app.cur].mode != modeRequest {
		t.Fatal("repeater must start in request mode")
	}
	app.handleKey(key(tcell.KeyCtrlE, 0, tcell.ModCtrl))
	if app.slots[app.cur].mode != modeCLI {
		t.Fatal("repeater must cycle to command mode")
	}
	app.handleKey(key(tcell.KeyCtrlE, 0, tcell.ModCtrl))
	if app.slots[app.cur].mode != modeRequest {
		t.Fatal("repeater must cycle back to request mode")
	}

	// The control slot toggles between app commands (">") and the companion
	// CLI ("#"); channels ignore ctrl+e.
	app.cur = 0
	app.handleKey(key(tcell.KeyCtrlE, 0, tcell.ModCtrl))
	if app.prompt() != "# " {
		t.Fatalf("control command prompt = %q", app.prompt())
	}
	app.handleKey(key(tcell.KeyCtrlE, 0, tcell.ModCtrl))
	if app.prompt() != "> " {
		t.Fatalf("control chat prompt = %q", app.prompt())
	}

	app.slots[1].target = &target{kind: "channel", name: "Public", chIdx: 0}
	app.cur = 1
	app.handleKey(key(tcell.KeyCtrlE, 0, tcell.ModCtrl))
	if app.slots[1].mode == modeCLI {
		t.Fatal("channel must ignore ctrl+e")
	}
}

// The TXT type sent to the companion follows the mode: PLAIN for chat,
// CLI_COMMAND for companion commands, CLI_DATA for everything else.
func TestContactSendTxtType(t *testing.T) {
	app, cmds := scopeTestApp(t) // fake companion that answers SENT
	app.contacts = []contact{
		{Name: "chat", Pub: pub(5), Type: advTypeChat},
		{Name: "room", Pub: pub(4), Type: advTypeRoom},
		{Name: "rep", Pub: pub(2), Type: advTypeRepeater},
	}

	send := func(c contact, command bool) byte {
		mode := modeChat
		if command {
			mode = modeCLI
		}
		app.slots[1].target = &target{kind: "contact", name: c.Name, prefix: c.prefix6()}
		app.slots[1].mode = mode
		before := len(cmds())
		app.send(1, "hi")
		got := waitCommands(t, cmds, before+1)
		return got[before][1]
	}

	if typ := send(app.contacts[0], false); typ != 0 {
		t.Fatalf("chat plain: txt type %d, want 0", typ)
	}
	if typ := send(app.contacts[0], true); typ != 3 {
		t.Fatalf("companion command: txt type %d, want 3 (CLI_COMMAND)", typ)
	}
	if typ := send(app.contacts[1], false); typ != 0 {
		t.Fatalf("room chat: txt type %d, want 0", typ)
	}
	if typ := send(app.contacts[1], true); typ != 1 {
		t.Fatalf("room command: txt type %d, want 1 (CLI_DATA)", typ)
	}
	if typ := send(app.contacts[2], true); typ != 1 {
		t.Fatalf("repeater command: txt type %d, want 1 (CLI_DATA)", typ)
	}
}

// TestContactSendIgnoresChannelObservers: a contact send must not pick up
// observer counts keyed by channel 0 at the same timestamp, sender and text.
func TestContactSendIgnoresChannelObservers(t *testing.T) {
	app, cmds := scopeTestApp(t)
	now := time.Now().Unix()
	app.observers = make(map[chanKey]map[string]bool)
	for ts := now - 2; ts <= now+5; ts++ {
		key := chanKey{ch: 0, ts: uint32(ts), sender: "me", text: textKey("hi")}
		app.observers[key] = map[string]bool{"observer": true}
	}
	app.self = "me"
	app.contacts = []contact{{Name: "bob", Pub: pub(5), Type: advTypeChat}}
	app.slots[1].target = &target{kind: contactKind, name: "bob", prefix: [6]byte{5, 5, 5, 5, 5, 5}}
	app.cur = 1

	app.send(1, "hi")
	waitCommands(t, cmds, 1)
	drainPost(t, app)
	last := app.slots[1].lines[len(app.slots[1].lines)-1]
	if last.msg == nil || last.msg.Obs != 0 {
		t.Fatalf("contact observer count = %+v, want 0", last.msg)
	}
}

// Own channel chat expects obs/reps evidence, plain contact chat expects ACKed,
// and CLI commands have no confirmation path.
func TestSendMarksConfirmExpectation(t *testing.T) {
	app, cmds := scopeTestApp(t)
	app.self = "me"
	app.contacts = []contact{{Name: "chat", Pub: pub(5), Type: advTypeChat}}
	app.slots[1].target = &target{kind: contactKind, name: "chat", prefix: [6]byte{5, 5, 5, 5, 5, 5}}
	app.cur = 1

	app.send(1, "hi")
	waitCommands(t, cmds, 1)
	drainPost(t, app)
	last := app.slots[1].lines[len(app.slots[1].lines)-1]
	if got := strings.Join(last.msg.Confirm, ","); got != confirmAck {
		t.Fatalf("plain chat confirm = %q, want %q", got, confirmAck)
	}

	app.slots[1].mode = modeCLI
	before := len(cmds())
	app.send(1, "status")
	waitCommands(t, cmds, before+1)
	drainPost(t, app)
	last = app.slots[1].lines[len(app.slots[1].lines)-1]
	if len(last.msg.Confirm) != 0 {
		t.Fatalf("CLI command confirm = %v, want empty", last.msg.Confirm)
	}

	app.slots[1].mode = modeChat
	app.slots[1].target = &target{kind: channelKind, name: "Public", chIdx: 0}
	before = len(cmds())
	app.send(1, "hello")
	waitCommands(t, cmds, before+3) // set scope, send, clear scope
	drainPost(t, app)
	last = app.slots[1].lines[len(app.slots[1].lines)-1]
	if got := strings.Join(last.msg.Confirm, ","); got != confirmObs+","+confirmReps {
		t.Fatalf("channel confirm = %q, want %s,%s", got, confirmObs, confirmReps)
	}
}

// The controller mode is visible in the prompt as "# " instead of "> ".
func TestPromptCommandModeSuffix(t *testing.T) {
	app := testApp()
	app.contacts = []contact{{Name: "bob", Pub: pub(2), Type: advTypeChat}}
	app.openContact(app.contacts[0])
	app.slots[1].mode = modeCLI
	app.cur = 1
	if got := app.prompt(); !strings.HasSuffix(got, "# ") {
		t.Fatalf("prompt = %q, want # suffix", got)
	}
	app.slots[1].mode = modeChat
	if got := app.prompt(); !strings.HasSuffix(got, "> ") {
		t.Fatalf("prompt = %q, want > suffix", got)
	}
}

// Closing and reopening a contact slot resets its input mode to the contact
// default.
func TestContactCommandModeResetsOnCloseReopen(t *testing.T) {
	app := testApp()
	app.contacts = []contact{
		{Name: "room", Pub: pub(4), Type: advTypeRoom},
		{Name: "rep", Pub: pub(2), Type: advTypeRepeater},
	}

	app.openContact(app.contacts[0])
	app.handleKey(key(tcell.KeyCtrlE, 0, tcell.ModCtrl)) // chat -> request
	app.handleKey(key(tcell.KeyCtrlE, 0, tcell.ModCtrl)) // request -> command
	if app.slots[app.cur].mode != modeCLI {
		t.Fatal("room did not reach command mode")
	}
	app.closeSlot(app.cur)
	app.cur = 0
	app.openContact(app.contacts[0])
	if got := app.slots[app.cur].mode; got != modeChat {
		t.Fatalf("reopened room mode = %d, want chat", got)
	}

	app.closeSlot(app.cur)
	app.cur = 0
	app.openContact(app.contacts[1])
	if got := app.slots[app.cur].mode; got != modeRequest {
		t.Fatalf("repeater initial mode = %d, want request", got)
	}
	app.handleKey(key(tcell.KeyCtrlE, 0, tcell.ModCtrl)) // request -> CLI
	app.closeSlot(app.cur)
	app.cur = 0
	app.openContact(app.contacts[1])
	if got := app.slots[app.cur].mode; got != modeRequest {
		t.Fatalf("reopened repeater mode = %d, want request", got)
	}
}
