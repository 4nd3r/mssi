// Request-mode protocol operations: request dispatch, binary/anon requests,
// reply routing, path commands and request confirmation.
package main

import (
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/OwlShack/meshcore-go"
	"github.com/OwlShack/meshcore-go/companion"
)

// requestVerb is one request-mode verb: its one-letter key and the request name
// shown in the slot transcript.
type requestVerb struct {
	letter string
	name   string
}

// requestVerbs lists every request-mode verb.
var requestVerbs = []requestVerb{
	{"l", "login"},
	{"x", "logout"},
	{"s", "status"},
	{"t", "telemetry"},
	{"a", "acl"},
	{"n", "neighbours"},
	{"r", "regions"},
	{"o", "owner"},
	{"c", "clock"},
	{"m", "mma"},
	{"p", "path"},
	{"h", "help"},
}

// requestHelpLines lists request-mode command usage for "!help" (h).
var requestHelpLines = []string{
	"l   !login [password]",
	"x   !logout",
	"s   !status",
	"t   !telemetry",
	"a   !acl",
	"n   !neighbours [offset]",
	"r   !regions",
	"o   !owner",
	"c   !clock",
	"m   !mma [from] [to]",
	"p   !path [(r)eset|(a)dvert|(0)hop|(d)iscover|path]",
}

// maxPendingReqs caps outstanding tag-correlated requests so unanswered sends
// cannot grow pendingReqs without limit. The oldest waiter is evicted first;
// its echo stays dimmed/unconfirmed.
const maxPendingReqs = 256

// pendingRequest remembers which contact slot, label and echo line a
// binary/anon request tag belongs to, so PUSH_CODE_BINARY_RESPONSE can be
// labelled, routed and confirmed.
type pendingRequest struct {
	prefix [6]byte
	label  string
	offset uint16 // request-specific offset (neighbours)
	line   *line
	seq    uint64 // insertion order for oldest-eviction
}

// trackPendingRequest registers a tagged request waiter, evicting the oldest
// one when the cap is reached.
func (a *App) trackPendingRequest(tag uint32, req pendingRequest) {
	if a.pendingReqs == nil {
		a.pendingReqs = make(map[uint32]pendingRequest)
	}
	a.pendingReqSeq++
	req.seq = a.pendingReqSeq
	for len(a.pendingReqs) >= maxPendingReqs {
		var oldestTag uint32
		var oldestSeq uint64
		first := true
		for t, p := range a.pendingReqs {
			if first || p.seq < oldestSeq {
				oldestTag, oldestSeq, first = t, p.seq, false
			}
		}
		delete(a.pendingReqs, oldestTag)
	}
	a.pendingReqs[tag] = req
}

// Reply kinds matched by contact prefix instead of a tag.
const (
	replyLogin     = "login"
	replyStatus    = "status"
	replyTelemetry = "telemetry"
	replyDiscovery = "discovery"
)

// maxPendingRepliesPerKey bounds queued waiters for overlapping prefix/kind
// requests; evicted echoes have their Confirm list cleared.
const maxPendingRepliesPerKey = 32

// pendingReplyKey identifies a prefix-correlated reply waiter.
type pendingReplyKey struct {
	prefix [6]byte
	kind   string
}

// trackRequest marks a request echo as awaiting a matched reply.
func (a *App) trackRequest(l *line) {
	if l == nil || l.msg == nil || len(l.msg.Confirm) > 0 {
		return
	}
	l.msg.Confirm = []string{confirmReply}
	a.saveSourceMessages(l.owner)
	a.dirty = true
}

// awaitReply registers a request echo for a reply matched by prefix and kind.
func (a *App) awaitReply(prefix [6]byte, kind string, l *line) {
	if l == nil {
		return
	}
	a.trackRequest(l)
	if a.pendingReplies == nil {
		a.pendingReplies = make(map[pendingReplyKey][]*line)
	}
	key := pendingReplyKey{prefix: prefix, kind: kind}
	lines := a.pendingReplies[key]
	if len(lines) >= maxPendingRepliesPerKey {
		a.abandonRequest(lines[0])
		lines = lines[1:]
	}
	a.pendingReplies[key] = append(lines, l)
}

// replyReceived marks waiting request echoes replied and clears their dim.
func (a *App) replyReceived(prefix [6]byte, kind string) {
	key := pendingReplyKey{prefix: prefix, kind: kind}
	lines, ok := a.pendingReplies[key]
	if !ok {
		return
	}
	delete(a.pendingReplies, key)
	for _, l := range lines {
		a.markReplied(l)
	}
}

// markReplied marks a request echo as having received a matched reply.
func (a *App) markReplied(l *line) {
	if l == nil || l.msg == nil || l.msg.Reply {
		return
	}
	l.msg.Reply = true
	a.saveSourceMessages(l.owner)
	a.dirty = true
}

// abandonRequest clears a request echo's pending confirmation after the
// companion send failed before the request went on the air.
func (a *App) abandonRequest(l *line) {
	if l == nil || l.msg == nil || l.msg.Reply || len(l.msg.Confirm) == 0 {
		return
	}
	l.msg.Confirm = nil
	a.saveSourceMessages(l.owner)
	a.dirty = true
}

