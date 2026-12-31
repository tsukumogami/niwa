package gate

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/shellops"
)

// decideTakes is decideHookLine with TakeWrites and TreeWrites, as the hook
// adds them.
func decideTakes(cmd, shell, dir string, env PathEnv, b Binding) Verdict {
	o := Floor().ShellopsOptions()
	o.Cwd, o.Shell, o.Home, o.HomeOf = dir, shell, env.Home, LookupHome
	r := ClassifyLine(cmd, o)
	env.Cwd = dir
	ws := append(append([]shellops.WriteTarget{}, r.Writes...), LineGlobWrites(r)...)
	ops := append([]shellops.Operation{}, r.Operations...)
	ops = append(ops, ResolveWrites(ws, func() ([]shellops.LiftTarget, string) { return shellops.LiftLine(cmd, r) }, env)...)
	ops = append(ops, ResolveRefs(r.Refs)...)
	ops = append(ops, LineDirWrites(cmd, o, r, ws, env, time.Minute)...)
	ops = append(ops, UnknownNameWrites(cmd, o, r, env, time.Minute)...)
	ops = append(ops, TakeWrites(cmd, o, r, env, time.Minute)...)
	ops = append(ops, TreeWrites(r, ops, env, time.Minute)...)
	return Decide(Input{Operations: ops, Commands: r.Commands, Instance: env.Instance, Text: cmd}, Floor(), binder(b), "default")
}

// takesFixture is protectFixture with three repositories in the instance:
// held, with a protected file at its top and folders without one; plain, with
// nothing protected; and outer, with another repository inside an ignored
// folder.
func takesFixture(t *testing.T) (PathEnv, string) {
	t.Helper()
	env, inst := protectFixture(t)
	for _, f := range []string{
		"held/.git/HEAD", "held/.claude/settings.json", "held/main.go", "held/build/out.o", "held/sub/.mcp.json", "held/sub/other/x", "held/far/deep/.claude/x",
		"plain/.git/HEAD", "plain/build/out.o", "plain/main.go", "plain/web/app.log",
		"outer/.git/HEAD", "outer/dist/inner/.git/HEAD", "outer/dist/inner/.git/objects/x", "outer/dist/inner/.git/refs/x", "outer/dist/inner/.claude/settings.json", "outer/dist/x",
	} {
		writeFile(t, filepath.Join(inst, f), "{}\n")
	}
	return env, inst
}

