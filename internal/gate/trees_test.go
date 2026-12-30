package gate

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/gaterecord"
	"github.com/tsukumogami/niwa/internal/mounts"
	"github.com/tsukumogami/niwa/internal/shellops"
)

// treesFixture is protectFixture with folders in the instance's work, and a
// folder that stands for the system's temporary one, which it returns too.
func treesFixture(t *testing.T) (env PathEnv, inst, temp string) {
	t.Helper()
	env, inst = protectFixture(t)
	temp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	old := tempFolders
	tempFolders = func() []string { return []string{temp} }
	t.Cleanup(func() { tempFolders = old })
	for _, f := range []string{
		"work/clones/far/one/.git/HEAD", "work/notes/far/.claude/x", "work/tool/far/.mcp.json",
		"work/plain/far/deep/x", "work/linked/far/x", "work/two words/far/.claude/x",
		"proj/.git/HEAD", "proj/build/_deps/lib/.git/HEAD", "proj/build/out.o",
	} {
		writeFile(t, filepath.Join(inst, f), "{}\n")
	}
	if err := os.Symlink(filepath.Join(inst, "work/clones/far/one"), filepath.Join(inst, "work/linked/far/one")); err != nil {
		t.Fatal(err)
	}
	return env, inst, temp
}

// A folder that goes as a whole is judged by all it holds.
func TestTreesWholeFolder(t *testing.T) {
	env, inst, _ := treesFixture(t)
	env.Cwd = inst
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	for _, tc := range []struct{ cmd, want string }{
		{"rm -rf work/clones", VerdictDeny},
		{"rm -r work/clones/far", VerdictDeny},
		{"rm -Rf work/notes", VerdictDeny},
		{"rm --recursive work/tool", VerdictDeny},
		{"rm work/tool -rf", VerdictDeny},
		{"rm -rf work/plain work/notes", VerdictDeny},
		{"rm -rf 'work/two words'", VerdictDeny},
		{"rm -rf " + filepath.Join(inst, "work/clones"), VerdictDeny},
		{"rm -rf work/plain/../clones", VerdictDeny},
		{"rm -rf work/clo*", VerdictDeny},
		{"rm -rf work/*", VerdictDeny},
		{"cd work && rm -rf clones", VerdictDeny},
		{"f() { rm -rf clones; }; cd work; f", VerdictDeny},
		{"D=work/clones; rm -rf \"$D\"", VerdictDeny},
		{"for d in plain notes; do rm -rf work/$d; done", VerdictDeny},
		{"rm -rf \"$PWD\"/work/clones", VerdictDeny},
		{"rm -rf \"$PWD\"/work/clo*", VerdictDeny},
		{"rm -rf ./work/clones/", VerdictDeny},
		{"rm -rf work/{plain,clones}", VerdictDeny},
		{"for d in work/*; do rm -rf \"$d\"; done", VerdictDeny},
		{"for d in work/plain work/clones; do rm -rf \"$d\"; done", VerdictDeny},
		{"for d in work/*/; do rm -rf \"$d\"; done", VerdictDeny},
		{"for d in work/*; do rm -f \"$d\"; done", VerdictNone},
		{"for d in work/*; do rm -rf \"$d\"/missing; done", VerdictNone},
		{"for d in work/pl*; do rm -rf \"$d\"; done", VerdictNone},
		{"rm -rf -- work/clones", VerdictDeny},
		{"sudo rm -rf work/clones", VerdictDeny},
		{"sh -c 'rm -rf work/clones'", VerdictDeny},
		{"find work/clones -delete", VerdictDeny},
		{"find work/clones -mindepth 1 -delete", VerdictDeny},
		{"find work/clones -mindepth 1 -maxdepth 1 -exec rm -rf {} +", VerdictDeny},
		// Nothing protected in it, or the folder stays.
		{"rm -rf work/plain", VerdictNone},
		{"rm -rf work/linked", VerdictNone},
		{"rm -rf work/linked/far/one", VerdictNone},
		{"rm -rf work/missing", VerdictNone},
		{"rm -rf work/pl*", VerdictNone},
		{"rm -f work/plain/far/deep/x", VerdictNone},
		{"rm work/clones", VerdictNone},
		{"rm -f work/*", VerdictNone},
		{"rmdir work/clones", VerdictNone},
		{"find work/plain -delete", VerdictNone},
		{"find work/clones -name '*.o' -delete", VerdictNone},
		{"find work/clones -exec rm -f {} +", VerdictNone},
		{"find work/clones -exec rm -f {} ';'", VerdictNone},
		{"find work/clones -exec rm {} -r ';'", VerdictDeny},
		{"find work/clones -type f", VerdictNone},
		{"cp -r work/clones work/copy", VerdictNone},
		{"ls work/clones", VerdictNone},
		// A move inside the same kind of place takes nothing away.
		{"mv work/clones work/clones2", VerdictNone},
		{"mv work/clones work/plain/", VerdictNone},
	} {
		wantVerdict(t, tc.cmd, decideTakes(tc.cmd, "/bin/bash", inst, env, b), tc.want)
	}
	v := decideTakes("rm -rf work/clones", "/bin/bash", inst, env, b)
	wantVerdict(t, "a repository", v, VerdictDeny, "work/clones/far/one", "is a repository", "name it in your report")
	v = decideTakes("rm -rf work/notes", "/bin/bash", inst, env, b)
	wantVerdict(t, "a protected name", v, VerdictDeny, "work/notes/far/.claude", "each in full")
}

