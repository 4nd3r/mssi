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
		if size, count := meshcore.PathLenFields(pathLen); int(size)*int(count) <= len(c.OutPath) {
			path = append([]byte(nil), c.OutPath[:int(size)*int(count)]...)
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
const (
	outPathUnknown = 0xFF
	pathHashMask   = 0x3F
)

// canonicalPathLen normalizes a zero-hop path length to 0. The top bits encode
// the hop hash width, which is meaningless when there are no hops; firmware
// built before commit 3e76161e (2026-02-21) stored out_path_len signed and its
// sendAnonReq() tested < 0, so a valid 0x80 (3-byte hash width, 0 hops) was
// treated as negative and flooded anon requests.
func canonicalPathLen(pathLen byte) byte {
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
	if size < 1 || size > 3 {
		return "FLOOD"
	}
	if count == 0 {
		return "0HOP"
	}
	var parts []string
	for i := 0; i+int(size) <= len(c.OutPath); i += int(size) {
		parts = append(parts, strings.ToUpper(hex.EncodeToString(c.OutPath[i:i+int(size)])))
	}
	return strings.Join(parts, ",")
}

// prefixHex is the displayed 6-byte public key prefix (uppercase hex), the same
// width meshcore-cli prints.
func (c contact) prefixHex() string { return strings.ToUpper(hex.EncodeToString(c.Pub[:6])) }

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
func (a *App) syncClock() {
	host := uint32(time.Now().Unix())
	res, err := a.link.Request(
		companion.SetDeviceTimeCommand{EpochSecs: host}.ToBytes(),
		5*time.Second, companion.RespOk, companion.RespErr)
	if err != nil {
		if e, ok := res.Resp.Data.(companion.ErrResponse); ok && e.HasErrorCode &&
			e.ErrorCode == companion.ErrCodeIllegalArg {
			a.logDebug("mesh", "clock sync not needed")
			return
		}
		a.logWarn("mesh", "clock sync failed: %v", err)
		return
	}
	a.logInfo("mesh", "clock synced")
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
		a.logWarn("link", "app start failed: %v, retrying", e)
		time.Sleep(time.Second)
	}
	if err != nil {
		return err
	}
	a.self = strings.TrimSpace(self.Name)
	a.devKey = hex.EncodeToString(self.PublicKey[:])
	a.loadHistory(a.slots[0], a.devKey)
	a.logInfo("mesh", "companion %s %s", a.self, strings.ToUpper(a.devKey))

	maxCh := 8
	if res, e := a.link.Request(
		companion.DeviceQueryCommand{AppTargetVersion: 3}.ToBytes(),
		5*time.Second, companion.RespDeviceInfo, companion.RespErr); e == nil {
		if d, ok := res.Resp.Data.(companion.DeviceInfoResponse); ok && d.MaxChannels > 0 {
			maxCh = int(d.MaxChannels)
		}
	}

	contacts, err := a.fetchContacts()
	if err != nil {
		return err
	}
	a.contacts = contacts
	a.logInfo("mesh", "%s", countText(len(contacts), "contact", "contacts"))

	for i := 0; i < maxCh; i++ {
		res, e := a.link.Request(
			companion.GetChannelCommand{ChannelIdx: byte(i)}.ToBytes(),
			5*time.Second, companion.RespChannelInfo, companion.RespErr)
		if e != nil {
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
		// arrives or when the user opens it with "o", like a DM.
		a.channels = append(a.channels, chanInfo{Idx: i, Name: ch.Name, PSK: entry.PSK, Hash: entry.Hash})
	}
	a.logInfo("mesh", "%s", countText(len(a.channels), "channel", "channels"))
	a.syncClock()

	// Slots listed in the config are opened (and pinned) up front, then the
	// manual channels/contacts are resolved so cached messages land silently.
	a.openConfiguredSlots()
	a.applyManual()

	// The node's default flood scope lets us name one region without config.
	a.fetchDefaultScope()
	a.logScopeConfig()

	// Show messages the device has been holding while nobody was connected.
	a.logDebug("mesh", "drain state=start")
	a.drainSync()

	return nil
}

// fetchDefaultScope reads the device's default flood scope (name + key), so
// packets in that scope can be labelled even without a scopes file entry.
func (a *App) fetchDefaultScope() {
	res, err := a.link.Request(
		companion.GetDefaultFloodScopeCommand{}.ToBytes(),
		5*time.Second, companion.RespDefaultFloodScope, companion.RespErr)
	if err != nil {
		a.logDebug("scope", "default=none reason=%q", err.Error())
		return
	}
	scope, ok := res.Resp.Data.(companion.DefaultFloodScopeResponse)
	if !ok || scope.Name == "" || len(scope.Key) != 16 {
		a.logDebug("scope", "default=none")
		return
	}
	if a.scopes == nil {
		return
	}
	var key meshcore.RegionKey
	copy(key[:], scope.Key)
	a.scopes.known = append(a.scopes.known, *meshcore.NewRegionFromKey(normalizeScope(scope.Name), key))
	a.defScope = normalizeScope(scope.Name)
	a.defKey = append([]byte(nil), scope.Key...)
	a.logInfo("scope", "default %s", a.defScope)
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
	var out []contact
	for _, r := range res {
		if r.Resp.Code != companion.RespContact {
			continue
		}
		if c, ok := r.Resp.Data.(companion.ContactResponse); ok {
			out = append(out, contactFromResponse(c))
		}
	}
	return out, nil
}

// send transmits text to the slot's target and echoes it into the slot.
//
// All slot/contact state is read here, on the UI goroutine; the goroutine below
// only performs link requests, so it never races the UI.
func (a *App) send(i int, text string) {
	t := *a.slots[i].target

	var plan sendScopePlan
	txtType := byte(companion.TxtTypePlain)
	switch t.kind {
	case channelKind:
		plan = a.planSendScope(t.chIdx)
	case dmKind:
		// Command mode (#) sends CLI text like meshcore-cli: CLI_COMMAND to a
		// companion, CLI_DATA to repeaters, rooms and sensors. Chat mode (>)
		// sends a plain message. Request mode (!) never reaches send().
		if t.mode == modeCLI {
			txtType = companion.TxtTypeCLIData
			if c, ok := a.contactByPrefix(t.prefix); ok && c.Type == advTypeChat {
				txtType = companion.TxtTypeCLICommand
			}
		}
	default:
		return
	}

	go func() {
		// One send at a time: a channel send may temporarily change the
		// device's flood scope, which must not interleave with another send.
		a.sendMu.Lock()
		defer a.sendMu.Unlock()

		ts := uint32(time.Now().Unix())
		var err error
		var ackTag uint32
		var sr companion.SentResponse
		var hasSent bool
		scope := plan.label // the scope our own channel message goes out on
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
		case dmKind:
			res, e := a.link.Request(companion.SendTxtMsgCommand{
				TxtType: txtType, Attempt: 0, PubKeyPrefix: t.prefix, SenderTimestamp: ts, Text: text,
			}.ToBytes(), 20*time.Second, companion.RespSent, companion.RespErr)
			err = e
			if err == nil {
				if sresp, ok := res.Resp.Data.(companion.SentResponse); ok {
					sr, hasSent = sresp, true
					if sresp.Tag != 0 {
						ackTag = sresp.Tag
					}
				}
			}
		}
		if err != nil {
			a.post(func() {
				if j := a.echoSlot(i, t); j >= 0 {
					a.addSlotMessage(j, a.self, "not sent: "+err.Error(), false)
				} else {
					a.logError("send", "not sent: %v", err)
				}
			})
			return
		}
		a.post(func() {
			if t.kind == channelKind {
				a.logDebug("send", "channel=%s ts=%d scope=%q text=%q",
					a.channelRef(t.chIdx), ts, scope, text)
			} else {
				if hasSent {
					a.checkSentFlood(t.prefix, sr)
				}
				a.logDebug("send", "dm=%X ts=%d text=%q", t.prefix[:], ts, text)
			}
			j := a.echoSlot(i, t)
			if j < 0 {
				a.note(chatLine(ts, t.name, text))
				return
			}
			key := chanKey{ch: t.chIdx, ts: ts, sender: a.self, text: textKey(text)}
			a.dropPriorSend(j, text, t, key)
			if a.discarded != nil {
				delete(a.discarded, key) // resend in the same second reuses the key
			}
			m := &message{
				Timestamp: ts,
				Sender:    a.self,
				Message:   text,
				Own:       true, Obs: a.observerCount(key), Scope: scope,
			}
			l := a.addMsg(j, m)
			if l == nil {
				return
			}
			switch t.kind {
			case channelKind:
				a.trackSent(key, l)
			case dmKind:
				if ackTag != 0 {
					a.markAck(l, ackTag)
				}
			}
		})
	}()
}

