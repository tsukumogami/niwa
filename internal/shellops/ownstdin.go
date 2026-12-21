package shellops

import "mvdan.cc/sh/v3/syntax"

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
// here-document or here-string gives its text, a file (< or <>) or another
// descriptor (<&N) text the walker can't know, <&- nothing, and <&0 leaves
// the input as it is. Only a redirect on standard input counts (no number,
// or 0): a here-document, here-string or file on another descriptor (3<<<x,
// 4<<EOF, {fd}<x) is open on that descriptor, and the command reads it only
// through <&3 or /dev/fd/3, which are read as text the walker can't know.
//
// zsh, with its MULTIOS option on as it is by default, reads every input
// redirect in turn, and a pipe into the command is one of them: cat bar |
// sort <foo is cat bar foo | sort. So under zsh's grammar a command with two
// or more inputs reads their texts joined in order when each is known, and
// text the walker can't know otherwise, with the known inputs' text kept in
// known for the reader to read too. The joined text holds every command
// each input does, so it is never narrower than the last input alone either,
// which is what zsh reads with MULTIOS off.
func (c *classifier) stmtStdin(s *syntax.Stmt, sc *scope, in *stdin) *stdin {
	var inputs []*stdin
	if in != nil {
		inputs = append(inputs, in)
	}
	last, redirected := in, false
	for _, r := range s.Redirs {
		stdinFd := r.N == nil || r.N.Value == "0"
		var next *stdin
		switch r.Op {
		case syntax.RdrInOut:
			if stdinFd {
				next = &stdin{literal: false}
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
		case syntax.RdrIn:
			if stdinFd {
				next = &stdin{literal: false}
			}
		}
		if next == nil {
			continue
		}
		inputs = append(inputs, next)
		last, redirected = next, true
	}
	if !redirected || !readOwnStdin || !c.zsh || len(inputs) < 2 {
		return last
	}
	joined := &stdin{literal: true}
	for _, x := range inputs {
		joined.literal = joined.literal && x.literal
		joined.text += x.text
		if x.literal {
			joined.known += x.text
		} else {
			joined.known += x.known
		}
		joined.findPaths = append(joined.findPaths, x.findPaths...)
	}
	if joined.literal {
		joined.known = ""
	} else {
		// Text the walker can't know stands with the known inputs: the
		// reader flags it and reads the known text as well.
		joined.text = ""
	}
	return joined
}

// readsHeredoc reports whether s has a here-document or here-string.
func readsHeredoc(s *syntax.Stmt) bool {
	for _, r := range s.Redirs {
		switch {
		case (r.Op == syntax.Hdoc || r.Op == syntax.DashHdoc) && r.Hdoc != nil:
			return true
		case r.Op == syntax.WordHdoc && r.Word != nil:
			return true
		}
	}
	return false
}
