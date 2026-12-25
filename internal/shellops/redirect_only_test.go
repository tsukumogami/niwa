package shellops

import (
	"fmt"
	"path"
	"sort"
	"strings"
	"testing"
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

// TestNumberWordStaysACall: zsh and dash read the 10 of 10<<<x and 10< x as
// the word a call runs, on its own and inside text a command writes. bash
// reads it as the redirect's number, so it runs nothing.
func TestNumberWordStaysACall(t *testing.T) {
	for _, tc := range []struct {
		cmd  string
		runs bool
	}{
		{`10<<<x`, true},
		{`echo "$(10<<<x)" > g`, true},
		{`zsh -c '10<<<x'`, true},
		{`dash -c '10< x'`, true},
		{`dash -c 'echo "$(10< x)" > g'`, true},
		{`bash -c '10<<<x'`, false},
		{`bash -c 'echo "$(10< x)" > g'`, false},
	} {
		runs := false
		for _, c := range classifyLoud(t, tc.cmd).Commands {
			runs = runs || len(c.Argv) > 0 && c.Argv[0] == "10"
		}
		if runs != tc.runs {
			t.Errorf("%q: a call of 10 found is %v, want %v", tc.cmd, runs, tc.runs)
		}
	}
}
