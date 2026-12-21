package shellops

import (
	"path"

	"mvdan.cc/sh/v3/syntax"
)

// readProcSubstInput turns on giving a process substitution's commands the
// standard input they read (procSubstInput). It is a variable only so the
// differential test can read lines as they were read before.
var readProcSubstInput = true

// zshQualifierUnread turns on reading a zsh glob word whose qualifier runs
// code as unresolved (globQualifiers). A variable for the same reason.
var zshQualifierUnread = true

// procSubstInput is the standard input of the commands in process
// substitution p, a word of statement s whose own standard input is in.
//
// An output substitution, >(...), reads what s writes into it. As the
// target of a standard output redirect (>, >>, >|, &>, >&) that is what s
// writes, read as pipeOutput reads a pipeline's left side, so
// echo "$Y" > >(sh) reads as echo "$Y" | sh does. As tee's operand it is
// what tee reads: in, or its own input redirect (stmtStdin). Anywhere else (standard error, another descriptor, a
// file operand such as cp x >(sh)) it is text the walker can't know.
//
// An input substitution, <(...) or zsh's =(...), runs with the shell's
// standard input, which is s's own: in echo ... | cat <(sh), sh reads the
// pipe.
func (c *classifier) procSubstInput(s *syntax.Stmt, p *syntax.ProcSubst, sc *scope, in *stdin) *stdin {
	if p.Op != syntax.CmdOut {
		return in
	}
	for _, r := range s.Redirs {
		if r.Word == nil || !holdsNode(r.Word, p) {
			continue
		}
		if (r.N == nil || r.N.Value == "1") && writesStdout(r.Op) {
			return c.pipeOutput(s, sc, in)
		}
		return &stdin{literal: false}
	}
	if call, ok := s.Cmd.(*syntax.CallExpr); ok && len(call.Args) > 0 {
		args := call.Args
		for len(args) > 0 && prefixWords[args[0].Lit()] {
			args = args[1:]
		}
		if len(args) > 0 && foldName(path.Base(args[0].Lit())) == "tee" {
			if !readOwnStdin {
				return in
			}
			// tee reads its own input redirect, if it has one.
			return c.stmtStdin(s, sc, in)
		}
	}
	return &stdin{literal: false}
}

// writesStdout reports whether a redirect with op, on standard output,
// sends that output to its target. <> opens the target for reading too and
// is left out: on standard output it is an unusual line, and its target
// counts as unknown text.
func writesStdout(op syntax.RedirOperator) bool {
	switch op {
	case syntax.RdrOut, syntax.AppOut, syntax.RdrClob, syntax.AppClob, syntax.RdrAll, syntax.AppAll,
		syntax.RdrAllClob, syntax.AppAllClob, syntax.DplOut:
		return true
	}
	return false
}

// holdsNode reports whether p is one of w's parts. A process substitution
// is always a part of the word itself: inside quotes it is plain text.
func holdsNode(w *syntax.Word, p *syntax.ProcSubst) bool {
	for _, part := range w.Parts {
		if part == syntax.WordPart(p) {
			return true
		}
	}
	return false
}
