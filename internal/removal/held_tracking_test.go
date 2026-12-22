package removal

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// trackingFixture is a heldFixture for stale remote-tracking refs: ones whose
// branch is gone from the remote, at commits nothing there holds. The host's
// own git configuration is kept out of the reads.
func trackingFixture(t *testing.T) heldFixture {
	t.Helper()
	for _, k := range []string{"XDG_CONFIG_HOME", "GIT_CONFIG_GLOBAL", "GIT_CONFIG_SYSTEM"} {
		t.Setenv(k, "")
	}
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	return newHeldFixture(t)
}

// theirs pushes a branch of someone else's to the remote and returns its tip.
func (h heldFixture) theirs(t *testing.T, branch string) string {
	t.Helper()
	gitRun(t, h.other, "checkout", "-q", "-B", branch, "main")
	tip := commitFile(t, h.other, branch+".txt", branch+"\n", "work on "+branch)
	gitRun(t, h.other, "push", "-q", "-f", "origin", branch)
	return tip
}

// gone deletes branch from the remote; the clone still has its ref.
func (h heldFixture) gone(t *testing.T, branch string) {
	t.Helper()
	gitRun(t, h.remote, "update-ref", "-d", "refs/heads/"+branch)
}

// stale leaves the clone with a fetched ref of someone else's branch that is
// gone from the remote.
func (h heldFixture) stale(t *testing.T, branch string) string {
	t.Helper()
	tip := h.theirs(t, branch)
	gitRun(t, h.clone, "fetch", "-q", "origin")
	h.gone(t, branch)
	return tip
}

// inGoneWorktree runs do in a linked worktree of the clone on a new branch
// made from start, then removes the worktree and the branch, so no log in the
// clone but the pushed or fetched ref's own holds what was committed there.
func (h heldFixture) inGoneWorktree(t *testing.T, branch, start string, do func(wt string)) {
	t.Helper()
	wt := filepath.Join(h.instance, "gone-wt")
	gitRun(t, h.clone, "worktree", "add", "-q", "--no-track", "-b", branch, wt, start)
	do(wt)
	last := gitRun(t, wt, "symbolic-ref", "--short", "HEAD")
	gitRun(t, h.clone, "worktree", "remove", "--force", wt)
	gitRun(t, h.clone, "branch", "-q", "-D", last)
}

// refLog is the log file of a ref in the clone.
func (h heldFixture) refLog(ref string) string {
	return filepath.Join(h.clone, ".git", "logs", filepath.FromSlash(ref))
}

func (h heldFixture) judge(t *testing.T) Verdict {
	t.Helper()
	return Evaluate(context.Background(), h.unit(), h.policy(t))
}

// A stale copy of someone else's branch, one the clone only ever fetched,
// doesn't keep the instance (#1628).
func TestHeldLetsGoOfAStaleFetchedRef(t *testing.T) {
	for _, tc := range []struct {
		name string
		do   func(t *testing.T, h heldFixture)
	}{
		{"came with the clone", func(t *testing.T, h heldFixture) {
			h.theirs(t, "theirs")
			if err := os.RemoveAll(h.clone); err != nil {
				t.Fatal(err)
			}
			gitRun(t, h.instance, "clone", "-q", h.remoteURL, h.clone)
			h.gone(t, "theirs")
		}},
		{"fetched later", func(t *testing.T, h heldFixture) {
			h.stale(t, "theirs")
		}},
		{"fetched by name", func(t *testing.T, h heldFixture) {
			h.theirs(t, "theirs")
			gitRun(t, h.clone, "fetch", "-q", "--no-tags", "origin", "+refs/heads/theirs:refs/remotes/origin/theirs")
			h.gone(t, "theirs")
		}},
		{"force-pushed by someone else and fetched again", func(t *testing.T, h heldFixture) {
			h.theirs(t, "theirs")
			gitRun(t, h.clone, "fetch", "-q", "origin")
			gitRun(t, h.other, "commit", "-q", "--amend", "-m", "reworded")
			gitRun(t, h.other, "push", "-q", "-f", "origin", "theirs")
			gitRun(t, h.clone, "fetch", "-q", "origin")
			h.gone(t, "theirs")
		}},
		{"squash-merged, its lines then edited", func(t *testing.T, h heldFixture) {
			h.theirs(t, "theirs")
			gitRun(t, h.clone, "fetch", "-q", "origin")
			h.gone(t, "theirs")
			gitRun(t, h.other, "checkout", "-q", "main")
			commitFile(t, h.other, "theirs.txt", "theirs\n", "squash of theirs")
			commitFile(t, h.other, "theirs.txt", "edited since\n", "edit")
			gitRun(t, h.other, "push", "-q", "origin", "main")
		}},
		{"with inner worktrees", func(t *testing.T, h heldFixture) {
			h.stale(t, "theirs")
			innerWorktrees(t, h, "wt1", "wt2")
		}},
		{"reflogs always on", func(t *testing.T, h heldFixture) {
			h.stale(t, "theirs")
			gitRun(t, h.clone, "config", "core.logAllRefUpdates", "always")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := trackingFixture(t)
			tc.do(t, h)
			gitRun(t, h.clone, "rev-parse", "--verify", "refs/remotes/origin/theirs")
			if v := h.judge(t); v.Kind != Reap {
				t.Fatalf("verdict %s %+v; want a ref the clone only fetched let go", v.Kind, v.Checks)
			}
		})
	}
}

