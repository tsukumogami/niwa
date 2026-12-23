package shellops

import (
	"mvdan.cc/sh/v3/syntax"
)

// PlainCalls reports whether the line, in both bash's and zsh's grammars,
// is nothing but plain commands: statements that are each a command, or
// commands joined by &&, ||, | or |&, none negated, disowned or a coprocess,
// with no assignment in front, no here-document, and words that are literal
// text, quoted text and plain $name or ${name} expansions only. A statement
// may run in the background (&): that changes when its commands run, not
// what runs them. zsh's disowned forms (&| and &!) aren't plain, as bash's
// grammar can't read them.
//
// A line like that can't change how its own commands are found or what
// they load or run: no assignment (PATH=., zsh's path=(...), LD_PRELOAD,
// export, declare and the rest are commands of their own, which the caller
// judges), no function or alias body, no ${name:=word} assignment, and no
// process or command substitution, coprocess or subshell that could run a
// shell on a command's output. A line that doesn't parse isn't plain.
func PlainCalls(text string) bool {
	for _, lang := range []syntax.LangVariant{syntax.LangBash, syntax.LangZsh} {
		f, err := parse(text, lang)
		if err != nil || f == nil || len(f.Stmts) == 0 {
			return false
		}
		for _, s := range f.Stmts {
			if !plainStmt(s) {
				return false
			}
		}
	}
	return true
}

func plainStmt(s *syntax.Stmt) bool {
	if s == nil || s.Negated || s.Coprocess || s.Disown {
		return false
	}
	for _, r := range s.Redirs {
		if r.Hdoc != nil || (r.N != nil && !fdDigits(r.N.Value)) || !callWord(r.Word) {
			return false
		}
	}
	switch c := s.Cmd.(type) {
	case *syntax.CallExpr:
		if len(c.Assigns) != 0 || len(c.Args) == 0 {
			return false
		}
		for _, w := range c.Args {
			if !callWord(w) {
				return false
			}
		}
		return true
	case *syntax.BinaryCmd:
		switch c.Op {
		case syntax.AndStmt, syntax.OrStmt, syntax.Pipe, syntax.PipeAll:
			return plainStmt(c.X) && plainStmt(c.Y)
		}
	}
	return false
}

// callWord reports whether every part of the word is literal text, quoted
// text or a plain parameter expansion.
func callWord(w *syntax.Word) bool {
	if w == nil {
		return false
	}
	return callParts(w.Parts)
}

func callParts(parts []syntax.WordPart) bool {
	for _, p := range parts {
		switch x := p.(type) {
		case *syntax.Lit, *syntax.SglQuoted:
		case *syntax.DblQuoted:
			if !callParts(x.Parts) {
				return false
			}
		case *syntax.ParamExp:
			if !callParam(x) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// callParam is $name or ${name}, expanding a name and nothing else.
func callParam(p *syntax.ParamExp) bool {
	return p.Param != nil && p.Flags == nil &&
		!p.Excl && !p.Length && !p.Width && !p.IsSet &&
		p.Split == syntax.OptUnset && p.GlobSubst == syntax.OptUnset && p.RcExpand == syntax.OptUnset &&
		p.NestedParam == nil && p.Index == nil && len(p.Subscripts) == 0 &&
		len(p.Modifiers) == 0 && p.Slice == nil &&
		p.Repl == nil && p.Names == 0 && p.Exp == nil
}
