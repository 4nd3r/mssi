# Configuration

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
(see [Control slot commands](commands.md#control-slot-commands)).

| key | value | behaviour |
|---|---|---|
| `device` | string | default target when no argument is given. The argument wins. Absolute paths are serial ports, six-octet colon-separated hex MACs are already-paired BLE devices, and anything else is a TCP host with optional port; stable `/dev/serial/by-id/…` paths survive replugging |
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

