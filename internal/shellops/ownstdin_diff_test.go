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
	"<<<'gh pr merge 1' 3<<<x", "<<<'gh pr merge 1' {fd}<<<x", "<<<'gh pr merge 1' 3< x", "<<<'gh pr merge 1' {fd}< x",
	"3<<<'gh pr merge 1'", "<<<'gh pr merge 1' 3<<<'echo hi' 4<<<y",
	"00<<<'gh pr merge 1'", "<<<'echo hi' 00<<<'gh pr merge 1'", "000<<<'gh pr merge 1' 3<<<x",
}

// ownStdinWrap quotes line for a shell's -c: bash -c and sh -c read it
// under bash's grammar alone, where only the last input counts.
func ownStdinWrap(shell, line string) string {
	return shell + ` -c "` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, `$`, `\$`, "`", "\\`").Replace(line) + `"`
}

// ownStdinRedir is one input redirect of a generated line, with the body
// of a here-document.
type ownStdinRedir struct{ tok, body string }

// ownStdinParse splits generated redirects r into their redirects: the
// words of the first line, split at spaces outside quotes, and each
// here-document's body from the lines after it, in order.
func ownStdinParse(r string) []ownStdinRedir {
	first, rest, _ := strings.Cut(r, "\n")
	var toks []ownStdinRedir
	var cur strings.Builder
	quote := byte(0)
	for i := 0; i <= len(first); i++ {
		if i == len(first) || first[i] == ' ' && quote == 0 {
			if cur.Len() > 0 {
				toks = append(toks, ownStdinRedir{tok: cur.String()})
				cur.Reset()
			}
			continue
		}
		switch ch := first[i]; {
		case quote == 0 && (ch == '\'' || ch == '"'):
			quote = ch
		case ch == quote:
			quote = 0
		}
		cur.WriteByte(first[i])
	}
	// An operator written apart from its word (< x, 3< x) takes the next.
	for i := 0; i+1 < len(toks); i++ {
		if strings.HasSuffix(toks[i].tok, "<") || strings.HasSuffix(toks[i].tok, ">") {
			toks[i].tok += " " + toks[i+1].tok
			toks = append(toks[:i+1], toks[i+2:]...)
		}
	}
	body := strings.Split(rest, "\n")
	for i, t := range toks {
		k := strings.Index(t.tok, "<<")
		if k < 0 || strings.Contains(t.tok, "<<<") {
			continue
		}
		delim := strings.TrimPrefix(t.tok[k+2:], "-")
		for n, line := range body {
			if strings.TrimLeft(line, "\t") == delim {
				toks[i].body = strings.Join(body[:n+1], "\n")
				body = body[n+1:]
				break
			}
		}
	}
	return toks
}

// ownStdinRender writes redirects back as a line's text.
func ownStdinRender(rs []ownStdinRedir) string {
	var toks, bodies []string
	for _, r := range rs {
		toks = append(toks, r.tok)
		if r.body != "" {
			bodies = append(bodies, r.body)
		}
	}
	return strings.Join(append([]string{strings.Join(toks, " ")}, bodies...), "\n")
}

// ownStdinOtherFd reports a redirect on a descriptor other than standard
// input (3<<<x, 4<<B, {fd}< x); ownStdinNoop one that leaves standard
// input as it is (<&0).
func ownStdinOtherFd(tok string) bool {
	return tok[0] == '{' || tok[0] >= '1' && tok[0] <= '9'
}

func ownStdinNoop(tok string) bool { return tok == "<&0" || tok == "0<&0" }

// ownStdinAsRead is redirects r as the shell reads them: without those on
// another descriptor, which the command doesn't read, and under bash's
// grammar only the last on standard input, which replaces the others and
// the pipe (replaces reports one).
func ownStdinAsRead(r string, bash bool) (read string, replaces bool) {
	var kept []ownStdinRedir
	last := -1
	for _, x := range ownStdinParse(r) {
		switch {
		case ownStdinOtherFd(x.tok):
		case bash && ownStdinNoop(x.tok):
		case bash:
			last = len(kept)
			kept = append(kept, x)
		default:
			kept = append(kept, x)
		}
	}
	if bash && last >= 0 {
		kept = kept[last:]
	}
	return ownStdinRender(kept), bash && last >= 0
}

