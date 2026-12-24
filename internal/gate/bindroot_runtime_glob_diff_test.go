package gate

import (
	"reflect"
	"testing"

	"github.com/tsukumogami/niwa/internal/shellops"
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
//
// Reading a line is nearly all of what a decision costs, and the reading
// depends on neither quietPrograms nor the session, so each line is read once
// for its four decisions, with classify, as the package's other tests read
// it. A few hundred lines, the same on every run, are also read afresh for
// each decision, with ClassifyLine, the function the gate reads a line with,
// and must get the same verdicts. That catches a reading that comes to use
// quietPrograms, and a ClassifyLine that reads these lines differently from
// classify. ClassifyLine isn't given the session: if it ever is, by an option
// say, pass it here too, or these lines can't tell.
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

	known := quietPrograms
	defer func() { quietPrograms = known }()
	// decideBoth gives decide's verdict with quietPrograms emptied, and with
	// it as it is.
	decideBoth := func(decide func() Verdict) (before, after Verdict) {
		quietPrograms = map[string]bool{}
		before = decide()
		quietPrograms = known
		return before, decide()
	}

	p := Floor()
	sessions := runTimeGlobSessions()
	moved, reread, rereadMoved := 0, 0, 0
	for i, r := range rows {
		in := classify(r.line, p)
		// The strides are primes, so the lines read again differ in every
		// part. The harmless ones, few of all, have a shorter one.
		again := i%401 == 0 || !r.harmful && i%29 == 0
		if again {
			reread++
		}
		for _, s := range sessions {
			before, after := decideBoth(func() Verdict { return Decide(in, p, binder(s.b), "default") })
			was, is := before.Rule == RuleBindRoot, after.Rule == RuleBindRoot
			switch {
			case is && !was:
				t.Errorf("%s: %s: denied by %s now, not before", s.name, r.line, RuleBindRoot)
			case was && !is && r.harmful:
				t.Errorf("%s: %s: no longer denied by %s, and its words could make a niwa line", s.name, r.line, RuleBindRoot)
			case was && !is:
				moved++
			}
			if !again {
				continue
			}
			ownBefore, ownAfter := decideBoth(func() Verdict {
				p := Floor()
				opts := p.ShellopsOptions()
				opts.Cwd = testInstance
				res := ClassifyLine(r.line, opts)
				ops := append(append([]shellops.Operation{}, res.Operations...), ResolveRefs(res.Refs)...)
				return Decide(Input{Operations: ops, Commands: res.Commands, Instance: testInstance, Text: r.line}, p, binder(s.b), "default")
			})
			if !reflect.DeepEqual(ownBefore, before) || !reflect.DeepEqual(ownAfter, after) {
				t.Errorf("%s: %s: read for each decision it gets %+v without quiet programs and %+v with them; read once, %+v without and %+v with: either the reading depends on more than the line, and this test must read it for each decision, or ClassifyLine and classify read it differently, and this test must read every line with ClassifyLine",
					s.name, r.line, ownBefore, ownAfter, before, after)
			}
			if was && !is {
				rereadMoved++
			}
		}
	}
	if moved == 0 {
		t.Errorf("no quiet program's line stopped being denied by %s; the corpus or the reading is wrong", RuleBindRoot)
	}
	if rereadMoved == 0 {
		t.Errorf("none of the %d lines read again stopped being denied by %s; choose them so that some do", reread, RuleBindRoot)
	}
	t.Logf("%d lines, %d session verdicts no longer denied by %s; %d lines read again for each decision, %d of those verdicts among them",
		len(rows), moved, RuleBindRoot, reread, rereadMoved)
}
