// Slot lifecycle: user-facing slot bindings, focus, and the chat/command mode
// toggle. Conversation data itself lives on sources (source.go).

package main

// clearSlotLines hides the active slot's current lines from the screen without
// deleting persisted history. Data-slot lines are kept in source.cleared so a
// later save still includes them; new messages append after the clear.
func (a *App) clearSlotLines(i int) {
	s := a.slots[i]
	s.off = 0
	src := s.source
	if src == nil || len(src.lines) == 0 {
		return
	}
	if src.target != nil && src.target.kind != statusKind {
		src.cleared = append(src.cleared, src.lines...)
	}
	src.lines = nil
	a.dirty = true
}

// savePrompt stores the focused slot's unsubmitted input.
func (a *App) savePrompt() {
	s := a.slots[a.cur]
	s.pending = append([]rune(nil), a.input...)
	s.pendingPos = a.curPos
}

// restorePrompt loads slot i's unsubmitted input and resets its history
// browsing state.
func (a *App) restorePrompt(i int) {
	s := a.slots[i]
	a.input = clampInput(append([]rune(nil), s.pending...), a.inputLimitFor(i))
	a.curPos = s.pendingPos
	if a.curPos > len(a.input) {
		a.curPos = len(a.input)
	}
	if a.curPos < 0 {
		a.curPos = 0
	}
	if s.source != nil {
		s.histPos = 0
		s.draft = ""
	}
}

// closeSlot unbinds a channel/DM slot; closing the focused slot returns to control.
func (a *App) closeSlot(i int) {
	if i <= 0 || i >= len(a.slots) || a.slots[i].pinned {
		return
	}
	a.unbindSlot(i)
	a.dirty = true
}

// openChannel focuses the slot for a channel, opening one if needed.
func (a *App) openChannel(idx int) {
	src := a.sourceForChannel(idx)
	i := a.openSource(src)
	if i < 0 {
		a.logWarn("ui", "no free slot")
		return
	}
	a.focusSlot(i)
}

// dmSlot returns the visible slot for a contact, opening one if needed, without
// moving focus.
func (a *App) dmSlot(c contact) int {
	return a.openSource(a.sourceForContact(c))
}

func (a *App) openDM(c contact) {
	i := a.dmSlot(c)
	if i < 0 {
		a.logWarn("ui", "no free slot")
		return
	}
	a.focusSlot(i)
}

func (a *App) focusSlot(i int) {
	if i != a.cur {
		a.savePrompt()
		a.slots[a.cur].histPos = 0
		a.slots[a.cur].draft = ""
		a.cur = i
		a.restorePrompt(i)
	}
	a.slots[i].activity = false
	a.dirty = true
}

// noChat reports whether a DM to prefix has no chat mode: repeaters and
// sensors have no chat mode.
func (a *App) noChat(prefix [6]byte) bool {
	c, ok := a.contactByPrefix(prefix)
	return ok && (c.Type == advTypeRepeater || c.Type == advTypeSensor)
}

// dmTarget builds a DM target with the default mode for its contact type:
// repeaters and sensors open in request mode; rooms and companions in chat.
func (a *App) dmTarget(prefix [6]byte, name string) *target {
	mode := modeChat
	if c, ok := a.contactByPrefix(prefix); ok {
		switch c.Type {
		case advTypeRepeater, advTypeSensor:
			mode = modeRequest
		}
	}
	return &target{kind: dmKind, name: name, prefix: prefix, mode: mode}
}

// toggleMode cycles the mode: chat > request > CLI > chat on data slots that
// have chat; repeaters/sensors (no chat) cycle CLI > request > CLI. The control
// slot cycles app commands (">") and the companion's own CLI ("#") only.
func (a *App) toggleMode() {
	t := a.slots[a.cur].target
	if t == nil {
		return
	}
	switch t.kind {
	case statusKind: // control slot: app commands vs the companion's own CLI
		if t.mode == modeCLI {
			t.mode = modeChat
		} else {
			t.mode = modeCLI
		}
	case dmKind:
		if a.noChat(t.prefix) {
			// repeaters/sensors: # <-> !
			if t.mode == modeRequest {
				t.mode = modeCLI
			} else {
				t.mode = modeRequest
			}
		} else {
			// chat -> request -> command -> chat
			switch t.mode {
			case modeChat:
				t.mode = modeRequest
			case modeRequest:
				t.mode = modeCLI
			default:
				t.mode = modeChat
			}
		}
	default:
		return
	}
	a.dirty = true
}
