// Optional MQTT observer ingestion: subscribe to meshcore/+/+/packets, decrypt
// GRP_TXT packets on paho goroutines, count distinct observers per channel
// message and post observations to the UI loop. Reconnects use their own
// backoff loop.
package main

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/OwlShack/meshcore-go"
	mqtt "github.com/eclipse/paho.mqtt.golang"
)

// mqttEnvelope is the JSON an observer publishes for one heard packet on
// meshcore/{IATA}/{observer pubkey}/packets.
type mqttEnvelope struct {
	Raw       string `json:"raw"` // hex of the raw LoRa packet
	Direction string `json:"direction"`
}

// mqttAddr resolves the observer broker address: MSSI_MQTT always overrides
// the config file when non-empty.
func (a *App) mqttAddr() string {
	if addr := strings.TrimSpace(os.Getenv("MSSI_MQTT")); addr != "" {
		return addr
	}
	if a.scopes != nil {
		return a.scopes.mqtt
	}
	return ""
}

// mqttEndpoint is the broker address with a default 1883 port, so a bare host
// or an IPv6 literal can be given as-is; an explicit port is kept.
func mqttEndpoint(addr string) string {
	if _, _, err := net.SplitHostPort(addr); err != nil {
		return net.JoinHostPort(addr, "1883")
	}
	return addr
}

// StartMQTT subscribes to the observer broker in the background and feeds
// observer counts into the UI loop. It is best effort: a missing broker or a
// dropped connection never affects the radio or the interface.
func (a *App) StartMQTT() {
	addr := a.mqttAddr()
	if addr == "" {
		return
	}
	a.logInfo("mqtt", "connecting to %s", addr)
	addr = mqttEndpoint(addr)
	a.mqttDone = make(chan struct{})
	go a.mqttLoop(addr)
}

// mqttBackoff is the wait before the next connect attempt: a few quick retries
// (2s, 4s, 8s) and then a long interval.
func mqttBackoff(attempt int) time.Duration {
	if attempt <= 3 {
		return time.Duration(1<<attempt) * time.Second
	}
	return 5 * time.Minute
}

// waitMQTTToken waits for a paho token in short slices so stop is observed
// without leaving a detached waiter goroutine behind.
func waitMQTTToken(stop <-chan struct{}, tok mqtt.Token, timeout time.Duration) (ok, stopped bool) {
	deadline := time.Now().Add(timeout)
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return false, false
		}
		wait := remaining
		if wait > 100*time.Millisecond {
			wait = 100 * time.Millisecond
		}
		if tok.WaitTimeout(wait) {
			return true, false
		}
		select {
		case <-stop:
			return false, true
		default:
		}
	}
}

// mqttLoop keeps one broker connection alive, reconnecting with backoff. All
// status changes are logged to the control slot by setMQTTState.
func (a *App) mqttLoop(addr string) {
	defer close(a.mqttDone)
	attempt := 0
	loggedFailure := false // one WARN per outage, not one per backoff attempt
	for {
		lost := make(chan struct{})
		var lostOnce sync.Once
		var stateMu sync.Mutex
		stateLost := false
		opts := mqtt.NewClientOptions().
			AddBroker("tcp://" + addr).
			SetClientID(fmt.Sprintf("mssi-%s-%d", trimKey(a.devKey), os.Getpid())).
			SetAutoReconnect(false).
			SetConnectRetry(false).
			SetConnectTimeout(10 * time.Second).
			SetKeepAlive(30 * time.Second)
		opts.SetConnectionLostHandler(func(_ mqtt.Client, _ error) {
			stateMu.Lock()
			stateLost = true
			stateMu.Unlock()
			lostOnce.Do(func() { close(lost) })
			a.setMQTTState(mqttConnecting, "disconnected")
		})
		client := mqtt.NewClient(opts)

		tok := client.Connect()
		connected, stopped := waitMQTTToken(a.stop, tok, 15*time.Second)
		if stopped {
			client.Disconnect(250)
			return
		}
		if !connected || tok.Error() != nil {
			client.Disconnect(250)
			attempt++
			if !loggedFailure {
				a.setMQTTState(mqttConnecting, "connection failed, retrying")
				loggedFailure = true
			}
			select {
			case <-time.After(mqttBackoff(attempt)):
			case <-a.stop:
				return
			}
			continue
		}

		sub := client.Subscribe("meshcore/+/+/packets", 1, func(_ mqtt.Client, m mqtt.Message) {
			a.mqttPacket(m.Topic(), m.Payload())
		})
		subOK, stopped := waitMQTTToken(a.stop, sub, 15*time.Second)
		if stopped {
			client.Disconnect(250)
			return
		}
		if subErr := sub.Error(); !subOK || subErr != nil {
			reason := "timeout"
			if subErr != nil {
				reason = subErr.Error()
			}
			client.Disconnect(250)
			attempt++
			if !loggedFailure {
				a.setMQTTState(mqttConnecting, "subscribe failed, retrying: "+reason)
				loggedFailure = true
			}
			select {
			case <-time.After(mqttBackoff(attempt)):
			case <-a.stop:
				return
			}
			continue
		}

		attempt = 0
		loggedFailure = false
		stateMu.Lock()
		if !stateLost {
			a.setMQTTState(mqttUp, "")
			a.post(func() { a.logInfo("mqtt", "connected") })
		}
		stateMu.Unlock()
		select {
		case <-lost:
		case <-a.stop:
		}
		client.Disconnect(250)
		attempt = 1
		loggedFailure = true // the loss was already logged
		select {
		case <-time.After(mqttBackoff(attempt)):
		case <-a.stop:
			return
		}
	}
}

