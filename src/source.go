// Conversations (sources) and their bindings to keyboard slots: channel and
// contact transcripts exist independently of visible slots; slots just show a
// source.

package main

import (
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
)

const (
	unknownChannelPrefix = "channel:"
	unknownContactPrefix = "contact:"
)

func unknownChannelID(idx int) string {
	return unknownChannelPrefix + strconv.Itoa(idx)
}

func unknownContactID(prefix [6]byte) string {
	return unknownContactPrefix + hex.EncodeToString(prefix[:])
}

// sourceKey identifies a conversation by its full channel PSK or contact
// public key, never by companion channel index or public key prefix.
type sourceKey struct {
	kind string
	id   string
}

func (t *target) sourceKey() sourceKey {
	if t == nil {
		return sourceKey{}
	}
	id := t.id
	if id == "" {
		switch t.kind {
		case channelKind:
			id = unknownChannelID(t.chIdx)
		case contactKind:
			id = unknownContactID(t.prefix)
		}
	}
	return sourceKey{kind: t.kind, id: id}
}

// channelKeyID is the channel identity: lowercase PSK hex. Odd test channels
// without a 16-byte PSK fall back to their index so existing tests remain
// index-distinct.
func channelKeyID(ch chanInfo) string {
	if len(ch.PSK) == 16 {
		return hex.EncodeToString(ch.PSK)
	}
	return unknownChannelID(ch.Idx)
}

func channelSourceKey(ch chanInfo) sourceKey {
	return sourceKey{kind: channelKind, id: channelKeyID(ch)}
}

func unknownChannelSourceKey(idx int) sourceKey {
	return sourceKey{kind: channelKind, id: unknownChannelID(idx)}
}

func contactKeyID(pub [32]byte) string {
	return hex.EncodeToString(pub[:])
}

func contactSourceKey(pub [32]byte) sourceKey {
	return sourceKey{kind: contactKind, id: contactKeyID(pub)}
}

func unknownContactSourceKey(prefix [6]byte) sourceKey {
	return sourceKey{kind: contactKind, id: unknownContactID(prefix)}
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

// adoptSource rekeys a visible/background source from its fallback key to its
// full identity. It returns nil when no fallback source exists.
func (a *App) adoptSource(oldKey, key sourceKey) *source {
	src := a.findSource(oldKey)
	if src == nil {
		return nil
	}
	delete(a.sourceMap(), oldKey)
	a.migrateSourceState(src, oldKey.id, key.id)
	src.target.id = key.id
	a.rememberSource(src)
	return src
}

func (a *App) migrateFreshState(oldKey, key sourceKey) {
	if oldKey == key {
		return
	}
	if err := a.migrateStateFiles(oldKey.id, key.id); err != nil {
		a.noteStateErr(fmt.Errorf("migrate state %s: %w", oldKey.id, err))
	}
}

func newContactTarget(prefix [6]byte, name, id string) *target {
	return &target{kind: contactKind, name: name, id: id, prefix: prefix}
}

// sourceForChannel returns the source for the channel at companion index idx,
// creating and loading it on first use. A known channel is identified by its
// full PSK, so reuse of its index for another channel never reuses its source.
func (a *App) sourceForChannel(idx int) *source {
	key := unknownChannelSourceKey(idx)
	target := &target{kind: channelKind, name: a.channelName(idx), chIdx: idx, id: key.id}
	if ch, ok := a.channelByIndex(idx); ok {
		key = channelSourceKey(ch)
		target.id = key.id
		target.name = ch.displayName()
		target.chIdx = ch.Idx
	}
	if src := a.findSource(key); src != nil {
		src.target.chIdx = target.chIdx
		a.rememberSource(src)
		return src
	}
	// A prefix/index-only target from an earlier unknown state is carried over
	// when the full identity becomes known.
	if oldKey := unknownChannelSourceKey(idx); oldKey != key {
		if src := a.adoptSource(oldKey, key); src != nil {
			src.target.chIdx = target.chIdx
			return src
		}
		a.migrateFreshState(oldKey, key)
	}
	src := &source{target: target}
	a.loadSourceState(src, key.id)
	return src
}

// sourceForContact returns the source for a known contact, keyed by its full
// public key. If an unknown-prefix source exists for this contact, adopt it so
// its history and any bound slot continue under the full identity.
func (a *App) sourceForContact(c contact) *source {
	key := contactSourceKey(c.Pub)
	if src := a.findSource(key); src != nil {
		a.rememberSource(src)
		return src
	}
	oldKey := unknownContactSourceKey(c.prefix6())
	if src := a.adoptSource(oldKey, key); src != nil {
		return src
	}
	a.migrateFreshState(oldKey, key)
	src := &source{target: newContactTarget(c.prefix6(), c.displayName(), key.id)}
	a.loadSourceState(src, key.id)
	return src
}

// sourceForContactPrefix returns the source for a contact prefix, using the
// contact list when available. If the prefix is now unknown, its fallback
// source is keyed by that prefix rather than a channel index.
func (a *App) sourceForContactPrefix(prefix [6]byte) *source {
	if c, ok := a.contactByPrefix(prefix); ok {
		return a.sourceForContact(c)
	}
	key := unknownContactSourceKey(prefix)
	if src := a.findSource(key); src != nil {
		a.rememberSource(src)
		return src
	}
	src := &source{target: newContactTarget(prefix, a.contactName(prefix), key.id)}
	a.loadSourceState(src, key.id)
	return src
}

// channelForTarget resolves a channel target to the currently configured
// channel with the same full PSK identity. Legacy/tests targets with no id
// fall back to their cached channel index.
func (a *App) channelForTarget(t *target) (chanInfo, bool) {
	if t == nil || t.kind != channelKind {
		return chanInfo{}, false
	}
	if t.id != "" {
		for _, ch := range a.channels {
			if channelSourceKey(ch).id == t.id {
				return ch, true
			}
		}
		return chanInfo{}, false
	}
	if ch, ok := a.channelByIndex(t.chIdx); ok {
		return ch, true
	}
	return chanInfo{Idx: t.chIdx}, true
}

// contactForTarget resolves a contact target to the current contact with the
// same full public-key identity, falling back to prefix lookup when the target
// has only a fallback/prefix identity.
func (a *App) contactForTarget(t *target) (contact, bool) {
	if t == nil || t.kind != contactKind {
		return contact{}, false
	}
	if t.id != "" {
		for _, c := range a.contacts {
			if contactSourceKey(c.Pub).id == t.id {
				return c, true
			}
		}
		if !strings.HasPrefix(t.id, unknownContactPrefix) {
			return contact{}, false
		}
	}
	return a.contactByPrefix(t.prefix)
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
		if ch, ok := a.channelForTarget(src.target); ok {
			return a.manualChannel(ch.Idx)
		}
		return a.manualChannel(src.target.chIdx)
	case contactKind:
		if c, ok := a.contactForTarget(src.target); ok {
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
