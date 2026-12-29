// Core data model: the App, its sources and visible slots, lines, target kinds,
// the ordered queue of posted UI updates and the low-level line helpers. The UI
// goroutine owns App state except atomic mqtt and link I/O; background
// goroutines post closures through updateQueue. Channel reads on the MQTT
// decode goroutine use a locked snapshot. See source.go/slots.go for the
// source/slot split and ui.go/render.go for loop and output.

package main

import (
	"os"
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
	kind   string // statusKind, channelKind or contactKind
	name   string
	id     string  // full channel PSK or contact pubkey hex; fallback id when unknown
	chIdx  int     // channel slot index for companion commands
	prefix [6]byte // contact public key prefix for companion commands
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
	contactKind = "contact" // a conversation with a contact
)

// contactFlagFavourite is the LSB of the contact flags byte.
const contactFlagFavourite = 1

// lineMark overrides a byte range's tone, used for trace result styling.
type lineMark struct {
	start, end int
	tone       tone
}

// line is one drawn chat line. msg is nil for command output and local
// notices; chat lines carry their provenance so they can be persisted.
type line struct {
	text  string
	owner *source // conversation that persists this line
	msg   *message
	// marks are extra byte-range tone overrides applied after built-in marks.
	marks []lineMark
	// cmdEcho marks the control slot's echo of a typed command: its leading
	// "> " or "# " is dimmed.
	cmdEcho bool
	// logLine marks a "<LEVEL> <module> message" line: the level is bright,
	// the module dim, the message normal.
	logLine   bool
	levelEnd  int // byte offset just past the level
	moduleEnd int // byte offset just past the module
	// listRow marks a channel/contact listing row: only the type letter is dim
	// (typeStart/typeEnd); listMeta is the right-aligned tail (MANUAL,
	// out-path, F, slot key); listBright holds byte ranges inside listMeta
	// drawn bright (F and slot key).
	listRow    bool
	typeStart  int
	typeEnd    int
	listMeta   string
	listBright [][2]int
}

// lineSender is the chat sender, or empty for non-message lines.
func (l *line) lineSender() string {
	if l.msg != nil {
		return l.msg.Sender
	}
	return ""
}

// metaParts is the right-aligned message meta ("2x 4o 3r #scope A Q") plus the
// bright byte ranges of a listing row's tail (F and slot key). Chat meta is
// always drawn dim.
func (l *line) metaParts() (text string, ranges [][2]int) {
	if l.listRow && l.listMeta != "" {
		return l.listMeta, l.listBright
	}
	m := l.msg
	if m == nil {
		return "", nil
	}
	// Own sends stay meta-less until there is evidence they got out: an ACK,
	// a heard repeat, an MQTT observer or a duplicate.
	if m.Own && !m.Ack && m.Reps == 0 && m.Obs == 0 && len(m.Dup) == 0 {
		return "", nil
	}
	var b strings.Builder
	add := func(part string) {
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(part)
	}
	if len(m.Dup) > 0 {
		add(strconv.Itoa(len(m.Dup)+1) + "x")
	}
	if m.Obs > 0 {
		add(strconv.Itoa(m.Obs) + "o")
	}
	if m.Reps > 0 {
		add(strconv.Itoa(m.Reps) + "r")
	}
	if m.Scope != "" {
		add(m.Scope)
	}
	if m.Ack {
		add("A")
	}
	if m.Queue {
		add("Q")
	}
	return b.String(), nil
}

// meta is the right-aligned message meta text.
func (l *line) meta() string {
	s, _ := l.metaParts()
	return s
}

// source is a channel or contact conversation: the target identity and all
// persisted conversation state. Sources exist independently of keyboard slots;
// a slot is only a user-facing binding to a source.
type source struct {
	target  *target
	lines   []*line
	cleared []*line // hidden by ctrl+l, kept in memory for persistence

	hist       []string // prompt history, oldest first
	histPos    int      // steps back from the newest entry; 0 = not browsing
	draft      string   // input saved when history browsing started
	histSource string   // channel PSK or contact pubkey in hex (control: device key)

	lastSendSec  uint32 // Unix second of the last submitted line, any mode
	lastSendText string // text of that line, to make same-second repeats a no-op
}

// slot is one keyboard-selectable view: the control slot or a binding to one
// source. View state lives here; transcript and history live on the source.
type slot struct {
	*source
	activity bool
	pinned   bool // opened from the config "open" list: ctrl+d keeps it
	mode     int  // modeChat, modeCLI or modeRequest (request mode uses "!")
	off      int  // wrapped rows scrolled up from the tail; 0 = live

	scope      string // session scope override for a channel ("" = unscoped)
	scopeSet   bool   // whether the override is active at all
	pending    []rune // unsubmitted input while this slot is not focused
	pendingPos int    // cursor position in pending
}

func newSlot() *slot { return &slot{source: &source{}} }

// title is what the prompt shows: the channel or contact name.
func (s *slot) title() string {
	if s == nil || s.source == nil || s.target == nil {
		return ""
	}
	return s.target.name
}

