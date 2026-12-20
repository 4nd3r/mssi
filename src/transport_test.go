package main

import "testing"

func TestClassifyTransport(t *testing.T) {
	cases := []struct {
		arg  string
		want transportKind
	}{
		{"/dev/ttyACM0", transportSerial},
		{"/dev/ttyUSB1", transportSerial},
		{"/tmp/ttyACM0", transportSerial}, // any absolute path is serial
		{"COM7", transportTCP},            // hostname, not a serial path
		{"serial-tty", transportTCP},
		{"mytty.local", transportTCP},
		{"aa:bb:cc:dd:ee:ff", transportBLE},
		{"D0:C8:57:1F:53:91", transportBLE},
		{"D0:C8:57:1F:53", transportTCP}, // not a 6-octet MAC
		{"192.168.1.50", transportTCP},
		{"192.168.1.50:5001", transportTCP},
		{"mqtt.example.com", transportTCP},
	}
	for _, c := range cases {
		if got := classifyTransport(c.arg); got != c.want {
			t.Errorf("classifyTransport(%q) = %v, want %v", c.arg, got, c.want)
		}
	}
}

// TestOpenTransportBLE: recognised but not implemented.
func TestOpenTransportBLE(t *testing.T) {
	if _, err := openTransport("aa:bb:cc:dd:ee:ff"); err == nil {
		t.Fatal("BLE target must return an error")
	}
}
