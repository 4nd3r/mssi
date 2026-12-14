// Prompt history: recall, recording, per-slot load and persistence error
// reporting.

package main

// historyMove walks the slot's prompt history; d > 0 goes back in time.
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

// recordHistory appends a submitted line to the slot's history and file,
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

// loadSlotState (re)reads a slot's prompt history and message history: used
// when a slot is opened. source is the channel PSK or contact public key in
// hex.
// noteStateErr reports a persistence failure in the control slot, once per
// distinct message, so a broken state directory is not silent.
func (a *App) noteStateErr(err error) {
	if err == nil {
		return
	}
	msg := err.Error()
	if msg == a.lastStateErr {
		return
	}
	a.lastStateErr = msg
	a.logError("state", "%s", msg)
}

func (a *App) loadSlotState(i int, source string) {
	a.loadHistory(a.slots[i], source)
	a.loadSlotMessages(i)
}

// loadHistory (re)reads a slot's prompt history file.
func (a *App) loadHistory(s *slot, source string) {
	s.histSource = source
	s.histPos = 0
	s.draft = ""
	s.hist = nil
	if a.dirs.state != "" && a.devKey != "" && source != "" {
		s.hist = loadHistory(a.dirs.stateFile(a.devKey, "prompt", source))
	}
}
