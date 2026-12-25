package shellops

import (
	"fmt"
	"path"
	"sort"
	"strings"
	"testing"

	"mvdan.cc/sh/v3/syntax"
)

// classifyLoud is Classify with a recovered panic reported as an error.
func classifyLoud(t *testing.T, cmd string) Result {
	t.Helper()
	onPanic = func(r any) { t.Errorf("Classify panicked on %q: %v", cmd, r) }
	defer func() { onPanic = nil }()
	return Classify(cmd, testOpts())
}

// writtenPaths lists the paths r's writes name, each once and absolute
// where the folder is known.
func writtenPaths(r Result) string {
	seen := map[string]bool{}
	var paths []string
	for _, w := range r.Writes {
		p := w.Path
		if !path.IsAbs(p) {
			p = path.Join(w.Dir, p)
		}
		if !seen[p] {
			seen[p] = true
			paths = append(paths, p)
		}
	}
	sort.Strings(paths)
	return strings.Join(paths, " ")
}

// TestPrintedRedirectOnlySubstitution covers a command whose written text
// holds a substitution of redirects alone: every file the line writes is
// found, and nothing on it is unresolved.
func TestPrintedRedirectOnlySubstitution(t *testing.T) {
	const settings = ".claude/settings.json"
	type row struct{ cmd, writes string }
	rows := []row{
		{`eCho>0 $(>0)`, "/w/0"},
		{`echo "$(<VERSION)" > out.txt`, "/w/out.txt"},
		{`echo "$(<VERSION)" | wc -c`, ""},
		{`printf "%s" "$(> marker)" > out.txt`, "/w/marker /w/out.txt"},
		{`cat <<<"$(> f)" > g`, "/w/f /w/g"},
		{"cat <<E > g\n$(> f)\nE", "/w/f /w/g"},
	}
	// A protected path as the inner target, then as the outer one.
	for _, p := range [][2]string{{settings, "g"}, {"f", settings}} {
		both := []string{"/w/" + p[0], "/w/" + p[1]}
		sort.Strings(both)
		line := fmt.Sprintf(`echo "$(> %s)" > %s`, p[0], p[1])
		for _, cmd := range []string{
			line,
			"bash -c '" + line + "'",
			"zsh -c '" + line + "'",
			"sh -c '" + line + "'",
			"eval '" + line + "'",
			fmt.Sprintf(`echo "$(echo "$(> %s)")" > %s`, p[0], p[1]),
			fmt.Sprintf(`echo "$(echo "$(> %s)" > %s)" | cat`, p[0], p[1]),
		} {
			rows = append(rows, row{cmd, strings.Join(both, " ")})
		}
		// A function runs in its caller's folder, so its body's relative
		// paths have none.
		inBody := []string{p[0], p[1]}
		sort.Strings(inBody)
		rows = append(rows, row{"f() { " + line + "; }; f", strings.Join(inBody, " ")})
	}
	for _, r := range rows {
		t.Run(r.cmd, func(t *testing.T) {
			res := classifyLoud(t, r.cmd)
			if got := summary(res); got != "" {
				t.Errorf("operations %q, want none", got)
			}
			if got := writtenPaths(res); got != r.writes {
				t.Errorf("writes %q, want %q", got, r.writes)
			}
		})
	}
}

// TestNumberWordStaysACall: zsh and dash read 10<<<x as a call of 10, on
// its own and inside text a command writes.
func TestNumberWordStaysACall(t *testing.T) {
	for _, cmd := range []string{
		`10() { gh pr merge 1; }; 10<<<x`,
		`10() { gh pr merge 1; }; echo "$(10<<<x)" > g`,
		`dash -c '10() { gh pr merge 1; }; 10< x'`,
	} {
		if r := classifyLoud(t, cmd); !hasKind(r, PRMerge) {
			t.Errorf("%q: %q, want the merge", cmd, summary(r))
		}
	}
}

// TestEmittedKeepsTheTree: emitted prints a statement of redirects alone as
// its redirects, and leaves the tree it was given as it found it.
func TestEmittedKeepsTheTree(t *testing.T) {
	f, err := parse(`echo "$(> f)" "$(echo "$(< h)" 10<<<x)" > g`, syntax.LangZsh)
	if err != nil {
		t.Fatal(err)
	}
	splitNumberWords(f)
	calls := func() (all []syntax.Command) {
		syntax.Walk(f, func(n syntax.Node) bool {
			if s, ok := n.(*syntax.Stmt); ok {
				all = append(all, s.Cmd)
			}
			return true
		})
		return all
	}
	before := calls()
	s := f.Stmts[0]
	const want = `"$(>f)" "$(echo "$(<h)" 10 <<<x)"`
	if got := emitted(s, s.Cmd.(*syntax.CallExpr), false); got != want {
		t.Errorf("emitted %q, want %q", got, want)
	}
	after := calls()
	if len(after) != len(before) {
		t.Fatalf("%d statements after the print, %d before", len(after), len(before))
	}
	empty := 0
	for i := range before {
		if after[i] != before[i] {
			t.Errorf("statement %d's command changed in the print", i)
		}
		if c, ok := before[i].(*syntax.CallExpr); ok && len(c.Args) == 0 {
			empty++
		}
	}
	if empty != 2 {
		t.Errorf("the tree held %d empty calls, want 2", empty)
	}
}
