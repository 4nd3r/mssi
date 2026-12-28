// Control-slot trace command: path parsing/expansion, companion send and
// meshcore-cli-style trace result formatting.

package main

import (
	crand "crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/OwlShack/meshcore-go"
	"github.com/OwlShack/meshcore-go/companion"
)

// traceSpec is one resolved trace path, ready to send.
type traceSpec struct {
	Flags    byte
	Path     []byte
	Resolved string
}

// pendingTrace is one outstanding trace request, matched by tag.
type pendingTrace struct {
	path  string
	timer *time.Timer
}

// parseTraceSpec parses the argument of the control-slot trace command:
// comma-separated hex prefixes of equal width (1, 2 or 4 bytes). A trailing
// comma with at least two hops appends the reversed path without its last hop,
// forming a return path; a single hop is a one-hop trace (ping) either way.
func parseTraceSpec(arg string) (traceSpec, error) {
	spec := strings.TrimSpace(arg)
	if spec == "" {
		return traceSpec{}, errors.New("usage: t <path>")
	}
	roundTrip := strings.HasSuffix(spec, ",")
	if roundTrip {
		spec = strings.TrimSpace(strings.TrimSuffix(spec, ","))
	}
	if spec == "" {
		return traceSpec{}, errors.New("empty path")
	}
	parts := strings.Split(spec, ",")
	var base []byte
	var hopText []string
	hopSize := 0
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			return traceSpec{}, errors.New("empty hop")
		}
		if len(p)%2 != 0 {
			return traceSpec{}, fmt.Errorf("odd hex length in hop %q", p)
		}
		hop, err := hex.DecodeString(p)
		if err != nil {
			return traceSpec{}, fmt.Errorf("bad hex hop %q", p)
		}
		switch len(hop) {
		case 1, 2, 4:
		case 3:
			return traceSpec{}, errors.New("3-byte hops are not supported by trace")
		default:
			return traceSpec{}, fmt.Errorf("hop %q is %d bytes, want 1, 2 or 4", p, len(hop))
		}
		if hopSize == 0 {
			hopSize = len(hop)
		} else if len(hop) != hopSize {
			return traceSpec{}, errors.New("hops differ in width")
		}
		base = append(base, hop...)
		hopText = append(hopText, p)
	}
	hops := len(parts)
	path := append([]byte(nil), base...)
	resolvedParts := append([]string(nil), hopText...)
	if roundTrip && hops >= 2 {
		for i := hops - 2; i >= 0; i-- {
			off := i * hopSize
			path = append(path, base[off:off+hopSize]...)
			resolvedParts = append(resolvedParts, hopText[i])
		}
		hops = len(path) / hopSize
	}
	// The firmware accepts up to 64 hops, but its trace receive path drops
	// packets once the path counter reaches MAX_PATH_SIZE, so 63 is the
	// practical limit. Also keep both the command and the reply within the
	// 176-byte companion frame limit.
	if hops > 63 || 10+len(path) > companion.MaxFrameSize ||
		13+len(path)+hops > companion.MaxFrameSize {
		return traceSpec{}, errors.New("trace path too long")
	}
	flags := byte(0)
	switch hopSize {
	case 2:
		flags = 1
	case 4:
		flags = 2
	}
	return traceSpec{
		Flags:    flags,
		Path:     path,
		Resolved: strings.Join(resolvedParts, ","),
	}, nil
}

// newTraceTag generates a nonzero random tag not already pending.
func (a *App) newTraceTag() (uint32, error) {
	var b [4]byte
	for {
		if _, err := crand.Read(b[:]); err != nil {
			return 0, fmt.Errorf("random tag: %w", err)
		}
		tag := binary.LittleEndian.Uint32(b[:])
		if tag == 0 {
			continue
		}
		if _, exists := a.pendingTraces[tag]; exists {
			continue
		}
		return tag, nil
	}
}

// removePendingTrace removes and stops the timer of a pending trace request.
// It must run on the UI goroutine.
func (a *App) removePendingTrace(tag uint32) *pendingTrace {
	pt := a.pendingTraces[tag]
	if pt == nil {
		return nil
	}
	delete(a.pendingTraces, tag)
	if pt.timer != nil {
		pt.timer.Stop()
	}
	return pt
}

// traceCommand runs the control-slot "t" command: resolve the path, send
// CMD_SEND_TRACE_PATH, then wait for PUSH_CODE_TRACE_DATA matched by tag.
func (a *App) traceCommand(arg string) {
	spec, err := parseTraceSpec(arg)
	if err != nil {
		a.logWarn("ui", "trace: %v", err)
		return
	}
	a.traceCommandSpec(spec)
}

