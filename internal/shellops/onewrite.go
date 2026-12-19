package shellops

import (
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"mvdan.cc/sh/v3/syntax"
)

// OneWrite reports whether text is one simple command with its redirects,
// or redirects alone, after any number of literal "cd DIR &&" and "mkdir -p
// PATH... &&" parts, as bash and zsh both parse it. The gate decides before
// any of a line runs, so a link one command makes can't be resolved when
// another writes through it: a role lifts a write only on such a line.
//
// The command may be any program, but it may not hold a substitution or an
// assignment, or run another command, every target it writes must be a word
// the gate can follow to each path it names (targetsFixed), and one that
// copies, moves or links files must be in a form that can't write through a
// link it has just made (copiesApart). res is text's classification, which
// must hold nothing unresolved.
func OneWrite(text string, res Result) bool {
	for _, o := range res.Operations {
		if o.Kind == Unresolved {
			return false
		}
	}
	// A wrapper, a shell's -c text or xargs has the command it runs recorded
	// beside its own.
	ran := 0
	for _, c := range res.Commands {
		if len(c.Argv) > 0 && c.Argv[0] != "cd" && c.Argv[0] != "mkdir" {
			ran++
		}
	}
	if ran > 1 {
		return false
	}
	for _, lang := range []syntax.LangVariant{syntax.LangZsh, syntax.LangBash} {
		f, err := parse(text, lang)
		if err != nil || len(f.Stmts) != 1 || !oneWrite(f.Stmts[0]) {
			return false
		}
	}
	return true
}

func oneWrite(s *syntax.Stmt) bool {
	if !foreground(s) {
		return false
	}
	switch cmd := s.Cmd.(type) {
	case nil:
		return plainWords(s) && targetsFixed(nil, s.Redirs)
	case *syntax.CallExpr:
		return len(cmd.Assigns) == 0 && plainWords(s) && targetsFixed(cmd.Args, s.Redirs)
	case *syntax.BinaryCmd:
		return cmd.Op == syntax.AndStmt && len(s.Redirs) == 0 && leads(cmd.X) && oneWrite(cmd.Y)
	}
	return false
}

func foreground(s *syntax.Stmt) bool {
	return !s.Negated && !s.Background && !s.Coprocess && !s.Disown
}

// leads reports whether s is made only of literal cd and mkdir -p commands
// joined by &&.
func leads(s *syntax.Stmt) bool {
	if !foreground(s) || len(s.Redirs) > 0 {
		return false
	}
	switch cmd := s.Cmd.(type) {
	case *syntax.BinaryCmd:
		return cmd.Op == syntax.AndStmt && leads(cmd.X) && leads(cmd.Y)
	case *syntax.CallExpr:
		if len(cmd.Assigns) > 0 {
			return false
		}
		words := make([]string, len(cmd.Args))
		for i, a := range cmd.Args {
			w, ok := literalWord(a)
			if !ok || w == "" {
				return false
			}
			words[i] = w
		}
		var operands []string
		switch {
		case len(words) == 2 && words[0] == "cd":
			operands = words[1:]
		case len(words) > 2 && words[0] == "mkdir" && words[1] == "-p":
			operands = words[2:]
		default:
			return false
		}
		for _, o := range operands {
			if strings.HasPrefix(o, "-") {
				return false
			}
		}
		return true
	}
	return false
}

// plainWords reports whether nothing in s runs a command or assigns a
// variable while its words are read, here documents included.
func plainWords(s *syntax.Stmt) bool {
	ok := true
	syntax.Walk(s, func(n syntax.Node) bool {
		switch x := n.(type) {
		case *syntax.CmdSubst, *syntax.ProcSubst, *syntax.ArithmExp:
			ok = false
		case *syntax.ParamExp:
			if x.Exp != nil && (x.Exp.Op == syntax.AssignUnset || x.Exp.Op == syntax.AssignUnsetOrNull) {
				ok = false
			}
		}
		return ok
	})
	return ok
}