// cancelPendingReply removes the waiter for a failed prefix-correlated request
// only if it still points at this echo, then clears the echo's pending dim.
func (a *App) cancelPendingReply(prefix [6]byte, kind string, l *line) {
	key := pendingReplyKey{prefix: prefix, kind: kind}
	if lines, ok := a.pendingReplies[key]; ok {
		kept := lines[:0]
		for _, cur := range lines {
			if cur != l {
				kept = append(kept, cur)
			}
		}
		if len(kept) == 0 {
			delete(a.pendingReplies, key)
		} else {
			a.pendingReplies[key] = kept
		}
	}
	a.abandonRequest(l)
}

// findRequestVerb matches a request-mode token: the one-letter key or the full
// request name.
func findRequestVerb(token string) (requestVerb, bool) {
	for _, v := range requestVerbs {
		if token == v.letter || token == v.name {
			return v, true
		}
	}
	return requestVerb{}, false
}

// runRequest dispatches one line typed in request mode ("!") of a data slot.
// Requests are protocol operations against the slot's contact: login, status,
// ... They are asynchronous: the reply arrives as a companion push that the
// handlers route to the contact's slot (opening it on a late reply unless the
// contact is manual). The slot transcript echoes the canonical request name
// ("!login"), not the typed letter.
func (a *App) runRequest(i int, text string) {
	fields := strings.SplitN(strings.TrimSpace(text), " ", 2)
	arg := ""
	if len(fields) == 2 {
		arg = fields[1]
	}
	v, ok := findRequestVerb(fields[0])
	if !ok {
		a.addSlotMessage(i, a.self, "!"+strings.TrimSpace(text), true)
		a.logWarn("ui", "unknown request: %s", fields[0])
		return
	}
	if v.letter == "p" {
		arg = canonicalPathArg(arg)
	}
	echo := "!" + v.name
	if arg != "" {
		echo += " " + arg // non-path arguments are logged as typed
	}
	l := a.addSlotMessage(i, a.self, echo, true)
	switch v.letter {
	case "l":
		a.doLogin(a.slots[i], arg, l)
	case "x":
		a.doLogout(a.slots[i])
	case "s":
		a.doStatus(a.slots[i], l)
	case "t":
		a.doTelemetry(a.slots[i], l)
	case "a":
		a.doBinaryReq(a.slots[i], "acl", meshcore.BuildRequest(meshcore.ReqTypeGetAccessList, [4]byte{}), 0, l)
	case "n":
		var offset uint16
		if s := strings.TrimSpace(arg); s != "" {
			v, err := strconv.ParseUint(s, 10, 16)
			if err != nil {
				a.logWarn("ui", "neighbours: bad offset %q", s)
				return
			}
			offset = uint16(v)
		}
		a.doBinaryReq(a.slots[i], "neighbours", meshcore.BuildNeighboursRequest(
			meshcore.NeighboursRequest{Count: 255, Offset: offset, OrderBy: 0, PrefixLen: 6}, [4]byte{}), offset, l)
	case "r":
		a.doAnonReq(a.slots[i], "regions", meshcore.AnonReqTypeRegions, l)
	case "o":
		a.doAnonReq(a.slots[i], "owner", meshcore.AnonReqTypeOwner, l)
	case "c":
		a.doAnonReq(a.slots[i], "clock", meshcore.AnonReqTypeBasic, l)
	case "m":
		a.doMMA(a.slots[i], arg, l)
	case "p":
		a.doPath(a.slots[i], arg, l)
	case "h":
		a.doHelp(a.slots[i])
	}
}

// canonicalPathArg expands short path subcommands to the canonical names shown
// in the transcript: a -> advert, r -> reset, 0 -> 0hop, d -> discover.
func canonicalPathArg(arg string) string {
	switch strings.ToLower(strings.TrimSpace(arg)) {
	case "d", "discover":
		return "discover"
	case "r", "reset":
		return "reset"
	case "a", "advert":
		return "advert"
	case "0", "0hop":
		return "0hop"
	}
	return strings.TrimSpace(arg)
}

// doHelp prints the request-mode command list locally, attributed to the
// contact like other request replies.
func (a *App) doHelp(s *slot) {
	c, ok := a.requestContact(s, "help")
	if !ok {
		return
	}
	a.requestResultLines(c.prefix6(), requestHelpLines)
}

// doLogin starts a login for the contact in a contact slot. Without a password
// argument the default guest password is used: "" for repeaters (their guest
// password is empty), "hello" for room servers (the firmware default
// ROOM_PASSWORD). Any other password must be passed explicitly.
func (a *App) doLogin(s *slot, password string, l *line) {
	t := s.target
	if t == nil || t.kind != contactKind {
		a.logWarn("ui", "login needs a contact slot")
		return
	}
	c, ok := a.contactForTarget(t)
	if !ok {
		a.logWarn("mesh", "unknown contact %X", t.prefix)
		return
	}
	if c.Type != advTypeRepeater && c.Type != advTypeRoom {
		a.logWarn("ui", "login only for repeaters and rooms")
		return
	}
	pw := password
	if pw == "" {
		if c.Type == advTypeRepeater {
			pw = "" // default repeater guest password is empty
		} else {
			pw = "hello" // firmware default room guest password
		}
	}
	prefix := c.prefix6()
	a.awaitReply(prefix, replyLogin, l)
	go func() {
		res, err := a.rfRequest(
			companion.SendLoginCommand{PublicKey: c.Pub, Password: pw}.ToBytes(),
			10*time.Second, companion.RespSent, companion.RespErr)
		if err != nil {
			a.post(func() {
				a.cancelPendingReply(prefix, replyLogin, l)
				a.logError("mesh", "login %s: %v", a.contactName(prefix), err)
			})
			return
		}
		sr, _ := res.Resp.Data.(companion.SentResponse)
		a.post(func() {
			a.checkSentFlood(prefix, sr)
			if pw == "" {
				a.logDebug("mesh", "login without password sent")
			} else {
				a.logDebug("mesh", "login with password sent")
			}
		})
	}()
}