// In the home folder the same holds, by $HOME and ~ too.
func TestTreesHome(t *testing.T) {
	env, inst, _ := treesFixture(t)
	writeFile(t, filepath.Join(env.Home, "old/far/clone/.git/HEAD"), "x")
	writeFile(t, filepath.Join(env.Home, "older/far/x"), "x")
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	for cmd, want := range map[string]string{
		"rm -rf ~/old": VerdictDeny, "rm -rf \"$HOME\"/old": VerdictDeny, "rm -rf \"$HOME\"/old*": VerdictDeny,
		"rm -rf ~/older": VerdictNone, "rm -rf \"$HOME\"/older": VerdictNone,
	} {
		wantVerdict(t, cmd, decideTakes(cmd, "/bin/bash", inst, env, b), want)
	}
	// A home kept as a repository doesn't make all in it the inside of one.
	writeFile(t, filepath.Join(env.Home, ".git/HEAD"), "x")
	wantVerdict(t, "a home that is a repository", decideTakes("rm -rf ~/old", "/bin/bash", inst, env, b), VerdictDeny)
	// Nor does an instance that is one.
	writeFile(t, filepath.Join(inst, ".git/HEAD"), "x")
	wantVerdict(t, "an instance that is a repository", decideTakes("rm -rf work/clones", "/bin/bash", inst, env, b), VerdictDeny)
	// Nor does one at Claude Code's configuration folder.
	conf := filepath.Join(env.Home, ".claude")
	writeFile(t, filepath.Join(conf, ".git/HEAD"), "x")
	writeFile(t, filepath.Join(conf, "jobs/a/tmp/t/far/.git/HEAD"), "x")
	wantVerdict(t, "a job folder", decideTakes("rm -rf ~/.claude/jobs/a/tmp/t", "/bin/bash", inst, env, b), VerdictDeny)
}

// In the system's temporary folder and in a repository a plain clone passes,
// and what is tied to a place outside doesn't.
func TestTreesShorterList(t *testing.T) {
	env, inst, temp := treesFixture(t)
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	real := func(p string) string { return filepath.Join(temp, p) }
	put := func(p, text string) { t.Helper(); writeFile(t, real(p), text) }
	outside := filepath.Join(inst, "work/plain")
	put("clone/far/one/.git/HEAD", "x")
	put("clone/far/two/.claude/x", "x")
	put("clone/far/two/.mcp.json", "x")
	put("inst/far/.niwa/instance.json", "{}")
	put("wt/far/w/.git", "gitdir: "+filepath.Join(inst, "proj/.git/worktrees/w")+"\n")
	// A repository and its worktree, both in the folder.
	put("both/far/repo/.git/HEAD", "x")
	put("both/far/repo/.git/worktrees/w/gitdir", real("both/far/w/.git")+"\n")
	put("both/far/repo/.git/worktrees/w/commondir", "../..\n")
	put("both/far/w/.git", "gitdir: "+real("both/far/repo/.git/worktrees/w")+"\n")
	// One whose worktree is elsewhere, there, gone, or gone and locked.
	put("away/far/repo/.git/worktrees/w/gitdir", filepath.Join(outside, "far/deep/x")+"\n")
	put("gone/far/repo/.git/worktrees/w/gitdir", filepath.Join(outside, "missing/.git")+"\n")
	put("lock/far/repo/.git/worktrees/w/gitdir", filepath.Join(outside, "missing/.git")+"\n")
	put("lock/far/repo/.git/worktrees/w/locked", "")
	put("common/far/repo/.git/commondir", filepath.Join(inst, "proj/.git")+"\n")
	put("core/far/repo/.git/config", "[core]\n\tbare = false\n\tworktree = "+outside+"\n")
	put("corein/far/repo/.git/config", "[core]\n\tworktree = ../../repo\n[other]\n\tworktree = "+outside+"\n")
	for _, d := range []string{"objects", "refs"} {
		put("bare/far/repo.git/"+d+"/x", "x")
	}
	put("bare/far/repo.git/HEAD", "x")
	put("bare/far/repo.git/worktrees/w/gitdir", filepath.Join(outside, "far/deep/x")+"\n")
	// A submodule's .git names a folder inside.
	put("sub/far/repo/.git/modules/m/config", "[core]\n\tworktree = ../../../m\n")
	put("sub/far/repo/m/.git", "gitdir: ../.git/modules/m\n")
	put("modgone/far/m/.git", "gitdir: ../missing\n")
	for _, tc := range []struct{ path, want, why string }{
		{"clone", VerdictNone, ""},
		{"clone/far", VerdictNone, ""},
		{"both", VerdictNone, ""},
		{"gone", VerdictNone, ""},
		{"corein", VerdictNone, ""},
		{"sub", VerdictNone, ""},
		{"modgone", VerdictNone, ""},
		{"inst", VerdictDeny, "record of a niwa instance"},
		{"wt", VerdictDeny, "tied to a repository"},
		{"both/far/w/..", VerdictNone, ""},
		{"away", VerdictDeny, "tied to a repository"},
		{"lock", VerdictDeny, "tied to a repository"},
		{"common", VerdictDeny, "tied to a repository"},
		{"core", VerdictDeny, "tied to a repository"},
		{"bare", VerdictDeny, "tied to a repository"},
	} {
		wantVerdict(t, tc.path, decideTakes("rm -rf "+real(tc.path), "/bin/bash", inst, env, b), tc.want, strings.Fields(tc.why)...)
	}
	// The first level stays as it was.
	wantVerdict(t, "the clone itself", decideTakes("rm -rf "+real("clone/far/one"), "/bin/bash", inst, env, b), VerdictDeny)
	// The inside of a repository, by rm and by git clean.
	for cmd, want := range map[string]string{
		"rm -rf proj/build": VerdictNone, "rm -rf proj/build/_deps": VerdictNone, "rm -rf proj/build/_deps/lib": VerdictDeny,
		"git -C proj clean -fdx build": VerdictNone,
	} {
		wantVerdict(t, cmd, decideTakes(cmd, "/bin/bash", inst, env, b), want)
	}
	writeFile(t, filepath.Join(inst, "proj/build/i/.niwa/instance.json"), "{}")
	for _, cmd := range []string{"rm -rf proj/build", "git -C proj clean -fdx build"} {
		wantVerdict(t, cmd, decideTakes(cmd, "/bin/bash", inst, env, b), VerdictDeny, "record of a niwa instance")
	}
	// A temporary folder with a home in it isn't one for throwaway folders.
	env.AccountHome = real("home")
	wantVerdict(t, "a home in it", decideTakes("rm -rf "+real("clone"), "/bin/bash", inst, env, b), VerdictDeny)
}

