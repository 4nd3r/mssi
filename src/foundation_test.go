package main

import (
	"bytes"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/OwlShack/meshcore-go/companion"
	"github.com/gdamore/tcell/v2"
)

func TestResolveTarget(t *testing.T) {
	cfg := mustConfig(t, writeConfig(t, `{"device": "/dev/ttyACM0"}`))
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"mssi"}, "/dev/ttyACM0"},               // config fallback
		{[]string{"mssi", "192.168.1.5"}, "192.168.1.5"}, // argument wins
		{[]string{"mssi", ""}, "/dev/ttyACM0"},           // empty argument falls through
	}
	for _, c := range cases {
		if got := resolveTarget(c.args, cfg); got != c.want {
			t.Errorf("resolveTarget(%q) = %q, want %q", c.args, got, c.want)
		}
	}
	empty := mustConfig(t, writeConfig(t, `{}`))
	if got := resolveTarget([]string{"mssi"}, empty); got != "" {
		t.Errorf("no argument, no config: %q, want empty", got)
	}
}

func TestLinkCloseIsIdempotent(t *testing.T) {
	host, dev := net.Pipe()
	defer dev.Close()
	link := NewLink(host)
	if err := link.Close(); err != nil {
		t.Fatalf("first close: %v", err)
	}
	if err := link.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
}

type failingTransport struct{}

func (failingTransport) Read([]byte) (int, error)  { return 0, io.EOF }
func (failingTransport) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }
func (failingTransport) Close() error              { return nil }

// TestLinkRunCloseConcurrent: a transport error racing Link.Close must close
// Done exactly once without panicking.
func TestLinkRunCloseConcurrent(t *testing.T) {
	for i := 0; i < 1000; i++ {
		link := NewLink(failingTransport{})
		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			link.Run()
		}()
		go func() {
			defer wg.Done()
			<-start
			_ = link.Close()
		}()
		close(start)
		wg.Wait()
		select {
		case <-link.Done:
		default:
			t.Fatal("Done was not closed")
		}
	}
}

// TestCollectBurstDoesNotDrop: a burst larger than Collect's response buffer
// must block dispatch until drained instead of silently dropping frames.
func TestCollectBurstDoesNotDrop(t *testing.T) {
	host, dev := net.Pipe()
	link := NewLink(host)
	go link.Run()
	t.Cleanup(func() { _ = link.Close(); _ = dev.Close() })

	const n = 500
	go func() {
		buf := make([]byte, 64)
		_, _ = dev.Read(buf) // Collect's command
		var burst bytes.Buffer
		for i := 0; i < n; i++ {
			burst.Write(mustFrame(companion.FrameTypeIncoming, companion.OkResponse{}.ToBytes()))
		}
		burst.Write(mustFrame(companion.FrameTypeIncoming, companion.EndOfContactsResponse{}.ToBytes()))
		_, _ = dev.Write(burst.Bytes())
	}()

	res, err := link.Collect([]byte{companion.CmdGetContacts}, 5*time.Second,
		[]byte{companion.RespEndOfContacts}, companion.RespOk)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if len(res) != n {
		t.Fatalf("Collect returned %d responses, want %d (responses dropped)", len(res), n)
	}
}

// TestIncomingIgnoresMalformedFrames: a frame whose parsed data does not match
// the expected type must not panic the UI loop.
func TestIncomingIgnoresMalformedFrames(t *testing.T) {
	app := testApp()
	for _, code := range []byte{
		companion.RespChannelMsgRecv, companion.RespChannelMsgRecvV3,
		companion.RespContactMsgRecv, companion.RespContactMsgRecvV3,
	} {
		app.incoming(companion.Response{Code: code}, false) // Data is nil
	}
	if len(app.slots[0].lines) != 0 {
		t.Fatalf("malformed frames produced output: %q", app.slots[0].texts())
	}
}

// TestOversizedFrameIgnored: an incoming frame larger than the firmware frame
// limit is neither passed to the RX hook nor queued as an event.
func TestOversizedFrameIgnored(t *testing.T) {
	link := NewLink(failingTransport{})
	hookCalled := false
	link.SetRxHook(func([]byte) { hookCalled = true })
	link.dispatch(companion.Frame{Data: make([]byte, companion.MaxFrameSize+1)})
	if hookCalled {
		t.Fatal("oversized frame reached RX hook")
	}
	if len(link.Events) != 0 {
		t.Fatalf("oversized frame queued %d events", len(link.Events))
	}
}

// TestUpdateQueuePreservesOrder: posted closures run oldest first even past the
// point where a small buffered channel would have needed a reordering fallback.
func TestUpdateQueuePreservesOrder(t *testing.T) {
	q := newUpdateQueue()
	var got []int
	for i := 0; i < 500; i++ {
		i := i
		q.post(func() { got = append(got, i) })
	}
	for len(got) < 500 {
		select {
		case <-q.wake:
			for _, f := range q.take() {
				f()
			}
		case <-time.After(time.Second):
			t.Fatalf("stuck at %d updates", len(got))
		}
	}
	for i := range got {
		if got[i] != i {
			t.Fatalf("update %d ran as %d: order broken", i, got[i])
		}
	}
}

