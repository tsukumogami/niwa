package shellops

import (
	"slices"
	"strings"
	"testing"
)

// TestWrapperFormsRunTheirCommand covers wrapper and runner forms whose
// command was missed: a package runner's options before its verb, a
// wrapper's operand after --, BSD script with an option in its last words,
// and time's own options. Each runs the gated command after it.
func TestWrapperFormsRunTheirCommand(t *testing.T) {
	for _, tc := range []struct{ cmd, want string }{
		{"pnpm -C x exec gh pr merge 1", "pr-merge"},
		{"pnpm --dir x dlx gh pr merge 1", "pr-merge"},
		{"npm --prefix x exec -- gh pr merge 1", "pr-merge"},
		{"yarn --cwd x exec gh pr merge 1", "pr-merge"},
		// The word after -- is read as the command too, as before: the
		// program named 1 or f stays unresolved.
		{"timeout -- 1 gh pr merge 1", "pr-merge ?pr-merge"},
		{"flock -- f gh pr merge 1", "pr-merge ?pr-merge"},
		{"script -q f gh pr merge -s 1", "pr-merge"},
		// util-linux script: -t takes only an attached value and -T the
		// next word, so f is the file and the words after -- run.
		{"script -t f -- gh pr merge 1", "pr-merge"},
		{"script -t f -- git push --force origin main", "force-push protected-push"},
		{"script -T f -- gh pr merge 1", "pr-merge"},
		{"script -- gh pr merge 1", "pr-merge"},
		{"script -q -- gh pr merge 1", "pr-merge"},
		{"script -q f -- git checkout -- x", ""},
		// A -- right after an option that takes a value is that value, as
		// util-linux's own separator search reads it: the next -- is the
		// separator.
		{"script -I -- f -- gh pr merge 1", "pr-merge ?pr-merge"},
		{"script -T -- -- gh pr merge 1", "pr-merge ?pr-merge"},
		{"script --log-io -- f -- gh pr merge 1", "pr-merge ?pr-merge"},
		{"script -qI -- f -- gh pr merge 1", "pr-merge ?pr-merge"},
		{"script -c -- f -- gh pr merge 1", "pr-merge ?pr-merge"},
		{"script -I -- f -- make", ""},
		// Released util-linux (2.42) runs getopt instead: the option takes
		// the -- and the words after it still reach the shell.
		{"script -I -- gh pr merge 1", "pr-merge"},
		{"script -O -- gh pr merge 1", "pr-merge"},
		{"script -B -- gh pr merge 1", "pr-merge"},
		{"script -T -- gh pr merge 1", "pr-merge"},
		{"script -qT -- gh pr merge 1", "pr-merge"},
		{"script --log-in -- gh pr merge 1", "pr-merge"},
		// -t's value is optional and only ever attached: -tI is -t with
		// the value I, so the -- after it is the separator.
		{"script -tI -- gh pr merge 1", "pr-merge"},
		{"script -qtT -- gh pr merge 1", "pr-merge"},
		// Bash's keyword runs a program named -v: that reading stays
		// unresolved alongside the time program's.
		{"time -v gh pr merge 1", "pr-merge ?pr-merge"},
		{"time -o x gh pr merge 1", "pr-merge ?pr-merge"},
		{"pnpm -C x install", ""},
		{"timeout -- 1 make", ""},
	} {
		if got := summary(Classify(tc.cmd, testOpts())); got != tc.want {
			t.Errorf("Classify(%q) = %q, want %q", tc.cmd, got, tc.want)
		}
	}
}

// TestScriptSeparatorFromRunTimeWord covers a word only known at run time
// before util-linux script's separator: it may split into a -- and a command
// of its own, so the line could run anything.
func TestScriptSeparatorFromRunTimeWord(t *testing.T) {
	for _, cmd := range []string{
		"script -I -- $X -- ls -la",
		"script -q $X -- ls -la",
		"script -I $X -- ls -la",
		"script $X f -- ls -la",
		"script $X -- f -- gh pr merge 1",
	} {
		got := summary(Classify(cmd, testOpts()))
		if !strings.Contains(got, "gate-write") || !strings.Contains(got, "pr-merge") {
			t.Errorf("Classify(%q) = %q, want the whole catalog", cmd, got)
		}
	}
}

// TestScriptCommandStarts covers where util-linux script's command may
// start. A bundle's first option that takes a value decides whether it takes
// the next word: -t's value is optional and attached, so -tI is -t with the
// value I and the -- after it is the separator, past which a run-time word
// is the command's own.
func TestScriptCommandStarts(t *testing.T) {
	for _, tc := range []struct {
		words string
		want  []int
	}{
		{"-tI -- f $X", []int{2}},
		{"-qtT -- f $X", []int{2}},
		{"-Ic -- f $X", []int{2}},
		{"-qI -- f $X", []int{2, 3}},
		{"-I -- f -- g", []int{2, 4}},
		{"-q -- $X -- g", []int{2, 4}},
		{"$X -- g", []int{0, 2}},
	} {
		var rest []arg
		for _, w := range strings.Fields(tc.words) {
			rest = append(rest, arg{val: w, literal: !strings.HasPrefix(w, "$")})
		}
		if got := scriptCommandStarts(rest); !slices.Equal(got, tc.want) {
			t.Errorf("scriptCommandStarts(%q) = %v, want %v", tc.words, got, tc.want)
		}
	}
}

// TestWrapperFormsBounded covers long chains of the forms above, each level
// handing the rest of the line on, and a runner line with a verb at many of
// the places its options allow. Each runs the step budget out quickly.
func TestWrapperFormsBounded(t *testing.T) {
	tail := "rm -f .claude/settings.json"
	for _, cmd := range []string{
		strings.Repeat("script -q f ", 8000) + tail,
		strings.Repeat("script f cp -c x ", 5000) + tail,
		strings.Repeat("script -- ", 10000) + tail,
		strings.Repeat("script -q f -- ", 6500) + tail,
		"script " + strings.Repeat("$X -- ", 16000) + tail,
		strings.Repeat("script -I -- f -- ", 5000) + tail,
		strings.Repeat("timeout -- 1 ", 7500) + tail,
		strings.Repeat("pnpm -C x exec ", 6000) + tail,
		"pnpm " + strings.Repeat("-z exec ", 12000) + tail,
		"time -v " + strings.Repeat("nice ", 20000) + tail,
	} {
		r, cpu, _ := classifyCost(t, cmd, testOpts())
		if cpu > classifyCPUBound {
			t.Errorf("Classify(%d bytes of %q...) took %v of CPU, want at most %v", len(cmd), cmd[:16], cpu, classifyCPUBound)
		}
		if !r.Unresolved() {
			t.Errorf("Classify(%d bytes of %q...) = %q, want it unresolved", len(cmd), cmd[:16], summary(r))
		}
	}
}
