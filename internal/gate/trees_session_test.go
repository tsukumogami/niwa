package gate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/mounts"
)

const treesSession = "0a1b2c3d-1111-4222-8333-444444444444"

// sessionFixture is treesFixture with a session whose own scratch folder it
// returns too.
func sessionFixture(t *testing.T) (env PathEnv, inst, scratch string) {
	t.Helper()
	env, inst, _ = treesFixture(t)
	env.AccountHome, env.SessionID = env.Home, treesSession
	scratch = filepath.Join(env.Home, ".claude/jobs/0a1b2c3d/tmp")
	putTrials(t, scratch, inst)
	return env, inst, scratch
}

// putTrials puts folders with a clone, a worktree and a workspace in at.
func putTrials(t *testing.T, at, inst string) {
	t.Helper()
	put := func(p, text string) { t.Helper(); writeFile(t, filepath.Join(at, p), text) }
	put("one/c/.git/HEAD", "x")
	put("two/far/c/.git/HEAD", "x")
	put("names/far/.claude/x", "x")
	put("both/repo/.git/worktrees/w/gitdir", filepath.Join(at, "both/w/.git")+"\n")
	put("both/repo/.git/worktrees/w/commondir", "../..\n")
	put("both/w/.git", "gitdir: "+filepath.Join(at, "both/repo/.git/worktrees/w")+"\n")
	put("away/repo/.git/worktrees/w/gitdir", filepath.Join(inst, "work/plain/far/deep/x")+"\n")
	put("wt/w/.git", "gitdir: "+filepath.Join(inst, "proj/.git/worktrees/w")+"\n")
	put("ws/far/.niwa/workspace.toml", "[workspace]\n")
	put("inst/far/.niwa/instance.json", "{}")
	put("mount/far/x", "x")
}

// Below the calling session's own scratch folder a folder is judged as below
// the system's temporary one.
func TestTreesSessionScratch(t *testing.T) {
	env, inst, scratch := sessionFixture(t)
	t.Cleanup(mounts.SetListForTest(func() ([]string, error) {
		return []string{"/", filepath.Join(scratch, "mount/far")}, nil
	}))
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	for _, tc := range []struct{ cmd, want, why string }{
		{"rm -rf @/one", VerdictNone, ""},
		{"rm -rf @/two", VerdictNone, ""},
		{"rm -rf @/two/far", VerdictNone, ""},
		{"rm -rf @/names", VerdictNone, ""},
		{"rm -rf @/both", VerdictNone, ""},
		{"rm -rf @/ws", VerdictNone, ""},
		{"rm -rf @/one @/two", VerdictNone, ""},
		{"cd @ && rm -rf one", VerdictNone, ""},
		{"find @/two -delete", VerdictNone, ""},
		{"rm -rf @/one work/clones", VerdictDeny, "is a repository"},
		{"rm -rf @/away", VerdictDeny, "tied to a repository"},
		{"rm -rf @/wt", VerdictDeny, "tied to a repository"},
		{"rm -rf @/inst", VerdictDeny, "record of a niwa instance"},
		{"rm -rf @/mount", VerdictDeny, "is a mount"},
		{"rm -rf @/one/c", VerdictDeny, ""},
		{"rm -rf @", VerdictDeny, ""},
		{"rm -rf @/", VerdictDeny, ""},
		{"rm -rf @/one/../../tmp", VerdictDeny, ""},
		{"find @ -delete", VerdictDeny, ""},
		{"rm -rf @/..", VerdictDeny, ""},
		{"rm -rf " + filepath.Dir(scratch), VerdictDeny, ""},
		{"rm -rf " + filepath.Dir(filepath.Dir(scratch)), VerdictDeny, ""},
		{"mv work/clones @/", VerdictDeny, "is a repository"},
		{"mv work/plain @/", VerdictNone, ""},
		{"mv @/one @/three", VerdictNone, ""},
	} {
		cmd := strings.ReplaceAll(tc.cmd, "@", scratch)
		for _, shell := range inPlaceShells {
			wantVerdict(t, shell+": "+tc.cmd, decideTakes(cmd, shell, inst, env, b), tc.want, strings.Fields(tc.why)...)
		}
	}
	// With the workspace in it, it is no place for throwaway folders.
	env.WorkspaceRoot = filepath.Join(scratch, "ws/far")
	wantVerdict(t, "a workspace in it", decideTakes("rm -rf "+scratch+"/one", "/bin/bash", inst, env, b), VerdictDeny)
}

