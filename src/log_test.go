package main

import (
	"fmt"
	"net"
	"strings"
	"testing"

	"github.com/OwlShack/meshcore-go/companion"
	"github.com/gdamore/tcell/v2"
)

// TestLogLine: level, module and message are joined into one plain line.
func TestLogLine(t *testing.T) {
	app := testApp()
	app.logInfo("mesh", "contacts: %d", 3)
	if got := app.slots[0].texts(); len(got) != 1 || got[0] != "INFO mesh contacts: 3" {
		t.Fatalf("log line = %q", got)
	}

	// DEBUG is gated by the config flag.
	app.logDebug("rx", "ignored")
	if n := len(app.slots[0].lines); n != 1 {
		t.Fatalf("debug line emitted while disabled (%d lines)", n)
	}
	app.debug = true
	app.logDebug("rx", "packet %d", 7)
	got := app.slots[0].texts()
	if last := got[len(got)-1]; last != "DEBUG rx packet 7" {
		t.Fatalf("debug line = %q", last)
	}
}

func TestStartupReadingLine(t *testing.T) {
	scr := tcell.NewSimulationScreen("UTF-8")
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	scr.SetSize(50, 4)
	app := testApp()
	app.scr = scr
	app.cur = 0

	l := app.beginRead("mesh", "contacts")
	got := app.slots[0].texts()
	if len(got) != 1 || got[0] != "INFO mesh reading contacts..." {
		t.Fatalf("reading line = %q", got)
	}
	if screen := strings.Join(rows(scr), "\n"); !strings.Contains(screen, "INFO mesh reading contacts...") {
		t.Fatalf("reading line not rendered:\n%s", screen)
	}

	app.finishRead(l, levelInfo, "mesh", "3 contacts")
	got = app.slots[0].texts()
	if len(got) != 1 || got[0] != "INFO mesh 3 contacts" {
		t.Fatalf("result line = %q", got)
	}
	screen := strings.Join(rows(scr), "\n")
	if !strings.Contains(screen, "INFO mesh 3 contacts") ||
		strings.Contains(screen, "reading contacts") {
		t.Fatalf("result line not rendered in place:\n%s", screen)
	}
}

// TestRxFrameDebug: incoming companion frames are logged with code, direction,
// name, length and raw payload hex in DEBUG mode.
func TestRxFrameDebug(t *testing.T) {
	app := testApp()
	app.debug = true
	app.traceCompanionFrame([]byte{0x8C, 0x00, 0x4C, 0x21, 0x51, 0x6B})
	runUpdates(t, app)
	got := app.slots[0].texts()
	want := "DEBUG link rx 0x8C push binary_response len=5 payload=004C21516B"
	if len(got) != 1 || got[0] != want {
		t.Fatalf("rx debug = %q, want %q", got, want)
	}
	app.traceCompanionFrame([]byte{0x00})
	runUpdates(t, app)
	got = app.slots[0].texts()
	want = "DEBUG link rx 0x00 response ok len=0 payload="
	if last := got[len(got)-1]; last != want {
		t.Fatalf("rx debug = %q, want %q", last, want)
	}
}

// TestRxFrameDebugFromLink: NewApp hooks Link dispatch so wire frames arrive
// in the debug log through the UI update queue.
func TestRxFrameDebugFromLink(t *testing.T) {
	host, dev := net.Pipe()
	t.Cleanup(func() { host.Close(); dev.Close() })
	link := NewLink(host)
	go link.Run()
	cfg := newScopeConfig()
	cfg.debug = true
	app := NewApp(nil, link, dirs{}, cfg)
	raw, err := companion.FrameEncode(companion.FrameTypeIncoming, []byte{companion.PushMsgWaiting})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dev.Write(raw); err != nil {
		t.Fatal(err)
	}
	runUpdates(t, app)
	got := app.slots[0].texts()
	if len(got) != 1 || got[0] != "DEBUG link rx 0x83 push msg_waiting len=0 payload=" {
		t.Fatalf("frame debug = %q", got)
	}
}