// A move from where the whole list counts to where the shorter one does is
// judged by all the folder holds.
func TestTreesMove(t *testing.T) {
	env, inst, temp := treesFixture(t)
	writeFile(t, filepath.Join(temp, "t/far/.git/HEAD"), "x")
	writeFile(t, filepath.Join(env.Home, ".claude/jobs/a/tmp/x"), "x")
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	for _, tc := range []struct{ cmd, want string }{
		{"mv work/clones " + temp, VerdictDeny},
		{"mv work/clones " + temp + "/x", VerdictDeny},
		{"mv -t " + temp + " work/clones", VerdictDeny},
		{"mv --target-directory=" + temp + " work/plain work/clones", VerdictDeny},
		{"mv work/clo* " + temp, VerdictDeny},
		{"mv -t" + temp + " work/clo*", VerdictDeny},
		{"mv -vt " + temp + " work/clo*", VerdictDeny},
		{"mv --target-directory " + temp + " work/clo*", VerdictDeny},
		{"mv --target-dir=" + temp + " work/clo*", VerdictDeny},
		{"mv work/clo* -t " + temp, VerdictDeny},
		{"mv -S .old work/clo* " + temp, VerdictDeny},
		{"mv work/clo* " + temp + " -v", VerdictDeny},
		{"mv -vt " + temp + " work/clones", VerdictDeny},
		{"mv work/clones -t " + temp, VerdictDeny},
		{"mv work/clones " + temp + " -v", VerdictDeny},
		{"mv -vt " + temp + " work/pl*", VerdictNone},
		{"mv -vt work/plain work/clo*", VerdictNone},
		{"mv -t work/plain -- work/clo* " + temp + "/t", VerdictNone},
		{"mv work/clones proj/build/", VerdictDeny},
		{"mv work/clones ~/.claude/jobs/a/tmp/", VerdictDeny},
		{"mv work/plain " + temp, VerdictNone},
		{"mv work/clones ~/kept", VerdictNone},
		{"mv " + temp + "/t " + temp + "/u", VerdictNone},
		{"mv " + temp + "/t work/", VerdictNone},
		{"mv proj/build " + temp, VerdictNone},
	} {
		wantVerdict(t, tc.cmd, decideTakes(tc.cmd, "/bin/bash", inst, env, b), tc.want)
	}
}

