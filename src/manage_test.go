package main

import (
	"bytes"
	"encoding/hex"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/OwlShack/meshcore-go"
	"github.com/OwlShack/meshcore-go/companion"
)

func pubHex(v byte) string {
	p := pub(v)
	return strings.ToUpper(hex.EncodeToString(p[:]))
}

// manageLink returns a fake companion that records each command frame and
// replies with the frames returned by respond, in order.
func manageLink(t *testing.T, respond func(cmd []byte) [][]byte) (*Link, <-chan []byte) {
	t.Helper()
	host, dev := net.Pipe()
	link := NewLink(host)
	go link.Run()
	cmds := make(chan []byte, 32)
	go func() {
		parser := companion.NewFrameParser()
		buf := make([]byte, 2048)
		for {
			n, err := dev.Read(buf)
			if err != nil {
				return
			}
			for _, f := range parser.Feed(buf[:n]) {
				payload := append([]byte(nil), f.Data...)
				cmds <- payload
				for _, reply := range respond(payload) {
					_, _ = dev.Write(mustFrame(companion.FrameTypeIncoming, reply))
				}
			}
		}
	}()
	t.Cleanup(func() {
		_ = link.Close()
		_ = dev.Close()
	})
	return link, cmds
}

func nextManageCommand(t *testing.T, cmds <-chan []byte) []byte {
	t.Helper()
	select {
	case cmd := <-cmds:
		return cmd
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for command")
		return nil
	}
}

func TestHelpCommand(t *testing.T) {
	app := testApp()
	app.command("h")
	want := strings.Join([]string{
		"> h",
		"a0                   send 0hop advert",
		"af                   send flood advert",
		"nc [key] <[#]name>   create channel",
		"nu <key> <name>      create user",
		"nr <key> <name>      create repeater",
		"nm <key> <name>      create room",
		"ns <key> <name>      create sensor",
		"l  [query]           list channels and contacts",
		"lc [query]           list channels",
		"lu [query]           list users",
		"lr [query]           list repeaters",
		"lm [query]           list rooms",
		"ls [query]           list sensors",
		"lf [query]           list favorites",
		"o  <query>           open channel or contact",
		"oc <query>           open channel",
		"ou <query>           open user",
		"or <query>           open repeater",
		"om <query>           open room",
		"os <query>           open sensor",
		"of <query>           open favorite",
		"r  <query>           remove channel or contact",
		"rc <query>           remove channel",
		"ru <query>           remove user",
		"rr <query>           remove repeater",
		"rm <query>           remove room",
		"rs <query>           remove sensor",
		"ff <query>           toggle contact as favorite",
		"t  <path>            trace path (trailing comma adds return hops)",
	}, "\n")
	if got := strings.Join(app.slots[0].texts(), "\n"); got != want {
		t.Fatalf("help =\n%s\nwant:\n%s", got, want)
	}
}

func TestAdvertCommands(t *testing.T) {
	link, cmds := manageLink(t, func(cmd []byte) [][]byte {
		return [][]byte{{companion.RespOk}}
	})
	app := testApp()
	app.link = link

	app.command("a0")
	if cmd := nextManageCommand(t, cmds); !bytes.Equal(cmd, []byte{companion.CmdSendSelfAdvert, 0}) {
		t.Fatalf("a0 command = %x", cmd)
	}
	runUpdates(t, app)
	if got := app.slots[0].texts(); got[len(got)-1] != "INFO mesh sent 0hop advert" {
		t.Fatalf("a0 log = %q", got)
	}
	app.command("af")
	if cmd := nextManageCommand(t, cmds); !bytes.Equal(cmd, []byte{companion.CmdSendSelfAdvert, 1}) {
		t.Fatalf("af command = %x", cmd)
	}
	runUpdates(t, app)
	if got := app.slots[0].texts(); got[len(got)-1] != "INFO mesh sent flood advert" {
		t.Fatalf("af log = %q", got)
	}
}