// The scratch folder itself, the job folder and those above get the whole list,
// with nothing in them but a clone that may go with its own folder.
func TestTreesSessionScratchItself(t *testing.T) {
	env, inst, temp := treesFixture(t)
	env.AccountHome, env.SessionID = env.Home, treesSession
	job := filepath.Join(env.Home, ".claude/jobs/0a1b2c3d")
	scratch := filepath.Join(job, "tmp")
	writeFile(t, filepath.Join(scratch, "one/c/.git/HEAD"), "x")
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	for _, tc := range []struct{ cmd, dir, want string }{
		{"rm -rf " + scratch, inst, VerdictDeny},
		{"rm -rf " + scratch + "/", inst, VerdictDeny},
		{"find " + scratch + " -delete", inst, VerdictDeny},
		{"rm -rf " + job, inst, VerdictDeny},
		{"rm -rf " + job + "/*", inst, VerdictDeny},
		{"rm -rf tmp", job, VerdictDeny},
		{"mv " + scratch + " " + temp + "/x", inst, VerdictDeny},
		{"rm -rf " + scratch + "/*", inst, VerdictNone},
		{"rm -rf " + scratch + "/one", inst, VerdictNone},
		{"mv " + scratch + "/one " + temp + "/x", inst, VerdictNone},
	} {
		for _, shell := range inPlaceShells {
			v := decideTakes(tc.cmd, shell, tc.dir, env, b)
			wantVerdict(t, shell+": "+tc.cmd, v, tc.want)
			if tc.want == VerdictDeny && !strings.Contains(v.Reason, "is a repository in a folder") {
				t.Errorf("%s: %s: refused for another reason: %s", shell, tc.cmd, v.Reason)
			}
		}
	}

	// git clean takes only what lies in its own repository, here the home.
	writeFile(t, filepath.Join(env.Home, ".git/HEAD"), "x")
	noID := env
	noID.SessionID = ""
	for _, shell := range inPlaceShells {
		one := "git clean -ffdx " + scratch + "/one"
		wantVerdict(t, shell+": "+one, decideTakes(one, shell, env.Home, env, b), VerdictNone)
		wantVerdict(t, shell+", no id: "+one, decideTakes(one, shell, env.Home, noID, b), VerdictDeny, "is a repository in a folder")
		all := "git clean -ffdx " + scratch
		wantVerdict(t, shell+": "+all, decideTakes(all, shell, env.Home, env, b), VerdictDeny, "is a repository in a folder")
	}
}

// A folder that may not go in one of the scratch folders may not go in the
// other either, once it was moved there.
func TestTreesSessionScratchMoved(t *testing.T) {
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	for _, tc := range []struct{ folder, why string }{
		{"inst", "record of a niwa instance"},
		{"wt", "tied to a repository"},
		{"away", "tied to a repository"},
	} {
		for _, way := range []string{"scratch to scratch", "scratch to temp", "temp to scratch"} {
			env, inst, scratch := sessionFixture(t)
			temp := tempFolders()[0]
			putTrials(t, temp, inst)
			from, to := scratch, scratch
			switch way {
			case "scratch to temp":
				to = temp
			case "temp to scratch":
				from = temp
			}
			to = filepath.Join(to, "moved")
			if err := os.Rename(filepath.Join(from, tc.folder), to); err != nil {
				t.Fatal(err)
			}
			for _, shell := range inPlaceShells {
				for _, cmd := range []string{"rm -r " + to, "find " + to + " -delete"} {
					wantVerdict(t, shell+": "+tc.folder+", "+way+": "+cmd, decideTakes(cmd, shell, inst, env, b), VerdictDeny, strings.Fields(tc.why)...)
				}
			}
		}
	}
}

