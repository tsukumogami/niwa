package gate

import (
	"path"
	"strings"

	"github.com/tsukumogami/niwa/internal/shellops"
)

// CommandRule is one [gate.commands] entry: a sequence of literal words
// matched against the start of a resolved command's argv.
type CommandRule struct {
	// Text is the entry as matched and reported, its words joined by one
	// space.
	Text  string
	Words []string
}

// ParseCommandRule splits an entry into its words. It fails for an entry
// with no words.
func ParseCommandRule(s string) (CommandRule, bool) {
	w := strings.Fields(s)
	if len(w) == 0 {
		return CommandRule{}, false
	}
	return CommandRule{Text: strings.Join(w, " "), Words: w}, true
}

// CommandMatch is a command rule that matched a command.
type CommandMatch struct {
	// Decision is Deny or Ask, the list the rule came from, or the
	// authority a [gate.commands.authority] rule names.
	Decision Decision
	// Rule is the matched entry's text.
	Rule string
	// Possible is set when the rule matches only through a word the shell
	// may expand to file names (shellops.Command.Patterns): the command
	// could match, but it isn't certain. A run-time word with no pattern
	// (an expansion, or the words xargs adds) gives a certain match on
	// purpose: it could be the rule's words, so the deny holds, where
	// setting Possible would drop it.
	Possible bool
}

// git's own options that take the next word, and git config's.
var (
	gitValueOptions = map[string]bool{
		"-C": true, "-c": true, "--git-dir": true, "--work-tree": true, "--namespace": true,
		"--config-env": true, "--super-prefix": true, "--list-cmds": true, "--attr-source": true,
	}
	gitConfigValueOptions = map[string]bool{
		"-f": true, "--file": true, "--blob": true, "--type": true, "--default": true,
		"--comment": true, "--value": true,
	}
)

// CommandRule returns the first rule a command certainly matches, deny rules
// before ask rules. argv is the command after wrappers were stripped
// (shellops.Command.Argv).
func (p Policy) CommandRule(argv []string) (CommandMatch, bool) {
	for _, m := range p.MatchCommand(shellops.Command{Argv: argv}) {
		if !m.Possible {
			return m, true
		}
	}
	return CommandMatch{}, false
}

// BuiltinDenyRules are the command rules every gated session is denied
// whatever the workspace's [gate] table declares: a session must not release
// its own work past the removal checks, or drop a release, so niwa release
// add and niwa release withdraw are refused to it. They match as any
// [gate.commands] deny entry does. niwa release list and log only read and
// aren't matched.
var BuiltinDenyRules = mustRules("niwa release add", "niwa release withdraw")

// MatchCommand returns every rule the command matches, deny rules first:
// the declared deny rules, then BuiltinDenyRules, then the ask rules, then
// the authority rules ([gate.commands.authority]), each list in declared
// order. A rule that matches only through a glob word comes back with
// Possible set; one that matches through a run-time word comes back certain
// (see CommandMatch.Possible).
//
// An ask rule is left out when an authority rule certainly matches the
// command and the ask rule's words are the authority rule's words or a
// leading part of them: with "claude" an ask rule and "claude plugin list"
// mapped to an authority, claude plugin list is decided by the grant and
// claude -p by the ask. A deny rule is never left out.
func (p Policy) MatchCommand(cmd shellops.Command) []CommandMatch {
	var out []CommandMatch
	for _, list := range []struct {
		d     Decision
		rules []CommandRule
	}{{Deny, p.Commands.Deny}, {Deny, BuiltinDenyRules}} {
		for _, r := range list.rules {
			if ok, possible := r.match(cmd.Argv, cmd.Patterns); ok {
				out = append(out, CommandMatch{Decision: list.d, Rule: r.Text, Possible: possible})
			}
		}
	}
	var granted []CommandMatch
	var grantedRules []CommandRule
	for _, ar := range p.Commands.Authority {
		if ok, possible := ar.Rule.match(cmd.Argv, cmd.Patterns); ok {
			granted = append(granted, CommandMatch{Decision: Decision(ar.Authority), Rule: ar.Rule.Text, Possible: possible})
			if !possible && ar.Rule.literalMatch(cmd.Argv) {
				grantedRules = append(grantedRules, ar.Rule)
			}
		}
	}
	for _, r := range p.Commands.Ask {
		if coveredBy(r, grantedRules) {
			continue
		}
		if ok, possible := r.match(cmd.Argv, cmd.Patterns); ok {
			out = append(out, CommandMatch{Decision: Ask, Rule: r.Text, Possible: possible})
		}
	}
	return append(out, granted...)
}

