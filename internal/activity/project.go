package activity

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"math/bits"
)

// Decoding a whole transcript line to read a few labels costs most of a scan,
// because nearly all of a line is message text. A projector checks a line's
// syntax in one pass and picks out only the top-level members whose name could
// match one of entry's fields; the decoder then judges those members alone.
//
// The syntax check is written by hand because json.Valid followed by a walk over
// the members took about three times the CPU on real transcripts.
//
// The answer has to be the one json.Unmarshal gives for the whole line, so the
// projector never judges a hard case itself:
//
//   - A line it can't vouch for as valid JSON is decoded in full, which is
//     also how an invalid line gets its error.
//   - A member is left out only when its name can't match a field. Names match
//     in any letter case, so one that needs unescaping or holds a non-ASCII
//     byte (some fold to ASCII letters) is kept.
//   - Kept members stay in order and unchanged, so repeated names, wrong types
//     and escaped values reach the decoder as they were written.
//
// The reused buffer makes a projector unsafe for concurrent use.
type projector struct {
	line []byte
	pos  int
	// kept is the output, reused: project's object of the members that could
	// match a field, or emptied's copy of the line.
	kept []byte
}

// maxProjectDepth is the deepest nesting the projector follows. A deeper line
// is decoded in full, so it only has to be under encoding/json's own limit.
const maxProjectDepth = 64

// trackedNames are entry's member names, compared in any letter case. A test
// holds the two together.
var trackedNames = [][]byte{
	[]byte("type"),
	[]byte("isSidechain"),
	[]byte("isCompactSummary"),
	[]byte("turnOrigin"),
	[]byte("promptSource"),
	[]byte("origin"),
	[]byte("entrypoint"),
	[]byte("permissionDecision"),
	[]byte("timestamp"),
}

// decode returns what json.Unmarshal of line into an entry would.
func (p *projector) decode(line []byte) (entry, error) {
	if p.project(line) {
		line = p.kept
	}
	var e entry
	err := json.Unmarshal(line, &e)
	return e, err
}

// project reports whether line is certainly a valid JSON object. If so, p.kept
// is an object of the members that could match a field.
func (p *projector) project(line []byte) bool {
	p.line, p.pos, p.kept = line, 0, append(p.kept[:0], '{')
	if !p.eat('{') {
		return false
	}
	p.space()
	if !p.eat('}') {
		for {
			start := p.pos
			simple, ok := p.str()
			if !ok {
				return false
			}
			name := line[start+1 : p.pos-1]
			p.space()
			if !p.eat(':') {
				return false
			}
			p.space()
			if !p.value(1) {
				return false
			}
			if !simple || tracked(name) {
				if len(p.kept) > 1 {
					p.kept = append(p.kept, ',')
				}
				p.kept = append(p.kept, line[start:p.pos]...)
			}
			p.space()
			if p.eat('}') {
				break
			}
			if !p.eat(',') {
				return false
			}
			p.space()
		}
	}
	p.space()
	p.kept = append(p.kept, '}')
	return p.pos == len(line)
}

// emptied returns line, which must be valid JSON, with every string of more
// than most bytes between its quotes made "", member names included. It
// decodes as line does, except that those strings are empty, and it is good
// only until p is used again. A string it can't step over, which valid JSON
// has none of, gets the line back as it was: slower to decode, never wrong.
func (p *projector) emptied(line []byte, most int) []byte {
	p.line, p.pos, p.kept = line, 0, p.kept[:0]
	for {
		n := bytes.IndexByte(line[p.pos:], '"')
		if n < 0 {
			p.kept = append(p.kept, line[p.pos:]...)
			return p.kept
		}
		p.kept = append(p.kept, line[p.pos:p.pos+n]...)
		p.pos += n
		start := p.pos
		if _, ok := p.str(); !ok {
			return line
		}
		if p.pos-start-len(`""`) > most {
			p.kept = append(p.kept, `""`...)
		} else {
			p.kept = append(p.kept, line[start:p.pos]...)
		}
	}
}

// tracked reports whether name, plain ASCII without escapes, matches one of
// entry's fields in any letter case.
func tracked(name []byte) bool {
	for _, t := range trackedNames {
		if len(name) == len(t) && bytes.EqualFold(name, t) {
			return true
		}
	}
	return false
}

