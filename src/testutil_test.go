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

// addLine appends a non-chat line to slot i for tests.
func (a *App) addLine(i int, text string) *line {
	if i < 0 || i >= len(a.slots) {
		return nil
	}
	return a.addLineSrc(a.slots[i].source, text)
}

// setSendScope is the single-step scope helper (plan + apply) used by tests.
// The send path uses the plan directly.
func (a *App) setSendScope(chIdx int) (bool, error) {
	plan := a.planSendScope(chIdx)
	if !plan.set {
		return false, nil
	}
	if err := a.applySendScope(plan); err != nil {
		return false, err
	}
	return true, nil
}

// setSlotSource binds a test target to slot i through the source registry.
func (a *App) setSlotSource(i int, t *target) *source {
	if t.id == "" {
		switch t.kind {
		case channelKind:
			if ch, ok := a.channelByIndex(t.chIdx); ok {
				t.id = channelSourceKey(ch).id
			} else {
				t.id = unknownChannelSourceKey(t.chIdx).id
			}
		case contactKind:
			if c, ok := a.contactByPrefix(t.prefix); ok {
				t.id = contactSourceKey(c.Pub).id
			} else {
				t.id = unknownContactSourceKey(t.prefix).id
			}
		}
	}
	src := &source{target: t}
	a.bindSlot(i, src)
	return src
}
