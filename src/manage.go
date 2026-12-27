// Companion management commands: adverts, adding/removing channels and
// contacts, and toggling contact flags.
package main

import (
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/OwlShack/meshcore-go"
	"github.com/OwlShack/meshcore-go/companion"
)

func splitFirstField(s string) (first, rest string, ok bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", "", false
	}
	i := strings.IndexAny(s, " \t")
	if i < 0 {
		return s, "", false
	}
	rest = strings.TrimSpace(s[i+1:])
	return s[:i], rest, rest != ""
}

// startManage runs one companion management operation in submission order.
func (a *App) startManage(fn func()) {
	prev := a.managePrev
	turn := make(chan struct{})
	a.managePrev = turn
	go func() {
		defer close(turn)
		if prev != nil {
			<-prev
		}
		fn()
	}()
}

// markContactsReloaded requests another contact reload when a management
// update lands while one is already in flight.
func (a *App) markContactsReloaded() {
	if a.contactsReloading {
		a.contactsReloadAgain = true
	}
}

func (a *App) advertCommand(flood bool) {
	what := "0hop"
	if flood {
		what = "flood"
	}
	a.startManage(func() {
		_, err := a.rfRequest(companion.SendSelfAdvertCommand{Flood: flood}.ToBytes(),
			5*time.Second, companion.RespOk, companion.RespErr)
		if err != nil {
			a.post(func() {
				a.logError("mesh", "advert %s: %v", what, err)
			})
			return
		}
		a.post(func() {
			a.logInfo("mesh", "sent %s advert", what)
		})
	})
}

func (a *App) newChannelCommand(arg string) {
	arg = strings.TrimSpace(arg)
	if arg == "" {
		a.logWarn("ui", "usage: nc #name | nc <psk> <name>")
		return
	}
	var entry *meshcore.ChannelEntry
	if strings.HasPrefix(arg, "#") {
		if strings.ContainsAny(arg, " \t") {
			a.logWarn("ui", "usage: nc #name | nc <psk> <name>")
			return
		}
		entry = meshcore.NewChannelFromHashtag(arg)
	} else {
		pskHex, name, ok := splitFirstField(arg)
		if !ok {
			a.logWarn("ui", "usage: nc #name | nc <psk> <name>")
			return
		}
		if len(pskHex) != 32 {
			a.logWarn("ui", "channel PSK must be 32 hex characters")
			return
		}
		psk, err := hex.DecodeString(pskHex)
		if err != nil || len(psk) != 16 {
			a.logWarn("ui", "channel PSK must be 32 hex characters")
			return
		}
		entry, err = meshcore.NewChannelFromPSK(name, psk)
		if err != nil {
			a.logWarn("ui", "channel: %v", err)
			return
		}
	}
	if entry.Name == "" || len([]byte(entry.Name)) > 31 {
		a.logWarn("ui", "channel name must be 1-31 bytes")
		return
	}
	if len(entry.PSK) != 16 {
		a.logWarn("ui", "channel PSK must be 16 bytes")
		return
	}
	name := entry.Name
	psk := append([]byte(nil), entry.PSK...)
	pskHex := strings.ToUpper(hex.EncodeToString(entry.PSK))
	hash := entry.Hash
	var secret [16]byte
	copy(secret[:], entry.PSK)
	maxCh := a.maxChannels

	a.startManage(func() {
		idx, err := a.freeChannelSlot(maxCh)
		if err != nil {
			a.post(func() {
				a.logError("mesh", "add channel %s: %v", name, err)
			})
			return
		}
		_, err = a.rfRequest(
			companion.SetChannelCommand{ChannelIdx: byte(idx), Name: name, Secret: secret}.ToBytes(),
			5*time.Second, companion.RespOk, companion.RespErr)
		if err != nil {
			a.post(func() {
				a.logError("mesh", "add channel %s: %v", name, err)
			})
			return
		}
		a.post(func() {
			a.replaceChannel(chanInfo{Idx: idx, Name: name, PSK: psk, Hash: hash})
			delete(a.manualChans, idx)
			a.logInfo("mesh", "new channel %s %s", pskHex, name)
			a.dirty = true
		})
	})
}

