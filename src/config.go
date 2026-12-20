// Configuration: a small JSON decoder (order-preserving so scopes keep the
// order used by ctrl+s), the scope configuration and scope resolution for
// incoming packets and outgoing sends.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode"

	"github.com/OwlShack/meshcore-go"
)

// parseDebugSpec parses a debug setting: empty/0/false/no/off disables,
// 1/true/yes/on enables all modules, and any other value is a comma/space
// separated list of module names to enable selectively.
func parseDebugSpec(v string) (bool, map[string]bool) {
	v = strings.ToLower(strings.TrimSpace(v))
	switch v {
	case "", "0", "false", "no", "off":
		return false, nil
	case "1", "true", "yes", "on":
		return true, nil
	}
	mods := make(map[string]bool)
	for _, part := range strings.FieldsFunc(v, func(r rune) bool {
		return r == ',' || r == ';' || unicode.IsSpace(r)
	}) {
		if part != "" {
			mods[part] = true
		}
	}
	if len(mods) == 0 {
		return false, nil
	}
	return false, mods
}

// resolveDebug resolves the DEBUG setting: a non-empty MSSI_DEBUG always wins
// over the config file. It returns (all-modules, selected modules).
func resolveDebug(fallbackAll bool, fallbackMods map[string]bool) (bool, map[string]bool) {
	v, ok := os.LookupEnv("MSSI_DEBUG")
	if !ok || strings.TrimSpace(v) == "" {
		return fallbackAll, fallbackMods
	}
	return parseDebugSpec(v)
}

// scopeConfig holds the parsed config: scopes in file order (so ctrl+s keeps
// the configured order), channel default scope assignments, known regions used
// to label incoming HMAC transport codes, and runtime options. A null scope is
// known-only and not selectable; an empty list is selectable with no defaults.
// Bare names are stored as "#name"; "$name" private regions have no derivable
// key. mqtt/device/open/manual/debug come from the same JSON object.
type scopeConfig struct {
	entries   []scopeEntry // scopes in file order
	byChan    map[string]string
	known     []meshcore.Region // one per scope, in file order
	mqtt      string            // observer broker address, e.g. mqtt.example.com
	device    string            // default connection target when no argument is given
	open      []string          // slots opened (and pinned) at startup
	manual    []string          // channels/contacts that never open a slot on activity
	debug     bool              // show all DEBUG log lines in the control slot
	debugMods map[string]bool   // if debug is false, show only these modules
}

type scopeEntry struct {
	name       string   // "", "#name" or "$name"
	channels   []string // default channels; empty for a known-only scope
	selectable bool     // offered by ctrl+s (a JSON list); null = known only
}

// loadScopeConfig reads the JSON config. A missing file is an empty
// configuration; unreadable or malformed files are errors (the config is never
// silently ignored, so a typo cannot quietly change scopes or startup slots).
func loadScopeConfig(path string) (*scopeConfig, error) {
	empty := newScopeConfig()
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return empty, nil
		}
		return empty, fmt.Errorf("%s: %w", path, err)
	}
	c := newScopeConfig()
	if err := c.decode(json.NewDecoder(bytes.NewReader(b))); err != nil {
		return empty, fmt.Errorf("%s: %w", path, err)
	}
	c.resolveScopePrecedence()
	return c, nil
}

// resolveScopePrecedence makes a usable (list) declaration win over a
// known-only (null) one with the same name, regardless of their order in the
// file. Duplicate keys are the only way both can appear; keeping this explicit
// also keeps entries and the known-region list free of losers.
func (c *scopeConfig) resolveScopePrecedence() {
	usable := make(map[string]bool, len(c.entries))
	for _, e := range c.entries {
		if e.selectable {
			usable[e.name] = true
		}
	}
	kept := c.entries[:0]
	for _, e := range c.entries {
		if e.name == "" && !e.selectable {
			continue // null unscoped is meaningless; unscoped is always available
		}
		if !e.selectable && usable[e.name] {
			continue // known-only duplicate of a usable scope
		}
		kept = append(kept, e)
	}
	c.entries = kept

	// Rebuild known regions (deduped, no unscoped) from the surviving entries.
	c.known = c.known[:0]
	seen := make(map[string]bool, len(c.entries))
	for _, e := range c.entries {
		if e.name == "" || seen[e.name] {
			continue
		}
		seen[e.name] = true
		c.known = append(c.known, *meshcore.NewRegion(e.name))
	}
}

func newScopeConfig() *scopeConfig {
	return &scopeConfig{byChan: make(map[string]string)}
}