// requestContact resolves a data slot's target to a known contact, warning if
// the slot is not a contact slot or the contact is unknown.
func (a *App) requestContact(s *slot, what string) (contact, bool) {
	t := s.target
	if t == nil || t.kind != contactKind {
		a.logWarn("ui", "%s needs a contact slot", what)
		return contact{}, false
	}
	c, ok := a.contactForTarget(t)
	if !ok {
		a.logWarn("mesh", "unknown contact %X", t.prefix)
		return contact{}, false
	}
	return c, true
}

// doStatus asks the contact for its status/stats (CMD_SEND_STATUS_REQ). The
// raw status bytes arrive later as PUSH_CODE_STATUS_RESPONSE.
func (a *App) doStatus(s *slot, l *line) {
	c, ok := a.requestContact(s, "status")
	if !ok {
		return
	}
	prefix := c.prefix6()
	a.awaitReply(prefix, replyStatus, l)
	go func() {
		res, err := a.rfRequest(
			companion.SendStatusReqCommand{PublicKey: c.Pub}.ToBytes(),
			10*time.Second, companion.RespSent, companion.RespErr)
		if err != nil {
			a.post(func() {
				a.cancelPendingReply(prefix, replyStatus, l)
				a.logError("mesh", "status %s: %v", a.contactName(prefix), err)
			})
			return
		}
		sr, _ := res.Resp.Data.(companion.SentResponse)
		a.post(func() {
			a.checkSentFlood(prefix, sr)
			a.logDebug("mesh", "status sent %s", a.contactName(prefix))
		})
	}()
}

// doTelemetry asks the contact for telemetry (CMD_SEND_TELEMETRY_REQ). The raw
// LPP payload arrives later as PUSH_CODE_TELEMETRY_RESPONSE.
func (a *App) doTelemetry(s *slot, l *line) {
	c, ok := a.requestContact(s, "telemetry")
	if !ok {
		return
	}
	prefix := c.prefix6()
	a.awaitReply(prefix, replyTelemetry, l)
	go func() {
		res, err := a.rfRequest(
			companion.SendTelemetryReqCommand{PublicKey: c.Pub}.ToBytes(),
			10*time.Second, companion.RespSent, companion.RespErr)
		if err != nil {
			a.post(func() {
				a.cancelPendingReply(prefix, replyTelemetry, l)
				a.logError("mesh", "telemetry %s: %v", a.contactName(prefix), err)
			})
			return
		}
		sr, _ := res.Resp.Data.(companion.SentResponse)
		a.post(func() {
			a.checkSentFlood(prefix, sr)
			a.logDebug("mesh", "telemetry sent %s", a.contactName(prefix))
		})
	}()
}

// doLogout disconnects from a repeater/room (CMD_LOGOUT); the companion
// answers OK directly.
func (a *App) doLogout(s *slot) {
	c, ok := a.requestContact(s, "logout")
	if !ok {
		return
	}
	prefix := c.prefix6()
	go func() {
		_, err := a.rfRequest(
			companion.LogoutCommand{PublicKey: c.Pub}.ToBytes(),
			10*time.Second, companion.RespOk, companion.RespErr)
		if err != nil {
			a.post(func() {
				a.logError("mesh", "logout %s: %v", a.contactName(prefix), err)
			})
			return
		}
		a.post(func() {
			a.logDebug("mesh", "logout sent %s", a.contactName(prefix))
			a.requestResult(prefix, "logout OK")
		})
	}()
}

// doBinaryReq sends a CMD_SEND_BINARY_REQ and remembers the tag from RESP_SENT
// so the matching PUSH_CODE_BINARY_RESPONSE can be labelled and routed. offset
// is kept for replies whose rows are numbered from it (neighbours).
func (a *App) doBinaryReq(s *slot, label string, reqData []byte, offset uint16, l *line) {
	c, ok := a.requestContact(s, label)
	if !ok {
		return
	}
	prefix := c.prefix6()
	a.trackRequest(l)
	go func() {
		res, err := a.rfRequest(
			companion.SendBinaryReqCommand{PublicKey: c.Pub, RequestData: reqData}.ToBytes(),
			10*time.Second, companion.RespSent, companion.RespErr)
		if err != nil {
			a.post(func() {
				a.abandonRequest(l)
				a.logError("mesh", "%s %s: %v", label, a.contactName(prefix), err)
			})
			return
		}
		sr, _ := res.Resp.Data.(companion.SentResponse)
		tag := sr.Tag
		a.post(func() {
			a.checkSentFlood(prefix, sr)
			a.logDebug("mesh", "%s request sent to %s tag=%08x", label, a.contactName(prefix), tag)
			if data, ok := a.takeEarlyReq(tag); ok {
				a.markReplied(l)
				a.requestResultLines(prefix, a.formatBinaryReply(label, data, offset))
				return
			}
			a.trackPendingRequest(tag, pendingRequest{prefix: prefix, label: label, offset: offset, line: l})
		})
	}()
}

