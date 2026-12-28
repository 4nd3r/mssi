package main

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"github.com/OwlShack/meshcore-go/companion"
)

func TestParseTraceSpec(t *testing.T) {
	tests := []struct {
		name     string
		arg      string
		wantErr  string
		wantFlag byte
		wantPath string
		wantText string
	}{
		{
			name: "single hop", arg: "1234",
			wantFlag: 1, wantPath: "1234", wantText: "1234",
		},
		{
			name: "single hop trailing comma is ping", arg: "1234,",
			wantFlag: 1, wantPath: "1234", wantText: "1234",
		},
		{
			name: "exact path no trailing comma", arg: "1234,abcd,4321",
			wantFlag: 1, wantPath: "1234abcd4321", wantText: "1234,abcd,4321",
		},
		{
			name: "trailing comma expands return path", arg: "1234,abcd,4321,",
			wantFlag: 1, wantPath: "1234abcd4321abcd1234",
			wantText: "1234,abcd,4321,abcd,1234",
		},
		{
			name: "two hops trailing comma", arg: "1234,abcd,",
			wantFlag: 1, wantPath: "1234abcd1234", wantText: "1234,abcd,1234",
		},
		{
			name: "one byte hops with spaces", arg: " AA , bB , Cc , ",
			wantFlag: 0, wantPath: "aabbccbbaa", wantText: "AA,bB,Cc,bB,AA",
		},
		{
			name: "four byte hops", arg: "01020304,05060708,",
			wantFlag: 2, wantPath: "010203040506070801020304",
			wantText: "01020304,05060708,01020304",
		},
		{name: "empty", arg: "", wantErr: "usage: t <path>"},
		{name: "only comma", arg: ",", wantErr: "empty path"},
		{name: "empty hop", arg: "1234,,abcd", wantErr: "empty hop"},
		{name: "trailing double comma", arg: "1234,abcd,,", wantErr: "empty hop"},
		{name: "odd hex", arg: "123", wantErr: "odd hex length"},
		{name: "bad hex", arg: "12zz", wantErr: "bad hex"},
		{name: "mixed widths", arg: "12,abcd", wantErr: "hops differ in width"},
		{name: "three byte hop", arg: "aabbcc", wantErr: "3-byte hops"},
		{name: "eight byte hop", arg: "0102030405060708", wantErr: "want 1, 2 or 4"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseTraceSpec(tt.arg)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("error = %v, want containing %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseTraceSpec: %v", err)
			}
			wantPath, _ := hex.DecodeString(tt.wantPath)
			if got.Flags != tt.wantFlag || !bytes.Equal(got.Path, wantPath) ||
				got.Resolved != tt.wantText {
				t.Fatalf("got flags=%d path=%x text=%q, want flags=%d path=%s text=%q",
					got.Flags, got.Path, got.Resolved,
					tt.wantFlag, tt.wantPath, tt.wantText)
			}
		})
	}
}

func TestParseTraceSpecLimits(t *testing.T) {
	makeHops := func(n int, hexHop string) string {
		parts := make([]string, n)
		for i := range parts {
			parts[i] = hexHop
		}
		return strings.Join(parts, ",")
	}
	if _, err := parseTraceSpec(makeHops(63, "aa")); err != nil {
		t.Fatalf("63 one-byte hops must fit: %v", err)
	}
	if _, err := parseTraceSpec(makeHops(64, "aa")); err == nil ||
		!strings.Contains(err.Error(), "too long") {
		t.Fatalf("64 one-byte hops error = %v, want too long", err)
	}
	if _, err := parseTraceSpec(makeHops(54, "aabb")); err != nil {
		t.Fatalf("54 two-byte hops must fit: %v", err)
	}
	if _, err := parseTraceSpec(makeHops(55, "aabb")); err == nil ||
		!strings.Contains(err.Error(), "too long") {
		t.Fatalf("55 two-byte hops error = %v, want too long", err)
	}
	if _, err := parseTraceSpec(makeHops(32, "01020304")); err != nil {
		t.Fatalf("32 four-byte hops must fit: %v", err)
	}
	if _, err := parseTraceSpec(makeHops(33, "01020304")); err == nil ||
		!strings.Contains(err.Error(), "too long") {
		t.Fatalf("33 four-byte hops error = %v, want too long", err)
	}
}

