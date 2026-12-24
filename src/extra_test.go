package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"

	"github.com/OwlShack/meshcore-go"
	"github.com/OwlShack/meshcore-go/companion"
)

// TestFormatChannel covers the channel notification formatter (chatLine is
// shared with stored messages).
func TestFormatChannel(t *testing.T) {
	app := testApp()
	const ts = 1700000000
	if got, want := app.formatChannel(ts, "bob: hi"), chatLine(ts, "bob", "hi"); got != want {
		t.Errorf("colon text = %q, want %q", got, want)
	}
	if got, want := app.formatChannel(ts, "no nick"), chatLine(ts, "", "no nick"); got != want {
		t.Errorf("colon-less text = %q, want %q", got, want)
	}
}

// TestErrText covers the device error description.
func TestErrText(t *testing.T) {
	resp := companion.Response{
		Code: companion.RespErr,
		Data: companion.ErrResponse{HasErrorCode: true, ErrorCode: companion.ErrCodeNotFound},
	}
	if got := errText(resp); got != "code 2" {
		t.Fatalf("errText = %q, want code 2", got)
	}
	if got := errText(companion.Response{}); got != "unknown" {
		t.Fatalf("errText without data = %q, want unknown", got)
	}
}

// TestSetSendScopeError: a device error while applying the temporary scope is
// reported and the caller must not think the scope was set.
func TestSetSendScopeError(t *testing.T) {
	host, dev := net.Pipe()
	defer host.Close()
	defer dev.Close()
	link := NewLink(host)
	go link.Run()
	go func() {
		parser := companion.NewFrameParser()
		buf := make([]byte, 512)
		for {
			n, err := dev.Read(buf)
			if err != nil {
				return
			}
			for _, f := range parser.Feed(buf[:n]) {
				if len(f.Data) > 0 && f.Data[0] == companion.CmdSetFloodScopeKey {
					dev.Write(mustFrame(companion.FrameTypeIncoming,
						companion.ErrResponse{HasErrorCode: true, ErrorCode: companion.ErrCodeIllegalArg}.ToBytes()))
					continue
				}
				dev.Write(mustFrame(companion.FrameTypeIncoming, companion.OkResponse{}.ToBytes()))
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

	set, err := app.setSendScope(1)
	if err == nil || set {
		t.Fatalf("setSendScope = %v/%v, want false + error", set, err)
	}
	if !strings.Contains(err.Error(), "device error") {
		t.Fatalf("error = %v", err)
	}
}

// TestNoteStateErr: persistence failures are logged once per distinct message.
func TestNoteStateErr(t *testing.T) {
	app := testApp()
	app.noteStateErr(errors.New("disk full"))
	app.noteStateErr(errors.New("disk full")) // duplicate suppressed
	app.noteStateErr(errors.New("disk gone"))
	got := app.slots[0].texts()
	want := []string{"ERROR state disk full", "ERROR state disk gone"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("state errors = %q, want %q", got, want)
	}
}

// TestStartMQTTWithoutBroker: no config, no goroutine, no output.
func TestStartMQTTWithoutBroker(t *testing.T) {
	app := testApp()
	app.scopes = &scopeConfig{}
	app.StartMQTT()
	if n := len(app.slots[0].lines); n != 0 {
		t.Fatalf("no broker must not log anything, got %d lines", n)
	}
	if got := app.mqtt.Load(); got != mqttConnecting {
		t.Fatalf("mqtt state = %d, want connecting/zero", got)
	}
}

// TestTrimKey: the MQTT client id uses a short device key prefix.
func TestTrimKey(t *testing.T) {
	long := "0123456789abcdef"
	if got := trimKey(long); got != "01234567" {
		t.Fatalf("trimKey(long) = %q", got)
	}
	if got := trimKey("abc"); got != "abc" {
		t.Fatalf("trimKey(short) = %q", got)
	}
}

// TestMQTTPacketPostsObservation: the paho callback path decodes and posts an
// observation for the UI loop.
func TestMQTTPacketPostsObservation(t *testing.T) {
	app, psk, entry, _ := channelApp(t)
	app.slots[1].target = &target{kind: channelKind, name: "Public", chIdx: 0}

	const ts = 5000
	pkt := scopedPacket(t, psk, entry.Hash, ts, "bob", "hello", 1, nil)
	raw, err := pkt.ToBytes()
	if err != nil {
		t.Fatal(err)
	}
	env, _ := json.Marshal(mqttEnvelope{Raw: hex.EncodeToString(raw), Direction: "rx"})
	topic := fmt.Sprintf("meshcore/XXX/%064x/packets", 1)
	app.mqttPacket(topic, env)
	runUpdates(t, app)

	line := app.slots[1].lines[len(app.slots[1].lines)-1]
	if line.msg == nil || line.msg.Message != "hello" || line.msg.Obs != 1 {
		t.Fatalf("observation not applied: %+v", line.msg)
	}
}

// TestOpenTransportErrors: invalid device/address paths fail instead of
// returning a nil stream.
func TestOpenTransportErrors(t *testing.T) {
	if _, err := openSerial("/dev/mssi-test-no-such-device"); err == nil {
		t.Error("missing serial device must fail")
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	if _, err := openTCP(context.Background(), addr); err == nil {
		t.Error("closed local port must fail")
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := openTransport(ctx, "192.168.1.50"); err == nil {
		t.Error("canceled context must abort transport setup")
	}
}
