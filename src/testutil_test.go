package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// writeFile writes a test file, creating parent directories.
func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// runUpdates waits for posted UI work and runs everything queued, oldest
// first. Tests use it instead of draining the internal queue by hand.
func runUpdates(t *testing.T, app *App) {
	t.Helper()
	select {
	case <-app.updates.wake:
	case <-time.After(3 * time.Second):
		t.Fatal("no UI update posted")
	}
	for _, f := range app.updates.take() {
		f()
	}
}

// mustConfig loads a test config, failing the test on malformed JSON.
func mustConfig(t *testing.T, path string) *scopeConfig {
	t.Helper()
	cfg, err := loadScopeConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}
