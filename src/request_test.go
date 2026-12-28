package main

import (
	"encoding/binary"
	"encoding/hex"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/OwlShack/meshcore-go"
	"github.com/OwlShack/meshcore-go/companion"
	"github.com/gdamore/tcell/v2"
)

func sleepMs(ms int) { time.Sleep(time.Duration(ms) * time.Millisecond) }

// fakeLoginCompanion answers CMD_SEND_LOGIN with SENT, records passwords, and
// optionally pushes a LOGIN_SUCCESS/FAIL after a delay.
func fakeLoginCompanion(t *testing.T, dev net.Conn, perms byte, fail bool) chan string {
	t.Helper()
	pws := make(chan string, 8)
	go func() {
		parser := companion.NewFrameParser()
		buf := make([]byte, 512)
		for {
			n, err := dev.Read(buf)
			if err != nil {
				return
			}
			for _, f := range parser.Feed(buf[:n]) {
				if len(f.Data) == 0 {
					continue
				}
				if f.Data[0] == companion.CmdSendLogin {
					pws <- string(f.Data[33:])
					dev.Write(mustFrame(companion.FrameTypeIncoming, []byte{companion.RespSent}))
					go func() {
						sleepMs(20)
						if fail {
							dev.Write(mustFrame(companion.FrameTypeIncoming,
								[]byte{companion.PushLoginFail, 0, 2, 2, 2, 2, 2, 2}))
						} else {
							dev.Write(mustFrame(companion.FrameTypeIncoming,
								[]byte{companion.PushLoginSuccess, perms, 2, 2, 2, 2, 2, 2}))
						}
					}()
					continue
				}
				dev.Write(mustFrame(companion.FrameTypeIncoming, []byte{companion.RespOk}))
			}
		}
	}()
	return pws
}

func waitPw(t *testing.T, ch chan string) []string {
	t.Helper()
	var out []string
	timeout := time.After(2 * time.Second)
	for {
		select {
		case p := <-ch:
			out = append(out, p)
		case <-timeout:
			return out
		}
	}
}

// TestRequestModePrompt: repeaters/rooms/sensors open in request mode ("! ").
func TestRequestModePrompt(t *testing.T) {
	app := testApp()
	app.contacts = []contact{{Name: "rep", Pub: pub(2), Type: advTypeRepeater}}
	app.openContact(app.contacts[0])
	if got := app.prompt(); got != "1 R rep! " {
		t.Fatalf("request prompt = %q", got)
	}
	app.handleKey(key(tcell.KeyCtrlE, 0, tcell.ModCtrl))
	if got := app.prompt(); got != "1 R rep# " {
		t.Fatalf("command prompt = %q", got)
	}
	app.handleKey(key(tcell.KeyCtrlE, 0, tcell.ModCtrl))
	if got := app.prompt(); got != "1 R rep! " {
		t.Fatalf("back to request prompt = %q", got)
	}
}

// TestLoginDefaults: bare l defaults to "" for repeaters and "hello" for rooms.
func TestLoginDefaults(t *testing.T) {
	fakeLogin := func(t *testing.T, typ byte) chan string {
		host, dev := net.Pipe()
		t.Cleanup(func() { host.Close(); dev.Close() })
		link := NewLink(host)
		go link.Run()
		pws := fakeLoginCompanion(t, dev, 0, false)
		app := testApp()
		app.link = link
		app.contacts = []contact{{Name: "node", Pub: pub(2), Type: typ}}
		app.slots[1].target = &target{kind: contactKind, name: "node", prefix: [6]byte{2, 2, 2, 2, 2, 2}}
		app.doLogin(app.slots[1], "", nil)
		return pws
	}
	if got := waitPw(t, fakeLogin(t, advTypeRepeater)); len(got) != 1 || got[0] != "" {
		t.Fatalf("repeater login password = %q, want empty", got)
	}
	if got := waitPw(t, fakeLogin(t, advTypeRoom)); len(got) != 1 || got[0] != "hello" {
		t.Fatalf("room login password = %q, want hello", got)
	}

	// Explicit password overrides.
	host, dev := net.Pipe()
	t.Cleanup(func() { host.Close(); dev.Close() })
	link := NewLink(host)
	go link.Run()
	pws := fakeLoginCompanion(t, dev, 0, false)
	app := testApp()
	app.link = link
	app.contacts = []contact{{Name: "node", Pub: pub(2), Type: advTypeRepeater}}
	app.slots[1].target = &target{kind: contactKind, name: "node", prefix: [6]byte{2, 2, 2, 2, 2, 2}}
	app.doLogin(app.slots[1], "sesam", nil)
	if got := waitPw(t, pws); len(got) != 1 || got[0] != "sesam" {
		t.Fatalf("explicit password = %q", got)
	}
}

// TestLateRequestReplyAutoOpensSlot: a reply arriving after its contact slot was
// closed opens the slot again and flags activity instead of landing in control.
func TestLateRequestReplyAutoOpensSlot(t *testing.T) {
	app := testApp()
	app.contacts = []contact{{Name: "rep", Pub: pub(2), Type: advTypeRepeater}}
	app.openContact(app.contacts[0])
	app.closeSlot(1)
	app.cur = 0
	if app.slots[1].target != nil {
		t.Fatal("setup: slot 1 must be closed")
	}

	prefix := [6]byte{2, 2, 2, 2, 2, 2}
	app.handlePush(companion.Response{
		Code: companion.PushLoginSuccess,
		Data: companion.PushLoginSuccessResponse{PubKeyPrefix: prefix, HasServerInfo: true},
	})
	s := app.slots[1]
	if s.target == nil || s.target.kind != contactKind || s.target.prefix != prefix {
		t.Fatalf("late reply reopened wrong slot: %+v", s.target)
	}
	if !s.activity {
		t.Fatal("slot opened by late reply must flag activity")
	}
	if got := strings.Join(s.texts(), "|"); !strings.Contains(got, "rep login OK") {
		t.Fatalf("late reply slot = %q", got)
	}
	if got := strings.Join(app.slots[0].texts(), "|"); strings.Contains(got, "login OK") {
		t.Fatalf("late reply leaked to control: %q", got)
	}

	// Manual contacts stay out of visible slots; the reply is kept in the
	// background source for explicit opening.
	app2 := testApp()
	app2.contacts = []contact{{Name: "rep", Pub: pub(2), Type: advTypeRepeater}}
	app2.scopes = &scopeConfig{manual: []string{"020202020202"}}
	app2.applyManual()
	app2.handlePush(companion.Response{
		Code: companion.PushLoginSuccess,
		Data: companion.PushLoginSuccessResponse{PubKeyPrefix: prefix, HasServerInfo: true},
	})
	for i := 1; i < len(app2.slots); i++ {
		if tg := app2.slots[i].target; tg != nil && tg.kind == contactKind && tg.prefix == prefix {
			t.Fatalf("manual late reply bound slot %d", i)
		}
	}
	src := app2.findSource(contactSourceKey(app2.contacts[0].Pub))
	if src == nil || len(src.lines) != 1 || !strings.Contains(src.lines[0].text, "rep login OK") {
		t.Fatalf("manual late reply not stored in source: %+v", src)
	}
}

// TestLoginResultNotes: the success/fail pushes are noted in the contact's slot,
// with the permission for success.
func TestLoginResultNotes(t *testing.T) {
	run := func(perms byte, fail bool, want string) {
		host, dev := net.Pipe()
		defer func() { host.Close(); dev.Close() }()
		link := NewLink(host)
		go link.Run()
		fakeLoginCompanion(t, dev, perms, fail)
		app := testApp()
		app.link = link
		app.contacts = []contact{{Name: "rep", Pub: pub(2), Type: advTypeRepeater}}
		app.slots[1].target = &target{kind: contactKind, name: "rep", prefix: [6]byte{2, 2, 2, 2, 2, 2}}
		app.cur = 1

		app.handlePush(companion.Response{
			Code: companion.PushLoginSuccess,
			Data: companion.PushLoginSuccessResponse{PubKeyPrefix: [6]byte{2, 2, 2, 2, 2, 2}, Permissions: perms, HasServerInfo: true},
		})
		if fail {
			app.handlePush(companion.Response{
				Code: companion.PushLoginFail,
				Data: companion.PushLoginFailResponse{PubKeyPrefix: [6]byte{2, 2, 2, 2, 2, 2}},
			})
		}
		got := strings.Join(app.slots[1].texts(), "|")
		if !strings.Contains(got, want) {
			t.Errorf("perms=%d fail=%v: slot = %q, want %q", perms, fail, got, want)
		}
	}
	run(0, false, "login OK")
	run(3, false, "login OK")
	run(0, true, "login failed")
}

