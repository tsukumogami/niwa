package gate

import (
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/shellops"
)

// patternWatchdog is the hook's own deadline: a verdict must come well
// before it.
const patternWatchdog = 1500 * time.Millisecond

// processorTime runs work and returns the processor time this process used
// meanwhile, user and system, the garbage collector's included. Waiting for a
// busy processor isn't in it: beside other packages' tests on a macOS runner,
// lines of TestPatternWordsSecondReadBounded took up to 2.4 s by the clock and
// under 0.6 s of processor time.
//
// It counts the whole process, not the calling test. So a test that uses it
// must not call t.Parallel, and no test in this package may end with work
// still running: either would be counted here and turn a test red that has
// nothing wrong. A test that starts a goroutine waits for it or tells it to
// stop before it returns. The collection first finishes what earlier tests
// left to the garbage collector. Processes a test starts aren't counted.
//
// A time that can't be read fails the test. As 0 it would pass every limit.
func processorTime(t *testing.T, work func()) time.Duration {
	t.Helper()
	used := func() time.Duration {
		var ru syscall.Rusage
		if err := syscall.Getrusage(syscall.RUSAGE_SELF, &ru); err != nil {
			t.Fatalf("the processor time can't be read: getrusage: %v", err)
		}
		return time.Duration(ru.Utime.Nano() + ru.Stime.Nano())
	}
	runtime.GC()
	start := used()
	work()
	took := used() - start
	if took <= 0 {
		t.Fatalf("the processor time can't be read: getrusage says the work took %v", took)
	}
	return took
}

// fiveTries measures until a time is within the limit, five times at most. It
// returns every time taken and whether the last one was within the limit. A
// slow stretch of the runner has to cover all five to turn a test red. Code
// that is past the limit every time still does; code near the limit, or slow
// only now and then, passes with its first try within it.
func fiveTries(limit time.Duration, measure func() time.Duration) (tries []time.Duration, within bool) {
	for len(tries) < 5 && !within {
		took := measure()
		tries = append(tries, took)
		within = took <= limit
	}
	return tries, within
}

// repeatTo joins stmt(0), stmt(1) and so on up to size bytes at most.
func repeatTo(size int, stmt func(int) string) string {
	var b strings.Builder
	for i := 0; ; i++ {
		s := stmt(i)
		if b.Len()+len(s) > size {
			return b.String()
		}
		b.WriteString(s)
	}
}

// distinctPush is a push to a branch of its own, so each is an operation of
// its own, and samePush the same push every time, so all are one operation.
// Both have a word that is a pattern to zsh's EXTENDED_GLOB only.
func distinctPush(i int) string {
	return fmt.Sprintf("git push --forc^x origin HEAD:refs/heads/dev%d; ", i)
}

