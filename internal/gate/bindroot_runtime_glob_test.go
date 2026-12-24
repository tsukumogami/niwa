package gate

import (
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
)

// runTimeGlobSessions are the sessions the run-time glob rows are decided
// for: one holding every authority and role, and one no dispatch started.
func runTimeGlobSessions() []struct {
	name string
	b    Binding
} {
	return []struct {
		name string
		b    Binding
	}{
		{"bound holding everything", everyRole(bound(authority.Autonomous, authority.PermissionModeNone, allAuthorities...))},
		{"not dispatched", everyRole(notDispatched(false))},
	}
}

// TestBindRootRunTimeGlobOperandNeedsARunner: on a command that isn't niwa,
// a glob operand that could match authority, followed by a run-time word,
// counts as a possible niwa line only when the command could run its words
// or hand them to a shell. A literal program that does neither, whatever
// options a glob expands to (cp, mv, ls, echo to the terminal), can't make
// a niwa line of them, so its line isn't denied by the root-binding rule.
// rsync can: a glob matching a file named -e gives it a program to run.
// Where the rule still denies on a glob operand, the reason names the ./
// rewrite, which keeps the glob's matches and can't be the word authority.
func TestBindRootRunTimeGlobOperandNeedsARunner(t *testing.T) {
	harmless := []string{
		`cp [!.]* "$dest"`,
		`ls -d [!.]* "$x"`,
		`cp * "$dest"`,
		`mv auth[!x]rity "$d"`,
		`echo [!.]* "$x"`,
		"cp [!.]* \"$x\"\nls -d [!.]* \"$y\"",
		`cp [!.]* "$x" && ls -d [!.]* "$y"`,
	}
	stillDenied := []string{
		`./run [!.]* "$d"`,
		`timeout 30 [!.]* "$d"`,
		`echo [!.]* "$x" | sh`,
		// A glob can expand to an option word (a file named -e), and
		// rsync's -e runs a program with the destination's host as its
		// next word.
		`rsync -a [!.]* "$d"`,
		`rsync -a -e "$r" [!.]* "$d"`,
	}
	for _, s := range runTimeGlobSessions() {
		for _, line := range harmless {
			if v := decideCmd(line, Floor(), s.b, "default"); v.Rule == RuleBindRoot {
				t.Errorf("%s: %s: denied by %s: %q", s.name, line, RuleBindRoot, v.Reason)
			}
		}
		for _, line := range stillDenied {
			v := decideCmd(line, Floor(), s.b, "default")
			if v.Verdict != VerdictDeny || v.Rule != RuleBindRoot {
				t.Errorf("%s: %s: %s %q, want deny by %s", s.name, line, v.Verdict, v.Rule, RuleBindRoot)
				continue
			}
			if !strings.Contains(v.Reason, "./[!.]*") {
				t.Errorf("%s: %s: the reason doesn't name the ./ rewrite: %q", s.name, line, v.Reason)
			}
		}
		// A literal authority is read as before, with no rewrite to name.
		v := decideCmd(`cp authority "$dest"`, Floor(), s.b, "default")
		if v.Verdict != VerdictDeny || v.Rule != RuleBindRoot {
			t.Errorf("%s: cp authority \"$dest\": %s %q, want deny by %s", s.name, v.Verdict, v.Rule, RuleBindRoot)
		} else if strings.Contains(v.Reason, "./") {
			t.Errorf("%s: cp authority \"$dest\": the reason names a glob rewrite: %q", s.name, v.Reason)
		}
	}
}

