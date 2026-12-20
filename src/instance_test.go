package main

import (
	"crypto/md5"
	"encoding/hex"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestDeviceAddr(t *testing.T) {
	dir := t.TempDir()
	realDev := filepath.Join(dir, "ttyACM0")
	if err := os.WriteFile(realDev, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	stable := filepath.Join(dir, "serial-tty", "by-id")
	if err := os.MkdirAll(filepath.Dir(stable), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realDev, stable); err != nil {
		t.Fatal(err)
	}
	if got, want := deviceAddr(stable), deviceAddr(realDev); got != want {
		t.Fatalf("stable path addr = %q, real device addr = %q", got, want)
	}
	if got, want := deviceAddr("aa:bb:cc:dd:ee:ff"), "AA:BB:CC:DD:EE:FF"; got != want {
		t.Fatalf("BLE addr = %q, want %q", got, want)
	}
	for _, host := range []string{"192.168.1.50", "Example.Example", "host:5001"} {
		if got := deviceAddr(host); got != host {
			t.Errorf("host addr %q changed to %q", host, got)
		}
	}
}

func TestRuntimeFileName(t *testing.T) {
	d := dirs{runtime: "/run/user/42/mssi"}
	const dev = "example-device"
	sum := md5.Sum([]byte(dev))
	want := filepath.Join(d.runtime, hex.EncodeToString(sum[:]))
	if got := d.runtimeFile(dev); got != want {
		t.Fatalf("runtime file = %q, want %q", got, want)
	}
	if strings.Contains(want, dev) {
		t.Fatal("runtime file name leaks the device target")
	}
}

func TestInstanceLockBusyTimeout(t *testing.T) {
	d := dirs{runtime: filepath.Join(t.TempDir(), "mssi")}
	if err := os.MkdirAll(d.runtime, 0o700); err != nil {
		t.Fatal(err)
	}
	first, _, err := d.acquireInstanceWith("dev", 1234, 0, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()

	var killed []int
	kill := func(pid int) error { killed = append(killed, pid); return nil }
	_, _, err = d.acquireInstanceWith("dev", 5678, 30*time.Millisecond, 5*time.Millisecond, kill)
	if err == nil || !strings.Contains(err.Error(), "1234") {
		t.Fatalf("second acquire = %v, want timeout error naming pid 1234", err)
	}
	if len(killed) != 1 || killed[0] != 1234 {
		t.Fatalf("killed = %v, want one SIGTERM to 1234", killed)
	}
	// A different device has its own runtime file.
	other, stopped, err := d.acquireInstanceWith("other", 5678, 0, 0, nil)
	if err != nil {
		t.Fatalf("other device lock: %v", err)
	}
	if stopped != 0 {
		t.Fatalf("other device stopped pid %d", stopped)
	}
	other.Close()
}

func TestInstanceTakesOverFromRunning(t *testing.T) {
	d := dirs{runtime: filepath.Join(t.TempDir(), "mssi")}
	if err := os.MkdirAll(d.runtime, 0o700); err != nil {
		t.Fatal(err)
	}
	first, _, err := d.acquireInstanceWith("dev", 1234, 0, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()

	var killed []int
	kill := func(pid int) error {
		killed = append(killed, pid)
		first.Close() // simulate the old instance exiting on SIGTERM
		return nil
	}
	second, stopped, err := d.acquireInstanceWith("dev", 5678, time.Second, 5*time.Millisecond, kill)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if len(killed) != 1 || killed[0] != 1234 {
		t.Fatalf("killed = %v, want one SIGTERM to 1234", killed)
	}
	if stopped != 1234 {
		t.Fatalf("stopped = %d, want 1234", stopped)
	}
	b, err := os.ReadFile(d.runtimeFile("dev"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(b)) != "5678" {
		t.Fatalf("pid file = %q, want 5678", strings.TrimSpace(string(b)))
	}
}

func TestInstanceLockStaleFileOverwritten(t *testing.T) {
	d := dirs{runtime: filepath.Join(t.TempDir(), "mssi")}
	if err := os.MkdirAll(d.runtime, 0o700); err != nil {
		t.Fatal(err)
	}
	path := d.runtimeFile("dev")
	if err := os.WriteFile(path, []byte("999999\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	lock, stopped, err := d.acquireInstanceWith("dev", 4242, 0, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if stopped != 0 {
		t.Fatalf("stale pid file stopped instance %d", stopped)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(b)) != strconv.Itoa(4242) {
		t.Fatalf("pid file = %q, want 4242", strings.TrimSpace(string(b)))
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	// After release a new instance can take the same file over.
	lock, stopped, err = d.acquireInstanceWith("dev", 4343, 0, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if stopped != 0 {
		t.Fatalf("released lock stopped instance %d", stopped)
	}
	lock.Close()
}

func TestInstanceCloseClearsPID(t *testing.T) {
	d := dirs{runtime: filepath.Join(t.TempDir(), "mssi")}
	if err := os.MkdirAll(d.runtime, 0o700); err != nil {
		t.Fatal(err)
	}
	lock, _, err := d.acquireInstanceWith("dev", 4321, 0, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(d.runtimeFile("dev"))
	if err != nil {
		t.Fatal(err)
	}
	if len(b) != 0 {
		t.Fatalf("pid file after close = %q, want empty", b)
	}
}
