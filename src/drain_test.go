package main

import (
	"net"
	"strings"
	"testing"

	"github.com/OwlShack/meshcore-go/companion"
)

func channelMsgFrame(ch byte, text string) []byte {
	p := make([]byte, 0, 16+len(text))
	p = append(p, companion.RespChannelMsgRecvV3, 28, 0, 0, ch, 0xFF, 0)
	ts := make([]byte, 4)
	copy(ts, []byte{0, 0, 0, 0})
	p = append(p, ts...)
	p = append(p, text...)
	return mustFrame(companion.FrameTypeIncoming, p)
}

func TestStartupDrain(t *testing.T) {
	host, dev := net.Pipe()
	defer host.Close()
	defer dev.Close()

	link := NewLink(host)
	go link.Run()
	go func() {
		parser := companion.NewFrameParser()
		buf := make([]byte, 512)
		sent := 0
		for {
			n, err := dev.Read(buf)
			if err != nil {
				return
			}
			for _, f := range parser.Feed(buf[:n]) {
				if len(f.Data) == 0 || f.Data[0] != companion.CmdSyncNextMessage {
					continue
				}
				if sent == 0 {
					dev.Write(channelMsgFrame(1, "cached: hello"))
					sent++
				} else {
					dev.Write(mustFrame(companion.FrameTypeIncoming,
						[]byte{companion.RespNoMoreMessages}))
				}
			}
		}
	}()

	app := testApp()
	app.link = link
	app.channels = []chanInfo{{Idx: 1, Name: "mesh"}}
	app.slots[2].target = &target{kind: "channel", name: "mesh", chIdx: 1}

	app.drainSync()

	if got := app.slots[2].texts(); len(got) != 1 {
		t.Fatalf("cached message not loaded: %q", got)
	} else if !strings.HasSuffix(got[0], "cached hello") {
		t.Fatalf("line = %q", got[0])
	}
	if !app.slots[2].activity {
		t.Fatal("cached message should flag activity")
	}
	if l := app.slots[2].lines[0]; l.msg == nil || !l.msg.Queue || l.meta() != "Q" {
		t.Fatalf("cached message meta = %q, want Q", l.meta())
	}
	ctl := strings.Join(app.slots[0].texts(), "|")
	if !strings.Contains(ctl, "INFO mesh 1 cached message") {
		t.Fatalf("control slot = %q, want the drain log line", ctl)
	}
}

// TestRuntimeDrainNotCached: messages pulled during the UI loop (a
// PUSH_CODE_MSG_WAITING drain) are live arrivals and must not be marked Q.
func TestRuntimeDrainNotCached(t *testing.T) {
	host, dev := net.Pipe()
	defer host.Close()
	defer dev.Close()

	link := NewLink(host)
	go link.Run()
	go func() {
		parser := companion.NewFrameParser()
		buf := make([]byte, 512)
		sent := 0
		for {
			n, err := dev.Read(buf)
			if err != nil {
				return
			}
			for _, f := range parser.Feed(buf[:n]) {
				if len(f.Data) == 0 || f.Data[0] != companion.CmdSyncNextMessage {
					continue
				}
				if sent == 0 {
					dev.Write(channelMsgFrame(1, "bob: live"))
					sent++
				} else {
					dev.Write(mustFrame(companion.FrameTypeIncoming,
						[]byte{companion.RespNoMoreMessages}))
				}
			}
		}
	}()

	app := testApp()
	app.link = link
	app.channels = []chanInfo{{Idx: 1, Name: "mesh"}}
	app.slots[2].target = &target{kind: channelKind, name: "mesh", chIdx: 1}

	app.drainAsync()
	runUpdates(t, app)

	if len(app.slots[2].lines) != 1 {
		t.Fatalf("live message not loaded: %q", app.slots[2].texts())
	}
	l := app.slots[2].lines[0]
	if l.msg == nil || l.msg.Queue || l.meta() != "" {
		t.Fatalf("runtime drain meta = %q cache=%v, want no Q", l.meta(), l.msg.Queue)
	}
}

func TestStartupDrainErrorWarns(t *testing.T) {
	host, dev := net.Pipe()
	defer host.Close()
	defer dev.Close()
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
				if len(f.Data) > 0 && f.Data[0] == companion.CmdSyncNextMessage {
					dev.Write(mustFrame(companion.FrameTypeIncoming, []byte{companion.RespErr, 1}))
				}
			}
		}
	}()
	app := testApp()
	app.link = link
	app.drainSync()
	ctl := strings.Join(app.slots[0].texts(), "|")
	if !strings.Contains(ctl, "WARN mesh drain failed after 0 cached messages") {
		t.Fatalf("control = %q, want drain failure warning", ctl)
	}
}

func TestMsgWaitingDuringDrainRequestsRerun(t *testing.T) {
	app := testApp()
	app.draining = true
	app.handlePush(companion.Response{Code: companion.PushMsgWaiting})
	if !app.drainAgain {
		t.Fatal("MSG_WAITING during drain did not set drainAgain")
	}
}
