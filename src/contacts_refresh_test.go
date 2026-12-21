package main

import (
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/OwlShack/meshcore-go/companion"
)

type contactReloadFake struct {
	link     *Link
	mu       sync.Mutex
	contacts []companion.ContactResponse
	fail     bool
	gate     <-chan struct{}
	requests int
}

func newContactReloadFake(t *testing.T, contacts []companion.ContactResponse, gate <-chan struct{}) *contactReloadFake {
	t.Helper()
	host, dev := net.Pipe()
	link := NewLink(host)
	go link.Run()
	f := &contactReloadFake{link: link, contacts: contacts, gate: gate}
	go func() {
		parser := companion.NewFrameParser()
		buf := make([]byte, 512)
		for {
			n, err := dev.Read(buf)
			if err != nil {
				return
			}
			for _, frame := range parser.Feed(buf[:n]) {
				if len(frame.Data) == 0 || frame.Data[0] != companion.CmdGetContacts {
					continue
				}
				f.mu.Lock()
				f.requests++
				f.mu.Unlock()
				if f.gate != nil {
					<-f.gate
				}
				f.mu.Lock()
				fail := f.fail
				list := append([]companion.ContactResponse(nil), f.contacts...)
				f.mu.Unlock()
				if fail {
					_, _ = dev.Write(mustFrame(companion.FrameTypeIncoming, []byte{companion.RespErr, 1}))
					continue
				}
				_, _ = dev.Write(mustFrame(companion.FrameTypeIncoming,
					companion.ContactsStartResponse{Count: uint32(len(list)), HasCount: true}.ToBytes()))
				for _, c := range list {
					_, _ = dev.Write(mustFrame(companion.FrameTypeIncoming, c.ToBytes()))
				}
				_, _ = dev.Write(mustFrame(companion.FrameTypeIncoming,
					companion.EndOfContactsResponse{}.ToBytes()))
			}
		}
	}()
	t.Cleanup(func() {
		_ = link.Close()
		_ = dev.Close()
	})
	return f
}

func (f *contactReloadFake) setContacts(cs []companion.ContactResponse) {
	f.mu.Lock()
	f.contacts = append([]companion.ContactResponse(nil), cs...)
	f.mu.Unlock()
}

func (f *contactReloadFake) setFail(v bool) {
	f.mu.Lock()
	f.fail = v
	f.mu.Unlock()
}

func (f *contactReloadFake) requestCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.requests
}

