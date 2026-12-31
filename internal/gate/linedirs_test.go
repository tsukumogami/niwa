package gate

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/shellops"
)

// lineDirectoryFixture is protectFixture with the files a session at an
// instance reaches by a short path: the workspace root's and the instance's
// session records, the root's launch record copies, and a repository.
func lineDirectoryFixture(t *testing.T) (PathEnv, string) {
	t.Helper()
	env, inst := protectFixture(t)
	root := env.WorkspaceRoot
	for _, p := range []string{
		filepath.Join(root, ".niwa", "root-session.json"),
		filepath.Join(root, ".niwa-lineage-authority", "a.json"),
		filepath.Join(root, ".niwa-lineage", "b.json"),
		filepath.Join(root, ".niwa-launch", "c.json"),
		filepath.Join(root, ".claude", "settings.json"),
		filepath.Join(inst, ".niwa", "root-session.json"),
		filepath.Join(inst, ".niwa", "instance.json"),
		filepath.Join(inst, ".mcp.json"),
		filepath.Join(inst, "repo", ".git", "config"),
		filepath.Join(inst, "repo", ".git", "hooks", "pre-commit"),
		filepath.Join(inst, "repo", "build", "a.o"),
		filepath.Join(inst, "docs", "notes.md"),
	} {
		writeFile(t, p, "{}\n")
	}
	return env, inst
}

// lineDirectoryPlaces are the ways to write a command where the directory it
// runs in isn't known, each with %s for the command.
var lineDirectoryPlaces = []string{
	`f() { %s; }; f`,
	`f() { %s; }`,
	`f() { %s; }; f a`,
	`f() ( %s ); f`,
	`function f { %s; }; f`,
	`g() { f() { %s; }; f; }; g`,
	`f() { %s; }; g() { f; }; g`,
	`f() { if x; then %s; fi; }; f`,
	`f() { cd "$X"; %s; }; f`,
	`f() { :; }; f; %s`,
	`cd "$X"; %s`,
	`cd "$X" && %s`,
	`. ./x.sh; %s`,
	`cd docs && cd "$OLDPWD"; %s`,
	`trap '%s' EXIT`,
}

// decideLineDirs decides cmd as the gate does, without LineDirWrites (first)
// and with it (both), run in dir. It fails the test when the second is less
// strict than the first, or changes the rule or reason of a refusal, so every
// line these tests decide checks that too.
func decideLineDirs(t *testing.T, cmd, shell, dir string, env PathEnv, b Binding) (first, both Verdict) {
	without, with := readLineDirs(cmd, shell, dir, env)
	return decideReadDirs(t, shell, without, with, b)
}

// readLineDirs reads cmd, run in dir, without LineDirWrites and with it. What
// it finds is the same for each session.
func readLineDirs(cmd, shell, dir string, env PathEnv) (without, with Input) {
	o := Floor().ShellopsOptions()
	o.Cwd, o.Shell, o.Home, o.HomeOf = dir, shell, env.Home, LookupHome
	r := shellops.Classify(cmd, o)
	env.Cwd = dir
	ws := append(append([]shellops.WriteTarget{}, r.Writes...), LineGlobWrites(r)...)
	ops := append([]shellops.Operation{}, r.Operations...)
	ops = append(ops, ResolveWrites(ws, func() ([]shellops.LiftTarget, string) { return shellops.LiftLine(cmd, r) }, env)...)
	ops = append(ops, ResolveRefs(r.Refs)...)
	without = Input{Operations: ops, Commands: r.Commands, Instance: env.Instance, Text: cmd}
	with = without
	with.Operations = slices.Concat(ops, LineDirWrites(cmd, o, r, ws, env, time.Minute))
	return without, with
}

// decideReadDirs decides the two readings readLineDirs made, with
// decideLineDirs' checks.
func decideReadDirs(t *testing.T, shell string, without, with Input, b Binding) (first, both Verdict) {
	t.Helper()
	cmd := without.Text
	first, both = decideFor(without, b), decideFor(with, b)
	rank := map[string]int{VerdictNone: 0, VerdictAsk: 1, VerdictDeny: 2}
	if rank[both.Verdict] < rank[first.Verdict] {
		t.Errorf("%s: %q is less strict after the second reading: %q, was %q", shell, cmd, both.Verdict, first.Verdict)
	}
	if first.Verdict == VerdictDeny && (both.Rule != first.Rule || both.Reason != first.Reason) {
		t.Errorf("%s: %q was refused already and gives another reason: %s (%s), was %s (%s)", shell, cmd, both.Rule, both.Reason, first.Rule, first.Reason)
	}
	return first, both
}

// sameAsPlain checks that cmd gets the verdict and rule plain gets, which has
// to be a refusal, for each session. A line refused before the second reading
// keeps the rule it had.
func sameAsPlain(t *testing.T, cmd, plain, shell, dir string, env PathEnv) {
	t.Helper()
	like := readHookLine(plain, shell, dir, env)
	without, with := readLineDirs(cmd, shell, dir, env)
	for _, s := range sedWriteSessions() {
		want := decideFor(like, s.b)
		if want.Verdict != VerdictDeny {
			t.Fatalf("%s, %s: %q gives %q, want a refusal to compare with", shell, s.name, plain, want.Verdict)
		}
		first, got := decideReadDirs(t, shell, without, with, s.b)
		if got.Verdict != want.Verdict || got.Rule != want.Rule && first.Verdict != VerdictDeny {
			t.Errorf("%s, %s: a relative path gets another answer where the directory isn't known: %q gives %q (%s), and %q gives %q (%s)", shell, s.name, cmd, got.Verdict, got.Rule, plain, want.Verdict, want.Rule)
		}
	}
}

// A relative path to a protected file gets the same answer in a function
// body, after a function call and after a directory change the walker can't
// read as it does on its own, whichever component of it is a pattern, and
// whether it stays in the instance or climbs out of it.
func TestLineDirectoryPathsJudgedAlike(t *testing.T) {
	env, inst := lineDirectoryFixture(t)
	paths := []string{
		// The workspace root's policy, session record and record copies.
		`../.niw*/workspace.toml`,
		`../.niwa/work*`,
		`../.niwa/*`,
		`../.n?wa/workspace.toml`,
		`../.[n]iwa/workspace.toml`,
		`../.*/workspace.toml`,
		`../*/workspace.toml`,
		`../.niw*/root-session.json`,
		`../.niwa/root-*`,
		`../.niw*`,
		`docs/../../.niw*/workspace.toml`,
		`../../ws/.niw*/workspace.toml`,
		`../../w*/.niwa/workspace.toml`,
		`../.niwa-lineage-auth*/a.json`,
		`../.niwa-lineage-authority/*`,
		`../.niwa-lineage-authority/[a].json`,
		`../.n*/a*.json`,
		`../.niwa-lineag*`,
		`../.niwa-lin*/b.json`,
		`../.niwa-lau*/c.json`,
		`../.claud*/settings.json`,
		// The instance's own.
		`.niw*/root-session.json`,
		`.niwa/root-*`,
		`.niw*/instance.json`,
		`.n?wa/instance.json`,
		`.niwa/inst*`,
		`.niw*`,
		`.claude/set*`,
		`.claude/settings.jso?`,
		`.claude/[s]ettings.json`,
		`.claud*/settings.json`,
		`.claude/*`,
		`./.claude/set*`,
		`docs/../.claude/set*`,
		`.*/settings.json`,
		`*/settings.json`,
		`?claude/settings.json`,
		`../inst/.claude/set*`,
		`../in*/.claude/settings.json`,
		`../*/settings.json`,
		`.claude/hook*/pre_tool_use/gate-online.sh`,
		`.claude/hooks/*/*.sh`,
		`.mcp.j*`,
		`.m*`,
		`repo/.gi*/config`,
		`repo/.git/conf*`,
		`repo/.git/hooks/*`,
		`repo/.git*`,
		`*`,
		`**`,
		`re*`,
		`"$PWD"/.claude/set*`,
	}
	for _, shell := range sedWriteShells {
		for i, p := range paths {
			for j, place := range lineDirectoryPlaces {
				if i%8 != 0 && j%5 != i%5 {
					continue // each path in some places, and some in all
				}
				cmd := "cp x " + p
				sameAsPlain(t, strings.Replace(place, "%s", cmd, 1), cmd, shell, inst, env)
			}
		}
	}
}

