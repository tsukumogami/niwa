package shellops

import (
	"fmt"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"mvdan.cc/sh/v3/syntax"
)

// dialect selects which shell grammar a text is parsed in.
type dialect int

const (
	// dialectHost is the top-level command: parsed as zsh and as bash and
	// unioned, since the host shell is zsh on macOS and usually bash on
	// Linux.
	dialectHost dialect = iota
	// dialectBash is bash's grammar for text a shell other than bash runs
	// (sh, dash, ksh and the rest) or one the walker can't name.
	dialectBash
	dialectZsh
	// dialectBashOnly is bash's grammar for text bash itself runs. It
	// differs from dialectBash only in a redirect's number (onStdin).
	dialectBashOnly
)

// classifier holds the state of one Classify call.
type classifier struct {
	opts Options
	// parsers are shared with every sub-call (inherit).
	parsers parsers
	zsh     bool // the walk is in zsh's grammar
	// bash: the walk is in text bash itself parses: dialectBashOnly, or
	// the bash reading of the line or of text the shell around it runs
	// (eval, an alias) while that shell is bash. Only there is a number of
	// two or more digits before a redirect another descriptor (onStdin).
	bash bool
	// probing: the walk is a probe (probeWrites), where a shell's -c text
	// sees its positional parameters bound to the words after it, and a
	// positional parameter nothing binds, or a variable read fills, stands
	// for the matched file.
	probing bool
	// ownCopy, in a probe, says parallel's command as written is a copy of
	// each input under its own name (parallelLine.ownCopy). ownName, while
	// a probe's cp records its destination, says this cp is that copy.
	ownCopy bool
	ownName bool
	// removing, while writer records rm's, rmdir's or unlink's operands,
	// marks each target it records as a removal (WriteTarget.Removes).
	removing bool
	// copyRedefined: text on the line defines or exports a function named
	// cp or gcp (redefinesCopy), so no command parallel runs is taken for
	// that copy.
	copyRedefined bool
	// probeRead are the names read filled in a probe, or that copy the
	// match, each with the scope it was filled in. probeHold counts the
	// statements being walked that may not run, or not in that scope
	// (walkStmt): no assignment inside one ends a copy.
	probeRead map[string]*scope
	probeHold int
	// loopDepth, in a probe of a for loop's body that gives the loop's
	// variable a mark of its own (forItemPaths), counts the loops so probed,
	// this one included; loopName is the variable and loopMark its mark.
	loopDepth          int
	loopName, loopMark string
	// bodyProbe, in forItemPaths' probe of a for loop's body, says $HOME and
	// $PWD are read there as they are in the body itself.
	bodyProbe bool
	// loopWork is what filling in loop items has cost the line so far.
	loopWork *loopWork
	// followsItems: every item of the for loop just read is known, and so is
	// every directory its body moves to (forItemPaths).
	followsItems bool
	// lostRead: the shell text being walked read a positional parameter
	// the walker can't place, so unplacedWrites probes it (shell). lostMay
	// holds the words the parameters may have held (scope.posMay) where
	// such a read was: the probe checks those too.
	lostRead    bool
	lostMay     []arg
	lostMaySeen map[string]bool
	ops         []Operation
	opSeen      map[string]bool
	cmds        []Command
	// reads are Result.Reads.
	reads []Command
	// captured counts the pipes' left sides, substitutions, compound
	// commands with an output redirect and lists after a bare exec with
	// one, that the walk is inside: a command's output there is read by the
	// line (Emits).
	captured int
	// execScans memoizes execScanOf by statement; exec marks the function
	// bodies that may run a bare exec on standard input (execsStdin).
	execScans map[*syntax.Stmt]*execScan
	exec      execGraph
	// funcEmits is the text each defined function's body writes, kept for
	// a call whose output is redirected; curFunc is the key the body being
	// walked collects under, and funcDepth numbers those keys.
	funcEmits map[string]string
	curFunc   string
	funcDepth int
	writes    []WriteTarget
	// fate is the Fate of the operands being recorded in writes.
	fate Fate
	// redirectGlobs are the output redirects whose target is a glob
	// pattern (Result.RedirectGlobs).
	redirectGlobs []WriteTarget
	// xpats maps a literal word to the pattern zsh's EXTENDED_GLOB makes
	// of it (arg.xpat), for addWrite: a write target is also written
	// through that pattern, as a glob target the gate expands.
	xpats map[string]string
	// patternWords are the words Result.PatternWords lists, seenPattern the
	// ones listed already.
	patternWords []PatternWord
	seenPattern  map[PatternWord]bool
	// The content writes are the files whose content the line produced: a
	// redirection, tee, dd of=, an in-place edit, or a cp, install, mv or
	// ln from such a file. writes also holds files the line only touched
	// (chmod, rm, a cp of a file already there); contentWritten reads
	// these, through the maps indexContent builds: contentPaths by
	// absolute path, contentBases by file name, and contentBasesNoDir by
	// file name for a write whose directory isn't known. madeContent says
	// there was one, whether or not the maps hold it.
	madeContent       bool
	contentPaths      map[string]bool
	contentBases      map[string]bool
	contentBasesNoDir map[string]bool
	// listedTrees are directories, as absolute paths, below which the line
	// may have put a file of any listed script's name (an extraction, a
	// checkout of another commit's files, a recursive copy, move or link):
	// listedTreeWritten reads them. listedAny says such a place is in a
	// directory the walker doesn't know, so a listed name anywhere counts.
	// runTimeCopies are the sources a copy, move or link may have put in a
	// directory known only at run time (intoRunTime): a listed name run
	// after one counts unless it is the copied file itself (runTimeCopied).
	listedTrees   map[string]bool
	listedAny     bool
	runTimeCopies []runTimeCopy
	// physDirs gives, for a directory a cd -P reached through a .., the
	// path as written, for the gate to resolve: addWrite records a relative
	// target in both.
	physDirs map[string]string
	refs     []RefTarget
	steps    int
	tripped  bool
	scripts  map[string]bool
	relWF    map[string]bool
	prot     map[string]bool
	ro       map[string]bool
	// ifsSet records that the line may assign IFS somewhere. bash splits an
	// unquoted expansion at IFS characters, so under a changed IFS
	// `X=gh_pr_merge_12; $X` runs gh pr merge 12. Classify then walks the
	// line again with ifsTaint set, under which no unquoted expansion
	// resolves. A second walk is used instead of a flag that takes effect
	// where the assignment is found because a loop body, a function body or
	// a nested text can run an expansion after an IFS assignment that comes
	// later in the text.
	ifsSet   bool
	ifsTaint bool
	// noHelp turns off the shortcuts that read a command asked for its
	// help as running nothing (gh, git). Text that may not be what runs
	// walks with help off: classifyText sets it, and only classifyExact,
	// for text a shell runs as written, leaves it as it was. Every help
	// shortcut must check it, a new one included.
	noHelp bool
	// argv0Given: the command being dispatched is run by exec or env with
	// an option that may give it another name (exec -a).
	argv0Given bool
	// expanded counts the bytes the walk has built so far; the
	// MaxExpansion comment lists what is charged.
	expanded int
	// gitCfgSet records that the line sets a GIT_CONFIG_* variable. A
	// function body runs with the git configuration of its call, which may
	// come after the definition, so Classify then walks the line again with
	// funcCfgUnknown set, under which a function body's git configuration
	// is unknown.
	gitCfgSet      bool
	funcCfgUnknown bool
	// Arithmetic evaluates a variable's value as an expression, and a
	// subscript in it runs a $(...) (v='a[$(cmd)]'; $((v))). Text the
	// line itself writes can carry one; a value from a program's output,
	// read input or the environment is the opaque-program route the
	// design accepts, so only literal text on the line counts. The text
	// can reach the slot from anywhere on the line, at any point a loop or
	// a function call reaches, so the check is made once the walk is done
	// (arithVerdict): arithUses holds every name read in an arithmetic
	// slot, substNames every name the line assigns literal text holding a
	// $( or a backtick, and intNames the names given an integer attribute,
	// under which every assignment is arithmetic.
	arithUses  map[string]bool
	substNames map[string]bool
	ifsNames   map[string]bool       // names assigned text that mentions IFS (settleIFS)
	valueRefs  map[string][]*nameSet // the names each assigned value mentions
	intNames   map[string]bool
	// ifsCalls holds the commands an IFS prefix assignment covered, and
	// funcNames the functions the line defines (settleIFS).
	ifsCalls  map[string]bool
	funcNames map[string]bool
	// bodyCalls holds the command names the body of each function the line
	// defines calls, and funcCallers the bodies calling each name; defining
	// is the body being walked, the innermost (nil outside any).
	// funcReach holds, for each name, the reason a call to it leaves the
	// caller's directory unfollowed: the strongest reason among the bodies
	// it reaches through calls to functions the line defines (funcMoved,
	// addFuncCall, defineFunc). It is kept up to date as the line is
	// walked, so a function defined after the one that calls it counts, at
	// any depth, and a call reads it in constant time.
	bodyCalls   map[bodyKey]*funcBody
	funcCallers map[string][]*funcBody
	funcReach   map[string]string
	defining    *funcBody
	// shiftDefined: the walk read a function named shift, anywhere in the
	// text, a subshell, a function body or a sub-call's text included.
	// shiftFunc: an earlier walk of the line did, so every shift on it
	// leaves the positional parameters unknown (see run).
	shiftDefined bool
	shiftFunc    bool
	// setDefined and setFunc are the same for a function named set: under
	// either no set binds words (setPositional), and a probe, which runs
	// none of the line's functions, still sees the name.
	setDefined bool
	setFunc    bool
	// pipeSetters: pipeChangesPositional's answer for each pipeline.
	pipeSetters map[*syntax.BinaryCmd]bool
	// moverDefined and moverFunc are the same for a function named cd,
	// chdir, pushd or popd: under moverFunc no move sets PWD (movedPWD).
	moverDefined bool
	moverFunc    bool
	declAssoc    bool // assign is reading a declare -A argument
	// firstCalls are the calls that can be a line's First command, one per
	// reading of the line (firstCall); inFirst is set while walkCall is in
	// one of them and no Command has been recorded for it yet.
	firstCalls map[*syntax.CallExpr]bool
	inFirst    bool
	// rewritable is set while the walk dispatches a command GNU parallel
	// runs; every Command recorded then is marked Rewritable.
	rewritable bool
	// xtrace: the line turns set -x on; heldPS4 the PS4 values assigned
	// before it did (see setXtrace).
	xtrace  bool
	heldPS4 []pendingPS4
	// chain is the list of plain commands joined by && alone that the walk
	// is in (plainAndList), or nil. A move in it keeps cd - and popd
	// followed: the commands after it on the list run only once it
	// succeeded. cond counts the conditions the walk is in (an if or while
	// condition, the left of && or ||, a negation); a list in one is no
	// chain.
	chain *syntax.BinaryCmd
	cond  int
	// lead holds while the walk is in the line's leading segment: every
	// command so far was a cd, pushd or popd of literal words, quoted or
	// not (quotedLit), or a trusted
	// source (keepsDir), with no assignment or redirection, outside any
	// compound command but an && or || list. Only a source there keeps
	// the directory: nothing before it can have written the file.
	lead bool
	// envSource is set while walkCall dispatches such a source: the file
	// sets the environment but not HOME, so ~ and $HOME stay known after it.
	envSource bool
	// readHome: the words being read are a path on the line itself, so a
	// plain $HOME is the home directory (withHome). homeUnsure: the line may
	// have changed HOME where the walk doesn't follow it, so no later $HOME
	// is read (noteHome).
	readHome   bool
	homeUnsure bool
	// readPWD and pwdUnsure are readHome and homeUnsure for $PWD (withPWD,
	// noteHome). pwdAs, when set, is what $PWD reads as instead of the
	// directory (withPWDAs).
	readPWD   bool
	pwdUnsure bool
	pwdAs     string
	// pwdFixed: the line made PWD read-only (readonly PWD), so a cd no
	// longer sets it and a move leaves it naming the directory before.
	pwdFixed bool
	// funcPWD: a function body the line defines may write PWD, so a call
	// to any function the line defines may have (walkCall).
	funcPWD bool
	// funcBodies holds the body of each function the line defines, as last
	// defined, and funcFed the bodies being walked again for a call that
	// reads standard input or passes words (feedFunc). funcFedWith holds
	// each input, directory and set of words a body has been walked with
	// already, and what that walk read and defined (fedWalk). Both go by
	// the body, not the name, as a name defined again holds another body.
	// fedStack holds the walks in progress, innermost last. posWrites holds,
	// for each body and directory, whether a call's words can change what
	// it writes (positionalWrites), shared with every probe, passedTo the
	// names a body it read passes them to, a new body for one of which
	// empties posWrites (bindFunc), and posMentions whether a body's text
	// may read them (mentionsPositional).
	funcBodies map[string]*syntax.Stmt
	// lineFuncs holds every function name the text walked so far defines,
	// read before its walk, so a command named like one defined later on
	// the line (in a loop, or before a body that calls it runs) isn't read
	// as a program (runsProgram). seals marks the functions bodySeals
	// reports and drops those bodyKeeps refuses, from the bodies each name
	// has been bound to and the names each body has (noteBody). keepBodies
	// holds oneBodyKeeps' answers and keptOf how many of a name's bodies
	// bodyKeeps has read. namedIn holds the bodies whose text holds each
	// name, newBodies those not in it yet, and reach reachOf's answers.
	lineFuncs    map[string]bool
	bound        map[execEdge]bool
	bodiesOf     map[string][]*syntax.Stmt
	namesOf      map[*syntax.Stmt][]string
	seals, drops bodyMarks
	keepBodies   map[*syntax.Stmt]bool
	keptOf       map[string]int
	namedIn      map[string][]*syntax.Stmt
	newBodies    []*syntax.Stmt
	reach        map[string]*bodyMarks

	funcFed     map[*syntax.Stmt]bool
	funcFedWith map[fedMemo]*fedWalk
	fedStack    []*fedWalk
	posWrites   map[fedMemo]bool
	passedTo    map[string]bool
	// swept holds, for each statement swept in a function body or a loop
	// (repeats above 0), the nodes in its own words the sweep acts on,
	// shared with every probe. Other statements are seldom walked twice, so
	// keeping theirs would only cost memory.
	swept       sweptNodes
	repeats     int
	posMentions map[*syntax.Stmt]bool
	// setWords: a set the walk followed replaced the positional
	// parameters with its words (setPositional).
	setWords bool
	// pipeOut is what the pipeline pipeOutOf writes, handed up by
	// walkBinary to the | whose left side it is, so that | doesn't work it
	// out again from the first stage on.
	pipeOutOf *syntax.BinaryCmd
	pipeOut   *stdin
	// andInner is the && list the walk is about to read as the left side of
	// another, and andNames what the right sides of the one just read
	// assigned, handed up to it.
	andInner *syntax.BinaryCmd
	andNames map[string]bool
	// pipeKeeps is whether every stage of the pipeline pipeKeepsOf keeps
	// the variables (keepsVarsStmt), handed up the same way, so a long
	// pipeline isn't read again from its first stage at every |.
	pipeKeepsOf *syntax.BinaryCmd
	pipeKeeps   bool
	// bgChanged: a background command in zsh's reading changed a scope of
	// its own, so run walks the line again with bgHere set, where such a
	// command changes the shell's (bgShared). nameTaken: a named coprocess
	// took a variable the walk knew, so run walks the line again with
	// nameKept set.
	bgChanged, nameTaken bool
	reading
}

func newClassifier(opts Options) *classifier {
	c := &classifier{
		opts: opts,
		// The line's bash reading is the bash host's.
		bash:        true,
		opSeen:      map[string]bool{},
		scripts:     map[string]bool{},
		relWF:       map[string]bool{},
		prot:        map[string]bool{},
		ro:          map[string]bool{},
		arithUses:   map[string]bool{},
		substNames:  map[string]bool{},
		ifsNames:    map[string]bool{},
		valueRefs:   map[string][]*nameSet{},
		intNames:    map[string]bool{},
		ifsCalls:    map[string]bool{},
		funcNames:   map[string]bool{},
		funcEmits:   map[string]string{},
		parsers:     parsers{},
		funcCallers: map[string][]*funcBody{},
		funcReach:   map[string]string{},
		lead:        true,
	}
	for _, s := range opts.Scripts {
		c.scripts[foldName(s)] = true
	}
	for _, w := range opts.ReleaseWorkflows {
		c.relWF[strings.ToLower(w)] = true
	}
	for _, b := range opts.ProtectedBranches {
		c.prot[b] = true
	}
	for _, r := range opts.ReadOnly {
		c.ro[foldName(r)] = true
	}
	return c
}

// result returns what the walk found. The host dialect walks a line once as
// zsh and once as bash, so the same command, write or ref is usually found
// twice; duplicates are dropped here, keeping first-seen order.
func (c *classifier) result() Result {
	return Result{
		Operations: c.ops,
		Gone:       c.gone(),
		Commands:   dedupeCommands(c.cmds),
		Reads:      dedupeCommands(c.reads),
		Writes: dedupe(withoutFate(c.writes), func(x WriteTarget) string {
			// Removes is in the key: the same path removed by name and
			// written through stays two targets.
			return x.Path + "|" + x.Dir + "|" + x.Via + "|" + strconv.FormatBool(x.HomeVar) + "|" + x.NameIn + "|" + x.Name + "|" + strconv.FormatBool(x.NameOwn) + "|" + x.NameSuffix + "|" + strconv.FormatBool(x.NameRel) + "|" + strconv.FormatBool(x.Removes)
		}),
		Refs: dedupe(c.refs, func(x RefTarget) string {
			return x.Name + "|" + x.Remote + "|" + x.Dir + "|" + x.Via + "|" + strconv.FormatBool(x.Delete) + "|" + strconv.FormatBool(x.ResolvedOnly)
		}),
		RedirectGlobs: dedupe(withoutFate(c.redirectGlobs), func(x WriteTarget) string {
			return x.Path + "|" + x.Dir + "|" + x.Via
		}),
		PatternWords: dedupe(c.patternWords, func(x PatternWord) string {
			return x.Word + "\x00" + x.Pattern + "\x00" + x.Dir
		}),
	}
}

// commandKey identifies a command for de-duplication. A glob word is
// NonLiteral in Argv, so Patterns is what tells rm a/* from rm b/*.
func commandKey(x Command) string {
	return strings.Join(x.Argv, "\x01") + "|" + strings.Join(x.Patterns, "\x01") + "|" + strconv.Itoa(x.Dest) + "|" + strings.Join(x.Assigns, "\x01") + "|" + x.Dir + "|" + x.Via + "|" + strconv.FormatBool(x.First)
}

// dedupeCommands drops repeated commands as dedupe does, keeping the first,
// but a word any copy marks Globbed stays marked. The two grammars can read
// one word differently ($D[a] is a glob to bash and a subscript to zsh), and
// branches can hold the same command with and without a glob (cd "$D"x and
// cd "$D"*), so the copy kept mustn't decide whether the shell may expand
// it. Likewise a copy the line itself runs mustn't pass for a loop's item
// (LoopItem, ToItem), which says less about where the line goes.
func dedupeCommands(xs []Command) []Command {
	at := map[string]int{}
	var out []Command
	for _, x := range xs {
		k := commandKey(x)
		i, ok := at[k]
		if !ok {
			at[k] = len(out)
			out = append(out, x)
			continue
		}
		out[i].LoopItem = out[i].LoopItem && x.LoopItem
		out[i].ToItem = out[i].ToItem && x.ToItem
		if len(x.Globbed) == 0 {
			continue
		}
		// A new slice: the kept copy's may be shared with other commands.
		g := make([]bool, len(x.Globbed))
		copy(g, x.Globbed)
		for j, b := range out[i].Globbed {
			if j < len(g) && b {
				g[j] = true
			}
		}
		out[i].Globbed = g
	}
	return out
}

// push appends x to xs, with twice the room once it's full. append gives a
// long list a quarter more, so a list built one by one is copied more often,
// into arrays that add up to several times its size.
func push[T any](xs []T, x T) []T {
	if len(xs) == cap(xs) {
		xs = slices.Grow(xs, len(xs)+1)
	}
	return append(xs, x)
}

func dedupe[T any](xs []T, key func(T) string) []T {
	seen := map[string]bool{}
	var out []T
	for _, x := range xs {
		k := key(x)
		if !seen[k] {
			seen[k] = true
			out = append(out, x)
		}
	}
	return out
}

// step counts one unit of work and reports whether the budget still holds.
func (c *classifier) step() bool {
	return c.charge(1)
}

// charge counts n units of work and reports whether the budget still holds.
func (c *classifier) charge(n int) bool {
	c.steps += n
	if c.steps > MaxSteps || c.opts.Stop != nil && c.opts.Stop.Load() {
		c.tripped = true
	}
	return !c.tripped
}

// handOn counts the words a wrapper or runner hands on to be classified as a
// command of their own, and reports whether the budget still holds. Each
// level of a chain (nice nice ..., npx npx ...) classifies the rest of the
// line again, so a long chain runs the budget out rather than taking time
// it never counts.
func (c *classifier) handOn(words []arg) bool {
	return c.charge(len(words))
}

// copy, child and remoteCopy build a new scope from sc and charge the step
// budget for every name copied, so a line can't buy a large copy with every
// pipeline stage, subshell or substitution it opens. The variables are
// copied, and charged, only when one side changes them (ownVars). Once the
// budget trips they return an empty scope that resolves nothing: the
// result is discarded then, and the empty scope keeps the rest of the walk
// from copying anything.
func (c *classifier) copy(sc *scope) *scope {
	if !c.chargeCopy(sc) {
		return sc.spent()
	}
	n := sc.clone()
	n.meter = c
	return n
}

func (c *classifier) child(sc *scope) *scope {
	if !c.chargeCopy(sc) {
		return sc.spent()
	}
	n := sc.childScope()
	n.meter = c
	return n
}

func (c *classifier) remoteCopy(sc *scope) *scope {
	if !c.chargeCopy(sc) {
		return sc.spent()
	}
	n := sc.remoteScope()
	n.meter = c
	return n
}

func (c *classifier) chargeCopy(sc *scope) bool {
	if sc.meter == nil {
		sc.meter = c
	}
	return c.charge(1 + len(sc.aliases) + len(sc.gitCfg) + len(sc.exported))
}

// grow counts n bytes the walk adds to a word already holding cur bytes
// (the MaxExpansion comment lists what is charged: resolved references,
// copied input text, brace alternatives, directory and file paths, the
// text joined to be parsed again, and alias-chain values), and trips the limit
// when the word would pass MaxValue or the call's bytes would pass
// MaxExpansion. It reports whether the bytes may be added.
func (c *classifier) grow(cur, n int) bool {
	c.expanded += n
	if cur+n > MaxValue || c.expanded > MaxExpansion {
		c.tripped = true
	}
	return !c.tripped
}

// joinEmits adds the text b writes to the text a already holds, for a
// command's Emits or a function body's kept text. Text a already holds
// isn't added again, so a body calling the same function twice, level on
// level, keeps it once instead of doubling it. Added text is charged to
// the expansion budget (see grow): past it the walk stops and the line is
// unresolved for the limit, rather than read with its text cut short.
func (c *classifier) joinEmits(a, b string) string {
	// Held as whole space-separated text, so b's words stay words: b is
	// never taken as held because it sits inside a longer word of a.
	holds := func(x, y string) bool { return strings.Contains(" "+x+" ", " "+y+" ") }
	switch {
	case b == "" || holds(a, b):
		return a
	case a == "" || holds(b, a):
		if !c.grow(len(a), len(b)-len(a)) {
			return a
		}
		return b
	}
	if !c.grow(len(a), len(b)+1) {
		return a
	}
	return a + " " + b
}

// nameSet is the set of names one assigned text mentions. One set is shared
// by every name a command assigns the same text (read a b c <<< text), so
// the work stays linear in the text, not in names times text.
type nameSet struct {
	names map[string]bool
}

// valueFacts is what noteValue records of an assigned text.
type valueFacts struct {
	subst bool     // the text holds a $( or a backtick
	ifs   bool     // the text mentions IFS
	refs  *nameSet // the names it mentions, nil for none
}

// textFacts reads text once for noteFacts, charging the step budget for
// every name it mentions.
func (c *classifier) textFacts(text string) valueFacts {
	f := valueFacts{subst: hasSubstText(text), ifs: strings.Contains(text, "IFS")}
	if text == "" || isArithNumber(text) {
		return f
	}
	set := &nameSet{names: map[string]bool{}}
	forNames(text, func(ref string) {
		if c.step() {
			set.names[ref] = true
		}
	})
	if len(set.names) > 0 {
		f.refs = set
	}
	return f
}

// noteValue records an assignment of text to name: whether the line's own
// text in it holds a $( or a backtick, and the names it mentions, which
// arithmetic reads in turn when it evaluates the value (v=w; w='a[$(c)]';
// $((v))). A part known only at run time reads as NonLiteral and adds
// nothing.
func (c *classifier) noteValue(name, text string) {
	c.noteFacts(name, c.textFacts(text))
}

// noteFacts records an assignment to name of text textFacts read.
func (c *classifier) noteFacts(name string, f valueFacts) {
	if f.subst {
		c.substNames[name] = true
	}
	if f.ifs {
		c.ifsNames[name] = true
	}
	if f.refs != nil && c.step() {
		c.valueRefs[name] = append(c.valueRefs[name], f.refs)
	}
}

// merge adds what another walk of the same line recorded for arithVerdict.
func (c *classifier) merge(o *classifier) {
	for n := range o.arithUses {
		c.arithUses[n] = true
	}
	for n := range o.intNames {
		c.intNames[n] = true
	}
	for n := range o.substNames {
		c.substNames[n] = true
	}
	for n := range o.ifsNames {
		c.ifsNames[n] = true
	}
	for n, sets := range o.valueRefs {
		c.valueRefs[n] = append(c.valueRefs[n], sets...)
	}
}

// arithVerdict makes the line unresolved when a name read in an arithmetic
// slot, or given an integer attribute, can reach literal text on the line
// that holds a $( or a backtick: assigned it, or assigned text naming a
// name that can (followed through valueRefs). A value from a program,
// read input or the environment counts as data (see substNames).
func (c *classifier) arithVerdict() {
	if c.arithReaches(c.substNames) {
		c.addOp(Operation{Kind: Unresolved, CouldBe: c.catalog(), Reason: ReasonEvalSink})
	}
}

