// Frame-level protocol I/O: encode outgoing commands, parse incoming frames,
// match one response to the single in-flight request and deliver unsolicited
// pushes to the UI as events. RX-log pushes may be dropped under load; message
// and ACK pushes never are.
package main

import (
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/OwlShack/meshcore-go/companion"
)

// result is one parsed response plus its raw frame bytes (raw includes the
// response code as byte 0).
type result struct {
	Resp companion.Response
	Raw  []byte
}

type waiter struct {
	codes map[byte]struct{}
	ch    chan result
	done  chan struct{}
}

type timeoutError struct{ cmd byte }

func (e timeoutError) Error() string {
	return fmt.Sprintf("timeout waiting for reply to cmd 0x%02x", e.cmd)
}

func isTimeoutError(err error) bool {
	var te timeoutError
	return errors.As(err, &te)
}

func (w *waiter) accepts(code byte) bool {
	_, ok := w.codes[code]
	return ok
}

// Link is a serial/TCP companion link: framed writes, framed reads, one
// request in flight at a time, everything else goes to Events.
type Link struct {
	rw     io.ReadWriteCloser
	parser *companion.FrameParser

	mu     sync.Mutex
	waiter *waiter
	onRx   func([]byte)
	reqMu  sync.Mutex
	err    error

	Events chan companion.Response
	Done   chan struct{}

	closeOnce   sync.Once
	doneOnce    sync.Once
	runDone     chan struct{}
	runDoneOnce sync.Once
}

// SetRxHook registers a listener for every incoming companion frame data
// slice (including the response code byte). It runs on the link goroutine and
// must not block.
func (l *Link) SetRxHook(fn func([]byte)) {
	l.mu.Lock()
	l.onRx = fn
	l.mu.Unlock()
}

func NewLink(rw io.ReadWriteCloser) *Link {
	return &Link{
		rw:      rw,
		parser:  companion.NewFrameParser(),
		Events:  make(chan companion.Response, 1024),
		Done:    make(chan struct{}),
		runDone: make(chan struct{}),
	}
}

// closeDone closes Done at most once, whichever goroutine gets there first.
func (l *Link) closeDone() {
	l.doneOnce.Do(func() { close(l.Done) })
}

// fail records a transport failure and marks the link dead/closed.
func (l *Link) fail(err error) {
	if err == nil {
		return
	}
	l.mu.Lock()
	if l.err == nil {
		l.err = err
	}
	l.mu.Unlock()
	_ = l.Close()
}

// Run reads until the transport dies or the link is closed.
func (l *Link) Run() {
	defer l.runDoneOnce.Do(func() { close(l.runDone) })
	buf := make([]byte, 4096)
	for {
		n, err := l.rw.Read(buf)
		if n > 0 {
			for _, f := range l.parser.Feed(buf[:n]) {
				l.dispatch(f)
			}
		}
		if err != nil {
			l.mu.Lock()
			if l.err == nil {
				l.err = err
			}
			l.mu.Unlock()
			l.closeDone()
			return
		}
	}
}

func (l *Link) dispatch(f companion.Frame) {
	if len(f.Data) > companion.MaxFrameSize {
		return
	}
	l.mu.Lock()
	w := l.waiter
	hook := l.onRx
	l.mu.Unlock()
	if hook != nil {
		hook(append([]byte(nil), f.Data...))
	}

	resp, err := companion.ParseResponse(f.Data)
	if err != nil {
		return // unknown / malformed: ignore, never kill the link over it
	}

	if w != nil && w.accepts(resp.Code) {
		select {
		case w.ch <- result{Resp: resp, Raw: f.Data}:
		case <-w.done:
		}
		return
	}

	// Unsolicited (push) response. RF log frames are droppable under load;
	// everything else (message notifications, ACK confirmations) must not be
	// lost, so it blocks until the UI catches up.
	select {
	case l.Events <- resp:
	default:
		if resp.Code != companion.PushLogRxData {
			l.Events <- resp
		}
	}
}

