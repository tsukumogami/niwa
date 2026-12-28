package secret

import (
	"regexp"
	"slices"
	"sort"
	"strings"
)

// Matcher finds the fragments that a Redactor held when Matcher was called.
//
// They are looked for in a text as it is, in the text as clean leaves it, and
// in that without its line breaks. The cleaned text has a fragment that an
// escape sequence split, and the joined lines have one that a line break did,
// each with the fragment changed the same way. The text as it is has one whose
// first bytes clean takes for the end of a sequence. A fragment that is both
// split and partly taken gets past, as one a command changed in any other way
// does.
//
// All are found before any is replaced, and those that overlap are replaced as
// one, so no part shows of a fragment that holds another.
type Matcher struct {
	clean                Cleaner
	raw, cleaned, joined []pattern
}

// Cleaner returns the text it keeps of the one it's given and, for each byte of
// it, that byte's place there. The places are nil when it keeps every byte.
type Cleaner func(string) (string, []int)

// Matcher returns a Matcher for the fragments registered so far.
func (r *Redactor) Matcher(clean Cleaner) *Matcher {
	m := &Matcher{clean: clean}
	var raw, cleanedForms, joinedForms []string
	for _, f := range r.registered() {
		raw = append(raw, f.text)
		cleaned, _ := clean(f.text)
		if len(cleaned) >= f.min {
			cleanedForms = append(cleanedForms, cleaned)
		}
		// The end of one line and the start of the next can make a shorter text
		// by chance.
		if joined := strings.ReplaceAll(cleaned, "\n", ""); len(joined) >= max(f.min, minFragmentLen) {
			joinedForms = append(joinedForms, joined)
		}
	}
	m.raw, m.cleaned, m.joined = patterns(raw), patterns(cleanedForms), patterns(joinedForms)
	return m
}

// Replace returns s byte for byte, with "***" for each fragment in it. A line
// break at either end of a fragment stays.
func (m *Matcher) Replace(s string) string {
	if len(m.raw) == 0 {
		return s
	}
	out, _ := replace(s, len(s), m.spans(s, m.read(s)), 0)
	return out
}

// replace returns s[:n] with a placeholder for each of spans, which are in
// order. The first covered bytes of s belong to a placeholder that was written
// before. The second result is how many bytes from n on belong to one that is
// written.
func replace(s string, n int, spans [][2]int, covered int) (string, int) {
	var out strings.Builder
	from := min(covered, n)
	covered -= from
	for _, span := range spans {
		if span[0] >= n {
			break
		}
		found := s[span[0]:span[1]]
		start := span[1] - len(strings.TrimLeft(found, "\r\n"))
		end := span[0] + len(strings.TrimRight(found, "\r\n"))
		if start >= end || start >= n || end <= from {
			continue
		}
		if start >= from {
			out.WriteString(s[from:start])
			out.WriteString(redactedPlaceholder)
		}
		from = min(end, n)
		covered = max(covered, end-n)
	}
	out.WriteString(s[from:n])
	return out.String(), max(covered, 0)
}

// Stream is Replace for a text that comes in pieces. It holds back only an end
// that could be the start of a fragment. Once Lines or Rest has passed on such
// an end, the fragment isn't found. The zero Stream isn't usable.
type Stream struct {
	find *Matcher
	held string
	// covered is how many bytes of held belong to a placeholder that was
	// passed on already.
	covered int
}

// Stream returns a Stream for m's fragments.
func (m *Matcher) Stream() *Stream { return &Stream{find: m} }

// heldLine is how much of a fragment has to stand at the end of a finished line
// for the line to be held back until the next one shows whether the rest
// follows.
const heldLine = 8

// maxHeld is how much a Stream holds back beyond the length of the longest
// fragment, for the escape sequences and line breaks that can stand in one.
const maxHeld = 4 << 10

