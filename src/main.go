// Package main implements mssi, a terminal client for a MeshCore companion
// radio. Startup resolves the connection target, creates the screen and App,
// opens the transport, runs Init (startup device reads and clock sync), starts
// MQTT and enters the UI loop. Each source file starts with its responsibility;
// user-facing behavior is documented in README.md beside this file.
package main

import (
	"context"
	"fmt"
	"io"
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

	scr, err := tcell.NewScreen()
	if err != nil {
		fatal("ui", err)
	}
	if err := scr.Init(); err != nil {
		fatal("ui", err)
	}
	app := NewApp(scr, nil, d, cfg)
	app.signals = sigs
	app.startInput()
	app.logInfo("mssi", "%s", buildInfo())
	if stoppedPID > 0 {
		app.logInfo("mssi", "stopping running instance pid %d", stoppedPID)
	}
	app.logInfo("link", "connecting to %s", target)
	app.render()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type transportResult struct {
		rw  io.ReadWriteCloser
		err error
	}
	connDone := make(chan transportResult, 1)
	go func() {
		rw, err := openTransport(ctx, target)
		connDone <- transportResult{rw: rw, err: err}
	}()
	var rw io.ReadWriteCloser
connectLoop:
	for {
		select {
		case res := <-connDone:
			if res.err != nil {
				scr.Fini()
				fatal("link", res.err)
			}
			rw = res.rw
			break connectLoop
		case ev, ok := <-app.keys:
			if !ok || isCtrlQ(ev) {
				cancel()
				res := <-connDone
				if res.rw != nil {
					_ = res.rw.Close()
				}
				scr.Fini()
				return
			}
		case <-sigs:
			cancel()
			res := <-connDone
			if res.rw != nil {
				_ = res.rw.Close()
			}
			scr.Fini()
			logStderr(levelInfo, "mssi", "stopped by sigterm")
			return
		}
	}

	link := NewLink(rw)
	app.attachLink(link)
	go link.Run()
	app.logInfo("link", "connected")
	app.render()
	// Run Init off the main goroutine so startup input can close the link and
	// abort pending reads promptly; wait for Init to return before cleanup.
	initDone := make(chan error, 1)
	go func() { initDone <- app.Init() }()
	if quit, err := app.waitInit(initDone); quit {
		scr.Fini()
		if app.sigterm {
			logStderr(levelInfo, "mssi", "stopped by sigterm")
		}
		return
	} else if err != nil {
		scr.Fini()
		fatal("link", err)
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
