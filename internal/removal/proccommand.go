package removal

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"path/filepath"
	"strings"
	"unicode"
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

// readProcCommand reads the executable path and the first two words of the
// command line of the process pid. A variable so a test can give it a process
// that isn't there.
var readProcCommand = readProcCommandOS

// parseProcArgs2Command reads the executable path and the first two words of
// the command line out of a KERN_PROCARGS2 buffer: argc, the path, the zero
// bytes after it, the argc arguments and then the environment. The kernel pads
// the path and its zero byte to a multiple of procArgsAlign, so zero bytes
// beyond that are an empty first word. What follows one can't be told apart
// from the environment once more words are empty, so no other word is read.
func parseProcArgs2Command(buf []byte) (exe string, argv []string, err error) {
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
	for len(argv) < min(argc, 2) {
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
func parseCmdline(data []byte) []string {
	if len(data) == 0 {
		return nil
	}
	var words []string
	for len(words) < 2 {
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
// control characters and cut to maxCommandWord characters. Of the argument
// nothing after its first space, colon or = is shown, nor what follows a
// single dash and one letter (-pVALUE), since either can be a value no
// scrubbing recognises. Characters that don't show are dropped first, so none
// can hide the dash. An argument with none of those marks is shown as it is
// (a file name, a subcommand), a bare secret among them. No argument is shown
// after an empty program word.
func commandLabel(exe string, argv []string) string {
	program := exe
	if program == "" && len(argv) > 0 {
		program = strings.TrimPrefix(argv[0], "-")
	}
	if program == "" {
		return ""
	}
	label := ScrubEvidence(filepath.Base(program), maxCommandWord)
	if len(argv) < 2 || argv[0] == "" {
		return label
	}
	// Scrubbed whole and only once: a cut could split a credential so that no
	// pattern sees it, and a second scrub would mask the name before the =.
	arg := ScrubEvidence(dropInvisible(argv[1]), math.MaxInt)
	if r := []rune(arg); len(r) > 2 && r[0] == '-' && r[1] != '-' {
		arg = string(r[:2]) + "..."
	} else if i := strings.IndexAny(arg, " :="); i >= 0 {
		arg = arg[:i+1] + "..."
	}
	if r := []rune(arg); len(r) > maxCommandWord {
		arg = string(r[:maxCommandWord-len("...")]) + "..."
	}
	return strings.TrimSpace(label + " " + arg)
}

// dropInvisible removes from s what a terminal shows nothing for: bytes that
// aren't UTF-8, format characters (zero-width and bidirectional ones among
// them), variation selectors and the blank fillers Unicode marks as ignorable.
// Control characters and white space are ScrubEvidence's to turn into spaces.
func dropInvisible(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.In(r, unicode.Cf, unicode.Variation_Selector, unicode.Other_Default_Ignorable_Code_Point) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, ""))
}
