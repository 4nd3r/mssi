// The UI loop and input handling: event dispatch, key bindings, slot switching
// and stepping. Rendering lives in render.go.

package main

import (
	"strings"
	"unicode"

	"github.com/gdamore/tcell/v2"
)

// Stop signals background loops (currently the MQTT connection loop) to exit.
// It is safe to call once after Run returns.
func (a *App) Stop() {
	a.stopOnce.Do(func() { close(a.stop) })
}

// startInput starts the single screen polling goroutine; it is shared by the
// startup waits and the UI loop so Ctrl+Q is handled from the first frame.
func (a *App) startInput() {
	if a.keys != nil {
		return
	}
	a.keys = make(chan tcell.Event, 32)
	go func() {
		for {
			ev := a.scr.PollEvent()
			if ev == nil {
				close(a.keys)
				return
			}
			a.keys <- ev
		}
	}()
}

func isCtrlQ(ev tcell.Event) bool {
	e, ok := ev.(*tcell.EventKey)
	return ok && e.Key() == tcell.KeyCtrlQ
}

// waitInit waits for Init while watching startup input and signals. Ctrl+Q or
// SIGTERM closes the link so pending startup reads return promptly.
func (a *App) waitInit(done <-chan error) (bool, error) {
	for {
		select {
		case err := <-done:
			return false, err
		case ev, ok := <-a.keys:
			if !ok {
				a.quit = true
				_ = a.link.Close()
				<-done
				return true, nil
			}
			if isCtrlQ(ev) {
				a.quit = true
				_ = a.link.Close()
				<-done
				return true, nil
			}
		case <-a.signals:
			a.sigterm = true
			a.quit = true
			_ = a.link.Close()
			<-done
			return true, nil
		}
	}
}

func (a *App) Run() error {
	a.startInput()
	keys := a.keys

	// Flush any state queued before the event loop, such as startup logs written
	// between Init and Run (MQTT connecting), instead of waiting for the first
	// event to trigger a render.
	if a.dirty {
		a.render()
		a.dirty = false
	}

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
		a.handleKey(e)
	}
}

func (a *App) handleKey(e *tcell.EventKey) {
	if isCtrlQ(e) {
		a.quit = true
		return
	}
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
		if e.Modifiers()&tcell.ModCtrl != 0 {
			a.stepSlot(-1)
		}
	case tcell.KeyTab:
		if e.Modifiers()&tcell.ModCtrl != 0 {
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
	case tcell.KeyCtrlE:
		a.toggleMode()
	case tcell.KeyUp:
		a.historyMove(1)
	case tcell.KeyDown:
		a.historyMove(-1)
	case tcell.KeyCtrlD:
		if t := a.slots[a.cur].target; t != nil && !a.slots[a.cur].pinned &&
			(t.kind == contactKind || t.kind == channelKind) {
			a.closeSlot(a.cur)
		}
	case tcell.KeyEnter:
		a.submit()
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
		if max := a.inputLimit(); max >= 0 && inputBytes(a.input)+len(string(e.Rune())) > max {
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
