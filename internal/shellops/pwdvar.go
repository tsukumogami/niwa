package shellops

import (
	"path"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// $PWD in a path on the line itself. As homevar.go reads $HOME, this file
// reads a plain $PWD or ${PWD}, quoted or not, as the directory the walker
// follows in two places only, a redirect target and an operand of a command
// that writes, and in each it adds a write target beside what the walk
// already recorded. It never changes or removes an operation, and adds no
// unresolved one, so everywhere else $PWD is a run-time word as before. A
// target it adds is an ordinary path: the gate checks it as the same path
// written out, which a role's writes entry doesn't lift, since $PWD is no
// fixed word.
//
// It applies under the condition ~+ already reads the directory under (the
// walker knows it and the line hasn't written PWD), and also only where
// nothing since the last move the walker followed may have moved the shell
// (a sourced file, eval or trap text), nothing wrote a name the walker can't
// see (pwdUnsure), and the statement is the line's own, not text a command
// runs. $OLDPWD is never read: the walker doesn't keep the directory a cd
// left.

// pwdDir is the directory $PWD names in sc, when it can be read.
func (c *classifier) pwdDir(sc *scope) (string, bool) {
	if sc == nil || !sc.dirKnown || sc.pwdWritten || sc.sourced != "" || c.pwdUnsure || !path.IsAbs(sc.dir) {
		return "", false
	}
	return path.Clean(sc.dir), true
}

// pwdReadable reports whether $PWD in a path of the statement being walked
// is the directory the walker follows: the statement is the line's own, not
// text a command runs, there is no PWD= prefix on the command itself
// (assigns), and pwdDir can read it.
func (c *classifier) pwdReadable(sc *scope, depth int, via string, assigns []*syntax.Assign) bool {
	if depth > 0 || via != "" || c.probing {
		return false
	}
	for _, a := range assigns {
		if a.Name != nil && a.Name.Value == "PWD" {
			return false
		}
	}
	_, ok := c.pwdDir(sc)
	return ok
}

// withPWD runs read with $PWD read as the directory (paramValue).
func (c *classifier) withPWD(read func()) {
	outer := c.readPWD
	c.readPWD = true
	read()
	c.readPWD = outer
}

// pwdArgs evaluates a call's words with $PWD read, and strips the
// precommands builtinTarget does.
func (c *classifier) pwdArgs(call *syntax.CallExpr, sc *scope) (argv []arg) {
	c.withPWD(func() { argv = builtinTarget(c.evalArgs(call.Args, sc)) })
	return argv
}

// addPWDWrite records a write target $PWD gave.
func (c *classifier) addPWDWrite(p, dir, via string) {
	c.writes = append(c.writes, WriteTarget{Path: p, Dir: dir, Via: via})
}

// pwdRedirect records the file a redirect of s writes when its name holds
// $PWD: the path, or for a glob the pattern, in redirectGlobs.
func (c *classifier) pwdRedirect(w *syntax.Word, s *syntax.Stmt, sc *scope, depth int, via string) {
	var assigns []*syntax.Assign
	if call, ok := s.Cmd.(*syntax.CallExpr); ok {
		assigns = call.Assigns
	}
	if !usesVar("PWD", w) || !c.pwdReadable(sc, depth, via, assigns) {
		return
	}
	c.withPWD(func() {
		v, info := c.wordValue(w, sc)
		switch {
		case info.literal && path.IsAbs(v):
			c.addPWDWrite(v, sc.dirOrEmpty(), via)
		case info.glob:
			for _, a := range c.evalArgs([]*syntax.Word{w}, sc) {
				if a.glob && path.IsAbs(a.val) && !strings.Contains(a.val, NonLiteral) {
					c.redirectGlobs = append(c.redirectGlobs, WriteTarget{Path: a.pattern(), Dir: sc.dirOrEmpty(), Via: via})
				}
			}
		}
	})
}

// pwdWrites records the files a command writes when its operands are read
// with $PWD filled in, as homeWrites does for $HOME: the command is read in
// a sub-classifier, from which only the absolute write targets are kept, and
// its absolute glob operands are recorded for the gate to expand.
func (c *classifier) pwdWrites(call *syntax.CallExpr, sc *scope, depth int, via string) {
	argv := c.pwdArgs(call, sc)
	if len(argv) == 0 || !argv[0].literal || !homeWriter(foldName(path.Base(argv[0].val)), argv[1:]) {
		return
	}
	sub := run(c.opts, c, func(sub *classifier) {
		sub.zsh = c.zsh
		if args := sub.pwdArgs(call, sc); len(args) > 0 {
			sub.dispatch(args, nil, sub.copy(sc), depth, via, nil)
		}
	})
	c.absorb(sub)
	for _, w := range sub.writes {
		if path.IsAbs(w.Path) {
			c.addPWDWrite(w.Path, sc.dirOrEmpty(), via)
		}
	}
	// An in-place editor's glob operands are glob targets (addEditWrite).
	for _, w := range sub.redirectGlobs {
		if path.IsAbs(w.Path) {
			c.redirectGlobs = append(c.redirectGlobs, WriteTarget{Path: w.Path, Dir: sc.dirOrEmpty(), Via: via})
		}
	}
	base := foldName(path.Base(argv[0].val))
	if !writers[base] || base == "dd" {
		return
	}
	lastOnly := base == "cp" || base == "gcp" || base == "install"
	for i, p := range patterns(argv) {
		if i == 0 || p == "" || !path.IsAbs(p) || lastOnly && i != len(argv)-1 {
			continue
		}
		c.addPWDWrite(p, sc.dirOrEmpty(), via)
	}
}