type App struct {
	scr  tcell.Screen
	link *Link

	slots    []*slot
	sources  map[sourceKey]*source
	cur      int
	prevSlot int // slot index + 1 that cur was switched from; 0 = unknown

	input  []rune
	curPos int

	sendMu    sync.Mutex    // serializes sends so a scope override cannot interleave
	contactMu sync.Mutex    // serializes contact read-modify-write updates
	rfPrev    chan struct{} // completion turn of the previously submitted RF operation
	updates   *updateQueue  // closures posted by background work, applied in order

	mqtt atomic.Int32 // MQTT broker state: mqttConnecting/Up

	contacts    []contact // the known contact list (UI-owned)
	channels    []chanInfo
	channelsMu  sync.RWMutex // guards channels against background MQTT decoding reads
	maxChannels int          // companion channel slot count from device info; 0 = unknown

	manualChans        map[int]bool      // companion channel indexes with "manual"
	manualContacts     map[[32]byte]bool // contact public keys with "manual"
	pendingContactAdds map[[32]byte]bool // queued contact adds reserved before completion
	// pendingContactDeletes marks contact removals the user issued through the
	// r commands; the device's confirmation push must not log a second line.
	pendingContactDeletes map[[32]byte]bool
	self                  string

	// lastAdvert is the newest full-record advert push; a following
	// PUSH_CODE_CONTACTS_FULL names the newcomer the device could not store.
	lastAdvertSet bool
	lastAdvert    contact

	quit    bool
	dirty   bool
	keys    chan tcell.Event // input events from the single PollEvent goroutine
	signals <-chan os.Signal // SIGTERM channel; quitting is handled in startup/Run
	sigterm bool             // quit because SIGTERM arrived

	stop     chan struct{} // closed by Stop to unwind MQTT and other loops
	stopOnce sync.Once
	mqttDone chan struct{} // closed when the MQTT loop returns

	debug     bool            // show DEBUG log lines (config "debug")
	debugMods map[string]bool // if debug is false, show only these debug modules
	// draining is true while a message-drain goroutine is running (UI-owned).
	draining   bool
	drainAgain bool // a MSG_WAITING push arrived while draining

	lastStateErr string // last persistence error shown, to avoid repeating it

	dirs     dirs
	devKey   string // device public key in hex; salts state file names
	scopes   *scopeConfig
	defScope string // device default scope name, shown for unassigned channels
	defKey   []byte // device default scope key (16 bytes), if any

	sentChan       map[chanKey]*line            // our own channel sends, by channel and timestamp
	sentAt         map[chanKey]uint32           // local unix time each sentChan key was added
	pendingReqs    map[uint32]pendingRequest    // binary/anon requests by RESP_SENT tag
	pendingReqSeq  uint64                       // insertion sequence for pendingReqs eviction
	earlyReqs      map[uint32][]byte            // binary replies that beat tag registration
	earlyReqAt     map[uint32]uint32            // local unix time each earlyReqs entry arrived
	consumedReqs   map[uint32]uint32            // tags already matched, ignore duplicate replies
	pathApply      map[[6]byte]pathApplyRequest // "path" discovery: apply reply path
	pendingReplies map[pendingReplyKey][]*line  // prefix-correlated replies (login/status/telemetry/discovery)
	chanMeta       map[chanKey]*chanRec
	observers      map[chanKey]map[string]bool // MQTT observers per channel message
	observerAt     map[chanKey]uint32          // local unix time each observers key was added
	pendingAck     map[uint32]*line            // our contact sends, so an ACK can be attached
	pendingAckAt   map[uint32]uint32           // local unix time each pendingAck code was added
	earlyAck       map[uint32]bool             // ACKs seen before the echo line existed
	earlyAckAt     map[uint32]uint32           // local unix time each earlyAck code was seen
	pendingTraces  map[uint32]*pendingTrace    // trace requests by tag, with timeout timers
}

func NewApp(scr tcell.Screen, link *Link, d dirs, cfg *scopeConfig) *App {
	debugAll, debugMods := resolveDebug(cfg.debug, cfg.debugMods)
	a := &App{
		scr:       scr,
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
	a.attachLink(link)
	return a
}

// attachLink sets the link once transport setup completes and installs the
// debug RX hook if configured.
func (a *App) attachLink(link *Link) {
	a.link = link
	if link != nil && a.debugEnabled("link") {
		link.SetRxHook(a.traceCompanionFrame)
	}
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

// maxControlLines caps the in-memory control-slot transcript.
const maxControlLines = 2000

// control prints a line of command output in the control slot.
func (a *App) control(text string) *line {
	src := a.slots[0].source
	l := a.appendLineTo(src, text)
	if len(src.lines) > maxControlLines {
		kept := make([]*line, maxControlLines)
		copy(kept, src.lines[len(src.lines)-maxControlLines:])
		src.lines = kept
	}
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

// adjustScrolledLineFor adds the height difference when fields set after
// append (message meta, listing tail) change a line's wrapped height.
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

// unconfirmed reports an own message with listed confirmation fields and no
// evidence yet. Own messages without a confirm list are never dimmed.
func (l *line) unconfirmed() bool {
	m := l.msg
	return m != nil && m.Own && len(m.Confirm) > 0 && !m.confirmed()
}
