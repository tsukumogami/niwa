package removal

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"path/filepath"
	"strings"
)

// maxCommandWord bounds each word of a label, in characters.
const maxCommandWord = 60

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
// bytes after it, the argc arguments and then the environment. An empty first
// word looks like one more of those zero bytes, so for such a process the
// words are read one too far on; commandLabel's cut at = keeps the value of a
// variable read that way out of the label.
func parseProcArgs2Command(buf []byte) (exe string, argv []string, err error) {
	if len(buf) < 4 {
		return "", nil, errors.New("the process arguments are cut short")
	}
	argc := int(int32(binary.NativeEndian.Uint32(buf)))
	path, rest, ok := bytes.Cut(buf[4:], []byte{0})
	if !ok {
		return "", nil, errors.New("the process arguments hold no program path")
	}
	rest = bytes.TrimLeft(rest, "\x00")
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
// nothing after an = is shown, nor what follows a single dash and one letter
// (-pVALUE), since either can be a value no scrubbing recognises.
func commandLabel(exe string, argv []string) string {
	program := exe
	if program == "" && len(argv) > 0 {
		program = strings.TrimPrefix(argv[0], "-")
	}
	if program == "" {
		return ""
	}
	label := ScrubEvidence(filepath.Base(program), maxCommandWord)
	if len(argv) < 2 {
		return label
	}
	// Scrubbed whole and only once: a cut could split a credential so that no
	// pattern sees it, and a second scrub would mask the name before the =.
	arg := ScrubEvidence(argv[1], math.MaxInt)
	switch name, _, isPair := strings.Cut(arg, "="); {
	case isPair:
		arg = name + "=..."
	case len(arg) > 2 && arg[0] == '-' && arg[1] != '-':
		arg = string([]rune(arg)[:2]) + "..."
	}
	if r := []rune(arg); len(r) > maxCommandWord {
		arg = string(r[:maxCommandWord-len("...")]) + "..."
	}
	return strings.TrimSpace(label + " " + arg)
}