// Every way to write a file is judged alike there too.
func TestLineDirectoryWritersJudgedAlike(t *testing.T) {
	env, inst := lineDirectoryFixture(t)
	writers := []string{
		`rm -f %s`, `rm -rf %s`, `rmdir %s`, `unlink %s`, `mv %s /tmp/y`, `mv y %s`, `cp y %s`,
		`install y %s`, `ln -sf y %s`, `echo x | tee %s`, `truncate -s 0 %s`, `chmod 600 %s`,
		`chown u %s`, `touch %s`, `shred %s`, `sed -i s/a/b/ %s`, `perl -pi -e s/a/b/ %s`,
		`gofmt -w %s`, `echo x > %s`, `echo x >> %s`, `echo x >| %s`, `echo x &> %s`, `rsync y %s`,
		`for p in %s; do rm "$p"; done`, `sh -c "rm -f %s"`, `command rm -f %s`, `sudo rm -f %s`,
	}
	for _, shell := range sedWriteShells {
		for _, w := range writers {
			for _, p := range []string{`../.niw*/workspace.toml`, `../.niwa-lineage-auth*/a.json`, `.niw*/root-session.json`, `.claude/set*`} {
				cmd := strings.Replace(w, "%s", p, 1)
				for _, place := range []string{`f() { %s; }; f`, `f() { %s; }`, `f() { :; }; f; %s`, `cd "$X"; %s`} {
					sameAsPlain(t, strings.Replace(place, "%s", cmd, 1), cmd, shell, inst, env)
				}
			}
		}
	}
}

// A directory change in the body, before the definition or before the call
// moves the write, so the path it leads to is what is judged, whether the
// name written is a pattern or not.
func TestLineDirectoryMovesFollowed(t *testing.T) {
	env, inst := lineDirectoryFixture(t)
	for _, shell := range sedWriteShells {
		for _, p := range []struct{ cmd, plain string }{
			{`f() { cd .claude; rm -f settings.json; }; f`, `rm -f .claude/settings.json`},
			{`f() { cd .claude; rm -f set*; }; f`, `rm -f .claude/set*`},
			{`f() { cd .claud*; rm -f settings.json; }; f`, `rm -f .claude/settings.json`},
			{`f() { cd .claude && rm -f *; }; f`, `rm -f .claude/*`},
			{`f() { cd .claude/hooks; cp x new.sh; }; f`, `cp x .claude/hooks/new.sh`},
			{`f() { cd .claude; cd hooks; cp x new.sh; }; f`, `cp x .claude/hooks/new.sh`},
			{`f() { cd ./.claude/; echo x > settings.json; }; f`, `echo x > .claude/settings.json`},
			{`f() { pushd .claude; rm -f settings.json; }; f`, `rm -f .claude/settings.json`},
			{`cd "$X"; cd .niwa; rm -f instance.json`, `rm -f .niwa/instance.json`},
			{`cd .claude; f() { rm -f settings.json; }; f`, `rm -f .claude/settings.json`},
			{`cd .claude; f() { rm -f set*; }; f`, `rm -f .claude/set*`},
			{`f() { rm -f settings.json; }; cd .claude; f`, `rm -f .claude/settings.json`},
			{`f() { rm -f set*; }; cd .claude; f`, `rm -f .claude/set*`},
			{`f() { cd .claude; }; f; rm -f settings.json`, `rm -f .claude/settings.json`},
			{`f() { cd ..; cp x .niwa/work*; }; f`, `cp x ../.niwa/work*`},
			{`f() { cd ..; cd .niwa; cp x workspace.toml; }; f`, `cp x ../.niwa/workspace.toml`},
			{`f() { cd ../.niwa; cp x workspace.toml; }; f`, `cp x ../.niwa/workspace.toml`},
			{`f() { cd ../.niw*; cp x root-session.json; }; f`, `cp x ../.niwa/root-session.json`},
			{`f() { cd ../.niwa-lineage-authority; cp x a.json; }; f`, `cp x ../.niwa-lineage-authority/a.json`},
			{`f() { cd ../.niwa-lineage-auth*; cp x new; }; f`, `cp x ../.niwa-lineage-authority/new`},
			{`f() { cd ..; rm -f .claude/set*; }; cd docs; f`, `rm -f .claude/set*`},
			{`f() { cd ..; }; f; f; cp x ws/.niwa/work*`, `cp x ../../ws/.niwa/work*`},
			{`f() { cd ..; }; f; cp x */settings.json`, `cp x ../*/settings.json`},
			{`f() { rm -rf repo; }; f`, `rm -rf repo`},
			{`cd "$X"; rm -rf repo/.git`, `rm -rf repo/.git`},
		} {
			sameAsPlain(t, p.cmd, p.plain, shell, inst, env)
		}
	}
	// An anonymous function is zsh's alone.
	sameAsPlain(t, `() { cp x .claude/set*; }`, `cp x .claude/set*`, "/bin/zsh", inst, env)
	sameAsPlain(t, `() { cd .claude; cp x settings.json; }`, `cp x .claude/settings.json`, "/bin/zsh", inst, env)
	// From a repository, where the instance's and the root's files are up.
	repo := filepath.Join(inst, "repo")
	for _, shell := range sedWriteShells {
		for _, p := range []struct{ cmd, plain string }{
			{`f() { cp x ../../.niw*/workspace.toml; }; f`, `cp x ../../.niw*/workspace.toml`},
			{`f() { cp x ../../.niwa-lineage-auth*/a.json; }; f`, `cp x ../../.niwa-lineage-auth*/a.json`},
			{`f() { cp x ../.niw*/root-session.json; }; f`, `cp x ../.niw*/root-session.json`},
			{`f() { cp x ../.claude/set*; }; f`, `cp x ../.claude/set*`},
			{`f() { cd ../..; cp x */.claude/set*; }; f`, `cp x ../../*/.claude/set*`},
			{`f() { cd ..; rm -rf *; }; f`, `rm -rf ../*`},
			{`f() { rm -rf ../*; }; f`, `rm -rf ../*`},
			{`cd "$X"; rm -rf ../*`, `rm -rf ../*`},
		} {
			sameAsPlain(t, p.cmd, p.plain, shell, repo, env)
		}
	}
}

// A glob past the expansion bounds is refused there as it is on its own.
func TestLineDirectoryGlobPastBounds(t *testing.T) {
	env, inst := lineDirectoryFixture(t)
	for i := range MaxGlobMatches + 1 {
		writeFile(t, filepath.Join(inst, "docs", "many", strconv.Itoa(i)), "")
	}
	for _, shell := range sedWriteShells {
		for _, place := range lineDirectoryPlaces {
			cmd := `rm -rf docs/many/*`
			sameAsPlain(t, strings.Replace(place, "%s", cmd, 1), cmd, shell, inst, env)
		}
	}
}