// A remote-tracking ref that may be the last copy of something made here, or
// one niwa can't tell about, keeps the instance and says why.
func TestHeldKeepsATrackingRefThatMayHoldWork(t *testing.T) {
	const (
		pushed     = "this clone pushed it"
		madeHere   = "it holds a commit this clone made or checked out"
		notAFetch  = "its log shows an update that isn't a fetch from its remote"
		emptyLog   = "its log is empty"
		badLog     = "its log can't be read"
		reflogsOff = "reflogs are off in this clone"
		noHeadLog  = "this clone has no log of HEAD"
	)
	// mine pushes a commit made in a worktree that is then removed: only the
	// ref's own log says where it came from.
	mine := func(t *testing.T, h heldFixture, to string) {
		h.inGoneWorktree(t, "theirs", "main", func(wt string) {
			commitFile(t, wt, "mine.txt", "mine\n", "my work")
			gitRun(t, wt, "push", "-q", to, "theirs")
		})
	}
	// byURL pushes a commit made in the clone itself by URL, which leaves no
	// push line, and deletes the branch, renamed to last first.
	byURL := func(t *testing.T, h heldFixture, last string) {
		gitRun(t, h.clone, "checkout", "-q", "-b", "theirs")
		commitFile(t, h.clone, "mine.txt", "mine\n", "my work")
		gitRun(t, h.clone, "push", "-q", h.remoteURL, "theirs")
		if last != "theirs" {
			gitRun(t, h.clone, "branch", "-m", "theirs", last)
		}
		gitRun(t, h.clone, "checkout", "-q", "main")
		gitRun(t, h.clone, "branch", "-q", "-D", last)
	}
	for _, tc := range []struct {
		name, why string
		do        func(t *testing.T, h heldFixture)
	}{
		{"pushed from the clone", pushed, func(t *testing.T, h heldFixture) {
			gitRun(t, h.clone, "checkout", "-q", "-b", "theirs")
			commitFile(t, h.clone, "mine.txt", "mine\n", "my work")
			gitRun(t, h.clone, "push", "-q", "origin", "theirs")
			gitRun(t, h.clone, "checkout", "-q", "main")
			gitRun(t, h.clone, "branch", "-q", "-D", "theirs")
		}},
		{"pushed from a worktree now gone", pushed, func(t *testing.T, h heldFixture) {
			mine(t, h, "origin")
		}},
		{"pushed, then fetched", pushed, func(t *testing.T, h heldFixture) {
			mine(t, h, "origin")
			gitRun(t, h.other, "fetch", "-q", "origin")
			gitRun(t, h.other, "checkout", "-q", "-b", "theirs", "origin/theirs")
			commitFile(t, h.other, "on-top.txt", "t\n", "on top")
			gitRun(t, h.other, "push", "-q", "origin", "theirs")
			gitRun(t, h.clone, "fetch", "-q", "origin")
		}},
		{"fetched, then pushed", pushed, func(t *testing.T, h heldFixture) {
			h.theirs(t, "theirs")
			gitRun(t, h.clone, "fetch", "-q", "origin")
			h.inGoneWorktree(t, "theirs", "origin/theirs", func(wt string) {
				commitFile(t, wt, "mine.txt", "mine\n", "my work")
				gitRun(t, wt, "push", "-q", "origin", "theirs")
			})
		}},
		{"pushed, its branch renamed and deleted", pushed, func(t *testing.T, h heldFixture) {
			h.inGoneWorktree(t, "theirs", "main", func(wt string) {
				commitFile(t, wt, "mine.txt", "mine\n", "my work")
				gitRun(t, wt, "push", "-q", "origin", "theirs")
				gitRun(t, wt, "branch", "-m", "theirs", "renamed")
			})
		}},
		{"pushed by URL, then fetched", madeHere, func(t *testing.T, h heldFixture) {
			byURL(t, h, "theirs")
			gitRun(t, h.clone, "fetch", "-q", "origin")
		}},
		{"pushed by URL, its branch renamed and deleted", madeHere, func(t *testing.T, h heldFixture) {
			byURL(t, h, "renamed")
			gitRun(t, h.clone, "fetch", "-q", "origin")
		}},
		{"pushed by URL, then fetched with a commit on top", madeHere, func(t *testing.T, h heldFixture) {
			byURL(t, h, "theirs")
			gitRun(t, h.other, "fetch", "-q", "origin")
			gitRun(t, h.other, "checkout", "-q", "-b", "theirs", "origin/theirs")
			commitFile(t, h.other, "on-top.txt", "t\n", "on top")
			gitRun(t, h.other, "push", "-q", "origin", "theirs")
			gitRun(t, h.clone, "fetch", "-q", "origin")
		}},
		{"made in a worktree still there", madeHere, func(t *testing.T, h heldFixture) {
			wt := innerWorktrees(t, h, "wt1")[0]
			gitRun(t, wt, "checkout", "-q", "-b", "theirs")
			commitFile(t, wt, "mine.txt", "mine\n", "my work")
			gitRun(t, wt, "push", "-q", h.remoteURL, "theirs")
			gitRun(t, wt, "checkout", "-q", "--detach", "main")
			gitRun(t, wt, "branch", "-q", "-D", "theirs")
			gitRun(t, h.clone, "fetch", "-q", "origin")
		}},
		{"checked out here", madeHere, func(t *testing.T, h heldFixture) {
			h.stale(t, "theirs")
			gitRun(t, h.clone, "checkout", "-q", "--detach", "origin/theirs")
			gitRun(t, h.clone, "checkout", "-q", "main")
		}},
		{"its log is empty", emptyLog, func(t *testing.T, h heldFixture) {
			h.stale(t, "theirs")
			writeFile(t, h.refLog("refs/remotes/origin/theirs"), "")
		}},
		{"its log has a line that doesn't parse", badLog, func(t *testing.T, h heldFixture) {
			h.stale(t, "theirs")
			writeFile(t, h.refLog("refs/remotes/origin/theirs"), "not a log line\n")
		}},
		{"its log is cut short", badLog, func(t *testing.T, h heldFixture) {
			h.stale(t, "theirs")
			log := h.refLog("refs/remotes/origin/theirs")
			body, err := os.ReadFile(log)
			if err != nil {
				t.Fatal(err)
			}
			writeFile(t, log, strings.TrimSuffix(string(body), "\n"))
		}},
		{"its log is a link", badLog, func(t *testing.T, h heldFixture) {
			h.stale(t, "theirs")
			log := h.refLog("refs/remotes/origin/theirs")
			if err := os.Rename(log, log+"-real"); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(log+"-real", log); err != nil {
				t.Fatal(err)
			}
		}},
		{"its log is a directory", badLog, func(t *testing.T, h heldFixture) {
			h.stale(t, "theirs")
			log := h.refLog("refs/remotes/origin/theirs")
			if err := os.Remove(log); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(log, 0o755); err != nil {
				t.Fatal(err)
			}
		}},
		{"its log is unreadable", badLog, func(t *testing.T, h heldFixture) {
			if os.Geteuid() == 0 {
				t.Skip("root reads any file")
			}
			h.stale(t, "theirs")
			if err := os.Chmod(h.refLog("refs/remotes/origin/theirs"), 0); err != nil {
				t.Fatal(err)
			}
		}},
		{"written by update-ref", notAFetch, func(t *testing.T, h heldFixture) {
			tip := h.stale(t, "base")
			gitRun(t, h.clone, "update-ref", "refs/remotes/origin/theirs", tip)
			gitRun(t, h.clone, "update-ref", "-d", "refs/remotes/origin/base")
		}},
		{"moved by a remote rename", notAFetch, func(t *testing.T, h heldFixture) {
			h.stale(t, "theirs")
			gitRun(t, h.clone, "remote", "rename", "origin", "away")
			gitRun(t, h.clone, "remote", "rename", "away", "origin")
		}},
		{"fetched from a path", notAFetch, func(t *testing.T, h heldFixture) {
			h.theirs(t, "theirs")
			h.gone(t, "theirs")
			gitRun(t, h.clone, "fetch", "-q", h.other, "theirs:refs/remotes/origin/theirs")
		}},
		{"fetched by URL", notAFetch, func(t *testing.T, h heldFixture) {
			h.theirs(t, "theirs")
			gitRun(t, h.clone, "fetch", "-q", h.remoteURL, "theirs:refs/remotes/origin/theirs")
		}},
		{"reflogs off in the clone", reflogsOff, func(t *testing.T, h heldFixture) {
			h.stale(t, "theirs")
			gitRun(t, h.clone, "config", "core.logAllRefUpdates", "false")
		}},
		{"reflogs off in the person's configuration", reflogsOff, func(t *testing.T, h heldFixture) {
			h.stale(t, "theirs")
			gitRun(t, h.clone, "config", "--unset-all", "core.logAllRefUpdates")
			writeFile(t, filepath.Join(h.home, ".gitconfig"), "[core]\n\tlogAllRefUpdates = off\n")
		}},
		{"reflogs off in one worktree", reflogsOff, func(t *testing.T, h heldFixture) {
			h.stale(t, "theirs")
			wt := innerWorktrees(t, h, "wt1", "wt2")[1]
			gitRun(t, h.clone, "config", "extensions.worktreeConfig", "true")
			gitRun(t, wt, "config", "--worktree", "core.logAllRefUpdates", "0")
		}},
		{"HEAD's log missing", noHeadLog, func(t *testing.T, h heldFixture) {
			h.stale(t, "theirs")
			if err := os.Remove(h.refLog("HEAD")); err != nil {
				t.Fatal(err)
			}
		}},
		{"HEAD's log empty", noHeadLog, func(t *testing.T, h heldFixture) {
			h.stale(t, "theirs")
			writeFile(t, h.refLog("HEAD"), "")
		}},
		{"a branch's log unreadable", "the clone's logs can't be read", func(t *testing.T, h heldFixture) {
			h.stale(t, "theirs")
			writeFile(t, h.refLog("refs/heads/main"), "not a log line\n")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := trackingFixture(t)
			tc.do(t, h)
			h.gone(t, "theirs")
			keepWith(t, h.judge(t), "commits the clone URL does not show", "refs/remotes/origin/theirs ("+tc.why+")")
		})
	}
}

