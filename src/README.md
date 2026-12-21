# mssi

Terminal client for **MeshCore companion** radios over USB serial or TCP.

`mssi` reads contacts, channels and messages from a companion, shows channel and
DM conversations, sends text, and can follow the same channel traffic on a
MeshCore MQTT observer broker. It is an irssi-like window client:

| feature | behaviour |
|---|---|
| control slot | one slot for commanding the companion, plus 36 data slots selected with `alt`+key |
| slots | channel and DM slots bind on demand or when non-manual traffic arrives |
| styling | colourless and terminal-native, bold/dim only |

## Build and run

| make target | purpose |
|---|---|
| `make` | build `./mssi` |
| `make test` | unit and integration tests |
| `make race` | tests with the race detector |
| `make smoke` | Go pty smoke test against a fake companion, no radio needed |
| `make install` | install to `/usr/local/bin/mssi` |

Builds and tests use `CGO_ENABLED=0` (pure Go, no C library dependency);
`make race` enables cgo because the race detector requires it.

| invocation | target |
|---|---|
| `mssi` | config `device` key |
| `mssi /dev/serial/by-id/usb-…` | stable serial path |
| `mssi /dev/ttyACM0` | serial companion |
| `mssi 192.168.1.50` | TCP companion, default port 5000 |
| `mssi 192.168.1.50:5000` | TCP companion with explicit port |

BLE addresses are recognised but not implemented.

Built and used only on **Debian Sid (linux/amd64)** with **Go 1.27** and the
**Alacritty** terminal. That is the only platform where `mssi` is built and used by operator
(ES5KVLT). Testing is limited to the daily use. Other operating systems,
architectures and terminal environments are untested.

## Keys

| key | action |
|---|---|
| `alt`+slot key | select slot; pressed again on the active slot, return to the previous slot (no-op if none) |
| `Ctrl+Tab` / `Ctrl+Shift+Tab` | next / previous non-empty slot |
| `alt` + backtick | control slot |
| `PgUp` / `PgDn` | scroll the current slot by one screen |
| `Home` / `End` | input cursor to start / end |
| `up` / `down` | prompt history (draft kept) |
| `ctrl+l` | clear the active slot's visible lines. Persisted history stays and is restored on reopen |
| `ctrl+c` | clear the current input line |
| `ctrl+w` | delete the word before the cursor |
| `ctrl+s` | cycle the channel scope (session override) |
| `ctrl+e` | cycle input mode: chat → request → command (rooms/companions), request ↔ command (repeaters/sensors), or app commands ↔ companion CLI (control) |
| `ctrl+d` | close the current channel/DM slot (unless pinned) |
| `ctrl+q` | quit (SIGTERM quits through the same cleanup path) |

Mouse input is not captured, so native terminal selection and copy/paste work
normally. Scrolling is not supported; see Known limitations below.

## Single instance

Only one `mssi` runs per device target. Runtime files live in
`$XDG_RUNTIME_DIR/mssi` (fallback `/run/user/<uid>/mssi`) as
`md5(device_addr)`, mode `0600`, held under an exclusive `flock` for the
process lifetime with the PID inside. Serial symlinks resolve to the real
device for `device_addr`, so `/dev/serial/by-id/...` and `/dev/ttyACM0` are the
same target; BLE MAC addresses are uppercased and TCP addresses stay as entered. The
original target is still used to open the device and in logs, so a stable
serial path is shown as configured. Starting against a busy device sends
SIGTERM to the running instance and waits up to 5 seconds for it to release
the lock before connecting; failure to exit is an error, never SIGKILL.

## Control slot commands

Typed in the control slot. In `> ` mode they are app commands and each line is
echoed as `> <line>`. In `# ` mode (`ctrl+e`) every line goes to the
companion's own CLI and is echoed as `# <line>`. An unknown `>` command is an
error.

