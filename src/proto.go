// Device operations: the Init read sequence, contact/channel fetches, sending
// text, draining queued messages, path refresh and the companion CLI
// passthrough. Everything here speaks the companion protocol through Link.
package main

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/OwlShack/meshcore-go"
	"github.com/OwlShack/meshcore-go/companion"
)

// contactFromResponse converts one CONTACT_RESPONSE frame entry.
func contactFromResponse(c companion.ContactResponse) contact {
	pathLen := canonicalPathLen(c.OutPathLen)
	var path []byte
	if pathLen != outPathUnknown && pathLen != 0 {
		size, count := meshcore.PathLenFields(pathLen)
		need := int(size) * int(count)
		if need <= len(c.OutPath) {
			path = append([]byte(nil), c.OutPath[:need]...)
		} else {
			pathLen = outPathUnknown
		}
	}
	return contact{
		Name: c.AdvertName, Pub: c.PublicKey, Flags: c.Flags, Type: c.Type,
		OutPathLen: pathLen, OutPath: path,
		OutPathKnown: pathLen != outPathUnknown,
		LastAdvert:   c.LastAdvert, Latitude: c.AdvertLatitude,
		Longitude: c.AdvertLongitude, LastModified: c.LastModified,
	}
}

// Path-length byte values (the top two bits are the hash size, the low six the
// hop count; 0xFF means "unknown/reset").
const outPathUnknown = 0xFF

// canonicalPathLen normalizes a zero-hop path length to 0. The top bits encode
// the hop hash width, which is meaningless when there are no hops; firmware
// built before commit 3e76161e (2026-02-21) stored out_path_len signed and its
// sendAnonReq() tested < 0, so a valid 0x80 (3-byte hash width, 0 hops) was
// treated as negative and flooded anon requests.
func canonicalPathLen(pathLen byte) byte {
	if pathLen == outPathUnknown {
		return pathLen
	}
	if !meshcore.IsValidPathLen(pathLen) {
		return outPathUnknown
	}
	size, count := meshcore.PathLenFields(pathLen)
	if size >= 1 && size <= 3 && count == 0 {
		return 0
	}
	return pathLen
}

type contact struct {
	Name         string
	Pub          [32]byte
	Flags        byte
	Type         byte
	OutPathLen   byte
	OutPath      []byte // raw outbound path bytes, hashSize*hashCount
	OutPathKnown bool   // false when the companion has no path (0xFF)
	LastAdvert   uint32
	Latitude     int32 // advert latitude in 1/1e6 degrees
	Longitude    int32 // advert longitude in 1/1e6 degrees
	LastModified uint32
}

// Advert types (src/helpers/AdvertDataHelpers.h:6-10).
const (
	advTypeChat     = 1
	advTypeRepeater = 2
	advTypeRoom     = 3
	advTypeSensor   = 4
)

// typeLetter is the one-letter contact type shown in the contact list.
func (c contact) typeLetter() string {
	switch c.Type {
	case advTypeChat:
		return "U" // companion / user node
	case advTypeRepeater:
		return "R"
	case advTypeRoom:
		return "M" // room server
	case advTypeSensor:
		return "S" // sensor
	}
	return "?"
}

// pathString renders the outbound path state: "FLOOD" when unknown/reset,
// "0HOP" for a known zero-hop path, or comma-separated uppercase hop prefixes.
func (c contact) pathString() string {
	if !c.OutPathKnown {
		return "FLOOD"
	}
	size, count := meshcore.PathLenFields(c.OutPathLen)
	if size < 1 || size > 3 || !meshcore.IsValidPathLen(c.OutPathLen) {
		return "FLOOD"
	}
	if count == 0 {
		return "0HOP"
	}
	if int(size)*int(count) > len(c.OutPath) {
		return "FLOOD"
	}
	var parts []string
	for i := 0; i < int(count); i++ {
		off := i * int(size)
		parts = append(parts, hexUpper(c.OutPath[off:off+int(size)]))
	}
	return strings.Join(parts, ",")
}

// prefixHex is the displayed 6-byte public key prefix (uppercase hex), the same
// 12-character identifier shown in listings and used as a display-name
// fallback.
func (c contact) prefixHex() string { return hexUpper(c.Pub[:6]) }

// displayName returns the contact's name, or its key prefix when it has none.
func (c contact) displayName() string {
	if c.Name != "" {
		return c.Name
	}
	return c.prefixHex()
}

func (c contact) prefix6() [6]byte {
	var p [6]byte
	copy(p[:], c.Pub[:6])
	return p
}

type chanInfo struct {
	Idx  int
	Name string
	PSK  []byte // channel secret from GET_CHANNEL
	Hash byte   // SHA256(PSK)[0], the on-wire channel hash
}