func isChannelNotFound(res result) bool {
	e, ok := res.Resp.Data.(companion.ErrResponse)
	return ok && e.HasErrorCode && e.ErrorCode == companion.ErrCodeNotFound
}

func (a *App) freeChannelSlot(maxCh int) (int, error) {
	limit := maxCh
	if limit <= 0 {
		limit = 256
	}
	for i := 0; i < limit; i++ {
		res, err := a.rfRequest(
			companion.GetChannelCommand{ChannelIdx: byte(i)}.ToBytes(),
			5*time.Second, companion.RespChannelInfo, companion.RespErr)
		if err != nil {
			if isChannelNotFound(res) {
				return 0, errors.New("no free channel slot")
			}
			return 0, fmt.Errorf("probe channel %d: %w", i, err)
		}
		ch, ok := res.Resp.Data.(companion.ChannelInfoResponse)
		if !ok {
			return 0, fmt.Errorf("probe channel %d: bad response", i)
		}
		if ch.Name == "" && ch.Secret == [16]byte{} {
			return i, nil
		}
	}
	return 0, errors.New("no free channel slot")
}

func (a *App) newContactCommand(typ byte, arg string) {
	pubHex, name, ok := splitFirstField(arg)
	if !ok {
		a.logWarn("ui", "usage: n<type> <pubkey> <name>")
		return
	}
	if len(pubHex) != 64 {
		a.logWarn("ui", "contact public key must be 64 hex characters")
		return
	}
	key, err := hex.DecodeString(pubHex)
	if err != nil || len(key) != 32 {
		a.logWarn("ui", "contact public key must be 64 hex characters")
		return
	}
	if name == "" || !utf8.ValidString(name) || len([]byte(name)) > 31 {
		a.logWarn("ui", "contact name must be 1-31 UTF-8 bytes")
		return
	}
	var pub [32]byte
	copy(pub[:], key)
	if a.hasContactPub(pub) || a.pendingContactAdds[pub] {
		a.logWarn("ui", "contact already exists: %s", name)
		return
	}
	if a.pendingContactAdds == nil {
		a.pendingContactAdds = make(map[[32]byte]bool)
	}
	a.pendingContactAdds[pub] = true
	now := uint32(time.Now().Unix())
	added := contact{
		Name: name, Pub: pub, Type: typ, OutPathLen: outPathUnknown, LastModified: now,
	}
	upd := companion.AddUpdateContactCommand{
		PublicKey: pub, Type: typ, Flags: 0,
		OutPathLen: outPathUnknown, Name: name, LastModified: now,
	}
	keyHex := strings.ToUpper(hex.EncodeToString(pub[:]))
	a.startManage(func() {
		_, err := a.rfRequest(upd.ToBytes(), 5*time.Second, companion.RespOk, companion.RespErr)
		if err != nil {
			a.post(func() {
				delete(a.pendingContactAdds, pub)
				a.logError("mesh", "add %s %s: %v", contactTypeName(typ), keyHex, err)
			})
			return
		}
		a.post(func() {
			delete(a.pendingContactAdds, pub)
			found := false
			for i := range a.contacts {
				if a.contacts[i].Pub == pub {
					a.contacts[i] = added
					found = true
					break
				}
			}
			if !found {
				a.contacts = append(a.contacts, added)
			}
			a.markContactsReloaded()
			a.logInfo("mesh", "new %s %s %s", contactTypeName(typ), keyHex, name)
			a.dirty = true
		})
	})
}

func (a *App) channelByIndex(idx int) (chanInfo, bool) {
	for _, ch := range a.channels {
		if ch.Idx == idx {
			return ch, true
		}
	}
	return chanInfo{}, false
}

// channelSnapshot returns a stable copy of the configured channel list for
// background readers such as MQTT packet decoding.
func (a *App) channelSnapshot() []chanInfo {
	a.channelsMu.RLock()
	defer a.channelsMu.RUnlock()
	return append([]chanInfo(nil), a.channels...)
}

