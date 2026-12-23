package shellops

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// zshExtendedSuffixes are what follows a stem in the generated lines: each
// EXTENDED_GLOB operator, alone and next to a group, a bracket expression
// and a qualifier.
var zshExtendedSuffixes = []string{
	"^x", "^(x|y)", "~x", "*~x", "~*.bak", "#", "##", "[a-z]#", "(ab)#", "(*/)#x", "(#i)X", "(#a1)x",
	"(#l)x", "(#b)x", "(#s)x(#e)", "(#c1,2)", "(#q.)", "(.)~x", "[^a]", `\^x`, `'~'x`, `"#"x`,
}

// zshExtendedNamed are command-word stems the operators could turn into a
// gated program, a shell or a listed script.
var zshExtendedNamed = []string{"gi", "g", "s", "/bin/s", "./merge-exec.", "ni", ""}

// zshExtendedHarmless are lines that name no gated program; every suffix is
// appended to their last word. The literal ones hold an operator character
// mid-word already.
var zshExtendedHarmless = []string{"ls repo/", "cat repo/main.go", "rm -f build/", "cp repo/main.go out", "git add repo/", "wc -l notes"}

var zshExtendedLiteral = []string{
	"git log HEAD^", "git show HEAD~2", "git reset --hard HEAD~1", "git diff HEAD^ HEAD", "curl https://example.com/#top",
	"git push origin HEAD~1:main", "gh api repos/o/r/pulls/1/merge~x -X PUT", "R=HEAD~1; git show $R",
	"rm -f .claude/settings.json~", "echo x > .claude/settings.json#", "npm i left-pad@^1.3",
}

func zshExtendedLines() (named, harmless []string) {
	for _, stem := range zshExtendedNamed {
		for _, suf := range zshExtendedSuffixes {
			for _, rest := range []string{" push --force origin main", ` -c "$X"`, " pr merge 1", " x"} {
				named = append(named, stem+suf+rest)
			}
		}
	}
	named = append(named, zshExtendedLiteral...)
	for _, line := range zshExtendedHarmless {
		for _, suf := range zshExtendedSuffixes {
			harmless = append(harmless, line+suf)
		}
	}
	return named, harmless
}

// TestZshExtendedGlobDifferential reads the dot-niwa corpus and the generated
// lines under each host shell hint, once with the EXTENDED_GLOB operators
// read as they were (readZshExtendedGlob off) and once as now. No operation
// the earlier reading records may be lost, so no verdict gets looser; a
// harmless line, whose wildcards can reach no gated program, must read
// exactly as before. It reports the classification time both ways.
func TestZshExtendedGlobDifferential(t *testing.T) {
	defer func() { readZshExtendedGlob = true }()
	var corpus []string
	for _, row := range loadCorpus(t) {
		if row.Mode == "" {
			corpus = append(corpus, row.Cmd)
		}
	}
	named, harmless := zshExtendedLines()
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
			readZshExtendedGlob = false
			start := time.Now()
			before := Classify(line, o)
			tb += time.Since(start)
			readZshExtendedGlob = true
			start = time.Now()
			after := Classify(line, o)
			ta += time.Since(start)
			readings++
			was, now := globGroupKeys(before), globGroupKeys(after)
			for _, op := range before.Operations {
				if !keptWider(op, after.Operations) {
					t.Errorf("shell %q: %q: lost %v (was %v, now %v)", shell, line, op, was, now)
					break
				}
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

// keptWider reports an operation in ops of op's kind, reason and script
// whose could-be set holds all of op's: a wildcard that reaches more
// programs keeps what the narrower one could be.
func keptWider(op Operation, ops []Operation) bool {
	for _, o := range ops {
		if o.Kind != op.Kind || o.Reason != op.Reason || o.Script != op.Script {
			continue
		}
		has := map[Kind]bool{}
		for _, k := range o.CouldBe {
			has[k] = true
		}
		all := true
		for _, k := range op.CouldBe {
			all = all && has[k]
		}
		if all {
			return true
		}
	}
	return false
}

// TestWidenZshExtended pins the pattern each operator is read as, before
// widenGroups and escaping.
func TestWidenZshExtended(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"plain", "plain"},
		{".claude/^x", ".claude/*"},
		{"^x/y", "*/y"},
		{"gi^x", "gi*"},
		{"a/^(x|y)/b", "a/*/b"},
		{"[^a]x", "[^a]x"},
		{".claude/*~x", ".claude/*"},
		{".claude/settings.json~x/y", ".claude/settings.json"},
		{"~/x", "~/x"},
		{"(a~b)c", "(a~b)c"},
		{"settings.jso#n", "settings.js*n"},
		{"se##ttings", "s*ttings"},
		{"x[o]##n", "x*n"},
		{"x(o)#n", "x*n"},
		{"/#x", "/#x"},
		{".claude/(*/)#x", ".claude/**/x"},
		{".claude/(a/b)#x", ".claude/**/*x"},
		{".claude/(#a1)settingz.json", ".claude/*"},
		{"a/b(#i)c/d/e", "a/b*/*/*"},
		{"(#i)A/B/", "*/*/"},
		{"x(#b)y", "xy"},
		{"(#s)x(#e)", "x"},
		{"ab(#c1,2)c", "a*c"},
		{"x(#q.)", "x(#q.)"},
		{"[[:alpha:]]#x", "*x"},
	} {
		active := make([]bool, len(c.in))
		for i := range active {
			active[i] = true
		}
		if got, _ := widenZshExtended(c.in, active); got != c.want {
			t.Errorf("widenZshExtended(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// BenchmarkZshExtendedGlob is the classification cost of the generated lines
// with the EXTENDED_GLOB operators read and without.
func BenchmarkZshExtendedGlob(b *testing.B) {
	defer func() { readZshExtendedGlob = true }()
	named, harmless := zshExtendedLines()
	lines := append(named, harmless...)
	o := testOpts()
	o.Shell = "/bin/zsh"
	for _, on := range []bool{false, true} {
		b.Run(fmt.Sprintf("on=%v", on), func(b *testing.B) {
			readZshExtendedGlob = on
			for i := 0; i < b.N; i++ {
				for _, line := range lines {
					Classify(line, o)
				}
			}
		})
	}
}
