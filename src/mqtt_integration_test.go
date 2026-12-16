package main

import (
	"bufio"
	_ "embed"
	"encoding/binary"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/OwlShack/meshcore-go"
)

// mqttCapture is a captured meshcore/+/+/packets stream from the observer
// broker: channel messages on #estonia, #test and #bot plus packets that must
// be ignored. The test replays it through a local fake broker.
//
//go:embed mqtt_capture.txt
var mqttCapture string

type mqttFixtureMsg struct {
	topic   string
	payload []byte
}

func loadMQTTFixture(t *testing.T) []mqttFixtureMsg {
	t.Helper()
	var out []mqttFixtureMsg
	for _, line := range strings.Split(mqttCapture, "\n") {
		if line == "" {
			continue
		}
		topic, payload, ok := strings.Cut(line, " ")
		if !ok {
			t.Fatalf("bad capture line: %q", line)
		}
		out = append(out, mqttFixtureMsg{topic: topic, payload: []byte(payload)})
	}
	return out
}

func readMQTTPacket(r *bufio.Reader) (byte, []byte, error) {
	h, err := r.ReadByte()
	if err != nil {
		return 0, nil, err
	}
	mult, rem := 1, 0
	for {
		b, err := r.ReadByte()
		if err != nil {
			return 0, nil, err
		}
		rem += int(b&127) * mult
		if b&128 == 0 {
			break
		}
		mult *= 128
	}
	payload := make([]byte, rem)
	_, err = io.ReadFull(r, payload)
	return h, payload, err
}

func writeMQTTPublish(w io.Writer, topic string, payload []byte) error {
	body := make([]byte, 2+len(topic)+len(payload))
	binary.BigEndian.PutUint16(body[:2], uint16(len(topic)))
	copy(body[2:], topic)
	copy(body[2+len(topic):], payload)

	pkt := []byte{0x30}
	for n := len(body); ; {
		b := byte(n % 128)
		n /= 128
		if n > 0 {
			b |= 0x80
		}
		pkt = append(pkt, b)
		if n == 0 {
			break
		}
	}
	pkt = append(pkt, body...)
	_, err := w.Write(pkt)
	return err
}

// startFakeMQTTBroker speaks just enough MQTT 3.1.1 for paho to connect and
// subscribe, then publishes the captured stream as QoS 0 messages.
func startFakeMQTTBroker(t *testing.T, msgs []mqttFixtureMsg) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		r := bufio.NewReader(conn)
		sent := false
		for {
			hdr, payload, err := readMQTTPacket(r)
			if err != nil {
				return
			}
			switch hdr & 0xF0 {
			case 0x10: // CONNECT
				if _, err := conn.Write([]byte{0x20, 0x02, 0x00, 0x00}); err != nil {
					return
				}
			case 0x80: // SUBSCRIBE
				if len(payload) < 2 {
					return
				}
				if _, err := conn.Write([]byte{0x90, 0x03, payload[0], payload[1], 0x01}); err != nil {
					return
				}
				if !sent {
					sent = true
					for _, m := range msgs {
						if err := writeMQTTPublish(conn, m.topic, m.payload); err != nil {
							return
						}
					}
				}
			case 0xC0: // PINGREQ
				if _, err := conn.Write([]byte{0xD0, 0x00}); err != nil {
					return
				}
			case 0xE0: // DISCONNECT
				return
			}
		}
	}()
	return ln.Addr().String()
}

func drainMQTTUpdates(t *testing.T, app *App, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.After(timeout)
	for {
		if cond() {
			return
		}
		select {
		case <-app.updates.wake:
			for _, f := range app.updates.take() {
				f()
			}
		case <-deadline:
			t.Fatalf("timed out; control:\n%s", strings.Join(app.slots[0].texts(), "\n"))
		}
	}
}

func observedLine(s *slot, sender string, textPart string) *line {
	for _, l := range s.lines {
		if l.msg != nil && l.msg.Sender == sender && strings.Contains(l.msg.Message, textPart) {
			return l
		}
	}
	return nil
}

func TestMQTTIntegration(t *testing.T) {
	t.Setenv("MSSI_MQTT", "")
	msgs := loadMQTTFixture(t)
	addr := startFakeMQTTBroker(t, msgs)

	cfg := newScopeConfig()
	cfg.mqtt = addr
	for _, name := range []string{"#ee", "#estonia", "#test", "#bot"} {
		cfg.known = append(cfg.known, *meshcore.NewRegion(name))
	}
	app := testApp()
	app.self = "fakedev"
	app.devKey = strings.Repeat("ab", 32)
	app.scopes = cfg
	for i, name := range []string{"#estonia", "#test", "#bot"} {
		entry := meshcore.NewChannelFromHashtag(name)
		app.channels = append(app.channels, chanInfo{Idx: i, Name: name, PSK: entry.PSK, Hash: entry.Hash})
		app.slots[i+1].target = &target{kind: channelKind, name: name, chIdx: i}
	}

	app.StartMQTT()
	if app.mqttDone == nil {
		t.Fatal("StartMQTT did not start the loop")
	}
	defer func() {
		app.Stop()
		select {
		case <-app.mqttDone:
		case <-time.After(20 * time.Second):
			t.Error("MQTT loop did not stop after Stop")
		}
	}()

	drainMQTTUpdates(t, app, 20*time.Second, func() bool {
		if app.mqtt.Load() != mqttUp {
			return false
		}
		for _, l := range app.slots[0].lines {
			if l.text == "INFO mqtt connected" {
				return true
			}
		}
		return false
	})

	done := func() bool {
		est, testCh, botCh := app.slots[1], app.slots[2], app.slots[3]
		if len(est.lines) != 1 || len(testCh.lines) != 2 || len(botCh.lines) != 3 {
			return false
		}
		m0 := observedLine(est, "c0ffee", "Moro")
		m1 := observedLine(testCh, "ES5KVLT", "test")
		m2 := observedLine(testCh, "LGJ", "ACK from Laguja")
		m3 := observedLine(botCh, "ES5KVLT", "path")
		m4 := observedLine(botCh, "Mureli Ai", "Greetings from Tartu")
		m5 := observedLine(botCh, "Mureli Ai", "ES5KVLT 1/1:")
		if m0 == nil || m1 == nil || m2 == nil || m3 == nil || m4 == nil || m5 == nil {
			return false
		}
		return m0.msg.Obs == 14 && m1.msg.Obs == 3 && m2.msg.Obs == 3 &&
			m3.msg.Obs == 3 && m4.msg.Obs == 4 && m5.msg.Obs == 3
	}
	drainMQTTUpdates(t, app, 20*time.Second, done)

	logs := strings.Join(app.slots[0].texts(), "\n")
	if !strings.Contains(logs, "INFO mqtt connecting to "+addr) ||
		!strings.Contains(logs, "INFO mqtt connected") {
		t.Fatalf("connection not logged:\n%s", logs)
	}
	if got := app.slots[1].lines[0].meta(); got != "14o #ee" {
		t.Fatalf("#estonia meta = %q, want 14o #ee", got)
	}
}
