# Testing

Unit tests use `tcell`'s SimulationScreen for rendering and `net.Pipe` fakes for
the protocol. They cover the startup sequence, transport classification,
scopes, listing/opening, message dedupe/persistence, MQTT parsing and the paho
callback path. `-race` is part of the workflow. The pty smoke test
(`smoke_test.go`, built with the `smoke` tag — see `make smoke`) drives the
real binary against a fake companion: startup logs, sends, scope set/send/clear,
queued messages, contact ACK, listings, manual/pinned slots, CLI passthrough,
history. The MQTT integration
test replays a captured observer stream from a local fake broker through the
real paho connection path, so it also stays offline. BLE tests use fake BlueZ
objects and notification signals, so they need no Bluetooth hardware or system
bus. Tests never touch the real XDG directories.

