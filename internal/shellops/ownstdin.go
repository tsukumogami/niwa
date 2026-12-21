package shellops

import (
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// readOwnStdin turns on reading a statement's standard input with
// stmtStdin where it was read before as the last input redirect alone
// (walkStmt), tee's pipe input (procSubstInput) and cat's first
// here-document (pipeOutput). It is a variable only so the differential
// test can read lines as they were read before.
var readOwnStdin = true

// stmtStdin is the standard input of statement s's command after s's own
// redirects, given in, what a pipe or the enclosing command feeds it (nil
// for none).
//
// In bash the last input redirect is what the command reads: a
// here-document or here-string gives its text, /dev/null empty text
// (fileInput), any other file (< or <>) or another descriptor (<&N) text
// the walker can't know, <&- nothing, and <&0 leaves
// the input as it is. Only a redirect on standard input counts (onStdin: no
// number, a number whose value is 0, or outside bash's own text two or more
// digits): a here-document, here-string or file on another descriptor
// (3<<<x, 4<<EOF, {fd}<x) is open on that descriptor, and the command reads
// it only through <&3 or /dev/fd/3, which are read as text the walker can't
// know. Where a number of two or more digits is standard input in one shell
// that may parse the text and not in another, the input so far and the
// redirect's are read joined.
//
// zsh, with its MULTIOS option on as it is by default, reads every input
// redirect in turn, and a pipe into the command is one of them: cat bar |
// sort <foo is cat bar foo | sort. So under zsh's grammar a command with two
// or more inputs reads their texts joined in order when each is known, and
// text the walker can't know otherwise, with the known inputs' text kept in
// known for the reader to read too. The joined text holds every command
// each input does, so it is never narrower than the last input alone either,
// which is what zsh reads with MULTIOS off.
//
// The pipe is a redirect of the command it feeds alone. When that is a
// group, loop or subshell, the pipe joins the compound's own input
// redirects (echo a | { cat; } <<<b), and a command inside the body starts
// with its own redirect list: an input redirect there replaces the input
// it inherits, as in bash (stdin.body), so ls | while read f; do sh
// <<<'echo ok'; done reads only the here-string.
func (c *classifier) stmtStdin(s *syntax.Stmt, sc *scope, in *stdin) *stdin {
	var inputs []*stdin
	if in != nil && !in.body {
		inputs = append(inputs, in)
	}
	last, redirected := in, false
	for _, r := range s.Redirs {
		stdinFd, maybe := onStdin(r, c.zsh, c.bash)
		stdinFd = stdinFd || maybe
		var next *stdin
		switch r.Op {
		case syntax.RdrInOut, syntax.RdrIn:
			if stdinFd {
				next = c.fileInput(r.Word, sc)
			}
		case syntax.DplIn:
			if stdinFd && r.Word != nil {
				switch v, info := c.wordValue(r.Word, sc); {
				case info.literal && v == "-":
					next = &stdin{literal: true}
				case info.literal && v == "0":
				default:
					next = &stdin{literal: false}
				}
			}
		case syntax.Hdoc, syntax.DashHdoc:
			switch {
			case !stdinFd:
			case r.Hdoc != nil:
				v, info := c.heredocValue(r)
				next = &stdin{text: v, literal: info.literal}
			default:
				next = &stdin{text: "", literal: true}
			}
		case syntax.WordHdoc:
			if stdinFd && r.Word != nil {
				v, info := c.wordValue(r.Word, sc)
				next = &stdin{text: v + "\n", literal: info.literal}
			}
		}
		if next == nil {
			continue
		}
		inputs = append(inputs, next)
		switch {
		case !maybe || c.zsh:
		case last != nil:
			// On standard input in one shell and on its own descriptor in
			// another: read as both, the input so far and this one joined.
			next = c.joinInputs([]*stdin{last, next})
		default:
			// With nothing before it, the input so far is the one the
			// command inherited.
			marked := *next
			marked.inherited = true
			next = &marked
		}
		last, redirected = next, true
	}
	if !redirected || !readOwnStdin || !c.zsh || len(inputs) < 2 {
		return last
	}
	return c.joinInputs(inputs)
}

// fileInput is what a command reads from the file w names on standard
// input (< or <>): /dev/null, named literally, is empty text, which holds
// no command; any other file is text the walker can't know.
func (c *classifier) fileInput(w *syntax.Word, sc *scope) *stdin {
	if w != nil {
		if v, info := c.wordValue(w, sc); info.literal && v == "/dev/null" {
			return &stdin{literal: true}
		}
	}
	return &stdin{literal: false}
}

// joinInputs is the text of inputs read in turn: joined when each is
// known, and otherwise text the walker can't know, with the known inputs'
// text kept in known for the reader to read too.
func (c *classifier) joinInputs(inputs []*stdin) *stdin {
	// The joined text is built again for every stage that reads this one's
	// output, and a pipe of such stages makes each longer than the last, so
	// it is charged to the expansion budget (see grow): past it the walk
	// stops and the line is unresolved for the limit.
	n := 0
	for _, x := range inputs {
		n += len(x.text) + len(x.known)
	}
	if c.tripped || !c.grow(0, n) {
		return &stdin{literal: false}
	}
	joined := &stdin{literal: true}
	for _, x := range inputs {
		joined.literal = joined.literal && x.literal
		joined.inherited = joined.inherited || x.inherited
		// Input an earlier command may have read part of (restOf) is
		// still only partly known once joined: the reader counts it
		// unresolved as well.
		joined.partial = joined.partial || x.partial
		joined.findPaths = append(joined.findPaths, x.findPaths...)
	}
	// Built once, in one buffer: a command with thousands of here-strings
	// would otherwise copy the text so far for each one.
	var b strings.Builder
	b.Grow(n)
	for _, x := range inputs {
		switch {
		case x.literal:
			b.WriteString(x.text)
		case !joined.literal:
			b.WriteString(x.known)
		}
	}
	if joined.literal {
		joined.text = b.String()
	} else {
		// Text the walker can't know stands with the known inputs: the
		// reader flags it and reads the known text as well.
		joined.known = b.String()
	}
	return joined
}

// onStdin reports whether redirect r is on standard input (on), or is in
// one shell that may parse it and isn't in another (maybe). It is on with
// no number, or a number whose value is 0 (0, 00, 000). A number of two or
// more digits is another descriptor in bash alone: zsh, dash, ash, posh
// and mksh take one digit before a redirect, so 10<<<x is the word 10 and
// a here-string on standard input (that word as an argument isn't
// modelled). So it is on under zsh's grammar, off in text bash itself
// parses (bash), and maybe anywhere else: sh is bash on some hosts and
// dash on others, and a shell the walker can't name could be either. A
// {fd} name is another descriptor.
func onStdin(r *syntax.Redirect, zsh, bash bool) (on, maybe bool) {
	if r.N == nil {
		return true, false
	}
	v := r.N.Value
	switch {
	case v == "" || strings.Trim(v, "0123456789") != "":
		return false, false
	case strings.Trim(v, "0") == "":
		return true, false
	case len(v) < 2 || bash:
		return false, false
	case zsh:
		return true, false
	}
	return false, true
}

// readsHeredoc reports whether s has a here-document or here-string that
// may be on standard input (onStdin).
func readsHeredoc(s *syntax.Stmt, zsh, bash bool) bool {
	for _, r := range s.Redirs {
		on, maybe := onStdin(r, zsh, bash)
		switch {
		case !on && !maybe:
		case (r.Op == syntax.Hdoc || r.Op == syntax.DashHdoc) && r.Hdoc != nil:
			return true
		case r.Op == syntax.WordHdoc && r.Word != nil:
			return true
		}
	}
	return false
}