| command | action |
|---|---|
| `l` | list channels and contacts, with open slots showing their key |
| `l <query>` | list entries matching query |
| `lc`, `lu`, `lr`, `lm`, `ls`, `lf` | list one type only |
| `lc <query>` etc. | list that type matching query |
| `o` | list only entries that have an open visible slot |
| `oc`, `ou`, `or`, `om`, `os`, `of` | open-slot list filtered by type |
| `o <query>` | open a channel or contact matching query |
| `oc <query>` etc. | open within a type, e.g. `oc test` |

Type selectors attach to the command without a space. Queries always follow a
space. For example `lr foo` lists repeaters matching `foo`, `l mesh` searches
all entries for `mesh`, and `oc test` opens a channel matching `test`.

| selector | shown as | meaning |
|---|---|---|
| `c` | `C` | channel |
| `u` | `U` | companion / user node |
| `r` | `R` | repeater |
| `m` | `M` | room server |
| `s` | `S` | sensor |
| `f` | `F` | favourite contact flag |

Queries are fuzzy: a case-insensitive substring of the name, or a prefix of the
identifier matched from the first character. Contact identifiers are the 6-byte
public key prefix and channel identifiers the first 6 bytes of `SHA256(PSK)`.
Both are 12 uppercase hex characters, the width meshcore-cli prints. `l` only
lists and requires a query of at least two characters. `o` opens when exactly
one row matches, prints the list when several match, and prints nothing when
none match.

`l` and `o` share one full list of channels and contacts. `o` keeps only entries
that have an open visible slot. `l` sorts case-insensitively with numeric runs
compared by value (`Link 2` before `Link 10`). `o` listings sort by slot key in
keyboard order: number row `1`–`0`, then the QWERTY letter rows.

| row part | meaning |
|---|---|
| `<type> <identifier> <name>` | left columns: row marker, 12-hex identifier, display name |
| `MANUAL` | dim tail marker: configured in `manual` |
| path | dim tail: `FLOOD` when unknown, `0HOP`, or comma-separated hop prefixes |
| `F` | bright tail marker: favourite contact |
| slot key | bright rightmost tail: key of the open visible slot |

## Input modes and commands

`ctrl+e` cycles the input mode.

| slot | modes | starts in | cycle |
|---|---|---|---|
| room or companion DM | `> ` chat, `! ` request, `# ` command | `> ` | chat → request → command → chat |
| repeater or sensor DM | `! ` request, `# ` command | `! ` | request ↔ command |
| control slot | `> ` app commands, `# ` companion CLI | `> ` | toggle |

| prefix | mode | sends | notes |
|---|---|---|---|
| `> ` | chat | `TXT_TYPE_PLAIN` | chat to companion or post to room. ACKed when the target accepts it (companion normally; room server only with a non-guest ACL role), so `A` and path learning can follow |
| `# ` | command | `CLI_COMMAND` to companion, `CLI_DATA` to repeaters, rooms and sensors | CLI text is not ACKed |
| `! ` | request | structured protocol requests | decoded replies arrive asynchronously |

The control slot's `# ` mode is the companion's own CLI (firmware v14+).

### Chat mode

`> ` sends a chat message to a companion or a post to a room.

### Command mode

`# ` sends CLI text to the target.

### Request mode

`! ` sends structured protocol requests to the contact, not text. Typing a
one-letter verb echoes the canonical request name as a uniform slot line with a
`!` prefix, plus any arguments as typed (`l` -> `HH:MM:SS me !login`,
`l secret` -> `HH:MM:SS me !login secret`). Arguments are logged there and in
prompt history. Replies arrive asynchronously as companion pushes and are noted
in the contact's slot using the same line layout. A late reply opens the
contact's slot again and flags it as activity; manual contacts stay in the
background source and show the reply when opened explicitly. Malformed payloads
fall back to a raw uppercase hex line. `!info` (`i`) is local and sends nothing
to the companion.

