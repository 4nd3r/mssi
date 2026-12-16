// The UI loop and input handling: event dispatch, key bindings, slot switching
// and stepping. Rendering lives in render.go.

package main

import (
	"strings"
	"unicode"

	"github.com/gdamore/tcell/v2"
)

// Stop unwinds background loops (currently the MQTT connection loop). It is
// safe to call once after Run returns.
func (a *App) Stop() {
	a.stopOnce.Do(func() { close(a.stop) })
}

func (a *App) Run() error {
	keys := make(chan tcell.Event, 32)
	go func() {
		for {
			ev := a.scr.PollEvent()
			if ev == nil {
				close(keys)
				return
			}
			keys <- ev
		}
	}()

	for !a.quit {
		select {
		case ev, ok := <-keys:
			if !ok {
				a.quit = true
				continue
			}
			a.handleEvent(ev)
		case ev := <-a.link.Events:
			a.handlePush(ev)
		case <-a.updates.wake:
			for _, f := range a.updates.take() {
				f()
			}
			a.dirty = true
		case <-a.link.Done:
			// No reconnect support: tell the user and leave the UI.
			a.logWarn("link", "closed")
			a.quit = true
		case <-a.signals:
			a.sigterm = true
			a.quit = true
		}
		if a.dirty {
			a.render()
			a.dirty = false
		}
	}
	return nil
}

func (a *App) handleEvent(ev tcell.Event) {
	switch e := ev.(type) {
	case *tcell.EventResize:
		a.scr.Sync()
		a.dirty = true
	case *tcell.EventKey:
		if a.hover != 0 {
			// The pointer may have left the terminal: keyboard use drops the
			// leader dots instead of leaving them stuck on a row.
			a.hover = 0
			a.dirty = true
		}
		a.handleKey(e)
	case *tcell.EventMouse:
		a.handleMouse(e)
	case *tcell.EventFocus:
		if !e.Focused && a.hover != 0 {
			a.hover = 0
			a.dirty = true
		}
	}
}

func (a *App) handleKey(e *tcell.EventKey) {
	// Convention: Alt + key is for slot selection only; Ctrl+keys are other
	// controls. Any Alt-modified key is consumed here.
	if e.Modifiers()&tcell.ModAlt != 0 {
		if e.Key() == tcell.KeyRune {
			if i := strings.IndexRune(slotKeys, unicode.ToLower(e.Rune())); i >= 0 {
				if i == a.cur {
					a.goPrevSlot()
				} else {
					a.switchSlot(i)
				}
			}
		}
		return
	}

	switch e.Key() {
	case tcell.KeyBacktab:
		a.stepSlot(-1)
	case tcell.KeyTab:
		if e.Modifiers()&tcell.ModAlt == 0 {
			if e.Modifiers()&tcell.ModShift != 0 {
				a.stepSlot(-1)
			} else {
				a.stepSlot(1)
			}
		}
	case tcell.KeyPgUp:
		a.scrollPage(1)
	case tcell.KeyPgDn:
		a.scrollPage(-1)
	case tcell.KeyCtrlL:
		a.clearSlotLines(a.cur)
	case tcell.KeyCtrlC:
		a.input = nil
		a.curPos = 0
		s := a.slots[a.cur]
		s.histPos = 0
		s.draft = ""
		a.dirty = true
	case tcell.KeyCtrlW:
		i := a.curPos
		for i > 0 && unicode.IsSpace(a.input[i-1]) {
			i--
		}
		for i > 0 && !unicode.IsSpace(a.input[i-1]) {
			i--
		}
		a.input = append(a.input[:i], a.input[a.curPos:]...)
		a.curPos = i
		a.dirty = true
	case tcell.KeyCtrlS:
		a.cycleScope()
	case tcell.KeyCtrlJ:
		// Ctrl+Enter on terminals that encode it as a line feed (legacy byte).
		a.toggleMode()
	case tcell.KeyCtrlQ:
		a.quit = true
	case tcell.KeyUp:
		a.historyMove(1)
	case tcell.KeyDown:
		a.historyMove(-1)
	case tcell.KeyCtrlD:
		if t := a.slots[a.cur].target; t != nil && !a.slots[a.cur].pinned &&
			(t.kind == dmKind || t.kind == channelKind) {
			a.closeSlot(a.cur)
		}
	case tcell.KeyEnter:
		if e.Modifiers()&tcell.ModCtrl != 0 {
			a.toggleMode()
		} else {
			a.submit()
		}
	case tcell.KeyBackspace, tcell.KeyBackspace2:
		if a.curPos > 0 {
			a.input = append(a.input[:a.curPos-1], a.input[a.curPos:]...)
			a.curPos--
		}
		a.dirty = true
	case tcell.KeyDelete:
		if a.curPos < len(a.input) {
			a.input = append(a.input[:a.curPos], a.input[a.curPos+1:]...)
		}
		a.dirty = true
	case tcell.KeyLeft:
		if a.curPos > 0 {
			a.curPos--
		}
		a.dirty = true
	case tcell.KeyRight:
		if a.curPos < len(a.input) {
			a.curPos++
		}
		a.dirty = true
	case tcell.KeyHome:
		a.curPos = 0
		a.dirty = true
	case tcell.KeyEnd:
		a.curPos = len(a.input)
		a.dirty = true
	case tcell.KeyRune:
		if e.Modifiers()&tcell.ModCtrl != 0 {
			return // Ctrl combinations are controls, never text input
		}
		if max := a.inputLimit(); max > 0 && inputBytes(a.input)+len(string(e.Rune())) > max {
			return
		}
		a.input = append(a.input[:a.curPos], append([]rune{e.Rune()}, a.input[a.curPos:]...)...)
		a.curPos++
		a.dirty = true
	}
}

