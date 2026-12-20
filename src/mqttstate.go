// MQTT connection state: the atomic state recorded for tests/inspection and
// the WARN log lines for connection problems (connected is logged by mqttLoop).
package main

// MQTT connection states: trying/connected. Logging does not distinguish an
// initial connection from a reconnection.
const (
	mqttConnecting int32 = iota
	mqttUp
)

// setMQTTState records the broker state and logs a note when text is non-empty.
// It may be called from MQTT goroutines, so the log goes through a.post.
func (a *App) setMQTTState(state int32, text string) {
	a.mqtt.Store(state)
	if text == "" {
		return
	}
	a.post(func() { a.logWarn("mqtt", "%s", text) })
}