// TestLoginOnlyRepeatersRooms: login on a companion/sensor warns and sends
// nothing.
func TestLoginOnlyRepeatersRooms(t *testing.T) {
	host, dev := net.Pipe()
	defer func() { host.Close(); dev.Close() }()
	link := NewLink(host)
	go link.Run()
	pws := fakeLoginCompanion(t, dev, 0, false)
	app := testApp()
	app.link = link
	app.contacts = []contact{{Name: "chat", Pub: pub(3), Type: advTypeChat}}
	app.slots[1].target = &target{kind: contactKind, name: "chat", prefix: [6]byte{3, 3, 3, 3, 3, 3}}
	app.doLogin(app.slots[1], "", nil)
	select {
	case p := <-pws:
		t.Fatalf("companion login sent: %q", p)
	case <-time.After(50 * time.Millisecond):
	}
	if !strings.Contains(strings.Join(app.slots[0].texts(), "|"), "login only for repeaters and rooms") {
		t.Fatalf("no warning in control slot")
	}
}

// TestRequestEchoGoesToSlot: request mode echoes the canonical request name
// ("!logout", not "!x") in the slot where it was typed, not in control. The
// slot is not a contact target, so the handler warns without touching the link.
func TestRequestEchoGoesToSlot(t *testing.T) {
	app := testApp()
	app.self = "me"
	app.slots[1].target = &target{kind: statusKind, name: "rpt"}
	app.slots[1].mode = modeRequest
	app.cur = 1
	app.input = []rune("x")
	app.curPos = 1
	app.submit()

	got := app.slots[1].texts()
	if len(got) != 1 || !strings.HasSuffix(got[0], " me !logout") {
		t.Fatalf("slot = %q, want canonical echo", got)
	}
	if len(got[0]) < 10 || got[0][8] != ' ' || got[0][2] != ':' || got[0][5] != ':' {
		t.Fatalf("line %q lacks HH:MM:SS + space", got[0])
	}
	for _, ln := range app.slots[0].texts() {
		if strings.Contains(ln, "!logout") {
			t.Fatalf("control must not get the request echo: %q", app.slots[0].texts())
		}
	}

	// Full names work too, and an unknown token echoes as typed and warns.
	app.slots[1].lines = nil
	app.input = []rune("login sesam")
	app.curPos = len(app.input)
	app.submit()
	if got := app.slots[1].texts(); len(got) != 1 || !strings.HasSuffix(got[0], " me !login sesam") {
		t.Fatalf("full-name echo = %q", app.slots[1].texts())
	}

	app.input = []rune("zz")
	app.curPos = 2
	app.submit()
	if got := app.slots[1].texts(); !strings.HasSuffix(got[len(got)-1], " me !zz") {
		t.Fatalf("unknown echo = %q", got[len(got)-1])
	}
}

// TestRequestRepliesConfirmEchoes: request-mode echoes are marked for reply
// confirmation, stay dim until a matching push arrives, and clear on reply.
func TestRequestRepliesConfirmEchoes(t *testing.T) {
	host, dev := net.Pipe()
	t.Cleanup(func() { host.Close(); dev.Close() })
	link := NewLink(host)
	go link.Run()
	cmds := fakeSentCompanion(t, dev)
	app := testApp()
	app.link = link
	app.self = "me"
	key := pub(9)
	app.contacts = []contact{{Name: "rpt", Pub: key, Type: advTypeRepeater}}
	prefix := [6]byte{9, 9, 9, 9, 9, 9}
	app.slots[1].target = &target{kind: contactKind, name: "rpt", prefix: prefix}
	app.slots[1].mode = modeRequest
	app.cur = 1

	waitCmd := func(what string) {
		t.Helper()
		select {
		case <-cmds:
		case <-time.After(2 * time.Second):
			t.Fatalf("%s: no command", what)
		}
		runUpdates(t, app)
	}
	send := func(text, what string) *line {
		t.Helper()
		before := len(app.slots[1].lines)
		app.input = []rune(text)
		app.curPos = len(app.input)
		app.submit()
		waitCmd(what)
		if len(app.slots[1].lines) == before {
			t.Fatalf("%s: no echo line", what)
		}
		return app.slots[1].lines[before]
	}
	checkPending := func(l *line, what string) {
		t.Helper()
		if l.msg == nil || strings.Join(l.msg.Confirm, ",") != confirmReply {
			t.Fatalf("%s: confirm = %v, want %q", what, l.msg, confirmReply)
		}
		if l.msg.Reply || !l.unconfirmed() {
			t.Fatalf("%s: must start dim/unreplied", what)
		}
	}
	checkReplied := func(l *line, what string) {
		t.Helper()
		if !l.msg.Reply || l.unconfirmed() {
			t.Fatalf("%s: must clear dim on reply", what)
		}
	}

	// Status reply by contact prefix.
	status := send("s", "status")
	checkPending(status, "status")
	app.handlePush(companion.Response{
		Code: companion.PushStatusResponse,
		Data: companion.PushStatusResp{PubKeyPrefix: prefix, StatusData: []byte{1, 2, 3}},
	})
	checkReplied(status, "status")

	// Telemetry reply by contact prefix.
	telemetry := send("t", "telemetry")
	checkPending(telemetry, "telemetry")
	app.handlePush(companion.Response{
		Code: companion.PushTelemetryResponse,
		Data: companion.PushTelemetryResp{PubKeyPrefix: prefix, LPPData: []byte{1, 0xff, 0}},
	})
	checkReplied(telemetry, "telemetry")

	// Login reply by contact prefix.
	login := send("l", "login")
	checkPending(login, "login")
	app.handlePush(companion.Response{
		Code: companion.PushLoginSuccess,
		Data: companion.PushLoginSuccessResponse{PubKeyPrefix: prefix, HasServerInfo: true},
	})
	checkReplied(login, "login")

	// Binary request reply by tag.
	acl := send("a", "acl")
	checkPending(acl, "acl")
	binaryTag := binary.LittleEndian.Uint32([]byte{0x78, 0x56, 0x34, 0x12})
	app.handlePush(companion.Response{
		Code: companion.PushBinaryResponse,
		Data: companion.PushBinaryResp{Tag: binaryTag, ResponseData: []byte{1, 2, 3}},
	})
	checkReplied(acl, "acl")

	// Anon request reply by tag.
	owner := send("o", "owner")
	checkPending(owner, "owner")
	anonTag := binary.LittleEndian.Uint32([]byte{0xef, 0xcd, 0xab, 0x89})
	app.handlePush(companion.Response{
		Code: companion.PushBinaryResponse,
		Data: companion.PushBinaryResp{Tag: anonTag, ResponseData: []byte{1, 2, 3}},
	})
	checkReplied(owner, "owner")

	// Path discovery reply by contact prefix.
	discover := send("p", "path")
	checkPending(discover, "path")
	app.handlePush(companion.Response{
		Code: companion.PushPathDiscoveryResponse,
		Data: companion.PushPathDiscoveryResp{
			PubKeyPrefix: prefix,
			OutPathLen:   meshcore.MakePathLen(1, 0),
			InPathLen:    meshcore.MakePathLen(1, 0),
		},
	})
	checkReplied(discover, "path")
}