// literalWord returns the text of a word made only of literal and plainly
// quoted literal parts, with no glob, brace, tilde or backslash the shell
// would read.
func literalWord(w *syntax.Word) (string, bool) {
	var b strings.Builder
	for i, p := range w.Parts {
		switch p := p.(type) {
		case *syntax.Lit:
			if strings.ContainsAny(p.Value, "*?[]"+shellRead) || i == 0 && strings.HasPrefix(p.Value, "=") {
				return "", false
			}
			b.WriteString(p.Value)
		case *syntax.SglQuoted:
			if p.Dollar {
				return "", false
			}
			b.WriteString(p.Value)
		case *syntax.DblQuoted:
			if p.Dollar {
				return "", false
			}
			for _, q := range p.Parts {
				l, ok := q.(*syntax.Lit)
				if !ok || strings.Contains(l.Value, "\\") {
					return "", false
				}
				b.WriteString(l.Value)
			}
		default:
			return "", false
		}
	}
	return b.String(), true
}

// shellRead are the characters, besides a plain glob's, that a shell may
// read as more than themselves in an unquoted word.
const shellRead = "{}()~\\^#"

// targetsFixed reports whether every path the simple command args with the
// redirects rs writes is one the gate sees: each output redirect's target
// is one fixed word, a copy is one copiesApart names, and each word of
// another command whose operands the gate reads as written (targetWriters)
// is fixed or a glob the gate expands.
func targetsFixed(args []*syntax.Word, rs []*syntax.Redirect) bool {
	for _, r := range rs {
		switch r.Op {
		case syntax.Hdoc, syntax.DashHdoc, syntax.WordHdoc, syntax.RdrIn, syntax.DplIn:
		default:
			if r.Word == nil || !fixedWord(r.Word) {
				return false
			}
		}
	}
	if len(args) == 0 {
		return true
	}
	name, ok := literalWord(args[0])
	if !ok {
		return false
	}
	base := foldName(path.Base(name))
	if g, ok := strings.CutPrefix(base, "g"); ok && (copyOptions[g] != nil || targetWriters[g]) {
		base = g // coreutils' name on macOS
	}
	if copyOptions[base] != nil {
		for _, r := range rs {
			if r.Word != nil && holdsBrace(r.Word) {
				return false
			}
		}
		return copiesApart(base, args[1:])
	}
	if !targetWriters[base] {
		return true
	}
	operands := 0
	for _, w := range args[1:] {
		switch {
		case fixedWord(w):
		case globTargets[base] && plainGlobWord(w):
		case operands == 0 && (base == "chmod" || base == "chown" || base == "chgrp") && readSource(w).one:
			// "$MODE", the one operand that isn't a target.
		case base == "dd" && ddValue(w):
		default:
			return false
		}
		if v, ok := literalWord(w); !ok || !strings.HasPrefix(v, "-") {
			operands++
		}
	}
	return true
}

// targetWriters are the commands, copies aside, whose operands may be files
// they write.
var targetWriters = map[string]bool{
	"tee": true, "touch": true, "mkdir": true, "chmod": true, "chown": true, "chgrp": true,
	"truncate": true, "dd": true, "rm": true, "rmdir": true, "unlink": true, "link": true,
	"sed": true, "find": true,
}

// globTargets are the targetWriters whose glob operands the gate expands,
// judging each match. They must be among the gate's globWriters that read
// every operand.
var globTargets = map[string]bool{
	"tee": true, "chmod": true, "chown": true, "chgrp": true, "truncate": true,
	"rm": true, "rmdir": true, "unlink": true, "link": true,
}

// fixedWord reports whether w is one word whatever the shell holds: literal
// or quoted literal parts, a backslash quoting the character after it, after
// no more than a leading ~/.
func fixedWord(w *syntax.Word) bool {
	for i, p := range w.Parts {
		switch p := p.(type) {
		case *syntax.Lit:
			v := p.Value
			if i == 0 {
				v = strings.TrimPrefix(v, "~/")
				if strings.HasPrefix(v, "=") {
					return false
				}
			}
			for k := 0; k < len(v); k++ {
				if v[k] == '\\' {
					k++
				} else if strings.IndexByte("*?[]{}()~^#", v[k]) >= 0 {
					return false
				}
			}
		case *syntax.SglQuoted:
			if p.Dollar {
				return false
			}
		case *syntax.DblQuoted:
			if p.Dollar {
				return false
			}
			for _, q := range p.Parts {
				if _, ok := q.(*syntax.Lit); !ok {
					return false
				}
			}
		default:
			return false
		}
	}
	return len(w.Parts) > 0
}

// plainGlobWord reports whether w is an unquoted word whose only expansion
// is a glob bash and zsh read alike. zsh's ** crosses directories.
func plainGlobWord(w *syntax.Word) bool {
	if len(w.Parts) != 1 {
		return false
	}
	l, ok := w.Parts[0].(*syntax.Lit)
	return ok && !strings.ContainsAny(l.Value, shellRead) && !strings.Contains(l.Value, "**") && !strings.HasPrefix(l.Value, "=")
}

