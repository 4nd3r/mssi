// BLE transport over BlueZ D-Bus. The companion must already be paired (for
// example with bluetoothctl); mssi starts an LE scan for the known MAC,
// connects, discovers the Nordic UART service and exchanges raw
// command/response payloads over GATT. The transport presents the same framed
// byte stream to Link as serial/TCP.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/OwlShack/meshcore-go/companion"
	"github.com/godbus/dbus/v5"
)

const (
	bluezService      = "org.bluez"
	bleWriteTimeout   = 10 * time.Second
	bleConnectTimeout = 20 * time.Second
	bleSetupTimeout   = 10 * time.Second
	bleCleanupTimeout = 2 * time.Second
)

var bleSignalMatch = []dbus.MatchOption{
	dbus.WithMatchSender(bluezService),
	dbus.WithMatchInterface("org.freedesktop.DBus.Properties"),
	dbus.WithMatchMember("PropertiesChanged"),
}

type managedObjects map[dbus.ObjectPath]map[string]map[string]dbus.Variant

// openBLE connects to the paired companion with the given MAC using BlueZ over
// the D-Bus system bus. The context cancels connection and setup attempts.
func openBLE(ctx context.Context, mac string) (io.ReadWriteCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("ble %s: %w", mac, err)
	}
	bus, err := dbus.ConnectSystemBus()
	if err != nil {
		return nil, fmt.Errorf("ble %s: system bus: %w", mac, err)
	}

	signals := make(chan *dbus.Signal, 256)
	var (
		device      dbus.BusObject
		txChar      dbus.BusObject
		adapter     dbus.BusObject
		watching    bool
		discovering bool
		released    bool
	)
	stopDiscovery := func() {
		if !discovering || adapter == nil {
			return
		}
		discovering = false
		dbusNotify(adapter, "org.bluez.Adapter1.StopDiscovery")
	}
	startDiscovery := func(adapterPath dbus.ObjectPath) error {
		adapter = bus.Object(bluezService, adapterPath)
		filterCtx, cancel := context.WithTimeout(ctx, bleCleanupTimeout)
		_ = adapter.CallWithContext(filterCtx, "org.bluez.Adapter1.SetDiscoveryFilter", 0,
			map[string]any{"Transport": "le"}).Err
		cancel()
		startCtx, cancel := context.WithTimeout(ctx, bleSetupTimeout)
		err := adapter.CallWithContext(startCtx, "org.bluez.Adapter1.StartDiscovery", 0).Err
		cancel()
		switch {
		case err == nil:
			discovering = true
			return nil
		case isDBusError(err, "org.bluez.Error.InProgress"):
			return nil
		}
		return fmt.Errorf("start discovery: %w", err)
	}
	release := func(stopNotify, disconnect bool) {
		if released {
			return
		}
		released = true
		stopDiscovery()
		if stopNotify && txChar != nil {
			dbusNotify(txChar, "org.bluez.GattCharacteristic1.StopNotify")
		}
		if disconnect && device != nil {
			dbusNotify(device, "org.bluez.Device1.Disconnect")
		}
		if watching {
			bus.RemoveSignal(signals)
			_ = bus.RemoveMatchSignal(bleSignalMatch...)
		}
		_ = bus.Close()
	}

	objs, err := bluezObjects(ctx, bus)
	if err != nil {
		release(false, false)
		return nil, fmt.Errorf("ble %s: %w", mac, err)
	}
	devicePath, findErr := findBLEDevice(objs, mac)
	var connected bool
	var ownsConnection bool
	if findErr == nil {
		var ok bool
		connected, ok = variantBool(objs[devicePath]["org.bluez.Device1"], "Connected")
		if !ok {
			release(false, false)
			return nil, fmt.Errorf("ble %s: missing Connected property", mac)
		}
		device = bus.Object(bluezService, devicePath)
	}
	if findErr != nil || !connected {
		var adapterPath dbus.ObjectPath
		if findErr == nil {
			adapterPath = adapterPathOf(devicePath)
		} else {
			adapterPath, err = findBLEAdapter(objs)
			if err != nil {
				release(false, false)
				return nil, fmt.Errorf("ble %s: %w", mac, err)
			}
		}
		if err := startDiscovery(adapterPath); err != nil {
			release(false, false)
			return nil, fmt.Errorf("ble %s: %w", mac, err)
		}
		if findErr != nil {
			devicePath, objs, err = waitBLEDevice(ctx, bus, mac, bleSetupTimeout)
			if err != nil {
				release(false, false)
				return nil, fmt.Errorf("ble %s: %w", mac, err)
			}
			device = bus.Object(bluezService, devicePath)
			var ok bool
			connected, ok = variantBool(objs[devicePath]["org.bluez.Device1"], "Connected")
			if !ok {
				release(false, false)
				return nil, fmt.Errorf("ble %s: missing Connected property", mac)
			}
		}
		if !connected {
			connCtx, cancel := context.WithTimeout(ctx, bleConnectTimeout)
			err := device.CallWithContext(connCtx, "org.bluez.Device1.Connect", 0).Err
			cancel()
			if err != nil {
				if !isDBusError(err, "org.bluez.Error.AlreadyConnected") {
					release(false, true)
					return nil, fmt.Errorf("ble %s: connect: %w", mac, err)
				}
			} else {
				ownsConnection = true
			}
		}
	}

	if err := waitBLEReady(ctx, device, bleSetupTimeout); err != nil {
		release(false, ownsConnection)
		return nil, fmt.Errorf("ble %s: %w", mac, err)
	}
	stopDiscovery()

	// Services are resolved only after the connection is up; read the object
	// tree again to find the GATT paths.
	objs, err = bluezObjects(ctx, bus)
	if err != nil {
		release(false, ownsConnection)
		return nil, fmt.Errorf("ble %s: %w", mac, err)
	}
	txPath, rxPath, err := findBLEUART(objs, devicePath)
	if err != nil {
		release(false, ownsConnection)
		return nil, fmt.Errorf("ble %s: %w", mac, err)
	}
	txChar = bus.Object(bluezService, txPath)
	rxChar := bus.Object(bluezService, rxPath)

	// Watch only after setup so stale connection signals from before this
	// connection cannot be mistaken for a disconnect.
	bus.Signal(signals)
	watching = true
	if err := bus.AddMatchSignal(bleSignalMatch...); err != nil {
		release(false, ownsConnection)
		return nil, fmt.Errorf("ble %s: watch signals: %w", mac, err)
	}

	writeCtx, writeCancel := context.WithCancel(context.Background())
	b := &bleTransport{
		ctx:        writeCtx,
		cancel:     writeCancel,
		signals:    signals,
		devicePath: devicePath,
		txPath:     txPath,
		inbox:      make(chan []byte, 256),
		done:       make(chan struct{}),
		writeFn: func(ctx context.Context, payload []byte) error {
			return rxChar.CallWithContext(ctx, "org.bluez.GattCharacteristic1.WriteValue",
				0, payload, map[string]any{"type": "request"}).Err
		},
		closeFn: func() { release(true, ownsConnection) },
	}
	go b.watch()

	notifyCtx, cancel := context.WithTimeout(ctx, bleSetupTimeout)
	err = txChar.CallWithContext(notifyCtx, "org.bluez.GattCharacteristic1.StartNotify", 0).Err
	cancel()
	if err != nil {
		_ = b.Close()
		return nil, fmt.Errorf("ble %s: enable notifications: %w", mac, err)
	}
	return b, nil
}