func samePush(int) string { return distinctPush(0) }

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
// Every line reads as the operation, or as past a limit, within the watchdog.
//
// That limit is on processor time (processorTime), and holds under the race
// detector too, which every hosted unit job uses. The most any line took on
// macOS with the detector was 707 ms, with twice as many busy threads beside
// it as processors, and 141 ms without. The watchdog itself runs by the clock:
// a reading that only waits, for a lock or in a sleep, uses no processor time
// and isn't noticed here (TestPatternWordsCountBounded goes by the clock). The
// reading opens a directory or two and starts nothing.
//
// A runner can also be slower in itself for a while. So a line fails on time
// only when five tries in a row are past the limit, and what the second read
// costs is counted in allocations, which don't depend on the runner.
func TestPatternWordsSecondReadBounded(t *testing.T) {
	_, inst := protectFixture(t)
	writeFile(t, filepath.Join(inst, "--force"), "\n")
	var under strings.Builder
	for i := 0; i < shellops.MaxOperations/2; i++ {
		under.WriteString(distinctPush(i))
	}
	// Functions that each call the next and fan out, walked near the step
	// budget, with the pattern word at the top level.
	var functions strings.Builder
	for i := 0; i < 80; i++ {
		fmt.Fprintf(&functions, "f%d() { echo step %d; f%d; f%d; cat notes.txt | grep -c x; }\n", i, i, i+1, i+2)
	}
	// Before the call: a function may change directory, so after it the
	// directory isn't known (TestZshExtendedGlobOperandDirUnknown).
	functions.WriteString("git push --forc^x origin HEAD:refs/heads/dev; f0\n")

	o := Floor().ShellopsOptions()
	o.Cwd, o.Shell = inst, "/bin/zsh"
	for _, c := range []struct {
		name string
		line string
		// allocs is the most the whole reading may allocate, as a multiple
		// of one Classify: about 2.04 when both reads run in full. 0 is a
		// line the first read already stops on, which gets no second.
		allocs float64
		// limit is whether the reading ends at a limit, in either read.
		limit bool
	}{
		{"near MaxInput", repeatTo(shellops.MaxInput, distinctPush), 0, true},
		// The first read runs in full and the second stops at MaxOperations,
		// which makes 1.35.
		{"second read past MaxOperations", repeatTo(96<<10, distinctPush), 1.6, true},
		// The slowest line here: much longer ones stop in the first read.
		{"96 KiB read in full twice", repeatTo(96<<10, samePush), 2.5, false},
		// Under MaxOperations, so neither read trips and both run in full.
		{"under MaxOperations", under.String(), 2.5, false},
		// A loop whose body the walk reads many times, near the step budget.
		{"nested loops", strings.Repeat("for a in 1 2 3 4 5 6 7 8; do ", 5) + "git push --forc^x origin HEAD:refs/heads/dev" + strings.Repeat("; done", 5), 2.5, false},
		{"dense functions", functions.String(), 2.5, false},
	} {
		var r shellops.Result
		tries, within := fiveTries(patternWatchdog, func() time.Duration {
			return processorTime(t, func() { r = patternLine(inst, c.line) })
		})
		if !within {
			t.Errorf("%s (%d bytes) took %v of processor time, every try past %v", c.name, len(c.line), tries, patternWatchdog)
		}
		if got := patternHasReason(r, shellops.ReasonLimit); got != c.limit {
			t.Errorf("%s (%d bytes): limit %v, want %v", c.name, len(c.line), got, c.limit)
		}
		if !c.limit && !patternHasKind(r, shellops.ForcePush) {
			t.Errorf("%s (%d bytes): no force-push", c.name, len(c.line))
		}

		// How often the line is read: a line that quietly lost its second
		// read would test nothing of it.
		first := shellops.Classify(c.line, o)
		stopped := patternHasReason(first, shellops.ReasonLimit)
		once := testing.AllocsPerRun(1, func() { shellops.Classify(c.line, o) })
		all := testing.AllocsPerRun(1, func() { patternLine(inst, c.line) })
		ratio := all / once
		switch {
		case c.allocs == 0:
			if len(first.PatternWords) > 0 || !stopped {
				t.Errorf("%s (%d bytes): the first read stopped at a limit %v and gave %d pattern words, want true and 0", c.name, len(c.line), stopped, len(first.PatternWords))
			}
		case stopped:
			t.Errorf("%s (%d bytes): the first read stopped at a limit", c.name, len(c.line))
		case ratio < 1.2:
			t.Errorf("%s (%d bytes): %.2f times the allocations of one read, so there was no second", c.name, len(c.line), ratio)
		case ratio > c.allocs:
			t.Errorf("%s (%d bytes): %.2f times the allocations of one read, want at most %.1f", c.name, len(c.line), ratio, c.allocs)
		}
		// The counts hold still from run to run. Higher ones than a passing
		// run prints with -v mean the reading does more, whatever the runner.
		// The same ones don't clear it: a scan of the text allocates nothing.
		t.Logf("%s (%d bytes): %v, %.0f allocations, %.0f for one read: %.2f times", c.name, len(c.line), tries, all, once, ratio)
	}
}

// TestClassifyTimeGrowsWithLength: eight times the length takes about eight
// times the processor time (processorTime). On macOS it took 8.3 times under
// the race detector and 7.0 without, both measured by the clock, where
// quadratic work would take 64. The bound is twice the length's own growth,
// because one length's tries differed by up to 2.3 times by that clock. Each
// length counts with its fastest try, and the tries alternate, so a slow
// stretch of the runner reaches both.
func TestClassifyTimeGrowsWithLength(t *testing.T) {
	o := Floor().ShellopsOptions()
	o.Cwd, o.Shell = t.TempDir(), "/bin/zsh"
	const times = 8
	lines := []string{repeatTo(16<<10, distinctPush), repeatTo(times*16<<10, distinctPush)}
	tries := make([][]time.Duration, len(lines))
	for range 5 {
		for i, line := range lines {
			var r shellops.Result
			tries[i] = append(tries[i], processorTime(t, func() { r = shellops.Classify(line, o) }))
			if patternHasReason(r, shellops.ReasonLimit) {
				t.Fatalf("%d bytes: stopped at a limit, so its time says nothing about its length", len(line))
			}
		}
	}
	ratio := float64(slices.Min(tries[1])) / float64(slices.Min(tries[0]))
	if ratio > 2*times {
		t.Errorf("%d times the length took %.1f times as long, want at most %d: %v, then %v", times, ratio, 2*times, tries[0], tries[1])
	}
	t.Logf("%d times the length took %.1f times as long: %v, then %v", times, ratio, tries[0], tries[1])
}

