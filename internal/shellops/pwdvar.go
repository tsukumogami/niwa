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
// runs. A PWD= prefix on the command doesn't stop it: the shell expands the
// command's words and redirects before the prefix takes effect.
//
// Where it doesn't apply but $PWD still holds the shell's directory (no
// PWD= assignment the walker can't read, nothing unseen written), $PWD is
// read as the relative path at the same point instead: "$PWD"/rest and
// ${PWD}/rest as rest, "$PWD" as ., in a function body or trap handler,
// after a cd or a sourced file the walker can't follow, after cd -, and in
// text eval or a shell runs (pwdRelative). The path then gets whatever the
// walker's reading of a relative path there gives, and a redirect or a
// writer's operand records it as the same relative path written out would.
// Only a word that starts with $PWD, alone or before a /, is read so
// (pwdShaped): ${PWD}x and x$PWD stay run-time words. After PWD=value,
// $PWD is that value, as any other variable's. $OLDPWD is never read: the
// walker doesn't keep the directory a cd left.

// pwdMark is the stand-in pwdShaped reads $PWD as, to find where in a word
// it lands. \x01 is a byte no path on a command line holds.
const pwdMark = "/\x01pwd"

// pwdDir is the directory $PWD names in sc, when it can be read.
func (c *classifier) pwdDir(sc *scope) (string, bool) {
	if sc == nil || !sc.dirKnown || sc.pwdWritten && !sc.pwdReset || sc.sourced != "" || c.pwdUnsure || !path.IsAbs(sc.dir) {
		return "", false
	}
	return path.Clean(sc.dir), true
}

// pwdValue is what $PWD reads as under withPWD (paramValue): the directory,
// or pwdAs where withPWDAs set it and PWD still holds the shell's
// directory (pwdSame).
func (c *classifier) pwdValue(sc *scope) (string, bool) {
	if c.pwdAs == "" {
		return c.pwdDir(sc)
	}
	if !c.pwdSame(sc) {
		return "", false
	}
	return c.pwdAs, true
}

// pwdStandIn reports whether x read as pwdAs: the path is then the one the
// line spells out with $PWD as ., not a value an assignment gave it.
func (c *classifier) pwdStandIn(x *syntax.ParamExp) bool {
	return c.readPWD && c.pwdAs != "" && x.Param != nil && x.Param.Value == "PWD"
}

// pwdSame reports whether $PWD in sc still holds the shell's directory,
// wherever that is: the line hasn't written PWD (or wrote it only in a
// function body's caller, pwdLater), and nothing wrote a name the walker
// can't see.
func (c *classifier) pwdSame(sc *scope) bool {
	return sc != nil && (!sc.pwdWritten || sc.pwdLater || sc.pwdReset) && !c.pwdUnsure
}

// pwdReadable reports whether $PWD in a path of the statement being walked
// is the directory the walker follows: the statement is the line's own, not
// text a command runs, and pwdDir can read it.
func (c *classifier) pwdReadable(sc *scope, depth int, via string) bool {
	if depth > 0 || via != "" || c.probing {
		return false
	}
	_, ok := c.pwdDir(sc)
	return ok
}

// pwdRelative reports whether $PWD in a path of the statement being walked
// is read as the relative path at that point: pwdReadable doesn't hold, but
// PWD still holds the shell's directory.
func (c *classifier) pwdRelative(sc *scope, depth int, via string) bool {
	return !c.probing && !c.pwdReadable(sc, depth, via) && c.pwdSame(sc)
}

// pwdShaped reports whether every $PWD in words starts the word it lands
// in, alone or before a /, so reading it as . gives the relative path the
// shell names.
func (c *classifier) pwdShaped(words []*syntax.Word, sc *scope) bool {
	ok := true
	c.withPWDAs(pwdMark, func() {
		for _, a := range c.evalArgs(words, sc) {
			if n := strings.Count(a.val, "\x01"); n > 1 || n == 1 && a.val != pwdMark && !strings.HasPrefix(a.val, pwdMark+"/") {
				ok = false
			}
		}
	})
	return ok
}

