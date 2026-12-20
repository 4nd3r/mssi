package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/OwlShack/meshcore-go"
)

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config")
	writeFile(t, path, body)
	return path
}

func TestLoadConfig(t *testing.T) {
	path := writeConfig(t, `{"scopes": {
		"": ["Public"],
		"#tartu": ["#tartu", "KVLT"],
		"#tallinn": []
	}}`)
	cfg := mustConfig(t, path)

	if sc, ok := cfg.channelScope("Public"); !ok || sc != "" {
		t.Errorf("Public = %q, want unscoped", sc)
	}
	if sc, ok := cfg.channelScope("#tartu"); !ok || sc != "#tartu" {
		t.Errorf("#tartu = %q, want #tartu", sc)
	}
	if sc, ok := cfg.channelScope("KVLT"); !ok || sc != "#tartu" {
		t.Errorf("KVLT = %q, want #tartu", sc)
	}
	if _, ok := cfg.channelScope("mesh"); ok {
		t.Errorf("mesh should have no scope assignment")
	}

	// Order is preserved for ctrl+s cycling, and unscoped is always available.
	if got := cfg.cycle(); len(got) != 3 || got[0] != "" || got[1] != "#tartu" || got[2] != "#tallinn" {
		t.Errorf("cycle = %v", got)
	}
}

func TestLoadConfigMQTT(t *testing.T) {
	cfg := mustConfig(t, writeConfig(t, `{"mqtt": "mqtt.example.com", "scopes": {"": ["Public"]}}`))
	if cfg.mqtt != "mqtt.example.com" {
		t.Errorf("mqtt = %q", cfg.mqtt)
	}
	if sc, ok := cfg.channelScope("Public"); !ok || sc != "" {
		t.Errorf("scopes lost when mqtt is present: %q", sc)
	}
}

func TestLoadConfigChannelWithSpaces(t *testing.T) {
	cfg := mustConfig(t, writeConfig(t, `{"scopes": {"#tartu": ["My Channel", "KVLT"]}}`))
	if sc, ok := cfg.channelScope("My Channel"); !ok || sc != "#tartu" {
		t.Errorf("quoted channel = %q, want #tartu", sc)
	}
	if sc, ok := cfg.channelScope("KVLT"); !ok || sc != "#tartu" {
		t.Errorf("KVLT = %q, want #tartu", sc)
	}
}

func TestLoadConfigScopeOnly(t *testing.T) {
	cfg := mustConfig(t, writeConfig(t, `{"scopes": {"#ee": [], "#fi": []}}`))
	if len(cfg.known) != 2 {
		t.Fatalf("known = %v, want #ee and #fi", cfg.known)
	}
	if got := cfg.cycle(); len(got) != 3 || got[2] != "" {
		t.Errorf("cycle = %v, want the two scopes then *", got)
	}
}

func TestLoadConfigNormalizesScopeNames(t *testing.T) {
	cfg := mustConfig(t, writeConfig(t, `{"scopes": {"tartu": ["KVLT"], "$private": [], "$other": []}}`))
	if sc, ok := cfg.channelScope("KVLT"); !ok || sc != "#tartu" {
		t.Errorf("bare scope = %q, want #tartu", sc)
	}
	var names []string
	for _, r := range cfg.known {
		names = append(names, r.Name)
	}
	if len(names) != 3 || names[0] != "#tartu" || names[1] != "$private" || names[2] != "$other" {
		t.Errorf("known = %v", names)
	}
	if got := normalizeScope("tallinn"); got != "#tallinn" {
		t.Errorf("normalizeScope(tallinn) = %q", got)
	}
	if got := normalizeScope("#tallinn"); got != "#tallinn" {
		t.Errorf("normalizeScope(#tallinn) = %q", got)
	}
	if got := normalizeScope("$secret"); got != "$secret" {
		t.Errorf("normalizeScope($secret) = %q", got)
	}
	if got := normalizeScope("*"); got != "#*" {
		t.Errorf("normalizeScope(*) = %q, want the bare-name form", got)
	}
}