// syncClock fires CMD_SET_DEVICE_TIME with host time on every startup and lets
// the firmware decide: it accepts host time when the device clock is behind,
// and returns ERR_CODE_ILLEGAL_ARG (6) when the device clock is already ahead
// or current (treated as no sync needed).
func (a *App) syncClock() error {
	host := uint32(time.Now().Unix())
	res, err := a.link.Request(
		companion.SetDeviceTimeCommand{EpochSecs: host}.ToBytes(),
		5*time.Second, companion.RespOk, companion.RespErr)
	if err != nil {
		if e, ok := res.Resp.Data.(companion.ErrResponse); ok && e.HasErrorCode &&
			e.ErrorCode == companion.ErrCodeIllegalArg {
			a.logDebug("mesh", "clock sync not needed")
			return nil
		}
		if res.Resp.Code == companion.RespErr {
			a.logWarn("mesh", "clock sync failed: %v", err)
			return nil
		}
		return err
	}
	a.logInfo("mesh", "clock synced")
	return nil
}

// Init reads the device state (plus a clock sync after the channel count when
// the companion clock is behind).
func (a *App) Init() error {
	var self companion.SelfInfoResponse
	var err error
	for try := 0; try < 3; try++ {
		res, e := a.link.Request(
			companion.AppStartCommand{AppVersion: 3, AppName: appName}.ToBytes(),
			5*time.Second, companion.RespSelfInfo, companion.RespErr)
		if e == nil {
			var ok bool
			self, ok = res.Resp.Data.(companion.SelfInfoResponse)
			if ok {
				err = nil
				break
			}
			e = fmt.Errorf("bad self info")
		}
		err = e
		if a.link != nil {
			select {
			case <-a.link.Done:
				return e
			default:
			}
		}
		a.logWarn("link", "app start failed: %v, retrying", e)
		time.Sleep(time.Second)
	}
	if err != nil {
		return err
	}
	a.self = strings.TrimSpace(self.Name)
	a.devKey = hex.EncodeToString(self.PublicKey[:])
	a.loadHistorySource(a.slots[0].source, a.devKey)

	maxCh := 0
	var devInfo companion.DeviceInfoResponse
	hasDevInfo := false
	if res, e := a.link.Request(
		companion.DeviceQueryCommand{AppTargetVersion: 3}.ToBytes(),
		5*time.Second, companion.RespDeviceInfo, companion.RespErr); e == nil {
		if d, ok := res.Resp.Data.(companion.DeviceInfoResponse); ok {
			devInfo = d
			hasDevInfo = true
			if d.MaxChannels > 0 {
				maxCh = int(d.MaxChannels)
			}
		}
	}
	a.maxChannels = maxCh
	board := a.companionCLI("board")
	version := a.companionCLI("ver")
	if hasDevInfo {
		if board == "" {
			board = strings.TrimSpace(devInfo.Model)
		}
		if version == "" {
			version = strings.TrimSpace(devInfo.FirmwareVersionStr)
		}
	}
	if board != "" {
		a.logInfo("mesh", "board %s", board)
	}
	if version != "" {
		a.logInfo("mesh", "version %s", version)
	}
	a.logInfo("mesh", "companion %s %s", a.self, strings.ToUpper(a.devKey))

	contactsRead := a.beginRead("mesh", "contacts")
	var contacts []contact
	for try := 0; ; try++ {
		contacts, err = a.fetchContacts()
		if err == nil {
			break
		}
		if try > 0 {
			// The retry did not help; fail loudly instead of running with a
			// truncated contact list.
			a.finishRead(contactsRead, levelError, "mesh", "contacts: %v", err)
			return err
		}
		if a.link != nil {
			select {
			case <-a.link.Done:
				a.finishRead(contactsRead, levelError, "mesh", "contacts: %v", err)
				return err
			default:
			}
		}
		// One retry covers a fetch that raced a device table change; a hard
		// link failure is handled above.
		a.logDebug("mesh", "contacts: %v; retrying", err)
		time.Sleep(time.Second)
	}
	a.contacts = contacts
	a.finishRead(contactsRead, levelInfo, "mesh", "%s",
		countText(len(contacts), "contact", "contacts"))

	channelsRead := a.beginRead("mesh", "channels")
	chLimit := maxCh
	if chLimit <= 0 {
		chLimit = 256 // unknown capacity: probe until NotFound
	}
	for i := 0; i < chLimit; i++ {
		res, e := a.link.Request(
			companion.GetChannelCommand{ChannelIdx: byte(i)}.ToBytes(),
			5*time.Second, companion.RespChannelInfo, companion.RespErr)
		if e != nil {
			if isChannelNotFound(res) {
				break
			}
			if res.Resp.Code != companion.RespErr {
				return e
			}
			if maxCh <= 0 {
				break
			}
			continue
		}
		ch, ok := res.Resp.Data.(companion.ChannelInfoResponse)
		if !ok || ch.Name == "" {
			continue
		}
		entry, err := meshcore.NewChannelFromPSK(ch.Name, ch.Secret[:])
		if err != nil {
			continue
		}
		// Channels get no slot at startup: one is opened when a message
		// arrives or when the user opens it with "o", like a contact.
		a.replaceChannel(chanInfo{Idx: i, Name: ch.Name, PSK: entry.PSK, Hash: entry.Hash})
	}
	a.finishRead(channelsRead, levelInfo, "mesh", "%s",
		countText(len(a.channelSnapshot()), "channel", "channels"))
	if err := a.syncClock(); err != nil {
		return err
	}

	// Slots listed in the config are opened (and pinned) up front, then the
	// manual channels/contacts are resolved so cached messages land silently.
	a.openConfiguredSlots()
	a.applyManual()

	// The node's default flood scope lets us name one region without config.
	if err := a.fetchDefaultScope(); err != nil {
		return err
	}
	a.logScopeConfig()

	// Show messages the device has been holding while nobody was connected.
	a.logDebug("mesh", "drain state=start")
	if err := a.drainSync(); err != nil {
		return err
	}

	// Remind about corrupt state files kept from earlier runs.
	a.warnStateBackups()

	return nil
}

