package shellops

import (
	"path"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// $PWD in a path on the line itself. As homevar.go reads $HOME, this file
// reads a plain $PWD or ${PWD}, quoted or not, as the directory the walker
// follows in two places only, a redirect target and an operand of a command
// that writes (one find, fd or xargs runs among them), and in each it adds a
// write target beside what the walk already recorded. It never changes or
// removes an operation, and adds no unresolved one, so everywhere else $PWD
// is a run-time word as before. The directory a cd, env -C or sudo -D moves
// to is the exception: the move follows the path $PWD names (noteFilled). A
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
	if depth > 0 || via != "" || c.probing && !c.bodyProbe {
		return false
	}
	_, ok := c.pwdDir(sc)
	return ok
}

// pwdRelative reports whether $PWD in a path of the statement being walked
// is read as the relative path at that point: pwdReadable doesn't hold, but
// PWD still holds the shell's directory.
func (c *classifier) pwdRelative(sc *scope, depth int, via string) bool {
	return (!c.probing || c.bodyProbe) && !c.pwdReadable(sc, depth, via) && c.pwdSame(sc)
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

// keepFilledNameIn records w, a write the sub-classifier of pwdWrites or
// homeWrites read, when it names an input in a directory (WriteTarget.NameIn)
// and the filled-in variable made the input or the directory an absolute
// path, and reports whether w was such a write. It is kept whole, as the sub
// read it: its Path is what the command reads, not what it writes, so find
// "$HOME" -exec cp {} out/ \; writes in out, not in the home directory. One
// whose input or directory still holds a word known only at run time (the
// other variable of the two, which that sub didn't fill in) is left to the
// walk's own reading, which saw both unknown.
func (c *classifier) keepFilledNameIn(w WriteTarget, via string, home bool) bool {
	if w.NameIn == "" {
		return false
	}
	if strings.Contains(w.Path, NonLiteral) || strings.Contains(w.NameIn, NonLiteral) {
		return true
	}
	if path.IsAbs(w.Path) || path.IsAbs(w.NameIn) {
		w.Via, w.HomeVar = via, home
		c.writes = append(c.writes, w)
	}
	return true
}

// addPWDWrite records a write target $PWD gave.
func (c *classifier) addPWDWrite(p, dir, via string) {
	c.writes = append(c.writes, WriteTarget{Path: p, Dir: dir, Via: via, Fate: c.fate})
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

// withVars runs read with $PWD read as the directory where pwd is set, and
// $HOME as the home directory where home is set.
func (c *classifier) withVars(pwd, home bool, read func()) {
	if pwd {
		inner := read
		read = func() { c.withPWD(inner) }
	}
	if home {
		inner := read
		read = func() { c.withHome(inner) }
	}
	read()
}

// runsFilled reports a lead whose command pwdWrites and homeWrites read with
// both $PWD and $HOME filled in, where the walker reads each: find, fd and
// xargs. With one of them left a word known only at run time, find "$HOME"
// -exec cp {} "$PWD"/x/ \; would copy into a directory nobody knows, which
// find's own reading counts as a write anywhere under where it starts.
func runsFilled(lead string) bool {
	switch lead {
	case "find", "gfind", "fd", "fdfind", "xargs", "gxargs":
		return true
	}
	return false
}

// noteFilled sets filled on each word of argv that holds a plain $PWD or
// $HOME the walker reads (pwdReadable, and home from homeReadable) and is
// literal with them filled in. The shell fills them in before the command
// runs, so env -C "$PWD"/x and sudo -D "$HOME"/x move where cd "$PWD"/x and
// cd "$HOME"/x do (chdirOpt).
func (c *classifier) noteFilled(argv []arg, call *syntax.CallExpr, sc *scope, depth int, via string, home bool) {
	pwd := usesVar("PWD", call.Args...) && c.pwdReadable(sc, depth, via)
	home = home && usesHome(call.Args...)
	if !pwd && !home {
		return
	}
	var filled []arg
	c.withVars(pwd, home, func() { filled = c.evalArgs(call.Args, sc) })
	if len(filled) != len(argv) {
		return
	}
	for i, a := range filled {
		if a.literal && !argv[i].literal {
			argv[i].filled = a.val
		}
	}
}

// pwdWrites records the files a command writes when its operands are read
// with $PWD filled in, as homeWrites does for $HOME: the command is read in
// a sub-classifier, from which only the absolute write targets are kept, and
// its absolute glob operands are recorded for the gate to expand. A program
// wrapper (env, sudo, nohup, nice), and find, fd or xargs with the command they
// run, are read the same way, since the shell fills in $PWD before they run:
// env rm -f "$PWD"/x writes the directory's x, as rm -f "$PWD"/x does,
// whatever directory env -C moves to, and so does xargs rm -f "$PWD"/x.
func (c *classifier) pwdWrites(call *syntax.CallExpr, sc *scope, depth int, via string) {
	argv := c.pwdArgs(call, sc)
	if len(argv) == 0 || !argv[0].literal {
		return
	}
	lead := foldName(path.Base(argv[0].val))
	if !homeWriter(lead) && !isWrapper(lead) {
		return
	}
	home := runsFilled(lead) && usesHome(call.Args...) && c.homeReadable(sc, depth, via, call.Assigns)
	sub := run(c.opts, c, func(sub *classifier) {
		sub.zsh = c.zsh
		var args []arg
		sub.withVars(true, home, func() { args = builtinTarget(sub.evalArgs(call.Args, sc)) })
		if len(args) > 0 {
			sub.dispatch(args, nil, sub.copy(sc), depth, via, nil)
		}
	})
	c.absorb(sub)
	c.keepReads(sub)
	for _, w := range sub.writes {
		if c.keepFilledNameIn(w, via, false) {
			continue
		}
		if path.IsAbs(w.Path) {
			fate := c.fate
			c.fate = w.Fate
			c.addPWDWrite(w.Path, sc.dirOrEmpty(), via)
			c.fate = fate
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
	lastOnly, dest := base == "cp" || base == "gcp" || base == "install", copyDest(argv)
	fate, globs := c.fate, patterns(argv)
	defer func() { c.fate = fate }()
	for i, p := range globs {
		if i == 0 || p == "" || !path.IsAbs(p) || lastOnly && i != len(argv)-1 && i != dest {
			continue
		}
		c.fate = FateOf(words(argv), globs, i)
		c.addPWDWrite(p, sc.dirOrEmpty(), via)
	}
}