// ddValue reports whether w is a dd operand that names no file dd writes,
// its value one word: if="$SRC".
func ddValue(w *syntax.Word) bool {
	if len(w.Parts) != 2 {
		return false
	}
	l, ok := w.Parts[0].(*syntax.Lit)
	q, ok2 := w.Parts[1].(*syntax.DblQuoted)
	return ok && ok2 && (l.Value == "if=" || l.Value == "bs=" || l.Value == "count=") && oneField(q.Parts)
}

// holdsBrace reports whether w holds an unquoted brace.
func holdsBrace(w *syntax.Word) bool {
	for _, p := range w.Parts {
		if l, ok := p.(*syntax.Lit); ok && strings.Contains(l.Value, "{") {
			return true
		}
	}
	return false
}

// source is one word naming what a command copies, or where to.
type source struct {
	text string
	// literal: the word is text. glob: the word is text, with a glob in its
	// last component only. home: the word is ~/ and a literal. one: the word
	// gives one file, whichever it is ("$SRC", or home).
	literal, glob, home, one bool
	// option: the word is a glob that can match a file named as an option,
	// such as -R, with no -- before it.
	option bool
}

// copyOpts are the options of a copy command a role's write may carry. Any
// other option means no lift.
type copyOpts struct {
	// plain and long change nothing about where files go or what a link
	// among the sources becomes. single and longSingle copy directories or
	// keep links, so they are for one source only.
	plain, single    string
	long, longSingle []string
	// value and longValue take a value that names no file the command
	// writes.
	value     string
	longValue []string
	// target: -t and --target-directory name the destination.
	target bool
}

var copyOptions = map[string]*copyOpts{
	"cp": {
		plain: "finpvuLT", single: "RraPdH",
		long:       []string{"--force", "--interactive", "--no-clobber", "--update", "--verbose", "--dereference", "--no-target-directory"},
		longSingle: []string{"--recursive", "--archive", "--no-dereference", "--preserve"},
		target:     true,
	},
	"mv": {
		plain:  "finvuT",
		long:   []string{"--force", "--interactive", "--no-clobber", "--update", "--verbose", "--no-target-directory"},
		target: true,
	},
	"install": {
		plain: "cCDpsvT", value: "mog",
		long:      []string{"--compare", "--preserve-timestamps", "--strip", "--verbose", "--no-target-directory"},
		longValue: []string{"--mode", "--owner", "--group"},
		target:    true,
	},
	"ln": {
		plain:  "sfnivrT",
		long:   []string{"--symbolic", "--force", "--no-dereference", "--interactive", "--verbose", "--relative", "--no-target-directory"},
		target: true,
	},
	"rsync": {
		plain: "cghinopqtuvz", single: "arlPd",
		long:       []string{"--checksum", "--compress", "--dry-run", "--human-readable", "--itemize-changes", "--perms", "--progress", "--quiet", "--stats", "--times", "--update", "--verbose"},
		longSingle: []string{"--archive", "--recursive", "--links", "--partial", "--delete"},
		longValue:  []string{"--exclude", "--include", "--chmod"},
	},
}