// fetchDefaultScope reads the device's default flood scope (name + key), so
// packets in that scope can be labelled even without a scopes file entry.
func (a *App) fetchDefaultScope() error {
	res, err := a.link.Request(
		companion.GetDefaultFloodScopeCommand{}.ToBytes(),
		5*time.Second, companion.RespDefaultFloodScope, companion.RespErr)
	if err != nil {
		if res.Resp.Code == companion.RespErr {
			a.logDebug("scope", "default=none reason=%q", err.Error())
			return nil
		}
		return err
	}
	scope, ok := res.Resp.Data.(companion.DefaultFloodScopeResponse)
	if !ok || scope.Name == "" || len(scope.Key) != 16 {
		a.logDebug("scope", "default=none")
		return nil
	}
	if a.scopes == nil {
		return nil
	}
	var key meshcore.RegionKey
	copy(key[:], scope.Key)
	a.scopes.known = append(a.scopes.known, *meshcore.NewRegionFromKey(normalizeScope(scope.Name), key))
	a.defScope = normalizeScope(scope.Name)
	a.defKey = append([]byte(nil), scope.Key...)
	a.logInfo("scope", "default %s", a.defScope)
	return nil
}

func (a *App) fetchContacts() ([]contact, error) {
	res, err := a.link.Collect(
		companion.GetContactsCommand{}.ToBytes(),
		30*time.Second,
		[]byte{companion.RespEndOfContacts},
		companion.RespContactsStart, companion.RespContact, companion.RespErr)
	if err != nil {
		return nil, err
	}
	var total uint32
	hasTotal := false
	var out []contact
	for _, r := range res {
		switch r.Resp.Code {
		case companion.RespContactsStart:
			if s, ok := r.Resp.Data.(companion.ContactsStartResponse); ok && s.HasCount {
				total, hasTotal = s.Count, true
			}
		case companion.RespContact:
			if c, ok := r.Resp.Data.(companion.ContactResponse); ok {
				out = append(out, contactFromResponse(c))
			}
		}
	}
	// The START frame announces the full count. Require at least that many
	// records, counted before dedupe because journaling firmware repeats the
	// active version of a contact, so a fetch racing a device table change
	// cannot be applied as a truncated list.
	if hasTotal && len(out) < int(total) {
		return nil, fmt.Errorf("incomplete contact list: received %d of %d", len(out), total)
	}
	return dedupeContacts(out), nil
}

// dedupeContacts collapses repeated contact records by full public key, keeping
// the newest LastModified. A tie keeps the later frame, matching journaled
// firmware that emits the active version last.
func dedupeContacts(in []contact) []contact {
	if len(in) < 2 {
		return in
	}
	out := make([]contact, 0, len(in))
	at := make(map[[32]byte]int, len(in))
	for _, c := range in {
		if i, ok := at[c.Pub]; ok {
			if c.LastModified >= out[i].LastModified {
				out[i] = c
			}
			continue
		}
		at[c.Pub] = len(out)
		out = append(out, c)
	}
	return out
}

// contactFromPushAdvert converts a PUSH_CODE_NEW_ADVERT record, which carries
// the same fields as a CONTACT response record.
func contactFromPushAdvert(c companion.PushNewAdvertResponse) contact {
	return contactFromResponse(companion.ContactResponse{
		PublicKey: c.PublicKey, Type: c.Type, Flags: c.Flags,
		OutPathLen: c.OutPathLen, OutPath: c.OutPath,
		AdvertName: c.AdvertName, LastAdvert: c.LastAdvert,
		AdvertLatitude: c.AdvertLatitude, AdvertLongitude: c.AdvertLongitude,
		LastModified: c.LastModified,
	})
}

// upsertContact adds a contact or replaces the entry with the same public key,
// leaving every other contact untouched. It reports whether the contact was
// new to the list.
func (a *App) upsertContact(c contact) (added bool) {
	for i := range a.contacts {
		if a.contacts[i].Pub == c.Pub {
			a.contacts[i] = c
			a.dirty = true
			return false
		}
	}
	a.contacts = append(a.contacts, c)
	a.dirty = true
	return true
}

// deleteContact removes the contact with the given public key, if present. It
// reports whether the list changed.
func (a *App) deleteContact(pub [32]byte) (removed bool) {
	for i := range a.contacts {
		if a.contacts[i].Pub == pub {
			a.contacts = append(a.contacts[:i], a.contacts[i+1:]...)
			a.dirty = true
			return true
		}
	}
	return false
}

// logContactAdded logs a contact addition in the format of the n commands.
func (a *App) logContactAdded(c contact) {
	a.logInfo("mesh", "new %s %s %s", contactTypeName(c.Type), hexUpper(c.Pub[:]), c.displayName())
}

