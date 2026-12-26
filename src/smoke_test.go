//go:build smoke

package main

import (
	"bytes"
	"crypto/md5"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unicode"

	"golang.org/x/sys/unix"
)

var smokePUB = []byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15,
	16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31}

func smokeFrame(payload []byte) []byte {
	out := make([]byte, 3+len(payload))
	out[0] = 0x3e
	binary.LittleEndian.PutUint16(out[1:3], uint16(len(payload)))
	copy(out[3:], payload)
	return out
}

func smokeSelfInfo() []byte {
	p := []byte{1, 22, 22}
	p = append(p, smokePUB...)
	p = append(p, make([]byte, 8)...) // two int32 zeros
	p = append(p, make([]byte, 4)...) // three zeros + one zero
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], 869525000)
	p = append(p, b[:]...)
	binary.LittleEndian.PutUint32(b[:], 250000)
	p = append(p, b[:]...)
	p = append(p, 11, 5)
	p = append(p, "fakedev"...)
	return append([]byte{0x05}, p...)
}

func smokeDeviceInfo() []byte {
	p := []byte{3, 10, 8}
	p = append(p, make([]byte, 4)...)
	p = append(p, "2026-01-01\x00\x00"...)
	p = append(p, "FakeBoard"...)
	return append([]byte{0x0d}, p...)
}

func smokePad32(s string) []byte {
	out := make([]byte, 32)
	copy(out, s)
	return out
}

func smokeContact(name string, seed byte, flags byte, outPath []byte, zeroHop bool, typ byte) []byte {
	p := bytes.Repeat([]byte{seed}, 32)
	pathLen := byte(0xff)
	path := make([]byte, 64)
	if zeroHop {
		pathLen = 0
	} else if len(outPath) > 0 {
		pathLen = byte(((2 - 1) << 6) | (len(outPath) / 2))
		copy(path, outPath)
	}
	p = append(p, typ, flags, pathLen)
	p = append(p, path...)
	p = append(p, smokePad32(name)...)
	p = append(p, make([]byte, 16)...)
	return append([]byte{0x03}, p...)
}

func smokeChanInfo(idx byte, name string) []byte {
	p := []byte{0x12, idx}
	p = append(p, smokePad32(name)...)
	p = append(p, bytes.Repeat([]byte{0x10 + idx}, 16)...)
	return p
}

func smokeChanMsg(text string, ch byte, snr byte, path byte) []byte {
	p := []byte{0x11, snr, 0, 0, ch, path, 0}
	var ts [4]byte
	binary.LittleEndian.PutUint32(ts[:], uint32(time.Now().Unix()))
	p = append(p, ts[:]...)
	p = append(p, text...)
	return p
}

type smokeEvent struct {
	kind string
	data string
}

type smokeEvents struct {
	mu   sync.Mutex
	list []smokeEvent
}

func (e *smokeEvents) add(kind, data string) {
	e.mu.Lock()
	e.list = append(e.list, smokeEvent{kind, data})
	e.mu.Unlock()
}

func (e *smokeEvents) snapshot() []smokeEvent {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]smokeEvent(nil), e.list...)
}

type smokeState struct {
	conn    net.Conn
	mu      sync.Mutex
	pending [][]byte
	ackTag  uint32
	ackAt   time.Time
}

func (st *smokeState) send(frame []byte) {
	st.mu.Lock()
	_, _ = st.conn.Write(frame)
	st.mu.Unlock()
}

func (st *smokeState) after(d time.Duration, payload []byte) {
	time.AfterFunc(d, func() {
		st.send(smokeFrame(payload))
	})
}

func smokeSentReply() []byte {
	p := make([]byte, 10)
	p[0] = 0x06
	return p
}