// TestDebugModuleFilter: selected modules get DEBUG lines, others do not.
func TestDebugModuleFilter(t *testing.T) {
	app := testApp()
	app.debug = false
	app.debugMods = map[string]bool{"mesh": true}
	app.logDebug("mesh", "shown")
	app.logDebug("mqtt", "hidden")
	got := app.slots[0].texts()
	if len(got) != 1 || got[0] != "DEBUG mesh shown" {
		t.Fatalf("filtered debug = %q", got)
	}
	app.debug = true // all modules
	app.logDebug("mqtt", "now shown")
	got = app.slots[0].texts()
	if len(got) != 2 || got[1] != "DEBUG mqtt now shown" {
		t.Fatalf("all debug = %q", got)
	}
}

// TestLogLineTones: the level is bright, the module dim, the message normal.
func TestLogLineTones(t *testing.T) {
	scr := tcell.NewSimulationScreen("UTF-8")
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	scr.SetSize(40, 4)
	app := testApp()
	app.scr = scr
	app.cur = 0
	app.logInfo("mesh", "contacts: 3")
	app.render()

	if got := rows(scr)[0]; got != "INFO mesh contacts: 3" {
		t.Fatalf("row = %q", got)
	}
	for _, c := range []struct {
		x         int
		dim, bold bool
		what      string
	}{
		{0, false, true, "level"},
		{4, false, false, "space after level"},
		{5, true, false, "module"},
		{8, true, false, "module end"},
		{10, false, false, "message"},
	} {
		attrs := attrsAt(scr, c.x, 0)
		if got := attrs&tcell.AttrDim != 0; got != c.dim {
			t.Errorf("%s cell %d: dim = %v, want %v", c.what, c.x, got, c.dim)
		}
		if got := attrs&tcell.AttrBold != 0; got != c.bold {
			t.Errorf("%s cell %d: bold = %v, want %v", c.what, c.x, got, c.bold)
		}
	}
}

// TestInfoCommandGone: the old "i" command no longer exists; it is a normal
// unknown command (the companion identity is logged at startup instead).
func TestInfoCommandGone(t *testing.T) {
	app := testApp()
	app.command("i")
	got := app.slots[0].texts()
	if len(got) == 0 || !strings.HasSuffix(got[len(got)-1], "unknown command: i") {
		t.Fatalf("i = %q, want unknown command", got)
	}
}

// TestMQTTStateLog: connection problems are logged as WARN lines; the atomic
// state still tracks the broker for the reconnect loop.
func TestMQTTStateLog(t *testing.T) {
	app := testApp()
	app.setMQTTState(mqttConnecting, "disconnected, retrying")
	if got := app.mqtt.Load(); got != mqttConnecting {
		t.Fatalf("state = %d, want reconnecting", got)
	}
	runUpdates(t, app)
	got := app.slots[0].texts()
	if len(got) != 1 || got[0] != "WARN mqtt disconnected, retrying" {
		t.Fatalf("log = %q", got)
	}
}

// TestCountText: singular/plural/no-count wording.
func TestCountText(t *testing.T) {
	cases := []struct {
		n          int
		sing, plur string
		want       string
	}{
		{0, "contact", "contacts", "no contacts"},
		{1, "contact", "contacts", "1 contact"},
		{3, "contact", "contacts", "3 contacts"},
		{0, "channel", "channels", "no channels"},
		{1, "channel", "channels", "1 channel"},
	}
	for _, c := range cases {
		if got := countText(c.n, c.sing, c.plur); got != c.want {
			t.Errorf("countText(%d) = %q, want %q", c.n, got, c.want)
		}
	}
}

// TestScopeConfigLog: selectable and known-only scopes are listed on separate
// lines in config order, with the empty scope shown as "unscoped".
func TestScopeConfigLog(t *testing.T) {
	app := testApp()
	app.scopes = mustConfig(t, writeConfig(t,
		`{"scopes": {"": [], "#tartu": [], "#lv": null, "#tallinn": []}}`))
	app.logScopeConfig()
	got := app.slots[0].texts()
	want := []string{
		"INFO scope usable unscoped #tartu #tallinn",
		"INFO scope known #lv",
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("scope log = %q, want %q", got, want)
	}

	// Known-only scopes alone still get a line (no misleading "config none").
	app.slots[0].lines = nil
	app.scopes = mustConfig(t, writeConfig(t, `{"scopes": {"#fi": null}}`))
	app.logScopeConfig()
	if got := app.slots[0].texts(); len(got) != 1 || got[0] != "INFO scope known #fi" {
		t.Fatalf("known-only config log = %q", got)
	}

	// Nothing configured at all.
	app.slots[0].lines = nil
	app.scopes = &scopeConfig{}
	app.logScopeConfig()
	if got := app.slots[0].texts(); len(got) != 1 || got[0] != "INFO scope usable none" {
		t.Fatalf("empty config log = %q", got)
	}
}

