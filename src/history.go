// Prompt history: recall, recording, per-source load and persistence error
// reporting.

package main

import (
	"errors"
	"fmt"
	"os"
	"sort"
	"time"
)

// migrateSourceState renames the state files of an adopted in-memory source
// from its fallback ID to its full-key ID. On conflict it leaves the files and
// old histSource in place; a later fresh load merges the two files safely.
func (a *App) migrateSourceState(src *source, oldID, newID string) {
	if src == nil {
		return
	}
	if oldID == "" || newID == "" || oldID == newID {
		src.histSource = newID
		return
	}
	if a.dirs.state == "" || a.devKey == "" {
		src.histSource = newID
		return
	}
	kinds := []string{"prompt", "messages"}
	oldPaths := make([]string, len(kinds))
	newPaths := make([]string, len(kinds))
	for i, kind := range kinds {
		oldPaths[i] = a.dirs.stateFile(a.devKey, kind, oldID)
		newPaths[i] = a.dirs.stateFile(a.devKey, kind, newID)
		if _, err := os.Stat(newPaths[i]); err == nil {
			a.logWarn("state", "migrate %s: destination %s exists", oldID, newID)
			return
		} else if !errors.Is(err, os.ErrNotExist) {
			a.noteStateErr(fmt.Errorf("migrate state %s: %w", oldID, err))
			return
		}
		if _, err := os.Stat(oldPaths[i]); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				oldPaths[i] = ""
				continue
			}
			a.noteStateErr(fmt.Errorf("migrate state %s: %w", oldID, err))
			return
		}
	}
	var moved [][2]string
	for i := range kinds {
		if oldPaths[i] == "" {
			continue
		}
		if err := os.Rename(oldPaths[i], newPaths[i]); err != nil {
			for j := len(moved) - 1; j >= 0; j-- {
				_ = os.Rename(moved[j][1], moved[j][0])
			}
			a.noteStateErr(fmt.Errorf("migrate state %s: %w", oldID, err))
			return
		}
		moved = append(moved, [2]string{oldPaths[i], newPaths[i]})
	}
	src.histSource = newID
}

// migrateStateFiles migrates fallback state files from oldID to newID on a
// fresh source load. Existing destination files are merged with the old files
// rather than overwritten.
func (a *App) migrateStateFiles(oldID, newID string) error {
	if oldID == "" || newID == "" || oldID == newID || a.dirs.state == "" || a.devKey == "" {
		return nil
	}
	if err := a.migrateHistoryFile(
		a.dirs.stateFile(a.devKey, "prompt", oldID),
		a.dirs.stateFile(a.devKey, "prompt", newID),
	); err != nil {
		return err
	}
	return a.migrateMessagesFile(
		a.dirs.stateFile(a.devKey, "messages", oldID),
		a.dirs.stateFile(a.devKey, "messages", newID),
	)
}

func pathExists(path string) (bool, error) {
	_, err := os.Stat(path)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return false, err
}

func (a *App) migrateHistoryFile(oldPath, newPath string) error {
	oldExists, err := pathExists(oldPath)
	if err != nil || !oldExists {
		return err
	}
	newExists, err := pathExists(newPath)
	if err != nil {
		return err
	}
	if !newExists {
		return os.Rename(oldPath, newPath)
	}
	oldHist, err := readHistoryFile(oldPath)
	if err != nil {
		return err
	}
	newHist, err := readHistoryFile(newPath)
	if err != nil {
		return err
	}
	oldInfo, oldStatErr := os.Stat(oldPath)
	newInfo, newStatErr := os.Stat(newPath)
	var merged []string
	if oldStatErr == nil && newStatErr == nil && oldInfo.ModTime().After(newInfo.ModTime()) {
		merged = append(append([]string{}, newHist...), oldHist...)
	} else {
		merged = append(append([]string{}, oldHist...), newHist...)
	}
	if len(merged) > maxPromptHistory {
		merged = merged[len(merged)-maxPromptHistory:]
	}
	if err := writeHistory(newPath, merged); err != nil {
		return err
	}
	return os.Remove(oldPath)
}

func sameMessage(a, b *message) bool {
	return a.Timestamp == b.Timestamp && a.Sender == b.Sender &&
		a.Message == b.Message && a.Own == b.Own && a.Scope == b.Scope &&
		a.Ack == b.Ack && a.Reply == b.Reply && a.Queue == b.Queue &&
		a.Reps == b.Reps && a.Obs == b.Obs
}

