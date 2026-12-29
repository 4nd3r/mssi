# State

State lives under `$XDG_STATE_HOME/mssi` (default `~/.local/state/mssi`). A
state file is named `md5(device_public_key + kind + source)`: kind is `prompt`
(one entry per line) or `messages` (JSON array). Source is the channel PSK, the
contact public key, or the device key for the control slot. The hash hides the
names and keys from a directory listing. Files are `0600` and replaced
atomically. An unreadable or malformed state file (including an older message
file with a numeric `dup` count) is logged as `WARN`, renamed to
`<file>.backup`, and a fresh file is started. A later corruption overwrites the
same backup, so there is at most one backup per file. On startup mssi warns
about every backup file in the state directory, so a corrupt file is checked
and removed rather than silently kept. State schema changes are not
migrated. Message JSON:

```json
{"ack":true,"confirm":["obs","reps"],"dup":[1700000005],"message":"hello","obs":4,"own":true,"queue":true,"reply":true,"reps":3,"scope":"#tartu","sender":"bob","timestamp":1700000000}
```

All fields are flat and declared alphabetically, so marshaled JSON always has a
stable sorted key order. Optional fields are omitted when zero/false/nil.

| JSON field | meaning |
|---|---|
| `ack` | our contact message was ACKed |
| `confirm` | evidence fields that can confirm an own send; any one clears the dim: `["obs","reps"]` for channel chat, `["ack"]` for plain contact chat, `["reply"]` for reply-capable request echoes; omitted when none are possible |
| `dup` | sender timestamps of additional consecutive identical messages merged into this line; absent = one occurrence |
| `message` | message body text |
| `obs` | MQTT observer count |
| `own` | message we sent (our echo line) |
| `queue` | drained from the companion's offline queue at startup |
| `reply` | our request echo got a matched reply |
| `reps` | copies of a channel message this radio heard; absent = no RX copy observed |
| `scope` | region label the message was sent or heard on |
| `sender` | sender nick, contact name, or our node name |
| `timestamp` | Unix seconds; first timestamp of a merged line |

| state item | behaviour |
|---|---|
| prompt draft | kept per slot. Switching away and back restores draft and cursor. Submitting consumes it |
| prompt history | 100 entries per channel, contact or control slot, persisted separately from message history |
| message history | 1000 messages per channel/contact conversation, stored as JSON and restored when first loaded or opened |
| transcript persistence | every data-slot line: chat, CLI, request inputs (`!login`, `!status`, ...), request replies and local send errors |
| request arguments | persisted in the transcript, with short `path` subcommands expanded, so login passwords appear in message and prompt history |
| control slot | logs and notices are not persisted; the in-memory transcript keeps the newest 2000 lines |
| deleting state | deleting the state directory starts fresh |