// Reftable repositories keep no log files, so nothing is told from them.
func TestHeldKeepsATrackingRefInAReftableClone(t *testing.T) {
	h := trackingFixture(t)
	h.theirs(t, "theirs")
	if err := os.RemoveAll(h.clone); err != nil {
		t.Fatal(err)
	}
	if out, err := gitTry(h.instance, "clone", "-q", "--ref-format=reftable", h.remoteURL, h.clone); err != nil {
		t.Skipf("this git makes no reftable clone: %s", out)
	}
	h.gone(t, "theirs")
	keepWith(t, h.judge(t), "refs/remotes/origin/theirs (its refs aren't stored as files)")
}

// Only a remote whose URL is a proof remote's counts: a branch fetched from
// another remote, or from a name that has a second URL, still keeps.
func TestHeldKeepsATrackingRefOfAnotherRemote(t *testing.T) {
	h := trackingFixture(t)
	h.theirs(t, "theirs")
	h.gone(t, "theirs")
	gitRun(t, h.clone, "remote", "add", "fork", h.other)
	gitRun(t, h.clone, "fetch", "-q", "fork", "theirs")
	keepWith(t, h.judge(t), "refs/remotes/fork/theirs (its remote isn't one niwa checks)")

	h = trackingFixture(t)
	h.stale(t, "theirs")
	gitRun(t, h.clone, "config", "--add", "remote.origin.url", h.other)
	keepWith(t, h.judge(t), "refs/remotes/origin/theirs (its remote isn't one niwa checks)")
}

