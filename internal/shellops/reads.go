package shellops

import (
	"path"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// ReadRedirect is the program name of a Result.Reads entry that stands for an
// input redirect: < f is the command {ReadRedirect, "f"}.
const ReadRedirect = "<"

// readers are the programs that print what a file they're given holds, whole
// or in part. One that only says something about it (ls, wc, stat, shasum)
// isn't here. The value says which words are files.
var readers = map[string]readerWords{
	"cat": {}, "gcat": {}, "tac": {}, "gtac": {}, "bat": {}, "batcat": {}, "nl": {}, "gnl": {},
	"head": {}, "ghead": {}, "tail": {}, "gtail": {}, "less": {}, "more": {}, "most": {},
	"cut": {}, "gcut": {}, "paste": {}, "column": {}, "fold": {}, "fmt": {}, "pr": {}, "rev": {},
	"sort": {}, "gsort": {}, "uniq": {}, "guniq": {}, "shuf": {}, "expand": {}, "unexpand": {}, "iconv": {},
	"od": {}, "xxd": {}, "hexdump": {}, "hd": {}, "strings": {}, "base64": {}, "base32": {},
	"diff": {}, "gdiff": {}, "sdiff": {}, "colordiff": {}, "cmp": {}, "comm": {}, "join": {},
	"dd": {}, "gron": {}, "plutil": {},
	"jq": {}, "gojq": {}, "jaq": {}, "yq": {},
	"grep": grepWords, "ggrep": grepWords, "egrep": grepWords, "fgrep": grepWords,
	"rg": rgWords, "ag": rgWords, "ack": rgWords,
	"sed": sedWords, "gsed": sedWords,
	"awk": awkWords, "gawk": awkWords, "mawk": awkWords, "nawk": awkWords,
	ReadRedirect: {},
}

// readerWords says how a reader takes its words. The zero value is a program
// whose every word may name a file.
type readerWords struct {
	// program is set for a reader whose first operand is a pattern or a
	// program, not a file, unless one of the options in given gave it.
	program bool
	// given and value are the options that take a value, by their short
	// letters and long names: given's is the pattern or the program.
	given, value         string
	givenLong, valueLong map[string]bool
}

var (
	grepWords = readerWords{program: true, given: "ef", givenLong: opts("--regexp", "--file"),
		value: "ABCDdm", valueLong: opts("--after-context", "--before-context", "--context", "--max-count",
			"--include", "--exclude", "--exclude-dir", "--exclude-from", "--label", "--binary-files")}
	rgWords = readerWords{program: true, given: "ef", givenLong: opts("--regexp", "--file"),
		value: "ABCEMTdgjmrt", valueLong: opts("--after-context", "--before-context", "--context", "--max-count",
			"--glob", "--iglob", "--type", "--type-not", "--replace", "--max-depth", "--max-columns",
			"--threads", "--encoding", "--sort", "--sortr", "--ignore-file")}
	sedWords = readerWords{program: true, given: "ef", givenLong: opts("--expression", "--file"),
		value: "l", valueLong: opts("--line-length")}
	awkWords = readerWords{program: true, given: "ef", givenLong: opts("--source", "--file"),
		value: "Fv", valueLong: opts("--field-separator", "--assign")}
)

// ReadWord is a word of a command that names a file the command prints.
type ReadWord struct {
	// Path is the file, or with Glob the pattern the shell expands.
	Path string
	Glob bool
}

// ReadWords returns the words of cmd that name a file it prints, for a
// program in readers, and nil for any other. A word known only at run time
// names nothing here.
func ReadWords(cmd Command) []ReadWord {
	if len(cmd.Argv) == 0 {
		return nil
	}
	base := foldName(path.Base(cmd.Argv[0]))
	r, ok := readers[base]
	if !ok {
		return nil
	}
	var out []ReadWord
	add := func(i int) {
		switch w := cmd.Argv[i]; {
		case w != NonLiteral && base == "dd":
			if f, ok := strings.CutPrefix(w, "if="); ok {
				out = append(out, ReadWord{Path: f})
			}
		case w != NonLiteral:
			out = append(out, ReadWord{Path: w})
		case i < len(cmd.Patterns) && cmd.Patterns[i] != "":
			out = append(out, ReadWord{Path: cmd.Patterns[i], Glob: true})
		}
	}
	if !r.program {
		for i := 1; i < len(cmd.Argv); i++ {
			add(i)
		}
		return out
	}
	var operands []int
	given, ended := false, false
	for i := 1; i < len(cmd.Argv); i++ {
		w := cmd.Argv[i]
		switch {
		case ended || w == "-" || !strings.HasPrefix(w, "-"):
			operands = append(operands, i)
		case w == "--":
			ended = true
		case strings.HasPrefix(w, "--"):
			name, _, attached := strings.Cut(w, "=")
			given = given || r.givenLong[name]
			if !attached && (r.givenLong[name] || r.valueLong[name]) {
				i++
			}
		default:
			at := strings.IndexAny(w[1:], r.given+r.value)
			if at < 0 {
				continue
			}
			given = given || strings.IndexByte(r.given, w[1+at]) >= 0
			if at == len(w)-2 {
				i++ // the value is the next word
			}
		}
	}
	if !given && len(operands) > 0 {
		operands = operands[1:]
	}
	for _, i := range operands {
		add(i)
	}
	return out
}

// isReader reports whether cmd runs a program in readers.
func isReader(cmd Command) bool {
	if len(cmd.Argv) == 0 {
		return false
	}
	_, ok := readers[foldName(path.Base(cmd.Argv[0]))]
	return ok
}

// noteRead records a reader the line runs in a directory reached through
// $HOME (scope.homeAt), or through a link (physDirs), once more in that
// directory, as addWrite does a write target.
func (c *classifier) noteRead(cmd Command, sc *scope, via string) {
	if !isReader(cmd) {
		return
	}
	if phys, ok := c.physDirs[cmd.Dir]; ok && cmd.Dir != "" {
		in := cmd
		in.Dir = phys
		c.reads = append(c.reads, in)
	}
	if sc.homeAt != "" && !sc.dirKnown && (via == "" || via == ViaAssignment) {
		in := cmd
		in.Dir = sc.homeAt
		c.reads = append(c.reads, in)
	}
}

// keepReads records what a sub-classifier read with $HOME or $PWD filled in:
// the walk's own Commands hold those words as known only at run time.
func (c *classifier) keepReads(sub *classifier) {
	for _, cmd := range slices.Concat(sub.cmds, sub.reads) {
		if isReader(cmd) {
			cmd.First, cmd.Emits = false, ""
			c.reads = append(c.reads, cmd)
		}
	}
}

// readRedirect records the file an input redirect of s opens.
func (c *classifier) readRedirect(w *syntax.Word, s *syntax.Stmt, sc *scope, depth int, via string) {
	if w == nil {
		return
	}
	add := func() {
		for _, a := range c.evalArgs([]*syntax.Word{w}, sc) {
			argv := []arg{{val: ReadRedirect, literal: true}, a}
			cmd := Command{Argv: words(argv), Patterns: patterns(argv), Dir: sc.dirOrEmpty(), Via: pickVia(via, a.via)}
			if cmd.Argv[1] == NonLiteral && cmd.Patterns == nil {
				continue
			}
			c.reads = append(c.reads, cmd)
			c.noteRead(cmd, sc, cmd.Via)
		}
	}
	c.asRelative(c.pwdRelWord(w, sc, depth, via), add)
	var assigns []*syntax.Assign
	if call, ok := s.Cmd.(*syntax.CallExpr); ok {
		assigns = call.Assigns
	}
	home := usesHome(w) && c.homeReadable(sc, depth, via, assigns)
	pwd := usesVar("PWD", w) && c.pwdReadable(sc, depth, via)
	if home || pwd {
		c.withVars(pwd, home, add)
	}
}

// readsMatch reports whether cmd is a reader with mark in a word or in its
// directory. One whose glob holds it is fillGlobs' to record.
func readsMatch(cmd Command, mark string) bool {
	return isReader(cmd) && !globsMatch(cmd) &&
		(strings.Contains(cmd.Dir, mark) || slices.ContainsFunc(cmd.Argv, func(w string) bool { return strings.Contains(w, mark) }))
}

// fillReads records each reader a loop's probe found through the loop's
// variable (mark), once for every item, with the item in the variable's
// place. A glob item fills only a word that is the variable alone.
func (c *classifier) fillReads(sub *classifier, mark string, items []arg) {
	seen := map[string]bool{}
	for _, cmd := range slices.Concat(sub.cmds, sub.reads) {
		if !readsMatch(cmd, mark) || seen[commandKey(cmd)] {
			continue
		}
		seen[commandKey(cmd)] = true
		for _, a := range items {
			t := cmd
			t.First, t.Emits, t.LoopItem = false, "", true
			t.Argv, t.Patterns = slices.Clone(cmd.Argv), make([]string, len(cmd.Argv))
			copy(t.Patterns, cmd.Patterns)
			size := 0
			switch {
			case a.literal:
				t.Dir = fillDirAt(cmd.Dir, mark, a.val)
				for i, w := range t.Argv {
					t.Argv[i] = strings.ReplaceAll(w, mark, a.val)
					size += len(t.Argv[i])
				}
			case strings.Contains(cmd.Dir, mark):
				continue
			default:
				for i, w := range t.Argv {
					if w == mark {
						t.Argv[i], t.Patterns[i] = NonLiteral, a.pattern()
						size += len(t.Patterns[i])
					}
				}
			}
			if !c.step() || !c.grow(0, size+len(t.Dir)) {
				return
			}
			c.reads = append(c.reads, t)
		}
	}
}
