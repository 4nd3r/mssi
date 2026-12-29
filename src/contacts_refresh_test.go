package main

import (
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/OwlShack/meshcore-go/companion"
)

// contactFetchFake answers CMD_GET_CONTACT_BY_KEY (the only device request
// contact pushes should need) with the record the test installs for the key,
// or an error otherwise. It counts the requests it served.
type contactFetchFake struct {
	link     *Link
	mu       sync.Mutex
	replies  map[[32]byte]companion.ContactResponse
	requests int
}

func newContactFetchFake(t *testing.T) *contactFetchFake {
	t.Helper()
	host, dev := net.Pipe()
	link := NewLink(host)
	go link.Run()
	f := &contactFetchFake{
		link:    link,
		replies: make(map[[32]byte]companion.ContactResponse),
	}
	go func() {
		parser := companion.NewFrameParser()
		buf := make([]byte, 512)
		for {
			n, err := dev.Read(buf)
			if err != nil {
				return
			}
			for _, frame := range parser.Feed(buf[:n]) {
				if len(frame.Data) < 33 || frame.Data[0] != companion.CmdGetContactByKey {
					continue
				}
				var pub [32]byte
				copy(pub[:], frame.Data[1:33])
				f.mu.Lock()
				f.requests++
				resp, ok := f.replies[pub]
				f.mu.Unlock()
				if !ok {
					_, _ = dev.Write(mustFrame(companion.FrameTypeIncoming, []byte{companion.RespErr, 1}))
					continue
				}
				_, _ = dev.Write(mustFrame(companion.FrameTypeIncoming, resp.ToBytes()))
			}
		}
	}()
	t.Cleanup(func() {
		_ = link.Close()
		_ = dev.Close()
	})
	return f
}

func (f *contactFetchFake) setReply(pub [32]byte, c companion.ContactResponse) {
	f.mu.Lock()
	f.replies[pub] = c
	f.mu.Unlock()
}

func (f *contactFetchFake) requestCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.requests
}