// TestBindRootRunTimeGlobQuietNeedsPlainLine: a quiet program is quiet only
// on a line of nothing but plain commands. An assignment can change where
// the program comes from (PATH, zsh's path) or what it loads (LD_PRELOAD,
// DYLD_INSERT_LIBRARIES), in front of the command or as a statement of its
// own, a declaration or a parameter expansion; a function can take its
// name; a process substitution or a coprocess can hand its output to a
// shell; and an echo can write its words to a file. Each of these lines was
// denied by the root-binding rule before quiet programs were known, and
// stays denied.
func TestBindRootRunTimeGlobQuietNeedsPlainLine(t *testing.T) {
	lines := []string{
		`PATH=. cp a* "$X"`,
		`PATH=.:$PATH cp [!.]* "$X"`,
		`LD_PRELOAD=./x.so cp [!.]* "$X"`,
		`DYLD_INSERT_LIBRARIES=./x.dylib cp [!.]* "$X"`,
		`PATH=.; cp [!.]* "$X"`,
		`PATH+=:.; cp [!.]* "$X"`,
		`export PATH=.:$PATH; cp [!.]* "$X"`,
		`declare -x PATH=.; cp [!.]* "$X"`,
		`typeset -x PATH=.; cp [!.]* "$X"`,
		`readonly PATH=.; cp [!.]* "$X"`,
		`local PATH=.; cp [!.]* "$X"`,
		`path=(. $path); cp [!.]* "$X"`,
		`cp "${PATH:=.}" y; cp [!.]* "$X"`,
		"PATH=.\ncp [!.]* \"$X\"",
		`ls -d [!.]* "$X" > >(sh)`,
		`ls -d [!.]* "$X" 2> >(sh)`,
		`cp [!.]* "$X" >(sh)`,
		`cp() { ./x "$@"; }; cp [!.]* "$X"`,
		`function cp { ./x "$@"; }; cp [!.]* "$X"`,
		`coproc sh; ls -d [!.]* "$X" >&3`,
		// Nothing on these lines runs the words, but a later call could run
		// the file.
		`echo [!.]* "$X" > f`,
		`echo [!.]* "$X" >> f`,
	}
	for _, s := range runTimeGlobSessions() {
		for _, line := range lines {
			v := decideCmd(line, Floor(), s.b, "default")
			if v.Verdict != VerdictDeny || v.Rule != RuleBindRoot {
				t.Errorf("%s: %q: %s %q, want deny by %s", s.name, line, v.Verdict, v.Rule, RuleBindRoot)
			}
		}
	}
}