// anonRequestData builds the ANON_REQ body for a request type. The server
// replies along the supplied reply path; when we know the contact's out-path we
// reverse its hops (the server sends back the other way), otherwise we ask for
// a zero-hop direct reply.
func anonRequestData(c contact, reqType byte) ([]byte, error) {
	if !c.OutPathKnown {
		return meshcore.BuildAnonRequest(reqType, nil, 1)
	}
	size, count := meshcore.PathLenFields(c.OutPathLen)
	if size < 1 || size > 3 {
		return meshcore.BuildAnonRequest(reqType, nil, 1)
	}
	n := int(count)
	if len(c.OutPath)/int(size) < n {
		n = len(c.OutPath) / int(size)
	}
	if n < 1 {
		return meshcore.BuildAnonRequest(reqType, nil, 1)
	}
	rev := make([]byte, 0, n*int(size))
	for i := n - 1; i >= 0; i-- {
		off := i * int(size)
		rev = append(rev, c.OutPath[off:off+int(size)]...)
	}
	return meshcore.BuildAnonRequest(reqType, rev, size)
}

// doAnonReq sends a CMD_SEND_ANON_REQ (regions/owner/clock); the reply arrives
// as PUSH_CODE_BINARY_RESPONSE matched by tag.
func (a *App) doAnonReq(s *slot, label string, reqType byte, l *line) {
	c, ok := a.requestContact(s, label)
	if !ok {
		return
	}
	data, err := anonRequestData(c, reqType)
	if err != nil {
		a.logWarn("ui", "%s: %v", label, err)
		return
	}
	prefix := c.prefix6()
	a.trackRequest(l)
	go func() {
		res, err := a.rfRequest(
			companion.SendAnonReqCommand{PublicKey: c.Pub, RequestData: data}.ToBytes(),
			10*time.Second, companion.RespSent, companion.RespErr)
		if err != nil {
			a.post(func() {
				a.abandonRequest(l)
				a.logError("mesh", "%s %s: %v", label, a.contactName(prefix), err)
			})
			return
		}
		sr, _ := res.Resp.Data.(companion.SentResponse)
		tag := sr.Tag
		a.post(func() {
			// Do not clear the path mirror from anon SENT.IsFlood: firmware
			// built before commit 3e76161e stored out_path_len signed and its
			// sendAnonReq() treats valid 3-byte-width paths (>= 0x80) as
			// negative, flooding owner/regions/clock even with a known path.
			a.logDebug("mesh", "%s request sent to %s tag=%08x", label, a.contactName(prefix), tag)
			if data, ok := a.takeEarlyReq(tag); ok {
				a.markReplied(l)
				a.requestResultLines(prefix, a.formatBinaryReply(label, data, 0))
				return
			}
			a.trackPendingRequest(tag, pendingRequest{prefix: prefix, label: label, line: l})
		})
	}()
}

// parsePathSpec parses the argument of the path request command:
//
//	0            known zero-hop path
//	aaaa,bbbb    explicit hop list; every hop is the same 1-3 byte hex width
func parsePathSpec(spec string) (byte, []byte, error) {
	spec = strings.TrimSpace(spec)
	if spec == "0" {
		return meshcore.MakePathLen(1, 0), nil, nil
	}
	if spec == "" {
		return 0, nil, fmt.Errorf("empty path")
	}
	parts := strings.Split(spec, ",")
	var path []byte
	hopSize := 0
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if len(p)%2 != 0 {
			return 0, nil, fmt.Errorf("odd hex length in hop %q", p)
		}
		hop, err := hex.DecodeString(p)
		if err != nil {
			return 0, nil, fmt.Errorf("bad hex hop %q", p)
		}
		if len(hop) < 1 || len(hop) > 3 {
			return 0, nil, fmt.Errorf("hop %q is %d bytes, want 1-3", p, len(hop))
		}
		if hopSize == 0 {
			hopSize = len(hop)
		} else if len(hop) != hopSize {
			return 0, nil, fmt.Errorf("hops differ in width")
		}
		path = append(path, hop...)
	}
	if len(parts) > 63 || len(path) > 64 {
		return 0, nil, fmt.Errorf("path too long")
	}
	return meshcore.MakePathLen(byte(hopSize), byte(len(parts))), path, nil
}

// normalizeContactPath validates a contact path length and its hop bytes for
// the companion update command.
func normalizeContactPath(pathLen byte, path []byte) (byte, []byte, error) {
	if pathLen == outPathUnknown {
		if len(path) != 0 {
			return 0, nil, fmt.Errorf("path length unknown with %d path bytes", len(path))
		}
		return outPathUnknown, nil, nil
	}
	if !meshcore.IsValidPathLen(pathLen) {
		return 0, nil, fmt.Errorf("invalid path length 0x%02x", pathLen)
	}
	size, count := meshcore.PathLenFields(pathLen)
	if count == 0 {
		return 0, nil, nil
	}
	need := int(size) * int(count)
	if len(path) < need {
		return 0, nil, fmt.Errorf("path has %d bytes, need %d", len(path), need)
	}
	return pathLen, append([]byte(nil), path[:need]...), nil
}

// writeContactPath writes a contact's stored out-path on the companion
// (CMD_ADD_UPDATE_CONTACT), re-reading the full contact first so its other
// fields are preserved.
func (a *App) writeContactPath(c contact, pathLen byte, path []byte) error {
	pathLen, path, err := normalizeContactPath(pathLen, path)
	if err != nil {
		return err
	}
	return a.updateContact(c, func(upd *companion.AddUpdateContactCommand) {
		upd.OutPathLen = pathLen
		upd.OutPath = path
	})
}

