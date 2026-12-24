// Connection target handling: turn the CLI argument (or the config "device"
// value) into a byte stream. Serial at 115200, TCP with a default port, BLE
// through BlueZ D-Bus (already paired).
package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"go.bug.st/serial"
)

var macRE = regexp.MustCompile(`^([0-9A-Fa-f]{2}:){5}[0-9A-Fa-f]{2}$`)

// transportKind is how a target argument is interpreted.
type transportKind int

const (
	transportSerial transportKind = iota
	transportTCP
	transportBLE
)

// classifyTransport maps a target argument to its transport without opening it:
// an absolute path is serial, a 6-octet colon-separated hex MAC is BLE, and
// anything else is a TCP hostname with optional port.
func classifyTransport(arg string) transportKind {
	switch {
	case strings.HasPrefix(arg, "/"):
		return transportSerial
	case macRE.MatchString(arg):
		return transportBLE
	}
	return transportTCP
}

// deviceAddr is the identity used to detect another instance on the same
// device. Serial paths are resolved through symlinks so a stable path and its
// /dev/ttyACMx target match; BLE MAC addresses are case-insensitive. TCP
// targets stay as entered. The original target is kept for opening and logs.
func deviceAddr(target string) string {
	switch classifyTransport(target) {
	case transportSerial:
		if resolved, err := filepath.EvalSymlinks(target); err == nil {
			return filepath.Clean(resolved)
		}
		return filepath.Clean(target)
	case transportBLE:
		return strings.ToUpper(target)
	}
	return target
}

// openTransport turns the single CLI argument into a byte stream.
//
//	/dev/ttyACM0, /dev/serial/by-id/…     -> serial 115200 (absolute path)
//	aa:bb:cc:dd:ee:ff                     -> BLE via BlueZ (already paired)
//	host or host:port                     -> TCP (default port 5000)
func openTransport(ctx context.Context, arg string) (io.ReadWriteCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch classifyTransport(arg) {
	case transportBLE:
		return openBLE(ctx, arg)
	case transportSerial:
		port, err := openSerial(arg)
		if err == nil && ctx.Err() != nil {
			_ = port.Close()
			return nil, ctx.Err()
		}
		return port, err
	}
	return openTCP(ctx, arg)
}

func openSerial(dev string) (io.ReadWriteCloser, error) {
	port, err := serial.Open(dev, &serial.Mode{
		BaudRate: 115200,
		DataBits: 8,
		Parity:   serial.NoParity,
		StopBits: serial.OneStopBit,
	})
	if err != nil {
		return nil, fmt.Errorf("serial %s: %w", dev, err)
	}
	return port, nil
}

func openTCP(ctx context.Context, arg string) (io.ReadWriteCloser, error) {
	addr := arg
	if _, _, err := net.SplitHostPort(arg); err != nil {
		addr = net.JoinHostPort(arg, "5000")
	}
	dialer := net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("tcp %s: %w", addr, err)
	}
	return conn, nil
}
