package main

import (
	"encoding/binary"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/OwlShack/meshcore-go"
	"github.com/OwlShack/meshcore-go/companion"
)

// fakeStartupCompanion answers the Init read sequence: clock set, self info,
// device info, one contact, one channel, a default flood scope and no cached
// messages. rejectClock makes CMD_SET_DEVICE_TIME answer ERR_CODE_ILLEGAL_ARG.
// It returns the epoch values sent via CMD_SET_DEVICE_TIME.
func fakeStartupCompanion(t *testing.T, dev net.Conn, rejectClock bool) chan uint32 {
	t.Helper()
	sets := make(chan uint32, 4)
	go func() {
		parser := companion.NewFrameParser()
		buf := make([]byte, 1024)
		for {
			n, err := dev.Read(buf)
			if err != nil {
				return
			}
			for _, f := range parser.Feed(buf[:n]) {
				if len(f.Data) == 0 {
					continue
				}
				switch f.Data[0] {
				case companion.CmdSetDeviceTime:
					if len(f.Data) >= 5 {
						sets <- binary.LittleEndian.Uint32(f.Data[1:5])
					}
					if rejectClock {
						dev.Write(mustFrame(companion.FrameTypeIncoming,
							[]byte{companion.RespErr, companion.ErrCodeIllegalArg}))
					} else {
						dev.Write(mustFrame(companion.FrameTypeIncoming, companion.OkResponse{}.ToBytes()))
					}
				case companion.CmdAppStart:
					dev.Write(mustFrame(companion.FrameTypeIncoming,
						companion.SelfInfoResponse{Name: "fakedev", PublicKey: pub(9), MaxTxPower: 22}.ToBytes()))
				case companion.CmdDeviceQuery:
					dev.Write(mustFrame(companion.FrameTypeIncoming,
						companion.DeviceInfoResponse{FirmwareVersion: 13, MaxChannels: 2, Model: "Short Board", FirmwareVersionStr: "shortfw"}.ToBytes()))
				case companion.CmdRunCLICommand:
					var reply string
					switch strings.TrimSpace(string(f.Data[1:])) {
					case "board":
						reply = "Test Board 9.9 secure build=companion"
					case "ver":
						reply = "TestFirmware 9.9.9 (Build: 01/01/2026)\n"
					}
					dev.Write(mustFrame(companion.FrameTypeIncoming,
						append([]byte{companion.RespCLIReply}, reply...)))
				case companion.CmdGetContacts:
					dev.Write(mustFrame(companion.FrameTypeIncoming,
						companion.ContactsStartResponse{Count: 1, HasCount: true}.ToBytes()))
					dev.Write(mustFrame(companion.FrameTypeIncoming,
						companion.ContactResponse{PublicKey: pub(2), Type: advTypeChat, AdvertName: "bob",
							OutPathLen: outPathUnknown}.ToBytes()))
					dev.Write(mustFrame(companion.FrameTypeIncoming,
						companion.EndOfContactsResponse{}.ToBytes()))
				case companion.CmdGetChannel:
					idx := f.Data[1]
					resp := companion.ChannelInfoResponse{ChannelIdx: idx}
					if idx == 0 {
						resp.Name = "Public"
						for i := range resp.Secret {
							resp.Secret[i] = 0x10
						}
					}
					dev.Write(mustFrame(companion.FrameTypeIncoming, resp.ToBytes()))
				case companion.CmdGetDefaultFloodScope:
					key := meshcore.DeriveRegionKey("#ee")
					dev.Write(mustFrame(companion.FrameTypeIncoming,
						companion.DefaultFloodScopeResponse{Name: "#ee", Key: key[:]}.ToBytes()))
				case companion.CmdSyncNextMessage:
					dev.Write(mustFrame(companion.FrameTypeIncoming,
						companion.NoMoreMessagesResponse{}.ToBytes()))
				default:
					dev.Write(mustFrame(companion.FrameTypeIncoming, companion.OkResponse{}.ToBytes()))
				}
			}
		}
	}()
	return sets
}

