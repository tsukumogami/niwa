package shellops

import (
	"slices"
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
// here-document or here-string gives its text, a file (< or <>) or another
// descriptor (<&N) text the walker can't know, <&- nothing, and <&0 leaves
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

// execInput is the standard input the commands after statement s read when
// s may change the shell's own, given in, what s read: nil when s leaves it
// as it is.
//
// A bare exec with an input redirect on standard input (bareExecStdin)
// makes that redirect's text the shell's input, as stmtStdin reads it with
// nothing fed in. Text known in full (a here-string, a literal
// here-document, <&-) is then what the later commands read. A file or
// descriptor may fail to open, which leaves the input as it was, so they
// read what was left of in as well (joined). <&0 changes nothing.
//
// When s runs such an exec elsewhere in this shell (execsStdin), in a body
// or a function it calls, the exec may not run, or may run after a command
// read some of the input, so they read what was left of in and text the
// walker can't know.
//
// The result is marked as a body's input (stdin.body): it is the shell's
// own input, which a command's input redirect replaces.
func (c *classifier) execInput(s *syntax.Stmt, sc *scope, in *stdin) *stdin {
	if s == nil || s.Background || s.Coprocess {
		return nil
	}
	if rs := bareExecStdin(s); len(rs) > 0 {
		e := *s
		e.Redirs = rs
		next := c.stmtStdin(&e, sc, nil)
		if next == nil {
			return nil
		}
		if !next.literal {
			next = c.withLeft(in, next)
		}
		return fromBody(next)
	}
	if c.execsStdin(s) {
		return fromBody(c.withLeft(in, &stdin{literal: false}))
	}
	return nil
}

// withLeft is next joined after what was left of in (restOf).
func (c *classifier) withLeft(in, next *stdin) *stdin {
	if in == nil {
		return next
	}
	return c.joinInputs([]*stdin{restOf(in), next})
}

// bareExecStdin is the redirects on standard input of s when s is a bare
// exec (after any command or builtin, with any assignments), whose
// redirects stay on the shell itself, and nil otherwise. A number counts
// when it is 0 (0, 00): one of two or more digits opens another descriptor
// in bash, and in zsh and dash makes exec run a command of that name, after
// which nothing runs.
func bareExecStdin(s *syntax.Stmt) []*syntax.Redirect {
	call, ok := s.Cmd.(*syntax.CallExpr)
	if !ok || len(call.Args) == 0 || len(s.Redirs) == 0 || call.Args[len(call.Args)-1].Lit() != "exec" {
		return nil
	}
	for _, a := range call.Args[:len(call.Args)-1] {
		if w := a.Lit(); w != "command" && w != "builtin" {
			return nil
		}
	}
	var rs []*syntax.Redirect
	for _, r := range s.Redirs {
		if r.N != nil && (r.N.Value == "" || strings.Trim(r.N.Value, "0") != "") {
			continue
		}
		switch r.Op {
		case syntax.DplIn:
			if r.Word == nil || r.Word.Lit() != "0" {
				rs = append(rs, r)
			}
		case syntax.RdrIn, syntax.RdrInOut, syntax.Hdoc, syntax.DashHdoc, syntax.WordHdoc:
			rs = append(rs, r)
		}
	}
	return rs
}

// execScan is what a statement runs in the shell it runs in, read from its
// syntax alone (execScanOf): whether that holds a bare exec on standard
// input (bareExecStdin) or eval text naming exec, and the names of the
// commands it runs, any of which may be a function whose body holds one.
// Past maxExecCalls names, many stands for every function. A subshell, a
// substitution, a background job, a coprocess and a pipeline's commands
// but the last run in a process of their own (zsh runs the last in this
// shell), and defining a function runs nothing.
type execScan struct {
	runs  bool
	many  bool
	calls []string
}

const maxExecCalls = 64

func (e *execScan) addCall(name string) {
	if e.many {
		return
	}
	for _, n := range e.calls {
		if n == name {
			return
		}
	}
	if len(e.calls) == maxExecCalls {
		e.many, e.calls = true, nil
		return
	}
	e.calls = append(e.calls, name)
}

func (e *execScan) add(x *execScan) {
	e.runs = e.runs || x.runs
	if x.many {
		e.many, e.calls = true, nil
	}
	for _, n := range x.calls {
		e.addCall(n)
	}
}

var noExecScan = &execScan{}

// execScanOf is s's execScan, worked out once for each statement: a
// statement takes its nested ones' from the memo, so a list nested deep
// costs its length, not its length times its depth, and the scans of a
// line together cost the size of its syntax, which MaxInput bounds. So
// they aren't charged to the step budget, which the walk of the same
// statements charges.
func (c *classifier) execScanOf(s *syntax.Stmt) *execScan {
	if s == nil || s.Background || s.Coprocess {
		return noExecScan
	}
	if e := c.execScans[s]; e != nil {
		return e
	}
	e := &execScan{}
	list := func(ss []*syntax.Stmt) {
		for _, x := range ss {
			e.add(c.execScanOf(x))
		}
	}
	switch cmd := s.Cmd.(type) {
	case *syntax.CallExpr:
		switch {
		case len(bareExecStdin(s)) > 0:
			e.runs = true
		case len(cmd.Args) == 0:
		case cmd.Args[0].Lit() == "eval":
			e.add(c.evalScan(cmd.Args[1:]))
		case cmd.Args[0].Lit() != "":
			e.addCall(cmd.Args[0].Lit())
		}
	case *syntax.Block:
		list(cmd.Stmts)
	case *syntax.IfClause:
		for cl := cmd; cl != nil; cl = cl.Else {
			list(cl.Cond)
			list(cl.Then)
		}
	case *syntax.WhileClause:
		list(cmd.Cond)
		list(cmd.Do)
	case *syntax.ForClause:
		list(cmd.Do)
	case *syntax.RepeatClause:
		list(cmd.Do)
	case *syntax.CaseClause:
		for _, it := range cmd.Items {
			list(it.Stmts)
		}
	case *syntax.BinaryCmd:
		if cmd.Op != syntax.Pipe && cmd.Op != syntax.PipeAll {
			e.add(c.execScanOf(cmd.X))
		}
		e.add(c.execScanOf(cmd.Y))
	case *syntax.TimeClause:
		e.add(c.execScanOf(cmd.Stmt))
	}
	if c.execScans == nil {
		c.execScans = map[*syntax.Stmt]*execScan{}
	}
	c.execScans[s] = e
	return e
}

// evalScan is the execScan of the text eval runs, given its words: their
// text joined with spaces, parsed and scanned, when every word is literal.
// Otherwise, or when the text doesn't parse, any word holding the text exec
// counts as running one (mentionsExec).
func (c *classifier) evalScan(args []*syntax.Word) *execScan {
	var b strings.Builder
	literal := true
	for i, a := range args {
		if i > 0 {
			b.WriteByte(' ')
		}
		literal = literal && literalText(a, &b)
	}
	if literal {
		if f, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(b.String()), ""); err == nil {
			e := &execScan{}
			for _, s := range f.Stmts {
				e.add(c.execScanOf(s))
			}
			return e
		}
	}
	for _, a := range args {
		if mentionsExec(a) {
			return &execScan{runs: true}
		}
	}
	return noExecScan
}