// fakeErrorCompanion answers every command with RESP_ERR.
func fakeErrorCompanion(t *testing.T, dev net.Conn) {
	t.Helper()
	go func() {
		parser := companion.NewFrameParser()
		buf := make([]byte, 512)
		for {
			n, err := dev.Read(buf)
			if err != nil {
				return
			}
			for _, f := range parser.Feed(buf[:n]) {
				if len(f.Data) == 0 {
					continue
				}
				dev.Write(mustFrame(companion.FrameTypeIncoming,
					[]byte{companion.RespErr, companion.ErrCodeIllegalArg}))
			}
		}
	}()
}

// TestFailedRequestClearsPendingConfirmation: a companion send error clears the
// request echo's confirm list and reply waiter, so it is not dimmed forever and
// a later push cannot falsely mark it replied.
func TestFailedRequestClearsPendingConfirmation(t *testing.T) {
	host, dev := net.Pipe()
	t.Cleanup(func() { host.Close(); dev.Close() })
	link := NewLink(host)
	go link.Run()
	fakeErrorCompanion(t, dev)
	app := testApp()
	app.link = link
	app.self = "me"
	key := pub(9)
	app.contacts = []contact{{Name: "rpt", Pub: key, Type: advTypeRepeater}}
	prefix := [6]byte{9, 9, 9, 9, 9, 9}
	app.slots[1].target = &target{kind: contactKind, name: "rpt", prefix: prefix}
	app.slots[1].mode = modeRequest
	app.cur = 1

	run := func(verb string) *line {
		t.Helper()
		before := len(app.slots[1].lines)
		app.runRequest(1, verb)
		if len(app.slots[1].lines) != before+1 {
			t.Fatalf("%s: no echo line", verb)
		}
		l := app.slots[1].lines[before]
		if strings.Join(l.msg.Confirm, ",") != confirmReply {
			t.Fatalf("%s: echo not initially confirmable: %+v", verb, l.msg)
		}
		runUpdates(t, app)
		if len(l.msg.Confirm) != 0 || l.msg.Reply || l.unconfirmed() {
			t.Fatalf("%s: failed request still pending: %+v", verb, l.msg)
		}
		return l
	}

	status := run("s")
	for _, verb := range []string{"l", "t", "a", "n", "m", "r", "o", "c", "p"} {
		run(verb)
	}
	if len(app.pendingReplies) != 0 {
		t.Fatalf("pendingReplies left after failed requests: %v", app.pendingReplies)
	}
	app.handlePush(companion.Response{
		Code: companion.PushStatusResponse,
		Data: companion.PushStatusResp{PubKeyPrefix: prefix, StatusData: []byte{1, 2, 3}},
	})
	if status.msg.Reply {
		t.Fatal("stale push marked failed request replied")
	}
}

// TestForgetLineCleansRequestWaiters: trimming a history line clears its
// prefix-correlated waiter and detaches it from tag-correlated pending requests.
func TestForgetLineCleansRequestWaiters(t *testing.T) {
	app := testApp()
	app.self = "me"
	prefix := [6]byte{9, 9, 9, 9, 9, 9}
	l := app.addMsg(1, &message{
		Timestamp: 1, Sender: "me", Message: "!status", Own: true,
		Confirm: []string{confirmReply},
	})
	app.awaitReply(prefix, replyStatus, l)
	const tag = uint32(42)
	app.pendingReqs = map[uint32]pendingRequest{
		tag: {prefix: prefix, label: "acl", line: l},
	}

	app.forgetLine(l)
	if _, ok := app.pendingReplies[pendingReplyKey{prefix: prefix, kind: replyStatus}]; ok {
		t.Fatal("forgetLine left pendingReplies entry")
	}
	if req, ok := app.pendingReqs[tag]; !ok || req.line != nil {
		t.Fatalf("forgetLine left pendingReqs line: %+v (ok=%v)", req, ok)
	}
	app.replyReceived(prefix, replyStatus)
	if l.msg.Reply {
		t.Fatal("reply after forgetLine marked trimmed line replied")
	}
}

// TestPendingRequestCapEvictsOldest: tag-correlated waiters stay bounded and
// evict the oldest entry first.
func TestPendingRequestCapEvictsOldest(t *testing.T) {
	app := testApp()
	total := maxPendingReqs + 5
	for i := 0; i < total; i++ {
		app.trackPendingRequest(uint32(i+1), pendingRequest{label: "r"})
	}
	if len(app.pendingReqs) != maxPendingReqs {
		t.Fatalf("pendingReqs = %d, want cap %d", len(app.pendingReqs), maxPendingReqs)
	}
	for i := 1; i <= 5; i++ {
		if _, ok := app.pendingReqs[uint32(i)]; ok {
			t.Fatalf("oldest tag %d was not evicted", i)
		}
	}
	for _, tag := range []uint32{6, uint32(total)} {
		if _, ok := app.pendingReqs[tag]; !ok {
			t.Fatalf("tag %d missing from pendingReqs", tag)
		}
	}
	// A new waiter still takes effect and evicts the next oldest.
	app.trackPendingRequest(9999, pendingRequest{label: "r"})
	if _, ok := app.pendingReqs[6]; ok {
		t.Fatal("tag 6 should have been evicted next")
	}
	if req, ok := app.pendingReqs[9999]; !ok || req.seq != app.pendingReqSeq {
		t.Fatalf("new waiter = %+v (ok=%v), want seq %d", req, ok, app.pendingReqSeq)
	}
}

// TestLocalRequestsNotConfirmable: local/no-air requests and refused requests
// have no confirm list and are never dimmed.
func TestLocalRequestsNotConfirmable(t *testing.T) {
	app := testApp()
	app.self = "me"
	app.contacts = []contact{
		{Name: "rpt", Pub: pub(9), Type: advTypeRepeater},
		{Name: "chat", Pub: pub(3), Type: advTypeChat},
	}
	app.slots[1].target = &target{kind: contactKind, name: "rpt", prefix: [6]byte{9, 9, 9, 9, 9, 9}}
	app.slots[1].mode = modeRequest
	app.cur = 1

	app.slots[1].lines = nil
	app.runRequest(1, "h")
	if l := app.slots[1].lines[0]; len(l.msg.Confirm) != 0 || l.unconfirmed() {
		t.Fatalf("!help must not carry confirm: %+v", l.msg)
	}

	app.slots[1].lines = nil
	app.slots[1].target = &target{kind: contactKind, name: "chat", prefix: [6]byte{3, 3, 3, 3, 3, 3}}
	app.runRequest(1, "l")
	if l := app.slots[1].lines[0]; len(l.msg.Confirm) != 0 || l.unconfirmed() {
		t.Fatalf("refused login must not carry confirm: %+v", l.msg)
	}
}

// fakeSentCompanion answers every request with RESP_SENT and records commands.
func fakeSentCompanion(t *testing.T, dev net.Conn) chan []byte {
	t.Helper()
	cmds := make(chan []byte, 8)
	go func() {
		parser := companion.NewFrameParser()
		buf := make([]byte, 512)
		for {
			n, err := dev.Read(buf)
			if err != nil {
				return
			}
			for _, f := range parser.Feed(buf[:n]) {
				if len(f.Data) == 0 {
					continue
				}
				cmds <- append([]byte(nil), f.Data...)
				switch f.Data[0] {
				case companion.CmdLogout, companion.CmdAddUpdateContact, companion.CmdResetPath:
					dev.Write(mustFrame(companion.FrameTypeIncoming, []byte{companion.RespOk}))
					continue
				case companion.CmdGetContactByKey:
					cr := companion.ContactResponse{Type: advTypeRepeater, AdvertName: "rpt", OutPathLen: outPathUnknown}
					copy(cr.PublicKey[:], f.Data[1:33])
					dev.Write(mustFrame(companion.FrameTypeIncoming, cr.ToBytes()))
					continue
				}
				tag := []byte{0, 0, 0, 0}
				switch f.Data[0] {
				case companion.CmdSendBinaryReq:
					tag = []byte{0x78, 0x56, 0x34, 0x12}
				case companion.CmdSendAnonReq:
					tag = []byte{0xef, 0xcd, 0xab, 0x89}
				}
				sent := append([]byte{companion.RespSent, 0}, tag...)
				sent = append(sent, 0, 0, 0, 0)
				dev.Write(mustFrame(companion.FrameTypeIncoming, sent))
			}
		}
	}()
	return cmds
}