func smokeHandle(cmd []byte, st *smokeState, events *smokeEvents) [][]byte {
	if len(cmd) == 0 {
		return nil
	}
	c := cmd[0]
	switch c {
	case 0x36: // CMD_SET_FLOOD_SCOPE_KEY
		events.add("scope", hex.EncodeToString(cmd[1:]))
		return [][]byte{smokeFrame([]byte{0x00})}
	case 0x1A: // CMD_SEND_LOGIN
		pw := ""
		if len(cmd) > 33 {
			pw = strings.ToValidUTF8(string(cmd[33:]), "\uFFFD")
		}
		events.add("login", pw)
		push := append([]byte{0x85, 0x03}, bytes.Repeat([]byte{0x09}, 6)...)
		push = append(push, 0, 0, 0, 1)
		st.after(150*time.Millisecond, push)
		return [][]byte{smokeFrame(smokeSentReply())}
	case 0x05: // CMD_GET_DEVICE_TIME
		p := []byte{0x09}
		var ts [4]byte
		binary.LittleEndian.PutUint32(ts[:], uint32(time.Now().Unix()))
		p = append(p, ts[:]...)
		return [][]byte{smokeFrame(p)}
	case 0x06: // CMD_SET_DEVICE_TIME
		return [][]byte{smokeFrame([]byte{0x00})}
	case 0x1B: // CMD_SEND_STATUS_REQ
		end := 33
		if end > len(cmd) {
			end = len(cmd)
		}
		events.add("status", hex.EncodeToString(cmd[1:end]))
		var stats bytes.Buffer
		vals := []any{
			uint16(4100), uint16(2), int16(-95), int16(-80),
			uint32(100), uint32(200), uint32(300), uint32(400),
			uint32(1), uint32(2), uint32(3), uint32(4),
			uint16(5), int16(-20), uint16(6), uint16(7),
			uint32(800), uint32(9),
		}
		for _, v := range vals {
			_ = binary.Write(&stats, binary.LittleEndian, v)
		}
		push := append([]byte{0x87, 0x00}, bytes.Repeat([]byte{0x09}, 6)...)
		push = append(push, stats.Bytes()...)
		st.after(150*time.Millisecond, push)
		return [][]byte{smokeFrame(smokeSentReply())}
	case 0x27: // CMD_SEND_TELEMETRY_REQ
		end := 36
		if end > len(cmd) {
			end = len(cmd)
		}
		events.add("telemetry", hex.EncodeToString(cmd[4:end]))
		push := append([]byte{0x8b, 0x00}, bytes.Repeat([]byte{0x09}, 6)...)
		push = append(push, 0x01, 0x74, 0x01, 0x9a)
		st.after(150*time.Millisecond, push)
		return [][]byte{smokeFrame(smokeSentReply())}
	case 0x03:
		events.add("sendch", "")
		return [][]byte{smokeFrame([]byte{0x00})}
	case 0x01:
		return [][]byte{smokeFrame(smokeSelfInfo())}
	case 0x16:
		return [][]byte{smokeFrame(smokeDeviceInfo())}
	case 0x04:
		start := []byte{0x02, 2, 0, 0, 0}
		return [][]byte{
			smokeFrame(start),
			smokeFrame(smokeContact("alice", 1, 0, nil, false, 1)),
			smokeFrame(smokeContact("bob", 2, 1, []byte{0xaa, 0xbb, 0xcc, 0xdd}, false, 1)),
			smokeFrame(smokeContact("near", 3, 0, nil, true, 1)),
			smokeFrame(smokeContact("rpt", 9, 0, nil, false, 2)),
			smokeFrame([]byte{0x04}),
		}
	case 0x1F:
		names := map[byte]string{0: "Public", 1: "mesh"}
		if len(cmd) > 1 {
			if name, ok := names[cmd[1]]; ok {
				return [][]byte{smokeFrame(smokeChanInfo(cmd[1], name))}
			}
		}
		return [][]byte{smokeFrame([]byte{0x01, 0x02})}
	case 0x0A: // CMD_SYNC_NEXT_MESSAGE
		if len(st.pending) > 0 {
			p := st.pending[0]
			st.pending = st.pending[1:]
			return [][]byte{smokeFrame(p)}
		}
		return [][]byte{smokeFrame([]byte{0x0A})}
	case 0x02: // CMD_SEND_TXT_MSG (contact message)
		tag := uint32(0x11223344)
		st.ackTag = tag
		st.ackAt = time.Now().Add(400 * time.Millisecond)
		p := []byte{0x06, 0x00}
		var b [4]byte
		binary.LittleEndian.PutUint32(b[:], tag)
		p = append(p, b[:]...)
		binary.LittleEndian.PutUint32(b[:], 5000)
		p = append(p, b[:]...)
		return [][]byte{smokeFrame(p)}
	case 0x42: // CMD_RUN_CLI_COMMAND
		text := ""
		if len(cmd) > 1 {
			text = strings.ToValidUTF8(string(cmd[1:]), "\uFFFD")
		}
		events.add("cli", text)
		return [][]byte{smokeFrame(append([]byte{0x1d}, []byte("cli says "+text)...))}
	case 0x40: // CMD_GET_DEFAULT_FLOOD_SCOPE
		key := sha256.Sum256([]byte("#ee"))
		p := []byte{0x1c}
		name := make([]byte, 31)
		copy(name, "#ee")
		p = append(p, name...)
		p = append(p, key[:16]...)
		return [][]byte{smokeFrame(p)}
	default:
		return [][]byte{smokeFrame([]byte{0x01, 0x06})}
	}
}