// The look ends at its bounds, at a mount and at what it can't read, each with
// a reason of its own.
func TestTreesBounds(t *testing.T) {
	env, inst, temp := treesFixture(t)
	env.Cwd = inst
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	for i := range 40 {
		writeFile(t, filepath.Join(inst, "work/many", fmt.Sprint(i), "x"), "x")
	}
	old := maxTreeEntries
	defer func() { maxTreeEntries = old }()
	maxTreeEntries = 30
	v := decideTakes("rm -rf work/many", "/bin/bash", inst, env, b)
	wantVerdict(t, "too many entries", v, VerdictDeny, "work/many", "too large to check", "one by one")
	wantVerdict(t, "a smaller folder", decideTakes("rm -rf work/plain", "/bin/bash", inst, env, b), VerdictNone)
	maxTreeEntries = 100
	wantVerdict(t, "the same folder twice", decideTakes("rm -rf work/many; rm -rf work/many", "/bin/bash", inst, env, b), VerdictNone)
	maxTreeEntries = old

	o := Floor().ShellopsOptions()
	o.Cwd = inst
	r := ClassifyLine("rm -rf work/plain", o)
	if ops := TreeWrites(r, nil, env, 0); len(ops) != 1 || ops[0].Reason != ReasonTreeTime {
		t.Errorf("out of time: %v", ops)
	}
	r = ClassifyLine("rm -f work/plain/far/deep/x", o)
	if ops := TreeWrites(r, nil, env, 0); len(ops) != 0 {
		t.Errorf("a file, out of time: %v", ops)
	}
	// The time is looked at before each target, whatever it is.
	r = ClassifyLine("rm -rf work/missing work/plain", o)
	if ops := TreeWrites(r, nil, env, 0); len(ops) != 1 || ops[0].Shown != `"work/missing"` {
		t.Errorf("a missing folder, out of time: %v", ops)
	}

	// It runs out inside a folder too.
	t.Run("time", func(t *testing.T) {
		defer mounts.SetListForTest(func() ([]string, error) { time.Sleep(TreeLimit + 1); return []string{"/"}, nil })()
		r := ClassifyLine("rm -rf work/plain", o)
		synctest.Test(t, func(t *testing.T) {
			ops := TreeWrites(r, nil, env, TreeLimit)
			if len(ops) != 1 || ops[0].Reason != ReasonTreeTime || !strings.HasSuffix(ops[0].Shown, `work/plain"`) {
				t.Errorf("out of time in the folder: %+v", ops)
			}
		})
	})
	t.Run("mounts", func(t *testing.T) {
		defer mounts.SetListForTest(func() ([]string, error) { return nil, errors.New("unreadable") })()
		wantVerdict(t, "no list of mounts", decideTakes("rm -rf work/plain", "/bin/bash", inst, env, b), VerdictDeny, "work/plain", "or the list of mounts")
	})

	mnt := filepath.Join(temp, "t/far/disk")
	writeFile(t, filepath.Join(mnt, "x"), "x")
	t.Cleanup(mounts.SetListForTest(func() ([]string, error) { return []string{"/", mnt}, nil }))
	wantVerdict(t, "a mount", decideTakes("rm -rf "+filepath.Join(temp, "t"), "/bin/bash", inst, env, b), VerdictDeny, "is a mount")

	if os.Geteuid() != 0 {
		shut := filepath.Join(inst, "work/plain/far")
		if err := os.Chmod(shut, 0); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(shut, 0o755)
		wantVerdict(t, "a folder it can't read", decideTakes("rm -rf work/plain", "/bin/bash", inst, env, b), VerdictDeny, "can't read all of")
	}
}

// The session's record gives each cause of a refused folder in its own words,
// with no path.
func TestTreesSteps(t *testing.T) {
	env, inst, temp := treesFixture(t)
	env.Cwd = inst
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	writeFile(t, filepath.Join(temp, "zzinst/far/.niwa/instance.json"), "{}")
	writeFile(t, filepath.Join(temp, "zztied/far/w/.git"), "gitdir: "+filepath.Join(inst, "proj/.git/worktrees/w")+"\n")
	mnt := filepath.Join(temp, "zzmount/far/disk")
	writeFile(t, filepath.Join(mnt, "x"), "x")
	list := func(slow time.Duration, err error) func() ([]string, error) {
		return func() ([]string, error) {
			time.Sleep(slow)
			return []string{"/", mnt}, err
		}
	}
	old := maxTreeEntries
	t.Cleanup(func() { maxTreeEntries = old })
	seen := map[string]bool{}
	for _, tc := range []struct {
		folder  string
		entries int
		mounts  func() ([]string, error)
		want    string
	}{
		{"work/notes", old, list(0, nil), reasonTree},
		{"work/clones", old, list(0, nil), reasonTreeRepo},
		{temp + "/zztied", old, list(0, nil), reasonTreeTied},
		{temp + "/zzinst", old, list(0, nil), reasonTreeInstance},
		{temp + "/zzmount", old, list(0, nil), reasonTreeMount},
		{"work/plain", old, list(0, errors.New("unreadable")), reasonTreeUnread},
		{"work/plain", 1, list(0, nil), reasonTreeMany},
		{"work/plain", old, list(time.Hour, nil), reasonTreeTime},
	} {
		maxTreeEntries = tc.entries
		restore := mounts.SetListForTest(tc.mounts)
		var v Verdict
		synctest.Test(t, func(t *testing.T) {
			v = decideTakes("rm -rf "+tc.folder, "/bin/bash", inst, env, b)
		})
		restore()
		want := gaterecord.Step{Operation: "gate-write", Verdict: VerdictDeny, Reason: strings.Replace(tc.want, pathMark, "this path", 1)}
		if st := oneStep(t, tc.folder, v); !reflect.DeepEqual(st, want) {
			t.Errorf("%s:\n got %+v\nwant %+v", tc.folder, st, want)
		}
		seen[tc.want] = true
	}
	if len(seen) != len(treeReasons) {
		t.Errorf("%d causes covered, want %d", len(seen), len(treeReasons))
	}
}