| verb | full name | action | decoded reply |
|---|---|---|---|
| `l` | `login` | login as guest default or explicit password | `login OK` / `login failed` |
| `x` | `logout` | log out | `logout OK` |
| `s` | `status` | fetch repeater/room stats | `name value` lines in firmware field order |
| `t` | `telemetry` | fetch Cayenne-LPP telemetry | sorted `channelN type value` lines (LPP order is not deterministic) |
| `a` | `acl` | fetch repeater ACL (admin) | sorted `<prefix> <role>[ alerts_lo/hi]` |
| `i` | `info` | show locally stored contact fields | `field value` lines: public_key, type, flags, favourite, manual, path, path_len, last_advert, lat, lon, last_mod. Timestamps are `YYYY-MM-DD HH:MM:SS` local time, or `never` for 0 |
| `n` | `neighbours` | fetch neighbours list with optional 0-based `[offset]` (default 0) | `total N`, then `<index> <name or prefix> <snr>dB` rows in server order; numbering starts at the requested offset, prefixes resolved from contacts when known |
| `r` | `regions` | fetch region names | sorted region names, one per line |
| `o` | `owner` | fetch owner info | owner text lines, split on newlines and order preserved |
| `c` | `clock` | fetch clock | time as `YYYY-MM-DD HH:MM:SS` local time, or `never` for 0 |
| `m` | `mma` | fetch min/max/avg for optional `[from_secs] [to_secs]`, defaulting to 3600 and 0 seconds ago | sorted `channelN type min=.. max=.. avg=..` rows; the `simple_sensor` example reports only channel 1 battery voltage, so normally one row |
| `d` | `discover` | path discovery only, never applies it | `received via <path>`, `replied via <path>` |
| `p` | `path` | explicit contact path control | `path set from <old> to <new>` |

#### Path commands

| command | effect |
|---|---|
| `p` | discover the path and apply the received-via path to the contact |
| `p r` | reset the contact path to flood |
| `p a` | apply the cached advert path to the contact |
| `p 0` | set a known zero-hop direct path |
| `p aabb,ccdd` | set explicit hops, same-width 1–3 byte hex hashes |

`p` without arguments runs path discovery and writes the received-via path when
the response arrives. `p a` fetches the cached advert path with
`CMD_GET_ADVERT_PATH` and applies it the same way. `p r` sends
`CMD_RESET_PATH`. Setting a path re-reads
the contact with `GetContactByKey` and writes it back with
`CMD_ADD_UPDATE_CONTACT` so other contact fields are preserved. Success is shown
as `path set from <old> to <new>`, for example `path set from FLOOD to 0HOP` or
`path set from 0HOP to AABB,CCDD`. No line is written when the path state does
not change. Path updates learned by firmware (for example from a flooded login
or path return via `PUSH_CODE_PATH_UPDATED`) are shown in the contact slot the
same way. `!discover` (`d`) remains informative only.

Path handling stays explicit: `mssi` never retries sends or resets paths automatically. Anon requests (`owner`, `regions`, `clock`) need a direct contact path; with an unknown path the companion floods and repeaters ignore them. If a normal send reports `IsFlood` while the local contact had a known path, the local mirror is cleared to `FLOOD` (DEBUG note only).

#### Login commands

| command | target | password used |
|---|---|---|
| `l` | repeater | guest default: blank (`""`) |
| `l` | room | guest default: `"hello"` (firmware `ROOM_PASSWORD`) |
| `l <password>` | repeater or room | explicit password |

Logging in is never prompted. Only repeaters and rooms accept logins. Other
targets are refused. Passwords appear in the slot transcript and prompt
history.

## Configuration

Configuration is one JSON file, `$XDG_CONFIG_HOME/mssi/config`
(default `~/.config/mssi/config`). An example setup:

```json
{
    "device": "/dev/serial/by-id/usb-meshcore-rs_heltec-t114_F00B4R-if00",
    "mqtt":   "mqtt.example.com",
    "open":   ["Public", "#estonia", "#mssi"],
    "manual": ["#test", "#bot", "#telemetry", "#wardriving"],
    "scopes": {
        "":          ["Public"],
        "#tallinn":  null,
        "#harjumaa": null,
        "#tartu":    null,
        "#tartumaa": null,
        "#lv":       null,
        "#fi":       null,
        "#se":       null
    },
    "debug": false
}
```

