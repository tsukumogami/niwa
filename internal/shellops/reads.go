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
	"rg": rgWords, "ag": agWords, "ack": ackWords,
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
	// given, files and value are options that take a value, by their short
	// letters and long names. given's is the pattern or the program, or a file
	// that holds it. files' is a file, read like an operand. value's is
	// neither. The next word is taken as the value for given and value alone.
	//
	// An option that takes the next word in only some versions of the program
	// is left out of value (sed -l, grep --context): the word then stands as
	// the pattern, and every later one is read as a file.
	//
	// number's take the next word only when it is a number: ag gives any other
	// one back and reads it as the pattern.
	given, files, value, number     string
	givenLong, filesLong, valueLong map[string]bool
}

var (
	grepWords = readerWords{program: true, given: "ef", givenLong: opts("--regexp", "--file"),
		files: "f", filesLong: opts("--file"),
		value: "ABCDdm", valueLong: opts("--after-context", "--before-context", "--max-count",
			"--include", "--include-dir", "--exclude", "--exclude-dir", "--exclude-from", "--label",
			"--binary-files", "--devices", "--directories")}
	rgWords = readerWords{program: true, given: "ef", givenLong: opts("--regexp", "--file"),
		files: "f", filesLong: opts("--file"),
		value: "ABCEMTdgjmrt", valueLong: opts("--after-context", "--before-context", "--color", "--colors",
			"--context", "--context-separator", "--dfa-size-limit", "--encoding", "--engine",
			"--field-context-separator", "--field-match-separator", "--generate", "--glob", "--hostname-bin",
			"--hyperlink-format", "--iglob", "--ignore-file", "--max-columns", "--max-count", "--max-depth",
			"--max-filesize", "--path-separator", "--pre", "--pre-glob", "--regex-size-limit", "--replace",
			"--sort", "--sortr", "--threads", "--type", "--type-add", "--type-clear", "--type-not")}
	agWords = readerWords{program: true,
		value: "GWmp", number: "ABC", valueLong: opts("--ackmate-dir-filter", "--color-line-number",
			"--color-match", "--color-path", "--depth", "--file-search-regex", "--ignore", "--ignore-dir",
			"--left-context", "--max-count", "--pager", "--path-to-ignore", "--right-context", "--width",
			"--workers")}
	ackWords = readerWords{program: true, givenLong: opts("--match"),
		filesLong: opts("--files-from"),
		value:     "ABm", valueLong: opts("--after-context", "--and", "--before-context", "--color-colno",
			"--color-filename", "--color-lineno", "--color-match", "--files-from", "--ignore-dir",
			"--ignore-directory", "--ignore-file", "--max-count", "--not", "--or", "--output", "--pager",
			"--range-end", "--range-start", "--type", "--type-add", "--type-del", "--type-set")}
	sedWords = readerWords{program: true, given: "ef", givenLong: opts("--expression", "--file"),
		files: "f", filesLong: opts("--file")}
	awkWords = readerWords{program: true, given: "ef", givenLong: opts("--source", "--file"),
		files: "fEi", filesLong: opts("--file", "--exec", "--include"),
		value: "Fv"}
)

// textLong and textShort are options of the other readers whose attached value
// is a name or a pattern the program doesn't open to print.
var textLong = opts("--exclude", "--exclude-from", "--file-name", "--header", "--ignore-matching-lines", "--label")

const textShort = "FILXx"

// attached returns the value attached to an option of a reader whose every
// word may name a file (diff --from-file=<file>, base64 -i<file>), and "" for
// a word that has none.
func attached(w string) string {
	switch {
	case strings.HasPrefix(w, "--"):
		if name, value, _ := strings.Cut(w, "="); !textLong[name] {
			return value
		}
	case len(w) > 2 && w[0] == '-' && strings.IndexByte(textShort, w[1]) < 0:
		return w[2:]
	}
	return ""
}

// textWords returns how many words after the option w are its values and name
// nothing base prints: diff -x <pattern>, jq --arg <name> <value>.
func textWords(base, w string) int {
	switch base {
	case "jq", "gojq", "jaq":
		if w == "--arg" || w == "--argjson" {
			return 2
		}
	case "diff":
		switch w {
		case "--exclude", "--exclude-from", "--ignore-matching-lines", "--label":
			return 1
		}
		if len(w) < 2 || w[0] != '-' || w[1] == '-' {
			return 0
		}
		// The first letter that takes a value takes the rest of the word, and
		// the next word only when nothing is left.
		if at := strings.IndexAny(w, "CDFILSUWXx"); at == len(w)-1 && strings.IndexByte(textShort, w[at]) >= 0 {
			return 1
		}
	}
	return 0
}

// isNumber reports whether w is all digits.
func isNumber(w string) bool {
	return w != "" && strings.Trim(w, "0123456789") == ""
}

