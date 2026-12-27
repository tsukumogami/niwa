package tomlread

import "strings"

// scan walks TOML content once, from start to end, and stops when it passes
// MaxDepth or maxNameBytes. It keeps its own stack, which MaxDepth bounds, in
// place of recursion.
//
// It follows the parser's own reading of the content, broken content included.
// It stops early only where the parser is sure to stop with an error, so it
// can miss nesting only in what the parser never reaches. Where the content is
// broken in some other way it may read on; the parser then gives its error, as
// long as no limit is passed.
//
// It was written against the state functions in lex.go of BurntSushi/toml
// v1.6.0. TestTheScanMissesNothingTheParserReaches compares it with the
// version go.mod names; run the long form after changing either.
type scan struct {
	in  string
	pos int

	header name    // the table the last header opened
	cur    name    // the full name of the key or table being read
	open   []frame // the arrays and inline tables open here, outermost first
	arrays int     // how many of open are arrays

	names   int  // the bytes of every full name so far
	deepest int  // the deepest level so far
	ended   bool // the whole content was read; the tests compare it with the parser
	over    bool // a limit was passed
	past    limit
}

// name is the size of a full name: its parts, and their bytes with one more
// for each part. The bytes are those in the content. The parser writes some of
// them longer: a quoted name made of \e escapes comes out three times
// as long, which is the most.
type name struct{ parts, bytes int }

// frame is an open array or inline table, and the name it is the value of.
type frame struct {
	array bool
	of    name
}

// run scans the content.
func (s *scan) run() {
	// The parser skips the same byte order marks.
	for _, bom := range []string{"\xff\xfe", "\xfe\xff", "\xef\xbb\xbf"} {
		if strings.HasPrefix(s.in, bom) {
			s.pos = len(bom)
			break
		}
	}
	for {
		s.skipBlank()
		if s.pos >= len(s.in) {
			s.ended = true
			return
		}
		if s.take('[') {
			double := s.take('[')
			s.cur = name{}
			if !s.readName(']') || double && !s.take(']') {
				return
			}
			s.header = s.cur
		} else {
			s.cur = s.header
			if !s.readName('=') || !s.readValue() {
				return
			}
		}
		if !s.atLineEnd() {
			return
		}
	}
}

// readValue reads one value, whose name is s.cur, with everything nested in
// it. It is false when the scan is over.
func (s *scan) readValue() bool {
	for {
		// A value starts here.
		s.skipSpace()
		wantValue := false // an array or table was just opened, or a comma read
		switch c := s.peek(); c {
		case '[', '{':
			s.pos++
			if !s.push(c == '[') {
				return false
			}
			wantValue = true
		case '"', '\'':
			if !s.skipString(true) {
				return false
			}
		default:
			s.skipScalar()
		}

		// Close what ends here, then go on to the next value, if there is one.
		for {
			if len(s.open) == 0 {
				return true
			}
			in := s.open[len(s.open)-1]
			s.skipBlank()
			if !wantValue && s.take(',') {
				wantValue = true
				s.skipBlank()
			}
			if in.array && s.take(']') || !in.array && s.take('}') {
				s.pop()
				wantValue = false
				continue
			}
			if !wantValue || s.pos >= len(s.in) {
				return false
			}
			s.cur = in.of
			if !in.array && !s.readName('=') {
				return false
			}
			break
		}
	}
}

// readName reads a table or key name, dots included, up to and past end, and
// adds its parts to s.cur. It is false when the scan is over.
func (s *scan) readName(end byte) bool {
	for {
		s.skipSpace()
		start := s.pos
		if c := s.peek(); c == '"' || c == '\'' {
			if !s.skipString(false) {
				return false
			}
		} else {
			for s.pos < len(s.in) && isBareKeyByte(s.in[s.pos]) {
				s.pos++
			}
		}
		s.cur.parts++
		s.cur.bytes += s.pos - start + 1
		if !s.count() {
			return false
		}
		s.skipSpace()
		if s.take('.') {
			continue
		}
		return s.take(end)
	}
}

// push opens an array or inline table that is the value of s.cur.
func (s *scan) push(array bool) bool {
	s.open = append(s.open, frame{array: array, of: s.cur})
	if array {
		s.arrays++
	}
	return s.count()
}

func (s *scan) pop() {
	last := len(s.open) - 1
	if s.open[last].array {
		s.arrays--
	}
	s.open = s.open[:last]
}

// count adds s.cur to the totals. It is false when that passes a limit.
func (s *scan) count() bool {
	s.names += s.cur.bytes
	s.deepest = max(s.deepest, s.cur.parts+s.arrays)
	switch {
	case s.deepest > MaxDepth:
		s.over, s.past = true, limitDepth
	case s.names > maxNameBytes:
		s.over, s.past = true, limitNames
	}
	return !s.over
}

// skipString skips a string of any of the four kinds. Only a value can be a
// multi-line one: in a name, the first two of three quotes are an empty
// string. It is false where the parser stops in the string.
func (s *scan) skipString(value bool) bool {
	quote := s.in[s.pos]
	escapes := quote == '"'
	if value && strings.HasPrefix(s.in[s.pos:], strings.Repeat(string(quote), 3)) {
		s.pos += 3
		for s.pos < len(s.in) {
			switch c := s.in[s.pos]; {
			case c == '\\' && escapes:
				s.pos += 2
			case c == quote:
				// The last three quotes of a run close the string.
				run := s.pos
				for s.peek() == quote {
					s.pos++
				}
				if s.pos-run >= 3 {
					return true
				}
			default:
				s.pos++
			}
		}
		return false
	}
	s.pos++
	for s.pos < len(s.in) {
		switch c := s.in[s.pos]; {
		case c == '\n':
			return false
		case c == '\\' && escapes:
			s.pos += 2
		case c == quote:
			s.pos++
			return true
		default:
			s.pos++
		}
	}
	return false
}

// skipScalar skips a number, a date or a boolean. The parser takes nothing but
// blanks and comments between one and the byte that ends the value.
func (s *scan) skipScalar() {
	for s.pos < len(s.in) && strings.IndexByte(",]}#\n", s.in[s.pos]) < 0 {
		s.pos++
	}
}

// atLineEnd reports whether nothing but a comment is left on the line.
func (s *scan) atLineEnd() bool {
	s.skipSpace()
	if s.pos >= len(s.in) {
		return true
	}
	c := s.in[s.pos]
	return c == '#' || c == '\n' || c == '\r'
}

// skipBlank skips spaces, line ends and comments.
func (s *scan) skipBlank() {
	for s.pos < len(s.in) {
		switch s.in[s.pos] {
		case ' ', '\t', '\r', '\n':
			s.pos++
		case '#':
			end := strings.IndexByte(s.in[s.pos:], '\n')
			if end < 0 {
				s.pos = len(s.in)
				return
			}
			s.pos += end
		default:
			return
		}
	}
}

// skipSpace skips spaces within a line.
func (s *scan) skipSpace() {
	for s.pos < len(s.in) && (s.in[s.pos] == ' ' || s.in[s.pos] == '\t') {
		s.pos++
	}
}

// peek is the next byte, or 0 at the end.
func (s *scan) peek() byte {
	if s.pos >= len(s.in) {
		return 0
	}
	return s.in[s.pos]
}

// take skips the next byte when it is c.
func (s *scan) take(c byte) bool {
	if s.pos >= len(s.in) || s.in[s.pos] != c {
		return false
	}
	s.pos++
	return true
}

func isBareKeyByte(c byte) bool {
	return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '-'
}