In the example `Public` is set to the unscoped `""` scope for DX. The `null`
entries are known-only labels for regions whose traffic occasionally arrives.
`open` and `manual` match channels and contacts by name or identifier, like `o`
(see Control slot commands above).

| key | value | behaviour |
|---|---|---|
| `device` | string | default target when no argument is given. The argument wins. Absolute paths are serial ports, six-octet colon-separated hex MACs are BLE, and anything else is a TCP host with optional port; stable `/dev/serial/by-id/…` paths survive replugging |
| `open` | list of queries | slots opened and pinned at startup, in list order. A slot opens only for a unique match |
| `manual` | list of queries | sources that never open a slot on their own, with no window and no activity. Messages and history are still collected, and no slot key is reserved. Ignored for auto-open when the same entry is also in `open`. Open explicitly with `o`, silence with `ctrl+d` |
| `mqtt` | broker address | observer broker `host[:port]`, default port 1883, anonymous. A non-empty `MSSI_MQTT` environment variable always overrides this value |
| `debug` | bool or string | include `DEBUG` lines in the control-slot log, default off. `true`/`1` enables all modules. A string such as `"mesh"` or `"mesh,mqtt"` limits DEBUG to those modules. Non-empty `MSSI_DEBUG` always overrides this with the same syntax: `0`/`false`/`no`/`off` disables, `1`/`true`/`yes`/`on` enables all, any other value is a module list |
| `scopes` | object | scope key first, then the channels using it by default. See the scope forms below |

| scope form | behaviour |
|---|---|
| `"": ["Public"]` | unscoped scope. Channels listed use no region scope |
| `"#name": ["chan"]` | usable region. Derived from the name and selectable with `ctrl+s` |
| `"#name": null` | known-only label: received traffic is named, but it is not offered for sending. Useful for foreign regions that occasionally reach you |
| `"$name"` | private region marker. Cannot be derived from the name. It can be configured and displayed, but sends to it are refused |
| duplicate name | if the same name is declared both ways, the usable list wins |
| null unscoped | ignored |

Bare names in `scopes` become `#name`. A list, even an empty one, is selectable
with `ctrl+s`.

When an entry matches both `open` and `manual`, `open` wins: the slot opens
pinned at startup and flags activity as usual. The listing still shows the
`MANUAL` marker because the manual config entry remains present.

A missing config file is fine. An unreadable or malformed one stops startup with
an error instead of silently falling back to defaults.

## State

State lives under `$XDG_STATE_HOME/mssi` (default `~/.local/state/mssi`). A
state file is named `md5(device_public_key + kind + source)`: kind is `prompt`
(one entry per line) or `messages` (JSON array). Source is the channel PSK, the
contact public key, or the device key for the control slot. The hash hides the
names and keys from a directory listing. Files are `0600` and replaced
atomically. An unreadable or malformed state file (including an older message
file with a numeric `dup` count) is logged as `WARN`, renamed to
`<file>.YYMMDDHHMM`, and a fresh file is started. State schema changes are not
migrated. Message JSON:

```json
{"ack":true,"confirm":["obs","reps"],"dup":[1700000005],"message":"hello","obs":4,"own":true,"queue":true,"reply":true,"reps":3,"scope":"#tartu","sender":"bob","timestamp":1700000000}
```

All fields are flat and declared alphabetically, so marshaled JSON always has a
stable sorted key order. Optional fields are omitted when zero/false/nil.

| JSON field | meaning |
|---|---|
| `ack` | our DM was ACKed |
| `confirm` | message fields that can confirm this own send; any one clears the unconfirmed dim: `["obs","reps"]` for channel chat, `["ack"]` for plain DM chat, `["reply"]` for reply-capable request echoes; omitted when no confirmation is possible |
| `dup` | list of sender timestamps of additional consecutive identical messages merged into this line; the first occurrence stays in `timestamp`, absent = one occurrence; capped at 8 entries (messages beyond the cap are not counted); another sighting of an already stored timestamp does not append |
| `message` | message body text |
| `obs` | MQTT observer count across message occurrences: each new observer for a packet key adds one; the same observer republishing the same packet key counts once |
| `own` | message we sent (our echo line) |
| `queue` | drained from the companion's offline queue at startup |
| `reply` | our request echo got a matched reply |
| `reps` | copies of a channel message this radio heard: received copies start at 1 from the first copy; absent = no RX copy observed (for example broker-only) |
| `scope` | region label the message was sent or heard on |
| `sender` | sender nick, contact name, or our node name |
| `timestamp` | Unix seconds: send time for our echo, remote sender time for incoming; first timestamp of a merged line |

