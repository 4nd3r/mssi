// Conversations (sources) and their bindings to keyboard slots: channel and
// contact transcripts exist independently of visible slots; slots just show a
// source.

package main

import "encoding/hex"

// legacyContactStatePrefix is the historical persisted state ID prefix for
// contacts seen only by their 6-byte prefix. Keep it unchanged so existing
// state files still load.
const legacyContactStatePrefix = "dm:"

// sourceKey identifies a conversation without any slot key.
type sourceKey struct {
	kind   string
	chIdx  int
	prefix [6]byte
}

func (t *target) sourceKey() sourceKey {
	if t == nil {
		return sourceKey{}
	}
	return sourceKey{kind: t.kind, chIdx: t.chIdx, prefix: t.prefix}
}

func channelSourceKey(idx int) sourceKey {
	return sourceKey{kind: channelKind, chIdx: idx}
}

func contactSourceKey(prefix [6]byte) sourceKey {
	return sourceKey{kind: contactKind, prefix: prefix}
}

func (a *App) sourceMap() map[sourceKey]*source {
	if a.sources == nil {
		a.sources = make(map[sourceKey]*source)
	}
	return a.sources
}

// rememberSource records a source so it remains available after its slot is
// closed. Control/status and empty placeholder sources are not registered.
func (a *App) rememberSource(src *source) {
	if src == nil || src.target == nil {
		return
	}
	key := src.target.sourceKey()
	if key.kind != channelKind && key.kind != contactKind {
		return
	}
	a.sourceMap()[key] = src
}

// findSource returns the visible binding for key first, then a background
// source.
func (a *App) findSource(key sourceKey) *source {
	for i := 1; i < len(a.slots); i++ {
		if s := a.slots[i].source; s != nil && s.target != nil && s.target.sourceKey() == key {
			return s
		}
	}
	return a.sources[key]
}

// sourceForChannel returns the source for a channel, creating and loading it
// on first use.
func (a *App) sourceForChannel(idx int) *source {
	key := channelSourceKey(idx)
	if src := a.findSource(key); src != nil {
		a.rememberSource(src)
		return src
	}
	src := &source{target: &target{kind: channelKind, name: a.channelName(idx), chIdx: idx}}
	a.loadSourceState(src, a.channelHistID(idx))
	return src
}

// sourceForContact returns the source for a known contact.
func (a *App) sourceForContact(c contact) *source {
	key := contactSourceKey(c.prefix6())
	if src := a.findSource(key); src != nil {
		a.rememberSource(src)
		return src
	}
	src := &source{target: a.contactTarget(c.prefix6(), c.Name)}
	a.loadSourceState(src, hex.EncodeToString(c.Pub[:]))
	return src
}

// sourceForContactPrefix returns the source for a contact prefix, using the
// contact list when available.
func (a *App) sourceForContactPrefix(prefix [6]byte) *source {
	if c, ok := a.contactByPrefix(prefix); ok {
		return a.sourceForContact(c)
	}
	key := contactSourceKey(prefix)
	if src := a.findSource(key); src != nil {
		a.rememberSource(src)
		return src
	}
	src := &source{target: a.contactTarget(prefix, a.contactName(prefix))}
	a.loadSourceState(src, legacyContactStatePrefix+hex.EncodeToString(prefix[:]))
	return src
}

// slotForSource returns the slot currently bound to src, or -1.
func (a *App) slotForSource(src *source) (int, *slot) {
	if src == nil {
		return -1, nil
	}
	for i, s := range a.slots {
		if s != nil && s.source == src {
			return i, s
		}
	}
	return -1, nil
}

// freeSlot returns the first empty visible data slot, or -1.
func (a *App) freeSlot() int {
	for i := 1; i < len(a.slots); i++ {
		if a.slots[i].target == nil {
			return i
		}
	}
	return -1
}

// bindSlot binds a source to an empty slot view, resetting view state.
func (a *App) bindSlot(i int, src *source) {
	s := a.slots[i]
	*s = slot{source: src}
	s.mode = a.defaultModeForTarget(src.target)
	a.rememberSource(src)
}

// openSource binds src to a visible slot if needed and returns that slot index.
func (a *App) openSource(src *source) int {
	if i, _ := a.slotForSource(src); i >= 0 {
		return i
	}
	i := a.freeSlot()
	if i < 0 {
		return -1
	}
	a.bindSlot(i, src)
	return i
}

// sourceManual reports whether src must never auto-bind to a slot.
func (a *App) sourceManual(src *source) bool {
	if src == nil || src.target == nil {
		return false
	}
	switch src.target.kind {
	case channelKind:
		return a.manualChannel(src.target.chIdx)
	case contactKind:
		if c, ok := a.contactByPrefix(src.target.prefix); ok {
			return a.manualPrefix(c.prefix6())
		}
		return a.manualPrefix(src.target.prefix)
	}
	return false
}

// autoBindSource binds non-manual sources to the first free slot. Manual
// sources and a full slot table leave the source in the background.
func (a *App) autoBindSource(src *source) int {
	if i, _ := a.slotForSource(src); i >= 0 {
		return i
	}
	if a.sourceManual(src) {
		return -1
	}
	return a.openSource(src)
}

// unbindSlot detaches a slot's source and returns the key to the pool. The
// source stays in memory under sources, with cleared view lines restored.
func (a *App) unbindSlot(i int) {
	if i <= 0 || i >= len(a.slots) {
		return
	}
	s := a.slots[i]
	src := s.source
	if src != nil && src.target != nil {
		if len(src.cleared) > 0 {
			src.lines = append(src.cleared, src.lines...)
			src.cleared = nil
		}
		a.rememberSource(src)
	}
	*s = *newSlot()
	if i == a.prevSlot-1 {
		a.prevSlot = 0
	}
	if i == a.cur {
		a.cur = 0
		if a.prevSlot == 1 {
			a.prevSlot = 0
		}
		a.restorePrompt(0)
		a.slots[0].activity = false
	}
}