// logContactRemoved logs a contact removal in the format of the r command.
func (a *App) logContactRemoved(c contact) {
	a.logInfo("mesh", "removed %s %s %s", contactTypeName(c.Type), hexUpper(c.Pub[:]), c.displayName())
}

// fetchUnknownContact fetches one unknown contact by full public key after a
// pubkey-only advert push. Runs off the UI loop; an error (e.g. the contact
// was removed meanwhile) leaves the list unchanged.
func (a *App) fetchUnknownContact(pub [32]byte) {
	go func() {
		res, err := a.link.Request(
			companion.GetContactByKeyCommand{PublicKey: pub}.ToBytes(),
			10*time.Second, companion.RespContact, companion.RespErr)
		if err != nil {
			return
		}
		c, ok := res.Resp.Data.(companion.ContactResponse)
		if !ok {
			return
		}
		fresh := contactFromResponse(c)
		a.post(func() {
			if a.upsertContact(fresh) {
				a.logContactAdded(fresh)
			}
		})
	}()
}

// contactByPub returns the contact with the full public key pub.
func (a *App) contactByPub(pub [32]byte) (contact, bool) {
	for _, c := range a.contacts {
		if c.Pub == pub {
			return c, true
		}
	}
	return contact{}, false
}

// hasContactPub reports whether the current contact list contains pub.
func (a *App) hasContactPub(pub [32]byte) bool {
	_, ok := a.contactByPub(pub)
	return ok
}

// rfRequest serializes a request-mode RF request with channel/contact sends so
// a temporary flood scope override cannot leak into the request.
func (a *App) rfRequest(payload []byte, timeout time.Duration, accept ...byte) (result, error) {
	a.sendMu.Lock()
	defer a.sendMu.Unlock()
	return a.link.Request(payload, timeout, accept...)
}

// queueRF runs one user-submitted RF operation after all earlier submissions.
// The turn closes only when the whole operation (including any reply posts)
// has finished, so ordering does not depend on goroutine scheduling.
func (a *App) queueRF(fn func()) {
	prev := a.rfPrev
	turn := make(chan struct{})
	a.rfPrev = turn
	go func() {
		defer close(turn)
		if prev != nil {
			<-prev
		}
		fn()
	}()
}

// sendFailureText distinguishes a send timeout (the radio may have transmitted)
// from a send that failed before going on the air.
func sendFailureText(err error) string {
	if isTimeoutError(err) {
		return "send result unknown: " + err.Error()
	}
	return "not sent: " + err.Error()
}

// send transmits text to the slot's target and echoes it into the source.
//
// All slot/contact state is read here, on the UI goroutine; the goroutine below
// only performs link requests, so it never races the UI.
func (a *App) send(i int, text string) {
	src := a.slots[i].source
	if src == nil || src.target == nil {
		return
	}
	t := *src.target
	mode := a.slots[i].mode

	var plan sendScopePlan
	var sendErr error
	var peerPub [32]byte
	var hasPeerPub bool
	txtType := byte(companion.TxtTypePlain)
	switch t.kind {
	case channelKind:
		ch, ok := a.channelForTarget(&t)
		if !ok {
			sendErr = fmt.Errorf("channel not configured")
			break
		}
		t.chIdx = ch.Idx
		plan = a.planSendScope(t.chIdx)
	case contactKind:
		// Command mode (#) sends CLI text like meshcore-cli: CLI_COMMAND to a
		// companion, CLI_DATA to repeaters, rooms and sensors. Chat mode (>)
		// sends a plain message. Request mode (!) never reaches send().
		c, ok := a.contactForTarget(&t)
		if ok {
			peerPub, hasPeerPub = c.Pub, true
		}
		if mode == modeCLI {
			txtType = companion.TxtTypeCLIData
			if ok && c.Type == advTypeChat {
				txtType = companion.TxtTypeCLICommand
			}
		}
	default:
		return
	}

	a.queueRF(func() {
		// One send at a time: a channel send may temporarily change the
		// device's flood scope, which must not interleave with another send.
		a.sendMu.Lock()
		defer a.sendMu.Unlock()

		ts := uint32(time.Now().Unix())
		err := sendErr
		var ackTag uint32
		var hasAckTag bool
		var sr companion.SentResponse
		var hasSent bool
		scope := plan.label // the scope our own channel message goes out on
		if err == nil {
			switch t.kind {
			case channelKind:
				if plan.unresolved {
					// A private "$region" has no derivable key; sending anyway
					// would silently use the device default scope.
					err = fmt.Errorf("scope: cannot resolve %q", plan.label)
					break
				}
				if plan.set {
					if e := a.applySendScope(plan); e != nil {
						err = fmt.Errorf("scope: %w", e)
						break
					}
					defer func() {
						if e := a.clearSendScope(); e != nil {
							a.post(func() { a.logWarn("scope", "clear failed: %v", e) })
						}
					}()
				}
				// Firmware answers CMD_SEND_CHANNEL_TXT_MSG with RESP_CODE_OK;
				// other builds/docs use RESP_CODE_SENT, so accept both.
				_, err = a.link.Request(companion.SendChannelTxtMsgCommand{
					TxtType: companion.TxtTypePlain, ChannelIdx: byte(t.chIdx), SenderTimestamp: ts, Text: text,
				}.ToBytes(), 20*time.Second, companion.RespOk, companion.RespSent, companion.RespErr)
			case contactKind:
				res, e := a.link.Request(companion.SendTxtMsgCommand{
					TxtType: txtType, Attempt: 0, PubKeyPrefix: t.prefix, SenderTimestamp: ts, Text: text,
				}.ToBytes(), 20*time.Second, companion.RespSent, companion.RespErr)
				err = e
				if err == nil {
					if sresp, ok := res.Resp.Data.(companion.SentResponse); ok {
						sr, hasSent = sresp, true
						switch {
						case sresp.HasExtended:
							ackTag, hasAckTag = sresp.Tag, true
						case sresp.HasAckCode:
							ackTag, hasAckTag = sresp.AckCode, true
						}
					}
				}
			}
		}
		if err != nil {
			a.post(func() {
				a.addSlotMessageSrc(src, a.self, sendFailureText(err), false)
			})
			return
		}
		a.post(func() {
			if t.kind == channelKind {
				a.logDebug("send", "channel=%s ts=%d scope=%q text=%q",
					a.channelRef(t.chIdx), ts, scope, text)
			} else {
				if hasSent && hasPeerPub {
					a.checkSentFlood(peerPub, sr)
				}
				a.logDebug("send", "contact=%X ts=%d text=%q", t.prefix[:], ts, text)
			}
			var key chanKey
			m := &message{
				Timestamp: ts,
				Sender:    a.self,
				Message:   text,
				Own:       true, Scope: scope,
			}
			switch {
			case t.kind == channelKind:
				key = chanKey{ch: t.chIdx, ts: ts, sender: a.self, text: textKey(text)}
				m.Obs = a.observerCount(key)
				m.Confirm = []string{confirmObs, confirmReps}
			case t.kind == contactKind && txtType == companion.TxtTypePlain:
				m.Confirm = []string{confirmAck}
			}
			l, merged := a.addMsgSrcMerged(src, m)
			if l == nil {
				return
			}
			switch t.kind {
			case channelKind:
				a.trackSent(key, l)
				rec := a.chanMeta[key]
				if merged && (rec == nil || rec.line != l) {
					a.addLineObs(l, a.observerCount(key))
				}
				if rec != nil {
					rec.skipMeta = true
					a.attachChanLine(rec, l, true)
				}
			case contactKind:
				if hasAckTag {
					a.markAck(l, ackTag)
				}
			}
		})
	})
}

