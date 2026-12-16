package main

import (
	"crypto/md5"
	"encoding/hex"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestDeviceKey(t *testing.T) {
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
	if got, want := deviceKey(stable), deviceKey(realDev); got != want {
		t.Fatalf("stable path key = %q, real device key = %q", got, want)
	}
	if got, want := deviceKey("aa:bb:cc:dd:ee:ff"), "AA:BB:CC:DD:EE:FF"; got != want {
		t.Fatalf("BLE key = %q, want %q", got, want)
	}
	for _, host := range []string{"192.168.1.50", "Example.Example", "host:5001"} {
		if got := deviceKey(host); got != host {
			t.Errorf("host key %q changed to %q", host, got)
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

func TestInstanceLockBusy(t *testing.T) {
	d := dirs{runtime: filepath.Join(t.TempDir(), "mssi")}
	if err := os.MkdirAll(d.runtime, 0o700); err != nil {
		t.Fatal(err)
	}
	first, err := d.acquireInstance("dev", 1234)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()

	_, err = d.acquireInstance("dev", 5678)
	if err == nil || !strings.Contains(err.Error(), "1234") {
		t.Fatalf("second acquire = %v, want busy error naming pid 1234", err)
	}
	// A different device has its own runtime file.
	other, err := d.acquireInstance("other", 5678)
	if err != nil {
		t.Fatalf("other device lock: %v", err)
	}
	other.Close()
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
	lock, err := d.acquireInstance("dev", 4242)
	if err != nil {
		t.Fatal(err)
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
	lock, err = d.acquireInstance("dev", 4343)
	if err != nil {
		t.Fatal(err)
	}
	lock.Close()
}