func TestLoadConfigMalformed(t *testing.T) {
	cfg, err := loadScopeConfig(writeConfig(t, `{not json`))
	if err == nil {
		t.Fatal("malformed config must return an error")
	}
	if len(cfg.known) != 0 || len(cfg.byChan) != 0 || len(cfg.entries) != 0 {
		t.Fatalf("failed config must be empty: %+v", cfg)
	}
	// An unreadable path (here: a directory) is an error too, with the path.
	dir := t.TempDir()
	if _, err := loadScopeConfig(dir); err == nil || !strings.Contains(err.Error(), dir) {
		t.Fatalf("unreadable config error = %v, want it to name %q", err, dir)
	}
	cfg = mustConfig(t, writeConfig(t, `{"other": 1}`))
	if len(cfg.known) != 0 || len(cfg.byChan) != 0 {
		t.Fatalf("config without scopes must be empty: %+v", cfg)
	}
	if got := cfg.cycle(); len(got) != 1 || got[0] != "" {
		t.Fatalf("cycle = %v, want [*]", got)
	}
}

func TestLoadConfigRejectsTrailingData(t *testing.T) {
	for _, body := range []string{
		`{} {}`,
		`{"device": "a"} []`,
		`{"scopes": {}} true`,
		`{"device": "a"} garbage`,
	} {
		if _, err := loadScopeConfig(writeConfig(t, body)); err == nil {
			t.Errorf("config %q must be rejected", body)
		}
	}
	cfg := mustConfig(t, writeConfig(t, "{\"device\": \"x\"}\n\t "))
	if cfg.device != "x" {
		t.Fatalf("device = %q, want x", cfg.device)
	}
}

func TestLoadConfigRejectsNullChannel(t *testing.T) {
	if _, err := loadScopeConfig(writeConfig(t, `{"scopes": {"#x": [null]}}`)); err == nil {
		t.Fatal("null channel entry must be rejected")
	}
}

func TestLoadConfigMissing(t *testing.T) {
	cfg := mustConfig(t, filepath.Join(t.TempDir(), "nope"))
	if len(cfg.known) != 0 || len(cfg.byChan) != 0 {
		t.Fatalf("missing file must give an empty config: %+v", cfg)
	}
}

func scopedPacket(t *testing.T, psk []byte, hash byte, ts uint32, sender, text string, hops int, region *meshcore.Region) *meshcore.Packet {
	t.Helper()
	gt, err := (&meshcore.GroupTextPayload{Timestamp: ts, Sender: sender, Text: text}).Encrypt(hash, psk)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := gt.ToBytes()
	if err != nil {
		t.Fatal(err)
	}
	pkt := &meshcore.Packet{
		Header:     meshcore.MakeHeader(meshcore.RouteTypeFlood, meshcore.PayloadTypeGrpTxt, 0),
		PathLength: meshcore.MakePathLen(1, uint8(hops)),
		Path:       make([]byte, hops),
		Payload:    payload,
	}
	if region != nil {
		pkt.SetScope(region)
	}
	return pkt
}

func TestScopeOfPacket(t *testing.T) {
	psk := []byte("0123456789abcdef")
	ch, _ := meshcore.NewChannelFromPSK("KVLT", psk)
	cfg := mustConfig(t, writeConfig(t, `{"scopes": {"#tartu": [], "#other": []}}`))

	tartu := meshcore.NewRegion("#tartu")
	pkt := scopedPacket(t, psk, ch.Hash, 100, "bob", "hi", 2, tartu)
	if got := cfg.scopeOf(pkt); got != "#tartu" {
		t.Errorf("scoped packet = %q, want #tartu", got)
	}

	// A scope we know nothing about shows its transport code.
	secret := meshcore.NewRegion("#secret")
	pkt = scopedPacket(t, psk, ch.Hash, 101, "bob", "hi", 1, secret)
	if got := cfg.scopeOf(pkt); len(got) != 4 {
		t.Errorf("unknown scope = %q, want a 4-digit hex code", got)
	}

	// Plain flood (no transport codes) is unscoped.
	pkt = scopedPacket(t, psk, ch.Hash, 102, "bob", "hi", 0, nil)
	if got := cfg.scopeOf(pkt); got != "" {
		t.Errorf("unscoped flood = %q, want *", got)
	}

	// Direct packets carry no scope.
	pkt.Header = meshcore.MakeHeader(meshcore.RouteTypeDirect, meshcore.PayloadTypeGrpTxt, 0)
	if got := cfg.scopeOf(pkt); got != "" {
		t.Errorf("direct packet = %q, want no scope", got)
	}
}

