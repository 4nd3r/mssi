// Persisted chat history: the message schema (JSON), per-source caps, formatting
// of chat lines and atomic load/save in the XDG state directory.
package main

import (
	"encoding/json"
	"os"
	"time"
)

// maxMessageHistory caps the persisted (and in-memory) messages per source.
const maxMessageHistory = 1000

// message is one chat line, also the persisted JSON record. Every field is
// flat in the JSON object and declared alphabetically (acked, hops, message,
// obs, own, queued, reps, scope, sender, timestamp), so the marshaled JSON has
// a stable sorted key order for external tools. Optional fields are omitted
// when zero/false/nil.
type message struct {
	// Acked marks our DM was ACKed.
	Acked bool `json:"acked,omitempty"`
	// Hops is nil when this radio never heard the packet (MQTT-only), and a
	// pointer because 0 (heard directly) is meaningful.
	Hops *int `json:"hops,omitempty"`
	// Message is the body text (without the rendered timestamp/sender prefix).
	Message string `json:"message"`
	// Obs is the number of distinct MQTT observers that saw the message.
	Obs int `json:"obs,omitempty"`
	// Own marks a message this client sent (echo lines), so it survives a
	// restart as ours even when sender names collide.
	Own bool `json:"own,omitempty"`
	// Queued marks a message that was already waiting in the companion's
	// offline queue when mssi connected (read during the startup drain). Later
	// drained messages arrived live.
	Queued bool `json:"queued,omitempty"`
	// Reps is the count of copies of our own channel message heard.
	Reps int `json:"reps,omitempty"`
	// Scope is the region label the message was sent/heard on, if any.
	Scope string `json:"scope,omitempty"`
	// Sender is the sender nick (channel), contact name (DM) or our node name
	// (own echo); omitted when empty.
	Sender string `json:"sender,omitempty"`
	// Timestamp is Unix seconds: send time for our echo, remote sender time
	// for incoming messages.
	Timestamp uint32 `json:"timestamp"`
}

func (m *message) heard() bool { return m.Hops != nil }

func (m *message) hops() int {
	if m.Hops == nil {
		return 0
	}
	return *m.Hops
}

// addHop lowers the hop count; it returns whether anything changed.
func (m *message) addHop(h int) bool {
	if m.Hops != nil && *m.Hops <= h {
		return false
	}
	m.Hops = &h
	return true
}

// chatLine renders one data-slot line as "HH:MM:SS sender message", or without
// the name column when sender is empty.
func chatLine(ts uint32, sender, text string) string {
	t := fmtTime(time.Unix(int64(ts), 0))
	if sender == "" {
		return t + " " + text
	}
	return t + " " + sender + " " + text
}

// messageText renders a stored message the way it appears on screen.
func messageText(m *message) string { return chatLine(m.Timestamp, m.Sender, m.Message) }

// readMessages loads a source's message history. A missing or malformed file is
// an empty history.
func readMessages(path string) []*message {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var out []*message
	if json.Unmarshal(b, &out) != nil {
		return nil
	}
	return out
}

// writeMessages replaces a source's message history atomically.
func writeMessages(path string, msgs []*message) error {
	b, err := json.Marshal(msgs)
	if err != nil {
		return err
	}
	return writeAtomic(path, b)
}

// addSlotMessage appends a persisted data-slot line in the uniform
// "HH:MM:SS name message" layout: request echoes/replies and local errors go
// through the normal message history like chat output.
func (a *App) addSlotMessage(i int, sender, text string, own bool) *line {
	if i < 0 || i >= len(a.slots) {
		return nil
	}
	return a.addSlotMessageSrc(a.slots[i].source, sender, text, own)
}

func (a *App) addSlotMessageSrc(src *source, sender, text string, own bool) *line {
	m := &message{
		Timestamp: uint32(time.Now().Unix()),
		Sender:    sender,
		Message:   text,
		Own:       own,
	}
	return a.addMsgSrc(src, m)
}

// addMsg appends a chat line to a slot's source and persists its messages.
func (a *App) addMsg(i int, m *message) *line {
	if i < 0 || i >= len(a.slots) {
		return nil
	}
	return a.addMsgSrc(a.slots[i].source, m)
}

// addMsgSrc appends a chat line to a source and persists its messages.
func (a *App) addMsgSrc(src *source, m *message) *line {
	if src == nil {
		return nil
	}
	l := a.addLineSrc(src, messageText(m))
	if l == nil {
		return nil
	}
	oldRows := a.lineRows(l)
	l.msg = m
	if t := src.target; t != nil && t.kind == channelKind {
		l.chanLine = true
	}
	a.adjustScrolledLineFor(src, l, oldRows)
	a.trimSourceMessages(src)
	a.saveSourceMessages(src)
	return l
}