// What sits at the same commit as a ref that is let go is still judged under
// its own name.
func TestHeldKeepsWhatElseIsAtAStaleRefsCommit(t *testing.T) {
	for _, tc := range []struct {
		name string
		want string
		do   func(t *testing.T, h heldFixture, tip string)
	}{
		{"a branch", "branch copy (isn't pushed)", func(t *testing.T, h heldFixture, tip string) {
			gitRun(t, h.clone, "branch", "-q", "--no-track", "copy", tip)
		}},
		{"a tag", "tag copy", func(t *testing.T, h heldFixture, tip string) {
			gitRun(t, h.clone, "tag", "copy", tip)
		}},
		{"a worktree's detached HEAD", "HEAD of worktree", func(t *testing.T, h heldFixture, tip string) {
			gitRun(t, h.clone, "worktree", "add", "-q", "--detach", filepath.Join(h.instance, "wt1"), tip)
		}},
		{"a detached HEAD", "HEAD", func(t *testing.T, h heldFixture, tip string) {
			gitRun(t, h.clone, "checkout", "-q", "--detach", tip)
		}},
		{"a ref of its own", "refs/saved/copy", func(t *testing.T, h heldFixture, tip string) {
			gitRun(t, h.clone, "update-ref", "refs/saved/copy", tip)
		}},
		{"a stash", "stashes: ", func(t *testing.T, h heldFixture, _ string) {
			writeFile(t, filepath.Join(h.clone, "README"), "edited\n")
			gitRun(t, h.clone, "stash", "-q")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := trackingFixture(t)
			tc.do(t, h, h.stale(t, "theirs"))
			keepWith(t, h.judge(t), tc.want)
		})
	}
}

