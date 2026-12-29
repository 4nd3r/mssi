# Known limitations

| area | limitation |
|---|---|
| channels and contacts | add/remove channels and contacts with `nc`, `nr`/`nu`/`nm`/`ns` and `r`/`rX`, and toggle favourite with `ff`. There is no UI or command for editing names, keys, types or other fields; use [meshcore-cli](https://github.com/meshcore-dev/meshcore-cli). Contact advert/delete pushes update that one contact (a pubkey-only advert for an unknown key fetches it); existing slots keep their names and history (overwritten or renamed contacts are not reconciled). When the device contact table is full and overwrite-oldest is off, the newcomer is kept in mssi's list but a WARN names it: the radio does not store it |
| BLE pairing and device selection | `mssi` connects only to the specified already-paired MAC; it does not list or select devices, pair or handle PINs. Pair with `bluetoothctl` first |
| reconnect | no reconnect and no advert/notification UI. If the link dies the client logs `link closed` and exits |
| Contact observers/repeats | need the ECDH private key, which `mssi` does not export |
| receive time | no local receive time. The sender timestamp is shown and stored |
| long packets | packets that do not fit the companion's 176-byte serial frame can miss RX-log metadata (scope and repeats) |
| scrollback | terminal scrollback and mouse-wheel scrolling are not supported: `mssi` uses the alternate screen and full-screen redraw. Use `PgUp`/`PgDn` to scroll the transcript. Mouse input is not captured, so native terminal selection and copy/paste work normally |