// Request writes one command frame and waits for one of the accepted codes.
func (l *Link) Request(payload []byte, timeout time.Duration, accept ...byte) (result, error) {
	if len(payload) == 0 {
		return result{}, errors.New("empty command")
	}

	l.reqMu.Lock()
	defer l.reqMu.Unlock()

	w := &waiter{codes: make(map[byte]struct{}, len(accept)), ch: make(chan result, 8), done: make(chan struct{})}
	for _, c := range accept {
		w.codes[c] = struct{}{}
	}

	l.mu.Lock()
	if l.err != nil {
		err := l.err
		l.mu.Unlock()
		return result{}, err
	}
	l.waiter = w
	l.mu.Unlock()

	defer func() {
		l.mu.Lock()
		if l.waiter == w {
			l.waiter = nil
		}
		l.mu.Unlock()
		close(w.done)
	}()

	frame, err := companion.FrameEncode(companion.FrameTypeOutgoing, payload)
	if err != nil {
		return result{}, err
	}
	if _, err := l.rw.Write(frame); err != nil {
		l.fail(err)
		return result{}, err
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case r := <-w.ch:
		if r.Resp.Code == companion.RespErr {
			return r, fmt.Errorf("device error: %s", errText(r.Resp))
		}
		return r, nil
	case <-timer.C:
		// A late response after a timeout could satisfy the next request;
		// mark the link dead rather than risk mismatched responses.
		te := timeoutError{cmd: payload[0]}
		l.fail(te)
		return result{}, te
	case <-l.Done:
		return result{}, errors.New("link closed")
	}
}

func errText(resp companion.Response) string {
	if e, ok := resp.Data.(companion.ErrResponse); ok && e.HasErrorCode {
		return fmt.Sprintf("code %d", e.ErrorCode)
	}
	return "unknown"
}

// Close shuts the link down once; later calls are no-ops.
func (l *Link) Close() error {
	var err error
	l.closeOnce.Do(func() {
		l.closeDone()
		err = l.rw.Close()
	})
	return err
}

// Collect writes one command and gathers responses until a terminator code.
func (l *Link) Collect(payload []byte, timeout time.Duration, terms []byte, accept ...byte) ([]result, error) {
	if len(payload) == 0 {
		return nil, errors.New("empty command")
	}

	l.reqMu.Lock()
	defer l.reqMu.Unlock()

	w := &waiter{codes: make(map[byte]struct{}), ch: make(chan result, 64), done: make(chan struct{})}
	for _, c := range accept {
		w.codes[c] = struct{}{}
	}
	term := make(map[byte]struct{}, len(terms))
	for _, t := range terms {
		term[t] = struct{}{}
		w.codes[t] = struct{}{}
	}

	l.mu.Lock()
	if l.err != nil {
		err := l.err
		l.mu.Unlock()
		return nil, err
	}
	l.waiter = w
	l.mu.Unlock()

	defer func() {
		l.mu.Lock()
		if l.waiter == w {
			l.waiter = nil
		}
		l.mu.Unlock()
		close(w.done)
	}()

	frame, err := companion.FrameEncode(companion.FrameTypeOutgoing, payload)
	if err != nil {
		return nil, err
	}
	if _, err := l.rw.Write(frame); err != nil {
		l.fail(err)
		return nil, err
	}

	var out []result
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		select {
		case r := <-w.ch:
			if _, ok := term[r.Resp.Code]; ok {
				return out, nil
			}
			if r.Resp.Code == companion.RespErr {
				return out, fmt.Errorf("device error: %s", errText(r.Resp))
			}
			out = append(out, r)
		case <-timer.C:
			// Timeout desynchronizes the request/response match; fail the link.
			te := timeoutError{cmd: payload[0]}
			l.fail(te)
			return out, te
		case <-l.Done:
			return out, errors.New("link closed")
		}
	}
}