// One ref this clone pushed among many it fetched keeps, and is the only one
// named.
func TestHeldNamesOnlyTheTrackingRefThatKeeps(t *testing.T) {
	h := trackingFixture(t)
	for i := range 6 {
		h.theirs(t, fmt.Sprintf("theirs-%d", i))
	}
	gitRun(t, h.clone, "fetch", "-q", "origin")
	h.inGoneWorktree(t, "mine", "main", func(wt string) {
		commitFile(t, wt, "mine.txt", "mine\n", "my work")
		gitRun(t, wt, "push", "-q", "origin", "mine")
	})
	for i := range 6 {
		h.gone(t, fmt.Sprintf("theirs-%d", i))
	}
	h.gone(t, "mine")
	v := h.judge(t)
	keepWith(t, v, "commits the clone URL does not show: refs/remotes/origin/mine (this clone pushed it)")
	noKeepWith(t, v, "theirs-")
}

// A remote that can't be read, or a git call that fails, lets nothing go.
func TestHeldKeepsStaleRefsWhenAReadFails(t *testing.T) {
	h := trackingFixture(t)
	h.stale(t, "theirs")
	if err := os.Rename(h.remote, h.remote+"-away"); err != nil {
		t.Fatal(err)
	}
	keepWith(t, h.judge(t), "clone URL unreachable")

	for _, tc := range []struct{ call, why string }{
		{"config --includes", "the clone's configuration can't be read"},
		{"rev-list --topo-order", "its commits can't be listed"},
	} {
		t.Run(tc.call, func(t *testing.T) {
			h := trackingFixture(t)
			h.stale(t, "theirs")
			p := h.policy(t)
			real := p.Env.Git
			failing := filepath.Join(t.TempDir(), "git")
			script := "#!/bin/sh\ncase \" $* \" in *' " + tc.call + " '*) exit 128;; esac\nexec '" + real + "' \"$@\"\n"
			if err := os.WriteFile(failing, []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			p.Env.Git = failing
			keepWith(t, Evaluate(context.Background(), h.unit(), p), "refs/remotes/origin/theirs ("+tc.why+")")
		})
	}
}

// gitTry runs git like gitRun and returns its failure instead of stopping.
func gitTry(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}
