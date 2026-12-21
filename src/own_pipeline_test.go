package main

import (
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/OwlShack/meshcore-go"
	"github.com/OwlShack/meshcore-go/companion"
)

// TestOwnPipelineCounters sends through the real send() path (fake companion
// answers OK), then replays RX-log copies and MQTT observer packets for each
// message, and checks that every line keeps its own counters.
func TestOwnPipelineCounters(t *testing.T) {
	psk := []byte("0123456789abcdef")
	ch, err := meshcore.NewChannelFromPSK("KVLT", psk)
	if err != nil {
		t.Fatal(err)
	}
	link, cmds := fakeCompanion(t)
	app := testApp()
	app.link = link
	app.self = "me"
	app.channels = []chanInfo{{Idx: 0, Name: "KVLT", PSK: ch.PSK, Hash: ch.Hash}}
	app.slots[1].target = &target{kind: "channel", name: "KVLT", chIdx: 0}
	app.cur = 1

	texts := []string{"test", "foobar", "ohoh"}
	reps := []int{3, 1, 2}
	ts := make([]uint32, len(texts))
	n := 0
	for i, txt := range texts {
		app.send(1, txt)
		n++
		got := waitCommands(t, cmds, n)
		cmd := got[n-1]
		if cmd[0] != companion.CmdSendChannelTxtMsg {
			t.Fatalf("command = %x, want a channel send", cmd)
		}
		ts[i] = binary.LittleEndian.Uint32(cmd[3:7])
		drainPost(t, app)
	}

	// Copies of our own packet heard over the air.
	for i, txt := range texts {
		for k := 0; k < reps[i]; k++ {
			feedLog(t, app, scopedPacket(t, psk, ch.Hash, ts[i], "me", txt, k+1, nil))
		}
	}
	// Observer publications of each message.
	for i, txt := range texts {
		pkt := scopedPacket(t, psk, ch.Hash, ts[i], "me", txt, 1, nil)
		raw, err := pkt.ToBytes()
		if err != nil {
			t.Fatal(err)
		}
		env, _ := json.Marshal(mqttEnvelope{Raw: hex.EncodeToString(raw), Direction: "rx"})
		for o := 0; o < 6; o++ {
			topic := fmt.Sprintf("meshcore/XXX/%064x/packets", o+1)
			obs, ok := app.decodeObservedPacket(topic, env)
			if !ok {
				t.Fatalf("%s: observer packet did not decode", txt)
			}
			app.observeChannelMessage(obs)
		}
	}

	for i, txt := range texts {
		l := app.slots[1].lines[i]
		if l.msg.Message != txt {
			t.Fatalf("line %d = %q, want %q", i, l.msg.Message, txt)
		}
		if l.msg.Reps != reps[i] {
			t.Errorf("%s: reps = %d, want %d", txt, l.msg.Reps, reps[i])
		}
		if l.msg.Obs != 6 {
			t.Errorf("%s: observers = %d, want 6", txt, l.msg.Obs)
		}
	}
}