func TestNewChannelCommands(t *testing.T) {
	link, cmds := manageLink(t, func(cmd []byte) [][]byte {
		if len(cmd) == 0 {
			return nil
		}
		switch cmd[0] {
		case companion.CmdGetChannel:
			if cmd[1] == 0 {
				return [][]byte{companion.ChannelInfoResponse{
					ChannelIdx: 0, Name: "Public", Secret: [16]byte{9},
				}.ToBytes()}
			}
			return [][]byte{companion.ChannelInfoResponse{ChannelIdx: cmd[1]}.ToBytes()}
		case companion.CmdSetChannel:
			return [][]byte{{companion.RespOk}}
		}
		return nil
	})
	app := testApp()
	app.link = link
	app.maxChannels = 2

	app.command("nc #test")
	// probe 0 (occupied), probe 1 (free), then set
	var got []byte
	for i, want := range []byte{companion.CmdGetChannel, companion.CmdGetChannel, companion.CmdSetChannel} {
		cmd := nextManageCommand(t, cmds)
		if cmd[0] != want {
			t.Fatalf("command %d = 0x%02x, want 0x%02x", i, cmd[0], want)
		}
		if want == companion.CmdGetChannel && cmd[1] != byte(i) {
			t.Fatalf("probe %d index = %d", i, cmd[1])
		}
		if want == companion.CmdSetChannel {
			if cmd[1] != 1 {
				t.Fatalf("set channel index = %d, want 1", cmd[1])
			}
			got = cmd
		}
	}
	wantPSK := meshcore.DeriveHashtagPSK("#test")
	if name := strings.TrimRight(string(got[2:34]), "\x00"); name != "#test" {
		t.Fatalf("channel name = %q", name)
	}
	if !bytes.Equal(got[34:50], wantPSK[:]) {
		t.Fatalf("channel secret = %x, want %x", got[34:50], wantPSK)
	}
	runUpdates(t, app)
	if len(app.channels) != 1 || app.channels[0].Idx != 1 || app.channels[0].Name != "#test" {
		t.Fatalf("local channels = %+v", app.channels)
	}
	wantLog := "INFO mesh new channel " + strings.ToUpper(hex.EncodeToString(wantPSK[:])) + " #test"
	if got := app.slots[0].texts(); got[len(got)-1] != wantLog {
		t.Fatalf("new channel log = %q, want %q", got[len(got)-1], wantLog)
	}

	// Explicit hex PSK on a different test app with slot 0 free.
	link2, cmds2 := manageLink(t, func(cmd []byte) [][]byte {
		if len(cmd) == 0 {
			return nil
		}
		switch cmd[0] {
		case companion.CmdGetChannel:
			return [][]byte{companion.ChannelInfoResponse{ChannelIdx: cmd[1]}.ToBytes()}
		case companion.CmdSetChannel:
			return [][]byte{{companion.RespOk}}
		}
		return nil
	})
	app2 := testApp()
	app2.link = link2
	app2.maxChannels = 1
	psk := strings.Repeat("ab", 16)
	app2.command("nc " + psk + " private name")
	cmd := nextManageCommand(t, cmds2)
	if cmd[0] != companion.CmdGetChannel {
		t.Fatalf("first command = 0x%02x", cmd[0])
	}
	cmd = nextManageCommand(t, cmds2)
	if cmd[0] != companion.CmdSetChannel || cmd[1] != 0 ||
		strings.TrimRight(string(cmd[2:34]), "\x00") != "private name" ||
		!bytes.Equal(cmd[34:50], bytes.Repeat([]byte{0xab}, 16)) {
		t.Fatalf("set channel payload = %x", cmd)
	}
	runUpdates(t, app2)
	if len(app2.channels) != 1 || app2.channels[0].Name != "private name" {
		t.Fatalf("local channels = %+v", app2.channels)
	}
}

