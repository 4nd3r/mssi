// Small text helpers shared by the model and commands: timestamps, sorting keys,
// natural ordering, nick splitting and width-aware truncation.

package main

import (
	"encoding/hex"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/rivo/uniseg"
)

// hexUpper encodes bytes as uppercase hexadecimal.
func hexUpper(b []byte) string { return strings.ToUpper(hex.EncodeToString(b)) }

// sortName is the contact sorting key: leading non-alphanumeric characters
// (emoji, punctuation, spaces) are skipped so "🦫Bebra" sorts as "Bebra".
func sortName(name string) string {
	for i := 0; i < len(name); {
		r, size := utf8.DecodeRuneInString(name[i:])
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return name[i:]
		}
		i += size
	}
	return ""
}

// maxContactName is the longest advert name a typical node can carry: the
// 32-byte advert appdata holds 1 type/flags byte, and 8 more for latitude and
// longitude, leaving 23 bytes for the name (31 without a location).
const maxContactName = 23

// truncateWidth cuts s to at most w terminal cells, marking the cut with "…".
// A non-positive w disables truncation and returns s unchanged.
func truncateWidth(s string, w int) string {
	if textWidth(s) <= w || w <= 0 {
		return s
	}
	var b strings.Builder
	used := 0
	gr := uniseg.NewGraphemes(s)
	for gr.Next() {
		cw := gr.Width()
		if used+cw > w-1 {
			break
		}
		b.WriteString(gr.Str())
		used += cw
	}
	b.WriteString("…")
	return b.String()
}

// naturalCompare compares names case-insensitively with digit runs compared by
// value, so "Sea Link 2" sorts before "Sea Link 10".
func naturalCompare(a, b string) int {
	a, b = strings.ToLower(a), strings.ToLower(b)
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		ad, bd := isASCIIDigit(a[i]), isASCIIDigit(b[j])
		if ad && bd {
			ai, aj := digitRunEnd(a, i), digitRunEnd(b, j)
			na := strings.TrimLeft(a[i:ai], "0")
			nb := strings.TrimLeft(b[j:aj], "0")
			if len(na) != len(nb) {
				if len(na) < len(nb) {
					return -1
				}
				return 1
			}
			if na != nb {
				if na < nb {
					return -1
				}
				return 1
			}
			i, j = ai, aj
			continue
		}
		if ad != bd {
			if ad { // a digit sorts before a non-digit
				return -1
			}
			return 1
		}
		if a[i] != b[j] {
			if a[i] < b[j] {
				return -1
			}
			return 1
		}
		i++
		j++
	}
	switch {
	case len(a)-i < len(b)-j:
		return -1
	case len(a)-i > len(b)-j:
		return 1
	}
	return 0
}

func isASCIIDigit(c byte) bool { return c >= '0' && c <= '9' }

// digitRunEnd returns the index just past the digit run starting at i.
func digitRunEnd(s string, i int) int {
	for i < len(s) && isASCIIDigit(s[i]) {
		i++
	}
	return i
}

// splitNick splits "nick: message" at the first colon. Channel messages carry
// no sender on the wire; the name is a convention inside the text. The single
// separator space is removed and the body is preserved so local echoes and
// wire copies share the same key.
func splitNick(text string) (nick, body string, ok bool) {
	i := strings.IndexByte(text, ':')
	if i < 0 {
		return "", "", false
	}
	nick = strings.TrimSpace(text[:i])
	if nick == "" {
		return "", "", false
	}
	return nick, strings.TrimPrefix(text[i+1:], " "), true
}

// splitChannelText extracts the sender from a channel message carried as the
// group payload's separate Sender and Text fields. A message with no sender
// prefix keeps its full text with an empty nick.
func splitChannelText(sender, text string) (nick, body string) {
	full := text
	if sender != "" {
		full = sender + ": " + text
	}
	if nick, body, ok := splitNick(full); ok {
		return nick, body
	}
	return "", full
}

func fmtTime(t time.Time) string { return t.Format("15:04:05") }

// fmtUnix renders an epoch-seconds timestamp in local time; zero means never.
func fmtUnix(ts uint32) string {
	if ts == 0 {
		return "never"
	}
	return time.Unix(int64(ts), 0).Format("2006-01-02 15:04:05")
}

// shortText trims a string for a DEBUG log line, keeping it readable.
func shortText(s string) string { return truncateWidth(s, 40) }

// countText renders "no <plural>", "1 <singular>" or "N <plural>".
func countText(n int, singular, plural string) string {
	switch n {
	case 0:
		return "no " + plural
	case 1:
		return "1 " + singular
	}
	return fmt.Sprintf("%d %s", n, plural)
}