func smokeServeConn(conn net.Conn, stop <-chan struct{}, events *smokeEvents) {
	defer conn.Close()
	st := &smokeState{
		conn:    conn,
		pending: [][]byte{smokeChanMsg("dave: cached hello", 1, 28, 0xff)},
	}
	readCh := make(chan []byte)
	errCh := make(chan struct{})
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := conn.Read(buf)
			if n > 0 {
				chunk := append([]byte(nil), buf[:n]...)
				select {
				case readCh <- chunk:
				case <-stop:
					return
				}
			}
			if err != nil {
				close(errCh)
				return
			}
		}
	}()

	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	var data []byte
	t0 := time.Now()
	queued := false
	for {
		select {
		case <-stop:
			return
		case <-errCh:
			return
		case chunk := <-readCh:
			data = append(data, chunk...)
		case <-ticker.C:
		}
		if !queued && time.Since(t0) > 4*time.Second {
			st.pending = append(st.pending, smokeChanMsg("carol: hello from the mesh", 0, 28, 2))
			st.send(smokeFrame([]byte{0x83}))
			queued = true
		}
		if st.ackTag != 0 && time.Now().After(st.ackAt) {
			p := []byte{0x82}
			var b [4]byte
			binary.LittleEndian.PutUint32(b[:], st.ackTag)
			p = append(p, b[:]...)
			binary.LittleEndian.PutUint32(b[:], 120)
			p = append(p, b[:]...)
			st.send(smokeFrame(p))
			st.ackTag = 0
		}
		for len(data) >= 3 {
			ln := int(binary.LittleEndian.Uint16(data[1:3]))
			if len(data) < 3+ln {
				break
			}
			payload := data[3 : 3+ln]
			data = data[3+ln:]
			for _, out := range smokeHandle(payload, st, events) {
				st.send(out)
			}
		}
	}
}

func startSmokeCompanion(t *testing.T, stop <-chan struct{}, events *smokeEvents) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go smokeServeConn(conn, stop, events)
		}
	}()
	return ln.Addr().String()
}

func smokeOpenPTY() (*os.File, *os.File, error) {
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		return nil, nil, err
	}
	if err := unix.IoctlSetPointerInt(int(master.Fd()), unix.TIOCSPTLCK, 0); err != nil {
		master.Close()
		return nil, nil, err
	}
	n, err := unix.IoctlGetInt(int(master.Fd()), unix.TIOCGPTN)
	if err != nil {
		master.Close()
		return nil, nil, err
	}
	slave, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		master.Close()
		return nil, nil, err
	}
	if err := unix.IoctlSetWinsize(int(master.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 24, Col: 80}); err != nil {
		slave.Close()
		master.Close()
		return nil, nil, err
	}
	return master, slave, nil
}

func smokeStrip(b []byte) string {
	out := make([]byte, 0, len(b))
	for i := 0; i < len(b); {
		c := b[i]
		if c != 0x1b {
			out = append(out, c)
			i++
			continue
		}
		if i+1 >= len(b) {
			i++
			continue
		}
		switch b[i+1] {
		case '[':
			i += 2
			for i < len(b) {
				c := b[i]
				i++
				if c >= 0x40 && c <= 0x7e {
					break
				}
			}
		case ']':
			i += 2
			for i < len(b) {
				if b[i] == 0x07 {
					i++
					break
				}
				if b[i] == 0x1b && i+1 < len(b) && b[i+1] == '\\' {
					i += 2
					break
				}
				i++
			}
		case '(', ')', '*', '+':
			i += 2
			if i < len(b) {
				i++
			}
		default:
			i += 2
		}
	}
	return string(out)
}

func smokeNoSpace(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
}

func smokeHas(needle string, src []byte) bool {
	txt := smokeStrip(src)
	if strings.Contains(txt, needle) {
		return true
	}
	return strings.Contains(smokeNoSpace(txt), smokeNoSpace(needle))
}

