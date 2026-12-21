package gate

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/shellops"
)

// patternWatchdog is the hook's own deadline: a verdict must come well
// before it.
const patternWatchdog = 1500 * time.Millisecond

func patternLine(inst, line string) shellops.Result {
	o := Floor().ShellopsOptions()
	o.Cwd = inst
	o.Shell = "/bin/zsh"
	return ClassifyLine(line, o)
}

func patternHasReason(r shellops.Result, reason string) bool {
	for _, op := range r.Operations {
		if op.Kind == shellops.Unresolved && op.Reason == reason {
			return true
		}
	}
	return false
}

func patternHasKind(r shellops.Result, k shellops.Kind) bool {
	for _, op := range r.Operations {
		if op.Kind == k {
			return true
		}
	}
	return false
}

// TestPatternWordsSecondReadBounded: a line that matches a planted file is
// read twice, and the second read runs under the same limits as the first.
// A line near MaxInput of matching statements still reads as the operation
// within the watchdog, and the second read costs about what the first does.
func TestPatternWordsSecondReadBounded(t *testing.T) {
	_, inst := protectFixture(t)
	writeFile(t, filepath.Join(inst, "--force"), "\n")
	stmt := "git push --forc^x origin HEAD:refs/heads/dev%d; "
	lines := map[string]string{}
	var b strings.Builder
	for i := 0; b.Len() < shellops.MaxInput-64; i++ {
		fmt.Fprintf(&b, stmt, i)
	}
	lines["near MaxInput"] = b.String()
	// Under MaxOperations, so neither read trips and both run in full.
	b.Reset()
	for i := 0; i < shellops.MaxOperations/2; i++ {
		fmt.Fprintf(&b, stmt, i)
	}
	lines["under MaxOperations"] = b.String()
	// A loop whose body the walk reads many times, near the step budget.
	lines["nested loops"] = strings.Repeat("for a in 1 2 3 4 5 6 7 8; do ", 5) + "git push --forc^x origin HEAD:refs/heads/dev" + strings.Repeat("; done", 5)
	// Functions that each call the next and fan out, walked near the step
	// budget, with the pattern word at the top level.
	b.Reset()
	for i := 0; i < 80; i++ {
		fmt.Fprintf(&b, "f%d() { echo step %d; f%d; f%d; cat notes.txt | grep -c x; }\n", i, i, i+1, i+2)
	}
	// Before the call: a function may change directory, so after it the
	// directory isn't known (TestZshExtendedGlobOperandDirUnknown).
	b.WriteString("git push --forc^x origin HEAD:refs/heads/dev; f0\n")
	lines["dense functions"] = b.String()
	o := Floor().ShellopsOptions()
	o.Cwd, o.Shell = inst, "/bin/zsh"
	for name, line := range lines {
		start := time.Now()
		r := patternLine(inst, line)
		took := time.Since(start)
		if !patternHasKind(r, shellops.ForcePush) && !patternHasReason(r, shellops.ReasonLimit) {
			t.Errorf("%s (%d bytes): neither force-push nor limit", name, len(line))
		}
		if name == "under MaxOperations" && !patternHasKind(r, shellops.ForcePush) {
			t.Errorf("%s (%d bytes): no force-push", name, len(line))
		}
		if took > patternWatchdog {
			t.Errorf("%s (%d bytes) took %v, past the watchdog", name, len(line), took)
		}
		start = time.Now()
		first := shellops.Classify(line, o)
		once := time.Since(start)
		t.Logf("%s (%d bytes, %d pattern words, limit %v): ClassifyLine %v, one Classify %v", name, len(line), len(first.PatternWords), patternHasReason(first, shellops.ReasonLimit), took, once)
	}
}

// TestPatternWordsCountBounded: up to maxPatternWords distinct pattern
// words are expanded, each in a directory of thousands of entries, within
// the watchdog; one more makes the line unresolved with ReasonLimit, as a
// glob write past its bounds is a write.
func TestPatternWordsCountBounded(t *testing.T) {
	_, inst := protectFixture(t)
	dir := filepath.Join(inst, "wide")
	const entries = 9000 // under MaxGlobEntries
	for i := 0; i < entries; i++ {
		writeFile(t, filepath.Join(dir, fmt.Sprintf("f%05d", i)), "")
	}
	words := func(n int) string {
		var ws []string
		for i := 0; i < n; i++ {
			ws = append(ws, fmt.Sprintf("q%d^x", i))
		}
		return "cd wide && ls " + strings.Join(ws, " ")
	}
	// The work is bounded for the whole line, not for each word: a few
	// words over a large directory are read, and 64 over it, each testing
	// every name there, are past the line's budget and get the limit.
	for _, c := range []struct {
		n     int
		limit bool
	}{{5, false}, {maxPatternWords, true}} {
		start := time.Now()
		r := patternLine(inst, words(c.n))
		took := time.Since(start)
		if got := patternHasReason(r, shellops.ReasonLimit); got != c.limit {
			t.Errorf("%d pattern words over %d entries: limit %v, want %v", c.n, entries, got, c.limit)
		}
		// A loose sanity bound only; the budget is what bounds the work.
		if took > patternWatchdog {
			t.Errorf("%d pattern words over %d entries took %v, past the watchdog", c.n, entries, took)
		}
		t.Logf("%d pattern words over %d entries: %v", c.n, entries, took)
	}
	if r := patternLine(inst, words(maxPatternWords+1)); !patternHasReason(r, shellops.ReasonLimit) {
		t.Errorf("%d pattern words: not unresolved limit", maxPatternWords+1)
	}
	// The same word written many times is one word.
	same := "ls" + strings.Repeat(" q1^x", 10*maxPatternWords)
	if r := patternLine(inst, same); patternHasReason(r, shellops.ReasonLimit) {
		t.Errorf("one pattern word written %d times: unresolved limit", 10*maxPatternWords)
	}
	// A pattern whose expansion runs past the glob bounds is the limit too.
	for i := entries; i < MaxGlobEntries+10; i++ {
		writeFile(t, filepath.Join(dir, fmt.Sprintf("f%05d", i)), "")
	}
	if r := patternLine(inst, "cd wide && ls f^x"); !patternHasReason(r, shellops.ReasonLimit) {
		t.Errorf("a pattern word over %d entries: not unresolved limit", MaxGlobEntries)
	}
}