func TestNewChannelUnknownCapacityProbesUntilEmpty(t *testing.T) {
	link, cmds := manageLink(t, func(cmd []byte) [][]byte {
		switch cmd[0] {
		case companion.CmdGetChannel:
			idx := cmd[1]
			switch {
			case idx < 9:
				return [][]byte{companion.ChannelInfoResponse{
					ChannelIdx: idx, Name: "occupied", Secret: [16]byte{idx + 1},
				}.ToBytes()}
			case idx == 9:
				return [][]byte{companion.ChannelInfoResponse{ChannelIdx: idx}.ToBytes()}
			default:
				return [][]byte{{companion.RespErr, companion.ErrCodeNotFound}}
			}
		case companion.CmdSetChannel:
			return [][]byte{{companion.RespOk}}
		}
		return nil
	})
	app := testApp()
	app.link = link
	app.command("nc #test")
	for i := byte(0); i < 10; i++ {
		cmd := nextManageCommand(t, cmds)
		if cmd[0] != companion.CmdGetChannel || cmd[1] != i {
			t.Fatalf("probe %d = %x, want GetChannel", i, cmd)
		}
	}
	cmd := nextManageCommand(t, cmds)
	if cmd[0] != companion.CmdSetChannel || cmd[1] != 9 {
		t.Fatalf("set command = %x, want SetChannel 9", cmd)
	}
	runUpdates(t, app)
	if len(app.channels) != 1 || app.channels[0].Idx != 9 || app.channels[0].Name != "#test" {
		t.Fatalf("local channels = %+v", app.channels)
	}
}

func TestNewChannelNotFoundIsFullNotFree(t *testing.T) {
	link, cmds := manageLink(t, func(cmd []byte) [][]byte {
		switch cmd[0] {
		case companion.CmdGetChannel:
			if cmd[1] == 0 {
				return [][]byte{companion.ChannelInfoResponse{
					ChannelIdx: 0, Name: "Public", Secret: [16]byte{9},
				}.ToBytes()}
			}
			return [][]byte{{companion.RespErr, companion.ErrCodeNotFound}}
		case companion.CmdSetChannel:
			return [][]byte{{companion.RespOk}}
		}
		return nil
	})
	app := testApp()
	app.link = link
	app.command("nc #test")
	for i := byte(0); i < 2; i++ {
		cmd := nextManageCommand(t, cmds)
		if cmd[0] != companion.CmdGetChannel || cmd[1] != i {
			t.Fatalf("probe %d = %x, want GetChannel", i, cmd)
		}
	}
	select {
	case cmd := <-cmds:
		t.Fatalf("NotFound slot was written: %x", cmd)
	case <-time.After(100 * time.Millisecond):
	}
	runUpdates(t, app)
	got := strings.Join(app.slots[0].texts(), "\n")
	if !strings.Contains(got, "no free channel slot") {
		t.Fatalf("control log = %q, want no free channel slot", got)
	}
}

