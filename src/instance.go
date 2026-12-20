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
	"time"
)

const (
	// instanceWaitTimeout bounds how long a new instance waits for the old one
	// to exit after SIGTERM.
	instanceWaitTimeout  = 5 * time.Second
	instancePollInterval = 25 * time.Millisecond
)

type instanceLock struct {
	f *os.File
}

// Close unlocks and closes the runtime file.
func (l *instanceLock) Close() error {
	if l == nil || l.f == nil {
		return nil
	}
	// Clear the PID while still holding the lock so a clean exit leaves no
	// stale PID for the next acquisition to signal.
	_ = l.f.Truncate(0)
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

// acquireInstance takes the device's runtime lock and records pid in it. If
// another live instance holds the lock, it is asked to quit with SIGTERM and
// we wait until it releases the lock. The returned int is the PID we stopped,
// or 0 if no previous instance was running.
func (d dirs) acquireInstance(device string, pid int) (*instanceLock, int, error) {
	return d.acquireInstanceWith(device, pid, instanceWaitTimeout, instancePollInterval,
		func(pid int) error { return syscall.Kill(pid, syscall.SIGTERM) })
}

func (d dirs) acquireInstanceWith(device string, pid int, timeout, poll time.Duration,
	kill func(int) error) (*instanceLock, int, error) {
	path := d.runtimeFile(device)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, 0, err
	}
	busy := func(err error) bool {
		return errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN)
	}
	err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if err != nil && !busy(err) {
		f.Close()
		return nil, 0, fmt.Errorf("lock %s: %w", path, err)
	}

	stoppedPID := 0
	if err != nil {
		// The file is locked by another instance. Read its PID, terminate it
		// once, and wait for the lock to be released.
		oldPID := 0
		signaled := false
		deadline := time.Now().Add(timeout)
		for err != nil {
			if !signaled {
				// Wait one poll interval before reading a busy file so a new
				// owner that just acquired the lock can write its PID instead
				// of leaving a prior run's stale value for us to signal.
				if poll > 0 {
					time.Sleep(poll)
				}
				if _, serr := f.Seek(0, io.SeekStart); serr == nil {
					if p := readInstancePID(f); p > 0 {
						oldPID = p
						kerr := kill(p)
						if kerr != nil && !errors.Is(kerr, syscall.ESRCH) {
							f.Close()
							return nil, 0, fmt.Errorf("stop running instance pid %d: %w", p, kerr)
						}
						if kerr == nil {
							stoppedPID = p
						}
						signaled = true
					}
				}
			}
			err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
			if err == nil {
				break
			}
			if !busy(err) {
				f.Close()
				return nil, 0, fmt.Errorf("lock %s: %w", path, err)
			}
			remaining := time.Until(deadline)
			if remaining <= 0 {
				f.Close()
				if oldPID > 0 {
					return nil, 0, fmt.Errorf("running instance pid %d did not exit within %s", oldPID, timeout)
				}
				return nil, 0, fmt.Errorf("running instance did not exit within %s", timeout)
			}
			if remaining > poll {
				remaining = poll
			}
			time.Sleep(remaining)
		}
	}

	if err := writeInstancePID(f, pid); err != nil {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close()
		return nil, 0, fmt.Errorf("write pid %s: %w", path, err)
	}
	return &instanceLock{f: f}, stoppedPID, nil
}