// No other session's folder counts, nor one a variable leads to, and an id the
// hook doesn't give in full names none.
func TestTreesSessionScratchIsItsOwn(t *testing.T) {
	env, inst, scratch := sessionFixture(t)
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	check := func(what, at, want string, env PathEnv) {
		t.Helper()
		wantVerdict(t, what, decideTakes("rm -rf "+at+"/one", "/bin/bash", inst, env, b), want)
	}
	check("its own", scratch, VerdictNone, env)

	other := filepath.Join(env.Home, ".claude/jobs/9f8e7d6c/tmp")
	putTrials(t, other, inst)
	check("another session's", other, VerdictDeny, env)

	e := env
	e.Home = filepath.Join(filepath.Dir(env.Home), "elsewhere")
	e.ClaudeConfigDir = filepath.Join(filepath.Dir(env.Home), "config")
	check("the account's, with HOME elsewhere", scratch, VerdictNone, e)
	for _, at := range []string{filepath.Join(e.Home, ".claude"), e.ClaudeConfigDir} {
		at = filepath.Join(at, "jobs/0a1b2c3d/tmp")
		putTrials(t, at, inst)
		check("where a variable leads", at, VerdictDeny, e)
	}

	e = env
	e.AccountHome = ""
	check("no account home", scratch, VerdictDeny, e)
	for _, id := range []string{
		"", "0a1b2c3d", "0a1b2c3d-", "0a1b2c", strings.ToUpper(treesSession), treesSession + "0",
		"0a1b2c3d/../../..", "../../..", "9f8e7d6c-1111-4222-8333-444444444444",
	} {
		e = env
		e.SessionID = id
		check("the id "+id, scratch, VerdictDeny, e)
	}
}

// A link anywhere on the way, and the folder doesn't count, by the link's path
// or by the one it leads to.
func TestTreesSessionScratchLinks(t *testing.T) {
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	for _, link := range []string{".claude", ".claude/jobs", ".claude/jobs/0a1b2c3d", ".claude/jobs/0a1b2c3d/tmp"} {
		env, inst, scratch := sessionFixture(t)
		at := filepath.Join(env.Home, link)
		moved := filepath.Join(filepath.Dir(env.Home), "moved")
		if err := os.Rename(at, moved); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(moved, at); err != nil {
			t.Fatal(err)
		}
		rest, err := filepath.Rel(at, scratch)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range []string{scratch, filepath.Join(moved, rest)} {
			wantVerdict(t, link+" is a link: "+p, decideTakes("rm -rf "+p+"/one", "/bin/bash", inst, env, b), VerdictDeny)
		}
	}
}

// The refusal of a clone names where one can be made so that it can go again,
// and that way passes.
func TestTreesCloneRefusalNamesAWay(t *testing.T) {
	env, inst, temp := treesFixture(t)
	if n := len(withPath(reasonTreeRepo, "")) - len(noPath) + maxShown; n > MaxReason {
		t.Errorf("with the longest path the refusal has %d bytes, and its end is cut", n)
	}
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	for _, shell := range inPlaceShells {
		wantVerdict(t, shell, decideTakes("rm -r work/clones", shell, inst, env, b), VerdictDeny,
			"leave the folder as it is and name it in your report", "; put test clones at /tmp/<dir>/<name>: rm -r /tmp/<dir> works")
		folder := filepath.Join(temp, "trial")
		wantVerdict(t, shell+": the clone", decideTakes("mkdir -p "+folder+" && git clone proj "+folder+"/clone", shell, inst, env, b), VerdictNone)
		writeFile(t, filepath.Join(folder, "clone/.git/HEAD"), "x")
		wantVerdict(t, shell+": the folder", decideTakes("rm -r "+folder, shell, inst, env, b), VerdictNone)
	}
}