// TestStatusTelemetrySends: s/t send the companion status/telemetry request
// commands with the contact's full public key.
func TestStatusTelemetrySends(t *testing.T) {
	host, dev := net.Pipe()
	t.Cleanup(func() { host.Close(); dev.Close() })
	link := NewLink(host)
	go link.Run()
	cmds := fakeSentCompanion(t, dev)
	app := testApp()
	app.link = link
	app.self = "me"
	key := pub(9)
	app.contacts = []contact{{Name: "rpt", Pub: key, Type: advTypeRepeater}}
	app.slots[1].target = &target{kind: contactKind, name: "rpt", prefix: [6]byte{9, 9, 9, 9, 9, 9}}
	app.slots[1].mode = modeRequest
	app.cur = 1

	app.input = []rune("s")
	app.curPos = 1
	app.submit()
	select {
	case cmd := <-cmds:
		if cmd[0] != companion.CmdSendStatusReq || len(cmd) != 33 || string(cmd[1:]) != string(key[:]) {
			t.Fatalf("status command = %x", cmd)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no status command sent")
	}
	runUpdates(t, app)

	app.input = []rune("t")
	app.curPos = 1
	app.submit()
	select {
	case cmd := <-cmds:
		if cmd[0] != companion.CmdSendTelemetryReq || len(cmd) != 36 || string(cmd[4:]) != string(key[:]) {
			t.Fatalf("telemetry command = %x", cmd)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no telemetry command sent")
	}
	runUpdates(t, app)
}

// TestStatusTelemetryReplies: status pushes decode into "name value" lines in
// firmware field order; telemetry decodes into sorted "channelN type value"
// lines; both appear in the contact slot without the words status/telemetry.
// Malformed payloads fall back to raw hex.
func TestStatusTelemetryReplies(t *testing.T) {
	app := testApp()
	key := pub(9)
	app.contacts = []contact{{Name: "rpt", Pub: key, Type: advTypeRepeater}}
	app.slots[1].target = &target{kind: contactKind, name: "rpt", prefix: [6]byte{9, 9, 9, 9, 9, 9}}
	app.cur = 1
	prefix := [6]byte{9, 9, 9, 9, 9, 9}

	stats := meshcore.BuildRepeaterStats(meshcore.RepeaterStats{
		CommonStats: meshcore.CommonStats{
			BattMilliVolts: 4100, TxQueueLen: 2, NoiseFloor: -95, LastRSSI: -80,
			PacketsRecv: 100, PacketsSent: 200, AirTimeSecs: 300, UpTimeSecs: 400,
			SentFlood: 1, SentDirect: 2, RecvFlood: 3, RecvDirect: 4,
			ErrEvents: 5, LastSNR: -20, DirectDups: 6, FloodDups: 7,
		},
		RxAirTimeSecs: 800, RecvErrors: 9,
	})
	lines := app.statusLines(prefix, stats)
	wantStatus := []string{
		"batt_mv 4100", "tx_queue 2", "noise_floor -95", "last_rssi -80",
		"packets_recv 100", "packets_sent 200", "air_s 300", "up_s 400",
		"sent_flood 1", "sent_direct 2", "recv_flood 3", "recv_direct 4",
		"err_events 5", "last_snr -5", "direct_dups 6", "flood_dups 7",
		"rx_air_s 800", "rx_errors 9",
	}
	if strings.Join(lines, "|") != strings.Join(wantStatus, "|") {
		t.Fatalf("status lines = %q, want firmware order %q", lines, wantStatus)
	}
	// LPP telemetry is sorted because the payload order is not deterministic.
	tlines := telemetryLines([]byte{1, meshcore.LPPVoltage, 0x01, 0x9a, 1, meshcore.LPPTemperature, 0x00, 0xd7})
	wantTL := []string{"channel1 temperature 21.5", "channel1 voltage 4.1"}
	if strings.Join(tlines, "|") != strings.Join(wantTL, "|") {
		t.Fatalf("telemetry lines = %q, want sorted %q", tlines, wantTL)
	}
	// Room stats follow the same common order and end with posted fields.
	app.contacts[0].Type = advTypeRoom
	room := meshcore.BuildRoomStats(meshcore.RoomStats{
		CommonStats: meshcore.CommonStats{BattMilliVolts: 4100},
		Posted:      11, PostPushes: 12,
	})
	rLines := app.statusLines(prefix, room)
	if tail := strings.Join(rLines[len(rLines)-2:], "|"); tail != "posted 11|post_pushes 12" {
		t.Fatalf("room status tail = %q, want posted 11|post_pushes 12", tail)
	}
	app.contacts[0].Type = advTypeRepeater

	app.handlePush(companion.Response{
		Code: companion.PushStatusResponse,
		Data: companion.PushStatusResp{PubKeyPrefix: prefix, StatusData: stats},
	})
	app.handlePush(companion.Response{
		Code: companion.PushTelemetryResponse,
		Data: companion.PushTelemetryResp{PubKeyPrefix: prefix,
			LPPData: []byte{1, meshcore.LPPTemperature, 0x00, 0xd7, 1, meshcore.LPPVoltage, 0x01, 0x9a}},
	})
	got := strings.Join(app.slots[1].texts(), "|")
	if strings.Contains(got, " status ") || strings.Contains(got, " telemetry ") {
		t.Fatalf("reply must not contain status/telemetry words: %q", got)
	}
	for _, want := range []string{
		` rpt air_s 300`, ` rpt batt_mv 4100`, ` rpt channel1 temperature 21.5`,
		` rpt channel1 voltage 4.1`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("slot = %q, want %q", got, want)
		}
	}

	// Malformed payloads keep the raw hex fallback, still without labels.
	app.slots[1].lines = nil
	if got := app.statusLines(prefix, []byte{1, 2, 3}); len(got) != 1 || got[0] != "010203" {
		t.Fatalf("status fallback = %q", got)
	}
	if got := telemetryLines([]byte{1, 0xff, 0}); len(got) != 1 || got[0] != "01FF00" {
		t.Fatalf("telemetry fallback = %q", got)
	}
	app.handlePush(companion.Response{
		Code: companion.PushStatusResponse,
		Data: companion.PushStatusResp{PubKeyPrefix: prefix, StatusData: []byte{1, 2, 3}},
	})
	app.handlePush(companion.Response{
		Code: companion.PushTelemetryResponse,
		Data: companion.PushTelemetryResp{PubKeyPrefix: prefix, LPPData: []byte{1, 0xff, 0}},
	})
	got = strings.Join(app.slots[1].texts(), "|")
	for _, want := range []string{" rpt 010203", " rpt 01FF00"} {
		if !strings.Contains(got, want) {
			t.Errorf("fallback slot = %q, want %q", got, want)
		}
	}
}

// TestAnonFloodDoesNotClearPath: anon requests (owner/regions/clock) can
// report IsFlood on older/custom firmware even when the contact path is known;
// they must not clear the path mirror.
func TestAnonFloodDoesNotClearPath(t *testing.T) {
	host, dev := net.Pipe()
	t.Cleanup(func() { host.Close(); dev.Close() })
	link := NewLink(host)
	go link.Run()
	go func() {
		parser := companion.NewFrameParser()
		buf := make([]byte, 512)
		for {
			n, err := dev.Read(buf)
			if err != nil {
				return
			}
			for _, f := range parser.Feed(buf[:n]) {
				if len(f.Data) == 0 || f.Data[0] != companion.CmdSendAnonReq {
					continue
				}
				p := []byte{companion.RespSent, 1, 1, 2, 3, 4, 0, 0, 0, 0}
				dev.Write(mustFrame(companion.FrameTypeIncoming, p))
			}
		}
	}()
	app := testApp()
	app.link = link
	app.self = "me"
	key := pub(9)
	app.contacts = []contact{{Name: "rpt", Pub: key, Type: advTypeRepeater,
		OutPathKnown: true, OutPathLen: 0}}
	prefix := [6]byte{9, 9, 9, 9, 9, 9}
	app.slots[1].target = &target{kind: contactKind, name: "rpt", prefix: prefix}
	app.slots[1].mode = modeRequest
	app.cur = 1

	app.input = []rune("o")
	app.curPos = 1
	app.submit()
	runUpdates(t, app)
	if got := app.contacts[0].pathString(); got != "0HOP" {
		t.Fatalf("path = %q, want 0HOP kept after anon flood SENT", got)
	}
	if got := app.promptInfo(app.slots[1]); got != "0HOP" {
		t.Fatalf("prompt path = %q, want 0HOP", got)
	}
}

// TestRequestHelp: h and help print the request command list locally in the
// slot, echo as canonical !help, and are never pending confirmation.
func TestRequestHelp(t *testing.T) {
	app := testApp()
	app.self = "me"
	app.contacts = []contact{{Name: "rpt", Pub: pub(2), Type: advTypeRepeater}}
	app.slots[1].target = &target{kind: contactKind, name: "rpt", prefix: [6]byte{2, 2, 2, 2, 2, 2}}
	app.slots[1].mode = modeRequest
	app.cur = 1

	for _, verb := range []string{"h", "help"} {
		app.slots[1].lines = nil
		app.input = []rune(verb)
		app.curPos = len(app.input)
		app.submit()
		got := app.slots[1].texts()
		if len(got) != 1+len(requestHelpLines) {
			t.Fatalf("%s: lines = %d, want %d: %q", verb, len(got), 1+len(requestHelpLines), got)
		}
		echo := app.slots[1].lines[0]
		if !strings.HasSuffix(got[0], " me !help") {
			t.Fatalf("%s: echo = %q, want canonical !help", verb, got[0])
		}
		if echo.msg == nil || len(echo.msg.Confirm) != 0 || echo.unconfirmed() {
			t.Fatalf("%s: help echo must not carry confirm: %+v", verb, echo.msg)
		}
		for i, want := range []string{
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
			"p   !path [(r)eset|(a)dvert|(0)hop|path]",
		} {
			if !strings.HasSuffix(got[i+1], " rpt "+want) {
				t.Errorf("%s line %d = %q, want suffix %q", verb, i+1, got[i+1], " rpt "+want)
			}
		}
	}
}

// TestPathAdvert: p a fetches the cached advert path and writes it like a
// manual path change.
func TestPathAdvert(t *testing.T) {
	host, dev := net.Pipe()
	t.Cleanup(func() { host.Close(); dev.Close() })
	link := NewLink(host)
	go link.Run()
	cmds := make(chan []byte, 8)
	replyContact := contactPathFrame(t, 2, "rpt", nil, outPathUnknown)
	ap := companion.AdvertPathResponse{
		RecvTimestamp: 1700000000,
		PathLen:       meshcore.MakePathLen(3, 1),
		Path:          []byte{0xfb, 0x7c, 0xb6},
	}
	go func() {
		parser := companion.NewFrameParser()
		buf := make([]byte, 512)
		for {
			n, err := dev.Read(buf)
			if err != nil {
				return
			}
			for _, f := range parser.Feed(buf[:n]) {
				if len(f.Data) == 0 {
					continue
				}
				cmds <- append([]byte(nil), f.Data...)
				switch f.Data[0] {
				case companion.CmdGetAdvertPath:
					dev.Write(mustFrame(companion.FrameTypeIncoming, ap.ToBytes()))
				case companion.CmdGetContactByKey:
					dev.Write(replyContact)
				case companion.CmdAddUpdateContact:
					dev.Write(mustFrame(companion.FrameTypeIncoming, []byte{companion.RespOk}))
				}
			}
		}
	}()
	app := testApp()
	app.link = link
	app.self = "me"
	key := pub(2)
	app.contacts = []contact{{Name: "rpt", Pub: key, Type: advTypeRepeater}}
	prefix := [6]byte{2, 2, 2, 2, 2, 2}
	app.slots[1].target = &target{kind: contactKind, name: "rpt", prefix: prefix}
	app.slots[1].mode = modeRequest
	app.cur = 1

	app.input = []rune("p a")
	app.curPos = len(app.input)
	app.submit()
	if c := <-cmds; c[0] != companion.CmdGetAdvertPath || string(c[2:34]) != string(key[:]) {
		t.Fatalf("advert command = %x", c)
	}
	if c := <-cmds; c[0] != companion.CmdGetContactByKey {
		t.Fatalf("apply cmd 1 = %x", c)
	}
	upd := <-cmds
	if upd[0] != companion.CmdAddUpdateContact || upd[35] != meshcore.MakePathLen(3, 1) ||
		string(upd[36:39]) != string([]byte{0xfb, 0x7c, 0xb6}) {
		t.Fatalf("apply command = %x", upd)
	}
	runUpdates(t, app)
	if got := app.contacts[0].pathString(); got != "FB7CB6" {
		t.Fatalf("local path = %q, want FB7CB6", got)
	}
	got := app.slots[1].texts()
	if got[0] == "" || !strings.HasSuffix(got[0], " me !path advert") {
		t.Fatalf("echo = %q, want !path advert", got)
	}
	if last := got[len(got)-1]; !strings.HasSuffix(last, " rpt path set from FLOOD to FB7CB6") {
		t.Fatalf("slot = %q", got)
	}
}

// TestPathDiscoveryZeroHopCanonical: a zero-hop discovery reply with a
// nonzero hash-width tag (e.g. 0x80 for 3-byte hops) is written to the
// companion as canonical path length 0.
func TestPathDiscoveryZeroHopCanonical(t *testing.T) {
	host, dev := net.Pipe()
	t.Cleanup(func() { host.Close(); dev.Close() })
	link := NewLink(host)
	go link.Run()
	cmds := fakeSentCompanion(t, dev)
	app := testApp()
	app.link = link
	app.self = "me"
	key := pub(9)
	app.contacts = []contact{{Name: "rpt", Pub: key, Type: advTypeRepeater}}
	prefix := [6]byte{9, 9, 9, 9, 9, 9}
	app.slots[1].target = &target{kind: contactKind, name: "rpt", prefix: prefix}
	app.slots[1].mode = modeRequest
	app.cur = 1

	app.input = []rune("p")
	app.curPos = len(app.input)
	app.submit()
	<-cmds
	runUpdates(t, app)
	app.handlePush(companion.Response{
		Code: companion.PushPathDiscoveryResponse,
		Data: companion.PushPathDiscoveryResp{
			PubKeyPrefix: prefix,
			OutPathLen:   meshcore.MakePathLen(3, 0),
			InPathLen:    meshcore.MakePathLen(3, 1),
			InPath:       []byte{0xfb, 0x7c, 0xb6},
		},
	})
	<-cmds // GetContactByKey
	upd := <-cmds
	if upd[0] != companion.CmdAddUpdateContact || upd[35] != 0 {
		t.Fatalf("apply command = %x (path len byte %d), want canonical 0", upd, upd[35])
	}
	runUpdates(t, app)
	if got := app.contacts[0].OutPathLen; got != 0 {
		t.Fatalf("local OutPathLen = %d, want 0", got)
	}
	if got := app.promptInfo(app.slots[1]); got != "0HOP" {
		t.Fatalf("prompt path = %q, want 0HOP", got)
	}
	got := strings.Join(app.slots[1].texts(), "|")
	for _, want := range []string{"received via 0HOP", "replied via FB7CB6", "path set from FLOOD to 0HOP"} {
		if !strings.Contains(got, want) {
			t.Errorf("slot = %q, want %q", got, want)
		}
	}
}

// TestRemainingRequestVerbsSend: x, a, n, r, o, c, m send the right companion
// commands and payload layouts; logout shows its direct OK reply.
func TestRemainingRequestVerbsSend(t *testing.T) {
	host, dev := net.Pipe()
	t.Cleanup(func() { host.Close(); dev.Close() })
	link := NewLink(host)
	go link.Run()
	cmds := fakeSentCompanion(t, dev)
	app := testApp()
	app.link = link
	app.self = "me"
	key := pub(9)
	app.contacts = []contact{{Name: "rpt", Pub: key, Type: advTypeRepeater,
		OutPathKnown: true, OutPathLen: meshcore.MakePathLen(2, 2),
		OutPath: []byte{0xaa, 0xbb, 0xcc, 0xdd}}}
	app.slots[1].target = &target{kind: contactKind, name: "rpt", prefix: [6]byte{9, 9, 9, 9, 9, 9}}
	app.slots[1].mode = modeRequest
	app.cur = 1

	run := func(letter string) []byte {
		t.Helper()
		app.input = []rune(letter)
		app.curPos = 1
		app.submit()
		select {
		case cmd := <-cmds:
			return cmd
		case <-time.After(2 * time.Second):
			t.Fatalf("%s: no command", letter)
			return nil
		}
	}

	c := run("x")
	if c[0] != companion.CmdLogout || string(c[1:]) != string(key[:]) {
		t.Fatalf("logout command = %x", c)
	}
	runUpdates(t, app)
	if got := app.slots[1].texts(); !strings.HasSuffix(got[len(got)-1], " rpt logout OK") {
		t.Fatalf("logout result = %q", got)
	}

	c = run("a")
	if c[0] != companion.CmdSendBinaryReq || string(c[1:33]) != string(key[:]) ||
		len(c) != 33+9 || c[33] != 0x05 {
		t.Fatalf("acl command = %x", c)
	}
	runUpdates(t, app)

	c = run("n")
	if c[0] != companion.CmdSendBinaryReq || len(c) != 33+11 || c[33] != 0x06 ||
		c[34] != 0 || c[35] != 255 || c[36] != 0 || c[37] != 0 {
		t.Fatalf("neighbours command = %x", c)
	}
	runUpdates(t, app)
	c = run("n 10")
	if c[0] != companion.CmdSendBinaryReq || len(c) != 33+11 || c[33] != 0x06 ||
		c[36] != 10 || c[37] != 0 {
		t.Fatalf("neighbours offset command = %x", c)
	}
	runUpdates(t, app)
	c = run("n 300")
	if c[0] != companion.CmdSendBinaryReq || len(c) != 33+11 ||
		c[36] != 0x2c || c[37] != 0x01 {
		t.Fatalf("neighbours high offset command = %x", c)
	}
	runUpdates(t, app)
	app.input = []rune("n 65536")
	app.curPos = len(app.input)
	app.submit()
	select {
	case c := <-cmds:
		t.Fatalf("invalid neighbours offset sent command = %x", c)
	case <-time.After(50 * time.Millisecond):
	}
	if got := strings.Join(app.slots[0].texts(), "|"); !strings.Contains(got, "neighbours: bad offset") {
		t.Fatalf("control = %q, want bad offset warning", got)
	}

	c = run("m 60 10")
	if c[0] != companion.CmdSendBinaryReq || len(c) != 33+11 || c[33] != 0x04 ||
		binary.LittleEndian.Uint32(c[34:38]) != 60 || binary.LittleEndian.Uint32(c[38:42]) != 10 {
		t.Fatalf("mma command = %x", c)
	}
	runUpdates(t, app)

	for letter, typ := range map[string]byte{"r": 0x01, "o": 0x02, "c": 0x03} {
		c = run(letter)
		if c[0] != companion.CmdSendAnonReq || string(c[1:33]) != string(key[:]) ||
			len(c) != 33+6 || c[33] != typ || c[34] != meshcore.MakePathLen(2, 2) ||
			string(c[35:39]) != string([]byte{0xcc, 0xdd, 0xaa, 0xbb}) {
			t.Fatalf("%s command = %x", letter, c)
		}
		runUpdates(t, app)
	}
}

// TestBinaryAndDiscoveryReplies: binary/anon pushes are parsed into readable
// lines (ACL roles, neighbours, regions, owner, clock, mma), path discovery
// renders formatted paths, malformed payloads fall back to hex and early replies
// are buffered.
func TestBinaryAndDiscoveryReplies(t *testing.T) {
	app := testApp()
	app.contacts = []contact{
		{Name: "rpt", Pub: pub(9), Type: advTypeRepeater},
		{Name: "alice", Pub: pub(0xaa), Type: advTypeChat},
	}
	app.slots[1].target = &target{kind: contactKind, name: "rpt", prefix: [6]byte{9, 9, 9, 9, 9, 9}}
	app.cur = 1
	prefix := [6]byte{9, 9, 9, 9, 9, 9}
	app.pendingReqs = map[uint32]pendingRequest{
		1: {prefix: prefix, label: "acl"},
		2: {prefix: prefix, label: "neighbours"},
		3: {prefix: prefix, label: "regions"},
		4: {prefix: prefix, label: "owner"},
		5: {prefix: prefix, label: "clock"},
		6: {prefix: prefix, label: "mma"},
		7: {prefix: prefix, label: "acl"}, // malformed fallback
		8: {prefix: prefix, label: "neighbours", offset: 10},
	}
	acl := meshcore.BuildAccessListReply([]meshcore.ACLEntry{
		{Prefix: [6]byte{1, 1, 1, 1, 1, 1}, Permissions: meshcore.PermACLAdmin},
		{Prefix: [6]byte{2, 2, 2, 2, 2, 2}, Permissions: meshcore.PermACLReadOnly | meshcore.PermRecvAlertsLo},
	})
	neigh := meshcore.BuildNeighboursReply(meshcore.NeighboursReply{Total: 2, Neighbours: []meshcore.Neighbour{
		{Prefix: []byte{0xbb, 0xbb, 0xbb, 0xbb, 0xbb, 0xbb}, HeardSecsAgo: 5, SNR: 8},
		{Prefix: []byte{0xaa, 0xaa, 0xaa, 0xaa, 0xaa, 0xaa}, HeardSecsAgo: 123, SNR: -20},
	}})
	neighPage := meshcore.BuildNeighboursReply(meshcore.NeighboursReply{Total: 12, Neighbours: []meshcore.Neighbour{
		{Prefix: []byte{0xbb, 0xbb, 0xbb, 0xbb, 0xbb, 0xbb}, HeardSecsAgo: 5, SNR: 8},
	}})
	regions := meshcore.BuildAnonRegionsReply(meshcore.AnonRegionsReply{Clock: 1700, Regions: []string{"*", "tartu"}})
	owner := meshcore.BuildAnonOwnerReply(meshcore.AnonOwnerReply{Clock: 99, Name: "node", Owner: "second\nfirst"})
	clock := meshcore.BuildAnonBasicReply(meshcore.AnonBasicReply{Clock: 123, Features: 0x81})
	mma := meshcore.BuildAvgMinMaxReply(meshcore.AvgMinMaxReply{Clock: 55, Series: []meshcore.AvgMinMax{
		{Channel: 1, Type: meshcore.LPPTemperature, Min: 10, Max: 20, Avg: 15},
	}})
	for tag, data := range map[uint32][]byte{
		1: acl, 2: neigh, 3: regions, 4: owner, 5: clock, 6: mma, 7: {0x01, 0x02, 0x03}, 8: neighPage,
	} {
		app.handlePush(companion.Response{
			Code: companion.PushBinaryResponse,
			Data: companion.PushBinaryResp{Tag: tag, ResponseData: data},
		})
	}
	app.handlePush(companion.Response{
		Code: companion.PushPathDiscoveryResponse,
		Data: companion.PushPathDiscoveryResp{
			PubKeyPrefix: prefix,
			OutPathLen:   meshcore.MakePathLen(2, 2),
			OutPath:      []byte{0xaa, 0xbb, 0xcc, 0xdd},
			InPathLen:    meshcore.MakePathLen(1, 2),
			InPath:       []byte{0x11, 0x22},
		},
	})
	got := strings.Join(app.slots[1].texts(), "|")
	for _, want := range []string{
		" rpt 010101010101 admin",
		" rpt 020202020202 read-only alerts_lo",
		" rpt 0 BBBBBBBBBBBB 2dB",
		" rpt 1 alice -5dB",
		" rpt 10 BBBBBBBBBBBB 2dB",
		" rpt total 2",
		" rpt *", " rpt tartu",
		" rpt second", " rpt first",
		" rpt " + fmtUnix(123),
		" rpt channel1 temperature min=10 max=20 avg=15",
		" rpt 010203", // malformed ACL falls back to hex
		" rpt received via AABB,CCDD", " rpt replied via 11,22",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("slot = %q, want %q", got, want)
		}
	}
	for _, unwanted := range []string{
		" rpt clock 1700", " rpt clock 99", " rpt clock 123", " rpt clock 55",
		" rpt features ", " rpt region ", " rpt name node", " rpt owner ",
	} {
		if strings.Contains(got, unwanted) {
			t.Errorf("slot = %q, must not contain %q", got, unwanted)
		}
	}
	if a, b := strings.Index(got, " rpt second"), strings.Index(got, " rpt first"); a < 0 || b < 0 || a > b {
		t.Errorf("multiline owner values lost order: %q", got)
	}
	if a, b := strings.Index(got, " rpt total 2"), strings.Index(got, " rpt 0 BBBBBBBBBBBB"); a < 0 || b < 0 || a > b {
		t.Errorf("neighbours header must come before rows: %q", got)
	}
	if a, b := strings.Index(got, " rpt 0 BBBBBBBBBBBB"), strings.Index(got, " rpt 1 alice"); a < 0 || b < 0 || a > b {
		t.Errorf("neighbours rows must keep server order: %q", got)
	}
	// An early binary reply (unknown tag) is buffered.
	app.handlePush(companion.Response{
		Code: companion.PushBinaryResponse,
		Data: companion.PushBinaryResp{Tag: 99, ResponseData: []byte{0xde, 0xad}},
	})
	if string(app.earlyReqs[99]) != string([]byte{0xde, 0xad}) {
		t.Fatalf("early reply = %x", app.earlyReqs[99])
	}
}

