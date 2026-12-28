package main

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/OwlShack/meshcore-go"
	"github.com/OwlShack/meshcore-go/companion"
)

func TestWriteAtomicRemovesTempOnRenameError(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeAtomic(target, []byte("data")); err == nil {
		t.Fatal("rename onto a directory must fail")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "target" {
		t.Fatalf("leftover files after failed rename: %v", entries)
	}
}

func TestSetContactPath(t *testing.T) {
	app := testApp()
	app.contacts = []contact{{Name: "rep", Pub: pub(2)}}
	app.slots[1].target = &target{kind: "contact", name: "rep", prefix: [6]byte{2, 2, 2, 2, 2, 2}}
	app.cur = 1

	var raw [64]byte
	copy(raw[:], []byte{0xaa, 0xbb})
	fresh := contactFromResponse(companion.ContactResponse{
		PublicKey: pub(2), AdvertName: "rep", OutPathLen: meshcore.MakePathLen(1, 2), OutPath: raw,
	})
	app.setContactPath(fresh)
	if got := app.contacts[0].pathString(); got != "AA,BB" {
		t.Fatalf("path = %q, want AA,BB", got)
	}
	if got := app.promptInfo(app.slots[1]); got != "AA,BB" {
		t.Fatalf("prompt path = %q, want AA,BB", got)
	}

	// A later zero-hop path and a reset (flood) path are picked up too.
	fresh = contactFromResponse(companion.ContactResponse{
		PublicKey: pub(2), AdvertName: "rep", OutPathLen: meshcore.MakePathLen(1, 0),
	})
	app.setContactPath(fresh)
	if got := app.promptInfo(app.slots[1]); got != "0HOP" {
		t.Fatalf("prompt path = %q, want 0HOP", got)
	}
	fresh = contactFromResponse(companion.ContactResponse{PublicKey: pub(2), AdvertName: "rep", OutPathLen: 0xFF})
	app.setContactPath(fresh)
	if got := app.promptInfo(app.slots[1]); got != "FLOOD" {
		t.Fatalf("prompt path = %q, want FLOOD after reset", got)
	}
}

// Full-key path updates must not touch another contact sharing the prefix or
// write the path-change line into the wrong conversation.
func TestSetLocalPathUsesFullPubkey(t *testing.T) {
	app := testApp()
	pubA := pub(1)
	pubB := pub(1)
	pubB[31] = 2
	prefix := [6]byte{1, 1, 1, 1, 1, 1}
	app.contacts = []contact{{Name: "a", Pub: pubA}, {Name: "b", Pub: pubB}}
	app.slots[1].target = &target{kind: contactKind, name: "b", prefix: prefix}
	app.cur = 1

	app.setLocalPathByPub(pubB, meshcore.MakePathLen(1, 2), []byte{0xaa, 0xbb})
	if app.contacts[0].OutPathKnown || app.contacts[0].pathString() != "FLOOD" {
		t.Fatalf("first contact changed: %+v", app.contacts[0])
	}
	if got := app.contacts[1].pathString(); got != "AA,BB" {
		t.Fatalf("second contact path = %q, want AA,BB", got)
	}
	if got := app.slots[1].texts(); len(got) != 1 ||
		!strings.HasSuffix(got[0], " b path set from FLOOD to AA,BB") {
		t.Fatalf("slot = %q", got)
	}
	if src := app.findSource(contactSourceKey(pubA)); src != nil && len(src.lines) != 0 {
		t.Fatalf("wrong conversation got lines: %q", src.texts())
	}
}

// No path-change line is emitted when the resolved state is unchanged.
func TestSetLocalPathNoChangeSilent(t *testing.T) {
	app := testApp()
	app.contacts = []contact{{Name: "rep", Pub: pub(2)}}
	prefix := [6]byte{2, 2, 2, 2, 2, 2}
	app.slots[1].target = &target{kind: contactKind, name: "rep", prefix: prefix}

	app.setLocalPath(prefix, outPathUnknown, nil) // FLOOD -> FLOOD
	if got := app.slots[1].texts(); len(got) != 0 {
		t.Fatalf("unchanged path wrote %q", got)
	}
	app.setLocalPath(prefix, meshcore.MakePathLen(1, 0), nil) // FLOOD -> 0HOP
	if got := app.slots[1].texts(); len(got) != 1 || !strings.HasSuffix(got[0], " rep path set from FLOOD to 0HOP") {
		t.Fatalf("first change = %q", got)
	}
	app.setLocalPath(prefix, 0, nil) // 0HOP -> 0HOP
	if got := app.slots[1].texts(); len(got) != 1 {
		t.Fatalf("unchanged 0HOP wrote %q", got)
	}
}

// PUSH_CODE_PATH_UPDATED carries just the public key; the client re-fetches the
// contact and applies its new path.
func TestPathUpdatedPush(t *testing.T) {
	host, dev := net.Pipe()
	defer host.Close()
	defer dev.Close()
	link := NewLink(host)
	go link.Run()

	reply := contactPathFrame(t, 2, "rep", []byte{0xaa, 0xbb}, meshcore.MakePathLen(1, 2))
	go func() {
		parser := companion.NewFrameParser()
		buf := make([]byte, 512)
		for {
			n, err := dev.Read(buf)
			if err != nil {
				return
			}
			for _, f := range parser.Feed(buf[:n]) {
				if len(f.Data) == 0 || f.Data[0] != companion.CmdGetContactByKey {
					continue
				}
				dev.Write(reply)
			}
		}
	}()

	app := testApp()
	app.link = link
	app.contacts = []contact{{Name: "rep", Pub: pub(2)}}
	app.slots[1].target = &target{kind: contactKind, name: "rep", prefix: [6]byte{2, 2, 2, 2, 2, 2}}
	app.cur = 1

	app.handlePush(companion.Response{
		Code: companion.PushPathUpdated,
		Data: companion.PushPathUpdatedResponse{PublicKey: pub(2)},
	})

	runUpdates(t, app)
	if got := app.contacts[0].pathString(); got != "AA,BB" {
		t.Fatalf("path = %q, want AA,BB", got)
	}
	if got := app.slots[1].texts(); len(got) != 1 || !strings.HasSuffix(got[0], " rep path set from FLOOD to AA,BB") {
		t.Fatalf("slot = %q, want path set line", got)
	}
}

func contactPathFrame(t *testing.T, seed byte, name string, outPath []byte, pathLen byte) []byte {
	t.Helper()
	p := make([]byte, 148)
	p[0] = companion.RespContact
	for i := 1; i <= 32; i++ {
		p[i] = seed
	}
	p[33] = 1 // type: chat
	p[35] = pathLen
	copy(p[36:100], outPath)
	copy(p[100:132], name)
	return mustFrame(companion.FrameTypeIncoming, p)
}

// TestStalePathClearedByFloodSent: if the companion reports a send went flood
// while the local mirror has a known path, the mirror is cleared to FLOOD.
func TestStalePathClearedByFloodSent(t *testing.T) {
	app := testApp()
	app.contacts = []contact{{Name: "rep", Pub: pub(2), OutPathKnown: true,
		OutPathLen: meshcore.MakePathLen(1, 2), OutPath: []byte{0xaa, 0xbb}}}

	// Direct/flood mismatch: cleared.
	app.checkSentFlood(pub(2), companion.SentResponse{IsFlood: true, HasExtended: true})
	if c := app.contacts[0]; c.OutPathKnown || c.pathString() != "FLOOD" {
		t.Fatalf("after flood SENT: %+v path=%q", c, c.pathString())
	}

	// No mismatch / legacy replies do nothing.
	app.contacts[0].OutPathKnown = true
	app.contacts[0].OutPathLen = meshcore.MakePathLen(1, 2)
	app.contacts[0].OutPath = []byte{0xaa, 0xbb}
	app.checkSentFlood(pub(2), companion.SentResponse{IsFlood: false, HasExtended: true})
	app.checkSentFlood(pub(2), companion.SentResponse{IsFlood: true, HasExtended: false})
	if c := app.contacts[0]; !c.OutPathKnown || c.pathString() != "AA,BB" {
		t.Fatalf("mirror cleared unexpectedly: %+v path=%q", c, c.pathString())
	}

	// A flood result for B must not clear A when both share a 6-byte prefix.
	pubA := pub(2)
	pubB := pub(2)
	pubB[31] = 3
	app.contacts = []contact{
		{Name: "a", Pub: pubA, OutPathKnown: true, OutPathLen: meshcore.MakePathLen(1, 2), OutPath: []byte{0xaa, 0xbb}},
		{Name: "b", Pub: pubB, OutPathKnown: true, OutPathLen: meshcore.MakePathLen(1, 2), OutPath: []byte{0xcc, 0xdd}},
	}
	app.checkSentFlood(pubB, companion.SentResponse{IsFlood: true, HasExtended: true})
	if !app.contacts[0].OutPathKnown || app.contacts[1].OutPathKnown {
		t.Fatalf("flood result cleared wrong contact: %+v", app.contacts)
	}
}

// A PUSH_PATH_UPDATED for a contact not in the local list must not report a
// path change or open a slot.
func TestPathUpdatedPushUnknownContact(t *testing.T) {
	host, dev := net.Pipe()
	defer host.Close()
	defer dev.Close()
	link := NewLink(host)
	go link.Run()

	reply := contactPathFrame(t, 3, "unknown", []byte{0xaa, 0xbb}, meshcore.MakePathLen(1, 2))
	go func() {
		parser := companion.NewFrameParser()
		buf := make([]byte, 512)
		for {
			n, err := dev.Read(buf)
			if err != nil {
				return
			}
			for _, f := range parser.Feed(buf[:n]) {
				if len(f.Data) == 0 || f.Data[0] != companion.CmdGetContactByKey {
					continue
				}
				dev.Write(reply)
			}
		}
	}()

	app := testApp()
	app.link = link
	app.cur = 0
	app.handlePush(companion.Response{
		Code: companion.PushPathUpdated,
		Data: companion.PushPathUpdatedResponse{PublicKey: pub(3)},
	})
	runUpdates(t, app)
	for i := range app.slots {
		if len(app.slots[i].lines) != 0 {
			t.Fatalf("slot %d got lines for unknown contact: %q", i, app.slots[i].texts())
		}
	}
}

func TestPathDiscoveryAppliesFullContactIdentity(t *testing.T) {
	host, dev := net.Pipe()
	t.Cleanup(func() { host.Close(); dev.Close() })
	link := NewLink(host)
	go link.Run()
	pubA := pub(1)
	pubB := pub(1)
	pubB[31] = 2
	prefix := [6]byte{1, 1, 1, 1, 1, 1}
	update := make(chan []byte, 1)
	go func() {
		parser := companion.NewFrameParser()
		buf := make([]byte, 512)
		for {
			n, err := dev.Read(buf)
			if err != nil {
				return
			}
			for _, f := range parser.Feed(buf[:n]) {
				if len(f.Data) == 0 {
					continue
				}
				switch f.Data[0] {
				case companion.CmdGetContactByKey:
					dev.Write(mustFrame(companion.FrameTypeIncoming, companion.ContactResponse{
						PublicKey: pubB, Type: advTypeRepeater, AdvertName: "b",
						OutPathLen: outPathUnknown,
					}.ToBytes()))
				case companion.CmdAddUpdateContact:
					update <- append([]byte(nil), f.Data...)
					dev.Write(mustFrame(companion.FrameTypeIncoming, []byte{companion.RespOk}))
				}
			}
		}
	}()

	a := contact{Name: "a", Pub: pubA, Type: advTypeRepeater}
	b := contact{Name: "b", Pub: pubB, Type: advTypeRepeater}
	app := testApp()
	app.link = link
	app.self = "me"
	app.contacts = []contact{a, b}
	app.slots[1].target = newContactTarget(prefix, "b", contactSourceKey(pubB).id)
	l := app.addSlotMessage(1, "me", "!path", true)
	app.pathApply = map[[6]byte]pathApplyRequest{prefix: {contact: b, line: l}}
	app.handlePush(companion.Response{
		Code: companion.PushPathDiscoveryResponse,
		Data: companion.PushPathDiscoveryResp{
			PubKeyPrefix: prefix,
			OutPathLen:   meshcore.MakePathLen(1, 2),
			OutPath:      []byte{0xaa, 0xbb},
			InPathLen:    meshcore.MakePathLen(1, 1),
			InPath:       []byte{0xee},
		},
	})
	var upd []byte
	select {
	case upd = <-update:
	case <-time.After(2 * time.Second):
		t.Fatal("no path update command")
	}
	runUpdates(t, app)
	if upd[0] != companion.CmdAddUpdateContact || string(upd[1:33]) != string(pubB[:]) ||
		upd[35] != meshcore.MakePathLen(1, 2) || string(upd[36:38]) != string([]byte{0xaa, 0xbb}) {
		t.Fatalf("path update = %x, want contact b update", upd)
	}
	if app.contacts[0].pathString() != "FLOOD" || app.contacts[1].pathString() != "AA,BB" {
		t.Fatalf("paths = %q/%q, want FLOOD/AA,BB", app.contacts[0].pathString(), app.contacts[1].pathString())
	}
	if got := strings.Join(app.sourceForContact(b).texts(), "|"); !strings.Contains(got, " b received via AA,BB") {
		t.Fatalf("b transcript = %q", got)
	}
	if src := app.findSource(contactSourceKey(pubA)); src != nil && len(src.lines) != 0 {
		t.Fatalf("a transcript got path discovery lines: %q", src.texts())
	}
}

func TestInvalidPathLengthsNormalized(t *testing.T) {
	var raw [64]byte
	c := contactFromResponse(companion.ContactResponse{
		PublicKey: pub(2), AdvertName: "rep", OutPathLen: meshcore.MakePathLen(3, 30), OutPath: raw,
	})
	if c.OutPathKnown || c.pathString() != "FLOOD" {
		t.Fatalf("oversized path accepted: %+v path=%q", c, c.pathString())
	}
	var four [64]byte
	c = contactFromResponse(companion.ContactResponse{
		PublicKey: pub(2), AdvertName: "rep", OutPathLen: meshcore.MakePathLen(4, 1),
		OutPath: four,
	})
	if c.OutPathKnown || c.pathString() != "FLOOD" {
		t.Fatalf("4-byte hash path accepted: %+v path=%q", c, c.pathString())
	}
	short := contact{OutPathKnown: true, OutPathLen: meshcore.MakePathLen(2, 2), OutPath: []byte{1, 2}}
	if got := short.pathString(); got != "FLOOD" {
		t.Fatalf("short stored path = %q, want FLOOD", got)
	}
	if _, _, err := normalizeContactPath(meshcore.MakePathLen(4, 1), make([]byte, 4)); err == nil {
		t.Fatal("4-byte hash width accepted by normalizeContactPath")
	}
	if _, _, err := normalizeContactPath(meshcore.MakePathLen(2, 2), []byte{1, 2}); err == nil {
		t.Fatal("short path accepted by normalizeContactPath")
	}
}