// A target's fate changes neither the line's writes nor how many there are.
func TestTreesFateStaysApart(t *testing.T) {
	o := Floor().ShellopsOptions()
	o.Cwd = "/w"
	for _, cmd := range []string{"rm -rf a; rm a", "mv a b; mv a c", "find a -delete; rm -rf a"} {
		r := ClassifyLine(cmd, o)
		if len(r.Gone) == 0 {
			t.Errorf("%s: no target goes", cmd)
		}
		for _, w := range r.Writes {
			if w.Fate != (shellops.Fate{}) {
				t.Errorf("%s: %s has a fate among the writes", cmd, w.Path)
			}
		}
	}
	for _, tc := range [][2]string{
		{"rm -rf a; rm a", "rm a; rm a"},
		{"for f in a b; do rm -rf $f/x; rm $f/x; done", "for f in a b; do rm $f/x; rm $f/x; done"},
		{"for f in a b; do mv $f/x y; done; for f in a b; do rm -rf $f/x; done", "for f in a b; do mv $f/x y; done; for f in a b; do rm $f/x; done"},
	} {
		if got, want := len(ClassifyLine(tc[0], o).Writes), len(ClassifyLine(tc[1], o).Writes); got != want || got == 0 {
			t.Errorf("%s: %d writes, want %d", tc[0], got, want)
		}
	}
}

// Loops over the same paths count once whatever each does with them, and each
// is still judged by what it does.
func TestTreesRepeatedLoops(t *testing.T) {
	env, inst, temp := treesFixture(t)
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	names := func(n int) string {
		var s strings.Builder
		for i := range n {
			fmt.Fprintf(&s, " d%d", i)
		}
		return s.String()
	}
	loop := func(list, body string) string { return "for f in " + list + "; do " + body + "; done" }
	some := names(90)
	rm, last := loop(some, `rm -rf "$f"/x`), loop(some+" work/clones/far", `rm -rf "$f"/one`)
	for what, line := range map[string]string{
		"a file, a folder": loop(some, `rm -f "$f"/x`) + "; " + rm + "; " + last,
		"a folder, a file": rm + "; " + loop(some, `rm -f "$f"/x`) + "; " + last,
		"two places":       loop(some, `mv "$f"/x work/plain`) + "; " + loop(some, `mv "$f"/x work/tool`) + "; " + last,
	} {
		wantVerdict(t, what, decideTakes(line, "/bin/bash", inst, env, b), VerdictDeny)
	}
	list := names(110) + " work/clones"
	near, far := loop(list, `mv "$f"/far work/plain`), loop(list, `mv "$f"/far `+temp)
	file, folder := loop(list, `rm -f "$f"/far`), loop(list, `rm -rf "$f"/far`)
	for _, tc := range []struct{ what, one, two, want string }{
		{"the removal", near, folder, VerdictDeny},
		{"the move", far, file, VerdictDeny},
		{"both", far, folder, VerdictDeny},
		{"neither", near, file, VerdictNone},
	} {
		wantVerdict(t, tc.what+", move first", decideTakes(tc.one+"; "+tc.two, "/bin/bash", inst, env, b), tc.want)
		wantVerdict(t, tc.what+", removal first", decideTakes(tc.two+"; "+tc.one, "/bin/bash", inst, env, b), tc.want)
	}
}

// A line refused already, whoever asks, isn't looked at further, and its
// verdict and reason are the same as with the look.
func TestTreesAfterARefusal(t *testing.T) {
	env, inst, _ := treesFixture(t)
	env.Cwd = inst
	o := Floor().ShellopsOptions()
	o.Cwd = inst
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	for _, tc := range []struct {
		cmd    string
		looked bool
	}{
		{"rm -rf .claude work/clones", false},
		{"rm -rf work/clones .claude", false},
		{"rm -rf work/clones; echo x > .claude/settings.json", false},
		{"rm -rf work/clones", true},
	} {
		r := ClassifyLine(tc.cmd, o)
		ws := append(append([]shellops.WriteTarget{}, r.Writes...), LineGlobWrites(r)...)
		before := ResolveWrites(ws, func() ([]shellops.LiftTarget, string) { return shellops.LiftLine(tc.cmd, r) }, env)
		all, got := TreeWrites(r, nil, env, time.Minute), TreeWrites(r, before, env, time.Minute)
		if len(all) == 0 || len(got) > 0 != tc.looked {
			t.Errorf("%s: %d finds, %d with the line's own", tc.cmd, len(all), len(got))
		}
		decide := func(added []shellops.Operation) Verdict {
			ops := append(append([]shellops.Operation{}, before...), added...)
			return Decide(Input{Operations: ops, Commands: r.Commands, Instance: env.Instance, Text: tc.cmd}, Floor(), binder(b), "default")
		}
		with, without := decide(all), decide(got)
		if with.Verdict != VerdictDeny || with.Verdict != without.Verdict || with.Reason != without.Reason || with.Rule != without.Rule || with.LogReason != without.LogReason {
			t.Errorf("%s: %s (%s), with the look %s (%s)", tc.cmd, without.Verdict, without.Reason, with.Verdict, with.Reason)
		}
	}
}