// updateContact re-reads a contact and writes back the edited record, so
// concurrent read-modify-write updates cannot lose each other's fields.
func (a *App) updateContact(c contact, edit func(*companion.AddUpdateContactCommand)) error {
	a.contactMu.Lock()
	defer a.contactMu.Unlock()
	res, err := a.rfRequest(
		companion.GetContactByKeyCommand{PublicKey: c.Pub}.ToBytes(),
		5*time.Second, companion.RespContact, companion.RespErr)
	if err != nil {
		return err
	}
	cr, ok := res.Resp.Data.(companion.ContactResponse)
	if !ok {
		return fmt.Errorf("bad contact response")
	}
	upd := companion.AddUpdateContactCommand{
		PublicKey: cr.PublicKey, Type: cr.Type, Flags: cr.Flags,
		OutPathLen: cr.OutPathLen, OutPath: cr.OutPath[:], Name: cr.AdvertName,
		LastAdvert: cr.LastAdvert, Latitude: cr.AdvertLatitude,
		Longitude: cr.AdvertLongitude, LastModified: cr.LastModified,
	}
	if edit != nil {
		edit(&upd)
	}
	_, err = a.rfRequest(upd.ToBytes(), 5*time.Second, companion.RespOk, companion.RespErr)
	return err
}

// doPath handles the request-mode "path" verb:
//
//	p d        discover path and store it on the contact
//	p r        reset contact path to flood
//	p a        apply the cached advert path to the contact
//	p 0        set known zero-hop path
//	p a,b,...  set explicit hop path
func (a *App) doPath(s *slot, arg string, l *line) {
	c, ok := a.requestContact(s, "path")
	if !ok {
		return
	}
	prefix := c.prefix6()
	who := a.contactName(prefix)
	arg = strings.TrimSpace(arg)
	if arg == "" {
		a.requestResultLines(prefix, []string{"(r)eset|(a)dvert|(0)hop|(d)iscover|path"})
		return
	}
	if strings.EqualFold(arg, "d") || strings.EqualFold(arg, "discover") {
		// Path discovery; when the response arrives, PUSH_PATH_DISCOVERY_RESPONSE
		// applies the received-via path to the contact.
		if a.pathApply == nil {
			a.pathApply = make(map[[6]byte]*line)
		}
		a.pathApply[prefix] = l
		a.awaitReply(prefix, replyDiscovery, l)
		go func() {
			_, err := a.rfRequest(
				companion.SendPathDiscoveryReqCommand{PublicKey: c.Pub}.ToBytes(),
				10*time.Second, companion.RespSent, companion.RespErr)
			if err != nil {
				a.post(func() {
					if a.pathApply[prefix] == l {
						delete(a.pathApply, prefix)
					}
					a.cancelPendingReply(prefix, replyDiscovery, l)
					a.logError("mesh", "path %s: %v", who, err)
				})
				return
			}
			a.post(func() {
				a.logDebug("mesh", "path discovery sent %s", who)
			})
		}()
		return
	}
	if strings.EqualFold(arg, "r") || strings.EqualFold(arg, "reset") {
		delete(a.pathApply, prefix)
		go func() {
			a.contactMu.Lock()
			defer a.contactMu.Unlock()
			_, err := a.rfRequest(
				companion.ResetPathCommand{PublicKey: c.Pub}.ToBytes(),
				5*time.Second, companion.RespOk, companion.RespErr)
			if err != nil {
				a.post(func() {
					a.logError("mesh", "path %s: %v", who, err)
				})
				return
			}
			a.post(func() {
				a.setLocalPathByPub(c.Pub, outPathUnknown, nil)
				a.logDebug("mesh", "path reset %s", who)
			})
		}()
		return
	}
	if strings.EqualFold(arg, "a") || strings.EqualFold(arg, "advert") {
		delete(a.pathApply, prefix)
		go func() {
			res, err := a.rfRequest(
				companion.GetAdvertPathCommand{PublicKey: c.Pub}.ToBytes(),
				5*time.Second, companion.RespAdvertPath, companion.RespErr)
			if err != nil {
				a.post(func() {
					a.logError("mesh", "path advert %s: %v", who, err)
				})
				return
			}
			ap, ok := res.Resp.Data.(companion.AdvertPathResponse)
			if !ok {
				a.post(func() {
					a.logError("mesh", "path advert %s: bad response", who)
				})
				return
			}
			pathLen := canonicalPathLen(ap.PathLen)
			path := append([]byte(nil), ap.Path...)
			if err := a.writeContactPath(c, pathLen, path); err != nil {
				a.post(func() {
					a.logError("mesh", "path advert %s: %v", who, err)
				})
				return
			}
			a.post(func() {
				a.setLocalPathByPub(c.Pub, pathLen, path)
				a.logDebug("mesh", "path advert %s ts=%d len=%d path=%X", who, ap.RecvTimestamp, pathLen, path)
			})
		}()
		return
	}
	delete(a.pathApply, prefix)
	if strings.EqualFold(arg, "0hop") {
		arg = "0"
	}
	pathLen, path, err := parsePathSpec(arg)
	if err != nil {
		a.logWarn("ui", "path: %v", err)
		return
	}
	go func() {
		if err := a.writeContactPath(c, pathLen, path); err != nil {
			a.post(func() {
				a.logError("mesh", "path %s: %v", who, err)
			})
			return
		}
		a.post(func() {
			a.setLocalPathByPub(c.Pub, pathLen, path)
			a.logDebug("mesh", "path set %s len=%d path=%X", who, pathLen, path)
		})
	}()
}