func (a *App) switchSlot(i int) {
	if i < 0 || i >= len(a.slots) {
		return
	}
	if i != 0 && a.slots[i].target == nil {
		return
	}
	a.savePrompt()
	a.slots[a.cur].histPos = 0
	a.slots[a.cur].draft = ""
	if i != a.cur {
		a.prevSlot = a.cur + 1
	}
	a.cur = i
	a.restorePrompt(i)
	a.slots[i].activity = false
	a.dirty = true
}

// goPrevSlot returns to the slot switched from last. With no known previous
// slot, or if that slot is no longer open, it is a no-op.
func (a *App) goPrevSlot() {
	p := a.prevSlot - 1
	if a.prevSlot == 0 || p == a.cur || p < 0 || p >= len(a.slots) ||
		(p != 0 && a.slots[p].target == nil) {
		a.prevSlot = 0
		return
	}
	a.switchSlot(p)
}

// wheelScrollRows is how many transcript rows one wheel notch scrolls.
const wheelScrollRows = 5

// handleMouse: the wheel scrolls the transcript in the upper half of the
// screen and switches slots in the lower half (the split is recomputed on
// every event, so a resized terminal takes effect immediately). Other motion
// only tracks which row is hovered, so rendering can invert that row. Clicks
// are ignored, but note that mouse reporting is always on, so terminal text
// selection needs Shift.
func (a *App) handleMouse(e *tcell.EventMouse) {
	btns := e.Buttons()
	shift := e.Modifiers()&tcell.ModShift != 0
	if shift && a.hover != 0 {
		// Holding Shift is for terminal text selection; keep the row plain.
		a.hover = 0
		a.dirty = true
	}
	if btns&(tcell.WheelUp|tcell.WheelDown) != 0 {
		inSlotZone := true
		if a.scr != nil {
			_, h := a.scr.Size()
			_, y := e.Position()
			inSlotZone = y >= h/2
		}
		up := btns&tcell.WheelUp != 0
		if inSlotZone {
			if up {
				a.stepSlot(-1)
			} else {
				a.stepSlot(1)
			}
		} else if up {
			a.scrollCur(wheelScrollRows)
		} else {
			a.scrollCur(-wheelScrollRows)
		}
		return
	}
	if shift || a.scr == nil {
		return
	}
	hover := 0
	if _, h := a.scr.Size(); h > 1 {
		_, y := e.Position()
		if y >= 0 && y < h-1 { // chat area only; not the prompt row
			hover = y + 1
		}
	}
	if hover != a.hover {
		a.hover = hover
		a.dirty = true
	}
}

// stepSlot moves to the previous/next non-empty slot, wrapping around.
func (a *App) stepSlot(d int) {
	n := len(a.slots)
	for step := 1; step <= n; step++ {
		i := ((a.cur+d*step)%n + n) % n
		if a.slots[i].target != nil {
			a.switchSlot(i)
			return
		}
	}
}