// arithReaches reports whether a name read in an arithmetic slot, or given
// an integer attribute, is in names or is assigned text naming one that
// is, followed through valueRefs.
func (c *classifier) arithReaches(names map[string]bool) bool {
	if len(names) == 0 {
		return false
	}
	// Each name and each shared set is visited once, so the walk is linear
	// in the names and sets noteFacts recorded.
	seen := map[string]bool{}
	seenSet := map[*nameSet]bool{}
	var todo []string
	for n := range c.arithUses {
		todo = append(todo, n)
	}
	for n := range c.intNames {
		todo = append(todo, n)
	}
	for len(todo) > 0 {
		n := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		if seen[n] {
			continue
		}
		seen[n] = true
		if names[n] {
			return true
		}
		for _, set := range c.valueRefs[n] {
			if seenSet[set] {
				continue
			}
			seenSet[set] = true
			for r := range set.names {
				if !seen[r] {
					todo = append(todo, r)
				}
			}
		}
	}
	return false
}

// valueText is a word's value as the line writes it, for noteValue.
func (c *classifier) valueText(w *syntax.Word, sc *scope) string {
	if w == nil {
		return ""
	}
	v, _ := c.wordValue(w, sc)
	return v
}

func (c *classifier) addOp(o Operation) {
	if c.tripped {
		return
	}
	if o.Kind == Posting && !c.opts.Posting {
		return
	}
	if o.Kind == Unresolved {
		ks := make([]Kind, 0, len(o.CouldBe))
		for _, k := range o.CouldBe {
			if k == Posting && !c.opts.Posting {
				continue
			}
			ks = append(ks, k)
		}
		o.CouldBe = sortKinds(ks)
		if len(o.CouldBe) == 0 {
			return
		}
	}
	k := opKey(o)
	if c.opSeen[k] {
		return
	}
	c.opSeen[k] = true
	c.ops = append(c.ops, o)
	if len(c.ops) > MaxOperations {
		c.tripped = true
	}
}

func (c *classifier) unresolved(reason string, could []Kind, argv []string, sc *scope, via string) {
	c.addOp(Operation{Kind: Unresolved, CouldBe: append([]Kind(nil), could...), Reason: reason, Argv: argv, Dir: sc.dirOrEmpty(), Via: via})
}

func (c *classifier) catalog() []Kind { return catalogFor(c.opts) }

// scope is the shell state the walker tracks while it reads a line.
type scope struct {
	vars map[string]string // literal assignments still usable
	// broken: a command off the allowlist ran. A program can't change the
	// shell's variables but can change what it reads from elsewhere, as the
	// repository gh finds (repoTarget). A command that may assign variables
	// also drops them (breakVars, breakOthers, drops): one assigned after
	// it holds what it was assigned, unless sealed.
	broken bool
	// sealed: a command ran that may change any variable, or how a later
	// assignment lands (sealsVars): eval, source, a trap, a nameref. No
	// $NAME but a positional parameter resolves any more.
	sealed bool
	// drops counts the times the variables were dropped (breakVars,
	// breakOthers), so a loop knows whether its body dropped them when the
	// scope was already broken before it (forgetChanges).
	drops int
	// maybe holds the variables last assigned where the assignment may not
	// have run (mayRun): once broken, they don't resolve (unsettled). An
	// assignment sure to run takes its name out.
	maybe map[string]bool
	// held are the names ClassifyUnknown keeps as run-time words, since
	// their values are judged elsewhere: a for loop's variable once every
	// item was filled in (forItemWrites), and a variable assigned from one,
	// or from a function's own parameter, which its calls bind. A name is
	// added by keepUnknown alone, which notes it for dropHeld.
	held map[string]bool
	// heldFree says, for a name (or "" for every one), up to which point of
	// heldLog neither this scope nor one around it holds it; depth is how
	// many scopes are around it. dropHeld reads them, and keeps at most
	// maxHeldFree names in heldFree.
	heldFree map[string]int
	heldLog  *heldLog
	depth    int
	// posFrom, when not 0, is the first positional parameter the walker
	// can't place: a word of unknown field count was bound before it
	// (bindPositional), or a shift it didn't follow ran (losePositional,
	// which makes it 1). It, a later one, $@ or $* may be any of the words
	// the shell was given (lostPositional, unplacedWrites).
	posFrom int
	// posMay are words the positional parameters may hold where the walker
	// can't place them (mayBindPositional): those a set that may not run or
	// a loop's pass (forgetChanges) may have bound, those bound before it or
	// before a shift it doesn't follow (losePositional), and those after a
	// word of unknown field count. A read of one may be any of them as well
	// as any of the words the shell was given. A binding the walker follows
	// clears it.
	posMay   []arg
	aliases  map[string]*alias
	dir      string
	dirKnown bool
	// homeAt is where a cd or pushd to a $HOME directory left the line, set
	// while dirKnown is false: a relative write target is recorded there too
	// (addHomeAt). Any other move clears it.
	homeAt string
	tags   map[string]bool // tags the line creates with git tag
	// facts is shared by every scope of the line, as tags is (lineFacts).
	facts  *lineFacts
	gitCfg map[string]string
	// cfgUnknown: git may run with configuration this scope can't see, as
	// in a function body the line calls after setting GIT_CONFIG_*.
	cfgUnknown bool
	// written, when set, records every variable the walk assigns or
	// forgets in this scope (see loop). copy doesn't carry it.
	written map[string]bool
	// exported holds the names the line exports (export, declare -x) or
	// prefix-assigns: the only ones a new process sees (see child).
	exported map[string]bool
	// allexport: set -a or set -o allexport is on, so every later
	// assignment is exported.
	allexport bool
	// lookupUnknown: the line wrote an array that rebinds how a command
	// name is found (BASH_CMDS, zsh's commands and functions, ...), so no
	// later command name means what it says (see taintLookup).
	lookupUnknown bool
	// ghMoved: the line wrote a name that can move gh to another repository
	// or host (see noteWrite), ran env with any option, or ran a program
	// that switches user (switchesUser). A written name reaches gh even
	// unexported when it is inherited, as HOME always is, so any write
	// counts. It is set up the chain too, so it errs toward naming no
	// repository.
	ghMoved bool
	// homeWritten: the line wrote HOME, or a name the walker can't name, so
	// a bare ~ or cd reads HOME's value in this scope (homeDir) rather than
	// Options.Home. Like ghMoved it is set up the chain, so a write in a
	// function body or a subshell errs toward a home that isn't known.
	homeWritten bool
	// pwdWritten: the line wrote PWD, or a name the walker can't name, so ~+
	// (the shell's $PWD) no longer names the directory the walker follows.
	// It is set up the chain, as homeWritten is.
	pwdWritten bool
	// pwdLater: pwdWritten is set, but $PWD still holds the shell's
	// directory as far as the walker reads it: in a function body or trap
	// handler (funcScope), whose $PWD is the shell's at the call or signal,
	// and after a sourced file (walkCall), unless the text itself wrote PWD
	// (noteWrite clears it). pwdvar.go then reads $PWD as the relative path.
	pwdLater bool
	// pwdReset: a move in the && list being walked set PWD to the shell's
	// directory after the line assigned it (movedPWD), so $PWD doesn't read
	// the value assigned. A later write of PWD clears it, and so does the
	// end of the list, after which the move may have failed.
	pwdReset bool
	// sourced: the reason a relative write target is unresolved, not
	// matched by pattern only as one after cd "$X" is: the line sourced a
	// file (ReasonSourced), or ran eval text, a trap handler or a function
	// that changes directory or sources a file (ReasonMovedDir), or made a
	// move past what it went through (backToUnfollowed), and no cd to a
	// known directory has come since. "" when none holds.
	sourced string
	// sourcedEver: the first such reason since the line started, never
	// cleared. cd -, cd ~-, popd and a pushd that rotates the stack go back
	// to a directory the walker doesn't follow, which may be the one the
	// move went to, so they set sourced from it again.
	sourcedEver string
	// moved: text walked in this scope changes directory or sources a file
	// (cd, chdir, pushd, popd, source, .), and movedWhy the reason of the
	// last move the walker didn't follow (loseDir). eval, a trap, a
	// function definition and walkCall read them from the scope they walked
	// text in. clone doesn't copy them: they say what that text did.
	moved    bool
	movedWhy string
	// old is the directory a cd - goes back to, when oldSet: a cd, pushd or
	// popd the walker saw set it. oldWritten: the line wrote OLDPWD, or a
	// name the walker can't name, so cd - no longer reads old; it is set up
	// the chain, as homeWritten is.
	old        dirState
	oldSet     bool
	oldWritten bool
	// stack is the directory stack the line built with pushd, top last, and
	// popd goes back through it. stackBroken: a plain cd or a move the
	// walker didn't follow came since, so the stack popd reads isn't known.
	// stackWritten: the line wrote DIRSTACK (or dirstack), or a name the
	// walker can't name, so popd no longer reads stack; it is set up the
	// chain, as oldWritten is.
	stack        []dirState
	stackBroken  bool
	stackWritten bool
	// prefixEnv: this is the environment of one command while its prefix
	// assignments (HOME=/x cmd) are applied. A HOME written by one stops
	// here: the line's own words and later commands still see the line's
	// HOME. walkCall clears it once they are applied, so a write by what the
	// command then runs (eval text) reaches the line.
	prefixEnv bool
	// parallelSet: the line wrote a PARALLEL or PARALLEL_ variable, which
	// GNU parallel may read whether the write exported it or not (an
	// inherited exported name stays exported). Set up the chain like
	// ghMoved.
	parallelSet bool
	// elsewhere: something other than a plain cd may have moved what runs
	// here: a cd -P, pushd or popd, parallel's --wd, or a program that can
	// run its command in another directory (staysPut). dir is then only
	// where the line's plain cds lead, which addWrite notes for namedWrites.
	// A plain cd to an absolute directory clears it.
	elsewhere bool
	// physical: the line set the shell's physical option, so a cd goes up
	// from where a link leads without -P too.
	physical bool
	// apart: the scope is a background command's or one in it, or a function
	// body's, which such a command may call, so what a declaration in the
	// background does to later assignments counts here (lineFacts.apart).
	apart bool
	// varsShared: another scope holds the same vars and maybe, so a change
	// to either copies them first (ownVars), charged to meter.
	varsShared bool
	meter      *classifier
	// up is the scope this one was copied from. An alias defined here
	// (in eval text, a function body, a subshell) may reach later
	// commands there, so defineAliases marks it unknown up the chain.
	up *scope
}

// setVar records a literal value for name. runTimeVar never gets one: a
// run-time word is written back as it, so it must always read as unknown.
// lookup enforces that rule; storing nothing here keeps the scope honest.
func (s *scope) setVar(name, v string) {
	if name == runTimeVar {
		s.unsetVar(name)
		return
	}
	s.holdVar(name, v)
	if s.written != nil {
		s.written[name] = true
	}
	s.noteWrite(name)
}

// unsetVar forgets name's value: it is assigned, but not to a known value.
func (s *scope) unsetVar(name string) {
	s.dropVar(name)
	if s.written != nil {
		s.written[name] = true
	}
	s.noteWrite(name)
}

// holdVar and dropVar change vars alone, for a caller that isn't an
// assignment in s (a command's own prefix) or notes it another way.
func (s *scope) holdVar(name, v string) {
	delete(s.held, name)
	s.ownVars()
	s.vars[name] = v
	delete(s.maybe, name)
}

func (s *scope) dropVar(name string) {
	delete(s.held, name)
	_, held := s.vars[name]
	if !held && !s.maybe[name] {
		return
	}
	s.ownVars()
	delete(s.vars, name)
	delete(s.maybe, name)
}

// dropHeldIn is dropHeld for each name in text, which writes variables the
// walk doesn't follow by name: every one where part of text is known only at
// run time.
func (s *scope) dropHeldIn(text string) {
	if strings.Contains(text, NonLiteral) {
		s.dropHeld("")
		return
	}
	forNames(text, s.dropHeld)
}

// ownVars gives s a vars and maybe of its own before a change to either. A
// copy shares both with the scope it was made from until one of the two
// changes them, since most copies (the environment of a plain command)
// never do. The copy is charged here, to the classifier that made it.
func (s *scope) ownVars() {
	if !s.varsShared {
		return
	}
	s.varsShared = false
	if s.meter != nil && !s.meter.charge(len(s.vars)) {
		// Past the budget the walk's result is discarded (spent).
		s.vars, s.maybe = map[string]string{}, nil
		return
	}
	s.vars, s.maybe = maps.Clone(s.vars), maps.Clone(s.maybe)
}

// resetVars replaces every variable s holds with vars.
func (s *scope) resetVars(vars map[string]string) {
	s.vars, s.maybe, s.varsShared = vars, nil, false
}

// noteWrite is where every write to a variable is seen: an assignment,
// declare, a for loop, unset, an arithmetic target, let, and the names
// read, printf -v and getopts fill. Writing a name that can move gh to
// another repository or host (movesGHTarget), or one the walker can't
// name (""), drops the target the gate would look up. An inherited name
// reaches gh whether or not it's exported, so no write is exempt. sc may
// be nil where a caller has no scope.
// notePWDLater sets pwdLater on the scopes noteWrite marked PWD written in:
// a write that leaves $PWD the shell's directory (a sourced file).
func (s *scope) notePWDLater() {
	for p := s; p != nil; p = p.up {
		p.pwdLater = true
		if p.prefixEnv {
			break
		}
	}
}

func (s *scope) noteWrite(name string) {
	s.dropHeld(name)
	if s != nil && (name == "" || movesGHTarget(name)) {
		s.markGHMoved()
	}
	if s != nil && (name == "" || name == "HOME") {
		for p := s; p != nil; p = p.up {
			p.homeWritten = true
			if p.prefixEnv {
				break
			}
		}
	}
	if s != nil && s.facts != nil && (name == "" || runLookup[name]) {
		s.facts.lookupWritten = true
	}
	if s != nil && (name == "" || name == "PWD") {
		for p := s; p != nil; p = p.up {
			p.pwdWritten, p.pwdLater, p.pwdReset = true, false, false
			if p.prefixEnv {
				break
			}
		}
	}
	if s != nil && (name == "" || name == "OLDPWD") {
		for p := s; p != nil; p = p.up {
			p.oldWritten = true
			if p.prefixEnv {
				break
			}
		}
	}
	// bash's DIRSTACK and zsh's dirstack are the stack itself: writing
	// either, whole or one element, changes where popd goes.
	if s != nil && (name == "" || name == "DIRSTACK" || name == "dirstack") {
		for p := s; p != nil; p = p.up {
			p.stackWritten = true
			if p.prefixEnv {
				break
			}
		}
	}
	if s != nil && (name == "" || parallelVar(name)) {
		for p := s; p != nil; p = p.up {
			p.parallelSet = true
		}
	}
}

// parallelVar reports whether name is one GNU parallel reads from its
// environment by its prefix: PARALLEL itself and every PARALLEL_ name.
func parallelVar(name string) bool {
	return name == "PARALLEL" || strings.HasPrefix(name, "PARALLEL_")
}

// noteEnvSource records a sourced file that only sets the environment
// (keepsDir): it may write any variable but HOME.
func (s *scope) noteEnvSource() {
	s.markGHMoved()
	for _, name := range []string{"PWD", "OLDPWD", "DIRSTACK"} {
		s.noteWrite(name)
	}
}

// markGHMoved sets ghMoved here and in every scope this one was copied
// from.
func (s *scope) markGHMoved() {
	for p := s; p != nil; p = p.up {
		p.ghMoved = true
	}
}

type alias struct {
	value   string
	literal bool
}

// dirState is where a scope's directory stands: dir when known, and the
// reason a relative write target is unresolved when it isn't (sourced).
type dirState struct {
	dir     string
	known   bool
	sourced string
}

func (s *scope) here() dirState {
	return dirState{s.dir, s.dirKnown, s.sourced}
}

func (s *scope) goTo(d dirState) {
	s.dir, s.dirKnown, s.sourced = d.dir, d.known, d.sourced
	s.elsewhere = true
}

// goBack is a cd -, cd ~- or popd to d, a directory the line was in. One
// the walker never knew (after cd "$X") is a move past what it followed.
func (s *scope) goBack(d dirState) {
	if !d.known && d.sourced == "" {
		s.backToUnfollowed(true)
		return
	}
	s.goTo(d)
}

// forgetMoves drops the previous directory and the stack: text the walker
// doesn't follow (a sourced file, eval text, a function) may have changed
// either.
func (s *scope) forgetMoves() {
	s.oldSet, s.stackBroken = false, true
}

// startChain begins a list of plain commands joined by &&: no previous
// directory, and an empty stack the list's pushd builds, so cd - and popd
// go back only through the list's own moves.
func (s *scope) startChain() {
	s.oldSet, s.stack, s.stackBroken = false, nil, false
}

func newScope(cwd string) *scope {
	return &scope{
		vars:     map[string]string{},
		aliases:  map[string]*alias{},
		dir:      cwd,
		dirKnown: true,
		tags:     map[string]bool{},
		gitCfg:   map[string]string{},
		exported: map[string]bool{},
		heldLog:  &heldLog{},
	}
}

// child is the scope of text a new process reads: a shell's -c text or
// stdin, a variable or git setting a program runs as a command. Only
// exported and prefix-assigned names keep their values; every other name is
// unknown, as at the start of a line (never empty: its value in the new
// process comes from the environment, which the walker can't see). The
// parent's aliases don't reach a new process.
func (s *scope) childScope() *scope {
	n := s.clone()
	n.resetVars(map[string]string{})
	n.posFrom, n.posMay = 0, nil // a new shell gets its own positional parameters
	n.held = nil
	for k := range s.exported {
		if v, ok := s.vars[k]; ok {
			n.vars[k] = v
		}
		if s.maybe[k] {
			if n.maybe == nil {
				n.maybe = map[string]bool{}
			}
			n.maybe[k] = true
		}
	}
	n.aliases = map[string]*alias{}
	// A new process starts with an empty stack and an OLDPWD the walker
	// doesn't follow.
	n.oldSet, n.stack, n.stackBroken = false, nil, false
	n.homeAt = "" // only the line's own writes are read there
	return n
}

// remote is the scope of text another machine or a container runs: none
// of the line's variables reach it, and its directory is unknown.
func (s *scope) remoteScope() *scope {
	// Built directly: copying the line's variables, aliases and exports
	// only to drop them would cost a copy of the whole scope.
	n := &scope{
		vars:          map[string]string{},
		broken:        s.broken,
		sealed:        s.sealed,
		aliases:       map[string]*alias{},
		dir:           s.dir,
		tags:          s.tags,
		facts:         s.facts,
		gitCfg:        make(map[string]string, len(s.gitCfg)),
		cfgUnknown:    s.cfgUnknown,
		exported:      map[string]bool{},
		allexport:     s.allexport,
		lookupUnknown: s.lookupUnknown,
		apart:         s.apart,
		heldLog:       s.heldLog,
		depth:         s.depth + 1,
		up:            s,
	}
	for k, v := range s.gitCfg {
		n.gitCfg[k] = v
	}
	return n
}

// spent is the scope copy, child and remoteCopy return once the budget has
// tripped: nothing in it resolves, and building it copies nothing.
func (s *scope) spent() *scope {
	return &scope{
		vars:          map[string]string{},
		broken:        true,
		sealed:        true,
		aliases:       map[string]*alias{},
		tags:          s.tags,
		facts:         s.facts,
		gitCfg:        map[string]string{},
		cfgUnknown:    true,
		exported:      map[string]bool{},
		lookupUnknown: true,
		ghMoved:       true,
		homeWritten:   true,
		pwdWritten:    true,
		oldWritten:    true,
		stackBroken:   true,
		stackWritten:  true,
		heldLog:       s.heldLog,
		depth:         s.depth + 1,
		up:            s,
	}
}

// clone returns a scope for a subshell: changes in it don't leak back.
// Callers go through classifier.copy, which charges the budget for it.
func (s *scope) clone() *scope {
	s.varsShared = true // until either changes them (ownVars)
	n := &scope{
		vars:       s.vars,
		maybe:      s.maybe,
		held:       maps.Clone(s.held),
		varsShared: true,
		meter:      s.meter,

		broken:   s.broken,
		sealed:   s.sealed,
		drops:    s.drops,
		aliases:  make(map[string]*alias, len(s.aliases)),
		dir:      s.dir,
		dirKnown: s.dirKnown,
		homeAt:   s.homeAt,
		// Tags are shared, not copied: a tag a subshell or a prefixed
		// command creates still names a tag for a later push, and a
		// wider tag set only reads more pushes as tag pushes.
		tags:          s.tags,
		facts:         s.facts,
		gitCfg:        make(map[string]string, len(s.gitCfg)),
		cfgUnknown:    s.cfgUnknown,
		exported:      make(map[string]bool, len(s.exported)),
		allexport:     s.allexport,
		lookupUnknown: s.lookupUnknown,
		ghMoved:       s.ghMoved,
		homeWritten:   s.homeWritten,
		pwdWritten:    s.pwdWritten,
		pwdLater:      s.pwdLater,
		pwdReset:      s.pwdReset,
		sourced:       s.sourced,
		sourcedEver:   s.sourcedEver,
		old:           s.old,
		oldSet:        s.oldSet,
		oldWritten:    s.oldWritten,
		// Shared: pushd appends to a copy (see pushDir).
		stack:        s.stack,
		stackBroken:  s.stackBroken,
		stackWritten: s.stackWritten,
		posFrom:      s.posFrom,
		posMay:       slices.Clip(s.posMay),
		parallelSet:  s.parallelSet,
		elsewhere:    s.elsewhere,
		physical:     s.physical,
		apart:        s.apart,
		heldLog:      s.heldLog,
		depth:        s.depth + 1,
		up:           s,
	}
	for k := range s.exported {
		n.exported[k] = true
	}
	for k, v := range s.aliases {
		n.aliases[k] = v
	}
	for k, v := range s.gitCfg {
		n.gitCfg[k] = v
	}
	return n
}

func (s *scope) dirOrEmpty() string {
	if s.dirKnown {
		return s.dir
	}
	return ""
}

// breakVars stops later $NAME references from resolving. Positional
// parameters a call or set bound still hold words, which the command may or
// may not have changed: like a shift the walker doesn't follow, it leaves
// them unplaced (losePositional) rather than unknown, so a later read may be
// any of them.
func (s *scope) breakVars() {
	losePositional(s)
	s.broken = true
	s.drops++
	s.resetVars(map[string]string{})
}

// samePositional reports a and b holding the same positional parameters,
// known or lost.
func samePositional(a, b *scope) bool {
	if a.posFrom != b.posFrom || !slices.Equal(a.posMay, b.posMay) {
		return false
	}
	within := func(a, b *scope) bool {
		for name, v := range a.vars {
			if w, ok := b.vars[name]; isPositionalVar(name) && (!ok || w != v) {
				return false
			}
		}
		return true
	}
	return within(a, b) && within(b, a)
}

// mayTakePositional reads after, a copy of s in which text or a command
// that may not run in this shell was walked: a later read may be any word
// the parameters held before it or hold in after.
func (s *scope) mayTakePositional(after *scope) {
	if !samePositional(s, after) {
		s.addPositional(after)
	}
}

// addPositional loses s's positional parameters (losePositional), with the
// words after binds, or may have, among those a later read may be.
func (s *scope) addPositional(after *scope) {
	var may []arg
	for name, v := range after.vars {
		if name != "#" && isPositionalVar(name) && !strings.Contains(v, findMatch) {
			may = append(may, arg{val: v, literal: true, oneField: true})
		}
	}
	slices.SortFunc(may, func(a, b arg) int { return strings.Compare(a.val, b.val) })
	may = append(may, after.posMay...)
	losePositional(s)
	mayBindPositional(s, may)
}

// seal follows breakVars or breakOthers for a command that may change any
// variable, or how a later assignment lands: eval or source text, a trap
// that runs before each command, a nameref that makes one name write
// another (sealsVars). From then on no $NAME but a positional parameter
// resolves, whatever the line assigns it.
func (s *scope) seal() {
	s.broken, s.sealed = true, true
}

// readLost notes a read of a positional parameter the walker can't place in
// sc, and the words the parameters may hold there (scope.posMay).
func (c *classifier) readLost(sc *scope) {
	c.lostRead = true
	for _, w := range sc.posMay {
		k := argsKey([]arg{w})
		if !c.lostMaySeen[k] {
			if c.lostMaySeen == nil {
				c.lostMaySeen = map[string]bool{}
			}
			c.lostMaySeen[k] = true
			c.lostMay = append(c.lostMay, w)
		}
	}
}

// holdsPositional reports positional parameters bound or lost in s: only
// then do breakVars and breakOthers differ.
func (s *scope) holdsPositional() bool {
	if s.posFrom > 0 {
		return true
	}
	for name := range s.vars {
		if isPositionalVar(name) {
			return true
		}
	}
	return false
}

// pipeChangesPositional is mayChangePositional for the pipeline b, kept for
// each pipeline so a long one, which nests to the left, reads each stage
// once.
func (c *classifier) pipeChangesPositional(b *syntax.BinaryCmd, sc *scope) bool {
	if v, ok := c.pipeSetters[b]; ok {
		return v
	}
	v := false
	if x, ok := b.X.Cmd.(*syntax.BinaryCmd); ok && (x.Op == syntax.Pipe || x.Op == syntax.PipeAll) && b.X.Redirs == nil && !b.X.Negated {
		v = c.pipeChangesPositional(x, sc)
	} else {
		v = mayChangePositional(b.X, sc)
	}
	v = v || mayChangePositional(b.Y, sc)
	if c.pipeSetters == nil {
		c.pipeSetters = map[*syntax.BinaryCmd]bool{}
	}
	c.pipeSetters[b] = v
	return v
}

// breakOthers is breakVars for a command that can't change the positional
// parameters (mayChangePositional): they keep what they held, known or lost.
func (s *scope) breakOthers() {
	kept := map[string]string{}
	for name, v := range s.vars {
		if isPositionalVar(name) {
			kept[name] = v
		}
	}
	from := s.posFrom
	s.broken = true
	s.drops++
	s.resetVars(kept)
	s.posFrom = from
}

