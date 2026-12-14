# mssi

Terminal client for **MeshCore companion** radios over USB serial or TCP.

`mssi` reads contacts, channels and messages from a companion, shows channel and
DM conversations, sends text, and can follow the same channel traffic on a
MeshCore MQTT observer broker. It is an irssi-like window client:

| feature | behaviour |
|---|---|
| control slot | one slot for commanding the companion, plus 36 data slots selected with `alt`+key |
| slots | channel and DM slots open on demand or when traffic arrives |
| styling | colourless and terminal-native, bold/dim only |

## Build and run

| make target | purpose |
|---|---|
| `make` | build `./mssi` |
| `make test` | unit tests |
| `make race` | tests with the race detector |
| `make smoke` | pty test against a fake companion, no radio needed |
| `make mqtt-test` | opt-in live MQTT test against `mqtt.meshcore.ee` (`MSSI_TEST_MQTT=1`) |
| `make install` | install to `/usr/local/bin/mssi` |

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
| `alt`+slot key | select slot |
| `Tab` / `Shift+Tab` | next / previous non-empty slot (`Ctrl+Tab` / `Ctrl+Shift+Tab` are aliases, and legacy terminals send the same bytes for them) |
| `alt` + backtick | control slot |
| `PgUp` / `PgDn` | scroll the current slot by one screen |
| `Home` / `End` | input cursor to start / end |
| `up` / `down` | prompt history (draft kept) |
| `ctrl+l` | clear the active slot's visible lines. Persisted history stays and is restored on reopen |
| `ctrl+c` | clear the current input line |
| `ctrl+w` | delete the word before the cursor |
| `ctrl+s` | cycle the channel scope (session override) |
| `ctrl+enter` | cycle mode: chat → command → request (DM slots) or app commands ↔ companion CLI (control slot). `ctrl+j` is a compatibility fallback |
| `ctrl+d` | close the current channel/DM slot (unless pinned) |
| `ctrl+q` | quit |
| wheel up / down | lower half of the screen: previous / next non-empty slot. Upper half: scroll the transcript by 5 rows |

The mouse is captured. The wheel scrolls the current transcript by 5 rows in
the upper half of the screen and switches slots in the lower half. The split
follows terminal resizes. Hovering a screen row inverts all rows of that
logical line/message (reverse video, all text one uniform style). Hold **Shift**
while dragging to select terminal text. Holding **Shift** also disables the
hover inversion.

## Control slot commands

Typed in the control slot. In `> ` mode they are app commands and each line is
echoed as `> <line>`. In `# ` mode (`ctrl+enter`) every line goes to the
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

Hovering a listing row inverts it like any other screen row.

## Input modes and commands

`ctrl+enter` cycles the input mode (`ctrl+j` is a compatibility fallback).

| slot | modes | starts in | cycle |
|---|---|---|---|
| room or companion DM | `> ` chat, `! ` request, `# ` command | `> ` | chat → request → command → chat |
| repeater or sensor DM | `! ` request, `# ` command | `! ` | request ↔ command |
| control slot | `> ` app commands, `# ` companion CLI | `> ` | toggle |

| prefix | mode | sends | notes |
|---|---|---|---|
| `> ` | chat | `TXT_TYPE_PLAIN` | chat to companion or post to room. Firmware ACKs it, so `A` and path learning can follow |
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
in the contact's slot when open, else in the control slot, using the same line
layout. Malformed payloads fall back to a raw uppercase hex line. `!info` (`i`)
is local and sends nothing to the companion.