// literalMatch reports whether the rule matches argv through literal words
// alone. A run-time word (an expansion, or what xargs adds) matches every
// rule, so claude "$X" matches claude plugin list; such a match may let the
// grant decide, but it must not take the command out of an ask rule.
func (r CommandRule) literalMatch(argv []string) bool {
	lit := make([]string, len(argv))
	for i, w := range argv {
		if w == shellops.NonLiteral {
			// A word no rule word equals, and not NonLiteral itself.
			w = shellops.NonLiteral + "\x01"
		}
		lit[i] = w
	}
	ok, possible := r.match(lit, nil)
	return ok && !possible
}

// coveredBy reports whether the ask rule's words, compared with case
// folded, are the leading words of one of the authority rules.
func coveredBy(ask CommandRule, rules []CommandRule) bool {
	for _, r := range rules {
		if len(ask.Words) > len(r.Words) {
			continue
		}
		same := true
		for i, w := range ask.Words {
			if !strings.EqualFold(w, r.Words[i]) {
				same = false
				break
			}
		}
		if same {
			return true
		}
	}
	return false
}

// Match reports whether the rule certainly matches argv. A
// shellops.NonLiteral word after the command word is a certain match: it
// could be the rule's remaining words.
func (r CommandRule) Match(argv []string) bool {
	ok, possible := r.match(argv, nil)
	return ok && !possible
}

// match applies the matching rules. Words match whole with case folded,
// except gh's and git's subcommand words, which are compared exactly (the
// two words after gh, the one after git); an entry's last word ending in "."
// matches any word with that prefix; the command word is compared by its
// file name; git's own options before the subcommand and git config's
// options are skipped, and "git config <key>" also matches
// "git config set <key>"; a run-time word after the command word matches
// the rest of the entry. ok reports a match; possible says it went through
// a glob pattern rather than literal words. A run-time word leaves possible
// as it was, so a match through one alone is certain and a deny holds.
func (r CommandRule) match(argv, patterns []string) (ok, possible bool) {
	e := r.Words
	if len(e) == 0 || len(argv) == 0 {
		return false, false
	}
	tool := strings.ToLower(e[0])
	ai := 0
	for ei := 0; ei < len(e); ei++ {
		switch {
		case ei == 1 && tool == "git":
			ai = skipOptions(argv, ai, gitValueOptions)
		case ei == 2 && tool == "git" && strings.ToLower(e[1]) == "config":
			ai = skipOptions(argv, ai, gitConfigValueOptions)
			if ai < len(argv) && argv[ai] == "set" && e[2] != "set" {
				ai = skipOptions(argv, ai+1, gitConfigValueOptions)
			}
		}
		if ai >= len(argv) {
			return false, false
		}
		word := argv[ai]
		if ei == 0 && word != shellops.NonLiteral {
			word = path.Base(word)
		}
		exact := (tool == "gh" && (ei == 1 || ei == 2)) || (tool == "git" && ei == 1)
		prefix := ei == len(e)-1 && strings.HasSuffix(e[ei], ".")
		if ei > 0 && word == shellops.NonLiteral && (ai >= len(patterns) || patterns[ai] == "") {
			// A run-time argument (an expansion, or the words xargs adds
			// from its input) could be any number of words, so it matches
			// every rule word from here on: niwa destroy matches
			// echo destroy | xargs niwa, and ls | xargs niwa as well. The
			// command word is left out: a run-time program is unresolved.
			return true, possible
		}
		switch {
		case word != shellops.NonLiteral && wordMatches(e[ei], word, exact, prefix):
		case word == shellops.NonLiteral && ai < len(patterns) && patterns[ai] != "" && patternMatches(e[ei], patterns[ai], ei == 0, prefix):
			possible = true
		default:
			return false, false
		}
		ai++
	}
	return true, possible
}

// skipOptions returns the index of the first word at or after i that isn't
// an option, skipping the value of each option in valueOpts. A word that
// isn't literal ends the scan.
func skipOptions(argv []string, i int, valueOpts map[string]bool) int {
	for i < len(argv) {
		w := argv[i]
		if w == shellops.NonLiteral || !strings.HasPrefix(w, "-") || w == "-" {
			return i
		}
		if w == "--" {
			return i + 1
		}
		if valueOpts[w] {
			i += 2
			continue
		}
		i++
	}
	return i
}

