// Raw RX-log processing (PUSH_CODE_LOG_RX_DATA): every packet this radio heard,
// including duplicates the device later drops. Channel texts are decrypted with
// the channel PSKs; this is where repeats, scope labels, hop counts and DM ACK
// packets are learned.
package main

import (
	"encoding/binary"
	"strings"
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
// sent it, its scope label, and the shortest hop count seen across copies.
type chanRec struct {
	line     *line
	scope    string
	haveHops bool // hops is known
	hops     int  // shortest hop count heard; 0 = direct
}

// chanRec returns the record for a message, creating it on demand.
func (a *App) chanRec(key chanKey) *chanRec {
	if a.chanMeta == nil {
		a.chanMeta = make(map[chanKey]*chanRec)
	}
	r := a.chanMeta[key]
	if r == nil {
		r = &chanRec{}
		a.chanMeta[key] = r
	}
	return r
}

// trackSent remembers the echoed line of our own channel message so that RX
// log copies of it can bump the repeat counter.
func (a *App) trackSent(key chanKey, l *line) {
	if a.sentChan == nil {
		a.sentChan = make(map[chanKey]*line)
	}
	a.sentChan[key] = l
}

// markAck ties an expected ACK to the echoed line of our DM. If an ACK was
// already seen, the line is marked immediately.
func (a *App) markAck(l *line, code uint32) {
	if l == nil || l.msg == nil {
		return
	}
	changed := false
	if a.earlyAck[code] && !l.msg.Acked {
		l.msg.Acked = true
		delete(a.earlyAck, code)
		changed = true
	}
	if a.pendingAck == nil {
		a.pendingAck = make(map[uint32]*line)
	}
	if len(a.pendingAck) > 256 {
		a.pendingAck = make(map[uint32]*line)
	}
	a.pendingAck[code] = l
	if changed {
		a.saveSourceMessages(l.owner)
	}
}

// ackConfirmed handles PUSH_CODE_SEND_CONFIRMED for one of our DMs.
func (a *App) ackConfirmed(code uint32) {
	if l, ok := a.pendingAck[code]; ok {
		a.logDebug("ack", "ack=%08x result=matched", code)
		if l.msg != nil && !l.msg.Acked {
			l.msg.Acked = true
			a.saveSourceMessages(l.owner)
			a.dirty = true
		}
		return
	}
	a.logDebug("ack", "ack=%08x result=early", code)
	a.setEarlyAck(code)
}

// setEarlyAck remembers an ACK for a line that does not exist yet.
func (a *App) setEarlyAck(code uint32) {
	if a.earlyAck == nil {
		a.earlyAck = make(map[uint32]bool)
	}
	if len(a.earlyAck) > 256 {
		a.earlyAck = make(map[uint32]bool)
	}
	a.earlyAck[code] = true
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

// ackRx marks a DM as ACKed when an ACK packet for it is heard in the RX log.
func (a *App) ackRx(pkt *meshcore.Packet) {
	code, ok := ackCode(pkt)
	if !ok {
		return
	}
	if l, ok := a.pendingAck[code]; ok {
		a.logDebug("ack", "ack=%08x result=matched", code)
		if l.msg != nil && !l.msg.Acked {
			l.msg.Acked = true
			a.saveSourceMessages(l.owner)
			a.dirty = true
		}
		return
	}
	a.logDebug("ack", "ack=%08x result=early", code)
	a.setEarlyAck(code)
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

// groupDecoded applies one decrypted copy of a channel message: repeats for
// our own sends, scope and the shortest hop count for incoming ones.
func (a *App) groupDecoded(chIdx int, m *meshcore.GroupTextPayload, pkt *meshcore.Packet) {
	// Rebuild the text exactly as the firmware wrote it, then split it the same
	// way delivered messages are split, so both paths agree on the sender.
	full := m.Text
	if m.Sender != "" {
		full = m.Sender + ": " + m.Text
	}
	nick, body, ok := splitNick(full)
	if !ok {
		nick, body = "", full
	}
	key := chanKey{ch: chIdx, ts: m.Timestamp, sender: nick, text: textKey(body)}
	if a.isDiscarded(key) {
		return
	}

	// Our own send is identified by the echo line we created for this exact
	// channel+timestamp, not by the sender name: several of our devices may
	// share the same node name.
	if l := a.sentChan[key]; l != nil {
		if l.msg != nil {
			l.msg.Reps++
			a.saveSourceMessages(l.owner)
			a.dirty = true
			a.logDebug("rx", "copy channel=%s sender=%q ts=%d repeats=%d text=%q",
				a.channelRef(chIdx), nick, m.Timestamp, l.msg.Reps, shortText(body))
		}
		return
	}

	rec := a.chanRec(key)
	if rec.scope == "" && a.scopes != nil {
		rec.scope = a.scopes.scopeOf(pkt)
	}
	if pkt.IsRouteFlood() {
		if h := int(pkt.PathHashCount()); !rec.haveHops || h < rec.hops {
			rec.hops = h
			rec.haveHops = true
		}
	}
	a.logDebug("rx", "copy channel=%s sender=%q ts=%d scope=%q hops=%s text=%q",
		a.channelRef(chIdx), nick, m.Timestamp, rec.scope, hopsText(rec.haveHops, rec.hops), shortText(body))
	a.applyChanRec(rec)
	a.pruneMeta()
}

// applyChanRec copies what the record knows onto the message line.
func (a *App) applyChanRec(rec *chanRec) {
	l := rec.line
	if l == nil || l.msg == nil {
		return
	}
	changed := false
	if rec.scope != "" && l.msg.Scope != rec.scope {
		l.msg.Scope = rec.scope
		changed = true
	}
	if rec.haveHops {
		changed = l.msg.addHop(rec.hops) || changed
	}
	if changed {
		a.saveSourceMessages(l.owner)
		a.dirty = true
		channel := "?"
		if l.owner != nil && l.owner.target != nil && l.owner.target.kind == channelKind {
			channel = a.channelRef(l.owner.target.chIdx)
		}
		a.logDebug("mesh", "meta channel=%s sender=%q ts=%d scope=%q hops=%s text=%q",
			channel, l.msg.Sender, l.msg.Timestamp, rec.scope,
			hopsText(rec.haveHops, rec.hops), shortText(l.msg.Message))
	}
}

// isSelf compares a sender name from a decrypted message with ours.
func (a *App) isSelf(sender string) bool {
	if a.self == "" {
		return false
	}
	return strings.TrimSpace(sender) == strings.TrimSpace(a.self)
}

// pruneMeta forgets records older than ten minutes once the maps grow.
func (a *App) pruneMeta() {
	now := uint32(time.Now().Unix())
	if len(a.chanMeta) > 512 {
		for k := range a.chanMeta {
			if now > k.ts+600 {
				delete(a.chanMeta, k)
			}
		}
	}
	if len(a.sentChan) > 512 {
		for k := range a.sentChan {
			if now > k.ts+600 {
				delete(a.sentChan, k)
			}
		}
	}
	if len(a.discarded) > 512 {
		for k := range a.discarded {
			if now > k.ts+600 {
				delete(a.discarded, k)
			}
		}
	}
}

// isDiscarded reports whether a channel key belongs to a replaced own attempt
// whose late copies must be ignored.
func (a *App) isDiscarded(key chanKey) bool {
	return a.discarded[key]
}
