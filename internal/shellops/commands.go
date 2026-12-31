package shellops

import (
	"cmp"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// walkCall handles a simple command: its assignments, alias expansion, and
// the dispatch on its command word.
func (c *classifier) walkCall(call *syntax.CallExpr, sc *scope, depth int, via string, in *stdin) {
	// Only the first Command recorded for a First call can be First;
	// anything the call goes on to run (a wrapper's tail) is not.
	c.inFirst = c.firstCalls[call]
	defer func() { c.inFirst = false }()
	// Only a cd, pushd or popd, or a source the source case judges, keeps
	// the leading segment going (classifier.lead).
	home := c.homeReadable(sc, depth, via, call.Assigns)
	c.lead = c.lead && (leadCall(call) || home && homeSource(call))
	if len(call.Args) == 0 {
		for _, a := range call.Assigns {
			if a.Name != nil {
				c.assign(a, sc, depth, via)
				if c.zsh && a.Name.Value == "argv" {
					c.assignArgv(a, sc)
				}
			}
		}
		return
	}
	if c.zsh && c.assignNumbered(call, sc, depth, via) {
		return
	}
	// Prefix assignments apply to the command's environment only, but a
	// variable git or a shell runs as a command is read either way.
	var assigns []string
	env := c.copy(sc)
	env.prefixEnv = true
	prefixIFS := false
	for _, a := range call.Assigns {
		if a.Name != nil && a.Name.Value == "IFS" {
			prefixIFS = true
		}
		if a.Name == nil {
			continue
		}
		if a.Value == nil || a.Append || a.Index != nil {
			// An array, an element or an appended value: the variable's
			// value isn't known.
			if a.Value != nil || a.Array != nil || a.Index != nil || a.Append {
				var v string
				if a.Value != nil {
					v, _ = c.wordValue(a.Value, sc)
				}
				c.noteValue(a.Name.Value, c.assignText(a, v, sc))
				c.execVar(a.Name.Value, NonLiteral, wordInfo{}, env, depth, via)
				env.exported[a.Name.Value] = true
				env.dropVar(a.Name.Value)
				assigns = append(assigns, a.Name.Value+"="+NonLiteral)
			}
			continue
		}
		v, info := c.wordValue(a.Value, sc)
		// The command may be a shell that reads the name in arithmetic.
		c.noteValue(a.Name.Value, v)
		c.execVar(a.Name.Value, v, info, env, depth, via)
		// The command, and any process it starts, sees the value.
		env.exported[a.Name.Value] = true
		// runTimeVar never holds a known value (see setVar).
		if info.literal && a.Name.Value != runTimeVar {
			assigns = append(assigns, a.Name.Value+"="+v)
			env.holdVar(a.Name.Value, v)
		} else {
			assigns = append(assigns, a.Name.Value+"="+NonLiteral)
			env.dropVar(a.Name.Value)
		}
	}
	// The prefix assignments stop at env (see prefixEnv); a HOME or PWD
	// that what the command runs writes (eval text, a sourced file) is the
	// line's own.
	env.prefixEnv = false
	// rm "$PWD"/f where the walker can't read the directory is rm f
	// (pwdRelCall).
	var argv []arg
	c.asRelative(c.pwdRelCall(call, sc, depth, via), func() { argv = c.evalArgs(call.Args, sc) })
	c.notePWDAbs(argv, call, sc, depth, via)
	c.noteFilled(argv, call, sc, depth, via, home)
	if len(argv) == 0 {
		return // every word expanded to nothing ({,} in bash): no command runs
	}
	if prefixIFS {
		c.prefixIFS(argv, sc)
	}
	c.noteIFS(argv)
	if sc.lookupUnknown {
		// A lookup array was written: this name may run anything.
		c.unresolved(ReasonRunTime, c.catalog(), words(argv), sc, via)
	}
	c.lookupWrites(argv, sc)
	c.nameSinks(argv, sc, via, in)
	for _, a := range argv {
		c.globQualifiers(a, sc, depth)
	}
	if argv[0].literal {
		if al, ok := sc.aliases[argv[0].val]; ok {
			if !al.literal {
				c.unresolved(ReasonNonLiteralText, c.catalog(), words(argv), sc, ViaAlias)
				return
			}
			text, rest, ok := c.aliasText(al, argv, sc)
			if c.tripped {
				return
			}
			if !ok {
				c.unresolved(ReasonNonLiteralText, c.catalog(), words(argv), sc, ViaAlias)
				return
			}
			c.noteWords(argv, "")
			// The shell itself puts the alias text in place of the word:
			// exact.
			c.classifyJoined(text, rest, true, dialectHost, env, depth+1, ViaAlias)
			if c.tripped {
				return
			}
			// The alias text runs in this shell: a directory it changes,
			// a file it sources or eval text it runs is the line's own.
			if why := movedBy(env); why != "" {
				sc.loseDir(why)
			} else if !env.dirKnown {
				sc.dirKnown = false
				sc.forgetMoves()
			}
			// The alias text was walked on env, so what it assigns, and
			// whether it ran a command that seals the variables, doesn't
			// reach sc.
			if !c.allowlistedArgv(argv, sc) {
				sc.mayTakePositional(env)
				sc.breakVars()
				sc.seal()
			}
			return
		}
	}
	// homeArgv are the command's words with $HOME read, where it can be.
	homeArgv := builtinTarget(argv)
	home = home && usesHome(call.Args...)
	if home {
		homeArgv = c.homeArgs(call, sc)
	}
	if usesVar("PWD", call.Args...) && c.pwdReadable(sc, depth, via) {
		// Read before the command runs, as the shell expands its words.
		c.pwdWrites(call, sc, depth, via)
	}
	trusted := false
	if c.lead && len(homeArgv) > 0 {
		switch foldName(homeArgv[0].val) {
		case "source", ".":
			trusted = c.keepsDir(homeArgv, sc)
		}
	}
	c.envSource = trusted
	c.dispatch(argv, assigns, env, depth, via, in)
	c.envSource = false
	if home {
		c.homeWrites(call, sc, depth, via)
	} else if sc.homeAt != "" {
		c.homeGlobs(homeArgv, sc, via)
	}
	c.noteHomeNames(builtinTarget(argv), sc)
	// eval text and a trap handler run in this shell, so the directory they
	// leave unfollowed (ranText, trap) is the line's own.
	if !env.dirKnown {
		sc.dirKnown = false
		sc.forgetMoves()
	}
	if env.movedWhy != "" {
		sc.loseDir(env.movedWhy)
	}
	// cd, alias and unalias change the line's own state, so they act on sc
	// itself, run plainly or through builtin or command.
	if own := builtinTarget(argv); len(own) > 0 {
		prefixHome, prefixOld := false, false
		for _, a := range call.Assigns {
			if a.Name != nil && a.Name.Value == "HOME" {
				prefixHome = true
			}
			if a.Name != nil && a.Name.Value == "OLDPWD" {
				prefixOld = true
			}
		}
		// Every move sets the previous directory to the one it left. A move
		// that fails leaves OLDPWD and the stack alone, so cd - and popd are
		// followed only through the moves of the list of plain commands
		// joined by && they are on (classifier.chain), each of which ran
		// only once the one before it succeeded. A move anywhere else
		// forgets both, for itself and what follows.
		prev := sc.here()
		homeAt := c.homeMove(own, homeArgv, sc)
		// cd "$PWD"/x moves to the directory's x: the shell fills in $PWD
		// before cd runs, as for a write's operand (pwdWrites).
		moveTo := own
		if usesVar("PWD", call.Args...) && c.pwdReadable(sc, depth, via) && c.pwdShaped(call.Args, sc) {
			if filled := c.pwdArgs(call, sc); len(filled) == len(own) {
				moveTo = filled
			}
		}
		mover := false
		switch foldName(own[0].val) {
		case "cd", "chdir", "pushd", "popd":
			mover = true
			if c.chain == nil {
				sc.forgetMoves()
			}
			defer c.movedPWD(argv, own, call, sc)
		}
		switch foldName(own[0].val) {
		case "cd", "chdir":
			sc.moved = true
			if last := own[len(own)-1]; len(own) >= 2 && stackIndex(last) {
				// zsh's cd +N and -N go to an entry of the stack.
				sc.backToUnfollowed(c.chain != nil && sc.oldSet)
			} else {
				c.cd(moveTo, sc, prefixHome, prefixOld)
			}
			// A plain cd replaces the stack's top entry: popd's next
			// target is no longer only what the line built.
			sc.old, sc.oldSet, sc.stackBroken = prev, true, true
		case "pushd":
			sc.moved = true
			// pushd with no directory or +N/-N rotates the stack, and
			// pushd -n adds an entry without moving.
			if last := own[len(own)-1]; len(own) != 2 || strings.HasPrefix(last.val, "-") || strings.HasPrefix(last.val, "+") {
				sc.backToUnfollowed(c.chain != nil && sc.oldSet)
			} else {
				c.cd(moveTo, sc, prefixHome, prefixOld)
				sc.stack = append(slices.Clip(sc.stack), prev)
			}
			sc.old, sc.oldSet = prev, true
		case "popd":
			sc.moved = true
			if len(own) == 1 && !sc.stackBroken && !sc.stackWritten && len(sc.stack) > 0 {
				// Back to the entry the line's own pushd left.
				top := sc.stack[len(sc.stack)-1]
				sc.stack = sc.stack[:len(sc.stack)-1]
				sc.goBack(top)
			} else {
				sc.backToUnfollowed(c.chain != nil && sc.oldSet)
			}
			sc.old, sc.oldSet = prev, true
		case "source", ".":
			// A sourced file runs in this shell and may change directory.
			// Standard input counts too: its text is walked on a copy
			// (stdinText), whose directory doesn't come back here. A file
			// that only sets the environment keeps it (keepsDir), when it
			// is sourced in the line's leading segment, after nothing that
			// could have written it.
			if !trusted {
				c.lead = false
				sc.loseDir(ReasonSourced)
			}
		case "alias":
			c.defineAliases(own, sc, depth, via)
		case "unalias":
			removeAliases(own, sc)
		case "unhash":
			if a := unhashAliases(own); a != nil {
				removeAliases(a, sc)
			}
		case "set", "setopt", "unsetopt":
			c.shellOptions(own, sc)
			if foldName(own[0].val) == "set" {
				if len(own) == len(argv) {
					c.setPositional(own, sc)
				} else {
					// Behind another word (builtin, command, noglob) the
					// set may not run, so what the parameters held is kept
					// with its words.
					after := c.copy(sc)
					c.setPositional(own, after)
					sc.mayTakePositional(after)
				}
			}
		case "eval":
			// The text was walked on env's copy (eval), which may hold the
			// words a set in it gave. An error, an option or an alias can
			// keep that set from running, so what the parameters held is
			// always kept with them.
			sc.mayTakePositional(env)
		case "shift":
			// shift moves every positional parameter down. On a line that
			// defines a function named shift anywhere, no shift is
			// followed, builtin shift and command shift included, nor is
			// one that may not run or runs in a subshell (a pipeline, a
			// condition, an and-or list, a loop; see probeHold): the
			// positional parameters are unknown after it.
			if c.lineDefinesShift() || c.probeHold > 0 {
				losePositional(sc)
			} else {
				shiftPositional(sc, own[1:])
			}
		}
		if mover {
			sc.homeAt = homeAt
			if c.chain == nil {
				sc.forgetMoves()
			}
		}
	}
	// A call to a function the line defines runs its body in this shell,
	// in a directory the body (walked where it is defined) may change.
	if len(argv) > 0 && argv[0].literal {
		fn := argv
		if c.zsh {
			fn = zshPrecommandCall(argv) // noglob f x calls f
		}
		// A call in a body being walked is one that body makes, read at
		// its own calls once the line has defined what it reaches.
		c.addFuncCall(fn[0].val)
		if c.funcNames[fn[0].val] {
			c.feedFunc(fn[0].val, sc, depth, via, in, fn[1:])
			sc.dirKnown = false
			sc.forgetMoves()
			// A PWD= prefix on a function call may outlast it (POSIX leaves
			// that unspecified), and a body may write PWD itself.
			if c.funcPWD || assignsName(call.Assigns, "PWD") {
				sc.noteWrite("PWD")
			}
			if why := c.funcReach[fn[0].val]; why != "" {
				sc.loseDir(why)
			}
		}
	}
	allowed := c.allowlistedArgv(argv, sc)
	if own := builtinTarget(argv); !allowed && len(own) > 0 && len(own) < len(argv) && foldName(own[0].val) == "shift" {
		// builtin shift and command shift run the builtin, which changes
		// only the positional parameters.
		allowed = c.allowlistedArgv(own, sc)
	}
	if !allowed {
		sc.broken = true
	}
	if !allowed && !c.keepsVars(argv, sc) {
		if mayChangePositionalArgv(argv, sc) {
			sc.breakVars()
		} else {
			sc.breakOthers()
		}
		if c.sealsVars(argv, sc) {
			sc.seal()
		}
	} else if own := builtinTarget(argv); !allowed && len(call.Assigns) > 0 && len(own) > 0 && !c.runsProgram(own[0].val, sc) {
		// A prefix on a function call may outlast it (POSIX leaves that
		// unspecified).
		names := map[string]bool{}
		for _, a := range call.Assigns {
			if a.Name != nil {
				names[a.Name.Value] = true
			}
		}
		sc.unsettle(names)
	}
}

// positionalSetters are the builtins that may change the shell's own
// positional parameters, or run text that does. A program can't, and a
// function the line defines gets parameters of its own for its call.
var positionalSetters = map[string]bool{"set": true, "shift": true, "source": true, ".": true, "eval": true, "trap": true}

// mayChangePositionalArgv reports a command that may change the positional
// parameters of the shell it runs in: a name known only at run time, an
// alias, a precommand word (builtin set), one of positionalSetters, or
// zsh's read into argv. walkCall loses them after it (breakVars) and keeps
// them after any other command it doesn't follow (breakOthers).
func mayChangePositionalArgv(argv []arg, sc *scope) bool {
	if len(argv) == 0 {
		return false
	}
	if !argv[0].literal {
		return true
	}
	if _, ok := sc.aliases[argv[0].val]; ok {
		return true
	}
	name := foldName(argv[0].val)
	switch name {
	case "builtin", "command", "exec":
		return true
	case "noglob", "nocorrect", "-":
		// zsh's precommand modifiers take no options: the command after
		// them is what may change the parameters (noglob set -- x).
		return mayChangePositionalArgv(argv[1:], sc)
	case "read":
		return slices.ContainsFunc(argv[1:], func(a arg) bool { return !a.literal || a.val == "argv" })
	}
	return positionalSetters[name]
}

// mayChangePositional is mayChangePositionalArgv for each simple command in
// n, read from its text: a command word that isn't plain text may be any.
func mayChangePositional(n syntax.Node, sc *scope) bool {
	found := false
	syntax.Walk(n, func(n syntax.Node) bool {
		x, ok := n.(*syntax.CallExpr)
		if found || !ok || len(x.Args) == 0 {
			return !found
		}
		var argv []arg
		for _, w := range x.Args {
			lit := w.Lit()
			argv = append(argv, arg{val: lit, literal: lit != ""})
		}
		found = mayChangePositionalArgv(argv, sc)
		return !found
	})
	return found
}

// assignsName reports whether one of a command's prefix assignments names
// name.
func assignsName(assigns []*syntax.Assign, name string) bool {
	for _, a := range assigns {
		if a.Name != nil && a.Name.Value == name {
			return true
		}
	}
	return false
}

// moveRank orders the reasons a function call can leave the caller's
// directory unfollowed: a sourced file is the stronger, since its hint
// names the key that lifts it only for that file.
func moveRank(why string) int {
	switch why {
	case ReasonSourced:
		return 2
	case ReasonMovedDir, ReasonMovedJoined:
		return 1
	}
	return 0
}

// funcBody is what the bodies one definition's names are given, in one place
// (inside outer), call. A call in a body is a call every body around it makes
// too, but is recorded in the innermost alone, and found through outer: a
// record in each would cost the square of the depth.
type funcBody struct {
	names []string
	outer *funcBody
	calls map[string]bool
	// why is the strongest reason a call in the body raised, which every
	// body around it holds at least.
	why string
}

// bodyKey names a funcBody: the body around it and its names, joined.
type bodyKey struct {
	outer *funcBody
	names string
}

// bodyOf returns the funcBody of a definition of names in the body being
// walked. A function with no name is called by none, so its calls are those
// of the body around it.
func (c *classifier) bodyOf(names []string) *funcBody {
	if len(names) == 0 {
		return c.defining
	}
	key := bodyKey{outer: c.defining, names: strings.Join(names, " ")}
	b := c.bodyCalls[key]
	if b == nil {
		if c.bodyCalls == nil {
			c.bodyCalls = map[bodyKey]*funcBody{}
		}
		b = &funcBody{names: names, outer: c.defining}
		c.bodyCalls[key] = b
	}
	return b
}

// raiseBody carries why, the reason of a call in b, to b's names and to
// those of the bodies around it that don't hold it yet.
func (c *classifier) raiseBody(b *funcBody, why string) {
	for _, f := range raised(nil, b, why) {
		c.raiseReach(f, why)
	}
}

// raised appends to names those of b and the bodies around it that hold a
// weaker reason than why, and has each hold it.
func raised(names []string, b *funcBody, why string) []string {
	for ; b != nil && moveRank(why) > moveRank(b.why); b = b.outer {
		b.why = why
		names = append(names, b.names...)
	}
	return names
}

// raiseReach records that a call to f leaves the caller's directory
// unfollowed for why, and carries the reason to every function that
// reaches f through calls, while it is stronger than what each holds. A
// reason only rises, and there are two reasons, so each call and each body
// is crossed at most twice over the whole line.
func (c *classifier) raiseReach(f, why string) {
	work := []string{f}
	for len(work) > 0 {
		g := work[len(work)-1]
		work = work[:len(work)-1]
		if moveRank(why) <= moveRank(c.funcReach[g]) {
			continue
		}
		c.funcReach[g] = why
		// A caller reaches g's body only once the line defines g.
		if !c.funcNames[g] {
			continue
		}
		for _, b := range c.funcCallers[g] {
			work = raised(work, b, why)
		}
	}
}

// funcMoved records that the body of the line's function f changes
// directory or sources a file.
func (c *classifier) funcMoved(f, why string) {
	c.raiseReach(f, why)
}

// addFuncCall records that the function body being walked, if one is, calls
// the command name g.
func (c *classifier) addFuncCall(g string) {
	b := c.defining
	if b == nil || b.calls[g] {
		return
	}
	if b.calls == nil {
		b.calls = map[string]bool{}
	}
	b.calls[g] = true
	c.funcCallers[g] = append(c.funcCallers[g], b)
	if c.funcNames[g] && c.funcReach[g] != "" {
		c.raiseBody(b, c.funcReach[g])
	}
}

// feedFunc walks the body of the function f again for a call reading in, a
// pipe or a redirect, or passing args: its body was walked where it is
// defined, with no input and no positional parameters, and a shell in it
// (f() { sh; }; echo ... | f) reads the call's input, as a "$1" in it
// (f() { rm -f "$1"; }; f x) reads the call's first word. The call's words
// bind the body's positional parameters as a shell's -c words bind its
// own (bindPositional), with $0 kept: a literal word, or one holding a plain
// $PWD or $HOME the walker reads (filledWords), binds its place, and a word
// only known at run time leaves it, and every place after it, unknown.
// The walk is on a copy of the scope, as the directory the body may change
// is already left unfollowed by the call.
//
// The walk follows the functions as they are defined at the call: f's
// body, and the bodies of the functions it calls, as they stand then. So a
// function defined again, plainly, by eval or inside a body, has its new
// body walked, whether f is that function or calls it.
//
// Three things bound it. A body being walked for a call already (one that
// calls itself, directly or through another) isn't walked again inside it.
// A body is walked once for each input, directory and set of words, whatever
// the call's variables, as the walk at its definition is once whatever they are, for
// as long as every function name the walk looked up still holds the body
// it held then (fedWalk): so ten functions each calling the next four times
// cost a few walks each, not four to the tenth, and a script that defines
// more functions after a call doesn't walk the call's callees again. And
// every walk charges the step budget. The depth stays the caller's: a call
// is no new text to parse. A body eval defines is new each time its text is
// walked, but each such text is a layer of depth, which MaxDepth bounds.
func (c *classifier) feedFunc(f string, sc *scope, depth int, via string, in *stdin, args []arg) {
	if in == nil && len(args) == 0 || c.tripped {
		return
	}
	body := c.funcBodies[f]
	c.consultFunc(f, body)
	if body == nil || c.funcFed[body] {
		return
	}
	// A word holding $PWD or $HOME is the path the shell fills in, for the
	// walk and its memo key alike.
	args = filledWords(args)
	if len(args) > 0 && (!slices.ContainsFunc(args, func(a arg) bool { return a.literal || a.glob }) || !c.positionalWrites(body, sc, depth, via)) {
		// The call's words are all known only at run time, which bind
		// nothing the walk at the definition didn't have, or don't change
		// what the body writes: that walk stands for this call.
		if in == nil {
			return
		}
		args = nil
	}
	key := fedMemo{body: body, key: c.fedKey(sc, in, body, args) + argsKey(args)}
	if w := c.funcFedWith[key]; w != nil && c.stillBound(w) {
		c.reuseWalk(w, sc)
		return
	}
	if c.funcFed == nil {
		c.funcFed, c.funcFedWith = map[*syntax.Stmt]bool{}, map[fedMemo]*fedWalk{}
	}
	w := &fedWalk{}
	c.fedStack = append(c.fedStack, w)
	c.funcFed[body] = true
	fs := c.copy(sc)
	if len(args) == 0 {
		c.walkStmt(body, fs, depth, via, in)
	} else {
		// The body's positional parameters are the call's: a condition
		// around the call doesn't hold a shift in the body (probeHold),
		// and a read of one the walker can't place is probed for each of
		// the call's words (unplacedCall), as for sh -c.
		zero := arg{oneField: true}
		if v, bound := fs.lookup("0"); bound {
			zero = arg{val: v, literal: true}
		}
		callPositional(fs, args)
		outer := c.enterShell()
		c.walkStmt(body, fs, depth, via, in)
		read, may := c.leaveShell(outer)
		if read && !c.probing {
			c.unplacedCall(body, append([]arg{zero}, args...), may, sc, depth, via)
		}
	}
	delete(c.funcFed, body)
	c.fedStack = c.fedStack[:len(c.fedStack)-1]
	c.funcFedWith[key] = w
	c.reuseWalk(w, sc)
}

// probeDir is the directory positionalWrites' probe runs in: absolute, and
// not holding findMatch, so only a write built from a positional parameter
// names the match.
const probeDir = "/niwa-probe-dir-5c2e09"

// positionalWrites reports whether body, walked in a probe with every
// positional parameter standing for the match, writes a path or moves to a
// directory built from one, or globs a pattern that holds one: only then can
// a call's words change what the body writes, so only then does feedFunc
// walk it again with them. Most bodies a script calls with words (die,
// log) only print them, and a walk per call of each would cost a script
// with a few hundred such calls more than the step budget holds. The answer
// is kept for each body and the variables it reads (varsKey), until a
// function it was followed into gets another body (bindFunc); a body that
// calls itself is read as writing none inside its own probe, which already
// walks it.
func (c *classifier) positionalWrites(body *syntax.Stmt, sc *scope, depth int, via string) bool {
	if c.posWrites == nil {
		c.posWrites = map[fedMemo]bool{}
	}
	if !c.mentionsPositional(body) {
		return false
	}
	k := fedMemo{body: body, key: c.varsKey(sc, body, true, nil)}
	if v, ok := c.posWrites[k]; ok {
		return v
	}
	c.posWrites[k] = false
	// The probe runs none of the line's functions: a call in the body is
	// to a program it doesn't know, which keeps a probe to one walk of one
	// body. It runs in a known directory of its own (probeDir), so its
	// answer is the same whether or not the walker follows the caller's.
	sub := c.probeMatch(func(sub *classifier) {
		cs := sub.copy(sc)
		forgetPositional(cs, -1)
		cs.posFrom, cs.posMay = 0, nil
		cs.dir, cs.dirKnown = probeDir, true
		sub.walkStmt(body, cs, depth, via, nil)
	})
	// A set -- in the body binds words of its own, which the walk at the
	// definition, reading a body that may never run, doesn't follow
	// (setPositional): the walk with the call's words does. A read of a
	// positional parameter the probe can't place (a set or shift that may
	// not run, a command that may change them) may be any of the call's
	// words, which the walk with them probes for each (unplacedCall).
	v := sub.setWords || sub.lostRead || slices.ContainsFunc(sub.writes, func(w WriteTarget) bool {
		return strings.Contains(w.Path, findMatch) || strings.Contains(w.Dir, findMatch) || strings.Contains(w.NameIn, findMatch)
	}) || slices.ContainsFunc(sub.cmds, globsMatch)
	// A body passing its words on to a function the line defines that
	// writes through its own (f() { g "$1"; }) writes what g does with them.
	unbound := false
	for _, g := range c.passesPositional(body) {
		if v || c.tripped {
			break
		}
		if gb := c.funcBodies[g]; gb != nil {
			v = c.positionalWrites(gb, sc, depth, via)
		} else {
			unbound = true
		}
	}
	if unbound && c.probing && !v {
		// The walk this one probes for may hold g's body.
		delete(c.posWrites, k)
		return false
	}
	c.posWrites[k] = v
	return v
}

// passesPositional lists the functions the line defines that body calls
// with a word naming a positional parameter, read from its text as
// mentionsPositional reads it.
func (c *classifier) passesPositional(body *syntax.Stmt) []string {
	var out []string
	syntax.Walk(body, func(n syntax.Node) bool {
		x, ok := n.(*syntax.CallExpr)
		if !ok {
			return true
		}
		// zsh's noglob f "$1" calls f (zshPrecommandCall).
		args := x.Args
		for len(args) > 1 && (args[0].Lit() == "noglob" || args[0].Lit() == "nocorrect" || args[0].Lit() == "-") {
			args = args[1:]
		}
		if len(args) < 2 || args[0].Lit() == "" || !slices.ContainsFunc(args[1:], wordMentionsPositional) {
			return true
		}
		g := args[0].Lit()
		// One not defined yet may be by the next call.
		if c.passedTo == nil {
			c.passedTo = map[string]bool{}
		}
		c.passedTo[g] = true
		if c.funcNames[g] || c.lineFuncs[g] {
			out = append(out, g)
		}
		return true
	})
	return out
}

// wordMentionsPositional reports a word holding an expansion that names a
// positional parameter, or may (${!x}).
func wordMentionsPositional(w *syntax.Word) bool {
	found := false
	syntax.Walk(w, func(n syntax.Node) bool {
		if x, ok := n.(*syntax.ParamExp); ok && positionalExp(x) {
			found = true
		}
		return !found
	})
	return found
}

// positionalExp reports an expansion that names a positional parameter or
// their count ($1, ${2}, "$@", $*, $#, zsh's argv and ARGC), or may name
// one (${!x}).
func positionalExp(x *syntax.ParamExp) bool {
	return x.Excl || x.Param != nil && (positionalName(x.Param.Value) || x.Param.Value == "#" ||
		x.Param.Value == "argv" || x.Param.Value == "ARGC")
}

// positionalCmds are the commands that read or change the positional
// parameters with no expansion naming one, or run text that may name one.
var positionalCmds = map[string]bool{
	"shift": true, "set": true, "getopts": true, "eval": true, "source": true, ".": true,
	"alias": true, "trap": true,
}

// mentionsPositional reports whether body may read the positional
// parameters, judged from its text alone so positionalWrites needn't probe
// a body that can't: an expansion of one ($1, ${2}, "$@", $*, $#, zsh's
// argv and ARGC), a for loop with no word list, a command word among
// positionalCmds anywhere in a call, a command word only known at run time
// (which may be any of them) or ${!x}, which may name one. A call to
// another function needn't count: it gets positional parameters of its own,
// and passes on the body's only through an expansion. The answer is kept
// for each body, whose text doesn't change; the walk at its definition
// already charged the budget for every node the scan reads again.
func (c *classifier) mentionsPositional(body *syntax.Stmt) bool {
	if v, ok := c.posMentions[body]; ok {
		return v
	}
	found := false
	syntax.Walk(body, func(n syntax.Node) bool {
		if found {
			return false
		}
		switch x := n.(type) {
		case *syntax.ParamExp:
			if positionalExp(x) {
				found = true
			}
		case *syntax.WordIter:
			if !x.InPos.IsValid() {
				found = true
			}
		case *syntax.CallExpr:
			if len(x.Args) > 0 && x.Args[0].Lit() == "" {
				found = true
			}
			for _, w := range x.Args {
				if positionalCmds[w.Lit()] {
					found = true
				}
			}
		}
		return !found
	})
	if c.posMentions == nil {
		c.posMentions = map[*syntax.Stmt]bool{}
	}
	c.posMentions[body] = found
	return found
}

// fedMemo is a body feedFunc has walked and the directory and input it
// walked it with (fedKey).
type fedMemo struct {
	body *syntax.Stmt
	key  string
}

// fedWalk is what one walk of feedFunc's depended on and left behind: read
// holds each function name it, or a walk inside it, looked up before
// defining it, with the body the name held then (nil for none), and
// defined each name it defined, with the body it left the name holding.
// The walk stands for another of the same body, directory and input while
// every name in read holds the same body. When it asked whether a call runs
// an exec (execsStdin), marks is the fewest bodies execGraph had marked at
// any ask, and it stands only while that many still are: a body marked
// since may change an answer.
type fedWalk struct {
	read, defined map[string]*syntax.Stmt
	asked         bool
	marks         int
}

// noteExecMarks records on the walk in progress that it asked execGraph
// while it had marked n bodies.
func (c *classifier) noteExecMarks(n int) {
	if len(c.fedStack) == 0 {
		return
	}
	w := c.fedStack[len(c.fedStack)-1]
	if !w.asked || n < w.marks {
		w.asked, w.marks = true, n
	}
}

// consultFunc records that the walks in progress looked up the function f
// and found body: the innermost one depends on it, unless it defined f
// itself before looking.
func (c *classifier) consultFunc(f string, body *syntax.Stmt) {
	if len(c.fedStack) == 0 {
		return
	}
	w := c.fedStack[len(c.fedStack)-1]
	if _, ok := w.defined[f]; ok {
		return
	}
	if _, ok := w.read[f]; ok {
		return
	}
	if w.read == nil {
		w.read = map[string]*syntax.Stmt{}
	}
	w.read[f] = body
}

// bindFunc makes f's body body, for the walk in progress too.
func (c *classifier) bindFunc(f string, body *syntax.Stmt, sc *scope) {
	if c.funcBodies == nil {
		c.funcBodies = map[string]*syntax.Stmt{}
	}
	if c.passedTo[f] && c.funcBodies[f] != body {
		// positionalWrites' answers followed the body f held.
		clear(c.posWrites)
	}
	c.funcBodies[f] = body
	c.noteBody(f, body, sc)
	if !c.noteBinding(f, body) {
		return
	}
	if len(c.fedStack) == 0 {
		return
	}
	w := c.fedStack[len(c.fedStack)-1]
	if w.defined == nil {
		w.defined = map[string]*syntax.Stmt{}
	}
	w.defined[f] = body
}

// stillBound reports whether every name w read holds the body it held.
// Each name checked is a step: a chain of n functions checks n names at
// each of n calls.
func (c *classifier) stillBound(w *fedWalk) bool {
	if !c.charge(len(w.read)) || (w.asked && w.marks != len(c.exec.marked)) {
		return false
	}
	for f, b := range w.read {
		if c.funcBodies[f] != b {
			return false
		}
	}
	return true
}

// reuseWalk passes what the walk w read and defined to the walk that
// called it, and makes the definitions it made again, as the body runs
// them each time it is called. Each name passed on is a step. With no
// walk around it, only the definitions are made again.
func (c *classifier) reuseWalk(w *fedWalk, sc *scope) {
	if !c.charge(len(w.defined)) {
		return
	}
	if len(c.fedStack) > 0 {
		if !c.charge(len(w.read)) {
			return
		}
		for f, b := range w.read {
			c.consultFunc(f, b)
		}
		if w.asked {
			c.noteExecMarks(w.marks)
		}
	}
	for f, b := range w.defined {
		c.bindFunc(f, b, sc)
	}
}

// fedKey names the directory a call runs in and the input it reads, for
// feedFunc. Every field of the input is part of it: a call on the rest of
// the text (partial) gets the unresolved reading a call on the whole text
// doesn't, zsh's joined input reads its known text too, and a body-marked
// input isn't joined with the definition's own redirects. A walk reused
// across any of them would read the second call as the first.
func (c *classifier) fedKey(sc *scope, in *stdin, body *syntax.Stmt, args []arg) string {
	parts := []string{sc.dir, strconv.FormatBool(sc.dirKnown), strconv.FormatBool(in != nil)}
	texts := words(args)
	if in != nil {
		parts = append(parts, strconv.FormatBool(in.literal), strconv.FormatBool(in.partial), in.text,
			in.known, strconv.FormatBool(in.inherited), strconv.FormatBool(in.body))
		for _, p := range in.findPaths {
			parts = append(parts, p.val, p.pat, strconv.FormatBool(p.literal), strconv.FormatBool(p.glob))
		}
		texts = append(texts, in.text, in.known)
	}
	for i, p := range parts {
		parts[i] = strconv.Quote(p)
	}
	return strings.Join(parts, " ") + c.varsKey(sc, body, false, texts)
}

// varsKey is the variables a walk of body in sc reads, for feedFunc's and
// positionalWrites' memos: a body, or a function it calls, reading $D
// writes elsewhere when D holds something else. A sealed scope reads only
// the positional parameters (scope.lookup). Of the names that resolve, only
// the ones the walk can read are part of the key (readNames), so calls
// between which the line assigns other names share one, and whether a
// command off the allowlist ran (broken) is part of it only when the walk
// can run gh (repoTarget reads it) or assign a variable, which may not
// resolve after such a command (unsettled). noPositional leaves the
// positional parameters out, for a probe that forgets them.
func (c *classifier) varsKey(sc *scope, body *syntax.Stmt, noPositional bool, texts []string) string {
	reads, all := c.readNames(sc, body, texts)
	broken := sc.broken && (all || reads["gh"] || reads[assigns])
	names := make([]string, 0, len(sc.vars))
	for name := range sc.vars {
		if noPositional && isPositionalVar(name) {
			continue
		}
		if !all && !reads[name] && !isPositionalVar(name) && !sc.exported[name] && !implicitReads[name] {
			continue
		}
		if _, ok := sc.lookup(name); ok {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	var b strings.Builder
	b.WriteString(" " + strconv.FormatBool(broken) + " " + strconv.FormatBool(sc.sealed) + " " + strconv.Itoa(sc.posFrom))
	for _, name := range names {
		b.WriteString(" ")
		b.WriteString(strconv.Quote(name))
		b.WriteString("=")
		b.WriteString(strconv.Quote(sc.vars[name]))
		if sc.unsettled(name) {
			// It stops resolving once the body runs a program.
			b.WriteString("?")
		}
	}
	return b.String()
}

// implicitReads are the variables the shell or the walker reads with no
// $NAME in the text: ~ and cd read HOME, cd - OLDPWD, cd CDPATH, a command
// name PATH, splitting IFS, xtrace PS4, a new shell ENV, BASH_ENV and
// ZDOTDIR.
var implicitReads = opts("HOME", "PWD", "OLDPWD", "CDPATH", "cdpath", "PATH", "path", "IFS", "PS4", "ENV", "BASH_ENV", "ZDOTDIR")

// readNames reports the names among the scope's variables, gh and assigns
// that a walk of body in sc can read a variable by: those in its text, in
// the text of the functions the line defines that it names, in the values
// of the variables named (eval, sh -c and ${!x} run or read them) or of a
// positional parameter, in the text of the aliases named and in texts (the
// call's words and input). A variable outside it is never looked up in the
// walk. It asks of each name held which bodies reach it (reachOf) rather
// than collecting every name the body reaches, which on a line of many
// functions is every name on it, for each call. all reports a scope in which
// every assignment is exported, a body the line never bound, or values that
// name one another in too long a chain, where it can't be cut down.
func (c *classifier) readNames(sc *scope, body *syntax.Stmt, texts []string) (names map[string]bool, all bool) {
	if sc.allexport || len(c.namesOf[body]) == 0 {
		return nil, true
	}
	names = map[string]bool{}
	roots := map[string]bool{}
	add := func(text string) {
		for _, t := range nameTokens(text) {
			roots[t] = true
		}
	}
	for _, t := range texts {
		add(t)
	}
	held := make([]string, 0, len(sc.vars)+len(sc.aliases)+2)
	for name, v := range sc.vars {
		if isPositionalVar(name) {
			add(v)
			continue
		}
		held = append(held, name)
	}
	for name := range sc.aliases {
		held = append(held, name)
	}
	if sc.broken {
		held = append(held, "gh", assigns)
	}
	reads := func(name string) bool {
		m := c.reachOf(name)
		if roots[name] || m.bodies[body] {
			return true
		}
		if len(m.names) < len(roots) {
			for f := range m.names {
				if roots[f] {
					return true
				}
			}
			return false
		}
		for t := range roots {
			if m.names[t] {
				return true
			}
		}
		return false
	}
	// A value read names more: go over the rest again until none does.
	for pass := 0; ; pass++ {
		if pass == 8 {
			return nil, true
		}
		before := len(roots)
		rest := held[:0]
		for _, name := range held {
			if !reads(name) {
				rest = append(rest, name)
				continue
			}
			names[name] = true
			if v, ok := sc.vars[name]; ok {
				add(v)
			}
			if al, ok := sc.aliases[name]; ok {
				add(al.value)
			}
		}
		held = rest
		if len(roots) == before || len(held) == 0 {
			return names, false
		}
	}
}

// reachOf marks the bodies whose text names name, and those that reach one
// by naming a function bound to it. It is kept until the line binds another
// body, and costs what the bodies it marks do: nothing for a name no body
// holds.
func (c *classifier) reachOf(name string) *bodyMarks {
	if n := len(c.newBodies); n > 0 {
		if c.namedIn == nil {
			c.namedIn = map[string][]*syntax.Stmt{}
		}
		for _, body := range c.newBodies {
			for _, t := range c.bodyNames(body) {
				c.namedIn[t] = append(c.namedIn[t], body)
			}
		}
		c.newBodies = nil
	}
	if m := c.reach[name]; m != nil {
		return m
	}
	m := &bodyMarks{callers: c.namedIn}
	c.markName(m, name)
	if c.reach == nil {
		c.reach = map[string]*bodyMarks{}
	}
	c.reach[name] = m
	return m
}

// bodyNames is the names in body's text: every word of every literal and
// quoted part, so a name inside sh -c or eval text, an arithmetic
// expression or a test -v counts, and every name a parameter expansion or
// an assignment names. A function defined in it counts by its own name
// (noted).
func (c *classifier) bodyNames(body *syntax.Stmt) []string {
	set := map[string]bool{}
	note := func(s string) {
		for _, t := range nameTokens(s) {
			set[t] = true
		}
	}
	syntax.Walk(body, func(n syntax.Node) bool {
		switch x := n.(type) {
		case *syntax.FuncDecl:
			if inner := c.noted(x); len(inner) > 0 {
				for _, g := range inner {
					set[g] = true
				}
				return false
			}
		case *syntax.Lit:
			note(x.Value)
		case *syntax.SglQuoted:
			note(x.Value)
		case *syntax.ParamExp:
			if x.Param != nil {
				note(x.Param.Value)
			}
		case *syntax.Assign:
			set[assigns] = true
			if x.Name != nil {
				note(x.Name.Value)
			}
		}
		return true
	})
	toks := make([]string, 0, len(set))
	for t := range set {
		toks = append(toks, t)
	}
	return toks
}

// assigns is the token nameTokens and bodyNames add for text that may
// assign a variable. It can't be a name.
const assigns = "="

// nameTokens splits s into the runs of letters, digits and underscores
// that could name a variable, and assigns when it holds an =.
func nameTokens(s string) []string {
	var out []string
	if strings.Contains(s, "=") {
		out = append(out, assigns)
	}
	start := -1
	for i := 0; i <= len(s); i++ {
		name := i < len(s) && (s[i] == '_' || s[i] >= 'a' && s[i] <= 'z' || s[i] >= 'A' && s[i] <= 'Z' || s[i] >= '0' && s[i] <= '9')
		switch {
		case name && start < 0:
			start = i
		case !name && start >= 0:
			out = append(out, s[start:i])
			start = -1
		}
	}
	return out
}

// defineFunc records that the line defines the function f: from here on a
// call to f runs its body, so the functions whose bodies call f reach what
// f reaches.
func (c *classifier) defineFunc(f string) {
	if c.funcNames[f] {
		return
	}
	c.funcNames[f] = true
	if why := c.funcReach[f]; why != "" {
		for _, b := range c.funcCallers[f] {
			c.raiseBody(b, why)
		}
	}
}

// shellOptions follows the two shell options the walker reads: allexport
// (set -a, set -o allexport, +a and +o to turn it off, zsh's setopt and
// unsetopt allexport) and xtrace (set -x, set -o xtrace, setopt xtrace).
// A word only known at run time may turn either on, so it does: an
// exported assignment shows git more of the line's configuration, and
// xtrace reads PS4, never less. setopt and unsetopt already make the line
// unresolved in classify's dispatch, since they can set options the walker
// doesn't model; following them here only keeps the scope consistent.
func (c *classifier) shellOptions(argv []arg, sc *scope) {
	named := func(opt string, on bool) {
		switch strings.ToLower(strings.ReplaceAll(opt, "_", "")) {
		case "allexport":
			sc.allexport = on
		case "noallexport":
			sc.allexport = !on
		case "physical":
			sc.physical = on
		case "xtrace":
			if on {
				c.setXtrace()
			}
		case "noxtrace":
			if !on {
				c.setXtrace()
			}
		}
	}
	unknown := func() {
		sc.allexport = true
		c.setXtrace()
	}
	base := foldName(argv[0].val)
	if base != "set" {
		for _, a := range argv[1:] {
			if !a.literal {
				unknown()
				continue
			}
			named(a.val, base == "setopt")
		}
		return
	}
	for i := 1; i < len(argv); i++ {
		a := argv[i]
		if !a.literal {
			unknown()
			continue
		}
		v := a.val
		if v == "--" || len(v) < 2 || v[0] != '-' && v[0] != '+' {
			break
		}
		on, letters := v[0] == '-', v[1:]
		if strings.Contains(letters, "a") {
			sc.allexport = on
		}
		if on && strings.Contains(letters, "x") {
			c.setXtrace()
		}
		// -o (or a cluster ending in it, -eo) takes the next word.
		if strings.HasSuffix(letters, "o") && i+1 < len(argv) {
			i++
			if !argv[i].literal {
				unknown()
			} else {
				named(argv[i].val, on)
			}
		}
	}
}

// varWriters are builtins that write a variable their arguments name, or run
// text in the current shell that can.
var varWriters = map[string]bool{
	"read": true, "mapfile": true, "readarray": true, "getopts": true, "printf": true, "print": true,
	"declare": true, "typeset": true, "local": true, "export": true, "readonly": true, "let": true,
	"unset": true, "vared": true, "zparseopts": true, "zstyle": true, "sysread": true, "wait": true,
	"integer": true, "float": true, "builtin": true, "command": true, "eval": true,
}

// nameWriters are the builtins whose operands are variable names they
// write: read -a NAME, mapfile NAME, declare NAME=..., and the like.
var nameWriters = map[string]bool{
	"read": true, "mapfile": true, "readarray": true, "getopts": true, "declare": true,
	"typeset": true, "local": true, "export": true, "readonly": true, "vared": true,
	"zparseopts": true, "sysread": true, "integer": true, "float": true,
}

// flagNameWriters write the variable named by one option's value: printf
// -v NAME, print -v NAME (zsh), wait -p NAME.
var flagNameWriters = map[string]string{"printf": "-v", "print": "-v", "wait": "-p"}

// lookupWrites taints command lookup when a builtin writes a variable whose
// name is a lookup array, or a name only known at run time that could be
// one. builtin and command are looked through.
func (c *classifier) lookupWrites(argv []arg, sc *scope) {
	argv = builtinTarget(argv)
	if len(argv) == 0 || !argv[0].literal {
		return
	}
	base := foldName(path.Base(argv[0].val))
	flag, flagWriter := flagNameWriters[base]
	if !flagWriter && !nameWriters[base] {
		return
	}
	// The option letters before the first name: read -A/-a and declare
	// -A write an array or hash, declare -n a nameref, zparseopts -A a
	// hash it names. Each word is looked at on its own: joining them would
	// cost the square of a line of thousands of options.
	var upperA, lowerA, lowerN bool
	for _, a := range argv[1:] {
		if !a.literal || len(a.val) < 2 || a.val[0] != '-' {
			break
		}
		letters := a.val[1:]
		upperA = upperA || strings.Contains(letters, "A")
		lowerA = lowerA || strings.Contains(letters, "a")
		lowerN = lowerN || strings.Contains(letters, "n")
	}
	keyed := upperA || base == "read" && lowerA
	nameref := lowerN && base != "export" && base != "read"
	// Only a name written literally counts: a target known only at run
	// time (printf -v "$v") naming a lookup array is out of scope. An
	// unquoted subscript reads as a glob (BASH_CMDS[cat]) but is written
	// on the line, and matching no file it is passed as written.
	maybe := func(a arg) bool {
		written := a.literal || a.glob && !strings.Contains(a.val, NonLiteral)
		return written && c.lookupArrayWord(a.val, keyed, nameref)
	}
	if flagWriter {
		for i := 1; i < len(argv); i++ {
			a := argv[i]
			switch {
			case a.val == flag && i+1 < len(argv):
				if maybe(argv[i+1]) {
					taintLookup(sc)
					return
				}
			case strings.HasPrefix(a.val, flag) && len(a.val) > len(flag):
				if maybe(arg{val: a.val[len(flag):], literal: a.literal, glob: a.glob}) {
					taintLookup(sc)
					return
				}
			}
		}
		return
	}
	for _, a := range argv[1:] {
		if maybe(a) {
			taintLookup(sc)
			return
		}
	}
}

// builtinTarget strips the precommands that run a builtin as itself
// (builtin, command without -v or -V, zsh's noglob, nocorrect and -) and
// returns the words of the command they run.
func builtinTarget(argv []arg) []arg {
	for len(argv) > 0 && argv[0].literal {
		switch foldName(argv[0].val) {
		case "builtin", "noglob", "nocorrect", "-":
			argv = argv[1:]
		case "command":
			argv = argv[1:]
			for len(argv) > 0 && argv[0].literal && strings.HasPrefix(argv[0].val, "-") {
				if strings.ContainsAny(argv[0].val, "vV") {
					return nil // command -v only looks a name up
				}
				done := argv[0].val == "--"
				argv = argv[1:]
				if done {
					break
				}
			}
		default:
			return argv
		}
	}
	return argv
}

// prefixIFS reads an IFS prefix assignment (IFS=_ cmd), which lasts for the
// one command. It changes word splitting only in shell text that command
// runs in this shell: eval's and source's (IFS=_ eval '$X' splits at _),
// an alias, a function the line defines, or a name known only at run time,
// looking through the precommands builtinTarget strips. A program it starts
// doesn't take IFS from its environment, and its own words are expanded
// before the assignment. The line's functions may be defined after this
// call in the text, so a literal name is kept for settleIFS.
func (c *classifier) prefixIFS(argv []arg, sc *scope) {
	if !argv[0].literal {
		c.ifsSet = true
		return
	}
	if _, ok := sc.aliases[argv[0].val]; ok {
		c.ifsSet = true
		return
	}
	target := builtinTarget(argv)
	if len(target) == 0 {
		return // command -v only looks a name up
	}
	cmd := target[0]
	if !cmd.literal {
		c.ifsSet = true
		return
	}
	switch foldName(path.Base(cmd.val)) {
	case "eval", "source", ".":
		c.ifsSet = true
		return
	}
	c.ifsCalls[cmd.val] = true
}

// settleIFS sets ifsSet when a command an IFS prefix covered is a function
// the line defines, or when arithmetic reads a name that can reach text
// mentioning IFS, which evaluating it may assign (v=IFS=_; $((v))).
func (c *classifier) settleIFS() {
	for n := range c.ifsCalls {
		if c.funcNames[n] {
			c.ifsSet = true
			return
		}
	}
	if c.arithReaches(c.ifsNames) {
		c.ifsSet = true
	}
}

// noteIFS records a command that may assign IFS for the rest of the line: a
// literal word naming it (read IFS, printf -v IFS, unset IFS), a
// variable-writing builtin with a name slot only known at run time
// (read "$n", printf -v "$n"), eval of run-time text, and integer and float
// (their assignments are arithmetic). Other words of those builtins are
// values (printf '%s' "$x"), and a sourced file is opaque code like any
// script the line runs.
func (c *classifier) noteIFS(argv []arg) {
	for _, a := range argv {
		if a.literal && strings.Contains(a.val, "IFS") {
			c.ifsSet = true
			return
		}
	}
	argv = builtinTarget(argv)
	if len(argv) == 0 || !argv[0].literal {
		return
	}
	base := foldName(path.Base(argv[0].val))
	switch base {
	case "integer", "float":
		c.ifsSet = true
		return
	case "eval":
		for _, a := range argv[1:] {
			if !a.literal {
				c.ifsSet = true
				return
			}
		}
		return
	}
	if !varWriters[base] {
		return
	}
	known := slotBuiltins[base]
	slots := nameSlots(base, argv)
	for i, a := range argv[1:] {
		if !a.literal && (!known || slots[i+1]) {
			c.ifsSet = true
			return
		}
	}
}

// slotBuiltins are the variable writers nameSlots reads the name slots of;
// for any other, every word may be a name.
var slotBuiltins = map[string]bool{
	"read": true, "mapfile": true, "readarray": true, "printf": true, "print": true,
	"wait": true, "getopts": true, "unset": true, "vared": true, "let": true,
	"declare": true, "typeset": true, "local": true, "export": true, "readonly": true,
}

// nameEvaluators are builtins that evaluate an argument as a variable name
// with a subscript, or as arithmetic, so a command substitution in a quoted
// literal runs: read 'a[$(cmd)]', unset 'a[$(cmd)]', let 'x=a[$(cmd)]'.
var nameEvaluators = map[string]bool{
	"read": true, "mapfile": true, "readarray": true, "getopts": true, "unset": true, "let": true,
	"declare": true, "typeset": true, "local": true, "export": true, "readonly": true, "wait": true,
	"integer": true, "float": true, "vared": true,
}

// nameSinks marks such an argument unresolved. test and [ evaluate only the
// operand of -v and -R, and printf and print only the name after -v.
//
// A word in a name slot (read's names, unset's, printf -v's) known only at
// run time is a program's output, which the design accepts (see
// substNames). A literal name there is assigned what the command's own
// words and a literal standard input hold (read v <<< 'a[$(cmd)]'), for
// arithVerdict. That text is read once, and every slot shares what it
// mentions, so many names (unset a1 ... aN) cost one reading, not one each.
func (c *classifier) nameSinks(argv []arg, sc *scope, via string, in *stdin) {
	if !argv[0].literal {
		return
	}
	base := foldName(path.Base(argv[0].val))
	slots := nameSlots(base, argv)
	var facts *valueFacts
	shared := func() valueFacts {
		if facts == nil {
			var text []string
			for _, a := range argv[1:] {
				if a.literal {
					text = append(text, a.val)
				}
			}
			if in != nil && in.literal {
				text = append(text, in.text)
			} else if in != nil && in.known != "" {
				text = append(text, in.known)
			}
			f := c.textFacts(strings.Join(text, " "))
			facts = &f
		}
		return *facts
	}
	for i, a := range argv[1:] {
		if !c.step() {
			return
		}
		prev := argv[i].val // argv[i] is the word before a
		slot := slots[i+1] ||
			(base == "test" || base == "[") && (prev == "-v" || prev == "-R")
		eval := slot || nameEvaluators[base]
		if !eval {
			continue
		}
		if hasSubstText(a.val) {
			c.unresolved(ReasonEvalSink, c.catalog(), words(argv), sc, via)
			return
		}
		if slots[i+1] && (a.literal || a.glob && !strings.Contains(a.val, NonLiteral)) {
			name, _, _ := strings.Cut(a.val, "=")
			name, _, _ = strings.Cut(name, "[")
			name = strings.TrimSuffix(name, "+")
			if base != "unset" {
				c.slotAssign(name, sc, via)
			} else {
				sc.noteWrite(name)
			}
			if c.probing && base == "read" {
				// In a probe the line read is the matched file's name
				// (find | while read f). read isn't allowlisted, so the
				// scope's values break after it: the name is kept here.
				c.probeRead[name] = sc
			}
			c.noteFacts(name, shared())
			if base == "integer" || base == "float" {
				c.intNames[name] = true
			}
		}
	}
}

// valueOpts are the options of the name-writing builtins whose value is not
// a name: read -p prompt, mapfile -u fd. read -a and printf -v take a name.
var valueOpts = map[string]string{
	"read":      "dinNptu",
	"mapfile":   "dnOsuCc",
	"readarray": "dnOsuCc",
}

// nameSlots marks the argv positions a builtin reads as variable names.
func nameSlots(base string, argv []arg) map[int]bool {
	slots := map[int]bool{}
	switch base {
	case "read", "mapfile", "readarray":
		vals := valueOpts[base]
		opts := true
		for i := 1; i < len(argv); i++ {
			v := argv[i].val
			if opts && v == "--" {
				opts = false
				continue
			}
			if opts && argv[i].literal && len(v) > 1 && v[0] == '-' {
				for k := 1; k < len(v); k++ {
					if strings.IndexByte(vals, v[k]) < 0 && v[k] != 'a' {
						continue
					}
					// The option's value is the rest of the word or the
					// next word.
					if k == len(v)-1 {
						i++
						slots[i] = v[k] == 'a'
					}
					break
				}
				continue
			}
			opts = false
			slots[i] = true
		}
	case "printf", "print":
		for i := 1; i+1 < len(argv); i++ {
			if argv[i].val == "-v" {
				slots[i+1] = true
				break
			}
		}
	case "wait":
		for i := 1; i+1 < len(argv); i++ {
			if argv[i].val == "-p" {
				slots[i+1] = true
			}
		}
	case "getopts":
		if len(argv) > 2 {
			slots[2] = true
		}
	case "unset", "vared", "let", "declare", "typeset", "local", "export", "readonly", "integer", "float":
		for i := 1; i < len(argv); i++ {
			if argv[i].literal && strings.HasPrefix(argv[i].val, "-") {
				continue
			}
			slots[i] = true
		}
	}
	return slots
}

// allowlistedArgv is allowlisted for an evaluated command.
func (c *classifier) allowlistedArgv(argv []arg, sc *scope) bool {
	if !argv[0].literal {
		return false
	}
	switch argv[0].val {
	case "echo", "true", ":", "test", "[", "export":
		return true
	case "printf":
		for _, a := range argv[1:] {
			if a.val == "-v" {
				return false
			}
		}
		return true
	case "cd":
		return len(argv) == 1 || (len(argv) == 2 && argv[1].literal)
	case "shift":
		// shift changes only the positional parameters, which
		// shiftPositional moves or forgets; a function named shift may do
		// anything.
		if c.lineDefinesShift() {
			return false
		}
		return len(argv) == 1 || (len(argv) == 2 && argv[1].literal)
	case "set":
		// set -- changes only the positional parameters, which
		// setPositional binds or forgets; a function named set may do
		// anything, and an option may change more.
		return len(argv) >= 2 && argv[1].literal && argv[1].val == "--" && !c.lineDefinesSet()
	}
	return false
}

// keepsVars reports a command that can't change the shell's variables: one
// allowlistedArgv follows, a program (runsProgram), a function the line
// defines whose body can't (bodyKeeps), the same behind builtin, command or
// a zsh precommand modifier, which only choose what runs, or command -v,
// which only looks a name up. Any other command drops them (breakVars).
func (c *classifier) keepsVars(argv []arg, sc *scope) bool {
	if c.allowlistedArgv(argv, sc) {
		return true
	}
	own := builtinTarget(argv)
	if own == nil {
		return len(argv) > 0
	}
	if len(own) == 0 || !own[0].literal {
		return false
	}
	if len(own) < len(argv) && c.allowlistedArgv(own, sc) {
		return true
	}
	name := own[0].val
	if _, alias := sc.aliases[name]; !alias && c.funcNames[name] {
		return c.bodyKeeps(name, sc)
	} else if name == "wait" && !alias && !c.lineFuncs[name] {
		return waitKeeps(own[1:])
	}
	return c.runsProgram(name, sc) && (name != "stat" || !statAssigns(own[1:]))
}

// waitKeeps reports the words after a wait that writes no variable: jobs
// and process ids, all literal. An option may be bash's -p NAME, and so may
// a word known only at run time.
func waitKeeps(words []arg) bool {
	return !slices.ContainsFunc(words, func(a arg) bool { return !a.literal || strings.HasPrefix(a.val, "-") })
}

// bodyKeeps reports a function the line defines none of whose bodies can
// change its caller's variables (oneBodyKeeps). keptOf counts the bodies of
// each name read already: one of them that comes to change them, through a
// function it calls, marks the name (drops).
func (c *classifier) bodyKeeps(f string, sc *scope) bool {
	if c.funcBodies[f] == nil || c.drops.names[f] {
		return false
	}
	bodies := c.bodiesOf[f]
	for _, body := range bodies[c.keptOf[f]:] {
		if !c.oneBodyKeeps(body, sc) {
			return false
		}
	}
	if c.keptOf == nil {
		c.keptOf = map[string]int{}
	}
	c.keptOf[f] = len(bodies)
	return true
}

// oneBodyKeeps reports a body that can't change its caller's variables
// (textKeeps). The answer is kept for each body until a function it calls is
// bound to a body that does (noteBody); a body that calls itself, directly
// or through another, is read as changing them.
func (c *classifier) oneBodyKeeps(body *syntax.Stmt, sc *scope) bool {
	if c.drops.bodies[body] {
		return false
	}
	if v, ok := c.keepBodies[body]; ok {
		return v
	}
	if c.keepBodies == nil {
		c.keepBodies = map[*syntax.Stmt]bool{}
	}
	c.keepBodies[body] = false
	v := c.textKeeps(body, sc)
	c.keepBodies[body] = v
	if !v {
		c.markBody(&c.drops, body)
	}
	return v
}

// textKeeps reports a body every command of which keeps the variables
// (keepsVars, read from its words with any word that isn't one plain literal
// known only at run time) and isn't export or a move (cd, pushd, ...), which
// keepsVars allows only because the walk follows them in the caller's own
// scope, or is return, exit, break or continue with digits for words. It
// holds no assignment but a prefix to a program or one to a name a local,
// declare or typeset among the body's own commands made local before it
// (with no -g, +, -n or word known only at run time, so the declaration
// runs and keeps the name to the call), no other declaration, no arithmetic
// (which may assign, or evaluate a name whose value assigns), no
// ${NAME=word}, subscript, slice or zsh flag, no [[ ]] comparing numbers
// (arithmetic too) or matching =~ (which sets BASH_REMATCH or MATCH), no
// printf whose first word may be an option (-v), no {var} redirect, for or
// select loop, named coprocess or function definition. A body in ( ) runs in
// a subshell, which can't change its caller's variables whatever it runs,
// and so does a command in the background (runsApart).
func (c *classifier) textKeeps(body *syntax.Stmt, sc *scope) bool {
	top := map[*syntax.DeclClause]bool{}
	switch b := body.Cmd.(type) {
	case *syntax.Subshell:
		return true
	case *syntax.Block:
		for _, s := range b.Stmts {
			// One run in the background declares nothing here.
			if d, ok := s.Cmd.(*syntax.DeclClause); ok && (!runsApart(s) || c.bgShared()) {
				top[d] = true
			}
		}
	}
	keeps := true
	prefix := map[*syntax.Assign]bool{}
	locals := map[string]bool{}
	syntax.Walk(body, func(n syntax.Node) bool {
		if !keeps {
			return false
		}
		switch x := n.(type) {
		case *syntax.Stmt:
			return !runsApart(x) || c.bgShared()
		case *syntax.CallExpr:
			if len(x.Args) == 0 {
				break
			}
			argv := make([]arg, 0, len(x.Args))
			for _, w := range x.Args {
				v := w.Lit()
				argv = append(argv, arg{val: v, literal: v != "" && !strings.Contains(v, `\`)})
			}
			at := 0
			if own := builtinTarget(argv); len(own) > 0 {
				at = len(argv) - len(own)
			}
			name := argv[at].val
			c.drops.addCall(body, name)
			if name == "export" || foldName(name) == "export" || isMover(name) {
				keeps = false
				break
			}
			switch name {
			case "return", "exit", "break", "continue":
				for _, a := range argv[at+1:] {
					keeps = keeps && a.literal && isDigits(a.val)
				}
				return keeps
			}
			if name == "stat" {
				// keepsVars reads its options, quoted ones too.
				argv = append(argv[:at+1], textArgs(x.Args[at+1:])...)
			}
			if name == "printf" || foldName(name) == "printf" {
				if at+1 >= len(x.Args) {
					keeps = false
					break
				}
				if f, ok := formatWord(x.Args[at+1]); !ok || strings.HasPrefix(f, "-") {
					keeps = false
					break
				}
			}
			if !c.keepsVars(argv, sc) {
				keeps = false
				break
			}
			if argv[0].literal && c.runsProgram(argv[0].val, sc) {
				for _, a := range x.Assigns {
					prefix[a] = true
				}
			}
		case *syntax.Assign:
			keeps = x.Index == nil && (prefix[x] && x.Array == nil && !x.Append || x.Name != nil && locals[x.Name.Value])
		case *syntax.ArrayElem:
			keeps = x.Index == nil
		case *syntax.DeclClause:
			v := ""
			if x.Variant != nil {
				v = x.Variant.Value
			}
			if !top[x] || v != "local" && v != "declare" && v != "typeset" || declSeals(x) {
				keeps = false
				break
			}
			for _, a := range x.Args {
				if a.Name != nil {
					locals[a.Name.Value] = true
				} else if o := a.Value.Lit(); !strings.HasPrefix(o, "-") || strings.Contains(o, "g") {
					keeps = false
				}
			}
		case *syntax.ParamExp:
			// ${!x} reads x's value as a name, whose subscript is arithmetic.
			keeps = !x.Excl && x.Index == nil && x.Slice == nil && x.Flags == nil && (x.Exp == nil ||
				x.Exp.Op != syntax.AssignUnset && x.Exp.Op != syntax.AssignUnsetOrNull && x.Exp.Op != syntax.OtherParamOps)
		case *syntax.BinaryTest:
			switch x.Op {
			case syntax.TsReMatch, syntax.TsEql, syntax.TsNeq, syntax.TsLeq, syntax.TsGeq, syntax.TsLss, syntax.TsGtr:
				keeps = false
			}
		case *syntax.UnaryTest:
			keeps = x.Op != syntax.TsVarSet && x.Op != syntax.TsRefVar
		case *syntax.Redirect:
			keeps = x.N == nil || !strings.HasPrefix(x.N.Value, "{")
		case *syntax.CoprocClause:
			// bash sets a variable of the coprocess's name.
			keeps = x.Name == nil
			return keeps && c.bgShared()
		case *syntax.LetClause, *syntax.ArithmCmd, *syntax.ArithmExp, *syntax.CStyleLoop,
			*syntax.ForClause, *syntax.FuncDecl:
			keeps = false
		}
		return keeps
	})
	return keeps
}

// runsProgram reports a command name that runs a program: a literal word
// that isn't a bash or zsh builtin (a zsh module's included, see
// moduleBuiltins), a zsh precommand modifier, a function
// the line defines anywhere, or an alias the walker knows. A program runs in
// a process of its own, so it can't change the shell's variables. A name
// that runs a function the shell inherited from its environment is read as
// the program, as everywhere else in the walk.
func (c *classifier) runsProgram(name string, sc *scope) bool {
	if name == "" || name == "-" || name == "nocorrect" || knownBuiltin(name) || knownBuiltin(foldName(name)) {
		return false
	}
	if moduleBuiltins[name] || c.funcNames[name] || c.lineFuncs[name] {
		return false
	}
	_, alias := sc.aliases[name]
	return !alias
}

// noteText reads f, a text about to be walked, for what counts wherever it
// stands, in any body or substitution: it adds the names of the functions f
// defines to lineFuncs, and what its declarations do to later assignments to
// facts, if not nil (noteDecl, noteFixed), or to facts.apart for one in a
// background command.
func (c *classifier) noteText(f *syntax.File, facts *lineFacts) {
	var fixed, apartFixed []string
	// apart is the outermost background command the walk is in, and open
	// counts the nodes entered in it.
	var apart syntax.Node
	open, anyApart := 0, false
	syntax.Walk(f, func(n syntax.Node) bool {
		if n == nil {
			if apart != nil {
				if open--; open == 0 {
					apart = nil
				}
			}
			return true
		}
		if apart == nil && !c.bgShared() {
			switch x := n.(type) {
			case *syntax.Stmt:
				if runsApart(x) {
					apart = x
				}
			case *syntax.CoprocClause:
				apart = x
			}
			anyApart = anyApart || apart != nil
		}
		if apart != nil {
			open++
		}
		switch d := n.(type) {
		case *syntax.DeclClause:
			switch {
			case facts == nil:
			case apart == nil:
				fixed = append(fixed, facts.noteDecl(d)...)
			default:
				if facts.apart == nil {
					facts.apart = &lineFacts{}
				}
				apartFixed = append(apartFixed, facts.apart.noteDecl(d)...)
			}
		case *syntax.FuncDecl:
			if c.lineFuncs == nil {
				c.lineFuncs = map[string]bool{}
			}
			if d.Name != nil {
				c.lineFuncs[d.Name.Value] = true
			}
			for _, name := range d.Names {
				c.lineFuncs[name.Value] = true
			}
		}
		return true
	})
	if facts == nil {
		return
	}
	facts.noteFixed(f, fixed, c.bgShared())
	// An attribute given in the background may be the shell's own too.
	c.bgChanged = c.bgChanged || c.zsh && facts.apart != nil
	if fixed = append(fixed, apartFixed...); anyApart && len(fixed) > 0 {
		if facts.apart == nil {
			facts.apart = &lineFacts{}
		}
		facts.apart.noteFixed(f, fixed, true)
	}
}

// sealNames are the commands that may change any variable, or how a later
// assignment lands: eval and source run text the walker may not see, a trap
// may run before each command (DEBUG), and a declarer reached as a call
// (builtin declare, a quoted name) may make a nameref.
var sealNames = opts(".", "source", "eval", "trap", "declare", "typeset", "local", "readonly", "integer", "float")

// sealsVars reports a command after which no variable resolves, whatever
// the line assigns it (scope.seal): one whose name is known only at run
// time, one of sealNames, or a call to a function the line defines whose
// body runs one (bodySeals).
func (c *classifier) sealsVars(argv []arg, sc *scope) bool {
	own := builtinTarget(argv)
	if len(own) == 0 {
		return false
	}
	if !own[0].literal || sealNames[own[0].val] || sealNames[foldName(own[0].val)] {
		return true
	}
	return c.funcNames[own[0].val] && c.bodySeals(own[0].val)
}

// bodySeals reports a function the line defines one of whose bodies, or a
// function the line defines that it calls, runs a command sealsVars names or
// makes a nameref (declSeals). noteBody reads it from each body's text, as a
// call may run it in any scope.
func (c *classifier) bodySeals(f string) bool {
	return c.funcBodies[f] == nil || c.seals.names[f]
}

// bodyMarks is a property of functions that passes from a function to every
// body calling it: the bodies and names that have it, and the bodies that
// call each name. A name has it once any body the line gave it does, as a
// definition that may not run (after &&, in a subshell) may not have
// replaced the one before. Each name and body is marked once and a mark is
// never taken back, so the whole costs what the bodies' calls do however
// the definitions and calls are ordered.
type bodyMarks struct {
	bodies  map[*syntax.Stmt]bool
	names   map[string]bool
	callers map[string][]*syntax.Stmt
}

func (m *bodyMarks) addCall(body *syntax.Stmt, name string) {
	if m.callers == nil {
		m.callers = map[string][]*syntax.Stmt{}
	}
	m.callers[name] = append(m.callers[name], body)
}

// markBody marks body, the names bound to it (namesOf) and all that reach
// them.
func (c *classifier) markBody(m *bodyMarks, body *syntax.Stmt) {
	if m.bodies[body] {
		return
	}
	if m.bodies == nil {
		m.bodies = map[*syntax.Stmt]bool{}
	}
	m.bodies[body] = true
	for _, f := range c.namesOf[body] {
		c.markName(m, f)
	}
}

// markName marks the name f and all that reach it.
func (c *classifier) markName(m *bodyMarks, f string) {
	if m.names[f] {
		return
	}
	if m.names == nil {
		m.names = map[string]bool{}
	}
	if m.bodies == nil {
		m.bodies = map[*syntax.Stmt]bool{}
	}
	m.names[f] = true
	pending := []string{f}
	for len(pending) > 0 {
		n := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		for _, body := range m.callers[n] {
			if m.bodies[body] {
				continue
			}
			m.bodies[body] = true
			for _, g := range c.namesOf[body] {
				if !m.names[g] {
					m.names[g] = true
					pending = append(pending, g)
				}
			}
		}
	}
}

// noteBody records, the first time f is bound to body, what that makes the
// functions calling f do to the variables: seals from the text of every
// body, read once, and drops only where a body already read calls f, as
// bodyKeeps reads the rest at a call.
func (c *classifier) noteBody(f string, body *syntax.Stmt, sc *scope) {
	e := execEdge{f, body}
	if body == nil || c.bound[e] {
		return
	}
	if c.bound == nil {
		c.bound = map[execEdge]bool{}
		c.bodiesOf = map[string][]*syntax.Stmt{}
		c.namesOf = map[*syntax.Stmt][]string{}
	}
	c.bound[e] = true
	first := len(c.namesOf[body]) == 0
	c.bodiesOf[f] = append(c.bodiesOf[f], body)
	c.namesOf[body] = append(c.namesOf[body], f)
	c.reach = nil
	if first {
		c.newBodies = append(c.newBodies, body)
		seals, calls := c.textSeals(body)
		for _, g := range calls {
			c.seals.addCall(body, g)
			seals = seals || c.seals.names[g]
		}
		if seals {
			c.markBody(&c.seals, body)
		}
	}
	if c.seals.bodies[body] {
		c.markName(&c.seals, f)
	}
	if len(c.drops.callers[f]) > 0 && !c.oneBodyKeeps(body, sc) {
		c.markName(&c.drops, f)
	}
}

// runsByItself drops the variables for a definition whose body runs with no
// call to it: zsh runs an anonymous function (no names) where it stands,
// and one named for a trap whenever the trap fires, before each later
// command with TRAPDEBUG. One that can't change them leaves them.
func (c *classifier) runsByItself(names []string, body *syntax.Stmt, sc *scope) {
	trap := slices.ContainsFunc(names, isTrapFunc)
	if len(names) == 0 {
		// Noted under a name no line can write, so a body around it finds
		// what it does without reading it again (noted). A body walked
		// again keeps the name it has.
		if len(c.namesOf[body]) == 0 {
			c.noteBody("\x00anonymous"+strconv.Itoa(len(c.namesOf)), body, sc)
		}
	} else if !trap {
		return
	}
	if c.textKeeps(body, sc) {
		return
	}
	sc.breakOthers()
	if trap || c.seals.bodies[body] {
		sc.seal()
	}
}

// noted is the names of a function defined inside a body, once the walk of
// that definition has noted its own body (noteBody): the body around it
// then counts as calling it, and needn't read its text. Reading it at every
// level would cost the square of the nesting.
func (c *classifier) noted(d *syntax.FuncDecl) []string {
	return c.namesOf[d.Body]
}

// isTrapFunc reports a name zsh runs as a trap: TRAP and a signal's name.
func isTrapFunc(name string) bool { return strings.HasPrefix(name, "TRAP") }

// textSeals reports a body whose own text runs a command sealsVars names,
// makes a nameref or defines a trap's function (isTrapFunc), and, when it
// doesn't, the names it calls or defines (noted). A command word that isn't
// one plain literal (quoted, escaped, expanded) may be any command, so it
// seals. A command in the background does none of this to the caller.
func (c *classifier) textSeals(body *syntax.Stmt) (seals bool, calls []string) {
	called := map[string]bool{}
	syntax.Walk(body, func(n syntax.Node) bool {
		if seals {
			return false
		}
		switch x := n.(type) {
		case *syntax.Stmt:
			return !runsApart(x) || c.bgShared()
		case *syntax.CoprocClause:
			return c.bgShared()
		case *syntax.CallExpr:
			var argv []arg
			for _, w := range x.Args {
				v := w.Lit()
				argv = append(argv, arg{val: v, literal: v != "" && !strings.Contains(v, `\`)})
			}
			own := builtinTarget(argv)
			if len(own) == 0 {
				return true
			}
			if !own[0].literal || sealNames[own[0].val] || sealNames[foldName(own[0].val)] {
				seals = true
			} else if g := own[0].val; !called[g] {
				called[g] = true
				calls = append(calls, g)
			}
		case *syntax.DeclClause:
			seals = declSeals(x)
		case *syntax.FuncDecl:
			seals = x.Name != nil && isTrapFunc(x.Name.Value) ||
				slices.ContainsFunc(x.Names, func(n *syntax.Lit) bool { return isTrapFunc(n.Value) })
			if inner := c.noted(x); len(inner) > 0 {
				for _, g := range inner {
					if !called[g] {
						called[g] = true
						calls = append(calls, g)
					}
				}
				return false
			}
		}
		return !seals
	})
	return seals, calls
}

// declSeals reports a declare, local, typeset or readonly that may make a
// nameref: nameref itself, an -n option, or a word known only at run time,
// which may be one.
func declSeals(d *syntax.DeclClause) bool {
	if d.Variant != nil && d.Variant.Value == "nameref" {
		return true
	}
	for _, a := range d.Args {
		if a.Name != nil || a.Value == nil {
			continue
		}
		v := a.Value.Lit()
		if v == "" || strings.Contains(v, `\`) || (v[0] == '-' && strings.Contains(v[1:], "n")) {
			return true
		}
	}
	return false
}

// isMover reports a name the shell's cd, chdir, pushd or popd goes by.
func isMover(name string) bool {
	switch foldName(name) {
	case "cd", "chdir", "pushd", "popd":
		return true
	}
	return false
}

// lineDefinesShift reports a line that defines a function named shift
// anywhere: this walk has read one, or an earlier walk of the line did.
func (c *classifier) lineDefinesShift() bool {
	return c.shiftFunc || c.shiftDefined
}

// lineDefinesSet is lineDefinesShift for set: a function named set anywhere
// on the line, or one a probe's caller has read.
func (c *classifier) lineDefinesSet() bool {
	return c.setFunc || c.setDefined || c.funcNames["set"]
}

// movedPWD notes what a cd, chdir, pushd or popd leaves in PWD. The shell
// sets PWD to the directory a move reaches, so after one the rest of an &&
// list runs only after (classifier.chain), $PWD is the shell's directory
// again. A move elsewhere may have failed and left PWD as it was, and
// after readonly PWD (pwdFixed) a move leaves PWD naming the directory
// before it. pushd -n and popd -n change the stack only, and an empty
// operand (cd "") may not move. A function of the mover's name, which the
// line may define anywhere (moverFunc, moverDefined), runs in place of the
// builtin unless builtin, or bash's command, runs the builtin itself: the
// function may not move, so PWD is left as it was. zsh's command runs an
// external program, which doesn't move the shell.
func (c *classifier) movedPWD(argv, own []arg, call *syntax.CallExpr, sc *scope) {
	mayStay := false
	if name := foldName(own[0].val); name == "pushd" || name == "popd" {
		for _, a := range own[1:] {
			if !a.literal || strings.HasPrefix(a.val, "-") && strings.Contains(a.val, "n") {
				mayStay = true
			}
		}
	}
	for _, a := range own[1:] {
		if a.literal && a.val == "" {
			mayStay = true
		}
	}
	bypass := false
	for _, a := range argv[:len(argv)-len(own)] {
		switch foldName(a.val) {
		case "builtin":
			bypass = true
		case "command":
			bypass = bypass || !c.zsh
		}
	}
	if !bypass && (c.moverFunc || c.moverDefined) {
		mayStay = true
	}
	switch {
	case c.pwdFixed:
		sc.noteWrite("PWD")
	case !mayStay && c.chain != nil && !assignsName(call.Assigns, "PWD"):
		sc.pwdReset = true
	}
}

// cd follows a cd, chdir or pushd into sc's directory. prefixHome says the
// cd carries a prefix HOME assignment (HOME=/x cd), which moves a bare cd to
// that value, and prefixOld a prefix OLDPWD assignment, which cd - reads.
// The caller sets the previous directory afterwards.
func (c *classifier) cd(argv []arg, sc *scope, prefixHome, prefixOld bool) {
	sc.homeAt = "" // walkCall sets it again after a move to a $HOME directory
	if plain, abs := plainCd(argv, sc.physical); !plain {
		sc.elsewhere = true
	} else if abs {
		sc.elsewhere = false
	}
	if len(argv) < 2 {
		// A bare cd moves to $HOME: the line's home (homeDir) with tilde
		// expansion on. Under a prefix HOME, or a HOME the walker can't
		// know, the directory isn't known, and a later relative write
		// could land anywhere, so it is unresolved.
		if home, ok := c.homeDir(sc); ok && !prefixHome {
			// A known home is a directory the gate can see, even after the
			// walker lost track of the one before.
			sc.dir, sc.dirKnown, sc.sourced = home, true, ""
			return
		}
		sc.dirKnown = false
		if c.opts.HomeOf != nil {
			c.tildeUnresolved(sc, "")
		}
		return
	}
	a := argv[len(argv)-1]
	if a.over == overRange && c.opts.limits != nil {
		c.opts.limits.rangeDir = true
	}
	// cd - and cd ~- go to OLDPWD: the directory the last move left, when
	// the walker saw that move and the line hasn't written OLDPWD. Any
	// other is a directory the walker doesn't know.
	back := func(rest string) {
		if !sc.oldSet || sc.oldWritten || prefixOld {
			sc.backToUnfollowed(c.chain != nil && sc.oldSet)
			return
		}
		sc.goBack(sc.old)
		if rest != "" {
			if !a.literal || !sc.dirKnown || !c.grow(0, len(sc.dir)+len(rest)) {
				sc.dirKnown = false
				return
			}
			sc.dir = path.Join(sc.dir, rest)
		}
	}
	if a.tilde {
		// Any ~ prefix other than ~- that can't be expanded names a
		// directory nobody knows.
		if a.val == "~-" || strings.HasPrefix(a.val, "~-/") {
			back(strings.TrimPrefix(strings.TrimPrefix(a.val, "~-"), "/"))
		} else {
			sc.dirKnown = false
			c.tildeUnresolved(sc, "")
		}
		return
	}
	if a.literal && a.val == "-" {
		back("")
		return
	}
	if m, ok := c.cdGlob(a, sc); ok {
		a = m
	}
	if !a.literal || strings.HasPrefix(a.val, "-") || strings.HasPrefix(a.val, UnknownPart) {
		sc.dirKnown = false
		return
	}
	var dir string
	switch {
	case strings.HasPrefix(a.val, "/"):
		dir = path.Clean(a.val)
	case sc.dirKnown && sc.dir != "":
		dir = path.Join(sc.dir, a.val)
	default:
		sc.dirKnown = false
		return
	}
	// Every step builds a new directory string from the last one, so a
	// chain of cd d; or git -C d costs the square of its length: the
	// bytes built count against the expansion budget.
	if !c.grow(0, len(dir)) {
		sc.dirKnown = false
		return
	}
	// With -P a .. goes up from where a link before it leads, which only the
	// file system can say, so the operand is kept as written beside the
	// directory its names give. A later relative move carries it on.
	if from, moved := c.physDirs[sc.dir]; physicalCd(argv) || moved && !path.IsAbs(a.val) {
		if !moved {
			from = sc.dir
		}
		raw := a.val
		if !path.IsAbs(raw) {
			raw = strings.TrimSuffix(from, "/") + "/" + raw
		}
		if !c.grow(0, len(raw)) {
			sc.dirKnown = false
			return
		}
		if c.physDirs == nil {
			c.physDirs = map[string]string{}
		}
		c.physDirs[dir] = raw
	}
	// An absolute directory is known again after one that wasn't.
	sc.dir, sc.dirKnown = dir, true
	if path.IsAbs(a.val) {
		sc.sourced = ""
	}
}

// cdGlob reads a cd operand that is a glob as the shell does, expanded where
// the shell is before cd runs. The walker doesn't read the filesystem, so it
// lists the word (Result.PatternWords) for the gate to expand, and the gate
// reads the line again with the names it matched (Options.Matches). One name
// is the directory cd moves to, returned as a literal operand. Several give
// cd several operands, which bash refuses and zsh reads as a substitution,
// so where the shell ends up isn't known: that is unresolved, as a write
// could follow it anywhere. A word with no match, or one not matched yet,
// leaves the operand as it was.
func (c *classifier) cdGlob(a arg, sc *scope) (arg, bool) {
	names := c.globNames(a, sc)
	switch {
	case len(names) == 1 && c.grow(0, len(names[0])):
		return arg{val: names[0], literal: true, via: a.via}, true
	case len(names) > 1:
		c.addOp(Operation{Kind: Unresolved, CouldBe: []Kind{GateWrite}, Reason: ReasonGlobDir, Dir: sc.dirOrEmpty()})
	}
	return a, false
}

// globNames lists a word that is a glob the shell expands (Result.PatternWords)
// when the directory it is expanded in is known, and returns the names the
// gate matched for it (Options.Matches): none on the first reading, or for a
// word that matched nothing.
func (c *classifier) globNames(a arg, sc *scope) []string {
	if !a.glob || a.tilde || a.hasQual || a.procSubst || strings.Contains(a.val, NonLiteral) || c.probing {
		return nil
	}
	dir := sc.dirOrEmpty()
	if !sc.dirKnown || !path.IsAbs(dir) {
		return nil
	}
	pw := PatternWord{Word: a.val, Pattern: a.pattern(), Dir: dir}
	if !c.seenPattern[pw] {
		if c.seenPattern == nil {
			c.seenPattern = map[PatternWord]bool{}
		}
		c.seenPattern[pw] = true
		c.patternWords = append(c.patternWords, pw)
	}
	return c.opts.Matches[pw]
}

// plainCd reports whether argv is a cd with a directory and nothing else, or
// a bare cd, and whether it leads to the same place from anywhere. One that
// goes up by .. isn't plain while the shell is set to follow links first
// (physical).
func plainCd(argv []arg, physical bool) (plain, abs bool) {
	if name := foldName(argv[0].val); name != "cd" && name != "chdir" || len(argv) > 2 {
		return false, false
	}
	if len(argv) < 2 {
		return true, true
	}
	a := argv[1]
	if !a.literal || a.tilde || strings.HasPrefix(a.val, "-") || physical && strings.Contains("/"+a.val+"/", "/../") {
		return false, false
	}
	return true, path.IsAbs(a.val)
}

// physicalCd reports a cd given -P, alone or among its short options, whose
// operand holds a .. component.
func physicalCd(argv []arg) bool {
	if !strings.Contains("/"+argv[len(argv)-1].val+"/", "/../") {
		return false
	}
	for _, a := range argv[1 : len(argv)-1] {
		if len(a.val) > 1 && a.val[0] == '-' && a.val[1] != '-' && strings.Contains(a.val, "P") {
			return true
		}
	}
	return false
}

// stackIndex reports whether a is a literal +N or -N: a stack entry to cd,
// chdir, pushd and popd.
func stackIndex(a arg) bool {
	if !a.literal || len(a.val) < 2 || (a.val[0] != '+' && a.val[0] != '-') {
		return false
	}
	for _, r := range a.val[1:] {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// homeKeepsDir lists the files under the home directory that only set the
// environment when sourced: a toolchain's environment script.
var homeKeepsDir = []string{".cargo/env", ".nvm/nvm.sh", ".sdkman/bin/sdkman-init.sh", ".ghcup/env"}

// leadCall reports whether call may stay in the line's leading segment
// (classifier.lead): a cd, pushd, popd, source or . whose words are all
// literals, plain or quoted (quotedLit), with no assignment.
func leadCall(call *syntax.CallExpr) bool {
	if len(call.Assigns) > 0 || len(call.Args) == 0 {
		return false
	}
	for _, w := range call.Args {
		if w.Lit() == "" && !quotedLit(w) {
			return false
		}
	}
	switch call.Args[0].Lit() {
	case "cd", "pushd", "popd", "source", ".":
		return true
	}
	return false
}

// quotedLit reports whether w is made only of literal text, some of it in
// plain single or double quotes ("/tmp/x", sub/"a b"), and isn't empty. An
// expansion inside the quotes, or a $'...' or $"..." string, isn't literal.
func quotedLit(w *syntax.Word) bool {
	text := false
	for _, p := range w.Parts {
		switch p := p.(type) {
		case *syntax.Lit:
			text = text || p.Value != ""
		case *syntax.SglQuoted:
			if p.Dollar {
				return false
			}
			text = text || p.Value != ""
		case *syntax.DblQuoted:
			if p.Dollar {
				return false
			}
			for _, q := range p.Parts {
				if _, ok := q.(*syntax.Lit); !ok {
					return false
				}
				text = true
			}
		default:
			return false
		}
	}
	return text
}

// keepsDir reports whether the file a source or . call (argv) names only
// sets the environment, so the directory stays known: a virtual
// environment's activate script (a path whose last two parts are
// bin/activate), a toolchain environment script under the home directory
// (homeKeepsDir), or a file the base config's [gate] sourced_keeps_dir
// lists. The name must be literal with no .. part, since the part before
// one may be a link; a relative one is read from the line's directory, and
// ~ is the gate's own home, so a line that writes HOME doesn't move it.
// Names compare case-folded, as a case-folding file system finds them.
func (c *classifier) keepsDir(argv []arg, sc *scope) bool {
	if len(argv) < 2 || !argv[1].literal || argv[1].tilde || argv[1].val == "" {
		return false
	}
	if slices.Contains(strings.Split(argv[1].val, "/"), "..") {
		return false
	}
	name := path.Clean(argv[1].val)
	home := ""
	if c.opts.HomeOf != nil && path.IsAbs(c.opts.Home) {
		home = path.Clean(c.opts.Home)
	}
	activate := strings.EqualFold(path.Base(name), "activate") && strings.EqualFold(path.Base(path.Dir(name)), "bin")
	switch {
	case path.IsAbs(name):
	case sc.dirKnown && path.IsAbs(sc.dir):
		name = path.Join(sc.dir, name)
	default:
		// Where the file is isn't known: only the activate script's name
		// says what it is.
		return activate
	}
	if activate {
		return true
	}
	if home != "" {
		for _, f := range homeKeepsDir {
			if strings.EqualFold(name, path.Join(home, f)) {
				return true
			}
		}
	}
	for _, f := range c.opts.SourcedKeepsDir {
		switch {
		case strings.HasPrefix(f, "~/"):
			if home != "" && strings.EqualFold(name, path.Join(home, f[2:])) {
				return true
			}
		case path.IsAbs(f):
			if strings.EqualFold(name, path.Clean(f)) {
				return true
			}
		default:
			// Relative to the repository holding the line's start
			// directory (.env, scripts/env.sh).
			if path.IsAbs(c.opts.RepoRoot) && strings.EqualFold(name, path.Join(c.opts.RepoRoot, f)) {
				return true
			}
		}
	}
	return false
}

func (c *classifier) defineAliases(argv []arg, sc *scope, depth int, via string) {
	// zsh's alias -g defines a global alias, expanded in any word of a
	// later command, and -s a suffix alias, which runs its text with any
	// file name ending in the suffix: the walker expands aliases only in
	// command position, so a definition of either is unresolved.
	wordAlias, flagged := false, false
	for _, a := range argv[1:] {
		if a.literal && len(a.val) > 1 && a.val[0] == '-' && a.val != "--" && strings.ContainsAny(a.val, "gs") {
			wordAlias = true
		}
	}
	for _, a := range argv[1:] {
		if strings.HasPrefix(a.val, "-") {
			continue
		}
		name, value, ok := strings.Cut(a.val, "=")
		if !ok {
			continue
		}
		if wordAlias && !flagged {
			c.unresolved(ReasonUnmodelled, c.catalog(), words(argv), sc, ViaAlias)
			flagged = true
		}
		if !a.literal {
			if !strings.Contains(name, NonLiteral) {
				sc.aliases[name] = &alias{literal: false}
				taintAlias(sc.up, name)
			}
			c.unresolved(ReasonNonLiteralText, c.catalog(), nil, sc, ViaExecSlot)
			continue
		}
		sc.aliases[name] = &alias{value: value, literal: true}
		taintAlias(sc.up, name)
		// The shell puts the value in place as written: exact.
		c.classifyExact(value, dialectHost, c.copy(sc), depth+1, ViaExecSlot)
	}
}

// taintAlias marks name an unknown alias in s and every scope it was
// copied from: an alias defined in eval text, a function body or text read
// from stdin applies to later commands of the enclosing shell, at a point
// the walker doesn't track.
func taintAlias(s *scope, name string) {
	for ; s != nil; s = s.up {
		s.aliases[name] = &alias{literal: false}
	}
}

// removeAliases reads unalias. A removed name runs as itself again, so it
// leaves this scope; up the chain (unalias in a function body, eval text)
// it becomes unknown, since the walker doesn't track when that runs. -a
// removes every alias. A name only known at run time may remove any of
// them, so every alias becomes unknown here too.
// unhashAliases reads zsh's unhash as the unalias it amounts to: -a removes
// aliases and -s suffix aliases, -m matches its words as patterns (every
// alias, to the walker); -d and -f, and a plain unhash, act on the named
// directory and command hash tables and on functions, none of which the
// walker reads. nil means no alias is removed.
func unhashAliases(argv []arg) []arg {
	aliases, pattern := false, false
	var names []arg
	for _, a := range argv[1:] {
		switch {
		case !a.literal:
			return []arg{{val: "unalias", literal: true}, a}
		case len(a.val) > 1 && a.val[0] == '-' && a.val != "--":
			aliases = aliases || strings.ContainsAny(a.val, "as")
			pattern = pattern || strings.Contains(a.val, "m")
		case a.val != "--":
			names = append(names, a)
		}
	}
	if !aliases {
		return nil
	}
	out := []arg{{val: "unalias", literal: true}}
	if pattern {
		return append(out, arg{val: "-a", literal: true})
	}
	return append(out, names...)
}

func removeAliases(argv []arg, sc *scope) {
	var names []string
	all, unknown := false, false
	for _, a := range argv[1:] {
		switch {
		case !a.literal:
			unknown = true
		case a.val == "-a":
			all = true
		case strings.HasPrefix(a.val, "-"):
		default:
			names = append(names, a.val)
		}
	}
	if all || unknown {
		for s := sc; s != nil; s = s.up {
			for name := range s.aliases {
				names = append(names, name)
			}
		}
	}
	for _, name := range names {
		taintAlias(sc.up, name)
		if unknown && !all {
			sc.aliases[name] = &alias{literal: false}
		} else {
			delete(sc.aliases, name)
		}
	}
}

// bashLookupArrays are bash's hash table and alias table: any write to
// either may rebind what a command name runs.
var bashLookupArrays = map[string]bool{"BASH_CMDS": true, "BASH_ALIASES": true}

// zshLookupArrays are zsh's zsh/parameter views of commands, functions,
// aliases and options. They change lookup only in zsh, and only through a
// write that sets their keys (see lookupName). In bash they are ordinary
// variables, and a scalar write in zsh (options="-la", local functions=x,
// a loop variable) uses them as one.
var zshLookupArrays = map[string]bool{
	"commands": true, "functions": true, "dis_functions": true, "functions_source": true,
	"aliases": true, "dis_aliases": true, "galiases": true, "dis_galiases": true,
	"saliases": true, "dis_saliases": true, "builtins": true, "dis_builtins": true,
	"reswords": true, "dis_reswords": true, "options": true,
}

// lookupName reports a write to name that may rebind a command name: any
// write to one of bash's lookup arrays, or, in the zsh walk, a keyed write
// to one of zsh's (an element, a whole array or hash, read -A, declare -A,
// or a nameref to it).
//
// Every caller is a write, so a keyed write to zsh's functions, which
// defines a function of any name it sets (functions[cd]=:, functions+=(cd
// :)), is also noted as a function that may stand for a mover
// (moverDefined), whatever its key: a key known only at run time could be
// cd, and one written out costs only a second walk.
func (c *classifier) lookupName(name string, keyed bool) bool {
	if c.zsh && keyed && name == "functions" {
		c.moverDefined = true
	}
	return bashLookupArrays[name] || c.zsh && keyed && zshLookupArrays[name]
}

// arrayName is the variable a word names: NAME from NAME[key].
func arrayName(w string) string {
	if i := strings.IndexByte(w, '['); i >= 0 {
		return w[:i]
	}
	return w
}

// lookupArrayWord reports a builtin operand that writes a lookup array:
// NAME, NAME[key], NAME=value, NAME+=value, or with nameref a value naming
// one (declare -n ref=BASH_CMDS). keyed is the builtin's own array or hash
// form (read -A, declare -A).
func (c *classifier) lookupArrayWord(w string, keyed, nameref bool) bool {
	name, rest, hasValue := strings.Cut(w, "=")
	element := false
	if i := strings.IndexAny(name, "[+"); i >= 0 {
		element = name[i] == '['
		name = name[:i]
	}
	if c.lookupName(name, keyed || element) {
		return true
	}
	return nameref && hasValue && c.lookupName(arrayName(rest), true)
}

// taintLookup marks every later command name unknown in s and every scope it
// was copied from: a lookup array written in a function body or a subshell
// is read at a point the walker doesn't track.
func taintLookup(s *scope) {
	for ; s != nil; s = s.up {
		s.lookupUnknown = true
	}
}

// aliasText expands argv's command word through its alias. When an
// alias's value ends in a blank, the shell alias-expands the next word too
// (alias a='gh pr '; alias view='merge 1'; a view runs gh pr merge 1), so
// such words join the text unquoted. It returns the text and the words
// left to join to it (see classifyJoined); ok is false when a word in the
// chain is an alias with an unknown value, or the budget ran out.
//
// Each later word in the chain adds its alias's value, so the text is
// built in one buffer and every added value is charged before it is
// added: a chain of one long alias repeated trips the budget instead of
// copying the text on every word. The first alias's value is charged
// with the rest of the text inside joinShell.
func (c *classifier) aliasText(al *alias, argv []arg, sc *scope) (text string, rest []arg, ok bool) {
	var b strings.Builder
	b.WriteString(al.value)
	last := al.value
	i := 1
	for strings.HasSuffix(last, " ") || strings.HasSuffix(last, "\t") {
		if i >= len(argv) || !argv[i].literal {
			break
		}
		next, found := sc.aliases[argv[i].val]
		if !found {
			break
		}
		if !next.literal {
			return "", nil, false
		}
		if !c.grow(b.Len(), len(next.value)) {
			return "", nil, false
		}
		b.WriteString(next.value)
		if next.value != "" {
			last = next.value // the text so far ends as this value does
		}
		i++
	}
	return b.String(), argv[i:], true
}

// patterns returns, per word, the glob pattern of a word whose only
// run-time part is a glob (so a command rule can be matched against it), or
// "" for every other word. Nil when no word is such a glob.
func patterns(argv []arg) []string {
	var out []string
	for i, a := range argv {
		if a.glob && !strings.Contains(a.val, NonLiteral) {
			if out == nil {
				out = make([]string, len(argv))
			}
			out[i] = a.pattern()
		}
	}
	return out
}

// globbed returns, per word, whether the shell may expand it to file names,
// whatever else in it is known only at run time (Command.Globbed). Nil when
// no word is a glob.
func globbed(argv []arg) []bool {
	var out []bool
	for i, a := range argv {
		if a.glob {
			if out == nil {
				out = make([]bool, len(argv))
			}
			out[i] = true
		}
	}
	return out
}

// pattern is a glob word as a pattern (arg.pat), or its value for a glob
// built without one, which holds no quoted glob character.
func (a arg) pattern() string {
	if a.pat != "" {
		return a.pat
	}
	return a.val
}

func words(argv []arg) []string {
	out := make([]string, len(argv))
	for i, a := range argv {
		if a.literal {
			out[i] = a.val
		} else {
			out[i] = NonLiteral
		}
	}
	return out
}

// joinShell appends evaluated words to shell text that is parsed again (an
// alias, env -S, a git alias), each quoted so it stays the one word it was.
// A run-time part can't be quoted as text: NonLiteral is a NUL byte, which
// the parser drops, so the word would come back as a literal. It goes out
// as a parameter expansion of runTimeVar instead, a name scope.lookup never
// resolves, so the walk reads it as a run-time word again whatever the line
// assigns. A glob word goes out unquoted when it can, so it is still a glob
// (and a gate rule is still matched by its pattern).
//
// at holds the offset of each written expansion's $, for classifyRejoined
// to check. The text is a new copy: an upper bound of its size is charged
// to the expansion budget before it is built, and false (the walk has
// tripped) means the budget ran out. Callers go through classifyJoined.
func (c *classifier) joinShell(text string, argv []arg) (out string, at []int, ok bool) {
	expansion := `"${` + runTimeVar + `}"`
	dollar := strings.IndexByte(expansion, '$')
	// An upper bound on the text built: each word quoted, every ' in it
	// written as four bytes, and every run-time part, or the whole word,
	// as the expansion with the quotes around the pieces beside it.
	n := len(text)
	for _, a := range argv {
		parts := strings.Count(a.val, NonLiteral)
		n += 1 + len(a.val) + 2 + 3*strings.Count(a.val, "'") + parts*(len(expansion)+2) + len(expansion)
	}
	if !c.grow(0, n) {
		return "", nil, false
	}
	var b strings.Builder
	b.Grow(n)
	b.WriteString(text)
	write := func() {
		at = append(at, b.Len()+dollar)
		b.WriteString(expansion)
	}
	for _, a := range argv {
		b.WriteByte(' ')
		switch {
		case a.literal && !helpFromText(a):
			// A help word a variable held: written as text it would
			// count as written (see helpFromText), so it goes out as a
			// run-time word.
			write()
		case a.literal:
			b.WriteString(quoteWord(a.val))
		case a.glob && plainGlob(a.val):
			b.WriteString(a.val)
		case !strings.Contains(a.val, NonLiteral):
			// A glob word that holds a character the parser would read
			// as syntax: it can't be written back as the same pattern.
			write()
		default:
			for i, piece := range strings.Split(a.val, NonLiteral) {
				if i > 0 {
					write()
				}
				if piece != "" {
					b.WriteString(quoteWord(piece))
				}
			}
		}
	}
	return b.String(), at, true
}

// classifyJoined joins argv to text (see joinShell) and classifies the
// result in d, through classifyRejoined. Joining and classifying in one
// call keeps the grammar the expansions are checked in the one the text
// is walked in. exact is true only where a shell runs the joined text as
// it stands (an alias, a git ! alias); see classifyText.
func (c *classifier) classifyJoined(text string, argv []arg, exact bool, d dialect, sc *scope, depth int, via string) {
	joined, at, ok := c.joinShell(text, argv)
	if !ok {
		return // the budget ran out: the line is unresolved
	}
	c.classifyRejoined(joined, at, exact, d, sc, depth, via)
}

// classifyRejoined classifies text holding run-time words written back as
// expansions of runTimeVar at the offsets in at. Text before such an
// expansion can swallow it: a # comment, a quote the text opens, a
// trailing backslash. The run-time word is then gone from what the walk
// reads, and a reading that only looks harmless because every word is
// known (a help flag) could be wrong. So when an expansion isn't kept
// (see expansionsKept), the text isn't exact: it is walked with the help
// shortcuts off, where a gated command in it still counts, and an
// ordinary one (alias ll='ls -la # long'; ll "$d") still gives nothing.
func (c *classifier) classifyRejoined(text string, at []int, exact bool, d dialect, sc *scope, depth int, via string) {
	kept := c.expansionsKept(text, at, d)
	if c.tripped {
		return
	}
	if exact && kept {
		c.classifyExact(text, d, sc, depth, via)
		return
	}
	c.classifyText(text, d, sc, depth, via)
}

// remoteText joins the words ssh sends, unquoted as ssh joins them, for
// the remote shell to parse. A run-time part goes out as an unquoted
// expansion of runTimeVar (see joinShell): its value is spliced into the
// text, so it may be any number of words. at holds the offset of each
// expansion's $, for classifyRejoined, which the caller must classify the
// text through in dialectBash. The output's size is charged before it is
// built; false (the walk has tripped) means the budget ran out.
func (c *classifier) remoteText(cmd []arg) (out string, at []int, ok bool) {
	expansion := "${" + runTimeVar + "}"
	dollar := strings.IndexByte(expansion, '$')
	n := 0
	for _, a := range cmd {
		n += 1 + len(a.val) + strings.Count(a.val, NonLiteral)*len(expansion)
	}
	if !c.grow(0, n) {
		return "", nil, false
	}
	var b strings.Builder
	b.Grow(n)
	for i, a := range cmd {
		if i > 0 {
			b.WriteByte(' ')
		}
		if a.literal {
			b.WriteString(a.val)
			continue
		}
		for k, piece := range strings.Split(a.val, NonLiteral) {
			if k > 0 {
				at = append(at, b.Len()+dollar)
				b.WriteString(expansion)
			}
			b.WriteString(piece)
		}
	}
	return b.String(), at, true
}

// expansionsKept reports whether every expansion of runTimeVar written at
// the offsets in at (each its $) is read as a parameter expansion of that
// name in every grammar the text is walked in for d. A grammar that can't
// parse the text is skipped. In dialectBash or dialectZsh, classifyText
// makes such text unresolved. In dialectHost it walks only the grammars
// that parse (when zsh parses and bash doesn't, the text is walked as zsh
// alone, not marked unresolved), so a grammar skipped here is one that
// isn't walked. Each node visited is charged to the step budget; a
// tripped walk reports false.
func (c *classifier) expansionsKept(text string, at []int, d dialect) bool {
	if len(at) == 0 {
		return true
	}
	langs := []syntax.LangVariant{syntax.LangBash}
	switch d {
	case dialectZsh:
		langs = []syntax.LangVariant{syntax.LangZsh}
	case dialectHost:
		langs = []syntax.LangVariant{syntax.LangZsh, syntax.LangBash}
	}
	for _, lang := range langs {
		f, err := parse(text, lang)
		if err != nil {
			continue
		}
		found := map[int]bool{}
		syntax.Walk(f, func(n syntax.Node) bool {
			if !c.step() {
				return false
			}
			if p, ok := n.(*syntax.ParamExp); ok && p.Param != nil && p.Param.Value == runTimeVar {
				found[int(p.Dollar.Offset())] = true
			}
			return true
		})
		if c.tripped {
			return false
		}
		for _, off := range at {
			if !found[off] {
				return false
			}
		}
	}
	return true
}

// envSplitHasSyntax reports env -S text that may hold something GNU env's
// splitter and a shell read differently; the text is joined and
// classified as shell text, so such text is refused rather than read. The
// words env splits are its own argv, options and NAME= settings included,
// which is why the caller classifies them behind env again. env -S isn't
// a shell:
//   - a backslash: env's escapes are \t \n \v \f \r \# \$ \" \_ \c (and
//     \\ and \'), where \_ splits words outside quotes, \c ends the
//     string, and the control-character escapes give a byte where a
//     shell gives the letter;
//   - a newline, \v, \f or \r: env splits words there, where a shell
//     ends the command at a newline and keeps the others in the word;
//   - ; & | < > ( ) `: env passes these as plain words or text, where a
//     shell reads a separator, a redirect or a subshell;
//   - $: env expands ${NAME} from its own environment and refuses any
//     other $. Even ${NAME} stays refused: its value is only known at run
//     time, so reading it as the shell variable would take a run-time
//     word as known text;
//   - a # that starts a word outside quotes: env ends the comment at the
//     end of its own string, so the words after it still reach the
//     command, where the joined text would swallow them;
//   - a quote left open at the end, which env refuses.
//
// Quotes are tracked only so a # inside them (echo "a #b") isn't taken
// as a comment. The # loop counts only space and tab as word breaks: the
// other whitespace env splits at is refused before it.
func envSplitHasSyntax(s string) bool {
	if strings.ContainsAny(s, "\\;&|<>()`$\n\v\f\r") {
		return true
	}
	inWord := false
	var quote byte
	for i := 0; i < len(s); i++ {
		ch := s[i]
		switch {
		case quote != 0:
			if ch == quote {
				quote = 0
			}
		case ch == '\'' || ch == '"':
			quote = ch
			inWord = true
		case ch == ' ' || ch == '\t':
			inWord = false
		case ch == '#' && !inWord:
			return true
		default:
			inWord = true
		}
	}
	return quote != 0
}

// runTimeVar is the variable a run-time word is written back as in text
// parsed again (see joinShell). scope.lookup never resolves it, and setVar
// and a prefix assignment never store a value for it.
const runTimeVar = "niwa_runtime"

// plainGlob reports a glob word whose bytes, written back unquoted, can
// only be read as the same pattern in bash and zsh. It is a byte check on
// the evaluated value, which has lost its quoting, so it refuses every
// byte a quoted original could have held that would read as syntax
// unquoted: quotes, space, expansion and operator characters, brace
// characters ('{a,b}'* would come back as a live brace expansion), and a
// leading =, # or ~ (zsh's =cmd, a comment, '~'* coming back as a tilde
// expansion).
func plainGlob(s string) bool {
	if s == "" || s[0] == '=' || s[0] == '#' || s[0] == '~' {
		return false
	}
	for i := 0; i < len(s); i++ {
		ch := s[i]
		switch {
		case ch >= 'a' && ch <= 'z', ch >= 'A' && ch <= 'Z', ch >= '0' && ch <= '9':
		case strings.IndexByte("_./~*?[]=+:@%-", ch) >= 0:
		default:
			return false
		}
	}
	return true
}

func quoteWord(s string) string {
	if s == "" {
		return "''"
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// fdPlaceholders are fd's -x/-X placeholders.
var fdPlaceholders = []string{"{}", "{/}", "{//}", "{.}", "{/.}"}

// fdPlaceholder reports a word holding one of fdPlaceholders anywhere in
// it.
func fdPlaceholder(s string) bool {
	for _, p := range fdPlaceholders {
		if strings.Contains(s, p) {
			return true
		}
	}
	return false
}

// runtimeArg is a word that only exists at run time (xargs input, find's {}).
var runtimeArg = arg{val: NonLiteral, literal: false}

// runtimeWord is runtimeArg, or in ClassifyUnknown's reading the word
// UnknownPart stands for.
func (c *classifier) runtimeWord() arg {
	if c.opts.fillUnknown {
		return arg{val: UnknownPart, literal: true, base: UnknownPart, baseLit: true}
	}
	return runtimeArg
}

// runtimeIn is a, a word a program fills an input into where it holds one of
// reps: runtimeArg, or in ClassifyUnknown's reading a with UnknownPart in the
// input's place. bare says an input that is the whole word is judged another
// way (find's search paths), and stays runtimeArg.
func (c *classifier) runtimeIn(a arg, bare bool, reps ...string) arg {
	if !c.opts.fillUnknown || !a.literal || bare && slices.Contains(reps, a.val) {
		return runtimeArg
	}
	for _, r := range reps {
		a.val = strings.ReplaceAll(a.val, r, UnknownPart)
	}
	return arg{val: a.val, literal: true, base: path.Base(a.val), baseLit: true}
}

// Tables. Program names are compared case-folded on their base name.

var shells = map[string]dialect{
	"bash": dialectBashOnly, "sh": dialectBash, "dash": dialectBash, "ksh": dialectBash,
	"mksh": dialectBash, "yash": dialectBash, "posh": dialectBash, "ash": dialectBash,
	"zsh": dialectZsh,
}

// shellAliases are other names of the shells above: the restricted rbash,
// rksh and rzsh, which run the same commands bar a few builtins, and the
// pdksh family, read in bash's grammar as ksh is, and the static builds and
// mksh's release names (mksh-R59 once its version is cut off).
var shellAliases = map[string]string{
	"rbash": "bash", "rksh": "ksh", "rzsh": "zsh",
	"oksh": "ksh", "loksh": "ksh", "pdksh": "ksh", "lksh": "ksh",
	"bash-static": "bash", "zsh-static": "zsh", "mksh-static": "mksh", "mksh-r": "mksh",
}

// shellDialect returns the grammar a shell's text is read in, when base
// names one: a name in shells, an alias of one, or either with a version
// after it (ksh93, bash5.2, zsh-5.9), which runs as the shell it names.
func shellDialect(base string) (dialect, bool) {
	if d, ok := shells[base]; ok {
		return d, true
	}
	name := strings.TrimRight(base, "0123456789.")
	if name != base {
		if strings.HasSuffix(name, "-") {
			name = name[:len(name)-1]
		}
		if name == "" || !isDigit(base[len(name)]) && base[len(name)] != '-' {
			return 0, false
		}
	}
	if a, ok := shellAliases[name]; ok {
		name = a
	}
	d, ok := shells[name]
	return d, ok
}

func isDigit(b byte) bool { return '0' <= b && b <= '9' }

// isShell reports a name shellDialect reads.
func isShell(base string) bool {
	_, ok := shellDialect(base)
	return ok
}

// IsShell reports whether a command's file name (the last part of its
// path) names a POSIX shell the classifier reads text for: sh, bash, zsh,
// the ksh family and the others in shells, their restricted and static
// names, and any of them with a version after it. The gate fails such a
// command safe when its policy can't load, since it can run a script.
func IsShell(name string) bool {
	return isShell(foldName(name))
}

// foreignShells take -c text, a script or stdin that mvdan/sh can't parse.
var foreignShells = map[string]bool{
	"fish": true, "csh": true, "tcsh": true, "nu": true, "elvish": true, "xonsh": true, "pwsh": true,
}

// readOnly commands are known, not walked: the walker reads no command from
// their arguments. Most run nothing they're given; make, go, cargo and npm
// run project files (a Makefile, npm scripts) the walker doesn't read.
// npm's package-runner form, npm exec, is read by packageRunner first.
var readOnly = map[string]bool{
	"echo": true, "printf": true, "print": true, "grep": true, "egrep": true, "fgrep": true, "rg": true,
	"jq": true, "yq": true, "cat": true, "head": true, "tail": true, "wc": true, "sort": true,
	"uniq": true, "cut": true, "tr": true, "ls": true, "pwd": true, "true": true, "false": true,
	":": true, "test": true, "[": true, "sleep": true, "date": true, "basename": true,
	"dirname": true, "which": true, "type": true, "whence": true, "where": true,
	"diff": true, "cmp": true, "comm": true, "file": true, "stat": true, "du": true,
	"df": true, "realpath": true, "readlink": true, "seq": true, "yes": true, "id": true,
	"whoami": true, "hostname": true, "uname": true, "column": true, "fold": true, "nl": true,
	"paste": true, "rev": true, "tac": true, "od": true, "xxd": true, "hexdump": true, "shasum": true,
	"sha256sum": true, "md5sum": true, "md5": true, "base64": true, "mkdir": true,
	"exit": true, "return": true, "break": true, "continue": true, "shift": true, "read": true,
	"wait": true, "set": true, "unset": true, "local": true, "export": true, "readonly": true,
	"declare": true, "typeset": true, "getopts": true, "hash": true, "history": true, "jobs": true,
	"umask": true, "ulimit": true, "cd": true, "pushd": true, "popd": true, "dirs": true,
	"alias": true, "unalias": true, "let": true, "printenv": true, "tree": true,
	"koto": true, "go": true, "make": true, "cargo": true, "npm": true, "sed": true,
}

// precommands strip to the command they run. Each value is the option
// grammar: options that take a value.
type wrapperRow struct {
	valueOpts map[string]bool // options that take the next word
	boolOpts  map[string]bool // options known to take none
	// leading positional words the wrapper itself consumes before the
	// command (timeout's duration, nice's legacy -N is an option).
	positional int
	// settings: NAME=value words among its options set the command's
	// environment (env, and sudo per sudo(8)). No other row's wrapper takes
	// them: doas has none, and systemd-run and run0 set one only through -E
	// or --setenv (read by setenvValue), so a bare NAME=value word is the
	// command's name.
	settings bool
}

func opts(names ...string) map[string]bool {
	m := map[string]bool{}
	for _, n := range names {
		m[n] = true
	}
	return m
}

var wrappers = map[string]wrapperRow{
	"command":     {boolOpts: opts("-p")},
	"builtin":     {},
	"-":           {}, // zsh's precommand modifier: run the command with a leading - in argv[0]
	"exec":        {valueOpts: opts("-a"), boolOpts: opts("-c", "-l")},
	"noglob":      {},
	"nocorrect":   {},
	"coproc":      {},
	"nohup":       {},
	"setsid":      {boolOpts: opts("-c", "-f", "-w", "--ctty", "--fork", "--wait")},
	"stdbuf":      {valueOpts: opts("-i", "-o", "-e", "--input", "--output", "--error")},
	"nice":        {valueOpts: opts("-n", "--adjustment")},
	"time":        {valueOpts: opts("-o", "-f", "--output", "--format"), boolOpts: opts("-p", "-v", "-a", "-l", "--portability", "--verbose", "--append")},
	"timeout":     {valueOpts: opts("-s", "-k", "--signal", "--kill-after"), boolOpts: opts("-v", "--preserve-status", "--foreground", "--verbose"), positional: 1},
	"gtimeout":    {valueOpts: opts("-s", "-k", "--signal", "--kill-after"), boolOpts: opts("-v", "--preserve-status", "--foreground", "--verbose"), positional: 1},
	"caffeinate":  {valueOpts: opts("-t", "-w"), boolOpts: opts("-d", "-i", "-m", "-s", "-u")},
	"arch":        {boolOpts: opts("-arm64", "-arm64e", "-x86_64", "-i386", "-32", "-64"), valueOpts: opts("-e", "-d", "-arch")},
	"ionice":      {valueOpts: opts("-c", "-n", "-p", "-P", "-u", "--class", "--classdata", "--pid", "--pgid", "--uid"), boolOpts: opts("-t", "--ignore")},
	"taskset":     {boolOpts: opts("-a", "-p", "-c", "--all-tasks", "--pid", "--cpu-list"), positional: 1},
	"chrt":        {boolOpts: opts("-a", "-b", "-d", "-f", "-i", "-o", "-p", "-r", "-R", "-v", "-m", "--all-tasks", "--batch", "--deadline", "--fifo", "--idle", "--other", "--pid", "--rr", "--reset-on-fork", "--verbose"), valueOpts: opts("-T", "-P", "-D", "--sched-runtime", "--sched-period", "--sched-deadline"), positional: 1},
	"unshare":     {boolOpts: opts("-m", "-u", "-i", "-n", "-p", "-U", "-C", "-T", "-f", "-r", "--fork", "--map-root-user", "--mount", "--uts", "--ipc", "--net", "--pid", "--user", "--cgroup", "--time", "--kill-child", "--mount-proc"), valueOpts: opts("-S", "-G", "-R", "-w", "--setuid", "--setgid", "--root", "--wd", "--propagation")},
	"systemd-run": {valueOpts: opts("-p", "-u", "-E", "--property", "--unit", "--setenv", "--description", "--slice", "--uid", "--gid", "--nice", "--working-directory", "--on-active", "--on-calendar"), boolOpts: opts("--user", "--scope", "-t", "--pty", "-P", "--pipe", "-q", "--quiet", "--wait", "-G", "--collect", "-S", "--shell", "--same-dir", "-d")},
	"xvfb-run":    {valueOpts: opts("-n", "-s", "-f", "-e", "-p", "--server-num", "--server-args", "--auth-file", "--error-file", "--xauth-protocol", "-w", "--wait"), boolOpts: opts("-a", "--auto-servernum")},
	"sudo":        {valueOpts: opts("-u", "-g", "-C", "-D", "-p", "-r", "-t", "-U", "-T", "--user", "--group", "--close-from", "--chdir", "--host", "--prompt", "--role", "--type", "--other-user", "--command-timeout"), boolOpts: opts("-A", "-b", "-E", "-h", "-H", "-i", "-k", "-K", "-n", "-P", "-S", "-s", "-B", "--askpass", "--background", "--preserve-env", "--set-home", "--login", "--non-interactive", "--preserve-groups", "--stdin", "--shell", "--bell", "-e", "--edit", "--help"), settings: true}, // -h is help alone and names a host only attached (-h<host>)
	"run0":        {valueOpts: opts("-u", "-g", "-D", "--user", "--group", "--chdir", "--unit", "--property", "--description", "--slice", "--nice", "--setenv", "--background", "--machine", "--shell-prompt-prefix", "--lightweight", "--area"), boolOpts: opts("--no-ask-password", "--slice-inherit", "--pty", "--pipe", "-i", "--via-shell", "--empower", "-h", "--help", "--version")},
	"doas":        {valueOpts: opts("-u", "-C"), boolOpts: opts("-n", "-s", "-L")},
	"env":         {valueOpts: opts("-u", "-C", "--unset", "--chdir", "-P"), boolOpts: opts("-i", "-0", "-v", "--ignore-environment", "--null", "--debug", "-"), settings: true},
	"flock":       {valueOpts: opts("-w", "-E", "--timeout", "--conflict-exit-code"), boolOpts: opts("-s", "-x", "-u", "-n", "-o", "-F", "--shared", "--exclusive", "--unlock", "--nonblock", "--close", "--no-fork", "--verbose"), positional: 1},
	"repeat":      {positional: 1},
	"chronic":     {boolOpts: opts("-e", "-v")},
	"unbuffer":    {boolOpts: opts("-p")},
	"busybox":     {}, // runs its first word as an applet: busybox sh -c ...
	"toybox":      {}, // the same for toybox: toybox sh -c ...
}

// movingWrappers are the wrappers with an option that runs the command in
// another directory (env -C, sudo -D, run0 -D), and doas, which switches
// user.
var movingWrappers = opts("env", "sudo", "doas", "unshare", "systemd-run", "run0")

// staysPut reports whether the program or builtin base writes, and runs any
// command it is given, in the directory it was started in. One not named here
// may not: it has an option for the directory (git -C, npm -C), changes it
// itself (find -execdir), or isn't known. parallel's own option is read with
// the rest (parallelLine.elsewhere), and cd and its kin are followed apart.
func staysPut(base string) bool {
	switch base {
	case "parallel", "xargs", "gofmt", "sed", "gsed", "rsync", "eval", "source", ".", "trap", "jobs":
		return true
	}
	return writers[base] || isShell(base) || isPlainWrapper(base) && !movingWrappers[base]
}

// remotes run their command on another machine or container.
var remotes = map[string]bool{"ssh": true, "docker": true, "podman": true, "kubectl": true, "oc": true, "nerdctl": true}

// producers supply words at run time.
var producers = map[string]bool{"xargs": true, "find": true, "gfind": true, "fd": true, "fdfind": true, "parallel": true}

// shellTextWrappers take their command as shell text.
var shellTextWrappers = map[string]bool{"watch": true, "script": true, "su": true, "tmux": true, "at": true, "batch": true}

// writers are write-capable commands; their operands are write targets.
var writers = map[string]bool{
	"tee": true, "cp": true, "install": true, "ln": true, "chmod": true, "chown": true, "chgrp": true,
	"truncate": true, "dd": true, "mv": true, "rm": true, "rmdir": true, "unlink": true,
	"link": true, "gcp": true, "gln": true, "touch": true, "shred": true,
}

// gnuWriterNames are the names coreutils installs its programs under on
// macOS (Homebrew's g prefix), mapped to the program they run.
var gnuWriterNames = map[string]string{"gcp": "cp", "gln": "ln"}

// resolvedOnly runs read and drops the unresolved operations it adds. The
// refs it adds are marked, so that the gate drops one it can't look up too.
func (c *classifier) resolvedOnly(read func()) {
	ops, refs := len(c.ops), len(c.refs)
	read()
	added := c.ops[ops:]
	c.ops = c.ops[:ops:ops]
	for _, o := range added {
		if o.Resolved() {
			c.ops = append(c.ops, o)
		} else {
			delete(c.opSeen, opKey(o))
		}
	}
	for i := refs; i < len(c.refs); i++ {
		c.refs[i].ResolvedOnly = true
	}
}

// dispatch decides what a command word runs.
func (c *classifier) dispatch(argv []arg, assigns []string, sc *scope, depth int, via string, in *stdin) {
	if c.tripped || !c.step() || len(argv) == 0 {
		return
	}
	if own := builtinTarget(argv); holdsList(argv) && (len(own) == 0 || !own[0].literal || !c.onlyPrints(own[0].val, sc)) {
		c.opts.limits.note(ReasonBraceWords)
	}
	w := argv[0]
	// A builtin runs only for a word with no directory part; zsh's =cmd
	// expands to a path.
	maybeBuiltin := w.literal && !strings.Contains(w.val, "/")
	if w.literal && len(w.val) > 1 && w.val[0] == '=' {
		// zsh's =cmd expands to the path of cmd: the same program.
		w.val = w.val[1:]
		w.base = path.Base(w.val)
		maybeBuiltin = false
	}
	if w.glob && w.val == "[" {
		// A lone [ is the test builtin, not a pattern: an unclosed
		// bracket matches only itself in bash and zsh.
		w.glob, w.literal, w.qual, w.hasQual = false, true, "", false
	}
	nameVia := pickVia(via, w.via)
	name := w.val
	if w.literal && w.xpat != "" {
		// Under EXTENDED_GLOB the name is a pattern (gi^x, git~x), which
		// may expand to a gated program, as a glob name does.
		if could := c.globCouldBe(w.xpat); len(could) > 0 {
			c.unresolved(ReasonGlobWord, could, words(argv), sc, nameVia)
			c.catchAll(argv, words(argv), sc, nameVia)
			return
		}
	}
	if !w.literal {
		// $D/merge*.sh: a glob in a directory known only at run time
		// reads by its file-name part as the same glob in a literal
		// directory does, and so does a file-name part that is a pattern
		// only under EXTENDED_GLOB ($D/gi^x).
		var runTimeGlob []Kind
		if w.baseLit && strings.Contains(w.val, NonLiteral) {
			switch {
			case w.glob:
				runTimeGlob = c.globCouldBe(w.pattern())
			case w.xpat != "":
				runTimeGlob = c.globCouldBe(w.xpat)
			}
		}
		switch {
		case w.glob && !strings.Contains(w.val, NonLiteral):
			if could := c.globCouldBe(w.pattern()); len(could) > 0 {
				c.unresolved(ReasonGlobWord, could, words(argv), sc, nameVia)
				// It may expand to an unlisted program too, read as any
				// unknown command is.
				c.catchAll(argv, words(argv), sc, nameVia)
				return
			}
			// A glob that can match no gated program, shell, wrapper,
			// interpreter or listed script reads as an unknown command.
		case len(runTimeGlob) > 0:
			c.unresolved(ReasonGlobWord, runTimeGlob, words(argv), sc, nameVia)
			c.catchAll(argv, words(argv), sc, nameVia)
			return
		case w.baseLit:
			// The directory part isn't literal; the file name is.
			name = w.base
			nameVia = pickVia(via, ViaNonLiteralDir)
		default:
			c.unresolved(ReasonNonLiteralWord, c.catalog(), words(argv), sc, nameVia)
			return
		}
	}
	base := foldName(path.Base(name))
	stubOf := ""
	if c.opts.Identify != nil && !c.known(base) {
		switch id, stub := c.opts.Identify(name); {
		case id != "gh" && id != "git":
		case stub && !c.argv0Given && !c.opts.setsArgv0:
			stubOf = id
		default:
			base = id
		}
	}
	argvW := words(argv)
	argvW[0] = name
	if w.glob && !w.literal {
		argvW[0] = NonLiteral
	}
	c.cmds = push(c.cmds, Command{Argv: argvW, Patterns: patterns(argv), Dest: copyDest(argv), Globbed: globbed(argv), Assigns: assigns, Dir: sc.dirOrEmpty(), Via: nameVia, First: c.inFirst && nameVia == "" && len(assigns) == 0, Rewritable: c.rewritable})
	c.noteRead(c.cmds[len(c.cmds)-1], sc, nameVia)
	defer c.noteRange(argv, base, sc.dirOrEmpty())()
	c.inFirst = false
	for _, a := range argv {
		// A qualifier chooses matches by what they are or lead to, and its
		// pattern reaches the gate without it (removalByName).
		if a.hasQual && sc.facts != nil {
			sc.facts.qualified = true
		}
	}

	// A program the line writes (./s with printf ... > s, or "$D"/s with
	// printf ... > "$D"/s): its content isn't known. A name with no
	// directory part is looked up on PATH instead.
	written := !w.glob && strings.Contains(w.val, "/") && c.scriptWritten(w, sc)
	if c.scripts[base] {
		c.addOp(Operation{Kind: Script, Script: base, Argv: argvW, Dir: sc.dirOrEmpty(), Via: nameVia})
		if written {
			c.unresolved(ReasonWrittenScript, c.catalog(), argvW, sc, nameVia)
		}
		return
	}
	if maybeBuiltin && unmodelledBuiltins[name] {
		// Builtin names are matched as the shell does, case and all.
		c.unresolved(ReasonUnmodelled, c.catalog(), argvW, sc, nameVia)
		return
	}
	if written {
		c.unresolved(ReasonWrittenScript, c.catalog(), argvW, sc, nameVia)
		return
	}
	rest := argv[1:]
	if stubOf != "" {
		// Another tool that shares git's file: it runs git only if the line
		// renames it in a way the classifier doesn't see, so what git would
		// do with these words counts where it's certain, and the command is
		// then read under its own name.
		c.resolvedOnly(func() {
			if stubOf == "gh" {
				c.gh(rest, argvW, sc, depth, nameVia)
			} else {
				c.git(rest, argvW, sc, depth, nameVia)
			}
		})
	}
	if switchesUser[base] {
		// Another user has another HOME, and with it gh's config and
		// git's; sudo -D and su - change the directory too.
		sc.markGHMoved()
	}
	if !sc.elsewhere && !staysPut(base) {
		sc.elsewhere = true
		defer func() { sc.elsewhere = false }()
	}
	if kind := extractors[base]; kind != "" {
		c.extractWrites(kind, rest, sc)
	}
	switch {
	case base == "gh":
		c.gh(rest, argvW, sc, depth, nameVia)
	case base == "git":
		c.git(rest, argvW, sc, depth, nameVia)
	case base == "eval":
		c.eval(rest, sc, depth, nameVia, in)
	case base == "source" || base == ".":
		if len(rest) > 0 && isStdinPath(rest[0]) {
			c.stdinText(in, dialectHost, argvW, c.copy(sc), depth)
			return
		}
		c.scriptOperand(rest, argvW, sc, nameVia, false)
		// The file runs in this shell and may write any variable, HOME and
		// PWD among them; walkCall follows the directory it may change. One
		// that only sets the environment leaves HOME.
		if c.envSource {
			same := c.pwdSame(sc)
			sc.noteEnvSource()
			if same {
				sc.notePWDLater()
			}
		} else {
			// One that sets PWD itself is rare; one that changes directory
			// is what walkCall follows, so $PWD after it is still read as
			// the relative path (pwdLater).
			same := c.pwdSame(sc)
			sc.noteWrite("")
			if same {
				sc.notePWDLater()
			}
		}
	case base == "setopt" || base == "unsetopt" || base == "emulate" || base == "shopt" || base == "enable":
		c.unresolved(ReasonParseOption, c.catalog(), argvW, sc, nameVia)
	case base == "trap":
		c.trap(rest, sc, depth)
	case base == "hash":
		c.hash(rest, argvW, sc, nameVia)
	case base == "mapfile" || base == "readarray":
		c.mapfileCallback(rest, sc, depth)
	case name == "set" && maybeBuiltin:
		c.setBuiltin(rest, argvW, sc, nameVia)
	case name == "jobs" && maybeBuiltin && len(rest) > 0:
		// bash's jobs -x runs the command after its options, job specs
		// replaced. The x may sit in a cluster (-xl), and -- may end the
		// options before the command.
		execute, i := false, 0
	jobsOpts:
		for ; i < len(rest); i++ {
			a := rest[i]
			switch {
			case !a.literal:
				c.unresolved(ReasonNonLiteralWord, c.catalog(), argvW, sc, nameVia)
				execute = false
				break jobsOpts
			case a.val == "--":
				i++
				break jobsOpts
			case !strings.HasPrefix(a.val, "-") || a.val == "-":
				break jobsOpts
			case strings.Contains(a.val[1:], "x"):
				execute = true
			}
		}
		if execute && i < len(rest) && c.handOn(rest[i:]) {
			c.dispatch(rest[i:], nil, sc, depth, nameVia, in)
		}
	case isShell(base):
		c.shell(base, rest, argvW, sc, depth, nameVia, in)
	case foreignShells[base]:
		if len(rest) > 0 || in != nil {
			c.unresolved(ReasonForeignShell, c.catalog(), argvW, sc, nameVia)
		}
	case (base == "bun" || base == "deno") && len(rest) > 0 && rest[0].literal && rest[0].val == "x":
		c.packageRunner(base, rest, sc, depth, nameVia)
	case interpreterFamily(base) != "":
		c.interpreter(interpreterFamily(base), rest, argvW, sc, nameVia, in)
	case base == "swift" && swiftCode(rest):
		c.interpreter("swift", rest, argvW, sc, nameVia, in)
	case base == "command" && len(rest) > 0 && (rest[0].val == "-v" || rest[0].val == "-V"):
		// command -v only looks a name up.
	case isPlainWrapper(base):
		c.wrapper(base, rest, sc, depth, nameVia, in)
	case producers[base]:
		c.producer(base, rest, argvW, sc, depth, nameVia, in)
	case remotes[base]:
		c.remote(base, rest, argvW, sc, depth, nameVia)
	case shellTextWrappers[base]:
		c.shellTextWrapper(base, rest, argvW, sc, depth, nameVia, in)
	case writers[base]:
		c.writer(base, rest, sc, nameVia)
	case base == "gofmt":
		c.gofmt(rest, sc, nameVia)
	case base == "sed" || base == "gsed":
		c.sed(rest, argvW, sc, nameVia)
	case execSlotPrograms[base] != "":
		c.execSlots(execSlotPrograms[base], rest, sc, depth, nameVia)
		if execSlotPrograms[base] == "rsync" {
			c.rsyncWrites(rest, sc, depth, nameVia)
		}
		if base == "gdb" || base == "lldb" {
			if prog, unknown := debugged(base, rest); len(prog) > 0 && c.handOn(prog) {
				c.dispatch(prog, nil, sc, depth, nameVia, nil)
				if unknown && c.handOn(prog[:1]) {
					// A start-up command may give it other arguments.
					c.dispatch([]arg{prog[0], runtimeArg}, nil, sc, depth, nameVia, nil)
				}
			}
		}
	case base == "niwa", base == "curl", base == "wget", base == "nc", base == "ncat", base == "netcat", base == "claude", base == "codex":
		// Decided by command rules on Commands.
	case packageRunners[base]:
		c.packageRunner(base, rest, sc, depth, nameVia)
	case launchers[base].verb != "":
		if !c.launcher(base, rest, sc, depth, nameVia, in) {
			c.catchAll(argv, argvW, sc, nameVia)
		}
	case readOnly[base] || c.ro[base]:
	default:
		c.catchAll(argv, argvW, sc, nameVia)
	}
}

// packageRunners run a package's binary with the words after it: npx,
// bunx, npm exec (and its alias x), pnpm dlx and exec, yarn dlx and exec,
// and bun x and deno x (classify sends those two here).
// npm, pnpm and yarn's other subcommands run scripts the project defines
// (npm run test), which the walker doesn't read.
var packageRunners = map[string]bool{"npx": true, "bunx": true, "npm": true, "pnpm": true, "yarn": true}

// packageRunnerVerbs are the subcommands that make npm, pnpm and yarn a
// package runner.
var packageRunnerVerbs = map[string]map[string]bool{
	"npm":  {"exec": true, "x": true},
	"pnpm": {"dlx": true, "exec": true},
	"yarn": {"dlx": true, "exec": true},
	"bun":  {"x": true},
	"deno": {"x": true},
}

// packageRunnerValue are the runners' options that take the next word.
var packageRunnerValue = opts("-p", "--package", "--registry", "--prefix", "-w", "--workspace", "--cache", "--userconfig", "-C", "--dir", "--filter")

// runnerVerbs returns every place among npm's, pnpm's or yarn's leading
// options where one of verbs may sit (pnpm -C x exec, npm --prefix x exec,
// yarn --cwd x exec). An option with = takes nothing more, and any other is
// read both as a flag and as taking the next word: the tools differ (-w is a
// flag to pnpm and takes a value to npm). Each place is visited once, in
// order.
func runnerVerbs(rest []arg, verbs map[string]bool) []int {
	if len(rest) == 0 {
		return nil
	}
	if rest[0].literal && verbs[rest[0].val] {
		return []int{0}
	}
	var at []int
	reach := make([]bool, len(rest)+2)
	reach[0] = true
	for i, a := range rest {
		if !reach[i] || !a.literal {
			continue
		}
		if verbs[a.val] {
			at = append(at, i)
			continue
		}
		if !strings.HasPrefix(a.val, "-") || a.val == "-" || a.val == "--" {
			continue
		}
		reach[i+1] = true
		if !strings.Contains(a.val, "=") {
			reach[i+2] = true
		}
	}
	return at
}

// packageRunner reads a package runner's options and classifies the command
// it runs, or the shell text of -c/--call. An option it doesn't know is
// read as a flag: these runners' value options are the listed few.
func (c *classifier) packageRunner(base string, rest []arg, sc *scope, depth int, via string) {
	if verbs, ok := packageRunnerVerbs[base]; ok {
		at := runnerVerbs(rest, verbs)
		if len(at) == 0 {
			return
		}
		// Each further place the verb may sit is read as well, from the
		// verb on, so the verb is the first word there.
		for _, k := range at[1:] {
			if !c.handOn(rest[k:]) {
				return
			}
			c.packageRunner(base, rest[k:], sc, depth, via)
		}
		rest = rest[at[0]+1:]
	}
	i := 0
	for i < len(rest) {
		a := rest[i]
		if !a.literal || !strings.HasPrefix(a.val, "-") || a.val == "-" {
			break
		}
		if a.val == "--" {
			i++
			break
		}
		if a.val == "-c" || a.val == "--call" {
			if i+1 < len(rest) {
				c.shellTextArg(rest[i+1], sc, depth, ViaShellText)
			}
			return
		}
		if strings.HasPrefix(a.val, "--call=") {
			c.shellTextArg(arg{val: strings.TrimPrefix(a.val, "--call="), literal: true}, sc, depth, ViaShellText)
			return
		}
		if packageRunnerValue[a.val] {
			i++
		}
		i++
	}
	if i < len(rest) && c.handOn(rest[i:]) {
		c.dispatch(rest[i:], nil, c.child(sc), depth+1, via, nil)
	}
}

// launcherRow is a project or environment tool whose verb runs a command
// in its environment: the options before the verb and after it, then the
// command and its words. valueOpts take a value (the next word, after = for
// a long option, or the rest of a short cluster), flagOpts take none, and
// pythonOpts are flags after which the command is run by Python, as the
// words they name. pyScripts is set for a launcher that runs a command word
// ending .py or .pyw (or, for uv, -) as a Python script. An option in none
// of the lists may or may not take a value, so launcher reads it both ways.
type launcherRow struct {
	verb       string
	valueOpts  map[string]bool
	flagOpts   map[string]bool
	pythonOpts map[string][]string
	pyScripts  bool
}

// condaRun is conda run's row, which mamba and micromamba share. It holds
// micromamba's own run options too.
var condaRun = launcherRow{verb: "run",
	valueOpts: opts("-n", "--name", "-p", "--prefix", "--cwd", "-r", "--root-prefix", "--rc-file",
		"-a", "--attach", "--label", "-e", "--env"),
	flagOpts: opts("-v", "--verbose", "-q", "--quiet", "--dev", "--debug-wrapper-scripts", "--no-capture-output",
		"--live-stream", "--json", "--clean-env", "-d", "--detach", "--no-plugins", "-h", "--help")}

// launchers run the command after their verb in a project's or an
// environment's interpreter: uv run, poetry run, pipx run, conda run (and
// mamba's and micromamba's), and bundle exec. Each row lists the options
// before and after the verb, from the tool's reference.
var launchers = map[string]launcherRow{
	"uv": {verb: "run",
		valueOpts: opts("-w", "--with", "--with-editable", "--with-requirements", "-p", "--python",
			"--project", "--directory", "--package", "--extra", "--group", "--only-group", "--no-group",
			"--index", "--default-index", "-i", "--index-url", "--extra-index-url", "-f", "--find-links",
			"--env-file", "--config-file", "--cache-dir", "--color", "--exclude-newer", "--exclude-newer-package",
			"-P", "--upgrade-package", "--reinstall-package", "--refresh-package", "--prerelease", "--resolution",
			"--link-mode", "--fork-strategy", "--index-strategy", "--keyring-provider", "-C", "--config-setting",
			"--config-settings", "--config-settings-package", "--no-build-isolation-package",
			"--allow-insecure-host", "--trusted-host", "--python-platform", "--python-preference",
			"--preview-features", "--no-extra", "--no-binary-package", "--no-build-package", "--no-sources-package",
			"--no-editable-package", "--prerelease-package", "--tls-ca-store", "--upgrade-group"),
		flagOpts: opts("-q", "--quiet", "-v", "--verbose", "-n", "--no-cache", "-h", "--help", "-V", "--version",
			"--native-tls", "--no-native-tls", "--offline", "--no-offline", "--preview", "--no-preview",
			"--isolated", "--show-settings", "--no-progress", "--no-installer-metadata", "--no-config",
			"--managed-python", "--no-managed-python", "--no-python-downloads", "--allow-python-downloads",
			"--all-extras", "--no-dev", "--dev", "--only-dev", "--no-default-groups", "--all-groups", "--exact",
			"--no-editable", "--no-env-file", "--active", "--no-active", "--no-sync", "--locked", "--frozen",
			"--no-index", "-U", "--upgrade", "--reinstall", "--force-reinstall", "--pre", "--no-build-isolation",
			"--compile-bytecode", "--compile", "--no-sources", "--no-build", "--no-binary", "--refresh",
			"--all-packages", "--no-project", "--no-cache-dir", "--system-certs",
			"--require-build-hashes", "--no-require-build-hashes"),
		pythonOpts: map[string][]string{"-s": {"python"}, "--script": {"python"}, "--gui-script": {"python"},
			"-m": {"python", "-m"}, "--module": {"python", "-m"}},
		pyScripts: true},
	"poetry": {verb: "run", valueOpts: opts("-C", "--directory", "-P", "--project"),
		flagOpts: opts("-q", "--quiet", "-v", "--verbose", "-n", "--no-interaction", "--ansi", "--no-ansi",
			"--no-plugins", "--no-cache", "-h", "--help", "-V", "--version")},
	"pipx": {verb: "run", valueOpts: opts("--spec", "--python", "--pip-args", "-i", "--index-url", "--backend"),
		flagOpts: opts("-q", "--quiet", "-v", "--verbose", "--no-cache", "--pypackages", "--path",
			"--system-site-packages", "--fetch-missing-python", "-h", "--help", "--version"),
		pyScripts: true},
	"conda":      condaRun,
	"mamba":      condaRun,
	"micromamba": condaRun,
	"bundle": {verb: "exec", valueOpts: opts("--gemfile", "-r", "--retry"),
		flagOpts: opts("--keep-file-descriptors", "-V", "--verbose", "--no-color", "-h", "--help")},
}

// option reads one option word of the row: whether its value is the next
// word, the words Python is run with when it is one of pythonOpts, and
// false when the row doesn't list it (or one letter of a short cluster).
func (row launcherRow) option(w string) (takesNext bool, python []string, ok bool) {
	if strings.HasPrefix(w, "--") {
		name, _, attached := strings.Cut(w, "=")
		switch {
		case row.valueOpts[name]:
			return !attached, nil, true
		case attached:
			return false, nil, false
		case row.pythonOpts[name] != nil:
			return false, row.pythonOpts[name], true
		case row.flagOpts[name]:
			return false, nil, true
		}
		return false, nil, false
	}
	for k := 1; k < len(w); k++ {
		o := "-" + w[k:k+1]
		switch {
		case row.valueOpts[o]:
			// The rest of the word is its value, or the next word is.
			return k == len(w)-1, python, true
		case row.pythonOpts[o] != nil:
			python = row.pythonOpts[o]
		case !row.flagOpts[o]:
			return false, nil, false
		}
	}
	return false, python, true
}

// launcher reads a launcher's options up to its verb and after it, and
// classifies the command it runs with the line's standard input, which the
// command inherits. A command the launcher hands to Python (see launcherRow)
// is read as that python line. An option the row doesn't list is read both
// ways, as a flag and as taking the next word (an attached long value takes
// nothing more), and the command each reading finds is classified, so what
// either would run is seen. It reports false for such a line, and for a line
// with another verb (uv pip install, uv tool run) or a word before the verb
// it can't read; the caller then reads the line as any unknown program too,
// so a gated command among its words stays unresolved.
func (c *classifier) launcher(base string, rest []arg, sc *scope, depth int, via string, in *stdin) bool {
	row := launchers[base]
	type reading struct {
		at     int
		python []string
	}
	type state struct {
		at       int
		verbSeen bool
		python   string
	}
	clean := true
	var found []reading
	// Every state a reading passes is recorded, and a reading that comes to
	// one already passed stops there, since the rest of it was read then.
	// So the walk is linear, and each pass counts against the step budget.
	passed := map[state]bool{}
	var walk func(i int, verbSeen bool, python []string)
	walk = func(i int, verbSeen bool, python []string) {
		for ; i < len(rest); i++ {
			s := state{i, verbSeen, strings.Join(python, " ")}
			if passed[s] || !c.step() {
				return
			}
			passed[s] = true
			a := rest[i]
			switch {
			case !verbSeen && !a.literal:
				clean = false
				return
			case !verbSeen && a.val == row.verb:
				verbSeen = true
				continue
			case !verbSeen && !strings.HasPrefix(a.val, "-"):
				clean = false
				return
			case verbSeen && a.literal && a.val == "--":
				found = append(found, reading{i + 1, python})
				return
			case verbSeen && (!a.literal || !strings.HasPrefix(a.val, "-") || a.val == "-"):
				// The command; dispatch reads a word it can't.
				found = append(found, reading{i, python})
				return
			}
			next, py, ok := row.option(a.val)
			if !ok {
				clean = false
				if !strings.HasPrefix(a.val, "--") || !strings.Contains(a.val, "=") {
					walk(i+2, verbSeen, python)
				}
				continue
			}
			if py != nil && !verbSeen {
				clean = false
				return
			}
			if py != nil {
				python = py
			}
			if next {
				i++
			}
		}
		if !verbSeen {
			clean = false
		}
	}
	walk(0, false, nil)
	done := map[string]bool{}
	for _, r := range found {
		key := strconv.Itoa(r.at) + " " + strings.Join(r.python, " ")
		if r.at >= len(rest) || done[key] {
			continue
		}
		// Each reading classifies the rest of the line again, so its length
		// counts against the step budget, and many readings run it out.
		if !c.charge(len(rest) - r.at) {
			break
		}
		done[key] = true
		cmd, python := rest[r.at:], r.python
		if python == nil && row.pyScripts && cmd[0].literal {
			w := cmd[0].val
			if strings.HasSuffix(w, ".py") || strings.HasSuffix(w, ".pyw") || (base == "uv" && w == "-") {
				python = []string{"python"}
			}
		}
		if python != nil {
			words := make([]arg, 0, len(python)+len(cmd))
			for _, w := range python {
				words = append(words, arg{val: w, literal: true})
			}
			cmd = append(words, cmd...)
		}
		c.dispatch(cmd, nil, c.child(sc), depth+1, via, in)
	}
	return clean
}

func isPlainWrapper(base string) bool {
	_, ok := wrappers[base]
	return ok
}

// known reports whether a name is one the tables read.
func (c *classifier) known(base string) bool {
	if base == "gh" || base == "git" || readOnly[base] || c.ro[base] || c.scripts[base] {
		return true
	}
	_, w := wrappers[base]
	_, s := shellDialect(base)
	return w || s || producers[base] || remotes[base] || shellTextWrappers[base] || writers[base] || packageRunners[base] ||
		foreignShells[base] || interpreterFamily(base) != "" || base == "eval" || base == "source" ||
		base == "." || base == "niwa"
}

// globCouldBe lists what a glob command word could match among gated
// programs, shells, wrappers, interpreters and listed scripts.
func (c *classifier) globCouldBe(pattern string) []Kind {
	pat := GoPattern(foldName(path.Base(pattern)))
	match := func(name string) bool {
		ok, err := path.Match(pat, name)
		return err != nil || ok
	}
	set := map[Kind]bool{}
	if match("gh") {
		for _, k := range ghKinds {
			set[k] = true
		}
	}
	if match("git") {
		for _, k := range gitKinds {
			set[k] = true
		}
	}
	for s := range c.scripts {
		if match(s) {
			set[Script] = true
		}
	}
	runners := []string{"eval", "env", "sudo", "xargs", "find", "ssh", "python", "python3", "node", "perl", "ruby", "php", "awk", "osascript", "niwa"}
	for s := range shells {
		runners = append(runners, s)
	}
	for w := range wrappers {
		runners = append(runners, w)
	}
	for _, r := range runners {
		if match(r) {
			for _, k := range c.catalog() {
				set[k] = true
			}
			break
		}
	}
	return sortedKinds(set)
}

// eval re-parses its words as shell text when they're all literal. The
// text runs in this shell, so its commands read eval's standard input, in.
func (c *classifier) eval(rest []arg, sc *scope, depth int, via string, in *stdin) {
	if len(rest) == 0 {
		return
	}
	parts := make([]string, len(rest))
	for i, a := range rest {
		if !a.literal {
			c.unresolved(ReasonNonLiteralText, c.catalog(), append([]string{"eval"}, words(rest)...), sc, via)
			losePositional(sc)
			return
		}
		parts[i] = a.val
	}
	// eval joins its words with spaces and runs the result as written, in
	// this shell. The text is walked on a copy, so the directory it may
	// change isn't followed here, but the words a set in it gives are kept
	// with those the parameters held. Its first command reads eval's
	// standard input.
	walked := c.copy(sc)
	c.classifyExactIn(strings.Join(parts, " "), dialectHost, walked, depth+1, ViaShellText, in)
	c.ranText(sc, walked)
	sc.mayTakePositional(walked)
}

// ranText applies to sc what running eval text walked on the scope walked
// does to the caller's directory. Text that leaves the directory known and
// where it was (no cd, no sourced file, no call to a function the walker
// can't follow) keeps it. Otherwise the directory isn't followed, and when
// the text changes directory or sources a file a later relative write
// target is unresolved.
func (c *classifier) ranText(sc, walked *scope) {
	why := movedBy(walked)
	if why == "" && sc.dirKnown && walked.dirKnown && walked.dir == sc.dir && walked.sourced == sc.sourced {
		return
	}
	sc.dirKnown = false
	if why != "" {
		sc.loseDir(why)
	}
}

// trap reads trap [-lp] [--] [handler sigspec...]: the handler is shell
// text the shell runs on the signal. -l and -p only list, and a handler of
// - (or none, with one signal) resets.
func (c *classifier) trap(rest []arg, sc *scope, depth int) {
	i := 0
	for i < len(rest) && rest[i].literal && len(rest[i].val) > 1 && rest[i].val[0] == '-' {
		v := rest[i].val
		i++
		if v == "--" {
			break
		}
		if strings.ContainsAny(v[1:], "lp") {
			return
		}
	}
	rest = rest[i:]
	if len(rest) < 2 || rest[0].literal && rest[0].val == "-" {
		return
	}
	// The handler runs at the signal, with the values then, which the
	// text may change after the trap call: walk it as a function body.
	hs := c.funcScope(sc)
	c.textArg(rest[0], true, hs, depth, ViaExecSlot) // the shell runs the handler as written
	// A DEBUG trap runs before every later command, in this shell.
	if why := movedBy(hs); why != "" {
		sc.loseDir(why)
	}
}

// hash -p path name (bash) and hash name=path (zsh) bind a command name to
// any program, so later words naming it can run gh or git under another
// name. The walker doesn't track the binding: the call is unresolved.
func (c *classifier) hash(rest []arg, argvW []string, sc *scope, via string) {
	for _, a := range rest {
		if a.val == "--" {
			continue
		}
		bind := strings.Contains(a.val, "=") ||
			len(a.val) > 1 && a.val[0] == '-' && strings.Contains(a.val[1:], "p")
		if bind || !a.literal {
			c.unresolved(ReasonRunTime, c.catalog(), argvW, sc, via)
			return
		}
	}
}

// mapfileCallback reads mapfile's and readarray's -C callback, shell text
// the shell evaluates every -c lines with the index and the line appended.
func (c *classifier) mapfileCallback(rest []arg, sc *scope, depth int) {
	vals := valueOpts["mapfile"]
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		v := a.val
		if !a.literal {
			// A run-time word where options are read may be -C text.
			if strings.HasPrefix(v, "-") || strings.HasPrefix(v, NonLiteral) {
				c.unresolved(ReasonNonLiteralText, c.catalog(), nil, sc, ViaExecSlot)
			}
			return
		}
		if v == "--" || len(v) < 2 || v[0] != '-' {
			return
		}
		for k := 1; k < len(v); k++ {
			if strings.IndexByte(vals, v[k]) < 0 {
				continue
			}
			var val arg
			if k < len(v)-1 {
				val = arg{val: v[k+1:], literal: true}
			} else if i+1 < len(rest) {
				i++
				val = rest[i]
			} else {
				return
			}
			if v[k] == 'C' {
				// The callback runs in this shell, as mapfile reads.
				// Not exact: bash appends the index and the line to
				// the callback's text.
				c.textArg(val, false, c.copy(sc), depth, ViaExecSlot)
			}
			break
		}
	}
}

// shellTextArg re-parses one word as shell text a new process runs, which
// sees only exported names. The program may rewrite the text before a
// shell runs it, so it walks with the help shortcuts off (classifyText);
// exactShellTextArg is for a program that hands it to sh as it stands.
func (c *classifier) shellTextArg(a arg, sc *scope, depth int, via string) {
	c.textArg(a, false, c.child(sc), depth, via)
}

// exactShellTextArg is shellTextArg for text a shell runs exactly as
// written (sh -c, su -c, git rebase -x and the like): the help shortcuts
// stay on (classifyExact).
func (c *classifier) exactShellTextArg(a arg, sc *scope, depth int, via string) {
	c.textArg(a, true, c.child(sc), depth, via)
}

// textArg re-parses one word as shell text, walked in sc: exactly as
// written (classifyExact) when exact is set, else with the help shortcuts
// off (classifyText).
func (c *classifier) textArg(a arg, exact bool, sc *scope, depth int, via string) {
	if !a.literal {
		c.unresolved(ReasonNonLiteralText, c.catalog(), []string{NonLiteral}, sc, via)
		return
	}
	if exact {
		c.classifyExact(a.val, dialectHost, sc, depth+1, via)
		return
	}
	c.classifyText(a.val, dialectHost, sc, depth+1, via)
}

// shellOptsWithValue are shell options that take the next word.
var shellOptsWithValue = map[string]bool{"-o": true, "+o": true, "-O": true, "+O": true, "--rcfile": true, "--init-file": true}

// shell handles bash, sh, zsh and friends: -c text, a script operand, or
// commands read from standard input.
func (c *classifier) shell(base string, rest []arg, argvW []string, sc *scope, depth int, via string, in *stdin) {
	d, _ := shellDialect(base)
	cflag := false
	stdinFlag := false
	i := 0
	for ; i < len(rest); i++ {
		a := rest[i]
		if !a.literal {
			break
		}
		if a.val == "--" || a.val == "-" {
			i++
			break
		}
		if shellOptsWithValue[a.val] {
			i++
			continue
		}
		if strings.HasPrefix(a.val, "--") {
			continue
		}
		if (strings.HasPrefix(a.val, "-") || strings.HasPrefix(a.val, "+")) && len(a.val) > 1 {
			if strings.ContainsRune(a.val[1:], 'c') && a.val[0] == '-' {
				cflag = true
			}
			if strings.ContainsRune(a.val[1:], 's') && a.val[0] == '-' {
				stdinFlag = true
			}
			// -o and -O take the next word (an option name) even inside a
			// cluster: bash -euo pipefail.
			if strings.ContainsAny(a.val[1:], "oO") {
				i++
			}
			continue
		}
		break
	}
	if cflag {
		if i >= len(rest) {
			return
		}
		text := rest[i]
		if !text.literal {
			c.unresolved(ReasonNonLiteralText, c.catalog(), argvW, sc, via)
			return
		}
		cs := c.child(sc)
		// The words after the text are its positional parameters, so a
		// literal one is what $1 or "$@" names there: sh -c 'rm "$1"' sh x.
		bindPositional(cs, rest[i+1:])
		c.noteWords(rest[i+1:], "")
		// The new shell's statements run, or not, on their own terms: a
		// condition around the shell's command doesn't hold its shift or
		// its assignments (probeHold).
		outer := c.enterShell()
		// -c text runs as written, and its commands inherit the shell's
		// standard input: sh -c sh reads what is piped into sh -c.
		c.classifyExactIn(text.val, d, cs, depth+1, ViaShellText, in)
		read, may := c.leaveShell(outer)
		// In a probe a parameter nothing binds stands for the match
		// already.
		if read && !c.probing {
			c.unplacedWrites(text.val, d, rest[i+1:], may, sc, depth)
		}
		return
	}
	if i < len(rest) && !stdinFlag && !isStdinPath(rest[i]) {
		c.scriptOperand(rest[i:], argvW, sc, via, true)
		return
	}
	c.stdinText(in, d, argvW, c.child(sc), depth)
}

// stdinText reads commands a shell takes on standard input, walked in sc:
// a child scope for a new shell, a copy for source in this one. All of it
// is walked with the help shortcuts off (classifyText), on purpose, even
// a quoted here-doc that is exactly what runs: pipeOutput only
// approximates echo and printf (it joins the words with spaces and
// converts only \n, where printf '%s\n' a --help puts --help on a line of
// its own and zsh's echo stops at \c), so a help flag in it may not be on
// the line it seems to be, and one rule for every standard input keeps
// the exact cases from needing to be told apart.
func (c *classifier) stdinText(in *stdin, d dialect, argvW []string, sc *scope, depth int) {
	if in == nil {
		return
	}
	if in.literal {
		c.classifyText(in.text, d, sc, depth+1, ViaShellText)
	}
	if !in.literal || in.partial {
		c.unresolved(ReasonNonLiteralText, c.catalog(), argvW, sc, ViaShellText)
		if in.known != "" {
			c.classifyText(in.known, d, sc, depth+1, ViaShellText)
		}
	}
}

// listedScript matches a script path against the listed script names
// ([gate.scripts]), the one rule for a script a shell, source or . runs
// (scriptOperand) and a script sed reads with -f: a literal path by its
// base name, and a path whose directory is known only at run time by its
// literal base name, with the via that says so. Process substitution, a
// descriptor path and a glob match nothing. ok is false when nothing is
// listed under the name.
func (c *classifier) listedScript(op arg, via string) (name, how string, ok bool) {
	switch {
	case op.procSubst || op.literal && isFdPath(op.val):
	case op.literal:
		b := foldName(path.Base(op.val))
		return b, via, c.scripts[b]
	case op.glob && !strings.Contains(op.val, NonLiteral):
	case op.baseLit:
		b := foldName(op.base)
		return b, pickVia(via, ViaNonLiteralDir), c.scripts[b]
	}
	return "", "", false
}

// scriptOperand matches a script operand (of a shell, source or .) against
// the listed script names (listedScript). Script bodies are never read.
func (c *classifier) scriptOperand(rest []arg, argvW []string, sc *scope, via string, isShell bool) {
	if len(rest) == 0 {
		return
	}
	op := rest[0]
	if b, how, ok := c.listedScript(op, via); ok {
		c.addOp(Operation{Kind: Script, Script: b, Argv: argvW, Dir: sc.dirOrEmpty(), Via: how})
	}
	switch {
	case op.procSubst || op.literal && isFdPath(op.val):
		// <(...) or a descriptor other than standard input (a here-doc
		// or here-string on fd 3, say): the script is text the line
		// makes, which could run anything.
		c.unresolved(ReasonRunTime, c.catalog(), argvW, sc, via)
	case op.literal:
		// Under EXTENDED_GLOB the script's name is a pattern
		// (./merge-exec.^x), which may expand to a listed script.
		if op.xpat != "" {
			if could := c.globCouldBe(op.xpat); len(could) > 0 {
				c.unresolved(ReasonGlobWord, []Kind{Script}, argvW, sc, via)
			}
		}
		if c.scriptWritten(op, sc) {
			// The line writes this file: its text is whatever the line
			// put there, which the walker doesn't hold.
			c.unresolved(ReasonWrittenScript, c.catalog(), argvW, sc, via)
		}
	case op.glob && !strings.Contains(op.val, NonLiteral):
		if could := c.globCouldBe(op.pattern()); len(could) > 0 {
			c.unresolved(ReasonGlobWord, []Kind{Script}, argvW, sc, via)
		}
	case op.glob && op.baseLit:
		// A glob in a directory known only at run time ($D/merge*.sh): its
		// file-name part is matched as the same glob in a literal one is.
		if c.globCouldBeScript(op.pattern()) {
			c.unresolved(ReasonGlobWord, []Kind{Script}, argvW, sc, via)
		}
	case op.baseLit:
		// Under EXTENDED_GLOB the file-name part may be a pattern
		// ($D/merge-exec.^x), matched as a run-time-directory glob is.
		if op.xpat != "" && c.globCouldBeScript(op.xpat) {
			c.unresolved(ReasonGlobWord, []Kind{Script}, argvW, sc, via)
		}
		if c.scriptWritten(op, sc) {
			c.unresolved(ReasonWrittenScript, c.catalog(), argvW, sc, via)
		}
	default:
		c.unresolved(ReasonRunTime, []Kind{Script}, argvW, sc, via)
	}
}

// scriptWritten reports a script path the line writes, before the run or,
// as contentWritten says, after it: a literal path by contentWritten, and
// one whose directory is known only at run time ("$D"/s.sh) by its file
// name, as contentWritten matches a path whose directory it doesn't know.
// A glob, or a file name known only at run time, is read by its own rule.
func (c *classifier) scriptWritten(op arg, sc *scope) bool {
	switch {
	case op.literal:
		return c.contentWritten(op.val, sc) || c.listedTreeWritten(op.val, sc)
	case !op.glob && op.baseLit:
		return c.contentBases[op.base] || c.listedTreeByName(op.base)
	}
	return false
}

// globCouldBeScript reports whether the file-name part of a glob could
// match a listed script name.
func (c *classifier) globCouldBeScript(pattern string) bool {
	pat := GoPattern(foldName(path.Base(pattern)))
	for s := range c.scripts {
		if ok, err := path.Match(pat, s); err != nil || ok {
			return true
		}
	}
	return false
}

// contentWritten reports a path whose content the line produces
// (a content write: a redirection, tee, dd of=, an in-place edit, a copy of
// such a file, or a copy, move or link of any file onto a listed script's
// name: ontoListed). The writes are those walked so far, and the maps are
// never reset: a text is walked once as zsh and once as bash, and the
// first walk's writes stay for the second, so a write after this point on
// the line counts too (sh s.sh; echo x > s.sh). That is stricter than the
// shell, and can only read more lines as unresolved. A file the line only
// touched otherwise
// (chmod, chown, rm, mv or ln of a file already there, a cp from one)
// doesn't count: its content is what was there before the line ran. A
// write through a directory known only at run time counts by its file
// name (noteContentBase). Two paths match when
// they name the same file from directories the walker knows; when either
// directory isn't known, a matching file name is enough, which can only
// read more lines as unresolved.
//
// The writes are looked up in the maps indexContent builds, not scanned:
// a line of many writes and many runs would otherwise cost their product.
// The bytes each lookup cleans count against the expansion budget; past
// it the walk has tripped and the line is unresolved anyway.
func (c *classifier) contentWritten(p string, sc *scope) bool {
	if p == "" {
		return false
	}
	target := contentAbs(p, sc.dirOrEmpty())
	if !c.grow(0, len(target)+len(p)) {
		return true
	}
	base := path.Base(path.Clean(p))
	if target == "" {
		return c.contentBases[base]
	}
	return c.contentPaths[target] || c.contentBasesNoDir[base]
}

// contentAbs is p as an absolute, cleaned path from dir, or "" when it is
// relative to a directory the walker doesn't know.
func contentAbs(p, dir string) string {
	switch {
	case path.IsAbs(p):
		return path.Clean(p)
	case dir != "":
		return path.Join(dir, p)
	}
	return ""
}

// indexContent adds one content write to the maps contentWritten reads:
// its absolute path when its directory is known, and its file name, in
// contentBasesNoDir as well when the directory isn't. The bytes cleaned
// count against the expansion budget.
func (c *classifier) indexContent(w WriteTarget) {
	if w.Path == "" || w.Path == "/dev/null" {
		return
	}
	written := contentAbs(w.Path, w.Dir)
	if !c.grow(0, len(written)+len(w.Path)) {
		return
	}
	if c.contentPaths == nil {
		c.contentPaths, c.contentBases, c.contentBasesNoDir = map[string]bool{}, map[string]bool{}, map[string]bool{}
	}
	base := path.Base(path.Clean(w.Path))
	c.contentBases[base] = true
	if written == "" {
		c.contentBasesNoDir[base] = true
		return
	}
	c.contentPaths[written] = true
}

// isStdinPath reports an operand naming standard input, which a shell or
// source reads as the script: `. /dev/stdin <<< text` runs text.
func isStdinPath(a arg) bool {
	if !a.literal {
		return false
	}
	switch path.Clean(a.val) {
	case "/dev/stdin", "/dev/fd/0", "/proc/self/fd/0":
		return true
	}
	return false
}

// isFdPath reports a path naming an open file descriptor: /dev/fd/N,
// /proc/self/fd/N or /proc/<pid>/fd/N. Standard input is read as the
// script's text where the walker has it (see isStdinPath); any other
// descriptor holds text the walker doesn't follow.
func isFdPath(p string) bool {
	p = path.Clean(p)
	dir, n := path.Split(p)
	if n == "" || strings.Trim(n, "0123456789") != "" {
		return false
	}
	switch {
	case dir == "/dev/fd/":
		return true
	case strings.HasPrefix(dir, "/proc/") && strings.HasSuffix(dir, "/fd/"):
		return true
	}
	return false
}

// wrapper strips a program wrapper's own options and dispatches the command
// it runs. An option the row doesn't know is read both ways: as a flag alone
// and as taking the next word.
func (c *classifier) wrapper(base string, rest []arg, sc *scope, depth int, via string, in *stdin) {
	row := wrappers[base]
	if base == "builtin" && len(rest) > 0 && rest[0].literal && !knownBuiltin(rest[0].val) {
		// builtin runs only a builtin: a name that isn't one of bash's or
		// zsh's was loaded at run time (enable -f, zmodload, a startup
		// file) and could do anything.
		c.unresolved(ReasonUnmodelled, c.catalog(), append([]string{"builtin"}, words(rest)...), sc, via)
		return
	}
	if base == "noglob" {
		rest = noglobWords(rest)
	}
	c.wrapperFrom(base, row, rest, 0, row.positional, sc, depth, via, in, 0, nil)
}

// noglobWords are words under zsh's noglob, which turns off filename
// generation for the command's words: a * or ? stays literal. Brace and
// tilde expansion still happen, so a word starting with ~ keeps its mark.
func noglobWords(words []arg) []arg {
	lit := make([]arg, len(words))
	for k, a := range words {
		if a.glob && !strings.Contains(a.val, NonLiteral) && !strings.HasPrefix(a.val, "~") {
			a.glob, a.literal, a.qual, a.hasQual = false, true, "", false
		}
		lit[k] = a
	}
	return lit
}

// zshPrecommandCall is argv with zsh's precommand modifiers noglob,
// nocorrect and - taken off the front, its words as noglob leaves them:
// the command they run, a function as much as anything else. Under bash
// they are programs, and this reading runs no function. A command word
// known only at run time leaves argv as it is.
func zshPrecommandCall(argv []arg) []arg {
	i, noglob := 0, false
	for ; i < len(argv)-1 && argv[i].literal; i++ {
		if argv[i].val == "noglob" {
			noglob = true
		} else if argv[i].val != "nocorrect" && argv[i].val != "-" {
			break
		}
	}
	if !argv[i].literal {
		return argv
	}
	if noglob {
		return noglobWords(argv[i:])
	}
	return argv[i:]
}

// withFilled is a as the shell hands it on when a $PWD or $HOME in it was
// filled in (arg.filled): env -C "$PWD"/x runs in the directory's x.
func withFilled(a arg) arg {
	if a.literal || a.filled == "" {
		return a
	}
	return arg{val: a.filled, literal: true, via: a.via}
}

// filledWords is words as the shell passes them on, each read through
// withFilled: f "$PWD"/x binds $1 to the directory's x, as sh -c's words
// and set's do.
func filledWords(words []arg) []arg {
	out := make([]arg, len(words))
	for i, w := range words {
		out[i] = withFilled(w)
	}
	return out
}

// chdirOpt reads env's -C and --chdir and sudo's -D and --chdir at rest[i]:
// the directory the command runs in and how many words the option takes.
// The value is attached (-Cdir, --chdir=dir), the next word, or the rest of
// a cluster of options that take none (env -iC dir). getopt_long takes an
// unambiguous prefix of a long option (env --ch, sudo --chd); a prefix sudo
// can't tell from --chroot is an error, and the command doesn't run.
func chdirOpt(base string, rest []arg, i int) (arg, int, bool) {
	var letter byte
	var flags, long string
	switch base {
	case "env":
		letter, flags, long = 'C', "i0v", "--c"
	case "sudo":
		letter, flags, long = 'D', "AbEHiKknPSsB", "--ch"
	default:
		return arg{}, 0, false
	}
	a := withFilled(rest[i])
	if !a.literal && !a.oneField {
		// An unquoted expansion may split into several words, one of
		// them the command.
		return arg{}, 0, false
	}
	v := a.val
	next := func() (arg, int, bool) {
		if !a.literal || i+1 >= len(rest) {
			return arg{}, 0, false
		}
		return withFilled(rest[i+1]), 2, true
	}
	// value is the directory attached to the option: the rest of the
	// word, known only at run time when the word holds an expansion
	// (--chdir="$D"), as it is in a word of its own.
	value := func(val string) arg {
		if a.literal {
			return arg{val: val, literal: true}
		}
		return arg{val: val, oneField: true}
	}
	if strings.HasPrefix(v, "--") {
		name, val, eq := strings.Cut(v, "=")
		if len(name) < len(long) || !strings.HasPrefix("--chdir", name) {
			return arg{}, 0, false
		}
		if eq {
			return value(val), 1, true
		}
		return next()
	}
	if len(v) < 2 || v[0] != '-' {
		return arg{}, 0, false
	}
	for k := 1; k < len(v); k++ {
		switch {
		case v[k] == letter && k+1 < len(v):
			return value(v[k+1:]), 1, true
		case v[k] == letter:
			return next()
		case strings.IndexByte(flags, v[k]) < 0:
			// NonLiteral among them: an option known only at run time.
			return arg{}, 0, false
		}
	}
	return arg{}, 0, false
}

// optionGlob reads a glob starting with - among env's or sudo's options
// (env -C.cl*) as the shell does: expanded where the shell is before the
// program runs, so the names it matched are the program's options. With one
// name, or several none of which names a directory (chdirOpt), it returns
// rest with those names as literal words in the glob's place. Several where
// one names a directory are unresolved (nil words): the last directory given
// wins, in the order the shell's collation sorts the names, and the gate
// matches more names than the shell does. ok is false for any other word and
// for one that matched nothing, which the program gets as written.
func (c *classifier) optionGlob(base string, rest []arg, i int, sc *scope) (words []arg, ok bool) {
	a := rest[i]
	if base != "env" && base != "sudo" || !strings.HasPrefix(a.val, "-") {
		return nil, false
	}
	found := c.globNames(a, sc)
	if len(found) == 0 {
		return nil, false
	}
	total := 0
	for _, n := range found {
		total += len(n)
	}
	if !c.grow(0, total) || !c.charge(len(found)+len(rest)) {
		return nil, false
	}
	words = make([]arg, 0, len(rest)+len(found)-1)
	words = append(words, rest[:i]...)
	for _, n := range found {
		words = append(words, arg{val: n, literal: true, via: a.via})
	}
	words = append(words, rest[i+1:]...)
	if len(found) > 1 {
		for k := i; k < i+len(found); k++ {
			if _, _, chdir := chdirOpt(base, words, k); chdir {
				c.addOp(Operation{Kind: Unresolved, CouldBe: []Kind{GateWrite}, Reason: ReasonGlobDir, Dir: sc.dirOrEmpty()})
				return nil, true
			}
		}
	}
	return words, true
}

// inDir is the scope a wrapper's command runs in: sc, or a copy of it moved
// into the directory a chdirOpt named, as cd would move it. env and sudo
// call chdir on the name as given, so one starting with - (env -C -) is
// the directory of that name, not OLDPWD or an option, and one that can't
// be read leaves the directory unknown.
func (c *classifier) inDir(sc *scope, dir *arg) *scope {
	if dir == nil {
		return sc
	}
	d := *dir
	if d.literal && strings.HasPrefix(d.val, "-") {
		d.val = "./" + d.val
	}
	moved := c.copy(sc)
	c.cd([]arg{{val: "cd", literal: true}, d}, moved, false, true)
	return moved
}

// switchesUser names the programs that run their command as another user,
// or may: the repository gh acts on is read from that user's HOME.
var switchesUser = opts("sudo", "su", "doas", "runuser", "pkexec", "sg", "newgrp", "setpriv", "chroot",
	"machinectl", "systemd-run", "run0", "ksu", "calife", "super", "dzdo", "pfexec")

func (c *classifier) wrapperFrom(base string, row wrapperRow, rest []arg, i, positional int, sc *scope, depth int, via string, in *stdin, forks int, dir *arg) {
	for i < len(rest) {
		if !c.step() {
			return
		}
		a := rest[i]
		if !a.literal {
			if words, ok := c.optionGlob(base, rest, i, sc); ok {
				if words == nil {
					// Several names, one of them a directory: where
					// the command runs isn't known.
					dir = &arg{val: a.val}
					i++
					continue
				}
				rest = words
				continue
			}
			// Only a directory option whose own part is written out
			// (--chdir="$D") is read; any other word known only at run
			// time ends the options.
			d, words, ok := chdirOpt(base, rest, i)
			if !ok {
				break
			}
			if base == "env" {
				sc.markGHMoved()
			}
			dir = &d
			i += words
			continue
		}
		v := a.val
		if v == "--" {
			// -- ends the options, not the operands: timeout -- 1 cmd
			// still takes 1 as its duration. The word after -- is read as
			// the command too, as a line missing its operand would have
			// it.
			if positional > 0 && i+1 < len(rest) && c.handOn(rest[i+1:]) {
				c.dispatch(rest[i+1:], nil, sc, depth, via, in)
			}
			i += 1 + positional
			break
		}
		if base == "env" && strings.HasPrefix(v, "-") {
			// Only NAME=value keeps the repository: an option can
			// change the directory (-C), strip names gh and git read
			// (-i, -u), or split more of them in (-S), and GNU env
			// takes any unambiguous prefix of a long one (--ch=).
			sc.markGHMoved()
		}
		if d, words, ok := chdirOpt(base, rest, i); ok {
			// The command runs in that directory; a redirect on the line
			// is the shell's, opened where the shell is. The last one
			// given wins.
			dir = &d
			i += words
			continue
		}
		if row.settings && strings.Contains(v, "=") && !strings.HasPrefix(v, "-") {
			if base == "sudo" && strings.HasPrefix(v, "/") {
				// sudo may run a path holding = as the command rather
				// than take it as a setting: read it both ways.
				if !c.handOn(rest[i:]) {
					return
				}
				c.dispatch(rest[i:], nil, c.child(sc), depth, via, in)
			}
			c.wrapperSetting(v, sc, depth, via)
			i++
			continue
		}
		if set, words, ok := setenvValue(base, rest, i); ok {
			if set.literal && strings.Contains(set.val, "=") {
				c.wrapperSetting(set.val, sc, depth, via)
			} else if !set.literal {
				// A setting whose name can't be read could be any name,
				// BASH_FUNC_ among them.
				c.unresolved(ReasonRunTime, c.catalog(), nil, sc, via)
			}
			i += words
			continue
		}
		envS := base == "env" && len(v) > 1 && v[0] == '-' && v[1] != '-' && strings.IndexByte(v, 'S') > 0 &&
			!strings.ContainsAny(v[1:strings.IndexByte(v, 'S')], "uCP") // -u NAME, -C DIR, -P PATH take the rest as their value
		if envS || base == "env" && strings.HasPrefix(v, "--split-string") {
			var text string
			if envS {
				// -S alone or at the end of a cluster (env -iS 'cmd').
				text = v[strings.IndexByte(v, 'S')+1:]
			} else {
				text = strings.TrimPrefix(v, "--split-string=")
			}
			if text == "" || v == "--split-string" {
				if i+1 >= len(rest) {
					return
				}
				i++
				if !rest[i].literal {
					c.unresolved(ReasonNonLiteralText, c.catalog(), nil, sc, via)
					return
				}
				text = rest[i].val
			}
			if envSplitHasSyntax(text) {
				// env -S isn't a shell: it splits this text in ways
				// the shell reading the joined text wouldn't.
				c.unresolved(ReasonNonLiteralText, c.catalog(), nil, sc, via)
				return
			}
			// The split words are env's own arguments: env parses its
			// options and NAME= settings again over them and the words
			// after. The command env prefix keeps the first -S word
			// from being read by the shell as a reserved word, an
			// assignment or !, which env would take as a program name,
			// a setting or an argument.
			c.classifyJoined("command env "+text, rest[i+1:], false, dialectBash, c.child(c.inDir(sc, dir)), depth+1, ViaShellText)
			return
		}
		if base == "flock" && (v == "-c" || v == "--command") {
			if i+1 < len(rest) {
				c.exactShellTextArg(rest[i+1], sc, depth, ViaShellText) // flock hands it to sh -c
			}
			return
		}
		if base == "nice" && len(v) > 1 && v[0] == '-' && isDigits(v[1:]) {
			i++
			continue
		}
		if strings.HasPrefix(v, "-") && len(v) > 1 {
			opt := v
			if eq := strings.IndexByte(v, '='); eq > 0 {
				i++
				continue
			}
			if row.valueOpts[opt] {
				i += 2
				continue
			}
			if row.boolOpts[opt] {
				i++
				continue
			}
			// Combined short flags (-iu) or an unknown option: fork.
			if forks < 3 {
				c.wrapperFrom(base, row, rest, i+2, positional, sc, depth, via, in, forks+1, dir)
			}
			i++
			continue
		}
		if positional > 0 {
			positional--
			i++
			continue
		}
		break
	}
	if i >= len(rest) || !c.handOn(rest[i:]) {
		return
	}
	if givesArgv0(base, rest[:i]) {
		defer func(prev bool) { c.argv0Given = prev }(c.argv0Given)
		c.argv0Given = true
	}
	if dir != nil {
		// The shell expands a glob in its own directory, before the
		// command moves, and the command takes the names it gives in the
		// new one. The command is read where the shell is, and the
		// commands that reading records name the directory their glob
		// operands' names land in (NamesIn), for the gate to join. It is
		// read in that directory too, below, as its other words are. The
		// reading where the shell is stands for every command, glob or
		// not: it is the one the gate gave before it followed the
		// directory, and a directory it can't name (env -C "$D") leaves
		// it the only reading of a relative name.
		here := c.copy(sc)
		from := len(c.cmds)
		c.dispatch(rest[i:], nil, here, depth, via, in)
		if moved := c.inDir(sc, dir); moved.dirKnown && here.dirKnown {
			for k := from; k < len(c.cmds); k++ {
				if c.cmds[k].Via == via && c.cmds[k].Dir == here.dir {
					c.cmds[k].NamesIn = moved.dir
				}
			}
		}
	}
	sc = c.inDir(sc, dir)
	if base == "sudo" && sudoRunsAShell(rest[:i]) {
		if text, at, ok := c.sudoShellText(rest[i:]); ok && text != "" {
			// The shell reads the joined words: read them as it does,
			// besides as the words they were.
			c.classifyRejoined(text, at, false, dialectBash, c.child(sc), depth+1, ViaShellText)
		} else if c.tripped {
			return
		}
	}
	if base == "run0" && run0RunsAShell(rest[:i]) {
		// run0 -i joins the words with plain spaces, escaping nothing, as
		// ssh does: the shell reads ; && | and quotes in them.
		text, at, ok := c.remoteText(rest[i:])
		if !ok {
			return
		}
		c.classifyRejoined(text, at, false, dialectBash, c.child(sc), depth+1, ViaShellText)
	}
	c.dispatch(rest[i:], nil, sc, depth, via, in)
}

// run0RunsAShell reports whether run0's options may hold -i (alone or in a
// cluster) or --via-shell (or a prefix getopt_long takes for it), with which
// run0 joins the command's words with spaces and hands the string to the
// user's shell's -c (systemd's EXEC_COMMAND_VIA_SHELL). A word read as
// holding one when it doesn't only adds a reading.
func run0RunsAShell(words []arg) bool {
	for _, a := range words {
		v := a.val
		if !a.literal || v == "--" {
			continue
		}
		if strings.HasPrefix(v, "--") {
			long, _, _ := strings.Cut(v, "=")
			if len(long) > len("--v") && strings.HasPrefix("--via-shell", long) {
				return true
			}
			continue
		}
		if !strings.HasPrefix(v, "-") {
			continue // an option's value
		}
		for _, r := range v[1:] {
			if r == 'i' {
				return true
			}
			if strings.ContainsRune("ugD", r) {
				break // the rest of the word is the option's value
			}
		}
	}
	return false
}

// wrapperSetting reads a wrapper's NAME=value setting as env's: the name goes
// in the command's environment, and a BASH_FUNC_ name defines a function
// that can shadow the command, so it is unresolved.
func (c *classifier) wrapperSetting(v string, sc *scope, depth int, via string) {
	name, val, _ := strings.Cut(v, "=")
	if strings.HasPrefix(name, "BASH_FUNC_") {
		// bash imports BASH_FUNC_name%%=() { ...; } as a function that
		// shadows the command name.
		c.unresolved(ReasonRunTime, c.catalog(), nil, sc, via)
	}
	c.execVar(name, val, wordInfo{literal: true}, sc, depth, via)
	sc.exported[name] = true
}

// setenvValue reads systemd-run's -E and --setenv, and run0's --setenv, at
// rest[i]: the setting they give and how many words the option takes. The
// value is attached (-ENAME=v, --setenv=NAME=v) or the next word, and
// getopt_long takes a long option's unambiguous prefix (--set). A value
// with no = passes the caller's own variable through and sets nothing new.
// systemdRunValueLetters are systemd-run's short options other than -E that
// take a value (--unit, --property, --machine, --host, --capsule).
const systemdRunValueLetters = "upMHC"

func setenvValue(base string, rest []arg, i int) (arg, int, bool) {
	if base != "systemd-run" && base != "run0" {
		return arg{}, 0, false
	}
	v := rest[i].val
	long, attached, hasEq := strings.Cut(v, "=")
	switch {
	case strings.HasPrefix(v, "--") && len(long) >= len("--set") && strings.HasPrefix("--setenv", long):
		if hasEq {
			return arg{val: attached, literal: true}, 1, true
		}
	case base == "systemd-run" && len(v) > 1 && v[0] == '-' && v[1] != '-':
		// -E alone, attached (-ENAME=v) or after flags in a cluster
		// (-qE), up to a letter that takes the rest as its own value.
		e := -1
		for k := 1; k < len(v); k++ {
			if v[k] == 'E' {
				e = k
				break
			}
			if strings.IndexByte(systemdRunValueLetters, v[k]) >= 0 {
				return arg{}, 0, false
			}
		}
		if e < 0 {
			return arg{}, 0, false
		}
		if e+1 < len(v) {
			return arg{val: v[e+1:], literal: true}, 1, true
		}
	default:
		return arg{}, 0, false
	}
	if i+1 >= len(rest) {
		return arg{val: "", literal: true}, 1, true
	}
	return rest[i+1], 2, true
}

// sudoRunsAShell reports whether sudo's options may hold -s or -i (alone, in
// a cluster such as -Es, or as --shell, --login or a prefix of either), with
// which sudo hands the command to a shell's -c as one string. A word read as
// holding one when it doesn't only adds a reading.
func sudoRunsAShell(words []arg) bool {
	for _, a := range words {
		v := a.val
		if !a.literal || v == "--" {
			continue
		}
		if strings.HasPrefix(v, "--") {
			long, _, _ := strings.Cut(v, "=")
			if len(long) > 2 && (strings.HasPrefix("--shell", long) || strings.HasPrefix("--login", long)) {
				return true
			}
			continue
		}
		if !strings.HasPrefix(v, "-") {
			continue // a setting, or an option's value
		}
		for _, r := range v[1:] {
			if r == 's' || r == 'i' {
				return true
			}
			if strings.ContainsRune("ugCDhprtUT", r) {
				break // the rest of the word is the option's value
			}
		}
	}
	return false
}

// sudoShellText is the string sudo -s or -i gives the shell's -c, when the
// words hold something the shell reads apart from the words themselves: a $,
// which sudo leaves for the shell to expand, a newline, which its backslash
// turns into a line continuation, or an empty word, which leaves only its
// space. Every other byte that isn't a
// letter, a digit, _ or - gets a backslash, so with neither the shell reads
// back the same words and the text is empty. A run-time part goes out as an
// unquoted expansion of runTimeVar, as in remoteText.
func (c *classifier) sudoShellText(cmd []arg) (out string, at []int, ok bool) {
	special := false
	for _, a := range cmd {
		// An empty word adds nothing to the string but its space, so the
		// shell's first word can be a later one.
		if a.literal && a.val == "" || strings.ContainsAny(strings.ReplaceAll(a.val, NonLiteral, ""), "$\n") {
			special = true
			break
		}
	}
	if !special {
		return "", nil, true
	}
	expansion := "${" + runTimeVar + "}"
	dollar := strings.IndexByte(expansion, '$')
	n := 0
	for _, a := range cmd {
		n += 1 + 2*len(a.val) + strings.Count(a.val, NonLiteral)*len(expansion)
	}
	if !c.grow(0, n) {
		return "", nil, false
	}
	var b strings.Builder
	b.Grow(n)
	for i, a := range cmd {
		if i > 0 {
			b.WriteByte(' ')
		}
		for k, piece := range strings.Split(a.val, NonLiteral) {
			if k > 0 {
				at = append(at, b.Len()+dollar)
				b.WriteString(expansion)
			}
			for j := 0; j < len(piece); j++ {
				ch := piece[j]
				if !(ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || ch == '_' || ch == '-' || ch == '$') {
					b.WriteByte('\\')
				}
				b.WriteByte(ch)
			}
		}
	}
	return b.String(), at, true
}

// givesArgv0 reports whether exec's or env's words before the command may
// hold the option that names the program: exec -a, env -a and env --argv0,
// alone, in a cluster (-ca) or shortened (--arg=). Any one-dash word with
// an a counts, which can only read more lines as git.
func givesArgv0(base string, words []arg) bool {
	if base != "exec" && base != "env" {
		return false
	}
	for _, a := range words {
		long, _, _ := strings.Cut(a.val, "=")
		switch {
		case strings.HasPrefix(long, "--"):
			if len(long) > 2 && strings.HasPrefix("--argv0", long) {
				return true
			}
		case strings.HasPrefix(a.val, "-") && strings.Contains(a.val, "a"):
			return true
		}
	}
	return false
}

// clusterWords returns how many words a short-option word takes: 2 when its
// last letter is an option that takes a value (xargs -tn 1), else 1 (the
// value attached, as in -n1, or no value at all).
func clusterWords(v string, valueOpts map[string]bool) int {
	if len(v) < 2 || v[0] != '-' || v[1] == '-' {
		return 1
	}
	for k := 1; k < len(v); k++ {
		if valueOpts["-"+string(v[k])] {
			if k == len(v)-1 {
				return 2
			}
			return 1
		}
	}
	return 1
}

// xargsReplace is the replace string an xargs option set: -I (and GNU's -i
// and --replace) puts the input into every word holding it; BSD's -J puts it
// in place of a word equal to it.
type xargsReplace struct {
	s       string
	literal bool
	whole   bool
	set     bool
}

// xargsShortValue are the short options that take a value, attached or in
// the next word. GNU's -i, -l and -e take one only attached, so the next
// word stays the command. -J, -R and -S are BSD's.
var xargsShortValue = opts("-I", "-J", "-R", "-S", "-n", "-P", "-d", "-L", "-s", "-E", "-a")

// xargsLong are GNU xargs' long options, each with whether it takes a value
// in the next word (required) or only attached with = (optional or none).
var xargsLong = map[string]bool{
	"--arg-file": true, "--delimiter": true, "--max-args": true, "--max-chars": true,
	"--max-procs": true, "--process-slot-var": true,
	"--eof": false, "--replace": false, "--max-lines": false, "--null": false,
	"--open-tty": false, "--interactive": false, "--no-run-if-empty": false,
	"--show-limits": false, "--verbose": false, "--exit": false, "--help": false, "--version": false,
}

// xargsLongName resolves a long option the way getopt does: an exact name or
// a unique prefix of one. It returns "" for an unknown or ambiguous name.
func xargsLongName(v string) string {
	if _, ok := xargsLong[v]; ok {
		return v
	}
	found := ""
	for name := range xargsLong {
		if strings.HasPrefix(name, v) {
			if found != "" {
				return ""
			}
			found = name
		}
	}
	return found
}

// xargsOptions reads xargs' options and returns the index of its command,
// the replace string they set, and false when an option can't be read (an
// unknown or ambiguous long option, which may or may not take the next word).
func xargsOptions(rest []arg) (int, xargsReplace, bool) {
	var rep xargsReplace
	i := 0
	for i < len(rest) {
		a := rest[i]
		if !a.literal {
			break
		}
		v := a.val
		if v == "--" {
			return i + 1, rep, true
		}
		if !strings.HasPrefix(v, "-") || v == "-" {
			break
		}
		if strings.HasPrefix(v, "--") {
			name, val, hasVal := strings.Cut(v, "=")
			name = xargsLongName(name)
			if name == "" {
				return i, rep, false
			}
			if name == "--replace" {
				rep = xargsReplace{s: "{}", literal: true, set: true}
				if hasVal {
					rep.s = val
				}
			}
			if xargsLong[name] && !hasVal {
				i += 2
			} else {
				i++
			}
			continue
		}
		// A short cluster: flags, then at most one option with a value,
		// which takes the rest of the word or, when nothing is left, the
		// next word.
		step := 1
	cluster:
		for k := 1; k < len(v); k++ {
			opt := "-" + string(v[k])
			attached := v[k+1:]
			switch {
			case opt == "-i" || opt == "-l" || opt == "-e":
				if opt == "-i" {
					rep = xargsReplace{s: "{}", literal: true, set: true}
					if attached != "" {
						rep.s = attached
					}
				}
			case xargsShortValue[opt]:
				val, lit := attached, true
				if attached == "" {
					step = 2
					if i+1 < len(rest) {
						val, lit = rest[i+1].val, rest[i+1].literal
					}
				}
				if opt == "-I" || opt == "-J" {
					rep = xargsReplace{s: val, literal: lit, whole: opt == "-J", set: true}
				}
			default:
				continue
			}
			break cluster
		}
		i += step
	}
	return i, rep, true
}

// producer handles xargs, find -exec, fd -x and parallel, whose command gets
// words at run time.
func (c *classifier) producer(base string, rest []arg, argvW []string, sc *scope, depth int, via string, in *stdin) {
	switch base {
	case "xargs":
		i, rep, ok := xargsOptions(rest)
		if !ok {
			c.unresolved(ReasonParseOption, c.catalog(), argvW, sc, via)
			return
		}
		if i >= len(rest) {
			return
		}
		cmd := append([]arg(nil), rest[i:]...)
		probe := append([]arg(nil), cmd...)
		found := in != nil && len(in.findPaths) > 0
		if !rep.set {
			word := runtimeArg
			if !found {
				word = c.runtimeWord()
			}
			cmd, probe = append(cmd, word), append(probe, matchArg)
		} else {
			// With a replace string the input goes into the words that
			// hold it, and nothing is added at the end.
			if !rep.literal {
				c.unresolved(ReasonNonLiteralWord, c.catalog(), argvW, sc, via)
				return
			}
			for k := range cmd {
				if (rep.whole && cmd[k].val == rep.s) || (!rep.whole && strings.Contains(cmd[k].val, rep.s)) {
					cmd[k], probe[k] = c.runtimeIn(cmd[k], found, rep.s), matchArg
				}
			}
		}
		if !c.handOn(cmd) {
			return
		}
		c.dispatch(cmd, nil, sc, depth, via, &stdin{literal: false})
		// The names a find on the left of the pipe prints are under the
		// paths it searches, so a command that writes the names it reads
		// writes those paths.
		if in != nil && len(in.findPaths) > 0 && c.matchWritten(probe, sc, depth, via) {
			c.addLiteralWrites(in.findPaths, sc, via)
		}
	case "find", "gfind":
		// -delete, and an -exec, -execdir, -ok or -okdir whose command
		// writes the file it's given, act on what find matches, which is
		// anywhere under the paths it searches: those paths are write
		// targets. A match's own name is only known at run time.
		//
		// A word of the expression known only at run time may be -delete
		// (find .niwa $X): the literal paths count as written then. So
		// does one among the paths after a literal one, where find reads
		// a word starting with - as the expression's start. With a write,
		// a search path known only at run time isn't a target, as rm "$f"'s
		// operand isn't, and -files0-from, which reads the paths from a
		// file, is unresolved.
		writes := false
		paths := findPaths(rest)
		expr := len(rest)
		for k, a := range rest {
			if !a.literal {
				continue
			}
			leading := findFlagGroup(a.val) || findFlagF(a.val) >= 0 && !findFPrimaries[a.val] || strings.HasPrefix(a.val, "-O") || a.val == "-D" || a.val == "--"
			if strings.HasPrefix(a.val, "-") && !leading || a.val == "(" || a.val == "!" || a.val == "," {
				expr = k
				break
			}
		}
		// unread is the first word that may be -delete, or -1: what makes
		// the find count as a write where nothing else does.
		unread := -1
		// lit is the place after the first literal path.
		files0, lit := false, -1
		// deletes is whether a -delete or the rm of an -exec takes what it
		// finds, and narrowed whether a test may leave some of that out.
		deletes, narrowed := false, false
		for _, p := range paths {
			if p.literal {
				if lit < 0 {
					lit = slices.Index(rest, p) + 1
				}
			} else if lit >= 0 {
				unread = lit + max(slices.Index(rest[lit:], p), 0)
				break
			}
		}
		// execEnd is where the last -exec's command ends on its long
		// reading: a run-time word before it belongs to the command.
		execEnd := -1
		for i := expr; i < len(rest); i++ {
			v, lit := rest[i].val, rest[i].literal
			switch {
			case !lit:
				if i > execEnd && unread < 0 {
					unread = i
				}
			case findValues(v) > 0:
				if v == "-files0-from" {
					files0 = true
				}
				narrowed = narrowed || v != "-mindepth" && v != "-maxdepth"
				i += findValues(v)
				if v == "-fprint" || v == "-fprint0" || v == "-fprintf" || v == "-fls" {
					// These write the file they name, -fprintf with content
					// of the caller's choosing.
					if f := i - findValues(v) + 1; f < len(rest) && rest[f].literal {
						c.addContentWrite(rest[f].val, sc, via)
					}
				}
			case v == "-delete":
				writes, deletes = true, true
			case v == "-exec" || v == "-execdir" || v == "-ok" || v == "-okdir":
				j := i + 1
				var cmd, probe []arg
				var holders []int // the words of cmd that held {}
				// short is the first word that might end the command once
				// the line runs: a run-time word (it may be ;), or a + after
				// one (it may be {}). The long reading is classified, and
				// the scan for find's own primaries restarts there too.
				short := -1
				for ; j < len(rest); j++ {
					// find ends the command at a ; or at a + right after
					// {}; a + anywhere else is one of its words.
					if rest[j].literal && (rest[j].val == ";" || rest[j].val == "+" && j > i+1 && rest[j-1].literal && rest[j-1].val == "{}") {
						break
					}
					if short < 0 && (!rest[j].literal || rest[j].val == "+" && j > i+1 && !rest[j-1].literal) {
						short = j
					}
					if !strings.Contains(rest[j].val, "{}") {
						cmd, probe = append(cmd, rest[j]), append(probe, rest[j])
						continue
					}
					holders = append(holders, len(cmd))
					cmd = append(cmd, c.runtimeIn(rest[j], true, "{}"))
					if rest[j].literal && j > i+1 {
						probe = append(probe, arg{val: strings.ReplaceAll(rest[j].val, "{}", findMatch), literal: true})
					} else {
						probe = append(probe, runtimeArg)
					}
				}
				// A word holding {} is one word under ;, and the {} before
				// + is the matched files, one or more, ending the command:
				// either way the words before it keep their places
				// (bindPositional).
				if j < len(rest) {
					for _, k := range holders {
						cmd[k].oneField = rest[j].val == ";"
						cmd[k].last = rest[j].val == "+" && k == len(cmd)-1
					}
				}
				if len(cmd) > 0 && c.handOn(cmd) {
					// The command inherits find's standard input, run once
					// for each match: the first may read all of it, a later
					// one what is left, and -ok reads its answer from it
					// first. So it reads any part of it (restOf).
					c.dispatch(cmd, nil, sc, depth, via, restOf(in))
					if c.matchWritten(probe, sc, depth, via) {
						writes = true
					}
					deletes = deletes || cmd[0].literal && foldName(path.Base(cmd[0].val)) == "rm" && takesFolders(probe[1:])
				}
				i, execEnd = j, j
				if short >= 0 {
					i = short
				}
			case !findTakesAll[v]:
				narrowed = true
			}
		}
		if !writes && unread < 0 {
			return
		}
		// A search path known only at run time is left out, as rm "$f"
		// leaves its operand.
		n, fate := len(c.writes), c.fate
		c.fate = Fate{Deleted: deletes && !narrowed}
		c.addLiteralWrites(paths, sc, via)
		c.fate = fate
		if !writes {
			// Quoting makes a glob the literal it looks like. A word with a
			// run-time part may be -delete quoted too.
			w := rest[unread]
			quote := w.glob && !strings.Contains(w.val, NonLiteral)
			for i := n; i < len(c.writes); i++ {
				c.writes[i].FindWord = unread + 1
				c.writes[i].FindQuote, c.writes[i].FindChar = quote, w.globBy
			}
		}
		if files0 {
			c.unresolved(ReasonFindPathsFromFile, c.catalog(), argvW, sc, via)
		}
	case "fd", "fdfind":
		for i := 0; i < len(rest); i++ {
			v := rest[i].val
			if v == "-x" || v == "-X" || v == "--exec" || v == "--exec-batch" {
				var cmd []arg
				last := c.runtimeWord()
				for _, a := range rest[i+1:] {
					if a.val == ";" {
						break
					}
					if fdPlaceholder(a.val) {
						// fd fills a placeholder in anywhere in a word,
						// as find does {}.
						cmd = append(cmd, c.runtimeIn(a, false, fdPlaceholders...))
						last = runtimeArg
					} else {
						cmd = append(cmd, a)
					}
				}
				if len(cmd) > 0 && c.handOn(cmd) {
					c.dispatch(append(cmd, last), nil, sc, depth, via, nil)
				}
				return
			}
		}
	case "parallel":
		p := parallelOptions(rest)
		// parallel reads options from $PARALLEL too, before its own, and
		// from config files under $PARALLEL_HOME, the XDG directories and
		// $HOME, runs the command through $PARALLEL_CSH's shell, and reads
		// more PARALLEL_ variables; a value the line sets can't be read
		// with the rest. A {= =} string is perl code parallel runs.
		if parallelEnvSet(sc) {
			p.note(ReasonParallelOption)
			p.elsewhere = true
		}
		if p.elsewhere && !sc.elsewhere {
			sc.elsewhere = true
			defer func() { sc.elsewhere = false }()
		}
		if why := parallelPerl(rest); why != "" {
			p.note(why)
		}
		// An unresolved line's command is read all the same, so a gated
		// operation in it gets its own verdict and not only the weaker one
		// an unresolved line can get.
		if p.why != "" {
			c.unresolved(p.why, c.catalog(), argvW, sc, via)
		}
		// The job log, the results and the temporary directory are files
		// parallel writes.
		c.addLiteralWrites(p.writes, sc, via)
		if !p.found {
			return
		}
		// Its configuration files can also make any word of the command a
		// replace string, so every command it runs is marked Rewritable.
		prev := c.rewritable
		c.rewritable = true
		defer func() { c.rewritable = prev }()
		if in != nil && len(in.findPaths) > 0 {
			// The names a find on the left prints, as xargs reads them,
			// with -q or without.
			c.addInputs(c.parallelWritesInput(rest[p.cmd:], &p, in, sc, depth, via), func() {
				c.addLiteralWrites(in.findPaths, sc, via)
			})
		}
		c.parallelGlobWrites(rest[p.cmd:], &p, sc, depth, via)
		if p.quoted {
			c.parallelWords(rest[p.cmd:], &p, argvW, sc, depth, via)
			return
		}
		// Without -q parallel joins the command's words with spaces and
		// runs the result in a shell.
		c.parallelShellText(rest[p.cmd:], &p, argvW, sc, depth, via)
	}
}

// parallelEnv are the variables parallel reads its options ($PARALLEL), its
// config directories ($PARALLEL_HOME, $XDG_CONFIG_HOME, $XDG_CONFIG_DIRS,
// $HOME) or its shell ($PARALLEL_CSH, $PARALLEL_SHELL, $SHELL) from.
var parallelEnv = []string{"PARALLEL", "PARALLEL_HOME", "PARALLEL_CSH", "PARALLEL_SHELL", "SHELL", "XDG_CONFIG_HOME", "XDG_CONFIG_DIRS", "HOME"}

// parallelEnvSet reports whether the line sets one of parallelEnv for
// parallel, or writes any PARALLEL or PARALLEL_ variable at all
// ($PARALLEL_SSH, $PARALLEL_ENV, $PARALLEL_TMUX and the rest), exported or
// not.
func parallelEnvSet(sc *scope) bool {
	if sc.parallelSet {
		return true
	}
	for _, v := range parallelEnv {
		if sc.exported[v] {
			return true
		}
	}
	for v := range sc.exported {
		if parallelVar(v) {
			return true
		}
	}
	return false
}

// parallelPerl returns why the words before parallel's first input
// separator may run perl: ReasonParallelCode when one holds a {= =} string,
// which parallel runs as perl, ReasonParallelWord when none does but niwa
// can't read one, which may expand to such a string, or "".
func parallelPerl(rest []arg) string {
	why := ""
	for _, a := range rest {
		if a.literal && parallelSeparator(a.val) {
			break
		}
		if strings.Contains(a.val, "{=") {
			return ReasonParallelCode
		}
		if !a.literal {
			why = ReasonParallelWord
		}
	}
	return why
}

// parallelSeparator reports whether w starts parallel's inputs.
func parallelSeparator(w string) bool {
	return w == ":::" || w == "::::" || w == ":::+" || w == "::::+"
}

// parallelArg is how a GNU parallel option takes its value.
type parallelArg int

const (
	// parallelFlag takes no value.
	parallelFlag parallelArg = iota
	// parallelValue takes one, attached (-j4, --jobs=4) or as the next word.
	parallelValue
	// parallelOptional takes one only when attached; with none attached,
	// parallel takes the next word as the value unless it starts with -.
	parallelOptional
)

// parallelReplace are the options whose value is a replace string, and
// what each one's default is when it takes an optional value and has none.
var parallelReplace = map[string]string{
	"-I": "", "-i": "{}", "--replace": "{}",
	"-U": "", "--extensionreplace": "", "--er": "",
	"--basenamereplace": "", "--bnr": "",
	"--basenameextensionreplace": "", "--bner": "",
	"--dirnamereplace": "", "--dnr": "",
	"--seqreplace": "", "--slotreplace": "",
	"--rpl": "",
}

// parallelElsewhere are the options that read more options from a profile
// file, which the line doesn't show.
var parallelElsewhere = map[string]bool{"-J": true, "--profile": true}

// The tables below are GNU parallel's own option specification (the
// options_completion_hash of its 20240222 release), every alias included:
// a "=s", "=i" or "=f" spec takes a value, a ":s" or ":f" spec takes an
// optional one, and a spec with neither is a flag. parallel reads them
// with Getopt::Long's bundling, so a single letter is a short option and
// every longer name needs --.

// parallelSpecs is that specification, one Getopt::Long spec per entry, in
// the source's order, with the completion text stripped.
var parallelSpecs = []string{
	"debug|D=s", "xargs", "m", "X", "v",
	"sql=s", "sql-master|sqlmaster=s", "sql-worker|sqlworker=s", "sql-and-worker|sqlandworker=s",
	"joblog|jl=s", "results|result|res=s", "resume", "resume-failed|resumefailed",
	"retry-failed|retryfailed", "silent", "keep-order|keeporder|k",
	"no-keep-order|nokeeporder|nok|no-k", "group", "g", "ungroup|u",
	"latest-line|latestline|ll", "line-buffer|line-buffered|linebuffer|linebuffered|lb",
	"tmux", "tmux-pane|tmuxpane", "null|0", "quote|q", "parens=s", "rpl=s", "plus",
	"I=s", "extensionreplace|er=s", "U=s", "basenamereplace|bnr=s", "dirnamereplace|dnr=s",
	"basenameextensionreplace|bner=s", "seqreplace=s", "slotreplace=s",
	"delay=s", "ssh-delay|sshdelay=f", "load=s", "noswap",
	"max-line-length-allowed|maxlinelengthallowed", "number-of-cpus|numberofcpus",
	"number-of-sockets|numberofsockets", "number-of-cores|numberofcores",
	"number-of-threads|numberofthreads",
	"use-sockets-instead-of-threads|usesocketsinsteadofthreads",
	"use-cores-instead-of-threads|usecoresinsteadofthreads",
	"use-cpus-instead-of-cores|usecpusinsteadofcores",
	"shell-quote|shellquote|shell_quote", "nice=i", "tag", "tag-string|tagstring=s",
	"ctag", "ctag-string|ctagstring=s", "color|colour",
	"color-failed|colour-failed|colorfailed|colourfailed|color-fail|colour-fail|colorfail|colourfail|cf",
	"onall", "nonall", "filter-hosts|filterhosts|filter-host", "sshlogin|S=s",
	"sshloginfile|slf=s", "controlmaster|M", "ssh=s",
	"transfer-file|transferfile|transfer-files|transferfiles|tf=s", "return=s", "trc=s",
	"transfer", "cleanup", "basefile|bf=s", "template|tmpl=s", "B=s", "ctrl-c|ctrlc",
	"no-ctrl-c|no-ctrlc|noctrlc", "work-dir|workdir|wd=s", "W=s", "rsync-opts|rsyncopts=s",
	"tmpdir|tempdir=s",
	"use-compress-program|compress-program|usecompressprogram|compressprogram=s",
	"use-decompress-program|decompress-program|usedecompressprogram|decompressprogram=s",
	"compress", "open-tty|o", "tty", "T", "H=i", "dry-run|dryrun|dr", "progress", "eta",
	"bar", "total-jobs|totaljobs|total=s", "shuf", "arg-sep|argsep=s",
	"arg-file-sep|argfilesep=s", "trim=s", "env=s", "recordenv|record-env", "session",
	"plain", "profile|J=s", "tollef", "gnu", "link|xapply",
	"linkinputsource|xapplyinputsource=i", "will-cite|willcite|nn|nonotice|no-notice",
	// Commented out in the source's table, but still read by its own
	// getopt call.
	"bibtex|citation",
	"halt-on-error|haltonerror|halt=s", "limit=s", "memfree=s", "memsuspend=s",
	"retries=s", "timeout=s", "term-seq|termseq=s", "max-procs|maxprocs|P|jobs|j=s",
	"delimiter|d=s", "max-chars|maxchars|s=s", "arg-file|argfile|a=s",
	"no-run-if-empty|norunifempty|r", "replace|i:s", "E=s", "eof|e:s",
	"process-slot-var|processslotvar=s", "max-args|maxargs|n=s",
	"max-replace-args|maxreplaceargs|N=s", "col-sep|colsep|C=s", "csv", "help|h", "L=s",
	"max-lines|maxlines|l:f", "interactive|p", "verbose|t", "version|V",
	"min-version|minversion=i", "show-limits|showlimits", "exit|x", "semaphore",
	"semaphore-timeout|semaphoretimeout|st=s", "semaphore-name|semaphorename|id=s",
	"fg", "bg", "wait", "shebang|hashbang", "_pipe-means-argfiles", "Y",
	"skip-first-line|skipfirstline", "_bug", "_unsafe", "pipe|spreadstdin",
	"round-robin|roundrobin|round", "recstart=s", "recend=s", "regexp|regex",
	"remove-rec-sep|removerecsep|rrs", "output-as-files|outputasfiles|files",
	"output-as-files0|outputasfiles0|files0", "block-size|blocksize|block=s",
	"block-timeout|blocktimeout|bt=s", "header=s", "cat", "fifo", "pipe-part|pipepart",
	"tee", "shard=s", "bin=s", "group-by|groupby=s", "hgrp|hostgrp|hostgroup|hostgroups",
	"embed", "filter=s", "combineexec|combine-exec|combineexecutable|combine-executable=s",
	"_parset=s", "shell-completion|shellcompletion=s", "_test=s",
}

// parallelShort are GNU parallel's single-letter options and parallelLong
// its longer names, with their leading - or --. A letter or name not in
// them, an abbreviation among them, makes the line unresolved: parallel
// might read the next word as its value, so the program can't be found.
var parallelShort, parallelLong = parallelTables(parallelSpecs)

// parallelTables splits Getopt::Long specs into the short and long tables.
func parallelTables(specs []string) (map[byte]parallelArg, map[string]parallelArg) {
	short, long := map[byte]parallelArg{}, map[string]parallelArg{}
	for _, spec := range specs {
		names, kind := spec, parallelFlag
		if i := strings.IndexAny(spec, "=:"); i >= 0 {
			names = spec[:i]
			kind = parallelValue
			if spec[i] == ':' {
				kind = parallelOptional
			}
		}
		for _, n := range strings.Split(names, "|") {
			if len(n) == 1 {
				short[n[0]] = kind
			} else {
				long["--"+n] = kind
			}
		}
	}
	return short, long
}

// parallelFloatOptional are the options whose optional value is a number:
// parallel takes the next word as the value only when it reads as one, so a
// lone - after them isn't theirs.
var parallelFloatOptional = map[string]bool{"-l": true, "--max-lines": true, "--maxlines": true}

// parallelCode are the options whose value parallel runs: --filter,
// --limit, --ssh, --sshloginfile, the compress programs, and --shebang,
// which re-runs parallel on a script.
var parallelCode = map[string]bool{
	"--filter": true, "--limit": true, "--ssh": true,
	"--sshloginfile": true, "--slf": true,
	"--use-compress-program": true, "--compress-program": true,
	"--usecompressprogram": true, "--compressprogram": true,
	"--use-decompress-program": true, "--decompress-program": true,
	"--usedecompressprogram": true, "--decompressprogram": true,
	"--shebang": true, "--hashbang": true,
}

// parallelRpl are the options that define replace strings: --rpl's own,
// with perl to fill them, and --parens, which changes the {= =} brackets.
var parallelRpl = map[string]bool{"--rpl": true, "--parens": true}

// parallelSepOption are the options that change the words starting
// parallel's inputs (::: and ::::), so the command's end can't be found.
var parallelSepOption = map[string]bool{
	"--arg-sep": true, "--argsep": true, "--arg-file-sep": true, "--argfilesep": true,
}

// parallelWrites are the options whose value names a file or directory
// parallel writes: the job log, the results and the temporary directory.
var parallelWrites = map[string]bool{
	"--joblog": true, "--jl": true,
	"--results": true, "--result": true, "--res": true,
	"--tmpdir": true, "--tempdir": true,
}

// parallelDirEntry stands for the files parallel makes inside a --results
// or --tmpdir directory.
const parallelDirEntry = "parallel-entry"

// parallelIntoDir reports whether opt's value names a directory parallel
// writes files into: --tmpdir's always, and --results' unless it ends in
// .csv, .tsv or .json, which parallel writes as one file.
func parallelIntoDir(opt, val string) bool {
	switch opt {
	case "--tmpdir", "--tempdir":
		return true
	case "--results", "--result", "--res":
		ext := strings.ToLower(path.Ext(val))
		return ext != ".csv" && ext != ".tsv" && ext != ".json"
	}
	return false
}

// parallelNumber are the short options whose value is a number, and
// whether it may have a fraction.
var parallelNumber = map[byte]bool{'H': false, 'l': true}

var (
	parallelInt   = regexp.MustCompile(`^[-+]?[0-9]+$`)
	parallelFloat = regexp.MustCompile(`^[-+]?([0-9]+\.?[0-9]*|\.[0-9]+)([eE][-+]?[0-9]+)?$`)
)

// parallelOptions reads GNU parallel's leading options in rest, as the
// xargs reader does, and returns the index of the command's first word and
// the replace strings the options set. A value is attached or the next
// word, as the option takes it; a short group (-kj4, -kI x) ends at its
// first letter that takes a value. A replace string is -I's or -i's value,
// --replace's, the other replacement options' (--er, --bnr and the rest)
// and the tag that starts --rpl's value. The command isn't found, and the
// line is unresolved, for an option it doesn't know, an abbreviated long
// name, a value it can't read as a literal, and an optional value left off
// when the next word doesn't start with -, since parallel may take that
// word as the value and the program can't be told. A required value is the
// next word whatever it starts with (-D -j), and a lone - is a string
// option's optional value (-i -). Nor is it found after a word starting
// with +, which parallel reads as a long option, or a number option whose
// attached value isn't wholly a number, since parallel reads the rest as
// more options. The line is unresolved with the command still found for a
// profile (-J, --profile); an option whose value parallel runs as code
// (parallelCode) or that re-runs it (--shebang); an -S or --sshlogin value
// holding a space, which names an ssh command; --rpl and --parens; the
// separator options; and a { in a path parallel writes.
func parallelOptions(rest []arg) parallelLine {
	p := parallelLine{moved: map[string]bool{}}
	// lost is p for a line whose command can't be found.
	lost := func() parallelLine {
		p.note(ReasonParallelOption)
		return p
	}
	addRep := func(opt, val string) {
		if parallelWrites[opt] {
			// --joblog +f appends to f, and - is standard output.
			if opt != "--results" && opt != "--result" && opt != "--res" {
				val = strings.TrimPrefix(val, "+")
			}
			switch {
			case strings.Contains(val, "{"):
				// A replace string in the path is filled per job.
				p.note(ReasonParallelPath)
			case val != "" && val != "-":
				if parallelIntoDir(opt, val) {
					// parallel writes into the directory, not over it, so
					// the write is a file below it: a directory that only
					// holds a protected one isn't written.
					val = path.Join(val, parallelDirEntry)
				}
				p.writes = append(p.writes, arg{val: val, literal: true})
			}
			return
		}
		if opt == "--header" {
			p.headerVal = val
			return
		}
		if opt == "--trim" {
			// It may trim the columns' names; n, the default, doesn't.
			p.trim = val
			p.foreign = p.foreign || val != "n"
			return
		}
		if cut := parallelCut(opt, val); cut != nil {
			p.cuts = append(p.cuts, cut)
			return
		}
		if _, ok := parallelReplace[opt]; !ok {
			return
		}
		if opt == "--rpl" {
			val, _, _ = strings.Cut(strings.TrimSpace(val), " ")
		}
		if val != "" {
			form := parallelForm[opt]
			p.reps = append(p.reps, parallelRep{text: val, form: form})
			if form != "?" {
				// The option's string takes the place of parallel's own.
				p.moved[form] = true
			}
		}
	}
	// take reads the value of opt, which has nothing attached, from the
	// word after rest[i]; it returns how many words the option used.
	take := func(i int, opt string, kind parallelArg) (int, bool) {
		switch kind {
		case parallelValue:
			if i+1 >= len(rest) || !rest[i+1].literal {
				return 0, false
			}
			addRep(opt, rest[i+1].val)
			return 2, true
		case parallelOptional:
			if i+1 < len(rest) && rest[i+1].literal && rest[i+1].val == "-" {
				// A lone - is a string option's value (-i -); whether a
				// number option takes it isn't read.
				if parallelFloatOptional[opt] {
					return 0, false
				}
				addRep(opt, "-")
				return 2, true
			}
			if i+1 < len(rest) && !(rest[i+1].literal && strings.HasPrefix(rest[i+1].val, "-")) {
				return 0, false
			}
			addRep(opt, parallelReplace[opt])
		}
		return 1, true
	}
	// sshCommand reports whether opt's value val names an ssh command.
	sshCommand := func(opt, val string) bool {
		return (opt == "-S" || opt == "--sshlogin") && strings.ContainsAny(val, " \t\n")
	}
	i := 0
	for i < len(rest) {
		v := rest[i].val
		if rest[i].literal && strings.HasPrefix(v, "+") {
			return lost()
		}
		if !rest[i].literal || !strings.HasPrefix(v, "-") || v == "-" {
			break
		}
		if v == "--" {
			i++
			break
		}
		if strings.HasPrefix(v, "--") {
			name, val, eq := strings.Cut(v, "=")
			kind, ok := parallelLong[name]
			switch {
			case !ok || (eq && kind == parallelFlag):
				return lost()
			case parallelElsewhere[name]:
				p.note(ReasonParallelOption)
			case parallelCode[name]:
				p.note(ReasonParallelCode)
			case parallelRpl[name]:
				p.note(ReasonParallelReplace)
			case parallelSepOption[name]:
				p.note(ReasonParallelArgSep)
			}
			p.option(name)
			if eq {
				if sshCommand(name, val) {
					p.note(ReasonParallelCode)
				}
				addRep(name, val)
				i++
				continue
			}
			if kind == parallelValue && i+1 < len(rest) && sshCommand(name, rest[i+1].val) {
				p.note(ReasonParallelCode)
			}
			n, ok := take(i, name, kind)
			if !ok {
				return lost()
			}
			i += n
			continue
		}
		step := 1
		for k := 1; k < len(v); k++ {
			opt := "-" + string(v[k])
			kind, ok := parallelShort[v[k]]
			if !ok {
				return lost()
			}
			if parallelElsewhere[opt] {
				p.note(ReasonParallelOption)
			}
			p.option(opt)
			if kind == parallelFlag {
				continue
			}
			attached := v[k+1:]
			if frac, num := parallelNumber[v[k]]; num && attached != "" {
				// parallel takes the number off the front and reads
				// the rest of the word as more options.
				if frac && !parallelFloat.MatchString(attached) || !frac && !parallelInt.MatchString(attached) {
					return lost()
				}
			}
			if attached != "" {
				if sshCommand(opt, attached) {
					p.note(ReasonParallelCode)
				}
				addRep(opt, attached)
			} else {
				if kind == parallelValue && i+1 < len(rest) && sshCommand(opt, rest[i+1].val) {
					p.note(ReasonParallelCode)
				}
				if step, ok = take(i, opt, kind); !ok {
					return lost()
				}
			}
			break
		}
		i += step
	}
	p.cmd, p.found = i, true
	return p
}

// findPaths returns the paths find searches: the words after its leading
// options (-H, -L, -P, BSD's -E, -X, -s, -x and -d, GNU's -D <debug> and
// -O<level>, and BSD's -f, which names one attached or as the next word and
// may end a group such as -xf; any group of the flag letters counts) up to
// the first word of
// its expression, a word starting with - or (, ! or ,. With none, find
// searches the current directory.
func findPaths(rest []arg) []arg {
	var paths []arg
	i := 0
leading:
	for ; i < len(rest); i++ {
		a := rest[i]
		if !a.literal {
			break
		}
		switch v := a.val; {
		case findFlagGroup(v) || strings.HasPrefix(v, "-O"):
		case v == "-D" && i+1 < len(rest):
			i++
		case findFlagF(v) >= 0:
			// BSD's f, alone or ending a flag group, names a path:
			// attached (-f<path>, -xf<path>) or the next word.
			if p := v[findFlagF(v)+1:]; p != "" {
				paths = append(paths, arg{val: p, literal: true})
				if findFPrimaries[v] {
					// The same word is a GNU primary (-follow, -fls x),
					// and GNU find then searches the current directory.
					paths = append(paths, arg{val: ".", literal: true})
				}
			} else if i+1 < len(rest) {
				i++
				paths = append(paths, rest[i])
			}
		case v == "--":
			i++
			break leading
		default:
			break leading
		}
	}
	for ; i < len(rest); i++ {
		a := rest[i]
		if a.literal && (strings.HasPrefix(a.val, "-") || a.val == "(" || a.val == "!" || a.val == ",") {
			break
		}
		paths = append(paths, a)
	}
	if len(paths) == 0 {
		paths = []arg{{val: ".", literal: true}}
	}
	return paths
}

// findFlagGroup reports a word of find's leading flags, alone or grouped
// in one word: -L, -HL, -sx.
func findFlagGroup(v string) bool {
	if len(v) < 2 || v[0] != '-' {
		return false
	}
	for i := 1; i < len(v); i++ {
		if strings.IndexByte("HLPEXsxd", v[i]) < 0 {
			return false
		}
	}
	return true
}

// findFPrimaries are GNU find primaries that BSD find reads as -f with an
// attached path when one comes first; GNU find reads them as its expression
// and searches the current directory.
var findFPrimaries = map[string]bool{
	"-false": true, "-follow": true, "-fstype": true, "-fls": true,
	"-fprint": true, "-fprint0": true, "-fprintf": true, "-files0-from": true,
}

// findValuePrimaries are find's primaries and options that take values,
// with how many words follow: a run-time word there is a value, not a
// primary. -fprintf takes a file and a format.
var findValuePrimaries = map[string]int{
	"-name": 1, "-iname": 1, "-path": 1, "-ipath": 1, "-wholename": 1, "-iwholename": 1,
	"-regex": 1, "-iregex": 1, "-regextype": 1, "-lname": 1, "-ilname": 1,
	"-type": 1, "-xtype": 1, "-user": 1, "-group": 1, "-uid": 1, "-gid": 1,
	"-perm": 1, "-size": 1, "-links": 1, "-inum": 1, "-samefile": 1, "-fstype": 1,
	"-mtime": 1, "-atime": 1, "-ctime": 1, "-mmin": 1, "-amin": 1, "-cmin": 1,
	"-newer": 1, "-anewer": 1, "-cnewer": 1, "-used": 1, "-context": 1,
	"-maxdepth": 1, "-mindepth": 1, "-printf": 1, "-files0-from": 1,
	"-fprint": 1, "-fprint0": 1, "-fls": 1, "-fprintf": 2,
}

// findValues is how many value words follow find's primary v, with GNU's
// -newerXY (-newermt, -newerBa) taking one.
func findValues(v string) int {
	if n := findValuePrimaries[v]; n > 0 {
		return n
	}
	if len(v) == len("-newerXY") && strings.HasPrefix(v, "-newer") {
		return 1
	}
	return 0
}

// findFlagF returns the index of BSD find's f in a leading word made of
// flag letters and then f, with or without a path after it (-f, -xf,
// -f<path>, -sxf<path>), or -1 for any other word.
func findFlagF(v string) int {
	if len(v) < 2 || v[0] != '-' {
		return -1
	}
	for i := 1; i < len(v); i++ {
		switch {
		case v[i] == 'f':
			return i
		case strings.IndexByte("HLPEXsxd", v[i]) < 0:
			return -1
		}
	}
	return -1
}

// findMatch stands for a file find matches, or a name xargs reads from a
// find, in matchWritten's probe. It is literal there, so a writer the
// probe reaches records it as it would any literal target.
const findMatch = "niwa-find-match-1d3f7a"

// matchArg is the probe's word for a matched file.
var matchArg = arg{val: findMatch, literal: true, base: findMatch, baseLit: true}

// matchWritten reports whether cmd writes the matched file it is given:
// cmd, with matchArg where find or xargs puts a run-time name, walked by the
// normal classifier in a probe whose operations are dropped and whose write
// targets are read only for this question. A writer named directly, one
// reached through a wrapper (env, sudo, nice, timeout, command, busybox), a
// shell's -c text reading its positional parameters, rsync and sed -i all
// count the same way.
func (c *classifier) matchWritten(cmd []arg, sc *scope, depth int, via string) bool {
	// The probe classifies the command again, so it counts as handing it
	// on: find -exec find -exec ... reads each tail twice.
	if len(cmd) == 0 || !c.handOn(cmd) {
		return false
	}
	return c.probeWrites(func(sub *classifier) {
		sub.dispatch(cmd, nil, sub.copy(sc), depth, via, nil)
	})
}

// probeWrites walks something in a probe whose operations are dropped, and
// reports whether it writes the matched file: a write target holding
// findMatch. In a probe a positional parameter nothing binds, a variable
// read fills, and an expansion of either or of a variable holding the
// match stand for it (probeParam). Any other target known only at run time
// (> "$OUT") isn't the match.
func (c *classifier) probeWrites(walk func(sub *classifier)) bool {
	if c.tripped {
		return false
	}
	return c.probeMatch(walk).writesMatch()
}

// probeMatch walks something in a probe (probeWrites) and returns what it
// found.
func (c *classifier) probeMatch(walk func(sub *classifier)) *classifier {
	sub := run(c.opts, c, func(sub *classifier) {
		// The probe walks text parsed in the walk's grammar, so it reads
		// it in that grammar: zsh's argv=(...) sets the parameters there.
		sub.zsh = c.zsh
		sub.probing, sub.probeRead = true, map[string]*scope{}
		walk(sub)
	})
	c.absorb(sub)
	return sub
}

// writesMatch reports whether a probe wrote the matched file, or may have
// (inputWrites).
func (c *classifier) writesMatch() bool { return c.matchInputs().any() }

// inputWrites is what a probe says of the inputs its command was given:
// always, that the command writes them, and nameIn, the directories it
// writes a name of theirs in, which the gate has to look at
// (WriteTarget.NameIn and Name).
type inputWrites struct {
	always bool
	nameIn []nameTarget
}

// nameTarget is a directory an input's name is written in, with
// WriteTarget's Name, NameOwn and NameSuffix for it.
type nameTarget struct {
	dir, name string
	own       bool
	suffix    string
}

func (w inputWrites) any() bool { return w.always || len(w.nameIn) > 0 }

// matchInputs returns how a probe wrote the matched file. A name a glob gives
// (WriteTarget.Name) is a file of the directory it is in, and not the match.
func (c *classifier) matchInputs() inputWrites { return matchInputsOf(c.writes) }

// matchInputsOf is matchInputs for the targets ws.
func matchInputsOf(ws []WriteTarget) inputWrites {
	var out inputWrites
	for _, w := range ws {
		switch {
		case w.Name != "" || !strings.Contains(w.Path, findMatch):
		case w.NameIn == "" || strings.Contains(w.NameIn, findMatch):
			return inputWrites{always: true}
		default:
			out.nameIn = append(out.nameIn, nameTarget{dir: w.NameIn, own: w.NameOwn, suffix: w.NameSuffix})
		}
	}
	return out
}

// addInputs records the inputs a probe found written, with add, which
// records each of them: once when they always are, and otherwise once for
// each directory it depends on.
func (c *classifier) addInputs(w inputWrites, add func()) {
	if w.always {
		add()
		return
	}
	for _, t := range dedupe(w.nameIn, func(t nameTarget) string {
		return t.dir + "|" + t.name + "|" + strconv.FormatBool(t.own) + "|" + t.suffix
	}) {
		n, size := len(c.writes), 0
		add()
		for i := n; i < len(c.writes); i++ {
			c.writes[i].NameIn, c.writes[i].Name = t.dir, t.name
			c.writes[i].NameOwn, c.writes[i].NameSuffix = t.own, t.suffix
			size += len(c.writes[i].Path) + len(t.dir) + len(t.name) + len(t.suffix)
		}
		if !c.charge(len(c.writes)-n) || !c.grow(0, size) {
			return
		}
	}
}

// globsMatch reports whether cmd has a glob operand that holds the match, or
// that expands in a directory that does: rm "$2"/* and cd "$2" && rm *. Such
// an operand is no write target until the shell expands it; the gate reads
// it from the command's Patterns.
func globsMatch(cmd Command) bool {
	return cmd.Patterns != nil && (strings.Contains(cmd.Dir, findMatch) || strings.Contains(strings.Join(cmd.Patterns, " "), findMatch))
}

// fillMatch puts word in the match's place in s.
func fillMatch(s, word string) string { return strings.ReplaceAll(s, findMatch, word) }

// fillDir is fillMatch for a directory (fillDirAt).
func fillDir(s, word string) string { return fillDirAt(s, findMatch, word) }

// fillDirAt puts word in mark's place in the directory s, where an absolute
// word starts the path again, as cd "$1" does.
func fillDirAt(s, mark, word string) string {
	if at := strings.Index(s, mark); at >= 0 && path.IsAbs(word) {
		s = s[at:]
	}
	return strings.ReplaceAll(s, mark, word)
}

// fillGlobs records each of a probe's commands that globsMatch holds for,
// once for every literal or glob word, with the word in the match's place.
func (c *classifier) fillGlobs(cmds []Command, words []arg) {
	c.fillGlobsAt(cmds, findMatch, words)
}

// fillGlobsAt is fillGlobs with mark, which holds findMatch, for the match.
func (c *classifier) fillGlobsAt(cmds []Command, mark string, words []arg) {
	seen := map[string]bool{}
	for _, cmd := range cmds {
		if !globsMatch(cmd) || !strings.Contains(cmd.Dir+" "+strings.Join(cmd.Patterns, " "), mark) || seen[commandKey(cmd)] {
			continue
		}
		seen[commandKey(cmd)] = true
		for _, a := range words {
			if a.val == "" || !a.literal && !a.glob {
				continue
			}
			t := cmd
			t.Dir, t.First, t.Assigns, t.Emits = fillDirAt(cmd.Dir, mark, a.val), false, nil, ""
			t.Argv, t.Patterns = make([]string, len(cmd.Argv)), make([]string, len(cmd.Patterns))
			size := len(t.Dir)
			for i, w := range cmd.Argv {
				t.Argv[i] = strings.ReplaceAll(w, mark, a.val)
				size += len(t.Argv[i])
			}
			for i, p := range cmd.Patterns {
				t.Patterns[i] = strings.ReplaceAll(p, mark, a.val)
				size += len(t.Patterns[i])
			}
			if !c.step() || !c.grow(0, size) {
				return
			}
			c.cmds = append(c.cmds, t)
		}
	}
}

// unplacedWrites records what a shell's -c text may write through the
// positional parameters the walker can't place (scope.posFrom), each of
// which may be any of words. The text is probed with them standing for the
// match, and a target holding the match is recorded once for every literal
// or glob word after $0, with the word in the match's place: rm ".niwa/$2"
// with notes.txt x.json after the text writes .niwa/notes.txt and
// .niwa/x.json. A command with a glob that holds the match is recorded for
// each word too (fillGlobs). Text that only reads them records nothing.
func (c *classifier) unplacedWrites(text string, d dialect, words, may []arg, sc *scope, depth int) {
	c.unplacedProbe(words, may, func(sub *classifier) {
		cs := sub.child(sc)
		bindPositional(cs, words)
		sub.classifyExact(text, d, cs, depth+1, ViaShellText)
	})
}

// unplacedCall is unplacedWrites for a call to a function the line defines,
// with words its $0 and the call's words: f() { rm "$2"; }; f $X .niwa/x
// may write .niwa/x, as $X may make no word.
func (c *classifier) unplacedCall(body *syntax.Stmt, words, may []arg, sc *scope, depth int, via string) {
	c.unplacedProbe(words, may, func(sub *classifier) {
		cs := sub.copy(sc)
		callPositional(cs, words[1:])
		sub.walkStmt(body, cs, depth, via, nil)
	})
}

// unplacedProbe is unplacedWrites with walk walking the text or body in a
// probe, with its positional parameters bound to words. A target holding the
// match is filled with each word after $0 and each of may, the words a set
// the walker lost the parameters for may have bound (scope.posMay).
func (c *classifier) unplacedProbe(words, may []arg, walk func(sub *classifier)) {
	cands := filledWords(slices.Concat(words[min(1, len(words)):], may))
	if c.tripped || len(cands) == 0 {
		return
	}
	sub := c.probeMatch(walk)
	lost := false
	for _, w := range distinct(sub.writes) {
		if !strings.Contains(w.Path, findMatch) && !strings.Contains(w.Dir, findMatch) {
			continue
		}
		for _, a := range cands {
			if a.val == "" || !a.literal && !a.glob {
				continue
			}
			t := WriteTarget{Path: fillMatch(w.Path, a.val), Dir: fillDir(w.Dir, a.val), Via: w.Via, Removes: w.Removes, Fate: Fate{Deleted: w.Fate.Deleted, MovedTo: fillMatch(w.Fate.MovedTo, a.val)}, NameIn: fillDir(w.NameIn, a.val), Name: w.Name, NameOwn: w.NameOwn, NameSuffix: w.NameSuffix, NameRel: w.NameRel}
			if !c.step() || !c.grow(0, len(t.Path)+len(t.Dir)+len(t.NameIn)) {
				return
			}
			c.writes = append(c.writes, t)
			lost = lost || t.Dir == "" && !path.IsAbs(t.Path)
		}
	}
	c.fillGlobs(sub.cmds, cands)
	// A relative target where the shell may be anywhere is unresolved
	// (addWrite), which the probe recorded.
	for _, o := range sub.ops {
		if lost && o.Kind == Unresolved && moveRank(o.Reason) > 0 {
			c.addOp(o)
		}
	}
}

// bindPositional binds a shell's positional parameters to the words after
// its -c text: $0 to the first, $1, $2 and on to the next, every one of
// them, and $@ and $* to the matched file when any of them holds it, or to
// the one word there is. $# holds the word count, literal or not, so shift
// can move them (shiftPositional) and a loop over them can skip a gap. A
// word only known at run time binds nothing, but one holding a plain $PWD
// or $HOME the walker reads binds the path it fills in (filledWords).
func bindPositional(sc *scope, words []arg) {
	words = filledWords(words)
	match := false
	// A word of unknown field count ($X, "$@", $(cmd)) may make any
	// number of words, so it and every word after it have no known place:
	// they bind nothing, and one may be any of the words (posFrom).
	sc.posFrom, sc.posMay = 0, nil
	countKnown := true
	for k, w := range words {
		if w.last && k == len(words)-1 && k > 0 {
			// find's {} before +: the words before it keep their places,
			// but how many follow isn't known.
			countKnown = false
			continue
		}
		if !w.literal && !w.oneField && sc.posFrom == 0 {
			sc.posFrom = max(k, 1)
		}
		if strings.Contains(w.val, findMatch) && k > 0 && w.literal {
			match = true
		}
		if !w.literal || sc.posFrom > 0 {
			continue
		}
		sc.setVar(strconv.Itoa(k), w.val)
	}
	switch {
	case match:
		sc.setVar("@", findMatch)
		sc.setVar("*", findMatch)
	case len(words) == 2 && words[1].literal:
		sc.setVar("@", words[1].val)
		sc.setVar("*", words[1].val)
	}
	// $# is the count only when every word is one word: a run-time word
	// that may split or vanish leaves it unknown, so ${!#}, a loop over
	// the parameters and shift aren't followed.
	if sc.posFrom == 0 && countKnown && len(words) > 0 {
		sc.setVar("#", strconv.Itoa(len(words)-1))
	}
}

// callPositional binds sc's positional parameters to a function call's
// words, args, as a call does in the shell: the caller's are gone for the
// body, and $0 is the shell's still. A $0 the walker doesn't know binds
// nothing but keeps the places after it (bindPositional reads only a word
// of unknown field count as losing them).
func callPositional(sc *scope, args []arg) {
	zero := arg{oneField: true}
	if v, bound := sc.lookup("0"); bound {
		zero = arg{val: v, literal: true}
	}
	forgetPositional(sc, -1)
	bindPositional(sc, append([]arg{zero}, args...))
}

// setPositional follows what set, with its words argv, does to the
// positional parameters: the words after its options, after --, or after a
// lone - when any follow, replace them all (set -- with nothing after it
// unsets them), and with none of those it leaves them. A word only known at
// run time among the options may be any of them, zsh's -A and -s (an array,
// a sort) aren't read, and a set that may not run, or may run a function of
// the line's named set, may or may not replace them: the walker then can't
// place any of them (losePositional), as after a shift it doesn't follow.
func (c *classifier) setPositional(argv []arg, sc *scope) {
	i, replace := 1, false
	for ; i < len(argv); i++ {
		a := argv[i]
		if !a.literal {
			losePositional(sc)
			return
		}
		v := a.val
		if v == "--" || v == "-" {
			i++
			replace = v == "--" || i < len(argv)
			break
		}
		if len(v) < 2 || v[0] != '-' && v[0] != '+' {
			replace = true
			break
		}
		if strings.ContainsAny(v[1:], "As") {
			losePositional(sc)
			return
		}
		// -o (or a cluster ending in it) takes the next word.
		if strings.HasSuffix(v, "o") && i+1 < len(argv) {
			i++
			if !argv[i].literal {
				losePositional(sc)
				return
			}
		}
	}
	if !replace {
		return
	}
	if c.lineDefinesSet() {
		losePositional(sc)
		mayBindPositional(sc, argv[i:])
		return
	}
	c.replacePositional(argv[i:], sc)
}

// replacePositional makes words the positional parameters, as set -- does.
// One that may not run binds its words all the same where the parameters
// it may leave are no others the walker reads: none bound or lost outside a
// probe (where an unbound one stands for the match), or the same ones its
// words start with (set -- "$@" x). Its words are then the only ones a
// later read may be that the walker wouldn't read anyway.
func (c *classifier) replacePositional(words []arg, sc *scope) {
	if c.probeHold > 0 && (c.probing || sc.holdsPositional()) && !extendsPositional(sc, words) {
		losePositional(sc)
		mayBindPositional(sc, words)
		return
	}
	zero := arg{oneField: true}
	if v, bound := sc.lookup("0"); bound {
		zero = arg{val: v, literal: true}
	}
	count := -1
	if v, known := sc.lookup("#"); known {
		if n, err := strconv.Atoi(v); err == nil {
			count = n
		}
	}
	forgetPositional(sc, count)
	bindPositional(sc, append([]arg{zero}, words...))
	if sc.posFrom > 0 {
		// A word of unknown field count leaves the words after it without
		// a known place: a read may be any of them.
		mayBindPositional(sc, words[sc.posFrom-1:])
	}
	c.setWords = true
}

// heldPositional are the positional parameters as the walker holds them,
// when it knows how many there are and where each is: the literal word of
// each bound one, and a word known only at run time for each other.
func heldPositional(sc *scope) ([]arg, bool) {
	v, ok := sc.lookup("#")
	n, err := strconv.Atoi(v)
	if !ok || err != nil || sc.posFrom > 0 {
		return nil, false
	}
	words := make([]arg, 0, n)
	for k := 1; k <= n; k++ {
		v, bound := sc.lookup(strconv.Itoa(k))
		words = append(words, arg{val: v, literal: bound, oneField: true})
	}
	return words, true
}

// assignArgv follows zsh's assignment to argv, the positional parameters
// as an array: argv=(a b) and argv=a are set -- a b and set -- a, argv+=(c)
// puts c after them, and argv[n]=v sets the nth (setNumbered). One the
// walker can't follow loses them, the words it gives among those a later
// read may be.
func (c *classifier) assignArgv(a *syntax.Assign, sc *scope) {
	var words []arg
	keyed := false
	switch {
	case a.Array != nil:
		var ws []*syntax.Word
		for _, e := range a.Array.Elems {
			keyed = keyed || e.Index != nil
			if e.Value != nil {
				ws = append(ws, e.Value)
			}
		}
		words = c.evalArgs(ws, sc)
		c.noteWords(words, "")
	case a.Value != nil:
		words = []arg{c.assignedWord(a.Value, sc)}
	}
	switch {
	case a.Index != nil:
		n := 0
		if w, ok := a.Index.(*syntax.Word); ok {
			n = positionalNumber(w.Lit())
		}
		if n > 0 && len(words) == 1 && a.Array == nil && !a.Append {
			c.setNumbered(n, words[0], sc)
			return
		}
	case keyed || a.Array == nil && a.Value == nil:
	case a.Append:
		if held, ok := heldPositional(sc); ok {
			c.replacePositional(append(held, words...), sc)
			return
		}
	default:
		c.replacePositional(words, sc)
		return
	}
	losePositional(sc)
	mayBindPositional(sc, words)
}

// assignNumbered follows zsh's n=value, which sets the nth positional
// parameter, when every word of call is one: zsh reads them as
// assignments, where bash runs the first as a command. The prefix
// assignments before them are made too.
func (c *classifier) assignNumbered(call *syntax.CallExpr, sc *scope, depth int, via string) bool {
	type numbered struct {
		n int
		v *syntax.Word
	}
	var sets []numbered
	for _, w := range call.Args {
		n, v := numberedAssign(w)
		if n == 0 {
			return false
		}
		sets = append(sets, numbered{n, v})
	}
	for _, a := range call.Assigns {
		if a.Name != nil {
			c.assign(a, sc, depth, via)
		}
	}
	for _, s := range sets {
		c.setNumbered(s.n, c.assignedWord(s.v, sc), sc)
	}
	return true
}

// numberedAssign reads w as n=value: n, 1 or more, and the value as a
// word of its own. n is 0 for any other word.
func numberedAssign(w *syntax.Word) (int, *syntax.Word) {
	if len(w.Parts) == 0 {
		return 0, nil
	}
	lit, ok := w.Parts[0].(*syntax.Lit)
	if !ok {
		return 0, nil
	}
	eq := strings.IndexByte(lit.Value, '=')
	if eq < 0 {
		return 0, nil
	}
	n := positionalNumber(lit.Value[:eq])
	if n == 0 {
		return 0, nil
	}
	v := &syntax.Word{Parts: w.Parts[1:]}
	if rest := lit.Value[eq+1:]; rest != "" {
		v.Parts = append([]syntax.WordPart{&syntax.Lit{ValuePos: lit.ValuePos, ValueEnd: lit.ValueEnd, Value: rest}}, v.Parts...)
	}
	return n, v
}

// positionalNumber is s as a positional parameter's number, 1 or more,
// written in digits with no leading zero, or 0.
func positionalNumber(s string) int {
	if s == "" || s[0] == '0' || strings.Trim(s, "0123456789") != "" {
		return 0
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0
	}
	return n
}

// assignedWord is an assignment's value as one word, which zsh doesn't
// split or match against names: a * in it stays literal.
func (c *classifier) assignedWord(w *syntax.Word, sc *scope) arg {
	v, info := c.wordValue(w, sc)
	return noglobWords([]arg{{val: v, literal: info.literal, glob: info.glob, tilde: info.tilde, oneField: true}})[0]
}

// setNumbered sets the nth positional parameter to w, the ones between
// the last and it to the empty string. Where the walker doesn't hold them
// all, or the assignment may not run, it loses them, w among the words a
// later read may be.
func (c *classifier) setNumbered(n int, w arg, sc *scope) {
	held, ok := heldPositional(sc)
	if !ok || c.probeHold > 0 && (c.probing || sc.holdsPositional()) {
		losePositional(sc)
		mayBindPositional(sc, []arg{w})
		return
	}
	for len(held) < n {
		held = append(held, arg{literal: true, oneField: true})
	}
	held[n-1] = w
	c.replacePositional(held, sc)
}

// argsKey is a function call's words as feedFunc's memo tells them apart:
// every field the walk binds (bindPositional) or the probe of an unplaced
// read fills in (unplacedCall), so two words alike in their text but not in
// what of it is quoted, a tilde, an extended glob or $PWD never share a walk.
func argsKey(args []arg) string {
	var b strings.Builder
	for _, a := range args {
		b.WriteString(" ")
		for _, s := range []string{a.val, a.pat, a.xpat, a.pwdAbs} {
			b.WriteString(strconv.Quote(s))
		}
		for _, f := range []bool{a.literal, a.oneField, a.glob, a.tilde, a.last} {
			b.WriteString(strconv.FormatBool(f))
		}
	}
	return b.String()
}

// shiftPositional is shift with its operands rest: when $# is known and the
// count is a literal number no larger, each positional parameter moves down
// by it, and $@ and $* are rebound as bindPositional binds them. A known
// count larger than $# leaves them as they are, as bash does (POSIX sh
// exits there instead). Otherwise the walker doesn't follow the move, so
// none of them is known afterwards (in a probe each then stands for the
// matched file, see probeParam).
func shiftPositional(sc *scope, rest []arg) {
	n, ok := 1, len(rest) == 0
	if len(rest) == 1 && rest[0].literal {
		v, err := strconv.Atoi(rest[0].val)
		n, ok = v, err == nil && v >= 0
	}
	count := -1
	if v, known := sc.lookup("#"); known {
		if c, err := strconv.Atoi(v); err == nil {
			count = c
		}
	}
	if ok && count >= 0 && n > count {
		return
	}
	if !ok || count < 0 {
		losePositional(sc)
		return
	}
	words := []arg{{val: "", literal: true}} // $0 stays
	if v, bound := sc.lookup("0"); bound {
		words[0].val = v
	}
	for k := n + 1; k <= count; k++ {
		v, bound := sc.lookup(strconv.Itoa(k))
		words = append(words, arg{val: v, literal: bound})
	}
	forgetPositional(sc, count)
	bindPositional(sc, words)
}

// losePositional is a shift the walker doesn't follow: the positional
// parameters still hold words, but it can't say which, so every one is
// unset and a later read of one, "$@" and a bare for loop included, may be
// any of them (sc.posFrom). Positional parameters the walker never knew (a
// script's own, a line's $1) were unknown already, so losing them changes
// nothing.
func losePositional(sc *scope) {
	bound := sc.posFrom > 0
	for _, n := range []string{"#", "@", "*"} {
		if _, ok := sc.lookup(n); ok {
			bound = true
		}
	}
	// The words bound now may still be there, or have moved down: a later
	// read may be any of them (posMay). One holding the match in a probe
	// stands for it already.
	var was []arg
	for _, name := range boundNumbered(sc) {
		v := sc.vars[name]
		bound = true
		if !strings.Contains(v, findMatch) {
			was = append(was, arg{val: v, literal: true, oneField: true})
		}
	}
	forgetPositional(sc, -1)
	sc.posFrom = 0
	if bound {
		sc.posFrom = 1
	}
	mayBindPositional(sc, was)
}

// shellState is what enterShell sets aside for the text or body that binds
// positional parameters of its own.
type shellState struct {
	hold    int
	read    bool
	may     []arg
	maySeen map[string]bool
}

// enterShell starts the walk of text or a body with positional parameters
// of its own (a -c text, a function call's body): a condition around it
// doesn't hold what it runs (probeHold), and its lost reads are its own.
func (c *classifier) enterShell() shellState {
	s := shellState{c.probeHold, c.lostRead, c.lostMay, c.lostMaySeen}
	c.probeHold, c.lostRead, c.lostMay, c.lostMaySeen = 0, false, nil, nil
	return s
}

// leaveShell ends that walk: whether it read a parameter it couldn't place,
// and the words a set may have bound there.
func (c *classifier) leaveShell(s shellState) (bool, []arg) {
	read, may := c.lostRead, c.lostMay
	c.probeHold, c.lostRead, c.lostMay, c.lostMaySeen = s.hold, s.read, s.may, s.maySeen
	return read, may
}

// extendsPositional reports words that start with the positional parameters
// as the walker holds them, every one placed and their count known: a word
// for each bound one with its value, and one known only at run time for
// each gap ("$@" makes them, positionalWords).
func extendsPositional(sc *scope, words []arg) bool {
	v, ok := sc.lookup("#")
	n, err := strconv.Atoi(v)
	if !ok || err != nil || sc.posFrom > 0 || n == 0 || len(words) < n {
		return false
	}
	for k := 1; k <= n; k++ {
		cur, bound := sc.lookup(strconv.Itoa(k))
		w := words[k-1]
		if bound && !(w.literal && w.val == cur) || !bound && (w.literal || w.glob) {
			return false
		}
	}
	return true
}

// mayBindPositional notes words the positional parameters may hold where
// the walker can't place them (scope.posMay): those a set that may not run
// gives, those bound before it or before a shift it doesn't follow, and
// those after a word of unknown field count. A later read of one may be any
// literal or glob word among them, so the parameters are lost even where
// nothing bound them before. Each word is kept once: a loop or a body adds
// the words it ended with to those it started from (addPositional), so the
// list would double at each one. The words read are steps.
func mayBindPositional(sc *scope, words []arg) {
	words = slices.DeleteFunc(slices.Clone(filledWords(words)), func(w arg) bool { return !w.literal && !w.glob })
	if len(words) == 0 {
		return
	}
	sc.posFrom = max(sc.posFrom, 1)
	if sc.meter != nil && !sc.meter.charge(len(sc.posMay)+len(words)) {
		return
	}
	held := make(map[arg]bool, len(sc.posMay)+len(words))
	for _, w := range sc.posMay {
		held[w] = true
	}
	sc.posMay = slices.Clip(sc.posMay)
	for _, w := range words {
		if !held[w] {
			held[w] = true
			sc.posMay = append(sc.posMay, w)
		}
	}
}

// boundNumbered is the numbered positional parameters sc binds, $1 up, in
// order. One known only at run time leaves a gap ($10 unbound, $11 bound).
func boundNumbered(sc *scope) []string {
	var names []string
	for name := range sc.vars {
		if name != "@" && name != "*" && positionalName(name) {
			names = append(names, name)
		}
	}
	slices.SortFunc(names, func(a, b string) int {
		return cmp.Or(cmp.Compare(len(a), len(b)), strings.Compare(a, b))
	})
	return names
}

// forgetPositional unsets every positional parameter: $1 up to count (or
// $9 when count is smaller or unknown) and each one bound past it, then $@,
// $* and $#.
func forgetPositional(sc *scope, count int) {
	for k := 1; k <= max(count, 9); k++ {
		sc.unsetVar(strconv.Itoa(k))
	}
	for _, name := range boundNumbered(sc) {
		sc.unsetVar(name)
	}
	sc.unsetVar("@")
	sc.unsetVar("*")
	sc.unsetVar("#")
}

// addLiteralWrites records each literal path in ps as a write target.
func (c *classifier) addLiteralWrites(ps []arg, sc *scope, via string) {
	for _, p := range ps {
		if p.literal {
			c.addWrite(p.val, sc, via)
		}
	}
}

// rsyncValue are rsync's long options that take a value, as --opt=value or
// as the next word.
var rsyncValue = opts("--rsh", "--rsync-path", "--filter", "--exclude", "--include",
	"--exclude-from", "--include-from", "--files-from", "--temp-dir", "--partial-dir",
	"--backup-dir", "--suffix", "--chmod", "--chown", "--block-size", "--bwlimit",
	"--log-file", "--log-file-format", "--log-format", "--password-file", "--remote-option",
	"--compare-dest", "--copy-dest", "--link-dest", "--timeout", "--contimeout", "--port",
	"--address", "--sockopts", "--out-format", "--max-size", "--min-size", "--max-delete",
	"--modify-window", "--iconv", "--compress-level", "--zl", "--compress-choice", "--zc",
	"--checksum-choice", "--cc", "--skip-compress", "--usermap", "--groupmap", "--info",
	"--debug", "--protocol", "--outbuf", "--stop-after", "--stop-at", "--write-batch",
	"--read-batch", "--only-write-batch", "--early-input", "--max-alloc", "--checksum-seed",
	"--copy-as", "--stderr", "--write-devices-to")

// rsyncShortValue are the letters of rsync's short options that take a
// value: the rest of the word, or the next word when the letter ends its
// cluster (-T dir, -avT dir, -ve ssh).
const rsyncShortValue = "eTfBM@"

// rsyncWrites records rsync's write targets. Its last operand, which it
// writes whether it names a file or a directory, or with --read-batch its
// only one. With --remove-source-files, the sources it deletes once copied.
// The files its options name for writing: --log-file, and --write-batch or
// --only-write-batch with the script beside it; and the directories
// --backup-dir, --partial-dir and --temp-dir name, both as given and under
// the destination, which is where rsync resolves a relative one. A remote
// path (host:path, rsync://) is another machine's, and isn't one.
//
// An option or a word only known at run time after the first operand may
// take the word after it as its value, which moves the last operand off the
// real destination, so then every literal operand after the first is
// recorded.
//
// The remote shell (-e, --rsh) and the remote rsync (--rsync-path) are shell
// text rsync runs, read here so -e's value is found however it is written:
// -e cmd, -ecmd, at the end of a cluster (-ave cmd) or inside one (-avecmd).
func (c *classifier) rsyncWrites(rest []arg, sc *scope, depth int, via string) {
	var operands, files, dirs []arg
	removeSources, readBatch, options, loose := false, false, true, false
	// moved is loose set by an option or a run-time word, which may take the
	// word after it, rather than by a glob, which can't.
	moved := false
	value := func(name string, v arg) {
		switch name {
		case "-e", "--rsh", "--rsync-path":
			if v.literal || v.val != "" {
				c.shellTextArg(v, sc, depth, ViaExecSlot)
			}
		case "--remove-source-files", "--remove-sent-files":
			removeSources = true
		case "--read-batch":
			readBatch = true
		case "--log-file":
			files = append(files, v)
		case "--write-batch", "--only-write-batch":
			files = append(files, v, arg{val: v.val + ".sh", literal: v.literal})
		case "--backup-dir", "--partial-dir", "--temp-dir", "-T":
			dirs = append(dirs, v)
		}
	}
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		if !a.literal {
			if len(operands) > 0 {
				loose = true
				moved = moved || !a.glob
			}
			operands = append(operands, a)
			continue
		}
		if options && a.val == "--" {
			options = false
			continue
		}
		if !options || !strings.HasPrefix(a.val, "-") || a.val == "-" {
			operands = append(operands, a)
			continue
		}
		if len(operands) > 0 {
			loose, moved = true, true
		}
		next := func() arg {
			if i+1 < len(rest) {
				i++
				return rest[i]
			}
			return arg{}
		}
		if strings.HasPrefix(a.val, "--") {
			name, v, hasValue := strings.Cut(a.val, "=")
			switch {
			case hasValue:
				value(name, arg{val: v, literal: true})
			case rsyncValue[name]:
				value(name, next())
			default:
				value(name, arg{})
			}
			continue
		}
		letters := a.val[1:]
		for j := 0; j < len(letters); j++ {
			if strings.IndexByte(rsyncShortValue, letters[j]) < 0 {
				continue
			}
			v := arg{val: letters[j+1:], literal: true}
			if j == len(letters)-1 {
				v = next()
			}
			value("-"+letters[j:j+1], v)
			break
		}
	}
	for _, f := range files {
		if f.literal {
			c.addWrite(f.val, sc, via)
		}
	}
	dest := ""
	// A lone glob may expand to several words, the last of them written.
	lone := len(operands) == 1 && !operands[0].literal && operands[0].glob
	if len(operands) >= 2 || readBatch && len(operands) == 1 || lone {
		last := -1
		for k := len(operands) - 1; k >= 0; k-- {
			if operands[k].literal {
				last = k
				break
			}
		}
		for k, o := range operands {
			if !o.literal && o.glob && !rsyncRemote(o.val) &&
				(k == len(operands)-1 || removeSources || moved && k >= 1 || readBatch) {
				// A glob rsync may write through: the destination, a
				// source it deletes, or one an option may make the
				// destination. The gate expands it, as it does tee's.
				switch {
				case o.tilde:
					c.tildeUnresolved(sc, pickVia(via, o.via))
				case o.val != "" && !strings.Contains(o.val, NonLiteral):
					c.redirectGlobs = append(c.redirectGlobs, WriteTarget{Path: o.pattern(), Dir: sc.dirOrEmpty(), Via: pickVia(via, o.via)})
				}
			}
			if !o.literal || rsyncRemote(o.val) {
				continue
			}
			if k == last || removeSources || loose && k >= 1 || readBatch {
				c.addWrite(o.val, sc, via)
				if p := strings.TrimLeft(o.val, ":"); p != o.val {
					// An empty host: the path is this machine's, read
					// with the colon or without it.
					c.addWrite(p, sc, via)
				}
			}
			if k == last {
				dest = o.val
			}
		}
		if o := operands[len(operands)-1]; !o.literal || !rsyncRemote(o.val) {
			c.ontoListed(o, sc, via)
		}
		if last == len(operands)-1 && !rsyncRemote(dest) {
			var sources []arg
			for k, o := range operands {
				if k != last && !(o.literal && rsyncRemote(o.val)) {
					sources = append(sources, o)
				}
			}
			if rsyncRelative(rest) {
				// -R keeps each source's path below dest.
				sources = []arg{runtimeArg}
			}
			c.intoListed(sources, dest, copiesTrees("rsync", rest), true, sc, via)
		} else if last != len(operands)-1 {
			// The destination is known only at run time.
			c.intoRunTime(operands[:len(operands)-1], copiesTrees("rsync", rest) || rsyncRelative(rest), sc)
		}
	}
	for _, d := range dirs {
		if !d.literal || d.val == "" {
			continue
		}
		c.addWrite(d.val, sc, via)
		if dest != "" && !path.IsAbs(d.val) {
			// Not cleaned: a .. after a link in dest goes up from where
			// the link leads.
			c.addWrite(strings.TrimSuffix(dest, "/")+"/"+d.val, sc, via)
		}
	}
}

// rsyncRemote reports an rsync path on another machine: rsync:// or a
// colon after a host and before any slash (host:path, host::module). A
// path that starts with the colon names no host, so it is local.
func rsyncRemote(p string) bool {
	if strings.HasPrefix(p, "rsync://") {
		return true
	}
	i := strings.IndexByte(p, ':')
	return i > 0 && !strings.Contains(p[:i], "/")
}

// remote reads the words a command runs on another machine or in a
// container. A gated operation found there is unresolved: it would act with
// another machine's credentials, which no local grant covers.
func (c *classifier) remote(base string, rest []arg, argvW []string, sc *scope, depth int, via string) {
	var cmd []arg
	var cmds [][]arg // readings of a container command
	reason := ReasonRemote
	switch base {
	case "ssh":
		var ok bool
		if cmd, ok = c.sshOptions(rest, argvW, sc, depth, via); !ok {
			return
		}
	case "docker", "podman", "nerdctl":
		var guessed bool
		cmds, guessed = c.containerCommand(rest, argvW, sc, via)
		if guessed {
			reason = ReasonParseOption
		}
	case "kubectl", "oc":
		// The verb comes after any global options (-n ns, --context x);
		// exec, run and debug take the command after --.
		verb := ""
		nonLiteral := false
		for i, a := range rest {
			if verb == "" && a.literal && !strings.HasPrefix(a.val, "-") && kubeVerbs[a.val] {
				verb = a.val
			}
			if !a.literal {
				nonLiteral = true
			}
			if a.val == "--" && a.literal {
				if verb != "" {
					cmd = rest[i+1:]
				} else if nonLiteral && i+1 < len(rest) {
					// A run-time word may be the verb, or an option that
					// moves it: the command after -- may run.
					c.unresolved(ReasonUnmodelled, c.catalog(), argvW, sc, via)
					return
				}
				break
			}
		}
	}
	if len(cmd) > 0 {
		cmds = append(cmds, cmd)
	}
	if len(cmds) == 0 {
		return
	}
	// The text runs on another host or in a container: none of this
	// line's variables reach it. Every reading is classified; the line is
	// unresolved only if one finds an operation. The files it writes and
	// reads aren't this host's, so the line's limits don't count them.
	opts := c.opts
	opts.limits = nil
	sub := run(opts, c, func(sub *classifier) {
		for _, cmd := range cmds {
			if base == "ssh" {
				text, at, ok := sub.remoteText(cmd)
				if !ok {
					return // the budget ran out: the line is unresolved
				}
				// Not exact: the remote login shell, which may not be
				// sh, reads the text.
				sub.classifyRejoined(text, at, false, dialectBash, sub.remoteCopy(sc), depth+1, ViaShellText)
			} else {
				sub.dispatch(cmd, nil, sub.remoteCopy(sc), depth+1, via, nil)
			}
		}
	})
	c.absorb(sub)
	if c.tripped {
		return
	}
	set := map[Kind]bool{}
	for _, op := range sub.ops {
		if op.Kind == Unresolved {
			for _, k := range op.CouldBe {
				set[k] = true
			}
		} else {
			set[op.Kind] = true
		}
	}
	if len(set) > 0 {
		c.unresolved(reason, sortedKinds(set), argvW, sc, via)
	}
}

// kubeVerbs are the kubectl and oc verbs that run the words after -- in a
// container.
var kubeVerbs = map[string]bool{"exec": true, "run": true, "debug": true}

// sshCommandKeys are the ssh configuration keys whose value is a command
// ssh runs on this host.
var sshCommandKeys = map[string]bool{"proxycommand": true, "localcommand": true, "knownhostscommand": true}

// sshBoolLetters are OpenSSH's options that take no value.
const sshBoolLetters = "46AaCfGgKkMNnqsTtVvXxYy"

// sshOptions reads ssh's options and returns the remote command words.
// An -o (attached or not) naming a key whose value ssh runs here is read as
// child text; Match (whose exec runs a command), RemoteCommand and an -o or
// a word before the host only known at run time leave the command
// unresolved. ok is false once the line is unresolved.
func (c *classifier) sshOptions(rest []arg, argvW []string, sc *scope, depth int, via string) ([]arg, bool) {
	valueOpts := opts("-p", "-i", "-l", "-o", "-F", "-J", "-L", "-R", "-D", "-E", "-b", "-c", "-e", "-m", "-O", "-Q", "-S", "-W", "-w", "-B", "-I", "-P")
	i := 0
	for i < len(rest) {
		a := rest[i]
		if !a.literal {
			// "$HOST" or user@$host: a word known only at run time is
			// taken as the host.
			break
		}
		if !strings.HasPrefix(a.val, "-") {
			break
		}
		if a.val == "--" {
			// The end of the options: the host is the next word.
			i++
			break
		}
		if strings.HasPrefix(a.val, "--") || a.val == "-" {
			// ssh has no long options; its getopt refuses one, but the
			// walker can't tell which words it would read.
			c.unresolved(ReasonUnmodelled, c.catalog(), argvW, sc, via)
			return nil, false
		}
		// A single-dash cluster's first letter that takes a value takes the
		// rest of the word, or the next word when it ends the cluster:
		// -o X, -oX, -vo X, -voX, -p22.
		var opt *arg
		next := false
		letters := a.val[1:]
		for j := 0; j < len(letters); j++ {
			if !valueOpts["-"+letters[j:j+1]] {
				if strings.IndexByte(sshBoolLetters, letters[j]) < 0 {
					// A letter ssh's parser doesn't have, or one this
					// reader doesn't model, may take a value.
					c.unresolved(ReasonUnmodelled, c.catalog(), argvW, sc, via)
					return nil, false
				}
				continue
			}
			if j == len(letters)-1 {
				next = true
				if letters[j] == 'o' && i+1 < len(rest) {
					opt = &rest[i+1]
				}
			} else if letters[j] == 'o' {
				opt = &arg{val: letters[j+1:], literal: true}
			}
			if letters[j] == 'F' {
				// A configuration file, like Include, may hold a
				// ProxyCommand or LocalCommand the walker can't read.
				// -F /dev/null and -F none read none.
				f := arg{val: letters[j+1:], literal: true}
				if j == len(letters)-1 {
					f = arg{}
					if i+1 < len(rest) {
						f = rest[i+1]
					}
				}
				if !f.literal || f.val != "/dev/null" && f.val != "none" {
					c.unresolved(ReasonRunTime, c.catalog(), argvW, sc, via)
					return nil, false
				}
			}
			break
		}
		if opt != nil && !c.sshConfigOption(*opt, argvW, sc, depth, via) {
			return nil, false
		}
		if next {
			i++
		}
		i++
	}
	if i < len(rest) {
		return rest[i+1:], true
	}
	return nil, true
}

// sshConfigOption reads one -o Key=Value (or "Key Value"). It returns false
// once the line is unresolved.
func (c *classifier) sshConfigOption(o arg, argvW []string, sc *scope, depth int, via string) bool {
	if !o.literal {
		c.unresolved(ReasonNonLiteralWord, c.catalog(), argvW, sc, via)
		return false
	}
	v := strings.TrimLeft(o.val, " \t")
	k := strings.IndexAny(v, "= \t")
	if k < 0 {
		return true
	}
	key := strings.ToLower(v[:k])
	val := strings.TrimLeft(v[k:], " \t")
	val = strings.TrimLeft(strings.TrimPrefix(val, "="), " \t")
	switch {
	case sshCommandKeys[key]:
		c.classifyText(val, dialectBash, c.child(sc), depth+1, ViaExecSlot)
	case key == "match" || key == "remotecommand" || key == "include":
		// Match exec runs a command; RemoteCommand is text the remote
		// shell runs; Include reads a file the walker can't.
		c.unresolved(ReasonRunTime, c.catalog(), argvW, sc, via)
		return false
	}
	return true
}

// containerGlobalValue are the options docker, podman and nerdctl take
// before the verb that take the next word.
var containerGlobalValue = opts(
	"-H", "--host", "-c", "--context", "--config", "-l", "--log-level", "--tlscacert", "--tlscert", "--tlskey",
	"--url", "--connection", "--identity", "--root", "--runroot", "--storage-driver", "--storage-opt",
	"--cgroup-manager", "--conmon", "--events-backend", "--hooks-dir", "--network-cmd-path",
	"--network-config-dir", "--runtime", "--runtime-flag", "--tmpdir", "--volumepath", "--module", "--ssh",
	"--out", "--cdi-spec-dir", "--imagestore", "--db-backend", "-n", "--namespace", "-a", "--address",
	"--snapshotter", "--cni-path", "--cni-netconfpath", "--data-root", "--hosts-dir", "--bip",
)

// containerGlobalBool are the global options that take no value.
var containerGlobalBool = opts("-D", "--debug", "--tls", "--tlsverify", "-v", "--version", "-h", "--help", "--remote", "-r", "--syslog", "--noout", "--insecure")

// containerGlobalProgram are podman's global options whose value is a
// program, or a directory of hooks, it runs on this host.
var containerGlobalProgram = opts("--conmon", "--runtime", "--network-cmd-path", "--hooks-dir")

// containerRunVerbs are the words after the global options that lead to a
// command run in a container.
var containerRunVerbs = opts("exec", "run", "container", "compose")

// The docker compose options before exec or run, and exec's and run's own.
var (
	composeGlobalValue = opts("-f", "--file", "-p", "--project-name", "--profile", "--env-file",
		"--project-directory", "--ansi", "--progress", "--parallel")
	composeGlobalBool = opts("--compatibility", "--dry-run", "--all-resources", "-h", "--help")
	composeExecValue  = opts("-e", "--env", "-u", "--user", "-w", "--workdir", "--index")
	composeRunValue   = opts("-e", "--env", "--env-from-file", "-l", "--label", "--name", "-p", "--publish",
		"-u", "--user", "-v", "--volume", "-w", "--workdir", "--cap-add", "--cap-drop", "--pull")
	composeFlags = opts("--rm", "-d", "--detach", "--no-deps", "--service-ports", "-T", "--no-TTY", "-i",
		"--interactive", "-t", "--tty", "--build", "--use-aliases", "--quiet-pull", "--remove-orphans",
		"--privileged", "-P", "--publish-all", "-q", "--quiet", "--quiet-build", "-h", "--help")
	composeFlagLetters = "dTitPq"
)

// containerExecValue and containerRunValue are exec's and run's options
// that take the next word; containerFlags are the flags both know. A
// single-dash cluster of the letters in containerFlagLetters is flags too.
var (
	containerExecValue = opts("-u", "-w", "-e", "--user", "--workdir", "--env", "--env-file", "--detach-keys")
	containerRunValue  = opts(
		"-a", "--attach", "-e", "--env", "--env-file", "-h", "--hostname", "-l", "--label", "--label-file",
		"--name", "--network", "--net", "-p", "--publish", "-u", "--user", "-v", "--volume", "-w", "--workdir",
		"--mount", "--platform", "--pull", "--restart", "--add-host", "--device", "--cap-add", "--cap-drop",
		"--security-opt", "--tmpfs", "--ulimit", "--log-driver", "--log-opt", "--gpus", "--dns", "--dns-search",
		"--dns-option", "--expose", "--link", "--ipc", "--pid", "--uts", "--userns", "--cgroupns", "--shm-size",
		"--stop-signal", "--stop-timeout", "-m", "--memory", "--memory-swap", "--cpus", "--cpu-shares", "-c",
		"--cpuset-cpus", "--health-cmd", "--health-interval", "--health-retries", "--health-timeout",
		"--health-start-period", "--group-add", "--cidfile", "--runtime", "--isolation", "--ip", "--ip6",
		"--mac-address", "--volumes-from", "--domainname", "--detach-keys", "--sysctl", "--annotation",
	)
	containerFlags       = opts("--rm", "--detach", "--interactive", "--tty", "--privileged", "--init", "--read-only", "--publish-all", "--no-healthcheck", "--quiet", "--sig-proxy", "--oom-kill-disable")
	containerFlagLetters = "ditPq"
)

// containerCommand reads docker, podman or nerdctl: global options, an
// optional container noun, and exec CONTAINER CMD or run IMAGE CMD (with
// run's --entrypoint in front), and docker compose exec|run SERVICE CMD. It
// returns every command the words can run. A container or image known only
// at run time is taken as the container or image. An exec or run option the
// walker doesn't know is read both as a flag and as taking the next word, so
// it gives two readings, and guessed reports that one was. A global option
// the walker doesn't know (or one known only at run time) before a verb that
// runs a command may move that verb, and a global option naming a program
// runs it here: the line is then unresolved and no reading is returned. No
// reading means no command runs.
func (c *classifier) containerCommand(rest []arg, argvW []string, sc *scope, via string) (cmds [][]arg, guessed bool) {
	// runsLater: a word from k on is a verb that runs a command, so an
	// option the walker can't place may have moved it.
	runsLater := func(k int) bool {
		for ; k < len(rest); k++ {
			if v := rest[k].val; !rest[k].literal || containerRunVerbs[v] {
				return true
			}
		}
		return false
	}
	unknownOpt := func() ([][]arg, bool) {
		c.unresolved(ReasonUnmodelled, c.catalog(), argvW, sc, via)
		return nil, false
	}
	i := 0
	for i < len(rest) && (!rest[i].literal || strings.HasPrefix(rest[i].val, "-")) {
		if !rest[i].literal {
			if !strings.HasPrefix(rest[i].val, NonLiteral) && !strings.HasPrefix(rest[i].val, "-") {
				break
			}
			// A run-time word may be an option or the verb.
			if runsLater(i + 1) {
				return unknownOpt()
			}
			return nil, false
		}
		name, _, attached := strings.Cut(rest[i].val, "=")
		switch {
		case containerGlobalProgram[name]:
			// The value names a program the engine runs on this host.
			return unknownOpt()
		case containerGlobalValue[name] && !attached:
			i++
		case containerGlobalValue[name] || containerGlobalBool[rest[i].val]:
		default:
			if runsLater(i + 1) {
				return unknownOpt()
			}
			return nil, false
		}
		i++
	}
	if i < len(rest) && rest[i].val == "container" {
		i++
	}
	compose := false
	if i < len(rest) && rest[i].val == "compose" {
		// docker compose OPTIONS exec|run [OPTIONS] SERVICE COMMAND.
		compose = true
		for i++; i < len(rest) && (!rest[i].literal || strings.HasPrefix(rest[i].val, "-")); i++ {
			name, _, attached := strings.Cut(rest[i].val, "=")
			switch {
			case !rest[i].literal || !composeGlobalValue[name] && !composeGlobalBool[rest[i].val]:
				if runsLater(i + 1) {
					return unknownOpt()
				}
				return nil, false
			case composeGlobalValue[name] && !attached:
				i++
			}
		}
	}
	if i >= len(rest) || (rest[i].val != "exec" && rest[i].val != "run") {
		return nil, false
	}
	valueOpts := containerExecValue
	if rest[i].val == "run" {
		valueOpts = containerRunValue
	}
	flags, letters := containerFlags, containerFlagLetters
	if compose {
		valueOpts, flags, letters = composeExecValue, composeFlags, composeFlagLetters
		if rest[i].val == "run" {
			valueOpts = composeRunValue
		}
	}
	// Each reading is a walk from one word with the entrypoint so far (the
	// index of the --entrypoint word, -1 for none). The rest of a walk
	// depends only on that pair, so seen marks every pair a walk passes,
	// and a reading that reaches one already walked stops there: each word
	// is walked once per entrypoint that can reach it. Every word walked
	// is charged, so readings that keep meeting new entrypoints stop at the
	// step budget.
	// latest is podman's exec -l (--latest): no container word, so the
	// command starts at the first word after the options.
	exec := rest[i].val == "exec" && !compose
	type reading struct {
		i, entry int
		latest   bool
	}
	seen := map[reading]bool{}
	todo := []reading{{i: i + 1, entry: -1}}
readings:
	for len(todo) > 0 {
		r := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		i, entry, latest := r.i, r.entry, r.latest
	words:
		for ; i < len(rest); i++ {
			if seen[reading{i, entry, latest}] {
				// Another reading walked on from here and gives the
				// same command.
				continue readings
			}
			seen[reading{i, entry, latest}] = true
			if !c.step() {
				return nil, guessed
			}
			a := rest[i]
			if !a.literal {
				break // the container or image, known only at run time
			}
			v := a.val
			if v == "--" {
				i++
				break
			}
			if !strings.HasPrefix(v, "-") {
				break
			}
			name, _, attached := strings.Cut(v, "=")
			switch {
			case name == "--entrypoint":
				entry = i
				if !attached {
					i++
				}
			case valueOpts[name]:
				if !attached {
					i++
				}
			case exec && (v == "--latest" || !strings.HasPrefix(v, "--") && strings.Contains(v, "l") &&
				strings.Trim(v[1:], letters+"l") == ""):
				latest = true
			case flags[name] || attached:
			case !strings.HasPrefix(v, "--") && strings.Trim(v[1:], letters) == "":
			default:
				// Read as a flag here, and as taking the next word in
				// a second reading.
				guessed = true
				todo = append(todo, reading{i: i + 2, entry: entry, latest: latest})
				continue words
			}
		}
		if i >= len(rest) {
			continue
		}
		cmd := rest[i+1:]
		if latest {
			cmd = rest[i:]
		}
		// Every reading's command is classified word by word, so it is
		// charged in full here: an unknown option before each image word
		// (--z a --z a ... img) ends a reading at every option, each with
		// the rest of the line as its command. That charge covers the
		// entrypoint prepend's copy too.
		if len(cmd) > 0 && !c.charge(len(cmd)+1) {
			return nil, guessed
		}
		if entry >= 0 {
			// --entrypoint=X, or --entrypoint X in the next word.
			e := rest[entry]
			if _, val, attached := strings.Cut(e.val, "="); attached {
				e = arg{val: val, literal: true}
			} else if entry+1 < len(rest) {
				e = rest[entry+1]
			} else {
				e = arg{literal: true}
			}
			if e.val != "" || !e.literal {
				cmd = append([]arg{e}, cmd...)
			}
		}
		if len(cmd) > 0 {
			cmds = append(cmds, cmd)
		}
	}
	return cmds, guessed
}

// bsdScriptCommand returns where the command BSD script runs starts in
// script [-adeFfkpqrw] [-t time] [-T fmt] [file [command ...]], or 0 when
// the words hold none. util-linux script runs a command only after -- or
// from -c, both read on their own, so a line read this way that is
// util-linux script's only adds a reading: a long option is skipped as a
// flag. A -c in a cluster (util-linux script's, which BSD script refuses)
// means there is none.
func bsdScriptCommand(rest []arg) int {
	i := 0
	for i < len(rest) {
		v := rest[i].val
		if !rest[i].literal || v == "-" || !strings.HasPrefix(v, "-") {
			break
		}
		if v == "--" {
			i++
			break
		}
		if strings.HasPrefix(v, "--") {
			i++
			continue
		}
		for k := 1; k < len(v); k++ {
			if v[k] == 'c' {
				return 0
			}
			if v[k] == 't' || v[k] == 'T' {
				// -t and -T take a value: the rest of the cluster, or
				// the next word.
				if k == len(v)-1 {
					i++
				}
				break
			}
		}
		i++
	}
	// rest[i] is the file; the command follows it.
	if i+1 >= len(rest) {
		return 0
	}
	return i + 1
}

// scriptValueOpts are util-linux script's options that take the next word as
// their value, as its separator search lists them.
var scriptValueOpts = map[string]bool{
	"--log-io": true, "--log-in": true, "--log-out": true, "--log-timing": true,
	"--command": true, "--echo": true, "--logging-format": true, "--output-limit": true,
}

// scriptCommandStarts returns where the command util-linux script runs may
// start. Released util-linux (2.42) reads its options with getopt: an
// option that takes a value (-B, -c, -E, -I, -m, -O, -o, -T, or a long
// option in scriptValueOpts written without =) takes a following -- as that
// value, parsing stops at the first operand, and the words left still reach
// the shell. Its development branch instead picks the separator with
// ul_find_argv_separator before reading options, skipping a -- that is such
// an option's value. The two disagree, so the words after every literal --
// are a start, which holds both readings. A word only known at run time
// before the development branch's separator may split into a -- and a
// command of its own, so the words from it on are a start as well.
func scriptCommandStarts(rest []arg) []int {
	var at []int
	value, maybe, done := false, false, false
	for k, a := range rest {
		v := a.val
		if a.literal && v == "--" {
			at = append(at, k+1)
		}
		if done {
			continue
		}
		switch {
		case !a.literal:
			if len(at) == 0 || at[len(at)-1] != k {
				at = append(at, k)
			}
			if value {
				value = false
				continue
			}
			maybe = true
			continue
		case value:
			value = false
			continue
		case v == "--":
			done = !maybe
		case strings.HasPrefix(v, "--"):
			value = scriptValueOpts[v]
		case len(v) > 1 && v[0] == '-':
			value = scriptBundleTakesNext(v[1:])
		}
		maybe = false
	}
	return at
}

// scriptBundleTakesNext reports whether a bundle of util-linux script's
// short options takes the next word as its value. The bundle's first option
// that takes a value decides, as getopt and ul_is_option_with_arg read it: a
// required one takes the next word only when nothing follows it in the
// bundle, and -t, whose value is optional and only ever attached, never
// does.
func scriptBundleTakesNext(bundle string) bool {
	for i := 0; i < len(bundle); i++ {
		switch {
		case bundle[i] == 't':
			return false
		case strings.IndexByte("BcEImOoT", bundle[i]) >= 0:
			return i == len(bundle)-1
		}
	}
	return false
}

// shellTextWrapper handles watch, script -c, su -c, tmux and at/batch.
func (c *classifier) shellTextWrapper(base string, rest []arg, argvW []string, sc *scope, depth int, via string, in *stdin) {
	switch base {
	case "watch":
		valueOpts := opts("-n", "-d", "--interval", "--differences", "-q", "--equexit")
		i := 0
		for i < len(rest) && rest[i].literal && strings.HasPrefix(rest[i].val, "-") {
			if valueOpts[rest[i].val] {
				i++
			}
			i++
		}
		c.joinedText(rest[min(i, len(rest)):], argvW, sc, depth, ViaShellText)
	case "script", "su":
		if base == "script" {
			// util-linux script: script [options] [file] [-- command]. It
			// finds the separator before reading its options
			// (scriptCommandStarts), and joins the words after it with
			// spaces for $SHELL -c.
			for _, k := range scriptCommandStarts(rest) {
				if k < len(rest) && c.handOn(rest[k:]) {
					if text, ok := c.literalText(rest[k:], " ", argvW, sc, ViaShellText); ok {
						c.exactShellTextArg(arg{val: text, literal: true}, sc, depth, ViaShellText)
					}
				}
			}
		}
		for i, a := range rest {
			// -c alone or in a cluster (script -qc, su -lc).
			isC := a.val == "-c" || a.val == "--command" ||
				a.literal && len(a.val) > 2 && a.val[0] == '-' && a.val[1] != '-' && strings.HasSuffix(a.val, "c")
			// script hands -c text to sh as written, in the same
			// environment. su runs it as another user, su - with a
			// cleared environment: help off.
			text := arg{}
			switch {
			case isC && i+1 < len(rest):
				text = rest[i+1]
			case strings.HasPrefix(a.val, "--command="):
				text = arg{val: strings.TrimPrefix(a.val, "--command="), literal: a.literal}
			default:
				continue
			}
			if base == "script" {
				c.exactShellTextArg(text, sc, depth, ViaShellText)
			} else {
				c.shellTextArg(text, sc, depth, ViaShellText)
			}
			if at := bsdScriptCommand(rest); base != "script" || at == 0 || i < at {
				return
			}
			// A -c among the words BSD script runs as the command (cp -c)
			// is that command's: read the command too.
			break
		}
		if base == "script" {
			// BSD script: script [options] [file [command ...]].
			if at := bsdScriptCommand(rest); at > 0 && c.handOn(rest[at:]) {
				c.dispatch(rest[at:], nil, sc, depth, via, nil)
			}
		}
	case "tmux":
		for i, a := range rest {
			switch a.val {
			case "new-session", "new", "new-window", "neww", "split-window", "splitw", "respawn-pane", "respawn-window", "run-shell", "run":
				var cmd []arg
				for j := i + 1; j < len(rest); j++ {
					v := rest[j].val
					if strings.HasPrefix(v, "-") && rest[j].literal {
						if strings.ContainsAny(v[1:], "stncFeEwxyl") && len(v) == 2 {
							j++
						}
						continue
					}
					cmd = rest[j:]
					break
				}
				c.joinedText(cmd, argvW, sc, depth, ViaShellText)
				return
			case "send-keys", "send":
				var cmd []arg
				for j := i + 1; j < len(rest); j++ {
					v := rest[j].val
					if v == "-t" || v == "-N" {
						j++
						continue
					}
					if strings.HasPrefix(v, "-") && rest[j].literal {
						continue
					}
					if v == "Enter" || v == "C-m" {
						continue
					}
					cmd = append(cmd, rest[j])
				}
				c.joinedText(cmd, argvW, sc, depth, ViaShellText)
				return
			}
		}
	case "at", "batch":
		c.stdinText(in, dialectBash, argvW, c.child(sc), depth)
	}
}

// joinedText re-parses words as one shell text a new process runs (watch,
// tmux send-keys, git submodule foreach), read with the given via.
func (c *classifier) joinedText(cmd []arg, argvW []string, sc *scope, depth int, via string) {
	text, ok := c.literalText(cmd, " ", argvW, sc, via)
	if !ok {
		return
	}
	// tmux, git submodule foreach and watch don't all join their words
	// with a space and hand the result to sh (tmux runs several words
	// directly, send-keys types them), so the text is approximate.
	c.classifyText(text, dialectBash, c.child(sc), depth+1, via)
}

// literalText joins words into one text with sep. It reports false for no
// words, and for a word only known at run time, which it records as
// unresolved with the whole catalog.
func (c *classifier) literalText(words []arg, sep string, argvW []string, sc *scope, via string) (string, bool) {
	if len(words) == 0 {
		return "", false
	}
	parts := make([]string, 0, len(words))
	for _, a := range words {
		if !a.literal {
			c.unresolved(ReasonNonLiteralText, c.catalog(), argvW, sc, via)
			return "", false
		}
		parts = append(parts, a.val)
	}
	return strings.Join(parts, sep), true
}

// cpLinks reports whether a cp's arguments ask for links in place of
// copies: hard links (-l, --link or an abbreviation of it down to --l) or
// symbolic ones (-s, --symbolic-link or an abbreviation of it down to --sy,
// the shortest no other cp option shares), alone or among combined short
// options (-al, -rs; what follows a t is -t's directory), anywhere before a
// -- (GNU cp reads options after its operands too). The new names then lead
// to the sources, so a later write through one writes the source, and the
// sources count as written, as ln's do. A non-literal argument before a --
// may expand to -l, so it counts as one.
func cpLinks(rest []arg) bool {
	for _, a := range rest {
		if !a.literal {
			return true
		}
		switch {
		case a.val == "--":
			return false
		case strings.HasPrefix(a.val, "--"):
			name, _, _ := strings.Cut(a.val, "=")
			if len(name) >= 3 && strings.HasPrefix("--link", name) || len(name) >= 4 && strings.HasPrefix("--symbolic-link", name) {
				return true
			}
		case strings.HasPrefix(a.val, "-"):
			if flags, _, _ := strings.Cut(a.val[1:], "t"); strings.ContainsAny(flags, "ls") {
				return true
			}
		}
	}
	return false
}

// writer records the literal targets of a write-capable command. Every
// target goes to writes; a target whose content the command produces is a
// content write too (tee, dd of=, and a cp, install, mv or ln whose
// source is content the line made: see contentSource).
func (c *classifier) writer(base string, rest []arg, sc *scope, via string) {
	if name, ok := gnuWriterNames[base]; ok {
		base = name
	}
	var operands []arg
	// The options of a cp, install, mv or ln aren't here: readCopyOption
	// reads them.
	valueOpts := map[string]bool{}
	switch base {
	case "truncate":
		valueOpts = opts("-s", "--size", "-r", "--reference")
	case "chown", "chmod", "chgrp":
		valueOpts = opts("--reference")
	case "touch":
		// touch creates an operand that doesn't exist and changes the times
		// of one that does; either is a write.
		valueOpts = opts("-r", "--reference", "-t", "-d", "--date", "-A")
	case "shred":
		valueOpts = opts("-n", "--iterations", "-s", "--size", "--random-source")
	}
	target, targetSet, targetLit := "", false, false
	// link is a cp that makes hard links (-l, --link, or -l among combined
	// short options such as -al): its sources then share their inode with
	// the destination, so a later write through the link writes the
	// source, and the sources count as written, as ln's do.
	link := base == "cp" && cpLinks(rest)
	// write records one written operand: a literal one as a write target
	// (and content, for tee and dd), one with a ~ prefix that can't be
	// expanded as unresolved. Content written through a directory known
	// only at run time counts by its file name.
	write := func(o arg, content bool) {
		switch {
		case o.tilde:
			c.tildeUnresolved(sc, via)
		case !o.literal:
			if content && !o.glob && o.baseLit {
				c.noteContentBase(o.base, via)
			}
		case content:
			c.addContentWrite(o.val, sc, via)
		default:
			c.addWrite(o.val, sc, via)
		}
	}
	copies := base == "cp" || base == "install" || base == "mv" || base == "ln"
	modes := base == "chmod" || base == "chown" || base == "chgrp"
	// late are the target directories named after an operand. GNU reads the
	// option there; a BSD command, or POSIXLY_CORRECT, reads the word as one
	// more operand and still writes the last one. So the directory counts as
	// written and the operands are read as they would be without it. The full
	// --target-directory is read as the option wherever it is.
	var late []arg
	// last is the command's last word when an option after an operand takes
	// it as its value: for the same commands it is the destination.
	var last *arg
	// at are the places in rest of the operands.
	var at []int
	// referenced is whether a --reference was read already.
	ended, referenced := false, false
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		if (copies || modes) && !ended && a.literal && a.val == "--" {
			ended = true
			continue
		}
		option := !ended && a.literal && strings.HasPrefix(a.val, "-") && a.val != "-"
		if copies && option {
			o := readCopyOption(base, a.val)
			dir := arg{val: o.dir, literal: true}
			if o.target && !o.attached {
				if i+1 < len(rest) {
					dir = rest[i+1]
				} else {
					o.target = false
				}
			}
			name, _, _ := strings.Cut(a.val, "=")
			switch {
			case o.target && len(operands) > 0 && name != "--target-directory":
				write(dir, false)
				late = append(late, dir)
			case o.target:
				write(dir, false)
				target, targetSet, targetLit = dir.val, true, dir.literal
				if !o.attached {
					i++
				}
				continue
			case o.value && o.whole && (len(operands) == 0 || strings.HasPrefix(a.val, "--")):
				// A short option after an operand isn't read here: it and
				// its value stay operands.
				i++
				if len(operands) > 0 && i == len(rest)-1 {
					last = &rest[i]
					write(*last, false)
				}
				continue
			case o.value && len(operands) == 0 && i+1 < len(rest) && strings.HasPrefix(rest[i+1].val, "-"):
				// The next word is this option's value, not an option. One
				// that doesn't look like an option is left as an operand.
				i++
				continue
			}
		}
		if option && (len(operands) == 0 || strings.HasPrefix(a.val, "--")) {
			// An abbreviated --reference takes the next word only before the
			// first operand: after it a BSD command reads both as files. And
			// only the first one does: a value that becomes no word or several
			// when the line runs moves the ones after it.
			reference := modes && isReference(a.val)
			if valueOpts[a.val] || reference && !referenced && len(operands) == 0 {
				i++
			}
			referenced = referenced || reference
			continue
		}
		operands, at = append(operands, a), append(at, i)
	}
	// other are the operands of a copy, move or link where GNU, which reads
	// options wherever they stand, has others than those above.
	var other []arg
	if copies {
		if g, dir := gnuOperands(base, rest); dir == nil && !slices.Equal(g, at) {
			for _, i := range g {
				other = append(other, rest[i])
			}
		}
	}
	switch base {
	case "tee":
		for _, o := range operands {
			write(o, true)
		}
	case "mv", "rm", "rmdir", "ln", "link", "unlink", "truncate", "touch", "shred":
		prev, fate := c.removing, c.fate
		c.removing = base == "rm" || base == "rmdir" || base == "unlink"
		c.fate.Deleted = base == "rm" && takesFolders(rest)
		var to string
		var from []int
		if base == "mv" {
			to, from = moveDest(rest)
		}
		for i, o := range operands {
			c.fate.MovedTo = ""
			if slices.Contains(from, at[i]) {
				c.fate.MovedTo = to
			}
			write(o, false)
		}
		c.removing, c.fate = prev, fate
	case "cp", "install":
		if link {
			for _, o := range operands {
				write(o, false)
			}
			break
		}
		if !targetSet && len(operands) > 0 {
			prev := c.ownName
			c.ownName = c.ownCopy && base == "cp" && copiesOwnName(rest, operands) && len(late) == 0 && last == nil
			write(operands[len(operands)-1], false)
			c.ownName = prev
		}
		if i := gnuDest(base, rest); i >= 0 && (targetSet || len(at) == 0 || i != at[len(at)-1]) {
			write(rest[i], false)
		}
	case "chmod", "chown", "chgrp":
		// The first operand is the mode or owner, unless an option gives it.
		if !modeInOption(base, rest) && len(operands) > 0 {
			operands = operands[1:]
		}
		for _, o := range operands {
			write(o, false)
		}
	case "dd":
		for _, o := range operands {
			if v, ok := strings.CutPrefix(o.val, "of="); ok {
				// The file name of of="$D"/s.sh is known, its directory
				// isn't: base and baseLit are the word's own.
				write(arg{val: v, literal: o.literal, tilde: o.tilde, glob: o.glob, base: o.base, baseLit: o.baseLit && strings.Contains(v, "/")}, true)
			}
		}
	}
	if copies {
		trees := copiesTrees(base, rest)
		c.copiedContent(base, operands, target, targetSet, targetLit, trees, sc, via)
		for _, dir := range late {
			c.copiedContent(base, operands, dir.val, true, dir.literal, trees, sc, via)
		}
		if last != nil {
			c.copiedContent(base, append(slices.Clone(operands), *last), "", false, false, trees, sc, via)
		}
		if other != nil {
			c.copiedContent(base, other, "", false, false, trees, sc, via)
		}
	}
}

// gnuOperands returns the places in rest of the operands of a cp, install, mv
// or ln as GNU reads them: an option is one wherever it stands before a --,
// and takes its value with it. dir is the target directory an option names, the
// last one, or nil. A BSD command, or POSIXLY_CORRECT, stops reading options at the
// first operand, so writer reads the words that way too.
func gnuOperands(base string, rest []arg) (at []int, dir *arg) {
	for i := 0; i < len(rest); i++ {
		word, _, runTime := strings.Cut(rest[i].val, NonLiteral)
		if word == "--" && !runTime {
			for i++; i < len(rest); i++ {
				at = append(at, i)
			}
			break
		}
		if !strings.HasPrefix(word, "-") || word == "-" && !runTime {
			at = append(at, i)
			continue
		}
		o := readCopyOption(base, word)
		switch {
		case !o.target:
		case runTime || !o.attached && i+1 >= len(rest):
			dir = &runtimeArg
		case o.attached:
			dir = &arg{val: o.dir, literal: true}
		default:
			dir = &rest[i+1]
		}
		// What follows the letter in the same word is the value (-m"$M").
		if !runTime && (o.value || o.target && !o.attached) {
			i++
		}
	}
	return at, dir
}

// gnuDest is the place in rest of the operand a GNU cp or install writes, or
// -1 when an option names the directory, or when a cp has one operand only,
// which is its source. It is the one reader of that place: writer, the glob
// readers (homeGlobs, pwdWrites) and Command.Dest all ask it.
func gnuDest(base string, rest []arg) int {
	if name, ok := gnuWriterNames[base]; ok {
		base = name
	}
	if base != "cp" && base != "install" {
		return -1
	}
	at, dir := gnuOperands(base, rest)
	if dir != nil || len(at) == 0 || base == "cp" && len(at) == 1 && rest[at[0]].literal {
		return -1
	}
	return at[len(at)-1]
}

// copyDest is Command.Dest for argv.
func copyDest(argv []arg) int {
	if len(argv) < 2 || !argv[0].literal {
		return 0
	}
	return gnuDest(foldName(path.Base(argv[0].val)), argv[1:]) + 1
}

// isReference reports whether word is --reference or an abbreviation of it,
// without a value.
func isReference(word string) bool {
	return len(word) >= len("--ref") && strings.HasPrefix("--reference", word)
}

// modeInOption reports whether an option of a chmod, chown or chgrp stands for
// the operand that says what to set, so every operand is a file: --reference
// or an abbreviation of it, and for chmod a mode that starts with a dash
// (-x, -w, -rwx) or macOS's -N, -E, -I or -i, before or after the files and
// after a -- too.
func modeInOption(base string, rest []arg) bool {
	for _, a := range rest {
		name, _, _ := strings.Cut(a.val, "=")
		switch {
		case strings.HasPrefix(name, "--"):
			if isReference(name) {
				return true
			}
		case base == "chmod" && strings.HasPrefix(a.val, "-"):
			if strings.ContainsAny(a.val, "rwxXstugoa,+=01234567NEIi"+NonLiteral) {
				return true
			}
		}
	}
	return false
}

// copiesOwnName reports whether a probed cp, given rest and its operands,
// copies the match alone into a directory under its own name: cp {} out/{/}
// or cp -r {} out/{/}, and not with --parents, which writes the match's
// whole path there. It checks the probe; parallelLine.ownCopy checks the
// command as written, which tells {} from {.}.
func copiesOwnName(rest, operands []arg) bool {
	if len(operands) != 2 || !operands[0].literal || operands[0].val != findMatch ||
		!operands[1].literal || path.Base(operands[1].val) != nameMatch || strings.HasSuffix(operands[1].val, "/") {
		return false
	}
	for _, a := range rest {
		if !a.literal || strings.HasPrefix(a.val, "--pa") {
			return false
		}
	}
	return true
}

// copyOption is what one option word of a cp, install, mv or ln says about
// its target directory.
type copyOption struct {
	// target: the word names the target directory, in dir when attached,
	// else in the next word.
	target, attached bool
	dir              string
	// value: the word ends with another option whose value is the next word.
	value bool
	// whole: the word is that option alone, by its full name (-S, --suffix),
	// not in a group, abbreviated, or an option only a BSD command has.
	whole bool
}

// copyValueOptions are the options of each command that copies, moves or
// links that take a value, beside -t and --target-directory, which all four
// have. short are the single letters of GNU's command, bsd letters only BSD's
// gives a value (its install has more, -D and -T, which GNU's has without
// one), long the long names that need one (--backup's is optional). The same
// letter differs by command: -g is install's group, but a cp or mv that has it
// (--progress) gives it no value. Only readCopyOption reads this.
var copyValueOptions = map[string]struct {
	short, bsd string
	long       []string
}{
	"cp":      {short: "S", long: []string{"--no-preserve", "--sparse", "--suffix"}},
	"mv":      {short: "S", long: []string{"--suffix"}},
	"install": {short: "Smog", bsd: "BfM", long: []string{"--group", "--mode", "--owner", "--strip-program", "--suffix"}},
	"ln":      {short: "S", long: []string{"--suffix"}},
}

// copyLongOptions are the long options of each GNU command that copies,
// moves or links, without --help and --version, and the --progress uutils'
// cp and mv add. All of them are listed, the ones that take no value too,
// since an abbreviation is read against every name the command has.
var copyLongOptions = map[string][]string{
	"cp":      {"--archive", "--attributes-only", "--backup", "--context", "--copy-contents", "--debug", "--dereference", "--force", "--interactive", "--keep-directory-symlink", "--link", "--no-clobber", "--no-dereference", "--no-preserve", "--no-target-directory", "--one-file-system", "--parents", "--path", "--preserve", "--progress", "--recursive", "--reflink", "--remove-destination", "--sparse", "--strip-trailing-slashes", "--suffix", "--symbolic-link", "--target-directory", "--update", "--verbose"},
	"mv":      {"--backup", "--context", "--debug", "--exchange", "--force", "--interactive", "--no-clobber", "--no-copy", "--no-target-directory", "--progress", "--strip-trailing-slashes", "--suffix", "--target-directory", "--update", "--verbose"},
	"install": {"--backup", "--compare", "--context", "--debug", "--directory", "--group", "--mode", "--no-target-directory", "--owner", "--preserve-context", "--preserve-timestamps", "--strip", "--strip-program", "--suffix", "--target-directory", "--verbose"},
	"ln":      {"--backup", "--directory", "--force", "--interactive", "--logical", "--no-dereference", "--no-target-directory", "--physical", "--relative", "--suffix", "--symbolic", "--target-directory", "--verbose"},
}

// copyLongOption is the long option of base that name, a word starting with
// --, stands for, as getopt_long reads it: the option with exactly that name
// (--strip, though --strip-program starts with it), else the only one name is
// the start of. It is "" for a name that fits none or several; the command
// stops at such a word, so nothing after it is taken for its value.
func copyLongOption(base, name string) string {
	found := ""
	for _, l := range copyLongOptions[base] {
		switch {
		case l == name:
			return l
		case !strings.HasPrefix(l, name):
		case found != "":
			found = "several"
		default:
			found = l
		}
	}
	if found == "several" {
		return ""
	}
	return found
}

// readCopyOption reads one option word of base, a cp, install, mv or ln:
// --target-directory or an abbreviation of it (copyLongOption), or a t in a
// group of short options, whose value is the rest of the word or the next one
// (-rt DIR, -ftDIR). An option before the t that takes a value takes the rest
// of the group, so the t is part of that value (-St).
func readCopyOption(base, word string) copyOption {
	valued := copyValueOptions[base]
	if strings.HasPrefix(word, "--") {
		name, v, attached := strings.Cut(word, "=")
		full := copyLongOption(base, name)
		if full == "--target-directory" {
			return copyOption{target: true, attached: attached, dir: v}
		}
		return copyOption{value: !attached && slices.Contains(valued.long, full), whole: name == full}
	}
	for k := 1; k < len(word); k++ {
		if word[k] == 't' {
			v := word[k+1:]
			return copyOption{target: true, attached: v != "", dir: v}
		}
		short := strings.IndexByte(valued.short, word[k]) >= 0
		if short || strings.IndexByte(valued.bsd, word[k]) >= 0 {
			return copyOption{value: k == len(word)-1, whole: short && len(word) == 2}
		}
	}
	return copyOption{}
}

// copiedContent records the destinations of a cp, install, mv or ln whose
// source is content the line made (contentSource). A destination may be a
// directory, so both the named path and the source's name inside it are
// recorded: cp a d; bash d/a. A source the line didn't write holds content
// that was already there, which the line didn't create, unless the
// destination is a listed script's name (ontoListed) or the copy may put
// one under it (intoListed; trees is copiesTrees).
func (c *classifier) copiedContent(base string, operands []arg, target string, targetSet, targetLit, trees bool, sc *scope, via string) {
	sources, dest, destLit := operands, target, targetLit
	if !targetSet {
		switch {
		case len(operands) >= 2:
			sources = operands[:len(operands)-1]
			last := operands[len(operands)-1]
			dest, destLit = last.val, last.literal
			c.ontoListed(last, sc, via)
		case len(operands) == 1 && base == "ln":
			// ln with one operand links it into the current directory.
			dest, destLit = ".", true
		default:
			return
		}
	}
	if !destLit {
		c.intoRunTime(sources, trees, sc)
		return
	}
	if dest == "" {
		return
	}
	c.intoListed(sources, dest, trees, false, sc, via)
	for _, s := range sources {
		if !c.contentSource(s, sc) {
			continue
		}
		// The write targets are already in writes; these are noted as
		// content writes only, so the joined name isn't reported as one.
		if !targetSet {
			c.noteContent(dest, sc, via)
		}
		if s.baseLit && s.base != "" {
			c.noteContent(path.Join(dest, s.base), sc, via)
		} else if s.literal {
			c.noteContent(path.Join(dest, path.Base(s.val)), sc, via)
		}
	}
}

// ontoListed records a destination of a cp, install, mv, ln or rsync that
// names a listed script as content the line made, whatever the source: a
// session holding the script's authority runs that name with no further
// check, and the file now holds another's content (cp x merge.sh; sh
// merge.sh). A destination in a directory known only at run time counts
// by its file name. An unlisted name keeps the source's content, which was
// there before the line ran.
func (c *classifier) ontoListed(dest arg, sc *scope, via string) {
	switch {
	case dest.tilde:
	case dest.literal:
		if dest.val != "" && c.scripts[foldName(path.Base(path.Clean(dest.val)))] {
			c.noteContent(dest.val, sc, via)
		}
	case !dest.glob && dest.baseLit:
		if c.scripts[foldName(dest.base)] {
			c.noteContentBase(dest.base, via)
		}
	}
}

// contentSource reports a cp, install, mv or ln source whose content the
// line made or may have made: a file it wrote before this point, a process
// substitution, a descriptor or standard input, or a name only known at
// run time once the line has written some file, which it may name.
func (c *classifier) contentSource(s arg, sc *scope) bool {
	switch {
	case s.procSubst:
		return true
	case !s.literal:
		return c.madeContent
	case s.val == "/dev/stdin" || isFdPath(s.val):
		return true
	}
	return c.contentWritten(s.val, sc)
}

func (c *classifier) addWrite(p string, sc *scope, via string) {
	if p == "" {
		return
	}
	if sc != nil && sc.sourced != "" && !path.IsAbs(p) {
		// A sourced file, eval text, a trap or a function may have moved
		// the shell anywhere (cd ~/.claude), so a relative target names a
		// file nobody knows.
		c.addOp(Operation{Kind: Unresolved, CouldBe: []Kind{GateWrite}, Reason: sc.sourced, Dir: sc.dirOrEmpty(), Via: via})
	}
	dir := sc.dirOrEmpty()
	own := c.probing && c.ownName
	if xp, ok := c.xpats[p]; ok && !c.probing {
		// Under EXTENDED_GLOB the word is a pattern (.claude/settings.json~x
		// is .claude/settings.json): the shell writes what it matches.
		c.redirectGlobs = append(c.redirectGlobs, WriteTarget{Path: mustMatch(xp), Dir: dir, Via: via, Fate: c.fate})
	}
	c.writes = push(c.writes, WriteTarget{Path: p, Dir: dir, Via: via, Removes: c.removing, Fate: c.fate, elsewhere: c.probing && sc.elsewhere, ownName: own})
	if phys, ok := c.physDirs[dir]; ok && dir != "" && !path.IsAbs(p) {
		c.writes = append(c.writes, WriteTarget{Path: p, Dir: phys, Via: via, Removes: c.removing, Fate: c.fate, ownName: own})
	}
	c.addHomeAt(p, sc, via)
}

// addContentWrite records a file whose content the line produced. It is a
// write target too.
func (c *classifier) addContentWrite(p string, sc *scope, via string) {
	c.addWrite(p, sc, via)
	c.noteContent(p, sc, via)
}

// noteContent records a file whose content the line produced without
// reporting it as a write target.
func (c *classifier) noteContent(p string, sc *scope, via string) {
	if p == "" {
		return
	}
	c.madeContent = true
	c.indexContent(WriteTarget{Path: p, Dir: sc.dirOrEmpty(), Via: via})
}

// noteContentBase records a file named base, in a directory known only at
// run time ("$D"/base), whose content the line produced: contentWritten
// then matches any path of that file name.
func (c *classifier) noteContentBase(base, via string) {
	if base == "" || base == "." || base == ".." {
		return
	}
	c.madeContent = true
	c.indexContent(WriteTarget{Path: base, Via: via})
}

// gofmt rewrites its operands in place under -w; without it, it only
// prints. Its flags are Go's: one or two dashes, a value attached with = or
// in the next word (-r, -cpuprofile), no clusters, and the first word that
// isn't a flag ends them. -cpuprofile writes the file it names. A word known
// only at run time might be -w, so the literal operands then count as
// written. An operand known only at run time is left out, as rm's is
// (writer), and a probe counts it.
func (c *classifier) gofmt(rest []arg, sc *scope, via string) {
	write, maybe := false, false
	// globs: glob words among the flags, whose files -w, or a run-time word
	// that may be -w (maybeFlag), rewrites. A glob that could itself expand
	// to -w (gofmt -l *) doesn't make its own files written: a file named
	// -w is too unlikely to refuse every gofmt -l of a glob for.
	maybeFlag := false
	var globs []arg
	i := 0
	for ; i < len(rest); i++ {
		a := rest[i]
		if !a.literal {
			maybe = true
			if a.glob && !a.tilde {
				globs = append(globs, a)
			} else {
				maybeFlag = true
			}
			continue
		}
		if a.val == "--" {
			i++
			break
		}
		if !strings.HasPrefix(a.val, "-") || a.val == "-" {
			break
		}
		name, val, attached := strings.Cut(strings.TrimLeft(a.val, "-"), "=")
		switch name {
		case "w":
			write = !attached || val != "false" && val != "0" && val != "f" && val != "F" && val != "FALSE" && val != "False"
		case "r":
			if !attached {
				i++
			}
		case "cpuprofile":
			if attached {
				c.addContentWrite(val, sc, via)
			} else if i+1 < len(rest) {
				if rest[i+1].literal {
					c.addContentWrite(rest[i+1].val, sc, via)
				}
				i++
			}
		}
	}
	if !write && !maybe {
		return
	}
	// An operand known only at run time isn't a target, as for rm "$f" (see
	// writer); a glob one is a pattern the gate expands.
	for _, o := range rest[min(i, len(rest)):] {
		if o.literal {
			c.addWrite(o.val, sc, via)
		} else {
			c.addEditGlob(o, sc, via)
		}
	}
	if write || maybeFlag {
		for _, g := range globs {
			c.addEditGlob(g, sc, via)
		}
	}
}

// sed: -i, and BSD sed's -I, make its file operands write targets, a glob
// among them a pattern the gate expands (addEditWrite); a glob in a
// script's place may expand to the script and files after it. BSD sed's -i
// and -I take the next word as the backup suffix, which only moves the
// script and the files later, so reading the word as GNU sed does counts
// every file BSD sed edits. A script holding the e command or the e flag
// runs shell text and is unresolved.
func (c *classifier) sed(rest []arg, argvW []string, sc *scope, via string) {
	inPlace := false
	var scripts []arg
	var files []arg
	haveScriptOpt := false
	var scriptFiles []arg // -f and --file operands; arg{} when missing
	next := func(i int) arg {
		if i < len(rest) {
			return rest[i]
		}
		return arg{}
	}
	options := true // before a -- that ends them
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		v := a.val
		switch {
		case !options:
			if !haveScriptOpt && len(scripts) == 0 {
				scripts = append(scripts, a)
			} else {
				files = append(files, a)
			}
		case a.literal && v == "--":
			options = false
		case a.literal && strings.HasPrefix(v, "--"):
			_, val, attached := strings.Cut(v, "=")
			switch sedLongOpt(v) {
			case "":
				// No option, or an ambiguous prefix: sed refuses the
				// line, but which words it would read isn't known.
				c.unresolved(ReasonUnmodelled, c.catalog(), argvW, sc, via)
				return
			case "expression":
				if attached {
					scripts = append(scripts, arg{val: val, literal: true})
				} else if i+1 < len(rest) {
					scripts = append(scripts, rest[i+1])
					i++
				}
				haveScriptOpt = true
			case "file":
				haveScriptOpt = true
				if attached {
					scriptFiles = append(scriptFiles, arg{val: val, literal: true})
				} else {
					scriptFiles = append(scriptFiles, next(i+1))
					i++
				}
			case "line-length":
				if !attached {
					i++
				}
			case "in-place":
				inPlace = true
			}
		case a.literal && len(v) > 2 && v[0] == '-' && v[1] != '-':
			// A cluster of short options (-ne, -eSCRIPT, -i.bak): -e, -f
			// and -l take the rest of the word or the next one, and -i
			// takes the rest as its backup suffix.
		letters:
			for k := 1; k < len(v); k++ {
				attached := v[k+1:]
				switch v[k] {
				case 'i', 'I':
					if v[k] == 'I' && !readEditGlobs {
						continue
					}
					inPlace = true
					break letters
				case 'e':
					if attached != "" {
						scripts = append(scripts, arg{val: attached, literal: true})
					} else if i+1 < len(rest) {
						scripts = append(scripts, rest[i+1])
						i++
					}
					haveScriptOpt = true
					break letters
				case 'f', 'l':
					if v[k] == 'f' {
						haveScriptOpt = true
						if attached != "" {
							scriptFiles = append(scriptFiles, arg{val: attached, literal: true})
						} else {
							scriptFiles = append(scriptFiles, next(i+1))
						}
					}
					if attached == "" {
						i++
					}
					break letters
				}
			}
		case a.literal && (v == "-i" || v == "-I" && readEditGlobs):
			inPlace = true
			if i+1 < len(rest) && rest[i+1].val == "" {
				i++
			}
		case a.literal && v == "-e":
			if i+1 < len(rest) {
				scripts = append(scripts, rest[i+1])
				haveScriptOpt = true
				i++
			}
		case a.literal && v == "-f":
			haveScriptOpt = true
			scriptFiles = append(scriptFiles, next(i+1))
			i++
		case a.literal && strings.HasPrefix(v, "-") && v != "-":
		default:
			if !haveScriptOpt && len(scripts) == 0 {
				scripts = append(scripts, a)
			} else {
				files = append(files, a)
			}
		}
	}
	for _, s := range scripts {
		if !s.literal && !sedInnerGlob(s) || sedRunsShell(s.val) {
			c.unresolved(ReasonSedExec, c.catalog(), argvW, sc, via)
			break
		}
	}
	if readSedWrites {
		for _, s := range scripts {
			c.sedScriptWrites(s, sc, via)
		}
		// A script file listed in [gate.scripts] is read as running that
		// script, by the rule a shell's script operand is (listedScript);
		// any other is unresolved, as is a listed one the line writes
		// (scriptWritten, the shell operand's check).
		// Each operation carries the whole argv, so a line of many -f words
		// records the unresolved one once and each listed script once:
		// recording one per word costs the line's length times its words.
		var listed map[string]bool
		unresolved := false
		for _, f := range scriptFiles {
			b, how, ok := c.listedScript(f, via)
			if ok && !listed[b+"\x00"+how] {
				if listed == nil {
					listed = map[string]bool{}
				}
				listed[b+"\x00"+how] = true
				c.addOp(Operation{Kind: Script, Script: b, Argv: argvW, Dir: sc.dirOrEmpty(), Via: how})
			}
			if !unresolved && (!ok || c.scriptWritten(f, sc)) {
				unresolved = true
				c.unresolved(ReasonSedScriptFile, c.catalog(), argvW, sc, via)
			}
		}
	}
	if inPlace {
		for _, f := range files {
			c.addEditWrite(f, sc, via)
		}
		for _, s := range scripts {
			c.addEditGlob(s, sc, via)
		}
	}
}

// readSedWrites turns on reading the files a sed script's w commands and w
// flags write, with or without -i (sedScriptWrites), and a script read from
// a file (-f, --file) as unresolved, since it can hold either kind of
// command, unless [gate.scripts] lists it. It is a variable only so the differential test can read lines as
// they were read before.
var readSedWrites = true

// sedScriptWrites records the files script s's w commands and w flags write.
// In a literal script a name is the file sed writes. In an unquoted glob
// word a name holding glob characters is a glob: the word the shell passes
// is a file name matching it, so the name sed writes matches the pattern
// too (or is the pattern itself, when nothing matches in bash). A name
// holding text known only at run time is left to the unresolved script.
func (c *classifier) sedScriptWrites(s arg, sc *scope, via string) {
	if s.val == "" {
		return
	}
	_, names := sedScript(s.val)
	for _, name := range names {
		switch {
		case strings.Contains(name, NonLiteral):
		case !s.literal && strings.ContainsAny(name, "*?["):
			c.redirectGlobs = append(c.redirectGlobs, WriteTarget{Path: name, Dir: sc.dirOrEmpty(), Via: pickVia(via, s.via)})
		default:
			c.addContentWrite(name, sc, pickVia(via, s.via))
		}
	}
}

// sedInnerGlob reports an unquoted sed script whose glob characters all sit
// between two slashes, as in sed s/^/  / or sed -n /^x/p under zsh's
// EXTENDED_GLOB. Matching no file, the script runs as written (bash) or
// the command doesn't run (zsh). A match puts a file name between those
// slashes, inside the same regular expression or replacement, since a name
// holds no slash; the commands and flags outside stay as written, so
// sedRunsShell reads the written text. A ** or a ( can match across
// slashes, and a qualifier changes what the word becomes, so they aren't
// read this way.
func sedInnerGlob(s arg) bool {
	if !s.glob || s.hasQual || strings.Contains(s.val, NonLiteral) ||
		strings.Contains(s.val, "**") || strings.ContainsAny(s.val, "(~") {
		return false
	}
	first := strings.IndexByte(s.val, '/')
	last := strings.LastIndexByte(s.val, '/')
	if first < 0 || first == last {
		return false
	}
	return !strings.ContainsAny(s.val[:first], "*?[^") && !strings.ContainsAny(s.val[last+1:], "*?[^")
}

// sedRunsShell reports a GNU sed script that holds the e command or a
// substitution with the e flag (sedScript).
func sedRunsShell(script string) bool {
	runs, _ := sedScript(script)
	return runs
}

// sedScript reads a sed script command by command. runs reports the e
// command or a substitution with the e flag; writes are the file names the
// w and W commands and the s command's w flag write. A ; or newline inside
// a regex, a replacement or a y's lists doesn't end the command:
// s/a;b/date/e is one substitution with the e flag. sed refuses a script
// with an unterminated s or y before it runs any of it, so the rest reads
// as running nothing (sed s/^/  / splits into s/^/ and /). GNU sed opens
// each w file as it reads the script, though, so a w ahead of the error
// still writes, and the names read before it are kept.
func sedScript(script string) (runs bool, writes []string) {
	t := script
	for {
		t = sedSkipAddress(strings.TrimLeft(t, " \t\n;"))
		if t == "" {
			return runs, writes
		}
		cmd := t[0]
		t = t[1:]
		switch cmd {
		case 'e':
			runs = true
			t = sedRestOfLine(t)
		case 's', 'y':
			if t == "" {
				return runs, writes
			}
			delim := t[0]
			t = t[1:]
			for part := 0; part < 2; part++ {
				end := sedDelimited(t, delim)
				if end < 0 {
					return runs, writes
				}
				t = t[end+1:]
			}
			if cmd == 'y' {
				continue
			}
			// The flags run to the end of the command; w takes the rest
			// of the line as a file name.
			k := strings.IndexAny(t, ";\n}w")
			flags := t
			if k >= 0 {
				flags = t[:k]
			}
			if strings.ContainsRune(flags, 'e') {
				runs = true
			}
			if k < 0 {
				return runs, writes
			}
			if t[k] == 'w' {
				var name string
				name, t = sedFileName(t[k+1:])
				if name != "" {
					writes = append(writes, name)
				}
			} else {
				t = t[k:]
			}
		case 'w', 'W':
			var name string
			name, t = sedFileName(t)
			if name != "" {
				writes = append(writes, name)
			}
		case 'a', 'i', 'c', 'r', 'R', ':', 'b', 't', 'T', '#':
			// Text, a file to read or a label: the rest of the line (a
			// label, after :, b, t or T, also ends at ;).
			if cmd == ':' || cmd == 'b' || cmd == 't' || cmd == 'T' {
				if k := strings.IndexAny(t, ";\n"); k >= 0 {
					t = t[k:]
					continue
				}
				return runs, writes
			}
			t = sedRestOfLine(t)
		default:
			// A command with no argument, or a number (l 5, q 1, Q, L):
			// the next ; or newline ends it.
			if k := strings.IndexAny(t, ";\n}"); k >= 0 {
				t = t[k:]
				if t[0] == '}' {
					t = t[1:]
				}
				continue
			}
			return runs, writes
		}
	}
}

// sedFileName reads the file name of a w or W command or a w flag: the rest
// of the line after leading blanks, a ; or } included. It returns the name
// and the script from the end of its line.
func sedFileName(t string) (name, rest string) {
	t = strings.TrimLeft(t, " \t")
	if k := strings.IndexByte(t, '\n'); k >= 0 {
		return t[:k], t[k:]
	}
	return t, ""
}

// sedDelimited returns the index of the first unescaped delim in t, or -1.
func sedDelimited(t string, delim byte) int {
	for k := 0; k < len(t); k++ {
		if t[k] == '\\' {
			k++
			continue
		}
		if t[k] == delim {
			return k
		}
	}
	return -1
}

// sedRestOfLine skips to the next line of a sed script.
func sedRestOfLine(t string) string {
	if k := strings.IndexByte(t, '\n'); k >= 0 {
		return t[k:]
	}
	return ""
}

// sedLongOpts are GNU sed's long options; true marks one that takes a value
// (in-place's is optional and only attached). getopt_long takes any
// unambiguous prefix of a name.
var sedLongOpts = map[string]bool{
	"expression": true, "file": true, "line-length": true, "in-place": false, "quiet": false,
	"silent": false, "debug": false, "posix": false, "regexp-extended": false, "separate": false,
	"sandbox": false, "unbuffered": false, "null-data": false, "zero-terminated": false,
	"follow-symlinks": false, "binary": false, "help": false, "version": false,
}

// sedLongOpt resolves a --name or --name=value word to the option it names,
// or "" when it names none or more than one.
func sedLongOpt(v string) string {
	name, _, _ := strings.Cut(strings.TrimPrefix(v, "--"), "=")
	if _, ok := sedLongOpts[name]; ok {
		return name
	}
	found := ""
	for o := range sedLongOpts {
		if name != "" && strings.HasPrefix(o, name) {
			if found != "" {
				return ""
			}
			found = o
		}
	}
	return found
}

// sedSkipAddress strips a sed command's address and the braces and ! around
// it: line numbers, $, first~step, addr,+N, a /regex/ or \cregexc with its
// I or M flags, and a second address after a comma. It also strips the
// blanks, newlines and ;s between them, until none of these is left, so the
// command on the line after a block's opening line is read as a command,
// however many opening lines come first.
func sedSkipAddress(t string) string {
	for {
		t = strings.TrimLeft(t, "0123456789,$!~+ \t\n;{}")
		var delim byte
		switch {
		case strings.HasPrefix(t, "/"):
			delim, t = '/', t[1:]
		case len(t) >= 2 && t[0] == '\\':
			delim, t = t[1], t[2:]
		default:
			return t
		}
		end := -1
		for k := 0; k < len(t); k++ {
			if t[k] == '\\' {
				k++
				continue
			}
			if t[k] == delim {
				end = k
				break
			}
		}
		if end < 0 {
			return "" // an unterminated regex: sed refuses the script
		}
		t = strings.TrimLeft(t[end+1:], "IM")
	}
}

// execSlots reads the options of known programs that take a string they run.
// execSlotPrograms maps each program with an option that runs a string to
// the row execSlots reads it by: the vi family shares vim's, for one.
var execSlotPrograms = map[string]string{
	"tar": "tar", "gtar": "tar", "bsdtar": "tar", "rsync": "rsync", "openrsync": "rsync", "rsync.samba": "rsync", "rg": "rg",
	"vim": "vim", "vi": "vim", "nvim": "vim", "ex": "vim", "view": "vim", "vimdiff": "vim",
	"rvim": "vim", "rview": "vim", "gvim": "vim", "evim": "vim", "nvi": "vim",
	"gdb": "gdb", "lldb": "gdb", "sqlite3": "sqlite3", "emacs": "emacs",
	"less": "less", "more": "less", "man": "man",
}

// Debugger options that take a value, from lldb's and gdb's manuals. gdb
// takes its long options with one dash or two; they're listed with one.
var (
	lldbValueOpts = opts("-a", "-c", "-f", "-n", "-p", "-o", "-O", "-k", "-K", "-s", "-S", "-l", "-R",
		"--arch", "--core", "--file", "--attach-name", "--attach-pid", "--one-line",
		"--one-line-before-file", "--one-line-on-crash", "--source", "--source-before-file",
		"--source-on-crash", "--script-language", "--repl-language", "--capture-path")
	gdbValueOpts = opts("-ex", "-iex", "-eval-command", "-init-eval-command", "-x", "-ix", "-command",
		"-init-command", "-p", "-pid", "-c", "-core", "-cd", "-d", "-directory", "-s", "-symbols",
		"-e", "-exec", "-se", "-b", "-l", "-D", "-data-directory", "-i", "-interpreter", "-tty")
)

// Debugger options whose value is a command the debugger runs at start-up,
// from lldb's and gdb's manuals (gdb's with one dash). Such a command can
// give the program other arguments (setsProgramArgs). Files of commands
// (lldb's -s, -S, -K and --source options, gdb's -x, -ix and -command)
// aren't read.
var (
	lldbCommandOpts = opts("-o", "-O", "-k", "--one-line", "--one-line-before-file", "--one-line-on-crash")
	gdbCommandOpts  = opts("-ex", "-iex", "-eval-command", "-init-eval-command")
)

// setsProgramArgs reports whether a debugger command, as lldb or gdb reads
// it at start-up, may set the arguments the program is started with: run,
// r, start or starti with words after it, lldb's process launch with words
// after it, lldb's settings on target.run-args other than show and list,
// and gdb's set args. Leading and doubled spaces are skipped, and the
// prefixes lldb accepts for process, launch and settings count. Other
// commands, bare run among them, leave the arguments as given.
func setsProgramArgs(cmd string) bool {
	f := strings.Fields(cmd)
	if len(f) < 2 {
		return false
	}
	switch f[0] {
	case "r", "ru", "run", "start", "starti":
		return true
	case "set":
		if len(f[1]) >= 2 && strings.HasPrefix("args", f[1]) {
			return true
		}
	}
	if len(f[0]) >= 3 && strings.HasPrefix("process", f[0]) && strings.HasPrefix("launch", f[1]) {
		return len(f) > 2
	}
	if len(f[0]) >= 3 && strings.HasPrefix("settings", f[0]) && !strings.HasPrefix("show", f[1]) && !strings.HasPrefix("list", f[1]) {
		return strings.Contains(cmd, "run-args")
	}
	return false
}

// debuggerShellTextOpts are the options, as written, whose value execSlots
// reads as shell text when it starts with shell, ! or platform shell.
var debuggerShellTextOpts = opts("-ex", "-iex", "-o", "--one-line", "-O", "-k", "--one-line-before-file", "--one-line-on-crash")

// debuggerShellText returns the shell text a debugger command runs: the
// rest once platform shell, shell and ! are trimmed in turn.
func debuggerShellText(cmd string) (string, bool) {
	if !strings.HasPrefix(cmd, "shell ") && !strings.HasPrefix(cmd, "!") && !strings.HasPrefix(cmd, "platform shell ") {
		return "", false
	}
	return strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(cmd, "platform shell "), "shell "), "!"), true
}

// debugged returns the program, with its arguments, that lldb or gdb would
// start. For lldb that is the file -f names, else the first operand, with
// every later operand and every word after -- as its arguments (an argument
// starting with - has to follow --). For gdb it is the words after --args,
// else the file -e, -exec or -se names, else the first operand alone (gdb
// takes a second as a core file or a process id).
//
// unknown says the program may get other arguments: a start-up command
// that sets them (setsProgramArgs), judged by its value in any form its
// option is written in, or a word it can't read after the program. A word
// it can't read before the program ends the search with no program.
func debugged(base string, rest []arg) (prog []arg, unknown bool) {
	values, files, commands := lldbValueOpts, opts("-f", "--file"), lldbCommandOpts
	if base == "gdb" {
		values, files, commands = gdbValueOpts, opts("-e", "-exec", "-se"), gdbCommandOpts
	}
	var file, operands []arg
	found := func() []arg {
		if file != nil {
			return append(file, operands...)
		}
		return operands
	}
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		if !a.literal {
			return found(), unknown || len(found()) > 0
		}
		v := a.val
		if base == "gdb" && strings.HasPrefix(v, "--") && len(v) > 2 {
			v = v[1:]
		}
		switch {
		case v == "--" && base == "lldb":
			return append(found(), rest[i+1:]...), unknown
		case v == "--":
			if file == nil && i+1 < len(rest) {
				return rest[i+1 : i+2], unknown
			}
			return file, unknown
		case v == "-args" && base == "gdb":
			return rest[i+1:], unknown
		case !strings.HasPrefix(v, "-") || v == "-":
			if base == "lldb" {
				operands = append(operands, a)
				continue
			}
			if file != nil {
				return file, unknown
			}
			return rest[i : i+1], unknown
		}
		name, val, eq := strings.Cut(v, "=")
		if base == "lldb" && !strings.HasPrefix(v, "--") && len(v) > 2 {
			// A cluster: -bx, -oq, -f./app. A letter that takes a value
			// takes the rest of the word, or the next word.
			for j := 1; j < len(v); j++ {
				if values["-"+v[j:j+1]] {
					name, val, eq = "-"+v[j:j+1], v[j+1:], j+1 < len(v)
					break
				}
			}
		}
		if !values[name] {
			continue
		}
		if !eq {
			if i+1 >= len(rest) {
				return found(), unknown
			}
			i++
			val = rest[i].val
			if !rest[i].literal {
				return found(), true
			}
		}
		if commands[name] && setsProgramArgs(val) {
			unknown = true
		}
		if files[name] {
			file = []arg{{val: val, literal: true}}
		}
	}
	return found(), unknown
}

func (c *classifier) execSlots(base string, rest []arg, sc *scope, depth int, via string) {
	text := func(a arg) {
		c.shellTextArg(a, sc, depth, ViaExecSlot)
	}
	for i := 0; i < len(rest); i++ {
		v := rest[i].val
		next := func() (arg, bool) {
			if i+1 < len(rest) {
				return rest[i+1], true
			}
			return arg{}, false
		}
		val := func(prefix string) (arg, bool) {
			if strings.HasPrefix(v, prefix+"=") {
				return arg{val: strings.TrimPrefix(v, prefix+"="), literal: rest[i].literal}, true
			}
			if v == prefix {
				return next()
			}
			return arg{}, false
		}
		switch base {
		case "tar", "gtar", "bsdtar":
			for _, p := range []string{"--to-command", "-I", "--use-compress-program", "--checkpoint-action", "--info-script", "--new-volume-script", "-F"} {
				if a, ok := val(p); ok {
					if p == "--checkpoint-action" {
						if strings.HasPrefix(a.val, "exec=") {
							text(arg{val: strings.TrimPrefix(a.val, "exec="), literal: a.literal})
						}
					} else {
						text(a)
					}
				}
			}
		case "rsync":
			// rsyncWrites reads rsync's shell text with its options.
		case "rg":
			if a, ok := val("--pre"); ok {
				text(a)
			}
		case "vim", "vi", "nvim":
			if v == "-c" || v == "--cmd" {
				if a, ok := next(); ok {
					c.vimCommand(a, sc, depth)
				}
			} else if strings.HasPrefix(v, "+") && len(v) > 1 {
				c.vimCommand(arg{val: v[1:], literal: rest[i].literal}, sc, depth)
			}
		case "gdb", "lldb":
			if debuggerShellTextOpts[v] {
				if a, ok := next(); ok {
					if s, shell := debuggerShellText(a.val); shell {
						text(arg{val: s, literal: a.literal})
					} else if !a.literal {
						c.unresolved(ReasonNonLiteralText, c.catalog(), nil, sc, ViaExecSlot)
					}
				}
			}
		case "sqlite3":
			if strings.HasPrefix(v, ".shell ") || strings.HasPrefix(v, ".system ") {
				text(arg{val: strings.SplitN(v, " ", 2)[1], literal: rest[i].literal})
			}
			if v == "-cmd" {
				if a, ok := next(); ok && (strings.HasPrefix(a.val, ".shell ") || strings.HasPrefix(a.val, ".system ")) {
					text(arg{val: strings.SplitN(a.val, " ", 2)[1], literal: a.literal})
				}
			}
		case "less":
			// +cmd runs a less command at start-up, and less's ! command
			// runs the rest of its line as shell text.
			if strings.HasPrefix(v, "+") {
				if !rest[i].literal {
					c.unresolved(ReasonNonLiteralText, c.catalog(), nil, sc, ViaExecSlot)
				} else if _, cmd, ok := strings.Cut(v, "!"); ok {
					text(arg{val: cmd, literal: true})
				}
			}
		case "man":
			if a, ok := val("--pager"); ok {
				text(a)
			} else if v == "-P" {
				if a, ok := next(); ok {
					text(a)
				}
			} else if strings.HasPrefix(v, "-P") {
				text(arg{val: v[2:], literal: rest[i].literal})
			}
		case "emacs":
			if v == "--eval" || v == "-eval" {
				if a, ok := next(); ok && (strings.Contains(a.val, "shell-command") || strings.Contains(a.val, "call-process") || !a.literal) {
					c.unresolved(ReasonInterpreter, c.catalog(), nil, sc, ViaExecSlot)
				}
			}
		}
	}
}

// vimCommand reads an ex command: :!cmd and :r !cmd run shell text.
func (c *classifier) vimCommand(a arg, sc *scope, depth int) {
	v := strings.TrimLeft(a.val, ": ")
	if idx := strings.Index(v, "!"); idx >= 0 {
		prefix := strings.TrimSpace(v[:idx])
		if prefix == "" || prefix == "r" || prefix == "read" || prefix == "w" || prefix == "write" || strings.HasSuffix(prefix, "%") || prefix == "silent" || prefix == "exe" {
			c.shellTextArg(arg{val: v[idx+1:], literal: a.literal}, sc, depth, ViaExecSlot)
			return
		}
	}
	if strings.HasPrefix(v, "terminal") || strings.HasPrefix(v, "term ") || strings.HasPrefix(v, "call system") || strings.HasPrefix(v, "call jobstart") {
		c.unresolved(ReasonInterpreter, c.catalog(), nil, sc, ViaExecSlot)
	}
	if !a.literal {
		c.unresolved(ReasonNonLiteralText, c.catalog(), nil, sc, ViaExecSlot)
	}
}

// ghPhrases are the gh operation phrases the catch-all looks for in an
// unknown command's own first words.
var ghPhrases = [][2]string{
	{"pr", "merge"}, {"pr", "close"}, {"issue", "close"}, {"issue", "transfer"},
	{"release", "create"}, {"workflow", "run"}, {"repo", "delete"},
}

// catchAll backs the wrapper tables: an unknown command whose separate argv
// words name a gated program followed by that program's operation words is
// unresolved, as is one whose own first words are a gh operation phrase.
// Whole words only: a quoted string that mentions gh pr merge stays data.
func (c *classifier) catchAll(argv []arg, argvW []string, sc *scope, via string) {
	set := map[Kind]bool{}
	if len(argv) >= 3 {
		for _, p := range ghPhrases {
			if argv[1].val == p[0] && argv[2].val == p[1] {
				for _, k := range c.probe(append([]arg{{val: "gh", literal: true}}, argv[1:]...), sc) {
					set[k] = true
				}
			}
		}
		if argv[1].val == "api" {
			for _, k := range c.probe(append([]arg{{val: "gh", literal: true}}, argv[1:]...), sc) {
				set[k] = true
			}
		}
	}
	for i := 1; i < len(argv); i++ {
		a := argv[i]
		if !a.literal {
			continue
		}
		b := foldName(path.Base(a.val))
		if b == "gh" || b == "git" {
			for _, k := range c.probe(argv[i:], sc) {
				set[k] = true
			}
		}
		if c.scripts[b] {
			set[Script] = true
		}
	}
	if len(set) > 0 {
		c.unresolved(ReasonCatchAll, sortedKinds(set), argvW, sc, via)
	}
}

// probe classifies argv in a throw-away classifier and returns every kind it
// found, resolved or could-be.
func (c *classifier) probe(argv []arg, sc *scope) []Kind {
	sub := run(c.opts, c, func(sub *classifier) {
		// An unknown program may run its words with the help flag
		// dropped or moved: help off.
		sub.noHelp = true
		sub.dispatch(argv, nil, sub.copy(sc), MaxDepth, "", nil)
	})
	c.absorb(sub)
	set := map[Kind]bool{}
	for _, op := range sub.ops {
		if op.Kind == Unresolved {
			if op.Reason == ReasonGhExtension || op.Reason == ReasonGitSubcommand {
				continue
			}
			for _, k := range op.CouldBe {
				set[k] = true
			}
		} else {
			set[op.Kind] = true
		}
	}
	if len(sub.refs) > 0 {
		set[TagPush] = true
	}
	return sortedKinds(set)
}