// TestInitStartup covers the device startup sequence (including clock sync)
// and the config open/manual setup through a fake companion.
func TestInitStartup(t *testing.T) {
	host, dev := net.Pipe()
	t.Cleanup(func() { host.Close(); dev.Close() })
	sets := fakeStartupCompanion(t, dev, false)
	link := NewLink(host)
	go link.Run()

	cfg := newScopeConfig()
	cfg.open = []string{"Public"}
	cfg.manual = []string{"bob"}
	cfg.debug = false
	app := NewApp(nil, link, dirs{}, cfg)
	if err := app.Init(); err != nil {
		t.Fatal(err)
	}

	if app.self != "fakedev" {
		t.Errorf("self = %q", app.self)
	}
	if len(app.contacts) != 1 || app.contacts[0].Name != "bob" {
		t.Errorf("contacts = %+v", app.contacts)
	}
	if len(app.channels) != 1 || app.channels[0].Name != "Public" {
		t.Errorf("channels = %+v", app.channels)
	}
	if app.defScope != "#ee" || len(app.defKey) != 16 {
		t.Errorf("default scope = %q/%d", app.defScope, len(app.defKey))
	}
	if !app.manualPrefix([6]byte{2, 2, 2, 2, 2, 2}) {
		t.Error("manual contact bob not resolved")
	}
	s := app.slots[1]
	if s.target == nil || s.target.kind != channelKind || s.target.name != "Public" {
		t.Fatalf("open slot = %+v", s.target)
	}
	if !s.pinned {
		t.Error("config-open slot is not pinned")
	}

	select {
	case got := <-sets:
		now := uint32(time.Now().Unix())
		if got > now || now-got > 5 {
			t.Fatalf("clock set to %d, want near %d", got, now)
		}
	case <-time.After(time.Second):
		t.Fatal("clock behind: no CMD_SET_DEVICE_TIME sent")
	}

	logged := strings.Join(app.slots[0].texts(), "\n")
	for _, want := range []string{
		"INFO mesh board Test Board 9.9 secure build=companion",
		"INFO mesh version TestFirmware 9.9.9 (Build: 01/01/2026)",
		"INFO mesh companion fakedev",
		"clock synced",
		"1 contact",
		"1 channel",
		"INFO scope default #ee",
		"no cached messages",
	} {
		if !strings.Contains(logged, want) {
			t.Errorf("startup log missing %q in:\n%s", want, logged)
		}
	}
	for _, gone := range []string{
		"INFO mesh reading state", "INFO mesh ready", "reading contacts...",
		"reading channels...", "reading cached messages...",
	} {
		if strings.Contains(logged, gone) {
			t.Errorf("startup reading line was not replaced: %q in:\n%s", gone, logged)
		}
	}
	if boards, copies := strings.Index(logged, "INFO mesh board"), strings.Index(logged, "INFO mesh companion"); boards < 0 || copies < 0 || boards > copies {
		t.Errorf("board log must precede companion log:\n%s", logged)
	}
	if version, copies := strings.Index(logged, "INFO mesh version"), strings.Index(logged, "INFO mesh companion"); version < 0 || copies < 0 || version > copies {
		t.Errorf("version log must precede companion log:\n%s", logged)
	}
	if app.debug {
		t.Error("debug enabled without config")
	}
}

// TestNewAppWiring: the config is used directly (no second read) and debug is
// picked up.
func TestNewAppWiring(t *testing.T) {
	cfg := newScopeConfig()
	cfg.debug = true
	cfg.mqtt = "mqtt.example.com"
	app := NewApp(nil, nil, dirs{state: "/tmp/x"}, cfg)
	if !app.debug || app.scopes != cfg {
		t.Fatalf("debug=%v scopes=%p cfg=%p", app.debug, app.scopes, cfg)
	}
	if len(app.slots) != len(slotKeys) || app.slots[0].target == nil || app.slots[0].target.kind != statusKind {
		t.Fatal("slots/control slot not initialised")
	}
}

// TestInitFailsOnLinkLossDuringChannels: a transport failure during the
// channel read must fail startup instead of continuing with a dead link.
func TestInitFailsOnLinkLossDuringChannels(t *testing.T) {
	host, dev := net.Pipe()
	t.Cleanup(func() { host.Close(); dev.Close() })
	link := NewLink(host)
	go link.Run()
	go func() {
		parser := companion.NewFrameParser()
		buf := make([]byte, 1024)
		for {
			n, err := dev.Read(buf)
			if err != nil {
				return
			}
			for _, f := range parser.Feed(buf[:n]) {
				if len(f.Data) == 0 {
					continue
				}
				switch f.Data[0] {
				case companion.CmdAppStart:
					dev.Write(mustFrame(companion.FrameTypeIncoming,
						companion.SelfInfoResponse{Name: "fakedev", PublicKey: pub(9)}.ToBytes()))
				case companion.CmdDeviceQuery:
					dev.Write(mustFrame(companion.FrameTypeIncoming,
						companion.DeviceInfoResponse{FirmwareVersion: 13, MaxChannels: 2}.ToBytes()))
				case companion.CmdRunCLICommand:
					dev.Write(mustFrame(companion.FrameTypeIncoming,
						[]byte{companion.RespErr, companion.ErrCodeUnsupportedCmd}))
				case companion.CmdGetContacts:
					dev.Write(mustFrame(companion.FrameTypeIncoming,
						companion.EndOfContactsResponse{}.ToBytes()))
				case companion.CmdGetChannel:
					_ = dev.Close()
					return
				}
			}
		}
	}()

	app := NewApp(nil, link, dirs{}, newScopeConfig())
	done := make(chan error, 1)
	go func() { done <- app.Init() }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("Init succeeded after link loss during channel read")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Init did not finish after link loss")
	}
}