| state item | behaviour |
|---|---|
| prompt draft | kept per slot. Switching away and back restores draft and cursor. Submitting consumes it |
| prompt history | 100 entries per channel, contact or control slot, persisted separately from message history |
| message history | 1000 messages per channel/contact conversation, stored as JSON and restored when first loaded or opened |
| transcript persistence | every data-slot line: chat, CLI, request inputs (`!login`, `!status`, ...), request replies and local send errors |
| request arguments | persisted as typed, so login passwords appear in message and prompt history |
| control slot | logs and notices are not persisted; the in-memory transcript keeps the newest 2000 lines |
| deleting state | deleting the state directory starts fresh |

## Slots and prompt

```
` 1 2 3 4 5 6 7 8 9 0 Q W E R T Y U I O P A S D F G H J K L Z X C V B N M
```

`` ` `` is the control slot. `alt`+key selects a data slot. Letters display
uppercase but `alt+q` and `alt+Q` are the same slot. Alt-modified keys are for
slot selection only. Ctrl keys are the other controls. Empty slots are skipped
by slot selection and by `Ctrl+Tab`/`Ctrl+Shift+Tab`. Sources in `manual` are
not bound to a slot at all until opened explicitly, so they use no slot key.
Closing a slot resets its input mode and channel scope override.

The bottom line is the prompt, followed by the input you are typing. A data
slot's prompt is:

```
<key> <title> [-<scroll>] <mode>
```

| prompt part | meaning |
|---|---|
| `<key>` | slot key (`1`, `Q`, …) |
| `<title>` | channel or contact name (`3 bob`). Contact prompts use the name only; the 12-hex identifier appears in listings and open queries |
| `[-<scroll>]` | appears only while scrolled up (`-12`) |
| `<mode>` | `> ` chat, `# ` command, or `! ` request (see Input modes and commands above) |

The control slot has no key or title: its prompt is just `> ` or `# `, plus
`-n` when scrolled.

| right-edge indicator | meaning |
|---|---|
| activity keys | unread slots (`2,3`, with control shown as `~`) |
| channel scope | `#tartu`, `!#ee` for a `ctrl+s` session override, or bare `!` when overridden to unscoped |
| DM out-path | `FLOOD` when unknown/reset, `0HOP` for a known zero-hop path, or hop prefixes (`72BBA4,63AE1C`) |

Once more than half the input budget is used, the remaining-bytes counter appears
inline after the cursor (at end `abc 72`, with the cursor on `b` `ab72c`). The
budget is in UTF-8 bytes. Typing stops at the budget, recalled history and
drafts are clamped to fit, and an over-limit line is refused rather than sent.
These budgets are deliberately stricter than the firmware's 160-byte limit so the companion's RX log can still carry repeat and scope metadata for our own messages.

| slot | input budget |
|---|---|
| DM (room, repeater or sensor too) | 153 bytes |
| channel | `153 - len(node name)` bytes (146 for `ES5KVLT`) |

Every data slot (channel and DM, in all modes: chat `> `, command `# `, request
`! `) uses the same line layout:

```
HH:MM:SS name message                                       meta
```