func TestTraceCommandSendAndReply(t *testing.T) {
	link, cmds := manageLink(t, func(cmd []byte) [][]byte {
		if len(cmd) > 0 && cmd[0] == companion.CmdSendTracePath {
			tag := binary.LittleEndian.Uint32(cmd[1:5])
			return [][]byte{companion.SentResponse{
				Tag: tag, EstTimeout: 5000, HasExtended: true,
			}.ToBytes()}
		}
		return [][]byte{{companion.RespErr, companion.ErrCodeUnsupportedCmd}}
	})
	app := testApp()
	app.link = link
	app.devKey = strings.Repeat("a1b2", 16)
	app.command("t 1234,abcd,4321,")

	select {
	case cmd := <-cmds:
		wantPath, _ := hex.DecodeString("1234abcd4321abcd1234")
		if cmd[0] != companion.CmdSendTracePath || len(cmd) != 10+len(wantPath) {
			t.Fatalf("trace command = %x", cmd)
		}
		tag := binary.LittleEndian.Uint32(cmd[1:5])
		if tag == 0 {
			t.Fatal("trace tag must be nonzero")
		}
		if auth := binary.LittleEndian.Uint32(cmd[5:9]); auth != 0 {
			t.Fatalf("trace auth = %d, want 0", auth)
		}
		if cmd[9] != 1 {
			t.Fatalf("trace flags = %d, want 1 (2-byte hops)", cmd[9])
		}
		if !bytes.Equal(cmd[10:], wantPath) {
			t.Fatalf("trace path = %x, want %x", cmd[10:], wantPath)
		}
		runUpdates(t, app)
		pt := app.pendingTraces[tag]
		if pt == nil || pt.timer == nil {
			t.Fatal("pending trace was not tracked with a timeout timer")
		}
		app.handlePush(companion.Response{
			Code: companion.PushTraceData,
			Data: companion.PushTraceDataResponse{
				PathLen:    byte(len(wantPath)),
				Flags:      1,
				Tag:        tag,
				AuthCode:   0,
				PathHashes: wantPath,
				PathSnrs:   []byte{53, 0xf6, 8, 0, 0xfc},
				LastSNR:    5.75,
			},
		})
		if len(app.pendingTraces) != 0 {
			t.Fatalf("pending traces left: %d", len(app.pendingTraces))
		}
		wantEcho := "> t 1234,abcd,4321,abcd,1234"
		want := "A1B2 → 13.25 1234 → -2.50 ABCD → 2.00 4321 → 0.00 ABCD → -1.00 1234 → 5.75 A1B2"
		lines := app.slots[0].texts()
		if len(lines) != 2 || lines[0] != wantEcho || lines[1] != want {
			t.Fatalf("control lines = %q, want echo %q and result %q",
				lines, wantEcho, want)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for trace command")
	}
}

func TestTraceCommandSingleHopPing(t *testing.T) {
	for _, arg := range []string{"t 1234", "t 1234,"} {
		t.Run(arg, func(t *testing.T) {
			link, cmds := manageLink(t, func(cmd []byte) [][]byte {
				if len(cmd) > 0 && cmd[0] == companion.CmdSendTracePath {
					tag := binary.LittleEndian.Uint32(cmd[1:5])
					return [][]byte{companion.SentResponse{
						Tag: tag, EstTimeout: 5000, HasExtended: true,
					}.ToBytes()}
				}
				return nil
			})
			app := testApp()
			app.link = link
			app.command(arg)
			cmd := nextManageCommand(t, cmds)
			if len(cmd) != 12 || cmd[9] != 1 ||
				!bytes.Equal(cmd[10:], []byte{0x12, 0x34}) {
				t.Fatalf("%q command = %x, want one 2-byte hop", arg, cmd)
			}
			tag := binary.LittleEndian.Uint32(cmd[1:5])
			runUpdates(t, app)
			app.removePendingTrace(tag)
		})
	}
}

func TestTraceCommandTimeout(t *testing.T) {
	link, cmds := manageLink(t, func(cmd []byte) [][]byte {
		if len(cmd) > 0 && cmd[0] == companion.CmdSendTracePath {
			tag := binary.LittleEndian.Uint32(cmd[1:5])
			return [][]byte{companion.SentResponse{
				Tag: tag, EstTimeout: 2, HasExtended: true,
			}.ToBytes()}
		}
		return nil
	})
	app := testApp()
	app.link = link
	app.command("t 1234,abcd")
	cmd := nextManageCommand(t, cmds)
	tag := binary.LittleEndian.Uint32(cmd[1:5])
	runUpdates(t, app) // schedule timeout timer

	want := "ERROR mesh timeout waiting trace for path 1234,abcd"
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-app.updates.wake:
			for _, f := range app.updates.take() {
				f()
			}
		case <-time.After(5 * time.Millisecond):
		}
		if _, ok := app.pendingTraces[tag]; !ok {
			lines := app.slots[0].texts()
			if len(lines) > 0 && lines[len(lines)-1] == want {
				return
			}
		}
	}
	t.Fatalf("trace timeout lines = %q, pending = %d, want %q",
		app.slots[0].texts(), len(app.pendingTraces), want)
}

func TestTraceCommandSendError(t *testing.T) {
	link, cmds := manageLink(t, func(cmd []byte) [][]byte {
		if len(cmd) > 0 && cmd[0] == companion.CmdSendTracePath {
			return [][]byte{{companion.RespErr, companion.ErrCodeIllegalArg}}
		}
		return nil
	})
	app := testApp()
	app.link = link
	app.command("t 0102")
	cmd := nextManageCommand(t, cmds)
	tag := binary.LittleEndian.Uint32(cmd[1:5])
	runUpdates(t, app)
	if len(app.pendingTraces) != 0 {
		t.Fatalf("pending trace not cleared after send error: %d", len(app.pendingTraces))
	}
	if _, ok := app.pendingTraces[tag]; ok {
		t.Fatal("failed trace tag still pending")
	}
	lines := app.slots[0].texts()
	last := lines[len(lines)-1]
	if !strings.Contains(last, "ERROR mesh trace 0102:") {
		t.Fatalf("send error line = %q", last)
	}
}