func bluezObjects(ctx context.Context, bus *dbus.Conn) (managedObjects, error) {
	var objs managedObjects
	err := bus.Object(bluezService, "/").CallWithContext(ctx,
		"org.freedesktop.DBus.ObjectManager.GetManagedObjects", 0).Store(&objs)
	if err != nil {
		return nil, fmt.Errorf("BlueZ object manager: %w", err)
	}
	return objs, nil
}

func findBLEDevice(objs managedObjects, mac string) (dbus.ObjectPath, error) {
	var matches []dbus.ObjectPath
	for path, ifaces := range objs {
		props, ok := ifaces["org.bluez.Device1"]
		if !ok {
			continue
		}
		addr, _ := props["Address"].Value().(string)
		if strings.EqualFold(addr, mac) {
			matches = append(matches, path)
		}
	}
	if len(matches) == 0 {
		return "", errors.New("not known to BlueZ (pair it with bluetoothctl first)")
	}
	sort.Slice(matches, func(i, j int) bool { return matches[i] < matches[j] })
	return matches[0], nil
}

func adapterPathOf(devicePath dbus.ObjectPath) dbus.ObjectPath {
	path := string(devicePath)
	if i := strings.LastIndexByte(path, '/'); i > 0 {
		return dbus.ObjectPath(path[:i])
	}
	return ""
}