// TestPatternWordsCountBounded: up to maxPatternWords distinct pattern
// words are expanded, each in a directory of thousands of entries, within
// the watchdog; one more makes the line unresolved with ReasonLimit, as a
// glob write past its bounds is a write.
//
// This is the one time check in this file that goes by the clock, as the
// watchdog does. The others measure processor time, which a reading that only
// waits, for the disk, for a lock or in a sleep, doesn't use, so without this
// one nothing here would notice such a wait. It notices one only when it takes
// a reading past the watchdog's 1.5 s, in all five tries: a shorter wait added
// to every reading passes, and so does one only the first try has. It is this
// test because it times whole readings, directories included, and has the most
// room: on macOS under the race detector the slowest of five runs took 49 ms.
// A busy runner alone would have to make five tries in a row take about 30
// times as long.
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
		var r shellops.Result
		tries, within := fiveTries(patternWatchdog, func() time.Duration {
			start := time.Now()
			r = patternLine(inst, words(c.n))
			return time.Since(start)
		})
		if got := patternHasReason(r, shellops.ReasonLimit); got != c.limit {
			t.Errorf("%d pattern words over %d entries: limit %v, want %v", c.n, entries, got, c.limit)
		}
		// A loose sanity bound only; the budget is what bounds the work.
		if !within {
			t.Errorf("%d pattern words over %d entries took %v by the clock, every try past the watchdog's %v", c.n, entries, tries, patternWatchdog)
		}
		t.Logf("%d pattern words over %d entries: %v by the clock", c.n, entries, tries)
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
//
// What it times is matching, so it goes by processor time (processorTime). By
// the clock, one try on a hosted macOS runner took 566 ms and failed (#1808),
// where the slowest of five earlier runs took 36 ms.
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
		var r shellops.Result
		tries, within := fiveTries(patternWatchdog/4, func() time.Duration {
			return processorTime(t, func() { r = patternLine(inst, "cd long && ls "+strings.Join(ws, " ")) })
		})
		if !patternHasReason(r, shellops.ReasonLimit) {
			t.Errorf("64 words with a %d-byte piece after a star over 300 names of 253 bytes: not unresolved limit", piece)
		}
		// A loose sanity bound only, which holds under -race too.
		if !within {
			t.Errorf("64 words with a %d-byte piece over 300 long names took %v of processor time, every try past %v", piece, tries, patternWatchdog/4)
		}
		t.Logf("64 words with a %d-byte piece over 300 long names: %v", piece, tries)
	}
	// Just under the budget, with as much matching as it lets through: one
	// word with a 250-byte piece over 70 such names.
	few := filepath.Join(inst, "few")
	for i := 0; i < 70; i++ {
		writeFile(t, filepath.Join(few, strings.Repeat("b", 250)+fmt.Sprintf("%03d", i)), "")
	}
	pat := "*" + strings.Repeat("b", 250) + "c"
	var over bool
	var cost int
	tries, within := fiveTries(patternWatchdog/4, func() time.Duration {
		return processorTime(t, func() {
			_, over, cost = resolvePatternWords([]shellops.PatternWord{{Word: "a#" + pat[1:], Pattern: pat, Dir: few}})
		})
	})
	if want := globOpenCost + 1 + 70*(1+len(pat)*253/globMatchUnit); over || cost != want {
		t.Errorf("one word with a 250-byte piece over 70 long names: over %v, cost %d, want not over, cost %d", over, cost, want)
	}
	if !within {
		t.Errorf("one word with a 250-byte piece over 70 long names took %v of processor time, every try past %v", tries, patternWatchdog/4)
	}
	t.Logf("one word with a 250-byte piece over 70 long names: cost %d, %v", cost, tries)
}

// TestPatternWordsWorkCounted: the work of a line's pattern words is counted
// (globReader.cost), not timed. Each scan of a directory costs its entries
// and one, and each name checked costs one, against maxPatternCost for the
// whole line; a scan can pass it by one directory at most, which
// MaxGlobEntries bounds. A directory several words read is read once, so
// its entries count once against MaxGlobEntries. The time checked beside the
// count is processor time (processorTime).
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
		var over bool
		var cost int
		tries, within := fiveTries(patternWatchdog/4, func() time.Duration {
			return processorTime(t, func() { _, over, cost = resolvePatternWords(c.ws) })
		})
		if cost > ceiling {
			t.Errorf("%s: cost %d, past %d", c.name, cost, ceiling)
		}
		if cost > maxPatternCost && !over {
			t.Errorf("%s: cost %d past maxPatternCost and not over", c.name, cost)
		}
		// A loose sanity bound only.
		if !within {
			t.Errorf("%s took %v of processor time, every try past %v", c.name, tries, patternWatchdog/4)
		}
		t.Logf("%s: over %v, cost %d, %v", c.name, over, cost, tries)
	}
}
