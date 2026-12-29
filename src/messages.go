// Persisted chat history: the message schema (JSON), per-source caps, formatting
// of chat lines and atomic load/save in the XDG state directory.
package main

import (
	"encoding/json"
	"errors"
	"os"
	"time"
)

// maxMessageHistory caps the persisted (and in-memory) messages per source.
const maxMessageHistory = 1000

// Confirmation evidence fields named in message.Confirm.
const (
	confirmObs   = "obs"
	confirmReps  = "reps"
	confirmAck   = "ack"
	confirmReply = "reply"
)

// message is one chat line, also the persisted JSON record. Every field is
// flat in the JSON object and declared alphabetically (ack, confirm, dup,
// message, obs, own, queue, reply, reps, scope, sender, timestamp), so the
// marshaled JSON has a stable sorted key order for external tools. Optional
// fields are omitted when zero/false/nil.
type message struct {
	// Ack marks that our contact message was ACKed.
	Ack bool `json:"ack,omitempty"`
	// Confirm lists the message fields that confirm this own send: any one
	// becoming true or non-zero clears the pending dim. Empty when no
	// confirmation is possible (CLI commands, local requests, incoming lines).
	Confirm []string `json:"confirm,omitempty"`
	// Dup holds the sender timestamps of additional consecutive identical
	// messages merged into this line. The first occurrence's timestamp stays
	// in Timestamp; absent means one occurrence.
	Dup []uint32 `json:"dup,omitempty"`
	// Message is the body text (without the rendered timestamp/sender prefix).
	Message string `json:"message"`
	// Obs is the number of distinct MQTT observers that saw the message.
	Obs int `json:"obs,omitempty"`
	// Own marks a message this client sent (echo lines), so it survives a
	// restart as ours even when sender names collide.
	Own bool `json:"own,omitempty"`
	// Queue marks a message that was already waiting in the companion's
	// offline queue when mssi connected (read during the startup drain). Later
	// drained messages arrived live.
	Queue bool `json:"queue,omitempty"`
	// Reply marks a request echo that got a matched reply.
	Reply bool `json:"reply,omitempty"`
	// Reps is the count of copies of a channel message this radio heard. For
	// received messages it starts at 1 from the first copy; absent means no
	// copy was heard by this radio.
	Reps int `json:"reps,omitempty"`
	// Scope is the region label the message was sent/heard on, if any.
	Scope string `json:"scope,omitempty"`
	// Sender is the sender nick (channel), contact name (contact message) or our
	// node name (own echo); omitted when empty.
	Sender string `json:"sender,omitempty"`
	// Timestamp is Unix seconds: send time for our echo, remote sender time
	// for incoming messages. It is the first timestamp of a merged line.
	Timestamp uint32 `json:"timestamp"`
}

