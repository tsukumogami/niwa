package shellops

import (
	"path"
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
// assignment, or run another command, and one that copies, moves or links
// several files must be one that can't write through a link it has just made
// (copiesApart). res is text's classification, which must hold nothing
// unresolved.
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
		return plainWords(s)
	case *syntax.CallExpr:
		return len(cmd.Assigns) == 0 && plainWords(s) && copiesApart(cmd.Args)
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

// source is one word naming what a command copies.
type source struct {
	text string
	// literal: the word is text. glob: the word is text, with a glob in its
	// last component only. one: the word gives one file, whichever it is
	// ("$SRC", ~/a.sh).
	literal, glob, one bool
	// option: the word is a glob that can match a file named as an option,
	// such as -R, with no -- before it.
	option bool
}

// copiesApart reports whether a command that copies, moves or links files
// can't write one of them through a link it made for another. With one source
// it can't; with several, the copy must not be recursive or keep links, and
// each source must be a literal, no two of one name, or a glob in its last
// component only that can't match an option. Any other command copies
// nothing.
func copiesApart(args []*syntax.Word) bool {
	if len(args) == 0 {
		return true
	}
	name, ok := literalWord(args[0])
	if !ok {
		return false
	}
	base := foldName(path.Base(name))
	if b, ok := gnuWriterNames[base]; ok {
		base = b
	}
	switch base {
	case "cp", "install", "rsync", "mv", "ln":
	default:
		return true
	}
	var srcs []source
	keepsLinks, ended := base == "ln", false
	for i := 1; i < len(args); i++ {
		w := readSource(args[i])
		w.option = w.glob && !ended && strings.ContainsAny(w.text[:1], "*?[-")
		if ended || !w.literal || !strings.HasPrefix(w.text, "-") || w.text == "-" {
			srcs = append(srcs, w)
			continue
		}
		switch {
		case w.text == "--":
			ended = true
		case base != "rsync" && (strings.HasPrefix(w.text, "--t") || !strings.HasPrefix(w.text, "--") && strings.Contains(w.text, "t")):
			// -t DIR: the destination isn't the last word.
			return false
		case base == "install" && (w.text == "-m" || w.text == "-o" || w.text == "-g"):
			i++ // its value, which must be one word
			if i < len(args) {
				if v := readSource(args[i]); !v.literal && !v.one {
					return false
				}
			}
		case strings.HasPrefix(w.text, "--"):
			switch w.text {
			case "--verbose", "--force", "--interactive", "--no-clobber", "--update":
			default:
				keepsLinks = true
			}
		case strings.ContainsAny(w.text, "RraPdls"):
			keepsLinks = true
		}
	}
	if len(srcs) < 2 {
		return true
	}
	// The last is the destination.
	if srcs[len(srcs)-1].option {
		return false
	}
	srcs = srcs[:len(srcs)-1]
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
			return source{one: !strings.ContainsAny(rest, "*?[]"+shellRead)}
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