// TestAnonRequestReplyPath: the ANON_REQ body carries the reversed contact
// out-path (hop order reversed, same hash size); unknown path requests zero-hop
// direct replies.
func TestAnonRequestReplyPath(t *testing.T) {
	c := contact{OutPathKnown: true, OutPathLen: meshcore.MakePathLen(2, 2),
		OutPath: []byte{0xaa, 0xbb, 0xcc, 0xdd}}
	got, err := anonRequestData(c, meshcore.AnonReqTypeOwner)
	if err != nil {
		t.Fatal(err)
	}
	want := append([]byte{meshcore.AnonReqTypeOwner, meshcore.MakePathLen(2, 2)}, 0xcc, 0xdd, 0xaa, 0xbb)
	if string(got) != string(want) {
		t.Fatalf("anon body = %x, want %x", got, want)
	}
	c.OutPathKnown = false
	got, err = anonRequestData(c, meshcore.AnonReqTypeOwner)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string([]byte{meshcore.AnonReqTypeOwner, 0}) {
		t.Fatalf("unknown-path anon body = %x", got)
	}
}

// TestPathCommands: p r / p 0 / p hops write the companion contact path and
// update the local mirror and slot output; bad path strings are refused.
func TestPathCommands(t *testing.T) {
	host, dev := net.Pipe()
	t.Cleanup(func() { host.Close(); dev.Close() })
	link := NewLink(host)
	go link.Run()
	cmds := fakeSentCompanion(t, dev)
	app := testApp()
	app.link = link
	app.self = "me"
	key := pub(9)
	app.contacts = []contact{{Name: "rpt", Pub: key, Type: advTypeRepeater}}
	app.slots[1].target = &target{kind: contactKind, name: "rpt", prefix: [6]byte{9, 9, 9, 9, 9, 9}}
	app.slots[1].mode = modeRequest
	app.cur = 1

	submit := func(text string) {
		app.input = []rune(text)
		app.curPos = len(app.input)
		app.submit()
	}
	next := func() []byte {
		t.Helper()
		select {
		case c := <-cmds:
			return c
		case <-time.After(2 * time.Second):
			t.Fatal("no command")
			return nil
		}
	}

	// Explicit 2-byte hops.
	submit("p aabb,ccdd")
	if c := next(); c[0] != companion.CmdGetContactByKey {
		t.Fatalf("first command = %x, want GetContactByKey", c)
	}
	upd := next()
	if upd[0] != companion.CmdAddUpdateContact || upd[35] != meshcore.MakePathLen(2, 2) ||
		string(upd[36:40]) != string([]byte{0xaa, 0xbb, 0xcc, 0xdd}) {
		t.Fatalf("setpath command = %x", upd)
	}
	runUpdates(t, app)
	if got := app.contacts[0].pathString(); got != "AABB,CCDD" {
		t.Fatalf("local path = %q", got)
	}
	if got := app.slots[1].texts(); !strings.HasSuffix(got[len(got)-1], " rpt path set from FLOOD to AABB,CCDD") {
		t.Fatalf("slot = %q", got)
	}

	// Zero-hop.
	submit("p 0")
	if got := app.slots[1].texts(); !strings.HasSuffix(got[len(got)-1], " me !path 0hop") {
		t.Fatalf("zero-hop echo = %q", got)
	}
	next()
	upd = next()
	if upd[0] != companion.CmdAddUpdateContact || upd[35] != 0 || upd[36] != 0 {
		t.Fatalf("zerohop command = %x", upd)
	}
	runUpdates(t, app)
	if got := app.contacts[0].pathString(); got != "0HOP" {
		t.Fatalf("local path = %q", got)
	}
	if got := app.slots[1].texts(); !strings.HasSuffix(got[len(got)-1], " rpt path set from AABB,CCDD to 0HOP") {
		t.Fatalf("slot = %q", got)
	}

	// Reset to flood.
	submit("p r")
	if got := app.slots[1].texts(); !strings.HasSuffix(got[len(got)-1], " me !path reset") {
		t.Fatalf("reset echo = %q", got)
	}
	c := next()
	if c[0] != companion.CmdResetPath {
		t.Fatalf("reset command = %x", c)
	}
	runUpdates(t, app)
	if got := app.contacts[0].pathString(); got != "FLOOD" {
		t.Fatalf("local path = %q", got)
	}
	if got := app.slots[1].texts(); !strings.HasSuffix(got[len(got)-1], " rpt path set from 0HOP to FLOOD") {
		t.Fatalf("slot = %q", got)
	}

	// Invalid path: warning, no command.
	submit("p wxyz")
	select {
	case c := <-cmds:
		t.Fatalf("invalid path sent command %x", c)
	case <-time.After(50 * time.Millisecond):
	}
	if got := strings.Join(app.slots[0].texts(), "|"); !strings.Contains(got, "path: bad hex hop") {
		t.Fatalf("control = %q, want bad hex warning", got)
	}
}