// setLocalPath updates the local contact mirror after a successful path write
// and reports the resulting path state in the contact's slot.
func (a *App) setLocalPath(prefix [6]byte, pathLen byte, path []byte) {
	cur, ok := a.contactByPrefix(prefix)
	if !ok {
		return
	}
	a.applyLocalPath(cur, pathLen, path)
}

// setLocalPathByPub is setLocalPath by full public key, so contacts sharing a
// six-byte prefix never update each other's stored path.
func (a *App) setLocalPathByPub(pub [32]byte, pathLen byte, path []byte) {
	cur, ok := a.contactByPub(pub)
	if !ok {
		return
	}
	a.applyLocalPath(cur, pathLen, path)
}

func (a *App) applyLocalPath(cur contact, pathLen byte, path []byte) {
	pathLen = canonicalPathLen(pathLen)
	oldPath := cur.pathString()
	cur.OutPathLen = pathLen
	cur.OutPathKnown = pathLen != outPathUnknown
	cur.OutPath = nil
	if cur.OutPathKnown && pathLen != 0 {
		cur.OutPath = append([]byte(nil), path...)
	}
	a.setContactPath(cur)
	if newPath := cur.pathString(); newPath != oldPath {
		a.requestContactResultLines(cur, []string{"path set from " + oldPath + " to " + newPath})
	}
}

// doMMA asks a sensor for min/max/avg over a window; optional args are
// from_secs and to_secs ago (defaults 3600 and 0).
func (a *App) doMMA(s *slot, arg string, l *line) {
	var from, to uint32 = 3600, 0
	fields := strings.Fields(arg)
	if len(fields) > 0 {
		v, err := strconv.ParseUint(fields[0], 10, 32)
		if err != nil {
			a.logWarn("ui", "mma: bad from seconds %q", fields[0])
			return
		}
		from = uint32(v)
	}
	if len(fields) > 1 {
		v, err := strconv.ParseUint(fields[1], 10, 32)
		if err != nil {
			a.logWarn("ui", "mma: bad to seconds %q", fields[1])
			return
		}
		to = uint32(v)
	}
	req := meshcore.BuildAvgMinMaxRequest(meshcore.AvgMinMaxRequest{StartSecsAgo: from, EndSecsAgo: to})
	a.doBinaryReq(s, "mma", req, 0, l)
}

// loginSucceeded notes a LOGIN_SUCCESS push in the contact's slot as "login OK".
// loginFailed notes the failure.
func (a *App) loginSucceeded(prefix [6]byte) {
	a.replyReceived(prefix, replyLogin)
	a.requestResult(prefix, "login OK")
}

func (a *App) loginFailed(prefix [6]byte) {
	a.replyReceived(prefix, replyLogin)
	a.requestResult(prefix, "login failed")
}

// requestResult notes a request outcome in the contact's slot.
func (a *App) requestResult(prefix [6]byte, text string) {
	a.requestResultLines(prefix, []string{text})
}

// requestResultLines notes one response line per reply field, each as a uniform
// data-slot line in the contact's slot. A late reply opens the contact's slot
// again (unless the contact is manual), so it is not missed.
func (a *App) requestResultLines(prefix [6]byte, lines []string) {
	a.addRequestResultLines(a.sourceForContactPrefix(prefix), lines)
}

// requestContactResultLines routes result lines by full contact identity, so
// contacts sharing a six-byte prefix keep separate transcripts.
func (a *App) requestContactResultLines(c contact, lines []string) {
	a.addRequestResultLines(a.sourceForContact(c), lines)
}

func (a *App) addRequestResultLines(src *source, lines []string) {
	if a.autoBindSource(src) < 0 && !a.sourceManual(src) {
		for _, text := range lines {
			a.logWarn("mesh", "no free slot: %s", text)
		}
	}
	sender := ""
	if src != nil && src.target != nil {
		sender = src.target.name
	}
	for _, text := range lines {
		a.addSlotMessageSrc(src, sender, text, false)
	}
}

// statusLines parses a raw GET_STATUS reply into "name value" lines in the
// firmware's static struct field order. If the payload does not parse it falls
// back to raw uppercase hex.
func (a *App) statusLines(prefix [6]byte, data []byte) []string {
	c, _ := a.contactByPrefix(prefix)
	if c.Type == advTypeRoom {
		if s, err := meshcore.ParseRoomStats(data); err == nil {
			return roomStatsLines(s)
		}
	}
	if s, err := meshcore.ParseRepeaterStats(data); err == nil {
		lines := commonStatsLines(s.CommonStats)
		lines = append(lines,
			fmt.Sprintf("rx_air_s %d", s.RxAirTimeSecs),
			fmt.Sprintf("rx_errors %d", s.RecvErrors),
		)
		return lines
	}
	if s, err := meshcore.ParseRoomStats(data); err == nil {
		return roomStatsLines(s)
	}
	return []string{strings.ToUpper(hex.EncodeToString(data))}
}

// commonStatsLines formats the shared GET_STATUS fields in the firmware's
// wire order (RepeaterStats / ServerStats structs).
func commonStatsLines(s meshcore.CommonStats) []string {
	return []string{
		fmt.Sprintf("batt_mv %d", s.BattMilliVolts),
		fmt.Sprintf("tx_queue %d", s.TxQueueLen),
		fmt.Sprintf("noise_floor %d", s.NoiseFloor),
		fmt.Sprintf("last_rssi %d", s.LastRSSI),
		fmt.Sprintf("packets_recv %d", s.PacketsRecv),
		fmt.Sprintf("packets_sent %d", s.PacketsSent),
		fmt.Sprintf("air_s %d", s.AirTimeSecs),
		fmt.Sprintf("up_s %d", s.UpTimeSecs),
		fmt.Sprintf("sent_flood %d", s.SentFlood),
		fmt.Sprintf("sent_direct %d", s.SentDirect),
		fmt.Sprintf("recv_flood %d", s.RecvFlood),
		fmt.Sprintf("recv_direct %d", s.RecvDirect),
		fmt.Sprintf("err_events %d", s.ErrEvents),
		fmt.Sprintf("last_snr %v", float64(s.LastSNR)/4),
		fmt.Sprintf("direct_dups %d", s.DirectDups),
		fmt.Sprintf("flood_dups %d", s.FloodDups),
	}
}