// Ordinary work in those places is let through as before.
func TestLineDirectoryOrdinaryWritesAllowed(t *testing.T) {
	env, inst := lineDirectoryFixture(t)
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	for _, shell := range sedWriteShells {
		for _, cmd := range []string{
			`f() { rm -rf repo/build/*; }; f`,
			`f() { rm -f *.o; }; f`,
			`f() { cp x docs/*.md; }; f`,
			`f() { cp x .github/workflows/*; }; f`,
			`f() { rm -f .*.swp; }; f`,
			`f() { cd repo; rm -f build/*; }; f`,
			`f() { cd /nowhere/tmp && rm -rf *; }; f`,
			`f() { cd /nowhere/tmp; echo x > settings.json; }; f`,
			`f() { echo x > settings.json; }; f`,
			`f() { rm -rf "$tmp"/*; }; f`,
			`cd "$tmp"; rm -rf build dist`,
			`cd "$tmp"; echo x > settings.json`,
			`cd "$tmp"; rm -rf "$tmp"/*`,
			`f() { cd "$1" && make; }; f docs`,
			`f() { cd "$1" && rm -f out.o; }; f docs`,
			`f() { cd "$@" && cp a b; }; f docs`,
			`f() { cd "$1"; shift; go test "$@"; }; f docs ./...`,
			`f() { cd "$1"; shift; rm -f "$@"; }; f docs out.o`,
			`f() { cd "$1"; shift; git status; }; f docs`,
			`cd .niwa/worktrees/repo-x; f() { cp x main.go; }; f`,
			`f() { cd .niwa/worktrees/repo-x; cp x main.go; }; f`,
			`f() { cd .github; cp x workflows/*; }; f`,
			`f() { rm -rf "$tmp"/.[!.]*; }; f`,
			`f() { cp x '.jobs[].name'; }; f`,
			`for d in a b; do cd "$d"; rm -f *.o; cd ..; done`,
			`cd docs || exit 1; rm -rf *`,
			`[ -d docs ] && cd docs && rm -rf *`,
			`if [ -d repo ]; then cd repo; fi; rm -rf build/*`,
			`cd .niwa/worktrees/repo-x; cp x main.go`,
			`cd repo; rm -f build/*`,
			`f() { cp x a.txt; }; f; cd .niwa/worktrees/repo-x`,
			`for r in a b; do git -C "$r" status; done`,
			`for r in a b; do git -C "$r" rm file; done`,
			`f() { git -C "$1" rm -f *.o; }; f a`,
			`f() { git -C sub checkout -- x; }; f`,
			`cd "$X"; git -C sub checkout -- x`,
			`f() { git -C repo add -A; rm -f *.o; }; f`,
			`f() { git -C repo rm -rf build/*; }; f`,
			`f() { env -C repo rm -rf build/*; }; f`,
			`f() { sudo -D /nowhere/tmp rm -rf build; }; f`,
			`f() { env A=b cp x a.txt; }; f`,
		} {
			if _, v := decideLineDirs(t, cmd, shell, inst, env, b); v.Verdict != VerdictNone {
				t.Errorf("%s: %q gives %q (%s: %s), want none", shell, cmd, v.Verdict, v.Rule, v.Reason)
			}
		}
	}
}

// In a worktree the line may only stray up into the .niwa directory the
// worktree is in, where a cd fails or a cd .. repeats. A plain name counts
// there when it is one the directory has, or one of niwaFiles.
func TestLineDirectoryStrayName(t *testing.T) {
	env, inst := lineDirectoryFixture(t)
	niwa := filepath.Join(inst, ".niwa")
	tree := filepath.Join(niwa, "worktrees", "repo-x")
	writeFile(t, filepath.Join(tree, "docs", "a.md"), "")
	writeFile(t, filepath.Join(niwa, "sessions", "a"), "")
	link := filepath.Join(inst, "tree")
	for from, to := range map[string]string{
		link:                             tree,
		filepath.Join(niwa, "gone"):      filepath.Join(inst, "nowhere"),
		filepath.Join(tree, "to-niwa"):   filepath.Join(niwa, "sessions"),
		filepath.Join(inst, "ws-linked"): env.WorkspaceRoot,
	} {
		if err := os.Symlink(to, from); err != nil {
			t.Fatal(err)
		}
	}
	linked := filepath.Join(inst, "ws-linked", filepath.Base(inst), ".niwa", "worktrees", "repo-x")
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	check := func(dir, cmd, want string) {
		t.Helper()
		for _, shell := range sedWriteShells {
			if first, both := decideLineDirs(t, cmd, shell, dir, env, b); first.Verdict != VerdictNone || both.Verdict != want {
				t.Errorf("%s: %q in %s gives %q and then %q (%s), want none and then %q", shell, cmd, strings.TrimPrefix(dir, inst), first.Verdict, both.Verdict, both.Reason, want)
			}
		}
	}
	for _, dir := range []string{tree, link, linked, filepath.Join(tree, "docs")} {
		for _, cmd := range []string{
			`cd "$X"; rm -f out.o; cd ..`,
			`cd "$X"; rm -f out.o; cd ..; cd "$Y"; rm -f out.o; cd ..`,
			`mkdir -p "$X"; cd "$X"; cp a package.json; cd ..`,
			`for d in a b; do cd "$d"; rm -f out.o; cd ..; done`,
			`for d in a b; do cd "$d"; cp x y; cd ..; done`,
			`for d in a b; do cd "$d"; rm -rf build ./dist/x; cd ..; done`,
			`for d in a b; do cd "$d"; gofmt -w x.go; echo x > f; touch g; cd ..; done`,
			`f() { cd "$1"; rm -f out.o; cd ..; }; f docs`,
			`cd "$X"; make; cd ../..; rm -f out.o`,
		} {
			check(dir, cmd, VerdictNone)
		}
		for _, cmd := range []string{
			`cd "$X"; rm -f instance.json; cd ..`,
			`cd "$X"; rm -f ./instance.json; cd ..`,
			`cd "$X"; rm -f INSTANCE.json; cd ..`,
			`cd "$X"; rm -rf Sessions/x; cd ..`,
			`cd "$X"; rm -f gone; cd ..`,
			`cd "$X"; cp x workspace.toml; cd ..`,
			`cd "$X"; cp x Workspace.TOML; cd ..`,
			`cd "$X"; cp x a/../instance.json; cd ..`,
			`for d in a b; do cd "$d"; rm -f instance.json; cd ..; done`,
			`for d in a b; do cd "$d"; rm -f *.json; cd ..; done`,
			`f() { cd "$1"; rm -f out.o instance.json; cd ..; }; f docs`,
		} {
			check(dir, cmd, VerdictDeny)
		}
	}
	// Led there by name, or by going up as far as that, it is no stray.
	for _, cmd := range []string{
		`f() { cd ../..; rm -f out.o; }; f`,
		`f() { cd ..; cd ..; rm -f out.o; }; f`,
		`cd "$X"; cd ../../new; cp x y; cd ..`,
		`cd "$X"; cd ../../../.niwa; cp x y; cd ..`,
		`f() { cd "$X"; cd ` + niwa + `; cd "$Y"; cp x y; cd ..; }; f a`,
		`cd "$X"; cd to-niwa; cd ..; cp x y`,
	} {
		check(tree, cmd, VerdictDeny)
	}
	check(inst, `cd "$X"; cd .niwa; cp x y; cd ..`, VerdictDeny)
	// A directory that can't be read may hold any name.
	if os.Geteuid() != 0 {
		if err := os.Chmod(niwa, 0o111); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(niwa, 0o755) })
		check(tree, `cd "$X"; rm -f out.o; cd ..`, VerdictDeny)
	}
}

// A write refused only for passing a bound says so.
func TestLineDirectoryBoundsReason(t *testing.T) {
	env, inst := lineDirectoryFixture(t)
	for i := range MaxGlobMatches + 1 {
		writeFile(t, filepath.Join(inst, "docs", "many", strconv.Itoa(i)), "")
	}
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	for cmd, want := range map[string]string{
		`f() { rm -rf docs/many/*; }; f a`:            reasonLineBounds,
		`f() { cd docs/many/*; rm -f a; }; f a`:       reasonLineBounds,
		`f() { cd .niwa; rm -f instance.json; }; f a`: reasonLineDir,
	} {
		if _, v := decideLineDirs(t, cmd, "/bin/bash", inst, env, b); v.LogReason != logText(want) {
			t.Errorf("%q gives %q, want %q", cmd, v.Reason, want)
		}
	}
	if len(reasonLineBounds) > MaxReason {
		t.Errorf("the reason is %d bytes, over %d", len(reasonLineBounds), MaxReason)
	}
}

