package removal

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

// maxCommandWord bounds each word of a label, in characters.
const maxCommandWord = 60

// procArgsAlign is what macOS pads the program path of a KERN_PROCARGS2
// buffer to: the size of a pointer.
const procArgsAlign = 8

// ProcessCommand names the program the process pid runs and its first
// argument, for a refusal that tells a person which process to end. A command
// line can hold a secret, so no later argument and nothing of the environment
// is ever in the label, and the two words it has are scrubbed and cut
// (commandLabel). It is empty for a process that can't be read: one that
// exited, or another user's.
func ProcessCommand(pid int) string {
	exe, argv, err := readProcCommand(pid)
	if err != nil {
		return ""
	}
	return commandLabel(exe, argv)
}

// AttachedTo reports whether the process pid is `claude attach <short>`, a
// terminal that shows the background session whose job has the short id short.
// A process that can't be read isn't one, and neither is one with another word
// before the id. The words are compared and never shown.
func AttachedTo(pid int, short string) bool {
	exe, argv, err := readProcWords(pid, 3)
	if err != nil || short == "" || len(argv) < 3 || argv[1] != "attach" || argv[2] != short {
		return false
	}
	// The program file is named for its version where Claude Code installed it,
	// so the word it was started as counts too.
	return filepath.Base(argv[0]) == "claude" || filepath.Base(exe) == "claude"
}

// readProcCommand reads the executable path and the first two words of the
// command line of the process pid. A variable so a test can give it a process
// that isn't there.
var readProcCommand = func(pid int) (exe string, argv []string, err error) { return readProcWords(pid, 2) }

// readProcWords is readProcCommand for the first n words.
var readProcWords = readProcWordsOS

// parseProcArgs2Command reads the executable path and the first two words of
// the command line out of a KERN_PROCARGS2 buffer: argc, the path, the zero
// bytes after it, the argc arguments and then the environment. The kernel pads
// the path and its zero byte to a multiple of procArgsAlign, so zero bytes
// beyond that are an empty first word. What follows one can't be told apart
// from the environment once more words are empty, so no other word is read.
func parseProcArgs2Command(buf []byte) (exe string, argv []string, err error) {
	return parseProcArgs2Words(buf, 2)
}

// parseProcArgs2Words is parseProcArgs2Command for the first n words.
func parseProcArgs2Words(buf []byte, n int) (exe string, argv []string, err error) {
	if len(buf) < 4 {
		return "", nil, errors.New("the process arguments are cut short")
	}
	argc := int(int32(binary.NativeEndian.Uint32(buf)))
	path, rest, ok := bytes.Cut(buf[4:], []byte{0})
	if !ok {
		return "", nil, errors.New("the process arguments hold no program path")
	}
	words := bytes.TrimLeft(rest, "\x00")
	start := len(path) + 1 + len(rest) - len(words)
	if padded := (len(path)/procArgsAlign + 1) * procArgsAlign; start > padded {
		return string(path), []string{""}, nil
	}
	rest = words
	for len(argv) < min(argc, n) {
		word, after, ok := bytes.Cut(rest, []byte{0})
		if !ok {
			return "", nil, errors.New("the process arguments are cut short")
		}
		argv = append(argv, string(word))
		rest = after
	}
	return string(path), argv, nil
}

// parseCmdline reads the first two words out of a /proc/<pid>/cmdline file.
func parseCmdline(data []byte) []string { return parseCmdlineWords(data, 2) }

// parseCmdlineWords is parseCmdline for the first n words.
func parseCmdlineWords(data []byte, n int) []string {
	if len(data) == 0 {
		return nil
	}
	var words []string
	for len(words) < n {
		word, rest, more := bytes.Cut(data, []byte{0})
		words = append(words, string(word))
		if !more || len(rest) == 0 {
			break
		}
		data = rest
	}
	return words
}

// commandLabel is the label ProcessCommand gives: the base name of the
// program file, or of the word the process was started as when the file isn't
// known, and the first argument. Each is scrubbed of credentials, escapes and
// control characters and cut to maxCommandWord characters. Of the argument,
// and of the word the process was started as, nothing after the first value
// mark (valueMarks: a space, colon, =, comma or semicolon, or one of their
// full-width or small forms) is shown, since what follows can be a value no
// scrubbing recognises, and a process can set that word to a title holding
// anything. Nor is what follows a single dash and one letter (-pVALUE) of the
// argument, any Unicode dash counting as the dash. Characters that don't show
// and unassigned code points are dropped first, and leading combining marks
// both before and after the scrub, so none can hide the dash. An argument with none of those
// marks is shown as it is (a file name, a subcommand), a bare secret among
// them. No argument is shown after an empty program word. The program file's
// own name is shown whole, since it names a file on disk, not a value.
func commandLabel(exe string, argv []string) string {
	var label string
	switch {
	case exe != "":
		label = ScrubEvidence(filepath.Base(exe), maxCommandWord)
	case len(argv) > 0:
		label = programWord(argv[0])
	}
	if label == "" {
		return ""
	}
	if len(argv) < 2 || argv[0] == "" {
		return label
	}
	// Scrubbed whole and only once: a cut could split a credential so that no
	// pattern sees it, and a second scrub would mask the name before the =.
	arg := trimLeadingMarks(ScrubEvidence(dropInvisible(argv[1]), math.MaxInt))
	if r := []rune(arg); len(r) > 2 && isDash(r[0]) && !isDash(r[1]) {
		arg = string(r[:2]) + "..."
	} else {
		arg = cutAtValue(arg)
	}
	return strings.TrimSpace(label + " " + capWord(arg))
}