// longIn reports whether name is one of the long options in set, or the start
// of one, as a program that lets a long name be cut short takes it.
func longIn(set map[string]bool, name string) bool {
	for o := range set {
		if strings.HasPrefix(o, name) {
			return true
		}
	}
	return false
}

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
		case base == "dd":
			if i < len(cmd.Patterns) {
				if f, ok := strings.CutPrefix(cmd.Patterns[i], "if="); ok {
					out = append(out, ReadWord{Path: f, Glob: true})
				}
			}
		case w != NonLiteral:
			out = append(out, ReadWord{Path: w})
		case i < len(cmd.Patterns) && cmd.Patterns[i] != "":
			out = append(out, ReadWord{Path: cmd.Patterns[i], Glob: true})
		}
	}
	addValue := func(v string) {
		if v != "" {
			out = append(out, ReadWord{Path: v})
		}
	}
	if !r.program {
		ended := false
		for i := 1; i < len(cmd.Argv); i++ {
			add(i)
			addValue(attached(cmd.Argv[i]))
			ended = ended || cmd.Argv[i] == "--"
			if !ended {
				i += textWords(base, cmd.Argv[i])
			}
		}
		return out
	}
	var operands []int
	given, ended := false, false
	for i := 1; i < len(cmd.Argv); i++ {
		w := cmd.Argv[i]
		switch {
		case w == "" && !ended && (base == "sed" || base == "gsed") && (cmd.Argv[i-1] == "-i" || cmd.Argv[i-1] == "-I"):
			// macOS's empty suffix, not the script: sed -i '' <script> <file>.
		case ended || w == "-" || !strings.HasPrefix(w, "-"):
			operands = append(operands, i)
		case w == "--":
			ended = true
		case strings.HasPrefix(w, "--"):
			name, value, isAttached := strings.Cut(w, "=")
			gives, isFile := longIn(r.givenLong, name), longIn(r.filesLong, name)
			given = given || gives
			switch {
			case isAttached && isFile:
				addValue(value)
			case !isAttached:
				if isFile && i+1 < len(cmd.Argv) {
					add(i + 1)
				}
				if gives || r.valueLong[name] {
					i++
				}
			}
		default:
			at := strings.IndexAny(w[1:], r.given+r.files+r.value+r.number)
			if at < 0 {
				continue
			}
			has := func(set string) bool { return strings.IndexByte(set, w[1+at]) >= 0 }
			given = given || has(r.given)
			if value := w[2+at:]; value != "" {
				if has(r.files) {
					addValue(value)
				}
				continue
			}
			// The value is the next word.
			if has(r.files) && i+1 < len(cmd.Argv) {
				add(i + 1)
			}
			if has(r.given+r.value) || has(r.number) && i+1 < len(cmd.Argv) && isNumber(cmd.Argv[i+1]) {
				i++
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
			c.noteWords([]arg{a}, sc.dirOrEmpty())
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

// readsMatch reports whether cmd is a reader with mark in a word, in a glob or
// in its directory.
func readsMatch(cmd Command, mark string) bool {
	has := func(w string) bool { return strings.Contains(w, mark) }
	return isReader(cmd) && (has(cmd.Dir) || slices.ContainsFunc(cmd.Argv, has) || slices.ContainsFunc(cmd.Patterns, has))
}

// globEscaper puts a backslash before each glob character of a literal word.
var globEscaper = strings.NewReplacer(`*`, `\*`, `?`, `\?`, `[`, `\[`, `\`, `\\`)

// fillReads records each reader a loop's probe found through the loop's
// variable (mark), once for every item, with the item in the variable's
// place. here is the directory the loop runs in.
func (c *classifier) fillReads(sub *classifier, mark string, items []arg, here string) {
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
			if a.literal {
				t.Dir = fillDirAt(cmd.Dir, mark, a.val)
				for i, w := range t.Argv {
					t.Argv[i] = strings.ReplaceAll(w, mark, a.val)
					t.Patterns[i] = strings.ReplaceAll(t.Patterns[i], mark, globEscaper.Replace(a.val))
				}
			} else {
				fillGlobItem(&t, mark, a.pattern(), here)
			}
			size := len(t.Dir)
			for i := range t.Argv {
				size += len(t.Argv[i]) + len(t.Patterns[i])
			}
			if !c.step() || !c.grow(0, size) {
				return
			}
			c.reads = append(c.reads, t)
		}
	}
}

// fillGlobItem puts item, a glob, in mark's place in the words of cmd, each of
// which becomes a pattern of its own: "$d/a.json" is */a.json for an item */.
// A command run in a directory named through the variable gets that directory
// in front of its relative words, and here for its own.
func fillGlobItem(cmd *Command, mark, item, here string) {
	dir := ""
	if strings.Contains(cmd.Dir, mark) {
		dir = fillDirAt(globEscaper.Replace(cmd.Dir), mark, item) + "/"
		cmd.Dir = here
	}
	for i, w := range cmd.Argv {
		p := cmd.Patterns[i]
		if p == "" && w != NonLiteral {
			p = globEscaper.Replace(w)
		}
		if i == 0 || p == "" || !strings.Contains(p, mark) && (dir == "" || strings.HasPrefix(p, "-")) {
			continue
		}
		p = strings.ReplaceAll(p, mark, item)
		if !path.IsAbs(p) {
			p = dir + p
		}
		cmd.Argv[i], cmd.Patterns[i] = NonLiteral, p
	}
}
