package main

import (
	"io"
	"net"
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
