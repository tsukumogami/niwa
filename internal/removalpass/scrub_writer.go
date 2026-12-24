package removalpass

import (
	"bytes"
	"fmt"
	"io"
	"math"
	"strings"
	"sync"

	"github.com/tsukumogami/niwa/internal/removal"
)

// MaxScrubLineBytes bounds how much of one line a ScrubLineWriter keeps once
// the line is scrubbed. The line is cut to its limit when it is printed
// anyway, so the rest of a longer line is dropped.
const MaxScrubLineBytes = 4096

// ScrubLineSlack is how far past MaxScrubLineBytes a ScrubLineWriter holds a
// line as written, so a token that crosses MaxScrubLineBytes is scrubbed
// whole before the line is cut there. Together they bound what one line
// costs in memory.
const ScrubLineSlack = MaxScrubLineBytes

// ScrubLineWriter passes what is written to it on to w a line at a time,
// each line through removal.ScrubEvidence and cut to max characters. It is
// for output niwa hands on rather than writes itself (the on-reap command's
// standard output, the warnings a teardown reports), which can carry
// whatever a unit holds. Flush prints a last line that has no newline.
//
// Like ScrubEvidence it scrubs before it cuts: cutting a line first could
// leave the front of a token that crosses the cut, too short for any pattern
// to know it.
type ScrubLineWriter struct {
	mu  sync.Mutex
	w   io.Writer
	max int
	// prefix is niwa's own text, printed before each line: a label naming
	// where the line came from. It is neither scrubbed nor counted in max,
	// so whoever sets it scrubs what it carries.
	prefix string
	buf    []byte
	// full is set once the line passed what the writer holds: buf is then
	// the line scrubbed and cut to MaxScrubLineBytes, and the rest of the
	// line is dropped until its newline.
	full bool
	// redact, when set, runs on a line's raw text before anything else
	// touches it. A removal command that receives workspace secrets gets one
	// that replaces each secret's value, so the value can't be printed even
	// in a shape removal.ScrubEvidence doesn't know.
	redact func(string) string
}

func NewScrubLineWriter(w io.Writer, max int) *ScrubLineWriter {
	return &ScrubLineWriter{w: w, max: max}
}

// Write takes p whole, printing each line it ends. It always reports p as
// written, so a command writing into it never sees a short write.
func (s *ScrubLineWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(p)
	var err error
	for len(p) > 0 {
		i := bytes.IndexByte(p, '\n')
		if i < 0 {
			s.hold(p)
			break
		}
		s.hold(p[:i])
		if e := s.emit(); e != nil && err == nil {
			err = e
		}
		p = p[i+1:]
	}
	return n, err
}

// Flush prints the line held so far, if any.
func (s *ScrubLineWriter) Flush() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.buf) == 0 && !s.full {
		return nil
	}
	return s.emit()
}

// hold keeps p as part of the current line, as written, up to
// MaxScrubLineBytes plus ScrubLineSlack. When the line goes past that, the
// held text is scrubbed and then cut (see settle), and the rest of the line
// is dropped.
func (s *ScrubLineWriter) hold(p []byte) {
	if s.full {
		return
	}
	room := MaxScrubLineBytes + ScrubLineSlack - len(s.buf)
	if len(p) <= room {
		s.buf = append(s.buf, p...)
		return
	}
	s.buf = append(s.buf, p[:room]...)
	s.settle()
}

// settle scrubs the held text of a line that goes on past what the writer
// holds, then cuts the scrubbed result to MaxScrubLineBytes.
//
// The held text ends where the writer stopped taking the line, which can be
// inside a word, and the text before it can collapse to almost nothing
// (white space, escapes) once it is scrubbed. The word cut there can be the
// front of a secret no pattern knows yet: a token too short for its shape,
// or a URL's userinfo with no @ after it. So the scrubbed text is cut back
// to its last space and the word after it is dropped whole; with no space,
// all of the held text goes. Only a word of MaxScrubLineBytes or more made
// of token characters alone is kept, since every pattern knows a token by
// then and the cut leaves only the word's start.
func (s *ScrubLineWriter) settle() {
	clean := removal.ScrubEvidence(s.redacted(string(s.buf)), math.MaxInt)
	start := strings.LastIndexByte(clean, ' ') + 1
	if word := clean[start:]; len(word) < MaxScrubLineBytes || tokenRunStart(word) > 0 {
		clean = strings.TrimSuffix(clean[:start], " ")
	}
	s.buf = append(s.buf[:0], removal.CutText(clean, MaxScrubLineBytes)...)
	s.full = true
}

// tokenRunStart is where the run of token characters that s ends with
// starts: the letters, digits and +=_- that base64 and the token shapes
// removal.ScrubEvidence knows are written in.
func tokenRunStart(s string) int {
	i := len(s)
	for i > 0 && tokenRunByte(s[i-1]) {
		i--
	}
	return i
}

// tokenRunByte reports whether c is a letter, a digit or one of +=_-.
func tokenRunByte(c byte) bool {
	switch {
	case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9':
		return true
	}
	return c == '+' || c == '=' || c == '_' || c == '-'
}

// emit prints the current line, scrubbed, and starts the next.
func (s *ScrubLineWriter) emit() error {
	line := s.redacted(string(s.buf))
	s.buf = s.buf[:0]
	s.full = false
	_, err := fmt.Fprintf(s.w, "%s%s\n", s.prefix, removal.ScrubEvidence(line, s.max))
	return err
}

// redacted is text through s.redact, or text as it is when s has none.
func (s *ScrubLineWriter) redacted(text string) string {
	if s.redact == nil {
		return text
	}
	return s.redact(text)
}
