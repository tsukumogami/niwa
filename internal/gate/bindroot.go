package gate

import (
	"path"
	"slices"
	"strings"

	"github.com/tsukumogami/niwa/internal/shellops"
)

// RuleBindRoot is the rule of the built-in deny on niwa authority bind-root.
// Binding a session at an instance root gives it the machine config's roles,
// so only a person at a terminal may do it: every gated session is denied
// the command, whatever it holds.
const RuleBindRoot = "builtin:bind-root"

// reasonBindRoot is the deny's fixed reason.
const reasonBindRoot = "niwa authority bind-root is run by a person at a terminal, never by a session"

// reasonBindRootParallel is added to the reason when parallel runs the
// line's niwa, or its options can't be read: the bind check can't fix a
// niwa path through parallel, so the line runs niwa itself instead.
const reasonBindRootParallel = "; run niwa directly or through xargs, not parallel"

// reasonBindRootGlob is added to the reason when the deny rests on a glob
// operand of a command that isn't niwa, counted as authority because it
// could match it: a glob starting ./ keeps its matches and can be neither
// that word nor an option.
const reasonBindRootGlob = "; a glob operand that could match authority counts as it: start the glob with ./ (./[!.]*)"

// throughParallel reports whether a command of the line is one parallel
// runs, the line names parallel as a word, or parallel's options couldn't
// be read. The hint is advice only, so a line naming parallel elsewhere
// getting it costs nothing.
func throughParallel(in Input) bool {
	for _, c := range in.Commands {
		if c.Rewritable {
			return true
		}
	}
	for _, w := range bindRootTokens(in.Text) {
		if strings.EqualFold(w, "parallel") {
			return true
		}
	}
	for _, op := range in.Operations {
		if !op.Resolved() && shellops.ParallelReason(op.Reason) {
			return true
		}
	}
	return false
}

// bindRootWord is the subcommand word both checks look for.
const bindRootWord = "bind-root"

// BindRootDenied reports whether the call holds niwa authority bind-root by
// either check, so Decide denies it by RuleBindRoot without the policy or
// the binding.
func BindRootDenied(in Input) bool { return bindRootItem(in) != nil }

// bindRootItem returns the deny item for the call when the parsed check or
// the word check finds niwa authority bind-root in it, nil otherwise.
func bindRootItem(in Input) *item {
	why := reasonBindRoot
	if throughParallel(in) {
		why += reasonBindRootParallel
	}
	text := BindRootWord(in.Text) || bindRootSpliced(in.Text) || bindRootUnreadText(in)
	readable := lineReadable(in)
	for i := range in.Commands {
		if hit, glob := bindRootCommand(in.Commands[i], readable); hit {
			// The rewrite lifts the deny only when nothing else on the
			// line would deny it.
			if glob && !text {
				return &item{cmd: &in.Commands[i], sev: sevDeny, rule: RuleBindRoot, why: why + reasonBindRootGlob}
			}
			return &item{cmd: &in.Commands[i], sev: sevDeny, rule: RuleBindRoot, why: why}
		}
	}
	if text {
		return &item{sev: sevDeny, rule: RuleBindRoot, why: why}
	}
	for i := range in.Commands {
		for _, w := range in.Commands[i].Argv {
			if w != shellops.NonLiteral && BindRootWord(w) {
				return &item{cmd: &in.Commands[i], sev: sevDeny, rule: RuleBindRoot, why: why}
			}
		}
	}
	return nil
}