// traceCommandSpec sends an already parsed trace path.
func (a *App) traceCommandSpec(spec traceSpec) {
	if a.link == nil {
		a.logError("mesh", "trace %s: not connected", spec.Resolved)
		return
	}
	tag, err := a.newTraceTag()
	if err != nil {
		a.logError("mesh", "trace: %v", err)
		return
	}
	if a.pendingTraces == nil {
		a.pendingTraces = make(map[uint32]*pendingTrace)
	}
	pt := &pendingTrace{path: spec.Resolved}
	a.pendingTraces[tag] = pt
	cmd := companion.SendTracePathCommand{
		Tag: tag, Auth: 0, Flags: spec.Flags, Path: spec.Path,
	}
	a.queueRF(func() {
		res, err := a.rfRequest(cmd.ToBytes(), 10*time.Second,
			companion.RespSent, companion.RespErr)
		if err != nil {
			a.post(func() {
				a.removePendingTrace(tag)
				a.logError("mesh", "trace %s: %v", spec.Resolved, err)
			})
			return
		}
		sr, _ := res.Resp.Data.(companion.SentResponse)
		timeout := 10 * time.Second
		if sr.HasExtended && sr.EstTimeout > 0 {
			timeout = time.Duration(sr.EstTimeout) * time.Millisecond * 6 / 5
		}
		a.post(func() {
			if a.pendingTraces[tag] != pt {
				return // response overtook RESP_SENT
			}
			a.logDebug("mesh", "trace sent path=%s tag=%08x timeout=%s",
				pt.path, tag, timeout)
			pt.timer = time.AfterFunc(timeout, func() {
				a.post(func() {
					if a.pendingTraces[tag] != pt {
						return
					}
					a.removePendingTrace(tag)
					a.logError("mesh", "timeout waiting trace for path %s", pt.path)
				})
			})
		})
	})
}

// traceResponse handles PUSH_CODE_TRACE_DATA: match the pending tag, format
// the hop SNRs like meshcore-cli and print the result in the control slot.
func (a *App) traceResponse(c companion.PushTraceDataResponse) {
	pt := a.removePendingTrace(c.Tag)
	if pt == nil {
		return
	}
	text, marks, err := formatTraceResult(c, a.devKey)
	if err != nil {
		a.logError("mesh", "trace %s: %v", pt.path, err)
		return
	}
	a.logDebug("mesh", "trace result tag=%08x path=%s", c.Tag, pt.path)
	l := a.control(text)
	l.marks = marks
}

// traceOwnPrefix returns the first width bytes of the device's own public key,
// matching the entered trace hop width.
func traceOwnPrefix(devKey string, width int) string {
	need := width * 2
	if width < 1 || len(devKey) < need {
		return ""
	}
	b, err := hex.DecodeString(devKey[:need])
	if err != nil {
		return ""
	}
	return hexUpper(b)
}

// formatTraceResult renders a trace reply as a meshcore-cli-style path:
// "own → snr hash → ... → final-snr own", with bright arrows, dimmed SNRs and
// a normal-tone own-device prefix (uppercase hex, no brackets around hashes).
func formatTraceResult(c companion.PushTraceDataResponse, devKey string) (string, []lineMark, error) {
	pathSz := c.Flags & 0x03
	if pathSz > 2 {
		return "", nil, fmt.Errorf("unsupported trace hash width %d", 1<<pathSz)
	}
	width := 1 << pathSz
	pathLen := int(c.PathLen)
	if pathLen%width != 0 {
		return "", nil, fmt.Errorf("trace path length %d is not a multiple of %d", pathLen, width)
	}
	hops := pathLen / width
	if len(c.PathHashes) != pathLen || len(c.PathSnrs) != hops {
		return "", nil, errors.New("malformed trace data")
	}
	own := traceOwnPrefix(devKey, width)
	var b strings.Builder
	var marks []lineMark
	add := func(s string, t tone) {
		if s == "" {
			return
		}
		start := b.Len()
		b.WriteString(s)
		if t != toneNormal {
			marks = append(marks, lineMark{start: start, end: b.Len(), tone: t})
		}
	}
	addSep := func() {
		if b.Len() > 0 {
			add(" → ", toneLight)
		}
	}
	if own != "" {
		add(own, toneNormal)
	}
	for i := 0; i < hops; i++ {
		hash := c.PathHashes[i*width : (i+1)*width]
		addSep()
		add(fmt.Sprintf("%.2f", float64(meshcore.PathSNRdB(c.PathSnrs[i]))), toneDark)
		add(" ", toneNormal)
		add(hexUpper(hash), toneNormal)
	}
	addSep()
	add(fmt.Sprintf("%.2f", float64(c.LastSNR)), toneDark)
	if own != "" {
		add(" ", toneNormal)
		add(own, toneNormal)
	}
	return b.String(), marks, nil
}