// copiesApart reports whether the copy command base, run with args, is in a
// form that can't write one file through a link it made for another, and
// whose destination is one the gate sees. It is a list of the forms that
// are, so any other is refused: every option is literal, one copyOptions
// names, and before the operands; the destination is one literal word, the
// last operand or the target directory's value; and the sources are one
// literal or one quoted word, or several that each are a literal, no two of
// one name, or a glob in its last component only that can't match an
// option. A glob counts as several. Several may not be copied recursively
// or with their links kept.
func copiesApart(base string, args []*syntax.Word) bool {
	o := copyOptions[base]
	var srcs []source
	var dest *source
	// ln makes links, so it takes one source.
	keepsLinks, ended, makesDirs := base == "ln", false, false
	for i := 0; i < len(args); i++ {
		w := readSource(args[i])
		if ended || !w.literal || !strings.HasPrefix(w.text, "-") || w.text == "-" {
			w.option = w.glob && !ended && strings.ContainsAny(w.text[:1], "*?[-")
			srcs = append(srcs, w)
			continue
		}
		if len(srcs) > 0 {
			return false // an option after an operand
		}
		if w.text == "--" {
			ended = true
			continue
		}
		// value is the option's value: the rest of its word when attached,
		// or else the next word.
		value := func(attached string, has bool) source {
			if has {
				return source{text: attached, literal: true}
			}
			if i++; i < len(args) {
				return readSource(args[i])
			}
			return source{}
		}
		if strings.HasPrefix(w.text, "--") {
			name, v, has := strings.Cut(w.text, "=")
			switch {
			case slices.Contains(o.long, name) && (!has || name == "--update"):
			case slices.Contains(o.longSingle, name) && (!has || name == "--preserve"):
				keepsLinks = true
			case base == "install" && w.text == "--directory":
				makesDirs = true
			case slices.Contains(o.longValue, name):
				if s := value(v, has); !s.literal && !s.one {
					return false
				}
			case o.target && name == "--target-directory" && dest == nil:
				d := value(v, has)
				dest = &d
			default:
				return false
			}
			continue
		}
		for k := 1; k < len(w.text); k++ {
			c, rest := w.text[k], w.text[k+1:]
			if o.target && c == 't' {
				if dest != nil {
					return false
				}
				d := value(rest, rest != "")
				dest = &d
				break
			}
			if strings.IndexByte(o.value, c) >= 0 {
				if s := value(rest, rest != ""); !s.literal && !s.one {
					return false
				}
				break
			}
			switch {
			case strings.IndexByte(o.plain, c) >= 0:
			case strings.IndexByte(o.single, c) >= 0:
				keepsLinks = true
			case base == "install" && c == 'd':
				makesDirs = true
			default:
				return false
			}
		}
	}
	if makesDirs {
		// install -d makes each operand.
		for _, s := range srcs {
			if !s.literal && !s.home {
				return false
			}
		}
		return dest == nil && len(srcs) > 0
	}
	if dest == nil && len(srcs) > 0 {
		dest, srcs = &srcs[len(srcs)-1], srcs[:len(srcs)-1]
	}
	if dest == nil || len(srcs) == 0 || !dest.home && (!dest.literal || dest.text == "" || strings.HasPrefix(dest.text, "-")) {
		return false
	}
	if len(srcs) == 1 && (srcs[0].literal || srcs[0].one) {
		return true
	}
	if keepsLinks {
		return false
	}
	seen := map[string]bool{}
	for _, s := range srcs {
		if s.option && len(srcs) > 1 {
			return false
		}
		if s.glob && (base != "mv" || len(srcs) == 1) {
			// A copy that follows links leaves plain files, so a name two
			// sources give is safe; a moved link is kept, so it isn't.
			continue
		}
		if !s.literal {
			return false
		}
		// A name that isn't plain ASCII may be another's to the file system
		// though the two fold apart here.
		n := foldName(path.Base(s.text))
		if seen[n] || strings.ContainsFunc(n, func(r rune) bool { return r >= utf8.RuneSelf }) {
			return false
		}
		seen[n] = true
	}
	return true
}

func readSource(w *syntax.Word) source {
	if v, ok := literalWord(w); ok {
		return source{text: v, literal: true}
	}
	if len(w.Parts) != 1 {
		return source{}
	}
	switch p := w.Parts[0].(type) {
	case *syntax.DblQuoted:
		return source{one: oneField(p.Parts)}
	case *syntax.Lit:
		if rest, ok := strings.CutPrefix(p.Value, "~/"); ok {
			lit := !strings.ContainsAny(rest, "*?[]"+shellRead)
			return source{home: lit, one: lit}
		}
		dir, last := path.Split(p.Value)
		glob := last != "" && !strings.ContainsAny(dir, "*?[]") && !strings.ContainsAny(p.Value, shellRead) && !strings.HasPrefix(p.Value, "=")
		return source{text: p.Value, glob: glob}
	}
	return source{}
}

// oneField reports whether a double-quoted word made of parts is one word
// whatever its variables hold: each is a plain $X or ${X}, and not $@.
func oneField(parts []syntax.WordPart) bool {
	for _, p := range parts {
		switch x := p.(type) {
		case *syntax.Lit:
		case *syntax.ParamExp:
			if x.Param == nil || x.Param.Value == "@" || x.Index != nil {
				return false
			}
			// ${X} with nothing else between the braces.
			if !x.Short && (x.Param.Pos().Offset() != x.Dollar.Offset()+2 || x.Rbrace.Offset() != x.Param.End().Offset()) {
				return false
			}
		default:
			return false
		}
	}
	return true
}
