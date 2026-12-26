package main

// maxTextLen is the firmware's MAX_TEXT_LEN (src/helpers/BaseChatMesh.h:8:
// 10 * CIPHER_BLOCK_SIZE with CIPHER_BLOCK_SIZE 16). The firmware measures it
// with strlen, so it is a UTF-8 byte budget.
const maxTextLen = 160

// noInputLimit marks slots without a byte limit (the control slot).
const noInputLimit = -1

// inputLimitFor returns the maximum message size in UTF-8 bytes for slot i, or
// noInputLimit when the slot has no limit.
//
// The firmware's hard limit is MAX_TEXT_LEN (160 bytes, strlen). A channel
// message is sent as "<node_name>: <text>", so its body budget shrinks by the
// node name and ": " (160 - name - 2) — the absolute maximum the firmware
// accepts before truncating.
//
// But our own echoes (repeats, scope/hops in the meta) come from the companion's
// RX log, which drops raw packets that do not fit its 176-byte serial frame. The
// channel packet's encrypted payload is padded to 16-byte blocks, so a body of
// name+": ", the 5-byte header and ceil((...)/16)*16 bytes of ciphertext jumps
// by one block and no longer fits once the body would exceed
// 160 - 5 - (len(name) + 2) = 153 - len(name) bytes. Below that the packet stays
// at 167 bytes and repeats are visible; at one byte more it becomes 183 and is
// dropped. Use the stricter, repeat-visible budget for channels.
func (a *App) inputLimitFor(i int) int {
	if i <= 0 || i >= len(a.slots) {
		return noInputLimit
	}
	t := a.slots[i].target
	if t == nil {
		return noInputLimit
	}
	switch t.kind {
	case channelKind:
		n := maxTextLen - 5 - (len(a.self) + 2) // 153 - len(name): keeps the RX log alive
		if n < 0 {
			return 0
		}
		return n
	case contactKind:
		// Contact payload is 5 + text, padded to 16-byte blocks + 2-byte MAC;
		// the packet fits the 176-byte RX frame up to a 155-byte text. The
		// firmware accepts 160, but beyond 155 our flood copies stop being
		// visible in the RX log. Use the repeat-visible budget for contacts
		// too.
		return 153
	}
	return noInputLimit
}

// inputLimit is the limit for the focused slot.
func (a *App) inputLimit() int { return a.inputLimitFor(a.cur) }

// inputBytes is the UTF-8 size of a rune slice.
func inputBytes(r []rune) int { return len(string(r)) }

// clampInput drops runes from the end until the text fits max bytes.
func clampInput(r []rune, max int) []rune {
	if max < 0 {
		return r
	}
	total := 0
	for i, c := range r {
		total += len(string(c))
		if total > max {
			return r[:i]
		}
	}
	return r
}