// When reading the commands panics, before or after it comes to one, a line
// that may have one is refused and any other passes. A refusal found in
// another reading of the line stands.
func TestTakesFailed(t *testing.T) {
	env, inst := takesFixture(t)
	env.Cwd = filepath.Join(inst, "held")
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	reason := func(line string, res shellops.Result, ops []shellops.Operation) string {
		return Decide(Input{Operations: ops, Commands: res.Commands, Instance: inst, Text: line}, Floor(), binder(b), "default").Reason
	}
	// other and tool are git under two more names, and mk is another program.
	bin := t.TempDir()
	writeFile(t, filepath.Join(bin, "git"), "#!/bin/sh\n")
	writeFile(t, filepath.Join(bin, "mk"), "#!/bin/sh\n")
	for _, p := range []string{"git", "mk"} {
		if err := os.Chmod(filepath.Join(bin, p), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("git", filepath.Join(bin, "other")); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(bin, "git"), filepath.Join(bin, "tool")); err != nil {
		t.Fatal(err)
	}
	for _, shell := range sedWriteShells {
		o := Floor().ShellopsOptions()
		o.Cwd, o.Shell, o.Home, o.HomeOf = env.Cwd, shell, env.Home, LookupHome
		o.Identify = shellops.NewFileIdentify(bin, env.Cwd)
		planted := o
		planted.HomeOf = func(string) (string, bool) { panic("planted") }
		for _, tc := range []struct {
			cmd    string
			refuse bool
		}{
			{`git clean -fdx`, true},
			{`git clean -fdx build`, true},
			{`git stash --all`, true},
			{`g"it" cl"ean" -fdx`, true},
			{`f() { git clean -fdx; }; f`, true},
			{`for o in -fdx; do git clean $o; done`, true},
			{`sh -c 'git stash -a'`, true},
			{`GIT clean -fdx`, true},
			{`Git stash --all`, true},
			{`/usr/bin/GIT clean -fdx`, true},
			{`for o in -fdx; do GIT clean $o; done`, true},
			{"for o in -fdx; do gi\\\nt clean $o; done", true},
			{`other clean -fdx`, true},
			{`tool stash -a`, true},
			{bin + `/tool clean -fdx`, true},
			{`env other clean -fdx`, true},
			{`f() { other clean -fdx; }; f`, true},
			{`for o in -fdx; do tool clean $o; done`, true},
			{`GIT status`, false},
			{`GIT clean -fd`, false},
			{`other clean -fd`, false},
			{`tool status; make clean`, false},
			{`make clean -x`, false},
			{`mk clean -fdx`, false},
			{`for o in -fdx; do mk clean $o; done`, false},
			{`git clean -fd`, false},
			{`git stash -u && git stash pop`, false},
			{`make clean`, false},
			{`f() { make clean; }; f`, false},
			{`for d in a b; do make -C $d clean; done`, false},
			{`git status`, false},
		} {
			for _, line := range []string{`ls ~planted; ` + tc.cmd, tc.cmd + `; ls ~planted`} {
				res := ClassifyLine(line, o)
				ops := TakeWrites(line, planted, res, env, time.Minute)
				switch {
				case !tc.refuse && len(ops) != 0:
					t.Errorf("%s: %q: %v, want none", shell, line, ops)
				case tc.refuse && (len(ops) != 1 || reason(line, res, ops) != reasonLineFailed):
					t.Errorf("%s: %q: %v (%s), want one refusal (%s)", shell, line, ops, reason(line, res, ops), reasonLineFailed)
				}
			}
		}
	}

	// The line's first reading panics too: only a command come to before that
	// adds a refusal.
	for line, want := range map[string]int{
		`git clean -fdx; ls ~planted`: 1,
		`git clean -fd; ls ~planted`:  0,
		`ls ~planted; git clean -fdx`: 0,
	} {
		o := Floor().ShellopsOptions()
		o.Cwd, o.Shell, o.Home = env.Cwd, "/bin/zsh", env.Home
		o.HomeOf = func(string) (string, bool) { panic("planted") }
		res := ClassifyLine(line, o)
		if ops := TakeWrites(line, o, res, env, time.Minute); !shellops.Unread(res) || len(ops) != want {
			t.Errorf("%q, read by none: %v, want %d refusals", line, ops, want)
		}
	}

	// The second of two readings panics.
	const line = `git clean -fdx; ls main^x ~planted`
	o := Floor().ShellopsOptions()
	calls := 0
	o.Cwd, o.Shell, o.Home = env.Cwd, "/bin/zsh", env.Home
	o.HomeOf = func(string) (string, bool) { calls++; return "", false }
	res := ClassifyLine(line, o)
	if matches, _ := ResolvePatternWords(res.PatternWords); len(matches) == 0 {
		t.Fatalf("%q isn't read twice", line)
	}
	calls = 0
	shellops.ClassifyTakes(line, o)
	left := calls
	o.HomeOf = func(string) (string, bool) {
		if left--; left < 0 {
			panic("planted")
		}
		return "", false
	}
	ops := TakeWrites(line, o, res, env, time.Minute)
	if left >= 0 || len(ops) != 1 || ops[0].Reason != ReasonTakes {
		t.Errorf("%q: %v with %d calls left, want the first reading's refusal", line, ops, left)
	}
}

// Taking ignored files along is judged by what the folder holds.
func TestTakesIgnoredFiles(t *testing.T) {
	env, inst := takesFixture(t)
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	for _, tc := range []struct{ dir, cmd, want string }{
		// The options, in the spellings git takes.
		{"held", "git clean -fdx", VerdictDeny},
		{"held", "git clean -fdX", VerdictDeny},
		{"held", "git clean -xdf", VerdictDeny},
		{"held", "git clean -f -d -x", VerdictDeny},
		{"held", "git clean -x --force -d", VerdictDeny},
		{"held", "git clean -dx", VerdictDeny},
		{"held", "git clean -fdx -e .claude", VerdictDeny},
		{"held", "git clean -fdxe .claude", VerdictDeny},
		{"held", "git clean -fdx --exclude=.claude", VerdictDeny},
		{"held", "git -c clean.requireForce=false clean -dx", VerdictDeny},
		{"held", "git stash --all", VerdictDeny},
		{"held", "git stash -a", VerdictDeny},
		{"held", "git stash --al", VerdictDeny},
		{"held", "git stash push --all", VerdictDeny},
		{"held", "git stash push -a -m wip", VerdictDeny},
		{"held", "git stash push -ua", VerdictDeny},
		{"held", "git stash save --all wip", VerdictDeny},
		{"held", "sudo git clean -fdx", VerdictDeny},
		{"held", "sh -c 'git clean -fdx'", VerdictDeny},
		// What leaves ignored files where they are.
		{"held", "git clean -fd", VerdictNone},
		{"held", "git clean -fdxn", VerdictNone},
		{"held", "git clean --dry-run -fdx", VerdictNone},
		{"held", "git clean -fde x", VerdictNone},
		{"held", "git clean -fd -e x", VerdictNone},
		{"held", "git stash", VerdictNone},
		{"held", "git stash -u", VerdictNone},
		{"held", "git stash push -um all", VerdictNone},
		{"held", "git stash push -m --all", VerdictNone},
		{"held", "git stash list --all", VerdictNone},
		{"held", "git stash pop", VerdictNone},
		// Which folder it covers.
		{"held", "git clean -fdx build", VerdictNone},
		{"held", "git clean -fdx -- build main.go", VerdictNone},
		{"held", "git clean -fdx sub", VerdictDeny},
		{"held", "git clean -fdx build sub", VerdictDeny},
		{"held", "git clean -fdx sub/other", VerdictNone},
		{"held", "git clean -fdx .claude", VerdictDeny},
		{"held", "git clean -fdx .niwa", VerdictNone},
		{"held", "git clean -fdx missing", VerdictNone},
		{"held", "git clean -fdx .", VerdictDeny},
		{"held/build", "git clean -fdx", VerdictNone},
		{"held/build", "git clean -fdx ..", VerdictDeny},
		{"held/build", "git clean -fdx :/", VerdictDeny},
		{"held/build", "git clean -fdx :/build", VerdictNone},
		{"held/build", "git clean -fdx ':(top)*.o'", VerdictDeny},
		{"held/build", "git stash --all", VerdictDeny},
		{"held", "git stash push --all -- build", VerdictNone},
		{"held", "git stash push --all -- sub", VerdictDeny},
		{"held", "git stash push --all build", VerdictNone},
		{"held/build", "git stash push --all -- .", VerdictNone},
		{"held", "cd build && git clean -fdx", VerdictNone},
		{".", "cd held && git clean -fdx", VerdictDeny},
		{".", "git -C held clean -fdx", VerdictDeny},
		{".", "git -C held -C build clean -fdx", VerdictNone},
		{".", "git -C held/build -C .. clean -fdx", VerdictDeny},
		{".", "git -C plain clean -fdx", VerdictNone},
		// A pattern counts as the folder before its first special character.
		{"held", "git clean -fdx 'build/*'", VerdictNone},
		{"held", "git clean -fdx '*.log'", VerdictDeny},
		{"held", "git clean -fdx *.log", VerdictDeny},
		{"held", "git clean -fdx build/*", VerdictNone},
		{"held", "git clean -fdx ':!.claude'", VerdictDeny},
		{"plain", "git clean -fdx '*.log'", VerdictNone},
		// Nothing protected, or no repository.
		{"plain", "git clean -fdx", VerdictNone},
		{"plain", "git clean -ffdx", VerdictNone},
		{"plain", "git stash --all", VerdictNone},
		{"plain/web", "git stash --all", VerdictNone},
		{".", "git clean -fdx", VerdictNone},
		// A repository inside goes only with two -f, and never with a stash.
		{"outer", "git clean -fdx", VerdictNone},
		{"outer", "git clean -fdx dist/inner", VerdictNone},
		{"outer", "git clean -ffdx", VerdictDeny},
		{"outer", "git clean -fdx -f", VerdictDeny},
		{"outer", "git clean -ffdX", VerdictDeny},
		{"outer", "git stash --all", VerdictNone},
	} {
		for _, shell := range inPlaceShells {
			v := decideTakes(tc.cmd, shell, filepath.Join(inst, tc.dir), env, b)
			wantVerdict(t, shell+" in "+tc.dir+": "+tc.cmd, v, tc.want)
			if v.Verdict == VerdictDeny && !strings.Contains(v.Reason, "name only files or folders without it") {
				t.Errorf("%s in %s: reason %q", tc.cmd, tc.dir, v.Reason)
			}
		}
	}
}

// The folder is the one the line's own text leads to: a variable it sets, a
// loop over names written out, a function's argument. Where only a function
// hides it, the line's own folders are looked at; where the line moves to one
// known only at run time, none is.
func TestTakesFolderOfTheLine(t *testing.T) {
	env, inst := takesFixture(t)
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	for _, tc := range []struct{ dir, cmd, want string }{
		{".", "d=held; cd $d && git clean -fdx", VerdictDeny},
		{".", `d=held; git -C "$d" clean -fdx`, VerdictDeny},
		{".", `d=plain; cd "$d" && git clean -fdx`, VerdictNone},
		{"held", `d=sub; git clean -fdx "$d"`, VerdictDeny},
		{"held", `d=build; git clean -fdx "$d"`, VerdictNone},
		{".", `for r in plain held; do git -C "$r" clean -fdx; done`, VerdictDeny},
		{".", `for r in plain held; do (cd "$r" && git clean -fdx); done`, VerdictDeny},
		{".", `for r in plain outer; do git -C "$r" clean -fdx; done`, VerdictNone},
		{".", `for r in plain outer; do (cd "$r" && git clean -fdx); done`, VerdictNone},
		{"held", `for d in build sub; do git clean -fdx "$d"; done`, VerdictDeny},
		{"held", `for d in build sub/other; do git clean -fdx "$d"; done`, VerdictNone},
		{".", `for r in plain held; do git -C "$r" stash --all; done`, VerdictDeny},

		{"held", "f() { git clean -fdx; }; f", VerdictDeny},
		{"plain", "f() { git clean -fdx; }; f", VerdictNone},
		{".", "f() { cd held; git clean -fdx; }; f", VerdictDeny},
		{".", "f() { cd plain; git clean -fdx; }; f", VerdictNone},
		{"held", "f() { git stash --all; }; f", VerdictDeny},
		{"held", `f() { git clean -fdx "$1"; }; f sub`, VerdictDeny},
		{"held", `f() { git clean -fdx "$1"; }; f build`, VerdictNone},
		{"held", "f() { echo x; }; f; git clean -fdx", VerdictDeny},

		{"held", `cd "$(mktemp -d)" && git clean -fdx`, VerdictNone},
		{"held", `cd "$X" && git clean -fdx`, VerdictNone},
		{"held", `cd "$X" && git stash --all`, VerdictNone},
		{"held", `git -C "$X" clean -fdx`, VerdictNone},
		{"held", `git -C "$(mktemp -d)" stash --all`, VerdictNone},
		{"held", `git clean -fdx "$X"`, VerdictNone},
		{".", `git -C "$X" -C "` + filepath.Join(inst, "held") + `" clean -fdx`, VerdictDeny},
		{".", `git -C "$PWD/held" clean -fdx`, VerdictDeny},
		{".", `git -C "$PWD/plain" clean -fdx`, VerdictNone},
		{"held", "f() { git -C ../plain clean -fdx; }; f", VerdictNone},
		{"plain", "f() { git -C ../held clean -fdx; }; f", VerdictDeny},
	} {
		for _, shell := range inPlaceShells {
			v := decideTakes(tc.cmd, shell, filepath.Join(inst, tc.dir), env, b)
			wantVerdict(t, shell+" in "+tc.dir+": "+tc.cmd, v, tc.want)
		}
	}
}

// A worktree is looked at from its own top folder, and its .git file isn't
// among what goes. A link counts by its own name and isn't followed.
func TestTakesWorktreesAndLinks(t *testing.T) {
	env, inst := takesFixture(t)
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	for _, f := range []string{"free/.git", "free/build/x", "full/.git", "full/build/x", "full/.niwa/x"} {
		writeFile(t, filepath.Join(inst, ".niwa", "worktrees", f), "gitdir: elsewhere\n")
	}
	link := func(to, at string) {
		if err := os.Symlink(to, filepath.Join(inst, at)); err != nil {
			t.Fatal(err)
		}
	}
	for _, r := range []string{"named", "leads"} {
		writeFile(t, filepath.Join(inst, r, ".git", "HEAD"), "x\n")
	}
	link("../plain", "named/.claude")
	link("../held", "leads/other")
	link("held", "linked")
	for _, tc := range []struct{ dir, cmd, want string }{
		{".niwa/worktrees/free", "git clean -fdx", VerdictNone},
		{".niwa/worktrees/free", "git stash --all", VerdictNone},
		{".niwa/worktrees/free/build", "git stash --all", VerdictNone},
		{".niwa/worktrees/full", "git clean -fdx", VerdictDeny},
		{".niwa/worktrees/full", "git clean -fdx build", VerdictNone},
		{".niwa/worktrees/full/build", "git stash --all", VerdictDeny},
		{"named", "git clean -fdx", VerdictDeny},
		{"named", "git clean -fdx .claude", VerdictDeny},
		{"leads", "git clean -fdx", VerdictNone},
		{"leads", "git clean -fdx other", VerdictNone},
		{"linked", "git clean -fdx", VerdictDeny},
		{"linked/build", "git clean -fdx", VerdictNone},
	} {
		v := decideTakes(tc.cmd, "/bin/bash", filepath.Join(inst, tc.dir), env, b)
		wantVerdict(t, tc.dir+": "+tc.cmd, v, tc.want)
	}
}

// niwa's own places from the gate's list count wherever they are.
func TestTakesListedPlaces(t *testing.T) {
	env, _ := takesFixture(t)
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	writeFile(t, filepath.Join(env.Home, ".git", "HEAD"), "x\n")
	v := decideTakes("git clean -fdx .config", "/bin/bash", env.Home, env, b)
	wantVerdict(t, "the home's configuration", v, VerdictDeny, ".config")
	v = decideTakes("git clean -fdx .config/other", "/bin/bash", env.Home, env, b)
	wantVerdict(t, "another program's configuration", v, VerdictNone)
}

// The look ends at its bounds and at a folder it can't read, and the line is
// then refused with a reason of its own.
func TestTakesBounds(t *testing.T) {
	env, inst := takesFixture(t)
	env.Cwd = filepath.Join(inst, "plain")
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	for i := range 40 {
		writeFile(t, filepath.Join(env.Cwd, "many", fmt.Sprint(i)), "x")
	}
	old := maxTakeEntries
	defer func() { maxTakeEntries = old }()
	maxTakeEntries = 30
	v := decideTakes("git clean -fdx", "/bin/bash", env.Cwd, env, b)
	wantVerdict(t, "too many entries", v, VerdictDeny, "too large to check", "name the files or folders to remove")
	wantVerdict(t, "a smaller folder", decideTakes("git clean -fdx build", "/bin/bash", env.Cwd, env, b), VerdictNone)
	maxTakeEntries = old

	o := Floor().ShellopsOptions()
	o.Cwd = env.Cwd
	r := ClassifyLine("git stash --all", o)
	if ops := TakeWrites("git stash --all", o, r, env, -time.Second); len(ops) == 0 {
		t.Error("out of time: no refusal")
	}
	// Out of time before the reading comes to the command.
	for cmd, want := range map[string]bool{
		"git clean -fdx": true, "git -C sub clean -d -X": true, "git stash -a": true, "git stash push --all": true, "env A=b git clean -fdx build": true,
		"git clean -fd": false, "git stash -u": false, "echo clean -x": false, "make clean": false,
	} {
		r := ClassifyLine(cmd, o)
		for range 50 {
			if got := len(TakeWrites(cmd, o, r, env, 0)) > 0; got != want {
				t.Fatalf("%s, out of time: refused %v, want %v", cmd, got, want)
			}
		}
	}
	// Files named one by one pass, and are refused once the time is over.
	many := "git clean -fdx"
	for i := range 40 {
		many += fmt.Sprintf(" many/%d", i)
	}
	r = ClassifyLine(many, o)
	if ops := TakeWrites(many, o, r, env, time.Minute); len(ops) != 0 {
		t.Errorf("files named one by one: %v", ops)
	}
	if ops := TakeWrites(many, o, r, env, 0); len(ops) != 1 || ops[0].Reason != ReasonTakesMany {
		t.Errorf("files named one by one, out of time: %v", ops)
	}
	// The same folder again costs nothing more.
	maxTakeEntries = 60
	v = decideTakes("git clean -fdx; git stash --all; git clean -fdx '*.log' '*.tmp'", "/bin/bash", env.Cwd, env, b)
	wantVerdict(t, "the same folder again", v, VerdictNone)
	maxTakeEntries = old

	if os.Geteuid() != 0 {
		shut := filepath.Join(env.Cwd, "web")
		if err := os.Chmod(shut, 0); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(shut, 0o755)
		v = decideTakes("git clean -fdx", "/bin/bash", env.Cwd, env, b)
		wantVerdict(t, "a folder it can't read", v, VerdictDeny, "can't be read")
	}
}

// Both reasons fit in MaxReason with the longest path shown.
func TestTakesReasonLength(t *testing.T) {
	for _, why := range []string{reasonTakes, reasonTakesUnread, reasonTakesMany} {
		if n := len(withPath(why, strings.Repeat("d", shownHead+3+shownTail))); n > MaxReason {
			t.Errorf("%d bytes, over %d: %s", n, MaxReason, why)
		}
	}
}

// The other commands on a line are judged as they are without a git clean or
// git stash beside them, however many folders those name.
func TestTakesLeaveOtherCommands(t *testing.T) {
	env, inst := takesFixture(t)
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	dirs := func(from, n int) string {
		var s strings.Builder
		for i := range n {
			fmt.Fprintf(&s, " d%d", from+i)
		}
		return s.String()
	}
	for _, cmd := range []string{
		"for d in" + dirs(0, 200) + `; do rm -rf "$d/.claude"; git clean -fdx "$d"; done`,
		"for d in" + dirs(0, 200) + `; do rm -rf "$d/.claude"; git -C "$d" stash --all; done`,
		"for d in" + dirs(0, 200) + `; do (cd "$d" && git clean -fdx); rm -rf "$d/.claude"; done`,
		"for d in" + dirs(0, 200) + `; do git -C "$d" clean -fdx; done; for d in` + dirs(200, 100) + `; do rm -rf "$d/.claude"; done`,
		"for d in" + dirs(0, 100) + `; do git -C "$d" clean -fdx; git -C "$d" stash -a; cp x "$d/.mcp.json"; done`,
	} {
		for _, shell := range inPlaceShells {
			// Without the reading of the git commands: the line's others alone.
			wantVerdict(t, shell+": "+cmd[len(cmd)-90:], decideHookLine(cmd, shell, inst, env, b), VerdictDeny)
		}
	}
	body := strings.Repeat("echo one two three four five; ", 40)
	call := "f() { " + body + `git clean -fdx "$1"; }; f ` + strings.Join(strings.Fields(dirs(0, 300)), "; f ")
	for _, shell := range inPlaceShells {
		wantVerdict(t, shell+": a function called many times", decideHookLine(call, shell, inst, env, b), VerdictNone)
	}
}

// Past the loop limit the git command itself is refused, and the message says
// to name fewer folders.
func TestTakesTooManyFolders(t *testing.T) {
	env, inst := takesFixture(t)
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	var dirs strings.Builder
	for i := range shellops.MaxLoopNames - 1 {
		fmt.Fprintf(&dirs, " d%d", i)
	}
	for _, shell := range inPlaceShells {
		for _, body := range []string{`git clean -fdx "$d"`, `git -C "$d" clean -fdx`} {
			line := func(more string) string { return "for d in" + dirs.String() + more + "; do " + body + "; done" }
			wantVerdict(t, shell+": at the limit, "+body, decideTakes(line(" plain"), shell, inst, env, b), VerdictNone)
			wantVerdict(t, shell+": past it, "+body, decideTakes(line(" plain outer"), shell, inst, env, b), VerdictDeny, "name fewer in each command")
		}
	}
}

// A folder named by itself is judged as rm -rf of it is; without a name, or
// with a pattern, the whole folder is looked through.
func TestTakesNamedFolderAsRemoval(t *testing.T) {
	env, inst := takesFixture(t)
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	held := filepath.Join(inst, "held")
	for _, tc := range []struct{ folder, want string }{
		{"far", VerdictNone}, // .claude two folders down
		{"far/deep", VerdictDeny},
		{"sub", VerdictDeny},
		{"build", VerdictNone},
		{".claude", VerdictDeny},
	} {
		for _, cmd := range []string{"rm -rf ", "git clean -fdx ", "git stash push --all -- "} {
			wantVerdict(t, cmd+tc.folder, decideTakes(cmd+tc.folder, "/bin/bash", held, env, b), tc.want)
		}
	}
	for _, cmd := range []string{"cd far && git clean -fdx", "cd far && git clean -fdx .", "git clean -fdx 'far/*'", "git clean -fdx far/*"} {
		wantVerdict(t, cmd, decideTakes(cmd, "/bin/bash", held, env, b), VerdictDeny)
	}
}

// A repository that is a protected folder itself is refused as a whole; a
// worktree isn't one for lying under .niwa.
func TestTakesProtectedTop(t *testing.T) {
	env, inst := takesFixture(t)
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	for _, f := range []string{"own/.niwa/.git/HEAD", "own/.niwa/hooks/x", "set/.claude/.git/HEAD", "set/.claude/notes/x", ".niwa/worktrees/free/.git", ".niwa/worktrees/free/build/x"} {
		writeFile(t, filepath.Join(inst, f), "x\n")
	}
	for _, tc := range []struct{ dir, cmd, want string }{
		{"own/.niwa", "git clean -fdx", VerdictDeny},
		{"own", "git -C .niwa stash -a", VerdictDeny},
		{"own", "git -C .niwa clean -fdx hooks", VerdictDeny},
		{"set/.claude", "git clean -fdx", VerdictDeny},
		{"set/.claude", "git stash --all", VerdictDeny},
		{".niwa/worktrees/free", "git clean -fdx", VerdictNone},
		{".niwa/worktrees/free", "git clean -ffdx", VerdictNone},
		{".niwa/worktrees/free", "git clean -fdx build", VerdictNone},
		{".niwa/worktrees/free/build", "git clean -fdx", VerdictNone},
		{".niwa/worktrees/free/build", "git stash --all", VerdictNone},
		{".", "git -C .niwa/worktrees/free clean -fdx", VerdictNone},
	} {
		wantVerdict(t, tc.dir+": "+tc.cmd, decideTakes(tc.cmd, "/bin/bash", filepath.Join(inst, tc.dir), env, b), tc.want)
	}
}

// A folder with a .git is passed over where git takes it for a repository, and
// looked at like any other where git doesn't. Each is laid out as git leaves it.
func TestTakesNestedRepository(t *testing.T) {
	env, inst := takesFixture(t)
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	top := filepath.Join(inst, "nest")
	repo := func(dir string) {
		for _, f := range []string{"HEAD", "objects/x", "refs/x"} {
			writeFile(t, filepath.Join(dir, f), "ref: refs/heads/main\n")
		}
	}
	repo(filepath.Join(top, ".git"))
	repo(filepath.Join(top, ".git/modules/lib"))
	writeFile(t, filepath.Join(top, ".git/worktrees/wt/HEAD"), "ref: refs/heads/wt\n")
	writeFile(t, filepath.Join(top, ".git/worktrees/wt/commondir"), "../..\n")
	for _, f := range []string{"no-refs/HEAD", "no-refs/objects/x", "no-objects/HEAD", "no-objects/refs/x"} {
		writeFile(t, filepath.Join(top, ".git", f), "ref: refs/heads/main\n")
	}
	for _, tc := range []struct {
		name, git string
		shut      bool
		want      string
	}{
		{name: "worktree", git: "gitdir: " + top + "/.git/worktrees/wt\n", want: VerdictNone},
		{name: "submodule", git: "gitdir: ../../.git/modules/lib\n", want: VerdictNone},
		{name: "pruned worktree", git: "gitdir: " + top + "/.git/worktrees/gone\n", want: VerdictDeny},
		{name: "worktree of a repository that moved", git: "gitdir: " + inst + "/moved/.git/worktrees/wt\n", want: VerdictDeny},
		{name: "submodule path read from the wrong folder", git: "gitdir: .git/modules/lib\n", want: VerdictDeny},
		{name: "no gitdir line", git: "hello\n", want: VerdictDeny},
		{name: "a path without gitdir before it", git: top + "/.git/worktrees/wt\n", want: VerdictDeny},
		{name: "gitdir without the space git wants", git: "gitdir:" + top + "/.git/worktrees/wt\n", want: VerdictDeny},
		{name: "a git directory without refs", git: "gitdir: " + top + "/.git/no-refs\n", want: VerdictDeny},
		{name: "a git directory without objects", git: "gitdir: " + top + "/.git/no-objects\n", want: VerdictDeny},
		{name: "a file that can't be read", git: "gitdir: x\n", shut: true, want: VerdictNone},
	} {
		if tc.shut && os.Geteuid() == 0 {
			continue
		}
		in := filepath.Join(top, "libs", "in")
		if err := os.RemoveAll(in); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(in, ".claude", "x"), "x\n")
		writeFile(t, filepath.Join(in, ".git"), tc.git)
		if tc.shut {
			if err := os.Chmod(filepath.Join(in, ".git"), 0); err != nil {
				t.Fatal(err)
			}
		}
		for _, cmd := range []string{
			"git clean -fdx", "git clean -fdx libs", "git clean -fdx libs/in", "git clean -fdx libs/in/.claude", "git clean -fdx 'libs/*'",
			"git stash --all", "git stash push -a -- libs/in",
		} {
			want := tc.want
			if cmd == "git clean -fdx libs" && want == VerdictDeny {
				// As rm -rf libs, which looks one folder down.
				want = decideTakes("rm -rf libs", "/bin/bash", top, env, b).Verdict
			}
			wantVerdict(t, tc.name+": "+cmd, decideTakes(cmd, "/bin/bash", top, env, b), want)
		}
		wantVerdict(t, tc.name+", two -f", decideTakes("git clean -ffdx", "/bin/bash", top, env, b), VerdictDeny)
	}
}