func TestNewContactCommands(t *testing.T) {
	link, cmds := manageLink(t, func(cmd []byte) [][]byte {
		return [][]byte{{companion.RespOk}}
	})
	app := testApp()
	app.link = link
	key := pub(7)
	keyHex := pubHex(7)
	app.command("nr " + keyHex + " my repeater")
	cmd := nextManageCommand(t, cmds)
	if cmd[0] != companion.CmdAddUpdateContact || !bytes.Equal(cmd[1:33], key[:]) ||
		cmd[33] != advTypeRepeater || cmd[34] != 0 || cmd[35] != outPathUnknown {
		t.Fatalf("add contact payload = %x", cmd)
	}
	if name := strings.TrimRight(string(cmd[100:132]), "\x00"); name != "my repeater" {
		t.Fatalf("contact name = %q", name)
	}
	runUpdates(t, app)
	if len(app.contacts) != 1 || app.contacts[0].Name != "my repeater" ||
		app.contacts[0].Type != advTypeRepeater || app.contacts[0].OutPathKnown {
		t.Fatalf("local contacts = %+v", app.contacts)
	}
	wantLog := "INFO mesh new repeater " + keyHex + " my repeater"
	if got := app.slots[0].texts(); got[len(got)-1] != wantLog {
		t.Fatalf("new contact log = %q, want %q", got[len(got)-1], wantLog)
	}
	// Duplicate keys are rejected locally without another request.
	app.command("nr " + keyHex + " again")
	select {
	case cmd := <-cmds:
		t.Fatalf("duplicate add sent command %x", cmd)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestRemoveCommands(t *testing.T) {
	link, cmds := manageLink(t, func(cmd []byte) [][]byte {
		return [][]byte{{companion.RespOk}}
	})
	app := testApp()
	app.link = link
	key := pub(5)
	app.contacts = []contact{{
		Name: "alice", Pub: key, Type: advTypeChat,
		OutPathLen: outPathUnknown,
	}}
	app.command("r " + strings.ToUpper(hex.EncodeToString(key[:6])))
	wantLog := "INFO mesh removed user " + strings.ToUpper(hex.EncodeToString(key[:])) + " alice"
	if got := app.slots[0].texts(); len(got) < 2 || got[1] != wantLog {
		t.Fatalf("delete log = %q, want %q", got, wantLog)
	}
	cmd := nextManageCommand(t, cmds)
	if cmd[0] != companion.CmdRemoveContact || !bytes.Equal(cmd[1:33], key[:]) {
		t.Fatalf("remove payload = %x", cmd)
	}
	runUpdates(t, app)
	if len(app.contacts) != 0 {
		t.Fatalf("contacts after delete = %+v", app.contacts)
	}

	// Ambiguous query prints matches and sends nothing.
	app.contacts = []contact{
		{Name: "alpha", Pub: pub(1), Type: advTypeChat},
		{Name: "alpine", Pub: pub(2), Type: advTypeChat},
	}
	app.command("r al")
	select {
	case cmd := <-cmds:
		t.Fatalf("ambiguous delete sent command %x", cmd)
	case <-time.After(100 * time.Millisecond):
	}
	if got := strings.Join(app.slots[0].texts(), "\n"); !strings.Contains(got, "alpha") || !strings.Contains(got, "alpine") {
		t.Fatalf("ambiguous listing = %q", got)
	}

	// Channel deletion uses empty name and zero secret, after logging the PSK.
	ch := chanInfo{Idx: 2, Name: "#test", PSK: bytes.Repeat([]byte{0x12}, 16), Hash: 0x34}
	app.channels = []chanInfo{ch}
	app.command("rc #test")
	wantChLog := "INFO mesh removed channel " + strings.ToUpper(hex.EncodeToString(ch.PSK)) + " #test"
	if got := app.slots[0].texts(); got[len(got)-1] != wantChLog {
		t.Fatalf("channel delete log = %q, want %q", got[len(got)-1], wantChLog)
	}
	cmd = nextManageCommand(t, cmds)
	if cmd[0] != companion.CmdSetChannel || cmd[1] != 2 ||
		!bytes.Equal(cmd[2:34], make([]byte, 32)) || !bytes.Equal(cmd[34:50], make([]byte, 16)) {
		t.Fatalf("delete channel payload = %x", cmd)
	}
	runUpdates(t, app)
	if len(app.channels) != 0 {
		t.Fatalf("channels after delete = %+v", app.channels)
	}
}

func TestManageCommandsStayInOrder(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{}, 1)
	link, cmds := manageLink(t, func(cmd []byte) [][]byte {
		if len(cmd) >= 2 && cmd[0] == companion.CmdSendSelfAdvert && cmd[1] == 0 {
			started <- struct{}{}
			<-release
		}
		return [][]byte{{companion.RespOk}}
	})
	app := testApp()
	app.link = link

	app.command("a0")
	first := nextManageCommand(t, cmds)
	if first[0] != companion.CmdSendSelfAdvert || first[1] != 0 {
		t.Fatalf("first command = %x, want a0 advert", first)
	}
	<-started
	app.command("af")
	select {
	case cmd := <-cmds:
		t.Fatalf("second command ran before first finished: %x", cmd)
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	second := nextManageCommand(t, cmds)
	if second[0] != companion.CmdSendSelfAdvert || second[1] != 1 {
		t.Fatalf("second command = %x, want af advert", second)
	}
	runUpdates(t, app)
}

func TestNewContactRejectsDuplicateWhilePending(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{}, 1)
	link, cmds := manageLink(t, func(cmd []byte) [][]byte {
		if len(cmd) > 0 && cmd[0] == companion.CmdAddUpdateContact {
			started <- struct{}{}
			<-release
		}
		return [][]byte{{companion.RespOk}}
	})
	app := testApp()
	app.link = link
	key := pubHex(7)

	app.command("nr " + key + " first")
	cmd := nextManageCommand(t, cmds)
	if cmd[0] != companion.CmdAddUpdateContact {
		t.Fatalf("first command = %x, want add contact", cmd)
	}
	<-started
	app.command("nr " + key + " second")
	select {
	case cmd := <-cmds:
		t.Fatalf("duplicate add sent command while first pending: %x", cmd)
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	runUpdates(t, app)
	if len(app.contacts) != 1 || app.contacts[0].Name != "first" {
		t.Fatalf("contacts = %+v, want first only", app.contacts)
	}
}

// The MQTT decoder reads a locked snapshot while the UI replaces/removes
// channels; the final state still contains the replaced channel.
func TestChannelListConcurrentUpdate(t *testing.T) {
	app := testApp()
	app.channels = []chanInfo{{Idx: 0, Name: "Public"}}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 100; i++ {
			app.removeChannel(0)
			app.replaceChannel(chanInfo{Idx: 0, Name: "Public"})
		}
	}()
	for i := 0; i < 100; i++ {
		_ = app.channelSnapshot()
	}
	<-done
	got := app.channelSnapshot()
	if len(got) != 1 || got[0].Idx != 0 || got[0].Name != "Public" {
		t.Fatalf("final channels = %+v", got)
	}
}

func TestFavoriteToggle(t *testing.T) {
	key := pub(3)
	current := companion.ContactResponse{
		PublicKey: key, Type: advTypeChat, Flags: companion.ContactFlagTelemBase,
		AdvertName: "bob", OutPathLen: outPathUnknown,
	}
	link, cmds := manageLink(t, func(cmd []byte) [][]byte {
		switch cmd[0] {
		case companion.CmdGetContactByKey:
			return [][]byte{current.ToBytes()}
		case companion.CmdAddUpdateContact:
			current.Flags = cmd[34]
			return [][]byte{{companion.RespOk}}
		}
		return nil
	})
	app := testApp()
	app.link = link
	app.contacts = []contact{{
		Name: "bob", Pub: key, Type: advTypeChat, Flags: companion.ContactFlagTelemBase,
		OutPathLen: outPathUnknown,
	}}

	app.command("ff bob")
	if cmd := nextManageCommand(t, cmds); cmd[0] != companion.CmdGetContactByKey ||
		!bytes.Equal(cmd[1:33], key[:]) {
		t.Fatalf("favorite read payload = %x", cmd)
	}
	cmd := nextManageCommand(t, cmds)
	if cmd[0] != companion.CmdAddUpdateContact || cmd[33] != advTypeChat ||
		cmd[34] != companion.ContactFlagTelemBase|contactFlagFavourite ||
		strings.TrimRight(string(cmd[100:132]), "\x00") != "bob" {
		t.Fatalf("favorite update payload = %x", cmd)
	}
	runUpdates(t, app)
	if app.contacts[0].Flags != companion.ContactFlagTelemBase|contactFlagFavourite {
		t.Fatalf("local flags = 0x%02x", app.contacts[0].Flags)
	}
	keyHex := strings.ToUpper(hex.EncodeToString(key[:]))
	if got := app.slots[0].texts(); got[len(got)-1] != "INFO mesh set favorite "+keyHex+" bob" {
		t.Fatalf("set favorite log = %q", got[len(got)-1])
	}

	// Toggle it back off.
	app.command("ff bob")
	nextManageCommand(t, cmds)
	cmd = nextManageCommand(t, cmds)
	if cmd[34] != companion.ContactFlagTelemBase {
		t.Fatalf("favorite clear flags = 0x%02x", cmd[34])
	}
	runUpdates(t, app)
	if app.contacts[0].Flags != companion.ContactFlagTelemBase {
		t.Fatalf("local flags after clear = 0x%02x", app.contacts[0].Flags)
	}
	if got := app.slots[0].texts(); got[len(got)-1] != "INFO mesh unset favorite "+keyHex+" bob" {
		t.Fatalf("unset favorite log = %q", got[len(got)-1])
	}
}
