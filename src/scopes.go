// Channel scope labels and cycling: effective/default scope, prompt labels and
// the ctrl+s rotation.

package main

import "strings"

// defaultChannelScope is what a channel uses with no session override: its
// configured scope, else the device default ("" means unscoped).
func (a *App) defaultChannelScope(chIdx int) string {
	if sc, ok := a.scopes.channelScope(a.channelName(chIdx)); ok {
		return sc
	}
	return a.defScope
}

// effectiveChannelScope is the scope a channel currently sends with. An
// explicit session override wins, including an override to unscoped ("").
func (a *App) effectiveChannelScope(chIdx int) string {
	for i := 1; i < len(a.slots); i++ {
		s := a.slots[i]
		if t := s.target; t != nil && t.kind == channelKind {
			if ch, ok := a.channelForTarget(t); ok && ch.Idx == chIdx {
				if s.scopeSet {
					return s.scope
				}
				break
			}
		}
	}
	return a.defaultChannelScope(chIdx)
}

// promptInfo is the rightmost non-activity text: the channel's scope, or a
// contact's outbound path ("" when the path is unknown/flood).
func (a *App) promptInfo(s *slot) string {
	t := s.target
	if t == nil {
		return ""
	}
	switch t.kind {
	case channelKind:
		return a.scopeFor(s)
	case contactKind:
		if c, ok := a.contactForTarget(t); ok {
			return c.pathString()
		}
		return "FLOOD"
	}
	return ""
}

// scopeFor is the scope label for a slot, prefixed with "!" when the session
// override differs from the channel default. Contacts have no scope.
func (a *App) scopeFor(s *slot) string {
	t := s.target
	if t == nil || t.kind != channelKind {
		return ""
	}
	ch, ok := a.channelForTarget(t)
	if !ok {
		return ""
	}
	eff := a.effectiveChannelScope(ch.Idx)
	if eff == a.defaultChannelScope(ch.Idx) {
		return eff
	}
	return "!" + eff // "!" alone when overridden to unscoped
}

// scopeCycle is the ctrl+s rotation: config order, unscoped ("") always
// available, and the device default scope if the config does not mention it.
func (a *App) scopeCycle() []string {
	var out []string
	seen := make(map[string]bool)
	add := func(s string) {
		if seen[s] {
			return
		}
		seen[s] = true
		out = append(out, s)
	}
	for _, s := range a.scopes.cycle() {
		add(s)
	}
	add(a.defScope)
	return out
}

// cycleScope switches the current channel to the next scope in the rotation.
func (a *App) cycleScope() {
	t := a.slots[a.cur].target
	if t == nil || t.kind != channelKind {
		return
	}
	ch, ok := a.channelForTarget(t)
	if !ok {
		return
	}
	list := a.scopeCycle()
	if len(list) == 0 {
		return
	}
	idx := -1
	cur := a.effectiveChannelScope(ch.Idx)
	for i, s := range list {
		if s == cur {
			idx = i
			break
		}
	}
	a.slots[a.cur].scope = list[(idx+1)%len(list)]
	a.slots[a.cur].scopeSet = true
	a.slots[a.cur].activity = false
	a.dirty = true
}

// logScopeConfig lists the scopes declared in the config, in config order,
// with the empty scope shown as "unscoped". Selectable scopes (list values) and
// known-only scopes (null values) are logged on separate lines.
func (a *App) logScopeConfig() {
	label := func(name string) string {
		if name == "" {
			return "unscoped"
		}
		return name
	}
	var selectable, known []string
	seen := make(map[string]bool)
	knownSeen := make(map[string]bool)
	if a.scopes != nil {
		for _, e := range a.scopes.entries {
			switch {
			case e.selectable && !seen[e.name]:
				seen[e.name] = true
				selectable = append(selectable, label(e.name))
			case !e.selectable && !knownSeen[e.name]:
				knownSeen[e.name] = true
				known = append(known, label(e.name))
			}
		}
	}
	if len(selectable) > 0 {
		a.logInfo("scope", "usable %s", strings.Join(selectable, " "))
	}
	if len(known) > 0 {
		a.logInfo("scope", "known %s", strings.Join(known, " "))
	}
	if len(selectable) == 0 && len(known) == 0 {
		a.logInfo("scope", "usable none")
	}
}