// A write a role may lift, or another kind of operation, leaves the look on.
func TestTreesAfterALiftableWrite(t *testing.T) {
	env, inst, _ := treesFixture(t)
	env.Cwd = inst
	o := Floor().ShellopsOptions()
	o.Cwd = inst
	r := ClassifyLine("rm -rf work/clones", o)
	for _, op := range []shellops.Operation{
		{Kind: shellops.GateWrite, LiftPaths: []string{"public/a/.niwa/x"}},
		{Kind: shellops.GateWrite, LiftFull: []string{"public/a/.niwa/x"}},
		{Kind: shellops.GateWrite, GlobOver: true, GlobRoot: "public/a"},
		{Kind: shellops.ForcePush},
	} {
		if len(TreeWrites(r, []shellops.Operation{op}, env, time.Minute)) == 0 {
			t.Errorf("no look after %+v", op)
		}
	}
	if len(TreeWrites(r, []shellops.Operation{{Kind: shellops.GateWrite}}, env, time.Minute)) != 0 {
		t.Error("a look after a write nobody lifts")
	}
}

// A submodule goes with a folder when its git folder stays in the repository
// around it.
func TestTreesSubmodules(t *testing.T) {
	env, inst, temp := treesFixture(t)
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	put := func(p, text string) { t.Helper(); writeFile(t, filepath.Join(inst, p), text) }
	// module puts a submodule at the folder at of proj, with the git folder of
	// that name, whose configuration is conf.
	module := func(at, name, conf string) {
		t.Helper()
		up := strings.Repeat("../", strings.Count(at, "/")+1)
		put("proj/"+at+"/.git", "gitdir: "+up+".git/modules/"+name+"\n")
		if conf != "" {
			put("proj/.git/modules/"+name+"/config", conf)
		}
	}
	work := func(up, at string) string { return "[core]\n\tworktree = " + up + at + "\n" }
	module("good/ext/lib", "good/lib", work("../../../../", "good/ext/lib"))
	put("proj/.git/index.lock", "")
	module("noconf/ext/lib", "noconf", "")
	module("notree/ext/lib", "notree", "[core]\n\tbare = false\n")
	module("other/ext/lib", "other", work("../../../", "good/ext/lib"))
	module("wt/ext/lib", "good/lib/worktrees/w", work("../../../../../../", "wt/ext/lib"))
	put("proj/.git/modules/good/lib/worktrees/w/commondir", "../..\n")
	put("proj/.git/modules/left/config", work("../../../", "left/ext/lib"))
	for _, m := range []string{"left", "other"} {
		for _, f := range []string{"HEAD", "objects/x", "refs/x"} {
			put("proj/.git/modules/"+m+"/"+f, "x")
		}
	}
	// One in a submodule, whose own git folder is the repository's around it.
	put("proj/good/ext/lib/deep/ext/in/.git", "gitdir: ../../../../../../.git/modules/good/lib/modules/in\n")
	put("proj/.git/modules/good/lib/modules/in/config", work("../../../../../../", "good/ext/lib/deep/ext/in"))
	// The git folder is a worktree's, or lies beside modules or in another repository.
	put("proj/tree/ext/lib/.git", "gitdir: ../../../.git/worktrees/t\n")
	put("proj/.git/worktrees/t/config", work("../../../", "tree/ext/lib"))
	put("proj/else/ext/lib/.git", "gitdir: "+filepath.Join(inst, "work/clones/far/one/.git/modules/m")+"\n")
	put("work/clones/far/one/.git/modules/m/config", "[core]\n\tworktree = "+filepath.Join(inst, "proj/else/ext/lib")+"\n")
	// The git folder is in the folder that goes.
	put("proj/goes/ext/lib/.git", "gitdir: ../../kept\n")
	put("proj/goes/kept/config", "[core]\n\tworktree = ../ext/lib\n")
	for _, tc := range []struct{ cmd, want string }{
		{"rm -rf proj/good", VerdictNone},
		{"rm -rf proj/good/ext/lib/deep", VerdictNone},
		{"find proj/good -delete", VerdictNone},
		{"rm -rf proj/noconf", VerdictDeny},
		{"rm -rf proj/notree", VerdictDeny},
		{"rm -rf proj/other", VerdictDeny},
		{"rm -rf proj/wt", VerdictDeny},
		{"rm -rf proj/tree", VerdictDeny},
		{"rm -rf proj/else", VerdictDeny},
		{"rm -rf proj/goes", VerdictDeny},
		{"rm -rf proj/good proj/.git", VerdictDeny},
		{"rm -rf proj/good proj/.git/modules", VerdictDeny},
		{"rm -rf proj/.git/modules/good; rm -rf proj/good", VerdictDeny},
		{"rm -rf proj/good && rm -rf proj/.git/mod*", VerdictDeny},
		{"rm -rf proj/good; mv proj/.git/modules work/plain", VerdictDeny},
		{"rm -rf proj/good; cd proj/.git && rm -rf modules", VerdictDeny},
		{"rm -rf proj/good; find proj/.git/modules -mindepth 1 -delete", VerdictDeny},
		{"rm -rf proj/good; find proj/.git/modules -type f -delete", VerdictDeny},
		{`rm -rf proj/good; mv proj/.git/modules "$X"`, VerdictDeny},
		{`mv proj/.git/modules/good/lib "$(mktemp -d)"; rm -rf proj/good`, VerdictDeny},
		{"rm -rf proj/good; rm -f proj/.git/modules/good/lib/conf*", VerdictDeny},
		{"rm -rf proj/good; rm -f proj/.git/modules/good/lib/config", VerdictDeny},
		{"rm -rf proj/good; rm -rf proj/.git/modules/go*", VerdictDeny},
		{"rm -rf proj/good; rm -f proj/.git/mod*/*/*/config", VerdictDeny},
		// Others of the line's targets leave it as it is.
		{"rm -rf proj/good; rm -f proj/.git/*.lock", VerdictNone},
		{"cd proj/.git && rm -rf ../good && rm -f *.lock", VerdictNone},
		{"rm -rf proj/good; rm -f proj/.git/modules/*/*/*.lock", VerdictNone},
		{"rm -rf proj/good; rm -f proj/.git/none*", VerdictNone},
		{"rm -rf proj/good; rm -f proj/.git/modules/other/config", VerdictNone},
		{"rm -rf proj/good; rm -f proj/.git/index.lock", VerdictNone},
		{"rm -rf proj/good; cp -r work/plain proj/build", VerdictNone},
		{"rm -rf proj/good; find proj/build -name '*.o' -delete", VerdictNone},
		{"rm -rf proj/good; echo x > proj/notes", VerdictNone},
		// A git folder left over from a submodule that is gone.
		{"rm -rf proj/.git/modules/left", VerdictNone},
		{"rm -rf proj/.git/modules/other", VerdictDeny},
		{"rm -rf proj", VerdictDeny},
		{"rm -rf proj/good/ext/lib", VerdictDeny},
		{"rm -rf proj/good/ext", VerdictNone},
	} {
		wantVerdict(t, tc.cmd, decideTakes(tc.cmd, "/bin/bash", inst, env, b), tc.want)
	}
	// A pattern with too many matches is refused for that.
	for i := range MaxGlobMatches {
		put(fmt.Sprint("proj/.git/", i, ".lock"), "")
	}
	wantVerdict(t, "too many matches", decideTakes("rm -rf proj/good; rm -f proj/.git/*.lock", "/bin/bash", inst, env, b), VerdictDeny, "matches more than the gate can check")
	// The same in the temporary folder, and with a git folder nobody can read.
	writeFile(t, filepath.Join(temp, "r/.git/modules/m/config"), "[core]\n\tworktree = ../../../lib/ext/m\n")
	writeFile(t, filepath.Join(temp, "r/lib/ext/m/.git"), "gitdir: ../../../.git/modules/m\n")
	wantVerdict(t, "in the temporary folder", decideTakes("rm -rf "+filepath.Join(temp, "r/lib"), "/bin/bash", inst, env, b), VerdictNone)
	if os.Geteuid() != 0 {
		shut := filepath.Join(inst, "proj/.git/modules/good")
		if err := os.Chmod(shut, 0); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(shut, 0o755)
		wantVerdict(t, "a git folder it can't read", decideTakes("rm -rf proj/good", "/bin/bash", inst, env, b), VerdictDeny)
	}
}

