#!/usr/bin/env python3
"""Fake MeshCore companion + pty harness to smoke-test mssi."""
import fcntl, os, pty, re, select, shutil, socket, struct, sys, tempfile, termios, threading, time

PORT = int(os.environ.get("MSSI_SMOKE_PORT", "5001"))
BIN = os.environ.get("MSSI_BIN", os.path.join(os.path.dirname(os.path.dirname(os.path.abspath(__file__))), "mssi"))
PUB = bytes(range(32))


def chan_id(idx, name, secret):
    """Mirror of channelID(): the first 6 bytes of SHA256(PSK) in uppercase hex."""
    import hashlib
    return hashlib.sha256(secret).digest()[:6].hex().upper()


PUBLIC_ID = chan_id(0, "Public", b"\x10" * 16)
MESH_ID = chan_id(1, "mesh", b"\x11" * 16)


def frame(payload: bytes) -> bytes:
    return b"\x3e" + struct.pack("<H", len(payload)) + payload


def self_info():
    p = bytes([1, 22, 22]) + PUB + struct.pack("<i", 0) + struct.pack("<i", 0)
    p += b"\x00\x00\x00" + b"\x00" + struct.pack("<I", 869525000) + struct.pack("<I", 250000)
    p += bytes([11, 5]) + b"fakedev"
    return b"\x05" + p


def device_info():
    p = bytes([3, 10, 8]) + b"\x00\x00\x00\x00" + b"2026-01-01\x00\x00" + b"FakeBoard"
    return b"\x0d" + p