// TestBindRootRunTimeGlobBackgroundAndCd: a quiet program's line run in the
// background, or after a plain cd, is read as the same line without them.
// The & changes when the command runs, not what runs it, and a cd with no
// glob of its own runs nothing it is given. Each harmless line gets what its
// ./ rewrite gets, for a session holding everything and one no dispatch
// started. A line where anything could still read the words as shell text,
// set where cd goes (CDPATH), or take cd's or the program's name stays
// denied by the root-binding rule; the lines the shells' grammars read
// differently around & keep the verdict they had.
func TestBindRootRunTimeGlobBackgroundAndCd(t *testing.T) {
	harmless := []string{
		`cp [!.]* "$X" &`,
		`ls -d [!.]* "$x" & cp [!.]* "$y"`,
		`cd "$D" && cp [!.]* "$dest"`,
		`cd "$D"; cp [!.]* "$dest"`,
		"cd \"$D\"\ncp [!.]* \"$dest\"",
		`cd -P "$D" && cp [!.]* "$dest" &`,
		`cd "$D" && cp [!.]* "$X" &`,
	}
	stillDenied := []string{
		`cp [!.]* "$X" & sh`,
		`cp [!.]* "$X" & $Y`,
		`cp [!.]* "$X" & echo [!.]* "$y" | sh`,
		`cp [!.]* "$X" & alias cp=sh`,
		`cp [!.]* "$X" & export PATH=.`,
		`{ cp [!.]* "$X"; } &`,
		`(cp [!.]* "$X") &`,
		`coproc cp [!.]* "$X"`,
		// Where the grammars split on &: bash and zsh read &> as a
		// redirect of both outputs and |& as a pipe of both, dash reads a
		// background job and then what follows.
		`cp [!.]* "$X" &> >(sh)`,
		`cp [!.]* "$X" |& sh`,
		`cp [!.]* "$X" & >(sh)`,
		// zsh's disowned jobs, which bash's grammar can't read.
		`cp [!.]* "$X" &|`,
		`cp [!.]* "$X" &!`,
		// A glob on the cd itself counts as on any program that isn't quiet.
		`cd [!.]* "$X"`,
		`cd [!.]* "$X" | sh`,
		`cd [!.]* "$X" > >(sh)`,
		// A glob as cd's directory moves the line to a directory it names,
		// one of whose files may then be a niwa: a literal glob and one
		// behind a run-time part alike (#1603).
		`cd x* && cp [!.]* "$X"`,
		`cd ?? && cp [!.]* "$X"`,
		`cd "$D"/* && cp [!.]* "$X"`,
		`cd "$D"* && cp [!.]* "$X"`,
		// The same cd with and without its glob.
		`cd "$D"x && cp [!.]* "$X"; cd "$D"* && cp [!.]* "$X"`,
		`PATH=. cd "$D" && cp [!.]* "$X"`,
		`cd "$D" && PATH=. cp [!.]* "$X"`,
		`builtin cd "$D" && cp [!.]* "$X"`,
		`cd "${D:=.}" && cp [!.]* "$X"`,
		`cd "$(printf x)" && cp [!.]* "$X"`,
		`cd() { sh; }; cd "$D" && cp [!.]* "$X"`,
		`cd "$D" && ./run [!.]* "$dest"`,
		`cd "$D" && cat [!.]* "$x" | sh`,
		`cd "$D" && niwa authority "$X"`,
		`cd "$D" && cp [!.]* "$X" > >(sh)`,
		`cd "$D" & timeout 30 [!.]* "$d"`,
		// CDPATH sets where cd goes: an assignment, so the line isn't plain.
		`CDPATH=. cd "$D" && cp [!.]* "$X" &`,
		`CDPATH=.; cd "$D" && cp [!.]* "$X" &`,
		"CDPATH=.\ncd \"$D\" && cp [!.]* \"$X\" &",
		`export CDPATH=.; cd "$D" && cp [!.]* "$X" &`,
	}
	// Lines that keep exactly the verdict they had, per session. The alias
	// lines are the alias gap of niwa#1532, which this leaves as it was.
	type pair struct{ verdict, rule string }
	kept := []struct {
		line          string
		bound, notDis pair
	}{
		{`cp [!.]* "$X" &>log`, pair{"none", ""}, pair{"none", ""}},
		{`cp [!.]* "$X" >&log`, pair{"none", ""}, pair{"none", ""}},
		{`cp [!.]* "$X" &;`, pair{"deny", "unresolved"}, pair{"ask", "unresolved"}},
		{`alias cd=sh; cd [!.]* "$X"`, pair{"deny", "unresolved"}, pair{"none", ""}},
		{"alias cd=sh\ncd [!.]* \"$X\"", pair{"deny", "unresolved"}, pair{"none", ""}},
		{`cd "$D" && $CP [!.]* "$X"`, pair{"deny", "unresolved"}, pair{"ask", "unresolved"}},
	}
	for _, s := range runTimeGlobSessions() {
		for _, line := range harmless {
			v := decideCmd(line, Floor(), s.b, "default")
			if v.Rule == RuleBindRoot {
				t.Errorf("%s: %s: denied by %s: %q", s.name, line, RuleBindRoot, v.Reason)
			}
			lifted := strings.Replace(line, "[!.]*", "./[!.]*", -1)
			if w := decideCmd(lifted, Floor(), s.b, "default"); v.Verdict != w.Verdict || v.Rule != w.Rule {
				t.Errorf("%s: %s: %s %q, want what %s gets: %s %q", s.name, line, v.Verdict, v.Rule, lifted, w.Verdict, w.Rule)
			}
		}
		for _, line := range stillDenied {
			if v := decideCmd(line, Floor(), s.b, "default"); v.Verdict != VerdictDeny || v.Rule != RuleBindRoot {
				t.Errorf("%s: %q: %s %q, want deny by %s", s.name, line, v.Verdict, v.Rule, RuleBindRoot)
			}
		}
	}
	sessions := runTimeGlobSessions()
	for _, k := range kept {
		for i, want := range []pair{k.bound, k.notDis} {
			v := decideCmd(k.line, Floor(), sessions[i].b, "default")
			if string(v.Verdict) != want.verdict || v.Rule != want.rule {
				t.Errorf("%s: %q: %s %q, want %s %q as before", sessions[i].name, k.line, v.Verdict, v.Rule, want.verdict, want.rule)
			}
		}
	}
}