func roomStatsLines(s meshcore.RoomStats) []string {
	lines := commonStatsLines(s.CommonStats)
	return append(lines,
		fmt.Sprintf("posted %d", s.Posted),
		fmt.Sprintf("post_pushes %d", s.PostPushes),
	)
}

// telemetryLines decodes a raw Cayenne-LPP payload into sorted
// "channelN type value" lines, falling back to raw uppercase hex.
func telemetryLines(data []byte) []string {
	readings, err := meshcore.LPPDecode(data)
	if err != nil {
		return []string{strings.ToUpper(hex.EncodeToString(data))}
	}
	lines := make([]string, 0, len(readings))
	for _, r := range readings {
		lines = append(lines, fmt.Sprintf("channel%d %s %v", r.Channel, lppTypeName(r.Type), r.Value))
	}
	sort.Strings(lines)
	return lines
}

func lppTypeName(t byte) string {
	switch t {
	case meshcore.LPPDigitalInput:
		return "digital_input"
	case meshcore.LPPDigitalOutput:
		return "digital_output"
	case meshcore.LPPAnalogInput:
		return "analog_input"
	case meshcore.LPPAnalogOutput:
		return "analog_output"
	case meshcore.LPPGenericSensor:
		return "generic_sensor"
	case meshcore.LPPLuminosity:
		return "luminosity"
	case meshcore.LPPPresence:
		return "presence"
	case meshcore.LPPTemperature:
		return "temperature"
	case meshcore.LPPRelativeHumidity:
		return "humidity"
	case meshcore.LPPAccelerometer:
		return "accelerometer"
	case meshcore.LPPBarometricPressure:
		return "pressure"
	case meshcore.LPPVoltage:
		return "voltage"
	case meshcore.LPPCurrent:
		return "current"
	case meshcore.LPPFrequency:
		return "frequency"
	case meshcore.LPPPercentage:
		return "percentage"
	case meshcore.LPPAltitude:
		return "altitude"
	case meshcore.LPPConcentration:
		return "concentration"
	case meshcore.LPPPower:
		return "power"
	case meshcore.LPPDistance:
		return "distance"
	case meshcore.LPPEnergy:
		return "energy"
	case meshcore.LPPDirection:
		return "direction"
	case meshcore.LPPUnixTime:
		return "unix_time"
	case meshcore.LPPGyrometer:
		return "gyrometer"
	case meshcore.LPPColour:
		return "colour"
	case meshcore.LPPGPS:
		return "gps"
	case meshcore.LPPSwitch:
		return "switch"
	case meshcore.LPPPolyline:
		return "polyline"
	}
	return fmt.Sprintf("0x%02x", t)
}

// formatBinaryReply decodes the raw reply of a binary/anon request into
// human-readable lines, falling back to raw uppercase hex on parse failure.
// offset is the request's starting index for numbered replies (neighbours).
func (a *App) formatBinaryReply(label string, data []byte, offset uint16) []string {
	raw := []string{strings.ToUpper(hex.EncodeToString(data))}
	switch label {
	case "acl":
		if len(data) > 0 && len(data)%7 != 0 {
			return raw
		}
		entries, err := meshcore.ParseAccessListReply(data)
		if err != nil {
			return raw
		}
		lines := make([]string, 0, len(entries))
		for _, e := range entries {
			lines = append(lines, aclLine(e))
		}
		sort.Strings(lines)
		return lines
	case "neighbours":
		r, err := meshcore.ParseNeighboursReply(data, 6)
		if err != nil {
			return raw
		}
		lines := make([]string, 0, len(r.Neighbours))
		for i, n := range r.Neighbours {
			var prefix [6]byte
			copy(prefix[:], n.Prefix)
			lines = append(lines, fmt.Sprintf("%d %s %gdB",
				int(offset)+i, a.contactName(prefix), float64(n.SNR)/4))
		}
		return append([]string{fmt.Sprintf("total %d", r.Total)}, lines...)
	case "regions":
		r, err := meshcore.ParseAnonRegionsReply(data)
		if err != nil {
			return raw
		}
		lines := append([]string(nil), r.Regions...)
		sort.Strings(lines)
		return lines
	case "owner":
		r, err := meshcore.ParseAnonOwnerReply(data)
		if err != nil {
			return raw
		}
		// Owner info may be multi-line; preserve its line order.
		return strings.Split(r.Owner, "\n")
	case "clock":
		r, err := meshcore.ParseAnonBasicReply(data)
		if err != nil {
			return raw
		}
		return []string{fmtUnix(r.Clock)}
	case "mma":
		r, err := meshcore.ParseAvgMinMaxReply(data)
		if err != nil {
			return raw
		}
		lines := make([]string, 0, len(r.Series))
		for _, s := range r.Series {
			lines = append(lines, fmt.Sprintf("channel%d %s min=%v max=%v avg=%v",
				s.Channel, lppTypeName(s.Type), s.Min, s.Max, s.Avg))
		}
		sort.Strings(lines)
		return lines
	}
	return raw
}

