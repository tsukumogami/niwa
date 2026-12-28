package childoutput

import (
	"regexp"
	"strings"
)

// csiPattern matches ANSI/VT100 CSI escape sequences: ESC [, parameter bytes
// (0x30-0x3F, which covers the private-use markers ? > < = as well as digits
// and ;), intermediate bytes (0x20-0x2F), and a final byte (0x40-0x7E).
var csiPattern = regexp.MustCompile(`\x1b\[[\x30-\x3f]*[\x20-\x2f]*[\x40-\x7e]`)

// stringEscapePattern matches the escape sequences that carry a string
// argument -- OSC, DCS, SOS, PM and APC -- each introduced by ESC plus one of
// ] P X ^ _ and terminated by BEL or ST (ESC \). An unterminated sequence runs
// to the end of the line, which is the safe reading: a terminal would swallow
// the rest of the line too.
var stringEscapePattern = regexp.MustCompile(`\x1b[\]P^_X][^\x07\x1b]*(?:\x07|\x1b\\)?`)

// escPattern matches whatever escape sequences remain after the two patterns
// above: two-character forms such as ESC c (RIS, a full terminal reset), an
// ESC carrying only intermediates, and a lone trailing ESC.
var escPattern = regexp.MustCompile(`\x1b[\x20-\x2f]*[\x30-\x7e]?`)

// controlPattern matches the C0 control bytes and DEL. Tab is deliberately
// excluded -- it is ordinary layout in subprocess output. ESC is in this range
// too, which is why control stripping runs last, after the escape patterns
// have had their chance to consume whole sequences.
var controlPattern = regexp.MustCompile("[\x00-\x08\x0a-\x1f\x7f]")

// stripped is what StripEscapes takes out, in the order it does.
var stripped = []*regexp.Regexp{csiPattern, stringEscapePattern, escPattern, controlPattern}

// StripEscapes removes escape sequences and control bytes from s, leaving text
// that renders as itself.
//
// This is a security control, not a cosmetic one. Its callers print or keep
// repo-controlled bytes: an embedded carriage return overwrites the line
// already drawn, so a script could erase the `[<repo>/<script>]` prefix that
// distinguishes its output from niwa's own and forge a line such as
// `setup incomplete for 0 repos`. And an escape sequence interleaved inside a
// secret defeats the redactor's substring match while the terminal still
// renders the secret contiguously.
//
// Newlines need no special handling here: the callers go line by line, so
// the splitter has already consumed them by the time this runs. They are
// stripped anyway, along with the rest of C0, since a line that reaches here
// carrying one is not a line the splitter produced.
func StripEscapes(s string) string {
	for _, pattern := range stripped {
		s = pattern.ReplaceAllString(s, "")
	}
	return s
}

// isControl reports whether c starts something that cleanLines takes out.
func isControl(c rune) bool { return c < ' ' && c != '\t' && c != '\n' || c == 0x7f }

// cleanLines is StripEscapes over each line of s. For each byte it keeps, it
// also returns that byte's place in s, or nil when it keeps them all.
func cleanLines(s string) (string, []int) {
	if !strings.ContainsFunc(s, isControl) {
		return s, nil
	}
	text, at := make([]byte, 0, len(s)), make([]int, 0, len(s))
	start := 0
	for line := range strings.SplitAfterSeq(s, "\n") {
		if !strings.ContainsFunc(line, isControl) {
			text = append(text, line...)
			for i := range len(line) {
				at = append(at, start+i)
			}
			start += len(line)
			continue
		}
		body, ended := strings.CutSuffix(line, "\n")
		kept, places := []byte(body), make([]int, len(body))
		for i := range places {
			places[i] = start + i
		}
		for _, pattern := range stripped {
			// What stays moves forward once, over what is taken out.
			n, from := 0, 0
			for _, t := range append(pattern.FindAllIndex(kept, -1), []int{len(kept), len(kept)}) {
				copy(places[n:], places[from:t[0]])
				n += copy(kept[n:], kept[from:t[0]])
				from = t[1]
			}
			kept, places = kept[:n], places[:n]
		}
		if ended {
			kept, places = append(kept, '\n'), append(places, start+len(body))
		}
		text, at = append(text, kept...), append(at, places...)
		start += len(line)
	}
	return string(text), at
}
