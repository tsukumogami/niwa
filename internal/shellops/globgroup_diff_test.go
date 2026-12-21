package shellops

import (
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"
)

// globGroupSuffixes are what follows a word's stem in the generated lines:
// nothing, zsh qualifier lists, bash extended globs and zsh groups.
var globGroupSuffixes = []string{"", "(.)", "(N)", "(/)", "(.N)", "(om[1,3])", "(EN)", "?(.)", "@(t)", "+(h)", "*(.)", "!(x)", "(a|b)"}

// globGroupNamed are command-word stems a group could turn into a gated
// program, a shell or a listed script.
var globGroupNamed = []string{"gi", "gi?", "g*", "s", "s?", "/bin/s?", "./merge-exec.s", "./merge-exec.s*", "ni"}

// globGroupHarmless are lines whose stems name no gated program; every
// suffix is appended to their last word.
var globGroupHarmless = []string{"ls repo/*", "cat repo/main.go", "rm -f build/*.o", "ls -d src/*", "cp repo/*.go out", "git add repo/*.go", "wc -l *.txt"}

func globGroupLines() (named, harmless []string) {
	for _, stem := range globGroupNamed {
		for _, suf := range globGroupSuffixes {
			for _, rest := range []string{" push --force origin main", ` -c "$X"`, " pr merge 1", " x"} {
				named = append(named, stem+suf+rest)
			}
		}
	}
	for _, line := range globGroupHarmless {
		for _, suf := range globGroupSuffixes {
			harmless = append(harmless, line+suf)
		}
	}
	return named, harmless
}

// globGroupKeys renders what a result could do: its operations (without
// Via), and the patterns and redirect globs the gate matches against
// protected paths and command rules.
func globGroupKeys(r Result) []string {
	var keys []string
	for _, op := range r.Operations {
		could := make([]string, len(op.CouldBe))
		for i, k := range op.CouldBe {
			could[i] = string(k)
		}
		keys = append(keys, fmt.Sprintf("op %s|%s|%s|%s", op.Kind, op.Reason, strings.Join(could, ","), op.Script))
	}
	sort.Strings(keys)
	return keys
}

// TestGlobGroupDifferential reads the dot-niwa corpus and the generated lines
// under each host shell hint, once as before groups were read as stars
// (readGlobGroups off) and once as now. No operation the earlier reading
// records may be lost, so no verdict gets looser; a harmless line, whose
// stars can reach no gated program, must read exactly as before. It reports
// the classification time both ways.
func TestGlobGroupDifferential(t *testing.T) {
	defer func() { readGlobGroups = true }()
	var corpus []string
	for _, row := range loadCorpus(t) {
		if row.Mode == "" {
			corpus = append(corpus, row.Cmd)
		}
	}
	named, harmless := globGroupLines()
	isHarmless := map[string]bool{}
	for _, l := range harmless {
		isHarmless[l] = true
	}
	lines := append(append(append([]string{}, corpus...), named...), harmless...)
	var readings, gained int
	var tb, ta time.Duration
	for _, shell := range []string{"", "/bin/bash", "/bin/zsh"} {
		o := testOpts()
		o.Shell = shell
		for _, line := range lines {
			readGlobGroups = false
			start := time.Now()
			before := Classify(line, o)
			tb += time.Since(start)
			readGlobGroups = true
			start = time.Now()
			after := Classify(line, o)
			ta += time.Since(start)
			readings++
			was, now := globGroupKeys(before), globGroupKeys(after)
			have := map[string]int{}
			for _, k := range now {
				have[k]++
			}
			for _, k := range was {
				if have[k] == 0 {
					t.Errorf("shell %q: %q: lost %s (was %v, now %v)", shell, line, k, was, now)
					break
				}
				have[k]--
			}
			if strings.Join(was, "\n") != strings.Join(now, "\n") {
				gained++
				if isHarmless[line] {
					t.Errorf("shell %q: harmless %q changed: was %v, now %v", shell, line, was, now)
				}
			}
		}
	}
	if gained == 0 {
		t.Errorf("no line changed; the generated lines or the reading are wrong")
	}
	t.Logf("%d corpus rows, %d named and %d harmless generated lines under 3 shell hints: %d readings, %d changed; time before %v, after %v", len(corpus), len(named), len(harmless), readings, gained, tb, ta)
}

// BenchmarkGlobGroup is the classification cost of the generated lines with
// groups read as stars and without.
func BenchmarkGlobGroup(b *testing.B) {
	defer func() { readGlobGroups = true }()
	named, harmless := globGroupLines()
	lines := append(named, harmless...)
	o := testOpts()
	for _, on := range []bool{false, true} {
		b.Run(fmt.Sprintf("on=%v", on), func(b *testing.B) {
			readGlobGroups = on
			for i := 0; i < b.N; i++ {
				for _, line := range lines {
					Classify(line, o)
				}
			}
		})
	}
}