// decode walks the top-level object, preserving the order of scope keys.
func (c *scopeConfig) decode(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return fmt.Errorf("config: object expected")
	}
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return err
		}
		key, _ := kt.(string)
		switch key {
		case "scopes":
			if err := c.decodeScopes(dec); err != nil {
				return err
			}
		case "mqtt":
			var addr string
			if err := dec.Decode(&addr); err != nil {
				return err
			}
			c.mqtt = strings.TrimSpace(addr)
		case "debug":
			var raw any
			if err := dec.Decode(&raw); err != nil {
				return err
			}
			switch v := raw.(type) {
			case bool:
				c.debug = v
				c.debugMods = nil
			case string:
				c.debug, c.debugMods = parseDebugSpec(v)
			default:
				return fmt.Errorf("config: debug must be bool or string")
			}
		case "device":
			var dev string
			if err := dec.Decode(&dev); err != nil {
				return err
			}
			c.device = strings.TrimSpace(dev)
		case "open", "manual":
			var names []string
			if err := dec.Decode(&names); err != nil {
				return err
			}
			for _, n := range names {
				if n = strings.TrimSpace(n); n == "" {
					continue
				}
				if key == "open" {
					c.open = append(c.open, n)
				} else {
					c.manual = append(c.manual, n)
				}
			}
		default:
			var skip json.RawMessage
			if err := dec.Decode(&skip); err != nil {
				return err
			}
		}
	}
	if err := expectObjectEnd(dec); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		if err == nil {
			return fmt.Errorf("config: trailing data")
		}
		return err
	}
	return nil
}

func expectObjectEnd(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if d, ok := tok.(json.Delim); !ok || d != '}' {
		return fmt.Errorf("config: closing object expected")
	}
	return nil
}

func (c *scopeConfig) decodeScopes(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return fmt.Errorf("config: scopes object expected")
	}
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return err
		}
		name, _ := kt.(string)
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return err
		}
		// A list makes the scope selectable and assigns its channels; null
		// only declares the scope as known (for labelling foreign traffic).
		if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			c.add(name, nil, false)
			continue
		}
		var raws []json.RawMessage
		if err := json.Unmarshal(raw, &raws); err != nil {
			return err
		}
		channels := make([]string, 0, len(raws))
		for _, rc := range raws {
			if bytes.Equal(bytes.TrimSpace(rc), []byte("null")) {
				return fmt.Errorf("config: scope %q channel must be a string", name)
			}
			var ch string
			if err := json.Unmarshal(rc, &ch); err != nil {
				return fmt.Errorf("config: scope %q channel: %w", name, err)
			}
			channels = append(channels, ch)
		}
		c.add(name, channels, true)
	}
	return expectObjectEnd(dec)
}

func (c *scopeConfig) add(name string, channels []string, selectable bool) {
	name = normalizeScope(name)
	c.entries = append(c.entries, scopeEntry{name: name, channels: channels, selectable: selectable})
	if name != "" {
		c.known = append(c.known, *meshcore.NewRegion(name))
	}
	for _, ch := range channels {
		c.byChan[ch] = name
	}
}

// normalizeScope keeps the scope type visible: bare names become "#name".
// Unscoped is the empty string.
func normalizeScope(name string) string {
	name = strings.TrimSpace(name)
	switch {
	case name == "":
		return ""
	case name[0] == '#' || name[0] == '$':
		return name
	default:
		return "#" + name
	}
}

// cycle is the scope rotation order: selectable scopes in file order, with
// unscoped ("") always available. Known-only scopes (declared with null) are
// deliberately excluded: they can name received traffic but not be sent with.
func (c *scopeConfig) cycle() []string {
	if c == nil {
		return []string{""}
	}
	var out []string
	seen := make(map[string]bool)
	for _, e := range c.entries {
		if !e.selectable || seen[e.name] {
			continue
		}
		seen[e.name] = true
		out = append(out, e.name)
	}
	if !seen[""] {
		out = append(out, "")
	}
	return out
}

// scopeOf labels the scope of a received packet: "" for unscoped traffic, the
// known scope name, or the transport code in hex when the region is unknown.
func (c *scopeConfig) scopeOf(pkt *meshcore.Packet) string {
	if !pkt.IsRouteFlood() {
		return ""
	}
	if pkt.IsShare() || !pkt.IsTransport() {
		return ""
	}
	code := pkt.TransportCode1
	if c != nil {
		for i := range c.known {
			r := &c.known[i]
			if r.Key.IsZero() {
				continue
			}
			if r.Key.CalcTransportCode(pkt.PayloadType(), pkt.Payload) == code {
				return r.Name
			}
		}
	}
	return fmt.Sprintf("%04x", code)
}

// channelScope is the scope assigned to a channel in the config, if any.
func (c *scopeConfig) channelScope(channel string) (string, bool) {
	if c == nil {
		return "", false
	}
	sc, ok := c.byChan[channel]
	return sc, ok
}
