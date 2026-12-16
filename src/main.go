// Package main implements mssi, a terminal client for a MeshCore companion
// radio. Startup resolves the connection target, opens the transport, creates
// the screen and App, runs Init (read-only device state), starts MQTT and enters
// the UI loop. Each source file starts with its responsibility; user-facing
// behavior is documented in README.md beside this file.
package main

import (
	"fmt"
	"os"

	"github.com/gdamore/tcell/v2"
)

const appName = "mssi"

// resolveTarget is the connection target: the first argument, else the config
// "device" value. The argument always wins.
func resolveTarget(args []string, cfg *scopeConfig) string {
	if len(args) > 1 && args[1] != "" {
		return args[1]
	}
	return cfg.device
}

func main() {
	fmt.Fprintf(os.Stderr, "INFO %s\n", buildInfo())
	d := newDirs()
	if err := d.ensure(); err != nil {
		fmt.Fprintf(os.Stderr, "mssi: %v\n", err)
		os.Exit(1)
	}

	cfg, err := loadScopeConfig(d.configFile())
	if err != nil {
		fmt.Fprintf(os.Stderr, "mssi: %v\n", err)
		os.Exit(1)
	}
	target := resolveTarget(os.Args, cfg)
	if target == "" {
		fmt.Fprintf(os.Stderr, "usage: %s [device|host[:port]]\n", os.Args[0])
		fmt.Fprintf(os.Stderr, "  /dev/ttyACM0        serial companion\n")
		fmt.Fprintf(os.Stderr, "  192.168.1.50        TCP companion (port 5000)\n")
		fmt.Fprintf(os.Stderr, "  aa:bb:cc:dd:ee:ff   BLE companion (not yet)\n")
		fmt.Fprintf(os.Stderr, "  (defaults to the \"device\" key in the mssi config)\n")
		os.Exit(2)
	}

	fmt.Fprintf(os.Stderr, "mssi: connecting to %s\n", target)
	rw, err := openTransport(target)
	if err != nil {
		fmt.Fprintf(os.Stderr, "mssi: %v\n", err)
		os.Exit(1)
	}
	link := NewLink(rw)
	go link.Run()

	scr, err := tcell.NewScreen()
	if err != nil {
		fmt.Fprintf(os.Stderr, "mssi: %v\n", err)
		os.Exit(1)
	}
	if err := scr.Init(); err != nil {
		fmt.Fprintf(os.Stderr, "mssi: %v\n", err)
		os.Exit(1)
	}
	scr.EnableMouse() // hover leaders and wheel slot switching; Shift selects text
	scr.EnableFocus() // focus loss clears the hover leaders

	app := NewApp(scr, link, d, cfg)
	app.logInfo("mssi", "built from %s on %s", buildCommit, buildDate)
	app.logInfo("link", "connecting to %s", target)
	app.render() // show "connecting" while Init waits for the device
	app.logInfo("link", "connected")
	if err := app.Init(); err != nil {
		scr.Fini()
		fmt.Fprintf(os.Stderr, "mssi: %v\n", err)
		os.Exit(1)
	}

	app.StartMQTT()

	err = app.Run()
	app.Stop()
	scr.Fini()
	link.Close()
	if err != nil {
		fmt.Fprintf(os.Stderr, "mssi: %v\n", err)
		os.Exit(1)
	}
}
