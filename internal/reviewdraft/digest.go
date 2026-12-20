package reviewdraft

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
)

// DigestPrefix starts the bytes a digest covers, so a digest made for one
// purpose or version never equals one made for another.
const DigestPrefix = "niwa.review-approval/v1\n"

// Approval is everything a digest covers: what would be posted, where, at
// which commit and as whom.
type Approval struct {
	Owner      string
	Repository string
	Number     int
	Commit     string
	Account    string
	Verdict    string
	Body       string
	Comments   []Comment
}

// Digest is the SHA-256, in lowercase hex, of DigestPrefix followed by the
// canonical encoding of a.
func (a Approval) Digest() string {
	sum := sha256.Sum256([]byte(DigestPrefix + a.canonical()))
	return hex.EncodeToString(sum[:])
}

// canonical is a's one encoding: a JSON array with no white space, holding
// owner/repository lowercased, number, commit, account, verdict, body and the
// comments in the order they were written. Each comment is an object with
// path, line, side, start_line, start_side and body in that order, an absent
// optional field as null. It is written out by hand, never through
// encoding/json, so another Go release can't change the bytes.
func (a Approval) canonical() string {
	var b strings.Builder
	b.WriteByte('[')
	writeString(&b, strings.ToLower(a.Owner+"/"+a.Repository))
	b.WriteByte(',')
	b.WriteString(strconv.Itoa(a.Number))
	for _, s := range []string{strings.ToLower(a.Commit), a.Account, a.Verdict, a.Body} {
		b.WriteByte(',')
		writeString(&b, s)
	}
	b.WriteString(",[")
	for i, c := range a.Comments {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(`{"path":`)
		writeString(&b, c.Path)
		b.WriteString(`,"line":` + strconv.Itoa(c.Line) + `,"side":`)
		writeString(&b, c.Side)
		b.WriteString(`,"start_line":`)
		if c.StartLine == nil {
			b.WriteString("null")
		} else {
			b.WriteString(strconv.Itoa(*c.StartLine))
		}
		b.WriteString(`,"start_side":`)
		if c.StartSide == nil {
			b.WriteString("null")
		} else {
			writeString(&b, *c.StartSide)
		}
		b.WriteString(`,"body":`)
		writeString(&b, c.Body)
		b.WriteByte('}')
	}
	b.WriteString("]]")
	return b.String()
}

// writeString writes s as a JSON string with the least escaping JSON allows:
// the quote, the backslash and the control characters below U+0020, with the
// short forms where JSON has one and \u00xx in lowercase hex where it
// doesn't. Every other character is written as itself in UTF-8.
func writeString(b *strings.Builder, s string) {
	const hexDigits = "0123456789abcdef"
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '"' || c == '\\':
			b.WriteByte('\\')
			b.WriteByte(c)
		case c == '\b':
			b.WriteString(`\b`)
		case c == '\t':
			b.WriteString(`\t`)
		case c == '\n':
			b.WriteString(`\n`)
		case c == '\f':
			b.WriteString(`\f`)
		case c == '\r':
			b.WriteString(`\r`)
		case c < 0x20:
			b.WriteString(`\u00`)
			b.WriteByte(hexDigits[c>>4])
			b.WriteByte(hexDigits[c&0xf])
		default:
			b.WriteByte(c)
		}
	}
	b.WriteByte('"')
}
