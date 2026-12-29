package main

import (
	"io"
	"net"
	"strings"
	"testing"

	"github.com/OwlShack/meshcore-go/companion"
)

func contactFrame(seed byte, name string) []byte {
	p := make([]byte, 148)
	p[0] = companion.RespContact
	for i := 1; i <= 32; i++ {
		p[i] = seed
	}
	p[33] = 1 // type
	p[34] = 0 // flags
	p[35] = 0 // out path len
	copy(p[36+64:36+64+32], name)
	return mustFrame(companion.FrameTypeIncoming, p)
}

func mustFrame(t byte, payload []byte) []byte {
	f, err := companion.FrameEncode(t, payload)
	if err != nil {
		panic(err)
	}
	return f
}

func TestFetchContactsNoDuplicates(t *testing.T) {
	host, dev := net.Pipe()
	defer host.Close()
	defer dev.Close()

	link := NewLink(host)
	go link.Run()

	go func() {
		parser := companion.NewFrameParser()
		buf := make([]byte, 512)
		for {
			n, err := dev.Read(buf)
			if err != nil {
				return
			}
			for _, f := range parser.Feed(buf[:n]) {
				if len(f.Data) == 0 || f.Data[0] != companion.CmdGetContacts {
					continue
				}
				dev.Write(mustFrame(companion.FrameTypeIncoming,
					[]byte{companion.RespContactsStart, 3, 0, 0, 0}))
				dev.Write(contactFrame(1, "alice"))
				dev.Write(contactFrame(2, "bob"))
				dev.Write(contactFrame(3, "carol"))
				dev.Write(mustFrame(companion.FrameTypeIncoming,
					[]byte{companion.RespEndOfContacts, 0, 0, 0, 0}))
			}
		}
	}()

	app := &App{link: link}
	cs, err := app.fetchContacts()
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 3 {
		t.Fatalf("got %d contacts, want 3: %+v", len(cs), cs)
	}
	for i, want := range []string{"alice", "bob", "carol"} {
		if cs[i].Name != want {
			t.Fatalf("contact %d = %q, want %q", i, cs[i].Name, want)
		}
	}
	_ = io.Discard
}

func TestFetchContactsDeduplicatesNewestWins(t *testing.T) {
	host, dev := net.Pipe()
	defer host.Close()
	defer dev.Close()

	link := NewLink(host)
	go link.Run()

	records := []companion.ContactResponse{
		{PublicKey: pub(1), Type: advTypeChat, AdvertName: "alice-old", OutPathLen: outPathUnknown, LastModified: 10},
		{PublicKey: pub(2), Type: advTypeChat, AdvertName: "bob", OutPathLen: outPathUnknown, LastModified: 5},
		{PublicKey: pub(1), Type: advTypeChat, AdvertName: "alice-newest-tie", OutPathLen: outPathUnknown, LastModified: 20},
		{PublicKey: pub(1), Type: advTypeChat, AdvertName: "alice-stale", OutPathLen: outPathUnknown, LastModified: 15},
		{PublicKey: pub(1), Type: advTypeChat, AdvertName: "alice-newest-tie-last", OutPathLen: outPathUnknown, LastModified: 20},
		{PublicKey: pub(3), Type: advTypeChat, AdvertName: "carol", OutPathLen: outPathUnknown, LastModified: 1},
	}
	go func() {
		parser := companion.NewFrameParser()
		buf := make([]byte, 512)
		for {
			n, err := dev.Read(buf)
			if err != nil {
				return
			}
			for _, f := range parser.Feed(buf[:n]) {
				if len(f.Data) == 0 || f.Data[0] != companion.CmdGetContacts {
					continue
				}
				dev.Write(mustFrame(companion.FrameTypeIncoming,
					companion.ContactsStartResponse{Count: uint32(len(records)), HasCount: true}.ToBytes()))
				for _, c := range records {
					dev.Write(mustFrame(companion.FrameTypeIncoming, c.ToBytes()))
				}
				dev.Write(mustFrame(companion.FrameTypeIncoming,
					companion.EndOfContactsResponse{}.ToBytes()))
			}
		}
	}()

	app := &App{link: link}
	cs, err := app.fetchContacts()
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 3 {
		t.Fatalf("got %d contacts, want 3: %+v", len(cs), cs)
	}
	for i, want := range []string{"alice-newest-tie-last", "bob", "carol"} {
		if cs[i].Name != want {
			t.Fatalf("contact %d = %q, want %q", i, cs[i].Name, want)
		}
	}
	if cs[0].LastModified != 20 {
		t.Fatalf("kept lastmod = %d, want 20", cs[0].LastModified)
	}
}

// fetchContactsHarness returns an app whose link is served by answer on every
// CMD_GET_CONTACTS.
func fetchContactsHarness(t *testing.T, answer func(dev net.Conn)) *App {
	t.Helper()
	host, dev := net.Pipe()
	t.Cleanup(func() { host.Close(); dev.Close() })
	link := NewLink(host)
	go link.Run()
	go func() {
		parser := companion.NewFrameParser()
		buf := make([]byte, 512)
		for {
			n, err := dev.Read(buf)
			if err != nil {
				return
			}
			for _, f := range parser.Feed(buf[:n]) {
				if len(f.Data) > 0 && f.Data[0] == companion.CmdGetContacts {
					answer(dev)
				}
			}
		}
	}()
	return &App{link: link}
}

// TestFetchContactsIncompleteCount: the START frame announces the total; fewer
// CONTACT records than that must fail instead of yielding a truncated list.
func TestFetchContactsIncompleteCount(t *testing.T) {
	app := fetchContactsHarness(t, func(dev net.Conn) {
		dev.Write(mustFrame(companion.FrameTypeIncoming,
			[]byte{companion.RespContactsStart, 3, 0, 0, 0}))
		dev.Write(contactFrame(1, "alice"))
		dev.Write(mustFrame(companion.FrameTypeIncoming,
			[]byte{companion.RespEndOfContacts, 0, 0, 0, 0}))
	})
	_, err := app.fetchContacts()
	if err == nil || !strings.Contains(err.Error(), "incomplete contact list: received 1 of 3") {
		t.Fatalf("err = %v, want incomplete contact list", err)
	}
}

// TestFetchContactsNoStartCount: a START frame without a count cannot be
// validated; the received records are accepted as-is.
func TestFetchContactsNoStartCount(t *testing.T) {
	app := fetchContactsHarness(t, func(dev net.Conn) {
		dev.Write(mustFrame(companion.FrameTypeIncoming, []byte{companion.RespContactsStart}))
		dev.Write(contactFrame(1, "alice"))
		dev.Write(mustFrame(companion.FrameTypeIncoming,
			[]byte{companion.RespEndOfContacts, 0, 0, 0, 0}))
	})
	cs, err := app.fetchContacts()
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 1 || cs[0].Name != "alice" {
		t.Fatalf("contacts = %+v, want just alice", cs)
	}
}