func trimKey(key string) string {
	if len(key) > 8 {
		return key[:8]
	}
	return key
}

// mqttObservation is one decoded channel message published by one observer.
type mqttObservation struct {
	key      chanKey
	sender   string
	text     string
	scope    string
	observer string
}

// mqttPacket runs on a paho goroutine: it parses and decrypts the observed
// packet there, so the UI loop only receives a small observation to apply.
func (a *App) mqttPacket(topic string, payload []byte) {
	obs, ok := a.decodeObservedPacket(topic, payload)
	if !ok {
		return
	}
	a.post(func() { a.observeChannelMessage(obs) })
}

// decodeObservedPacket turns one broker message into the channel message it
// carries. Only channel messages can be identified, since only they can be
// decrypted with a channel key we have.
func (a *App) decodeObservedPacket(topic string, payload []byte) (mqttObservation, bool) {
	parts := strings.SplitN(topic, "/", 4)
	if len(parts) != 4 || parts[0] != "meshcore" || parts[3] != "packets" {
		return mqttObservation{}, false
	}
	observer := strings.ToLower(parts[2])
	if len(observer) != 64 {
		return mqttObservation{}, false
	}
	if _, err := hex.DecodeString(observer); err != nil {
		return mqttObservation{}, false
	}

	var env mqttEnvelope
	if json.Unmarshal(payload, &env) != nil || env.Raw == "" || env.Direction != "rx" {
		return mqttObservation{}, false
	}
	raw, err := hex.DecodeString(strings.ReplaceAll(env.Raw, " ", ""))
	if err != nil {
		return mqttObservation{}, false
	}
	pkt, err := meshcore.PacketFromBytes(raw)
	if err != nil || pkt.PayloadType() != meshcore.PayloadTypeGrpTxt {
		return mqttObservation{}, false
	}
	gt, err := meshcore.GroupTextFromBytes(pkt.Payload)
	if err != nil {
		return mqttObservation{}, false
	}
	scope := ""
	if a.scopes != nil {
		scope = a.scopes.scopeOf(pkt)
	}
	for _, ch := range a.channelSnapshot() {
		if len(ch.PSK) == 0 || ch.Hash != gt.ChannelHash {
			continue
		}
		m, err := gt.DecryptStruct(ch.PSK)
		if err != nil {
			continue
		}
		nick, body := splitChannelText(m.Sender, m.Text)
		return mqttObservation{
			key:      chanKey{ch: ch.Idx, ts: m.Timestamp, sender: nick, text: textKey(body)},
			sender:   nick,
			text:     body,
			scope:    scope,
			observer: observer,
		}, true
	}
	return mqttObservation{}, false
}