// companionCLI runs one companion CLI command during startup and returns its
// trimmed reply, or "" when the companion does not support or rejects it.
func (a *App) companionCLI(command string) string {
	res, err := a.link.Request(
		companion.RunCLICommand{Command: command}.ToBytes(),
		5*time.Second, companion.RespCLIReply, companion.RespErr)
	if err != nil {
		return ""
	}
	r, ok := res.Resp.Data.(companion.CLIReplyResponse)
	if !ok {
		return ""
	}
	return strings.TrimSpace(r.Text)
}

// runCLI sends one control-slot line from "# " mode to the companion's own CLI
// (CMD_RUN_CLI_COMMAND, firmware v14+) and prints the reply.
func (a *App) runCLI(text string) {
	if a.link == nil {
		a.control("cli: not connected")
		return
	}
	a.queueRF(func() {
		res, err := a.rfRequest(
			companion.RunCLICommand{Command: text}.ToBytes(),
			10*time.Second, companion.RespCLIReply, companion.RespErr)
		if err != nil {
			a.post(func() { a.logError("cli", "%v", err) })
			return
		}
		r, ok := res.Resp.Data.(companion.CLIReplyResponse)
		if !ok {
			return
		}
		reply := strings.TrimRight(r.Text, "\n")
		a.post(func() {
			for _, ln := range strings.Split(reply, "\n") {
				if ln != "" {
					a.control(ln)
				}
			}
		})
	})
}

// sendScopePlan is the decision for one channel send, computed on the UI
// goroutine so the send goroutine never touches slot or config state.
type sendScopePlan struct {
	label      string // scope recorded on our own message
	set        bool   // a temporary device override is needed
	unscoped   bool   // the override is "unscoped" rather than a key
	key        [16]byte
	unresolved bool // a "$region" without a derivable key: send must fail
}

// planSendScope decides which flood scope the device needs for a channel send.
func (a *App) planSendScope(chIdx int) sendScopePlan {
	plan := sendScopePlan{label: a.effectiveChannelScope(chIdx)}
	if plan.label == "" {
		// Unscoped. Only an override is needed when the device has a default.
		plan.set = a.defScope != ""
		plan.unscoped = plan.set
		return plan
	}
	key, ok := a.scopeKey(plan.label)
	if !ok {
		plan.unresolved = true
		return plan
	}
	if len(a.defKey) == 16 && bytes.Equal(key[:], a.defKey) {
		return plan // already the device default
	}
	plan.set = true
	plan.key = key
	return plan
}

// applySendScope applies a plan on the device; the caller clears it afterwards.
func (a *App) applySendScope(plan sendScopePlan) error {
	if !plan.set {
		return nil
	}
	cmd := companion.SetFloodScopeCommand{Unscoped: plan.unscoped}
	if !plan.unscoped {
		cmd.TransportKey = plan.key[:]
	}
	_, err := a.link.Request(cmd.ToBytes(), 5*time.Second, companion.RespOk, companion.RespErr)
	return err
}