func waitContactRequests(t *testing.T, f *contactReloadFake, n int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if f.requestCount() >= n {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %d GetContacts requests, got %d", n, f.requestCount())
}

func contactNames(cs []contact) string {
	names := make([]string, len(cs))
	for i, c := range cs {
		names[i] = c.Name
	}
	return strings.Join(names, ",")
}

func TestContactReloadOnAdvertAndDeletePushes(t *testing.T) {
	alice := companion.ContactResponse{PublicKey: pub(1), Type: advTypeChat, AdvertName: "alice", OutPathLen: outPathUnknown}
	bob := companion.ContactResponse{PublicKey: pub(2), Type: advTypeChat, AdvertName: "bob", OutPathLen: outPathUnknown}
	carol := companion.ContactResponse{PublicKey: pub(3), Type: advTypeChat, AdvertName: "carol", OutPathLen: outPathUnknown}
	fake := newContactReloadFake(t, []companion.ContactResponse{alice}, nil)
	app := testApp()
	app.link = fake.link
	app.contacts = []contact{contactFromResponse(alice)}

	// PushAdvert for a known contact must not trigger a full reload.
	app.handlePush(companion.Response{Code: companion.PushAdvert, Data: companion.PushAdvertResponse{PublicKey: pub(1)}})
	time.Sleep(30 * time.Millisecond)
	if n := fake.requestCount(); n != 0 {
		t.Fatalf("known PushAdvert triggered %d reloads, want 0", n)
	}

	// PushAdvert for an unknown key handles new auto-added contacts on current
	// firmware (which sends pubkey-only pushes for stored new contacts).
	fake.setContacts([]companion.ContactResponse{alice, bob})
	app.handlePush(companion.Response{Code: companion.PushAdvert, Data: companion.PushAdvertResponse{PublicKey: pub(2)}})
	runUpdates(t, app)
	if got := contactNames(app.contacts); got != "alice,bob" {
		t.Fatalf("after unknown PushAdvert contacts = %q, want alice,bob", got)
	}
	if _, ok := app.findEntry("bob"); !ok {
		t.Fatal("new contact is not listed after reload")
	}
	logs := strings.Join(app.slots[0].texts(), "\n")
	if !strings.Contains(logs, "INFO mesh reloading contacts...") ||
		!strings.Contains(logs, "INFO mesh 2 contacts") {
		t.Fatalf("successful reload logs missing: %q", logs)
	}

	// PushNewAdvert reloads the full list too.
	fake.setContacts([]companion.ContactResponse{alice})
	app.handlePush(companion.Response{
		Code: companion.PushNewAdvert,
		Data: companion.PushNewAdvertResponse{PublicKey: pub(2), Type: advTypeChat, AdvertName: "bob", OutPathLen: outPathUnknown},
	})
	runUpdates(t, app)
	if got := contactNames(app.contacts); got != "alice" {
		t.Fatalf("after PushNewAdvert contacts = %q, want alice", got)
	}

	// PushContactDeleted reloads too, removing overwritten contacts from the list.
	fake.setContacts([]companion.ContactResponse{alice, carol})
	app.handlePush(companion.Response{
		Code: companion.PushContactDeleted,
		Data: companion.PushContactDeletedResponse{PublicKey: pub(2)},
	})
	runUpdates(t, app)
	if got := contactNames(app.contacts); got != "alice,carol" {
		t.Fatalf("after PushContactDeleted contacts = %q, want alice,carol", got)
	}
	if n := fake.requestCount(); n != 3 {
		t.Fatalf("GetContacts requests = %d, want 3", n)
	}

	// A failed reload keeps the previous list and logs a warning.
	fake.setFail(true)
	app.handlePush(companion.Response{
		Code: companion.PushNewAdvert,
		Data: companion.PushNewAdvertResponse{PublicKey: pub(2), Type: advTypeChat, AdvertName: "bob", OutPathLen: outPathUnknown},
	})
	runUpdates(t, app)
	if got := contactNames(app.contacts); got != "alice,carol" {
		t.Fatalf("failed reload changed contacts to %q", got)
	}
	if app.contactsReloading {
		t.Fatal("contactsReloading stayed set after failed reload")
	}
	found := false
	for _, text := range app.slots[0].texts() {
		if strings.Contains(text, "contacts reload failed") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("failed reload did not log a warning: %q", app.slots[0].texts())
	}
}

func TestContactReloadCoalesces(t *testing.T) {
	alice := companion.ContactResponse{PublicKey: pub(1), Type: advTypeChat, AdvertName: "alice", OutPathLen: outPathUnknown}
	bob := companion.ContactResponse{PublicKey: pub(2), Type: advTypeChat, AdvertName: "bob", OutPathLen: outPathUnknown}
	gate := make(chan struct{}, 1)
	fake := newContactReloadFake(t, []companion.ContactResponse{alice}, gate)
	app := testApp()
	app.link = fake.link
	app.contacts = []contact{contactFromResponse(alice)}

	app.handlePush(companion.Response{Code: companion.PushAdvert, Data: companion.PushAdvertResponse{PublicKey: pub(2)}})
	waitContactRequests(t, fake, 1)
	// A second contact push during the in-flight reload sets the rerun flag.
	app.handlePush(companion.Response{Code: companion.PushAdvert, Data: companion.PushAdvertResponse{PublicKey: pub(3)}})
	gate <- struct{}{}
	runUpdates(t, app)
	if got := contactNames(app.contacts); got != "alice" {
		t.Fatalf("first reload contacts = %q, want alice", got)
	}

	waitContactRequests(t, fake, 2)
	if !app.contactsReloading {
		t.Fatal("coalesced reload did not stay active")
	}
	fake.setContacts([]companion.ContactResponse{alice, bob})
	gate <- struct{}{}
	runUpdates(t, app)
	if got := contactNames(app.contacts); got != "alice,bob" {
		t.Fatalf("second reload contacts = %q, want alice,bob", got)
	}
	if app.contactsReloading || app.contactsReloadAgain {
		t.Fatalf("reload flags after coalesced run = %v/%v, want false/false", app.contactsReloading, app.contactsReloadAgain)
	}
	if n := fake.requestCount(); n != 2 {
		t.Fatalf("GetContacts requests = %d, want 2", n)
	}
	reloading := 0
	for _, text := range app.slots[0].texts() {
		if text == "INFO mesh reloading contacts..." {
			reloading++
		}
	}
	if reloading != 2 {
		t.Fatalf("reloading log lines = %d, want 2", reloading)
	}
}