Request echoes, replies and send errors use the same columns (for example
`16:00:39 me !login`, `16:00:39 me !login secret`, `16:00:39 rpt login OK`).
Only the control slot keeps its log/command format. Wrapped continuation rows
hang under the message text
(after `HH:MM:SS name `), so long messages stay one visual block, and a word
longer than a row breaks at the row edge instead of leaving the header alone.
The right-aligned message meta sits on the first row with the timestamp and name
and carries what is known; chat meta is always drawn dim. Our own channel chat
lines stay dimmed as a whole until a repeat or MQTT observer confirms the send;
our own plain DM chat lines (companion/user and room server) stay dimmed until
the ACK arrives. Request-mode echoes that expect a reply stay dimmed until a
matching reply arrives. CLI commands, local/no-air requests (`!info`,
`!logout`, local `!path` forms) and refused requests have no `confirm` list and
are never dimmed.

Messages are sent once. `mssi` never retries a send automatically. To retry,
recall the text with `up` and submit again. Submitting the same text to the
same data slot again within the same Unix second is ignored without feedback:
`Enter` does nothing and the input stays in the prompt — wait for the next
second. A later consecutive resend with the same text merges into the previous
line and increments `<n>x`, staying dimmed until observations or repeats arrive;
if another message arrived in between, the resend stays a separate line.

## Message meta

Right-aligned on the first wrapped row. Order `<n>x`, `<n>o`, `<n>r`,
`<scope>`, `A`, `Q`.

| field | meaning | source |
|---|---|---|
| `<n>x` | consecutive identical messages from the same sender merged into this line (`2x` = two, one plus the number of entries in `dup`), absent = one | consecutive dedupe |
| `A` | our DM was ACKed (only own DMs) | send reply's expected ACK matched by `PUSH_CODE_SEND_CONFIRMED` or an ACK packet in the RX log |
| `<n>o` | MQTT observer count: one per new observer per packet key, including duplicate message occurrences; same observer on same packet key counts once | broker, `direction: rx` only |
| `<n>r` | copies of a channel message this radio heard: received copies start at `1r` from the first copy | RX log; own sends via `sentChan` |
| `<scope>` | region label (`#tartu`, hex transport code) or nothing when unscoped | packet transport code, recomputed per known region |
| `Q` | already in the companion's offline queue when `mssi` connected (startup drain). Messages drained later are live. Rightmost because queued messages usually have no scope | startup `CMD_SYNC_NEXT_MESSAGE` drain |

Observer tracking keeps at most 256 distinct observers per packet key; sets
idle for ten minutes are forgotten.

Hops are no longer shown. For channel messages, `1r` means this radio heard one
copy and `2r`, `3r`, … count further copies, whether direct or flood; absent
`r` means no RX copy was observed by this radio (for example a broker-only
message shown with `1o`). Direct and single-copy flood receptions are therefore
not distinguished. Received and own DM repeats are unavailable without the
ECDH private key, so DMs show only their supported meta (ACK for own DMs).

Dedupe applies to every source type, including channel and DM chat, request
echoes, replies and local errors. Only consecutive messages with the same
sender name and content merge; a message in between breaks the match, so
`A, B, A` stays three lines. A merge keeps the previous line, its first
timestamp and its meta unchanged. The `dup` field holds the distinct sender
timestamps of additional duplicates; another sighting of the first timestamp or
of one already in `dup` (for example restored history plus a radio delivery)
merges without appending, while a different timestamp is appended up to 8
entries. Consecutive identical messages beyond the cap are merged into the line
but not counted in `dup`. The duplicate's own meta is ignored. Later
observations, repeats or replies still update the merged line as they arrive:
each RX copy of a merged duplicate
increments `Nr`, and each new observer of a duplicate packet key increments
`No`; the same observer republishing the same packet key counts once. Sender
timestamps are one-second resolution, so the same sender sending identical
content twice within one second is indistinguishable from another copy of the
same packet for `dup`.

Own messages show no meta until there is at least one of `A`, `<n>r`, `<n>o` or
`<n>x` (ack, heard repeat, MQTT observer or duplicate). Our own channel messages store
the scope they were sent with (including the device default, and nothing when
unscoped), so history written under mixed scopes remains readable and the scope
appears once evidence makes the meta visible.

## Logging

The control slot receives log lines for connection and background activity:

