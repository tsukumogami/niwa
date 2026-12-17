package shellops

import (
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// bareGh reports whether the line is one bare gh command, the only shape
// whose re-run or dispatch keeps a lookup target (RunTarget). Anything
// around gh can move the repository it acts on: an assignment, arithmetic,
// a wrapper, a redirect, a cd, another command. Each review of a list of
// those found another, so the rule is the shape instead. A bare gh runs in
// the hook payload's directory with the session's inherited environment,
// which is what the lookup reads.
//
// The line must parse, in both bash's and zsh's grammars, to one statement
// with no comment that is a plain command: not negated, not in the
// background, with no prefix assignment. Its first word is gh, unquoted and
// unescaped; every word is a literal (see bareWord); and every redirect
// either duplicates an fd or goes to /dev/null (see bareRedirect). A line
// that isn't keeps its refusal, with its reason.
func bareGh(text string) bool {
	for _, lang := range []syntax.LangVariant{syntax.LangBash, syntax.LangZsh} {
		f, err := parseKeepComments(text, lang)
		if err != nil || f == nil || len(f.Stmts) != 1 || len(f.Last) != 0 || !bareStmt(f.Stmts[0]) {
			return false
		}
	}
	return true
}

// parseKeepComments is parse with comments kept, so a line holding one
// can be refused.
func parseKeepComments(text string, lang syntax.LangVariant) (f *syntax.File, err error) {
	defer func() {
		if r := recover(); r != nil {
			f, err = nil, errParsePanic
		}
	}()
	p := syntax.NewParser(syntax.Variant(lang), syntax.KeepComments(true))
	return p.Parse(strings.NewReader(text), "")
}

func bareStmt(s *syntax.Stmt) bool {
	if s.Negated || s.Background || s.Coprocess || s.Disown || len(s.Comments) != 0 {
		return false
	}
	call, ok := s.Cmd.(*syntax.CallExpr)
	if !ok || len(call.Assigns) != 0 || len(call.Args) == 0 {
		return false
	}
	if first := call.Args[0]; len(first.Parts) != 1 || first.Lit() != "gh" {
		return false
	}
	// Only gh api's path has {owner}, {repo} and {branch} placeholders.
	api := len(call.Args) > 1 && call.Args[1].Lit() == "api"
	for _, w := range call.Args {
		if !bareWord(w, api) {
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

// bareRedirect reports whether a redirect leaves every file alone: one
// that duplicates an fd onto a numbered one (2>&1, >&2), or one that goes
// to /dev/null. Any other runs before gh starts and can write a file gh or
// git reads, such as a nested repository's .git/HEAD. A redirect naming a
// variable ({NAME}>) assigns it, and here-documents aren't plain.
func bareRedirect(r *syntax.Redirect) bool {
	if r.Hdoc != nil || r.Word == nil || len(r.Word.Parts) != 1 {
		return false
	}
	if r.N != nil && !fdDigits(r.N.Value) {
		return false
	}
	lit, ok := r.Word.Parts[0].(*syntax.Lit)
	if !ok {
		return false
	}
	switch r.Op {
	case syntax.DplOut, syntax.DplIn:
		// >&word with a word that isn't a number opens a file in bash.
		return fdDigits(lit.Value)
	case syntax.RdrOut, syntax.AppOut, syntax.RdrIn, syntax.RdrInOut, syntax.RdrClob, syntax.RdrAll, syntax.AppAll:
		return lit.Value == "/dev/null"
	}
	return false
}

// fdDigits is an fd number: digits, at most a few of them.
func fdDigits(v string) bool { return allDigits(v, 4) }

// bareWord reports whether a word is one literal the shell passes as it
// stands: a single part, which is unquoted text from a narrow set of
// characters (see bareLit), single-quoted text, or double-quoted text with
// nothing expanded. A word mixing parts is refused, since zsh brace-expands
// across quotes (-{R'..'R} is -R).
func bareWord(w *syntax.Word, api bool) bool {
	if w == nil || len(w.Parts) != 1 {
		return false
	}
	switch x := w.Parts[0].(type) {
	case *syntax.Lit:
		return bareLit(x.Value, api)
	case *syntax.SglQuoted:
		return !x.Dollar
	case *syntax.DblQuoted:
		if x.Dollar {
			return false
		}
		for _, q := range x.Parts {
			if _, ok := q.(*syntax.Lit); !ok {
				return false
			}
		}
		return true
	}
	return false
}

// apiPlaceholders are the path segments gh api fills in itself.
var apiPlaceholders = map[string]bool{"{owner}": true, "{repo}": true, "{branch}": true}

// bareLit reports whether unquoted text passes as it stands: no glob,
// tilde, escape, expansion or zsh =cmd, and no brace except a whole
// {owner}, {repo} or {branch} path segment of gh api's.
func bareLit(v string, api bool) bool {
	if strings.HasPrefix(v, "=") || strings.HasPrefix(v, "~") {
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
	if !strings.ContainsAny(v, "{}") {
		return true
	}
	if !api {
		return false
	}
	for _, seg := range strings.Split(v, "/") {
		if strings.ContainsAny(seg, "{}") && !apiPlaceholders[seg] {
			return false
		}
	}
	return true
}
