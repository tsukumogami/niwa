package shellops

import (
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// bareGh reports whether the line is one bare gh command, the only shape
// whose re-run or dispatch keeps a lookup target (RunTarget). Anything
// around gh can move the repository it acts on: an assignment, arithmetic,
// a wrapper, a redirect that names a variable, a cd, another command. Each
// review of a list of those found another, so the rule is the shape
// instead. A bare gh runs in the hook payload's directory with the
// session's inherited environment, which is what the lookup reads.
//
// The line must parse, in both bash's and zsh's grammars, to one statement
// that is a plain command: not negated, not in the background, with no
// prefix assignment. Its first word is gh, unquoted and unescaped; every
// word is a literal (see bareWord); and every redirect is a plain one from
// an optional fd number to a literal file or fd. A line that isn't keeps
// its refusal, with its reason.
func bareGh(text string) bool {
	for _, lang := range []syntax.LangVariant{syntax.LangBash, syntax.LangZsh} {
		f, err := parse(text, lang)
		if err != nil || f == nil || len(f.Stmts) != 1 || !bareStmt(f.Stmts[0]) {
			return false
		}
	}
	return true
}

func bareStmt(s *syntax.Stmt) bool {
	if s.Negated || s.Background || s.Coprocess || s.Disown {
		return false
	}
	call, ok := s.Cmd.(*syntax.CallExpr)
	if !ok || len(call.Assigns) != 0 || len(call.Args) == 0 {
		return false
	}
	if first := call.Args[0]; len(first.Parts) != 1 || first.Lit() != "gh" {
		return false
	}
	for _, w := range call.Args {
		if !bareWord(w) {
			return false
		}
	}
	for _, r := range s.Redirs {
		if !bareRedirect(r) {
			return false
		}
	}
	return true
}

// bareRedirects are the plain redirect operators: to, from or appending to
// a file, and duplicating an fd. Here-documents and here-strings aren't.
var bareRedirects = map[syntax.RedirOperator]bool{
	syntax.RdrOut: true, syntax.AppOut: true, syntax.RdrIn: true, syntax.RdrInOut: true,
	syntax.DplIn: true, syntax.DplOut: true, syntax.RdrClob: true, syntax.RdrAll: true, syntax.AppAll: true,
}

func bareRedirect(r *syntax.Redirect) bool {
	if !bareRedirects[r.Op] || r.Hdoc != nil || r.Word == nil {
		return false
	}
	if r.N != nil && (r.N.Value == "" || strings.Trim(r.N.Value, "0123456789") != "") {
		// {NAME}> assigns the fd number to NAME.
		return false
	}
	return bareWord(r.Word)
}

// bareWord reports whether a word is one literal the shell passes as it
// stands: unquoted text from a narrow set of characters (no glob, tilde,
// escape, or brace expansion), single quotes, or double quotes holding
// only text.
func bareWord(w *syntax.Word) bool {
	if w == nil || len(w.Parts) == 0 {
		return false
	}
	for i, p := range w.Parts {
		switch x := p.(type) {
		case *syntax.Lit:
			if !bareLit(x.Value, i == 0) {
				return false
			}
		case *syntax.SglQuoted:
			if x.Dollar {
				return false
			}
		case *syntax.DblQuoted:
			if x.Dollar {
				return false
			}
			for _, q := range x.Parts {
				if _, ok := q.(*syntax.Lit); !ok {
					return false
				}
			}
		default:
			return false
		}
	}
	return true
}

func bareLit(v string, first bool) bool {
	if first && (strings.HasPrefix(v, "=") || strings.HasPrefix(v, "~")) {
		// zsh's =cmd expands to a path; ~ to a home directory.
		return false
	}
	for _, r := range v {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case strings.ContainsRune("._/:@%+=,-{}", r):
		default:
			return false
		}
	}
	// {a,b} and {1..3} are brace expansion; a lone {owner} isn't.
	if strings.ContainsAny(v, "{}") && (strings.Contains(v, ",") || strings.Contains(v, "..")) {
		return false
	}
	return true
}
