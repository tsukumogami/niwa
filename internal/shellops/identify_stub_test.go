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
	// Any unknown program followed by pr merge is unresolved, so swift has to
	// read as it does when nothing is identified.
	want := summary(Classify("swift pr merge 12", Options{}))
	if got := summary(Classify("swift pr merge 12", opts)); got != want {
		t.Errorf("swift: got %q, want %q", got, want)
	}
	if got := summary(Classify("hub pr merge 12", opts)); got != "pr-merge" {
		t.Errorf("hub: got %q, want pr-merge", got)
	}
}