// BindRootCommand is the parsed check: a command whose words could run niwa
// authority bind-root. For a command whose program is niwa (by file name,
// case folded) it holds when, after niwa, a word is bind-root (case folded),
// or a word that is or could be authority is followed by a word that could
// be bind-root. A run-time word (an expansion, or the words xargs adds)
// could be either, and a glob word could be whatever it matches. Every
// other word before the path is skipped, since a flag or a flag's value
// can't be told from a subcommand word without knowing how niwa parses it,
// so niwa --instance x authority bind-root and niwa $X authority bind-root
// are both found.
//
// That holds only until a literal word fixes the path, since cobra resolves
// the subcommand at the first non-flag word. A literal top-level subcommand
// other than authority as niwa's first word, or a literal authority
// subcommand other than bind-root right after a literal authority, fixes it
// away from bind-root, so niwa authority check --session "$SID" and niwa
// gate explain -C $I are not found. The subcommand words come from
// NiwaCommandWords, the cobra tree; a known word after a word that could be
// a flag (niwa --instance gate authority $Y) fixes nothing, as it could be
// the flag's value, and with no tree no word fixes the path.
//
// For any other command, whose words may become a niwa line at run time
// (built and piped to a shell, or run by a wrapper), it holds when a word
// that is authority, or a glob matching it, is followed by a run-time word
// that could be bind-root, so x authority bind-$X is found. A literal niwa
// word in its words, before any authority, is read as niwa's own line from
// there, so timeout 30 niwa authority check --session "$SID" is not found
// and timeout 30 niwa authority $Y is. A literal bind-root anywhere is the
// word check's to find. Read alone, as here, every glob operand that could
// match authority counts; the gate's own check also reads the line (see
// bindRootCommand).
func BindRootCommand(cmd shellops.Command) bool {
	hit, _ := bindRootCommand(cmd, false)
	return hit
}

// bindRootCommand is BindRootCommand, and reports with a hit whether it
// rests on a glob operand of a command that isn't niwa counted as
// authority, with no literal authority among its words: the deny a glob
// written with a leading ./ would not get. lineReadable says the line runs
// nothing the classifier couldn't read (no unresolved operation): only
// then does a glob operand of a quiet program (see quietProgram) not count,
// so cp [!.]* "$dest", cp [!.]* "$dest" & and cd "$D" && cp [!.]* "$dest"
// are not found, while ./run [!.]* "$dest" and cat [!.]* "$x" | sh are.
func bindRootCommand(cmd shellops.Command, lineReadable bool) (hit, globOperand bool) {
	if len(cmd.Argv) == 0 {
		return false, false
	}
	isNiwa := cmd.Argv[0] != shellops.NonLiteral && strings.EqualFold(path.Base(cmd.Argv[0]), "niwa")
	could := func(i int, word string) bool {
		w := cmd.Argv[i]
		if cmd.Rewritable {
			// Any word of a command parallel runs may be a replace
			// string its configuration set.
			return true
		}
		if w != shellops.NonLiteral {
			return strings.EqualFold(w, word)
		}
		if i < len(cmd.Patterns) && cmd.Patterns[i] != "" {
			// Read as the shell reads it ([!x] is negation), case
			// folded and also as written, since folding turns a range
			// spanning the cases ([Z-a], which holds a) into a reversed
			// one that matches nothing; a pattern Go can't read ([o-],
			// the set {o, -} to bash) counts as a match.
			p := cmd.Patterns[i]
			folded, errF := path.Match(shellops.GoPattern(strings.ToLower(p)), word)
			written, errW := path.Match(shellops.GoPattern(p), word)
			return errF != nil || errW != nil || folded || written
		}
		return true
	}
	words := niwaWords()
	// authorityAtPath is a literal authority as niwa's first word, which
	// fixes the path at authority.
	authorityAtPath := false
	authority := false
	// globAuthority is set while authority rests only on a glob operand
	// of a command that isn't niwa.
	globAuthority := false
	quiet := lineReadable && !isNiwa && quietProgram(cmd)
	for i := 1; i < len(cmd.Argv); i++ {
		w := cmd.Argv[i]
		// A literal niwa word behind a wrapper the classifier doesn't see
		// through (timeout 30 niwa ..., env X=1 niwa ...) is read as niwa's
		// own line from there, so a literal word after it fixes the path as
		// it does for niwa itself. Only before any authority word: one
		// before it is the run-time rule's to judge. And only when the
		// words after it could be nothing but niwa's arguments: a later
		// word holding shell syntax, or another niwa, could start a second
		// command once the words reach a shell (echo niwa gate ';' niwa
		// authority $Y | sh), so the run-time rule judges the whole line.
		if !isNiwa && !authority && !cmd.Rewritable && w == "niwa" && execWrappers[path.Base(cmd.Argv[0])] && niwaArgsOnly(cmd.Argv[i+1:]) {
			sub := shellops.Command{Argv: cmd.Argv[i:]}
			if i < len(cmd.Patterns) {
				sub.Patterns = cmd.Patterns[i:]
			}
			return bindRootCommand(sub, lineReadable)
		}
		if isNiwa && w != shellops.NonLiteral && strings.EqualFold(w, bindRootWord) {
			return true, false
		}
		if cmd.Rewritable && authority && could(i, bindRootWord) {
			// Any word could be a replace string, so no rewrite helps.
			return true, false
		}
		// A literal word cobra resolves as a subcommand fixes the path when
		// nothing before it could be a flag taking it as a value: niwa's
		// first word, or authority's first word after a literal authority.
		// A path fixed at another top-level command, or at an authority
		// subcommand other than bind-root, can't become bind-root, since
		// cobra resolves the subcommand at the first non-flag word.
		if isNiwa && w != shellops.NonLiteral && !cmd.Rewritable {
			lw := strings.ToLower(w)
			switch {
			case i == 1 && words.top[lw]:
				return false, false
			case i == 1 && words.authority[lw]:
				authorityAtPath = true
			case i == 2 && authorityAtPath && words.authoritySubs[lw]:
				return false, false
			}
		}
		if authority && w == shellops.NonLiteral && could(i, bindRootWord) {
			return true, globAuthority && !cmd.Rewritable
		}
		switch {
		case isNiwa && could(i, "authority"):
			authority = true
		case !isNiwa && w != shellops.NonLiteral && strings.EqualFold(w, "authority"):
			authority, globAuthority = true, false
		case !isNiwa && !quiet && w == shellops.NonLiteral && i < len(cmd.Patterns) && cmd.Patterns[i] != "" && could(i, "authority"):
			if !authority {
				globAuthority = true
			}
			authority = true
		}
	}
	return false, false
}