// observeChannelMessage runs on the UI loop: it counts one distinct observer
// per channel message, shows the message if this radio has not heard it, and
// updates the line when it is already on screen.
func (a *App) observeChannelMessage(obs mqttObservation) {
	if obs.observer == "" {
		return
	}
	a.pruneObservers()
	if a.observers == nil {
		a.observers = make(map[chanKey]map[string]bool)
	}
	if a.observerAt == nil {
		a.observerAt = make(map[chanKey]uint32)
	}
	set := a.observers[obs.key]
	if set == nil {
		set = make(map[string]bool)
		a.observers[obs.key] = set
	}
	newObserver := !set[obs.observer] && len(set) < maxObserversPerKey
	if newObserver {
		set[obs.observer] = true
	}
	a.observerAt[obs.key] = uint32(time.Now().Unix())

	// Our own send: the echo line is identified by channel+timestamp, not by
	// the sender name, since several devices may share the same node name.
	if l := a.sentChan[obs.key]; l != nil {
		if newObserver {
			a.countLineObs(obs, l)
		}
		return
	}

	// Someone else's: attach to the existing line, or show the message right
	// away from the broker view (no hop count: this radio has not heard it).
	rec := a.chanRec(obs.key)
	if rec.scope == "" {
		rec.scope = obs.scope
	}
	src := a.sourceForChannel(obs.key.ch)
	if rec.line == nil {
		// Never suppress broker-only messages by sender name: channel names are
		// unauthenticated and other nodes may share ours. An observation of our
		// own send arriving before its echo can merge/count early; that rare
		// ambiguity is accepted rather than tracking pending sends.
		if i := a.autoBindSource(src); i < 0 && !a.sourceManual(src) {
			a.logWarn("mesh", "no free slot: %s", chatLine(obs.key.ts, obs.sender, obs.text))
		}
		l, merged := a.addMsgSrcMerged(src, &message{
			Timestamp: obs.key.ts,
			Sender:    obs.sender,
			Message:   obs.text,
			Obs:       len(set),
		})
		if l == nil {
			return
		}
		a.attachChanLine(rec, l, merged)
		a.logDebug("mqtt", "new channel=%s sender=%q ts=%d observers=%d text=%q",
			a.channelRef(obs.key.ch), obs.sender, obs.key.ts, len(set), shortText(obs.text))
		a.applyChanRec(rec)
		if merged && newObserver {
			a.countLineObs(obs, l)
		}
		return
	}
	a.applyChanRec(rec)
	if newObserver {
		a.countLineObs(obs, rec.line)
	}
}

// addLineObs adds n MQTT observers to a line and persists the change.
func (a *App) addLineObs(l *line, n int) bool {
	if l == nil || l.msg == nil || n <= 0 {
		return false
	}
	oldRows := a.lineRows(l)
	l.msg.Obs += n
	a.saveSourceMessages(l.owner)
	a.dirty = true
	a.adjustScrolledLineFor(l.owner, l, oldRows)
	return true
}

// countLineObs adds one newly seen observer to a line and logs the update.
func (a *App) countLineObs(obs mqttObservation, l *line) {
	if !a.addLineObs(l, 1) {
		return
	}
	a.logDebug("mqtt", "observers channel=%s sender=%q ts=%d count=%d text=%q",
		a.channelRef(obs.key.ch), obs.sender, obs.key.ts, l.msg.Obs, shortText(obs.text))
}

// observerCount is how many observers published a message so far.
func (a *App) observerCount(key chanKey) int {
	if set := a.observers[key]; set != nil {
		return len(set)
	}
	return 0
}

const (
	maxObserverKeys    = 512
	maxObserversPerKey = 256
)

// pruneObservers forgets observation sets idle longer than ten minutes and
// caps the map by local arrival time, so a busy broker cannot leak memory.
func (a *App) pruneObservers() {
	now := uint32(time.Now().Unix())
	for k := range a.observers {
		if at := a.observerAt[k]; at > 0 && now > at+600 {
			delete(a.observers, k)
			delete(a.observerAt, k)
		}
	}
	for len(a.observers) >= maxObserverKeys {
		var oldest chanKey
		oldestAt := ^uint32(0)
		found := false
		for k := range a.observers {
			at := a.observerAt[k]
			if !found || at < oldestAt {
				oldest, oldestAt, found = k, at, true
			}
		}
		if !found {
			break
		}
		delete(a.observers, oldest)
		delete(a.observerAt, oldest)
	}
}