// literalText writes w's text to b and reports whether w is literal: plain,
// single-quoted or double-quoted text with no expansion.
func literalText(w *syntax.Word, b *strings.Builder) bool {
	for _, p := range w.Parts {
		switch x := p.(type) {
		case *syntax.Lit:
			b.WriteString(x.Value)
		case *syntax.SglQuoted:
			if x.Dollar {
				return false
			}
			b.WriteString(x.Value)
		case *syntax.DblQuoted:
			for _, q := range x.Parts {
				l, ok := q.(*syntax.Lit)
				if !ok {
					return false
				}
				b.WriteString(l.Value)
			}
		default:
			return false
		}
	}
	return true
}

// mentionsExec reports whether word w holds the text exec anywhere: eval
// text that may run a bare exec.
func mentionsExec(w *syntax.Word) bool {
	found := false
	syntax.Walk(w, func(n syntax.Node) bool {
		switch x := n.(type) {
		case *syntax.Lit:
			found = found || strings.Contains(x.Value, "exec")
		case *syntax.SglQuoted:
			found = found || strings.Contains(x.Value, "exec")
		}
		return !found
	})
	return found
}

// execsStdin reports whether running s may run a bare exec on standard
// input in this shell (execScan), in its own syntax or in the body of a
// function it calls, as the functions stand now. Each function looked at is
// a step, and is looked at once.
//
// A function's body is walked where it is defined, and eval text where it
// runs, so a body that holds such an exec has had it walked (sawExec)
// before any call can reach it: until then no function is looked at. A
// search that finds none finds none in every body it looked at, which holds
// until a function's body changes (funcGen).
func (c *classifier) execsStdin(s *syntax.Stmt) bool {
	e := c.execScanOf(s)
	if e.runs || !c.sawExec || (len(e.calls) == 0 && !e.many) {
		return e.runs
	}
	seen := map[*syntax.Stmt]bool{}
	var reach func(e *execScan) bool
	reach = func(e *execScan) bool {
		if e.runs {
			return true
		}
		found := false
		look := func(name string) {
			body := c.funcBodies[name]
			c.consultFunc(name, body)
			if found || body == nil || seen[body] || c.execNone[body] == c.funcGen+1 || !c.step() {
				return
			}
			seen[body] = true
			found = reach(c.execScanOf(body))
		}
		if e.many {
			names := make([]string, 0, len(c.funcBodies))
			for name := range c.funcBodies {
				names = append(names, name)
			}
			slices.Sort(names)
			for _, name := range names {
				look(name)
			}
			return found
		}
		for _, name := range e.calls {
			look(name)
		}
		return found
	}
	if reach(e) {
		return true
	}
	if c.execNone == nil {
		c.execNone = map[*syntax.Stmt]int{}
	}
	for body := range seen {
		c.execNone[body] = c.funcGen + 1
	}
	return false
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
