package removal

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestGitCommandEnvironmentAndArguments(t *testing.T) {
	e := &Env{Root: "/ws", Home: "/home/dana", PATH: "/usr/bin:/bin", Git: "/usr/bin/git"}
	r := repoDirs{GitDir: "/ws/inst/tools/app/.git", WorkTree: "/ws/inst/tools/app"}
	cmd, err := e.gitCommand(context.Background(), r, callOpts{excludesUnset: true}, "status", "--porcelain=v2", "-z")
	if err != nil {
		t.Fatal(err)
	}
	if cmd.Path != "/usr/bin/git" {
		t.Errorf("git started as %q, want the absolute path", cmd.Path)
	}
	wantEnv := []string{
		"PATH=/usr/bin:/bin",
		"HOME=/home/dana",
		"LANG=C",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_ASKPASS=",
		"GIT_ALLOW_PROTOCOL=https:ssh",
		"GIT_SSH_COMMAND=ssh -o BatchMode=yes -o ForwardAgent=no",
		"GIT_PAGER=cat",
		"GIT_OPTIONAL_LOCKS=0",
		"GIT_NO_LAZY_FETCH=1",
		"GIT_NO_REPLACE_OBJECTS=1",
		"GIT_GRAFT_FILE=/dev/null",
		"GIT_CEILING_DIRECTORIES=/ws",
	}
	if !reflect.DeepEqual(cmd.Env, wantEnv) {
		t.Errorf("environment:\n got %q\nwant %q", cmd.Env, wantEnv)
	}
	wantArgs := []string{"/usr/bin/git", "--no-pager",
		"--git-dir=/ws/inst/tools/app/.git", "--work-tree=/ws/inst/tools/app",
		"-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null", "-c", "core.pager=cat",
		"-c", "credential.helper=", "-c", "submodule.recurse=false", "-c", "fetch.recurseSubmodules=false",
		"-c", "core.useReplaceRefs=false", "-c", "core.commitGraph=false",
		"-c", "log.showSignature=false", "-c", "log.showRoot=true", "-c", "log.diffMerges=separate",
		"-c", "diff.context=3", "-c", "diff.interHunkContext=0", "-c", "status.showUntrackedFiles=all", "-c", "core.untrackedCache=false",
		"-c", "http.proxy=", "-c", "http.sslVerify=true",
		"-c", "core.trustctime=true", "-c", "core.checkStat=default",
		"-c", "core.ignorecase=false",
		"-c", "core.excludesFile=",
		"status", "--porcelain=v2", "-z", "--ignore-submodules=all", "--untracked-files=all",
	}
	if !reflect.DeepEqual(cmd.Args, wantArgs) {
		t.Errorf("arguments:\n got %q\nwant %q", cmd.Args, wantArgs)
	}
	if cmd.Dir != r.WorkTree {
		t.Errorf("runs from %q, want the work tree", cmd.Dir)
	}
	if cmd.SysProcAttr == nil || !cmd.SysProcAttr.Setpgid {
		t.Error("git does not run in its own process group")
	}
}