// TestChatLineFormat pins the single chat-line formatter used by messages,
// channel notifications and contact fallbacks.
func TestChatLineFormat(t *testing.T) {
	clock := fmtTime(time.Unix(1700000000, 0))
	if got, want := chatLine(1700000000, "bob", "hello"), clock+" bob hello"; got != want {
		t.Errorf("chatLine = %q, want %q", got, want)
	}
	if got, want := chatLine(1700000000, "", "hello"), clock+" hello"; got != want {
		t.Errorf("chatLine without sender = %q, want %q", got, want)
	}
}

// showSignalScreen reports the first Show so a test can observe rendering
// without reading the screen concurrently with the UI goroutine.
type showSignalScreen struct {
	tcell.Screen
	shown chan struct{}
}

func (s *showSignalScreen) Show() {
	s.Screen.Show()
	select {
	case s.shown <- struct{}{}:
	default:
	}
}

// TestRunRendersPendingState: logs written between Init and Run (such as
// "INFO mqtt connecting ...") are painted before the event loop blocks,
// without waiting for an input or link event.
func TestRunRendersPendingState(t *testing.T) {
	base := tcell.NewSimulationScreen("UTF-8")
	if err := base.Init(); err != nil {
		t.Fatal(err)
	}
	base.SetSize(60, 4)
	scr := &showSignalScreen{Screen: base, shown: make(chan struct{}, 1)}
	host, dev := net.Pipe()
	defer dev.Close()
	link := NewLink(host)
	app := testApp()
	app.scr = scr
	app.link = link
	app.signals = make(chan os.Signal, 1)
	app.logInfo("mqtt", "connecting to mqtt.example.com")
	done := make(chan error, 1)
	go func() { done <- app.Run() }()

	select {
	case <-scr.shown:
	case <-time.After(time.Second):
		t.Fatal("pending startup log was not rendered before waiting for events")
	}
	_ = link.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Run did not exit after link close")
	}
	if got := strings.Join(rows(base), "\n"); !strings.Contains(got, "INFO mqtt connecting to mqtt.example.com") {
		t.Fatalf("pending startup log missing from screen: %q", got)
	}
	base.Fini()
}

// TestRunExitsOnLinkLoss: losing the transport must leave the UI with a note
// instead of hanging forever.
func TestRunExitsOnLinkLoss(t *testing.T) {
	scr := tcell.NewSimulationScreen("UTF-8")
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	scr.SetSize(40, 5)
	host, dev := net.Pipe()
	defer dev.Close()
	link := NewLink(host)
	go link.Run()

	app := testApp()
	app.scr = scr
	app.link = link
	done := make(chan error, 1)
	go func() { done <- app.Run() }()

	_ = link.Close()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run returned %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("UI loop did not exit after link loss")
	}
	joined := strings.Join(app.slots[0].texts(), "|")
	if !strings.Contains(joined, "link closed") {
		t.Fatalf("control slot = %q, want a link-closed note", joined)
	}
	scr.Fini()
}

// TestWaitInitCtrlQ: Ctrl+Q during startup closes the link so pending Init
// reads unblock instead of waiting for their timeout.
func TestWaitInitCtrlQ(t *testing.T) {
	host, dev := net.Pipe()
	t.Cleanup(func() { _ = host.Close(); _ = dev.Close() })
	link := NewLink(host)
	go link.Run()
	app := NewApp(nil, link, dirs{}, newScopeConfig())
	app.keys = make(chan tcell.Event, 1)
	app.signals = make(chan os.Signal, 1)

	done := make(chan error, 1)
	go func() { done <- app.Init() }()
	buf := make([]byte, 64)
	if _, err := dev.Read(buf); err != nil {
		t.Fatal(err)
	}

	quitCh := make(chan bool, 1)
	go func() {
		quit, _ := app.waitInit(done)
		quitCh <- quit
	}()
	app.keys <- tcell.NewEventKey(tcell.KeyCtrlQ, 0, tcell.ModNone)
	select {
	case quit := <-quitCh:
		if !quit {
			t.Fatal("waitInit did not report quit")
		}
	case <-time.After(time.Second):
		t.Fatal("waitInit blocked on Ctrl+Q")
	}
}

// TestWaitInitSignal: SIGTERM during startup also closes the link and aborts
// Init instead of waiting for read timeouts.
func TestWaitInitSignal(t *testing.T) {
	host, dev := net.Pipe()
	t.Cleanup(func() { _ = host.Close(); _ = dev.Close() })
	link := NewLink(host)
	go link.Run()
	app := NewApp(nil, link, dirs{}, newScopeConfig())
	app.keys = make(chan tcell.Event, 1)
	sigs := make(chan os.Signal, 1)
	app.signals = sigs

	done := make(chan error, 1)
	go func() { done <- app.Init() }()
	buf := make([]byte, 64)
	if _, err := dev.Read(buf); err != nil {
		t.Fatal(err)
	}

	quitCh := make(chan bool, 1)
	go func() {
		quit, _ := app.waitInit(done)
		quitCh <- quit
	}()
	sigs <- syscall.SIGTERM
	select {
	case quit := <-quitCh:
		if !quit || !app.sigterm {
			t.Fatalf("quit=%v sigterm=%v, want both true", quit, app.sigterm)
		}
	case <-time.After(time.Second):
		t.Fatal("waitInit blocked on SIGTERM")
	}
}