// Add takes the next piece and returns what can be passed on.
func (s *Stream) Add(piece string) string {
	s.held += piece
	if len(s.find.raw) == 0 {
		return s.pass(len(s.held), nil)
	}
	read := s.find.read(s.held)
	return s.pass(s.find.settled(s.held, read), s.find.spans(s.held, read))
}

// HoldsLine reports whether a finished line is held back.
func (s *Stream) HoldsLine() bool { return strings.Contains(s.held, "\n") }

// Lines returns the finished lines held back, though the end of the last can be
// the start of a fragment.
func (s *Stream) Lines() string { return s.end(strings.LastIndex(s.held, "\n") + 1) }

// Rest returns all that is held back.
func (s *Stream) Rest() string { return s.end(len(s.held)) }

func (s *Stream) end(n int) string {
	return s.pass(n, s.find.spans(s.held, s.find.read(s.held)))
}

func (s *Stream) pass(n int, spans [][2]int) string {
	out, covered := replace(s.held, n, spans, s.covered)
	s.held, s.covered = s.held[n:], covered
	return out
}

// reading is a text in the forms fragments are looked for in.
type reading struct {
	text      string
	at        []int
	joined    string
	positions places
}

func (m *Matcher) read(s string) reading {
	var r reading
	r.text, r.at = m.clean(s)
	r.joined, r.positions = join(r.text, r.at)
	return r
}

// unfinishedEscape matches an escape sequence that the end of a text cuts off.
var unfinishedEscape = regexp.MustCompile(`\x1b(?:\[[0-?]*[ -/]*|[\]P^_X][^\x07\x1b\n]*\x1b?|[ -/]*)$`)

// settled returns how much of s can be replaced and passed on before what
// follows s is known: all of it but an end that could be the start of a
// fragment. An end that a line break follows counts from heldLine bytes on.
func (m *Matcher) settled(s string, r reading) int {
	settled, longest := len(s), 0
	for i := range m.raw {
		longest = max(longest, len(m.raw[i].text))
		for _, n := range m.raw[i].starts(s) {
			end := s[len(s)-n:]
			if line := strings.IndexByte(end, '\n'); line < 0 || line >= heldLine {
				settled = min(settled, len(s)-n)
				break
			}
		}
	}
	hold := func(joined string, positions places, end int) {
		for i := range m.joined {
			for _, n := range m.joined[i].starts(joined) {
				start := positions.of(len(joined) - n)
				if line := strings.IndexByte(s[start:end], '\n'); line < 0 || n >= heldLine && positions.of(len(joined)-n+heldLine-1) < start+line {
					settled = min(settled, start)
					break
				}
			}
		}
	}
	hold(r.joined, r.positions, len(s))
	if esc := strings.LastIndexByte(s, 0x1b); esc >= 0 {
		// The sequence can start one ESC earlier, when the last is part of the
		// two bytes that would end it.
		from := max(0, strings.LastIndexByte(s[:esc], 0x1b))
		if cut := unfinishedEscape.FindStringIndex(s[from:]); cut != nil {
			before := m.read(s[:from+cut[0]])
			hold(before.joined, before.positions, from+cut[0])
		}
	}
	return max(settled, len(s)-longest-maxHeld)
}

// spans is where fragments are in s, in order and without overlaps.
func (m *Matcher) spans(s string, r reading) [][2]int {
	var found [][2]int
	look := func(text string, frags []pattern, place func(int) int) {
		for i := range frags {
			for _, hit := range frags[i].in(text) {
				if place != nil {
					hit = [2]int{place(hit[0]), place(hit[1]-1) + 1}
				}
				found = append(found, hit)
			}
		}
	}
	look(s, m.raw, nil)
	if r.at == nil {
		look(r.text, unlike(m.cleaned, m.raw), nil)
	} else {
		look(r.text, m.cleaned, func(i int) int { return r.at[i] })
	}
	joined := m.joined
	if len(r.joined) == len(r.text) {
		joined = unlike(joined, m.cleaned)
	}
	look(r.joined, joined, r.positions.of)
	return union(found)
}