// programWord is the label's program word when the program file isn't known:
// the word the process was started as, less a login shell's leading dash,
// ended at its first value mark, and then its base name. The
// cut comes before the base name, so a path inside a title can't choose it.
func programWord(word string) string {
	word = trimLeadingMarks(ScrubEvidence(dropInvisible(word), math.MaxInt))
	// A mark after the login shell's dash has no letter to sit on either.
	word = trimLeadingMarks(strings.TrimPrefix(word, "-"))
	cut := ""
	if i, n := valueMarkAt(word); i >= 0 {
		word, cut = word[:i], word[i:i+n]+"..."
	}
	if word == "" {
		return ""
	}
	return capWord(filepath.Base(word) + cut)
}

// valueMarks are the characters after which a word may hold a value: the
// space, colon, =, comma and semicolon, their full-width forms and their
// small forms.
const valueMarks = " :=,;\uff1a\uff1d\uff0c\uff1b\ufe55\ufe66\ufe50\ufe54"

// valueMarkAt returns the byte offset and length of s's first value mark, or
// -1 when it has none.
func valueMarkAt(s string) (int, int) {
	i := strings.IndexAny(s, valueMarks)
	if i < 0 {
		return -1, 0
	}
	_, n := utf8.DecodeRuneInString(s[i:])
	return i, n
}

// cutAtValue ends s after its first value mark, with "..." for what is cut.
func cutAtValue(s string) string {
	if i, n := valueMarkAt(s); i >= 0 {
		return s[:i+n] + "..."
	}
	return s
}

// capWord cuts s to maxCommandWord characters.
func capWord(s string) string {
	if r := []rune(s); len(r) > maxCommandWord {
		return string(r[:maxCommandWord-len("...")]) + "..."
	}
	return s
}

// isDash reports whether r can stand for an option's dash: the hyphen-minus,
// any dash punctuation (the non-breaking hyphen, the en and em dashes, the
// full-width hyphen-minus among them) and the minus signs.
func isDash(r rune) bool {
	return r == '-' || unicode.Is(unicode.Pd, r) || r == '\u2212' || r == '\u207b' || r == '\u208b' || r == '\ufe63' || r == '\uff0d'
}

// dropInvisible removes from s what a terminal shows nothing for, or nothing
// known: bytes that aren't UTF-8, code points no Unicode category holds
// (unassigned ones), format characters (zero-width and bidirectional ones
// among them), private-use characters (which have a form only in a font that
// gives them one), variation selectors, the blank fillers Unicode marks as
// ignorable, and two characters Unicode doesn't mark but which most fonts
// draw as nothing: the braille blank (U+2800) and the musical null notehead
// (U+1D159). It also drops the combining marks at the start of s
// (trimLeadingMarks). Control characters and white space are ScrubEvidence's
// to turn into spaces.
func dropInvisible(s string) string {
	s = strings.Map(func(r rune) rune {
		if r == '\u2800' || r == '\U0001d159' || !assigned(r) || unicode.In(r, unicode.Cf, unicode.Co, unicode.Variation_Selector, unicode.Other_Default_Ignorable_Code_Point) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, ""))
	return trimLeadingMarks(s)
}

// assigned reports whether some Unicode category other than Cn (unassigned)
// holds r. The Other categories are named one by one, since unicode.C
// includes Cn.
func assigned(r rune) bool {
	return unicode.In(r, unicode.L, unicode.M, unicode.N, unicode.P, unicode.S, unicode.Z, unicode.Cc, unicode.Cf, unicode.Co, unicode.Cs)
}

// trimLeadingMarks drops the combining marks (nonspacing and enclosing) and
// white space at the start of s. A mark there has no letter to sit on and can
// hide an option's dash; one later in s stays with its letter. It runs after
// ScrubEvidence as well as before, since the scrub's trim of a leading space,
// control character or escape can leave a mark at the start again, and it
// takes marks and spaces in turn for the same reason.
func trimLeadingMarks(s string) string {
	return strings.TrimLeftFunc(s, func(r rune) bool { return unicode.In(r, unicode.Mn, unicode.Me) || unicode.IsSpace(r) })
}
