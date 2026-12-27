package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/OwlShack/meshcore-go/companion"
	"github.com/godbus/dbus/v5"
)

const testBLEMAC = "AA:BB:CC:DD:EE:FF"

var (
	testDevicePath = dbus.ObjectPath("/org/bluez/hci0/dev_AA_BB_CC_DD_EE_FF")
	testService    = dbus.ObjectPath("/org/bluez/hci0/dev_AA_BB_CC_DD_EE_FF/service0010")
	testRXChar     = dbus.ObjectPath("/org/bluez/hci0/dev_AA_BB_CC_DD_EE_FF/service0010/char0002")
	testTXChar     = dbus.ObjectPath("/org/bluez/hci0/dev_AA_BB_CC_DD_EE_FF/service0010/char0003")
)

func testBLEObjects() managedObjects {
	return managedObjects{
		testDevicePath: {
			"org.bluez.Device1": {
				"Address":          dbus.MakeVariant(testBLEMAC),
				"Connected":        dbus.MakeVariant(true),
				"ServicesResolved": dbus.MakeVariant(true),
			},
		},
		testService: {
			"org.bluez.GattService1": {
				"UUID": dbus.MakeVariant(companion.BLEServiceUUID),
			},
		},
		testRXChar: {
			"org.bluez.GattCharacteristic1": {
				"UUID":    dbus.MakeVariant(companion.BLECharacteristicRxUUID),
				"Service": dbus.MakeVariant(testService),
			},
		},
		testTXChar: {
			"org.bluez.GattCharacteristic1": {
				"UUID":    dbus.MakeVariant(companion.BLECharacteristicTxUUID),
				"Service": dbus.MakeVariant(testService),
			},
		},
	}
}

func TestFindBLEDevice(t *testing.T) {
	objs := testBLEObjects()
	got, err := findBLEDevice(objs, strings.ToLower(testBLEMAC))
	if err != nil {
		t.Fatal(err)
	}
	if got != testDevicePath {
		t.Fatalf("device path = %q, want %q", got, testDevicePath)
	}
	_, err = findBLEDevice(objs, "11:22:33:44:55:66")
	if err == nil || !strings.Contains(err.Error(), "bluetoothctl") {
		t.Fatalf("missing device error = %v, want bluetoothctl hint", err)
	}
}

func TestFindBLEAdapter(t *testing.T) {
	objs := managedObjects{
		"/org/bluez/hci0": {
			"org.bluez.Adapter1": {"Powered": dbus.MakeVariant(false)},
		},
		"/org/bluez/hci1": {
			"org.bluez.Adapter1": {"Powered": dbus.MakeVariant(true)},
		},
	}
	got, err := findBLEAdapter(objs)
	if err != nil {
		t.Fatal(err)
	}
	if want := dbus.ObjectPath("/org/bluez/hci1"); got != want {
		t.Fatalf("adapter = %q, want %q", got, want)
	}
	delete(objs, "/org/bluez/hci1")
	got, err = findBLEAdapter(objs)
	if err != nil || got != "/org/bluez/hci0" {
		t.Fatalf("fallback adapter = %q, %v, want hci0", got, err)
	}
	if _, err := findBLEAdapter(managedObjects{}); err == nil {
		t.Fatal("missing adapter must fail")
	}
	if got := adapterPathOf(testDevicePath); got != "/org/bluez/hci0" {
		t.Fatalf("adapter path = %q, want hci0", got)
	}
}

func TestFindBLEUART(t *testing.T) {
	objs := testBLEObjects()
	tx, rx, err := findBLEUART(objs, testDevicePath)
	if err != nil {
		t.Fatal(err)
	}
	if tx != testTXChar || rx != testRXChar {
		t.Fatalf("uart paths = %q/%q, want %q/%q", tx, rx, testTXChar, testRXChar)
	}
	delete(objs, testTXChar)
	if _, _, err := findBLEUART(objs, testDevicePath); err == nil {
		t.Fatal("missing TX characteristic must fail")
	}
}

func blePropsSignal(path dbus.ObjectPath, iface, field string, value any) *dbus.Signal {
	return &dbus.Signal{
		Path: path,
		Name: "org.freedesktop.DBus.Properties.PropertiesChanged",
		Body: []any{
			iface,
			map[string]dbus.Variant{field: dbus.MakeVariant(value)},
			[]string{},
		},
	}
}

func newTestBLETransport(t *testing.T, writeFn func(context.Context, []byte) error) *bleTransport {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	b := &bleTransport{
		ctx:        ctx,
		cancel:     cancel,
		signals:    make(chan *dbus.Signal, 16),
		devicePath: testDevicePath,
		txPath:     testTXChar,
		writeFn:    writeFn,
		inbox:      make(chan []byte, 16),
		done:       make(chan struct{}),
	}
	go b.watch()
	t.Cleanup(func() { _ = b.Close() })
	return b
}