func (s *scope) lookup(name string) (string, bool) {
	// A run-time word is written back into re-parsed text as runTimeVar
	// (see joinShell), so the name never resolves, whatever the line
	// assigns it and however it spells the assignment.
	if name == runTimeVar {
		return "", false
	}
	// breakVars empties vars, so a name held after it was assigned since,
	// and holds what it was assigned. After a command that may change
	// how an assignment lands (seal) only a positional parameter resolves:
	// one bound since, by a function call's words (callPositional) or a
	// set -- the walker follows, holds words known whatever that command
	// did.
	if s.sealed && !isPositionalVar(name) {
		return "", false
	}
	if s.broken && s.unsettled(name) {
		return "", false
	}
	v, ok := s.vars[name]
	return v, ok
}

// unsettled reports a variable that may hold something other than what the
// walk last saw assigned: one assigned where the assignment may not have
// run (maybe), or one an attribute on the line may keep from storing it
// (lineFacts.altered). lookup reads it until a command off the allowlist
// runs, and as unknown after.
func (s *scope) unsettled(name string) bool {
	if isPositionalVar(name) {
		return false
	}
	return s.maybe[name] || s.facts != nil && (s.facts.alters(name) || s.apart && s.facts.apart.alters(name))
}

// assignedIn is the variables walk assigns or forgets in s.
func (s *scope) assignedIn(walk func()) map[string]bool {
	outer := s.written
	s.written = map[string]bool{}
	walk()
	names := s.written
	s.written = outer
	if outer != nil {
		for name := range names {
			outer[name] = true
		}
	}
	return names
}

// mayRun is walk for commands that may not run: a branch of an if or a case,
// the right side of && or ||. What they assign may not be what a variable
// holds after them (maybe).
func (s *scope) mayRun(walk func()) {
	s.unsettle(s.assignedIn(walk))
}

// unsettle adds names to maybe.
func (s *scope) unsettle(names map[string]bool) {
	for name := range names {
		if _, ok := s.vars[name]; !ok || isPositionalVar(name) || s.maybe[name] {
			continue
		}
		s.ownVars()
		if s.maybe == nil {
			s.maybe = map[string]bool{}
		}
		s.maybe[name] = true
	}
}

// isPositionalVar reports a positional parameter, $#, $@ or $*: the names a
// call or set -- binds.
func isPositionalVar(name string) bool {
	return name == "#" || name == "@" || name == "*" || positionalName(name)
}

// classifyText parses text in the given dialect and walks every reading,
// with the help shortcuts off (noHelp). That is the rule for text a route
// builds: text that may not be exactly what runs (a program may rewrite
// it, as vim, sqlite3, fd and tmux do, or the walker approximates it, as
// it does a pipe's output) walks with help off, so a gated command in it
// still counts. Only a route whose program hands the text to a shell as
// it stands uses classifyExact, and says so.
func (c *classifier) classifyText(text string, d dialect, sc *scope, depth int, via string) {
	outer := c.noHelp
	c.noHelp = true
	c.walkText(text, d, sc, depth, via, nil)
	c.noHelp = outer
}

// classifyExact is classifyText for text a shell runs exactly as written:
// the line itself, eval, sh -c and the like. The help shortcuts stay as
// the caller has them (off still, when an outer route turned them off).
func (c *classifier) classifyExact(text string, d dialect, sc *scope, depth int, via string) {
	c.walkText(text, d, sc, depth, via, nil)
}

// classifyExactIn is classifyExact for text whose standard input is in: a
// shell's -c text or eval's text, whose commands inherit the input of the
// command that runs them. The first reads it and each later one what may
// be left (walkStmtsIn).
func (c *classifier) classifyExactIn(text string, d dialect, sc *scope, depth int, via string, in *stdin) {
	c.walkText(text, d, sc, depth, via, in)
}

// walkText parses text in the given dialect and walks every reading, with
// standard input in (nil for none known). It leaves noHelp as it finds
// it: callers use classifyText, classifyExact or classifyExactIn, never
// walkText.
func (c *classifier) walkText(text string, d dialect, sc *scope, depth int, via string, in *stdin) {
	if c.tripped || !c.step() {
		return
	}
	if depth > MaxDepth {
		c.unresolved(ReasonDepth, c.catalog(), nil, sc, via)
		return
	}
	// Text a command runs (eval, alias text, a trap) isn't part of the
	// && list that command is on: its own moves aren't the list's.
	// Nor is it a path on the line, where $HOME and $PWD are read.
	outerChain, outerHome, outerPWD := c.chain, c.readHome, c.readPWD
	c.chain, c.readHome, c.readPWD = nil, false, false
	defer func() { c.chain, c.readHome, c.readPWD = outerChain, outerHome, outerPWD }()
	// walk records which grammar the walk is in, for the expansions that
	// differ (zsh keeps the empty words a brace expansion makes; bash drops
	// them), and puts the outer one back after.
	// Each reading starts in the leading segment the text started in, and
	// what follows the text is in it only while every reading left it so.
	startLead, endLead := c.lead, true
	defer func() { c.lead = endLead && c.lead }()
	walk := func(f *syntax.File, zsh bool, sc *scope) {
		outer, outerBash := c.zsh, c.bash
		c.zsh = zsh
		// Host text runs in the shell around it, so its bash reading is
		// bash's only while that shell is.
		c.bash = !zsh && (d == dialectBashOnly || d == dialectHost && outerBash)
		defer func() { c.bash = outerBash }()
		c.lead = startLead
		defer func() { endLead = endLead && c.lead }()
		if depth == 0 && via == "" {
			// The line itself, not text a command runs: its first call
			// may be First. A line holding a carriage return has none:
			// the shells split and print it in ways the reading doesn't
			// mirror, so a role never lifts it.
			if call := firstCall(f); call != nil && !strings.Contains(text, "\r") {
				if c.firstCalls == nil {
					c.firstCalls = map[*syntax.CallExpr]bool{}
				}
				c.firstCalls[call] = true
			}
		}
		// Read before the walk, so a definition anywhere in the text counts,
		// before or after the parallel line, as it may in a loop.
		c.copyRedefined = c.copyRedefined || redefinesCopy(f)
		c.noteText(f, sc.facts)
		c.walkStmtsIn(f.Stmts, sc, depth, via, in)
		c.zsh = outer
	}
	// both walks two readings of the text, first and then f, the one what
	// follows the text sees.
	both := func(first *syntax.File, firstZsh bool, f *syntax.File, zsh bool) {
		// A write the first reading marks up the chain (HOME, PWD,
		// OLDPWD, see noteWrite) reaches what follows the text, not the
		// second reading's start, where a ~ or cd - before the write still
		// reads as it would.
		hw, pw, ow, sw, pl := sc.homeWritten, sc.pwdWritten, sc.oldWritten, sc.stackWritten, sc.pwdLater
		// Each reading starts from the functions defined before the text:
		// the first reading's definitions are bodies of its own parse,
		// which the second must not call before it defines its own. What
		// follows the text sees the second reading's.
		bodies := maps.Clone(c.funcBodies)
		other := c.copy(sc)
		walk(first, firstZsh, other)
		c.funcBodies = bodies
		zh, zp, zo, zs, zl := sc.homeWritten, sc.pwdWritten, sc.oldWritten, sc.stackWritten, sc.pwdLater
		sc.homeWritten, sc.pwdWritten, sc.oldWritten, sc.stackWritten, sc.pwdLater = hw, pw, ow, sw, pl
		walk(f, zsh, sc)
		sc.homeWritten = sc.homeWritten || zh
		sc.pwdWritten = sc.pwdWritten || zp
		sc.pwdLater = sc.pwdLater && zl
		sc.oldWritten = sc.oldWritten || zo
		sc.stackWritten = sc.stackWritten || zs
		// Where the readings leave different positional parameters (zsh's
		// argv=(x)), what follows eval's text may read either's.
		sc.mayTakePositional(other)
	}
	switch d {
	case dialectBash, dialectBashOnly:
		f, err := c.parsers.parse(text, syntax.LangBash)
		if err != nil {
			c.unresolved(ReasonUnparseable, c.catalog(), nil, sc, via)
			return
		}
		if d == dialectBash && hasNumberWord(f) {
			// sh is dash on some hosts, and dash, ash, posh and mksh take
			// one digit before a redirect (splitNumberWords): read the
			// text as they do too.
			if df, err := c.parsers.parse(text, syntax.LangBash); err == nil && c.splitNumberWords(df) {
				both(df, false, f, false)
				return
			}
		}
		walk(f, false, sc)
	case dialectZsh:
		f, err := c.parsers.parse(text, syntax.LangZsh)
		if err != nil {
			c.unresolved(ReasonUnparseable, c.catalog(), nil, sc, via)
			return
		}
		c.splitNumberWords(f)
		backgroundLast(f, text)
		walk(f, true, sc)
	default:
		zf, zerr := c.parsers.parse(text, syntax.LangZsh)
		bf, berr := c.parsers.parse(text, syntax.LangBash)
		if zerr == nil {
			c.splitNumberWords(zf)
			backgroundLast(zf, text)
		}
		switch {
		case zerr == nil && c.bgHere && (c.zsh || depth == 0):
			// The first walk read it as bash does, which this one changes
			// nothing in.
			walk(zf, true, sc)
		case zerr == nil && berr == nil && c.zsh:
			// Text the shell around it runs, in that shell's zsh reading:
			// what follows sees what zsh leaves, which differs after a
			// background command (backgroundLast, bgShared).
			both(bf, false, zf, true)
		case zerr == nil && berr == nil:
			both(zf, true, bf, false)
		case zerr == nil:
			walk(zf, true, sc)
		case berr == nil:
			if strings.Contains(strings.ToLower(c.opts.Shell), "zsh") || hasEdgeBrace(bf) {
				c.unresolved(ReasonDialect, c.catalog(), nil, sc, via)
			}
			walk(bf, false, sc)
		default:
			c.unresolved(ReasonUnparseable, c.catalog(), nil, sc, via)
		}
	}
}

// backgroundLast moves the & (or &! or &|) that ends a list joined by && or
// || in f, zsh's reading of text, onto the list's last pipeline: zsh runs
// only that in the background, and the rest in the shell itself. bash runs
// the whole list in a subshell, which is what the parser's own tree says.
func backgroundLast(f *syntax.File, text string) {
	if !strings.Contains(text, "&") {
		return
	}
	syntax.Walk(f, func(n syntax.Node) bool {
		s, ok := n.(*syntax.Stmt)
		if !ok || !s.Background && !s.Disown {
			return true
		}
		// The walk visits the last pipeline after this, and finds the mark
		// already on it.
		if b, ok := s.Cmd.(*syntax.BinaryCmd); ok && b.Y != nil && (b.Op == syntax.AndStmt || b.Op == syntax.OrStmt) {
			b.Y.Background, b.Y.Disown = s.Background, s.Disown
			s.Background, s.Disown = false, false
		}
		return true
	})
}

func parse(text string, lang syntax.LangVariant) (*syntax.File, error) {
	return parsers{}.parse(text, lang)
}

// parsers keeps a parser for each language between parses: one holds
// buffers of several kilobytes, which a line that has many short texts
// parsed (an alias, eval) would allocate for each.
type parsers map[syntax.LangVariant]*syntax.Parser

func (ps parsers) parse(text string, lang syntax.LangVariant) (f *syntax.File, err error) {
	p := ps[lang]
	if p == nil {
		p = syntax.NewParser(syntax.Variant(lang), syntax.KeepComments(false))
	}
	// One that failed part way isn't used again.
	delete(ps, lang)
	defer func() {
		if r := recover(); r != nil {
			f, err = nil, errParsePanic
		}
	}()
	f, err = p.Parse(strings.NewReader(text), "")
	if err == nil {
		ps[lang] = p
	}
	return f, err
}

type parsePanic struct{}

func (parsePanic) Error() string { return "parser panic" }

var errParsePanic error = parsePanic{}

// hasEdgeBrace reports a word with an unpaired leading or trailing brace, the
// sign of a zsh brace group a bash parse read as words.
func hasEdgeBrace(f *syntax.File) bool {
	found := false
	syntax.Walk(f, func(n syntax.Node) bool {
		if found {
			return false
		}
		if w, ok := n.(*syntax.Word); ok {
			lit := w.Lit()
			if lit == "" {
				return true
			}
			open, close := strings.Count(lit, "{"), strings.Count(lit, "}")
			if (strings.HasPrefix(lit, "{") || strings.HasSuffix(lit, "}")) && open != close {
				found = true
			}
		}
		return true
	})
	return found
}

func (c *classifier) walkStmts(stmts []*syntax.Stmt, sc *scope, depth int, via string) {
	c.walkStmtsIn(stmts, sc, depth, via, nil)
}

// walkStmtsIn is walkStmts for a list whose standard input is in (nil for
// none known): that of the group, subshell, loop or branch they make up, of
// a process substitution, or of the text eval runs. The first statement
// reads it; each later one reads whatever the earlier ones left (restOf):
// literal text marked partial, which a reader takes both as that text and
// as unknown text. A statement that changes the shell's own input with exec
// (execInput) starts that over: the next statement reads the new input.
func (c *classifier) walkStmtsIn(stmts []*syntax.Stmt, sc *scope, depth int, via string, in *stdin) {
	execs := 0
	defer func() { c.captured -= execs }()
	whole := 0
	for i, s := range stmts {
		if c.tripped {
			return
		}
		if i == whole+1 {
			in = restOf(in)
		}
		pre := c.bareExecInput(s, sc, in)
		c.walkStmt(s, sc, depth, via, fromBody(in))
		if execRedirect(s) {
			// exec >f sends every later command's output to f.
			c.captured++
			execs++
		}
		if next := c.execInput(s, pre, in); next != nil {
			in, whole = next.orNone(), i+1
		}
	}
}

// plainAndList reports whether b is a list of plain commands joined by &&
// alone: no ||, no pipe, and each command a simple one, not negated, not in
// the background, not a group, subshell, loop or condition. It walks the
// list's left spine once, so it costs the list's length.
func plainAndList(b *syntax.BinaryCmd) bool {
	plain := func(s *syntax.Stmt) bool {
		if s == nil || s.Negated || s.Background || s.Coprocess {
			return false
		}
		_, ok := s.Cmd.(*syntax.CallExpr)
		return ok
	}
	for {
		if b.Op != syntax.AndStmt || !plain(b.Y) {
			return false
		}
		if b.X == nil || b.X.Negated || b.X.Background || b.X.Coprocess {
			return false
		}
		next, ok := b.X.Cmd.(*syntax.BinaryCmd)
		if !ok {
			return plain(b.X)
		}
		b = next
	}
}

// stdin describes what a command reads on standard input.
type stdin struct {
	text    string
	literal bool
	// known, when literal is false, is the text of the inputs the walker
	// does know in zsh's joined inputs (stmtStdin): the command reads it as
	// well as text the walker can't know, so a reader flags the unknown
	// text and reads this too.
	known string
	// inherited: in one shell's reading the command reads the input it
	// inherited rather than this, as with a number of two or more digits
	// before the only input redirect (stmtStdin). A reader whose inherited
	// input is text the walker can't know (cat's) reads both.
	inherited bool
	// findPaths are the paths a find on the left of the pipe searches: the
	// names it prints are under them (pipeOutput).
	findPaths []arg
	// partial: the command reads some part of text, all of it or none
	// (restOf). A reader of literal text walks it and also counts the read
	// as unresolved, so the line gets both readings.
	partial bool
	// body: the input reached this command from the group, loop or other
	// body around it (walkStmtsIn), not from a pipe into it or a
	// compound's own redirects. zsh's pipe is an input redirect of the
	// command it feeds, so a command in a body starts with its own
	// redirect list, and an input redirect there replaces this input
	// rather than joining it (stmtStdin).
	body bool
}

// fedByPipe is in as the command a pipe feeds reads it: not from a body,
// whatever stage before it passed it on.
func fedByPipe(in *stdin) *stdin {
	if in == nil || !in.body {
		return in
	}
	fed := *in
	fed.body = false
	return &fed
}

// fromBody is in as the commands of a body read it (stdin.body).
func fromBody(in *stdin) *stdin {
	if in == nil || in.body {
		return in
	}
	marked := *in
	marked.body = true
	return &marked
}

// loopInput is what each round of loop s reads, given in, what the loop
// reads: what was left of in, and when the loop runs a bare exec on
// standard input (execsStdin), text the walker can't know as well, which a
// later round reads in its place.
func (c *classifier) loopInput(s *syntax.Stmt, in *stdin) *stdin {
	if !c.execsStdin(s) {
		return restOf(in)
	}
	return fromBody(c.withLeft(in, &stdin{literal: false}))
}

// restOf is what a command reads after an earlier one in the same group
// read from in: some part of it, or nothing, which isn't known. Literal
// text is kept, marked partial: the command may read all of it, as when
// the earlier one reads nothing (true; sh), or only a part, which counts as
// unknown text, so a reader gets both readings and neither can make the
// line looser than the other. Names a find prints are still under its
// paths, and input known to be empty stays empty.
func restOf(in *stdin) *stdin {
	if in == nil || (in.literal && in.text == "") {
		return in
	}
	if in.literal {
		return &stdin{literal: true, text: in.text, partial: true, findPaths: in.findPaths, body: in.body}
	}
	// The known text beside the unknown (stdin.known) may all be left too.
	return &stdin{literal: false, known: in.known, findPaths: in.findPaths, body: in.body}
}

// timeProgramStmt returns the statement after time read as the time program
// runs it, or nil when that reading adds nothing. Bash's time keyword takes
// only -p, so time -v cmd runs a program named -v there. Where time is the
// program instead (sh, dash, a shell without the keyword), -v and the rest
// are its options and cmd is what it runs.
func timeProgramStmt(s *syntax.Stmt) *syntax.Stmt {
	call, ok := s.Cmd.(*syntax.CallExpr)
	if !ok || len(call.Args) == 0 || !strings.HasPrefix(call.Args[0].Lit(), "-") {
		return nil
	}
	word := &syntax.Word{Parts: []syntax.WordPart{&syntax.Lit{Value: "time"}}}
	alt := *s
	alt.Cmd = &syntax.CallExpr{Assigns: call.Assigns, Args: append([]*syntax.Word{word}, call.Args...)}
	return &alt
}

// walkStmt walks one statement. in is the standard input a pipeline feeds
// it, or nil.
func (c *classifier) walkStmt(s *syntax.Stmt, sc *scope, depth int, via string, in *stdin) {
	if s == nil || !c.step() {
		return
	}
	// The leading segment holds plain calls and && or || lists of them,
	// with no redirection; anything else ends it (classifier.lead).
	if len(s.Redirs) > 0 || s.Negated || runsApart(s) {
		c.lead = false
	}
	switch cmd := s.Cmd.(type) {
	case *syntax.CallExpr:
	case *syntax.BinaryCmd:
		if cmd.Op != syntax.AndStmt && cmd.Op != syntax.OrStmt {
			c.lead = false
		}
	default:
		c.lead = false
	}
	if runsApart(s) && !c.bgShared() {
		// Its words are expanded in the subshell too.
		shell := sc
		sc = c.apartScope(sc)
		defer c.noteApart(shell, sc)
	}
	// Every substitution in the statement's own words (not in nested
	// statements, which are walked structurally) runs first.
	c.sweep(s, sc, depth, via, in)

	c.walkRedirects(s, sc, depth, via)
	// What the command reads, after its own input redirects.
	in = c.stmtStdin(s, sc, in)

	// A compound command whose output is redirected sends everything its
	// body writes there.
	if _, simple := s.Cmd.(*syntax.CallExpr); !simple && stdoutRedirected(s.Redirs) {
		c.captured++
		defer func() { c.captured-- }()
	}
	if call, ok := s.Cmd.(*syntax.CallExpr); ok && len(call.Args) == 0 && len(s.Redirs) > 0 {
		// Assignments with a redirect that fails may not be made.
		sc.mayRun(func() { c.walkStmtBody(s, sc, depth, via, in) })
		return
	}
	c.walkStmtBody(s, sc, depth, via, in)
}

// runsApart reports a statement the shell runs without waiting for it, in a
// subshell of its own: one ended by &, by zsh's &| or &!, or by mksh's |&.
// In zsh's reading a list ended by one isn't such a statement, only its last
// pipeline is (backgroundLast).
func runsApart(s *syntax.Stmt) bool {
	return s.Background || s.Disown || s.Coprocess
}

// apartScope is the scope of such a statement, or of a coprocess: nothing
// it assigns, sets or moves to reaches the shell that started it.
func (c *classifier) apartScope(sc *scope) *scope {
	n := c.copy(sc)
	n.apart = true
	n.written = map[string]bool{}
	return n
}

// bgShared reports a walk that reads a background command as running in the
// shell itself. zsh's manual says such a command runs in the background, not
// that it runs in a subshell, so what it assigns, sets or moves to may hold
// in the shell after it. run walks a line where that matters both ways, and
// what either walk finds counts. bash's manual does say it: a subshell.
func (c *classifier) bgShared() bool { return c.zsh && c.bgHere }

// noteApart records that a background command zsh runs left n, its scope,
// other than sc, the scope of the shell that started it, so the line needs
// the other walk (bgShared).
func (c *classifier) noteApart(sc, n *scope) {
	c.bgChanged = c.bgChanged || c.zsh && n.differs(sc)
}

// differs reports a scope copied from sc whose walk changed anything a later
// command could tell by. That a program ran (broken) is no change.
func (s *scope) differs(sc *scope) bool {
	return len(s.written) > 0 || s.drops != sc.drops || s.sealed != sc.sealed ||
		s.posFrom != sc.posFrom || !slices.Equal(s.posMay, sc.posMay) ||
		s.moved || s.movedWhy != "" || s.dir != sc.dir || s.dirKnown != sc.dirKnown || s.homeAt != sc.homeAt ||
		s.sourced != sc.sourced || s.sourcedEver != sc.sourcedEver ||
		s.old != sc.old || s.oldSet != sc.oldSet || s.stackBroken != sc.stackBroken || !slices.Equal(s.stack, sc.stack) ||
		s.elsewhere != sc.elsewhere || s.physical != sc.physical || s.allexport != sc.allexport ||
		s.lookupUnknown != sc.lookupUnknown || s.cfgUnknown != sc.cfgUnknown ||
		!s.varsShared && (!maps.Equal(s.vars, sc.vars) || !maps.Equal(s.maybe, sc.maybe)) ||
		!maps.Equal(s.exported, sc.exported) || !maps.Equal(s.gitCfg, sc.gitCfg) || !maps.Equal(s.aliases, sc.aliases)
}

// walkRedirects reads the write targets of a statement's redirects.
func (c *classifier) walkRedirects(s *syntax.Stmt, sc *scope, depth int, via string) {
	for _, r := range s.Redirs {
		if r.N != nil && strings.HasPrefix(r.N.Value, "{") {
			// {NAME}>f sets NAME to the descriptor bash opens.
			c.noteHome(strings.Trim(r.N.Value, "{}"), sc)
		}
		switch r.Op {
		case syntax.RdrOut, syntax.AppOut, syntax.RdrClob, syntax.RdrAll, syntax.AppAll,
			syntax.RdrInOut, syntax.AppClob, syntax.RdrAllClob, syntax.AppAllClob:
			if r.Word != nil {
				// > "$PWD"/f where the walker can't read the directory is
				// > f (pwdRelWord).
				c.asRelative(c.pwdRelWord(r.Word, sc, depth, via), func() {
					v, info := c.wordValue(r.Word, sc)
					if info.rangeOver {
						c.opts.limits.note(ReasonBraceWords)
					}
					if info.tilde {
						c.tildeUnresolved(sc, pickVia(via, info.via))
					} else if info.literal && v != "" {
						c.addContentWrite(v, sc, pickVia(via, info.via))
					} else if info.glob {
						c.braceRedirect(r.Word, sc, via)
					} else if info.baseLit {
						// > "$D"/s.sh: the file name is known, its directory
						// isn't.
						c.noteContentBase(info.base, pickVia(via, info.via))
					}
				})
				c.homeRedirect(r.Word, s, sc, depth, via)
				c.pwdRedirect(r.Word, sc, depth, via)
			}
		case syntax.DplIn:
			// Standard input from another descriptor: stmtStdin.
		case syntax.DplOut:
			if r.Word != nil {
				c.asRelative(c.pwdRelWord(r.Word, sc, depth, via), func() {
					v, info := c.wordValue(r.Word, sc)
					if info.rangeOver {
						c.opts.limits.note(ReasonBraceWords)
					}
					if info.tilde {
						c.tildeUnresolved(sc, pickVia(via, info.via))
					} else if info.literal && v != "" && v != "-" && !isDigits(v) {
						c.addContentWrite(v, sc, pickVia(via, info.via))
					} else if info.glob {
						// >& with a word that isn't a descriptor is &>.
						c.braceRedirect(r.Word, sc, via)
					} else if info.baseLit && strings.Contains(v, "/") {
						c.noteContentBase(info.base, pickVia(via, info.via))
					}
				})
				c.homeRedirect(r.Word, s, sc, depth, via)
				c.pwdRedirect(r.Word, sc, depth, via)
			}
		case syntax.RdrIn:
			// What the file holds: stmtStdin.
			c.readRedirect(r.Word, s, sc, depth, via)
		case syntax.Hdoc, syntax.DashHdoc, syntax.WordHdoc:
			// Here-documents and here-strings: stmtStdin.
		default:
			c.unmodelled(sc, via)
		}
	}
}