func aclLine(e meshcore.ACLEntry) string {
	roles := []string{"guest", "read-only", "read-write", "admin"}
	line := strings.ToUpper(hex.EncodeToString(e.Prefix[:])) + " " + roles[e.Permissions&3]
	if e.Permissions&meshcore.PermRecvAlertsLo != 0 {
		line += " alerts_lo"
	}
	if e.Permissions&meshcore.PermRecvAlertsHi != 0 {
		line += " alerts_hi"
	}
	return line
}

// formatPath renders a path-length byte and its hop bytes like a contact path.
func formatPath(pathLen byte, path []byte) string {
	size, count := meshcore.PathLenFields(pathLen)
	if size < 1 || size > 3 {
		return strings.ToUpper(hex.EncodeToString(path))
	}
	if count == 0 {
		return "0HOP"
	}
	var hops []string
	for i := 0; i < int(count); i++ {
		off := i * int(size)
		if off+int(size) > len(path) {
			break
		}
		hops = append(hops, strings.ToUpper(hex.EncodeToString(path[off:off+int(size)])))
	}
	return strings.Join(hops, ",")
}

const (
	maxEarlyReqs = 64
	reqTagTTL    = 600 // seconds to remember buffered early/consumed tags
)

// pruneReqTags drops old buffered early replies and consumed-tag tombstones.
func (a *App) pruneReqTags(now uint32) {
	for tag, at := range a.earlyReqAt {
		if now > at+reqTagTTL {
			delete(a.earlyReqAt, tag)
			delete(a.earlyReqs, tag)
		}
	}
	for tag, at := range a.consumedReqs {
		if now > at+reqTagTTL {
			delete(a.consumedReqs, tag)
		}
	}
	for len(a.consumedReqs) > 256 {
		oldestTag, oldestAt := uint32(0), uint32(0)
		first := true
		for tag, at := range a.consumedReqs {
			if first || at < oldestAt {
				oldestTag, oldestAt, first = tag, at, false
			}
		}
		delete(a.consumedReqs, oldestTag)
	}
}

// markReqConsumed remembers a matched tag so duplicate replies are ignored.
func (a *App) markReqConsumed(tag, now uint32) {
	if a.consumedReqs == nil {
		a.consumedReqs = make(map[uint32]uint32)
	}
	a.consumedReqs[tag] = now
	a.pruneReqTags(now)
}

// takeEarlyReq consumes a buffered early reply for tag.
func (a *App) takeEarlyReq(tag uint32) ([]byte, bool) {
	data, ok := a.earlyReqs[tag]
	if !ok {
		return nil, false
	}
	delete(a.earlyReqs, tag)
	delete(a.earlyReqAt, tag)
	a.markReqConsumed(tag, uint32(time.Now().Unix()))
	return data, true
}

// binaryResponse routes a PUSH_CODE_BINARY_RESPONSE by its tag to the pending
// request label; a reply arriving before registration is buffered.
func (a *App) binaryResponse(c companion.PushBinaryResp) {
	now := uint32(time.Now().Unix())
	a.pruneReqTags(now)
	if p, ok := a.pendingReqs[c.Tag]; ok {
		delete(a.pendingReqs, c.Tag)
		delete(a.earlyReqs, c.Tag)
		delete(a.earlyReqAt, c.Tag)
		a.markReqConsumed(c.Tag, now)
		a.markReplied(p.line)
		a.requestResultLines(p.prefix, a.formatBinaryReply(p.label, c.ResponseData, p.offset))
		return
	}
	if _, done := a.consumedReqs[c.Tag]; done {
		return
	}
	if _, exists := a.earlyReqs[c.Tag]; exists {
		return
	}
	if a.earlyReqs == nil {
		a.earlyReqs = make(map[uint32][]byte)
	}
	if a.earlyReqAt == nil {
		a.earlyReqAt = make(map[uint32]uint32)
	}
	for len(a.earlyReqs) >= maxEarlyReqs {
		oldestTag := uint32(0)
		oldestAt := uint32(0)
		first := true
		for tag, at := range a.earlyReqAt {
			if first || at < oldestAt {
				oldestTag, oldestAt, first = tag, at, false
			}
		}
		if first {
			for tag := range a.earlyReqs {
				delete(a.earlyReqs, tag)
				break
			}
			break
		}
		delete(a.earlyReqs, oldestTag)
		delete(a.earlyReqAt, oldestTag)
	}
	a.earlyReqs[c.Tag] = append([]byte(nil), c.ResponseData...)
	a.earlyReqAt[c.Tag] = now
}

// checkSentFlood is the stale-mirror safety net for contact out-paths. If the
// companion reports that a send was flooded (IsFlood) while our local mirror
// thought the contact had a known path, the local path is cleared to FLOOD.
// Runs on the UI goroutine. Legacy SENT replies without IsFlood are ignored;
// forced-flood commands (path discovery) must not call this.
func (a *App) checkSentFlood(prefix [6]byte, sr companion.SentResponse) {
	if !sr.HasExtended || !sr.IsFlood {
		return
	}
	c, ok := a.contactByPrefix(prefix)
	if !ok || !c.OutPathKnown {
		return
	}
	c.OutPathLen = outPathUnknown
	c.OutPath = nil
	c.OutPathKnown = false
	a.setContactPath(c)
	a.logDebug("mesh", "route mirror: %s sent flood, local path cleared", c.Name)
}