func TestGitCommandOptionalArguments(t *testing.T) {
	e := &Env{Root: "/ws", Home: "/h", PATH: "/usr/bin", Git: "/usr/bin/git"}
	r := repoDirs{GitDir: "/g", WorkTree: "/w"}
	cmd, err := e.gitCommand(context.Background(), r, callOpts{}, "stash", "list")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(cmd.Args, "--no-show-signature") {
		t.Errorf("stash list without --no-show-signature: %q", cmd.Args)
	}
	if slices.Contains(cmd.Args, "core.excludesFile=") {
		t.Errorf("excludes override added for a repository that names an excludes file: %q", cmd.Args)
	}
	cmd, err = e.gitCommand(context.Background(), r, callOpts{}, "for-each-ref")
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(cmd.Args, "--ignore-submodules=all") || slices.Contains(cmd.Args, "--no-show-signature") {
		t.Errorf("status or log flags on for-each-ref: %q", cmd.Args)
	}

	if _, err := e.gitCommand(context.Background(), repoDirs{}, callOpts{}, "ls-remote", "x"); err == nil {
		t.Error("a call in no repository built without a directory to run from")
	}
	if _, err := (&Env{}).gitCommand(context.Background(), r, callOpts{}, "status"); err == nil {
		t.Error("a call built with no git resolved")
	}

	e.allowFile = true
	e.Scratch = &Scratch{Dir: "/home/.niwa/w-x/scratch/p"}
	cmd, err = e.gitCommand(context.Background(), repoDirs{}, callOpts{dir: "/d"}, "ls-remote", "x")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(cmd.Env, "GIT_ALLOW_PROTOCOL=https:ssh:file") {
		t.Errorf("file remotes not admitted when asked: %q", cmd.Env)
	}
	if !slices.Contains(cmd.Env, "GIT_CEILING_DIRECTORIES=/ws:/home/.niwa/w-x/scratch/p") {
		t.Errorf("ceiling does not stop discovery at the scratch directory: %q", cmd.Env)
	}
	for _, a := range cmd.Args {
		if strings.HasPrefix(a, "--git-dir") || strings.HasPrefix(a, "--work-tree") {
			t.Errorf("a call in no repository names one: %q", cmd.Args)
		}
	}
}

func TestFilterPATH(t *testing.T) {
	base := t.TempDir()
	base, _ = filepath.EvalSymlinks(base)
	root := filepath.Join(base, "ws")
	inRoot := filepath.Join(root, "bin")
	outside := filepath.Join(base, "bin")
	for _, d := range []string{inRoot, outside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	linkIntoRoot := filepath.Join(base, "sneaky")
	if err := os.Symlink(inRoot, linkIntoRoot); err != nil {
		t.Fatal(err)
	}
	linkOutside := filepath.Join(base, "alias")
	if err := os.Symlink(outside, linkOutside); err != nil {
		t.Fatal(err)
	}
	pathEnv := strings.Join([]string{"", "relative/bin", ".", inRoot, linkIntoRoot, filepath.Join(base, "missing"), outside, linkOutside}, ":")
	got := filterPATH(pathEnv, root)
	want := []string{outside}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("filterPATH = %q, want %q", got, want)
	}
}

