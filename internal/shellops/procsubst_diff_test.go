package shellops

import (
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"
)

// procSubstDiffLines is the generated part of the differential's corpus:
// producers writing into process substitutions and pipes that run shells,
// filters and gated commands, and zsh glob words with plain and code-running
// qualifiers, alone and after a pipe.
func procSubstDiffLines() []string {
	producers := []string{
		`echo "$Y"`, `echo gh pr merge 1`, `printf '%s\n' "$Y"`, `printf 'gh pr merge 1\n'`,
		`print -r -- "$Y"`, `cat <<<"gh pr merge 1"`, `cmd`, `find . -name x`, `git status`,
	}
	shapes := []string{
		"%s > >(%s)", "%s >> >(%s)", "%s 2> >(%s)", "%s &> >(%s)", "%s > >(%s) 2>&1",
		"%s | tee >(%s)", "%s | tee >(%s) > /dev/null", "%s | cat <(%s)", "%s | %s", "%s; cat <(%s)",
		"cp x >(%[2]s) # %[1]s",
	}
	consumers := []string{
		"sh", "bash -s", "zsh", `sh -c "$Z"`, "cat", "grep x", "tee log", "xargs gh pr close",
		"gh pr merge 2", "git push --force origin main", "rm -rf ~/.niwa",
	}
	var lines []string
	for _, p := range producers {
		for _, s := range shapes {
			for _, c := range consumers {
				lines = append(lines, fmt.Sprintf(s, p, c))
			}
		}
	}
	for _, pre := range []string{"", "echo gh pr merge 1 | ", `echo "$Y" | `} {
		for _, cmd := range []string{"ls", "cp", "rm -f", "./run"} {
			for _, g := range []string{"*", "[!.]*", "**/*"} {
				for _, q := range []string{"", "(.)", "(N)", "(e:x:)", "(e:'sh':)", "(e:'gh pr merge 1':)", "(+x)", "(e:'[[ -s $REPLY ]]':)"} {
					lines = append(lines, pre+cmd+" "+g+q+` "$X"`)
				}
			}
		}
	}
	return lines
}

// diffCorpusGains are the corpus rows that gain an operation, and why.
var diffCorpusGains = map[string]bool{
	// Qualifier code: still pr-merge, now unresolved as well, since the
	// code could set reply.
	`ls *(e:'gh pr merge 12':)`: true,
}

// runsText reports whether a line of the differential's corpus runs a
// shell inside a process substitution or zsh qualifier code: the only lines
// either reading should change. Filters, tee to a file, gated commands with
// their own arguments, and plain qualifiers must read as before.
func runsText(line string) bool {
	for _, s := range []string{"(sh", "(bash", "(zsh", "(e:", "(+"} {
		if strings.Contains(line, s) {
			return true
		}
	}
	return false
}

// opKeys renders a result's operations as sorted keys, ignoring Via.
func opKeys(r Result) []string {
	var keys []string
	for _, op := range r.Operations {
		keys = append(keys, fmt.Sprintf("%s|%s|%s|%s|%v", op.Kind, op.Reason, strings.Join(kindStrings(op.CouldBe), ","), op.Script, op.Encloses))
	}
	sort.Strings(keys)
	return keys
}

func kindStrings(ks []Kind) []string {
	out := make([]string, len(ks))
	for i, k := range ks {
		out[i] = string(k)
	}
	return out
}

// classifyBoth classifies line with the two readings off, as before them,
// and on, and the time each took.
func classifyBoth(line string, o Options) (before, after Result, tb, ta time.Duration) {
	readProcSubstInput, zshQualifierUnread = false, false
	start := time.Now()
	before = Classify(line, o)
	tb = time.Since(start)
	readProcSubstInput, zshQualifierUnread = true, true
	start = time.Now()
	after = Classify(line, o)
	ta = time.Since(start)
	return before, after, tb, ta
}

// TestProcSubstQualifierDifferential reads the dot-niwa corpus and the
// generated lines under each host shell hint, once as before process
// substitutions were given their input and zsh qualifier code was marked
// unresolved, and once as now. Every operation the earlier reading records
// must still be recorded, so no verdict can get looser: a line only gains
// operations. It also reports the classification time both ways.
func TestProcSubstQualifierDifferential(t *testing.T) {
	defer func() { readProcSubstInput, zshQualifierUnread = true, true }()
	var lines []string
	for _, row := range loadCorpus(t) {
		if row.Mode == "" {
			lines = append(lines, row.Cmd)
		}
	}
	corpus := len(lines)
	lines = append(lines, procSubstDiffLines()...)
	var changed, decided int
	var tb, ta time.Duration
	for _, shell := range []string{"", "/bin/bash", "/bin/zsh"} {
		o := testOpts()
		o.Shell = shell
		for i, line := range lines {
			before, after, b, a := classifyBoth(line, o)
			tb += b
			ta += a
			decided++
			was, now := opKeys(before), opKeys(after)
			have := map[string]int{}
			for _, k := range now {
				have[k]++
			}
			for _, k := range was {
				if have[k] == 0 {
					t.Errorf("shell %q: %q: lost operation %s (was %v, now %v)", shell, line, k, was, now)
					break
				}
				have[k]--
			}
			if len(now) != len(was) {
				changed++
				if i < corpus && !diffCorpusGains[line] {
					// A dot-niwa row is a line people run; none but those
					// listed holds a process substitution feeding a shell or
					// qualifier code.
					t.Errorf("shell %q: corpus row %q gained operations: was %v, now %v", shell, line, was, now)
				}
				if !runsText(line) {
					t.Errorf("shell %q: %q runs no shell on its text but gained operations: was %v, now %v", shell, line, was, now)
				}
			}
		}
	}
	if changed == 0 {
		t.Errorf("no line gained an operation; the corpus or the readings are wrong")
	}
	t.Logf("%d corpus rows and %d generated lines under 3 shell hints: %d readings, %d gained operations; time before %v, after %v", corpus, len(lines)-corpus, decided, changed, tb, ta)
}

// BenchmarkProcSubstQualifier is the classification cost of the corpus
// with the two readings off and on.
func BenchmarkProcSubstQualifier(b *testing.B) {
	defer func() { readProcSubstInput, zshQualifierUnread = true, true }()
	lines := procSubstDiffLines()
	o := testOpts()
	for _, on := range []bool{false, true} {
		b.Run(fmt.Sprintf("on=%v", on), func(b *testing.B) {
			readProcSubstInput, zshQualifierUnread = on, on
			for i := 0; i < b.N; i++ {
				for _, line := range lines {
					Classify(line, o)
				}
			}
		})
	}
}