// trimSlotMessages drops the oldest chat lines beyond the cap, including lines
// hidden by ctrl+l.
func (a *App) trimSlotMessages(i int) {
	a.trimSourceMessages(a.slots[i].source)
}

func (a *App) trimSourceMessages(s *source) {
	n := 0
	for _, l := range s.cleared {
		if l.msg != nil {
			n++
		}
	}
	for _, l := range s.lines {
		if l.msg != nil {
			n++
		}
	}
	drop := n - maxMessageHistory
	if drop <= 0 {
		return
	}
	if len(s.cleared) > 0 && drop > 0 {
		kept := s.cleared[:0]
		for _, l := range s.cleared {
			if l.msg != nil && drop > 0 {
				drop--
				a.forgetLine(l)
				continue
			}
			kept = append(kept, l)
		}
		s.cleared = kept
	}
	if drop <= 0 {
		return
	}
	kept := s.lines[:0]
	for _, l := range s.lines {
		if l.msg != nil && drop > 0 {
			drop--
			a.forgetLine(l)
			continue
		}
		kept = append(kept, l)
	}
	s.lines = kept
}

// forgetLine drops per-message records that pointed at a trimmed line, so
// later updates cannot mutate invisible messages.
func (a *App) forgetLine(l *line) {
	for k, rec := range a.chanMeta {
		if rec.line == l {
			delete(a.chanMeta, k)
		}
	}
	for k, ln := range a.sentChan {
		if ln == l {
			delete(a.sentChan, k)
		}
	}
	for k, ln := range a.pendingAck {
		if ln == l {
			delete(a.pendingAck, k)
		}
	}
}

// dropPriorSend removes the most recent own message with the same text from a
// slot when it shows no delivery evidence (no repeats, no observers, no ACK),
// so an explicit resend replaces the abandoned attempt. The new echo is then
// appended at the end, keeping other messages in order. For channels the old
// packet key is remembered as discarded so late copies/observers cannot bring
// it back.
func (a *App) dropPriorSend(s *source, text string, t target, newKey chanKey) {
	if s == nil {
		return
	}
	for k := len(s.lines) - 1; k >= 0; k-- {
		l := s.lines[k]
		if l.msg == nil || !l.msg.Own || l.msg.Message != text {
			continue
		}
		// Only the previous matching own message is considered: if it has
		// evidence, keep it and treat the new send as a separate message.
		if l.msg.Reps != 0 || l.msg.Obs != 0 || l.msg.Acked {
			return
		}
		if t.kind == channelKind {
			oldKey := chanKey{ch: t.chIdx, ts: l.msg.Timestamp, sender: l.msg.Sender, text: textKey(l.msg.Message)}
			if oldKey != newKey {
				if a.discarded == nil {
					a.discarded = make(map[chanKey]bool)
				}
				a.discarded[oldKey] = true
			}
		}
		a.forgetLine(l)
		s.lines = append(s.lines[:k], s.lines[k+1:]...)
		a.dirty = true
		a.saveSourceMessages(s)
		return
	}
}

// saveSlotMessages rewrites the source's message file from its persisted
// lines: lines hidden by ctrl+l first, then the visible lines.
func (a *App) saveSlotMessages(i int) {
	a.saveSourceMessages(a.slots[i].source)
}

func (a *App) saveSourceMessages(s *source) {
	if s == nil || a.dirs.state == "" || a.devKey == "" || s.histSource == "" {
		return
	}
	msgs := make([]*message, 0)
	for _, list := range [][]*line{s.cleared, s.lines} {
		for _, l := range list {
			if l.msg != nil {
				msgs = append(msgs, l.msg)
			}
		}
	}
	if len(msgs) > maxMessageHistory {
		msgs = msgs[len(msgs)-maxMessageHistory:]
	}
	a.noteStateErr(writeMessages(a.dirs.stateFile(a.devKey, "messages", s.histSource), msgs))
}

// loadSlotMessages restores the source's persisted chat lines.
func (a *App) loadSlotMessages(i int) {
	a.loadSourceMessages(a.slots[i].source)
}

func (a *App) loadSourceMessages(s *source) {
	if s == nil || a.dirs.state == "" || a.devKey == "" || s.histSource == "" {
		return
	}
	msgs := readMessages(a.dirs.stateFile(a.devKey, "messages", s.histSource))
	if len(msgs) > maxMessageHistory {
		msgs = msgs[len(msgs)-maxMessageHistory:]
		a.noteStateErr(writeMessages(a.dirs.stateFile(a.devKey, "messages", s.histSource), msgs))
	}
	channel := s.target != nil && s.target.kind == channelKind
	for _, m := range msgs {
		s.lines = append(s.lines, &line{text: messageText(m), msg: m, owner: s, chanLine: channel})
	}
}