func TestLoadConfigDevice(t *testing.T) {
	cfg := mustConfig(t, writeConfig(t, `{"device": " /dev/ttyACM0 ", "mqtt": "broker"}`))
	if cfg.device != "/dev/ttyACM0" {
		t.Errorf("device = %q, want trimmed path", cfg.device)
	}
	if cfg.mqtt != "broker" {
		t.Errorf("mqtt = %q", cfg.mqtt)
	}
	// No device configured: empty, so the CLI argument is required.
	if cfg := mustConfig(t, writeConfig(t, `{"scopes": {"": ["Public"]}}`)); cfg.device != "" {
		t.Errorf("device = %q, want empty", cfg.device)
	}
}

func TestLoadConfigDebug(t *testing.T) {
	if cfg := mustConfig(t, writeConfig(t, `{"debug": true}`)); !cfg.debug {
		t.Error("debug = false, want true")
	}
	if cfg := mustConfig(t, writeConfig(t, `{"debug": false}`)); cfg.debug {
		t.Error("debug = true, want false")
	}
}

// TestLoadConfigKnownOnlyScope: a null scope value declares a known region
// (used to label received traffic) without offering it to ctrl+s.
// TestDebugEnvOverride: non-empty MSSI_DEBUG wins over the config debug flag;
// it can enable everything, disable everything, or select module names.
func TestDebugEnvOverride(t *testing.T) {
	cfg := newScopeConfig()
	cfg.debug = false
	t.Setenv("MSSI_DEBUG", "1")
	if app := NewApp(nil, nil, dirs{}, cfg); !app.debug {
		t.Fatal("MSSI_DEBUG=1 did not enable debug")
	}
	cfg.debug = true
	t.Setenv("MSSI_DEBUG", "0")
	if app := NewApp(nil, nil, dirs{}, cfg); app.debug || len(app.debugMods) != 0 {
		t.Fatal("MSSI_DEBUG=0 did not disable debug")
	}
	t.Setenv("MSSI_DEBUG", "")
	if app := NewApp(nil, nil, dirs{}, cfg); !app.debug {
		t.Fatal("empty MSSI_DEBUG should fall back to config")
	}
	t.Setenv("MSSI_DEBUG", "mesh,mqtt")
	if app := NewApp(nil, nil, dirs{}, cfg); app.debug ||
		!app.debugMods["mesh"] || !app.debugMods["mqtt"] || len(app.debugMods) != 2 {
		t.Fatalf("MSSI_DEBUG=mesh,mqtt = debug:%v mods:%v", app.debug, app.debugMods)
	}
	cfg.debug = false
	cfg.debugMods = map[string]bool{"rx": true}
	t.Setenv("MSSI_DEBUG", "mesh")
	if app := NewApp(nil, nil, dirs{}, cfg); app.debug ||
		!app.debugMods["mesh"] || app.debugMods["rx"] || len(app.debugMods) != 1 {
		t.Fatalf("env override modules = debug:%v mods:%v", app.debug, app.debugMods)
	}
}

// TestLoadConfigDebugString: debug accepts a module name string.
func TestLoadConfigDebugString(t *testing.T) {
	cfg := mustConfig(t, writeConfig(t, `{"debug": "mesh, mqtt"}`))
	if cfg.debug || !cfg.debugMods["mesh"] || !cfg.debugMods["mqtt"] || len(cfg.debugMods) != 2 {
		t.Fatalf("debug cfg = all:%v mods:%v", cfg.debug, cfg.debugMods)
	}
	if cfg := mustConfig(t, writeConfig(t, `{"debug": true}`)); !cfg.debug {
		t.Fatal("debug true not parsed")
	}
	if cfg := mustConfig(t, writeConfig(t, `{"debug": "true"}`)); !cfg.debug {
		t.Fatal("debug string true not parsed")
	}
}

