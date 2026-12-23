package gate

import (
	"testing"
)

// TestBindRootRunTimeGlobDifferential compares the run-time rule's reading
// of a glob operand with the reading before quiet programs were known
// (quietPrograms emptied, so every glob operand that could match authority
// counts, as it did). Over a corpus of programs, glob operands, run-time
// words and what follows on the line, decided for a bound session and one
// no dispatch started, it requires that:
//
//   - no line is denied by the root-binding rule now that wasn't before;
//   - every line that could still make a niwa line of its words (a program
//     that isn't quiet, a line with a shell sink, a process substitution, a
//     niwa word or a run-time program word after it, or an assignment,
//     function or coprocess before it) is denied by that rule whenever it
//     was before, so none of them becomes none or an ask;
//   - only a quiet program's line, with nothing before it but a plain cd
//     and nothing after it but &, stops being denied, and at least one does.
func TestBindRootRunTimeGlobDifferential(t *testing.T) {
	quiet := []string{"cp", "mv", "rm -f", "ls -d", "cat", "grep -l x", "echo", "head", "du", "diff", "chmod 644"}
	runners := []string{
		"rsync -a", "printf", "print", "sort", "install", "tar -cf x", "find", "env", "timeout 30",
		"nice", "nohup", "xargs", "sudo", "exec", "command", "ssh host", "eval", "./run", "/bin/cp",
		"CP", "$X", "ni[!x]a", "make", "node", "python3", "parallel", "watch",
		"script -q /dev/null", "setsid", "stdbuf -o0", "busybox", "git", "gh",
	}
	globs := []string{"[!.]*", "*", "auth[!x]rity", "a*", "[Z-a]uthority", "'auth'*"}
	tails := []string{`"$x"`, "bind-$X", `"$@"`}
	sinks := []string{"", " &", " | sh", " | bash -s", " > f; sh f", "; $X", " | xargs niwa", " && niwa authority check", " > >(sh)", " 2> >(sh)", " & sh", " & $X", " |& sh", " &> >(sh)"}
	// What comes before the command: a plain cd, an assignment that changes
	// where it comes from, what it loads or where cd goes, or a function
	// that takes its name.
	prefixes := []string{"", `cd "$D" && `, `cd "$D"; `, "PATH=. ", "LD_PRELOAD=./x.so ", "PATH=.; ", "export PATH=.; ", "path=(. $path); ", `cp() { ./x "$@"; }; `, "coproc sh; ", `CDPATH=.; cd "$D" && `, `cd() { sh; }; cd "$D" && `}
	// Only these leave a quiet program's line unable to make a niwa line.
	harmlessSink := map[string]bool{"": true, " &": true}
	harmlessPrefix := map[string]bool{"": true, `cd "$D" && `: true, `cd "$D"; `: true}

	type row struct {
		line    string
		harmful bool // could make a niwa line of its words
	}
	var rows []row
	add := func(progs []string, isQuiet bool) {
		for _, pre := range prefixes {
			for _, p := range progs {
				for _, g := range globs {
					for _, tl := range tails {
						for _, s := range sinks {
							rows = append(rows, row{line: pre + p + " " + g + " " + tl + s, harmful: !isQuiet || !harmlessSink[s] || !harmlessPrefix[pre]})
						}
					}
				}
			}
		}
	}
	add(quiet, true)
	add(runners, false)

	decideBoth := func(line string) (before, after []bool) {
		for _, s := range runTimeGlobSessions() {
			saved := quietPrograms
			quietPrograms = map[string]bool{}
			v := decideCmd(line, Floor(), s.b, "default")
			quietPrograms = saved
			before = append(before, v.Rule == RuleBindRoot)
			v = decideCmd(line, Floor(), s.b, "default")
			after = append(after, v.Rule == RuleBindRoot)
		}
		return before, after
	}

	moved := 0
	for _, r := range rows {
		before, after := decideBoth(r.line)
		for k, s := range runTimeGlobSessions() {
			switch {
			case after[k] && !before[k]:
				t.Errorf("%s: %s: denied by %s now, not before", s.name, r.line, RuleBindRoot)
			case before[k] && !after[k] && r.harmful:
				t.Errorf("%s: %s: no longer denied by %s, and its words could make a niwa line", s.name, r.line, RuleBindRoot)
			case before[k] && !after[k]:
				moved++
			}
		}
	}
	if moved == 0 {
		t.Errorf("no quiet program's line stopped being denied by %s; the corpus or the reading is wrong", RuleBindRoot)
	}
	t.Logf("%d lines, %d session verdicts no longer denied by %s", len(rows), moved, RuleBindRoot)
}