func TestBLETransportWrite(t *testing.T) {
	var got []byte
	b := newTestBLETransport(t, func(ctx context.Context, payload []byte) error {
		got = append([]byte(nil), payload...)
		return nil
	})
	payload := []byte{companion.CmdDeviceQuery, companion.SupportedProtocolVersion}
	frame, err := companion.FrameEncode(companion.FrameTypeOutgoing, payload)
	if err != nil {
		t.Fatal(err)
	}
	n, err := b.Write(frame)
	if err != nil {
		t.Fatal(err)
	}
	if n != len(frame) || !bytes.Equal(got, payload) {
		t.Fatalf("write = %d, payload = %x, want %d, %x", n, got, len(frame), payload)
	}

	if _, err := b.Write([]byte{1, 2, 3, 4}); err == nil {
		t.Fatal("malformed frame must fail")
	}
	incoming, _ := companion.FrameEncode(companion.FrameTypeIncoming, payload)
	if _, err := b.Write(incoming); err == nil {
		t.Fatal("incoming frame must not be written")
	}

	wantErr := errors.New("write failed")
	bad := newTestBLETransport(t, func(ctx context.Context, payload []byte) error {
		return wantErr
	})
	if _, err := bad.Write(frame); !errors.Is(err, wantErr) {
		t.Fatalf("write error = %v, want %v", err, wantErr)
	}
}

func TestBLETransportCloseAbortsWrite(t *testing.T) {
	started := make(chan struct{})
	b := newTestBLETransport(t, func(ctx context.Context, payload []byte) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	})
	frame, err := companion.FrameEncode(companion.FrameTypeOutgoing, []byte{companion.CmdDeviceQuery})
	if err != nil {
		t.Fatal(err)
	}
	writeDone := make(chan error, 1)
	go func() {
		_, err := b.Write(frame)
		writeDone <- err
	}()
	<-started
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-writeDone:
		if err == nil {
			t.Fatal("write succeeded after Close")
		}
	case <-time.After(time.Second):
		t.Fatal("Close did not abort in-flight write")
	}
}

func TestBLETransportReadFraming(t *testing.T) {
	b := newTestBLETransport(t, nil)
	payload := []byte{companion.RespOk}
	want, err := companion.FrameEncode(companion.FrameTypeIncoming, payload)
	if err != nil {
		t.Fatal(err)
	}
	b.signals <- blePropsSignal(testTXChar, "org.bluez.GattCharacteristic1", "Value", payload)

	got := make([]byte, 0, len(want))
	for len(got) < len(want) {
		part := make([]byte, 2)
		n, err := b.Read(part)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, part[:n]...)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("read = %x, want %x", got, want)
	}
}

func TestBLETransportDisconnect(t *testing.T) {
	b := newTestBLETransport(t, nil)
	b.signals <- blePropsSignal(testDevicePath, "org.bluez.Device1", "Connected", false)
	_, err := b.Read(make([]byte, 16))
	if err == nil || !strings.Contains(err.Error(), "disconnected") {
		t.Fatalf("read after disconnect = %v, want ble disconnected", err)
	}
}

func TestWaitBLEReadyImmediateDisconnect(t *testing.T) {
	dev := fakeBLEDevice{Connected: false, ServicesResolved: false}
	start := time.Now()
	err := waitBLEReady(context.Background(), dev, time.Second)
	if err == nil || !strings.Contains(err.Error(), "disconnected") {
		t.Fatalf("waitBLEReady error = %v, want immediate disconnect", err)
	}
	if time.Since(start) > 500*time.Millisecond {
		t.Fatalf("waitBLEReady waited %v for an immediate disconnect", time.Since(start))
	}
}

type fakeBLEDevice struct {
	dbus.BusObject
	Connected        bool
	ServicesResolved bool
}

func (d fakeBLEDevice) GetProperty(prop string) (dbus.Variant, error) {
	switch prop {
	case "org.bluez.Device1.Connected":
		return dbus.MakeVariant(d.Connected), nil
	case "org.bluez.Device1.ServicesResolved":
		return dbus.MakeVariant(d.ServicesResolved), nil
	}
	return dbus.Variant{}, errors.New("unknown property " + prop)
}

func TestBLETransportClose(t *testing.T) {
	b := &bleTransport{
		signals: make(chan *dbus.Signal),
		inbox:   make(chan []byte),
		done:    make(chan struct{}),
	}
	closed := 0
	b.closeFn = func() { closed++ }
	go b.watch()

	readErr := make(chan error, 1)
	go func() {
		_, err := b.Read(make([]byte, 16))
		readErr <- err
	}()
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	if closed != 1 {
		t.Fatalf("closeFn called %d times, want 1", closed)
	}
	select {
	case err := <-readErr:
		if !errors.Is(err, io.EOF) {
			t.Fatalf("read after close = %v, want EOF", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Read did not unblock on Close")
	}
}

func TestBLETransportLinkRoundTrip(t *testing.T) {
	var b *bleTransport
	b = newTestBLETransport(t, func(ctx context.Context, payload []byte) error {
		if len(payload) < 2 || payload[0] != companion.CmdDeviceQuery {
			t.Fatalf("payload = %x, want CmdDeviceQuery", payload)
		}
		b.signals <- blePropsSignal(testTXChar, "org.bluez.GattCharacteristic1",
			"Value", []byte{companion.RespOk})
		return nil
	})
	link := NewLink(b)
	go link.Run()
	t.Cleanup(func() { _ = link.Close() })

	res, err := link.Request([]byte{companion.CmdDeviceQuery, companion.SupportedProtocolVersion},
		time.Second, companion.RespOk)
	if err != nil {
		t.Fatal(err)
	}
	if res.Resp.Code != companion.RespOk {
		t.Fatalf("response = 0x%02X, want RespOk", res.Resp.Code)
	}
}