// clearSendScope drops the temporary scope override, restoring the device
// default for everything that follows.
func (a *App) clearSendScope() error {
	_, err := a.link.Request(companion.SetFloodScopeCommand{}.ToBytes(),
		5*time.Second, companion.RespOk, companion.RespErr)
	return err
}

// scopeKey resolves a configured scope name to its region key. The device's
// own default scope uses the key read from the device (it may be custom).
func (a *App) scopeKey(label string) (meshcore.RegionKey, bool) {
	if label == a.defScope && len(a.defKey) == 16 {
		var k meshcore.RegionKey
		copy(k[:], a.defKey)
		return k, true
	}
	r := meshcore.NewRegion(label)
	if r.Key.IsZero() {
		return meshcore.RegionKey{}, false
	}
	return r.Key, true
}

func (a *App) handlePush(r companion.Response) {
	switch r.Code {
	case companion.PushMsgWaiting:
		if !a.draining {
			a.draining = true
			go a.drainAsync()
		} else {
			a.drainAgain = true
		}
	case companion.PushSendConfirmed:
		if c, ok := r.Data.(companion.PushSendConfirmedResponse); ok {
			a.ackConfirmed(c.AckCode)
		}
	case companion.PushLogRxData:
		a.rxLog(r)
	case companion.PushLoginSuccess:
		if c, ok := r.Data.(companion.PushLoginSuccessResponse); ok {
			a.loginSucceeded(c.PubKeyPrefix)
		}
	case companion.PushLoginFail:
		if c, ok := r.Data.(companion.PushLoginFailResponse); ok {
			a.loginFailed(c.PubKeyPrefix)
		}
	case companion.PushStatusResponse:
		if c, ok := r.Data.(companion.PushStatusResp); ok {
			a.replyReceived(c.PubKeyPrefix, replyStatus)
			a.requestResultLines(c.PubKeyPrefix, a.statusLines(c.PubKeyPrefix, c.StatusData))
		}
	case companion.PushTelemetryResponse:
		if c, ok := r.Data.(companion.PushTelemetryResp); ok {
			a.replyReceived(c.PubKeyPrefix, replyTelemetry)
			a.requestResultLines(c.PubKeyPrefix, telemetryLines(c.LPPData))
		}
	case companion.PushTraceData:
		if c, ok := r.Data.(companion.PushTraceDataResponse); ok {
			a.traceResponse(c)
		}
	case companion.PushBinaryResponse:
		if c, ok := r.Data.(companion.PushBinaryResp); ok {
			a.binaryResponse(c)
		}
	case companion.PushPathDiscoveryResponse:
		if c, ok := r.Data.(companion.PushPathDiscoveryResp); ok {
			a.replyReceived(c.PubKeyPrefix, replyDiscovery)
			lines := []string{
				"received via " + formatPath(c.OutPathLen, c.OutPath),
				"replied via " + formatPath(c.InPathLen, c.InPath),
			}
			entry := a.pathApply[c.PubKeyPrefix]
			if entry.line != nil {
				delete(a.pathApply, c.PubKeyPrefix)
			}
			var lc contact
			hasContact := false
			if entry.line != nil {
				lc, hasContact = a.contactByPub(entry.contact.Pub)
			}
			if hasContact {
				a.requestContactResultLines(lc, lines)
				pathLen := canonicalPathLen(c.OutPathLen)
				path := append([]byte(nil), c.OutPath...)
				go func() {
					if err := a.writeContactPath(lc, pathLen, path); err != nil {
						a.post(func() {
							a.logError("mesh", "path %s: %v", lc.Name, err)
						})
						return
					}
					a.post(func() {
						a.setLocalPathByPub(lc.Pub, pathLen, path)
					})
				}()
			} else {
				a.requestResultLines(c.PubKeyPrefix, lines)
			}
		}
	case companion.PushPathUpdated:
		a.refreshContactPath(r)
	// Contact pushes modify one contact each; no firmware push means a
	// full-list reload, so repeated pushes (mesh-rs removal sends two)
	// degrade to harmless no-ops instead of extra fetches.
	case companion.PushNewAdvert:
		// The new record arrives whole, so apply it directly.
		if c, ok := r.Data.(companion.PushNewAdvertResponse); ok {
			nc := contactFromPushAdvert(c)
			if a.upsertContact(nc) {
				a.logContactAdded(nc)
			}
			a.lastAdvert = nc
			a.lastAdvertSet = true
		}
	case companion.PushAdvert:
		// Pubkey-only push: known-contact adverts change nothing; an unknown
		// key is a newly auto-added contact, fetched by full key.
		if c, ok := r.Data.(companion.PushAdvertResponse); ok && !a.hasContactPub(c.PublicKey) {
			a.fetchUnknownContact(c.PublicKey)
		}
	case companion.PushContactDeleted:
		if c, ok := r.Data.(companion.PushContactDeletedResponse); ok {
			// A user-issued removal already logs when submitted; on mesh-rs
			// this push is its confirmation, so skip the second line.
			_, pending := a.pendingContactDeletes[c.PublicKey]
			delete(a.pendingContactDeletes, c.PublicKey)
			if old, ok := a.contactByPub(c.PublicKey); ok {
				a.deleteContact(c.PublicKey)
				if !pending {
					a.logContactRemoved(old)
				}
			}
		}
	case companion.PushContactsFull:
		// The device could not store the newcomer advertised just before: the
		// table is full and overwrite-oldest is off (or every entry is a
		// favourite). The contact stays in mssi's local list, so warn whose
		// device-side copy was not stored.
		if a.lastAdvertSet {
			a.logWarn("mesh", "device contact list full: %s was not stored by the device",
				a.lastAdvert.displayName())
			a.lastAdvertSet = false
		} else {
			a.logWarn("mesh", "device contact list full: a new contact was not stored by the device")
		}
	case companion.RespChannelMsgRecv, companion.RespChannelMsgRecvV3,
		companion.RespContactMsgRecv, companion.RespContactMsgRecvV3:
		a.incoming(r, false)
	}
}

