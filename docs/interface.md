# Interface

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
<key> <type> <title> [-<scroll>] <mode>
```

| prompt part | meaning |
|---|---|
| `<key>` | slot key (`1`, `Q`, …) |
| `<type>` | dim type letter: `C` channel, `U` user, `R` repeater, `M` room, `S` sensor, `?` unknown |
| `<title>` | channel or contact display name (`1 C #test>`, `3 U bob>`); a missing name falls back to the 12-hex key prefix shown in listings, or `channel:<index>` for an unknown channel index |
| `[-<scroll>]` | appears only while scrolled up (`-12`) |
| `<mode>` | `> ` chat, `# ` command, or `! ` request (see [Input modes and commands](commands.md#input-modes-and-commands)) |

The control slot has no key or title: its prompt is just `> ` or `# `, plus
`-n` when scrolled.

| right-edge indicator | meaning |
|---|---|
| activity keys | unread slots (`2,3`, with control shown as `~`) |
| channel scope | `#tartu`, `!#ee` for a `ctrl+s` session override, or bare `!` when overridden to unscoped |
| contact out-path | `FLOOD` when unknown/reset, `0HOP` for a known zero-hop path, or hop prefixes (`72BBA4,63AE1C`) |

Once more than half the input budget is used, the remaining-bytes counter appears
inline after the cursor (at end `abc 72`, with the cursor on `b` `ab72c`). The
budget is in UTF-8 bytes. Typing stops at the budget, recalled history and
drafts are clamped to fit, and an over-limit line is refused rather than sent.
These budgets are deliberately stricter than the firmware's 160-byte limit so the companion's RX log can still carry repeat and scope metadata for our own messages.

| slot | input budget |
|---|---|
| contact (room, repeater or sensor too) | 153 bytes |
| channel | `153 - len(node name)` bytes (146 for `ES5KVLT`) |

Every data slot (channel and contact, in all modes: chat `> `, command `# `,
request `! `) uses the same line layout:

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
our own plain contact chat lines (companion/user and room server) stay dimmed
until the ACK arrives. Request-mode echoes that expect a reply stay dimmed until
a matching reply arrives. CLI commands, local/no-air requests (`!help`, `!logout`,
non-discovery `!path` forms) and refused requests have no `confirm` list and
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
| `A` | our contact message was ACKed (only own contact messages) | send reply's expected ACK matched by `PUSH_CODE_SEND_CONFIRMED` or an ACK packet in the RX log |
| `<n>o` | MQTT observer count: one per new observer per packet key, including duplicate message occurrences; same observer on same packet key counts once | broker, `direction: rx` only |
| `<n>r` | copies of a channel message this radio heard: received copies start at `1r` from the first copy | RX log; own sends via `sentChan` |
| `<scope>` | region label (`#tartu`, hex transport code) or nothing when unscoped | packet transport code, recomputed per known region |
| `Q` | already in the companion's offline queue when `mssi` connected (startup drain). Messages drained later are live. Rightmost because queued messages usually have no scope | startup `CMD_SYNC_NEXT_MESSAGE` drain |

Observer tracking keeps at most 256 distinct observers per packet key; sets
idle for ten minutes are forgotten.

Only repeats are shown, not hops. For channel messages `1r` means one copy was
heard by this radio and `2r`, `3r`, … count further copies regardless of route;
absent `r` means no RX copy was observed (for example a broker-only message
showing `1o`). Contact repeats require the ECDH private key, so contacts show
only ACK meta.

Dedupe applies to every source type, including chat, request echoes, replies and
local errors. Only consecutive messages with the same sender and content merge;
an intervening message breaks the match. A merge keeps the first line,
timestamp and meta; distinct duplicate timestamps are stored in `dup` up to 8
entries, and repeated sightings of an existing timestamp do not append. Later RX
copies and new observers still update the merged line; the duplicate's own meta
is ignored. Sender timestamps have one-second resolution, so identical
consecutive sends within the same second are indistinguishable from duplicate
copies for `dup`.

Own messages show no meta until at least one of `A`, `<n>r`, `<n>o` or `<n>x`
appears. Own channel messages store their send scope (including the device
default, or nothing when unscoped), so mixed-scope history stays readable and
the scope appears once evidence makes meta visible.