func TestTraceResponseUnknownAndDuplicateTags(t *testing.T) {
	app := testApp()
	app.devKey = strings.Repeat("a1b2", 16)
	app.pendingTraces = map[uint32]*pendingTrace{1: {path: "AABB"}}
	app.handlePush(companion.Response{
		Code: companion.PushTraceData,
		Data: companion.PushTraceDataResponse{
			PathLen: 2, Flags: 1, Tag: 2,
			PathHashes: []byte{0xaa, 0xbb}, PathSnrs: []byte{4},
		},
	})
	if len(app.slots[0].lines) != 0 || len(app.pendingTraces) != 1 {
		t.Fatal("unknown trace tag must be ignored")
	}
	reply := companion.Response{
		Code: companion.PushTraceData,
		Data: companion.PushTraceDataResponse{
			PathLen: 2, Flags: 1, Tag: 1,
			PathHashes: []byte{0xaa, 0xbb}, PathSnrs: []byte{4},
		},
	}
	app.handlePush(reply)
	app.handlePush(reply)
	if len(app.pendingTraces) != 0 {
		t.Fatal("trace pending entry not removed")
	}
	lines := app.slots[0].texts()
	if len(lines) != 1 || lines[0] != "A1B2 → 1.00 AABB → 0.00 A1B2" {
		t.Fatalf("trace lines = %q", lines)
	}
}

func TestTraceResultStylesAndOwnPrefixWidth(t *testing.T) {
	app := testApp()
	app.devKey = strings.Repeat("a1b2c3d4", 8)
	app.pendingTraces = map[uint32]*pendingTrace{1: {path: "AABB"}}
	app.handlePush(companion.Response{
		Code: companion.PushTraceData,
		Data: companion.PushTraceDataResponse{
			PathLen: 2, Flags: 1, Tag: 1,
			PathHashes: []byte{0xaa, 0xbb}, PathSnrs: []byte{4},
		},
	})
	l := app.slots[0].lines[0]
	if l.text != "A1B2 → 1.00 AABB → 0.00 A1B2" {
		t.Fatalf("trace text = %q", l.text)
	}
	r1 := strings.Index(l.text, "1.00")
	r2 := strings.Index(l.text, "0.00")
	pos, arrows, dims, brightSpaces, normalSpaces := 0, 0, 0, 0, 0
	for _, c := range lineClusters(l) {
		switch {
		case c.s == "→":
			arrows++
			if c.tone != toneLight {
				t.Fatalf("arrow at byte %d tone = %v, want bright", pos, c.tone)
			}
		case c.s == " ":
			switch c.tone {
			case toneLight:
				brightSpaces++
			case toneNormal:
				normalSpaces++
			default:
				t.Fatalf("space at byte %d tone = %v", pos, c.tone)
			}
		case pos >= r1 && pos < r1+4 || pos >= r2 && pos < r2+4:
			dims++
			if c.tone != toneDark {
				t.Fatalf("snr at byte %d tone = %v, want dim", pos, c.tone)
			}
		case pos < 4 || pos >= len(l.text)-4:
			if c.tone != toneNormal {
				t.Fatalf("own prefix at byte %d tone = %v, want normal", pos, c.tone)
			}
		default:
			if c.tone != toneNormal {
				t.Fatalf("hop text at byte %d tone = %v, want normal", pos, c.tone)
			}
		}
		pos += len(c.s)
	}
	if arrows != 2 || dims != 8 || brightSpaces != 4 || normalSpaces != 2 {
		t.Fatalf("arrows=%d dim=%d bright spaces=%d normal spaces=%d, want 2, 8, 4, 2",
			arrows, dims, brightSpaces, normalSpaces)
	}

	for _, tc := range []struct {
		flags byte
		want  string
	}{
		{0, "A1"},
		{1, "A1B2"},
		{2, "A1B2C3D4"},
	} {
		if got := traceOwnPrefix(app.devKey, 1<<(tc.flags&3)); got != tc.want {
			t.Fatalf("flags %d own prefix = %q, want %q", tc.flags, got, tc.want)
		}
	}
}

func TestTraceResponseMalformed(t *testing.T) {
	app := testApp()
	app.pendingTraces = map[uint32]*pendingTrace{1: {path: "AABB"}}
	app.handlePush(companion.Response{
		Code: companion.PushTraceData,
		Data: companion.PushTraceDataResponse{
			PathLen: 2, Flags: 3, Tag: 1,
			PathHashes: []byte{0xaa, 0xbb}, PathSnrs: []byte{4},
		},
	})
	if len(app.pendingTraces) != 0 {
		t.Fatal("malformed trace pending entry not removed")
	}
	lines := app.slots[0].texts()
	if len(lines) != 1 || !strings.Contains(lines[0], "unsupported trace hash width 8") {
		t.Fatalf("malformed trace lines = %q", lines)
	}
}