// confirmed reports whether any of the message's listed confirmation fields
// has evidence.
func (m *message) confirmed() bool {
	for _, c := range m.Confirm {
		switch c {
		case confirmObs:
			if m.Obs > 0 {
				return true
			}
		case confirmReps:
			if m.Reps > 0 {
				return true
			}
		case confirmAck:
			if m.Ack {
				return true
			}
		case confirmReply:
			if m.Reply {
				return true
			}
		}
	}
	return false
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

// readMessages loads a source's message history. A missing file is an empty
// history with no error; read and parse failures return an error.
func readMessages(path string) ([]*message, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var out []*message
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	kept := out[:0]
	for _, m := range out {
		if m != nil {
			kept = append(kept, m)
		}
	}
	return kept, nil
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
	l, _ := a.addMsgSrcMerged(src, m)
	return l
}

// addMsgSrcMerged appends a chat line to a source and persists its messages,
// reporting whether the message merged into the previous line. A message with
// the same sender and content as the source's last visible message merges.
func (a *App) addMsgSrcMerged(src *source, m *message) (*line, bool) {
	if src == nil || m == nil {
		return nil, false
	}
	if l := lastMessageLine(src); sameSenderContent(l, m.Sender, m.Message) {
		return a.mergeConsecutive(src, l, m), true
	}
	l := a.addLineSrc(src, messageText(m))
	if l == nil {
		return nil, false
	}
	oldRows := a.lineRows(l)
	l.msg = m
	a.adjustScrolledLineFor(src, l, oldRows)
	a.trimSourceMessages(src)
	a.saveSourceMessages(src)
	return l, false
}

// lastMessageLine returns the source's last visible message line, or nil.
func lastMessageLine(s *source) *line {
	for i := len(s.lines) - 1; i >= 0; i-- {
		if s.lines[i].msg != nil {
			return s.lines[i]
		}
	}
	return nil
}

// sameSenderContent reports whether l is a message with this sender and body.
func sameSenderContent(l *line, sender, text string) bool {
	return l != nil && l.msg != nil && l.msg.Sender == sender && l.msg.Message == text
}

// absorbOwnEcho moves own-message provenance and confirmation expectations
// onto a line that was created earlier from a broker observation.
func absorbOwnEcho(dst, src *message) bool {
	if !src.Own || dst.Own {
		return false
	}
	dst.Own = true
	changed := true
	for _, c := range src.Confirm {
		found := false
		for _, cur := range dst.Confirm {
			if cur == c {
				found = true
				break
			}
		}
		if !found {
			dst.Confirm = append(dst.Confirm, c)
			changed = true
		}
	}
	if dst.Scope == "" && src.Scope != "" {
		dst.Scope = src.Scope
		changed = true
	}
	if src.Obs > dst.Obs {
		dst.Obs = src.Obs
		changed = true
	}
	return changed
}

// mergeConsecutive folds a duplicate message into the source's last line.
// The existing line and its meta stay as they are; Dup holds duplicate
// timestamps, so another sighting of the same timestamp does not increment it.
func (a *App) mergeConsecutive(src *source, l *line, m *message) *line {
	oldRows := a.lineRows(l)
	changed := l.msg.addTimestamp(m.Timestamp)
	if absorbOwnEcho(l.msg, m) {
		changed = true
	}
	if !changed {
		return l
	}
	if i, _ := a.slotForSource(src); i >= 0 && i != a.cur {
		a.slots[i].activity = true
	}
	a.adjustScrolledLineFor(src, l, oldRows)
	a.dirty = true
	a.saveSourceMessages(src)
	return l
}

// maxDupTimes caps the persisted duplicate timestamps per line.
const maxDupTimes = 8

// addTimestamp records a distinct sender timestamp merged into the line; it
// reports whether the timestamp was new. Once the duplicate list is full, new
// timestamps are ignored.
func (m *message) addTimestamp(ts uint32) bool {
	if ts == m.Timestamp {
		return false
	}
	for _, seen := range m.Dup {
		if seen == ts {
			return false
		}
	}
	if len(m.Dup) >= maxDupTimes {
		return false
	}
	m.Dup = append(m.Dup, ts)
	return true
}

// trimSourceMessages drops the oldest chat lines beyond the cap, including
// lines hidden by ctrl+l.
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
			delete(a.sentAt, k)
		}
	}
	for k, req := range a.pathApply {
		if req.line == l {
			delete(a.pathApply, k)
		}
	}
	for k, ln := range a.pendingAck {
		if ln == l {
			delete(a.pendingAck, k)
			delete(a.pendingAckAt, k)
		}
	}
	for k, lines := range a.pendingReplies {
		kept := lines[:0]
		for _, ln := range lines {
			if ln != l {
				kept = append(kept, ln)
			}
		}
		if len(kept) == 0 {
			delete(a.pendingReplies, k)
		} else {
			a.pendingReplies[k] = kept
		}
	}
	for k, req := range a.pendingReqs {
		if req.line == l {
			req.line = nil
			a.pendingReqs[k] = req
		}
	}
}

// saveSourceMessages rewrites the source's message file from its persisted
// lines: lines hidden by ctrl+l first, then the visible lines.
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

// loadSourceMessages restores the source's persisted chat lines.
func (a *App) loadSourceMessages(s *source) {
	if s == nil || a.dirs.state == "" || a.devKey == "" || s.histSource == "" {
		return
	}
	path := a.dirs.stateFile(a.devKey, "messages", s.histSource)
	msgs, err := readMessages(path)
	if err != nil {
		if !a.quarantineStateFile(path, err) {
			return
		}
		msgs = nil
	}
	if len(msgs) > maxMessageHistory {
		msgs = msgs[len(msgs)-maxMessageHistory:]
		a.noteStateErr(writeMessages(path, msgs))
	}
	for _, m := range msgs {
		s.lines = append(s.lines, &line{text: messageText(m), msg: m, owner: s})
	}
}
