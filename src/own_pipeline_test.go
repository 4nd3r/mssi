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

// TestSendMarksOwnAndResendReplaces: our echo carries own:true (persisted), and
// resending the same text replaces a previous evidence-less own line, keeping
// intervening messages in order and appending the new echo at the end.
func TestSendMarksOwnAndResendReplaces(t *testing.T) {
	app, src := stateApp(t)
	app.self = "me"
	link, cmds := fakeCompanion(t)
	app.link = link
	app.cur = 1

	// Previous attempt: own, same text, no evidence. A foreign message arrives
	// after it, so the own line is no longer the last line in the slot.
	app.addMsg(1, &message{Timestamp: 100, Sender: "me", Message: "again",
		Own: true, Scope: "#tartu"})
	app.addMsg(1, &message{Timestamp: 200, Sender: "bob", Message: "middle", Hops: hp(1)})
	oldLine := app.slots[1].lines[0]

	app.send(1, "again")
	waitCommands(t, cmds, 1)
	drainPost(t, app)

	lines := app.slots[1].lines
	if len(lines) != 2 {
		t.Fatalf("lines = %d, want old attempt replaced (2 lines)", len(lines))
	}
	if lines[0].msg.Sender != "bob" || lines[0].msg.Message != "middle" {
		t.Fatalf("line 0 = %+v, want the intervening message preserved", lines[0].msg)
	}
	newLine := lines[1]
	if newLine.msg.Message != "again" || !newLine.msg.Own {
		t.Fatalf("new echo = %+v, want own message at the end", newLine.msg)
	}
	for _, l := range lines {
		if l == oldLine {
			t.Fatal("old attempt line still present")
		}
	}
	for _, ln := range app.sentChan {
		if ln == oldLine {
			t.Fatal("old attempt still tracked in sentChan")
		}
	}

	// The history file is rewritten without the replaced line, order kept.
	msgs := readMessages(app.dirs.stateFile(app.devKey, "messages", src))
	if len(msgs) != 2 || msgs[0].Sender != "bob" || msgs[0].Message != "middle" ||
		msgs[1].Message != "again" || !msgs[1].Own {
		t.Fatalf("history file = %+v", msgs)
	}
	raw, err := os.ReadFile(app.dirs.stateFile(app.devKey, "messages", src))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"own":true`) {
		t.Fatalf("history JSON lacks own:true: %s", raw)
	}

	// A late delivery of the abandoned attempt must not reappear.
	old := oldLine.msg
	app.channelMessage(0, old.Timestamp, meshcore.MakePathLen(1, 1), "me: again")
	if n := len(app.slots[1].lines); n != 2 {
		t.Fatalf("late copy of replaced attempt added a line: %d", n)
	}
}

// TestResendKeptWhenPriorHasEvidence: if the previous own message got repeats
// or observers, the new send is a separate message.
func TestResendKeptWhenPriorHasEvidence(t *testing.T) {
	for _, tc := range []struct {
		name string
		m    message
	}{
		{"repeats", message{Own: true, Reps: 2}},
		{"observers", message{Own: true, Obs: 3}},
		{"ack", message{Own: true, Acked: true}},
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
			if len(lines) != 2 || lines[0].msg.Message != "again" || lines[1].msg.Message != "again" {
				t.Fatalf("lines = %+v, want both messages kept", lines)
			}
		})
	}
}
