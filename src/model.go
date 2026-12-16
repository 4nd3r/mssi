// Core data model: the App, its sources and visible slots, lines, target kinds,
// the ordered queue of posted UI updates and the low-level line helpers. The UI
// goroutine owns App state except atomic mqtt and link I/O; background
// goroutines post closures through updateQueue. See source.go/slots.go for the
// source/slot split and ui.go/render.go for loop and output.

package main

import (
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/gdamore/tcell/v2"
)

// slotKeys maps a slot to the key that selects it. The first entry is the
// control slot; the rest follow the keyboard: number row, then letter rows in
// QWERTY order.
const slotKeys = "`1234567890qwertyuiopasdfghjklzxcvbnm"

type target struct {
	kind   string // statusKind, channelKind or dmKind
	name   string
	chIdx  int
	prefix [6]byte
	mode   int // modeChat, modeCLI or modeRequest (request mode uses "!")
}

// Slot modes: how the input reaching a slot is interpreted.
const (
	modeChat    int = iota // ">": plain text (chat) to the target
	modeCLI                // "#": text to the target's CLI
	modeRequest            // "!": structured requests (login, status, ...)
)

// Target kinds.
const (
	statusKind  = "status"  // the control slot
	channelKind = "channel" // a MeshCore group channel
	dmKind      = "dm"      // a direct conversation with a contact
)

// contactFlagFavourite is the LSB of the contact flags byte.
const contactFlagFavourite = 1

// line is one drawn chat line. msg is nil for command output and local
// notices; chat lines carry their provenance so they can be persisted.
type line struct {
	text  string
	owner *source // conversation that persists this line
	msg   *message
	// sender is the name column for a non-persisted data-slot line (request
	// echo/reply, send error); chat lines use msg.Sender instead.
	sender string
	// chanLine is a channel chat line (not a DM line); a channel message this
	// radio never heard is shown dimmed.
	chanLine bool
	// cmdEcho marks the control slot's echo of a typed command: its leading
	// "> " or "# " is dimmed.
	cmdEcho bool
	// logLine marks a "<LEVEL> <module> message" line: the level is bright,
	// the module dim, the message normal.
	logLine   bool
	levelEnd  int // byte offset just past the level
	moduleEnd int // byte offset just past the module
	// listRow marks a channel/contact listing row: the identifier is dim
	// (idStart/idEnd are its byte range) and listMeta is the right-aligned tail
	// (MANUAL, out-path, F, slot key); listBright holds byte ranges inside
	// listMeta drawn bright (F and slot key).
	listRow    bool
	idStart    int
	idEnd      int
	listMeta   string
	listBright [][2]int
	dimPrefix  int // if >0, this many leading bytes are dim
}

// lineSender is the name column of the line: the chat sender or, for
// non-persisted slot lines, the stored name.
func (l *line) lineSender() string {
	if l.msg != nil {
		return l.msg.Sender
	}
	return l.sender
}

// metaParts is the right-aligned message meta ("A 2h 3r 4o #scope") plus the
// byte range of the observer meta field inside it, so the renderer can
// highlight just that field. Listing rows return their own right-aligned tail
// and bright ranges (F and slot key).
func (l *line) metaParts() (text string, ranges [][2]int) {
	if l.listRow && l.listMeta != "" {
		return l.listMeta, l.listBright
	}
	m := l.msg
	if m == nil {
		return "", nil
	}
	obsStart, obsEnd := -1, -1
	var b strings.Builder
	add := func(part string) int {
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		start := b.Len()
		b.WriteString(part)
		return start
	}
	if m.Acked {
		add("A")
	}
	if m.Hops != nil {
		add(strconv.Itoa(*m.Hops) + "h")
	}
	if m.Reps > 0 {
		add(strconv.Itoa(m.Reps) + "r")
	}
	if m.Obs > 0 {
		obsStart = add(strconv.Itoa(m.Obs) + "o")
		obsEnd = b.Len()
	}
	if m.Scope != "" {
		add(m.Scope)
	}
	if m.Queued {
		add("Q")
	}
	if obsStart >= 0 {
		ranges = append(ranges, [2]int{obsStart, obsEnd})
	}
	return b.String(), ranges
}

// meta is the right-aligned message meta text.
func (l *line) meta() string {
	s, _ := l.metaParts()
	return s
}