// replaceChannel records ch at its companion index, replacing any stale entry.
func (a *App) replaceChannel(ch chanInfo) {
	a.channelsMu.Lock()
	defer a.channelsMu.Unlock()
	kept := a.channels[:0]
	for _, cur := range a.channels {
		if cur.Idx != ch.Idx {
			kept = append(kept, cur)
		}
	}
	a.channels = append(kept, ch)
}

// removeChannel drops the channel at companion index idx.
func (a *App) removeChannel(idx int) {
	a.channelsMu.Lock()
	defer a.channelsMu.Unlock()
	kept := a.channels[:0]
	for _, cur := range a.channels {
		if cur.Idx != idx {
			kept = append(kept, cur)
		}
	}
	a.channels = kept
}

func contactTypeName(t byte) string {
	switch t {
	case advTypeChat:
		return "user"
	case advTypeRepeater:
		return "repeater"
	case advTypeRoom:
		return "room"
	case advTypeSensor:
		return "sensor"
	}
	return "contact"
}

func (a *App) removeEntry(e listEntry) {
	if e.chIdx >= 0 {
		ch, ok := a.channelByIndex(e.chIdx)
		if !ok {
			a.logWarn("ui", "channel not found")
			return
		}
		pskHex := strings.ToUpper(hex.EncodeToString(ch.PSK))
		a.logInfo("mesh", "removed channel %s %s", pskHex, ch.Name)
		a.startManage(func() {
			var zero [16]byte
			_, err := a.rfRequest(
				companion.SetChannelCommand{ChannelIdx: byte(ch.Idx), Secret: zero}.ToBytes(),
				5*time.Second, companion.RespOk, companion.RespErr)
			if err != nil {
				a.post(func() {
					a.logError("mesh", "delete channel %s: %v", ch.Name, err)
				})
				return
			}
			a.post(func() {
				a.removeChannel(ch.Idx)
				delete(a.manualChans, ch.Idx)
				a.dirty = true
			})
		})
		return
	}

	c := e.contact
	keyHex := strings.ToUpper(hex.EncodeToString(c.Pub[:]))
	kind := contactTypeName(c.Type)
	a.logInfo("mesh", "removed %s %s %s", kind, keyHex, c.Name)
	a.startManage(func() {
		a.contactMu.Lock()
		defer a.contactMu.Unlock()
		_, err := a.rfRequest(
			companion.RemoveContactCommand{PublicKey: c.Pub}.ToBytes(),
			5*time.Second, companion.RespOk, companion.RespErr)
		if err != nil {
			a.post(func() {
				a.logError("mesh", "delete %s %s: %v", kind, keyHex, err)
			})
			return
		}
		a.post(func() {
			kept := a.contacts[:0]
			for _, cur := range a.contacts {
				if cur.Pub != c.Pub {
					kept = append(kept, cur)
				}
			}
			a.contacts = kept
			a.markContactsReloaded()
			a.dirty = true
		})
	})
}

func (a *App) favoriteCommand(arg string) {
	if strings.TrimSpace(arg) == "" {
		a.logWarn("ui", "ff needs a query")
		return
	}
	var contacts []listEntry
	for _, e := range a.listEntries("l") {
		if e.chIdx < 0 {
			contacts = append(contacts, e)
		}
	}
	matches := matchEntries(contacts, arg)
	switch len(matches) {
	case 0:
		return
	case 1:
	default:
		a.printList(matches)
		return
	}
	c := matches[0].contact
	keyHex := strings.ToUpper(hex.EncodeToString(c.Pub[:]))
	var newFlags byte
	a.startManage(func() {
		err := a.updateContact(c, func(upd *companion.AddUpdateContactCommand) {
			upd.Flags ^= contactFlagFavourite
			newFlags = upd.Flags
		})
		if err != nil {
			a.post(func() {
				a.logError("mesh", "favourite %s: %v", c.Name, err)
			})
			return
		}
		a.post(func() {
			for i := range a.contacts {
				if a.contacts[i].Pub == c.Pub {
					a.contacts[i].Flags = newFlags
					a.dirty = true
					break
				}
			}
			a.markContactsReloaded()
			action := "unset"
			if newFlags&contactFlagFavourite != 0 {
				action = "set"
			}
			a.logInfo("mesh", "%s favorite %s %s", action, keyHex, c.Name)
		})
	})
}
