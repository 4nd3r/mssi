// Raw RX-log processing (PUSH_CODE_LOG_RX_DATA): every packet this radio heard,
// including duplicates the device later drops. Channel texts are decrypted with
// the channel PSKs; this is where repeats, scope labels and contact ACK packets
// are learned.
package main

import (
	"encoding/binary"
	"time"

	"github.com/OwlShack/meshcore-go"
	"github.com/OwlShack/meshcore-go/companion"
)

// chanKey identifies a channel message by channel index, sender timestamp and
// the sender nick, so two different people posting in the same second never
// collapse into one line.
type chanKey struct {
	ch     int
	ts     uint32
	sender string
	text   string // discriminator: the first bytes of the body (see textKey)
}

// textKey is the text discriminator used in chanKey: the first 64 bytes of the
// body. A delivered copy can be truncated by the companion, but not within the
// first 64 bytes of a message that long.
func textKey(body string) string {
	if len(body) <= 64 {
		return body
	}
	return body[:64]
}

// chanRec is what the raw RX log taught us about one channel message: who
// sent it, its scope label, and copies heard before its line was attached.
type chanRec struct {
	line     *line
	skipMeta bool // duplicate key merged into an earlier line: suppress scope updates
	scope    string
	copies   int    // RX-log copies awaiting a line to attach to
	at       uint32 // local unix time when this record was created
}

// chanRec returns the record for a message, creating it on demand.
func (a *App) chanRec(key chanKey) *chanRec {
	if a.chanMeta == nil {
		a.chanMeta = make(map[chanKey]*chanRec)
	}
	r := a.chanMeta[key]
	if r == nil {
		if len(a.chanMeta) >= 512 {
			a.pruneMetaTo(511)
		}
		r = &chanRec{at: uint32(time.Now().Unix())}
		a.chanMeta[key] = r
	} else if r.at == 0 {
		r.at = uint32(time.Now().Unix())
	}
	return r
}

// attachChanLine ties a message record to its line. Pending RX-log copies are
// added to the line's repeat count; a merged duplicate skips scope updates.
func (a *App) attachChanLine(rec *chanRec, l *line, merged bool) {
	if rec == nil || l == nil || l.msg == nil {
		return
	}
	if rec.line != l {
		rec.line = l
		rec.skipMeta = merged
	} else if !merged {
		rec.skipMeta = false
	}
	if rec.copies > 0 {
		oldRows := a.lineRows(l)
		l.msg.Reps += rec.copies
		rec.copies = 0
		a.saveSourceMessages(l.owner)
		a.dirty = true
		a.adjustScrolledLineFor(l.owner, l, oldRows)
	}
}

// trackSent remembers the echoed line of our own channel message so that RX
// log copies of it can bump the repeat counter.
func (a *App) trackSent(key chanKey, l *line) {
	if a.sentChan == nil {
		a.sentChan = make(map[chanKey]*line)
	}
	if a.sentAt == nil {
		a.sentAt = make(map[chanKey]uint32)
	}
	if _, exists := a.sentChan[key]; !exists && len(a.sentChan) >= 512 {
		a.pruneMetaTo(511)
	}
	a.sentChan[key] = l
	a.sentAt[key] = uint32(time.Now().Unix())
}

// markLineAcked marks l as ACKed and persists/redraws the changed meta.
func (a *App) markLineAcked(l *line) {
	if l == nil || l.msg == nil || l.msg.Ack {
		return
	}
	oldRows := a.lineRows(l)
	l.msg.Ack = true
	a.saveSourceMessages(l.owner)
	a.dirty = true
	a.adjustScrolledLineFor(l.owner, l, oldRows)
}

// markAck ties an expected ACK to the echoed line of our contact message. If an
// ACK was already seen, the line is marked immediately.
func (a *App) markAck(l *line, code uint32) {
	if l == nil || l.msg == nil {
		return
	}
	if a.earlyAck[code] {
		delete(a.earlyAck, code)
		delete(a.earlyAckAt, code)
		a.markLineAcked(l)
	}
	if l.msg.Ack {
		return
	}
	if a.pendingAck == nil {
		a.pendingAck = make(map[uint32]*line)
		a.pendingAckAt = make(map[uint32]uint32)
	}
	if _, exists := a.pendingAck[code]; !exists && len(a.pendingAck) >= 256 {
		// Evict the oldest waiter, not an arbitrary one: an evicted echo has
		// no other way to lose its pending dim.
		var oldest uint32
		oldestAt := ^uint32(0)
		for k := range a.pendingAck {
			if at := a.pendingAckAt[k]; at < oldestAt {
				oldest, oldestAt = k, at
			}
		}
		delete(a.pendingAck, oldest)
		delete(a.pendingAckAt, oldest)
	}
	a.pendingAck[code] = l
	a.pendingAckAt[code] = uint32(time.Now().Unix())
}