func waitContactRequests(t *testing.T, f *contactFetchFake, n int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if f.requestCount() >= n {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %d GetContactByKey requests, got %d", n, f.requestCount())
}

func contactNames(cs []contact) string {
	names := make([]string, len(cs))
	for i, c := range cs {
		names[i] = c.Name
	}
	return strings.Join(names, ",")
}

// TestContactPushesAreTargeted: contact pushes change the one contact they
// name. New-advert records apply directly, unknown pubkey-only adverts fetch
// that contact, deletions remove locally, and pushes never reload the full
// list (the only device request is the single-contact fetch).
func TestContactPushesAreTargeted(t *testing.T) {
	alice := companion.ContactResponse{PublicKey: pub(1), Type: advTypeChat, AdvertName: "alice", OutPathLen: outPathUnknown}
	carol := companion.ContactResponse{PublicKey: pub(3), Type: advTypeChat, AdvertName: "carol", OutPathLen: outPathUnknown}
	fake := newContactFetchFake(t)
	app := testApp()
	app.link = fake.link
	app.contacts = []contact{contactFromResponse(alice)}

	// Pubkey-only advert for a known contact: nothing to do, no fetch.
	app.handlePush(companion.Response{Code: companion.PushAdvert, Data: companion.PushAdvertResponse{PublicKey: pub(1)}})
	time.Sleep(30 * time.Millisecond)
	if n := fake.requestCount(); n != 0 {
		t.Fatalf("known PushAdvert caused %d device requests, want 0", n)
	}

	// Full-record new advert: applied directly, no device request at all.
	app.handlePush(companion.Response{
		Code: companion.PushNewAdvert,
		Data: companion.PushNewAdvertResponse{PublicKey: pub(2), Type: advTypeChat, AdvertName: "bob", OutPathLen: outPathUnknown},
	})
	if got := contactNames(app.contacts); got != "alice,bob" {
		t.Fatalf("after PushNewAdvert contacts = %q, want alice,bob", got)
	}
	if _, ok := app.findEntry("bob"); !ok {
		t.Fatal("new contact is not listed after PushNewAdvert")
	}
	if n := fake.requestCount(); n != 0 {
		t.Fatalf("PushNewAdvert caused %d device requests, want 0", n)
	}

	// A second full-record advert for the same key replaces that entry only.
	app.handlePush(companion.Response{
		Code: companion.PushNewAdvert,
		Data: companion.PushNewAdvertResponse{PublicKey: pub(2), Type: advTypeChat, AdvertName: "robert", OutPathLen: outPathUnknown},
	})
	if got := contactNames(app.contacts); got != "alice,robert" {
		t.Fatalf("repeat PushNewAdvert contacts = %q, want alice,robert", got)
	}

	// Pubkey-only advert for an unknown key fetches that one contact.
	fake.setReply(pub(3), carol)
	app.handlePush(companion.Response{Code: companion.PushAdvert, Data: companion.PushAdvertResponse{PublicKey: pub(3)}})
	runUpdates(t, app)
	if got := contactNames(app.contacts); got != "alice,robert,carol" {
		t.Fatalf("after unknown PushAdvert contacts = %q, want alice,robert,carol", got)
	}
	if n := fake.requestCount(); n != 1 {
		t.Fatalf("GetContactByKey requests = %d, want 1", n)
	}

	// A failed single fetch for a still-unknown key (the device answers
	// not-found) leaves the list unchanged; the failure posts no UI update,
	// so wait for the device request instead.
	app.handlePush(companion.Response{Code: companion.PushAdvert, Data: companion.PushAdvertResponse{PublicKey: pub(4)}})
	waitContactRequests(t, fake, 2)
	time.Sleep(20 * time.Millisecond)
	if got := contactNames(app.contacts); got != "alice,robert,carol" {
		t.Fatalf("failed fetch changed contacts to %q", got)
	}

	// Deletion is local and idempotent: a repeated push (mesh-rs removal
	// sends two) is a no-op and needs no device request.
	app.handlePush(companion.Response{Code: companion.PushContactDeleted, Data: companion.PushContactDeletedResponse{PublicKey: pub(2)}})
	if got := contactNames(app.contacts); got != "alice,carol" {
		t.Fatalf("after PushContactDeleted contacts = %q, want alice,carol", got)
	}
	app.handlePush(companion.Response{Code: companion.PushContactDeleted, Data: companion.PushContactDeletedResponse{PublicKey: pub(2)}})
	if got := contactNames(app.contacts); got != "alice,carol" {
		t.Fatalf("second PushContactDeleted changed contacts to %q", got)
	}
	if n := fake.requestCount(); n != 2 {
		t.Fatalf("device requests = %d, want just the 2 fetches", n)
	}
	for _, text := range app.slots[0].texts() {
		if strings.Contains(text, "reloading") {
			t.Fatalf("contact push logged a reload line: %q", text)
		}
	}
	// Additions report like the n commands, removals like the r command; the
	// replace, the failed fetch and the repeated delete log nothing.
	newLogs, removedLogs := 0, 0
	for _, text := range app.slots[0].texts() {
		if strings.Contains(text, "INFO mesh new user ") {
			newLogs++
		}
		if strings.Contains(text, "INFO mesh removed user ") {
			removedLogs++
		}
	}
	if newLogs != 2 {
		t.Fatalf("new-contact INFO lines = %d, want 2 (bob, carol): %q", newLogs, app.slots[0].texts())
	}
	if removedLogs != 1 {
		t.Fatalf("removed-contact INFO lines = %d, want 1 (robert): %q", removedLogs, app.slots[0].texts())
	}
}

// TestContactsFullWarns: the push follows a dropped newcomer's advert. The
// contact stays in mssi's local list, the warning names it, the tracked advert
// is consumed, and a second push without a fresh advert warns generically.
func TestContactsFullWarns(t *testing.T) {
	fake := newContactFetchFake(t)
	app := testApp()
	app.link = fake.link

	app.handlePush(companion.Response{
		Code: companion.PushNewAdvert,
		Data: companion.PushNewAdvertResponse{PublicKey: pub(2), Type: advTypeChat, AdvertName: "bob", OutPathLen: outPathUnknown},
	})
	app.handlePush(companion.Response{Code: companion.PushContactsFull, Data: companion.PushContactsFullResponse{}})
	texts := strings.Join(app.slots[0].texts(), "\n")
	if !strings.Contains(texts, "WARN mesh device contact list full: bob was not stored by the device") {
		t.Fatalf("control slot = %q, want a named full warning", texts)
	}
	if got := contactNames(app.contacts); got != "bob" {
		t.Fatalf("contacts = %q, want the newcomer kept locally", got)
	}

	app.handlePush(companion.Response{Code: companion.PushContactsFull, Data: companion.PushContactsFullResponse{}})
	texts = strings.Join(app.slots[0].texts(), "\n")
	if !strings.Contains(texts, "WARN mesh device contact list full: a new contact was not stored by the device") {
		t.Fatalf("control slot = %q, want a generic full warning", texts)
	}
	if n := fake.requestCount(); n != 0 {
		t.Fatalf("ContactsFull caused %d device requests, want 0", n)
	}
}

// TestUserRemovalPushLogsOnce: on mesh-rs a user-issued removal is confirmed
// by a deletion push, so the push must apply the removal without logging a
// second "removed" line; a spontaneous eviction still logs.
func TestUserRemovalPushLogsOnce(t *testing.T) {
	app := testApp()
	alice := contactFromResponse(companion.ContactResponse{
		PublicKey: pub(1), Type: advTypeChat, AdvertName: "alice", OutPathLen: outPathUnknown,
	})
	app.contacts = []contact{alice}
	app.pendingContactDeletes = map[[32]byte]bool{pub(1): true}

	// The push confirming the user-issued ru: removal applies, no second log.
	app.handlePush(companion.Response{Code: companion.PushContactDeleted, Data: companion.PushContactDeletedResponse{PublicKey: pub(1)}})
	if len(app.contacts) != 0 {
		t.Fatalf("contacts = %q, want the pending removal applied", contactNames(app.contacts))
	}
	removed := 0
	for _, text := range app.slots[0].texts() {
		if strings.Contains(text, "INFO mesh removed user ") {
			removed++
		}
	}
	if removed != 0 {
		t.Fatalf("push logged a removal despite the user-issued one: %q", app.slots[0].texts())
	}
	if len(app.pendingContactDeletes) != 0 {
		t.Fatal("pending removal was not consumed by the push")
	}

	// A spontaneous eviction with no user removal in flight logs as usual.
	app.contacts = []contact{alice}
	app.handlePush(companion.Response{Code: companion.PushContactDeleted, Data: companion.PushContactDeletedResponse{PublicKey: pub(1)}})
	for _, text := range app.slots[0].texts() {
		if strings.Contains(text, "INFO mesh removed user ") {
			removed++
		}
	}
	if removed != 1 {
		t.Fatalf("removed lines = %d, want 1 (the eviction only): %q", removed, app.slots[0].texts())
	}
}
