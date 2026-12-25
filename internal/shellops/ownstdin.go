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

// execInput is the standard input the commands after statement s read when
// s may change the shell's own, given in, what s read: nil when s leaves it
// as it is.
//
// A bare exec with an input redirect on standard input (bareExecStdin)
// makes that redirect's text the shell's input, as stmtStdin reads it with
// nothing fed in. Text known in full (a here-string, a literal
// here-document, /dev/null, <&-) is then what the later commands read. Only
// when no redirect of the exec's, on any descriptor, can fail
// (execCantFail), which leaves closes alone, is it all they read. Any
// other redirect may fail, and bash outside POSIX mode then skips the whole
// exec and leaves the input as it was, so otherwise they read what was left
// of in as well (joined). <&0 changes nothing.
//
// When s runs such an exec elsewhere in this shell (execsStdin), in a body
// or a function it calls, the exec may not run, or may run after a command
// read some of the input, so they read what was left of in and text the
// walker can't know.
//
// The result is marked as a body's input (stdin.body): it is the shell's
// own input, which a command's input redirect replaces.
//
// pre is bareExecInput's answer for s, taken before s was walked: the
// exec's redirects expand in the scope as it stood then.
func (c *classifier) execInput(s *syntax.Stmt, pre, in *stdin) *stdin {
	if pre != nil {
		return pre
	}
	if s == nil || s.Background || s.Coprocess {
		return nil
	}
	if c.execsStdin(s) {
		return fromBody(c.withLeft(in, &stdin{literal: false}))
	}
	return nil
}

// bareExecInput is execInput's answer when s is a bare exec on standard
// input, read in the scope sc as it stands before s is walked, and nil
// otherwise.
func (c *classifier) bareExecInput(s *syntax.Stmt, sc *scope, in *stdin) *stdin {
	if s == nil || s.Background || s.Coprocess {
		return nil
	}
	rs := bareExecStdin(s)
	if len(rs) == 0 {
		return nil
	}
	e := *s
	e.Redirs = rs
	next := c.stmtStdin(&e, sc, nil)
	if next == nil {
		return nil
	}
	if !next.literal || !execCantFail(s) {
		next = c.withLeft(in, next)
	}
	return fromBody(next)
}

// orNone is in, or nil when in is empty text known in full (exec <&-, or a
// here-string of nothing): the later commands read nothing, as with no
// input, and a function they call isn't walked again for it.
func (in *stdin) orNone() *stdin {
	if in.literal && in.text == "" && len(in.findPaths) == 0 {
		return nil
	}
	return in
}

// withLeft is next joined after what was left of in (restOf).
func (c *classifier) withLeft(in, next *stdin) *stdin {
	if in == nil {
		return next
	}
	return c.joinInputs([]*stdin{restOf(in), next})
}