```
INFO link connecting to /dev/ttyACM0
INFO link connected
INFO mesh board Heltec V3
INFO mesh version v1.17.1 (Build: 15 Oct 2026)
INFO mesh companion ES5KVLT 0001...FFFF   (name and full public key)
INFO mesh 23 contacts
INFO mesh 2 channels
INFO mesh clock synced                  (firmware accepts only when device clock is behind)
INFO scope default #ee
INFO scope usable unscoped
INFO scope known #tallinn #harjumaa #tartu #tartumaa #lv #fi #se
INFO mesh 3 cached messages
INFO mqtt connecting to mqtt.example.com
```

At the end of the mesh init log (after the channels count), `mssi` sends the host
time to the companion every startup and lets the firmware decide: it accepts it
when the device clock is behind, and refuses with illegal-arg when the device
clock is already current or ahead (silently treated as no sync needed). Other
failures are non-fatal WARNs. `clock synced` is logged only when accepted.

Format is `<LEVEL> <module> message`: the level is bright, the module is dim,
and the message uses the normal foreground.

| level | meaning |
|---|---|
| `INFO` | connection and startup milestones, contact reloads, scope summary, MQTT connection |
| `WARN` | non-fatal problems, such as a failed clock sync or MQTT disconnect |
| `ERROR` | local errors and failed operations |
| `DEBUG` | verbose internals, enabled by config `debug` or `MSSI_DEBUG` |

`DEBUG` covers send plans, RX-log copies/repeats/ACKs, MQTT observer counts,
deliveries, message-meta updates and message-drain details. DEBUG lines use
`key=value` fields, and channel references carry both the companion slot index
and the name, e.g. `channel=0(Public) sender="bob" ts=… scope=… repeats=…`. Every
incoming companion frame is logged as
`rx 0xNN response|push <name> len=N payload=HEX`. Logs are never written to
stderr while the UI owns the screen.

Available debug modules: `link`, `mesh`, `rx`, `ack`, `scope`, `mqtt`, `send`.

## Testing

Unit tests use `tcell`'s SimulationScreen for rendering and `net.Pipe` fakes for
the protocol. They cover the startup sequence, transport classification,
scopes, listing/opening, message dedupe/persistence, MQTT parsing and the paho
callback path. `-race` is part of the workflow. The pty smoke test
(`smoke_test.go`, built with the `smoke` tag — see `make smoke`) drives the
real binary against a fake companion: startup logs, sends, scope set/send/clear,
queued messages, DM ACK, listings, manual/pinned slots, CLI passthrough,
history. The MQTT integration
test replays a captured observer stream from a local fake broker through the
real paho connection path, so it also stays offline. Tests never touch the real
XDG directories.

## Known limitations