// TestRunExitsOnSigterm: SIGTERM quits through the same path as Ctrl+Q.
func TestRunExitsOnSigterm(t *testing.T) {
	scr := tcell.NewSimulationScreen("UTF-8")
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	scr.SetSize(40, 5)
	host, dev := net.Pipe()
	defer dev.Close()
	link := NewLink(host)
	go link.Run()
	defer link.Close()

	app := testApp()
	app.scr = scr
	app.link = link
	sigs := make(chan os.Signal, 1)
	app.signals = sigs
	done := make(chan error, 1)
	go func() { done <- app.Run() }()

	sigs <- syscall.SIGTERM
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run returned %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("UI loop did not exit on SIGTERM")
	}
	if !app.sigterm {
		t.Fatal("SIGTERM quit did not set sigterm flag")
	}
	scr.Fini()
}

// TestStopIsIdempotent: Stop can be called more than once without panicking.
func TestStopIsIdempotent(t *testing.T) {
	app := testApp()
	app.Stop()
	app.Stop()
}

func TestLinkWriteErrorMarksDead(t *testing.T) {
	link := NewLink(failingTransport{})
	if _, err := link.Request([]byte{companion.CmdGetContacts}, time.Second, companion.RespOk); err == nil {
		t.Fatal("write failure returned nil error")
	}
	select {
	case <-link.Done:
	default:
		t.Fatal("link Done was not closed on write failure")
	}
	link.mu.Lock()
	err := link.err
	link.mu.Unlock()
	if err == nil {
		t.Fatal("link error was not recorded on write failure")
	}
	if _, err := link.Request([]byte{companion.CmdGetContacts}, time.Second, companion.RespOk); err == nil {
		t.Fatal("dead link accepted another request")
	}
}

func TestPruneMetaAndObserversUseLocalTime(t *testing.T) {
	now := uint32(time.Now().Unix())
	app := testApp()
	app.chanMeta = make(map[chanKey]*chanRec)
	for i := 0; i < 512; i++ {
		k := chanKey{ch: i, ts: 1, sender: "bob", text: "x"}
		app.chanMeta[k] = &chanRec{at: now}
	}
	newKey := chanKey{ch: 999, ts: 1, sender: "bob", text: "y"}
	r := app.chanRec(newKey)
	if app.chanMeta[newKey] != r || len(app.chanMeta) > 512 {
		t.Fatalf("new old-timestamp key missing or map unbounded: len=%d", len(app.chanMeta))
	}

	app.observers = make(map[chanKey]map[string]bool)
	app.observerAt = make(map[chanKey]uint32)
	for i := 0; i < 512; i++ {
		k := chanKey{ch: i, ts: 1, sender: "bob", text: "x"}
		app.observers[k] = map[string]bool{"o": true}
		app.observerAt[k] = now
	}
	app.pruneObservers()
	if len(app.observers) != 511 {
		t.Fatalf("observers len = %d, want room for new key", len(app.observers))
	}
	old := chanKey{ch: 1000, ts: 1, sender: "bob", text: "z"}
	app.observers[old] = map[string]bool{"o": true}
	app.observerAt[old] = now - 601
	app.pruneObservers()
	if _, ok := app.observers[old]; ok {
		t.Fatal("expired local observer set was not pruned")
	}
}

func TestLinkTimeoutMarksDead(t *testing.T) {
	host, dev := net.Pipe()
	defer dev.Close()
	link := NewLink(host)
	go link.Run()
	t.Cleanup(func() { _ = link.Close() })
	go func() {
		buf := make([]byte, 256)
		_, _ = dev.Read(buf) // read command, never reply
	}()
	if _, err := link.Request([]byte{companion.CmdGetContacts}, 20*time.Millisecond, companion.RespOk); err == nil || !isTimeoutError(err) {
		t.Fatalf("timeout error = %v, want timeout", err)
	}
	select {
	case <-link.Done:
	default:
		t.Fatal("link Done not closed after timeout")
	}
	if _, err := link.Request([]byte{companion.CmdGetContacts}, 20*time.Millisecond, companion.RespOk); err == nil {
		t.Fatal("request after timeout was accepted on desynchronized link")
	}
}

func TestLinkRunDoneClosesOnClose(t *testing.T) {
	host, dev := net.Pipe()
	defer dev.Close()
	link := NewLink(host)
	go link.Run()
	_ = link.Close()
	select {
	case <-link.runDone:
	case <-time.After(time.Second):
		t.Fatal("link Run did not exit after Close")
	}
}
