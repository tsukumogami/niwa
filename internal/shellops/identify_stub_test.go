package shellops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// stubFixture builds a PATH directory, bin, whose git is one file with other
// tool names, as /usr/bin is on macOS, and a directory beside it, other,
// with links to it. It returns the two and an Identify for them.
func stubFixture(t *testing.T) (bin, other string, opts Options) {
	t.Helper()
	dir := t.TempDir()
	bin, other = filepath.Join(dir, "bin"), filepath.Join(dir, "other")
	for _, d := range []string{bin, other} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	git := filepath.Join(bin, "git")
	if err := os.WriteFile(git, []byte("stub\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{
		filepath.Join(bin, "swift"), filepath.Join(bin, "swiftc"), filepath.Join(bin, "lldb"),
		filepath.Join(bin, "clang"), filepath.Join(bin, "make"), filepath.Join(bin, "git-receive-pack"),
		filepath.Join(bin, "cc"), filepath.Join(bin, "ld"), filepath.Join(bin, "xcrun"), filepath.Join(bin, "strings"),
		filepath.Join(bin, "otool"), filepath.Join(bin, "m4"), filepath.Join(bin, "flex"), filepath.Join(bin, "bison"),
		filepath.Join(other, "hard"),
	} {
		if err := os.Link(git, p); err != nil {
			t.Fatal(err)
		}
	}
	for name, to := range map[string]string{
		"g": git, "gg": filepath.Join(other, "g"), "s": filepath.Join(bin, "swift"),
	} {
		if err := os.Symlink(to, filepath.Join(other, name)); err != nil {
			t.Fatal(err)
		}
	}
	return bin, other, Options{Identify: NewFileIdentify(bin, dir)}
}

// TestIdentifySharedStubOtherTools: where git's file also carries other
// tools' names, the name picks the tool, so running one of those isn't
// running git.
func TestIdentifySharedStubOtherTools(t *testing.T) {
	bin, other, opts := stubFixture(t)
	for _, line := range []string{
		bin + "/swift wins.swift",
		"swift wins.swift",
		"swift build",
		"swiftc -o wins wins.swift",
		"lldb ./wins",
		"exec " + bin + "/swift wins.swift",
		"exec -c " + bin + "/swift wins.swift",
		"nohup " + bin + "/swift wins.swift",
		"env SDKROOT=/sdk " + bin + "/swift wins.swift",
		"cd src && X=1 swift build",
		"env --chdir=/app swift build",
		`export "PATH=/opt/bin:$PATH"; swift build`,
		`while IFS= read -r f; do swift "$f"; done < list`,
		other + "/s wins.swift",
		other + "/hard wins.swift",
	} {
		if got := summary(Classify(line, opts)); got != "" {
			t.Errorf("%s: got %q, want nothing", line, got)
		}
	}
}

// TestIdentifySharedStubStillGit: a name that leads to the stub's git, and a
// line that may start the stub under git's name, still read as git.
func TestIdentifySharedStubStillGit(t *testing.T) {
	bin, other, opts := stubFixture(t)
	const push = " push --force origin main"
	want := summary(Classify(bin+"/git"+push, opts))
	if want == "" {
		t.Fatal("git push --force by path reads as nothing")
	}
	for _, line := range []string{
		other + "/g" + push,
		other + "/gg" + push,
		"exec -a git " + bin + "/swift" + push,
		"exec -ca git " + bin + "/swift" + push,
		"exec -a /usr/bin/git swift" + push,
		"env -a git " + bin + "/swift" + push,
		"env --argv0=git " + bin + "/swift" + push,
		"ARGV0=git " + bin + "/swift" + push,
		"export ARGV0=git; swift" + push,
		`export AR""GV0=git; swift` + push,
		`export "$N=git"; swift` + push,
		"export ARGV0=git; bash -c 'swift" + push + "'",
		"(export ARGV0=git; swift" + push + ")",
		"for i in 1 2; do swift" + push + "; export ARGV0=git; done",
		"export ARGV0=git; echo main | xargs swift push --force origin",
		"f() { swift" + push + `; }; export AR""GV0=git; f`,
		"for i in 1 2; do swift" + push + `; export "$N=git"; done`,
		`export AR""GV0=git; zsh -c 'swift` + push + "'",
		`builtin export AR""GV0=git; swift` + push,
		`builtin export "$N=git"; swift` + push,
		`typeset -x "$N"=git; swift` + push,
		`eval 'export AR""GV0=git'; swift` + push,
		`env AR""GV0=git zsh -c 'swift` + push + "'",
		`env "$N=git" zsh -c 'swift` + push + "'",
		"set -a; read -r AR\"\"GV0 < f; swift" + push,
		"exec -a git bash -c 'swift" + push + "'",
	} {
		// Some rows are unresolved as well, or instead, with the force push
		// among what they could be.
		if got := summary(Classify(line, opts)); !strings.Contains(got, want) {
			t.Errorf("%s: got %q, want %q", line, got, want)
		}
	}
	// git's own helpers stay read as git.
	if got := summary(Classify(bin+"/git-receive-pack x", opts)); got == "" {
		t.Error("git-receive-pack reads as nothing")
	}
}

// TestIdentifySharedStubResolved: a gated operation through any name of the
// stub is found however the line gives the program its name.
func TestIdentifySharedStubResolved(t *testing.T) {
	bin, other, opts := stubFixture(t)
	const push = " push --force origin main"
	want := summary(Classify(bin+"/git"+push, opts))
	for _, line := range []string{
		"swift" + push,
		bin + "/clang" + push,
		other + "/s" + push,
		other + "/hard" + push,
		"swift -C sub" + push,
		"export AR{GV0=git,X=1}; swift" + push,
		"export AR*; swift" + push,
		"f() { swift" + push + `; }; export AR""GV0=git; for x (a) f`,
		"trap 'swift" + push + `' EXIT; export "$N=git"; for x (a) echo $x`,
		`printf -vAR""GV0 git; export AR*; swift` + push,
		`print -vAR""GV0 -- git; swift` + push,
		`arch -e AR""GV0=git ` + bin + "/swift" + push,
		`systemd-run -E AR""GV0=git ` + bin + "/swift" + push,
		`tmux new -e AR""GV0=git '` + bin + "/swift" + push + "'",
		"ln -sf " + bin + "/git " + other + "/s; " + other + "/s" + push,
	} {
		if got := summary(Classify(line, opts)); !strings.Contains(got, want) {
			t.Errorf("%s: got %q, want %q", line, got, want)
		}
	}
}

// TestIdentifySharedStubPlainRename: a line that plainly gives the program
// another name is read as git in full, what can't be read included.
func TestIdentifySharedStubPlainRename(t *testing.T) {
	bin, _, opts := stubFixture(t)
	for _, args := range []string{" nosuch", ` "$f"`, " -x y"} {
		want := summary(Classify(bin+"/git"+args, opts))
		if want == "" {
			t.Fatalf("git%s reads as nothing", args)
		}
		for _, start := range []string{
			"exec -a git ", "exec -ca git ", "env -a git ", "env --argv0=git ", "ARGV0=git ", "export ARGV0=git; ",
		} {
			line := start + bin + "/swift" + args
			if got := summary(Classify(line, opts)); got != want {
				t.Errorf("%s: got %q, want %q", line, got, want)
			}
		}
	}
}

// TestIdentifySharedStubOrdinary: everyday lines of the stub's other tools
// read as nothing, words only known at run time and options git has too
// included.
func TestIdentifySharedStubOrdinary(t *testing.T) {
	bin, _, opts := stubFixture(t)
	for _, tool := range []string{
		"swift", "clang", "cc", "ld", "lldb", "xcrun", "strings", "otool", "m4", "flex", "bison", "make",
	} {
		for _, line := range []string{
			tool,
			bin + "/" + tool,
			tool + " build",
			bin + "/" + tool + " -o out in.c",
			"cd src && " + tool + " in.c",
			"source ./env.sh; " + tool + " build",
			". ./env.sh && " + tool + " in.c",
			tool + ` "$f"`,
			tool + " $FLAGS -c x.c",
			tool + " -c x.c",
			tool + " -c x.c -o x.o",
			tool + ` -c "$f" "${f%.c}.o"`,
			tool + " -C sub build",
			tool + ` -C "$d" $TARGETS`,
			tool + " --version",
			"find . -name '*.c' | xargs " + tool + " -c",
		} {
			if got := summary(Classify(line, opts)); got != "" {
				t.Errorf("%s: got %q, want nothing", line, got)
			}
		}
	}
	for _, line := range []string{
		"make push", "make push web", "make -C docs tag", "make clean all",
		"make -j8 -f docker.mk push", "swift package update",
		"xcrun --sdk macosx clang -c x.c", "lldb -- ./a push",
	} {
		if got := summary(Classify(line, opts)); got != "" {
			t.Errorf("%s: got %q, want nothing", line, got)
		}
	}
}

// TestIdentifyStandaloneGitLinks: a git that shares its file only with its
// own helpers and aliases is git under any name.
func TestIdentifyStandaloneGitLinks(t *testing.T) {
	dir := t.TempDir()
	git := filepath.Join(dir, "git")
	if err := os.WriteFile(git, []byte("git\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"git-receive-pack", "git-upload-pack", "g"} {
		if err := os.Link(git, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	// Another tool's name that is a symlink to git is an alias for git.
	for _, name := range []string{"sym", "swift"} {
		if err := os.Symlink(git, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	// Another tool that is a file of its own says nothing about git.
	if err := os.WriteFile(filepath.Join(dir, "clang"), []byte("clang\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	opts := Options{Identify: NewFileIdentify(dir, dir)}
	const push = " push --force origin main"
	want := summary(Classify("git"+push, opts))
	for _, name := range []string{"g", "sym", "swift"} {
		if got := summary(Classify(name+push, opts)); got != want {
			t.Errorf("%s: got %q, want %q", name, got, want)
		}
	}
}

// TestIdentifySharedStubOnPathByLink: the git found on PATH can itself be a
// symlink to the stub.
func TestIdentifySharedStubOnPathByLink(t *testing.T) {
	bin, other, _ := stubFixture(t)
	if err := os.Symlink(filepath.Join(bin, "git"), filepath.Join(other, "git")); err != nil {
		t.Fatal(err)
	}
	opts := Options{Identify: NewFileIdentify(other+string(os.PathListSeparator)+bin, other)}
	if got := summary(Classify("swift wins.swift", opts)); got != "" {
		t.Errorf("swift: got %q, want nothing", got)
	}
	if got := summary(Classify("g push --force origin main", opts)); got == "" {
		t.Error("a symlink to git reads as nothing")
	}
}

// TestIdentifySharedStubTagThenPush: a tag the stub's git reading records
// doesn't hide that a later push of the same name may push a protected
// branch.
func TestIdentifySharedStubTagThenPush(t *testing.T) {
	_, _, opts := stubFixture(t)
	opts.ProtectedBranches = []string{"main"}
	for _, line := range []string{"swift tag main; git push origin main", "swift tag main && git push origin main:main"} {
		if got := summary(Classify(line, opts)); !strings.Contains(got, "protected-push") {
			t.Errorf("%s: got %q, want protected-push among it", line, got)
		}
	}
}

// TestIdentifySharedStubDebuggerAndSwift: lldb and gdb run the program they
// are given, and swift -e and swift - run the code they are given, so what
// that program or code would do counts, whether or not the tool shares
// git's file.
func TestIdentifySharedStubDebuggerAndSwift(t *testing.T) {
	_, _, stub := stubFixture(t)
	stub.Scripts = []string{"deploy.sh"}
	const (
		push  = "git push --force origin main"
		merge = "gh pr merge 12"
	)
	// Each line, and the line whose reading it must hold.
	read := [][2]string{
		{"lldb -o run -- " + push, push},
		{"lldb -o run -- " + merge, merge},
		{"lldb -b -o run -k bt -- ./deploy.sh", "./deploy.sh"},
		{"lldb -- " + push, push},
		{"lldb --batch --one-line run -- " + merge, merge},
		{"lldb -x -O 'settings set a b' -- " + merge, merge},
		{"lldb -o run ./deploy.sh", "./deploy.sh"},
		{"lldb -f ./deploy.sh -o run", "./deploy.sh"},
		{"lldb --file=./deploy.sh", "./deploy.sh"},
		{"gdb --args " + push, push},
		{"gdb -ex run --args " + merge, merge},
		{"gdb -batch -ex run ./deploy.sh", "./deploy.sh"},
		{"gdb -q -x cmds ./deploy.sh", "./deploy.sh"},
		{"gdb --exec=./deploy.sh", "./deploy.sh"},
		{`swift -e 'import Foundation; system("` + push + `")'`, `python3 -c 'import os; os.system("` + push + `")'`},
		{`swift -e 'import Foundation; system("` + merge + `")'`, `python3 -c 'import os; os.system("` + merge + `")'`},
		{`swift -e 'import Foundation' -e 'system("` + merge + `")'`, `python3 -c 'import os; os.system("` + merge + `")'`},
		{
			"swift - <<'EOF'\nimport Foundation\nlet p = Process()\np.arguments = [\"git\", \"push\", \"--force\", \"origin\", \"main\"]\nEOF",
			"python3 - <<'EOF'\nimport subprocess\nsubprocess.run([\"git\", \"push\", \"--force\", \"origin\", \"main\"])\nEOF",
		},
	}
	none := []string{
		"swift wins.swift", "swift build", "swift test", "swift run app", "swift -e 'print(1)'",
		"swift - <<'EOF'\nprint(1)\nEOF", "swift -e 'import Foundation; system(\"make\")'",
		"lldb ./app", "lldb -p 123", "lldb -n app", "lldb -o run ./app", "lldb -c core ./app",
		"gdb ./app", "gdb ./app core", "gdb -p 123", "gdb --args ./app -v",
	}
	for name, opts := range map[string]Options{"stub": stub, "plain": {Scripts: stub.Scripts}} {
		for _, r := range read {
			line, as := r[0], r[1]
			want := summary(Classify(as, opts))
			if want == "" {
				t.Fatalf("%s: %s reads as nothing", name, as)
			}
			if got := summary(Classify(line, opts)); !strings.Contains(got, want) {
				t.Errorf("%s: %s: got %q, want %q as %s gets", name, line, got, want, as)
			}
		}
		for _, line := range none {
			if got := summary(Classify(line, opts)); got != "" {
				t.Errorf("%s: %s: got %q, want nothing", name, line, got)
			}
		}
	}
}

// TestIdentifySharedStubGH: the same holds for gh.
func TestIdentifySharedStubGH(t *testing.T) {
	dir := t.TempDir()
	gh := filepath.Join(dir, "gh")
	if err := os.WriteFile(gh, []byte("stub\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(gh, filepath.Join(dir, "swift")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(gh, filepath.Join(dir, "hub")); err != nil {
		t.Fatal(err)
	}
	opts := Options{Identify: NewFileIdentify(dir, dir)}
	// Any unknown program followed by pr merge is unresolved too.
	if got, want := summary(Classify("swift pr merge 12", opts)), "pr-merge ?pr-merge"; got != want {
		t.Errorf("swift: got %q, want %q", got, want)
	}
	for _, line := range []string{"swift build", `swift "$f"`, "swift pr view 12"} {
		if got, want := summary(Classify(line, opts)), summary(Classify(line, Options{})); got != want {
			t.Errorf("%s: got %q, want %q as with nothing identified", line, got, want)
		}
	}
	if got := summary(Classify("hub pr merge 12", opts)); got != "pr-merge" {
		t.Errorf("hub: got %q, want pr-merge", got)
	}
}