// TestDebugMessagePipeline: with debug on, RX copies/repeats, MQTT observer
// counts and deliveries are logged (the hooks for chasing counter bugs).
func TestDebugMessagePipeline(t *testing.T) {
	app, psk, entry, _ := channelApp(t)
	app.debug = true
	app.slots[1].target = &target{kind: channelKind, name: "Public", chIdx: 0}
	app.cur = 1

	// Own send echo, then a copy heard in the RX log.
	const ts = 1000
	l := app.addMsg(1, &message{Timestamp: ts, Sender: "me", Message: "hello"})
	app.trackSent(chanKey{ch: 0, ts: ts, sender: "me", text: "hello"}, l)
	feedLog(t, app, scopedPacket(t, psk, entry.Hash, ts, "me", "hello", 1, nil))

	// A broker-only message from someone else, then a second observer.
	app.observeChannelMessage(mqttObservation{
		key:      chanKey{ch: 0, ts: 2000, sender: "bob", text: "hi"},
		sender:   "bob",
		text:     "hi",
		observer: strings.Repeat("ab", 32),
	})
	app.observeChannelMessage(mqttObservation{
		key:      chanKey{ch: 0, ts: 2000, sender: "bob", text: "hi"},
		sender:   "bob",
		text:     "hi",
		observer: strings.Repeat("cd", 32),
	})

	// A delivery arrives (channelMessage logs it).
	app.channelMessage(0, 3000, 2, "carol: delivered")

	logged := strings.Join(app.slots[0].texts(), "\n")
	for _, want := range []string{
		"DEBUG rx copy",
		"repeats=1",
		"DEBUG mqtt new channel=0(Public)",
		"observers=1",
		"DEBUG mqtt observers channel=0(Public)",
		"count=2",
		"DEBUG mesh delivery channel=0(Public)",
		"carol",
	} {
		if !strings.Contains(logged, want) {
			t.Errorf("debug log missing %q in:\n%s", want, logged)
		}
	}
}

// TestDebugSendChannel: a channel send debug line names the channel.
func TestDebugSendChannel(t *testing.T) {
	app, cmds := scopeTestApp(t)
	app.debug = true
	app.slots[1].target = &target{kind: channelKind, name: "KVLT", chIdx: 1}
	app.send(1, "ping")
	waitCommands(t, cmds, 3)
	drainPost(t, app)

	logged := strings.Join(app.slots[0].texts(), "\n")
	if !strings.Contains(logged, "DEBUG send channel=1(KVLT)") ||
		!strings.Contains(logged, `scope="#tartu"`) ||
		!strings.Contains(logged, `text="ping"`) {
		t.Fatalf("send debug log missing channel in:\n%s", logged)
	}
}

func TestControlTranscriptCapped(t *testing.T) {
	app := testApp()
	for i := 0; i < maxControlLines+50; i++ {
		app.control(fmt.Sprintf("line %d", i))
	}
	lines := app.slots[0].lines
	if len(lines) != maxControlLines {
		t.Fatalf("control lines = %d, want %d", len(lines), maxControlLines)
	}
	if lines[0].text != "line 50" || lines[len(lines)-1].text != fmt.Sprintf("line %d", maxControlLines+49) {
		t.Fatalf("kept range = %q..%q", lines[0].text, lines[len(lines)-1].text)
	}
}

func TestRxHookNotInstalledWithoutLinkDebug(t *testing.T) {
	link := NewLink(failingTransport{})
	_ = NewApp(nil, link, dirs{}, newScopeConfig())
	link.mu.Lock()
	hook := link.onRx
	link.mu.Unlock()
	if hook != nil {
		t.Fatal("RX hook installed with link debug disabled")
	}
}