func smokeMD5(s string) string {
	sum := md5.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

func smokeEnv(cfg, data, runtime string) []string {
	var out []string
	for _, e := range os.Environ() {
		key := e
		if i := strings.IndexByte(e, '='); i >= 0 {
			key = e[:i]
		}
		switch key {
		case "TERM", "LANG", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_RUNTIME_DIR", "MSSI_MQTT", "MSSI_DEBUG":
			continue
		}
		out = append(out, e)
	}
	return append(out,
		"TERM=xterm-256color",
		"LANG=C.UTF-8",
		"XDG_CONFIG_HOME="+cfg,
		"XDG_STATE_HOME="+data,
		"XDG_RUNTIME_DIR="+runtime,
	)
}

func TestSmoke(t *testing.T) {
	bin := os.Getenv("MSSI_BIN")
	if bin == "" {
		bin = "../mssi"
	}
	if abs, err := filepath.Abs(bin); err == nil {
		bin = abs
	}
	if _, err := os.Stat(bin); err != nil {
		t.Fatalf("mssi binary not found at %s: build it first (make build)", bin)
	}

	stop := make(chan struct{})
	defer close(stop)
	events := &smokeEvents{}
	addr := startSmokeCompanion(t, stop, events)

	tmp := t.TempDir()
	cfg := filepath.Join(tmp, "config")
	data := filepath.Join(tmp, "state")
	runtime := filepath.Join(tmp, "runtime")
	if err := os.MkdirAll(filepath.Join(cfg, "mssi"), 0o755); err != nil {
		t.Fatal(err)
	}
	config := fmt.Sprintf(`{"device": "%s", "open": ["mesh"], "manual": ["mesh"], `+
		`"scopes": {"#tartu": ["Public"], "#ee": [], "#tallinn": null}}`, addr)
	if err := os.WriteFile(filepath.Join(cfg, "mssi", "config"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}

	master, slave, err := smokeOpenPTY()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin)
	cmd.Env = smokeEnv(cfg, data, runtime)
	cmd.Stdin = slave
	cmd.Stdout = slave
	cmd.Stderr = slave
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	if err := cmd.Start(); err != nil {
		slave.Close()
		master.Close()
		t.Fatal(err)
	}
	slave.Close()

	readCh := make(chan []byte)
	go func() {
		buf := make([]byte, 65536)
		for {
			n, err := master.Read(buf)
			if n > 0 {
				readCh <- append([]byte(nil), buf[:n]...)
			}
			if err != nil {
				close(readCh)
				return
			}
		}
	}()

	var out []byte
	pump := func(d time.Duration) {
		timer := time.NewTimer(d)
		defer timer.Stop()
		for {
			select {
			case chunk, ok := <-readCh:
				if !ok {
					return
				}
				out = append(out, chunk...)
			case <-timer.C:
				return
			}
		}
	}
	snap := func() []byte { return append([]byte(nil), out...) }
	send := func(b []byte, wait time.Duration) {
		_, _ = master.Write(b)
		pump(wait)
	}

	pump(1500 * time.Millisecond)
	start := snap()
	send([]byte("o pub\r"), 500*time.Millisecond)
	pubOpen := snap()
	send([]byte("hello\r"), 600*time.Millisecond)
	sent := snap()
	send([]byte("\x13"), 300*time.Millisecond)
	scopeCycle := snap()
	send([]byte("\x1b`"), 400*time.Millisecond)
	send([]byte("o mesh\r"), 500*time.Millisecond)
	mesh := snap()
	send([]byte("\x04"), 300*time.Millisecond)
	send([]byte("\x1b`"), 400*time.Millisecond)
	pump(3200 * time.Millisecond)
	send([]byte("\x1b2"), 500*time.Millisecond)
	readPub := snap()
	send([]byte("\x1b[9;6u"), 500*time.Millisecond)
	left := snap()
	send([]byte("\x1b[9;5u"), 500*time.Millisecond)
	send([]byte("\x1b[A"), 300*time.Millisecond)
	hist := snap()
	send([]byte("\x04"), 300*time.Millisecond)
	closed := snap()
	send([]byte("o pub\r"), 500*time.Millisecond)
	reopened := snap()
	send([]byte("\x1b`"), 400*time.Millisecond)
	send([]byte("l\r"), 400*time.Millisecond)
	lall := snap()
	send([]byte("o 02\r"), 400*time.Millisecond)
	send([]byte("hey bob\r"), 700*time.Millisecond)
	bob := snap()
	send([]byte("\x1b[101;5u"), 300*time.Millisecond)
	mode := snap()
	send([]byte("\x1b[101;5u"), 300*time.Millisecond)
	reqmode := snap()
	send([]byte("\x1b`"), 400*time.Millisecond)
	send([]byte("o 09\r"), 500*time.Millisecond)
	send([]byte("l\r"), 800*time.Millisecond)
	login := snap()
	send([]byte("s\r"), 400*time.Millisecond)
	status := snap()
	send([]byte("t\r"), 400*time.Millisecond)
	telemetry := snap()
	send([]byte("\x1b`"), 400*time.Millisecond)
	send([]byte("o\r"), 400*time.Millisecond)
	slots := snap()
	send([]byte("zzz\r"), 600*time.Millisecond)
	strict := snap()
	send([]byte("\x1b[101;5u"), 300*time.Millisecond)
	send([]byte("i\r"), 600*time.Millisecond)
	ctlmode := snap()
	send([]byte("\x1b[101;5u"), 300*time.Millisecond)
	send([]byte("\x11"), 400*time.Millisecond)

	waitCh := make(chan error, 1)
	go func() { waitCh <- cmd.Wait() }()
	select {
	case err := <-waitCh:
		if err != nil {
			t.Fatalf("mssi exited with error after ctrl+q: %v", err)
		}
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
		<-waitCh
		t.Fatal("mssi did not exit after ctrl+q")
	}
	_ = master.Close()
	if logPath := os.Getenv("MSSI_SMOKE_LOG"); logPath != "" {
		_ = os.WriteFile(logPath, out, 0o644)
	}

	pubID := strings.ToUpper(hex.EncodeToString(func() []byte {
		s := sha256.Sum256(bytes.Repeat([]byte{0x10}, 16))
		return s[:6]
	}()))
	meshID := strings.ToUpper(hex.EncodeToString(func() []byte {
		s := sha256.Sum256(bytes.Repeat([]byte{0x11}, 16))
		return s[:6]
	}()))
	checks := []struct {
		needle string
		src    []byte
		want   bool
	}{
		{addr, start, true},
		{"fakedev", start, true},
		{strings.ToUpper(hex.EncodeToString(smokePUB)), start, true},
		{"MQTT disconnected", start, false},
		{"INFO link connected", start, true},
		{"INFO mesh companion fakedev", start, true},
		{"INFO mesh 4 contacts", start, true},
		{"INFO mesh 2 channels", start, true},
		{"INFO scope default", start, true},
		{"INFO scope usable #tartu #ee", start, true},
		{"INFO scope known #tallinn", start, true},
		{"INFO mesh 1 cached message", start, true},
		{"2 C Public>", pubOpen, true},
		{"#tartu", pubOpen, true},
		{"hello", sent, true},
		{"#tartu", sent, true},
		{"!#ee", scopeCycle, true},
		{"1 C mesh>", mesh, true},
		{"#ee", mesh, true},
		{"dave cached hello", mesh, true},
		{"hello from the mesh", readPub, true},
		{"carol hello from the mesh", readPub, true},
		{"1 C mesh>", left, true},
		{"2 C Public>", reopened, true},
		{"hello", hist, true},
		{"C  " + pubID, lall, true},
		{"C  " + meshID + "  mesh  MANUAL", lall, true},
		{"U  010101010101  alice", lall, true},
		{"U  020202020202  bob  AABB,CCDD  F", lall, true},
		{"U  030303030303  near  0HOP", lall, true},
		{"R  090909090909  rpt", lall, true},
		{"> l", lall, true},
		{"3 U bob>", bob, true},
		{"AABB,CCDD", bob, true},
		{"3 U bob!", mode, true},
		{"3 U bob#", reqmode, true},
		{"4 R rpt!", login, true},
		{"!login", login, true},
		{"login OK", login, true},
		{"!status", status, true},
		{"batt_mv 4100", status, true},
		{"!telemetry", telemetry, true},
		{"channel1 voltage 4.1", telemetry, true},
		{"C " + meshID + " mesh MANUAL 1", slots, true},
		{"C " + pubID + " Public 2", slots, true},
		{"U 020202020202 bob AABB,CCDD F 3", slots, true},
		{"> o", slots, true},
		{"> ", closed, true},
		{"> zzz", strict, true},
		{"unknown command: zzz", strict, true},
		{"# i", ctlmode, true},
		{"cli says i", ctlmode, true},
	}
	ok := true
	for _, c := range checks {
		hit := smokeHas(c.needle, c.src)
		good := hit == c.want
		word := "has "
		if !c.want {
			word = "no "
		}
		if good {
			t.Logf("PASS %s%s", word, c.needle)
		} else {
			t.Errorf("FAIL %s%s", word, c.needle)
			ok = false
		}
	}

	if ackLine := regexp.MustCompile(`fakedev\s*hey\s*bob\s*A(?:[^A-Za-z]|$)`); !ackLine.MatchString(smokeStrip(bob)) {
		t.Error("FAIL has ACK meta A on hey bob line")
		ok = false
	} else {
		t.Log("PASS has ACK meta A on hey bob line")
	}

	lallTxt := smokeNoSpace(smokeStrip(lall))
	ib := strings.Index(lallTxt, "020202020202bob")
	ia := strings.Index(lallTxt, "010101010101alice")
	orderOk := ib >= 0 && ia >= 0 && ia < ib
	if orderOk {
		t.Log("PASS contacts sorted by name")
	} else {
		t.Error("FAIL contacts sorted by name")
		ok = false
	}

	devKey := hex.EncodeToString(smokePUB)
	psk := strings.Repeat("10", 16)
	histFile := filepath.Join(data, "mssi", smokeMD5(devKey+"prompt"+psk))
	histData, histErr := os.ReadFile(histFile)
	histOk := histErr == nil && strings.Contains(string(histData), "hello")
	if histOk {
		t.Logf("PASS history file %s", histFile)
	} else {
		t.Errorf("FAIL history file %s", histFile)
		ok = false
	}

	cfgInfo, cfgErr := os.Stat(filepath.Join(cfg, "mssi"))
	dataInfo, dataErr := os.Stat(filepath.Join(data, "mssi"))
	runInfo, runErr := os.Stat(filepath.Join(runtime, "mssi"))
	cfgOk := cfgErr == nil && cfgInfo.IsDir() && dataErr == nil && dataInfo.IsDir() &&
		runErr == nil && runInfo.IsDir()
	if cfgOk {
		t.Log("PASS XDG directories created")
	} else {
		t.Error("FAIL XDG directories created")
		ok = false
	}

	tartu := sha256.Sum256([]byte("#tartu"))
	wantSeq := []smokeEvent{
		{"scope", "00" + hex.EncodeToString(tartu[:16])},
		{"sendch", ""},
		{"scope", "00"},
	}
	ev := events.snapshot()
	seqOk := false
	for i := 0; i+len(wantSeq) <= len(ev); i++ {
		match := true
		for j := range wantSeq {
			if ev[i+j] != wantSeq[j] {
				match = false
				break
			}
		}
		if match {
			seqOk = true
			break
		}
	}
	if seqOk {
		t.Log("PASS scoped send uses a temporary device scope override")
	} else {
		t.Errorf("FAIL scoped send uses a temporary device scope override: events=%+v", ev)
		ok = false
	}

	hasCLI := false
	hasZZZCLI := false
	hasLogin := false
	for _, e := range ev {
		switch e.kind {
		case "cli":
			if e.data == "i" {
				hasCLI = true
			}
			if e.data == "zzz" {
				hasZZZCLI = true
			}
		case "login":
			if e.data == "" {
				hasLogin = true
			}
		}
	}
	cliOk := hasCLI && !hasZZZCLI && hasLogin
	if cliOk {
		t.Log("PASS only # mode reaches the companion CLI")
	} else {
		t.Error("FAIL only # mode reaches the companion CLI")
		ok = false
	}

	hasMessages := func(source, needle string) bool {
		path := filepath.Join(data, "mssi", smokeMD5(devKey+"messages"+source))
		b, err := os.ReadFile(path)
		return err == nil && strings.Contains(string(b), needle)
	}
	msgOk := hasMessages(psk, "hello") && hasMessages(strings.Repeat("02", 32), "hey bob")
	if msgOk {
		t.Log("PASS message history files")
	} else {
		t.Error("FAIL message history files")
		ok = false
	}
	if !ok {
		t.Fail()
	}
}
