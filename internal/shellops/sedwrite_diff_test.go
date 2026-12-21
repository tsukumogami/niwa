package shellops

import (
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"
)

// sedWriteScripts are sed scripts as the shell passes them (each quoted
// once on the line); the first ten write no file and read none from a
// script file.
var sedWriteScripts = []string{
	"p", "s/a/b/", "s/a/b/gp", "y/w/x/", "a w .claude/settings.json", "# w x",
	"r .claude/settings.json", "R .claude/settings.json", `s/w .claude\/settings.json/x/`, "/w/d",
	"w .claude/settings.json", "W .claude/settings.json", "s/a/b/w .claude/settings.json", "s/a/b/gw out.txt",
	"w out.txt", "p;w .niwa/authority.json", "1,3!w .claude/settings.json", "/x/w .claude/settings.json",
	"w /dev/stdout", "s/a/b/e", "e date", "w .claude/settings.json\ns/a", "1{w .claude/settings.json\n}",
	"/a/{\nw .claude/settings.json\n}", "1{\n$!{\n{\nw .claude/settings.json\n}\n}\n}", "/a/{\ns/a/b/w .claude/settings.json\n}",
	"/a/{\n/b/{\ne date\n}\n}", ":a;w .claude/settings.json", ": a;N;$!ba;w .claude/settings.json",
}

func sedWriteLines() (lines []string, harmless map[string]bool) {
	harmless = map[string]bool{}
	forms := []string{"sed %s x", "sed -n %s x", "sed -e %s x", "sed -n -e p -e %s x", "sed --expression=%s x", "sed -i %s x", "echo hi | sed %s", "gsed -n %s x", "sed -n -- %s x"}
	for si, s := range sedWriteScripts {
		q := "'" + s + "'"
		for _, f := range forms {
			line := fmt.Sprintf(f, q)
			lines = append(lines, line)
			if si < 10 {
				harmless[line] = true
			}
		}
	}
	// Script files and glob script words.
	lines = append(lines,
		"sed -f s.sed x", "sed -nf s.sed x", "sed --file=s.sed x", "sed -i -f s.sed x", "echo p | sed -f - x",
		`sed -n w\ .claude/settings.js* x`, `sed -n s/a/b/w\ .claude/*.json x`, `sed -n s/a*/b/w\ .claude/settings.json x`,
		`sed -n w\ out* x`, `sed s/^/\ / x`, `sed -n /^x/p x`,
	)
	for _, l := range []string{`sed s/^/\ / x`, `sed -n /^x/p x`} {
		harmless[l] = true
	}
	return lines, harmless
}

// sedWriteKeys renders what a result could do: its operations (without
// Via) and its write targets.
func sedWriteKeys(r Result) []string {
	var keys []string
	for _, op := range r.Operations {
		could := make([]string, len(op.CouldBe))
		for i, k := range op.CouldBe {
			could[i] = string(k)
		}
		keys = append(keys, fmt.Sprintf("op %s|%s|%s|%s", op.Kind, op.Reason, strings.Join(could, ","), op.Script))
	}
	for _, w := range r.Writes {
		keys = append(keys, "write "+w.Path)
	}
	for _, w := range r.RedirectGlobs {
		keys = append(keys, "glob "+w.Path)
	}
	sort.Strings(keys)
	return keys
}

// TestSedWriteDifferential reads the dot-niwa corpus and the generated sed
// lines under each host shell hint, once as before sed's w files and script
// files were read (readSedWrites off) and once as now. No operation or
// write target the earlier reading records may be lost, so no verdict gets
// looser, and a line whose script writes no file and comes from no file
// must read exactly as before. It reports the classification time both
// ways.
func TestSedWriteDifferential(t *testing.T) {
	defer func() { readSedWrites = true }()
	var corpus []string
	for _, row := range loadCorpus(t) {
		if row.Mode == "" {
			corpus = append(corpus, row.Cmd)
		}
	}
	generated, harmless := sedWriteLines()
	lines := append(append([]string{}, corpus...), generated...)
	var readings, changed int
	var tb, ta time.Duration
	for _, shell := range []string{"", "/bin/bash", "/bin/zsh"} {
		o := testOpts()
		o.Shell = shell
		for _, line := range lines {
			readSedWrites = false
			start := time.Now()
			before := Classify(line, o)
			tb += time.Since(start)
			readSedWrites = true
			start = time.Now()
			after := Classify(line, o)
			ta += time.Since(start)
			readings++
			was, now := sedWriteKeys(before), sedWriteKeys(after)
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
				if harmless[line] {
					t.Errorf("shell %q: harmless %q changed: was %v, now %v", shell, line, was, now)
				}
			}
		}
	}
	if changed == 0 {
		t.Errorf("no line changed; the generated lines or the reading are wrong")
	}
	t.Logf("%d corpus rows, %d generated lines (%d harmless) under 3 shell hints: %d readings, %d changed; time before %v, after %v", len(corpus), len(generated), len(harmless), readings, changed, tb, ta)
}

// BenchmarkSedWrite is the classification cost of the generated lines with
// sed's w files read and without.
func BenchmarkSedWrite(b *testing.B) {
	defer func() { readSedWrites = true }()
	lines, _ := sedWriteLines()
	o := testOpts()
	for _, on := range []bool{false, true} {
		b.Run(fmt.Sprintf("on=%v", on), func(b *testing.B) {
			readSedWrites = on
			for i := 0; i < b.N; i++ {
				for _, line := range lines {
					Classify(line, o)
				}
			}
		})
	}
}