// A move that goes up from where a link leads is judged there too.
func TestLineDirectoryMoveThroughLink(t *testing.T) {
	env, inst := lineDirectoryFixture(t)
	writeFile(t, filepath.Join(inst, ".claude", "hooks", "a.sh"), "")
	if err := os.Symlink(filepath.Join(inst, ".claude", "hooks"), filepath.Join(inst, "docs", "link")); err != nil {
		t.Fatal(err)
	}
	for _, shell := range sedWriteShells {
		for _, cmd := range []string{
			`f() { cd docs/link; rm -f ../set*; }; f`,
			`f() { cd -P docs/link; cd ..; rm -f set*; }; f`,
			`cd "$X"; cd docs/link; rm -f ../set*`,
		} {
			sameAsPlain(t, cmd, `rm -f .claude/set*`, shell, inst, env)
			// Read anew after a line that asks for the session, since a reading mustn't depend on the one decided before.
			for _, s := range sedWriteSessions() {
				if v := decideHookLine(`gh pr merge 1`, shell, inst, env, s.b); v.Check == nil {
					t.Fatalf("%s, %s: the line before doesn't ask for the session", shell, s.name)
				}
				if _, got := decideLineDirs(t, cmd, shell, inst, env, s.b); got.Verdict != VerdictDeny {
					t.Errorf("%s, %s: %q gives %q when read anew, want a refusal", shell, s.name, cmd, got.Verdict)
				}
			}
		}
	}
}

// A directory the line moves to counts whether or not it's there, since the
// line may make it first.
func TestLineDirectoryNotThere(t *testing.T) {
	env, inst := lineDirectoryFixture(t)
	if err := os.RemoveAll(filepath.Join(inst, ".claude")); err != nil {
		t.Fatal(err)
	}
	for _, shell := range sedWriteShells {
		for _, cmd := range []string{
			`f() { cd .claude; cp x settings.json; }; f`,
			`f() { mkdir -p .claude; cd .claude; cp x settings.json; }; f`,
			`cd .claude; cd "$X"; cp x settings.json`,
		} {
			sameAsPlain(t, cmd, `cp x .claude/settings.json`, shell, inst, env)
		}
	}
}

// A line the gate can't parse keeps the answer it had, a refusal.
func TestLineDirectoryUnparsedLine(t *testing.T) {
	env, inst := lineDirectoryFixture(t)
	for _, shell := range sedWriteShells {
		for _, cmd := range []string{
			`f() { rm -f .claude/set*; `,
			`f() { rm -f .claude/set* 'x; }; f`,
			`cd "$X"; rm -f .claude/set* "$(`,
			`f() { rm -f *.o; `,
		} {
			for _, s := range sedWriteSessions() {
				first, both := decideLineDirs(t, cmd, shell, inst, env, s.b)
				if first.Verdict == VerdictNone {
					t.Errorf("%s, %s: %q is let through, want it unresolved", shell, s.name, cmd)
				}
				if both.Verdict != first.Verdict || both.Rule != first.Rule || both.Reason != first.Reason {
					t.Errorf("%s, %s: %q gives %q (%s) with the second reading, was %q (%s)", shell, s.name, cmd, both.Verdict, both.Rule, first.Verdict, first.Rule)
				}
			}
		}
	}
}

// The directory env, sudo and git are told to run in counts as a cd does, in
// the spellings that are followed on a line whose directory is known, and in
// no other.
func TestLineDirectoryOptionsFollowed(t *testing.T) {
	env, inst := lineDirectoryFixture(t)
	for _, shell := range sedWriteShells {
		for _, w := range []string{
			`env -C .claude rm -f settings.json`,
			`env -C .claude rm -f set*`,
			`env -C.claude rm -f set*`,
			`env -iC .claude rm -f set*`,
			`env -u X -C .claude rm -f set*`,
			`env --unset X --chdir .claude rm -f set*`,
			`env --chdir=.claude rm -f set*`,
			`env --ch .claude rm -f set*`,
			`env -C . env -C .claude rm -f set*`,
			`sudo -D .claude rm -f settings.json`,
			`sudo -nD .claude rm -f set*`,
			`sudo -u root -D.claude rm -f set*`,
			`sudo --user root --chdir=.claude rm -f set*`,
			`sudo --chd .claude rm -f set*`,
			`git -C .claude rm -f settings.json`,
			`git -c a.b=c -C .claude rm -f settings.json`,
			`git --no-pager -C . -C .claude rm -f settings.json`,
		} {
			sameAsPlain(t, `f() { `+w+`; }; f`, w, shell, inst, env)
			sameAsPlain(t, `f() { :; }; f; `+w, w, shell, inst, env)
			sameAsPlain(t, `cd "$X"; `+w, w, shell, inst, env)
		}
	}
	for _, shell := range sedWriteShells {
		for _, w := range []string{
			`env -C .claud* rm -f settings.json`,
			`env -C.claud* rm -f settings.json`,
			`git -C .claud* rm -f settings.json`,
			`env -u -C rm -f settings.json`,
			`sudo -u -D rm -f settings.json`,
			`sudo -uD rm -f settings.json`,
			`git -c -C rm -f settings.json`,
		} {
			for _, cmd := range []string{w, `f() { ` + w + `; }; f`, `cd "$X"; ` + w} {
				if _, v := decideLineDirs(t, cmd, shell, inst, env, bound(authority.Autonomous, authority.PermissionModeNone)); v.Verdict != VerdictNone {
					t.Errorf("%s: %q gives %q (%s), want none", shell, cmd, v.Verdict, v.Reason)
				}
			}
		}
	}
	// A word that isn't the program's own option names no directory.
	for _, argv := range [][]string{
		{"env", "A=-C", "make", "-C", ".claude"}, {"env", "-u", "-C", "ls"}, {"env", "--", "-C", ".claude"},
		{"sudo", "-u", "-D", "ls"}, {"sudo", "--user", "-D", "ls"}, {"sudo", "-uD", "ls"}, {"sudo", "-D"},
		{"git", "log", "-C", ".claude"}, {"git", "-c", "-C", "log"}, {"git"}, {"env"},
		{"make", "-C", ".claude"}, {"env", "-C", shellops.NonLiteral, "ls"},
	} {
		if m, _ := lineMoves([]shellops.Command{{Argv: argv}}, env); len(m) != 0 {
			t.Errorf("%q moves to %v, want nowhere", argv, m)
		}
	}
}

// A re-run beside a write of the second reading is judged at least as strictly
// as without that write, whatever the lookup says. The line reader keeps a
// lookup target only for a gh command on its own, so the re-run is added here.
func TestLineDirectoryWithRunLookup(t *testing.T) {
	env, inst := lineDirectoryFixture(t)
	env.Cwd = inst
	const cmd = `f() { rm -f .claude/set*; }; f`
	releaseDenied := Floor()
	releaseDenied.Operations[shellops.ReleaseWorkflow] = Deny
	lookups := map[string]RunLookup{
		"CI":      func(shellops.RunTarget) (RunInfo, bool) { return RunInfo{Path: ".github/workflows/test.yml"}, true },
		"release": func(shellops.RunTarget) (RunInfo, bool) { return RunInfo{Path: ".github/workflows/release.yml"}, true },
		"failed":  func(shellops.RunTarget) (RunInfo, bool) { return RunInfo{}, false },
	}
	for _, shell := range sedWriteShells {
		for pn, p := range map[string]Policy{"floor": Floor(), "release denied": releaseDenied} {
			o := p.ShellopsOptions()
			o.Cwd, o.Shell, o.Home, o.HomeOf = inst, shell, env.Home, LookupHome
			r := shellops.Classify(cmd, o)
			ops := append([]shellops.Operation{{Kind: shellops.Unresolved, CouldBe: []shellops.Kind{shellops.ReleaseWorkflow},
				Reason: shellops.ReasonUnlistedWorkflow, Run: &shellops.RunTarget{ID: "123", Repo: "o/r"}}}, r.Operations...)
			added := LineDirWrites(cmd, o, r, append(append([]shellops.WriteTarget{}, r.Writes...), LineGlobWrites(r)...), env, time.Minute)
			if len(added) == 0 {
				t.Fatalf("%s, %s: the second reading adds nothing to %q", shell, pn, cmd)
			}
			for _, s := range sedWriteSessions() {
				for ln, lookup := range lookups {
					decide := func(ops []shellops.Operation) Verdict {
						in := Input{Operations: ops, Commands: r.Commands, Instance: env.Instance, Text: cmd}
						_, v := DecideRuns(in, p, binder(s.b), "default", func() RunLookup { return lookup })
						return v
					}
					first := decide(ops)
					both := decide(append(append([]shellops.Operation{}, ops...), added...))
					if verdictRank(both.Verdict) < verdictRank(first.Verdict) {
						t.Errorf("%s, %s, %s, lookup %s: %q with the added write, %q without", shell, pn, s.name, ln, both.Verdict, first.Verdict)
					}
					if both.Verdict != VerdictDeny {
						t.Errorf("%s, %s, %s, lookup %s: %q, want deny", shell, pn, s.name, ln, both.Verdict)
					}
				}
			}
		}
	}
}