// TestPathDiscoverAliasesRemoved: p d and p discover are treated as path
// values, not discovery aliases.
func TestPathDiscoverAliasesRemoved(t *testing.T) {
	app := testApp()
	app.self = "me"
	app.contacts = []contact{{Name: "rpt", Pub: pub(9), Type: advTypeRepeater}}
	app.slots[1].target = &target{kind: contactKind, name: "rpt", prefix: [6]byte{9, 9, 9, 9, 9, 9}}
	app.slots[1].mode = modeRequest
	app.cur = 1
	for _, arg := range []string{"p d", "p discover"} {
		app.slots[0].lines = nil
		app.input = []rune(arg)
		app.curPos = len(app.input)
		app.submit()
		if got := strings.Join(app.slots[0].texts(), "|"); !strings.Contains(got, "WARN ui path:") {
			t.Fatalf("%q did not fail as an invalid path: %q", arg, got)
		}
	}
	if len(app.pendingReplies) != 0 {
		t.Fatalf("removed aliases started discovery: %v", app.pendingReplies)
	}
}

// TestPathDiscoveryApplies: bare p runs discovery and applies the received-via
// (out) path to the contact, displaying received/replied lines.
func TestPathDiscoveryApplies(t *testing.T) {
	host, dev := net.Pipe()
	t.Cleanup(func() { host.Close(); dev.Close() })
	link := NewLink(host)
	go link.Run()
	cmds := fakeSentCompanion(t, dev)
	app := testApp()
	app.link = link
	app.self = "me"
	key := pub(9)
	app.contacts = []contact{{Name: "rpt", Pub: key, Type: advTypeRepeater}}
	prefix := [6]byte{9, 9, 9, 9, 9, 9}
	app.slots[1].target = &target{kind: contactKind, name: "rpt", prefix: prefix}
	app.slots[1].mode = modeRequest
	app.cur = 1

	app.input = []rune("p")
	app.curPos = len(app.input)
	app.submit()
	select {
	case c := <-cmds:
		if c[0] != companion.CmdSendPathDiscoveryReq {
			t.Fatalf("command = %x, want discovery", c)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no discovery command")
	}
	runUpdates(t, app) // drain the "path discovery sent" debug post
	app.handlePush(companion.Response{
		Code: companion.PushPathDiscoveryResponse,
		Data: companion.PushPathDiscoveryResp{
			PubKeyPrefix: prefix,
			OutPathLen:   meshcore.MakePathLen(2, 2),
			OutPath:      []byte{0xaa, 0xbb, 0xcc, 0xdd},
			InPathLen:    meshcore.MakePathLen(1, 1),
			InPath:       []byte{0xee},
		},
	})
	// Applying the discovered path does GetContactByKey + AddUpdateContact.
	select {
	case c := <-cmds:
		if c[0] != companion.CmdGetContactByKey {
			t.Fatalf("apply cmd 1 = %x", c)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no GetContactByKey for discovery apply")
	}
	upd := <-cmds
	if upd[0] != companion.CmdAddUpdateContact || upd[35] != meshcore.MakePathLen(2, 2) ||
		string(upd[36:40]) != string([]byte{0xaa, 0xbb, 0xcc, 0xdd}) {
		t.Fatalf("apply command = %x", upd)
	}
	runUpdates(t, app)
	if got := app.contacts[0].pathString(); got != "AABB,CCDD" {
		t.Fatalf("local path = %q", got)
	}
	got := strings.Join(app.slots[1].texts(), "|")
	if !strings.Contains(got, " me !path|") {
		t.Errorf("discover echo = %q", got)
	}
	for _, want := range []string{"received via AABB,CCDD", "replied via EE", "path set from FLOOD to AABB,CCDD"} {
		if !strings.Contains(got, want) {
			t.Errorf("slot = %q, want %q", got, want)
		}
	}
}

func TestFormatBinaryReplyTruncatedACL(t *testing.T) {
	app := testApp()
	data := append(meshcore.BuildAccessListReply([]meshcore.ACLEntry{
		{Prefix: [6]byte{1, 1, 1, 1, 1, 1}, Permissions: meshcore.PermACLAdmin},
	}), 0x01)
	got := app.formatBinaryReply("acl", data, 0)
	want := strings.ToUpper(hex.EncodeToString(data))
	if len(got) != 1 || got[0] != want {
		t.Fatalf("truncated ACL reply = %q, want raw hex %q", got, want)
	}
}

func TestQueueRFSubmissionOrder(t *testing.T) {
	app := testApp()
	order := make(chan int, 2)
	gate := make(chan struct{})
	app.queueRF(func() {
		order <- 1
		<-gate
	})
	app.queueRF(func() { order <- 2 })
	select {
	case got := <-order:
		if got != 1 {
			t.Fatalf("first operation = %d, want 1", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("first operation did not start")
	}
	close(gate)
	select {
	case got := <-order:
		if got != 2 {
			t.Fatalf("second operation = %d, want 2", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("second operation did not run after first completed")
	}
}

func TestBinaryReplyRoutesByFullContact(t *testing.T) {
	app := testApp()
	pubA := pub(1)
	pubB := pub(1)
	pubB[31] = 2
	a := contact{Name: "a", Pub: pubA, Type: advTypeRepeater}
	b := contact{Name: "b", Pub: pubB, Type: advTypeRepeater}
	app.contacts = []contact{a, b}
	app.pendingReqs = map[uint32]pendingRequest{
		1: {prefix: a.prefix6(), contact: b, label: "acl"},
	}
	app.binaryResponse(companion.PushBinaryResp{Tag: 1, ResponseData: []byte{1, 2, 3}})
	if got := app.sourceForContact(b).texts(); len(got) != 1 || !strings.HasSuffix(got[0], " b 010203") {
		t.Fatalf("b source = %q, want routed reply", got)
	}
	if got := app.findSource(contactSourceKey(pubA)); got != nil && len(got.lines) != 0 {
		t.Fatalf("a source got reply: %q", got.texts())
	}
}

func TestEarlyReqsBoundedAndIgnoresConsumed(t *testing.T) {
	app := testApp()
	prefix := [6]byte{9, 9, 9, 9, 9, 9}
	app.pendingReqs = map[uint32]pendingRequest{1: {prefix: prefix, label: "acl"}}
	app.binaryResponse(companion.PushBinaryResp{Tag: 1})
	// A duplicate reply for an already matched tag is not buffered as early.
	app.binaryResponse(companion.PushBinaryResp{Tag: 1, ResponseData: []byte{1}})
	if _, ok := app.earlyReqs[1]; ok {
		t.Fatal("duplicate reply for consumed tag was buffered")
	}

	for tag := uint32(100); tag < 100+maxEarlyReqs+5; tag++ {
		app.binaryResponse(companion.PushBinaryResp{Tag: tag, ResponseData: []byte{byte(tag)}})
	}
	if len(app.earlyReqs) > maxEarlyReqs {
		t.Fatalf("earlyReqs = %d, want <= %d", len(app.earlyReqs), maxEarlyReqs)
	}
	lastTag := uint32(100 + maxEarlyReqs + 4)
	if _, ok := app.earlyReqs[lastTag]; !ok {
		t.Fatalf("new early tag %d was not kept", lastTag)
	}
	if _, ok := app.takeEarlyReq(lastTag); !ok {
		t.Fatalf("takeEarlyReq(%d) failed", lastTag)
	}
	app.binaryResponse(companion.PushBinaryResp{Tag: lastTag, ResponseData: []byte{9}})
	if _, ok := app.earlyReqs[lastTag]; ok {
		t.Fatal("duplicate reply after takeEarlyReq was buffered")
	}
}

func TestMultiplePendingRepliesMarked(t *testing.T) {
	app := testApp()
	prefix := [6]byte{9, 9, 9, 9, 9, 9}
	l1 := &line{msg: &message{}}
	l2 := &line{msg: &message{}}
	app.awaitReply(prefix, replyDiscovery, l1)
	app.awaitReply(prefix, replyDiscovery, l2)
	app.replyReceived(prefix, replyDiscovery)
	if !l1.msg.Reply || !l2.msg.Reply {
		t.Fatalf("both queued echoes should be replied: %+v %+v", l1.msg, l2.msg)
	}
}

func TestPendingRepliesCapped(t *testing.T) {
	app := testApp()
	prefix := [6]byte{9, 9, 9, 9, 9, 9}
	var first, last *line
	for i := 0; i < 40; i++ {
		l := &line{msg: &message{Confirm: []string{confirmReply}}}
		if i == 0 {
			first = l
		}
		last = l
		app.awaitReply(prefix, replyStatus, l)
	}
	if first.msg.Confirm != nil {
		t.Fatalf("evicted oldest waiter still has Confirm=%v, want cleared", first.msg.Confirm)
	}
	lines := app.pendingReplies[pendingReplyKey{prefix: prefix, kind: replyStatus}]
	if len(lines) != maxPendingRepliesPerKey || lines[len(lines)-1] != last {
		t.Fatalf("pending replies = %d, last ok=%v, want cap %d with newest kept",
			len(lines), len(lines) > 0 && lines[len(lines)-1] == last, maxPendingRepliesPerKey)
	}
}