func findBLEAdapter(objs managedObjects) (dbus.ObjectPath, error) {
	var powered, all []dbus.ObjectPath
	for path, ifaces := range objs {
		props, ok := ifaces["org.bluez.Adapter1"]
		if !ok {
			continue
		}
		all = append(all, path)
		if on, _ := variantBool(props, "Powered"); on {
			powered = append(powered, path)
		}
	}
	candidates := powered
	if len(candidates) == 0 {
		candidates = all
	}
	if len(candidates) == 0 {
		return "", errors.New("no Bluetooth adapter found")
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i] < candidates[j] })
	return candidates[0], nil
}

func waitBLEDevice(ctx context.Context, bus *dbus.Conn, mac string, timeout time.Duration) (dbus.ObjectPath, managedObjects, error) {
	deadline := time.Now().Add(timeout)
	for {
		if err := ctx.Err(); err != nil {
			return "", nil, err
		}
		objs, err := bluezObjects(ctx, bus)
		if err != nil {
			return "", nil, err
		}
		path, err := findBLEDevice(objs, mac)
		if err == nil {
			return path, objs, nil
		}
		if time.Now().After(deadline) {
			return "", nil, err
		}
		if !sleepBLE(ctx, 100*time.Millisecond) {
			return "", nil, ctx.Err()
		}
	}
}

func sleepBLE(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func findBLEUART(objs managedObjects, devicePath dbus.ObjectPath) (tx, rx dbus.ObjectPath, err error) {
	paths := make([]dbus.ObjectPath, 0, len(objs))
	for path := range objs {
		paths = append(paths, path)
	}
	sort.Slice(paths, func(i, j int) bool { return paths[i] < paths[j] })
	prefix := string(devicePath) + "/"

	var service dbus.ObjectPath
	for _, path := range paths {
		if !strings.HasPrefix(string(path), prefix) {
			continue
		}
		props, ok := objs[path]["org.bluez.GattService1"]
		if !ok {
			continue
		}
		uuid, _ := props["UUID"].Value().(string)
		if strings.EqualFold(uuid, companion.BLEServiceUUID) {
			service = path
			break
		}
	}
	if service == "" {
		return "", "", errors.New("Nordic UART service not found")
	}

	for _, path := range paths {
		props, ok := objs[path]["org.bluez.GattCharacteristic1"]
		if !ok {
			continue
		}
		svc, _ := props["Service"].Value().(dbus.ObjectPath)
		if svc != service {
			continue
		}
		uuid, _ := props["UUID"].Value().(string)
		switch {
		case strings.EqualFold(uuid, companion.BLECharacteristicTxUUID):
			tx = path
		case strings.EqualFold(uuid, companion.BLECharacteristicRxUUID):
			rx = path
		}
	}
	if tx == "" || rx == "" {
		return "", "", errors.New("Nordic UART characteristics not found")
	}
	return tx, rx, nil
}

func waitBLEReady(ctx context.Context, device dbus.BusObject, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		connected, err := boolProperty(device, "org.bluez.Device1.Connected")
		if err != nil {
			return fmt.Errorf("read Connected: %w", err)
		}
		if !connected {
			return errors.New("disconnected during connect")
		}
		resolved, err := boolProperty(device, "org.bluez.Device1.ServicesResolved")
		if err != nil {
			return fmt.Errorf("read ServicesResolved: %w", err)
		}
		if connected && resolved {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timeout waiting for BlueZ services (connected=%v resolved=%v)",
				connected, resolved)
		}
		if !sleepBLE(ctx, 50*time.Millisecond) {
			return ctx.Err()
		}
	}
}

func boolProperty(obj dbus.BusObject, prop string) (bool, error) {
	v, err := obj.GetProperty(prop)
	if err != nil {
		return false, err
	}
	b, ok := v.Value().(bool)
	if !ok {
		return false, fmt.Errorf("%s: unexpected type %T", prop, v.Value())
	}
	return b, nil
}

func variantBool(props map[string]dbus.Variant, name string) (bool, bool) {
	v, ok := props[name]
	if !ok {
		return false, false
	}
	b, ok := v.Value().(bool)
	return b, ok
}

func isDBusError(err error, name string) bool {
	switch e := err.(type) {
	case dbus.Error:
		return e.Name == name
	case *dbus.Error:
		return e.Name == name
	}
	return false
}