func wordMatches(entry, word string, exact, prefix bool) bool {
	if exact {
		return entry == word
	}
	if prefix {
		return strings.HasPrefix(strings.ToLower(word), strings.ToLower(entry))
	}
	return strings.EqualFold(entry, word)
}

// patternMatches reports whether a glob word could expand to the entry word.
// For a prefix entry it is answered conservatively: the pattern could match
// a word with that prefix when it matches the prefix followed by anything,
// or when the pattern's literal lead is itself compatible with the prefix.
func patternMatches(entry, pattern string, command, prefix bool) bool {
	ep, pp := strings.ToLower(entry), strings.ToLower(pattern)
	if command {
		pp = path.Base(pp)
	}
	if ok, err := path.Match(shellops.GoPattern(pp), ep); err == nil && ok {
		return true
	}
	if !prefix {
		return false
	}
	lead := pp
	if i := strings.IndexAny(pp, "*?["); i >= 0 {
		lead = pp[:i]
	}
	return strings.HasPrefix(lead, ep) || strings.HasPrefix(ep, lead)
}

// DispatchHarnessText is the rule text the dispatch-harness rule reports.
const DispatchHarnessText = "niwa dispatch --harness"

// harnessEnv is the variable niwa dispatch reads the harness from when no
// --harness is given.
const harnessEnv = "NIWA_DISPATCH_HARNESS"

// DispatchHarnessRule is the built-in ask rule for a niwa dispatch whose
// harness isn't literally claude: a Codex worker carries no PreToolUse hook,
// so starting one is gated instead. The harness comes from --harness, then a
// literal NIWA_DISPATCH_HARNESS assignment on the command or anywhere else in
// the line (line), then defaultHarness ("" reads as claude). A --harness
// value that isn't literal isn't claude. A non-literal word elsewhere is not
// read as a --harness flag.
func DispatchHarnessRule(cmd shellops.Command, line []shellops.Command, defaultHarness string) (CommandMatch, bool) {
	if !isNiwaDispatch(cmd) {
		return CommandMatch{}, false
	}
	match := CommandMatch{Decision: Ask, Rule: DispatchHarnessText}
	if h, ok := harnessFlag(cmd.Argv); ok {
		return match, h != "claude"
	}
	if h, ok := harnessAssignment(cmd.Assigns); ok {
		return match, h != "claude"
	}
	for _, c := range line {
		if h, ok := harnessAssignment(c.Assigns); ok && h != "claude" {
			return match, true
		}
		if h, ok := harnessAssignment(c.Argv); ok && h != "claude" {
			return match, true
		}
	}
	if defaultHarness == "" {
		return match, false
	}
	return match, defaultHarness != "claude"
}

// isNiwaDispatch reports whether the command could be niwa dispatch: its
// command word's file name is niwa (or a glob that could be), and its first
// word after niwa's own options is dispatch (or a glob that could be).
func isNiwaDispatch(cmd shellops.Command) bool {
	if len(cmd.Argv) == 0 {
		return false
	}
	w0 := cmd.Argv[0]
	if w0 == shellops.NonLiteral {
		if !cmd.WordCouldBe(0, "niwa") {
			return false
		}
	} else if !strings.EqualFold(path.Base(w0), "niwa") {
		return false
	}
	for i := 1; i < len(cmd.Argv); i++ {
		w := cmd.Argv[i]
		if w != shellops.NonLiteral && strings.HasPrefix(w, "-") && w != "-" {
			if w == "--" {
				return i+1 < len(cmd.Argv) && cmd.WordCouldBe(i+1, "dispatch")
			}
			// niwa's root flags are all booleans: none takes a value.
			continue
		}
		return cmd.WordCouldBe(i, "dispatch")
	}
	return false
}

// harnessFlag returns the last --harness value before a "--", and whether
// there was one. A non-literal value is returned as NonLiteral.
func harnessFlag(argv []string) (string, bool) {
	h, found := "", false
	for i := 1; i < len(argv); i++ {
		w := argv[i]
		switch {
		case w == "--":
			return h, found
		case w == "--harness":
			found = true
			h = shellops.NonLiteral
			if i+1 < len(argv) {
				h = argv[i+1]
				i++
			}
		case strings.HasPrefix(w, "--harness="):
			found = true
			h = strings.TrimPrefix(w, "--harness=")
		}
	}
	return h, found
}

