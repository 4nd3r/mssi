// Package main implements mssi, a terminal client for a MeshCore companion
// radio. Startup resolves the connection target, opens the transport, creates
// the screen and App, runs Init (startup device reads and clock sync), starts
// MQTT and enters the UI loop. Each source file starts with its responsibility;
// user-facing behavior is documented in README.md beside this file.
package main

import (
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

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

func fatal(module string, err error) {
	logStderr(levelError, module, "%v", err)
	os.Exit(1)
}

func main() {
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGTERM)
	defer signal.Stop(sigs)

	logStderr(levelInfo, "mssi", "%s", buildInfo())
	d := newDirs()
	if err := d.ensure(); err != nil {
		fatal("state", err)
	}

	cfg, err := loadScopeConfig(d.configFile())
	if err != nil {
		fatal("config", err)
	}
	target := resolveTarget(os.Args, cfg)
	if target == "" {
		fmt.Fprintf(os.Stderr, "usage: %s [device|host[:port]|mac]\n", os.Args[0])
		fmt.Fprintf(os.Stderr, "  /dev/ttyACM0        serial companion\n")
		fmt.Fprintf(os.Stderr, "  192.168.1.50        TCP companion (port 5000)\n")
		fmt.Fprintf(os.Stderr, "  aa:bb:cc:dd:ee:ff   BLE companion (paired via BlueZ)\n")
		fmt.Fprintf(os.Stderr, "  (defaults to the \"device\" key in the mssi config)\n")
		os.Exit(2)
	}

	lock, stoppedPID, err := d.acquireInstance(deviceAddr(target), os.Getpid())
	if err != nil {
		fatal("instance", err)
	}
	defer lock.Close()
	if stoppedPID > 0 {
		logStderr(levelInfo, "mssi", "stopping running instance pid %d", stoppedPID)
	}

	logStderr(levelInfo, "link", "connecting to %s", target)
	rw, err := openTransport(target)
	if err != nil {
		fatal("link", err)
	}
	link := NewLink(rw)
	go link.Run()

	scr, err := tcell.NewScreen()
	if err != nil {
		fatal("ui", err)
	}
	if err := scr.Init(); err != nil {
		fatal("ui", err)
	}
	app := NewApp(scr, link, d, cfg)
	app.signals = sigs
	app.logInfo("mssi", "%s", buildInfo())
	if stoppedPID > 0 {
		app.logInfo("mssi", "stopping running instance pid %d", stoppedPID)
	}
	app.logInfo("link", "connecting to %s", target)
	app.render()                     // show "connecting" while Init waits for the device
	app.logInfo("link", "connected") // transport is open; Init reads device state next
	// Run Init off the main goroutine so SIGTERM during startup closes the
	// link and aborts promptly; wait for Init to return before cleanup.
	initDone := make(chan error, 1)
	go func() { initDone <- app.Init() }()
	select {
	case err := <-initDone:
		if err != nil {
			scr.Fini()
			fatal("link", err)
		}
	case <-sigs:
		link.Close()
		<-initDone
		scr.Fini()
		logStderr(levelInfo, "mssi", "stopped by sigterm")
		return
	}

	app.StartMQTT()

	err = app.Run()
	scr.Fini()
	app.Stop()
	link.Close()
	if app.mqttDone != nil {
		select {
		case <-app.mqttDone:
		case <-time.After(2 * time.Second):
		}
	}
	select {
	case <-link.runDone:
	case <-time.After(time.Second):
	}
	if app.sigterm {
		logStderr(levelInfo, "mssi", "stopped by sigterm")
	}
	if err != nil {
		fatal("ui", err)
	}
}
