# Commands

## Control slot commands

Typed in the control slot. In `> ` mode they are app commands and each line is
echoed as `> <line>`; an unknown command is an error. In `# ` mode (`ctrl+e`,
firmware v14+) every line goes to the companion's own CLI and is echoed as
`# <line>`.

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
| `a0` / `af` | send self advert: zero-hop / flood |
| `nc #name` | create hashtag channel, PSK derived from `#name` |
| `nc <PSK> <name>` | create channel with 32-hex-character PSK |
| `nr`, `nu`, `nm`, `ns <pubkey> <name>` | create repeater, user, room or sensor contact |
| `r <query>` | remove a matching channel or contact |
| `rc`, `ru`, `rr`, `rm`, `rs <query>` | remove within a type only |
| `ff <query>` | toggle the favourite flag on a contact |
| `t <path>` | trace a comma-separated path of 1, 2 or 4-byte hop prefixes |
| `h` | show all control-slot commands |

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

`r`/`rX` use the same fuzzy matching as `oX` and require exactly one match;
several matches print the matching rows and nothing is removed. Before a remove
is sent the control slot logs
`INFO mesh removed <channel|user|repeater|room|sensor> <psk|pubkey> <name>`
with the full PSK/pubkey so it can be restored. Successful creates log
`INFO mesh new ...` in the same form; `ff` logs
`INFO mesh set|unset favorite <pubkey> <name>`; adverts log
`INFO mesh sent 0hop|flood advert`. `ff` matches contacts only and also
requires one match. `nc` and `nr`/`nu`/`nm`/`ns` reject names over 31 bytes and
`nr`/`nu`/`nm`/`ns` require a full 64-hex-character public key.

`t` traces through comma-separated public key prefixes of equal width: 1, 2 or
4 bytes per hop. A trailing comma with at least two hops appends the reversed
base path without its last hop, forming the return path so the last repeater
is reached and the result returns through the first hops. For example
`t 1234,abcd,4321,` resolves to `1234,abcd,4321,abcd,1234`; the control-slot
echo shows the resolved path. A single hop, with or without the trailing
comma, sends that one hop only (a trace `ping`).
Trace results print as:

```
A1B2 → 13.25 1234 → 12.50 ABCD → 13.50 A1B2
```

Each hop's SNR precedes its hash, the first and last `A1B2` are the device's
own public key prefix at the same width as the hops, SNRs are dim, and arrows
(including their surrounding spaces) are bright. A missing result logs a
timeout after the companion's suggested timeout plus 20%. Trace output is
control-slot text and is not persisted. Contact paths still support 1-3 byte
hops, but trace flags cannot encode 3-byte hops; this command accepts
meshcore-cli's 1, 2 and 4-byte widths only.

| row part | meaning |
|---|---|
| `<key> <type> <name>` | left columns: 12-hex key prefix, dim type letter, display name |
| `MANUAL` | dim tail marker: configured in `manual` |
| path | dim tail: `FLOOD` when unknown, `0HOP`, or comma-separated hop prefixes |
| `F` | bright tail marker: favourite contact |
| slot key | bright rightmost tail: key of the open visible slot |

## Input modes and commands

`ctrl+e` cycles the input mode.

| slot | modes | starts in | cycle |
|---|---|---|---|
| room or user contact | `> ` chat, `! ` request, `# ` command | `> ` | chat → request → command → chat |
| repeater or sensor contact | `! ` request, `# ` command | `! ` | request ↔ command |
| control slot | `> ` app commands, `# ` companion CLI | `> ` | toggle |

| prefix | mode | sends | notes |
|---|---|---|---|
| `> ` | chat | `TXT_TYPE_PLAIN` | chat to companion or post to room. ACKed when the target accepts it (companion normally; room server only with a non-guest ACL role), so `A` and path learning can follow |
| `# ` | command | `CLI_COMMAND` to companion, `CLI_DATA` to repeaters, rooms and sensors | CLI text is not ACKed |
| `! ` | request | structured protocol requests | decoded replies arrive asynchronously |

### Request mode

`! ` sends structured protocol requests to the contact, not text. Typing a
one-letter verb echoes the canonical request name with a `!` prefix, plus its
arguments (`l` -> `HH:MM:SS me !login`, `l secret` ->
`HH:MM:SS me !login secret`). Short `path` subcommands are expanded in the
echo and transcript (`r` -> `reset`, `a` -> `advert`, `0` -> `0hop`); other
arguments are logged as typed. Arguments are added to prompt history as typed.
Replies arrive asynchronously as companion pushes and use the same line layout.
A late reply opens the contact's slot and flags it as activity; manual contacts
stay in the background source and show the reply when opened explicitly.
Malformed payloads fall back to a raw uppercase hex line. `!help` (`h`) is
local and sends nothing to the companion.

| verb | full name | action | decoded reply |
|---|---|---|---|
| `l` | `login` | login as guest default or explicit password | `login OK` / `login failed` |
| `x` | `logout` | log out | `logout OK` |
| `s` | `status` | fetch repeater/room stats | `name value` lines in firmware field order |
| `t` | `telemetry` | fetch Cayenne-LPP telemetry | sorted `channelN type value` lines (LPP order is not deterministic) |
| `a` | `acl` | fetch repeater ACL (admin only) | sorted `<prefix> <role>[ alerts_lo/hi]` |
| `n` | `neighbours` | fetch neighbours list with optional 0-based `[offset]` (default 0) | `total N`, then `<index> <name or prefix> <snr>dB` rows in server order; numbering starts at the requested offset, prefixes resolved from contacts when known |
| `r` | `regions` | fetch region names | sorted region names, one per line |
| `o` | `owner` | fetch owner info | owner text lines, split on newlines and order preserved |
| `c` | `clock` | fetch clock | time as `YYYY-MM-DD HH:MM:SS` local time, or `never` for 0 |
| `m` | `mma` | fetch min/max/avg for optional `[from_secs] [to_secs]`, defaulting to 3600 and 0 seconds ago | sorted `channelN type min=.. max=.. avg=..` rows; the `simple_sensor` example reports only channel 1 battery voltage, so normally one row |
| `p` | `path` | explicit contact path control | `path set from <old> to <new>` |
| `h` | `help` | show request-mode commands | command list, one per line |

#### Path commands

| command | effect |
|---|---|
| `p` | discover the path and apply the received-via path to the contact |
| `p r` | reset the contact path to flood |
| `p a` | apply the cached advert path to the contact |
| `p 0` | set a known zero-hop direct path |
| `p aabb,ccdd` | set explicit hops, same-width 1–3 byte hex hashes |

Setting a path re-reads the contact (`GetContactByKey`) and writes it back
(`CMD_ADD_UPDATE_CONTACT`) so other fields are preserved. Changes print
`path set from <old> to <new>`; no line is written when the state is unchanged.
Firmware path updates (`PUSH_CODE_PATH_UPDATED`) print the same way.

Path handling is explicit: `mssi` never retries sends or resets paths
automatically. Anon requests (`owner`, `regions`, `clock`) need a direct contact
path; with an unknown path the companion floods and repeaters ignore them. If a
normal send reports `IsFlood` while the local contact had a known path, the
local mirror is cleared to `FLOOD` (DEBUG note only).

#### Login commands

| command | target | password used |
|---|---|---|
| `l` | repeater | guest default: blank (`""`) |
| `l` | room | guest default: `"hello"` (firmware `ROOM_PASSWORD`) |
| `l <password>` | repeater or room | explicit password |

Logging in is never prompted. Only repeaters and rooms accept logins. Other
targets are refused. Passwords appear in the slot transcript and prompt
history.