| verb | full name | action | decoded reply |
|---|---|---|---|
| `l` | `login` | login as guest default or explicit password | `login OK` / `login failed` |
| `x` | `logout` | log out | `logout OK` |
| `s` | `status` | fetch repeater/room stats | `name value` lines in firmware field order |
| `t` | `telemetry` | fetch Cayenne-LPP telemetry | sorted `channelN type value` lines (LPP order is not deterministic) |
| `a` | `acl` | fetch repeater ACL (admin) | sorted `<prefix> <role>[ alerts_lo/hi]` |
| `i` | `info` | show locally stored contact fields | `field value` lines: public_key, type, flags, favourite, manual, path, path_len, last_advert, lat, lon, last_mod. Timestamps are `YYYY-MM-DD HH:MM:SS` local time, or `never` for 0 |
| `n` | `neighbours` | fetch neighbours list | `total N` plus `<prefix> heard=Ns snr=XdB` |
| `r` | `regions` | fetch region names | sorted region names, one per line |
| `o` | `owner` | fetch owner info | owner text lines, split on newlines and order preserved |
| `c` | `clock` | fetch clock and features | `clock T`, `features <flags>` |
| `m` | `mma` | fetch min/max/avg for optional `[from_secs] [to_secs]`, defaulting to 3600 and 0 seconds ago | `clock T`, `channelN type min=.. max=.. avg=..` |
| `d` | `discover` | path discovery only, never applies it | `received via <path>`, `replied via <path>` |
| `p` | `path` | explicit contact path control | `path set from <old> to <new>` |


#### Path commands

| command | effect |
|---|---|
| `p` | discover the path and apply the received-via path to the contact |
| `p reset` | reset the contact path to flood |
| `p advert` | apply the cached advert path to the contact |
| `p 0` | set a known zero-hop direct path |
| `p aabb,ccdd` | set explicit hops, same-width 1–3 byte hex hashes |

`p` without arguments runs path discovery and writes the received-via path when
the response arrives. `p advert` fetches the cached advert path with
`CMD_GET_ADVERT_PATH` and applies it the same way. `p reset` sends
`CMD_RESET_PATH`. Setting a path re-reads
the contact with `GetContactByKey` and writes it back with
`CMD_ADD_UPDATE_CONTACT` so other contact fields are preserved. Success is shown
as `path set from <old> to <new>`, for example `path set from FLOOD to 0HOP` or
`path set from 0HOP to AABB,CCDD`. No line is written when the path state does
not change. Path updates learned by firmware (for example from a flooded login
or path return via `PUSH_CODE_PATH_UPDATED`) are shown in the contact slot the
same way. `!discover` (`d`) remains informative only.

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
    "mqtt":   "mqtt.meshcore.ee",
    "open":   ["Public", "#estonia"],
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
| `device` | string | default target when no argument is given. The argument wins. Any serial path works, including stable `/dev/serial/by-id/…` paths across replugging |
| `open` | list of queries | slots opened and pinned at startup, in list order. A slot opens only for a unique match |
| `manual` | list of queries | sources that never open a slot on their own, with no window and no activity. Messages and history are still collected. Open explicitly with `o`, silence with `ctrl+d` |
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

A missing config file is fine. An unreadable or malformed one stops startup with
an error instead of silently falling back to defaults.

## State

State lives under `$XDG_STATE_HOME/mssi` (default `~/.local/state/mssi`). A
state file is named `md5(device_public_key + kind + source)`: kind is `prompt`
(one entry per line) or `messages` (JSON array). Source is the channel PSK, the
contact public key, or the device key for the control slot. The hash hides the
names and keys from a directory listing. Files are `0600` and replaced
atomically. Message JSON:

```json
{"acked":true,"hops":2,"message":"hello","obs":4,"own":true,"queued":true,"reps":3,"scope":"#tartu","sender":"bob","timestamp":1700000000}
```

All fields are flat and declared alphabetically, so marshaled JSON always has a
stable sorted key order. Optional fields are omitted when zero/false/nil.

| JSON field | meaning |
|---|---|
| `acked` | our DM was ACKed |
| `hops` | flood hops heard. Absent = never heard (broker-only), `0` = heard directly |
| `message` | message body text |
| `obs` | distinct MQTT observers that published the message |
| `own` | message we sent (our echo line) |
| `queued` | drained from the companion's offline queue at startup |
| `reps` | copies of our own channel message this radio heard |
| `scope` | region label the message was sent or heard on |
| `sender` | sender nick, contact name, or our node name |
| `timestamp` | Unix seconds: send time for our echo, remote sender time for incoming |