// union is spans in order, with those that overlap made one.
func union(found [][2]int) [][2]int {
	slices.SortFunc(found, func(a, b [2]int) int { return a[0] - b[0] })
	var spans [][2]int
	for _, f := range found {
		if n := len(spans); n > 0 && f[0] < spans[n-1][1] {
			spans[n-1][1] = max(spans[n-1][1], f[1])
			continue
		}
		spans = append(spans, f)
	}
	return spans
}

// places says where the bytes of a text without line breaks were.
type places struct {
	at []int // the places of the text with its line breaks, or nil
	// breaks is, for each line break, how many bytes came before it that
	// weren't one.
	breaks []int
}

func (p places) of(i int) int {
	i += sort.SearchInts(p.breaks, i+1)
	if p.at != nil {
		return p.at[i]
	}
	return i
}

// join returns text without its line breaks, and the places of what is left.
func join(text string, at []int) (string, places) {
	p := places{at: at}
	for from := 0; ; {
		i := strings.IndexByte(text[from:], '\n')
		if i < 0 {
			break
		}
		p.breaks = append(p.breaks, from+i-len(p.breaks))
		from += i + 1
	}
	if len(p.breaks) == 0 {
		return text, p
	}
	return strings.ReplaceAll(text, "\n", ""), p
}

// pattern is a text to find. back[n] is the length of the longest text that
// both starts and ends its first n bytes, and is shorter than them.
type pattern struct {
	text string
	back []int
}

func patterns(texts []string) []pattern {
	var out []pattern
	for _, text := range texts {
		if text == "" || slices.ContainsFunc(out, func(p pattern) bool { return p.text == text }) {
			continue
		}
		p := pattern{text, make([]int, len(text)+1)}
		for i, n := 1, 0; i < len(text); i++ {
			n = p.next(n, text[i])
			p.back[i+1] = n
		}
		out = append(out, p)
	}
	return out
}

// unlike is those of ps that aren't in others.
func unlike(ps, others []pattern) []pattern {
	var out []pattern
	for _, p := range ps {
		if !slices.ContainsFunc(others, func(o pattern) bool { return o.text == p.text }) {
			out = append(out, p)
		}
	}
	return out
}

// next is how much of the pattern stands at the end of a text once c follows
// one that ended with n bytes of it.
func (p *pattern) next(n int, c byte) int {
	for n == len(p.text) || n > 0 && p.text[n] != c {
		n = p.back[n]
	}
	if p.text[n] == c {
		n++
	}
	return n
}

// in is where the pattern is in s. Overlapping ones are one span. It reads each
// byte of s a bounded number of times.
func (p *pattern) in(s string) [][2]int {
	var spans [][2]int
	for from := 0; ; {
		i := strings.Index(s[from:], p.text)
		if i < 0 {
			return spans
		}
		span := [2]int{from + i, from + i + len(p.text)}
		from = span[1]
		// Another can start inside this one: go on byte by byte until none has.
		for n := p.back[len(p.text)]; n > 0 && from < len(s); {
			n = p.next(n, s[from])
			from++
			if n == len(p.text) {
				if from-n >= span[1] {
					spans = append(spans, span)
					span[0] = from - n
				}
				span[1] = from
				n = p.back[n]
			}
		}
		spans = append(spans, span)
	}
}

// starts is the lengths, longest first, of the ends of s that start the pattern
// without being the whole of it.
func (p *pattern) starts(s string) []int {
	s = s[max(0, len(s)-len(p.text)+1):]
	n := 0
	for i := 0; i < len(s); i++ {
		if n == 0 {
			// Go straight to the next byte that can start the pattern.
			j := strings.IndexByte(s[i:], p.text[0])
			if j < 0 {
				return nil
			}
			i += j
		}
		n = p.next(n, s[i])
	}
	var lengths []int
	for ; n > 0; n = p.back[n] {
		lengths = append(lengths, n)
	}
	return lengths
}