// harnessAssignment returns the value of the last NIWA_DISPATCH_HARNESS=
// word in words, and whether there was one.
func harnessAssignment(words []string) (string, bool) {
	h, found := "", false
	for _, w := range words {
		if v, ok := strings.CutPrefix(w, harnessEnv+"="); ok {
			h, found = v, true
		}
	}
	return h, found
}

// gatedWords are the command names a recogniser, a built-in command rule or
// a script position can reach: gh and git, the network tools, niwa and the
// agents, the shells, the interpreters and the words that run text.
var gatedWords = map[string]bool{
	"gh": true, "git": true, "curl": true, "wget": true, "nc": true, "ncat": true, "netcat": true,
	"niwa": true, "claude": true, "codex": true, "unset": true, "eval": true, "source": true, ".": true,
	"sh": true, "bash": true, "zsh": true, "dash": true, "ksh": true, "mksh": true, "fish": true,
	"csh": true, "tcsh": true, "python": true, "python3": true, "node": true, "perl": true,
	"ruby": true, "php": true, "osascript": true, "awk": true, "xargs": true, "find": true, "ssh": true,
	"exec": true, "trap": true,
}

// CouldBeGated reports whether a call could be gated, for the rule that a
// policy that can't load fails any call that could be: a tool-server call
// (mcp__*) always could; a Bash or Monitor command could when it holds any
// operation (classified with the built-in script names, Floor's options,
// since the workspace's list is what failed to load), a command word that
// isn't literal, one in the gated set, or one whose file name ends in .sh.
// Any other tool gives false: an edit tool's protected paths are decided by
// ProtectedWrite, which reads no policy.
func CouldBeGated(res shellops.Result, tool string) bool {
	if strings.HasPrefix(tool, "mcp__") {
		return true
	}
	if tool != "" && tool != "Bash" && tool != "Monitor" {
		return false
	}
	if len(res.Operations) > 0 || len(res.Refs) > 0 {
		return true
	}
	for _, c := range res.Commands {
		if len(c.Argv) == 0 {
			continue
		}
		w := c.Argv[0]
		if w == shellops.NonLiteral {
			return true
		}
		base := strings.ToLower(path.Base(w))
		// Every name the classifier reads as a shell can run a script, so
		// the list's own shell names are only a floor (shellops.IsShell).
		if gatedWords[base] || shellops.IsShell(base) || strings.HasSuffix(base, ".sh") {
			return true
		}
		for _, a := range c.Assigns {
			if strings.HasPrefix(a, harnessEnv+"=") {
				return true
			}
		}
	}
	return false
}

// NiwaDiagnostic reports whether a Bash or Monitor command, classified as
// CouldBeGated classifies it, only asks niwa why the gate decides as it
// does: its first simple command is `niwa version` or `niwa gate explain
// ...`, run with nothing before it, no assignment prefix and every word
// literal, named as the bare word niwa or as niwaBin (the niwa the gate
// itself resolves), and every other command in the line is one
// CouldBeGated would let through (a filter such as jq or head). The line
// holds no operation and no ref. The caller still fails a line that writes.
// Neither niwa command changes anything, so a policy that can't load lets
// them through: they are how a session blocked by that policy reads why.
func NiwaDiagnostic(res shellops.Result, niwaBin string) bool {
	if len(res.Operations) > 0 || len(res.Refs) > 0 || len(res.Commands) == 0 {
		return false
	}
	c := res.Commands[0]
	if !c.First || c.Via != "" || len(c.Assigns) > 0 || len(c.Argv) < 2 {
		return false
	}
	for _, w := range c.Argv {
		if w == shellops.NonLiteral {
			return false
		}
	}
	for _, p := range c.Patterns {
		if p != "" {
			return false
		}
	}
	if c.Argv[0] != "niwa" && (niwaBin == "" || c.Argv[0] != niwaBin) {
		return false
	}
	switch {
	case c.Argv[1] == "version":
	case len(c.Argv) >= 3 && c.Argv[1] == "gate" && c.Argv[2] == "explain":
	default:
		return false
	}
	return !CouldBeGated(shellops.Result{Commands: res.Commands[1:]}, "Bash")
}