def contact(name, seed, flags=0, out_path=b"", zero_hop=False, typ=1):
    key = bytes([seed]) * 32
    path_len = 0xff  # unknown/reset path
    path = b"\x00" * 64
    if zero_hop:
        path_len = 0  # known path with zero hops
    elif out_path:
        path_len = ((2 - 1) << 6) | (len(out_path) // 2)  # 2-byte hop hashes
        path = out_path.ljust(64, b"\x00")
    p = key + bytes([typ, flags, path_len]) + path + name.encode().ljust(32, b"\x00")
    return b"\x03" + p + b"\x00" * 16


def chan_info(idx, name):
    secret = bytes([0x10 + idx]) * 16  # distinct PSK per channel
    return b"\x12" + bytes([idx]) + name.encode().ljust(32, b"\x00") + secret


def chan_msg(text, ch, snr=28, path=0xff):
    ts = int(time.time())
    return b"\x11" + bytes([snr, 0, 0, ch, path, 0]) + struct.pack("<I", ts) + text.encode()


EVENTS = []  # ordered record of interesting commands, for assertions


def handle(cmd: bytes, st: dict) -> list[bytes]:
    c = cmd[0]
    if c == 0x36:  # CMD_SET_FLOOD_SCOPE_KEY
        EVENTS.append(("scope", cmd[1:].hex()))
        return [frame(b"\x00")]
    if c == 0x1A:  # CMD_SEND_LOGIN: answer SENT, then push LOGIN_SUCCESS (admin)
        EVENTS.append(("login", cmd[33:].decode("utf-8", "replace")))
        # perms=3 (admin), prefix of rpt (09x6), server info -> HasServerInfo
        threading.Timer(0.15, lambda: st["conn"].sendall(
            frame(b"\x85\x03" + b"\x09" * 6 + b"\x00\x00\x00\x01"))).start()
        return [frame(b"\x06\x00\x00\x00\x00\x00\x00\x00\x00\x00")]
    if c == 0x05:  # CMD_GET_DEVICE_TIME
        return [frame(b"\x09" + struct.pack("<I", int(time.time())))]
    if c == 0x06:  # CMD_SET_DEVICE_TIME
        return [frame(b"\x00")]
    if c == 0x1B:  # CMD_SEND_STATUS_REQ: answer SENT, then push repeater stats
        EVENTS.append(("status", cmd[1:33].hex()))
        stats = struct.pack("<HHhhIIIIIIIIHhHHII",
            4100, 2, -95, -80, 100, 200, 300, 400, 1, 2, 3, 4, 5, -20, 6, 7, 800, 9)
        threading.Timer(0.15, lambda: st["conn"].sendall(
            frame(b"\x87\x00" + b"\x09" * 6 + stats))).start()
        return [frame(b"\x06\x00\x00\x00\x00\x00\x00\x00\x00\x00")]
    if c == 0x27:  # CMD_SEND_TELEMETRY_REQ: answer SENT, then push telemetry bytes
        EVENTS.append(("telemetry", cmd[4:36].hex()))
        threading.Timer(0.15, lambda: st["conn"].sendall(
            frame(b"\x8b\x00" + b"\x09" * 6 + b"\x01\x74\x01\x9a"))).start()
        return [frame(b"\x06\x00\x00\x00\x00\x00\x00\x00\x00\x00")]
    if c == 0x03:
        EVENTS.append(("sendch", ""))
        return [frame(b"\x00")]  # RESP_CODE_OK, what the firmware really sends
    if c == 0x01:
        return [frame(self_info())]
    if c == 0x16:
        return [frame(device_info())]
    if c == 0x04:
        return [frame(b"\x02" + struct.pack("<I", 2)),
                frame(contact("alice", 1, 0)),
                frame(contact("bob", 2, 1, out_path=bytes.fromhex("aabbccdd"))),
                frame(contact("near", 3, 0, zero_hop=True)),
                frame(contact("rpt", 9, 0, typ=2)),
                frame(b"\x04")]
    if c == 0x1F:
        names = {0: "Public", 1: "mesh"}
        if cmd[1] in names:
            return [frame(chan_info(cmd[1], names[cmd[1]]))]
        return [frame(b"\x01\x02")]
    if c == 0x0A:  # CMD_SYNC_NEXT_MESSAGE
        if st["pending"]:
            return [frame(st["pending"].pop(0))]
        return [frame(b"\x0A")]
    if c == 0x02:  # CMD_SEND_TXT_MSG (DM): reply SENT with an expected ACK
        tag = 0x11223344
        st["ack_tag"] = tag
        st["ack_at"] = time.time() + 0.4
        return [frame(b"\x06\x00" + struct.pack("<I", tag) + struct.pack("<I", 5000))]
    if c == 0x42:  # CMD_RUN_CLI_COMMAND: unknown command forwarded to the node
        text = cmd[1:].decode("utf-8", "replace")
        EVENTS.append(("cli", text))
        return [frame(b"\x1d" + ("cli says " + text).encode())]  # RESP_CODE_CLI_REPLY
    if c == 0x40:  # CMD_GET_DEFAULT_FLOOD_SCOPE: name + 16-byte key
        import hashlib
        key = hashlib.sha256(b"#ee").digest()[:16]
        return [frame(b"\x1c" + b"#ee".ljust(31, b"\x00") + key)]
    return [frame(b"\x01\x06")]


def server(stop: threading.Event):
    s = socket.socket()
    s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    s.bind(("127.0.0.1", PORT))
    s.listen(1)
    s.settimeout(0.5)
    while not stop.is_set():
        try:
            conn, _ = s.accept()
        except socket.timeout:
            continue
        # a message cached on the device before the client connects
        st = {"pending": [chan_msg("dave: cached hello", 1)]}
        buf = b""
        conn.settimeout(0.2)
        st["conn"] = conn
        t0 = time.time()
        queued = False
        while not stop.is_set():
            try:
                d = conn.recv(4096)
                if not d:
                    break
                buf += d
            except socket.timeout:
                pass
            if not queued and time.time() - t0 > 4.0:
                st["pending"].append(chan_msg("carol: hello from the mesh", 0, path=2))
                conn.sendall(frame(b"\x83"))  # PUSH_CODE_MSG_WAITING
                queued = True
            if st.get("ack_tag") and time.time() >= st["ack_at"]:
                tag = st.pop("ack_tag")
                conn.sendall(frame(b"\x82" + struct.pack("<I", tag) + struct.pack("<I", 120)))
            while len(buf) >= 3:
                ln = struct.unpack("<H", buf[1:3])[0]
                if len(buf) < 3 + ln:
                    break
                payload, buf = buf[3:3 + ln], buf[3 + ln:]
                for out in handle(payload, st):
                    conn.sendall(out)
        conn.close()
    s.close()


def strip(b: bytes) -> str:
    t = re.sub(rb"\x1b\[[0-9;?]*[A-Za-z]|\x1b[()][A-Z0-9]|\x1b[=>]", b"", b)
    return re.sub(r"\x1b\[[0-9; ]*q", "", t.decode("utf-8", "replace"))


def has(needle: str, src) -> bool:
    txt = src if isinstance(src, str) else strip(src)
    return needle in txt or needle.replace(" ", "") in re.sub(r"\s+", "", txt)


def main():
    stop = threading.Event()
    threading.Thread(target=server, args=(stop,), daemon=True).start()

    state = tempfile.mkdtemp(prefix="mssi-smoke-")
    cfg = os.path.join(state, "config")
    data = os.path.join(state, "state")
    os.makedirs(os.path.join(cfg, "mssi"), exist_ok=True)
    with open(os.path.join(cfg, "mssi", "config"), "w") as f:
        f.write('{"device": "127.0.0.1:%d", "open": ["mesh"], "manual": ["mesh"], '
                '"scopes": {"#tartu": ["Public"], "#ee": [], "#tallinn": null}}' % PORT)

    pid, mfd = pty.fork()
    if pid == 0:
        env = dict(os.environ, TERM="xterm-256color", LANG="C.UTF-8",
                   XDG_CONFIG_HOME=cfg, XDG_STATE_HOME=data)
        os.execvpe(BIN, [BIN], env)  # no argument: the config "device" key is used
        os._exit(127)
    fcntl.ioctl(mfd, termios.TIOCSWINSZ, struct.pack("<HHHH", 24, 80, 0, 0))

    out = bytearray()

    def pump(sec):
        end = time.time() + sec
        while time.time() < end:
            r, _, _ = select.select([mfd], [], [], 0.1)
            if r:
                try:
                    out.extend(os.read(mfd, 65536))
                except OSError:
                    return

    def send(b, wait=0.5):
        os.write(mfd, b)
        pump(wait)

    pump(1.5)
    start = bytes(out)                  # no channel slots yet
    send(b"o pub\r", 0.5)               # control: open the Public channel (slot 2)
    pub_open = bytes(out)
    send(b"hello\r", 0.6)               # Public: literal send
    sent = bytes(out)
    send(b"\x13", 0.3)                  # Public: ctrl+s scope cycle
    scope_cycle = bytes(out)
    send(b"\x1b`", 0.4)                 # back to control
    send(b"o mesh\r", 0.5)              # focus mesh (opened and pinned at startup)
    mesh = bytes(out)
    send(b"\x04", 0.3)                  # ctrl+d on the pinned channel: ignored
    pinned = bytes(out)
    send(b"\x1b`", 0.4)                 # back to control
    pump(3.2)                           # queued Public message arrives (t+4s)
    pub2 = bytes(out)                    # activity on slot 2 while mesh is focused
    send(b"\x1b2", 0.5)                 # alt+2: read the queued Public message
    read_pub = bytes(out)
    send(b"\x1b[Z", 0.5)               # Ctrl+Shift+Tab (Backtab) -> mesh
    left = bytes(out)
    send(b"\t", 0.5)                   # Ctrl+Tab (legacy Tab) -> Public
    send(b"\x1b[A", 0.3)                # up -> recall "hello" from history
    hist = bytes(out)
    send(b"\x04", 0.3)                  # ctrl+d: close the Public slot
    closed = bytes(out)
    send(b"o pub\r", 0.5)               # reopen it with the generic open (reuses the slot)
    reopened = bytes(out)
    send(b"\x1b`", 0.4)                 # back to control
    send(b"l\r", 0.4)                   # channels + contacts, sorted by name
    lall = bytes(out)
    send(b"o 02\r", 0.4)                # open bob (slot 3)
    send(b"\x1b3", 0.5)                 # alt+3 -> bob
    send(b"hey bob\r", 0.7)             # DM: expect an "A" once the ACK arrives
    bob = bytes(out)
    send(b"\x1b[13;5u", 0.3)              # ctrl+enter: command mode
    mode = bytes(out)
    send(b"\x1b[13;5u", 0.3)              # ctrl+enter: request mode
    reqmode = bytes(out)
    send(b"\x1b`", 0.4)                 # back to control
    send(b"o 09\r", 0.5)                # open the repeater rpt (slot 4)
    send(b"\x1b4", 0.5)                 # alt+4 -> rpt (opens in request mode)
    send(b"l\r", 0.8)                   # login rpt ("" default)
    login = bytes(out)
    send(b"s\r", 0.4)                   # status request -> raw hex reply
    status = bytes(out)
    send(b"t\r", 0.4)                   # telemetry request -> raw hex reply
    telemetry = bytes(out)
    send(b"\x1b`", 0.4)
    send(b"o\r", 0.4)                   # list slots
    slots = bytes(out)
    send(b"zzz\r", 0.6)                 # unknown in ">" mode: local error, not forwarded
    strict = bytes(out)
    send(b"\x1b[13;5u", 0.3)              # ctrl+enter: control slot -> command mode "#"
    send(b"i\r", 0.6)                   # "#" sends everything (even "i") to the node
    ctlmode = bytes(out)
    send(b"\x1b[13;5u", 0.3)              # back to app commands ">"
    send(b"\x11", 0.4)                  # ctrl+q: quit
    try:
        os.waitpid(pid, 0)
    except ChildProcessError:
        pass
    stop.set()
    log_path = os.environ.get("MSSI_SMOKE_LOG", os.path.join(state, "smoke.out"))
    open(log_path, "wb").write(bytes(out))

    checks = [
        ("127.0.0.1:%d" % PORT, start, True), # startup log: link target
        ("fakedev", start, True),        # startup log: companion name
        (PUB.hex().upper(), start, True),# startup log: companion public key
        ("MQTT disconnected", start, False), # no broker configured: no line
        ("INFO link connected", start, True),   # startup log lines
        ("INFO mesh companion fakedev", start, True),
        ("INFO mesh 4 contacts", start, True),
        ("INFO mesh 2 channels", start, True),
        ("INFO scope default", start, True),
        ("INFO scope usable #tartu #ee", start, True),
        ("INFO scope known #tallinn", start, True),
        ("INFO mesh 1 cached message", start, True),
        ("2 Public>", pub_open, True),   # o opened the channel slot
        ("#tartu", pub_open, True),      # scope from the config
        ("hello", sent, True),
        ("#tartu", sent, True),          # scope configured for Public
        ("!#ee", scope_cycle, True),     # ctrl+s override differs from the default
        ("1 mesh>", mesh, True),         # channel opened by the startup drain
        ("#ee", mesh, True),             # unassigned channel: device default scope
        ("dave cached hello", mesh, True),
        ("hello from the mesh", read_pub, True),
        ("carol hello from the mesh", read_pub, True),
        ("2h", read_pub, True),          # hops from the delivered frame
        ("1 mesh>", left, True),
        ("2 Public>", reopened, True),   # closed and reopened channel slot
        ("hello", hist, True),           # prompt history recall
        ("C  " + PUBLIC_ID, lall, True),
        ("C  " + MESH_ID + "  mesh  MANUAL", lall, True),
        ("U  010101010101  alice", lall, True),
        ("U  020202020202  bob  AABB,CCDD  F", lall, True),
        ("U  030303030303  near  0HOP", lall, True),
        ("R  090909090909  rpt", lall, True),
        ("> l", lall, True),             # command echo
        ("3 bob>", bob, True),
        ("AABB,CCDD", bob, True),        # DM prompt: contact out path
        ("A", bob, True),                # DM ACK confirmation
        ("3 bob!", mode, True),   # ctrl+enter: chat -> request
        ("3 bob#", reqmode, True), # ctrl+enter again -> command
        ("4 rpt!", login, True),   # rpt in request mode
        ("!login", login, True),           # canonical request name echoed
        ("login OK", login, True),         # LOGIN_SUCCESS push noted in the slot
        ("!status", status, True),         # status request echo
        ("batt_mv 4100", status, True),    # decoded status name/value line
        ("!telemetry", telemetry, True),   # telemetry request echo
        ("channel1 voltage 4.1", telemetry, True), # decoded telemetry channelN type value line
        ("C " + MESH_ID + " mesh MANUAL 1", slots, True),      # l row with slot key rightmost
        ("C " + PUBLIC_ID + " Public 2", slots, True),  # reopened channel slot
        ("U 020202020202 bob AABB,CCDD F 3", slots, True),# DM row with path + slot key
        ("> o", slots, True),            # command echo
        ("> ", closed, True),            # ctrl+d closed the channel slot
        ("> zzz", strict, True),        # command echo
        ("unknown command: zzz", strict, True), # strict chat mode
        ("# i", ctlmode, True),         # command-mode echo
        ("cli says i", ctlmode, True),  # "i" went to the companion CLI
    ]
    ok = True
    for needle, src, want in checks:
        hit = has(needle, src)
        good = hit == want
        print(("PASS " if good else "FAIL ") + ("has " if want else "no ") + needle)
        ok = ok and good

    lall_txt = re.sub(r"\s+", "", strip(lall))
    ib = lall_txt.find("020202020202bob")
    ia = lall_txt.find("010101010101alice")
    order_ok = ib >= 0 and ia >= 0 and ia < ib
    print(("PASS " if order_ok else "FAIL ") + "contacts sorted by name")
    ok = ok and order_ok

    import hashlib
    dev_key = PUB.hex()
    psk = "10" * 16
    hist_name = hashlib.md5((dev_key + "prompt" + psk).encode()).hexdigest()
    hist_file = os.path.join(data, "mssi", hist_name)
    hist_ok = os.path.exists(hist_file) and "hello" in open(hist_file).read()
    print(("PASS " if hist_ok else "FAIL ") + "history file " + hist_file)
    ok = ok and hist_ok

    cfg_ok = os.path.isdir(os.path.join(cfg, "mssi")) and os.path.isdir(os.path.join(data, "mssi"))
    print(("PASS " if cfg_ok else "FAIL ") + "XDG directories created")
    ok = ok and cfg_ok

    import hashlib
    tartu = hashlib.sha256(b"#tartu").digest()[:16]
    want = [("scope", "00" + tartu.hex()), ("sendch", ""), ("scope", "00")]
    seq_ok = False
    for i in range(len(EVENTS) - len(want) + 1):
        if EVENTS[i:i + len(want)] == want:
            seq_ok = True
            break
    print(("PASS " if seq_ok else "FAIL ") + "scoped send uses a temporary device scope override")
    ok = ok and seq_ok

    cli_ok = ("cli", "i") in EVENTS and ("cli", "zzz") not in EVENTS and ("login", "") in EVENTS
    print(("PASS " if cli_ok else "FAIL ") + "only # mode reaches the companion CLI")
    ok = ok and cli_ok

    def has_messages(source, needle):
        name = hashlib.md5((PUB.hex() + "messages" + source).encode()).hexdigest()
        path = os.path.join(data, "mssi", name)
        return os.path.exists(path) and needle in open(path).read()

    msg_ok = has_messages("10" * 16, "hello") and has_messages("02" * 32, "hey bob")
    print(("PASS " if msg_ok else "FAIL ") + "message history files")
    ok = ok and msg_ok
    sys.exit(0 if ok else 1)


main()
