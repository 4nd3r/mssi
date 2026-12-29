# Logging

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

During startup, each slow read (contacts, channels, cached messages) is shown
as `INFO mesh reading <what>...` and replaced in place by its result when the
read completes.

At the end of the mesh init log (after the channels count), `mssi` sends the host
time to the companion every startup and lets the firmware decide: it accepts it
when the device clock is behind, and refuses with illegal-arg when the device
clock is already current or ahead (silently treated as no sync needed). Other
failures are non-fatal WARNs. `clock synced` is logged only when accepted.

Format is `<LEVEL> <module> message`: the level is bright, the module is dim,
and the message uses the normal foreground.

| level | meaning |
|---|---|
| `INFO` | connection and startup milestones, added/removed contacts (commands and firmware pushes), scope summary, MQTT connection |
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