| state item | behaviour |
|---|---|
| prompt draft | kept per slot. Switching away and back restores draft and cursor. Submitting consumes it |
| prompt history | 100 entries per slot, persisted separately from message history |
| message history | 1000 messages per slot, stored as JSON and restored when the slot is opened |
| transcript persistence | every data-slot line: chat, CLI, request inputs (`!login`, `!status`, ...), request replies and local send errors |
| request arguments | persisted as typed, so login passwords appear in message and prompt history |
| control slot | logs and notices are not persisted |
| deleting state | deleting the state directory starts fresh |

## Slots and prompt

```
` 1 2 3 4 5 6 7 8 9 0 Q W E R T Y U I O P A S D F G H J K L Z X C V B N M
```

`` ` `` is the control slot. `alt`+key selects a data slot. Letters display
uppercase but `alt+q` and `alt+Q` are the same slot. Alt-modified keys are for
slot selection only. Ctrl keys are the other controls. Empty and hidden
(`manual`) slots are skipped by slot selection and by
`Ctrl+Tab`/`Ctrl+Shift+Tab`.

The bottom line is the prompt, followed by the input you are typing. A data
slot's prompt is:

```
<key> <title> [-<scroll>] <mode>
```

| prompt part | meaning |
|---|---|
| `<key>` | slot key (`1`, `Q`, …) |
| `<title>` | channel or contact name (`3 bob`). The key prefix is only in listings and prompts for opening |
| `[-<scroll>]` | appears only while scrolled up (`-12`) |
| `<mode>` | `> ` chat, `# ` command, or `! ` request (see Input modes and commands above) |

The control slot has no key or title: its prompt is just `> ` or `# `, plus
`-n` when scrolled.

| right-edge indicator | meaning |
|---|---|
| activity keys | unread slots (`2,3`, with control shown as `~`) |
| channel scope | `#tartu`, or `!#ee` for a `ctrl+s` session override |
| DM out-path | `FLOOD` when unknown/reset, `0HOP` for a known zero-hop path, or hop prefixes (`72BBA4,63AE1C`) |

Once more than half the input budget is used, the remaining-bytes counter appears
inline after the cursor (at end `abc 72`, with the cursor on `b` `ab72c`). The
budget is in UTF-8 bytes. Typing stops at the budget, recalled history and
drafts are clamped to fit, and an over-limit line is refused rather than sent.
See [Design -> input limits] for why these limits are below firmware's 160.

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
and carries what is known. The message text is never dimmed. For a channel
message this radio never heard and that nothing repeated, the observer meta
field (`4o`) is drawn bright and the rest of the meta stays dim. Once there is
evidence it was on the air (hops or repeats), the field dims with the rest.
Hovering a row inverts the whole logical line (all its wrapped rows for a
multiline message) in reverse video with uniform text style.

Messages are sent once. `mssi` never retries a send automatically. To retry,
recall the text with `up` and submit again. Use the meta to judge: if observers
or repeats appeared, it got out. A resend of the exact same text in the same
slot replaces our previous own line at the end of the transcript when that
previous attempt has no repeats, observers or ACK yet, so each attempt gets
fresh meta. If it already had evidence, it stays and the new send is a separate
message.
Other messages received meanwhile keep their order, and late copies or
observations of the replaced attempt are ignored.

## Logging

The control slot receives log lines for connection and background activity:

```
INFO link connecting to /dev/ttyACM0
INFO link connected
INFO mesh companion ES5KVLT 0001...FFFF   (name and full public key)
INFO mesh 23 contacts
INFO mesh 2 channels
INFO mesh clock synced                  (firmware accepts only when device clock is behind/current)
INFO scope default #ee
INFO scope usable unscoped
INFO scope known #tallinn #harjumaa #tartu #tartumaa #lv #fi #se
INFO mesh 3 cached messages
INFO mqtt connecting to mqtt.meshcore.ee
```

At the end of the mesh init log (after the channels count), `mssi` sends the host
time to the companion every startup and lets the firmware decide: it accepts it
when the device clock is behind/current, and refuses with illegal-arg when the
device clock is already ahead (silently treated as no sync needed). Other
failures are non-fatal WARNs. `clock synced` is logged only when accepted.

Format is `<LEVEL> <module> message`: the level is bright, the module is dim,
and the message uses the normal foreground.