// ackConfirmed handles PUSH_CODE_SEND_CONFIRMED for one of our contact
// messages.
func (a *App) ackConfirmed(code uint32) { a.ackSeen(code) }

// ackSeen marks the pending contact line for an ACK code, or remembers the code
// as early when its line has not been created yet.
func (a *App) ackSeen(code uint32) {
	if l, ok := a.pendingAck[code]; ok {
		delete(a.pendingAck, code)
		delete(a.pendingAckAt, code)
		a.logDebug("ack", "ack=%08x result=matched", code)
		a.markLineAcked(l)
		return
	}
	a.logDebug("ack", "ack=%08x result=early", code)
	a.setEarlyAck(code)
}

// maxEarlyAcks caps remembered ACKs that beat their echo line, evicting the
// oldest first.
const maxEarlyAcks = 256

// setEarlyAck remembers an ACK for a line that does not exist yet.
func (a *App) setEarlyAck(code uint32) {
	if a.earlyAck == nil {
		a.earlyAck = make(map[uint32]bool)
		a.earlyAckAt = make(map[uint32]uint32)
	}
	if _, exists := a.earlyAck[code]; !exists && len(a.earlyAck) >= maxEarlyAcks {
		var oldest uint32
		oldestAt := ^uint32(0)
		for k := range a.earlyAck {
			if at := a.earlyAckAt[k]; at < oldestAt {
				oldest, oldestAt = k, at
			}
		}
		delete(a.earlyAck, oldest)
		delete(a.earlyAckAt, oldest)
	}
	a.earlyAck[code] = true
	a.earlyAckAt[code] = uint32(time.Now().Unix())
}

// rxLog processes one PUSH_CODE_LOG_RX_DATA frame: every packet this radio
// heard, including duplicates the device later drops from its message queue.
func (a *App) rxLog(r companion.Response) {
	p, ok := r.Data.(companion.PushLogRxDataResponse)
	if !ok {
		return
	}
	pkt, err := meshcore.PacketFromBytes(p.Raw)
	if err != nil {
		return
	}
	switch pkt.PayloadType() {
	case meshcore.PayloadTypeGrpTxt:
		a.groupRx(pkt)
	case meshcore.PayloadTypeAck, meshcore.PayloadTypeMultiPart:
		a.ackRx(pkt)
	}
}

// ackRx marks a contact message as ACKed when an ACK packet for it is heard in
// the RX log.
func (a *App) ackRx(pkt *meshcore.Packet) {
	if code, ok := ackCode(pkt); ok {
		a.ackSeen(code)
	}
}

// ackCode extracts the 4-byte ACK checksum from a plain or multipart ACK.
func ackCode(pkt *meshcore.Packet) (uint32, bool) {
	switch pkt.PayloadType() {
	case meshcore.PayloadTypeAck:
		if len(pkt.Payload) < 4 {
			return 0, false
		}
		return binary.LittleEndian.Uint32(pkt.Payload[:4]), true
	case meshcore.PayloadTypeMultiPart:
		mp, err := meshcore.MultiPartFromBytes(pkt.Payload)
		if err != nil || mp.WrappedType != meshcore.PayloadTypeAck || len(mp.WrappedPayload) < 4 {
			return 0, false
		}
		return binary.LittleEndian.Uint32(mp.WrappedPayload[:4]), true
	}
	return 0, false
}

// groupRx finds the channel a group text belongs to and decrypts it.
func (a *App) groupRx(pkt *meshcore.Packet) {
	gt, err := meshcore.GroupTextFromBytes(pkt.Payload)
	if err != nil {
		return
	}
	for _, ch := range a.channels {
		if len(ch.PSK) == 0 || ch.Hash != gt.ChannelHash {
			continue
		}
		m, err := gt.DecryptStruct(ch.PSK)
		if err != nil {
			continue
		}
		a.groupDecoded(ch.Idx, m, pkt)
		return
	}
}

