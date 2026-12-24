// Log lines for the control slot: "<LEVEL> <module> message", with the level
// rendered bright, the module dim and the message in the default foreground.
// DEBUG is gated by the config "debug" key. The same line format is used on
// stderr for startup messages before the terminal UI owns the screen.
package main

import (
	"fmt"
	"os"
	"strings"
)

// logLevel is the first field of a log line. It is rendered bright; the module
// that follows is dim and the message stays in the default foreground, so a log
// line reads "<LEVEL> <module> message" and is visually distinct from chat.
type logLevel string

const (
	levelInfo  logLevel = "INFO"
	levelWarn  logLevel = "WARN"
	levelError logLevel = "ERROR"
	levelDebug logLevel = "DEBUG"
)

// debugEnabled reports whether a DEBUG line from module should be shown.
func (a *App) debugEnabled(module string) bool {
	return a.debug || a.debugMods[module]
}

// logText formats one log line as "<LEVEL> <module> message".
func logText(level logLevel, module, message string) string {
	return string(level) + " " + module + " " + message
}

// logStderr writes a startup log line to stderr.
func logStderr(level logLevel, module, format string, args ...any) {
	fmt.Fprintln(os.Stderr, logText(level, module, fmt.Sprintf(format, args...)))
}

// logLine appends one log line to the control slot.
func (a *App) logLine(level logLevel, module, message string) *line {
	if level == levelDebug && !a.debugEnabled(module) {
		return nil
	}
	l := a.control(logText(level, module, message))
	l.logLine = true
	l.levelEnd = len(level)
	l.moduleEnd = len(level) + 1 + len(module)
	return l
}

// logf writes a formatted log line to the control slot.
func (a *App) logf(level logLevel, module, format string, args ...any) {
	a.logLine(level, module, fmt.Sprintf(format, args...))
}

func (a *App) logInfo(module, format string, args ...any) {
	a.logf(levelInfo, module, format, args...)
}

func (a *App) logWarn(module, format string, args ...any) {
	a.logf(levelWarn, module, format, args...)
}

func (a *App) logError(module, format string, args ...any) {
	a.logf(levelError, module, format, args...)
}

func (a *App) logDebug(module, format string, args ...any) {
	a.logf(levelDebug, module, format, args...)
}

// beginRead shows a startup read in progress in the control slot and renders
// it immediately; finishRead replaces the same line with the result.
func (a *App) beginRead(module, what string) *line {
	l := a.logLine(levelInfo, module, "reading "+what+"...")
	a.renderStartup()
	return l
}

func (a *App) finishRead(l *line, level logLevel, module, format string, args ...any) {
	message := fmt.Sprintf(format, args...)
	if l == nil {
		a.logLine(level, module, message)
	} else {
		l.text = logText(level, module, message)
		l.levelEnd = len(level)
		l.moduleEnd = len(level) + 1 + len(module)
		a.dirty = true
	}
	a.renderStartup()
}

// renderStartup paints the screen during Init, before the UI loop owns it.
func (a *App) renderStartup() {
	if a.scr == nil {
		return
	}
	a.render()
	a.dirty = false
}

// traceCompanionFrame logs every incoming companion frame in DEBUG mode,
// including response code, direction/name and raw payload hex. Runs on the link
// goroutine; logging is posted to the UI goroutine.
func (a *App) traceCompanionFrame(raw []byte) {
	if !a.debugEnabled("link") || len(raw) == 0 {
		return
	}
	code := raw[0]
	kind := "response"
	if code >= 0x80 {
		kind = "push"
	}
	name := responseName(code)
	payload := strings.ToUpper(fmt.Sprintf("%x", raw[1:]))
	n := len(raw) - 1
	a.post(func() {
		a.logDebug("link", "rx 0x%02X %s %s len=%d payload=%s", code, kind, name, n, payload)
	})
}

// responseName maps companion response and push codes to wire names.
func responseName(code byte) string {
	switch code {
	case 0x00:
		return "ok"
	case 0x01:
		return "err"
	case 0x02:
		return "contacts_start"
	case 0x03:
		return "contact"
	case 0x04:
		return "end_of_contacts"
	case 0x05:
		return "self_info"
	case 0x06:
		return "sent"
	case 0x07:
		return "contact_msg_recv"
	case 0x08:
		return "channel_msg_recv"
	case 0x09:
		return "curr_time"
	case 0x0A:
		return "no_more_messages"
	case 0x0B:
		return "export_contact"
	case 0x0C:
		return "batt_and_storage"
	case 0x0D:
		return "device_info"
	case 0x0E:
		return "private_key"
	case 0x0F:
		return "disabled"
	case 0x10:
		return "contact_msg_recv_v3"
	case 0x11:
		return "channel_msg_recv_v3"
	case 0x12:
		return "channel_info"
	case 0x13:
		return "sign_start"
	case 0x14:
		return "signature"
	case 0x15:
		return "custom_vars"
	case 0x16:
		return "advert_path"
	case 0x17:
		return "tuning_params"
	case 0x18:
		return "stats"
	case 0x19:
		return "autoadd_config"
	case 0x1A:
		return "allowed_repeat_freq"
	case 0x1B:
		return "channel_data_recv"
	case 0x1C:
		return "default_flood_scope"
	case 0x1D:
		return "cli_reply"
	case 0x80:
		return "advert"
	case 0x81:
		return "path_updated"
	case 0x82:
		return "send_confirmed"
	case 0x83:
		return "msg_waiting"
	case 0x84:
		return "raw_data"
	case 0x85:
		return "login_success"
	case 0x86:
		return "login_fail"
	case 0x87:
		return "status_response"
	case 0x88:
		return "log_rx_data"
	case 0x89:
		return "trace_data"
	case 0x8A:
		return "new_advert"
	case 0x8B:
		return "telemetry_response"
	case 0x8C:
		return "binary_response"
	case 0x8D:
		return "path_discovery_response"
	case 0x8E:
		return "control_data"
	case 0x8F:
		return "contact_deleted"
	case 0x90:
		return "contacts_full"
	}
	return fmt.Sprintf("code_%02X", code)
}
