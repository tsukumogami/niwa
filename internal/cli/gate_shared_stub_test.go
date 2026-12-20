package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/gate"
)

// TestGateSharedToolStub: with git on PATH one file with swift and other
// developer tools, as on macOS, the gate lets swift run and still denies a
// force push through a link to git.
func TestGateSharedToolStub(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	dir := t.TempDir()
	git := filepath.Join(dir, "git")
	if err := os.WriteFile(git, []byte("stub\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"swift", "clang", "python3", "make"} {
		if err := os.Link(git, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(git, filepath.Join(dir, "g")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	for _, c := range []string{
		dir + "/swift wins.swift", "swift wins.swift", "source ./env.sh; swift build",
		// Read as git's, the last word is a ref no repository here has.
		"swift push web staging", "make push web staging",
	} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictNone)
	}
	for _, c := range []string{
		"g push --force origin main", "exec -a git swift push --force origin main",
		"swift push --force origin main", "export AR{GV0=git,X=1}; swift push --force origin main",
	} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictDeny, "force-push")
	}
}

// TestGateSharedToolStubRunsAProgram: lldb, one of the stub's names, runs the
// program it is given, and swift -e runs the code it is given, so the gate
// gives them the verdict that program or code gets.
func TestGateSharedToolStubRunsAProgram(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	dir := t.TempDir()
	git := filepath.Join(dir, "git")
	if err := os.WriteFile(git, []byte("stub\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"swift", "lldb", "python3"} {
		if err := os.Link(git, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	const (
		push  = "git push --force origin main"
		merge = "gh pr merge 12"
	)
	for _, c := range [][2]string{
		{"lldb -o run -- " + push, push},
		{"lldb -o run -- " + merge, merge},
		{`swift -e 'import Foundation; system("` + push + `")'`, `python3 -c 'import os; os.system("` + push + `")'`},
		{`swift -e 'import Foundation; system("` + merge + `")'`, `python3 -c 'import os; os.system("` + merge + `")'`},
	} {
		want := bash(t, inst, showSessionA, c[1], "bypassPermissions")
		if want.Verdict != gate.VerdictDeny {
			t.Fatalf("%s: verdict %q, want a deny to compare with", c[1], want.Verdict)
		}
		wantVerdict(t, c[0], bash(t, inst, showSessionA, c[0], "bypassPermissions"), gate.VerdictDeny, want.Reason)
	}
	for _, c := range []string{"swift wins.swift", "swift build", "swift test", "lldb ./app", "lldb -p 123"} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictNone)
	}
}
