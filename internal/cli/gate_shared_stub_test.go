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

// TestGateDebuggerProgramArguments: lldb passes the program every word after
// it, and those after --; a command given inline that lldb or gdb runs at
// start-up and that sets the program's arguments (run, r, start or starti
// with words after it, process launch with them, settings on
// target.run-args, set args) leaves a gated program's arguments unknown,
// whatever form its option is written in, and any other command doesn't;
// and lldb's -O, -k, --one-line-before-file and --one-line-on-crash run shell
// text as -o does.
func TestGateDebuggerProgramArguments(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	dir := t.TempDir()
	git := filepath.Join(dir, "git")
	if err := os.WriteFile(git, []byte("stub\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	// swift makes the file one macOS's stub would be; gdb isn't among its
	// names, so gdb is read by name alone.
	for _, name := range []string{"lldb", "swift"} {
		if err := os.Link(git, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	run := func(c string) gate.HookDoc { return bash(t, inst, showSessionA, c, "bypassPermissions") }

	for _, c := range [][2]string{
		{"lldb -b -o run /usr/bin/git push origin main -- --force", "force-push"},
		{"lldb --arch x86_64 git push origin main -- --force", "force-push"},
		{"lldb git push --no-verify origin main -- --force", "force-push"},
		{"lldb gh pr merge 12", "merge-pr"},
		{"lldb -o run -- gh pr merge 12", "merge-pr"},
		{"lldb -b -O 'platform shell git push --force origin main' ./app", "force-push"},
		{"lldb -k 'shell git push --force origin main' ./app", "force-push"},
		{"lldb --one-line-before-file 'shell git push --force origin main' ./app", "force-push"},
		{"lldb --one-line-on-crash '!git push --force origin main' ./app", "force-push"},
	} {
		wantVerdict(t, c[0], run(c[0]), gate.VerdictDeny, c[1])
	}
	for _, c := range []string{
		"lldb -b -o 'run push --force origin main' /usr/bin/git",
		"lldb -o 'process launch -- push --force origin main' git",
		"lldb -o 'settings set target.run-args push --force origin main' -o run git",
		"lldb -o 'settings append target.run-args --force' -o run -- git push origin main",
		"lldb -bo 'run push --force origin main' git",
		"lldb -o'run push --force origin main' git",
		"lldb --one-line='run push --force origin main' git",
		"lldb -o '  run  push --force origin main' git",
		"lldb -o 'r push --force origin main' git",
		"gdb -ex 'run push --force origin main' git",
		"gdb --eval-command='run push --force origin main' git",
		"gdb -ex 'start push --force origin main' git",
		"gdb -ex 'set args push --force origin main' -ex run git",
		"gdb -iex 'set args push --force origin main' --args git",
	} {
		wantVerdict(t, c, run(c), gate.VerdictDeny, "unresolved")
	}
	for _, c := range []string{
		// Commands that leave the program's arguments as given, and files of
		// commands, which aren't read.
		"gdb -ex r --args python3 -m pytest",
		"gdb -batch -ex run -ex bt --args python3 x.py",
		"lldb -b -o run -- python3 x.py",
		"lldb -o 'breakpoint set -n main' -- python3 x.py",
		"gdb -ex run --args node app.js",
		"lldb -o run -- ruby x.rb",
		"gdb -ex run --args env FOO=1 ./app",
		"gdb -ex run --args nice ./app",
		"gdb -ex run --args timeout 5 ./app",
		"lldb -ob git",
		"gdb --eval-command=run git",
		"lldb -s cmds.txt gh",
		"lldb --source cmds.txt -- gh",
		"gdb -x cmds.gdb --args gh pr view 12",
		"lldb ./app",
		"lldb ./app one two",
		"lldb -b -o run -o bt -- ./app arg",
		"lldb -o run ./app",
		"lldb -s cmds.txt ./app",
		"lldb -c core ./app",
		"lldb -p 12",
		"gdb ./app core",
		"gdb -ex run ./app",
		"gdb -ex run --args ./app -v",
	} {
		wantVerdict(t, c, run(c), gate.VerdictNone)
	}
}