// source is a channel or DM conversation: the target identity and all
// persisted conversation state. Sources exist independently of keyboard slots;
// a slot is only a user-facing binding to a source.
type source struct {
	target  *target
	lines   []*line
	cleared []*line // hidden by ctrl+l, kept in memory for persistence

	scope      string   // session scope override for a channel ("" = unscoped)
	scopeSet   bool     // whether the override is active at all
	hist       []string // prompt history, oldest first
	histPos    int      // steps back from the newest entry; 0 = not browsing
	draft      string   // input saved when history browsing started
	histSource string   // channel PSK or contact pubkey in hex (control: device key)
}

// slot is one keyboard-selectable view: the control slot or a binding to one
// source. View state lives here; transcript and history live on the source.
type slot struct {
	*source
	activity bool
	pinned   bool // opened from the config "open" list: ctrl+d keeps it
	off      int  // wrapped rows scrolled up from the tail; 0 = live

	pending    []rune // unsubmitted input while this slot is not focused
	pendingPos int    // cursor position in pending
}

func newSlot() *slot { return &slot{source: &source{}} }

// title is what the prompt shows: the name, prefixed by the 6-byte public key
// prefix for contacts.
func (s *slot) title() string {
	if s == nil || s.source == nil || s.target == nil {
		return ""
	}
	return s.target.name
}

type App struct {
	scr  tcell.Screen
	link *Link

	slots   []*slot
	sources map[sourceKey]*source
	cur     int

	input  []rune
	curPos int

	sendMu  sync.Mutex   // serializes sends so a scope override cannot interleave
	updates *updateQueue // closures posted by background work, applied in order

	target string       // device path or address as given on the command line
	mqtt   atomic.Int32 // MQTT broker state: mqttConnecting/Up

	contacts []contact // set once, before Run
	channels []chanInfo

	manualChans map[int]bool      // companion channel indexes with "manual"
	manualDMs   map[[32]byte]bool // contact public keys with "manual"
	self        string

	quit  bool
	dirty bool

	stop     chan struct{} // closed by Stop to unwind MQTT and other loops
	stopOnce sync.Once
	mqttDone chan struct{} // closed when the MQTT loop returns

	debug     bool            // show DEBUG log lines (config "debug")
	debugMods map[string]bool // if debug is false, show only these debug modules
	// hover is the mouse-hovered screen row plus one (0 = no hover); hovering a
	// row inverts the whole logical line (all wrapped rows) in reverse video.
	hover int
	// draining is true while a message-drain goroutine is running (UI-owned).
	draining bool

	lastStateErr string // last persistence error shown, to avoid repeating it

	dirs     dirs
	devKey   string // device public key in hex; salts state file names
	scopes   *scopeConfig
	defScope string // device default scope name, shown for unassigned channels
	defKey   []byte // device default scope key (16 bytes), if any

	sentChan    map[chanKey]*line         // our own channel sends, by channel and timestamp
	discarded   map[chanKey]bool          // replaced own attempts: ignore late copies
	pendingReqs map[uint32]pendingRequest // binary/anon requests by RESP_SENT tag
	earlyReqs   map[uint32][]byte         // binary replies that beat tag registration
	pathApply   map[[6]byte]bool          // bare "path" discovery: apply reply path
	chanMeta    map[chanKey]*chanRec
	observers   map[chanKey]map[string]bool // MQTT observers per channel message
	pendingAck  map[uint32]*line            // our DM sends, so an ACK can be attached
	earlyAck    map[uint32]bool             // ACKs seen before the echo line existed
}

func NewApp(scr tcell.Screen, link *Link, d dirs, cfg *scopeConfig) *App {
	debugAll, debugMods := resolveDebug(cfg.debug, cfg.debugMods)
	a := &App{
		scr:       scr,
		link:      link,
		updates:   newUpdateQueue(),
		dirty:     true,
		stop:      make(chan struct{}),
		dirs:      d,
		scopes:    cfg,
		debug:     debugAll,
		debugMods: debugMods,
	}
	a.slots = make([]*slot, len(slotKeys))
	for i := range a.slots {
		a.slots[i] = newSlot()
	}
	a.slots[0].target = &target{kind: statusKind}
	if link != nil {
		link.SetRxHook(a.traceCompanionFrame)
	}
	return a
}

// slotKey is the displayed slot character: letters are shown uppercase, while
// the binding stays the letter key (alt+q and alt+Q both select it).
func slotKey(i int) string { return strings.ToUpper(string(slotKeys[i])) }