| level | meaning |
|---|---|
| `INFO` | connection and startup milestones, scope summary, MQTT connection |
| `WARN` | non-fatal problems, such as a failed clock sync or MQTT disconnect |
| `ERROR` | local errors and failed operations |
| `DEBUG` | verbose internals, enabled by config `debug` or `MSSI_DEBUG` |

`DEBUG` covers send plans, RX-log copies/repeats/ACKs, MQTT observer counts,
deliveries, message-meta updates and message-drain details. DEBUG lines use
`key=value` fields, and channel references carry both the companion slot index
and the name, e.g. `channel=0(Public) sender="bob" ts=… scope=… hops=…`. Every
incoming companion frame is logged as
`rx 0xNN response|push <name> len=N payload=HEX`. Logs are never written to
stderr while the UI owns the screen.

## Design

System-level notes for ~~people~~ clankers changing the code: how the pieces
fit, why non-obvious decisions were made, and reference tables that are
awkward to keep in source comments.

### Reference implementations

When behaviour is unclear, consult these in order before guessing:

1. **meshcore-cli** and its Python `meshcore` library:
   [meshcore-dev/meshcore-cli](https://github.com/meshcore-dev/meshcore-cli)
   (`src/meshcore_cli/meshcore_cli.py`) and
   [meshcore-dev/meshcore_py](https://github.com/meshcore-dev/meshcore_py)
   (`src/meshcore/`: reader, commands, path helpers).
2. **Official MeshCore firmware**:
   [meshcore-dev/MeshCore](https://github.com/meshcore-dev/MeshCore) (companion
   protocol in `examples/companion_radio/MyMesh.cpp`, routing in
   `src/Mesh.cpp`, helpers in `src/helpers/`).

### File map

| file | responsibility |
|---|---|
| `main.go` | target -> transport -> screen -> App -> Init (reads) -> UI loop |
| `transport.go` | argument -> `io.ReadWriteCloser` (serial 115200, TCP port 5000) |
| `link.go` | framed I/O, one request in flight, pushes as events |
| `proto.go` | device operations: init reads, sends, draining, CLI, path refresh |
| `rx.go` | raw RX log: decrypted packets, repeats, scope, hops, ACK packets |
| `mqtt.go` | optional observer broker on paho goroutines |
| `model.go` | App, slots, lines, ordered posted-update queue |
| `ui.go` | UI loop, key handling, slot switching |
| `render.go` | prompt, tones, wrapping, row drawing, scrollback |
| `commands.go` | command dispatch, listings/opening, open/manual config |
| `slots.go` | slot lifecycle and chat/command mode |
| `history.go` | prompt history |
| `scopes.go` | scope labels and `ctrl+s` cycling |
| `mqttstate.go` | MQTT connection state and its WARN log notes |
| `format.go` | timestamps, sorting keys, nick splitting, truncation |
| `input.go` | message byte budget per slot (firmware `MAX_TEXT_LEN`) |
| `request.go` | request mode verbs, login, path commands and reply push handling |
| `log.go` | structured log lines shown in the control slot |
| `messages.go` | message schema and persisted chat history |
| `config.go` | JSON config and scope resolution |
| `paths.go` | XDG dirs, hashed state names, atomic writes |

### Startup

`main` resolves the target (argument, else the config `device` key), opens the
transport, creates the screen and the App. `App.Init` then issues only read
commands: `CMD_APP_START` (self info, retried), `CMD_DEVICE_QUERY` (max
channels), `CMD_GET_CONTACTS`, `CMD_GET_CHANNEL` per index,
`CMD_GET_DEFAULT_FLOOD_SCOPE`. Next it opens the config `open` slots, resolves
`manual` sources (both need contacts/channels) and drains the device's queued
messages. Startup milestones (link, companion identity, contacts/channels,
default scope, cached message count) are logged to the control slot. Only after
`Init` returns does `StartMQTT` run and `Run` enter the UI loop. Channels are
fetched at startup because their PSKs are needed for decryption, but they get no
slot until there is a reason for one.

### Concurrency and ownership

- **The UI goroutine** (`App.Run`) owns every `App` field except the atomic MQTT
  state, and owns all slots, lines and messages. It selects over keyboard events,
  `Link.Events` (radio pushes) and posted closures, and renders only when dirty.
- **Radio helpers** — sends, message draining, path refresh and CLI commands run
  in short-lived goroutines because they wait on the link. They report back
  through `App.post` closures. `Link` serialises requests itself (one in flight)
  so they need no extra locking.
- **MQTT** — paho callbacks parse and decrypt on paho goroutines and post a small
  observation. Reconnects run in a dedicated loop.

`App.post` is an ordered, unbounded FIFO: producers never block and closures run
in submission order. Sends are further serialised by `sendMu` because a channel
send may change the device's flood scope (set → send → clear). The scope decision
is made on the UI goroutine and passed to the send goroutine as a plan, so the
goroutine never reads slot or contact state.

Rule of thumb: background code may read immutable startup state (channels,
contacts, config) and the link. It must not touch slot/UI state. If it needs UI
state, resolve it on the UI goroutine first and pass the result in. No
networking, crypto or file I/O happens on the render path.

### Request/response and pushes

The companion protocol has no request IDs. `Link` therefore allows one request
at a time and matches a response by its code. Everything else is a push.
`PUSH_CODE_LOG_RX_DATA` is droppable under load (it is a high-rate diagnostic
feed). `PUSH_CODE_MSG_WAITING`, message deliveries and ACK confirmations block
until the UI consumes them.

### Contact out-paths

MeshCore contact paths are in the companion's contact record (`CONTACT` /
`NEW_ADVERT` frames. `examples/companion_radio/MyMesh.cpp:174-217`):
`out_path_len == 0xFF` means flood/unknown, `0` means a known zero-hop direct
path, otherwise the top two bits are the hop-hash width minus one (1-3 bytes per
hop) and the low six bits are the hop count. `out_path` holds the hop bytes.
`mssi` mirrors those fields in `contact` (`OutPathLen`, `OutPath`,
`OutPathKnown`) and displays them in the prompt right side and listing tail as
`FLOOD`, `0HOP`, or comma-separated hop hex.

Firmware learning and what `mssi` does with it:

- **Flooded traffic path return** — a flooded packet collects repeater hashes.
  the responder returns a `PATH` payload carrying the route
  (`src/Mesh.cpp:448-474`). `BaseChatMesh::onContactPathRecv` stores it in
  `contact.out_path` and calls `onContactPathUpdated`
  (`src/helpers/BaseChatMesh.cpp:353-360`). The companion emits
  `PUSH_CODE_PATH_UPDATED` (0x81) with the full pubkey
  (`examples/companion_radio/MyMesh.cpp:409-415`) and sends a reciprocal path so
  the responder learns our return route (`MyMesh.cpp:766-778`). A flooded login
  is the usual bootstrap: `ANON_REQ` carries our pubkey, the repeater adds us to
  its ACL (`simple_repeater/MyMesh.cpp:90-128`) and returns the path. `mssi`
  handles 0x81 by fetching the contact with `GetContactByKey`, updating the
  local mirror, and noting `path set from <old> to <new>` in the contact slot
  when the path changed.
- **Path discovery (`!discover`, `CMD_SEND_PATH_DISCOVERY_REQ`)** — the
  companion temporarily forces the request to flood, and the response arrives
  as `PUSH_CODE_PATH_DISCOVERY_RESPONSE` (0x8D) with `out_path` (route from us
  to the node, shown as `received via`) and `in_path` (route the reply took
  back, shown as `replied via`) (`MyMesh.cpp:779-808`). The companion's
  `pending_discovery` branch returns before `BaseChatMesh::onContactPathRecv`,
  so **discovery never stores the path and emits no `PATH_UPDATED`**. `!discover`
  is informative only. `mssi` just prints the two lines.
- **Adverts** — `onAdvertRecv` never updates a contact's `out_path`. It only
  caches the advert path separately (`BaseChatMesh.cpp:122-204`,
  `MyMesh.cpp:358-390`, `CMD_GET_ADVERT_PATH`). `mssi` uses advert paths only
  when explicitly asked with `p advert`, and then writes that path like any
  other manual path change.
- **Manual changes** — `CMD_RESET_PATH` sets `out_path_len = OUT_PATH_UNKNOWN`
  (`MyMesh.cpp:1317-1327`). `CMD_ADD_UPDATE_CONTACT` rewrites the full contact
  including path (`MyMesh.cpp:1328-1341`, parser `:194-217`). Neither emits
  `PATH_UPDATED`, so `mssi` updates its mirror itself after OK. A zero-hop path
  is written with canonical length `0` rather than a hash-width-tagged zero
  count such as `0x80`. Firmware built before commit `3e76161e` stored
  `out_path_len` signed and its `sendAnonReq()` treated that as negative,
  flooding `!owner`/`!regions`/`!clock`.
- **No automatic retries or path resets on sends.** Chat/CLI/request sends use
  the companion's stored path and `mssi` never silently retries or resets. In
  request mode `p` (`!path`) is the explicit user control:
  - `p` runs path discovery and applies the **received-via** (`out`) path to the
    companion contact (`GetContactByKey` → `CMD_ADD_UPDATE_CONTACT`), updating
    the local mirror. `replied via` stays diagnostic.
  - `p reset` sends `CMD_RESET_PATH` and sets the mirror to `FLOOD`.
  - `p 0` sets a known zero-hop path.
  - `p aabb,ccdd` sets explicit hops (same-width 1-3 byte hex hashes, ≤63 hops).
  Success is noted as `path set from <old> to <new>`. `!discover` (`d`) always
  remains informative-only, even if an earlier `p` is still pending.
- **Anon requests (`owner`/`regions`/`clock`)** need a direct route. Repeaters
  only answer them when `packet->isRouteDirect()`
  (`simple_repeater/MyMesh.cpp:584-588`). When the contact path is known `mssi`
  sends the reversed path as the reply path (`BuildAnonRequest`) so the server
  can route its response back. When the path is unknown the companion floods
  and the repeater ignores it. `mssi` does not temporarily rewrite contacts to
  work around this. An anon `IsFlood` SENT reply does not clear the local path
  mirror: pre-`3e76161e` firmware's signed `out_path_len` check also floods
  valid 3-byte-wide paths here.
- **`RESP_CODE_SENT.IsFlood` safety net** — the SENT flag only says whether the
  companion used its stored direct path or flooded. It is not delivery evidence.
  If a SENT reply reports `IsFlood=true` while the local mirror has a known path,
  `mssi` clears the local contact path to `FLOOD` (DEBUG log, no warning). This is
  the only automatic mirror correction. It cannot happen for path discovery
  (deliberately flood-forced), anon requests (`owner`/`regions`/`clock`, see
  above), or legacy 4-byte SENT replies without `HasExtended`. The reverse
  mismatch (local unknown, companion direct) is left alone since the send
  already succeeded direct.

### Slots

- A data slot has a target: a channel (by companion index) or a DM contact (by
  6-byte public-key prefix). Channels and contacts share the dynamic slot pool.
- **Channel slots are created on demand**: on delivery/broker activity, on an
  explicit open, or from the config `open` list, so a many-channel setup stays
  quiet by default.
- **`manual` sources** use a hidden slot (`slot.hidden`): the normal line,
  metadata, observer and history machinery runs, but the slot is skipped by
  navigation and activity until it is explicitly revealed.
- **`open` slots are pinned** and set up before the cached-message drain and
  MQTT start, so early traffic lands in them.
- Each slot owns its prompt history, scroll offset, channel session scope
  override and unsubmitted prompt draft. Switching/focusing copies the draft
  (and cursor) out of the old slot and into the new one. Submitting or closing a
  slot consumes it.
- Mouse hover is a screen row, not a message: `App.hover` stores row+1 (0 =
  none), set by motion events in the chat area. After drawing a hovered row,
  `invertRow` sets Reverse on every cell of that row. The wheel reuses
  `stepSlot`. Keyboard input and terminal focus loss clear the hover.

### Message pipeline

The single identity for a channel message is `chanKey{ch, ts, sender,
textKey(body)}}` — channel, sender timestamp, sender, first 64 bytes of the
body. It is built identically in all four producers:

| producer | what it does |
|---|---|
| **Delivery** | `CMD_SYNC_NEXT_MESSAGE` → `channelMessage`: adds a line or merges into a restored/hidden line, records frame `PathLen` as hops, and fills observers already seen on the broker |
| **RX log** | `PUSH_CODE_LOG_RX_DATA` → `rxLog` → `groupRx` → `groupDecoded`: every copy this radio heard. Own sends are recognised via `sentChan[key]` and counted as repeats, incoming copies contribute the shortest hop count and scope |
| **MQTT observer** | `decodeObservedPacket` → `observeChannelMessage`: shows a broker-only message immediately, counts distinct observer public keys, merges into a restored line (foreign or own) instead of duplicating, and updates it when the radio later delivers it |
| **Our own send** | `send()` creates the echo line and registers it in `sentChan`, so repeats and observers attach to it |

Merging rules:

- A delivery found on screen merges by `chanKey` and keeps the existing text.
- After a restart the RX-log/broker records are empty, so a delivery matches a
  restored line by sender timestamp + sender + text (prefix-tolerant, because the
  companion may truncate). The line keeps its stored text/observers and gains
  the hop count.
- DM retries (a new packet with a changed attempt byte) are folded by timestamp
  + text within the contact slot.
- Messages are never re-sorted: slots append in arrival order, and the sender
  timestamp is displayed and stored. A queued message drained hours later
  appears at the bottom even if its timestamp is older.

### Message meta

Right-aligned on the first wrapped row. Order `A`, `<n>h`, `<n>r`, `<n>o`,
`<scope>`, `Q`.

| field | meaning | source |
|---|---|---|
| `A` | our DM was ACKed | send reply's expected ACK matched by `PUSH_CODE_SEND_CONFIRMED` or an ACK packet in the RX log |
| `<n>h` | flood hops, `0h` = heard directly, absent = never heard by this radio / direct-routed DM | delivery `PathLen`, RX-log copies (shortest wins) |
| `<n>r` | copies of **our own** channel message this radio heard | RX log, matched via `sentChan` |
| `<n>o` | distinct MQTT observers that published the message | broker, `direction: rx` only |
| `<scope>` | region label (`#tartu`, hex transport code) or nothing when unscoped | packet transport code, recomputed per known region |
| `Q` | already in the companion's offline queue when `mssi` connected (startup drain). Messages drained later are live. Rightmost because queued messages usually have no scope | startup `CMD_SYNC_NEXT_MESSAGE` drain |

Our own channel messages store the scope they were sent with (including the
device default, and nothing when unscoped), so history written under mixed
scopes remains readable.

### Input limits

The firmware's absolute text limit is `MAX_TEXT_LEN` = 160 bytes
(`BaseChatMesh.h:8`: `10 * CIPHER_BLOCK_SIZE`), measured with `strlen`, i.e. a
UTF-8 byte budget. That is not enough on its own: our own echo metadata (repeats,
scope/hops) comes from the companion's RX log, which drops raw packets larger
than its 176-byte serial frame. Encrypted payloads are padded to 16-byte blocks,
so a channel message of `5 + len(name) + 2 + text` plaintext jumps from a
167-byte packet to 183 once the text exceeds `153 - len(name)` bytes, and a DM
(`5 + text`) stops fitting at a 155-byte text. `inputLimitFor` therefore uses the
repeat-visible budgets (channels `153 - len(name)`, DMs 153, 0 = none for the
control slot). The phone app uses fixed 140/150 limits for the same reason.

### Scopes

The device's own default flood scope (name + key) is read at startup and is the
fallback label and effective scope for unassigned channels. Received transport
codes are matched against the known regions by recomputing each region's HMAC.

Sending on a channel whose effective scope differs from the device default does:

```
CMD_SET_FLOOD_SCOPE_KEY (transport key, or unscoped)
CMD_SEND_CHANNEL_TXT_MSG
CMD_SET_FLOOD_SCOPE_KEY (clear, restores the device default)
```

Nothing is persisted. `CMD_SET_DEFAULT_FLOOD_SCOPE` is deliberately not used.
`#name` regions derive their key from the name (like the firmware). A `$name`
region's key is not exposed by the companion protocol: it can be configured and
displayed but not resolved, so a send on it is refused (`not sent: scope: cannot
resolve …`) instead of going out with the device default.

### Logging internals

Logs are UI-owned: background goroutines post log closures, so lines are created
on the UI goroutine and live in the control slot. `DEBUG` adds the verbose
message-pipeline hooks (see the Logging section above).

Available debug modules: `link`, `mesh`, `rx`, `ack`, `scope`, `mqtt`, `send`,
`state`, `cli`, `ui`. Use one or more names in config `debug` or `MSSI_DEBUG`
(e.g. `MSSI_DEBUG=mesh,link`). `true`/`1` enables every module.

### Decisions and trade-offs

| decision | rationale |
|---|---|
| **Explicit device writes** | `mssi` only writes when the user asks: sends, login/logout, request commands and path changes. Radio settings and channels are not edited |
| **Sender timestamps only** | matches meshcore-cli, keeps broker and radio copies identical for matching, and keeps history consistent across restarts. A wrong remote clock shows a wrong time |
| **Dynamic channel slots** | opening every configured channel at startup drowns the user in windows. Opening on activity or request keeps the workspace intentional. `manual` collects history without interrupting, `open` keeps chosen slots present |
| **One identity key, four producers** | repeats, observers and scope can only attach correctly if all paths agree on the message key. The first 64 bytes of text handle 1-second timestamp collisions |
| **Terminal-native styling** | bold/dim only, no colours or theme: portable, readable on any terminal and independent of the user's palette |
| **No DM observers/repeats** | those need the ECDH shared secret, i.e. private key export, which `mssi` deliberately does not do |
| **Echo survives a race** | a send in flight while its slot is closed is echoed into a re-opened *hidden* slot. History is not lost and the closed window stays closed |
| **No reconnect** | a dead link logs `link closed` and exits. Reconnection would need a supervisor and state re-init |
| **UI-only logging** | log lines and errors show in the control slot, never stderr while tcell owns the screen. Level and module prefixes distinguish them from chat without colour |

## Testing

Unit tests use `tcell`'s SimulationScreen for rendering and `net.Pipe` fakes for
the protocol. They cover the startup sequence, transport classification,
scopes, listing/opening, message dedupe/persistence, MQTT parsing and the paho
callback path. `-race` is part of the workflow. The pty smoke test
(`smoke.py` — see `make smoke`) drives the real binary against a fake
companion: startup logs, sends, scope set/send/clear, queued messages, DM ACK,
listings, manual/pinned slots, CLI passthrough, history. An opt-in integration
test connects to the real MQTT broker (`make mqtt-test`). The default suite
skips it so tests stay offline. Tests never touch the real XDG directories.

## Known limitations

| area | limitation |
|---|---|
| BLE and reconnect | no BLE and no reconnect. If the link dies the client says `link closed` and exits |
| passwords | no password prompting or saved passwords. Login uses the guest default or an explicit `l <password>` argument |
| DM observers/repeats | need the ECDH private key, which `mssi` does not export |
| DM retries | a DM with no ACK is not retried (sent once, `attempt=0`) |
| path discovery | informational only. `p` applies the received-via path explicitly |
| receive time | no local receive time. The sender timestamp is shown and stored |
| long packets | packets that do not fit the companion's 176-byte serial frame can miss RX-log metadata (scope and repeats) |
| UI | BLE and advert/notification UI are not implemented. Mouse reporting is always on for hover inversion and wheel slot switching, so text selection needs Shift |

## Code review

Review `mssi` against this document and the code. Consult published Go coding guides
(such as the Google Go Style Guide), avoid common pitfalls, do not break
functionality, add tests where needed, document inconsistencies, and check for dead
code, duplication, stale comments and recent-change leftovers. Pay extra attention
to details. `src/README.md` must reflect what the code does. Keep technical
implementation details in code comments and general or user-facing documentation
here, with no duplicated comments between them. Review only first and report
findings before changing code, then work iteratively from small foundational and
style fixes to larger changes.