func TestLookInRefusesALinkIntoTheRoot(t *testing.T) {
	base := t.TempDir()
	base, _ = filepath.EvalSymlinks(base)
	root := filepath.Join(base, "ws")
	bin := filepath.Join(base, "bin")
	for _, d := range []string{root, bin} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	planted := filepath.Join(root, "git")
	if err := os.WriteFile(planted, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(planted, filepath.Join(bin, "git")); err != nil {
		t.Fatal(err)
	}
	if got := lookIn([]string{bin}, "git", root); got != "" {
		t.Fatalf("lookIn found %q, a link into the workspace root", got)
	}
	if err := os.WriteFile(filepath.Join(bin, "lsof"), []byte("#!/bin/sh\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := lookIn([]string{bin}, "lsof", root); got != "" {
		t.Fatalf("lookIn found %q, which isn't executable", got)
	}
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, want := lookIn([]string{bin}, "claude", root), filepath.Join(bin, "claude"); got != want {
		t.Fatalf("lookIn = %q, want %q", got, want)
	}
}

func TestNewEnvResolvesProgramsFromTheFilteredPATH(t *testing.T) {
	base := t.TempDir()
	base, _ = filepath.EvalSymlinks(base)
	root := filepath.Join(base, "ws")
	bin := filepath.Join(base, "bin")
	rootBin := filepath.Join(root, "bin")
	for _, d := range []string{rootBin, bin} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"git", "lsof", "claude"} {
		for _, d := range []string{rootBin, bin} {
			if err := os.WriteFile(filepath.Join(d, name), []byte("#!/bin/sh\n"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	home := filepath.Join(base, "home")
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}
	e := NewEnv(root, home, rootBin+"::"+bin)
	defer e.Close()
	if e.Git != filepath.Join(bin, "git") || e.Lsof != filepath.Join(bin, "lsof") || e.Claude != filepath.Join(bin, "claude") {
		t.Fatalf("resolved git=%q lsof=%q claude=%q, want each from %s", e.Git, e.Lsof, e.Claude, bin)
	}
	if e.PATH != bin {
		t.Fatalf("PATH = %q, want %q", e.PATH, bin)
	}
}

// lsofEnvs builds an Env each way niwa builds one that lists processes.
func lsofEnvs(t *testing.T, root, home, pathEnv string) map[string]*Env {
	t.Helper()
	full := NewEnv(root, home, pathEnv)
	t.Cleanup(full.Close)
	return map[string]*Env{"NewEnv": full, "NewProcessEnv": NewProcessEnv(pathEnv, root)}
}

// lsofDirs makes a workspace root, a home and a directory for each name in
// names, and returns the path of any of them.
func lsofDirs(t *testing.T, names ...string) func(string) string {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	at := func(name string) string { return filepath.Join(base, name) }
	for _, name := range append([]string{"ws", "home"}, names...) {
		if err := os.MkdirAll(at(name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return at
}

// setSystemLsofDir makes dir the place lsof is looked for after the PATH.
func setSystemLsofDir(t *testing.T, dir string) {
	t.Helper()
	old := systemLsofDir
	systemLsofDir = dir
	t.Cleanup(func() { systemLsofDir = old })
}

func writeLsof(t *testing.T, dir string) string {
	t.Helper()
	p := filepath.Join(dir, "lsof")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// A niwa started with a short PATH, as from a hook or a timer, still finds the
// system's lsof. One on the PATH comes first, and the fixed place doesn't join
// the PATH the pass's programs run with.
func TestLsofIsFoundAtItsFixedPlaceWithAShortPATH(t *testing.T) {
	at := lsofDirs(t, "bin", "system")
	fixed := writeLsof(t, at("system"))
	setSystemLsofDir(t, at("system"))

	for name, e := range lsofEnvs(t, at("ws"), at("home"), at("bin")) {
		if e.Lsof != fixed {
			t.Errorf("%s with no lsof on the PATH: Lsof = %q, want %q", name, e.Lsof, fixed)
		}
		if e.PATH != at("bin") {
			t.Errorf("%s: PATH = %q, want %q", name, e.PATH, at("bin"))
		}
	}

	onPath := writeLsof(t, at("bin"))
	for name, e := range lsofEnvs(t, at("ws"), at("home"), at("bin")) {
		if e.Lsof != onPath {
			t.Errorf("%s with an lsof on the PATH: Lsof = %q, want %q", name, e.Lsof, onPath)
		}
	}
}

// With no lsof on the PATH or at its fixed place nothing is found, and where
// lsof is the reader the listing fails and says where it was looked for.
func TestLsofInNeitherPlaceGivesNoListing(t *testing.T) {
	at := lsofDirs(t, "bin", "system")
	setSystemLsofDir(t, at("system"))

	for name, e := range lsofEnvs(t, at("ws"), at("home"), at("bin")) {
		if e.Lsof != "" {
			t.Errorf("%s: Lsof = %q, want none", name, e.Lsof)
		}
		if runtime.GOOS != "darwin" {
			continue
		}
		l := e.ListProcesses(context.Background())
		if l == nil || l.Err == nil {
			t.Fatalf("%s: a listing with no lsof decided something: %+v", name, l)
		}
		if !errors.Is(l.Err, exec.ErrNotFound) || !strings.Contains(l.Err.Error(), at("system")) {
			t.Errorf("%s: the listing failed with %q, want a missing program and %s named", name, l.Err, at("system"))
		}
	}
}

// The fixed place is held to the PATH's own rules: niwa starts no program from
// a directory anyone can write.
func TestLsofIsNotTakenFromAFixedPlaceAnyoneCanWrite(t *testing.T) {
	at := lsofDirs(t, "bin", "system")
	writeLsof(t, at("system"))
	if err := os.Chmod(at("system"), 0o777); err != nil {
		t.Fatal(err)
	}
	setSystemLsofDir(t, at("system"))
	for name, e := range lsofEnvs(t, at("ws"), at("home"), at("bin")) {
		if e.Lsof != "" {
			t.Errorf("%s: Lsof = %q, from a directory anyone can write", name, e.Lsof)
		}
	}
}

// claudeEnvs builds an Env each way niwa builds one that calls claude.
func claudeEnvs(t *testing.T, root, home, pathEnv string) map[string]*Env {
	t.Helper()
	full, only := NewEnv(root, home, pathEnv), NewClaudeEnv(root, home, pathEnv)
	t.Cleanup(full.Close)
	t.Cleanup(only.Close)
	return map[string]*Env{"NewEnv": full, "NewClaudeEnv": only}
}

// writeClaude puts a claude in dir, making dir first.
func writeClaude(t *testing.T, dir string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "claude")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// A niwa started with a short PATH still finds the claude its installer put in
// ~/.local/bin. One on the PATH comes first, and the fixed place doesn't join
// the PATH the pass's programs run with.
func TestClaudeIsFoundAtItsFixedPlaceWithAShortPATH(t *testing.T) {
	at := lsofDirs(t, "bin")
	fixed := writeClaude(t, at("home/.local/bin"))
	for name, e := range claudeEnvs(t, at("ws"), at("home"), at("bin")) {
		if e.Claude != fixed {
			t.Errorf("%s with no claude on the PATH: Claude = %q, want %q", name, e.Claude, fixed)
		}
		if e.PATH != at("bin") {
			t.Errorf("%s: PATH = %q, want %q", name, e.PATH, at("bin"))
		}
	}

	onPath := writeClaude(t, at("bin"))
	for name, e := range claudeEnvs(t, at("ws"), at("home"), at("bin")) {
		if e.Claude != onPath {
			t.Errorf("%s with a claude on the PATH: Claude = %q, want %q", name, e.Claude, onPath)
		}
	}
}

// The fixed place is under the home the Env is built with. The process's own
// home, which may hold a claude that works, is never looked in: a run with a
// throwaway home would start the real one.
func TestClaudeIsNeverTakenFromAnotherHome(t *testing.T) {
	at := lsofDirs(t, "bin", "own")
	writeClaude(t, at("own/.local/bin"))
	t.Setenv("HOME", at("own"))
	for _, home := range []string{at("home"), ""} {
		for name, e := range claudeEnvs(t, at("ws"), home, at("bin")) {
			if e.Claude != "" {
				t.Errorf("%s with home %q: Claude = %q, want none", name, home, e.Claude)
			}
		}
	}
}

// With no claude in either place a call is refused, and the refusal names both.
func TestClaudeInNeitherPlaceRefusesTheCall(t *testing.T) {
	at := lsofDirs(t, "bin")
	for name, e := range claudeEnvs(t, at("ws"), at("home"), at("bin")) {
		_, err := e.ClaudeCommand(context.Background(), "agents")
		if err == nil {
			t.Fatalf("%s: a call with no claude was built", name)
		}
		for _, want := range []string{"filtered PATH", at("home/.local/bin")} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: the refusal %q doesn't name %q", name, err, want)
			}
		}
	}
}

// The fixed place is held to the PATH's own rules: niwa starts no claude from a
// directory anyone can write, nor one that is in the workspace.
func TestClaudeIsNotTakenFromAFixedPlaceThePATHWouldRefuse(t *testing.T) {
	at := lsofDirs(t, "bin")
	writeClaude(t, at("home/.local/bin"))
	if err := os.Chmod(at("home/.local/bin"), 0o777); err != nil {
		t.Fatal(err)
	}
	for name, e := range claudeEnvs(t, at("ws"), at("home"), at("bin")) {
		if e.Claude != "" {
			t.Errorf("%s: Claude = %q, from a directory anyone can write", name, e.Claude)
		}
	}

	at = lsofDirs(t, "bin", "home/.local/bin")
	if err := os.Symlink(writeClaude(t, at("ws/tools")), at("home/.local/bin/claude")); err != nil {
		t.Fatal(err)
	}
	for name, e := range claudeEnvs(t, at("ws"), at("home"), at("bin")) {
		if e.Claude != "" {
			t.Errorf("%s: Claude = %q, a link into the workspace", name, e.Claude)
		}
	}
}

// On a Mac a niwa whose PATH leaves out /usr/sbin takes a real listing.
func TestAShortPATHStillListsProcessesOnDarwin(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("lsof is the reader only on darwin")
	}
	at := lsofDirs(t, "work")
	child := sleeper(t, at("work"))
	for name, e := range lsofEnvs(t, at("ws"), at("home"), "/usr/local/bin:/usr/bin:/bin") {
		l := e.ListProcesses(context.Background())
		if l.Err != nil {
			t.Fatalf("%s: %v", name, l.Err)
		}
		if in := l.CwdWithin(at("work")); len(in) != 1 || in[0].PID != child.Process.Pid {
			t.Errorf("%s: processes in the child's directory: %+v, want the child %d", name, in, child.Process.Pid)
		}
	}
}

func TestNamesProgram(t *testing.T) {
	cases := []struct {
		key, value string
		want       bool
	}{
		{"filter.x.clean", "cat", true},
		{"filter.lfs.smudge", "x", true},
		{"filter.x.process", "x", true},
		{"filter.x.required", "true", false},
		{"diff.external", "x", true},
		{"diff.x.textconv", "x", true},
		{"diff.x.command", "x", true},
		{"merge.x.driver", "x", true},
		{"credential.helper", "store", true},
		{"credential.https://host.helper", "x", true},
		{"core.fsmonitor", "true", false},
		{"core.fsmonitor", "false", false},
		{"core.fsmonitor", "/tmp/hook.sh", true},
		{"sequence.editor", "x", false},
		{"remote.origin.url", "x", false},
		{"core.bare", "false", false},
		{"user.name", "x", false},
	}
	for _, c := range cases {
		if got := namesProgram(c.key, c.value); got != c.want {
			t.Errorf("namesProgram(%q, %q) = %v, want %v", c.key, c.value, got, c.want)
		}
	}
}

func TestParseConfigList(t *testing.T) {
	out := []byte("local\x00core.bare\nfalse\x00local\x00filter.x.clean\ncat\x00command\x00credential.helper\n\x00local\x00some.flag\x00")
	got, err := parseConfigList(out)
	if err != nil {
		t.Fatal(err)
	}
	want := []configEntry{
		{"local", "core.bare", "false"},
		{"local", "filter.x.clean", "cat"},
		{"command", "credential.helper", ""},
		{"local", "some.flag", ""},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseConfigList = %+v, want %+v", got, want)
	}
	for _, bad := range []string{
		"local\x00core.bare\nfalse",              // not NUL-terminated
		"local\x00core.bare\nfalse\x00local\x00", // odd fields
		"weird\x00core.bare\nfalse\x00",          // unknown scope
		"local\x00\nfalse\x00",                   // empty key
	} {
		if _, err := parseConfigList([]byte(bad)); err == nil {
			t.Errorf("parseConfigList(%q) parsed", bad)
		}
	}
}

func TestParseRefs(t *testing.T) {
	a := strings.Repeat("a", 40)
	b := strings.Repeat("b", 64)
	got, err := parseRefs([]byte(a + "\x00refs/heads/main\x00\n" + b + "\x00refs/tags/v1\x00\n" +
		a + "\x00refs/heads/feature\x00refs/remotes/origin/feature\x00\n" + a + "\x00refs/heads/local\x00\x00\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := []ref{
		{OID: a, Name: "refs/heads/main"},
		{OID: b, Name: "refs/tags/v1"},
		{OID: a, Name: "refs/heads/feature", Upstream: "refs/remotes/origin/feature"},
		{OID: a, Name: "refs/heads/local"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseRefs = %+v, want %+v", got, want)
	}
	for _, bad := range []string{
		a + "\x00refs/heads/main\n",              // no terminator
		"xyz\x00refs/heads/main\x00\n",           // not an object id
		a + "\x00HEAD\x00\n",                     // not under refs/
		a + "refs/heads/main\x00\n",              // no separator
		a + "\x00refs/heads/a\nb\x00\n",          // a newline in the name
		a + "\x00refs/heads/a\x00origin/a\x00\n", // an upstream not under refs/
	} {
		if _, err := parseRefs([]byte(bad)); err == nil {
			t.Errorf("parseRefs(%q) parsed", bad)
		}
	}
}

func TestParseStatus(t *testing.T) {
	out := "1 .M N... 100644 100644 100644 " + strings.Repeat("a", 40) + " " + strings.Repeat("a", 40) + " src/a b.go\x00" +
		"2 R. N... 100644 100644 100644 " + strings.Repeat("a", 40) + " " + strings.Repeat("a", 40) + " R100 new.go\x00old.go\x00" +
		"? notes\ntxt\x00"
	got, err := parseStatus([]byte(out))
	if err != nil {
		t.Fatal(err)
	}
	one := "100644 " + strings.Repeat("a", 40)
	want := []statusEntry{{Kind: "changed", Path: "src/a b.go", XY: ".M", Index: one}, {Kind: "renamed", Path: "new.go", Index: one}, {Kind: "untracked", Path: "notes\ntxt"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseStatus = %+v, want %+v", got, want)
	}
	for _, bad := range []string{
		"? notes.txt",                         // no terminator
		"x notes.txt\x00",                     // unknown kind
		"1 .M N...\x00",                       // too few fields
		"2 R. N... 1 1 1 a a R100 new.go\x00", // rename with no original
	} {
		if _, err := parseStatus([]byte(bad)); err == nil {
			t.Errorf("parseStatus(%q) parsed", bad)
		}
	}
}

// The index's own mode and id are kept, not HEAD's or the work tree's, and an
// unmerged path has three of each. A record without them can't be compared
// later, so it's an error.
func TestParseStatusReadsWhatTheIndexHolds(t *testing.T) {
	a, b, c, long := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40), strings.Repeat("d", 64)
	for rec, want := range map[string]string{
		"1 M. N... 100644 100755 100600 " + a + " " + b + " f":                          "100755 " + b,
		"1 A. N... 000000 100644 100644 " + strings.Repeat("0", 64) + " " + long + " f": "100644 " + long,
		"2 R. N... 100644 100755 100600 " + a + " " + b + " R90 f\x00old":               "100755 " + b,
		"u UU N... 100644 100755 120000 100600 " + a + " " + b + " " + c + " f":         "100644 100755 120000 " + a + " " + b + " " + c,
		"? f": "",
	} {
		got, err := parseStatus([]byte(rec + "\x00"))
		if err != nil || len(got) != 1 || got[0].Path != "f" || got[0].Index != want {
			t.Errorf("parseStatus(%q) = %+v, %v; want index %q", rec, got, err, want)
		}
	}
	for _, rec := range []string{
		"1 M. N... 100644 100644 100644 " + a + " ? f",
		"1 M. N... 100644 100644 100644 " + a + " " + b[1:] + " f",
		"1 M. N... 100644 ? 100644 " + a + " " + b + " f",
		"2 R. N... 100644 100644 100644 " + a + " ? R90 f\x00old",
		"u UU N... 100644 100644 100644 100644 " + a + " " + b + " ? f",
	} {
		if got, err := parseStatus([]byte(rec + "\x00")); err == nil {
			t.Errorf("parseStatus(%q) = %+v; want an error", rec, got)
		}
	}
}

func TestParseLsRemote(t *testing.T) {
	a, b := strings.Repeat("a", 40), strings.Repeat("b", 40)
	got, err := parseLsRemote([]byte(a + "\tHEAD\n" + b + "\trefs/tags/v1^{}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !got[a] || !got[b] || len(got) != 2 {
		t.Fatalf("parseLsRemote = %v", got)
	}
	if _, err := parseLsRemote([]byte("garbage\n")); err == nil {
		t.Error("parseLsRemote parsed garbage")
	}
}