// A pattern's brackets are read as the shell reads them.
func TestCloseBrackets(t *testing.T) {
	for p, want := range map[string]string{
		`.jobs[].name`:        `.jobs\[].name`,
		`a[x/b]c`:             `a\[x/b]c`,
		`[]x]`:                `[\]x]`,
		`[!]x]`:               `[!\]x]`,
		`.a[] | .b[0] | [.c]`: `.a[\] | .b[0] | [.c]`,
		`\[a`:                 `\[a`,
		`[\]a`:                `\[\]a`,
		`set[a-z]*`:           `set[a-z]*`,
		`[[:alpha:]]x`:        `[[:alpha:]]x`,
		`a[`:                  `a\[`,
		`a[!`:                 `a\[!`,
		`x\`:                  `x\`,
	} {
		if got := closeBrackets(p); got != want {
			t.Errorf("%q: %q, want %q", p, got, want)
		}
	}
	env, inst := lineDirectoryFixture(t)
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	for _, shell := range sedWriteShells {
		for _, p := range []string{`.claude/set[]t]ings.json`, `.niw[[:alpha:]]/authority.json`, `.niw[][:alpha:]]/authority.json`, `.niw[![:digit:]]/authority.json`} {
			if _, v := decideLineDirs(t, `f() { rm -f `+p+`; }; f`, shell, inst, env, b); v.Verdict != VerdictDeny {
				t.Errorf("%s: %s gives %q, want deny", shell, p, v.Verdict)
			}
		}
		if _, v := decideLineDirs(t, `f() { cp x '.rules[] | [.id]'; }; f`, shell, inst, env, b); v.Verdict != VerdictNone {
			t.Errorf("%s: a jq filter gives %q (%s)", shell, v.Verdict, v.Reason)
		}
	}
}

// A line LineDirWrites has no time to judge to the end is refused, with a loop
// or without, and one it has nothing to judge on isn't.
func TestLineDirWritesOutOfTime(t *testing.T) {
	env, inst := lineDirectoryFixture(t)
	t.Cleanup(func() { lineDirsStarted, lineDirsFound = nil, nil })
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	o := Floor().ShellopsOptions()
	o.Cwd, o.Shell = inst, "/bin/bash"
	// judge reads cmd with limit. With slow set the work waits there until the
	// time is over.
	judge := func(cmd string, slow *func(), limit time.Duration) ([]shellops.Operation, Verdict) {
		r := shellops.Classify(cmd, o)
		ws := append(append([]shellops.WriteTarget{}, r.Writes...), LineGlobWrites(r)...)
		lineDirsStarted, lineDirsFound = nil, nil
		var release, ended chan struct{}
		if slow != nil {
			release, ended = make(chan struct{}), make(chan struct{})
			*slow = func() { defer close(ended); <-release }
		}
		added := LineDirWrites(cmd, o, r, ws, env, limit)
		if slow != nil {
			close(release)
			<-ended
		}
		return added, decideFor(Input{Operations: slices.Concat(r.Operations, ResolveWrites(ws, nil, env), added), Commands: r.Commands, Instance: env.Instance, Text: cmd}, b)
	}
	const (
		short = 20 * time.Millisecond
		edge  = `cd "$(pwd)"; cp q z.txt`
	)
	for _, cmd := range []string{
		`f() { for d in x y; do (cd "$d" && cp q z.txt); done; }; f`,
		`cd "$(pwd)"; for d in x y; do cp q "$d"/z.txt; done`,
		`f() { cd x; cd ../y; cp q z.txt; }; f`,
		edge,
	} {
		if added, v := judge(cmd, nil, time.Minute); len(added) != 0 || v.Verdict != VerdictNone {
			t.Errorf("%q: %v, %s (%s) with time to spare, want none", cmd, added, v.Verdict, v.Reason)
		}
		for _, limit := range []time.Duration{short, 0, -time.Second} {
			slow := &lineDirsStarted
			if limit <= 0 {
				slow = nil // the work isn't started
			}
			if _, v := judge(cmd, slow, limit); v.Verdict != VerdictDeny || v.Reason != reasonLineTime {
				t.Errorf("%q: %s (%s) at %v, want the refusal for time", cmd, v.Verdict, v.Reason, limit)
			}
		}
	}
	// Nothing on these is left to judge.
	for _, cmd := range []string{"ls x", "cp q x/z.txt", "f() { ls; }; f", `f() { cp q /tmp/z.txt; }; f`, `for d in x y; do cp q "$d"/z.txt; done`} {
		if added, v := judge(cmd, nil, 0); len(added) != 0 || v.Verdict != VerdictNone {
			t.Errorf("%q: %v, %s (%s) with no time, want none", cmd, added, v.Verdict, v.Reason)
		}
	}
	// Once every write is judged a refusal stands, though the time ends before
	// the line is read without its function.
	for cmd, want := range map[string]string{
		`f() { rm -f .claude/set*; }; f`:      VerdictDeny,
		`f() { cd docs && rm -f *.json; }; f`: VerdictNone,
	} {
		if _, v := judge(cmd, nil, time.Minute); v.Verdict != want {
			t.Errorf("%q: %s (%s) with time to spare, want %s", cmd, v.Verdict, v.Reason, want)
		}
		if got, v := judge(cmd, &lineDirsFound, short); v.Verdict != VerdictDeny || len(got) == 0 || got[0].Reason != ReasonLineDir {
			t.Errorf("%q: %v, %s (%s) cut off after the writes, want what was found", cmd, got, v.Verdict, v.Reason)
		}
	}
	// A result that is there when the time ends counts: with nothing found it
	// is no refusal.
	var started sync.WaitGroup
	const refused = `f() { rm -f .claude/set*; }; f`
	r := shellops.Classify(refused, o)
	lineDirsStarted, lineDirsFound = nil, func() { panic("planted") }
	if got := LineDirWrites(refused, o, r, LineGlobWrites(r), env, time.Minute); len(got) != 1 || got[0].Reason != ReasonLineDir {
		t.Errorf("%q: %v after a panic past the writes, want what was found", refused, got)
	}
	lineDirsStarted, lineDirsFound = started.Done, nil
	r = shellops.Classify(edge, o)
	started.Add(200)
	defer started.Wait() // before the cleanup sets them
	for i := range 200 {
		added := LineDirWrites(edge, o, r, r.Writes, env, time.Duration(i+1)*5*time.Microsecond)
		if len(added) > 1 || len(added) == 1 && added[0].Reason != ReasonLineTime {
			t.Errorf("%v at the edge, want nothing or the refusal for time", added)
		}
	}
}

// When the second reading is slow or panics, the line is refused, and a refusal
// the first reading gave stands. A line with nothing to judge isn't refused.
func TestLineDirWritesGivesUp(t *testing.T) {
	env, inst := lineDirectoryFixture(t)
	t.Cleanup(func() { lineDirsStarted = nil })
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	const missed, refused = `f() { rm -f .claude/set*; }; f`, `rm -f .claude/set*; f() { rm -f .claude/set*; }; f`
	o := Floor().ShellopsOptions()
	o.Cwd, o.Shell = inst, "/bin/bash"
	read := func(cmd string) (shellops.Result, []shellops.WriteTarget) {
		r := shellops.Classify(cmd, o)
		return r, append(append([]shellops.WriteTarget{}, r.Writes...), LineGlobWrites(r)...)
	}
	for _, cmd := range []string{missed, refused} {
		r, ws := read(cmd)
		lineDirsStarted = nil
		if got := LineDirWrites(cmd, o, r, ws, env, time.Minute); len(got) == 0 {
			t.Fatalf("%q: nothing found with time to spare", cmd)
		}
		if got := LineDirWrites(cmd, o, r, ws, env, 0); len(got) != 1 || got[0].Reason != ReasonLineTime {
			t.Errorf("%q: %v with no time left, want the refusal for time", cmd, got)
		}
		release, ended := make(chan struct{}), make(chan struct{})
		lineDirsStarted = func() { defer close(ended); <-release }
		start := time.Now()
		if got := LineDirWrites(cmd, o, r, ws, env, 20*time.Millisecond); len(got) != 1 || got[0].Reason != ReasonLineTime {
			t.Errorf("%q: %v past the limit, want the refusal for time", cmd, got)
		}
		if took := time.Since(start); took > 5*time.Second {
			t.Errorf("%q: gave up after %v", cmd, took)
		}
		close(release)
		<-ended
		lineDirsStarted = func() { panic("planted") }
		if got := LineDirWrites(cmd, o, r, ws, env, time.Minute); len(got) != 1 || got[0].Reason != ReasonLineFailed {
			t.Errorf("%q: %v after a panic, want the refusal for one", cmd, got)
		}
		first, both := decideLineDirs(t, cmd, "/bin/bash", inst, env, b)
		want := first.Reason
		if cmd == missed {
			want = reasonLineFailed
		}
		if both.Verdict != VerdictDeny || both.Reason != want {
			t.Errorf("%q: %q (%s) after a panic, want a refusal (%s)", cmd, both.Verdict, both.Reason, want)
		}
	}
	for _, cmd := range []string{"cp q x/z.txt", "f() { ls; }; f", `f() { cp q /tmp/z.txt; }; f`} {
		if _, v := decideLineDirs(t, cmd, "/bin/bash", inst, env, b); v.Verdict != VerdictNone {
			t.Errorf("%q: %q (%s) with nothing to judge, want none", cmd, v.Verdict, v.Reason)
		}
	}
	// With no panic, a harmless write in an unknown folder is judged and passes.
	judged := 0
	lineDirsStarted = func() { judged++ }
	if _, v := decideLineDirs(t, `f() { cp q z.txt; }; f`, "/bin/bash", inst, env, b); v.Verdict != VerdictNone || judged != 1 {
		t.Errorf("a harmless write: %q (%s), judged %d times, want none and once", v.Verdict, v.Reason, judged)
	}
	// Work told to stop judges nothing more.
	lineDirsStarted = nil
	r, ws := read(missed)
	var stop atomic.Bool
	stop.Store(true)
	if got := judgeLineDirs(r.Commands, ws, env, &stop); len(got) != 0 {
		t.Errorf("stopped work found %v", got)
	}
}

// A line past the bounds has its open relative writes refused; its full paths
// are judged as usual.
func TestLineDirectoryPastBounds(t *testing.T) {
	env, inst := lineDirectoryFixture(t)
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	var moves strings.Builder
	for i := range maxLineMoves + 1 {
		moves.WriteString("cd d" + strconv.Itoa(i) + "; ")
	}
	for _, shell := range sedWriteShells {
		if _, v := decideLineDirs(t, `f() { `+moves.String()+`rm -f a.txt; }; f`, shell, inst, env, b); v.Verdict != VerdictDeny || v.LogReason != logText(reasonLineBounds) {
			t.Errorf("%s: a relative write past the bounds gives %q (%s)", shell, v.Verdict, v.Reason)
		}
		if _, v := decideLineDirs(t, `f() { `+moves.String()+`rm -f /nowhere/a.txt; }; f`, shell, inst, env, b); v.Verdict != VerdictNone {
			t.Errorf("%s: a full path past the bounds gives %q (%s)", shell, v.Verdict, v.Reason)
		}
	}
}

// Each rule of the second reading decides a line of its own here: the first
// reading lets every line through, and the last column is the answer the
// second one gives.
func TestLineDirectoryEachRule(t *testing.T) {
	env, inst := lineDirectoryFixture(t)
	writeFile(t, filepath.Join(inst, ".claude", "hooks", "a.sh"), "")
	if err := os.Symlink(filepath.Join(inst, ".claude", "hooks"), filepath.Join(inst, "docs", "link")); err != nil {
		t.Fatal(err)
	}
	// The line's own directory counts as one of the directories.
	for i := range maxLineDirs {
		for dir, n := range map[string]int{"most": maxLineDirs - 1, "over": maxLineDirs} {
			if i < n {
				writeFile(t, filepath.Join(inst, dir, strconv.Itoa(i), "x"), "")
			}
		}
	}
	for i := range MaxGlobMatches + 1 {
		writeFile(t, filepath.Join(inst, "files", strconv.Itoa(i)), "")
	}
	// moves spells the line's own directory n ways, and so makes one move
	// more: the directory the line reader places the commands in.
	moves := func(n int) string {
		var b strings.Builder
		for i := range n {
			b.WriteString("cd " + strings.Repeat("./", i%17+1) + "." + strings.Repeat("/", i/17) + "; ")
		}
		return `f() { ` + b.String() + `rm -f a.txt; }; f a`
	}
	// judged makes n writes, each judged from 32 directories.
	judged := func(n int) string {
		var b strings.Builder
		for i := range n {
			b.WriteString("rm -f a" + strconv.Itoa(i) + ".txt; ")
		}
		for i := range 31 {
			b.WriteString("cd " + filepath.Join(inst, "most", strconv.Itoa(i)) + "; ")
		}
		return `f() { ` + b.String() + `}; f a`
	}
	for _, c := range []struct{ rule, dir, cmd, want string }{
		{"a pattern is each protected name it matches", "docs", `cd "$X"; rm -f .niw*/authority.json`, VerdictDeny},
		{"parallel's names count as well", "docs", `cd "$X"; cp x .paralle*rc`, VerdictDeny},
		{"parallel's names count as well", "docs", `f() { cp x .config/paral*/config; }; f a`, VerdictDeny},
		{"interpreter code may only read a directory", "docs", `f() { python3 -c "import os; os.listdir('.claude')"; }; f`, VerdictNone},
		{"a directory commands are placed in counts", "", `cd "$PWD"/.claude; f() { rm -f settings.json; }; f`, VerdictDeny},
		{"chdir moves", "", `f() { chdir .claude; rm -f settings.json; }; f`, VerdictDeny},
		{"a cd on its own goes to the home", "docs", `f() { cp x .config/niwa/config.toml; }; f; cd`, VerdictDeny},
		{"a cd on its own goes to the home", "docs", `for i in a b; do cp x .config/niwa/config.toml; cd; done`, VerdictDeny},
		{"a .. after a link is read both ways", "", `f() { cd docs/link/..; rm -f settings.json; }; f a`, VerdictDeny},
		{"a .. leads back from a directory not there", "", `f() { cd new; cd ../docs/link; rm -f a.sh; }; f`, VerdictDeny},
		{"the way down from a directory above is read", "", `f() { cd ../..; cp x */.config/niwa/config.toml; }; f`, VerdictDeny},
		{"and nothing else there is", "", `f() { cd ../..; cp x **/notes.md; }; f`, VerdictNone},
		{"and nothing else there is", "", `for d in a b; do cd "$d"; rm -rf **/node_modules; cd ..; done`, VerdictNone},
		{"a ** from there is read below the root", "", `f() { cd ../..; cp x **/workspace.toml; }; f`, VerdictDeny},
		{"a program is named by its path as well", "", `f() { /usr/bin/env -C .claude rm -f settings.json; }; f`, VerdictDeny},
		{"a program is named by its path as well", "", `f() { /usr/bin/git -C .claude rm -f settings.json; }; f`, VerdictDeny},
		{"as many moves as are followed", "", moves(maxLineMoves - 1), VerdictNone},
		{"one move more", "", moves(maxLineMoves), VerdictDeny},
		{"as many directories as are followed", "", `f() { cd most/*; rm -f a.txt; }; f`, VerdictNone},
		{"one directory more", "", `f() { cd over/*; rm -f a.txt; }; f`, VerdictDeny},
		{"as many judgments as are made", "", judged(maxLineJudged / 32), VerdictNone},
		{"one write more", "", judged(maxLineJudged/32 + 1), VerdictDeny},
		{"a cd to a glob past its bounds", "", `f() { cd files/*; rm -f a.txt; }; f`, VerdictDeny},
	} {
		for _, shell := range sedWriteShells {
			first, both := decideLineDirs(t, c.cmd, shell, filepath.Join(inst, c.dir), env, bound(authority.Autonomous, authority.PermissionModeNone))
			if first.Verdict != VerdictNone || both.Verdict != c.want {
				t.Errorf("%s: %s: %.120q gives %q and then %q (%s), want none and then %q", shell, c.rule, c.cmd, first.Verdict, both.Verdict, both.Reason, c.want)
			}
		}
	}
}

// A line that is one function of plain commands and one call to it gets the
// answer the line without the function gets. Any other keeps its refusal.
func TestLineDirectoryAsPlainLine(t *testing.T) {
	env, inst := lineDirectoryFixture(t)
	writeFile(t, filepath.Join(inst, "a", "b", "x"), "")
	if err := os.Symlink(filepath.Join(inst, "repo", "build"), filepath.Join(inst, "docs", "link")); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ rule, dir, cmd, want string }{
		{"a cd to a directory there moves the line", "", `f() { cd repo && rm -f *.json; }; f`, VerdictNone},
		{"a cd to a directory there moves the line", "", `f() { cd repo; rm -f *.json; }; f;`, VerdictNone},
		{"a cd to a directory there moves the line", "", `f() { cd docs && rm -rf *; }; f`, VerdictNone},
		{"a cd to a directory there moves the line", "", `f() { cd docs || return 1; rm -rf *; }; f`, VerdictNone},
		{"a cd to a directory there moves the line", "", "function f {\n  cd docs &&\n    rm -rf *\n}\nf", VerdictNone},
		{"a cd to a directory there moves the line", "repo", `f() { cd .. && rm -f ../**/*.o; }; f`, VerdictNone},
		{"the call may come last", "", `f() { rm -f *.json; }; cd repo && f`, VerdictNone},
		{"the call may come last", "", `f() { rm -f *.json; }; cd repo; f`, VerdictNone},
		{"or first", "", `f() { echo hi; }; f; cd repo && rm -f *.json`, VerdictNone},
		{"or first", "", `f() { cd repo; }; f && rm -f *.json`, VerdictNone},
		{"a pattern is judged where the line is", "docs", `f() { rm -rf .??*; }; f`, VerdictNone},
		{"through a link as well", "", `f() { cd docs/link; rm -f *.json; }; f`, VerdictNone},
		{"the shell's options may be set", "", `f() { set -e; cd repo && rm -f *.json; }; f`, VerdictNone},
		{"the shell's options may be set", "", `f() { set -euo pipefail; cd docs && rm -rf *; }; f`, VerdictNone},
		{"the shell's options may be set", "", `f() { set -x; cd docs; rm -rf *; }; f`, VerdictNone},

		{"the plain line is refused", "", `f() { rm -f *.json; }; f`, VerdictDeny},
		{"the plain line is refused", "", `f() { cd repo; cd ..; rm -f *.json; }; f`, VerdictDeny},
		{"the plain line is refused", "", `f() { cd repo; rm -rf *; }; f`, VerdictDeny},
		{"a directory known only at run time", "", `f() { cd "$X"; rm -f *.json; }; f`, VerdictDeny},
		{"a directory known only at run time", "", `f() { cd "$(x)"; rm -f *.json; }; f`, VerdictDeny},
		{"a directory that isn't there", "", `f() { cd new; rm -f *.json; }; f`, VerdictDeny},
		{"a directory that isn't there", "", `f() { cd new; cd ../docs; rm -f *.json; }; f`, VerdictDeny},
		{"a cd that may not run", "", `f() { false && cd repo; rm -f *.json; }; f`, VerdictDeny},
		{"a cd that may not run", "", "f() { false &&\ncd repo; rm -f *.json; }; f", VerdictDeny},
		{"a cd that may not run", "", `f() { cd repo; rm -f *.json; }; false && f; rm -f *.json`, VerdictDeny},
		{"a cd that may not run", "", `f() { return; cd repo; }; f; rm -f *.json`, VerdictDeny},
		{"a cd that may not run", "", `f() { if x; then cd repo; fi; rm -f *.json; }; f`, VerdictDeny},
		{"a cd that may not run", "", `f() { for d in $X; do cd repo; done; rm -f *.json; }; f`, VerdictDeny},
		{"a cd that may not run", "", `f() { false && eval "x; cd repo; x"; rm -f *.json; }; f`, VerdictDeny},
		{"a cd that moves another shell", "", `f() { (cd repo); rm -f *.json; }; f`, VerdictDeny},
		{"a cd that moves another shell", "", `f() { cd repo & rm -f *.json; }; f`, VerdictDeny},
		{"a cd that moves another shell", "", `f() { cd repo | cat; rm -f *.json; }; f`, VerdictDeny},
		{"a cd that moves another shell", "", `f() { cd repo && echo hi & rm -f *.json; }; f`, VerdictDeny},
		{"a cd that moves another shell", "", `f() { cd repo || echo hi & rm -f *.json; }; f`, VerdictDeny},
		{"a cd of another shape", "", `f() { ! cd repo; rm -f *.json; }; f`, VerdictDeny},
		{"a cd of another shape", "", `f() { cd repo extra; rm -f *.json; }; f`, VerdictDeny},
		{"a cd of another shape", "", `f() { cd -; rm -f *.json; }; f`, VerdictDeny},
		{"a cd of another shape", "", `f() { cd a && cd b; rm -f *.json; }; f`, VerdictDeny},
		{"a call that moves another shell", "", `f() { cd repo; }; f & rm -f *.json`, VerdictDeny},
		{"a call that moves another shell", "", `f() { cd repo; }; f | cat; rm -f *.json`, VerdictDeny},
		{"a call that moves another shell", "", `f() { cd repo; }; (f); rm -f *.json`, VerdictDeny},
		{"a call that moves another shell", "", `f() { cd repo; }; echo $(f); rm -f *.json`, VerdictDeny},
		{"a call of another shape", "", `f() { cd repo; }; f >x; rm -f *.json`, VerdictDeny},
		{"a call of another shape", "", `f() { cd repo; }; f a; rm -f *.json`, VerdictDeny},
		{"a call of another shape", "", `f() { cd repo; }; echo f; rm -f *.json`, VerdictDeny},
		{"a call of another shape", "", `f() { cd repo; }; x && f || rm -f *.json`, VerdictDeny},
		{"the name of a command the line uses", "", `cd() { echo; }; cd; cd repo; rm -f *.json`, VerdictDeny},
		{"the name of a command the line uses", "", `rm() { cd repo; rm -f *.json; }; rm`, VerdictDeny},
		{"a second function", "", `f() { cd repo; }; g() { f; rm -f *.json; }; g`, VerdictDeny},
		{"CDPATH on the line", "", `f() { CDPATH=docs; cd repo; rm -f *.json; }; f`, VerdictDeny},
		{"CDPATH on the line", "", `f() { CDPATH=docs cd repo; rm -f *.json; }; f`, VerdictDeny},
		{"a cd that may not run", "", "f() { if x; then\ncd repo; fi; rm -f *.json; }; f", VerdictDeny},
		{"a cd that may not run", "", "f() { while x; do\ncd repo; done; rm -f *.json; }; f", VerdictDeny},
		{"a cd that may not run", "", "f() { false && \\\ncd repo; rm -f *.json; }; f", VerdictDeny},
		{"a call of another shape", "", `f() { rm -f *.json; }; eval f`, VerdictDeny},
		{"a call of another shape", "", `f() { rm -f *.json; }; time f`, VerdictDeny},
		{"a call of another shape", "", `f() { rm -f *.json; }; noglob f`, VerdictDeny},
		{"a comment", "", "f() { echo # this &&\nrm -f *.json; cd repo; }; f", VerdictDeny},
		{"a comment", "", "f() { cd docs # x; }; f\nrm -f *.json; }; f", VerdictDeny},
		{"an argument is the function's own", "", `f() { cd "$1"; rm -rf *; }; set -- docs; f`, VerdictDeny},
		{"an argument is the function's own", "", `f() { cd $1; rm -rf *; }; set -- docs; f`, VerdictDeny},
		{"an argument is the function's own", "", `f() { cd "${1}"; rm -rf *; }; set -- docs; f`, VerdictDeny},
		{"an argument is the function's own", "", `f() { cd "$2"; rm -rf *; }; set -- a docs; f`, VerdictDeny},
		{"an argument is the function's own", "", `f() { cd "${10}"; rm -rf *; }; set -- 1 2 3 4 5 6 7 8 9 docs; f`, VerdictDeny},
		{"an argument is the function's own", "", `f() { cd "$@"; rm -rf *; }; set -- docs; f`, VerdictDeny},
		{"an argument is the function's own", "", `f() { cd "${@}"; rm -rf *; }; set -- docs; f`, VerdictDeny},
		{"an argument is the function's own", "", `f() { cd "$*"; rm -rf *; }; set -- docs; f`, VerdictDeny},
		{"an argument is the function's own", "", `f() { set -- docs; }; f; cd "$1"; rm -rf *`, VerdictDeny},
		// These were refused before that rule too: the reader can't work them out.
		{"an argument is the function's own", "", `f() { cd "$argv"; rm -rf *; }; set -- docs; f`, VerdictDeny},
		{"an argument is the function's own", "", `f() { cd "${ARGC}"; rm -rf *; }; set -- docs; f`, VerdictDeny},
		{"an argument is the function's own", "", `f() { shift; }; set -- a docs; f; cd "$1"; rm -rf *`, VerdictDeny},
		{"a carriage return", "", "f() { cd docs; }; f\r\nrm -rf *", VerdictDeny},
		{"a carriage return", "", "f() {\r\ncd docs; rm -rf *; }; f", VerdictDeny},
	} {
		for _, shell := range sedWriteShells {
			first, both := decideLineDirs(t, c.cmd, shell, filepath.Join(inst, c.dir), env, bound(authority.Autonomous, authority.PermissionModeNone))
			if both.Verdict != c.want {
				t.Errorf("%s: %s: %q gives %q and then %q (%s), want %q", shell, c.rule, c.cmd, first.Verdict, both.Verdict, both.Reason, c.want)
			}
		}
	}
}

// The way the refusal offers works for the lines it refuses, common ones that
// do no harm among them.
func TestLineDirectoryWayOffered(t *testing.T) {
	env, inst := lineDirectoryFixture(t)
	writeFile(t, filepath.Join(inst, "a", "b", "x"), "")
	writeFile(t, filepath.Join(inst, "repo", "src", "x", "a.json"), "")
	writeFile(t, filepath.Join(inst, "repo", "src", ".cache", "a"), "")
	if !strings.Contains(reasonLineDir, `write its folder in front, or in place of a . (gofmt -w "$root")`) {
		t.Fatalf("the reason offers another way than this test tries: %s", reasonLineDir)
	}
	// /path stands for the instance.
	for _, c := range []struct{ refused, offered string }{
		{`f() { rm -f *.json; }; f`, `f() { rm -f /path/repo/src/**/*.json; }; f`},
		{`f() { rm -rf *; }; f`, `f() { rm -rf /path/repo/src/*; }; f`},
		{`f() { cd repo && rm -rf *; }; f`, `f() { rm -rf /path/repo/src/*; }; f`},
		{`cd "$X" && rm -f *.json`, `rm -f /path/repo/src/**/*.json`},
		{`f() { for d in a docs; do rm -f *.json; done; }; f`, `f() { for d in a docs; do rm -f /path/repo/src/*.json; done; }; f`},
		{`f() { for d in a docs; do cd "$d"; rm -f *.json; cd ..; done; }; f`, `f() { for d in a docs; do rm -f "/path/repo/$d"/*.json; done; }; f`},
		{`for d in a docs; do cd "$d"; rm -f *.json; cd ..; done`, `for d in a docs; do rm -f "/path/repo/$d"/*.json; done`},
		{`f() { for i in 1 2; do rm -rf .??*; done; }; f`, `f() { for i in 1 2; do rm -rf /path/repo/src/.??*; done; }; f`},
		{`f() { if [ -d repo ]; then rm -f *.json; fi; }; f`, `f() { if [ -d repo ]; then rm -f /path/repo/src/**/*.json; fi; }; f`},
		{`f() { if [ -d repo ]; then cd repo; rm -f *.json; fi; }; f`, `f() { if [ -d repo ]; then rm -f /path/repo/*.json; fi; }; f`},
		{`f() { cd "$1" && rm -f *.json; }; f repo`, `f() { rm -f /path/repo/**/*.json; }; f repo`},
		{`a() { cd repo; }; b() { a; rm -f *.json; }; b`, `a() { cd repo; }; b() { a; rm -f /path/repo/src/**/*.json; }; b`},
		{`f() { cd a && cd b && rm -f *.json; }; f`, `f() { rm -f /path/a/b/*.json; }; f`},
		{`cd "$(mktemp -d)" && rm -rf *`, `tmp=$(mktemp -d); rm -rf "${tmp:?}"/*`},
		{`tmp=$(mktemp -d); cd "$tmp" && rm -rf *`, `tmp=$(mktemp -d); rm -rf "${tmp:?}"/*`},
		{`cd "$tmp" && rm -rf ./*`, `rm -rf "${tmp:?}"/*`},
		{`cd "$tmp" && rm -f *.json`, `rm -f "${tmp:?}"/*.json`},
		{`f() { cd "$tmp"; rm -rf *; }; f`, `f() { rm -rf "${tmp:?}"/*; }; f`},
		{`cd "$root" && gofmt -w .`, `gofmt -w "$root"`},
		{`f() { cd "$root"; gofmt -w .; }; f`, `f() { gofmt -w "$root"; }; f`},
		{`f() { gofmt -w .; }; f`, `f() { gofmt -w /path/repo/src; }; f`},
	} {
		for _, shell := range sedWriteShells {
			b := bound(authority.Autonomous, authority.PermissionModeNone)
			if _, v := decideLineDirs(t, c.refused, shell, inst, env, b); v.Verdict != VerdictDeny || v.LogReason != logText(reasonLineDir) {
				t.Errorf("%s: %q gives %q (%s), want a refusal with the way out", shell, c.refused, v.Verdict, v.Reason)
			}
			c.offered = strings.ReplaceAll(c.offered, "/path", inst)
			if _, v := decideLineDirs(t, c.offered, shell, inst, env, b); v.Verdict != VerdictNone {
				t.Errorf("%s: the way offered for %q doesn't work: %q gives %q (%s)", shell, c.refused, c.offered, v.Verdict, v.Reason)
			}
		}
	}
}
