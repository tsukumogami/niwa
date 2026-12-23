package shellops

import (
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"
)

// editGlobEditors are in-place editors, with the options that make them
// edit in place or not, and readers that only print.
var editGlobEditors = []string{
	"sed -i s/a/b/", "sed -i.bak -e s/a/b/", "sed -I '' s/a/b/", "sed -I s/a/b/", "sed -I.bak s/a/b/",
	"sed -ni -e p", "sed --in-place s/a/b/", "sed -i --", "sed -i", "sed s/a/b/", "sed -n p", "gsed -i s/a/b/",
	"perl -pi -e s/a/b/", "perl -i -pe 1", "perl -i.bak -pe 1", "perl -i", "perl -ne 1",
	"ruby -pi -e 1", "ruby -ne 1",
	"gawk -i inplace 1", "awk -i inplace 1", "gawk -i inplace", "gawk 1",
	"gofmt -w", "gofmt -w=false", "gofmt -l", "gofmt", "gofmt $X",
}

// editGlobReaching are operands whose files may be protected ones.
var editGlobReaching = []string{
	".claude/settings.js*", ".claude/*.json", ".niwa/authorit?.json", ".claude/hooks/*/gate-*.sh",
	"~/.claude/settings.js*", "~nobody/.claude/*", ".clau[d]e/settings.json", `"$X" .claude/settings.js*`,
	".claude/settings.json .claude/s*", "*", ".*/*",
}

// editGlobOrdinary are operands naming only ordinary files.
var editGlobOrdinary = []string{"repo/*.go", "repo/ma?n.go", "build/*.o", "src/[ab].c", "repo/main.go"}

func editGlobLines() (reaching, ordinary []string) {
	for _, e := range editGlobEditors {
		for _, o := range editGlobReaching {
			reaching = append(reaching, e+" "+o)
		}
		for _, o := range editGlobOrdinary {
			ordinary = append(ordinary, e+" "+o)
		}
	}
	return reaching, ordinary
}

// editGlobKeys renders what a result could do: its operations (without
// Via), its literal write targets and its glob write targets.
func editGlobKeys(r Result) (ops, writes []string) {
	for _, op := range r.Operations {
		could := make([]string, len(op.CouldBe))
		for i, k := range op.CouldBe {
			could[i] = string(k)
		}
		ops = append(ops, fmt.Sprintf("op %s|%s|%s|%s", op.Kind, op.Reason, strings.Join(could, ","), op.Script))
	}
	for _, w := range r.Writes {
		writes = append(writes, "write "+w.Path)
	}
	for _, w := range r.RedirectGlobs {
		writes = append(writes, "glob "+w.Path)
	}
	sort.Strings(ops)
	sort.Strings(writes)
	return ops, writes
}

// TestEditGlobDifferential reads the dot-niwa corpus and the generated lines
// under each host shell hint, once as before an in-place editor's glob
// operands were write targets (readEditGlobs off) and once as now. No
// operation, write target or glob target the earlier reading records may be
// lost, so no verdict gets looser. A line whose operands name only ordinary
// files may gain glob targets but no operation. It reports the
// classification time both ways.
func TestEditGlobDifferential(t *testing.T) {
	defer func() { readEditGlobs = true }()
	var corpus []string
	for _, row := range loadCorpus(t) {
		if row.Mode == "" {
			corpus = append(corpus, row.Cmd)
		}
	}
	reaching, ordinary := editGlobLines()
	isOrdinary := map[string]bool{}
	for _, l := range ordinary {
		isOrdinary[l] = true
	}
	lines := append(append(append([]string{}, corpus...), reaching...), ordinary...)
	var readings, changed int
	var tb, ta time.Duration
	for _, shell := range []string{"", "/bin/bash", "/bin/zsh"} {
		o := testOpts()
		o.Shell = shell
		for _, line := range lines {
			readEditGlobs = false
			start := time.Now()
			before := Classify(line, o)
			tb += time.Since(start)
			readEditGlobs = true
			start = time.Now()
			after := Classify(line, o)
			ta += time.Since(start)
			readings++
			wasOps, wasWrites := editGlobKeys(before)
			nowOps, nowWrites := editGlobKeys(after)
			was := append(append([]string{}, wasOps...), wasWrites...)
			now := append(append([]string{}, nowOps...), nowWrites...)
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
				changed++
			}
			if isOrdinary[line] && strings.Join(wasOps, "\n") != strings.Join(nowOps, "\n") {
				t.Errorf("shell %q: ordinary %q gained an operation: was %v, now %v", shell, line, wasOps, nowOps)
			}
		}
	}
	if changed == 0 {
		t.Errorf("no line changed; the generated lines or the reading are wrong")
	}
	t.Logf("%d corpus rows, %d reaching and %d ordinary generated lines under 3 shell hints: %d readings, %d changed; time before %v, after %v", len(corpus), len(reaching), len(ordinary), readings, changed, tb, ta)
}

// BenchmarkEditGlob is the classification cost of the generated lines with
// an in-place editor's glob operands read as write targets and without.
func BenchmarkEditGlob(b *testing.B) {
	defer func() { readEditGlobs = true }()
	reaching, ordinary := editGlobLines()
	lines := append(reaching, ordinary...)
	o := testOpts()
	for _, on := range []bool{false, true} {
		b.Run(fmt.Sprintf("on=%v", on), func(b *testing.B) {
			readEditGlobs = on
			for i := 0; i < b.N; i++ {
				for _, line := range lines {
					Classify(line, o)
				}
			}
		})
	}
}
