package main

import (
	"os"
	"strings"
	"testing"
	"time"
)

// TestMQTTIntegration connects to a real observer broker. It is opt-in so the
// normal test suite stays offline; run it with:
//
//	MSSI_TEST_MQTT=1 go test -run MQTTIntegration -v
func TestMQTTIntegration(t *testing.T) {
	const broker = "mqtt.meshcore.ee"
	if os.Getenv("MSSI_TEST_MQTT") == "" {
		t.Skip("set MSSI_TEST_MQTT=1 to connect to " + broker)
	}

	app := testApp()
	app.devKey = strings.Repeat("ab", 32)
	app.scopes = &scopeConfig{mqtt: broker}
	app.StartMQTT()
	if app.mqttDone == nil {
		t.Fatal("StartMQTT did not start the loop")
	}

	deadline := time.After(30 * time.Second)
	for app.mqtt.Load() != mqttUp {
		select {
		case <-app.updates.wake:
			for _, f := range app.updates.take() {
				f()
			}
		case <-deadline:
			t.Fatalf("did not connect to %s; log:\n%s",
				broker, strings.Join(app.slots[0].texts(), "\n"))
		}
	}

	logged := strings.Join(app.slots[0].texts(), "\n")
	if !strings.Contains(logged, "INFO mqtt connecting to "+broker) ||
		!strings.Contains(logged, "INFO mqtt connected") {
		t.Fatalf("connection not logged:\n%s", logged)
	}

	app.Stop()
	select {
	case <-app.mqttDone:
	case <-time.After(20 * time.Second):
		t.Fatal("MQTT loop did not stop after Stop")
	}
}