// groupDecoded applies one decrypted copy of a channel message: repeat counts
// for our own and incoming messages, and scope for incoming ones.
func (a *App) groupDecoded(chIdx int, m *meshcore.GroupTextPayload, pkt *meshcore.Packet) {
	// Rebuild the text exactly as the firmware wrote it, then split it the same
	// way delivered messages are split, so both paths agree on the sender.
	nick, body := splitChannelText(m.Sender, m.Text)
	key := chanKey{ch: chIdx, ts: m.Timestamp, sender: nick, text: textKey(body)}

	// Our own send is identified by the echo line we created for this exact
	// channel+timestamp, not by the sender name: several of our devices may
	// share the same node name.
	if l := a.sentChan[key]; l != nil {
		if l.msg != nil {
			oldRows := a.lineRows(l)
			l.msg.Reps++
			a.saveSourceMessages(l.owner)
			a.dirty = true
			a.adjustScrolledLineFor(l.owner, l, oldRows)
			a.logDebug("rx", "copy channel=%s sender=%q ts=%d repeats=%d text=%q",
				a.channelRef(chIdx), nick, m.Timestamp, l.msg.Reps, shortText(body))
		}
		return
	}

	rec := a.chanRec(key)
	if rec.scope == "" && a.scopes != nil {
		rec.scope = a.scopes.scopeOf(pkt)
	}
	var repeats int
	if rec.line != nil && rec.line.msg != nil {
		oldRows := a.lineRows(rec.line)
		rec.line.msg.Reps++
		repeats = rec.line.msg.Reps
		a.saveSourceMessages(rec.line.owner)
		a.dirty = true
		a.adjustScrolledLineFor(rec.line.owner, rec.line, oldRows)
	} else {
		rec.copies++
		repeats = rec.copies
	}
	a.logDebug("rx", "copy channel=%s sender=%q ts=%d scope=%q repeats=%d text=%q",
		a.channelRef(chIdx), nick, m.Timestamp, rec.scope, repeats, shortText(body))
	a.applyChanRec(rec)
	a.pruneMeta()
}

// applyChanRec copies what the record knows onto the message line.
func (a *App) applyChanRec(rec *chanRec) {
	l := rec.line
	if l == nil || l.msg == nil || rec.skipMeta {
		return
	}
	if rec.scope != "" && l.msg.Scope != rec.scope {
		oldRows := a.lineRows(l)
		l.msg.Scope = rec.scope
		a.saveSourceMessages(l.owner)
		a.dirty = true
		a.adjustScrolledLineFor(l.owner, l, oldRows)
		channel := "?"
		if l.owner != nil && l.owner.target != nil && l.owner.target.kind == channelKind {
			if ch, ok := a.channelForTarget(l.owner.target); ok {
				channel = a.channelRef(ch.Idx)
			} else {
				channel = a.channelRef(l.owner.target.chIdx)
			}
		}
		a.logDebug("mesh", "meta channel=%s sender=%q ts=%d scope=%q text=%q",
			channel, l.msg.Sender, l.msg.Timestamp, rec.scope, shortText(l.msg.Message))
	}
}

// pruneMeta forgets records idle longer than ten minutes and keeps the maps
// bounded by local arrival time rather than sender timestamps.
func (a *App) pruneMeta() { a.pruneMetaTo(512) }

func (a *App) pruneMetaTo(limit int) {
	now := uint32(time.Now().Unix())
	for k, rec := range a.chanMeta {
		if rec.at > 0 && now > rec.at+600 {
			delete(a.chanMeta, k)
		}
	}
	for k := range a.sentChan {
		if at := a.sentAt[k]; at > 0 && now > at+600 {
			delete(a.sentChan, k)
			delete(a.sentAt, k)
		}
	}
	for len(a.chanMeta) > limit {
		var oldest chanKey
		oldestAt := ^uint32(0)
		found := false
		for k, rec := range a.chanMeta {
			if !found || rec.at < oldestAt {
				oldest, oldestAt, found = k, rec.at, true
			}
		}
		if !found {
			break
		}
		delete(a.chanMeta, oldest)
	}
	for len(a.sentChan) > limit {
		var oldest chanKey
		oldestAt := uint32(0)
		found := false
		for k := range a.sentChan {
			at := a.sentAt[k]
			if !found || at < oldestAt {
				oldest, oldestAt, found = k, at, true
			}
		}
		if !found {
			break
		}
		delete(a.sentChan, oldest)
		delete(a.sentAt, oldest)
	}
}