// A submodule may go with the whole clone it belongs to, where that clone may.
func TestTreesSubmodulesWithTheirClone(t *testing.T) {
	env, inst, temp := treesFixture(t)
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	// clone makes a clone at root with the submodule ext/m, and in that ext/in.
	clone := func(root string) {
		t.Helper()
		put := func(p, text string) { t.Helper(); writeFile(t, filepath.Join(root, p), text) }
		put(".git/HEAD", "x")
		put(".git/modules/m/config", "[core]\n\tworktree = ../../../ext/m\n")
		put("ext/m/.git", "gitdir: ../../.git/modules/m\n")
		put(".git/modules/m/modules/in/config", "[core]\n\tworktree = ../../../../../ext/m/ext/in\n")
		put("ext/m/ext/in/.git", "gitdir: ../../../../.git/modules/m/modules/in\n")
	}
	for _, root := range []string{
		filepath.Join(temp, "a/far/repo"), filepath.Join(temp, "tied/far/repo"), filepath.Join(temp, "half/far/repo"),
		filepath.Join(temp, "wrong/far/repo"), filepath.Join(inst, "proj/build/far/repo"), filepath.Join(inst, "work/a/far/repo"),
	} {
		clone(root)
	}
	// One with a worktree elsewhere, one whose inner submodule has its git
	// folder beside the modules, and one whose outer submodule does.
	writeFile(t, filepath.Join(temp, "tied/far/repo/.git/worktrees/w/gitdir"), filepath.Join(inst, "work/plain/far/deep/x")+"\n")
	writeFile(t, filepath.Join(temp, "half/far/repo/.git/kept/HEAD"), "x")
	writeFile(t, filepath.Join(temp, "half/far/repo/ext/m/ext/in/.git"), "gitdir: ../../../../.git/kept\n")
	writeFile(t, filepath.Join(temp, "wrong/kept/HEAD"), "x")
	writeFile(t, filepath.Join(temp, "wrong/far/repo/ext/m/.git"), "gitdir: ../../../../kept\n")
	// A clone that keeps its git folder in a folder of its work tree.
	writeFile(t, filepath.Join(temp, "own/far/repo/.git"), "gitdir: ext/own\n")
	writeFile(t, filepath.Join(temp, "own/far/repo/ext/own/modules/m/HEAD"), "x")
	writeFile(t, filepath.Join(temp, "own/far/repo/ext/m/.git"), "gitdir: ../own/modules/m\n")
	// One that keeps it in another folder.
	writeFile(t, filepath.Join(temp, "sep/far/repo/.git"), "gitdir: "+filepath.Join(temp, "kept/far/g")+"\n")
	writeFile(t, filepath.Join(temp, "kept/far/g/modules/m/config"), "[core]\n\tworktree = "+filepath.Join(temp, "sep/far/repo/ext/m")+"\n")
	writeFile(t, filepath.Join(temp, "sep/far/repo/ext/m/.git"), "gitdir: "+filepath.Join(temp, "kept/far/g/modules/m")+"\n")
	in := func(p string) string { return filepath.Join(temp, p) }
	for _, tc := range []struct{ cmd, want, why string }{
		{"rm -rf " + in("a"), VerdictNone, ""},
		{"rm -rf " + in("a/far"), VerdictNone, ""},
		{"find " + in("a") + " -delete", VerdictNone, ""},
		{"rm -rf proj/build", VerdictNone, ""},
		{"git -C proj clean -ffdx build", VerdictNone, ""},
		// Where a plain clone is refused, and a clone that may not go itself.
		{"rm -rf work/a", VerdictDeny, "is a repository"},
		{"mv work/a " + in("b"), VerdictDeny, "is a repository"},
		{"rm -rf " + in("a/far/repo"), VerdictDeny, ""},
		{"rm -rf " + in("tied"), VerdictDeny, "tied to a repository"},
		{"rm -rf " + in("half"), VerdictDeny, "is a repository"},
		{"rm -rf " + in("wrong"), VerdictDeny, "is a repository"},
		// The submodule and the clone, each named by itself.
		{"rm -rf " + in("a/far/repo/ext") + " " + in("a"), VerdictNone, ""},
		{"rm -rf " + in("a") + " " + in("a/far/repo/ext"), VerdictNone, ""},
		{"rm -rf " + in("a/far/repo/ext") + " && echo ok && rm -rf " + in("a"), VerdictNone, ""},
		{"rm -rf " + in("a/far/repo/ext") + "; mv " + in("a") + " " + in("b"), VerdictNone, ""},
		{"rm -rf " + in("a/far/repo/ext/m/ext") + " " + in("a/far/repo/ext"), VerdictNone, ""},
		{"rm -rf " + in("a/far/repo/ext") + " " + in("a/far/repo/.git/modules/m") + " " + in("a"), VerdictDeny, "is a repository"},
		{"rm -rf " + in("a/far/repo/ext") + " " + in("tied"), VerdictDeny, "tied to a repository"},
		// The clone stays.
		{"rm -rf " + in("sep/far/repo/ext"), VerdictNone, ""},
		{"rm -rf " + in("sep/far/repo/ext") + " " + in("kept"), VerdictDeny, "is a repository"},
		{"rm -rf " + in("own/far/repo/ext"), VerdictDeny, "is a repository"},
		{"rm -rf " + in("a/far/repo/ext"), VerdictNone, ""},
		{"rm -rf " + in("a/far/repo/ext") + " " + in("a/far/repo/.git/modules/m"), VerdictDeny, "is a repository"},
		{"rm -rf " + in("a/far/repo/ext/m/ext") + " " + in("a/far/repo/.git/modules/m/modules/in"), VerdictDeny, "is a repository"},
		{"rm -rf " + in("a/far/repo/ext") + " " + in("a/far/repo/.git/modules"), VerdictDeny, "is a repository"},
	} {
		wantVerdict(t, tc.cmd, decideTakes(tc.cmd, "/bin/bash", inst, env, b), tc.want, strings.Fields(tc.why)...)
	}
}