// lineReadable reports whether nothing on the line could turn a quiet
// program's words into a niwa line. The line must be plain commands only
// (shellops.PlainCalls): no assignment in front of a command or as a
// statement, which could change where a program comes from (PATH=. cp,
// PATH=.; cp, zsh's path=(...), ${PATH:=.}) or what it loads (LD_PRELOAD,
// DYLD_INSERT_LIBRARIES); no function that could take a quiet program's
// name; and no process substitution, coprocess or subshell that could hand
// a command's output to a shell (ls [!.]* "$x" > >(sh)). A statement run in
// the background is plain: & changes when it runs, not what runs it. Every
// command must be a quiet program itself or a plain cd (see plainCd), so no
// shell, wrapper, niwa or run-time program word on the line
// (ls [!.]* "$x" | sh, | xargs niwa, ; $X) can take the words as its own,
// and no declaration (export PATH=., export CDPATH=.) or alias, hash or
// enable can change a later command. And no operation may be unresolved.
func lineReadable(in Input) bool {
	for _, op := range in.Operations {
		if !op.Resolved() {
			return false
		}
	}
	for _, c := range in.Commands {
		if !quietProgram(c) && !plainCd(c) {
			return false
		}
	}
	return shellops.PlainCalls(in.Text)
}

// plainCd reports whether cmd is a cd that may stand on a quiet program's
// line: a literal cd with no assignment in front (CDPATH=. cd), not under
// parallel, and no glob word of its own. cd runs nothing it is given, and
// the only text it prints is a directory path (from CDPATH, cd - or zsh's
// two-word form), never its words as written. It isn't a quiet program, so
// a glob operand on the cd itself still counts (cd [!.]* "$X"), and so does
// a glob behind a run-time part (cd "$D"/*), which Globbed marks though
// Patterns can't. Changing the directory changes which cp a PATH with a
// relative entry finds, which is the exposure the line already has in the
// directory it starts in.
func plainCd(cmd shellops.Command) bool {
	if len(cmd.Argv) == 0 || cmd.Argv[0] != "cd" || cmd.Rewritable || cmd.Emits != "" || len(cmd.Assigns) != 0 {
		return false
	}
	for _, g := range cmd.Globbed {
		if g {
			return false
		}
	}
	return true
}

