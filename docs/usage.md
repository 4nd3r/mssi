# Usage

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
| `mssi aa:bb:cc:dd:ee:ff` | BLE companion, already paired with BlueZ |

BLE targets connect through BlueZ over D-Bus on Linux. Pair the companion once
with `bluetoothctl` (or a desktop Bluetooth tool) before starting `mssi`; `mssi`
starts an LE scan for the given MAC and does not pair or prompt for a PIN.

Built and used only on **Debian Sid (linux/amd64)** with **Go 1.27** and
**Alacritty**. Other operating systems, architectures and terminal environments
are untested; testing is limited to daily use by the operator (ES5KVLT).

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
| `ctrl+d` | close the current channel/contact slot (unless pinned) |
| `ctrl+q` | quit from any stage, including connection and startup reads; SIGTERM uses the same path |

## Single instance

Only one `mssi` runs per device target. Runtime files live in
`$XDG_RUNTIME_DIR/mssi` (fallback `/run/user/<uid>/mssi`) as
`md5(device_addr)`, mode `0600`, held under an exclusive `flock` for the process
lifetime with the PID inside. Serial symlinks resolve to the real device for
`device_addr`, so `/dev/serial/by-id/...` and `/dev/ttyACM0` are the same
target; BLE MAC addresses are uppercased and TCP addresses stay as entered. The
original target is still used to open the device and in logs. Starting against
a busy device sends SIGTERM to the running instance and waits up to 5 seconds
for it to release the lock before connecting; failure to exit is an error, never
SIGKILL.

