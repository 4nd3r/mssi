// Per-device single-instance locking: a runtime file named after the device
// identity holds the owning PID and is held under an exclusive flock for the
// lifetime of the process. The kernel releases the lock on exit or crash.

package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"syscall"
)

type instanceLock struct {
	f *os.File
}

// Close unlocks and closes the runtime file.
func (l *instanceLock) Close() error {
	if l == nil || l.f == nil {
		return nil
	}
	err := syscall.Flock(int(l.f.Fd()), syscall.LOCK_UN)
	if cerr := l.f.Close(); err == nil {
		err = cerr
	}
	l.f = nil
	return err
}

// readInstancePID returns the PID stored in f, or 0 if it is missing or
// malformed.
func readInstancePID(f *os.File) int {
	b, err := io.ReadAll(io.LimitReader(f, 64))
	if err != nil {
		return 0
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 0 {
		return 0
	}
	return pid
}

// writeInstancePID replaces the runtime file contents with pid.
func writeInstancePID(f *os.File, pid int) error {
	if err := f.Truncate(0); err != nil {
		return err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	_, err := fmt.Fprintf(f, "%d\n", pid)
	return err
}

// acquireInstance locks the runtime file for device and records pid in it.
// If another live instance holds the lock, it returns an error naming that
// instance's PID.
func (d dirs) acquireInstance(device string, pid int) (*instanceLock, error) {
	path := d.runtimeFile(device)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			old := readInstancePID(f)
			f.Close()
			if old > 0 {
				return nil, fmt.Errorf("another mssi instance is running (pid %d)", old)
			}
			return nil, errors.New("another mssi instance is running")
		}
		f.Close()
		return nil, fmt.Errorf("lock %s: %w", path, err)
	}
	if err := writeInstancePID(f, pid); err != nil {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close()
		return nil, fmt.Errorf("write pid %s: %w", path, err)
	}
	return &instanceLock{f: f}, nil
}