// eat steps over c if it is next.
func (p *projector) eat(c byte) bool {
	if p.pos < len(p.line) && p.line[p.pos] == c {
		p.pos++
		return true
	}
	return false
}

// space steps over JSON white space.
func (p *projector) space() {
	for p.pos < len(p.line) {
		switch p.line[p.pos] {
		case ' ', '\t', '\r', '\n':
			p.pos++
		default:
			return
		}
	}
}

// value steps over one JSON value nested depth deep, and reports whether it is
// valid.
func (p *projector) value(depth int) bool {
	if p.pos >= len(p.line) {
		return false
	}
	switch c := p.line[p.pos]; c {
	case '"':
		_, ok := p.str()
		return ok
	case 't':
		return p.word("true")
	case 'f':
		return p.word("false")
	case 'n':
		return p.word("null")
	case '{', '[':
		if depth >= maxProjectDepth {
			return false
		}
		p.pos++
		end := c + 2 // '}' follows '{', and ']' follows '[', by two.
		p.space()
		if p.eat(end) {
			return true
		}
		for {
			if c == '{' {
				if _, ok := p.str(); !ok {
					return false
				}
				p.space()
				if !p.eat(':') {
					return false
				}
				p.space()
			}
			if !p.value(depth + 1) {
				return false
			}
			p.space()
			if p.eat(end) {
				return true
			}
			if !p.eat(',') {
				return false
			}
			p.space()
		}
	default:
		return p.number()
	}
}

// word steps over the literal w.
func (p *projector) word(w string) bool {
	if len(p.line)-p.pos < len(w) || string(p.line[p.pos:p.pos+len(w)]) != w {
		return false
	}
	p.pos += len(w)
	return true
}

// number steps over a JSON number.
func (p *projector) number() bool {
	p.eat('-')
	if !p.eat('0') && !p.digits() {
		return false
	}
	if p.eat('.') && !p.digits() {
		return false
	}
	if p.eat('e') || p.eat('E') {
		if !p.eat('+') {
			p.eat('-')
		}
		return p.digits()
	}
	return true
}

// digits steps over one or more digits.
func (p *projector) digits() bool {
	start := p.pos
	for p.pos < len(p.line) && '0' <= p.line[p.pos] && p.line[p.pos] <= '9' {
		p.pos++
	}
	return p.pos > start
}

const (
	eachByte = 0x0101010101010101
	highBits = 0x8080808080808080
)

// str steps over a JSON string. simple is true when it holds no escape and no
// non-ASCII byte. Eight bytes at a time, since message text is most of a line.
func (p *projector) str() (simple, ok bool) {
	if !p.eat('"') {
		return false, false
	}
	line, i, simple := p.line, p.pos, true
	for {
		for len(line)-i >= 8 {
			w := binary.LittleEndian.Uint64(line[i:])
			quote, slash := w^(eachByte*'"'), w^(eachByte*'\\')
			// The high bit of each byte that is a quote, a backslash or
			// below 0x20. A borrow can mark a byte above a real match, never
			// one below it, so the lowest mark is exact.
			stop := ((quote - eachByte) &^ quote) | ((slash - eachByte) &^ slash) | ((w - eachByte*0x20) &^ w)
			stop &= highBits
			if stop == 0 {
				simple = simple && w&highBits == 0
				i += 8
				continue
			}
			n := bits.TrailingZeros64(stop) / 8
			simple = simple && w&highBits&(1<<(8*n)-1) == 0
			i += n
			break
		}
		if i >= len(line) {
			return false, false
		}
		switch c := line[i]; {
		case c == '"':
			p.pos = i + 1
			return simple, true
		case c == '\\':
			simple = false
			if i+1 >= len(line) {
				return false, false
			}
			switch line[i+1] {
			case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
				i += 2
			case 'u':
				if len(line)-i < 6 || !isHex(line[i+2]) || !isHex(line[i+3]) || !isHex(line[i+4]) || !isHex(line[i+5]) {
					return false, false
				}
				i += 6
			default:
				return false, false
			}
		case c < 0x20:
			return false, false
		default:
			simple = simple && c < 0x80
			i++
		}
	}
}

func isHex(c byte) bool {
	return '0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F'
}