// dbusNotify sends a best-effort method call without waiting for a reply, so
// teardown does not stall on BlueZ's asynchronous disconnect.
func dbusNotify(obj dbus.BusObject, method string, args ...any) {
	if obj == nil {
		return
	}
	_ = obj.CallWithContext(context.Background(), method, dbus.FlagNoReplyExpected, args...).Err
}

// bleTransport bridges the serial-framed byte stream Link expects with the
// bare GATT payloads BLE carries. One write is one command frame; each TX
// notification becomes one incoming frame.
type bleTransport struct {
	ctx        context.Context // canceled on close so in-flight writes abort
	cancel     context.CancelFunc
	signals    chan *dbus.Signal
	devicePath dbus.ObjectPath
	txPath     dbus.ObjectPath

	writeFn func(context.Context, []byte) error
	closeFn func()

	inbox     chan []byte
	done      chan struct{}
	doneOnce  sync.Once
	closeOnce sync.Once
	errMu     sync.Mutex
	err       error
	pending   []byte // guarded by the single Link.Run reader
}

func (b *bleTransport) fail(err error) {
	b.errMu.Lock()
	if b.err == nil {
		b.err = err
	}
	b.errMu.Unlock()
	b.doneOnce.Do(func() {
		close(b.done)
		if b.cancel != nil {
			b.cancel()
		}
	})
}

func (b *bleTransport) readError() error {
	b.errMu.Lock()
	defer b.errMu.Unlock()
	if b.err != nil {
		return b.err
	}
	return io.EOF
}

func (b *bleTransport) watch() {
	for {
		select {
		case sig, ok := <-b.signals:
			if !ok {
				select {
				case <-b.done:
					return
				default:
				}
				b.fail(errors.New("ble signal channel closed"))
				return
			}
			b.handleSignal(sig)
		case <-b.done:
			return
		}
	}
}

func (b *bleTransport) handleSignal(sig *dbus.Signal) {
	if sig == nil || sig.Name != "org.freedesktop.DBus.Properties.PropertiesChanged" ||
		len(sig.Body) < 2 {
		return
	}
	iface, _ := sig.Body[0].(string)
	changes, ok := sig.Body[1].(map[string]dbus.Variant)
	if !ok {
		return
	}
	switch sig.Path {
	case b.devicePath:
		if iface != "org.bluez.Device1" {
			return
		}
		if v, ok := changes["Connected"]; ok {
			if connected, ok := v.Value().(bool); ok && !connected {
				b.fail(errors.New("ble disconnected"))
			}
		}
	case b.txPath:
		if iface != "org.bluez.GattCharacteristic1" {
			return
		}
		v, ok := changes["Value"]
		if !ok {
			return
		}
		data, ok := v.Value().([]byte)
		if !ok || len(data) == 0 {
			return
		}
		frame, err := companion.FrameEncode(companion.FrameTypeIncoming, data)
		if err != nil {
			return
		}
		select {
		case b.inbox <- frame:
		case <-b.done:
		}
	}
}

func (b *bleTransport) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for len(b.pending) == 0 {
		select {
		case chunk := <-b.inbox:
			b.pending = chunk
		default:
			select {
			case chunk := <-b.inbox:
				b.pending = chunk
			case <-b.done:
				return 0, b.readError()
			}
		}
	}
	n := copy(p, b.pending)
	b.pending = b.pending[n:]
	return n, nil
}

func (b *bleTransport) Write(p []byte) (int, error) {
	select {
	case <-b.done:
		return 0, b.readError()
	default:
	}
	frame, err := companion.FrameDecode(p)
	if err != nil {
		return 0, fmt.Errorf("ble frame: %w", err)
	}
	if frame.Type != companion.FrameTypeOutgoing ||
		len(p) != companion.FrameHeaderSize+len(frame.Data) {
		return 0, errors.New("ble frame: invalid outgoing frame")
	}
	if b.writeFn == nil {
		return 0, errors.New("ble transport not writable")
	}
	base := b.ctx
	if base == nil {
		base = context.Background()
	}
	ctx, cancel := context.WithTimeout(base, bleWriteTimeout)
	defer cancel()
	if err := b.writeFn(ctx, frame.Data); err != nil {
		return 0, fmt.Errorf("ble write: %w", err)
	}
	return len(p), nil
}

func (b *bleTransport) Close() error {
	b.closeOnce.Do(func() {
		b.doneOnce.Do(func() {
			close(b.done)
			if b.cancel != nil {
				b.cancel()
			}
		})
		if b.closeFn != nil {
			b.closeFn()
		}
	})
	return nil
}
