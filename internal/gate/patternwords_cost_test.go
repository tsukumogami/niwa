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
	}{{2, false}, {maxPatternWords, true}} {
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

// TestPatternWordsLongNamesCharged: a name test costs what matching does,
// and a star before a long literal piece tries the piece at every place in
// the name: about the name's length times the piece's. Long names under such
// patterns are charged for it, so the line reaches the limit long before
// its time is near the watchdog, as a few names under a short pattern don't.
func TestPatternWordsLongNamesCharged(t *testing.T) {
	_, inst := protectFixture(t)
	long := filepath.Join(inst, "long")
	for i := 0; i < 300; i++ {
		writeFile(t, filepath.Join(long, strings.Repeat("b", 250)+fmt.Sprintf("%03d", i)), "")
	}
	for _, piece := range []int{50, 249} {
		var ws []string
		for i := 0; i < maxPatternWords; i++ {
			ws = append(ws, "a#"+strings.Repeat("b", piece)+fmt.Sprintf("c%d", i))
		}
		start := time.Now()
		r := patternLine(inst, "cd long && ls "+strings.Join(ws, " "))
		took := time.Since(start)
		if !patternHasReason(r, shellops.ReasonLimit) {
			t.Errorf("64 words with a %d-byte piece after a star over 300 names of 253 bytes: not unresolved limit", piece)
		}
		// A loose sanity bound only, which holds under -race too.
		if took > patternWatchdog/4 {
			t.Errorf("64 words with a %d-byte piece over 300 long names took %v", piece, took)
		}
		t.Logf("64 words with a %d-byte piece over 300 long names: %v", piece, took)
	}
	// Just under the budget, with as much matching as it lets through: one
	// word with a 250-byte piece over 70 such names.
	few := filepath.Join(inst, "few")
	for i := 0; i < 70; i++ {
		writeFile(t, filepath.Join(few, strings.Repeat("b", 250)+fmt.Sprintf("%03d", i)), "")
	}
	pat := "*" + strings.Repeat("b", 250) + "c"
	start := time.Now()
	_, over, cost := resolvePatternWords([]shellops.PatternWord{{Word: "a#" + pat[1:], Pattern: pat, Dir: few}})
	took := time.Since(start)
	if want := globOpenCost + 1 + 70*(1+len(pat)*253/globMatchUnit); over || cost != want {
		t.Errorf("one word with a 250-byte piece over 70 long names: over %v, cost %d, want not over, cost %d", over, cost, want)
	}
	if took > patternWatchdog/4 {
		t.Errorf("one word with a 250-byte piece over 70 long names took %v", took)
	}
	t.Logf("one word with a 250-byte piece over 70 long names: cost %d, %v", cost, took)
}

// TestPatternWordsWorkCounted: the work of a line's pattern words is counted
// (globReader.cost), not timed. Each scan of a directory costs its entries
// and one, and each name checked costs one, against maxPatternCost for the
// whole line; a scan can pass it by one directory at most, which
// MaxGlobEntries bounds. A directory several words read is read once, so
// its entries count once against MaxGlobEntries.
func TestPatternWordsWorkCounted(t *testing.T) {
	_, inst := protectFixture(t)
	wide := filepath.Join(inst, "wide")
	const entries = 9000
	for i := 0; i < entries; i++ {
		writeFile(t, filepath.Join(wide, fmt.Sprintf("f%05d", i)), "")
	}
	tree := filepath.Join(inst, "tree")
	for i := 0; i < 30; i++ {
		for j := 0; j < 30; j++ {
			writeFile(t, filepath.Join(tree, fmt.Sprintf("d%02d", i), fmt.Sprintf("e%02d", j), "f"), "")
		}
	}
	in := func(dir string, n int, pattern func(int) string) []shellops.PatternWord {
		var ws []shellops.PatternWord
		for i := 0; i < n; i++ {
			p := pattern(i)
			ws = append(ws, shellops.PatternWord{Word: p, Pattern: p, Dir: dir})
		}
		return ws
	}
	q := func(i int) string { return fmt.Sprintf("q%d*", i) }
	ceiling := maxPatternCost + globOpenCost + MaxGlobEntries + 1

	// Two words over one directory: two scans, one read. Read twice, its
	// entries would pass MaxGlobEntries.
	_, over, cost := resolvePatternWords(in(wide, 2, q))
	if want := globOpenCost + 2*(entries+1); over || cost != want {
		t.Errorf("2 words over %d entries: over %v, cost %d, want false, %d", entries, over, cost, want)
	}
	// 64 words over 300 entries are inside the budget.
	small := filepath.Join(inst, "small")
	for i := 0; i < 300; i++ {
		writeFile(t, filepath.Join(small, fmt.Sprintf("f%03d", i)), "")
	}
	want := globOpenCost + maxPatternWords*301
	if _, over, cost := resolvePatternWords(in(small, maxPatternWords, q)); over || cost != want {
		t.Errorf("%d words over 300 entries: over %v, cost %d, want false, %d", maxPatternWords, over, cost, want)
	}
	// Opening a directory costs globOpenCost, so a walk of many empty or
	// small directories is bounded as a scan of a large one is.
	if _, over, _ := resolvePatternWords(in(tree, 1, func(int) string { return "*/*/x*" })); !over {
		t.Errorf("a word opening the 930 directories of a tree: not over")
	}
	for _, c := range []struct {
		name string
		ws   []shellops.PatternWord
	}{
		{"64 words over one large directory", in(wide, maxPatternWords, q)},
		{"64 words each matching every name", in(wide, maxPatternWords, func(i int) string { return fmt.Sprintf("f*%d*", i%10) })},
		{"64 words walking a tree", in(tree, maxPatternWords, func(i int) string { return fmt.Sprintf("*/*/f%d*", i) })},
		{"64 words walking a tree with **", in(tree, maxPatternWords, func(i int) string { return fmt.Sprintf("**/f%d*", i) })},
	} {
		start := time.Now()
		_, over, cost := resolvePatternWords(c.ws)
		took := time.Since(start)
		if cost > ceiling {
			t.Errorf("%s: cost %d, past %d", c.name, cost, ceiling)
		}
		if cost > maxPatternCost && !over {
			t.Errorf("%s: cost %d past maxPatternCost and not over", c.name, cost)
		}
		// A loose sanity bound only.
		if took > patternWatchdog/4 {
			t.Errorf("%s took %v", c.name, took)
		}
		t.Logf("%s: over %v, cost %d, %v", c.name, over, cost, took)
	}
}