| area | limitation |
|---|---|
| channels and contacts | no UI or command for adding, editing, or removing them. Use [meshcore-cli](https://github.com/meshcore-dev/meshcore-cli) to manage companion channels and contacts; channels and non-advert contact edits need a restart. Advert/delete pushes reload the whole contact list for listings and new opens, but existing slots keep their bound names and history (overwritten or renamed contacts are not reconciled) |
| BLE and reconnect | no BLE and no reconnect. If the link dies the client says `link closed` and exits |
| passwords | no password prompting or saved passwords. Login uses the guest default or an explicit `l <password>` argument |
| DM observers/repeats | need the ECDH private key, which `mssi` does not export |
| DM retries | a DM with no ACK is not retried (sent once, `attempt=0`) |
| path discovery | `d`/`discover` is informational only. `p` discovers and applies the received-via path explicitly |
| receive time | no local receive time. The sender timestamp is shown and stored |
| long packets | packets that do not fit the companion's 176-byte serial frame can miss RX-log metadata (scope and repeats) |
| scrollback | terminal scrollback/mouse-wheel scrolling of the transcript is not supported: `mssi` uses the alternate screen and full-screen redraw. Scroll the transcript with `PgUp`/`PgDn`; native text selection and copy/paste work because mouse input is not captured |
| UI | BLE and advert/notification UI are not implemented |

## Code review

Review `mssi` against this document and the code. Correctness comes first:
prefer a small, clear, correct fix over a clever shortcut, and never trade
correctness for convenience. Consult published Go guidance (Effective Go, the
Google Go Style Guide, Go Code Review Comments), check common Go pitfalls,
preserve existing behavior unless the requested change explicitly changes it,
and never silently widen the scope.

Process:

1. Read the diff and the surrounding code, tests and README sections it
   affects. Verify behavior against the implementation, not comments or
   assumptions.
2. Report findings before editing, ordered by severity: correctness, crash,
   race, data loss or security issues first; behavior regressions, resource or
   memory leaks, unbounded growth and missing tests next; maintainability,
   clarity, style and documentation nits last. For each finding give
   `file:line`, a concrete failure scenario or evidence, and the smallest
   sensible fix. Do not bury correctness issues among style commentary.
3. Ask when intent is ambiguous or when a change affects persisted data,
   protocol behavior, compatibility or user-visible semantics.
4. Fix iteratively from correctness and foundational issues to simplification
   and style. Keep unrelated cleanup out of the change and re-run the relevant
   checks after edits.

Pay particular attention to:

- conciseness and behavior: match `src/README.md`, avoid speculative
  abstractions, hacks, hidden global state, duplicated logic, dead code and
  stale comments; check recent-change leftovers
- errors and boundaries: no silent failures, no panics on malformed, empty or
  truncated input, preserve useful error context, respect limits and caps
- concurrency and ownership: UI state is owned by the UI goroutine; background
  work posts through `updateQueue`; only link/MQTT I/O state is atomic; check
  races, shutdown paths and accidental cross-goroutine access
- persistence and history: JSON schema/key order/`omitempty`, atomic writes,
  permissions, caps, reload/trim/clear behavior, and explicit compatibility
  decisions; avoid accidental data loss
- protocol and state machines: framing and lengths, partial data, request
  tags and timeouts, dedupe/observer/repeat/scope transitions, drain and retry
  idempotence
- UI and terminal behavior: wrapping, narrow widths, right-aligned meta,
  dim/activity state, key handling and scroll behavior
- tests and documentation: add tests for changed behavior and edge cases,
  especially regressions; keep technical details in code comments and
  user-facing behavior in this README, without duplicating comments

Verification before considering a review complete: `make fmt vet test`; also
`make race` and `make smoke` when touching concurrency, protocol, startup, UI
or persistence paths. Treat a cached test result as insufficient when the
change's impact is uncertain.

### Bigger changes

Every bigger change requires a full code review pass after implementation, before
the change is considered done. A change is bigger if it meets any of:

- changes persisted state (message history schema/JSON keys, state files or
  paths, config format, load/trim/clear behavior, compatibility decisions)
- changes the message lifecycle (delivery/ingestion, dedupe, meta fields,
  confirmation/dimming, send echoes, requests/replies, ACK handling, queue
  drain, retries, MQTT observers)
- changes protocol, connection or lifecycle code (transport/link framing,
  startup/shutdown, signals, instance locking, timeouts, companion commands)
- changes concurrency ownership (goroutines, locks, atomics, `updateQueue`, or
  which goroutine owns UI/link/MQTT state)
- changes shared UI behavior (input modes, key handling, rendering/layout/meta/
  wrapping, activity/dim state, or multiple slot types)
- changes build/release or public behavior (Makefile, config/CLI/environment
  defaults, dependencies, CI workflows, release process)
- is large even if locally contained: more than 2 production Go files touched,
  or more than ~100 changed production lines excluding tests, docs and
  generated files; pure mechanical renames with no behavior or schema change
  are excluded

The pass reviews the complete diff and affected surrounding code against this
guidance, reports and fixes findings iteratively, updates tests and
documentation, and re-runs the verification commands.

## Releases

Pushing a signed annotated `v*` tag runs the release workflow: it verifies the
tag signature, tests the tree, builds `mssi-linux-amd64` with its SHA-256
checksum, and publishes a GitHub Release. The tag subject becomes the release
title and the tag body becomes the release notes:

```sh
git tag -s v0.1.0 -m "mssi v0.1.0" -m "- first public release"
git push origin v0.1.0
```