// walkStmtBody walks a statement's command, after walkStmt has read its
// redirects and its standard input.
func (c *classifier) walkStmtBody(s *syntax.Stmt, sc *scope, depth int, via string, in *stdin) {
	// A negated statement is a condition.
	if s.Negated {
		c.cond++
		defer func() { c.cond-- }()
	}

	if in != nil && len(in.findPaths) > 0 {
		// A compound command reading a find's names (find | while read f;
		// do rm "$f"; done) writes under its paths when it writes a name
		// it read. A simple command (xargs, parallel) reads them itself.
		switch s.Cmd.(type) {
		case nil, *syntax.CallExpr, *syntax.BinaryCmd:
		default:
			if c.probeWrites(func(sub *classifier) {
				sub.walkStmt(s, sub.copy(sc), depth, via, nil)
			}) {
				c.addLiteralWrites(in.findPaths, sc, via)
			}
		}
	}

	// Anything but a plain command or a { } group, run in the foreground,
	// may not run, or runs elsewhere (see probeRead). So may one with a
	// redirect that fails to open: the shell skips the command, a set or
	// shift included.
	plain := !s.Negated && (!runsApart(s) || c.bgShared()) && !redirectsMayFail(s.Redirs)
	switch s.Cmd.(type) {
	case nil, *syntax.CallExpr, *syntax.Block:
	default:
		plain = false
	}
	if !plain {
		c.probeHold++
		defer func() { c.probeHold-- }()
	}
	switch cmd := s.Cmd.(type) {
	case nil:
	case *syntax.CallExpr:
		if len(bareExecStdin(s)) > 0 {
			c.exec.seen = true
		}
		n := len(c.cmds)
		c.walkCall(cmd, sc, depth, via, in)
		if len(cmd.Args) == 0 && len(cmd.Assigns) > 0 && len(s.Redirs) > 0 {
			// With no command name, bash makes the assignments before it
			// opens the redirects (PWD=.claude > "$PWD"/settings.json writes
			// .claude/settings.json). zsh's manual doesn't give the order,
			// so the targets read before the assignments are kept too.
			c.walkRedirects(s, sc, depth, via)
		}
		if len(c.cmds) > n && len(cmd.Args) > 0 {
			cm := &c.cmds[n]
			cm.Emits = c.emitted(s, cmd, c.captured > 0)
			// A function's body was walked where it was defined; when
			// the call's output goes to a file or a pipe, what the body
			// writes goes there too.
			if body := c.funcEmits[cmd.Args[0].Lit()]; body != "" && (c.captured > 0 || stdoutRedirected(s.Redirs)) {
				cm.Emits = c.joinEmits(cm.Emits, body)
			}
		}
		if c.curFunc != "" {
			// Inside a function body, a writer's text is kept as if its
			// output were redirected, for a call that redirects it.
			e := c.emitted(s, cmd, true)
			if len(cmd.Args) > 0 {
				// A function it calls writes for it too.
				e = c.joinEmits(e, c.funcEmits[cmd.Args[0].Lit()])
			}
			c.funcEmits[c.curFunc] = c.joinEmits(c.funcEmits[c.curFunc], e)
		}
	case *syntax.BinaryCmd:
		if c.chain == nil && c.cond == 0 && !runsApart(s) && plainAndList(cmd) {
			// A move before the list isn't one the list's cd - or popd may
			// go back through: only the list's own moves count.
			c.chain = cmd
			sc.startChain()
			c.walkBinary(cmd, sc, depth, via, in)
			c.chain = nil
			// A move in the list sets PWD for the rest of it (movedPWD).
			// After the list, the last move may have failed and left PWD
			// as it was before.
			sc.pwdReset = false
			break
		}
		c.walkBinary(cmd, sc, depth, via, in)
	case *syntax.Block:
		c.walkStmtsIn(cmd.Stmts, sc, depth, via, in)
	case *syntax.Subshell:
		c.walkStmtsIn(cmd.Stmts, c.copy(sc), depth, via, in)
	// A compound command reading a pipe or a redirect passes it on: the
	// first command it runs reads it, and any other reads what was left
	// (restOf). A loop runs its commands again, so every one in it reads
	// what was left.
	case *syntax.IfClause:
		first := in
		for cl := cmd; cl != nil; cl = cl.Else {
			cond := func() {
				c.cond++
				c.walkStmtsIn(cl.Cond, sc, depth, via, first)
				c.cond--
			}
			if cl == cmd {
				cond()
			} else {
				sc.mayRun(cond)
			}
			first = restOf(in)
			sc.mayRun(func() { c.walkStmtsIn(cl.Then, sc, depth, via, first) })
		}
	case *syntax.WhileClause:
		// The condition runs again before every iteration.
		round := c.loopInput(s, in)
		c.loop(sc, func(sc *scope) {
			c.cond++
			c.walkStmtsIn(cmd.Cond, sc, depth, via, round)
			c.cond--
			c.walkStmtsIn(cmd.Do, sc, depth, via, round)
		})
	case *syntax.ForClause:
		// The word list (in the statement's sweep) and a C-style loop's
		// init run once; its condition and post are arithmetic, read for
		// IFS in the sweep.
		if wi, ok := cmd.Loop.(*syntax.WordIter); ok && wi.Name != nil {
			c.noteValue(wi.Name.Value, c.itemsText(wi, sc))
		}
		// Before the loop's walk, which may forget the variables the items
		// and the probe read.
		c.followsItems = false
		judged, from := c.forItemWrites(cmd, sc, depth, via), len(c.cmds)
		follows := c.followsItems
		round := c.loopInput(s, in)
		c.loop(sc, func(sc *scope) {
			if wi, ok := cmd.Loop.(*syntax.WordIter); ok && wi.Name != nil {
				if wi.Name.Value == "IFS" {
					c.ifsSet = true
				}
				if c.lookupName(wi.Name.Value, false) {
					taintLookup(sc)
				}
				sc.unsetVar(wi.Name.Value)
				// The loop variable takes each word in turn: a variable
				// a program runs, or a special one, gets values the
				// walker doesn't read as it.
				c.execVar(wi.Name.Value, NonLiteral, wordInfo{}, sc, depth, via)
				if judged && c.opts.fillUnknown {
					sc.keepUnknown(wi.Name.Value)
				}
			}
			c.walkStmtsIn(cmd.Do, sc, depth, via, round)
		})
		for i, x := range c.cmds[from:] {
			c.cmds[from+i].ToItem = x.ToItem || follows && MovesUnread(x)
		}
	case *syntax.RepeatClause:
		round := c.loopInput(s, in)
		c.loop(sc, func(sc *scope) {
			c.walkStmtsIn(cmd.Do, sc, depth, via, round)
		})
	case *syntax.CaseClause:
		// One arm runs: its first command reads the input. An arm a ;& or
		// ;;& falls into reads what was left.
		for i, it := range cmd.Items {
			arm := in
			if i > 0 && cmd.Items[i-1].Op != syntax.Break {
				arm = restOf(in)
			}
			sc.mayRun(func() { c.walkStmtsIn(it.Stmts, sc, depth, via, arm) })
		}
	case *syntax.FuncDecl:
		if cmd.Name != nil {
			c.defineFunc(cmd.Name.Value)
			c.shiftDefined = c.shiftDefined || foldName(cmd.Name.Value) == "shift"
			c.setDefined = c.setDefined || foldName(cmd.Name.Value) == "set"
			c.moverDefined = c.moverDefined || isMover(cmd.Name.Value)
		}
		for _, n := range cmd.Names {
			c.defineFunc(n.Value)
			c.shiftDefined = c.shiftDefined || foldName(n.Value) == "shift"
			c.setDefined = c.setDefined || foldName(n.Value) == "set"
			c.moverDefined = c.moverDefined || isMover(n.Value)
		}
		if cmd.Body != nil {
			var names []string
			if cmd.Name != nil {
				names = append(names, cmd.Name.Value)
			}
			for _, n := range cmd.Names {
				names = append(names, n.Value)
			}
			prev := c.curFunc
			c.funcDepth++
			c.curFunc = "\x00func" + strconv.Itoa(c.funcDepth)
			c.funcEmits[c.curFunc] = ""
			fs := c.funcScope(sc)
			saved := c.defining
			c.defining = c.bodyOf(names)
			// The words a set in the body may bind are the body's own: they
			// are probed in the body alone, not in the text around it.
			outerMay, outerSeen := c.lostMay, c.lostMaySeen
			c.lostMay, c.lostMaySeen = nil, nil
			c.repeats++
			c.walkStmt(cmd.Body, fs, depth, via, nil)
			c.repeats--
			may := c.lostMay
			c.lostMay, c.lostMaySeen = outerMay, outerSeen
			if len(may) > 0 && !c.probing {
				c.unplacedProbe(nil, may, func(sub *classifier) {
					sub.walkStmt(cmd.Body, sub.funcScope(sc), depth, via, nil)
				})
			}
			c.defining = saved
			if !c.pwdSame(fs) {
				c.funcPWD = true
			}
			for _, n := range names {
				c.bindFunc(n, cmd.Body, sc)
			}
			c.runsByItself(names, cmd.Body, sc)
			body := c.funcEmits[c.curFunc]
			delete(c.funcEmits, c.curFunc)
			c.curFunc = prev
			c.funcDepth--
			for _, n := range names {
				c.funcEmits[n] = body
			}
			if prev != "" {
				// A function defined inside another writes for it too.
				c.funcEmits[prev] = c.joinEmits(c.funcEmits[prev], body)
			}
			// A call runs the body in the caller's shell, so a body
			// that changes directory or sources a file moves the caller.
			if why := movedBy(fs); why != "" {
				for _, n := range names {
					c.funcMoved(n, why)
				}
			}
		}
	case *syntax.TryClause:
		if cmd.Try != nil {
			// An error may end it part way.
			sc.mayRun(func() { c.walkStmtsIn(cmd.Try.Stmts, sc, depth, via, in) })
		}
		if cmd.Always != nil {
			c.walkStmtsIn(cmd.Always.Stmts, sc, depth, via, restOf(in))
		}
	case *syntax.TimeClause:
		if cmd.Stmt != nil {
			c.walkStmt(cmd.Stmt, sc, depth, via, in)
			if alt := timeProgramStmt(cmd.Stmt); alt != nil {
				c.walkStmt(alt, sc, depth, via, in)
			}
		}
	case *syntax.CoprocClause:
		if cmd.Stmt != nil {
			n := sc
			if !c.bgShared() {
				n = c.apartScope(sc)
			}
			c.walkStmt(cmd.Stmt, n, depth, via, in)
			if n != sc {
				c.noteApart(sc, n)
			}
		}
		// bash puts the coprocess's descriptors in a variable of its name,
		// but leaves a read-only one as it was. An attribute may be given
		// where the walk doesn't see it, so either may hold for any name:
		// one walk forgets the value and another keeps it (nameKept).
		if cmd.Name != nil && !c.nameKept {
			name := cmd.Name.Lit()
			if _, ok := sc.lookup(name); ok {
				c.nameTaken = true
			}
			sc.unsetVar(name)
		}
	case *syntax.DeclClause:
		c.walkDecl(cmd, sc, depth, via)
	case *syntax.TestDecl:
		if cmd.Body != nil {
			c.walkStmt(cmd.Body, c.copy(sc), depth, via, nil)
		}
	case *syntax.ArithmCmd, *syntax.TestClause, *syntax.LetClause:
		// Their substitutions ran in the sweep.
	default:
		c.unmodelled(sc, via)
	}
}

// forItemWrites records the items of a for loop whose body writes the
// loop variable's value: for f in .niwa/*; do rm "$f"; done writes what the
// glob matches. The body is probed with the variable standing for a matched
// file. A loop with no in iterates the positional parameters, each one a
// shell's -c text binds (bindPositional). A literal item is a write
// target, and a glob item is one for the gate to expand. Where the variable
// is only part of what the body writes (cp x out/$f, cd "$d" && rm x),
// forItemPaths records the items in its place. It reports whether every
// target the body writes through the variable was recorded with every item.
func (c *classifier) forItemWrites(cmd *syntax.ForClause, sc *scope, depth int, via string) (all bool) {
	wi, ok := cmd.Loop.(*syntax.WordIter)
	if !ok || wi.Name == nil || c.tripped {
		return false
	}
	var items []arg
	// A bare for loop after a shift the walker didn't follow iterates
	// words it can't place.
	lost := !wi.InPos.IsValid() && sc.posFrom > 0
	// The parameters of a function being defined are its calls' to bind.
	bound := wi.InPos.IsValid() || c.defining != nil
	if wi.InPos.IsValid() {
		items = c.evalArgs(wi.Items, sc)
	} else {
		// $1 to $# as bound, skipping one only known at run time, or, with
		// $# unknown, $1 and on until one isn't bound; and $@ when it holds
		// the match. In a probe with $@ unbound (find -exec sh -c ... {} +,
		// the match as $0), the parameters are the matched files.
		count := -1
		if v, ok := sc.lookup("#"); ok {
			if n, err := strconv.Atoi(v); err == nil {
				count = n
				bound = bound || !lost
			}
		}
		for k := 1; count >= 0 && k <= count || count < 0; k++ {
			v, ok := sc.lookup(strconv.Itoa(k))
			if !ok {
				if count < 0 {
					break
				}
				continue
			}
			items = append(items, arg{val: v, literal: true})
		}
		at, atOK := sc.lookup("@")
		switch {
		case atOK && strings.Contains(at, findMatch):
			items = append(items, arg{val: at, literal: true})
		case !atOK && c.probing:
			items = append(items, arg{val: findMatch, literal: true})
		}
	}
	if len(items) == 0 && !lost {
		return bound // a list of no words runs no body
	}
	if holdsList(items) && !c.bodyOnlyPrints(cmd, sc) {
		c.opts.limits.note(ReasonBraceWords)
	}
	name := wi.Name.Value
	sub := c.probeMatch(func(sub *classifier) {
		bsc := sub.copy(sc)
		bsc.setVar(name, findMatch)
		// Held as a name read fills is, so it stands for the match in a
		// scope an earlier call broke too.
		sub.probeRead[name] = bsc
		sub.walkStmts(cmd.Do, bsc, depth, via)
	})
	if c.probing {
		// A probe around this one fills in the words an item holding the
		// match may be (unplacedWrites), so it gets the body's globs of the
		// variable with that item in its place: rm "$f"/*.
		var held []arg
		for _, it := range items {
			if strings.Contains(it.val, findMatch) {
				held = append(held, it)
			}
		}
		c.fillGlobs(sub.cmds, held)
	}
	writes := matchInputsOf(slices.DeleteFunc(slices.Clone(sub.writes), func(w WriteTarget) bool { return w.inLoop }))
	if lost && (sub.writesMatch() || slices.ContainsFunc(sub.cmds, globsMatch)) {
		c.readLost(sc)
	}
	from, fate := len(c.writes), c.fate
	c.fate = matchFate(sub.writes)
	c.addInputs(writes, func() {
		for _, it := range items {
			if it.literal || it.glob {
				c.addWrite(it.val, sc, via)
			}
		}
	})
	c.fate = fate
	to := len(c.writes)
	all = c.forItemPaths(cmd, sub, name, items, sc, depth, via) && bound
	// The paths the items stand for come before the items themselves, so a
	// refusal shows the file ($d/x) rather than the item ($d).
	if from < to && to < len(c.writes) {
		c.writes = slices.Concat(c.writes[:from], c.writes[to:], c.writes[from:to])
	}
	return all
}

// loopWork counts what forItemPaths does over one line: the names it filled
// in (MaxLoopNames), and steps and expanded bytes of its own, under
// MaxSteps and MaxExpansion. They aren't the line's, so a line reaches its
// own limits where it would without the filling in; past these the loops left
// keep their variables as words known only at run time, and the line is
// refused (ReasonLoopWork) when one of them had to be filled in and does more
// than print. counted holds what the names were counted for: a line is walked
// more than once, and the same loop writing the same targets counts once.
type loopWork struct {
	steps, expanded, names int
	counted                map[string]bool
}

// onLoopWork makes c count on its loopWork until the returned function is
// called, which puts the line's own counts back. Inside a probe forItemPaths
// makes, the counts are loopWork's already.
func (c *classifier) onLoopWork() (done func()) {
	if c.loopDepth > 0 {
		return func() {}
	}
	if c.loopWork == nil {
		c.loopWork = &loopWork{}
	}
	steps, expanded := c.steps, c.expanded
	c.steps, c.expanded = c.loopWork.steps, c.loopWork.expanded
	return func() {
		if c.tripped {
			c.takesOver()
		}
		c.loopWork.steps, c.loopWork.expanded = c.steps, c.expanded
		c.steps, c.expanded, c.tripped = steps, expanded, false
	}
}

// forItemPaths records what a for loop's body writes through its variable
// where the variable is part of a path or of the directory the body is in:
// each target once for every item, with the item in the variable's place, as
// if the name were written out. An item holding a plain $PWD or $HOME the
// walker may read (readItems) is the path it stands for, and is recorded
// where the variable is the whole target too, which forItemWrites, with the
// item only known at run time, doesn't. first is forItemWrites' probe of the
// body. When it found such a target, or the loop names $HOME or $PWD, which it
// doesn't read, the body is probed again, the variable holding a mark of its
// own, so that an outer loop's variable or a parameter in the same path isn't
// taken for this one. Where the walker doesn't know the directory, as in a
// function's body, a third probe follows the body's moves to the items
// (inItemDir). A target that still holds a part known only at run time
// is left out, unless a probe around this one fills it in. A loop past
// MaxLoopNames, or past loopWork's limits, records nothing here. lineLimits
// notes ReasonLoopNames when the loop writes such a target, or a whole item
// filled in here for its $HOME or $PWD; ReasonLoopWork unless the body only
// prints; and ReasonBraceWords for a range with too many words, when the body
// writes or reads files through the variable. It reports whether no target was
// left out.
func (c *classifier) forItemPaths(cmd *syntax.ForClause, first *classifier, name string, items []arg, sc *scope, depth int, via string) (all bool) {
	holds := func(w WriteTarget, mark string) bool {
		return strings.Contains(w.Path, mark) || strings.Contains(w.Dir, mark) || strings.Contains(w.NameIn, mark)
	}
	here := sc.dirOrEmpty()
	whole := func(w WriteTarget, mark string) bool { return w.Path == mark && w.Dir == here && w.NameIn == "" }
	isKnown := func(a arg) bool {
		return a.val != "" && (a.literal || a.glob && !strings.Contains(a.val, NonLiteral))
	}
	if c.tripped {
		return false
	}
	limits, home, over := c.opts.limits, namesVar("HOME", cmd) || namesVar("PWD", cmd), holdsRange(items, "")
	filled := map[string]bool{}
	part := func(mark string) func(WriteTarget) bool {
		return func(w WriteTarget) bool { return holds(w, mark) && !whole(w, mark) }
	}
	done := c.onLoopWork()
	defer func() {
		if c.tripped && !c.bodyOnlyPrints(cmd, sc) {
			limits.note(ReasonLoopWork)
		}
		done()
	}()
	read := c.readItems(cmd, items, sc, depth, via)
	var known []arg
	for i, a := range items {
		if !isKnown(a) && isKnown(read[i]) {
			a = read[i]
			filled[a.val] = true
		}
		if isKnown(a) {
			known = append(known, a)
		}
	}
	allKnown := len(known) == len(items)
	c.followsItems = allKnown && !slices.ContainsFunc(first.cmds, MovesUnread)
	items = known
	if c.tripped || !over && (len(items) == 0 || sc.dirKnown && !home && !slices.ContainsFunc(first.writes, part(findMatch)) &&
		!slices.ContainsFunc(first.redirectGlobs, part(findMatch)) && !slices.ContainsFunc(first.cmds, globsMatch) &&
		!slices.ContainsFunc(slices.Concat(first.cmds, first.reads), func(x Command) bool { return readsMatch(x, findMatch) })) {
		return !c.tripped
	}
	loops := c.loopDepth + 1
	mark := findMatch + "-item" + strconv.Itoa(loops) + "-"
	if over {
		mark = rangeMark + strconv.Itoa(loops) + "-"
	}
	probe := func(dir string, known bool) *classifier {
		return c.probeMatch(func(sub *classifier) {
			if !c.probing || c.bodyProbe {
				sub.bodyProbe, sub.homeUnsure, sub.pwdUnsure = true, c.homeUnsure, c.pwdUnsure
			}
			bsc := sub.copy(sc)
			bsc.dir, bsc.dirKnown = dir, known
			bsc.setVar(name, mark)
			sub.probeRead[name] = bsc
			sub.loopDepth, sub.loopName, sub.loopMark = loops, name, mark
			sub.walkStmts(cmd.Do, bsc, depth, via)
		})
	}
	sub := probe(sc.dir, sc.dirKnown)
	probed, moved := sub.cmds, sub
	if !sc.dirKnown {
		moved = probe(awayDir, true)
		sub.writes = append(sub.writes, inItemDir(moved.writes, mark, c.opts.Cwd)...)
		sub.redirectGlobs = append(sub.redirectGlobs, inItemDir(moved.redirectGlobs, mark, c.opts.Cwd)...)
		probed = slices.Concat(probed, globsInItemDir(moved.cmds, mark))
	}
	if c.tripped {
		return false
	}
	// This probe reads a $PWD before the variable too.
	c.followsItems = allKnown && !slices.ContainsFunc(sub.cmds, MovesUnread)
	if over && slices.ContainsFunc(slices.Concat(sub.writes, sub.redirectGlobs), func(w WriteTarget) bool { return holds(w, mark) }) {
		limits.note(ReasonBraceWords)
	}
	parts := slices.ContainsFunc(slices.Concat(sub.writes, sub.redirectGlobs), part(mark)) ||
		slices.ContainsFunc(probed, func(x Command) bool { return writesWord(x, mark) })
	tooMany := func() bool {
		if parts || len(filled) > 0 && slices.ContainsFunc(sub.writes, func(w WriteTarget) bool { return whole(w, mark) }) {
			limits.note(ReasonLoopNames)
		}
		// The reads are filled in whatever becomes of the writes.
		c.fillReads(sub, mark, items, here)
		c.takesOver()
		return false
	}
	marked := func(ws []WriteTarget) []WriteTarget {
		return distinct(slices.DeleteFunc(slices.Clone(ws), func(w WriteTarget) bool { return !holds(w, mark) }))
	}
	targets := func(p *classifier, probed []Command) (writes, globs []WriteTarget, cmds []Command) {
		if c.opts.takes != nil {
			return onlyTakes(marked(p.writes)), nil, nil
		}
		return marked(p.writes), marked(p.redirectGlobs), slices.DeleteFunc(slices.Clone(probed), func(x Command) bool {
			in := x.Dir + " " + strings.Join(x.Patterns, " ")
			return !globsMatch(x) || !strings.Contains(in, mark) || !c.probing && strings.Contains(strings.ReplaceAll(in, mark, ""), findMatch)
		})
	}
	writes, globs, cmds := targets(sub, probed)
	// The probe that knows the directory finds each target once, where the
	// other may find it too, so its targets are the ones counted.
	w, g, x := targets(moved, moved.cmds)
	// An inner loop's targets are among these already, one for each of its
	// items, so the product is of all the loops around the body.
	names := len(items) * (len(w) + len(g) + len(x))
	if !parts {
		// Every write is of an item as it is, one name however often, and
		// forItemWrites has judged all but those filled in here.
		names = len(items)*len(x) + len(filled)*min(len(w), 1)
	}
	if names > MaxLoopNames {
		return tooMany()
	}
	// What becomes of a target is left out: it adds no name.
	if key := fmt.Sprint(items, withoutFate(writes), withoutFate(globs), cmds); !c.probing && !c.loopWork.counted[key] {
		if names += c.loopWork.names; names > MaxLoopNames {
			return tooMany()
		}
		if c.loopWork.counted == nil {
			c.loopWork.counted = map[string]bool{}
		}
		c.loopWork.names, c.loopWork.counted[key] = names, true
	}
	all = true
	lost := false
	fill := func(ws []WriteTarget, globs bool) (out []WriteTarget) {
		for _, w := range ws {
			for _, a := range items {
				t, ok := w, true
				if whole(w, mark) {
					if !filled[a.val] || globs {
						continue
					}
					t.Path = a.pattern()
				} else {
					t, ok = fillItem(w, mark, a, here, globs)
				}
				if !ok || !c.probing && holds(t, findMatch) {
					all = false
					continue
				}
				if !c.step() || !c.grow(0, len(t.Path)+len(t.Dir)+len(t.NameIn)) {
					all = false
					return out
				}
				t.elsewhere, t.ownName, t.inLoop = w.elsewhere && c.probing, false, c.probing
				if path.IsAbs(t.Path) && !path.IsAbs(t.Dir) {
					t.Dir = ""
				}
				lost = lost || t.Dir == "" && !path.IsAbs(t.Path)
				out = append(out, t)
				if u := w; here == "" && filled[a.val] && fromItem(&u, mark) {
					// $PWD in the list is the loop's directory, wherever the
					// body has moved.
					if u, ok = fillItem(u, mark, a, here, globs); ok && (c.probing || !holds(u, findMatch)) {
						u.elsewhere, u.ownName, u.inLoop = t.elsewhere, false, t.inLoop
						lost, out = true, append(out, u)
					}
				}
			}
		}
		return out
	}
	c.writes = append(c.writes, fill(writes, false)...)
	c.redirectGlobs = append(c.redirectGlobs, fill(globs, true)...)
	literal := slices.DeleteFunc(slices.Clone(items), func(a arg) bool { return !a.literal })
	all = all && (len(cmds) == 0 || len(literal) == len(items))
	from := len(c.cmds)
	c.fillGlobsAt(cmds, mark, literal)
	if here == "" && len(filled) > 0 {
		own := slices.DeleteFunc(slices.Clone(literal), func(a arg) bool { return !filled[a.val] })
		c.fillGlobsAt(globsFromItem(cmds, mark), mark, own)
	}
	c.fillReads(sub, mark, items, here)
	for i := range c.cmds[from:] {
		c.cmds[from+i].LoopItem = true
	}
	// A relative target where the shell may be anywhere is unresolved
	// (addWrite), which the probe recorded.
	for _, o := range sub.ops {
		if lost && o.Kind == Unresolved && moveRank(o.Reason) > 0 {
			c.addOp(o)
		}
	}
	return all
}

// MovesUnread reports whether cmd is a cd, chdir or pushd to a directory known
// only at run time, one to a loop's known items apart (Command.ToItem).
func MovesUnread(cmd Command) bool {
	return !cmd.ToItem && slices.Contains(cmd.Argv, NonLiteral) && slices.Contains([]string{"cd", "chdir", "pushd"}, path.Base(cmd.Argv[0]))
}

// awayDir stands for the directory a loop runs in where the walker doesn't
// know it, in a probe of the body, so that a cd to an item can be followed. It
// is deep enough for a body's cd .. to stay in it, and no path holds it.
var awayDir = strings.Repeat("/"+awayPart, 32)

const awayPart = "\x05"

// fromAway returns p, a path in awayDir or in a directory above it, as the way
// there from awayDir, ending in a slash, and any other path as it is. Names in
// front that by their text lead back to the root, as in "/$PWD" and
// "/tmp/..$PWD", count for nothing.
func fromAway(p string) string {
	if i := strings.LastIndex(p, awayDir); i > 0 && path.Clean(p[:i]) == "/" {
		p = p[i:]
	}
	up := ""
	for d := awayDir; d != "/"; d = path.Dir(d) {
		if rest, in := strings.CutPrefix(p+"/", d+"/"); in {
			return up + rest
		}
		up += "../"
	}
	return p
}