// echoSlot returns the slot for our own-send echo. If the original slot was
// closed or repurposed while the send was in flight, the channel/contact is
// opened hidden instead: the echo (and its history) survives without stealing
// focus or popping a window the user just closed.
func (a *App) echoSlot(i int, t target) int {
	if i >= 0 && i < len(a.slots) && a.slots[i].target != nil && *a.slots[i].target == t {
		return i
	}
	switch t.kind {
	case channelKind:
		for j := range a.slots {
			if tg := a.slots[j].target; tg != nil && tg.kind == channelKind && tg.chIdx == t.chIdx {
				return j
			}
		}
		j := a.channelSlot(t.chIdx)
		if j >= 0 {
			a.slots[j].hidden = true
		}
		return j
	case dmKind:
		for j := range a.slots {
			if tg := a.slots[j].target; tg != nil && tg.kind == dmKind && tg.prefix == t.prefix {
				return j
			}
		}
		if c, ok := a.contactByPrefix(t.prefix); ok {
			j := a.dmSlot(c)
			if j >= 0 {
				a.slots[j].hidden = true
			}
			return j
		}
		if j := a.freeSlot(); j >= 0 {
			tg := t
			a.slots[j].target = &tg
			a.slots[j].hidden = true
			return j
		}
	}
	return -1
}