func TestLoadConfigKnownOnlyScope(t *testing.T) {
	cfg := mustConfig(t, writeConfig(t, `{"scopes": {
		"": [],
		"#tartu": ["KVLT"],
		"#tallinn": null,
		"#riga": []
	}}`))

	// ctrl+s offers the selectable scopes in config order, unscoped included.
	if got := cfg.cycle(); strings.Join(got, "|") != "|#tartu|#riga" {
		t.Fatalf("cycle = %q, want unscoped,#tartu,#riga", got)
	}
	// Only list scopes assign channels.
	if sc, ok := cfg.channelScope("KVLT"); !ok || sc != "#tartu" {
		t.Fatalf("KVLT = %q/%v, want #tartu", sc, ok)
	}
	// The known-only scope still labels traffic.
	psk := []byte("0123456789abcdef")
	ch, err := meshcore.NewChannelFromPSK("KVLT", psk)
	if err != nil {
		t.Fatal(err)
	}
	pkt := scopedPacket(t, psk, ch.Hash, 100, "bob", "hi", 2, meshcore.NewRegion("#tallinn"))
	if got := cfg.scopeOf(pkt); got != "#tallinn" {
		t.Fatalf("scopeOf tallinn = %q, want #tallinn", got)
	}
	// A scope not in the config still falls back to the transport code.
	other := meshcore.NewRegion("#nowhere")
	pkt = scopedPacket(t, psk, ch.Hash, 101, "bob", "hi", 2, other)
	if got := cfg.scopeOf(pkt); got == "#nowhere" || got == "" {
		t.Fatalf("unknown scope = %q, want a transport code", got)
	}
}

// TestScopeUsableOverridesKnown: when the same scope is declared both known
// (null) and usable (list), usable wins regardless of order.
func TestScopeUsableOverridesKnown(t *testing.T) {
	for _, body := range []string{
		`{"scopes": {"#x": null, "#x": [], "#y": null}}`,
		`{"scopes": {"#y": null, "#x": [], "#x": null}}`,
		`{"scopes": {"#x": [], "#x": null}}`,
	} {
		cfg := mustConfig(t, writeConfig(t, body))
		if got := strings.Join(cfg.cycle(), "|"); got != "#x|" {
			t.Errorf("%s: cycle = %q, want #x then unscoped", body, got)
		}
		seen := 0
		for _, e := range cfg.entries {
			if e.name == "#x" && !e.selectable {
				t.Errorf("%s: known-only #x survived", body)
			}
		}
		for _, r := range cfg.known {
			if r.Name == "#x" {
				seen++
			}
		}
		if seen != 1 {
			t.Errorf("%s: #x in known %d times, want 1", body, seen)
		}
		app := testApp()
		app.scopes = cfg
		app.logScopeConfig()
		logged := strings.Join(app.slots[0].texts(), "|")
		if !strings.Contains(logged, "usable #x") || strings.Contains(logged, "known #x") {
			t.Errorf("%s: log = %q", body, logged)
		}
	}
}

// TestNullUnscopedIgnored: a null unscoped declaration is meaningless (unscoped
// is always available) and is dropped entirely.
func TestNullUnscopedIgnored(t *testing.T) {
	cfg := mustConfig(t, writeConfig(t, `{"scopes": {"": null, "#x": []}}`))
	if got := strings.Join(cfg.cycle(), "|"); got != "#x|" {
		t.Fatalf("cycle = %q, want #x then unscoped", got)
	}
	for _, e := range cfg.entries {
		if e.name == "" {
			t.Fatalf("null unscoped kept in entries: %+v", e)
		}
	}
	app := testApp()
	app.scopes = cfg
	app.logScopeConfig()
	logged := strings.Join(app.slots[0].texts(), "|")
	if strings.Contains(logged, "known unscoped") || !strings.Contains(logged, "usable #x") {
		t.Fatalf("log = %q", logged)
	}
}