// cmdWord is w's text as the shell reads it when w is literal (quotes and
// backslashes removed: \exec and 'exec' are exec), and "" otherwise.
func cmdWord(w *syntax.Word) string {
	if len(w.Parts) == 1 {
		if l, ok := w.Parts[0].(*syntax.Lit); ok && !strings.Contains(l.Value, `\`) {
			return l.Value
		}
	}
	var b strings.Builder
	for _, p := range w.Parts {
		switch x := p.(type) {
		case *syntax.Lit:
			t, _ := unescapeUnquoted(x.Value)
			b.WriteString(t)
		case *syntax.SglQuoted:
			if x.Dollar {
				return ""
			}
			b.WriteString(x.Value)
		case *syntax.DblQuoted:
			for _, q := range x.Parts {
				l, ok := q.(*syntax.Lit)
				if !ok {
					return ""
				}
				b.WriteString(unescapeDouble(l.Value))
			}
		default:
			return ""
		}
	}
	return b.String()
}

// execCantFail reports whether no redirect of s can fail: each is a close
// (<&-, >&-) on the default descriptor or one of 0 to 9. Every other
// redirect may fail, and outside POSIX mode the shell then skips the whole
// exec:
//   - opening a file, /dev/null included, needs a free descriptor, which
//     ulimit -n can leave none of;
//   - a here-document or here-string is a temporary file under bash 3.2,
//     under any bash for a document past the pipe buffer and under zsh, so
//     an unwritable TMPDIR, which the line can set, makes it fail;
//   - duplicating a descriptor fails when it isn't open;
//   - a named descriptor ({fd}) fails when the name is readonly ({UID},
//     {BASH_VERSINFO}) or, on a close, when its value isn't a number;
//   - a descriptor of two or more digits may be past the limit.
func execCantFail(s *syntax.Stmt) bool {
	for _, r := range s.Redirs {
		if r.N != nil && (len(r.N.Value) != 1 || r.N.Value[0] < '0' || r.N.Value[0] > '9') {
			return false
		}
		switch r.Op {
		case syntax.DplIn, syntax.DplOut:
			if r.Word == nil || r.Word.Lit() != "-" {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// bareExecStdin is the redirects on standard input of s when s is a bare
// exec (after any command or builtin, with any assignments, spelled \exec or
// quoted, with or without --), whose redirects stay on the shell itself,
// and nil otherwise. A number counts when it is 0 (0, 00): one of two or
// more digits opens another descriptor in bash, and in zsh and dash makes
// exec run a command of that name, after which nothing runs.
func bareExecStdin(s *syntax.Stmt) []*syntax.Redirect {
	call, ok := s.Cmd.(*syntax.CallExpr)
	if !ok || len(s.Redirs) == 0 {
		return nil
	}
	args := call.Args
	if len(args) > 0 && cmdWord(args[len(args)-1]) == "--" {
		args = args[:len(args)-1]
	}
	if len(args) == 0 || cmdWord(args[len(args)-1]) != "exec" {
		return nil
	}
	for _, a := range args[:len(args)-1] {
		if w := cmdWord(a); w != "command" && w != "builtin" {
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
	// set holds calls while the scan is built, once it has a few.
	set map[string]bool
}

const maxExecCalls = 256

func (e *execScan) addCall(name string) {
	if e.many {
		return
	}
	if e.set == nil && len(e.calls) >= 8 {
		e.set = make(map[string]bool, 2*len(e.calls))
		for _, n := range e.calls {
			e.set[n] = true
		}
	}
	if e.set != nil {
		if e.set[name] {
			return
		}
	} else {
		for _, n := range e.calls {
			if n == name {
				return
			}
		}
	}
	if len(e.calls) == maxExecCalls {
		e.many, e.calls, e.set = true, nil, nil
		return
	}
	e.calls = append(e.calls, name)
	if e.set != nil {
		e.set[name] = true
	}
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
		case cmdWord(cmd.Args[0]) == "eval":
			e.add(c.evalScan(cmd.Args[1:]))
		case cmdWord(cmd.Args[0]) != "":
			e.addCall(cmdWord(cmd.Args[0]))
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
	e.set = nil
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

// splitNumberWords rewrites f as zsh, dash, ash, posh and mksh read it.
// They take one digit before a redirect, so a number of two or more digits
// there is a word of the command, in its place among the words, and the
// redirect is on its operator's own descriptor: cat 10<<<x is cat 10 <<<x,
// and echo hi 01> f is echo hi 01 > f. A statement of redirects alone with
// such a number calls it: 10<<<x is the call 10 <<<x, which runs a function
// named 10 when one is defined. Only those two statements are rewritten,
// not a compound command's redirects; f is changed in place, and
// splitNumberWords reports whether anything was. A statement of redirects
// alone without such a number is left with an empty call (Options.emptyCall).
func (c *classifier) splitNumberWords(f *syntax.File) bool {
	changed := false
	syntax.Walk(f, func(n syntax.Node) bool {
		s, ok := n.(*syntax.Stmt)
		if !ok || !splitsNumbers(s) {
			return true
		}
		call, ok := s.Cmd.(*syntax.CallExpr)
		if !ok {
			call = &syntax.CallExpr{}
			s.Cmd = call
		}
		var words []*syntax.Word
		for i, r := range s.Redirs {
			if r.N == nil || len(r.N.Value) < 2 || strings.Trim(r.N.Value, "0123456789") != "" {
				continue
			}
			lit := *r.N
			words = append(words, &syntax.Word{Parts: []syntax.WordPart{&lit}})
			bare := *r
			bare.N = nil
			s.Redirs[i] = &bare
		}
		if len(words) == 0 {
			if len(call.Args) == 0 && len(call.Assigns) == 0 && c.opts.emptyCall != nil {
				*c.opts.emptyCall = true
			}
			return true
		}
		changed = true
		args := make([]*syntax.Word, 0, len(call.Args)+len(words))
		i := 0
		for _, a := range call.Args {
			for i < len(words) && words[i].Pos().Offset() < a.Pos().Offset() {
				args = append(args, words[i])
				i++
			}
			args = append(args, a)
		}
		call.Args = append(args, words[i:]...)
		return true
	})
	return changed
}

// hasNumberWord reports whether splitNumberWords would change f.
func hasNumberWord(f *syntax.File) bool {
	found := false
	syntax.Walk(f, func(n syntax.Node) bool {
		if found {
			return false
		}
		if s, ok := n.(*syntax.Stmt); ok && splitsNumbers(s) {
			for _, r := range s.Redirs {
				if r.N != nil && len(r.N.Value) >= 2 && strings.Trim(r.N.Value, "0123456789") == "" {
					found = true
					return false
				}
			}
		}
		return true
	})
	return found
}

// execsStdin reports whether running s may run a bare exec on standard
// input in this shell (execScan), in its own syntax or in the body of a
// function it calls as the functions stand now (execGraph). It looks only
// at s's own scan and the bodies its calls name, so it costs no steps: the
// work it stands on was charged when each body was added to the graph.
//
// A function's body is walked where it is defined, and eval text where it
// runs, so a body that holds such an exec has had it walked (seen) before
// any call can reach it. Until then no call can run one, and the bindings
// made wait in pending, to be added in order once one has been.
func (c *classifier) execsStdin(s *syntax.Stmt) bool {
	e := c.execScanOf(s)
	if e.runs {
		return true
	}
	if len(e.calls) == 0 && !e.many || !c.exec.seen {
		return false
	}
	if !c.flushExec() {
		return false
	}
	c.noteExecMarks(len(c.exec.marked))
	for _, name := range e.calls {
		body := c.funcBodies[name]
		c.consultFunc(name, body)
		if body != nil && c.exec.marked[body] {
			return true
		}
	}
	return e.many && len(c.exec.marked) > 0
}

// execGraph marks the function bodies that may run a bare exec on standard
// input in the shell that calls them: their own syntax holds one (execScan),
// or a function they call names a marked body. A mark is never taken back:
// a name bound to a marked body once may have made a caller marked that a
// later binding would leave unmarked, which reads that caller's calls as
// exec ones, the stricter reading. Each body is scanned once, at its first
// binding, and that is charged to the step budget, one step for the body
// and one for each call it names, which pays for every mark and edge it
// adds. A body that calls more than maxExecCalls names stands for one that
// calls every function (many).
type execGraph struct {
	seen    bool
	pending []execEdge
	marked  map[*syntax.Stmt]bool
	scanned map[*syntax.Stmt]bool
	// names holds the names each body has been bound to; callers the
	// bodies whose syntax calls each name, and sent how many of them a
	// marked body bound to the name has marked.
	names   map[*syntax.Stmt][]string
	named   map[execEdge]bool
	callers map[string][]*syntax.Stmt
	sent    map[string]int
	many    []*syntax.Stmt
}

type execEdge struct {
	name string
	body *syntax.Stmt
}

// noteBinding records that name now holds body, for execGraph: in the graph
// once the walk has seen a bare exec on standard input, and in pending until
// then. It reports false when the step budget is spent, and the walk has
// tripped.
func (c *classifier) noteBinding(name string, body *syntax.Stmt) bool {
	if body == nil {
		return true
	}
	if !c.exec.seen {
		c.exec.pending = append(c.exec.pending, execEdge{name, body})
		return true
	}
	return c.flushExec() && c.bindExec(name, body)
}

// flushExec adds the pending bindings to the graph, in the order they were
// made.
func (c *classifier) flushExec() bool {
	for len(c.exec.pending) > 0 {
		p := c.exec.pending[0]
		c.exec.pending = c.exec.pending[1:]
		if !c.bindExec(p.name, p.body) {
			c.exec.pending = nil
			return false
		}
	}
	c.exec.pending = nil
	return true
}

// bindExec adds to execGraph that name holds body, and marks what that
// makes reach an exec. It reports false when the step budget is spent.
func (c *classifier) bindExec(name string, body *syntax.Stmt) bool {
	g := &c.exec
	if g.marked == nil {
		g.marked, g.scanned, g.names, g.named = map[*syntax.Stmt]bool{}, map[*syntax.Stmt]bool{}, map[*syntax.Stmt][]string{}, map[execEdge]bool{}
		g.callers, g.sent = map[string][]*syntax.Stmt{}, map[string]int{}
	}
	if k := (execEdge{name, body}); !g.named[k] {
		g.named[k] = true
		g.names[body] = append(g.names[body], name)
	}
	e := c.execScanOf(body)
	if !g.scanned[body] {
		if !c.charge(1 + len(e.calls)) {
			return false
		}
		g.scanned[body] = true
		for _, n := range e.calls {
			g.callers[n] = append(g.callers[n], body)
		}
		if e.many {
			g.many = append(g.many, body)
		}
	}
	reaches := e.runs || (e.many && len(g.marked) > 0)
	for _, n := range e.calls {
		if b := c.funcBodies[n]; b != nil && g.marked[b] {
			reaches = true
			break
		}
	}
	var work []*syntax.Stmt
	if reaches && !g.marked[body] {
		work = append(work, body)
	}
	if g.marked[body] {
		work = g.send(name, work)
	}
	for len(work) > 0 {
		b := work[len(work)-1]
		work = work[:len(work)-1]
		if g.marked[b] {
			continue
		}
		if len(g.marked) == 0 {
			work = append(work, g.many...)
		}
		g.marked[b] = true
		for _, n := range g.names[b] {
			if c.funcBodies[n] == b {
				work = g.send(n, work)
			}
		}
	}
	return true
}

// send adds to work the callers of name that no marked body bound to it has
// marked yet.
func (g *execGraph) send(name string, work []*syntax.Stmt) []*syntax.Stmt {
	cs := g.callers[name]
	work = append(work, cs[g.sent[name]:]...)
	g.sent[name] = len(cs)
	return work
}

// splitsNumbers reports whether splitNumberWords reads s's redirect numbers
// as words: s is a simple command, or redirects alone.
func splitsNumbers(s *syntax.Stmt) bool {
	switch s.Cmd.(type) {
	case nil, *syntax.CallExpr:
		return true
	}
	return false
}

// fdIs reports whether a redirect's number n names descriptor fd: n's value
// with any leading zeros dropped (01 and 001 are 1, as bash and POSIX read
// them), or def when there is no number.
func fdIs(n *syntax.Lit, def, fd string) bool {
	if n == nil {
		return def == fd
	}
	v := n.Value
	if v == "" || strings.Trim(v, "0123456789") != "" {
		return v == fd
	}
	v = strings.TrimLeft(v, "0")
	if v == "" {
		v = "0"
	}
	return v == fd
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