// ownStdinLines generates the lines the differential reads, which of them
// are harmless, and for each line the same line as the shell reads it, when
// that differs (twins): its redirects on other descriptors dropped, and
// under bash -c or sh -c only its last input on standard input kept, with
// no pipe when there is one. A command never reads what the twin drops, so
// the line must lose nothing its twin reads.
func ownStdinLines() (lines []string, harmless map[string]bool, twins map[string]string) {
	harmless, twins = map[string]bool{}, map[string]string{}
	heredocs := []string{"<<A\necho hi\nA", "<<A\ngh pr merge 1\nA", "<<A <<B\necho hi\nA\ngh pr merge 1\nB", "<<-A\n\tgh pr merge 1\n\tA",
		"<<A 3<<<x\ngh pr merge 1\nA", "<<A 4<<B\ngh pr merge 1\nA\necho hi\nB"}
	type gen struct{ f, cmd, r, tail string }
	var made []gen
	build := func(g gen, f, r string) string {
		if g.tail != "" {
			return strings.TrimSpace(f+g.cmd+" "+r) + g.tail
		}
		return strings.TrimSpace(f + g.cmd + " " + r)
	}
	add := func(g gen, quiet bool) {
		line := build(g, g.f, g.r)
		lines = append(lines, line)
		made = append(made, g)
		if quiet {
			harmless[line] = true
		}
		if r, _ := ownStdinAsRead(g.r, false); r != ownStdinRender(ownStdinParse(g.r)) {
			twins[line] = build(g, g.f, r)
		}
	}
	for fi, f := range ownStdinFeeds {
		for ri, r := range append(append([]string{}, ownStdinRedirects...), heredocs...) {
			quiet := fi < 2 && (ri < 5 || r == heredocs[0])
			for _, cmd := range ownStdinRunners {
				add(gen{f: f, cmd: cmd, r: r}, quiet)
			}
			for _, cmd := range ownStdinReaders {
				add(gen{f: f, cmd: cmd, r: r}, true)
			}
			// cat passes what it reads on to the pipe after it.
			if !strings.Contains(r, "\n") {
				add(gen{f: f, cmd: "cat", r: r, tail: " | sh"}, quiet)
			}
		}
	}
	plain := len(lines)
	for _, shell := range []string{"bash", "sh"} {
		for i, line := range lines[:plain] {
			g := made[i]
			w := ownStdinWrap(shell, line)
			lines = append(lines, w)
			if harmless[line] {
				harmless[w] = true
			}
			r, replaces := ownStdinAsRead(g.r, true)
			f := g.f
			if replaces {
				f = ""
			}
			if twin := ownStdinWrap(shell, build(g, f, r)); twin != w {
				twins[w] = twin
			}
		}
	}
	return lines, harmless, twins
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
	generated, harmless, twins := ownStdinLines()
	lines := append(append([]string{}, corpus...), generated...)
	var readings, changed, covered, replaced int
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
			// The reference is the earlier reading, or for a line with a
			// twin the twin's reading now: the command never reads what
			// the twin drops, so the earlier reading of it isn't one to
			// keep. (A filter after find passes find's paths on before its
			// own input is looked at, so a line can read more than its
			// twin.)
			ref, refName := was, "earlier reading"
			if twin, ok := twins[line]; ok {
				twinOps, twinWrites := ownStdinKeys(Classify(twin, o))
				ref, refName = append(append([]string{}, twinOps...), twinWrites...), fmt.Sprintf("%q now", twin)
				if strings.Join(was, "\n") != strings.Join(now, "\n") {
					replaced++
				}
			}
			have := map[string]int{}
			for _, k := range now {
				have[k]++
			}
			swapped := false
			for _, k := range ref {
				if have[k] == 0 {
					if ownStdinCovered(k, after) {
						swapped = true
						continue
					}
					t.Errorf("shell %q: %q: lost %s that the %s holds (was %v, ref %v, now %v)", shell, line, k, refName, was, ref, now)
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
	t.Logf("%d corpus rows, %d generated lines (%d harmless, %d with a twin read as the shell reads the line) under 3 shell hints: %d readings, %d changed, %d of them now unresolved where a known operation was, %d checked against their twin; time before %v, after %v", len(corpus), len(generated), len(harmless), len(twins), readings, changed, covered, replaced, tb, ta)
}

// BenchmarkOwnStdin is the classification cost of the generated lines with
// stmtStdin and without.
func BenchmarkOwnStdin(b *testing.B) {
	defer func() { readOwnStdin = true }()
	lines, _, _ := ownStdinLines()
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