// TestInitClockNoSyncNeeded: the set command is fired every startup; when the
// firmware refuses with ERR_CODE_ILLEGAL_ARG (already current/ahead), mssi logs
// no sync and no warning.
func TestInitClockNoSyncNeeded(t *testing.T) {
	host, dev := net.Pipe()
	t.Cleanup(func() { host.Close(); dev.Close() })
	sets := fakeStartupCompanion(t, dev, true)
	link := NewLink(host)
	go link.Run()
	app := NewApp(nil, link, dirs{}, newScopeConfig())
	if err := app.Init(); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-sets:
		now := uint32(time.Now().Unix())
		if got > now || now-got > 5 {
			t.Fatalf("clock set fired with %d, want near %d", got, now)
		}
	default:
		t.Fatal("CMD_SET_DEVICE_TIME was not fired")
	}
	logged := strings.Join(app.slots[0].texts(), "\n")
	if strings.Contains(logged, "clock synced") || strings.Contains(logged, "clock sync failed") {
		t.Fatalf("refused clock sync logged as synced/failed: %q", logged)
	}
}

// TestInitRetriesTruncatedContacts: a contacts fetch whose START total exceeds
// the delivered records is retried once; startup proceeds with the complete
// retry rather than a truncated list.
func TestInitRetriesTruncatedContacts(t *testing.T) {
	host, dev := net.Pipe()
	t.Cleanup(func() { host.Close(); dev.Close() })
	contactsReqs := 0
	go func() {
		parser := companion.NewFrameParser()
		buf := make([]byte, 1024)
		for {
			n, err := dev.Read(buf)
			if err != nil {
				return
			}
			for _, f := range parser.Feed(buf[:n]) {
				if len(f.Data) == 0 {
					continue
				}
				switch f.Data[0] {
				case companion.CmdAppStart:
					dev.Write(mustFrame(companion.FrameTypeIncoming,
						companion.SelfInfoResponse{Name: "fakedev", PublicKey: pub(9), MaxTxPower: 22}.ToBytes()))
				case companion.CmdDeviceQuery:
					dev.Write(mustFrame(companion.FrameTypeIncoming,
						companion.DeviceInfoResponse{FirmwareVersion: 13, MaxChannels: 2, Model: "M", FirmwareVersionStr: "fw"}.ToBytes()))
				case companion.CmdRunCLICommand:
					dev.Write(mustFrame(companion.FrameTypeIncoming,
						append([]byte{companion.RespCLIReply}, ""...)))
				case companion.CmdGetContacts:
					contactsReqs++
					if contactsReqs == 1 {
						// Truncated: announces three, delivers one.
						dev.Write(mustFrame(companion.FrameTypeIncoming,
							companion.ContactsStartResponse{Count: 3, HasCount: true}.ToBytes()))
						dev.Write(mustFrame(companion.FrameTypeIncoming,
							companion.ContactResponse{PublicKey: pub(2), Type: advTypeChat, AdvertName: "bob",
								OutPathLen: outPathUnknown}.ToBytes()))
						dev.Write(mustFrame(companion.FrameTypeIncoming,
							companion.EndOfContactsResponse{}.ToBytes()))
						continue
					}
					dev.Write(mustFrame(companion.FrameTypeIncoming,
						companion.ContactsStartResponse{Count: 1, HasCount: true}.ToBytes()))
					dev.Write(mustFrame(companion.FrameTypeIncoming,
						companion.ContactResponse{PublicKey: pub(2), Type: advTypeChat, AdvertName: "bob",
							OutPathLen: outPathUnknown}.ToBytes()))
					dev.Write(mustFrame(companion.FrameTypeIncoming,
						companion.EndOfContactsResponse{}.ToBytes()))
				case companion.CmdGetChannel:
					dev.Write(mustFrame(companion.FrameTypeIncoming,
						companion.ChannelInfoResponse{ChannelIdx: f.Data[1]}.ToBytes()))
				case companion.CmdGetDefaultFloodScope:
					key := meshcore.DeriveRegionKey("#ee")
					dev.Write(mustFrame(companion.FrameTypeIncoming,
						companion.DefaultFloodScopeResponse{Name: "#ee", Key: key[:]}.ToBytes()))
				case companion.CmdSyncNextMessage:
					dev.Write(mustFrame(companion.FrameTypeIncoming,
						companion.NoMoreMessagesResponse{}.ToBytes()))
				default:
					dev.Write(mustFrame(companion.FrameTypeIncoming, companion.OkResponse{}.ToBytes()))
				}
			}
		}
	}()

	link := NewLink(host)
	go link.Run()
	app := NewApp(nil, link, dirs{}, newScopeConfig())
	if err := app.Init(); err != nil {
		t.Fatalf("Init failed after truncated contacts retry: %v", err)
	}
	if len(app.contacts) != 1 || app.contacts[0].Name != "bob" {
		t.Fatalf("contacts = %+v, want just bob", app.contacts)
	}
	if contactsReqs != 2 {
		t.Fatalf("GetContacts requests = %d, want 2", contactsReqs)
	}
}
