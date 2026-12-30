package shellops

import (
	"path"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// $HOME in a path on the line itself. An expansion the line gave no value is
// a run-time word everywhere, $HOME included: text a shell or another program
// runs (eval, sh -c, a trap, EDITOR) must read it so, since a word filled in
// there loses the unresolved verdict an unknown one gets. A path the line
// itself writes or moves to is different: filled in, it can only name one
// more file. So this file reads $HOME and ${HOME} as the home directory in
// three places only, a redirect target, an operand of a command that writes
// (one find, fd or xargs runs among them), and the directory of a cd, pushd,
// env -C or sudo -D (noteFilled), and in each it adds a write target
// beside what the walk already recorded. It never changes or removes an
// operation, and it adds no unresolved one of its own; the second reading
// counts towards the limits on a line's size, though, so a very long line may
// reach one sooner.
//
// Once the line may have changed HOME (homeReadable), nothing here applies,
// and $HOME is any other variable.

// plainName is the name a plain $NAME or ${NAME} expands, with no operator,
// index, flag or modifier.
func plainName(p *syntax.ParamExp) (string, bool) {
	if p.Param == nil || p.Excl || p.Length || p.Width || p.IsSet || p.Flags != nil ||
		p.Index != nil || p.Slice != nil || p.Repl != nil || p.Names != 0 || p.Exp != nil || len(p.Modifiers) > 0 ||
		zshPrefixed(p) {
		return "", false
	}
	return p.Param.Value, true
}

// isHome reports a plain $HOME or ${HOME}, or one alone in double quotes.
func isHome(p syntax.WordPart) bool {
	return isVar(p, "HOME")
}

// isVar reports a plain $name or ${name}, or one alone in double quotes.
func isVar(p syntax.WordPart, name string) bool {
	if q, ok := p.(*syntax.DblQuoted); ok && !q.Dollar && len(q.Parts) == 1 {
		p = q.Parts[0]
	}
	x, ok := p.(*syntax.ParamExp)
	if !ok {
		return false
	}
	n, plain := plainName(x)
	return plain && n == name
}

// usesHome reports whether a word holds a plain $HOME, quoted or not.
func usesHome(words ...*syntax.Word) bool {
	return usesVar("HOME", words...)
}

// usesVar reports whether a word holds a plain $name, quoted or not.
func usesVar(name string, words ...*syntax.Word) bool {
	for _, w := range words {
		for _, p := range w.Parts {
			if isVar(p, name) {
				return true
			}
			if q, ok := p.(*syntax.DblQuoted); ok {
				for _, in := range q.Parts {
					if isVar(in, name) {
						return true
					}
				}
			}
		}
	}
	return false
}

// namesVar reports whether anything in n is a plain $name.
func namesVar(name string, n syntax.Node) bool {
	found := false
	syntax.Walk(n, func(n syntax.Node) bool {
		if x, ok := n.(*syntax.ParamExp); ok && !found {
			v, plain := plainName(x)
			found = plain && v == name
		}
		return !found
	})
	return found
}

// homeReadable reports whether $HOME in a path of the statement being walked
// is the home directory: the statement is the line's own (a $( ), a subshell
// or a group on it included), not text a command runs, and nothing on the
// line so far may have changed HOME, a HOME= prefix on the command itself
// (assigns) among them.
func (c *classifier) homeReadable(sc *scope, depth int, via string, assigns []*syntax.Assign) bool {
	if depth > 0 || via != "" || c.probing && !c.bodyProbe || c.homeUnsure || sc.homeWritten {
		return false
	}
	for _, a := range assigns {
		if a.Name != nil && a.Name.Value == "HOME" {
			return false
		}
	}
	_, ok := c.homeDir(sc)
	return ok
}

// withHome runs read with $HOME read as the home directory (paramValue).
func (c *classifier) withHome(read func()) {
	outer := c.readHome
	c.readHome = true
	read()
	c.readHome = outer
}

// homeArgs evaluates a call's words with $HOME read, and strips the
// precommands builtinTarget does.
func (c *classifier) homeArgs(call *syntax.CallExpr, sc *scope) (argv []arg) {
	c.withHome(func() { argv = builtinTarget(c.evalArgs(call.Args, sc)) })
	return argv
}

// homeRedirect records the file a redirect of s writes when its name holds
// $HOME. A name that is still a glob pattern with $HOME filled in is
// recorded in redirectGlobs, as braceRedirect records one without $HOME, for
// the gate to expand.
func (c *classifier) homeRedirect(w *syntax.Word, s *syntax.Stmt, sc *scope, depth int, via string) {
	var assigns []*syntax.Assign
	if call, ok := s.Cmd.(*syntax.CallExpr); ok {
		assigns = call.Assigns
	}
	if !usesHome(w) || !c.homeReadable(sc, depth, via, assigns) {
		return
	}
	c.withHome(func() {
		v, info := c.wordValue(w, sc)
		switch {
		case info.literal && path.IsAbs(v):
			c.addHomeWrite(v, sc.dirOrEmpty(), via)
		case info.glob:
			for _, a := range c.evalArgs([]*syntax.Word{w}, sc) {
				if a.glob && !a.tilde && path.IsAbs(a.val) && !strings.Contains(a.val, NonLiteral) {
					c.redirectGlobs = append(c.redirectGlobs, WriteTarget{Path: a.pattern(), Dir: sc.dirOrEmpty(), Via: pickVia(via, a.via), HomeVar: true})
				}
			}
		}
	})
}

// addHomeWrite records a write target $HOME gave.
func (c *classifier) addHomeWrite(p, dir, via string) {
	c.writes = append(c.writes, WriteTarget{Path: p, Dir: dir, Via: via, HomeVar: true, Removes: c.removing, Fate: c.fate})
}

// homeWriter reports a command whose writes homeWrites reads, or one that
// prints a file (readers). find, fd and
// xargs count with the command they run: the shell fills in that command's
// words before they start, so find . -exec rm -f "$HOME"/x \; removes the
// home directory's x. A write that names an input in a directory
// (WriteTarget.NameIn) is kept whole (keepFilledNameIn).
func homeWriter(base string) bool {
	switch {
	case writers[base], base == "sed", base == "gsed", base == "gofmt", base == "rsync":
		return true
	case runsFilled(base):
		return true
	}
	if _, reads := readers[base]; reads {
		return true
	}
	switch interpreterFamily(base) {
	case "perl", "ruby", "awk": // edit their operands in place
		return true
	}
	return false
}

// homeWrites records the files a command writes when its operands are read
// with $HOME filled in. The command is read in a sub-classifier, from which
// only the absolute write targets are kept. A program wrapper (env, sudo,
// nohup, nice) is read the same way, as pwdWrites reads one: the shell fills
// in $HOME before the wrapper runs, so sudo rm -f "$HOME"/x removes the
// caller's x, as sudo rm -f ~/x does.
func (c *classifier) homeWrites(call *syntax.CallExpr, sc *scope, depth int, via string) {
	argv := c.homeArgs(call, sc)
	if len(argv) == 0 || !argv[0].literal {
		return
	}
	lead := foldName(path.Base(argv[0].val))
	if !homeWriter(lead) && !isWrapper(lead) {
		return
	}
	pwd := runsFilled(lead) && usesVar("PWD", call.Args...) && c.pwdReadable(sc, depth, via)
	sub := run(c.opts, c, func(sub *classifier) {
		sub.zsh = c.zsh
		var args []arg
		sub.withVars(pwd, true, func() { args = builtinTarget(sub.evalArgs(call.Args, sc)) })
		if len(args) > 0 {
			sub.dispatch(args, nil, sub.copy(sc), depth, via, nil)
		}
	})
	c.absorb(sub)
	c.keepReads(sub)
	prev, fate := c.removing, c.fate
	for _, w := range sub.writes {
		if c.keepFilledNameIn(w, via, true) {
			continue
		}
		if path.IsAbs(w.Path) {
			c.removing, c.fate = w.Removes, w.Fate
			c.addHomeWrite(w.Path, sc.dirOrEmpty(), via)
		}
	}
	c.removing, c.fate = prev, fate
	// The globs it writes through (an rsync destination, an in-place edit's
	// operand) are expanded by the gate under the $HOME rules.
	for _, w := range sub.redirectGlobs {
		if path.IsAbs(w.Path) {
			w.Dir, w.Via, w.HomeVar = sc.dirOrEmpty(), via, true
			c.redirectGlobs = append(c.redirectGlobs, w)
		}
	}
	c.homeGlobs(argv, sc, via)
}

// homeGlobs records the glob operands of a command that writes (argv), for
// the gate to expand: an absolute one, and a relative one after a cd to a
// $HOME directory (scope.homeAt). As for a glob written without $HOME, a cp
// or install writes only its last word, or the last operand (gnuDest).
func (c *classifier) homeGlobs(argv []arg, sc *scope, via string) {
	if len(argv) == 0 || !argv[0].literal {
		return
	}
	base := foldName(path.Base(argv[0].val))
	if !writers[base] || base == "dd" {
		return
	}
	lastOnly, dest := base == "cp" || base == "gcp" || base == "install", copyDest(argv)
	prev, fate := c.removing, c.fate
	c.removing = base == "rm" || base == "rmdir" || base == "unlink"
	defer func() { c.removing, c.fate = prev, fate }()
	globs := patterns(argv)
	for i, p := range globs {
		if i == 0 || p == "" || lastOnly && i != len(argv)-1 && i != dest {
			continue
		}
		c.fate = FateOf(words(argv), globs, i)
		if path.IsAbs(p) {
			c.addHomeWrite(p, sc.dirOrEmpty(), via)
		} else {
			c.addHomeAt(p, sc, via)
		}
	}
}

// addHomeAt records a relative write target p a second time, in the $HOME
// directory the line moved to (scope.homeAt).
func (c *classifier) addHomeAt(p string, sc *scope, via string) {
	if sc == nil || sc.homeAt == "" || sc.dirKnown || path.IsAbs(p) || via != "" && via != ViaAssignment {
		return
	}
	c.addHomeWrite(p, sc.homeAt, via)
}

// homeMove is scope.homeAt after a cd, chdir, pushd or popd: own is the
// command as the walk reads it, home the same words with $HOME read. Only a
// $HOME directory, or a plain relative one below the last, is kept; any
// other move forgets it.
func (c *classifier) homeMove(own, home []arg, sc *scope) string {
	if len(own) < 2 || len(home) < 2 {
		return ""
	}
	switch foldName(own[0].val) {
	case "cd", "chdir":
	case "pushd":
		if len(own) != 2 {
			return "" // an option: pushd -n doesn't move
		}
	default:
		return ""
	}
	was, to := own[len(own)-1], home[len(home)-1]
	dir := ""
	switch {
	case was.tilde || !to.literal || to.val == "":
		return ""
	case path.IsAbs(to.val):
		if was.literal {
			return "" // a directory the walk follows itself
		}
		dir = to.val
	case to.val[0] == '-' || to.val[0] == '+' || sc.homeAt == "" || sc.dirKnown:
		return ""
	default:
		dir = strings.TrimSuffix(sc.homeAt, "/") + "/" + to.val
	}
	// A plain cd takes a .. off by name. After cd -P it goes up from where a
	// link before it leads, so from then on the directory is kept as written
	// for the gate to resolve, as classifier.physDirs is.
	if !physicalCd(home) && !strings.Contains(sc.homeAt+"/", "/../") {
		dir = path.Clean(dir)
	}
	if !c.grow(0, len(dir)) {
		return ""
	}
	return dir
}

// homeSource reports a source or . call whose words are literal but for a
// leading $HOME (. "$HOME/.cargo/env"), with no assignment: it may stay in
// the line's leading segment as its ~ spelling does (leadCall).
func homeSource(call *syntax.CallExpr) bool {
	if len(call.Assigns) > 0 || len(call.Args) < 2 {
		return false
	}
	if name := call.Args[0].Lit(); name != "source" && name != "." {
		return false
	}
	for _, w := range call.Args[1:] {
		if w.Lit() != "" || quotedLit(w) {
			continue
		}
		rest := *w
		if isHome(w.Parts[0]) {
			rest.Parts = w.Parts[1:]
		} else if q, ok := w.Parts[0].(*syntax.DblQuoted); ok && !q.Dollar && len(q.Parts) > 1 && isHome(q.Parts[0]) {
			in := *q
			in.Parts = q.Parts[1:]
			rest.Parts = append([]syntax.WordPart{&in}, w.Parts[1:]...)
		}
		if len(rest.Parts) == len(w.Parts) && rest.Parts[0] == w.Parts[0] || !quotedLit(&rest) {
			return false
		}
	}
	return true
}

// noteHome records that the line may have written HOME where the walk
// doesn't follow the name: a word naming a variable only once it is expanded
// or unquoted (export "HOME=/x", declare "$n=/x"), or eval of run-time text.
// From then on $HOME isn't read. It changes nothing else: a ~ reads as it
// did. The same goes for PWD and $PWD (pwdUnsure), and for a name whose value
// is judged elsewhere (dropHeldIn).
func (c *classifier) noteHome(word string, sc *scope) {
	name, _, _ := strings.Cut(word, "=")
	sc.dropHeldIn(name)
	unnamed := !isName(name) && strings.Contains(name, NonLiteral)
	if name == "HOME" || unnamed || !isName(name) && strings.Contains(name, "HOME") {
		c.homeUnsure = true
	}
	if name == "PWD" || unnamed || !isName(name) && strings.Contains(name, "PWD") {
		c.pwdUnsure = true
	}
}

// noteHomeNames is noteHome for a builtin that writes the variables its
// words name (argv, after builtinTarget).
func (c *classifier) noteHomeNames(argv []arg, sc *scope) {
	if len(argv) == 0 || !argv[0].literal {
		return
	}
	base := foldName(path.Base(argv[0].val))
	if !varWriters[base] {
		return
	}
	if base == "eval" {
		for _, a := range argv[1:] {
			if !a.literal {
				c.homeUnsure, c.pwdUnsure = true, true
				sc.dropHeld("")
			}
		}
		return
	}
	known, slots := slotBuiltins[base], nameSlots(base, argv)
	flag := flagNameWriters[base]
	for i, a := range argv[1:] {
		switch {
		case !known || slots[i+1]:
			c.noteHome(a.val, sc)
		case flag != "" && len(a.val) > len(flag) && strings.HasPrefix(a.val, flag):
			c.noteHome(a.val[len(flag):], sc) // printf -vHOME
		}
	}
}