// refreshContactPath handles PUSH_CODE_PATH_UPDATED: the companion learned a
// new out-path for a contact (e.g. from a flood ACK's returned path). The push
// only carries the public key, so re-fetch the contact. Runs off the UI loop.
func (a *App) refreshContactPath(r companion.Response) {
	p, ok := r.Data.(companion.PushPathUpdatedResponse)
	if !ok {
		return
	}
	key := p.PublicKey
	go func() {
		res, err := a.link.Request(
			companion.GetContactByKeyCommand{PublicKey: key}.ToBytes(),
			10*time.Second, companion.RespContact, companion.RespErr)
		if err != nil {
			return
		}
		c, ok := res.Resp.Data.(companion.ContactResponse)
		if !ok {
			return
		}
		fresh := contactFromResponse(c)
		a.post(func() {
			old, ok := a.contactByPub(fresh.Pub)
			if !ok {
				return
			}
			oldPath := old.pathString()
			a.setContactPath(fresh)
			if newPath := fresh.pathString(); newPath != oldPath {
				a.requestContactResultLines(fresh, []string{"path set from " + oldPath + " to " + newPath})
			}
		})
	}()
}

// setContactPath updates the stored out-path and advert metadata of a known contact.
func (a *App) setContactPath(c contact) {
	for i := range a.contacts {
		if a.contacts[i].Pub != c.Pub {
			continue
		}
		a.contacts[i].OutPathLen = c.OutPathLen
		a.contacts[i].OutPath = c.OutPath
		a.contacts[i].OutPathKnown = c.OutPathKnown
		a.contacts[i].LastAdvert = c.LastAdvert
		a.contacts[i].Latitude = c.Latitude
		a.contacts[i].Longitude = c.Longitude
		a.contacts[i].LastModified = c.LastModified
		a.dirty = true
		return
	}
}

// nextMessage asks the device for the next queued message. It reports an error
// separately from a clean end-of-queue.
func (a *App) nextMessage() (companion.Response, bool, error) {
	res, err := a.link.Request([]byte{companion.CmdSyncNextMessage}, 10*time.Second,
		companion.RespChannelMsgRecv,
		companion.RespChannelMsgRecvV3,
		companion.RespContactMsgRecv,
		companion.RespContactMsgRecvV3,
		companion.RespNoMoreMessages,
		companion.RespErr)
	if err != nil {
		return companion.Response{}, false, err
	}
	if res.Resp.Code == companion.RespNoMoreMessages {
		return companion.Response{}, false, nil
	}
	return res.Resp, true, nil
}

// drainSync consumes cached messages on the calling goroutine; used during
// startup, before the UI loop is running.
func (a *App) drainSync() error {
	status := a.beginRead("mesh", "cached messages")
	n := 0
	for {
		r, ok, err := a.nextMessage()
		if err != nil {
			a.finishRead(status, levelWarn, "mesh",
				"drain failed after %d cached messages: %v", n, err)
			if a.link != nil {
				select {
				case <-a.link.Done:
					return err
				default:
				}
			}
			return nil
		}
		if !ok {
			switch n {
			case 0:
				a.finishRead(status, levelInfo, "mesh", "no cached messages")
			case 1:
				a.finishRead(status, levelInfo, "mesh", "1 cached message")
			default:
				a.finishRead(status, levelInfo, "mesh", "%d cached messages", n)
			}
			return nil
		}
		a.incoming(r, true)
		n++
	}
}

// drainAsync consumes messages while the UI is running. Only one drain runs at
// a time; the completion closure (posted to the UI) clears the flag or starts
// another drain if a MSG_WAITING push arrived meanwhile.
func (a *App) drainAsync() {
	n := 0
	defer a.post(func() {
		if a.drainAgain {
			a.drainAgain = false
			go a.drainAsync()
			return
		}
		a.draining = false
		a.logDebug("mesh", "drain state=done count=%d", n)
	})
	for {
		r, ok, err := a.nextMessage()
		if err != nil {
			a.post(func() {
				a.logWarn("mesh", "drain failed after %d messages: %v", n, err)
			})
			return
		}
		if !ok {
			return
		}
		n++
		a.post(func() { a.incoming(r, false) })
	}
}