func (a *App) migrateMessagesFile(oldPath, newPath string) error {
	oldExists, err := pathExists(oldPath)
	if err != nil || !oldExists {
		return err
	}
	newExists, err := pathExists(newPath)
	if err != nil {
		return err
	}
	if !newExists {
		return os.Rename(oldPath, newPath)
	}
	oldMsgs, err := readMessages(oldPath)
	if err != nil {
		return err
	}
	newMsgs, err := readMessages(newPath)
	if err != nil {
		return err
	}
	merged := append(append([]*message{}, newMsgs...), oldMsgs...)
	sort.SliceStable(merged, func(i, j int) bool {
		return merged[i].Timestamp < merged[j].Timestamp
	})
	deduped := merged[:0]
	for _, m := range merged {
		if len(deduped) > 0 && sameMessage(deduped[len(deduped)-1], m) {
			continue
		}
		deduped = append(deduped, m)
	}
	merged = deduped
	if len(merged) > maxMessageHistory {
		merged = merged[len(merged)-maxMessageHistory:]
	}
	if err := writeMessages(newPath, merged); err != nil {
		return err
	}
	return os.Remove(oldPath)
}

// historyMove walks the current source's prompt history; d > 0 goes back in time.
func (a *App) historyMove(d int) {
	s := a.slots[a.cur]
	n := len(s.hist)
	if n == 0 {
		return
	}
	if s.histPos == 0 {
		if d < 0 {
			return
		}
		s.draft = string(a.input)
		s.histPos = 1
	} else {
		s.histPos += d
	}
	if s.histPos < 0 {
		s.histPos = 0
	}
	if s.histPos > n {
		s.histPos = n
	}
	text := s.draft
	if s.histPos > 0 {
		text = s.hist[n-s.histPos]
	}
	a.input = clampInput([]rune(text), a.inputLimit())
	a.curPos = len(a.input)
	a.dirty = true
}

// recordHistory appends a submitted line to the source's history and file,
// unless it repeats the previous entry.
func (a *App) recordHistory(s *slot, text string) {
	if n := len(s.hist); n > 0 && s.hist[n-1] == text {
		return
	}
	s.hist = append(s.hist, text)
	if len(s.hist) > maxPromptHistory {
		s.hist = s.hist[len(s.hist)-maxPromptHistory:]
	}
	if a.dirs.state != "" && a.devKey != "" && s.histSource != "" {
		a.noteStateErr(writeHistory(a.dirs.stateFile(a.devKey, "prompt", s.histSource), s.hist))
	}
}

// quarantineStateFile renames a corrupt/unreadable state file aside, logs a
// warning, and returns true when a fresh file can be started.
func (a *App) quarantineStateFile(path string, err error) bool {
	backup := path + "." + time.Now().Format("0601021504")
	if rerr := os.Rename(path, backup); rerr != nil {
		a.noteStateErr(fmt.Errorf("corrupted state file %s: %v; rename failed: %w", path, err, rerr))
		return false
	}
	a.logWarn("state", "corrupted state file %s: %v; renamed to %s", path, err, backup)
	return true
}

// noteStateErr reports a persistence failure in the control slot, once per
// distinct message, so a broken state directory is not silent.
func (a *App) noteStateErr(err error) {
	if err == nil {
		a.lastStateErr = ""
		return
	}
	msg := err.Error()
	if msg == a.lastStateErr {
		return
	}
	a.lastStateErr = msg
	a.logError("state", "%s", msg)
}

// loadSourceState loads a source's prompt history and message history and
// registers it: used when a source is first loaded. sourceID is the channel
// PSK or contact public key in hex.
func (a *App) loadSourceState(src *source, sourceID string) {
	a.loadHistorySource(src, sourceID)
	a.loadSourceMessages(src)
	a.rememberSource(src)
}

// loadHistorySource loads a source's prompt history file.
func (a *App) loadHistorySource(dst *source, source string) {
	dst.histSource = source
	dst.histPos = 0
	dst.draft = ""
	dst.hist = nil
	if a.dirs.state != "" && a.devKey != "" && source != "" {
		path := a.dirs.stateFile(a.devKey, "prompt", source)
		hist, err := readHistoryFile(path)
		if err != nil {
			if !a.quarantineStateFile(path, err) {
				return
			}
			hist = nil
		}
		if len(hist) > maxPromptHistory {
			hist = hist[len(hist)-maxPromptHistory:]
			a.noteStateErr(writeHistory(path, hist))
		}
		dst.hist = hist
	}
}