// fromItem drops the directory in front of the item in w, where the body moved
// to one known by its full path, and reports whether there was one.
func fromItem(w *WriteTarget, mark string) bool {
	at := strings.Index(w.Dir, mark)
	switch {
	case !path.IsAbs(w.Dir):
		return false
	case at > 0:
		w.Dir = w.Dir[at:]
	case strings.HasPrefix(w.Path, mark):
		w.Dir = ""
	default:
		return false
	}
	return true
}

// globsFromItem is fromItem for the glob operands of cmds, those that don't
// start at the item left out.
func globsFromItem(cmds []Command, mark string) (out []Command) {
	for _, x := range cmds {
		if !path.IsAbs(x.Dir) {
			continue
		}
		dir := ""
		if at := strings.Index(x.Dir, mark); at > 0 {
			dir = x.Dir[at:] + "/"
		}
		x.Dir, x.NamesIn, x.Patterns = "", "", slices.Clone(x.Patterns)
		for i, p := range x.Patterns {
			switch {
			case p == "" || strings.HasPrefix(p, mark):
			case dir != "" && !path.IsAbs(p):
				x.Patterns[i] = dir + p
			default:
				x.Patterns[i] = ""
			}
		}
		out = append(out, x)
	}
	return out
}

// inItemDir returns those of ws, targets of a probe in awayDir, that lie in a
// directory named through the loop's variable (mark), or that a loop in the
// body filled in, each as a path from the directory the loop runs in. "/x$PWD"
// names another place, read with cwd, where the line starts, as the loop's
// directory. As a path of git's it counts as the whole folder git runs in.
func inItemDir(ws []WriteTarget, mark, cwd string) (out []WriteTarget) {
	for _, w := range ws {
		dir := fromAway(w.Dir)
		if path.IsAbs(dir) || !strings.Contains(dir, mark) && !w.inLoop {
			continue
		}
		w.Dir = ""
		if take, is := strings.CutPrefix(w.Path, takeMark); is {
			rel, p, _ := strings.Cut(take, takeMark)
			if path.IsAbs(p) {
				// Git reads a path from the directory it runs in, so one
				// in awayDir becomes the way there from dir.
				if to, err := filepath.Rel(dir, fromAway(p)); err == nil {
					p = to
				}
			}
			if strings.Contains(p, awayPart) {
				// awayDir in another place, as in ":(literal)$PWD" and
				// "/x$PWD": the whole folder.
				p = "."
			}
			w.Path, w.Via = takeMark+strings.TrimSuffix(dir, "/")+rel+takeMark+p, w.Via+takeInItem
		} else if !path.IsAbs(w.Path) {
			w.Path = dir + w.Path
		} else if to := fromAway(w.Path); path.IsAbs(cwd) && strings.Contains(to, awayPart) {
			// With Dir set fillItem leaves a glob item out, as it does where
			// the directory is known.
			w.Path, w.Dir = strings.ReplaceAll(w.Path, awayDir, cwd), dir
		} else if !path.IsAbs(to) {
			if w.Path = strings.TrimSuffix(to, "/"); w.Path == mark {
				// A bare mark is an item itself, which forItemWrites judges.
				w.Path = "./" + mark
			}
		}
		if !strings.Contains(w.Path+w.Dir+w.NameIn, awayPart) {
			out = append(out, w)
		}
	}
	return out
}

// globsInItemDir is inItemDir for the glob operands of cmds.
func globsInItemDir(cmds []Command, mark string) (out []Command) {
	for _, x := range cmds {
		dir := fromAway(x.Dir)
		if path.IsAbs(dir) || !strings.Contains(dir, mark) && !x.LoopItem {
			continue
		}
		x.Dir, x.NamesIn, x.Patterns = "", "", slices.Clone(x.Patterns)
		for i, p := range x.Patterns {
			if p != "" && !path.IsAbs(p) {
				p = dir + p
			}
			if strings.Contains(p, awayPart) {
				p = ""
			}
			x.Patterns[i] = p
		}
		out = append(out, x)
	}
	return out
}

// readItems returns items, the words of cmd's list, with a plain $HOME and
// $PWD read as the directories they hold where that is known (homeReadable,
// pwdReadable), as an operand of a command is read, and otherwise $PWD as .
// (pwdShaped).
func (c *classifier) readItems(cmd *syntax.ForClause, items []arg, sc *scope, depth int, via string) []arg {
	wi, ok := cmd.Loop.(*syntax.WordIter)
	if !ok || !wi.InPos.IsValid() || !usesVar("HOME", wi.Items...) && !usesVar("PWD", wi.Items...) {
		return items
	}
	var out []arg
	read := func() { out = c.evalArgs(wi.Items, sc) }
	if inner := read; c.homeReadable(sc, depth, via, nil) {
		read = func() { c.withHome(inner) }
	}
	if inner := read; c.pwdReadable(sc, depth, via) {
		read = func() { c.withPWD(inner) }
	} else if sc.sourced == "" && c.pwdShaped(wi.Items, sc) {
		read = func() { c.withPWDAs(".", inner) }
	}
	if read(); len(out) != len(items) {
		return items
	}
	return out
}

// fillItem returns w, a target holding mark, with the loop item a in mark's
// place, for a loop in the directory here. pattern says w's Path is itself a
// glob. A glob item expands in here before the body runs, so it is filled in
// only where that can be said: as the start of the path, or as what the body
// writes in a directory (WriteTarget.NameRel).
func fillItem(w WriteTarget, mark string, a arg, here string, pattern bool) (WriteTarget, bool) {
	t := w
	if a.literal {
		t.Path, t.NameIn = strings.ReplaceAll(w.Path, mark, a.val), fillDirAt(w.NameIn, mark, a.val)
		t.Dir = fillDirAt(w.Dir, mark, a.val)
		return t, t.Path != ""
	}
	if pattern || w.NameIn != "" {
		return t, false
	}
	item := a.pattern()
	switch in, last := strings.CutSuffix(w.Path, mark); {
	case strings.Contains(w.Dir, mark):
		if path.IsAbs(w.Path) {
			return t, false
		}
		t.Path = fillDirAt(w.Dir, mark, item) + "/" + strings.ReplaceAll(w.Path, mark, item)
	case last && !strings.Contains(in, mark) && (in == "" || strings.HasSuffix(in, "/")) && (path.IsAbs(in) || w.Dir != ""):
		if !path.IsAbs(in) {
			in = w.Dir + "/" + in
		}
		t.Path, t.NameIn, t.NameRel = item, in, true
	case strings.HasPrefix(w.Path, mark) || w.Path == "./"+mark:
		t.Path = strings.ReplaceAll(strings.TrimPrefix(w.Path, "./"), mark, item)
	default:
		return t, false
	}
	t.Dir = here
	return t, true
}

// unmodelled marks a syntax node or word part the walker has no case for:
// what it runs isn't known, so it could be anything. sc may be nil where
// the caller has no scope (a here-document body).
func (c *classifier) unmodelled(sc *scope, via string) {
	dir := ""
	if sc != nil {
		dir = sc.dirOrEmpty()
	}
	c.addOp(Operation{Kind: Unresolved, CouldBe: c.catalog(), Reason: ReasonUnmodelled, Dir: dir, Via: via})
}

// loop walks the part of a loop that repeats. Its first walk, on a copy
// that records what it writes, stands for the first iteration. Every
// variable it assigned or forgot is then forgotten, a changed directory
// becomes unknown and a changed git configuration or alias non-literal, and
// the second walk stands for every later iteration, which sees what the
// earlier ones left. The same is forgotten again after the loop, since it
// may run any number of times, none included. A statement off the
// allowlist in the body (a function call, eval, read, source) breaks the
// variables, as it does outside a loop.
func (c *classifier) loop(sc *scope, body func(*scope)) {
	entry := c.copy(sc)
	probe := c.copy(sc)
	probe.written = map[string]bool{}
	c.repeats++
	defer func() { c.repeats-- }()
	body(probe)
	forgetChanges(sc, entry, probe)
	outer := sc.written
	sc.written = map[string]bool{}
	for name := range probe.written {
		sc.written[name] = true
	}
	body(sc)
	forgetChanges(sc, entry, sc)
	if outer != nil {
		for name := range sc.written {
			outer[name] = true
		}
	}
	sc.written = outer
}

// loseDir records a directory change the walker doesn't follow, for reason
// (ReasonSourced, ReasonMovedDir or ReasonMovedJoined, each of which
// moveRank ranks): the directory is unknown, and a later
// relative write target is unresolved until a cd to a known directory. The
// move may also have changed the previous directory and the stack.
func (s *scope) loseDir(reason string) {
	s.dirKnown, s.sourced, s.moved, s.movedWhy = false, reason, true, reason
	if s.sourcedEver == "" {
		s.sourcedEver = reason
	}
	s.homeAt = ""
	s.forgetMoves()
}

// backToUnfollowed is a move past what the line itself went through: a cd
// - or cd ~- with no previous directory the walker saw set, a popd past the
// stack the line built, a rotating pushd, or zsh's cd +N and -N. It goes to
// a directory the walker doesn't know, which may be any the line was in, a
// protected one included. A later relative write target is unresolved: for the first
// sourced file or other unfollowed move earlier in the line when there was
// one, and otherwise for ReasonMovedJoined when the move follows another on
// one list of plain commands joined by && (classifier.chain, oldSet), or
// ReasonMovedDir.
func (s *scope) backToUnfollowed(joined bool) {
	why := s.sourcedEver
	switch {
	case why != "":
	case joined:
		why = ReasonMovedJoined
	default:
		why = ReasonMovedDir
	}
	s.loseDir(why)
}

// movedBy reads the scope eval text, a trap handler or a function body was
// walked in: the reason its run leaves the caller's directory unfollowed, or
// "" when the text neither changes directory nor sources a file.
func movedBy(walked *scope) string {
	switch {
	case walked.movedWhy != "":
		return walked.movedWhy
	case walked.moved:
		return ReasonMovedDir
	}
	return ""
}

// forgetChanges makes dst forget what after changed relative to entry.
// Positional parameters a pass replaced or lost are lost after it
// (losePositional), not unknown: the pass may not have run, so a later read
// may still be any word they held.
func forgetChanges(dst, entry, after *scope) {
	if after.drops != entry.drops {
		dst.breakOthers()
	}
	if after.broken {
		dst.broken = true
	}
	if after.sealed {
		dst.seal()
	}
	lose := after.posFrom != entry.posFrom || !slices.Equal(after.posMay, entry.posMay)
	for name := range after.written {
		lose = lose || isPositionalVar(name)
	}
	if lose {
		dst.addPositional(after)
	}
	for name := range after.written {
		dst.dropVar(name)
	}
	if after.dir != entry.dir || after.dirKnown != entry.dirKnown {
		dst.dirKnown = false
	}
	if after.homeAt != entry.homeAt {
		dst.homeAt = ""
	}
	// A pass that changes the previous directory or the stack leaves either
	// unknown for the next pass and after the loop.
	if after.oldSet != entry.oldSet || after.old != entry.old {
		dst.oldSet = false
	}
	if after.stackBroken != entry.stackBroken || !slices.Equal(after.stack, entry.stack) {
		dst.stackBroken = true
	}
	if after.oldWritten {
		dst.oldWritten = true
	}
	if after.stackWritten {
		dst.stackWritten = true
	}
	for k, v := range after.gitCfg {
		if ev, ok := entry.gitCfg[k]; !ok || ev != v {
			dst.gitCfg[k] = NonLiteral
		}
	}
	for k := range entry.gitCfg {
		if _, ok := after.gitCfg[k]; !ok {
			dst.gitCfg[k] = NonLiteral
		}
	}
	// A name any pass exports may reach a later command: with its value
	// forgotten above, a child or git sees an unknown value, not none.
	for k := range after.exported {
		dst.exported[k] = true
	}
	if after.allexport {
		dst.allexport = true
	}
	if after.ghMoved {
		dst.ghMoved = true
	}
	if after.homeWritten {
		dst.homeWritten = true
	}
	if after.pwdWritten {
		dst.pwdWritten = true
	}
	if !after.pwdLater {
		dst.pwdLater = false
	}
	if after.sourced != "" {
		dst.sourced = after.sourced
	}
	if after.sourcedEver != "" && dst.sourcedEver == "" {
		dst.sourcedEver = after.sourcedEver
	}
	if after.moved {
		dst.moved = true
	}
	if after.movedWhy != "" {
		dst.movedWhy = after.movedWhy
	}
	for k, v := range after.aliases {
		if ev, ok := entry.aliases[k]; !ok || ev != v {
			dst.aliases[k] = &alias{literal: false}
		}
	}
}

// itemsText joins a for loop's words, for noteValue: each is a value the
// loop variable takes.
func (c *classifier) itemsText(wi *syntax.WordIter, sc *scope) string {
	var parts []string
	for _, a := range c.evalArgs(wi.Items, sc) {
		parts = append(parts, a.val)
	}
	return strings.Join(parts, " ")
}

// funcScope is the scope a function body is walked in. The body runs at a
// call, with the variables, directory and git configuration of that point,
// which the text may change after the definition, so no variable from the
// definition's scope resolves and the directory is unknown. HOME is one of
// those variables, and a call may set it (HOME=/x f), so the body's home
// isn't known either. Assignments in the body itself still resolve for
// later uses in the body.
func (c *classifier) funcScope(sc *scope) *scope {
	n := c.copy(sc)
	n.resetVars(map[string]string{})
	n.broken, n.sealed = false, false
	n.held = nil
	n.apart = true
	// A call binds the body's own positional parameters, so the words a
	// set before the definition may have bound aren't what the body reads.
	n.posMay = nil
	n.dirKnown = false
	n.homeAt = ""
	n.homeWritten = true
	n.pwdWritten = true
	n.pwdLater = !sc.pwdWritten || sc.pwdLater
	if c.funcCfgUnknown {
		n.cfgUnknown = true
	}
	return n
}

// pipeFilters pass the lines they read on, some of them, in another order or
// cut down: what a find prints still names files under its paths after them.
var pipeFilters = map[string]bool{
	"sort": true, "uniq": true, "grep": true, "egrep": true, "fgrep": true, "rg": true,
	"head": true, "tail": true, "tee": true, "cat": true, "tac": true, "sed": true,
	"cut": true, "tr": true,
}

// walkBinary walks a list (&&, ||) or a pipeline.
func (c *classifier) walkBinary(b *syntax.BinaryCmd, sc *scope, depth int, via string, in *stdin) {
	switch b.Op {
	case syntax.Pipe, syntax.PipeAll:
		c.captured++
		c.pipeOutOf, c.pipeKeepsOf = nil, nil
		c.walkStmt(b.X, c.copy(sc), depth, via, in)
		c.captured--
		// The parser nests a pipeline to the left: when the left side is a
		// pipeline its walk just worked out what it writes, from the same
		// scope and input, and handed it up. Otherwise (a walk cut short)
		// it is worked out here.
		var out *stdin
		xb, xPipe := b.X.Cmd.(*syntax.BinaryCmd)
		if xPipe && xb == c.pipeOutOf && c.pipeOut != nil {
			out = c.pipeOut
		} else {
			out = c.pipeOutput(b.X, sc, in)
		}
		keeps, keepsKnown := c.pipeKeeps, xPipe && xb == c.pipeKeepsOf
		c.pipeOutOf, c.pipeOut, c.pipeKeepsOf = nil, nil, nil
		// The last stage is the command this pipe feeds, whatever body the
		// pipeline is in (stdin.body).
		out = fedByPipe(out)
		// What this pipeline writes, for a | above it, from the scope as it
		// stands before the last stage's walk.
		mine := c.pipeOutput(b.Y, sc, out)
		last := c.copy(sc)
		names := last.assignedIn(func() { c.walkStmt(b.Y, last, depth, via, out) })
		// zsh runs a pipeline's last command in this shell (bash does
		// under lastpipe), so a directory it changes may be the line's.
		if why := movedBy(last); why != "" {
			sc.loseDir(why)
		}
		if !c.allowlisted(b.X, sc) || !c.allowlisted(b.Y, sc) {
			sc.broken = true
		}
		if !keepsKnown {
			keeps = c.keepsVarsStmt(b.X, sc)
		}
		keeps = keeps && c.keepsVarsStmt(b.Y, sc)
		if !keeps {
			// zsh runs the last stage in this shell, which may set the
			// positional parameters (cat | set -- x).
			if sc.holdsPositional() && c.pipeChangesPositional(b, sc) {
				sc.breakVars()
			} else {
				sc.breakOthers()
			}
		}
		if last.sealed {
			sc.seal()
		}
		// What the last stage assigns holds after it in zsh and not in bash.
		sc.unsettle(names)
		c.pipeOutOf, c.pipeOut = b, mine
		c.pipeKeepsOf, c.pipeKeeps = b, keeps
	default:
		// The left of && and || is a condition: a list there is no chain.
		// Inside a group reading a pipe (| (cd d && sh)), the right side
		// reads what the left left.
		pre := c.bareExecInput(b.X, sc, in)
		// In A && B && C, C runs only after B did, so what B assigns is
		// settled in C and unsettled only after the whole list.
		inner := c.andInner == b
		c.andInner, c.andNames = nil, nil
		if x, ok := b.X.Cmd.(*syntax.BinaryCmd); ok && b.Op == syntax.AndStmt && x.Op == syntax.AndStmt &&
			!b.X.Negated && !b.X.Background && !b.X.Coprocess {
			c.andInner = x
		}
		c.cond++
		c.walkStmt(b.X, sc, depth, via, in)
		c.cond--
		left := c.andNames
		c.andInner, c.andNames = nil, nil
		right := restOf(in)
		if next := c.execInput(b.X, pre, in); next != nil {
			// exec < f && sh: the right side reads what the left's exec set.
			right = next.orNone()
		}
		names := sc.assignedIn(func() { c.walkStmt(b.Y, sc, depth, via, right) })
		c.andNames = nil
		for name := range left {
			names[name] = true
		}
		if inner {
			c.andNames = names
		} else {
			sc.unsettle(names)
		}
	}
}

// emitted is Command.Emits for the simple command call of statement s:
// the source text an echo, print or printf writes (after any command,
// builtin or exec prefix), or the here-document and here-string bodies any
// command reads, when that output goes to a file, a pipe or a substitution
// (captured, or an output redirect of s), or "" otherwise. A command
// reading a body counts as writing it out too when it has an operand,
// which could name the file it writes (tee "$F", dd of="$F",
// cp /dev/stdin "$F").
func (c *classifier) emitted(s *syntax.Stmt, call *syntax.CallExpr, captured bool) string {
	args := call.Args
	for len(args) > 0 && prefixWords[args[0].Lit()] {
		args = args[1:]
		for len(args) > 0 && strings.HasPrefix(args[0].Lit(), "-") {
			args = args[1:]
		}
	}
	if len(args) == 0 {
		return ""
	}
	name := args[0].Lit()
	if name == "" {
		return ""
	}
	out := captured || stdoutRedirected(s.Redirs)
	var words []syntax.Node
	switch foldName(path.Base(name)) {
	case "echo", "print", "printf":
		for _, a := range args[1:] {
			words = append(words, a)
		}
	}
	bodies := false
	for _, r := range s.Redirs {
		switch {
		case (r.Op == syntax.Hdoc || r.Op == syntax.DashHdoc) && r.Hdoc != nil:
			words, bodies = append(words, r.Hdoc), true
		case r.Op == syntax.WordHdoc && r.Word != nil:
			words, bodies = append(words, r.Word), true
		}
	}
	if bodies {
		for _, a := range args[1:] {
			if !strings.HasPrefix(a.Lit(), "-") {
				out = true
				break
			}
		}
	}
	if !out || len(words) == 0 {
		return ""
	}
	if c.opts.emptyCall == nil || *c.opts.emptyCall {
		defer leaveOutEmptyCalls(words)()
	}
	p := syntax.NewPrinter()
	var b strings.Builder
	for i, w := range words {
		if i > 0 {
			b.WriteByte(' ')
		}
		// Writing to a strings.Builder can't fail.
		_ = p.Print(&b, w)
	}
	return b.String()
}

// leaveOutEmptyCalls takes the calls with neither words nor assignments out
// of the statements in words, and returns what puts them back.
// splitNumberWords gives a statement of redirects alone such a call, and the
// printer can't print one: it asks a call for its position, which is its
// first word's or assignment's. Without the call the statement prints as its
// redirects.
func leaveOutEmptyCalls(words []syntax.Node) (putBack func()) {
	calls := map[*syntax.Stmt]*syntax.CallExpr{}
	for _, w := range words {
		syntax.Walk(w, func(n syntax.Node) bool {
			if s, ok := n.(*syntax.Stmt); ok {
				if call, ok := s.Cmd.(*syntax.CallExpr); ok && len(call.Args) == 0 && len(call.Assigns) == 0 {
					calls[s] = call
					s.Cmd = nil
				}
			}
			return true
		})
	}
	return func() {
		for s, call := range calls {
			s.Cmd = call
		}
	}
}

// prefixWords run the words after them (and their options) as the command.
var prefixWords = map[string]bool{"command": true, "builtin": true, "exec": true, "nocorrect": true, "noglob": true}

// stdoutRedirected reports whether rs send standard output anywhere but
// the terminal: to a file (>, >>, >|, &>, <>) or to another descriptor
// (>&3).
func stdoutRedirected(rs []*syntax.Redirect) bool {
	for _, r := range rs {
		if !fdIs(r.N, "1", "1") {
			continue
		}
		switch r.Op {
		case syntax.RdrOut, syntax.AppOut, syntax.RdrClob, syntax.RdrAll, syntax.AppAll,
			syntax.RdrInOut, syntax.AppClob, syntax.RdrAllClob, syntax.AppAllClob, syntax.DplOut:
			return true
		}
	}
	return false
}

// redirectsMayFail reports a redirect among rs that may fail to open (2>&3
// with 3 closed, < a missing file, > a file that can't be written), which
// skips the command it is on. A here-document or here-string, the file
// /dev/null, and a copy or close of standard input, output or error (2>&1,
// >&2, >&-) are taken to open.
func redirectsMayFail(rs []*syntax.Redirect) bool {
	for _, r := range rs {
		switch r.Op {
		case syntax.Hdoc, syntax.DashHdoc, syntax.WordHdoc:
			continue
		case syntax.DplIn, syntax.DplOut:
			switch r.Word.Lit() {
			case "0", "1", "2", "-":
				continue
			}
			return true
		}
		if r.Word == nil || r.Word.Lit() != "/dev/null" {
			return true
		}
	}
	return false
}

// execRedirect reports whether s is a bare exec whose redirects send
// standard output elsewhere: every command after it in the list writes
// there.
func execRedirect(s *syntax.Stmt) bool {
	call, ok := s.Cmd.(*syntax.CallExpr)
	return ok && len(call.Args) == 1 && call.Args[0].Lit() == "exec" && stdoutRedirected(s.Redirs)
}

