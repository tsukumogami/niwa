package shellops

import "testing"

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
		{"timeout -- 1 gh pr merge 1", "pr-merge"},
		{"flock -- f gh pr merge 1", "pr-merge"},
		{"script -q f gh pr merge -s 1", "pr-merge"},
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