// slotKeyOrder returns the keyboard position of a displayed slot key,
// or -1 for an unknown key. slotKeys already follows the QWERTY layout.
func slotKeyOrder(key string) int {
	return strings.Index(slotKeys, strings.ToLower(key))
}

// updateQueue is the FIFO of closures posted by background goroutines. The UI
// goroutine drains it; producers never block, and updates keep their order (a
// plain buffered channel would need a reordering fallback when full).
type updateQueue struct {
	mu    sync.Mutex
	items []func()
	wake  chan struct{}
}

func newUpdateQueue() *updateQueue {
	return &updateQueue{wake: make(chan struct{}, 1)}
}

func (q *updateQueue) post(f func()) {
	q.mu.Lock()
	q.items = append(q.items, f)
	q.mu.Unlock()
	select {
	case q.wake <- struct{}{}:
	default: // already signalled: the UI will see this item too
	}
}

// take returns all queued closures, oldest first.
func (q *updateQueue) take() []func() {
	q.mu.Lock()
	items := q.items
	q.items = nil
	q.mu.Unlock()
	return items
}

// post hands f to the UI goroutine.
func (a *App) post(f func()) { a.updates.post(f) }

// control prints a line of command output in the control slot.
func (a *App) control(text string) *line {
	l := a.appendLineTo(a.slots[0].source, text)
	a.markControl()
	a.dirty = true
	return l
}

// markControl flags the control slot when something is written to it while
// another slot is focused, so important log lines are noticed.
func (a *App) markControl() {
	if a.cur != 0 {
		a.slots[0].activity = true
	}
}

// activityKey is the slot label shown in the activity indicator; the control
// slot is shown as "~" instead of its backtick key.
func activityKey(i int) string {
	if i == 0 {
		return "~"
	}
	return slotKey(i)
}

// note prints straight into the control slot without a separator (used for
// traffic that is not command output).
func (a *App) note(text string) {
	a.appendLineTo(a.slots[0].source, text)
	a.markControl()
	a.dirty = true
}

// appendLineTo adds a line to a source. If the source is bound to a scrolled
// slot, its offset is advanced by the line's wrapped height so the visible
// text stays anchored instead of jumping when new messages arrive.
func (a *App) appendLineTo(src *source, text string) *line {
	l := &line{text: text, owner: src}
	if i, s := a.slotForSource(src); i >= 0 && s.off > 0 {
		s.off += a.lineRows(l)
	}
	src.lines = append(src.lines, l)
	return l
}

// lineRows is the rendered height of one line at the current screen width.
func (a *App) lineRows(l *line) int {
	if a.scr == nil {
		return 0
	}
	w, _ := a.scr.Size()
	if w <= 0 {
		return 0
	}
	return len(wrapLine(l, w))
}

// adjustScrolledLine adds the height difference when fields set after append
// (message meta, listing tail) change a line's wrapped height.
func (a *App) adjustScrolledLine(i int, l *line, oldRows int) {
	a.adjustScrolledLineFor(a.slots[i].source, l, oldRows)
}

func (a *App) adjustScrolledLineFor(src *source, l *line, oldRows int) {
	i, s := a.slotForSource(src)
	if i < 0 || s.off <= 0 || a.scr == nil {
		return
	}
	s.off += a.lineRows(l) - oldRows
	if s.off < 0 {
		s.off = 0
	}
}

func (a *App) addLine(i int, text string) *line {
	if i < 0 || i >= len(a.slots) {
		return nil
	}
	return a.addLineSrc(a.slots[i].source, text)
}

// addLineSrc adds a line to a source and flags activity on its bound slot.
func (a *App) addLineSrc(src *source, text string) *line {
	if src == nil {
		return nil
	}
	l := a.appendLineTo(src, text)
	if i, _ := a.slotForSource(src); i >= 0 && i != a.cur {
		a.slots[i].activity = true
	}
	a.dirty = true
	return l
}

// unheard reports a channel message with no evidence that it was on the air:
// no hop count (this radio never received a copy) and no repeats (no rebroadcast
// of our own message was heard). This covers broker-only messages and our own
// sends that nothing has repeated back yet.
func (l *line) unheard() bool {
	return l.chanLine && l.msg != nil && l.msg.Hops == nil && l.msg.Reps == 0
}