// runCLI sends one control-slot line from "# " mode to the companion's own CLI
// (CMD_RUN_CLI_COMMAND, firmware v14+) and prints the reply.
func (a *App) runCLI(text string) {
	if a.link == nil {
		a.control("cli: not connected")
		return
	}
	go func() {
		res, err := a.link.Request(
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
	}()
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

// setSendScope is the old single-step helper (plan + apply). The send path uses
// the plan directly; tests use this.
func (a *App) setSendScope(chIdx int) (bool, error) {
	plan := a.planSendScope(chIdx)
	if !plan.set {
		return false, nil
	}
	if err := a.applySendScope(plan); err != nil {
		return false, err
	}
	return true, nil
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
		}
	case companion.PushSendConfirmed:
		if c, ok := r.Data.(companion.PushSendConfirmedResponse); ok {
			a.ackConfirmed(c.AckCode)
		}
	case companion.PushLogRxData:
		a.rxLog(r)
	case companion.PushLoginSuccess:
		if c, ok := r.Data.(companion.PushLoginSuccessResponse); ok {
			a.loginSucceeded(c.PubKeyPrefix, c.Permissions, !c.HasServerInfo)
		}
	case companion.PushLoginFail:
		if c, ok := r.Data.(companion.PushLoginFailResponse); ok {
			a.loginFailed(c.PubKeyPrefix)
		}
	case companion.PushStatusResponse:
		if c, ok := r.Data.(companion.PushStatusResp); ok {
			a.requestResultLines(c.PubKeyPrefix, a.statusLines(c.PubKeyPrefix, c.StatusData))
		}
	case companion.PushTelemetryResponse:
		if c, ok := r.Data.(companion.PushTelemetryResp); ok {
			a.requestResultLines(c.PubKeyPrefix, telemetryLines(c.LPPData))
		}
	case companion.PushBinaryResponse:
		if c, ok := r.Data.(companion.PushBinaryResp); ok {
			a.binaryResponse(c)
		}
	case companion.PushPathDiscoveryResponse:
		if c, ok := r.Data.(companion.PushPathDiscoveryResp); ok {
			a.requestResultLines(c.PubKeyPrefix, []string{
				"received via " + formatPath(c.OutPathLen, c.OutPath),
				"replied via " + formatPath(c.InPathLen, c.InPath),
			})
			if a.pathApply[c.PubKeyPrefix] {
				delete(a.pathApply, c.PubKeyPrefix)
				if lc, ok := a.contactByPrefix(c.PubKeyPrefix); ok {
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
							a.setLocalPath(c.PubKeyPrefix, pathLen, path)
						})
					}()
				}
			}
		}
	case companion.PushPathUpdated:
		a.refreshContactPath(r)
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
			oldPath := "FLOOD"
			if old, ok := a.contactByPrefix(fresh.prefix6()); ok {
				oldPath = old.pathString()
			}
			a.setContactPath(fresh)
			if newPath := fresh.pathString(); newPath != oldPath {
				a.requestResultLines(fresh.prefix6(), []string{"path set from " + oldPath + " to " + newPath})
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

// nextMessage asks the device for the next queued message.
func (a *App) nextMessage() (companion.Response, bool) {
	res, err := a.link.Request([]byte{companion.CmdSyncNextMessage}, 10*time.Second,
		companion.RespChannelMsgRecv,
		companion.RespChannelMsgRecvV3,
		companion.RespContactMsgRecv,
		companion.RespContactMsgRecvV3,
		companion.RespNoMoreMessages,
		companion.RespErr)
	if err != nil || res.Resp.Code == companion.RespNoMoreMessages {
		return companion.Response{}, false
	}
	return res.Resp, true
}

// drainSync consumes cached messages on the calling goroutine; used during
// startup, before the UI loop is running.
func (a *App) drainSync() {
	n := 0
	for {
		r, ok := a.nextMessage()
		if !ok {
			switch n {
			case 0:
				a.logInfo("mesh", "no cached messages")
			case 1:
				a.logInfo("mesh", "1 cached message")
			default:
				a.logInfo("mesh", "%d cached messages", n)
			}
			return
		}
		a.incoming(r, true)
		n++
	}
}

// drainAsync consumes messages while the UI is running. Only one drain runs at
// a time; the completion closure (posted to the UI) clears the flag.
func (a *App) drainAsync() {
	n := 0
	defer a.post(func() {
		a.draining = false
		a.logDebug("mesh", "drain state=done count=%d", n)
	})
	for {
		r, ok := a.nextMessage()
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
	nick, body, ok := splitNick(text)
	if !ok {
		nick, body = "", text
	}
	key := chanKey{ch: idx, ts: ts, sender: nick, text: textKey(body)}
	if a.isDiscarded(key) {
		a.logDebug("mesh", "ignored replaced attempt channel=%s ts=%d text=%q",
			a.channelRef(idx), ts, shortText(body))
		return
	}
	i := a.channelSlot(idx)
	if i < 0 {
		a.logWarn("mesh", "no free slot: %s", a.formatChannel(ts, text))
		return
	}
	a.logDebug("mesh", "delivery channel=%s sender=%q ts=%d path=%d text=%q",
		a.channelRef(idx), nick, ts, pathLen, shortText(body))

	// The RX log (or MQTT) may already know this message. Record what the
	// delivery frame adds, then either create the line or update the existing
	// one instead of duplicating it.
	rec := a.chanRec(key)
	if pathLen != outPathUnknown {
		if h := int(pathLen & pathHashMask); !rec.haveHops || h < rec.hops {
			rec.hops = h
			rec.haveHops = true
		}
	}
	if rec.line == nil {
		// The message may already be on screen from the restored history (seen
		// on the broker while this radio was away): merge into that line.
		if l := findChannelLine(a.slots[i], ts, nick, body); l != nil {
			rec.line = l
			if l.msg != nil {
				if rec.scope == "" {
					rec.scope = l.msg.Scope
				}
				if l.msg.Hops != nil {
					h := *l.msg.Hops
					if !rec.haveHops || h < rec.hops {
						rec.hops = h
						rec.haveHops = true
					}
				}
			}
		}
	}
	if rec.line == nil {
		m := &message{
			Timestamp: ts,
			Sender:    nick,
			Message:   body,
			Obs:       a.observerCount(key), Queued: fromCache,
		}
		rec.line = a.addMsg(i, m)
	} else if fromCache && rec.line.msg != nil && !rec.line.msg.Queued {
		rec.line.msg.Queued = true
		a.saveSlotMessages(rec.line.slot)
	}
	a.applyChanRec(rec)
}

// findChannelLine looks for an existing line for a channel message, used to
// merge a delivery into a line restored from history. The delivered text may be
// truncated by the companion, so one text being a prefix of the other counts.
func findChannelLine(s *slot, ts uint32, sender, text string) *line {
	for _, l := range s.lines {
		if l.msg == nil || l.msg.Timestamp != ts || l.msg.Sender != sender {
			continue
		}
		if sameMessageText(l.msg.Message, text) {
			return l
		}
	}
	return nil
}

// findChannelLineAnywhere looks for a channel message line in any slot showing
// that channel. Broker publications use it to merge into restored history
// instead of creating a duplicate line.
func (a *App) findChannelLineAnywhere(chIdx int, ts uint32, sender, text string) *line {
	for i := range a.slots {
		if t := a.slots[i].target; t == nil || t.kind != channelKind || t.chIdx != chIdx {
			continue
		}
		if l := findChannelLine(a.slots[i], ts, sender, text); l != nil {
			return l
		}
	}
	return nil
}

// sameMessageText compares two copies of a message text; the companion can
// truncate the text it delivers, so a prefix match is accepted.
func sameMessageText(a, b string) bool {
	return a == b || strings.HasPrefix(a, b) || strings.HasPrefix(b, a)
}

// channelSlot returns the slot showing a channel, opening one if needed.
func (a *App) channelSlot(idx int) int {
	for j := range a.slots {
		if t := a.slots[j].target; t != nil && t.kind == channelKind && t.chIdx == idx {
			return j
		}
	}
	i := a.freeSlot()
	if i < 0 {
		return -1
	}
	a.slots[i].hidden = a.manualChannel(idx)
	a.slots[i].target = &target{kind: channelKind, name: a.channelName(idx), chIdx: idx}
	a.loadSlotState(i, a.channelHistID(idx))
	return i
}

func (a *App) contactByPrefix(prefix [6]byte) (contact, bool) {
	for _, c := range a.contacts {
		if c.prefix6() == prefix {
			return c, true
		}
	}
	return contact{}, false
}

// contactMessage handles a live DM delivery.
func (a *App) contactMessage(prefix [6]byte, ts uint32, pathLen byte, txtType byte, text string) {
	a.contactMessageFrom(prefix, ts, pathLen, txtType, text, false)
}

func (a *App) contactMessageFrom(prefix [6]byte, ts uint32, pathLen byte, txtType byte, text string, fromCache bool) {
	a.logDebug("mesh", "delivery dm=%X ts=%d path=%d type=%d text=%q",
		prefix[:], ts, pathLen, txtType, shortText(replyText(txtType, text)))
	text = replyText(txtType, text)
	i := -1
	for j := range a.slots {
		if t := a.slots[j].target; t != nil && t.kind == dmKind && t.prefix == prefix {
			i = j
			break
		}
	}
	if i < 0 {
		i = a.freeSlot()
		if i < 0 {
			a.logWarn("mesh", "no free slot: %s", chatLine(ts, a.contactName(prefix), text))
			return
		}
		a.slots[i].hidden = a.manualPrefix(prefix)
		a.slots[i].target = a.dmTarget(prefix, a.contactName(prefix))
		id := ""
		if c, ok := a.contactByPrefix(prefix); ok {
			id = hex.EncodeToString(c.Pub[:])
		}
		a.loadSlotState(i, id)
	}
	// A retry is a new packet (the attempt byte changes the payload), so the
	// device can deliver the same message twice. Fold it into the existing line.
	if l := dmLine(a.slots[i], ts, text); l != nil {
		if fromCache && l.msg != nil && !l.msg.Queued {
			l.msg.Queued = true
			a.saveSlotMessages(l.slot)
		}
		a.mergeDM(l, pathLen)
		return
	}

	m := &message{Timestamp: ts, Sender: a.slots[i].target.name, Message: text,
		Queued: fromCache}
	if pathLen != outPathUnknown {
		h := int(pathLen & pathHashMask)
		m.Hops = &h
	}
	a.addMsg(i, m)
}

// dmLine finds an already displayed DM with the same sender timestamp and
// text: a retry reuses both.
func dmLine(s *slot, ts uint32, text string) *line {
	for _, l := range s.lines {
		if l.msg != nil && l.msg.Timestamp == ts && l.msg.Message == text {
			return l
		}
	}
	return nil
}

// mergeDM folds a repeated delivery into the existing line, adopting the
// shortest flood hop count. A direct copy (0xFF) teaches nothing about hops.
func (a *App) mergeDM(l *line, pathLen byte) {
	if l.msg == nil {
		return
	}
	if pathLen == outPathUnknown {
		return // direct copy: no hop count to learn
	}
	h := int(pathLen & pathHashMask)
	if l.msg.Hops != nil && *l.msg.Hops <= h {
		return
	}
	l.msg.Hops = &h
	a.saveSlotMessages(l.slot)
	a.dirty = true
}

// replyText cleans an incoming DM: CLI replies (TXT_TYPE_CLI_DATA) carry the
// CLI "> " prompt prefix whichever node type sent them.
func replyText(txtType byte, text string) string {
	if txtType == companion.TxtTypeCLIData {
		return strings.TrimPrefix(text, "> ")
	}
	return text
}

// formatChannel renders a channel message as "HH:MM:SS nick message", taking
// the nick from the text before the first colon.
func (a *App) formatChannel(ts uint32, text string) string {
	nick, body, ok := splitNick(text)
	if !ok {
		nick, body = "", text
	}
	return chatLine(ts, nick, body)
}

func (a *App) channelHistID(idx int) string {
	for _, c := range a.channels {
		if c.Idx == idx {
			return hex.EncodeToString(c.PSK)
		}
	}
	return ""
}

// channelRef renders a channel for debug logs: companion slot index plus the
// reported name, e.g. "0(Public)". The index is canonical; names may repeat.
func (a *App) channelRef(idx int) string {
	return fmt.Sprintf("%d(%s)", idx, a.channelName(idx))
}

func (a *App) channelName(idx int) string {
	for _, c := range a.channels {
		if c.Idx == idx {
			return c.Name
		}
	}
	return fmt.Sprintf("chan%d", idx)
}

func (a *App) contactName(prefix [6]byte) string {
	for _, c := range a.contacts {
		if c.prefix6() == prefix {
			return c.Name
		}
	}
	return strings.ToUpper(hex.EncodeToString(prefix[:]))
}