// incoming applies one delivered message. fromCache is true only for the
// startup drain (messages already queued when mssi connected); later drains are
// live arrivals.
func (a *App) incoming(r companion.Response, fromCache bool) {
	switch r.Code {
	case companion.RespChannelMsgRecv:
		if m, ok := r.Data.(companion.ChannelMsgRecvResponse); ok {
			a.channelMessageFrom(int(m.ChannelIdx), m.SenderTimestamp, m.PathLen, m.Text, fromCache)
		}
	case companion.RespChannelMsgRecvV3:
		if m, ok := r.Data.(companion.ChannelMsgRecvV3Response); ok {
			a.channelMessageFrom(int(m.ChannelIdx), m.SenderTimestamp, m.PathLen, m.Text, fromCache)
		}
	case companion.RespContactMsgRecv:
		if m, ok := r.Data.(companion.ContactMsgRecvResponse); ok {
			a.contactMessageFrom(m.PubKeyPrefix, m.SenderTimestamp, m.PathLen, m.TxtType, m.Text, fromCache)
		}
	case companion.RespContactMsgRecvV3:
		if m, ok := r.Data.(companion.ContactMsgRecvV3Response); ok {
			a.contactMessageFrom(m.PubKeyPrefix, m.SenderTimestamp, m.PathLen, m.TxtType, m.Text, fromCache)
		}
	}
}

// channelMessage handles a live channel delivery.
func (a *App) channelMessage(idx int, ts uint32, pathLen byte, text string) {
	a.channelMessageFrom(idx, ts, pathLen, text, false)
}

func (a *App) channelMessageFrom(idx int, ts uint32, pathLen byte, text string, fromCache bool) {
	nick, body := splitChannelText("", text)
	key := chanKey{ch: idx, ts: ts, sender: nick, text: textKey(body)}
	src := a.sourceForChannel(idx)
	if i := a.autoBindSource(src); i < 0 && !a.sourceManual(src) {
		a.logWarn("mesh", "no free slot: %s", a.formatChannel(ts, text))
	}
	a.logDebug("mesh", "delivery channel=%s sender=%q ts=%d path=%d text=%q",
		a.channelRef(idx), nick, ts, pathLen, shortText(body))

	// The RX log (or MQTT) may already know this message. Add the message
	// (merging into the previous line when it is a consecutive duplicate) and
	// attach the metadata record.
	rec := a.chanRec(key)
	l, merged := a.addMsgSrcMerged(src, &message{
		Timestamp: ts,
		Sender:    nick,
		Message:   body,
		Obs:       a.observerCount(key), Queue: fromCache,
	})
	if l == nil {
		return
	}
	a.attachChanLine(rec, l, merged)
	a.applyChanRec(rec)
}

func (a *App) contactByPrefix(prefix [6]byte) (contact, bool) {
	for _, c := range a.contacts {
		if c.prefix6() == prefix {
			return c, true
		}
	}
	return contact{}, false
}

// contactMessage handles a live contact delivery.
func (a *App) contactMessage(prefix [6]byte, ts uint32, pathLen byte, txtType byte, text string) {
	a.contactMessageFrom(prefix, ts, pathLen, txtType, text, false)
}

func (a *App) contactMessageFrom(prefix [6]byte, ts uint32, pathLen byte, txtType byte, text string, fromCache bool) {
	a.logDebug("mesh", "delivery contact=%X ts=%d path=%d type=%d text=%q",
		prefix[:], ts, pathLen, txtType, shortText(replyText(txtType, text)))
	text = replyText(txtType, text)
	src := a.sourceForContactPrefix(prefix)
	if i := a.autoBindSource(src); i < 0 && !a.sourceManual(src) {
		a.logWarn("mesh", "no free slot: %s", chatLine(ts, a.contactName(prefix), text))
	}
	a.addMsgSrc(src, &message{
		Timestamp: ts,
		Sender:    src.target.name,
		Message:   text,
		Queue:     fromCache,
	})
}

// replyText cleans an incoming contact message: CLI replies
// (TXT_TYPE_CLI_DATA) carry the CLI "> " prompt prefix whichever node type sent
// them.
func replyText(txtType byte, text string) string {
	if txtType == companion.TxtTypeCLIData {
		return strings.TrimPrefix(text, "> ")
	}
	return text
}

// formatChannel renders a channel message as "HH:MM:SS nick message", taking
// the nick from the text before the first colon.
func (a *App) formatChannel(ts uint32, text string) string {
	nick, body := splitChannelText("", text)
	return chatLine(ts, nick, body)
}

// channelRef renders a channel for debug logs: companion slot index plus the
// reported name, e.g. "0(Public)". The index is canonical; names may repeat.
func (a *App) channelRef(idx int) string {
	return fmt.Sprintf("%d(%s)", idx, a.channelName(idx))
}

func (a *App) channelName(idx int) string {
	for _, c := range a.channels {
		if c.Idx == idx {
			return c.displayName()
		}
	}
	return fmt.Sprintf("channel:%d", idx)
}

func (a *App) contactName(prefix [6]byte) string {
	for _, c := range a.contacts {
		if c.prefix6() == prefix {
			return c.displayName()
		}
	}
	return hexUpper(prefix[:])
}