// TestSendKeepsPriorOwnAttempts: our echo carries own:true (persisted), and a
// resend with the same text is a new message; earlier attempts stay in the
// transcript and history, still dimmed until they get their own evidence.
func TestSendKeepsPriorOwnAttempts(t *testing.T) {
	app, src := stateApp(t)
	app.self = "me"
	link, cmds := fakeCompanion(t)
	app.link = link
	app.cur = 1

	// Previous attempt: own, same text, no evidence. A foreign message arrives
	// after it, so the own line is no longer the last line in the slot.
	oldLine := app.addMsg(1, &message{Timestamp: 100, Sender: "me", Message: "again",
		Own: true, Scope: "#tartu", Confirm: []string{confirmObs, confirmReps}})
	app.addMsg(1, &message{Timestamp: 200, Sender: "bob", Message: "middle"})

	app.send(1, "again")
	waitCommands(t, cmds, 1)
	drainPost(t, app)

	lines := app.slots[1].lines
	if len(lines) != 3 {
		t.Fatalf("lines = %d, want old attempt kept plus new echo (3 lines)", len(lines))
	}
	if lines[0] != oldLine || !lines[0].unconfirmed() {
		t.Fatalf("line 0 = %+v, want old attempt kept dimmed", lines[0].msg)
	}
	if lines[1].msg.Sender != "bob" || lines[1].msg.Message != "middle" {
		t.Fatalf("line 1 = %+v, want the intervening message preserved", lines[1].msg)
	}
	newLine := lines[2]
	if newLine.msg.Message != "again" || !newLine.msg.Own || !newLine.unconfirmed() {
		t.Fatalf("new echo = %+v, want own message at the end, dimmed", newLine.msg)
	}

	// The history file keeps all attempts in order.
	msgs := mustReadMessages(t, app.dirs.stateFile(app.devKey, "messages", src))
	if len(msgs) != 3 || msgs[0].Sender != "me" || msgs[0].Message != "again" ||
		!msgs[0].Own || msgs[1].Message != "middle" ||
		msgs[2].Message != "again" || !msgs[2].Own {
		t.Fatalf("history file = %+v", msgs)
	}
	raw, err := os.ReadFile(app.dirs.stateFile(app.devKey, "messages", src))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"own":true`) {
		t.Fatalf("history JSON lacks own:true: %s", raw)
	}
}

// TestResendMergesConsecutiveOwnMessage: a consecutive resend with the same
// text merges into the previous own line, keeping its evidence and counting dup.
func TestResendMergesConsecutiveOwnMessage(t *testing.T) {
	for _, tc := range []struct {
		name string
		m    message
		meta string
	}{
		{"repeats", message{Own: true, Reps: 2}, "2x 2r"},
		{"observers", message{Own: true, Obs: 3}, "2x 3o"},
		{"ack", message{Own: true, Ack: true}, "2x A"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, _ := stateApp(t)
			app.self = "me"
			link, cmds := fakeCompanion(t)
			app.link = link
			app.cur = 1
			m := tc.m
			m.Timestamp, m.Sender, m.Message = 100, "me", "again"
			app.addMsg(1, &m)

			app.send(1, "again")
			waitCommands(t, cmds, 1)
			drainPost(t, app)

			lines := app.slots[1].lines
			if len(lines) != 1 || lines[0].msg.Message != "again" || len(lines[0].msg.Dup) != 1 {
				t.Fatalf("lines = %+v, want one merged message with dup 2", lines)
			}
			if got := lines[0].meta(); got != tc.meta {
				t.Fatalf("meta = %q, want %q", got, tc.meta)
			}
			if lines[0].msg.Timestamp != 100 {
				t.Fatalf("timestamp = %d, want the first send time 100", lines[0].msg.Timestamp)
			}
		})
	}
}

// TestOwnEchoIncludesPreEchoRXCopy: an RX-log copy arriving before the posted
// echo closure still counts toward the line's repeats.
func TestOwnEchoIncludesPreEchoRXCopy(t *testing.T) {
	app, psk, entry, _ := channelApp(t)
	link, cmds := fakeCompanion(t)
	app.link = link
	app.cur = 1

	app.send(1, "hello")
	got := waitCommands(t, cmds, 1)
	ts := binary.LittleEndian.Uint32(got[0][3:7])
	// The echo closure is queued but not yet applied; an RX copy arrives first.
	feedLog(t, app, scopedPacket(t, psk, entry.Hash, ts, "me", "hello", 1, nil))
	drainPost(t, app)

	if len(app.slots[1].lines) != 1 {
		t.Fatalf("lines = %d, want one echo line", len(app.slots[1].lines))
	}
	l := app.slots[1].lines[0]
	if l.msg.Reps != 1 {
		t.Fatalf("reps = %d, want 1 from the pre-echo RX copy", l.msg.Reps)
	}
	if l.unconfirmed() {
		t.Fatal("pre-echo RX copy must confirm the own send")
	}
	feedLog(t, app, scopedPacket(t, psk, entry.Hash, ts, "me", "hello", 2, nil))
	if l.msg.Reps != 2 {
		t.Fatalf("reps = %d, want 2 after another copy", l.msg.Reps)
	}
}

// TestOwnChannelSendWhitespace: channel text with leading or trailing spaces
// keeps the same body in the local echo, RX log and broker observation.
func TestOwnChannelSendWhitespace(t *testing.T) {
	app, psk, entry, _ := channelApp(t)
	link, cmds := fakeCompanion(t)
	app.link = link
	app.cur = 1
	const text = "  spaced text  "

	app.send(1, text)
	got := waitCommands(t, cmds, 1)
	ts := binary.LittleEndian.Uint32(got[0][3:7])
	drainPost(t, app)

	feedLog(t, app, scopedPacket(t, psk, entry.Hash, ts, "me", text, 1, nil))
	l := app.slots[1].lines[0]
	if l.msg.Message != text {
		t.Fatalf("echo message = %q, want %q", l.msg.Message, text)
	}
	if l.msg.Reps != 1 || l.unconfirmed() {
		t.Fatalf("after RX copy reps = %d, unconfirmed = %v, want 1 and false", l.msg.Reps, l.unconfirmed())
	}

	pkt := scopedPacket(t, psk, entry.Hash, ts, "me", text, 1, nil)
	raw, err := pkt.ToBytes()
	if err != nil {
		t.Fatal(err)
	}
	env, _ := json.Marshal(mqttEnvelope{Raw: hex.EncodeToString(raw), Direction: "rx"})
	obs, ok := app.decodeObservedPacket(fmt.Sprintf("meshcore/XXX/%064x/packets", 1), env)
	if !ok {
		t.Fatal("observer packet did not decode")
	}
	app.observeChannelMessage(obs)
	if len(app.slots[1].lines) != 1 || l.msg.Obs != 1 {
		t.Fatalf("after observer lines = %d, obs = %d, want 1 and 1", len(app.slots[1].lines), l.msg.Obs)
	}
}
