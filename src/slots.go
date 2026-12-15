// Slot lifecycle: opening/closing channels and DMs, focus, free-slot lookup and
// the chat/command mode toggle.

package main

import (
	"encoding/hex"
)

// clearSlotLines hides the active slot's current lines from the screen without
// deleting persisted history. Data-slot lines are kept in slot.cleared so a
// later save still includes them; new messages append after the clear.
func (a *App) clearSlotLines(i int) {
	s := a.slots[i]
	s.off = 0
	if len(s.lines) == 0 {
		return
	}
	if s.target != nil && s.target.kind != statusKind {
		s.cleared = append(s.cleared, s.lines...)
	}
	s.lines = nil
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
	s.histPos = 0
	s.draft = ""
}

// closeSlot empties a channel/DM slot; closing the focused slot returns to control.
func (a *App) closeSlot(i int) {
	if i <= 0 || i >= len(a.slots) || a.slots[i].pinned {
		return
	}
	target := a.slots[i].target
	a.slots[i].target = nil
	a.slots[i].lines = nil
	a.slots[i].cleared = nil
	a.slots[i].activity = false
	a.slots[i].off = 0
	a.slots[i].scope = ""
	a.slots[i].scopeSet = false
	a.slots[i].hist = nil
	a.slots[i].histPos = 0
	a.slots[i].draft = ""
	a.slots[i].histSource = ""
	a.slots[i].pending = nil
	a.slots[i].pendingPos = 0
	// Forget per-message records that point at the closed slot's lines.
	for k, rec := range a.chanMeta {
		if (rec.line != nil && rec.line.slot == i) ||
			(target != nil && target.kind == channelKind && k.ch == target.chIdx) {
			delete(a.chanMeta, k)
		}
	}
	for k, l := range a.sentChan {
		if l.slot == i {
			delete(a.sentChan, k)
		}
	}
	for k, l := range a.pendingAck {
		if l != nil && l.slot == i {
			delete(a.pendingAck, k)
		}
	}
	if target != nil && target.kind == channelKind {
		for k := range a.observers {
			if k.ch == target.chIdx {
				delete(a.observers, k)
			}
		}
	}
	if i == a.cur {
		a.cur = 0
		a.restorePrompt(0)
		a.slots[0].activity = false
	}
	a.dirty = true
}

// openChannel focuses the slot for a channel, opening one if needed.
func (a *App) openChannel(idx int) {
	i := a.channelSlot(idx)
	if i < 0 {
		a.logWarn("ui", "no free slot")
		return
	}
	a.focusSlot(i)
}

// dmSlot returns the slot for a contact, opening one if needed, without moving
// focus.
func (a *App) dmSlot(c contact) int {
	for i := range a.slots {
		if t := a.slots[i].target; t != nil && t.kind == dmKind && t.prefix == c.prefix6() {
			return i
		}
	}
	i := a.freeSlot()
	if i < 0 {
		return -1
	}
	a.slots[i].target = a.dmTarget(c.prefix6(), c.Name)
	a.loadSlotState(i, hex.EncodeToString(c.Pub[:]))
	return i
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
	a.slots[i].hidden = false // an explicit focus reveals a manual slot
	a.dirty = true
}

func (a *App) freeSlot() int {
	for i := 1; i < len(a.slots); i++ {
		if a.slots[i].target == nil {
			return i
		}
	}
	return -1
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
