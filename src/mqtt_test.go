package main

import (
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/OwlShack/meshcore-go"
	"github.com/OwlShack/meshcore-go/companion"
)

// TestMQTTEnvOverride: MSSI_MQTT overrides the config mqtt address; when
// unset, the config value is used.
func TestMQTTEnvOverride(t *testing.T) {
	app := testApp()
	app.scopes = &scopeConfig{mqtt: "mqtt.example.com"}
	t.Setenv("MSSI_MQTT", " mqtt.example.com:1884 ")
	if got := app.mqttAddr(); got != "mqtt.example.com:1884" {
		t.Fatalf("mqttAddr = %q, want env override", got)
	}
	t.Setenv("MSSI_MQTT", "")
	if got := app.mqttAddr(); got != "mqtt.example.com" {
		t.Fatalf("mqttAddr = %q, want config fallback", got)
	}
	app.scopes = nil
	t.Setenv("MSSI_MQTT", "mqtt.example.com")
	if got := app.mqttAddr(); got != "mqtt.example.com" {
		t.Fatalf("mqttAddr = %q, want env without config", got)
	}
}

// TestMQTTEndpoint: a bare host or IPv6 literal gets the default 1883 port;
// an explicit port is kept.
func TestMQTTEndpoint(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"mqtt.example.com", "mqtt.example.com:1883"},
		{"mqtt.example.com:8883", "mqtt.example.com:8883"},
		{"::1", "[::1]:1883"},
		{"[2001:db8::1]:1883", "[2001:db8::1]:1883"},
	} {
		if got := mqttEndpoint(tc.in); got != tc.want {
			t.Errorf("mqttEndpoint(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestDecodeObservedPacket(t *testing.T) {
	app, psk, entry, _ := channelApp(t)
	pkt := scopedPacket(t, psk, entry.Hash, 1700, "bob", "hi", 1, nil)
	raw, err := pkt.ToBytes()
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(map[string]string{
		"raw":       hex.EncodeToString(raw),
		"direction": "rx",
	})
	if err != nil {
		t.Fatal(err)
	}
	observer := strings.Repeat("AB", 32)
	topic := "meshcore/TLL/" + observer + "/packets"

	got, ok := app.decodeObservedPacket(topic, payload)
	if !ok {
		t.Fatal("packet not decoded")
	}
	if got.key != (chanKey{ch: 0, ts: 1700, sender: "bob", text: "hi"}) || got.sender != "bob" ||
		got.text != "hi" || got.observer != strings.ToLower(observer) {
		t.Fatalf("got %+v", got)
	}

	// Our own transmissions must not count as observers hearing the message.
	tx, _ := json.Marshal(map[string]string{"raw": hex.EncodeToString(raw), "direction": "tx"})
	if _, ok := app.decodeObservedPacket(topic, tx); ok {
		t.Fatal("tx message must be ignored")
	}
	noDir, _ := json.Marshal(map[string]string{"raw": hex.EncodeToString(raw)})
	if _, ok := app.decodeObservedPacket(topic, noDir); ok {
		t.Fatal("packet without direction rx must be ignored")
	}

	// A different channel key cannot be decrypted with our PSK.
	otherKey := make([]byte, 32)
	otherKey[0] = 0x99
	other, _ := meshcore.NewChannelFromPSK("x", otherKey)
	pkt = scopedPacket(t, otherKey, other.Hash, 1701, "bob", "hi", 1, nil)
	raw, _ = pkt.ToBytes()
	payload, _ = json.Marshal(map[string]string{"raw": hex.EncodeToString(raw), "direction": "rx"})
	if _, ok := app.decodeObservedPacket(topic, payload); ok {
		t.Fatal("unknown channel must not decode")
	}

	// Malformed topics are ignored.
	if _, ok := app.decodeObservedPacket("meshcore/TLL/x/packets", payload); ok {
		t.Fatal("bad observer key must be ignored")
	}
	if _, ok := app.decodeObservedPacket("other/TLL/"+observer+"/packets", payload); ok {
		t.Fatal("wrong topic root must be ignored")
	}
}

// A senderless channel payload (no "nick: " prefix) keeps its full body.
func TestDecodeObservedPacketWithoutSender(t *testing.T) {
	app, psk, entry, _ := channelApp(t)
	pkt := scopedPacket(t, psk, entry.Hash, 1702, "", "hello without colon", 1, nil)
	raw, err := pkt.ToBytes()
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(mqttEnvelope{Raw: hex.EncodeToString(raw), Direction: "rx"})
	if err != nil {
		t.Fatal(err)
	}
	observer := strings.Repeat("cd", 32)
	got, ok := app.decodeObservedPacket("meshcore/TLL/"+observer+"/packets", payload)
	if !ok {
		t.Fatal("senderless packet not decoded")
	}
	if got.key != (chanKey{ch: 0, ts: 1702, sender: "", text: "hello without colon"}) ||
		got.sender != "" || got.text != "hello without colon" {
		t.Fatalf("got %+v", got)
	}
}

func observation(key chanKey, sender, text, observer string) mqttObservation {
	return mqttObservation{key: key, sender: sender, text: text, observer: observer}
}

func TestObserverCountsChannels(t *testing.T) {
	app, _, _, _ := channelApp(t)
	const ts = 2000
	l := app.addMsg(1, &message{Timestamp: ts, Sender: "me", Message: "hello"})
	app.trackSent(chanKey{ch: 0, ts: ts, sender: "me", text: "hello"}, l)

	observer := func(n int) string { return strings.Repeat(string(rune('a'+n)), 64) }
	a := observer(1)
	b := observer(2)
	key := chanKey{ch: 0, ts: ts, sender: "me", text: "hello"}
	app.observeChannelMessage(observation(key, "me", "hello", a))
	app.observeChannelMessage(observation(key, "me", "hello", a)) // same observer twice
	if l.msg.Obs != 1 {
		t.Fatalf("observers = %d, want 1", l.msg.Obs)
	}
	app.observeChannelMessage(observation(key, "me", "hello", b))
	if l.msg.Obs != 2 {
		t.Fatalf("observers = %d, want 2", l.msg.Obs)
	}
	if got := l.meta(); got != "2o" {
		t.Fatalf("meta = %q", got)
	}

	// A different sender in the same second is a different message: it gets
	// its own line and never touches our echo.
	app.observeChannelMessage(observation(chanKey{ch: 0, ts: ts, sender: "someone else", text: "hi"}, "someone else", "hi", observer(3)))
	if l.msg.Obs != 2 {
		t.Fatalf("our line got another sender's observation: %d", l.msg.Obs)
	}
	if n := len(app.slots[1].lines); n != 2 {
		t.Fatalf("lines = %d, want a separate line for the other sender", n)
	}
}

// TestPruneObserversRunsBelowCap: the ten-minute idle sweep must not wait for
// the 512-key cap.
func TestPruneObserversRunsBelowCap(t *testing.T) {
	app := testApp()
	key := chanKey{ch: 0, ts: 1, sender: "bob", text: "hi"}
	app.observers = map[chanKey]map[string]bool{key: {"a": true}}
	app.observerAt = map[chanKey]uint32{key: uint32(time.Now().Unix()) - 601}
	app.pruneObservers()
	if _, ok := app.observers[key]; ok {
		t.Fatal("idle observer set below the cap was not pruned")
	}
}

// TestBrokerBeforeEchoKeepsOwnState: a broker observation of our own send that
// arrives before the send echo must not double-count the observer or leave the
// line without Own/Confirm metadata.
func TestBrokerBeforeEchoKeepsOwnState(t *testing.T) {
	host, dev := net.Pipe()
	t.Cleanup(func() { host.Close(); dev.Close() })
	link := NewLink(host)
	go link.Run()
	cmdCh := make(chan []byte, 1)
	respond := make(chan struct{})
	go func() {
		parser := companion.NewFrameParser()
		buf := make([]byte, 512)
		for {
			n, err := dev.Read(buf)
			if err != nil {
				return
			}
			for _, f := range parser.Feed(buf[:n]) {
				if len(f.Data) > 0 && f.Data[0] == companion.CmdSendChannelTxtMsg {
					cmdCh <- append([]byte(nil), f.Data...)
					<-respond
					_, _ = dev.Write(mustFrame(companion.FrameTypeIncoming, []byte{companion.RespOk}))
				}
			}
		}
	}()

	app := testApp()
	app.link = link
	app.self = "me"
	app.scopes = newScopeConfig()
	app.channels = []chanInfo{{Idx: 0, Name: "Public", PSK: []byte("0123456789abcdef")}}
	app.slots[1].target = &target{kind: channelKind, name: "Public", chIdx: 0}
	app.cur = 1

	app.send(1, "hi")
	var cmd []byte
	select {
	case cmd = <-cmdCh:
	case <-time.After(2 * time.Second):
		t.Fatal("no channel send command")
	}
	ts := binary.LittleEndian.Uint32(cmd[3:7])
	key := chanKey{ch: 0, ts: ts, sender: "me", text: "hi"}
	app.observeChannelMessage(mqttObservation{
		key: key, sender: "me", text: "hi", observer: strings.Repeat("a", 64),
	})
	close(respond)
	runUpdates(t, app)

	lines := app.slots[1].lines
	if len(lines) != 1 {
		t.Fatalf("lines = %d, want 1", len(lines))
	}
	m := lines[0].msg
	if m == nil || !m.Own || m.Obs != 1 ||
		strings.Join(m.Confirm, ",") != confirmObs+","+confirmReps {
		t.Fatalf("own message after early broker observation = %+v", m)
	}
	if got := lines[0].meta(); got != "1o" {
		t.Fatalf("meta = %q, want 1o", got)
	}
}

// TestObserverTimestampRefreshed: a key receiving new observers is still active
// and its local timestamp moves forward so idle pruning does not treat it as old.
func TestObserverTimestampRefreshed(t *testing.T) {
	app, _, _, _ := channelApp(t)
	key := chanKey{ch: 0, ts: 2100, sender: "bob", text: "hi"}
	app.observeChannelMessage(observation(key, "bob", "hi", strings.Repeat("a", 64)))
	old := uint32(time.Now().Unix()) - 700
	app.observerAt[key] = old
	app.observeChannelMessage(observation(key, "bob", "hi", strings.Repeat("b", 64)))
	if at := app.observerAt[key]; at <= old {
		t.Fatalf("observer timestamp = %d, want refreshed past %d", at, old)
	}
}

// TestObserversPerKeyCapped: distinct observer IDs for one packet key are
// bounded so a single key cannot grow the observer set without limit.
func TestObserversPerKeyCapped(t *testing.T) {
	app, _, _, _ := channelApp(t)
	key := chanKey{ch: 0, ts: 2200, sender: "bob", text: "hi"}
	for i := 0; i < maxObserversPerKey+10; i++ {
		obs := fmt.Sprintf("%064x", i+1)
		app.observeChannelMessage(observation(key, "bob", "hi", obs))
	}
	if got := len(app.observers[key]); got != maxObserversPerKey {
		t.Fatalf("observer set = %d, want cap %d", got, maxObserversPerKey)
	}
	l := app.slots[1].lines[0]
	if l.msg.Obs != maxObserversPerKey {
		t.Fatalf("obs = %d, want cap %d", l.msg.Obs, maxObserversPerKey)
	}
	// Already-counted observers still do not increment after the cap.
	app.observeChannelMessage(observation(key, "bob", "hi", fmt.Sprintf("%064x", 1)))
	if l.msg.Obs != maxObserversPerKey {
		t.Fatalf("repeat after cap changed obs to %d", l.msg.Obs)
	}
}

// A message seen only on the broker is shown immediately, without a hop count.
// When the radio later delivers it, the line is updated instead of duplicated.
func TestBrokerFirstMessageThenRadio(t *testing.T) {
	app, _, _, _ := channelApp(t)
	const ts = 3000
	key := chanKey{ch: 0, ts: ts, sender: "bob", text: "hi"}

	app.observeChannelMessage(mqttObservation{
		key: key, sender: "bob", text: "hi", scope: "#tartu", observer: strings.Repeat("c", 64),
	})
	if len(app.slots[1].lines) != 1 {
		t.Fatalf("lines = %d, want the broker-seen message displayed", len(app.slots[1].lines))
	}
	l := app.slots[1].lines[0]
	if l.text != messageText(&message{Timestamp: ts, Sender: "bob", Message: "hi"}) {
		t.Fatalf("line = %q", l.text)
	}
	if l.msg.Reps != 0 {
		t.Fatalf("broker-seen message must not claim radio copies: %+v", l.msg)
	}
	if got := l.meta(); got != "1o #tartu" {
		t.Fatalf("meta = %q", got)
	}

	app.observeChannelMessage(observation(key, "bob", "hi", strings.Repeat("d", 64)))
	if got := l.meta(); got != "2o #tartu" {
		t.Fatalf("meta after second observer = %q", got)
	}

	// Radio delivery merges into the same line without duplicating it.
	app.channelMessage(0, ts, meshcore.MakePathLen(1, 0), "bob: hi")
	if len(app.slots[1].lines) != 1 {
		t.Fatalf("radio delivery duplicated the line: %d lines", len(app.slots[1].lines))
	}
	if got := l.meta(); got != "2o #tartu" {
		t.Fatalf("meta = %q, want 2o #tartu without dup for the same timestamp", got)
	}
}

// A radio copy in the RX log increments the repeat count of a broker-only line.
func TestRadioLogCountsRepeat(t *testing.T) {
	app, psk, entry, _ := channelApp(t)
	const ts = 3100
	key := chanKey{ch: 0, ts: ts, sender: "bob", text: "hi"}
	app.observeChannelMessage(mqttObservation{
		key: key, sender: "bob", text: "hi", observer: strings.Repeat("c", 64),
	})
	l := app.slots[1].lines[0]
	if l.msg.Reps != 0 {
		t.Fatal("broker-only message must not claim radio copies yet")
	}
	feedLog(t, app, scopedPacket(t, psk, entry.Hash, ts, "bob", "hi", 1, nil))
	if l.msg.Reps != 1 {
		t.Fatalf("reps = %d, want 1", l.msg.Reps)
	}
	if got := l.meta(); got != "1o 1r" {
		t.Fatalf("meta = %q, want 1o 1r", got)
	}
}

// Radio delivery first, broker observations afterwards: the count must still
// attach to the delivered line.
func TestObserverAfterRadioDelivery(t *testing.T) {
	app, _, _, _ := channelApp(t)
	const ts = 3300
	app.channelMessage(0, ts, meshcore.MakePathLen(1, 0), "bob: hi")
	l := app.slots[1].lines[0]
	if got := l.meta(); got != "" {
		t.Fatalf("meta = %q, want nothing before any observer or RX copy", got)
	}
	app.observeChannelMessage(observation(chanKey{ch: 0, ts: ts, sender: "bob", text: "hi"}, "bob", "hi", strings.Repeat("c", 64)))
	if got := l.meta(); got != "1o" {
		t.Fatalf("meta = %q, want the observation attached", got)
	}
}

// Another device using the same node name as ours must not be mistaken for an
// echo: its delivered line still gets observer counts.
func TestObserverSameNameDevice(t *testing.T) {
	app, _, _, _ := channelApp(t) // our name is "me"
	const ts = 3400
	app.channelMessage(0, ts, meshcore.MakePathLen(1, 0), "me: hi")
	l := app.slots[1].lines[0]
	app.observeChannelMessage(mqttObservation{
		key: chanKey{ch: 0, ts: ts, sender: "me", text: "hi"}, sender: "me", text: "hi",
		scope: "#tartu", observer: strings.Repeat("d", 64),
	})
	if got := l.meta(); got != "1o #tartu" {
		t.Fatalf("meta = %q, want scope and observation attached", got)
	}
}

// A broker-only message from another node sharing our node name creates a line
// normally instead of being suppressed.
func TestObserverSameNameBrokerOnly(t *testing.T) {
	app, _, _, _ := channelApp(t) // our name is "me"
	app.observeChannelMessage(mqttObservation{
		key:      chanKey{ch: 0, ts: 3700, sender: "me", text: "from other node"},
		sender:   "me",
		text:     "from other node",
		observer: strings.Repeat("f", 64),
	})
	if len(app.slots[1].lines) != 1 {
		t.Fatalf("lines = %d, want same-name broker-only message displayed", len(app.slots[1].lines))
	}
	l := app.slots[1].lines[0]
	if l.msg == nil || l.msg.Sender != "me" || l.msg.Message != "from other node" || l.meta() != "1o" {
		t.Fatalf("line = %+v meta = %q, want broker-only message with 1o", l.msg, l.meta())
	}
}

// The RX log must not mistake a same-named device's message for one of ours:
// its scope and copy count belong to the delivered line.
func TestSameNameRadioLogScope(t *testing.T) {
	app, psk, entry, _ := channelApp(t) // our name is "me"
	const ts = 3500
	tartu := meshcore.NewRegion("#tartu")
	feedLog(t, app, scopedPacket(t, psk, entry.Hash, ts, "me", "hi", 2, tartu))
	app.channelMessage(0, ts, meshcore.MakePathLen(1, 0), "me: hi")
	l := app.slots[1].lines[0]
	if got := l.meta(); got != "1r #tartu" {
		t.Fatalf("meta = %q, want scope and copy from the RX log", got)
	}
}

// Radio delivery alone has no path meta; a broker-only message shows only observers.
func TestDeliveryWithoutRXCopyHasNoMeta(t *testing.T) {
	app, _, _, _ := channelApp(t)
	app.channelMessage(0, 3200, meshcore.MakePathLen(1, 0), "bob: direct")
	l := app.slots[1].lines[0]
	if got := l.meta(); got != "" {
		t.Fatalf("meta = %q, want nothing without an RX copy", got)
	}

	app.observeChannelMessage(mqttObservation{
		key: chanKey{ch: 0, ts: 3201, sender: "carol", text: "remote"}, sender: "carol", text: "remote",
		observer: strings.Repeat("e", 64),
	})
	l = app.slots[1].lines[1]
	if got := l.meta(); got != "1o" {
		t.Fatalf("broker-only meta = %q, want 1o", got)
	}
}

// feedLogRaw hands a raw packet to the RX log path.
func feedLogRaw(t *testing.T, app *App, pkt *meshcore.Packet) {
	t.Helper()
	raw, err := pkt.ToBytes()
	if err != nil {
		t.Fatal(err)
	}
	app.rxLog(companion.Response{
		Code: companion.PushLogRxData,
		Data: companion.PushLogRxDataResponse{Raw: raw},
	})
}

func ackPacket(code uint32, multipart bool) *meshcore.Packet {
	payload := []byte{byte(code), byte(code >> 8), byte(code >> 16), byte(code >> 24)}
	header := meshcore.MakeHeader(meshcore.RouteTypeDirect, meshcore.PayloadTypeAck, 0)
	if multipart {
		payload = append([]byte{(1 << 4) | meshcore.PayloadTypeAck}, payload...)
		header = meshcore.MakeHeader(meshcore.RouteTypeDirect, meshcore.PayloadTypeMultiPart, 0)
	}
	return &meshcore.Packet{Header: header, PathLength: meshcore.MakePathLen(1, 0), Payload: payload}
}

func TestAckCount(t *testing.T) {
	app := testApp()
	const code = 0x0a0b0c0d
	l := app.addMsg(1, &message{Timestamp: 100, Sender: "me", Message: "hi bob"})
	app.markAck(l, code)

	feedLogRaw(t, app, ackPacket(code, true)) // multipart ACK (multi-ack)
	if !l.msg.Ack {
		t.Fatal("multipart ACK did not mark the line")
	}
	feedLogRaw(t, app, ackPacket(code, false)) // plain ACK
	if got := l.meta(); got != "A" {
		t.Fatalf("meta = %q", got)
	}

	// Confirmation and repeated receptions keep it marked.
	app.ackConfirmed(code)
	feedLogRaw(t, app, ackPacket(code, false))
	if !l.msg.Ack {
		t.Fatal("ack flag lost")
	}
}

func TestAckConfirmedWithoutLog(t *testing.T) {
	app := testApp()
	l := app.addMsg(1, &message{Timestamp: 100, Sender: "me", Message: "hi bob"})
	app.markAck(l, 7)
	app.ackConfirmed(7) // flood ACK is encrypted, only the confirmation is visible
	if !l.msg.Ack || l.meta() != "A" {
		t.Fatalf("ack = %v meta = %q", l.msg.Ack, l.meta())
	}
}

func TestAckBeforeEchoLine(t *testing.T) {
	app := testApp()
	feedLogRaw(t, app, ackPacket(9, false)) // heard before the send reply creates the line
	l := app.addMsg(1, &message{Timestamp: 100, Sender: "me", Message: "hi bob"})
	app.dirty = false
	app.markAck(l, 9)
	if !l.msg.Ack || !app.dirty {
		t.Fatalf("early ACK did not mark/redraw the line: ack=%v dirty=%v", l.msg.Ack, app.dirty)
	}
}

func TestObserversPersist(t *testing.T) {
	app, src := stateApp(t)
	l := app.addMsg(1, &message{Timestamp: 100, Sender: "me", Message: "hi", Obs: 4})
	if l == nil {
		t.Fatal("message not added")
	}
	got := reloadState(t, app, src)
	if m := got.slots[1].lines[0].meta(); m != "4o" {
		t.Fatalf("restored meta = %q", m)
	}
}

func TestMetaOrder(t *testing.T) {
	l := &line{msg: &message{Scope: "#tartu", Reps: 3, Ack: true, Obs: 4}}
	if got := l.meta(); got != "4o 3r #tartu A" {
		t.Fatalf("meta = %q", got)
	}
}

// Two messages from the same sender in the same second must not share
// observer/scope metadata: chanKey carries a text discriminator.
func TestSameSecondDifferentText(t *testing.T) {
	app, _, _, _ := channelApp(t)
	const ts = 4400
	a := strings.Repeat("a", 64)
	b := strings.Repeat("b", 64)
	app.observeChannelMessage(observation(chanKey{ch: 0, ts: ts, sender: "bob", text: "one"}, "bob", "one", a))
	app.observeChannelMessage(observation(chanKey{ch: 0, ts: ts, sender: "bob", text: "two"}, "bob", "two", b))

	lines := app.slots[1].lines
	if len(lines) != 2 {
		t.Fatalf("lines = %d, want two distinct messages", len(lines))
	}
	if lines[0].msg.Obs != 1 || lines[1].msg.Obs != 1 {
		t.Fatalf("observer counts = %d/%d, want 1/1",
			lines[0].msg.Obs, lines[1].msg.Obs)
	}
}

func TestTextKey(t *testing.T) {
	long := strings.Repeat("x", 100)
	if got := textKey(long); len(got) != 64 {
		t.Fatalf("textKey len = %d, want 64", len(got))
	}
	if got := textKey("short"); got != "short" {
		t.Fatalf("textKey(short) = %q", got)
	}
}
