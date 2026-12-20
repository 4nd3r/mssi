// XDG paths: config and state directories, hashed per-source state file names and
// atomic file replacement. Nothing here knows about messages or the UI.
package main

import (
	"crypto/md5"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// dirs holds the XDG locations mssi uses: configuration under
// $XDG_CONFIG_HOME/mssi, prompt and message state under $XDG_STATE_HOME/mssi,
// runtime files (PID/lock) under $XDG_RUNTIME_DIR/mssi.
type dirs struct {
	config  string
	state   string
	runtime string
}

func xdgHome(env, fallback string) string {
	if v := os.Getenv(env); v != "" && filepath.IsAbs(v) {
		return v
	}
	home, err := os.UserHomeDir()
	if err != nil {
		home = "."
	}
	return filepath.Join(home, fallback)
}

func xdgRuntime() string {
	if v := os.Getenv("XDG_RUNTIME_DIR"); v != "" && filepath.IsAbs(v) {
		return v
	}
	return filepath.Join("/run/user", strconv.Itoa(os.Getuid()))
}

func newDirs() dirs {
	return dirs{
		config:  filepath.Join(xdgHome("XDG_CONFIG_HOME", ".config"), appName),
		state:   filepath.Join(xdgHome("XDG_STATE_HOME", filepath.Join(".local", "state")), appName),
		runtime: filepath.Join(xdgRuntime(), appName),
	}
}

func (d dirs) configFile() string { return filepath.Join(d.config, "config") }

// runtimeFile names the PID/lock file of one device target after its md5.
func (d dirs) runtimeFile(device string) string {
	sum := md5.Sum([]byte(device))
	return filepath.Join(d.runtime, hex.EncodeToString(sum[:]))
}

// stateFile names one state file after md5(device_pubkey + kind + source).
// Kind is "prompt" or "messages"; source is the channel PSK, contact public
// key, or device public key (control slot) in hex. Hashing keeps a directory
// listing from revealing who the user talks to, and salting with the device
// public key keeps the state of different companions apart.
func (d dirs) stateFile(deviceKey, kind, source string) string {
	sum := md5.Sum([]byte(deviceKey + kind + source))
	return filepath.Join(d.state, hex.EncodeToString(sum[:]))
}

// ensure creates the configuration, state and runtime directories. State holds
// prompt and message history, and runtime holds PID/lock files, so both are
// private to the user.
func (d dirs) ensure() error {
	if err := os.MkdirAll(d.config, 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(d.state, 0o700); err != nil {
		return err
	}
	return os.MkdirAll(d.runtime, 0o700)
}

// maxPromptHistory caps the prompt history per source or control slot.
const maxPromptHistory = 100

// readHistoryFile reads a prompt history file, one entry per line. A missing
// file is empty with no error; read failures return an error.
func readHistoryFile(path string) ([]string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var out []string
	for _, ln := range strings.Split(string(b), "\n") {
		ln = strings.TrimSuffix(ln, "\r")
		if ln != "" {
			out = append(out, ln)
		}
	}
	return out, nil
}

// loadHistory reads a prompt history file, returning nil on error and trimming
// over-cap files. Used by tests and callers that do not own state recovery.
func loadHistory(path string) []string {
	out, err := readHistoryFile(path)
	if err != nil {
		return nil
	}
	if len(out) > maxPromptHistory {
		out = out[len(out)-maxPromptHistory:]
		_ = writeHistory(path, out)
	}
	return out
}

// writeHistory replaces a prompt history file atomically.
func writeHistory(path string, entries []string) error {
	var b strings.Builder
	for _, e := range entries {
		b.WriteString(e)
		b.WriteString("\n")
	}
	return writeAtomic(path, []byte(b.String()))
}

// writeAtomic replaces path with data via a temporary file in the same
// directory, so a crash cannot leave a half-written state file.
func writeAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".tmp-")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}