// quietPrograms are programs that run nothing they're given, as a command
// or through an option, and write none of their words where a shell could
// read them, whatever options their words turn out to be. A glob operand
// can expand to an option word (a file named -e), so a program with an
// option that runs a program or stores its words isn't one: rsync (-e),
// sort (--compress-program), install (--strip-program), rg (--pre),
// printf (bash's -v), print (zsh's -z), find, tar and every wrapper.
var quietPrograms = map[string]bool{
	"cp": true, "gcp": true, "mv": true, "rm": true, "ln": true, "gln": true,
	"chmod": true, "chown": true, "chgrp": true, "touch": true, "mkdir": true,
	"rmdir": true, "ls": true, "cat": true, "head": true, "tail": true,
	"wc": true, "stat": true, "du": true, "diff": true, "cmp": true,
	"grep": true, "egrep": true, "fgrep": true, "echo": true,
}

// quietProgram reports whether cmd's words can't become a niwa line: its
// program is a literal name looked up on PATH (no directory part, so not a
// script the line could have written) among quietPrograms, and the
// command's output doesn't go where a shell could read it (an echo into a
// pipe, a file or a substitution has Emits set), and no assignment in front
// of it could change where it comes from or what it loads (PATH=. cp,
// LD_PRELOAD=./x.so cp). A command whose program is a run-time or glob word
// could be niwa or any runner, so it never is.
func quietProgram(cmd shellops.Command) bool {
	if len(cmd.Argv) == 0 || cmd.Rewritable || cmd.Emits != "" || len(cmd.Assigns) != 0 {
		return false
	}
	w := cmd.Argv[0]
	return w != shellops.NonLiteral && !strings.Contains(w, "/") && quietPrograms[w]
}

// execWrappers are the wrappers that run their words as one program's
// arguments, with no shell between: the only ones whose literal niwa word
// is read as niwa's own line. A wrapper that joins its words into shell
// text (ssh, su -c, sh -c) or writes them somewhere (echo > f) is left to
// the run-time rule.
var execWrappers = map[string]bool{
	"timeout": true, "env": true, "nice": true, "nohup": true, "stdbuf": true,
	"ionice": true, "time": true, "command": true, "exec": true, "xargs": true,
}

// niwaArgsOnly reports whether words, the words after a literal niwa behind
// a wrapper, hold no shell syntax and no other niwa word, so they can only
// be that niwa's arguments however the line runs.
func niwaArgsOnly(words []string) bool {
	for _, w := range words {
		if w == shellops.NonLiteral {
			continue
		}
		if strings.ContainsAny(w, ";&|\n`$()<>{}") || strings.EqualFold(path.Base(w), "niwa") {
			return false
		}
	}
	return true
}

// bindRootSpliced is the line-as-written form of the run-time rule: after a
// word authority (case folded), a later word that is bind- or a longer
// start of bind-root, but not all of it, so bind-root can only be finished
// at run time (x authority bind-$X, or a format string such as
// printf 'niwa authority bind-%s' root | sh).
func bindRootSpliced(text string) bool {
	authority := false
	for _, w := range bindRootTokens(text) {
		lw := strings.ToLower(w)
		if authority && len(lw) >= len("bind-") && len(lw) < len(bindRootWord) && strings.HasPrefix(bindRootWord, lw) {
			return true
		}
		if lw == "authority" {
			authority = true
		}
	}
	return false
}

