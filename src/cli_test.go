package main

import (
	"net"
	"testing"
	"time"

	"github.com/OwlShack/meshcore-go/companion"
	"github.com/gdamore/tcell/v2"
)

// fakeCLI answers CMD_RUN_CLI_COMMAND with "ver 1.2.3" and reports every CLI
// command it received.
func fakeCLI(t *testing.T, dev net.Conn) <-chan string {
	t.Helper()
	cmds := make(chan string, 4)
	go func() {
		parser := companion.NewFrameParser()
		buf := make([]byte, 512)
		for {
			n, err := dev.Read(buf)
			if err != nil {
				return
			}
			for _, f := range parser.Feed(buf[:n]) {
				if len(f.Data) == 0 || f.Data[0] != companion.CmdRunCLICommand {
					continue
				}
				cmds <- string(f.Data[1:])
				dev.Write(mustFrame(companion.FrameTypeIncoming,
					append([]byte{companion.RespCLIReply}, "ver 1.2.3"...)))
			}
		}
	}()
	return cmds
}

// TestUnknownCommandStaysLocal: in "> " mode the control slot is strict; an
// unknown command is reported and never reaches the companion.
func TestUnknownCommandStaysLocal(t *testing.T) {
	host, dev := net.Pipe()
	defer host.Close()
	defer dev.Close()
	link := NewLink(host)
	go link.Run()
	cmds := fakeCLI(t, dev)

	app := testApp()
	app.link = link
	app.command("ver")

	select {
	case cmd := <-cmds:
		t.Fatalf("unknown command was sent to the companion: %q", cmd)
	case <-time.After(200 * time.Millisecond):
	}

	got := app.slots[0].texts()
	want := []string{"> ver", "WARN ui unknown command: ver"}
	if len(got) != len(want) {
		t.Fatalf("control lines = %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("control lines = %q, want %q", got, want)
		}
	}
}

// TestKnownCommandStaysLocal: our own commands are not forwarded.
func TestKnownCommandStaysLocal(t *testing.T) {
	host, dev := net.Pipe()
	defer host.Close()
	defer dev.Close()
	link := NewLink(host)
	go link.Run()
	cmds := fakeCLI(t, dev)

	app := testApp()
	app.link = link
	app.command("l")

	select {
	case cmd := <-cmds:
		t.Fatalf("known command was sent to the companion: %q", cmd)
	case <-time.After(200 * time.Millisecond):
	}
	if got := app.slots[0].texts(); len(got) != 1 || got[0] != "> l" {
		t.Fatalf("control lines = %q, want just the echo", got)
	}
}

// CLI passthrough must wait for an in-flight scoped send so it cannot run under
// another channel's temporary flood scope.
func TestRunCLIWaitsForSendLock(t *testing.T) {
	host, dev := net.Pipe()
	defer host.Close()
	defer dev.Close()
	link := NewLink(host)
	go link.Run()
	cmds := fakeCLI(t, dev)
	app := testApp()
	app.link = link

	app.sendMu.Lock()
	app.runCLI("ver")
	select {
	case cmd := <-cmds:
		app.sendMu.Unlock()
		t.Fatalf("CLI ran while send lock held: %q", cmd)
	case <-time.After(50 * time.Millisecond):
	}
	app.sendMu.Unlock()
	select {
	case cmd := <-cmds:
		if cmd != "ver" {
			t.Fatalf("CLI command = %q, want ver", cmd)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("CLI command did not run after send lock released")
	}
}

// TestControlCommandModeSendsEverything: ctrl+e in the control slot switches to
// "# ", where every line (even one that names an app command) goes to the
// companion CLI.
func TestControlCommandModeSendsEverything(t *testing.T) {
	host, dev := net.Pipe()
	defer host.Close()
	defer dev.Close()
	link := NewLink(host)
	go link.Run()
	cmds := fakeCLI(t, dev)

	app := testApp()
	app.link = link
	app.cur = 0
	app.handleKey(key(tcell.KeyCtrlE, 0, tcell.ModCtrl))
	if got := app.prompt(); got != "# " {
		t.Fatalf("command-mode prompt = %q, want %q", got, "# ")
	}

	app.input = []rune("l")
	app.submit()

	select {
	case cmd := <-cmds:
		if cmd != "l" {
			t.Fatalf("CLI command = %q, want l", cmd)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("companion never received the command")
	}
	runUpdates(t, app)
	got := app.slots[0].texts()
	want := []string{"# l", "ver 1.2.3"}
	if len(got) != len(want) {
		t.Fatalf("control lines = %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("control lines = %q, want %q", got, want)
		}
	}
	// Back in ">" mode, the same line is a local command again; the same-second
	// repeat guard has expired (time stepped in place, like the other tests).
	app.handleKey(key(tcell.KeyCtrlE, 0, tcell.ModCtrl))
	app.slots[0].lastSendSec, app.slots[0].lastSendText = 0, ""
	app.input = []rune("l")
	app.submit()
	if got := app.slots[0].texts(); got[len(got)-1] != "> l" {
		t.Fatalf("chat-mode echo = %q", got[len(got)-1])
	}
}
