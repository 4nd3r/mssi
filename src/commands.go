// Control-slot commands: dispatch, the channel/contact listing model, fuzzy
// matching/opening and the startup "open"/"manual" configuration.

package main

import (
	"crypto/sha256"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

func (a *App) submit() {
	text := string(a.input)
	s := a.slots[a.cur]
	var sendSec uint32
	dataSend := a.cur != 0 && s.target != nil && text != ""
	if dataSend {
		sendSec = uint32(time.Now().Unix())
		if s.lastSendSec == sendSec && s.lastSendText == text {
			return // ignore a same-second repeat without feedback
		}
	}
	limit := a.inputLimit()
	a.input = nil
	a.curPos = 0
	s.off = 0 // new output should be visible
	s.histPos = 0
	s.draft = ""
	s.pending = nil // the line is consumed
	s.pendingPos = 0
	a.dirty = true
	if text == "" {
		return
	}
	if limit >= 0 && len(text) > limit {
		a.logWarn("ui", "message too long: %d/%d bytes", len(text), limit)
		return
	}
	if dataSend {
		s.lastSendSec, s.lastSendText = sendSec, text
	}
	a.recordHistory(s, text)
	if a.cur != 0 && a.slots[a.cur].target != nil && s.mode == modeRequest {
		// Request mode on a data slot: protocol requests (login, status, ...).
		// runRequest echoes the canonical request name into the slot.
		a.runRequest(a.cur, text)
		return
	}
	if a.cur == 0 {
		// Control slot: "> " runs mssi's own commands, "# " sends everything
		// to the companion's CLI.
		if s.target != nil && s.mode == modeCLI {
			a.control("# " + text).cmdEcho = true
			a.runCLI(text)
			return
		}
		a.command(text)
		return
	}
	a.send(a.cur, text)
}

func (a *App) command(text string) {
	if text == "" {
		a.control("> ").cmdEcho = true
		return
	}
	name, arg := text, ""
	if i := strings.IndexAny(text, " \t"); i >= 0 {
		name = text[:i]
		arg = strings.TrimSpace(text[i+1:])
	}
	if name == "t" {
		if spec, err := parseTraceSpec(arg); err == nil {
			a.control("> t " + spec.Resolved).cmdEcho = true
			a.traceCommandSpec(spec)
			return
		}
	}
	a.control("> " + text).cmdEcho = true // echo the line like a shell prompt
	switch name {
	case "h":
		a.printHelp()
		return
	case "a0":
		a.advertCommand(false)
		return
	case "af":
		a.advertCommand(true)
		return
	case "nc":
		a.newChannelCommand(arg)
		return
	case "nr":
		a.newContactCommand(advTypeRepeater, arg)
		return
	case "nu":
		a.newContactCommand(advTypeChat, arg)
		return
	case "nm":
		a.newContactCommand(advTypeRoom, arg)
		return
	case "ns":
		a.newContactCommand(advTypeSensor, arg)
		return
	case "ff":
		a.favoriteCommand(arg)
		return
	case "t":
		a.traceCommand(arg)
		return
	}
	kind, filter, ok := parseTypeCommand(name)
	if !ok {
		// Chat mode is for app commands only; "# " mode is the way to reach
		// the companion's own CLI.
		a.logWarn("ui", "unknown command: %s", name)
		return
	}
	switch kind {
	case "o":
		// "o" lists entries with an open slot, optionally filtered by type;
		// with a space-separated query it opens a channel or contact. Type
		// selectors are attached: oc, ou, or, om, os, of.
		if arg == "" {
			es := a.listEntries("o")
			a.printList(applyListFilters(es, filter, "", 0))
			return
		}
		es := a.listEntries("l")
		a.openEntries(applyListFilters(es, filter, arg, 1))
	case "l":
		// Listings: all entries, optionally filtered by type selector
		// (lc, lu, lr, lm, ls, lf) and a space-separated fuzzy query of at
		// least two characters.
		es := a.listEntries("l")
		a.printList(applyListFilters(es, filter, arg, 2))
	case "r":
		if arg == "" {
			a.logWarn("ui", "remove needs a query")
			return
		}
		es := applyListFilters(a.listEntries("l"), filter, arg, 1)
		switch len(es) {
		case 0:
		case 1:
			a.removeEntry(es[0])
		default:
			a.printList(es)
		}
	}
}

var helpLines = []string{
	"a0                   send 0hop advert",
	"af                   send flood advert",
	"nc [key] <[#]name>   create channel",
	"nu <key> <name>      create user",
	"nr <key> <name>      create repeater",
	"nm <key> <name>      create room",
	"ns <key> <name>      create sensor",
	"l  [query]           list channels and contacts",
	"lc [query]           list channels",
	"lu [query]           list users",
	"lr [query]           list repeaters",
	"lm [query]           list rooms",
	"ls [query]           list sensors",
	"lf [query]           list favorites",
	"o  <query>           open channel or contact",
	"oc <query>           open channel",
	"ou <query>           open user",
	"or <query>           open repeater",
	"om <query>           open room",
	"os <query>           open sensor",
	"of <query>           open favorite",
	"r  <query>           remove channel or contact",
	"rc <query>           remove channel",
	"ru <query>           remove user",
	"rr <query>           remove repeater",
	"rm <query>           remove room",
	"rs <query>           remove sensor",
	"ff <query>           toggle contact as favorite",
	"t  <path>            trace path (trailing comma adds return hops)",
}

func (a *App) printHelp() {
	for _, line := range helpLines {
		a.control(line)
	}
}

// parseTypeCommand splits a command name into kind ("l", "o" or "r") and
// optional attached type filter. Valid names are l/o/r, and l/o/r followed by
// one type symbol (e.g. lc, lr, oc, om, rc, ru). "rf" is not a remove filter.
func parseTypeCommand(name string) (kind, filter string, ok bool) {
	if len(name) == 0 || len(name) > 2 ||
		(name[0] != 'l' && name[0] != 'o' && name[0] != 'r') {
		return "", "", false
	}
	if len(name) == 1 {
		return string(name[0]), "", true
	}
	if name[0] == 'r' && strings.EqualFold(name[1:], "f") {
		return "", "", false
	}
	if !isFilterSymbol(name[1:]) {
		return "", "", false
	}
	return string(name[0]), strings.ToLower(name[1:]), true
}

const filterSymbols = "curmsfCURMSF"

func isFilterSymbol(s string) bool {
	return len(s) == 1 && strings.ContainsRune(filterSymbols, rune(s[0]))
}

// applyListFilters applies the type filter and fuzzy query to a listing slice.
// Queries shorter than minQuery match nothing (used by "l", whose query needs
// at least two characters).
func applyListFilters(es []listEntry, filter, query string, minQuery int) []listEntry {
	if filter != "" {
		es = filterEntries(es, filter)
	}
	if query == "" {
		return es
	}
	if utf8.RuneCountInString(query) < minQuery {
		return nil
	}
	return matchEntries(es, query)
}

// filterEntries keeps entries matching a listing type filter: "f" for
// favourites, otherwise the one-letter node type shown in the type column.
func filterEntries(es []listEntry, filter string) []listEntry {
	var out []listEntry
	if filter == "f" {
		for _, e := range es {
			if e.fav {
				out = append(out, e)
			}
		}
		return out
	}
	for _, e := range es {
		if strings.EqualFold(e.letter, filter) {
			out = append(out, e)
		}
	}
	return out
}

// listEntry is one row of the channel/contact listings: a channel or a
// contact, with the columns shared by both.
type listEntry struct {
	key     string // slot key of the open visible slot, shown rightmost
	name    string
	letter  string // U/R/M/S for contacts, C for channels
	prefix  string // 6-byte pubkey prefix or channel hash, uppercase hex
	path    string // contacts only (channels have no out-path)
	manual  bool   // listed in the config "manual"
	fav     bool   // favourite contact (flag F)
	chIdx   int    // channel index, -1 for contacts
	contact contact
}

// channelID is the channel's stand-in for a public key: the first 6 bytes of
// SHA256(PSK) in uppercase hex, the same width as a contact's pubkey prefix.
func channelID(ch chanInfo) string {
	sum := sha256.Sum256(ch.PSK)
	return hexUpper(sum[:6])
}

// prefixHex is the channel's displayed 12-character key prefix.
func (ch chanInfo) prefixHex() string { return channelID(ch) }

// displayName returns the channel's name, or its key prefix when it has none.
func (ch chanInfo) displayName() string {
	if ch.Name != "" {
		return ch.Name
	}
	return ch.prefixHex()
}

// channelEntries returns every configured channel as a listing row.
func (a *App) channelEntries() []listEntry {
	out := make([]listEntry, 0, len(a.channels))
	for _, ch := range a.channels {
		out = append(out, listEntry{
			name:   ch.displayName(),
			letter: "C",
			prefix: ch.prefixHex(),
			manual: a.manualChannel(ch.Idx),
			chIdx:  ch.Idx,
		})
	}
	return out
}

// contactEntries converts contacts to listing rows, collapsing duplicates by
// public key.
func (a *App) contactEntries(cs []contact) []listEntry {
	seen := make(map[[32]byte]bool, len(cs))
	out := make([]listEntry, 0, len(cs))
	for _, c := range cs {
		if seen[c.Pub] {
			continue
		}
		seen[c.Pub] = true
		out = append(out, listEntry{
			name:    c.displayName(),
			letter:  c.typeLetter(),
			prefix:  c.prefixHex(),
			path:    c.pathString(),
			manual:  a.manualContacts[c.Pub],
			fav:     c.Flags&contactFlagFavourite != 0,
			chIdx:   -1,
			contact: c,
		})
	}
	return out
}

// listEntries builds the rows for every listing command from the same full
// list: channels plus all contacts, sorted by name. Each entry carries the slot
// key of its open visible slot, if any. Then l = everything, o = only entries
// with a slot key, ordered by slot key.
func (a *App) listEntries(cmd string) []listEntry {
	out := a.channelEntries()
	out = append(out, a.contactEntries(a.contacts)...)
	a.attachSlotKeys(out)
	slices.SortStableFunc(out, func(a, b listEntry) int {
		return naturalCompare(sortName(a.name), sortName(b.name))
	})
	switch cmd {
	case "o":
		kept := out[:0]
		for _, e := range out {
			if e.key != "" {
				kept = append(kept, e)
			}
		}
		out = kept
		slices.SortStableFunc(out, func(a, b listEntry) int {
			return slotKeyOrder(a.key) - slotKeyOrder(b.key)
		})
	}
	return out
}

// attachSlotKeys sets each entry's key from the visible slot showing that
// channel/contact, matching by full source identity. Id-less test targets keep
// the old channel-index/prefix fallback.
func (a *App) attachSlotKeys(es []listEntry) {
	keyBySource := make(map[sourceKey]string)
	chKey := make(map[int]string)
	contactKey := make(map[[6]byte]string)
	for i := 1; i < len(a.slots); i++ {
		s := a.slots[i]
		if s.target == nil {
			continue
		}
		switch s.target.kind {
		case channelKind:
			if s.target.id != "" {
				srcKey := s.target.sourceKey()
				if _, ok := keyBySource[srcKey]; !ok {
					keyBySource[srcKey] = slotKey(i)
				}
			}
			if (s.target.id == "" || strings.HasPrefix(s.target.id, unknownChannelPrefix)) &&
				chKey[s.target.chIdx] == "" {
				chKey[s.target.chIdx] = slotKey(i)
			}
		case contactKind:
			if s.target.id != "" {
				srcKey := s.target.sourceKey()
				if _, ok := keyBySource[srcKey]; !ok {
					keyBySource[srcKey] = slotKey(i)
				}
			}
			if (s.target.id == "" || strings.HasPrefix(s.target.id, unknownContactPrefix)) &&
				contactKey[s.target.prefix] == "" {
				contactKey[s.target.prefix] = slotKey(i)
			}
		}
	}
	for i := range es {
		if es[i].chIdx >= 0 {
			if ch, ok := a.channelByIndex(es[i].chIdx); ok {
				if key, ok := keyBySource[channelSourceKey(ch)]; ok {
					es[i].key = key
					continue
				}
			}
			es[i].key = chKey[es[i].chIdx]
		} else if es[i].contact.Name != "" || es[i].contact.Pub != [32]byte{} {
			if key, ok := keyBySource[contactSourceKey(es[i].contact.Pub)]; ok {
				es[i].key = key
				continue
			}
			es[i].key = contactKey[es[i].contact.prefix6()]
		}
	}
}

// matchEntries filters rows by fuzzy query: a case-insensitive substring of
// the name, or a prefix of the 6-hex identifier.
func matchEntries(es []listEntry, query string) []listEntry {
	q := strings.ToLower(query)
	var out []listEntry
	for _, e := range es {
		if strings.Contains(strings.ToLower(e.name), q) ||
			strings.HasPrefix(strings.ToLower(e.prefix), q) {
			out = append(out, e)
		}
	}
	return out
}

// printList prints listing rows shared by "l" and "o": left columns
// "<key> <type> <name>", with a right-aligned tail like message meta: dim
// MANUAL, dim out-path, bright F for a favourite contact, and rightmost the
// bright slot key when open. Names are capped at maxContactName.
func (a *App) printList(es []listEntry) {
	for _, e := range es {
		line := e.prefix + " "
		typeStart := len(line)
		line += e.letter + " "
		typeEnd := typeStart + len(e.letter)
		line += truncateWidth(e.name, maxContactName)
		var tail []string
		var bright [][2]int
		metaLen := 0
		addMeta := func(part string, lit bool) {
			if metaLen > 0 {
				metaLen++
			}
			start := metaLen
			metaLen += len(part)
			if lit {
				bright = append(bright, [2]int{start, metaLen})
			}
			tail = append(tail, part)
		}
		if e.manual {
			addMeta("MANUAL", false)
		}
		if e.path != "" {
			addMeta(e.path, false)
		}
		if e.fav {
			addMeta("F", true)
		}
		if e.key != "" {
			addMeta(e.key, true)
		}
		l := a.control(line)
		oldRows := a.lineRows(l)
		l.listRow = true
		l.typeStart = typeStart
		l.typeEnd = typeEnd
		l.listMeta = strings.Join(tail, " ")
		l.listBright = bright
		a.adjustScrolledLineFor(a.slots[0].source, l, oldRows)
	}
}

// findEntry resolves a fuzzy query to one unique listing entry.
func (a *App) findEntry(query string) (listEntry, bool) {
	es := matchEntries(a.listEntries("l"), query)
	if len(es) != 1 {
		return listEntry{}, false
	}
	return es[0], true
}

// openEntry opens a channel or contact listing row in a slot.
func (a *App) openEntry(e listEntry) {
	if e.chIdx >= 0 {
		a.openChannel(e.chIdx)
		return
	}
	a.openContact(e.contact)
}

// openEntries opens a single match; with several matches it prints them instead.
func (a *App) openEntries(es []listEntry) {
	switch len(es) {
	case 0:
		// nothing to open and nothing to say
	case 1:
		a.openEntry(es[0])
	default:
		a.printList(es)
	}
}

// openConfiguredSlots opens whatever the config "open" list matches and pins
// those slots. Matching is the same fuzzy query the "o" command uses, over
// channels and contacts; only a unique match opens a slot, anything else opens
// nothing. Focus stays on the control slot.
func (a *App) openConfiguredSlots() {
	if a.scopes == nil {
		return
	}
	for _, q := range a.scopes.open {
		e, ok := a.findEntry(q)
		if !ok {
			continue
		}
		var i int
		if e.chIdx >= 0 {
			i = a.openSource(a.sourceForChannel(e.chIdx))
		} else {
			i = a.openSource(a.sourceForContact(e.contact))
		}
		if i < 0 {
			continue
		}
		a.slots[i].pinned = true
	}
}

// manualChannel reports a companion channel set to manual in the config.
func (a *App) manualChannel(idx int) bool { return a.manualChans[idx] }

// manualPrefix reports a contact set to manual in the config, looked up by the 6-byte
// prefix carried on the wire.
func (a *App) manualPrefix(prefix [6]byte) bool {
	for pub := range a.manualContacts {
		var p [6]byte
		copy(p[:], pub[:6])
		if p == prefix {
			return true
		}
	}
	return false
}

// applyManual resolves the config "manual" list to channel indexes and contact
// public keys, with the same unique-match rule as "open" (ambiguous or unknown
// entries are ignored). Manual sources never auto-bind to a visible slot:
// messages are still stored and persisted, but no window pops up and no
// activity is shown.
func (a *App) applyManual() {
	if a.scopes == nil {
		return
	}
	for _, q := range a.scopes.manual {
		e, ok := a.findEntry(q)
		if !ok {
			continue
		}
		if e.chIdx >= 0 {
			if a.manualChans == nil {
				a.manualChans = make(map[int]bool)
			}
			a.manualChans[e.chIdx] = true
		} else {
			if a.manualContacts == nil {
				a.manualContacts = make(map[[32]byte]bool)
			}
			a.manualContacts[e.contact.Pub] = true
		}
	}
}