// pipeOutput is what the left side of a pipeline writes, when it is literal
// text: echo or printf with literal words, or cat of a literal
// here-document. Anything else is unknown output.
//
// The text is only approximated (words joined with a space, only \n
// converted), so output whose run-time form could differ from it is unknown
// too: printf whose format holds a % directive or a backslash escape other
// than \n, and echo or print output holding any backslash, which bash's
// xpg_echo, sh's echo, zsh's echo and print can read as an escape. Without
// that, printf 'gh pr m%s 1' erge | sh would be read as the two halves.
//
// The names a find prints are only known at run time, but they are under
// the paths it searches (findPaths), and a filter stage after it (sort,
// grep, head, tee, ...) passes them on: in is what the stage reads.
func (c *classifier) pipeOutput(s *syntax.Stmt, sc *scope, in *stdin) *stdin {
	// walkBinary hands each pipeline's output up to the | above it, so this
	// runs once per stage. Where a walk was cut short it goes back through
	// the earlier stages: each stage, whatever its kind, and each stage's
	// words are counted, and once the budget trips nothing more is worked
	// out.
	if c.tripped || !c.step() {
		return &stdin{literal: false}
	}
	if b, ok := s.Cmd.(*syntax.BinaryCmd); ok && (b.Op == syntax.Pipe || b.Op == syntax.PipeAll) {
		return c.pipeOutput(b.Y, sc, c.pipeOutput(b.X, sc, in))
	}
	// A subshell or group writes what its commands write, as far as a
	// find's names go: find .claude | (sort; true) | xargs rm removes under
	// .claude. The first command reads the input and a later one what was
	// left (restOf), which still holds the find's names. Each path is kept
	// once: two filters passing the same names on would otherwise double
	// the list at every such stage. Its text is left unknown. Each inner
	// call charges its own step.
	var inner []*syntax.Stmt
	switch g := s.Cmd.(type) {
	case *syntax.Subshell:
		inner = g.Stmts
	case *syntax.Block:
		inner = g.Stmts
	}
	if len(inner) > 0 && len(s.Redirs) == 0 {
		var paths []arg
		seen := map[arg]bool{}
		read := in
		for _, st := range inner {
			if c.tripped {
				return &stdin{literal: false}
			}
			for _, p := range c.pipeOutput(st, sc, read).findPaths {
				if !seen[p] {
					seen[p] = true
					paths = append(paths, p)
				}
			}
			read = restOf(in)
		}
		return &stdin{literal: false, findPaths: paths}
	}
	call, ok := s.Cmd.(*syntax.CallExpr)
	if !ok || len(call.Args) == 0 {
		return &stdin{literal: false}
	}
	if !c.charge(len(call.Args)) {
		return &stdin{literal: false}
	}
	// A brace expansion can make many words of one, and the stage's walk
	// has expanded them once already. Where the command name alone says
	// what the stage writes (it is literal, has no brace or backslash of
	// its own, since the raw text of \grep or fin\d names nothing here,
	// and isn't one whose words make its output below), the words aren't
	// expanded again: a filter fed by a find passes on the find's paths,
	// and anything else writes unknown text, as it would after expanding.
	if braceWords(c, call.Args, sc) {
		name := ""
		if lit := call.Args[0].Lit(); lit != "" && !strings.ContainsAny(lit, "{}\\") {
			name = foldName(path.Base(lit))
		}
		switch {
		case name == "" || pipeOutputWords[name]:
		case pipeFilters[name] && in != nil && len(in.findPaths) > 0:
			return &stdin{literal: false, findPaths: in.findPaths}
		default:
			return &stdin{literal: false}
		}
	}
	argv := c.evalArgs(call.Args, sc)
	if len(argv) == 0 || !argv[0].literal {
		return &stdin{literal: false}
	}
	name := foldName(path.Base(argv[0].val))
	if pipeFilters[name] && in != nil && len(in.findPaths) > 0 {
		return &stdin{literal: false, findPaths: in.findPaths}
	}
	switch name {
	case "echo", "print":
		var parts []string
		lit := true
		for _, a := range argv[1:] {
			if !a.literal || strings.Contains(a.val, `\`) {
				lit = false
			}
			if strings.HasPrefix(a.val, "-") && len(parts) == 0 && len(a.val) <= 3 {
				continue
			}
			parts = append(parts, a.val)
		}
		return &stdin{text: strings.Join(parts, " ") + "\n", literal: lit}
	case "printf":
		var parts []string
		lit := true
		args := argv[1:]
		if len(args) > 0 && args[0].literal && args[0].val == "--" {
			args = args[1:]
		}
		if len(args) == 0 || !args[0].literal || !plainPrintfFormat(args[0].val) {
			lit = false
		}
		for _, a := range args {
			if !a.literal {
				lit = false
			}
			parts = append(parts, a.val)
		}
		return &stdin{text: strings.ReplaceAll(strings.Join(parts, " "), `\n`, "\n"), literal: lit}
	case "find", "gfind":
		return &stdin{literal: false, findPaths: findPaths(argv[1:])}
	case "cat":
		if len(argv) == 1 && readOwnStdin && readsHeredoc(s, c.zsh, c.bash) {
			// cat prints what it reads: the last input redirect, or under
			// zsh every input (stmtStdin).
			out := c.stmtStdin(s, sc, in)
			if out == nil || !out.inherited {
				return out
			}
			// In one shell's reading cat prints its own input, which the
			// walker can't know, so it stands with the redirect's text.
			known := out.known
			if out.literal {
				known = out.text
			}
			return &stdin{literal: false, known: known, findPaths: out.findPaths}
		}
		// A here-document on another descriptor isn't what cat prints:
		// such a cat reads as one with none.
		if len(argv) == 1 && !readOwnStdin {
			for _, r := range s.Redirs {
				if (r.Op == syntax.Hdoc || r.Op == syntax.DashHdoc) && r.Hdoc != nil {
					v, info := c.heredocValue(r)
					return &stdin{text: v, literal: info.literal}
				}
				if r.Op == syntax.WordHdoc && r.Word != nil {
					v, info := c.wordValue(r.Word, sc)
					return &stdin{text: v + "\n", literal: info.literal}
				}
			}
		}
	}
	return &stdin{literal: false}
}

// pipeOutputWords are the commands whose words pipeOutput reads to work out
// what they write: the text echo, print and printf write, the paths a find
// prints names under, and cat's here-document.
var pipeOutputWords = map[string]bool{
	"echo": true, "print": true, "printf": true, "find": true, "gfind": true, "cat": true,
}

// braceWords reports whether any of words holds an active brace expansion.
func braceWords(c *classifier, words []*syntax.Word, sc *scope) bool {
	for _, w := range words {
		if v, active, _ := c.wordParts(w, sc); hasBraceExpansion(v, active) {
			return true
		}
	}
	return false
}

// plainPrintfFormat reports whether printf prints format as it stands, apart
// from \n: no % directive and no other backslash escape. An option (-v, or a
// format starting with -) isn't plain either.
func plainPrintfFormat(format string) bool {
	if strings.HasPrefix(format, "-") || strings.Contains(format, "%") {
		return false
	}
	return !strings.Contains(strings.ReplaceAll(format, `\n`, ""), `\`)
}

// sweep walks every command and process substitution in the statement's own
// words: arguments, assignment values, redirect targets, unquoted
// here-document bodies, case subjects and patterns, loop words, arithmetic
// and test expressions. Nested statements are left to the structural walk.
// in is the statement's own standard input; a process substitution's
// commands read what procSubstInput gives them.
func (c *classifier) sweep(s *syntax.Stmt, sc *scope, depth int, via string, in *stdin) {
	visit := func(n syntax.Node) bool {
		switch x := n.(type) {
		case *syntax.CmdSubst:
			c.captured++
			c.walkStmts(x.Stmts, c.copy(sc), depth, via)
			c.captured--
			return false
		case *syntax.ProcSubst:
			var feed *stdin
			if readProcSubstInput {
				feed = c.procSubstInput(s, x, sc, in)
			}
			c.captured++
			c.walkStmtsIn(x.Stmts, c.copy(sc), depth, via, feed)
			c.captured--
			return false
		case *syntax.ParamExp:
			// zsh flags that evaluate text: (e) expands the value again,
			// (%) prompt-expands it, (#) and the (l), (r) and (I) argument
			// forms evaluate arithmetic. The scan is loose (a delimited
			// argument holding one of the letters counts), which can only
			// add operations.
			if x.Flags != nil && strings.ContainsAny(x.Flags.Value, "e%#lrI") {
				c.unresolved(ReasonEvalSink, c.catalog(), nil, sc, via)
			}
			// (P) reads the value as a parameter name, subscript and all,
			// as ${!x} does; zsh runs a $(...) in that subscript.
			if x.Flags != nil && strings.Contains(x.Flags.Value, "P") {
				if x.Param == nil {
					c.unresolved(ReasonEvalSink, c.catalog(), nil, sc, via)
				} else if v, ok := sc.lookup(x.Param.Value); !ok || hasSubstText(v) {
					c.unresolved(ReasonEvalSink, c.catalog(), nil, sc, via)
				}
			}
			if x.Exp != nil && x.Exp.Op == syntax.OtherParamOps && x.Exp.Word != nil && x.Exp.Word.Lit() == "P" {
				c.unresolved(ReasonEvalSink, c.catalog(), nil, sc, via)
			}
			if x.Param != nil && x.Exp != nil &&
				(x.Exp.Op == syntax.AssignUnset || x.Exp.Op == syntax.AssignUnsetOrNull) {
				c.paramAssign(x, sc, depth, via)
			}
			// A positional parameter the walker can't place may hold any
			// of the words the shell was given: whether the text writes
			// one is asked once it's read (unplacedWrites).
			if x.Param != nil && lostPositional(sc, x.Param.Value) {
				c.readLost(sc)
			}
			// ${!x} reads the variable x's value names, subscript and all.
			// An unknown x stays unresolved by design: its value may name
			// a($(cmd)). ${!a[@]} and ${!prefix*} list names instead.
			if x.Excl && x.Param != nil && x.Names == 0 && x.Index == nil {
				// x naming $# (n=#; ${!n}) is unresolved as ${!#} is when
				// the count isn't known, and with an operator.
				v, ok := sc.lookup(x.Param.Value)
				if !ok || hasSubstText(v) {
					c.unresolved(ReasonEvalSink, c.catalog(), nil, sc, via)
				} else if v == "#" {
					if _, ok := c.paramValue(x, sc); !ok {
						c.unresolved(ReasonEvalSink, c.catalog(), nil, sc, via)
					}
				} else if _, plain := indirectName(x, sc); positionalName(v) && (!plain || lostPositional(sc, v)) {
					// x naming a positional parameter reads it, and with an
					// operator (${!n:-x}) the walker gives no value for it,
					// so it isn't placed either.
					c.readLost(sc)
				}
			}
			// An indexed array's subscript and a slice are arithmetic.
			c.arith(x.Index, sc, via)
			if x.Slice != nil {
				c.arith(x.Slice.Offset, sc, via)
				c.arith(x.Slice.Length, sc, via)
			}
		case *syntax.Assign:
			c.arith(x.Index, sc, via)
		case *syntax.ArithmExp:
			c.arith(x.X, sc, via)
		case *syntax.ArithmCmd:
			c.arith(x.X, sc, via)
		case *syntax.LetClause:
			for _, e := range x.Exprs {
				c.arith(e, sc, via)
			}
		case *syntax.CStyleLoop:
			c.arith(x.Init, sc, via)
			c.arith(x.Cond, sc, via)
			c.arith(x.Post, sc, via)
		case *syntax.TestClause:
			c.testArith(x.X, sc, via)
		}
		return true
	}
	if nodes, ok := c.swept[s]; ok {
		for _, n := range nodes {
			if c.tripped || !c.step() {
				return
			}
			visit(n)
		}
		return
	}
	var nodes []syntax.Node
	syntax.Walk(s, func(n syntax.Node) bool {
		if c.tripped || !c.step() {
			return false
		}
		if x, ok := n.(*syntax.Stmt); ok {
			return x == s
		}
		if sweeps(n) {
			nodes = append(nodes, n)
			return visit(n)
		}
		return true
	})
	if c.tripped || c.repeats == 0 {
		return
	}
	if c.swept == nil {
		c.swept = sweptNodes{}
	}
	c.swept[s] = nodes
}

type sweptNodes map[*syntax.Stmt][]syntax.Node

// sweeps reports a node of a kind sweep's visit acts on. A statement is
// read in full once: a body walked again, for a call or in a probe, has
// only these visited again (classifier.swept).
func sweeps(n syntax.Node) bool {
	switch n.(type) {
	case *syntax.CmdSubst, *syntax.ProcSubst, *syntax.ParamExp, *syntax.Assign, *syntax.ArithmExp,
		*syntax.ArithmCmd, *syntax.LetClause, *syntax.CStyleLoop, *syntax.TestClause:
		return true
	}
	return false
}

// arith reads an arithmetic expression. It sets ifsSet for one that may
// assign IFS: an assignment or increment whose target is IFS or isn't a
// plain name or element, or a word bash evaluates again as an expression
// whose text on the line mentions IFS (v=IFS=9; $((v)) sets IFS to 9). A
// name it reads goes in arithUses, and settleIFS follows it through the
// line's assignments to IFS text assigned anywhere on the line. Text known
// only at run time is a program's output, which the design accepts. When
// the evaluated text is known and holds a command substitution, which the
// evaluation runs (v='a[$(cmd)]'; $((v))), the expression is unresolved.
func (c *classifier) arith(e syntax.ArithmExpr, sc *scope, via string) {
	switch x := e.(type) {
	case *syntax.BinaryArithm:
		switch x.Op {
		case syntax.Assgn, syntax.AddAssgn, syntax.SubAssgn, syntax.MulAssgn, syntax.QuoAssgn,
			syntax.RemAssgn, syntax.AndAssgn, syntax.OrAssgn, syntax.XorAssgn, syntax.ShlAssgn,
			syntax.ShrAssgn, syntax.AndBoolAssgn, syntax.OrBoolAssgn, syntax.XorBoolAssgn, syntax.PowAssgn:
			c.arithTarget(x.X, sc, via)
		}
		c.arith(x.X, sc, via)
		c.arith(x.Y, sc, via)
	case *syntax.UnaryArithm:
		if x.Op == syntax.Inc || x.Op == syntax.Dec {
			c.arithTarget(x.X, sc, via)
		}
		c.arith(x.X, sc, via)
	case *syntax.ParenArithm:
		c.arith(x.X, sc, via)
	case nil:
	case *syntax.FlagsArithm:
		// A zsh subscript with flags, ${a[(i)x]}: the rest is a pattern
		// or a key, not an expression; its substitutions ran in the
		// sweep.
	case *syntax.CallArithm:
		// zsh's math functions: zsh/mathfunc's are arithmetic; any other
		// name is a shell function defined with functions -M.
		if !mathFuncs[x.Name.Value] {
			c.unmodelled(sc, via)
		}
		for _, a := range x.Args {
			c.arith(a, sc, via)
		}
	case *syntax.Word:
		lit := x.Lit()
		text := lit
		// Text only known at run time ($(cmd), $1, an environment name) is
		// evaluated too, but a program's output is the opaque route the
		// design accepts: only the line's own text is read, here and in
		// arithVerdict.
		switch {
		case lit == "":
			if name, ok := arithParam(x); ok {
				// $v reads v like v does; $# and ${#v} are digits.
				if name != "" {
					c.arithUses[name] = true
					text, _ = sc.lookup(name)
				}
				break
			}
			text, _ = c.wordValue(x, sc)
			c.arithNames(text)
		case isName(lit):
			c.arithUses[lit] = true
			text, _ = sc.lookup(lit)
		case !isArithNumber(lit):
			c.arithNames(lit)
		}
		// Evaluating text that names IFS can assign it (v=IFS=9;
		// $((v))); a read of any other value can't change splitting.
		if strings.Contains(text, "IFS") {
			c.ifsSet = true
		}
		// Likewise any name such text writes (let "n=1", $((v)) with v=n++).
		if strings.Contains(text, "=") || strings.Contains(text, "++") || strings.Contains(text, "--") {
			forNames(text, sc.dropHeld)
		}
		if hasSubstText(text) {
			c.unresolved(ReasonEvalSink, c.catalog(), nil, sc, via)
		}
	default:
		c.unmodelled(sc, via)
	}
}

// arithParam reads an arithmetic word that is one parameter expansion,
// quoted or not: the name of a plain $v, ${v} or ${a[i]}, or "" for one
// that can only give digits ($#, $?, $$, $!, ${#v}). ok is false for any
// other word.
func arithParam(w *syntax.Word) (string, bool) {
	parts := w.Parts
	if len(parts) == 1 {
		if dq, ok := parts[0].(*syntax.DblQuoted); ok {
			parts = dq.Parts
		}
	}
	if len(parts) != 1 {
		return "", false
	}
	p, ok := parts[0].(*syntax.ParamExp)
	if !ok || p.Param == nil || p.Excl || p.Width || p.IsSet || p.Flags != nil || p.Slice != nil ||
		p.Repl != nil || p.Names != 0 || p.Exp != nil || len(p.Modifiers) > 0 || zshPrefixed(p) {
		return "", false
	}
	if p.Length {
		return "", true
	}
	switch p.Param.Value {
	case "#", "?", "$", "!":
		return "", p.Index == nil
	}
	if !isName(p.Param.Value) {
		return "", false
	}
	return p.Param.Value, true
}

// arithNames records the names arithmetic text reads: every identifier
// that doesn't continue a number (0x1f, 16#ff).
func (c *classifier) arithNames(s string) {
	forNames(s, func(n string) { c.arithUses[n] = true })
}

// forNames calls fn with every identifier in s that doesn't continue a
// number (0x1f, 16#ff).
func forNames(s string, fn func(string)) {
	for i := 0; i < len(s); i++ {
		if !(isLetter(s[i]) || s[i] == '_') {
			continue
		}
		if i > 0 && (s[i-1] >= '0' && s[i-1] <= '9' || isLetter(s[i-1]) || s[i-1] == '_' || s[i-1] == '#') {
			continue
		}
		j := i
		for j < len(s) && (isLetter(s[j]) || s[j] == '_' || s[j] >= '0' && s[j] <= '9') {
			j++
		}
		fn(s[i:j])
		i = j - 1
	}
}

// arithTarget reads the target of an arithmetic assignment or increment:
// its result is a number.
func (c *classifier) arithTarget(t syntax.ArithmExpr, sc *scope, via string) {
	w, ok := t.(*syntax.Word)
	if !ok {
		c.ifsSet = true
		return
	}
	// A name or an element (n, a[i]) other than IFS assigns a number,
	// which can't change word splitting. A target known only at run time
	// ((( $v = 1 ))) may name IFS.
	lit := w.Lit()
	name := arrayName(lit)
	if name == "IFS" || !isName(name) {
		c.ifsSet = true
	}
	if isName(name) {
		c.specialAssign(name, sc, via)
	} else {
		sc.noteWrite("")
	}
}

// testArith applies arith to the operands of [[ ]]'s arithmetic
// comparisons, which bash evaluates as expressions, and reads the operand of
// -v and -R, whose subscript bash evaluates too.
func (c *classifier) testArith(t syntax.TestExpr, sc *scope, via string) {
	switch x := t.(type) {
	case *syntax.BinaryTest:
		switch x.Op {
		case syntax.TsEql, syntax.TsNeq, syntax.TsLeq, syntax.TsGeq, syntax.TsLss, syntax.TsGtr:
			for _, o := range []syntax.TestExpr{x.X, x.Y} {
				if w, ok := o.(*syntax.Word); ok {
					c.arith(w, sc, via)
				} else {
					c.ifsSet = true
				}
			}
			return
		}
		c.testArith(x.X, sc, via)
		c.testArith(x.Y, sc, via)
	case *syntax.UnaryTest:
		if x.Op == syntax.TsVarSet || x.Op == syntax.TsRefVar {
			if w, ok := x.X.(*syntax.Word); ok {
				// The operand's subscript is evaluated: the line's own
				// text in it may hold a substitution. A name only known at
				// run time is a program's output (see substNames).
				if v, _ := c.wordValue(w, sc); hasSubstText(v) {
					c.unresolved(ReasonEvalSink, c.catalog(), nil, sc, via)
				}
			}
		}
		c.testArith(x.X, sc, via)
	case *syntax.ParenTest:
		c.testArith(x.X, sc, via)
	case *syntax.Word, nil:
		// A plain operand: its substitutions ran in the sweep.
	default:
		c.unmodelled(sc, via)
	}
}

func isName(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if !(isLetter(ch) || ch == '_' || (i > 0 && ch >= '0' && ch <= '9')) {
			return false
		}
	}
	return true
}

// isArithNumber reports a constant bash's arithmetic reads without
// evaluating anything: 12, 0x1f, 8#17, 64#_@.
func isArithNumber(s string) bool {
	if s == "" || s[0] < '0' || s[0] > '9' {
		return false
	}
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if !(isLetter(ch) || ch >= '0' && ch <= '9' || ch == '#' || ch == '_' || ch == '@') {
			return false
		}
	}
	return true
}

// keepsVarsStmt is keepsVars for a pipeline's stage: one allowlisted keeps,
// a program (runsProgram), or a pipeline of them.
func (c *classifier) keepsVarsStmt(s *syntax.Stmt, sc *scope) bool {
	if c.allowlisted(s, sc) {
		return true
	}
	switch cmd := s.Cmd.(type) {
	case *syntax.CallExpr:
		name := cmd.Args[0].Lit()
		return !strings.Contains(name, `\`) && c.runsProgram(name, sc) && (name != "stat" || !statAssigns(textArgs(cmd.Args[1:])))
	case *syntax.BinaryCmd:
		return (cmd.Op == syntax.Pipe || cmd.Op == syntax.PipeAll) && c.keepsVarsStmt(cmd.X, sc) && c.keepsVarsStmt(cmd.Y, sc)
	}
	return false
}

// allowlisted reports whether a statement keeps earlier literal assignments
// usable: literal assignments, export, cd with a literal path, echo, printf
// without -v, true, :, test.
func (c *classifier) allowlisted(s *syntax.Stmt, sc *scope) bool {
	if s == nil {
		return true
	}
	switch cmd := s.Cmd.(type) {
	case *syntax.CallExpr:
		if len(cmd.Args) == 0 {
			return true
		}
		name := cmd.Args[0].Lit()
		switch name {
		case "echo", "true", ":", "test", "[", "export":
			return true
		case "printf":
			for _, a := range cmd.Args[1:] {
				if a.Lit() == "-v" {
					return false
				}
			}
			return true
		case "cd":
			if len(cmd.Args) == 2 {
				_, info := c.wordValue(cmd.Args[1], sc)
				return info.literal
			}
			return len(cmd.Args) == 1
		}
		return false
	case *syntax.DeclClause:
		return cmd.Variant != nil && cmd.Variant.Value == "export"
	}
	return false
}

// walkDecl handles export, declare, local, typeset and readonly.
func (c *classifier) walkDecl(d *syntax.DeclClause, sc *scope, depth int, via string) {
	if d.Variant != nil && d.Variant.Value == "nameref" {
		// An assignment through a nameref writes another variable.
		c.ifsSet = true
		sc.breakVars()
		sc.seal()
	}
	for _, a := range d.Assigns {
		if a.Name != nil && a.Name.Value == "IFS" {
			c.ifsSet = true
		}
	}
	// Under -i, -a or -A a value is evaluated as arithmetic or as a
	// compound assignment, whose subscripts run a $(...) in them.
	evals, integer, assoc := false, false, false
	// export: 1 marks the names exported, -1 takes the mark off (export -n,
	// declare +x).
	export := 0
	if d.Variant != nil && d.Variant.Value == "export" {
		export = 1
	}
	// nameref: declare -n (or ksh's nameref) makes each name refer to the
	// variable its value names.
	nameref := d.Variant != nil && d.Variant.Value == "nameref"
	// fixed: the names are made read-only (readonly, or -r).
	fixed := d.Variant != nil && d.Variant.Value == "readonly"
	for _, a := range d.Args {
		if a.Name == nil && a.Value != nil {
			v, info := c.wordValue(a.Value, sc)
			if !info.literal {
				// An option known only at run time may be -r.
				fixed = true
			}
			if !info.literal || len(v) < 2 || (v[0] != '-' && v[0] != '+') {
				continue
			}
			fixed = fixed || v[0] == '-' && strings.Contains(v[1:], "r")
			if strings.ContainsAny(v[1:], "iaA") {
				evals = true
				integer = integer || strings.Contains(v[1:], "i")
				assoc = assoc || v[0] == '-' && strings.Contains(v[1:], "A")
			}
			if export == 0 && v[0] == '-' && strings.Contains(v[1:], "n") {
				nameref = true
			}
			switch {
			case export == 1 && strings.Contains(v[1:], "n"), v[0] == '+' && strings.Contains(v[1:], "x"):
				export = -1
			case v[0] == '-' && strings.Contains(v[1:], "x"):
				export = 1
			}
		}
	}
	for _, a := range d.Args {
		if a.Name == nil {
			continue
		}
		switch export {
		case 1:
			sc.exported[a.Name.Value] = true
		case -1:
			delete(sc.exported, a.Name.Value)
		}
	}
	for _, a := range d.Args {
		if a.Name == nil {
			c.declWord(a, sc, via)
			continue
		}
		if a.Name.Value == "PWD" {
			// After PWD is made read-only, a cd no longer sets it
			// (movedPWD).
			c.pwdFixed = c.pwdFixed || fixed
			if keepsDeclPWD(d, a, evals || nameref) {
				continue
			}
		}
		if evals && a.Value != nil {
			v, _ := c.wordValue(a.Value, sc)
			if hasSubstText(v) {
				c.unresolved(ReasonEvalSink, c.catalog(), nil, sc, via)
			}
			if integer {
				c.arithNames(v)
			}
		}
		if nameref && a.Value != nil {
			// A reference to a lookup array writes it through the name.
			// A target known only at run time is out of scope, as for
			// printf -v "$v".
			v, info := c.wordValue(a.Value, sc)
			if info.literal && c.lookupName(arrayName(v), true) {
				taintLookup(sc)
			}
			// Later writes through the reference write the variable it
			// names, with values the walker doesn't read as that variable.
			if info.literal {
				c.slotAssign(arrayName(v), sc, via)
			}
		}
		c.declAssoc = assoc
		c.assign(a, sc, depth, via)
		c.declAssoc = false
		if integer {
			c.intNames[a.Name.Value] = true
		}
	}
}

// keepsDeclPWD reports export PWD or readonly PWD with no value and no
// option that changes how the value reads (odd: -i, -a, -A, -n): it sets an
// attribute and leaves PWD holding the shell's directory.
func keepsDeclPWD(d *syntax.DeclClause, a *syntax.Assign, odd bool) bool {
	if d.Variant == nil || d.Variant.Value != "export" && d.Variant.Value != "readonly" {
		return false
	}
	return a.Naked && a.Value == nil && a.Index == nil && a.Array == nil && !a.Append && !odd
}

// hasSubstText reports text holding a command substitution, which bash runs
// when it evaluates the text as an arithmetic expression or a subscript
// (declare -i x='a[$(cmd)]', test -v 'a[$(cmd)]'). It is applied to a
// word's value whether or not the whole word is literal: a run-time part
// reads as NonLiteral, so the text can only come from a literal part.
func hasSubstText(s string) bool {
	return strings.Contains(s, "$(") || strings.Contains(s, "`")
}

// declWord reads a declare argument that isn't a plain NAME or NAME=value: an
// option word, or a word whose name the shell only finds at run time
// (declare "$n=_").
func (c *classifier) declWord(a *syntax.Assign, sc *scope, via string) {
	if a.Value == nil {
		return
	}
	v, info := c.wordValue(a.Value, sc)
	if hasSubstText(v) {
		// declare 'a[$(cmd)]=1' evaluates the subscript.
		c.unresolved(ReasonEvalSink, c.catalog(), nil, sc, via)
	}
	if info.literal && len(v) > 1 && (v[0] == '-' || v[0] == '+') {
		// -n makes later assignments write the variable the value names;
		// -i evaluates them as arithmetic, which can assign too.
		if strings.ContainsAny(v[1:], "ni") {
			c.ifsSet = true
		}
		if strings.Contains(v[1:], "n") {
			sc.breakVars()
			sc.seal()
		}
		return
	}
	// A quoted or expanded NAME=value can set any variable, IFS included.
	// A literal one ("v=text") assigns its text, for arithVerdict.
	c.ifsSet = true
	c.noteHome(v, sc)
	sc.dropHeldIn(v)
	if name, val, ok := strings.Cut(v, "="); ok && info.literal {
		name, _, _ = strings.Cut(name, "[")
		c.noteValue(name, val)
	}
	// The word may be an option known only at run time, -n among them.
	sc.breakVars()
	if !info.literal {
		sc.seal()
	}
}

// paramAssign reads ${v:=word} and ${v=word}, which assign word to v when
// v is unset (or, with :, empty). Whether the shell assigns depends on v
// at run time, so v is left unknown, as a non-literal assignment would
// leave it: a variable a program runs as a command is then unresolved, and
// a lookup array taints every later command name. The word's text is
// noted for arithVerdict either way.
func (c *classifier) paramAssign(x *syntax.ParamExp, sc *scope, depth int, via string) {
	name := x.Param.Value
	if name == "IFS" {
		c.ifsSet = true // ${IFS:=_}
	}
	if c.lookupName(name, x.Index != nil) {
		taintLookup(sc)
	}
	if x.Exp != nil {
		c.noteValue(name, c.valueText(x.Exp.Word, sc))
	}
	if x.Index != nil {
		return // ${a[i]:=w} writes an element: a's value isn't tracked
	}
	sc.unsetVar(name)
	c.execVar(name, NonLiteral, wordInfo{}, sc, depth, via)
}

// assignText is the text an assignment gives its name, for noteValue: the
// value v already expanded, or each element's value of an array, joined.
func (c *classifier) assignText(a *syntax.Assign, v string, sc *scope) string {
	text := v
	if a.Array != nil {
		var parts []string
		for _, e := range a.Array.Elems {
			parts = append(parts, c.valueText(e.Value, sc))
		}
		text = strings.Join(parts, " ")
	}
	return text
}

// keyedArray reports an array assignment with a [key]=value element.
func keyedArray(a *syntax.ArrayExpr) bool {
	if a == nil {
		return false
	}
	for _, e := range a.Elems {
		if e.Index != nil {
			return true
		}
	}
	return false
}

// zshOptionKeys reports a plain list assigned to zsh's options hash that
// may set an option: a key (an element in an even position) that is a zsh
// option name, or that isn't a plain literal word, so it may expand to
// one. A list such as options=(--verbose -x), the argument list a script
// means, sets none: zsh refuses each key and changes nothing.
func zshOptionKeys(a *syntax.ArrayExpr) bool {
	for i, e := range a.Elems {
		if i%2 != 0 {
			continue
		}
		if e.Value == nil {
			return true
		}
		k := e.Value.Lit()
		if k == "" || strings.ContainsAny(k, "*?[]{}~^#<>()|\\") || strings.HasPrefix(k, "=") {
			return true
		}
		if zshOptionName(k) {
			return true
		}
	}
	return false
}

// zshOptionName reads a key the way zsh's options hash does (case and
// underscores ignored, a leading no inverting it) and reports an option
// name.
func zshOptionName(k string) bool {
	n := strings.ToLower(strings.ReplaceAll(k, "_", ""))
	if zshOptions[n] {
		return true
	}
	rest, ok := strings.CutPrefix(n, "no")
	return ok && zshOptions[rest]
}

// assign records a literal assignment, or forgets a non-literal one, and
// reads the value of a variable a program runs as a command.
func (c *classifier) assign(a *syntax.Assign, sc *scope, depth int, via string) {
	name := a.Name.Value
	if name == "IFS" {
		c.ifsSet = true
	}
	// An element, a keyed hash ([k]=v ...) or declare -A can rebind a
	// command name through one of zsh's names, and so can a plain list to
	// one of the hashes that holds text (aliases=(cat gh) sets the key cat
	// to gh). A plain list to commands (commands=(lint test)) is taken as
	// the ordinary array a script means, and so is a list to options whose
	// keys are all known not to be option names (zshOptionKeys). Any
	// write can through bash's.
	listKeys := a.Array != nil && zshPairedHashes[name] && (name != "options" || zshOptionKeys(a.Array))
	if c.lookupName(name, a.Index != nil || keyedArray(a.Array) || c.declAssoc || listKeys) {
		taintLookup(sc)
	}
	c.specialAssign(name, sc, via)
	if sc.allexport {
		sc.exported[name] = true
	}
	// The value is expanded once, for noteValue and the scope.
	var v string
	var info wordInfo
	if a.Value != nil {
		v, info = c.wordValue(a.Value, sc)
	}
	text := c.assignText(a, v, sc)
	joined, joinedOK := "", false // a scalar append's whole value
	if a.Append && a.Array == nil && a.Index == nil {
		// v+=x: the value is the earlier one with x after it, so a name
		// assembled across appends (v=I; v+=FS=9) is read whole. An
		// earlier value the walker doesn't hold is a program's output or
		// the environment, out of scope.
		if prev, ok := sc.lookup(name); ok {
			text = prev + text
			joined, joinedOK = prev+v, info.literal
		}
	}
	c.noteValue(name, text)
	if a.Value == nil && !a.Naked && a.Array == nil && a.Index == nil && !a.Append {
		sc.setVar(name, "") // x= sets x to the empty string
		return
	}
	if a.Value == nil || a.Array != nil || a.Index != nil || a.Append {
		if a.Naked {
			return
		}
		sc.unsetVar(name)
		if joinedOK && len(joined) <= MaxValue {
			// Held for a later append or expansion; a program that runs
			// the variable still reads it as unknown below.
			sc.setVar(name, joined)
		}
		// An array, an element or an appended value (bash 5.1 runs every
		// element of a PROMPT_COMMAND array): a variable a program runs
		// gets a value the walker doesn't hold.
		c.execVar(name, NonLiteral, wordInfo{}, sc, depth, via)
		return
	}
	if len(v) > MaxValue {
		c.tripped = true
		return
	}
	if info.literal {
		sc.setVar(name, v)
	} else {
		sc.unsetVar(name)
	}
	if c.probing {
		// A copy of the matched file (g=$f, f="$1") is still the match
		// once read or shift breaks the scope's values, as the name read
		// filled is. Only a literal value without it, assigned where it
		// surely runs (probeHold) in the scope the copy was made in, ends
		// the copy: one in a subshell, a pipeline, a $( ), a condition, an
		// and-or list, a case arm, a loop or a function body may not run
		// or doesn't reach the copy, and an unknown value may be the match.
		switch {
		case strings.Contains(v, findMatch):
			c.probeRead[name] = sc
		case info.literal && c.probeHold == 0 && c.probeRead[name] == sc:
			delete(c.probeRead, name)
		}
	}
	c.execVar(name, v, info, sc, depth, via)
	if !info.literal && c.opts.fillUnknown {
		sc.keepUnknown(name) // what the value is built from is
	}
}

// execVars are variables git or a shell runs as a command.
var execVars = map[string]bool{
	"GIT_SSH_COMMAND": true, "GIT_PAGER": true, "GIT_EDITOR": true, "GIT_SEQUENCE_EDITOR": true,
	"GIT_EXTERNAL_DIFF": true, "GIT_ASKPASS": true, "GIT_SSH": true, "GH_PAGER": true,
	"GH_EDITOR": true, "GH_BROWSER": true, "BASH_ENV": true, "PAGER": true,
	"EDITOR": true, "VISUAL": true, "PROMPT_COMMAND": true, "MANPAGER": true, "LESSOPEN": true,
	"LESSCLOSE": true, "BROWSER": true, "GIT_PROXY_COMMAND": true, "SSH_ASKPASS": true,
}

// PS4 is expanded before every command under set -x (xtrace), and a
// $(...) or `...` in it runs then. The other prompt variables (PS1, PROMPT,
// RPROMPT, ...) and ENV are read only by an interactive shell, which a
// command line doesn't start, so they are ordinary variables here.
//
// A PS4 value is held until the line turns xtrace on (in either order),
// then read as an unquoted here-document's body: its substitutions are
// walked and its plain text runs nothing.
type pendingPS4 struct {
	v     string
	info  wordInfo
	sc    *scope
	depth int
}

func (c *classifier) ps4(p pendingPS4) {
	if !p.info.literal || strings.Contains(p.v, promptDelim) {
		c.unresolved(ReasonNonLiteralText, c.catalog(), nil, p.sc, ViaExecSlot)
		return
	}
	c.classifyText(": <<"+promptDelim+"\n"+p.v+"\n"+promptDelim+"\n", dialectBash, p.sc, p.depth+1, ViaExecSlot)
}

// setXtrace records that the line turns xtrace on, and reads every PS4
// value held so far.
func (c *classifier) setXtrace() {
	if c.xtrace {
		return
	}
	c.xtrace = true
	held := c.heldPS4
	c.heldPS4 = nil
	for _, p := range held {
		c.ps4(p)
	}
}

// startupDirVars name a directory whose startup files a shell reads:
// zsh's .zshenv and .zshrc under ZDOTDIR. The walker can't read them.
var startupDirVars = map[string]bool{"ZDOTDIR": true}

// promptDelim ends the here-document a prompt value is read in.
const promptDelim = "NIWA_PROMPT_END"

func (c *classifier) execVar(name, v string, info wordInfo, sc *scope, depth int, via string) {
	c.specialAssign(name, sc, via)
	switch {
	case (name == "CDPATH" || name == "cdpath") && v != "":
		// cd then searches directories the walker doesn't follow
		// (CDPATH= cd ... clears it, and is common in scripts).
		c.unresolved(ReasonUnmodelled, c.catalog(), nil, sc, via)
	case execVars[name]:
		if info.literal {
			if name == "LESSOPEN" || name == "LESSCLOSE" {
				// less reads a leading | (or ||) and a - after it as its
				// own markers before the command.
				v = strings.TrimPrefix(strings.TrimLeft(v, "|"), "-")
			}
			// The program that runs the value is a new process. git
			// hands GIT_PAGER and GIT_SSH_COMMAND to sh as written; the
			// others (GIT_EDITOR, GIT_SEQUENCE_EDITOR, GIT_EXTERNAL_DIFF,
			// GIT_ASKPASS, GIT_SSH, which git runs as a program) get
			// arguments added, and any other program may rewrite its
			// value: help off.
			if name == "GIT_PAGER" || name == "GIT_SSH_COMMAND" {
				c.classifyExact(v, dialectBash, c.child(sc), depth+1, ViaExecSlot)
			} else {
				c.classifyText(v, dialectBash, c.child(sc), depth+1, ViaExecSlot)
			}
		} else {
			c.unresolved(ReasonNonLiteralText, c.catalog(), nil, sc, ViaExecSlot)
		}
	case name == "PS4":
		p := pendingPS4{v: v, info: info, sc: c.child(sc), depth: depth}
		if c.xtrace {
			c.ps4(p)
		} else {
			c.heldPS4 = append(c.heldPS4, p)
		}
	case startupDirVars[name]:
		c.unresolved(ReasonRunTime, c.catalog(), nil, sc, ViaExecSlot)
	case gitConfigVar(name):
		val := v
		if !info.literal {
			val = NonLiteral
		}
		sc.gitCfg[name] = val
		c.gitCfgSet = true
	}
}

// arg is one evaluated word.
type arg struct {
	val string
	// pat, for a glob, is val as a pattern: every glob character the shell
	// doesn't read as one (quoted or escaped on the line) is backslashed,
	// so a matcher reads [\!s] as the set {!, s} and \* as a star. Only
	// what expands the glob or matches it against a name reads it
	// (patterns, a redirect target, globCouldBe, globCouldBeGraphQL);
	// every other reader gets val, the text the shell hands on.
	pat string
	// xpat, for a word that is a glob only through zsh's EXTENDED_GLOB
	// operators (HEAD~1, .claude/settings.json~x, gi^x), is the pattern it
	// is with the option on; the word itself stays literal, as it is with
	// the option off. A program name (walkCall, scriptOperand) and a write
	// target (addWrite, through classifier.xpats) read it too.
	xpat    string
	literal bool
	glob    bool // an unquoted glob, brace or tilde expansion
	tilde   bool // see wordInfo.tilde
	// globBy is the first character that makes the word a glob, or 0 when
	// it isn't one or that isn't clear. Only a refusal's wording reads it.
	globBy byte
	over   overWords // see overWords
	via    string
	// base is the file-name part (after the last /) and baseLit whether it
	// is literal even when the directory part isn't.
	base    string
	baseLit bool
	// qual is the text of a trailing zsh glob qualifier list, *(...), when
	// the word has one; it can run code (e:code:, +func).
	qual    string
	hasQual bool
	// procSubst: see wordInfo.
	procSubst bool
	// oneField: the word is one word whatever its run-time parts hold: a
	// literal, or one whose expansions are all quoted and none of them
	// makes several words ("$X", not $X, "$@" or $(cmd)).
	oneField bool
	// last: find's {} before +, one or more matched files that end the
	// command's words.
	last bool
	// pwdAbs, for a word that starts with $PWD where the walker reads the
	// directory (pwdReadable), is the absolute path it names with $PWD
	// filled in. Only a copy into a directory known only at run time reads
	// it, to place its own source (intoRunTime).
	pwdAbs string
	// filled, for a word that holds a plain $PWD or $HOME where the walker
	// reads them (pwdReadable, homeReadable) and is literal with them filled
	// in, is that value. Only the directory env -C or sudo -D names reads it
	// (chdirOpt), as cd reads its operand filled in.
	filled string
}

type wordInfo struct {
	literal bool
	glob    bool
	via     string
	base    string
	baseLit bool
	// fixed is set when the word has a part other than a parameter
	// expansion, so it stays a word (possibly empty) whatever the
	// expansions give.
	fixed bool
	// procSubst: the word holds a process substitution, <(...) or >(...),
	// which names a pipe carrying text the line makes.
	procSubst bool
	// tilde: the word starts with a ~ prefix tilde expansion couldn't
	// expand, or is an argument with a ~ after NAME= (assignTilde). Where
	// the word is a write target, write operand or cd target, that is
	// unresolved (tildeUnresolved); anywhere else it is read as written.
	tilde bool
	// fields: the word holds a quoted expansion that makes any number of
	// words ("$@", "${a[@]}", "${!p@}"), see quotedFields. split: it holds
	// an unquoted expansion or substitution the walker can't resolve, which
	// the shell splits into any number of words.
	fields bool
	split  bool
	// rangeOver: see braceRangeOver. wordValue sets it.
	rangeOver bool
}

// quotedFields reports whether double-quoted parts hold an expansion that
// makes any number of words, none included: "$@", "${@:2}", "${a[@]}" and
// "${!prefix@}". "$*" and "${a[*]}" make one.
func quotedFields(parts []syntax.WordPart) bool {
	for _, p := range parts {
		x, ok := p.(*syntax.ParamExp)
		if !ok || x.Length {
			continue
		}
		if x.Names != 0 || x.Param != nil && x.Param.Value == "@" && x.Index == nil {
			return true
		}
		if w, ok := x.Index.(*syntax.Word); ok && w.Lit() == "@" {
			return true
		}
	}
	return false
}

// evalArgs evaluates a command's words. A word with an unquoted brace
// expansion becomes the words the shell would make of it ({gh,} is gh;
// pr {merge,view} is pr merge view); an expansion that would make more than
// MaxBraceWords words stays one non-literal glob word.
func (c *classifier) evalArgs(words []*syntax.Word, sc *scope) []arg {
	out := make([]arg, 0, len(words))
	for _, w := range words {
		out = c.evalWord(out, w, sc)
	}
	return out
}

// evalWord appends the words w makes to out (evalArgs).
func (c *classifier) evalWord(out []arg, w *syntax.Word, sc *scope) []arg {
	if all, ok := c.positionalWords(w, sc); ok {
		return append(out, all...)
	}
	v, active, info := c.wordParts(w, sc)
	if c.opts.HomeOf != nil && assignTilde(v, active) {
		info.tilde = true
	}
	// An unquoted expansion that comes out empty makes no word, in bash and
	// zsh alike: `x=; $x gh pr merge 1` runs gh.
	if v == "" && !info.fixed {
		return out
	}
	// bash splits an unquoted expansion's value into words (zsh does only
	// under shwordsplit; the bash reading covers it). Active whitespace can
	// only come from an expansion, since the parser already split the
	// word's own unquoted text.
	if !c.zsh {
		fields := splitFields(v, active)
		if len(fields) == 0 && info.fixed {
			// "" or "$empty": a quoted empty word stays a word.
			fields = []braceAlt{{s: v, active: active}}
		}
		for _, f := range fields {
			out = c.appendExpanded(out, f.s, f.active, info)
		}
		return out
	}
	from := len(out)
	out = c.appendExpanded(out, v, active, info)
	if c.patternIn(out[from:]) {
		out = c.matchedWords(out, from, sc)
	}
	return out
}

// quotedAll reports a word that is "$@" alone, with no operator.
func quotedAll(w *syntax.Word) bool {
	if len(w.Parts) != 1 {
		return false
	}
	q, ok := w.Parts[0].(*syntax.DblQuoted)
	if !ok || q.Dollar || len(q.Parts) != 1 {
		return false
	}
	p, ok := q.Parts[0].(*syntax.ParamExp)
	return ok && p.Param != nil && p.Param.Value == "@" && !p.Excl && p.Names == 0 && p.Index == nil && !p.Length &&
		!p.Width && !p.IsSet && p.Flags == nil && p.Slice == nil && p.Repl == nil && p.Exp == nil &&
		len(p.Modifiers) == 0 && !zshPrefixed(p)
}

// positionalWords returns the words a word that is "$@" alone makes when the
// walker knows where every positional parameter is and there are two or
// more: "$1" "$2" and on, each one a word of its own, as it stands when
// bound and as "$k" reads when it is only known at run time (a gap). With
// fewer, or with $@ bound to one word (bindPositional), the word is read as
// any other expansion.
func (c *classifier) positionalWords(w *syntax.Word, sc *scope) ([]arg, bool) {
	if sc.posFrom != 0 || !quotedAll(w) {
		return nil, false
	}
	if _, bound := sc.lookup("@"); bound {
		return nil, false
	}
	v, known := sc.lookup("#")
	n, err := strconv.Atoi(v)
	if !known || err != nil || n < 2 {
		return nil, false
	}
	out := make([]arg, 0, n)
	for k := 1; k <= n; k++ {
		v, bound := sc.lookup(strconv.Itoa(k))
		if bound {
			out = append(out, arg{val: v, literal: true})
			continue
		}
		gap := &syntax.Word{Parts: []syntax.WordPart{&syntax.DblQuoted{Parts: []syntax.WordPart{
			&syntax.ParamExp{Param: &syntax.Lit{Value: strconv.Itoa(k)}},
		}}}}
		from := len(out)
		if out = c.evalWord(out, gap, sc); len(out) != from+1 || out[from].literal {
			return nil, false
		}
	}
	return out, true
}

// patternIn reports a word among as that EXTENDED_GLOB makes a pattern
// (arg.xpat) and that stays literal.
func (c *classifier) patternIn(as []arg) bool {
	for _, a := range as {
		if a.xpat != "" && a.literal {
			return true
		}
	}
	return false
}

// matchedWords lists each pattern word in out[from:] (Result.PatternWords)
// when the directory its command runs in is known, and puts in its place
// the names Options.Matches gives for it, if any: zsh with EXTENDED_GLOB
// set runs those names, each a word of its own. A word with no matches
// stays as it is, the word zsh runs when nothing matches (NO_NOMATCH) and
// the one the option off leaves. A probe's words aren't listed: what it
// finds comes back as the caller reads it.
func (c *classifier) matchedWords(out []arg, from int, sc *scope) []arg {
	dir := sc.dirOrEmpty()
	if dir == "" || !path.IsAbs(dir) || c.probing {
		return out
	}
	tail := append([]arg(nil), out[from:]...)
	out = out[:from]
	for _, a := range tail {
		if a.xpat == "" || !a.literal {
			out = append(out, a)
			continue
		}
		pw := PatternWord{Word: a.val, Pattern: mustMatch(a.xpat), Dir: dir}
		if !c.seenPattern[pw] {
			if c.seenPattern == nil {
				c.seenPattern = map[PatternWord]bool{}
			}
			c.seenPattern[pw] = true
			c.patternWords = append(c.patternWords, pw)
		}
		names, ok := c.opts.Matches[pw]
		if !ok || len(names) == 0 {
			out = append(out, a)
			continue
		}
		total := 0
		for _, n := range names {
			total += len(n)
		}
		if !c.grow(0, total) || !c.charge(len(names)) {
			out = append(out, a)
			continue
		}
		for _, n := range names {
			m := finishArg(n, make([]bool, len(n)), wordInfo{literal: true, via: a.via}, c.zsh)
			out = append(out, m)
		}
	}
	return out
}

// braceRedirect records the words a brace expansion makes of a redirect's
// target: zsh writes to each of them (> {a,b}), where bash refuses the line.
// A word that is still a glob pattern (> .claude/settings.jso?) is recorded
// in redirectGlobs: the shell writes the file the pattern expands to, which
// only the gate, reading the filesystem, can tell.
func (c *classifier) braceRedirect(w *syntax.Word, sc *scope, via string) {
	v, active, _ := c.wordParts(w, sc)
	brace := hasBraceExpansion(v, active)
	for _, a := range c.evalArgs([]*syntax.Word{w}, sc) {
		c.noteWords([]arg{a}, "")
		switch {
		case a.tilde:
			if brace {
				c.tildeUnresolved(sc, pickVia(via, a.via))
			}
		case a.glob && a.val != "" && !strings.Contains(a.val, NonLiteral):
			c.redirectGlobs = append(c.redirectGlobs, WriteTarget{Path: a.pattern(), Dir: sc.dirOrEmpty(), Via: pickVia(via, a.via)})
		case brace && a.literal && a.val != "":
			c.addContentWrite(a.val, sc, pickVia(via, a.via))
		case brace && !a.glob && a.baseLit:
			// "$D"/s.s{h,}: each word's file name is known, its
			// directory isn't.
			c.noteContentBase(a.base, pickVia(via, a.via))
		}
	}
}

// splitFields splits v at active blanks, as bash's word splitting does with
// the default IFS, dropping empty fields.
func splitFields(v string, active []bool) []braceAlt {
	var out []braceAlt
	start := -1
	for i := 0; i <= len(v); i++ {
		blank := i < len(v) && active[i] && (v[i] == ' ' || v[i] == '\t' || v[i] == '\n')
		if i == len(v) || blank {
			if start >= 0 {
				out = append(out, braceAlt{s: v[start:i], active: active[start:i]})
				start = -1
			}
			continue
		}
		if start < 0 {
			start = i
		}
	}
	return out
}

// appendExpanded appends the words one field makes after brace expansion.
func (c *classifier) appendExpanded(out []arg, v string, active []bool, info wordInfo) []arg {
	var alts []braceAlt
	ok := false
	// A word over MaxBraceBytes isn't expanded: it stays a non-literal glob,
	// as an expansion with too many words does.
	if len(v) <= MaxBraceBytes && !c.tripped {
		alts, ok = expandBraces(v, active)
	}
	if ok {
		// The alternatives are copies the walk holds: they count
		// against the expansion budget like any resolved value, so many
		// fanned-out words trip ReasonLimit.
		total := 0
		for _, a := range alts {
			total += len(a.s)
		}
		if !c.grow(0, total) {
			alts, ok = nil, false
		}
		// Each word it makes is work as well: a long pipeline of stages
		// that each fan out runs the step budget out rather than taking
		// time it never counts.
		if ok && !c.charge(len(alts)) {
			alts, ok = nil, false
		}
	}
	// A word left with a list or range in it is marked, but for one left so
	// because the walk is past its limits.
	add := func(a arg, v string, active []bool) {
		switch {
		case c.tripped:
			a.over = overNone
		case a.over == overNone && braceRangeOver(v, active):
			a.over = overRange
		}
		out = append(out, c.noteXpat(a))
	}
	switch {
	case ok:
		for _, a := range alts {
			if a.s == "" && !c.zsh {
				continue // bash drops an empty word; zsh keeps it
			}
			own := info
			if !c.tripped && !strings.Contains(a.s, NonLiteral) {
				// What isn't known is in another alternative: in
				// {a,"$x"} the shell still makes the word a.
				own.literal = true
			}
			add(finishArg(a.s, a.active, own, c.zsh), a.s, a.active)
		}
	case hasBraceExpansion(v, active):
		// A range here may be a short one in a word over MaxBraceBytes.
		a := arg{val: v, glob: true, globBy: '{', tilde: info.tilde, via: info.via, over: overRange}
		if hasBraceList(v, active) {
			a.over = overList
		}
		add(a, v, active)
	default:
		add(finishArg(v, active, info, c.zsh), v, active)
	}
	return out
}

// noteXpat records a's EXTENDED_GLOB pattern, if it has one, for addWrite,
// and returns a.
func (c *classifier) noteXpat(a arg) arg {
	if a.xpat != "" && a.literal {
		if c.xpats == nil {
			c.xpats = map[string]string{}
		}
		c.xpats[a.val] = a.xpat
	}
	return a
}

// mustMatch makes a pattern that holds no wildcard (the x of x~y) one that
// still names its file only when the file exists, by setting its last
// character in brackets: the gate expands a glob target against the
// filesystem and reads one that matches nothing as the word written, which
// for zsh is the word as typed (NO_NOMATCH) or no command at all (NOMATCH),
// never the stem.
func mustMatch(p string) string {
	if hasActiveGlob(p) || p == "" {
		return p
	}
	last := p[len(p)-1]
	if len(p) > 1 && p[len(p)-2] == '\\' {
		return p
	}
	if 'a' <= last && last <= 'z' || 'A' <= last && last <= 'Z' || '0' <= last && last <= '9' || last == '.' || last == '_' || last == '-' {
		return p[:len(p)-1] + "[" + string(last) + "]"
	}
	return p
}

// hasActiveGlob reports a *, ? or [ in an escaped pattern that no backslash
// quotes.
func hasActiveGlob(p string) bool {
	for i := 0; i < len(p); i++ {
		switch p[i] {
		case '\\':
			i++
		case '*', '?', '[':
			return true
		}
	}
	return false
}

func finishArg(v string, active []bool, info wordInfo, zsh bool) arg {
	by := scanGlob(v, active, zsh)
	if by == 0 && info.glob && len(active) > 0 && active[0] && v[0] == '~' {
		by = '~'
	}
	info.glob = info.glob || by != 0
	a := arg{val: v, globBy: by, literal: info.literal && !info.glob, glob: info.glob, tilde: info.tilde, via: info.via, procSubst: info.procSubst}
	// An unquoted run-time part may split into several words or none.
	a.oneField = !info.glob && !info.fields && !info.split
	if info.glob {
		a.qual, a.hasQual = qualifierText(v, active)
		a.pat = matchPattern(v, active, zsh)
	} else if zsh && readZshExtendedGlob && scanZshExtended(v, active) {
		a.xpat = matchPattern(v, active, zsh)
	}
	a.base = v[strings.LastIndexByte(v, '/')+1:]
	a.baseLit = a.base != "" && !strings.Contains(a.base, NonLiteral)
	return a
}

// wordValue evaluates a word without expanding anything from the
// environment. A $NAME resolves to an earlier literal assignment in the same
// line; any other expansion makes the word non-literal. Braces are not
// expanded here: a word read as one value (a redirect target, an assignment)
// that holds a brace expansion is a non-literal glob.
func (c *classifier) wordValue(w *syntax.Word, sc *scope) (string, wordInfo) {
	v, active, info := c.wordParts(w, sc)
	if hasBraceExpansion(v, active) {
		info.glob = true
	}
	a := c.noteXpat(finishArg(v, active, info, c.zsh))
	return a.val, wordInfo{literal: a.literal, glob: a.glob, tilde: a.tilde, via: a.via, base: a.base, baseLit: a.baseLit, rangeOver: braceRangeOver(v, active)}
}

// tildePrefix expands the tilde prefix that starts s, a word's first literal
// part with its active mask, and returns the home it names and the length
// of the prefix (the ~ and the name after it, up to the first /). only says
// the part is the word's only one, so a prefix with no / ends at the word's
// end. A bare ~ is the line's home (homeDir) and ~+ the current directory
// when it is known and the line hasn't written PWD. It reports false when tilde expansion is off
// (Options.HomeOf nil) or the prefix can't be expanded: a quoted or escaped
// character in it, a prefix running into a later part, ~-, ~N, a name HomeOf
// doesn't know, or a home that isn't known or isn't an absolute path.
func (c *classifier) tildePrefix(s string, mask []bool, only bool, sc *scope) (string, int, bool) {
	if c.opts.HomeOf == nil {
		return "", 0, false
	}
	n := strings.IndexByte(s, '/')
	if n < 0 {
		if !only {
			return "", 0, false
		}
		n = len(s)
	}
	for _, m := range mask[:n] {
		if !m {
			return "", 0, false
		}
	}
	name := s[1:n]
	var home string
	switch {
	case name == "":
		h, ok := c.homeDir(sc)
		if !ok {
			return "", 0, false
		}
		home = h
	case name == "+":
		// ~+ is the shell's $PWD, which is the directory the walker follows
		// until the line writes PWD.
		if sc == nil || !sc.dirKnown || sc.pwdWritten {
			return "", 0, false
		}
		home = sc.dir
	case validLoginName(name):
		h, ok := c.opts.HomeOf(name)
		if !ok {
			return "", 0, false
		}
		home = h
	default:
		return "", 0, false
	}
	if !path.IsAbs(home) {
		return "", 0, false
	}
	home = path.Clean(home)
	if home == "/" && n < len(s) {
		// ~/x with a home of / is /x, not //x.
		home = ""
	}
	return home, n, true
}

// homeDir is the directory a bare ~ or cd names in sc: Options.Home until
// the line writes HOME, then HOME's value in sc when it is a known absolute
// path. ok is false when tilde expansion is off or the home isn't known.
func (c *classifier) homeDir(sc *scope) (string, bool) {
	if c.opts.HomeOf == nil {
		return "", false
	}
	home := c.opts.Home
	if sc != nil && sc.homeWritten {
		v, ok := sc.lookup("HOME")
		if !ok {
			return "", false
		}
		home = v
	}
	if !path.IsAbs(home) {
		return "", false
	}
	return path.Clean(home), true
}

// tildeUnresolved records a write target, write operand or cd target whose
// ~ prefix can't be expanded (arg.tilde).
func (c *classifier) tildeUnresolved(sc *scope, via string) {
	c.addOp(Operation{Kind: Unresolved, CouldBe: []Kind{GateWrite}, Reason: ReasonTilde, Dir: sc.dirOrEmpty(), Via: via})
}

// assignTilde reports whether v, an argument word with its active mask,
// reads as NAME=value with an active ~ right after the = or after an active
// : in the value. bash expands such a ~ in any argument and zsh doesn't
// (without magic_equal_subst), so the word's value isn't one both agree on.
func assignTilde(v string, active []bool) bool {
	eq := strings.IndexByte(v, '=')
	if eq < 1 || !isName(v[:eq]) {
		return false
	}
	for i := 0; i <= eq; i++ {
		if !active[i] {
			return false
		}
	}
	for i := eq + 1; i < len(v); i++ {
		if v[i] == '~' && active[i] && (v[i-1] == '=' || v[i-1] == ':' && active[i-1]) {
			return true
		}
	}
	return false
}

// validLoginName reports whether name can be a login name after ~: a letter,
// digit or underscore first (so ~+, ~- and a leading - are out), then
// letters, digits, ., _ and -, and not all digits (zsh reads ~N as a
// directory-stack entry).
func validLoginName(name string) bool {
	if name == "" || isDigits(name) {
		return false
	}
	for i, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_':
		case (r == '.' || r == '-') && i > 0:
		default:
			return false
		}
	}
	return true
}

// wordParts concatenates a word's parts. active marks the bytes the shell
// still reads as syntax (unquoted, unescaped), where a glob or brace
// character expands; info.glob is set only for an extended glob.
func (c *classifier) wordParts(w *syntax.Word, sc *scope) (string, []bool, wordInfo) {
	var b strings.Builder
	var active []bool
	info := wordInfo{literal: true}
	write := func(s string, act bool) {
		// Each part is charged where it is resolved; the word as a
		// whole is held to MaxValue here ("$a""$a""$a").
		if b.Len()+len(s) > MaxValue {
			c.tripped = true
			return
		}
		b.WriteString(s)
		for range len(s) {
			active = append(active, act)
		}
	}
	for i, p := range w.Parts {
		c.step()
		if _, ok := p.(*syntax.ParamExp); !ok {
			info.fixed = true
		}
		switch x := p.(type) {
		case *syntax.Lit:
			// Text copied from the input counts against the expansion
			// budget too: nested loops walk a word again and again, so
			// a long literal can be copied far past its own size.
			c.grow(0, len(x.Value))
			s, mask := unescapeUnquoted(x.Value)
			if i == 0 && len(mask) > 0 && mask[0] && s[0] == '~' {
				if home, n, ok := c.tildePrefix(s, mask, len(w.Parts) == 1, sc); ok {
					// The expanded home is text, never syntax: a glob
					// character in it doesn't expand.
					c.grow(0, len(home))
					write(home, false)
					b.WriteString(s[n:])
					active = append(active, mask[n:]...)
					continue
				} else if c.opts.HomeOf != nil {
					// Unresolved only where the word is a write target,
					// write operand or cd target (tildeUnresolved).
					info.tilde = true
				}
				info.glob = true // tilde expansion
			}
			b.WriteString(s)
			active = append(active, mask...)
		case *syntax.SglQuoted:
			c.grow(0, len(x.Value))
			if x.Dollar {
				s, nul := decodeANSIC(x.Value)
				write(s, false)
				if nul && c.zsh {
					// zsh keeps the NUL: a builtin sees it, while exec
					// cuts the argument there, so the word isn't known.
					info.literal = false
					write(NonLiteral, false)
				}
			} else {
				write(x.Value, false)
			}
		case *syntax.DblQuoted:
			if quotedFields(x.Parts) {
				info.fields = true
			}
			v, sub := c.dblValue(x.Parts, sc)
			if !sub.literal {
				info.literal = false
			} else if sub.via != "" {
				info.via = sub.via
			}
			write(v, false)
		case *syntax.ParamExp:
			// Under a possibly changed IFS the fields an unquoted
			// expansion splits into aren't known.
			if v, ok := c.paramValue(x, sc); ok && !c.ifsTaint && c.grow(b.Len(), len(v)) {
				if !c.pwdStandIn(x) {
					info.via = ViaAssignment
				}
				// An unquoted expansion's value is split and globbed,
				// so its glob characters stay active.
				write(v, true)
				continue
			}
			if c.fills(x, sc) {
				write(UnknownPart, false)
				continue
			}
			info.literal = false
			info.split = true
			write(NonLiteral, false)
		case *syntax.ExtGlob:
			info.glob = true
			// The pattern is input text copied as it stands: charged
			// as the Lit case is.
			c.grow(0, len(x.Pattern.Value))
			write(x.Op.String()+x.Pattern.Value+")", true)
		case *syntax.ProcSubst:
			// The sweep walks its commands; the word names a pipe.
			info.procSubst = true
			info.literal = false
			write(NonLiteral, false)
		case *syntax.CmdSubst, *syntax.ArithmExp:
			// Run-time text; the sweep walks what it runs.
			if c.opts.fillUnknown {
				write(UnknownPart, false)
				continue
			}
			info.literal = false
			info.split = true
			write(NonLiteral, false)
		default:
			c.unmodelled(sc, "")
			info.literal = false
			write(NonLiteral, false)
		}
	}
	return b.String(), active, info
}

// escapeQuotedGlob returns a glob word's value as a pattern: every glob
// character the shell doesn't read as one (quoted or escaped on the line,
// which active says) gets a backslash, so a matcher reads [\!s] as the set
// {!, s} and '*'.c as a literal star, as the shell does.
func escapeQuotedGlob(v string, active []bool) string {
	quoted := func(i int) bool {
		return i < len(active) && !active[i] && strings.IndexByte(`*?[]\!^`, v[i]) >= 0
	}
	first := -1
	for i := 0; i < len(v); i++ {
		if quoted(i) {
			first = i
			break
		}
	}
	if first < 0 {
		return v
	}
	var b strings.Builder
	b.WriteString(v[:first])
	for i := first; i < len(v); i++ {
		if quoted(i) {
			b.WriteByte('\\')
		}
		b.WriteByte(v[i])
	}
	return b.String()
}

// scanGlob is the first active glob character, or 0: * ? [, ( for zsh's glob
// grouping and qualifiers (bash refuses an unquoted ( inside a word, so only
// a zsh reading gets here with one), and in the zsh walk a leading ^,
// zsh's negation under EXTENDED_GLOB, which a user's startup files may set.
// bash never reads ^ as a glob. zsh's other EXTENDED_GLOB operators are
// scanZshExtended's.
func scanGlob(v string, active []bool, zsh bool) byte {
	for i := 0; i < len(v) && i < len(active); i++ {
		if !active[i] {
			continue
		}
		switch v[i] {
		case '*', '?', '(':
			return v[i]
		case '[':
			// A bracket expression needs a ] after it; a lone [ (the
			// test command, [ -f x ]) matches itself.
			if strings.IndexByte(v[i+1:], ']') >= 0 {
				return v[i]
			}
		case '^':
			if zsh && (i == 0 || v[i-1] == '/') {
				return v[i]
			}
		}
	}
	return 0
}

// scanZshExtended reports an active EXTENDED_GLOB operator scanGlob doesn't
// read: a ^ inside a path component, or a ~ or # after the word's first
// character (widenZshExtended reads them). Such a word with no other glob
// character is read as the literal word it is with the option off (HEAD~1,
// HEAD^, out/{#}); only a program name and a write target also read it as
// the pattern it is with the option on (arg.xpat).
func scanZshExtended(v string, active []bool) bool {
	for i := 1; i < len(v) && i < len(active); i++ {
		if active[i] && (v[i] == '^' || v[i] == '~' || v[i] == '#') {
			return true
		}
	}
	return false
}

// globQualifiers reads a zsh glob qualifier list that runs code: e<d>code<d>
// runs code as shell text for every file the glob matches, and +name calls
// a shell function, which the walker can't see. The scan is loose on
// purpose: every e is taken as the start of an e qualifier, so text in
// another qualifier's argument may be read as code too, which can only add
// operations.
//
// Under zsh's grammar an e qualifier is also unresolved, literal code or
// not: the code can set reply (or REPLY) to replace the word's matches with
// any words, which the walker can't evaluate, and it reads the command's
// standard input, a pipe's text included. Its code is still read as shell
// text, so a resolved kind it names is kept. Bash's grammar reads the word
// as an extended glob, which runs nothing.
func (c *classifier) globQualifiers(a arg, sc *scope, depth int) {
	if !a.hasQual {
		return
	}
	q := a.qual
	marked := false
	for i := 0; i < len(q); i++ {
		switch {
		case q[i] == 'e' && i+1 < len(q):
			if c.zsh && zshQualifierUnread && !marked {
				marked = true
				c.unresolved(ReasonNonLiteralText, c.catalog(), []string{a.val}, sc, ViaShellText)
			}
			d := q[i+1]
			end := d
			switch d {
			case '(':
				end = ')'
			case '[':
				end = ']'
			case '{':
				end = '}'
			case '<':
				end = '>'
			}
			j := strings.IndexByte(q[i+2:], end)
			if j < 0 {
				c.unresolved(ReasonNonLiteralText, c.catalog(), []string{a.val}, sc, ViaShellText)
				return
			}
			code := q[i+2 : i+2+j]
			if strings.Contains(code, NonLiteral) {
				c.unresolved(ReasonNonLiteralText, c.catalog(), []string{a.val}, sc, ViaShellText)
			} else {
				// The parser keeps the qualifier as raw text, quotes and
				// all; zsh removes the quotes and runs the result, which
				// is what eval does with its words.
				c.classifyText("eval "+code, dialectZsh, c.copy(sc), depth+1, ViaShellText)
			}
			i += 2 + j
		case q[i] == '+' && i+1 < len(q) && (isLetter(q[i+1]) || q[i+1] == '_'):
			c.unresolved(ReasonNonLiteralText, c.catalog(), []string{a.val}, sc, ViaShellText)
			return
		}
	}
}

// qualifierText returns the inside of a trailing zsh glob qualifier list:
// the word ends in an active ")" whose matching active "(" follows the
// rest of the pattern. Quoted text inside it (e:'cmd':) is kept as is.
func qualifierText(v string, active []bool) (string, bool) {
	n := len(v)
	if n < 3 || n != len(active) || v[n-1] != ')' || !active[n-1] {
		return "", false
	}
	depth := 0
	for i := n - 1; i >= 0; i-- {
		if !active[i] {
			continue
		}
		switch v[i] {
		case ')':
			depth++
		case '(':
			depth--
			if depth == 0 {
				if i == 0 {
					return "", false // a whole-word group, not a qualifier
				}
				return v[i+1 : n-1], true
			}
		}
	}
	return "", false
}

// dblValue evaluates the parts of a double-quoted string.
func (c *classifier) dblValue(parts []syntax.WordPart, sc *scope) (string, wordInfo) {
	var b strings.Builder
	info := wordInfo{literal: true}
	for _, p := range parts {
		switch x := p.(type) {
		case *syntax.Lit:
			c.grow(0, len(x.Value)) // a copy of input text: see wordParts
			b.WriteString(unescapeDouble(x.Value))
		case *syntax.ParamExp:
			if v, ok := c.paramValue(x, sc); ok && c.grow(b.Len(), len(v)) {
				if !c.pwdStandIn(x) {
					info.via = ViaAssignment
				}
				b.WriteString(v)
				continue
			}
			if c.fills(x, sc) {
				b.WriteString(UnknownPart)
				continue
			}
			info.literal = false
			b.WriteString(NonLiteral)
		case *syntax.CmdSubst, *syntax.ArithmExp:
			if c.opts.fillUnknown {
				b.WriteString(UnknownPart)
				continue
			}
			info.literal = false
			b.WriteString(NonLiteral)
		default:
			c.unmodelled(sc, "")
			info.literal = false
			b.WriteString(NonLiteral)
		}
	}
	return b.String(), info
}

// paramValue resolves a plain $NAME or ${NAME} to an earlier literal
// assignment. zsh's ${=NAME}, ${~NAME} and ${^NAME} split, glob or
// distribute the value, so it doesn't stand for one word: they are
// non-literal (zshPrefixed), like any other expansion with an operator.
func (c *classifier) paramValue(p *syntax.ParamExp, sc *scope) (string, bool) {
	if c.probing {
		if v, ok := c.probeParam(p, sc); ok {
			return v, true
		}
	}
	if t, ok := indirectName(p, sc); ok {
		return sc.lookup(t)
	}
	name, ok := plainName(p)
	if !ok {
		return "", false
	}
	if v, ok := sc.lookup(name); ok && !(name == "PWD" && sc.pwdReset) {
		return v, true
	}
	if c.readHome && name == "HOME" {
		return c.homeDir(sc)
	}
	if c.readPWD && name == "PWD" {
		return c.pwdValue(sc)
	}
	return "", false
}

// fills reports whether ClassifyUnknown puts UnknownPart in p's place, once
// paramValue gave no value the word can take. A value held back only because
// IFS may have changed is known, and a function's own parameters are its
// calls' to bind.
func (c *classifier) fills(p *syntax.ParamExp, sc *scope) bool {
	if !c.opts.fillUnknown {
		return false
	}
	name, plain := plainName(p)
	if !plain {
		return true
	}
	if _, known := sc.lookup(name); known || sc.held[name] {
		return false
	}
	return name != "HOME" && name != "PWD" && name != "OLDPWD" && (c.defining == nil || !positionalName(name))
}

// probeParam is what a parameter stands for in a probe (probeWrites): a
// positional parameter nothing binds ($2 under find -exec ... {} +, $1
// after shift) or a variable read filled is the matched file, and so is
// any expansion of one, or of a variable holding the match, that still
// names a file (${1%.x}, ${f#./}). So is ${!n} with an operator (${!n:-x})
// where n names a positional parameter, bound or not, since the walker
// gives no value for one. A length, a set test or a list of names is no
// file.
func (c *classifier) probeParam(p *syntax.ParamExp, sc *scope) (string, bool) {
	if t, ok := indirectName(p, sc); ok {
		return c.probeName(t, sc)
	}
	if p.Excl && p.Param != nil && p.Names == 0 && p.Index == nil {
		if v, ok := sc.lookup(p.Param.Value); ok && positionalName(v) {
			return findMatch, true
		}
	}
	if p.Param == nil || p.Excl || p.Length || p.IsSet || p.Names != 0 {
		return "", false
	}
	return c.probeName(p.Param.Value, sc)
}

// indirectName returns the parameter a plain ${!name} reads: name's value,
// when that is a known parameter name ($#, a digit string, @, * or an
// identifier). Any operator, subscript or a value that isn't such a name
// gives false, and the expansion stays an eval sink.
func indirectName(p *syntax.ParamExp, sc *scope) (string, bool) {
	if !p.Excl || p.Param == nil || p.Names != 0 || p.Index != nil || p.Length || p.Width || p.IsSet ||
		p.Flags != nil || p.Slice != nil || p.Repl != nil || p.Exp != nil || len(p.Modifiers) > 0 || zshPrefixed(p) {
		return "", false
	}
	v, ok := sc.lookup(p.Param.Value)
	if !ok || !isParamName(v) {
		return "", false
	}
	return v, true
}

// isParamName reports a parameter name ${!x} may hold: digits, #, @, * or
// an identifier.
func isParamName(v string) bool {
	switch {
	case v == "#" || v == "@" || v == "*":
		return true
	case v != "" && isDigits(v):
		return true
	}
	for i, r := range v {
		if !(r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || i > 0 && r >= '0' && r <= '9') {
			return false
		}
	}
	return v != ""
}

// probeName is probeParam for the parameter name.
func (c *classifier) probeName(name string, sc *scope) (string, bool) {
	v, ok := sc.lookup(name)
	switch {
	case c.loopMark != "" && ok && strings.Contains(v, findMatch):
		return v, true
	case c.loopMark != "" && !ok && name == c.loopName && c.probeRead[name] != nil:
		return c.loopMark, true
	case c.probeRead[name] != nil, !ok && positionalName(name):
		return findMatch, true
	case ok && strings.Contains(v, findMatch):
		return v, true
	}
	return "", false
}

// lostPositional reports a positional parameter, or $#, the walker can't
// place (scope.posFrom).
func lostPositional(sc *scope, name string) bool {
	if sc.posFrom == 0 {
		return false
	}
	switch {
	case name == "#" || name == "@" || name == "*":
		return true
	case name != "" && isDigits(name):
		n, err := strconv.Atoi(name)
		return err != nil || n >= sc.posFrom
	}
	return false
}

// positionalName reports $1, $2, ..., $@ and $*.
func positionalName(name string) bool {
	return name == "@" || name == "*" || name != "0" && name != "" && isDigits(name)
}

// zshPrefixed reports zsh's ${=a}, ${~a} and ${^a} prefixes, a nested
// ${${a}} and further subscripts: the value then splits into words, matches
// files or expands per element, none of which is the one word the walker
// holds. The doubled forms (${==a}, ${~~a}, ${^^a}) turn the option off,
// which leaves the one word.
func zshPrefixed(p *syntax.ParamExp) bool {
	return p.Split == syntax.OptOn || p.GlobSubst == syntax.OptOn || p.RcExpand == syntax.OptOn ||
		p.NestedParam != nil || len(p.Subscripts) > 0
}

// heredocValue returns a here-document body. A quoted delimiter makes the
// body literal text; otherwise expansions in it make it non-literal.
func (c *classifier) heredocValue(r *syntax.Redirect) (string, wordInfo) {
	quoted := false
	if r.Word != nil {
		for _, p := range r.Word.Parts {
			switch x := p.(type) {
			case *syntax.SglQuoted, *syntax.DblQuoted:
				quoted = true
			case *syntax.Lit:
				if strings.Contains(x.Value, `\`) {
					quoted = true
				}
			}
		}
	}
	var b strings.Builder
	info := wordInfo{literal: true}
	for _, p := range r.Hdoc.Parts {
		switch x := p.(type) {
		case *syntax.Lit:
			c.grow(0, len(x.Value)) // a copy of input text: see wordParts
			if quoted {
				b.WriteString(x.Value)
			} else {
				b.WriteString(unescapeHeredoc(x.Value))
			}
		case *syntax.ParamExp, *syntax.CmdSubst, *syntax.ArithmExp:
			// Run-time text; the sweep walks what an unquoted body runs.
			info.literal = false
			b.WriteString(NonLiteral)
		default:
			c.unmodelled(nil, "")
			info.literal = false
			b.WriteString(NonLiteral)
		}
	}
	return b.String(), info
}

// unescapeUnquoted removes the backslashes of an unquoted literal and
// reports an unquoted glob character or a leading tilde.
func unescapeUnquoted(s string) (string, []bool) {
	var b strings.Builder
	mask := make([]bool, 0, len(s))
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if ch == '\\' && i+1 < len(s) {
			i++
			if s[i] == '\n' {
				continue
			}
			b.WriteByte(s[i])
			mask = append(mask, false)
			continue
		}
		b.WriteByte(ch)
		mask = append(mask, true)
	}
	return b.String(), mask
}

// unescapeDouble applies the backslash rules inside double quotes.
func unescapeDouble(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			switch s[i+1] {
			case '$', '`', '"', '\\':
				b.WriteByte(s[i+1])
				i++
				continue
			case '\n':
				i++
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// unescapeHeredoc applies the backslash rules of an unquoted here-document.
func unescapeHeredoc(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			switch s[i+1] {
			case '$', '`', '\\':
				b.WriteByte(s[i+1])
				i++
				continue
			case '\n':
				i++
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// decodeANSIC decodes the body of a $'...' string. It stops at the first
// NUL an escape makes (\0, \x00, \c@ and the like) and reports it. It
// cuts there in every dialect, and the caller decides what the cut means:
// bash drops the rest of the string, which the cut matches, while zsh
// keeps the NUL, so the zsh walk appends NonLiteral. A literal word must
// never carry a NUL: the byte is NonLiteral, and the parser skips it when
// text holding the word is parsed again.
func decodeANSIC(s string) (out string, nul bool) {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 >= len(s) {
			b.WriteByte(s[i])
			continue
		}
		i++
		switch s[i] {
		case 'a':
			b.WriteByte('\a')
		case 'b':
			b.WriteByte('\b')
		case 'e', 'E':
			b.WriteByte(0x1b)
		case 'f':
			b.WriteByte('\f')
		case 'n':
			b.WriteByte('\n')
		case 'r':
			b.WriteByte('\r')
		case 't':
			b.WriteByte('\t')
		case 'v':
			b.WriteByte('\v')
		case '\\', '\'', '"', '?':
			b.WriteByte(s[i])
		case 'c':
			if i+1 < len(s) {
				i++
				b.WriteByte(s[i] & 0x1f)
			}
		case 'x', 'u', 'U':
			max := 8 // \U
			switch s[i] {
			case 'x':
				max = 2
			case 'u':
				max = 4
			}
			j := i + 1
			for j < len(s) && j-i-1 < max && isHex(s[j]) {
				j++
			}
			if j == i+1 {
				b.WriteByte('\\')
				b.WriteByte(s[i])
				continue
			}
			n, _ := strconv.ParseUint(s[i+1:j], 16, 32)
			if s[i] == 'x' {
				b.WriteByte(byte(n))
			} else {
				var buf [4]byte
				m := utf8.EncodeRune(buf[:], rune(n))
				b.Write(buf[:m])
			}
			i = j - 1
		default:
			if s[i] >= '0' && s[i] <= '7' {
				j := i
				for j < len(s) && j-i < 3 && s[j] >= '0' && s[j] <= '7' {
					j++
				}
				n, _ := strconv.ParseUint(s[i:j], 8, 16)
				b.WriteByte(byte(n))
				i = j - 1
				continue
			}
			b.WriteByte('\\')
			b.WriteByte(s[i])
		}
	}
	out = b.String()
	if k := strings.IndexByte(out, 0); k >= 0 {
		return out[:k], true
	}
	return out, false
}

func isHex(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// foldName folds a program or script name for comparison: macOS's default
// volume runs GH, Gh and gh as the same file.
func foldName(s string) string { return strings.ToLower(s) }

func pickVia(outer, inner string) string {
	if outer != "" {
		return outer
	}
	return inner
}

// firstCall returns the call that runs first on a parsed line when nothing
// can run before it: the leftmost call of the first statement, followed
// through the left side of &&, || and a pipeline only. It returns nil when
// that call has an assignment prefix or no words, when the first statement
// or any statement on the way is a coprocess or carries a redirect whose
// word or here-document expands (its substitution runs first), or when
// the leftmost command is anything but a call (a loop, a group, a
// subshell, an if, a function, time, an arithmetic command and the rest).
func firstCall(f *syntax.File) *syntax.CallExpr {
	if f == nil || len(f.Stmts) == 0 {
		return nil
	}
	s := f.Stmts[0]
	for {
		if s == nil || s.Coprocess {
			return nil
		}
		for _, r := range s.Redirs {
			if !plainWord(r.Word) || !plainWord(r.Hdoc) {
				return nil
			}
		}
		switch cmd := s.Cmd.(type) {
		case *syntax.CallExpr:
			if len(cmd.Assigns) > 0 || len(cmd.Args) == 0 || equalsWord(cmd.Args[0]) {
				return nil
			}
			return cmd
		case *syntax.BinaryCmd:
			s = cmd.X
		default:
			return nil
		}
	}
}

// equalsWord reports whether w opens with a literal "=", zsh's =cmd, which
// zsh replaces with the path it finds cmd at: the word as typed is not the
// bare name a role entry names.
func equalsWord(w *syntax.Word) bool {
	if w == nil || len(w.Parts) == 0 {
		return false
	}
	lit, ok := w.Parts[0].(*syntax.Lit)
	return ok && strings.HasPrefix(lit.Value, "=")
}

// plainWord reports whether w, when present, expands nothing: it is made
// only of literal text, single-quoted text and double-quoted literal text.
func plainWord(w *syntax.Word) bool {
	if w == nil {
		return true
	}
	for _, p := range w.Parts {
		switch p := p.(type) {
		case *syntax.Lit, *syntax.SglQuoted:
		case *syntax.DblQuoted:
			for _, q := range p.Parts {
				if _, ok := q.(*syntax.Lit); !ok {
					return false
				}
			}
		default:
			return false
		}
	}
	return true
}
