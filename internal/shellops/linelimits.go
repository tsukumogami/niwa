package shellops

import (
	"path"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// lineLimits holds the reasons (ReasonLoopNames, ReasonLoopWork and
// ReasonBraceWords) a line is refused for because it holds more names than the
// walker gives to its caller. Classify makes one for the line, which every
// walk and sub-call shares, so a note holds for the line whatever a later walk
// finds. A nil one notes nothing.
type lineLimits struct {
	noted map[string]bool
	// takes counts the git commands that take ignored files along (noteTakes).
	takes int
	// rangeDir: a directory change was given a range with too many words.
	rangeDir bool
}

func (l *lineLimits) note(reason string) {
	if l != nil {
		l.noted[reason] = true
	}
}

// noteTakes counts a git clean -x or git stash --all, for noteRange, and notes
// one that comes after a directory change with a range, whose folder it may be
// in.
func (l *lineLimits) noteTakes() {
	if l == nil {
		return
	}
	l.takes++
	if l.rangeDir {
		l.note(ReasonBraceWords)
	}
}

// operations returns a gate-write for each reason noted.
func (l *lineLimits) operations() (out []Operation) {
	for _, r := range []string{ReasonLoopNames, ReasonLoopWork, ReasonBraceWords} {
		if l.noted[r] {
			out = append(out, Operation{Kind: GateWrite, Reason: r})
		}
	}
	return out
}

// overWords says what a word was left with that makes more than MaxBraceWords
// words, or is over MaxBraceBytes (appendExpanded): nothing, a range, or a
// list, with a range beside it or not.
type overWords int

const (
	overNone overWords = iota
	overRange
	overList
)

// rangeMark starts the mark that stands for the variable of a loop over a
// range with too many words (forItemPaths), in place of the words.
const rangeMark = findMatch + "-range-"

// holdsRange reports whether one of argv is such a range or holds the variable
// of a loop over one, or whether dir, the directory the command runs in, does.
func holdsRange(argv []arg, dir string) bool {
	return strings.Contains(dir, rangeMark) || slices.ContainsFunc(argv, func(a arg) bool {
		return a.over == overRange || strings.Contains(a.val, rangeMark)
	})
}

func holdsList(argv []arg) bool {
	return slices.ContainsFunc(argv, func(a arg) bool { return a.over == overList })
}

// noteWords notes a word of argv with too many words, whatever is done with
// them.
func (c *classifier) noteWords(argv []arg, dir string) {
	if holdsList(argv) || holdsRange(argv, dir) {
		c.opts.limits.note(ReasonBraceWords)
	}
}

// noteRange notes argv, a command of the line named base, when it has such a
// range and writes or reads files, sets the positional parameters or calls a
// function of the line. The function it returns, called once the command is
// read, notes one that was found to write a file or to be a git command that
// takes ignored files along.
func (c *classifier) noteRange(argv []arg, base, dir string) (done func()) {
	if !holdsRange(argv, dir) {
		return func() {}
	}
	if _, reads := readers[base]; reads || writers[base] || base == "set" || c.lineDefines(argv[0].val) {
		c.opts.limits.note(ReasonBraceWords)
	}
	targets := func() int {
		n := len(c.writes) + len(c.redirectGlobs)
		if c.opts.limits != nil {
			n += c.opts.limits.takes
		}
		return n
	}
	before := targets()
	return func() {
		if targets() > before {
			c.opts.limits.note(ReasonBraceWords)
		}
	}
}

func (c *classifier) lineDefines(name string) bool { return c.funcNames[name] || c.lineFuncs[name] }

// printers are the commands that neither write nor read a file their words
// name.
var printers = map[string]bool{
	"echo": true, "print": true, "printf": true, ":": true, "true": true, "false": true,
	"test": true, "[": true, "sleep": true, "wait": true, "break": true, "continue": true, "exit": true,
}

// onlyPrints reports whether name is one of printers and not another command
// the line gave that name.
func (c *classifier) onlyPrints(name string, sc *scope) bool {
	_, alias := sc.aliases[name]
	return printers[name] && !alias && !c.lineDefines(name)
}

// bodyOnlyPrints reports whether a loop's body does nothing but print: each
// command in it onlyPrints, and it assigns nothing and has no redirection but
// to /dev/null or another descriptor.
func (c *classifier) bodyOnlyPrints(cmd *syntax.ForClause, sc *scope) bool {
	prints := true
	for _, s := range cmd.Do {
		syntax.Walk(s, func(n syntax.Node) bool {
			switch x := n.(type) {
			case *syntax.CallExpr:
				prints = prints && len(x.Args) > 0 && len(x.Assigns) == 0 && c.onlyPrints(x.Args[0].Lit(), sc)
			case *syntax.Redirect:
				to := ""
				if x.Word != nil {
					to = x.Word.Lit()
				}
				dup := x.Op == syntax.DplOut || x.Op == syntax.DplIn
				prints = prints && (to == "/dev/null" || dup && (to == "-" || isDigits(to)))
			case *syntax.FuncDecl, *syntax.DeclClause, *syntax.CoprocClause:
				prints = false
			}
			return prints
		})
	}
	return prints
}

// writesWord reports whether cmd is one of writers with an operand it writes
// that is a pattern with mark in it, or that expands in a directory with mark
// in it. It takes the operands globWriters in internal/gate says are written:
// a program added to one, or that writes only its last operand, goes in both
// (TestGlobWritersAreTheClassifiersWriters).
func writesWord(cmd Command, mark string) bool {
	if len(cmd.Argv) == 0 {
		return false
	}
	base := foldName(path.Base(cmd.Argv[0]))
	if !writers[base] || base == "dd" {
		return false
	}
	lastOnly := base == "cp" || base == "gcp" || base == "install"
	for i, p := range cmd.Patterns {
		if i > 0 && p != "" && (!lastOnly || i == len(cmd.Argv)-1 || i == cmd.Dest) && strings.Contains(p+" "+cmd.Dir, mark) {
			return true
		}
	}
	return false
}