// A pattern names what it matches, or the folder it starts in past the bound.
func TestTreesNamedByAPattern(t *testing.T) {
	env, inst, _ := treesFixture(t)
	dir := filepath.Join(inst, "work/locks")
	for i := range MaxGlobMatches {
		writeFile(t, filepath.Join(dir, fmt.Sprint(i, ".lock")), "")
	}
	o := Floor().ShellopsOptions()
	o.Cwd = inst
	env.Cwd = inst
	r := ClassifyLine("rm -f work/locks/*.lock; rm -f work/locks/*.lock", o)
	at := func(limit time.Duration) ([][]string, bool) {
		return newTreeLook(env, time.Now().Add(limit), maxTreeEntries).named(GlobWrites(r.Commands))
	}
	if got, ok := at(time.Minute); !ok || len(got) != MaxGlobMatches {
		t.Errorf("at the bound: %d places, %v", len(got), ok)
	}
	if got, ok := at(0); ok {
		t.Errorf("out of time: %d places", len(got))
	}
	writeFile(t, filepath.Join(dir, "more.lock"), "")
	if got, ok := at(time.Minute); !ok || len(got) != 1 || !slices.Equal(got[0], splitFold(resolvePath(dir))) {
		t.Errorf("past the bound: %d places, %v", len(got), ok)
	}
}

func TestTreesReasonsFit(t *testing.T) {
	for r, why := range treeReasons {
		if len(why) > 330 || !strings.HasPrefix(why, "gate-write: ") || strings.Count(why, pathMark) != 1 {
			t.Errorf("%s: %d bytes: %s", r, len(why), why)
		}
	}
	if TreeLimit >= 2700*time.Millisecond {
		t.Error("the look leaves the verdict no time")
	}
}