// pwdRelWord reports whether the redirect target w is read with $PWD as .
// (pwdRelative, pwdShaped).
func (c *classifier) pwdRelWord(w *syntax.Word, sc *scope, depth int, via string) bool {
	return w != nil && usesVar("PWD", w) && c.pwdRelative(sc, depth, via) && c.pwdShaped([]*syntax.Word{w}, sc)
}

// asRelative runs read with $PWD read as . when rel is set, and as before
// otherwise.
func (c *classifier) asRelative(rel bool, read func()) {
	if !rel {
		read()
		return
	}
	c.withPWDAs(".", read)
}

// withPWD runs read with $PWD read as the directory (paramValue).
func (c *classifier) withPWD(read func()) {
	c.withPWDAs("", read)
}

// withPWDAs runs read with $PWD read as as, or as the directory when as is
// empty (pwdValue).
func (c *classifier) withPWDAs(as string, read func()) {
	outer, outerAs := c.readPWD, c.pwdAs
	c.readPWD, c.pwdAs = true, as
	read()
	c.readPWD, c.pwdAs = outer, outerAs
}

// pwdArgs evaluates a call's words with $PWD read, and strips the
// precommands builtinTarget does.
func (c *classifier) pwdArgs(call *syntax.CallExpr, sc *scope) (argv []arg) {
	c.withPWD(func() { argv = builtinTarget(c.evalArgs(call.Args, sc)) })
	return argv
}

// isWrapper reports whether base is a program wrapper the walker reads the
// command of (wrappers). builtin and command are stripped before this.
func isWrapper(base string) bool {
	_, ok := wrappers[base]
	return ok
}

// addPWDWrite records a write target $PWD gave.
func (c *classifier) addPWDWrite(p, dir, via string) {
	c.writes = append(c.writes, WriteTarget{Path: p, Dir: dir, Via: via})
}

// pwdRedirect records the file a redirect of s writes when its name holds
// $PWD: the path, or for a glob the pattern, in redirectGlobs.
func (c *classifier) pwdRedirect(w *syntax.Word, sc *scope, depth int, via string) {
	if !usesVar("PWD", w) || !c.pwdReadable(sc, depth, via) {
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

// pwdRelCall reports whether a call's words are read with $PWD as .
// (pwdRelative, pwdShaped): the command is then walked as the same command
// with the relative path written out, a write, a glob, a cd or a script it
// runs alike.
func (c *classifier) pwdRelCall(call *syntax.CallExpr, sc *scope, depth int, via string) bool {
	return usesVar("PWD", call.Args...) && c.pwdRelative(sc, depth, via) && c.pwdShaped(call.Args, sc)
}

// notePWDAbs sets pwdAbs on each word of argv that starts with $PWD, where
// the walker reads the directory and every $PWD starts its word
// (pwdShaped): cp "$PWD"/merge-exec.sh "$D"/ copies the script that a run
// of merge-exec.sh names, as cp ./merge-exec.sh "$D"/ does.
func (c *classifier) notePWDAbs(argv []arg, call *syntax.CallExpr, sc *scope, depth int, via string) {
	if !usesVar("PWD", call.Args...) || !c.pwdReadable(sc, depth, via) || !c.pwdShaped(call.Args, sc) {
		return
	}
	var abs []arg
	c.withPWD(func() { abs = c.evalArgs(call.Args, sc) })
	if len(abs) != len(argv) {
		return
	}
	for i, a := range abs {
		if a.literal && !argv[i].literal && path.IsAbs(a.val) {
			argv[i].pwdAbs = path.Clean(a.val)
		}
	}
}

// pwdWrites records the files a command writes when its operands are read
// with $PWD filled in, as homeWrites does for $HOME: the command is read in
// a sub-classifier, from which only the absolute write targets are kept, and
// its absolute glob operands are recorded for the gate to expand. A program
// wrapper (env, sudo, nohup, nice) is read the same way, since the shell
// fills in $PWD before the wrapper runs: env rm -f "$PWD"/x writes the
// directory's x, as rm -f "$PWD"/x does, whatever directory env -C moves to.
func (c *classifier) pwdWrites(call *syntax.CallExpr, sc *scope, depth int, via string) {
	argv := c.pwdArgs(call, sc)
	if len(argv) == 0 || !argv[0].literal {
		return
	}
	if lead := foldName(path.Base(argv[0].val)); !homeWriter(lead, argv[1:]) && !isWrapper(lead) {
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
