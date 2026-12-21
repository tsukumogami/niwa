package shellops

import (
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"
)

// ownStdinFeeds are what a pipe feeds the command, if anything; the first
// two feed no gated command and nothing the walker can't read.
var ownStdinFeeds = []string{"", "echo safe | ", "echo gh pr merge 1 | ", `echo "$Y" | `, "cmd | ", "find . | "}

// ownStdinRunners run or pass on what they read; ownStdinReaders don't.
var ownStdinRunners = []string{"sh", "bash -s", "tee >(sh)", "tee /dev/null >(sh)", "tee >(sh) > /dev/null", "cat > >(sh)", "python3", "xargs rm"}
var ownStdinReaders = []string{"grep x", "tee out.txt", "wc -l", "sort"}

// ownStdinRedirects are a command's own input redirects; the first five
// hold no gated command and nothing the walker can't read.
var ownStdinRedirects = []string{
	"", "<<<'echo hi'", "<&-", "<&0", "<<<'echo hi' <<<'echo ok'",
	"<<<'gh pr merge 1'", `<<<"$Y"`, "< x", "<&3", "<> x", "0< x", "3< x",
	"<<<'echo hi' <<<'gh pr merge 1'", "<<<'gh pr merge 1' <<<'echo hi'", "<<<'echo hi' < x", "< x <<<'echo hi'",
	"<<<'gh pr merge 1' <&0", "<&0 <<<'echo hi'",
}

func ownStdinLines() (lines []string, harmless map[string]bool) {
	harmless = map[string]bool{}
	heredocs := []string{"<<A\necho hi\nA", "<<A\ngh pr merge 1\nA", "<<A <<B\necho hi\nA\ngh pr merge 1\nB", "<<-A\n\tgh pr merge 1\n\tA"}
	for fi, f := range ownStdinFeeds {
		for ri, r := range append(append([]string{}, ownStdinRedirects...), heredocs...) {
			quiet := fi < 2 && (ri < 5 || r == heredocs[0])
			for _, cmd := range ownStdinRunners {
				line := strings.TrimSpace(f + cmd + " " + r)
				lines = append(lines, line)
				if quiet {
					harmless[line] = true
				}
			}
			for _, cmd := range ownStdinReaders {
				line := strings.TrimSpace(f + cmd + " " + r)
				lines = append(lines, line)
				harmless[line] = true
			}
			// cat passes what it reads on to the pipe after it.
			if !strings.Contains(r, "\n") {
				line := strings.TrimSpace(f+"cat "+r) + " | sh"
				lines = append(lines, line)
				if quiet {
					harmless[line] = true
				}
			}
		}
	}
	return lines, harmless
}

// ownStdinKeys renders what a result could do: its operations (without
// Via) and its write targets.
func ownStdinKeys(r Result) (ops, writes []string) {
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

// ownStdinCovered reports whether an operation the earlier reading recorded,
// rendered as k by ownStdinKeys, is covered in r by an unresolved operation
// that could be it: text the walker can't know now stands where a known
// command stood (zsh's joined inputs holding a file, say).
func ownStdinCovered(k string, r Result) bool {
	if !strings.HasPrefix(k, "op ") {
		return false
	}
	kind := strings.SplitN(strings.TrimPrefix(k, "op "), "|", 2)[0]
	for _, op := range r.Operations {
		if op.Kind != Unresolved {
			continue
		}
		for _, could := range op.CouldBe {
			if string(could) == kind {
				return true
			}
		}
	}
	return false
}

// TestOwnStdinDifferential reads the dot-niwa corpus and the generated lines
// under each host shell hint, once as before a statement's input was worked
// out by stmtStdin (readOwnStdin off) and once as now. No operation or write
// target the earlier reading records may be lost, so no verdict gets
// looser, and a line whose inputs hold no gated command and nothing the
// walker can't read, or whose command doesn't run what it reads, must read
// exactly as before. It reports the classification time both ways.
func TestOwnStdinDifferential(t *testing.T) {
	defer func() { readOwnStdin = true }()
	var corpus []string
	for _, row := range loadCorpus(t) {
		if row.Mode == "" {
			corpus = append(corpus, row.Cmd)
		}
	}
	generated, harmless := ownStdinLines()
	lines := append(append([]string{}, corpus...), generated...)
	var readings, changed, covered int
	var tb, ta time.Duration
	for _, shell := range []string{"", "/bin/bash", "/bin/zsh"} {
		o := testOpts()
		o.Shell = shell
		for _, line := range lines {
			readOwnStdin = false
			start := time.Now()
			before := Classify(line, o)
			tb += time.Since(start)
			readOwnStdin = true
			start = time.Now()
			after := Classify(line, o)
			ta += time.Since(start)
			readings++
			wasOps, wasWrites := ownStdinKeys(before)
			nowOps, nowWrites := ownStdinKeys(after)
			was := append(append([]string{}, wasOps...), wasWrites...)
			now := append(append([]string{}, nowOps...), nowWrites...)
			have := map[string]int{}
			for _, k := range now {
				have[k]++
			}
			swapped := false
			for _, k := range was {
				if have[k] == 0 {
					if ownStdinCovered(k, after) {
						swapped = true
						continue
					}
					t.Errorf("shell %q: %q: lost %s (was %v, now %v)", shell, line, k, was, now)
					break
				}
				have[k]--
			}
			if swapped {
				covered++
			}
			if strings.Join(was, "\n") != strings.Join(now, "\n") {
				changed++
				if harmless[line] {
					t.Errorf("shell %q: harmless %q changed: was %v, now %v", shell, line, was, now)
				}
			}
		}
	}
	if changed == 0 {
		t.Errorf("no line changed; the generated lines or the reading are wrong")
	}
	t.Logf("%d corpus rows, %d generated lines (%d harmless) under 3 shell hints: %d readings, %d changed, %d of them now unresolved where a known operation was; time before %v, after %v", len(corpus), len(generated), len(harmless), readings, changed, covered, tb, ta)
}

// BenchmarkOwnStdin is the classification cost of the generated lines with
// stmtStdin and without.
func BenchmarkOwnStdin(b *testing.B) {
	defer func() { readOwnStdin = true }()
	lines, _ := ownStdinLines()
	o := testOpts()
	for _, on := range []bool{false, true} {
		b.Run(fmt.Sprintf("on=%v", on), func(b *testing.B) {
			readOwnStdin = on
			for i := 0; i < b.N; i++ {
				for _, line := range lines {
					Classify(line, o)
				}
			}
		})
	}
}