// bindRootUnreadText holds when the line as written has the word authority
// (case folded) and a shell runs text the classifier couldn't read, such as
// printf output with a format directive (printf 'niwa authority b%s'
// ind-root | sh). That text could finish bind-root however the line splits
// it, and no prefix check can see every split. A shell's text built at run
// time counts the same: a process substitution or a script file the line
// writes (sh <(printf ...), printf ... > f; sh f), and text eval runs, so
// they are denied here rather than falling to the unresolved rule, which
// only asks a session no dispatch started. A command word a substitution or
// a variable makes ($(printf ...), backticks, x=$(...); $x) counts too, when
// authority is a whole word of it followed by a run-time word (see
// authorityAsWord). A run that could only be a script counts only when
// another command writes text naming authority to a file, a pipe or a
// substitution (see authorityElsewhere). The cost: a line that runs such
// text naming authority is denied too, and so is a line whose command word
// is a variable and that has authority followed by a run-time word. A
// split of the word authority itself, authority built from a run-time
// word's text, and a command word split on an IFS the line sets aren't
// seen here; they fall to the unresolved rule, with the bind command's own
// placement check behind it. A parallel line whose options can't be read
// (a PARALLEL value the line sets, a profile, an option parallel's
// specification lacks) counts too, since those options can make any word a
// replace string, so a parallel line naming authority whose options can't
// be read is denied.
func bindRootUnreadText(in Input) bool {
	authority := false
	for _, w := range bindRootTokens(in.Text) {
		if strings.EqualFold(w, "authority") {
			authority = true
			break
		}
	}
	if !authority {
		return false
	}
	for _, op := range in.Operations {
		if op.Resolved() {
			continue
		}
		// An operation that could only be a script run could be a named
		// script; it counts only when another command of the line writes
		// text naming authority, which could be the script file.
		if len(op.CouldBe) == 1 && op.CouldBe[0] == shellops.Script && !authorityElsewhere(in.Commands, op.Argv) {
			continue
		}
		switch {
		case op.Reason == shellops.ReasonNonLiteralText, op.Reason == shellops.ReasonRunTime,
			op.Reason == shellops.ReasonWrittenScript, op.Reason == shellops.ReasonEvalSink,
			shellops.ParallelReason(op.Reason):
			return true
		case op.Reason == shellops.ReasonNonLiteralWord:
			if authorityAsWord(in.Commands, op.Argv) {
				return true
			}
		}
	}
	return false
}

// authorityElsewhere reports whether a command other than the one whose
// words are own writes text naming authority (case folded) where the line
// could run it: an echo, print or printf, or a cat or tee of a
// here-document or here-string, whose output goes to a file, a pipe or a
// substitution (shellops.Command.Emits). The text is read as written, so a
// word that expands at run time still counts. authority as prose in any
// other command (a commit message, a grep pattern) doesn't.
func authorityElsewhere(cmds []shellops.Command, own []string) bool {
	for _, c := range cmds {
		if slices.Equal(c.Argv, own) {
			continue
		}
		for _, t := range bindRootTokens(c.Emits) {
			if strings.EqualFold(t, "authority") {
				return true
			}
		}
	}
	return false
}

// authorityAsWord is the reading for a command word a substitution or a
// variable makes: authority counts only as a whole shell word, never as a
// path component (go test ./internal/authority/...). It holds when that
// command's own words have authority before a literal word fixes the path
// (its first word, unless that word is a flag, or authority itself) and a
// later word is a run-time word or holds the bind word, since only such a
// word could make the subcommand bind-root ($X authority b$Z, but not
// $EDITOR authority). It holds too when another command writes text
// holding authority among its space-separated parts where the line could
// read it, as printf 'niwa authority b%s' does for the $(printf ...) that
// makes the command word (see authorityElsewhere).
func authorityAsWord(cmds []shellops.Command, argv []string) bool {
	for i := 1; i < len(argv); i++ {
		w := argv[i]
		if strings.EqualFold(w, "authority") {
			for _, later := range argv[i+1:] {
				if later == shellops.NonLiteral || strings.Contains(strings.ToLower(later), "bind") {
					return true
				}
			}
			break
		}
		if i == 1 && w != shellops.NonLiteral && !strings.HasPrefix(w, "-") {
			break
		}
	}
	for _, c := range cmds {
		for _, part := range strings.Fields(c.Emits) {
			if strings.EqualFold(strings.Trim(part, `"'`), "authority") {
				return true
			}
		}
	}
	return false
}

// bindRootTokens splits text into words of letters, digits, '_' and '-'.
func bindRootTokens(text string) []string {
	return strings.FieldsFunc(text, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-')
	})
}

// BindRootWord is the word check: bind-root as a whole word, case folded,
// anywhere in text, a word being a run of letters, digits, '_' and '-'. It
// reads the line as written, so a wrapper the classifier doesn't see
// through (script, timeout, setsid, stdbuf) or a line that names no niwa
// at all is still denied. The cost is stated: grep bind-root docs is denied
// too.
func BindRootWord(text string) bool {
	for _, w := range bindRootTokens(text) {
		if strings.EqualFold(w, bindRootWord) {
			return true
		}
	}
	return false
}
