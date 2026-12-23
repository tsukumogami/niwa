package removal

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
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
	h := newHeldFixture(t)
	// Cloned again now that the remote's HEAD names a branch, so the log of
	// HEAD starts with git clone's line, as in every clone niwa makes.
	if err := os.RemoveAll(h.clone); err != nil {
		t.Fatal(err)
	}
	gitRun(t, h.instance, "clone", "-q", h.remoteURL, h.clone)
	return h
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

// dropLogLine makes a ref's log n fetch lines that end at the ref's commit,
// then takes line i out.
func (h heldFixture) dropLogLine(t *testing.T, name string, n, i int) {
	t.Helper()
	tip := gitRun(t, h.clone, "rev-parse", name)
	var lines []string
	old := strings.Repeat("0", 40)
	for k := range n {
		id := tip
		if k < n-1 {
			id = strings.Repeat(fmt.Sprint(k+1), 40)
		}
		lines = append(lines, old+" "+id+" A <a@example.com> 1700000000 +0000\tfetch origin: fast-forward\n")
		old = id
	}
	writeFile(t, h.refLog(name), strings.Join(append(lines[:i:i], lines[i+1:]...), ""))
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
		{"log expiry off, both ways git spells it", func(t *testing.T, h heldFixture) {
			h.stale(t, "theirs")
			gitRun(t, h.clone, "config", "gc.reflogExpire", "false")
			gitRun(t, h.clone, "config", "gc.reflogExpireUnreachable", "never")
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

// pushByURL pushes theirs from dir by URL and leaves no remote-tracking ref for
// it, as git 2.54 does. Git 2.56 writes the ref with a push line, which would
// keep it for that instead (TestHeldKeepsAPushByURL).
func (h heldFixture) pushByURL(t *testing.T, dir string) {
	t.Helper()
	gitRun(t, dir, "push", "-q", h.remoteURL, "theirs")
	for _, p := range []string{h.refLog("refs/remotes/origin/theirs"), filepath.Join(h.clone, ".git", "refs", "remotes", "origin", "theirs")} {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
}

// A push by URL keeps the ref whatever this git writes for it: the push line
// says so, or the log of HEAD does.
func TestHeldKeepsAPushByURL(t *testing.T) {
	h := trackingFixture(t)
	gitRun(t, h.clone, "checkout", "-q", "-b", "theirs")
	commitFile(t, h.clone, "mine.txt", "mine\n", "my work")
	gitRun(t, h.clone, "push", "-q", h.remoteURL, "theirs")
	gitRun(t, h.clone, "checkout", "-q", "main")
	gitRun(t, h.clone, "branch", "-q", "-D", "theirs")
	gitRun(t, h.clone, "fetch", "-q", "origin")
	h.gone(t, "theirs")
	c := keepWith(t, h.judge(t), "commits the clone URL does not show", "refs/remotes/origin/theirs (")
	if !strings.Contains(c.Evidence, "(this clone pushed it)") && !strings.Contains(c.Evidence, "(it holds a commit this clone made or checked out)") {
		t.Errorf("kept as %q; want the push or the commit made here", c.Evidence)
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
		elsewhere  = "this clone was made from another URL than its remote's"
		redirected = "git is set to rewrite remote URLs"
		remotes    = "this clone has more than one remote or remote URL"
	)
	// clonedFrom makes the clone again from src, a repository with a branch
	// nobody pushed, then points origin at the remote.
	clonedFrom := func(t *testing.T, h heldFixture, src string) {
		gitRun(t, h.other, "checkout", "-q", "-b", "theirs")
		commitFile(t, h.other, "mine.txt", "mine\n", "never pushed")
		gitRun(t, h.other, "checkout", "-q", "main")
		if err := os.RemoveAll(h.clone); err != nil {
			t.Fatal(err)
		}
		gitRun(t, h.instance, "clone", "-q", src, h.clone)
		gitRun(t, h.clone, "remote", "set-url", "origin", h.remoteURL)
	}
	// mine pushes a commit made in a worktree that is then removed: only the
	// ref's own log says where it came from.
	mine := func(t *testing.T, h heldFixture, to string) {
		h.inGoneWorktree(t, "theirs", "main", func(wt string) {
			commitFile(t, wt, "mine.txt", "mine\n", "my work")
			gitRun(t, wt, "push", "-q", to, "theirs")
		})
	}
	// byURL pushes a commit made in the clone itself with pushByURL, and
	// deletes the branch, renamed to last first.
	byURL := func(t *testing.T, h heldFixture, last string) {
		gitRun(t, h.clone, "checkout", "-q", "-b", "theirs")
		commitFile(t, h.clone, "mine.txt", "mine\n", "my work")
		h.pushByURL(t, h.clone)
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
			h.pushByURL(t, wt)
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
		{"cloned from a local path, its remote then set", elsewhere, func(t *testing.T, h heldFixture) {
			clonedFrom(t, h, h.other)
		}},
		{"cloned from another URL, its remote then set", elsewhere, func(t *testing.T, h heldFixture) {
			clonedFrom(t, h, "file://"+h.other)
		}},
		{"insteadOf in the clone's configuration", redirected, func(t *testing.T, h heldFixture) {
			h.stale(t, "theirs")
			gitRun(t, h.clone, "config", "url.file:///elsewhere/.insteadOf", "file:///")
		}},
		{"insteadOf in the person's configuration", redirected, func(t *testing.T, h heldFixture) {
			h.stale(t, "theirs")
			writeFile(t, filepath.Join(h.home, ".gitconfig"), "[url \"file://"+h.other+"\"]\n\tinsteadOf = "+h.remoteURL+"\n")
		}},
		{"insteadOf in one worktree's configuration", redirected, func(t *testing.T, h heldFixture) {
			h.stale(t, "theirs")
			wt := innerWorktrees(t, h, "wt1")[0]
			gitRun(t, h.clone, "config", "extensions.worktreeConfig", "true")
			gitRun(t, wt, "config", "--worktree", "url.file:///elsewhere/.insteadOf", "file:///")
		}},
		{"insteadOf that matches no remote", redirected, func(t *testing.T, h heldFixture) {
			h.stale(t, "theirs")
			gitRun(t, h.clone, "config", "url.file:///elsewhere/.insteadOf", "https://h/")
		}},
		{"pushInsteadOf", redirected, func(t *testing.T, h heldFixture) {
			h.stale(t, "theirs")
			gitRun(t, h.clone, "config", "url.file:///elsewhere/.pushInsteadOf", "file:///")
		}},
		{"another URL for the remote in the person's configuration", remotes, func(t *testing.T, h heldFixture) {
			h.stale(t, "theirs")
			writeFile(t, filepath.Join(h.home, ".gitconfig"), "[remote \"origin\"]\n\turl = file://"+h.other+"\n")
		}},
		{"a push URL", remotes, func(t *testing.T, h heldFixture) {
			h.stale(t, "theirs")
			gitRun(t, h.clone, "config", "remote.origin.pushurl", h.remoteURL)
		}},
		// The second remote has no fetch refspec, so the push writes no line in
		// origin's log.
		{"pushed through a second remote at the same URL", remotes, func(t *testing.T, h heldFixture) {
			gitRun(t, h.clone, "config", "remote.second.url", h.remoteURL)
			mine(t, h, "second")
			gitRun(t, h.clone, "fetch", "-q", "origin")
		}},
		// The log line is "fetch -q", which names no remote.
		{"fetched from a second remote by a bare fetch", remotes, func(t *testing.T, h heldFixture) {
			gitRun(t, h.other, "checkout", "-q", "-b", "theirs")
			commitFile(t, h.other, "mine.txt", "mine\n", "never pushed")
			gitRun(t, h.clone, "config", "remote.fork.url", h.other)
			gitRun(t, h.clone, "config", "remote.fork.fetch", "+refs/heads/theirs:refs/remotes/origin/theirs")
			gitRun(t, h.clone, "config", "branch.main.remote", "fork")
			gitRun(t, h.clone, "fetch", "-q")
		}},
		{"a second remote in a remotes file", remotes, func(t *testing.T, h heldFixture) {
			h.stale(t, "theirs")
			if err := os.MkdirAll(filepath.Join(h.clone, ".git", "remotes"), 0o755); err != nil {
				t.Fatal(err)
			}
			writeFile(t, filepath.Join(h.clone, ".git", "remotes", "fork"), "URL: "+h.other+"\n")
		}},
		{"fetched from a path, with the remote's name in an option", notAFetch, func(t *testing.T, h heldFixture) {
			gitRun(t, h.other, "checkout", "-q", "-b", "theirs")
			commitFile(t, h.other, "mine.txt", "mine\n", "never pushed")
			gitRun(t, h.clone, "fetch", "-q", "-o", "x origin", h.other, "theirs:refs/remotes/origin/theirs")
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

// git gc drops log lines by age, 90 days, or 30 for a commit the ref no longer
// reaches. A log that lost its push line reads like one only ever fetched, so
// logs that lost any line prove nothing.
func TestHeldKeepsATrackingRefOnceLogsAreTrimmed(t *testing.T) {
	const (
		cloneLogs = "old lines are missing from this clone's logs"
		ownLog    = "old lines are missing from its log"
		// A line dated before the clone or in the future.
		cloneDates = "this clone's logs hold a line with a date that can't be right"
		ownDates   = "its log holds a line with a date that can't be right"
	)
	at := func(t *testing.T, daysAgo int) {
		t.Setenv("GIT_COMMITTER_DATE", time.Now().AddDate(0, 0, -daysAgo).Format(time.RFC3339))
	}
	// more pushes a commit of someone else's on top of the remote's theirs.
	more := func(t *testing.T, h heldFixture) {
		gitRun(t, h.other, "fetch", "-q", "origin")
		gitRun(t, h.other, "checkout", "-q", "-B", "theirs", "origin/theirs")
		commitFile(t, h.other, "on-top.txt", "t\n", "on top")
		gitRun(t, h.other, "push", "-q", "origin", "theirs")
	}
	// byURL pushes a commit made in the clone by URL and deletes its branch.
	byURL := func(t *testing.T, h heldFixture) {
		gitRun(t, h.clone, "checkout", "-q", "-b", "theirs")
		commitFile(t, h.clone, "mine.txt", "mine\n", "my work")
		h.pushByURL(t, h.clone)
		gitRun(t, h.clone, "checkout", "-q", "main")
		gitRun(t, h.clone, "branch", "-q", "-D", "theirs")
	}
	// use moves the clone's HEAD, so its log has lines from today.
	use := func(t *testing.T, h heldFixture) {
		gitRun(t, h.clone, "checkout", "-q", "-b", "today")
		commitFile(t, h.clone, "today.txt", "today\n", "today")
		gitRun(t, h.clone, "push", "-q", "origin", "today")
		gitRun(t, h.clone, "checkout", "-q", "main")
		gitRun(t, h.clone, "branch", "-q", "-D", "today")
	}
	for _, tc := range []struct {
		name, why string
		// clonedAgo is how many days old the clone is. Above zero, git reflog
		// expire drops every line over 30 days old before the check; below, it
		// doesn't run.
		clonedAgo int
		do        func(t *testing.T, h heldFixture)
	}{
		{"a push line over 90 days old is gone", cloneLogs, 101, func(t *testing.T, h heldFixture) {
			at(t, 100)
			h.inGoneWorktree(t, "theirs", "main", func(wt string) {
				commitFile(t, wt, "mine.txt", "mine\n", "my work")
				gitRun(t, wt, "push", "-q", "origin", "theirs")
			})
			at(t, 0)
			more(t, h)
			gitRun(t, h.clone, "fetch", "-q", "origin")
			use(t, h)
		}},
		{"HEAD's lines over 30 days old are gone", cloneLogs, 41, func(t *testing.T, h heldFixture) {
			at(t, 40)
			byURL(t, h)
			at(t, 0)
			gitRun(t, h.clone, "fetch", "-q", "origin")
			use(t, h)
		}},
		{"all of HEAD's lines are over 30 days old", "this clone has no log of HEAD", 41, func(t *testing.T, h heldFixture) {
			at(t, 40)
			byURL(t, h)
			at(t, 0)
			gitRun(t, h.clone, "fetch", "-q", "origin")
		}},
		// The first commit of an orphan branch logs a line from no commit, so
		// once the older lines go the log looks like a young clone's. No
		// branch as old as the clone is left to show its age.
		{"HEAD's log starts again at an orphan branch", cloneLogs, 41, func(t *testing.T, h heldFixture) {
			at(t, 40)
			byURL(t, h)
			at(t, 0)
			gitRun(t, h.clone, "fetch", "-q", "origin")
			gitRun(t, h.clone, "checkout", "-q", "--orphan", "fresh")
			commitFile(t, h.clone, "fresh.txt", "fresh\n", "fresh")
			gitRun(t, h.clone, "push", "-q", "origin", "fresh")
			gitRun(t, h.clone, "checkout", "-q", "--detach", "origin/main")
			gitRun(t, h.clone, "branch", "-q", "-D", "fresh", "main")
		}},
		{"an expiry is set", "git is set to expire this clone's logs on its own schedule", 0, func(t *testing.T, h heldFixture) {
			h.stale(t, "theirs")
			gitRun(t, h.clone, "config", "gc.refs/remotes/*.reflogExpire", "7 days")
		}},
		{"over 30 days old with nothing expired yet", "this clone is over 30 days old, so git may have dropped lines from its logs", -31, func(t *testing.T, h heldFixture) {
			at(t, 0)
			h.stale(t, "theirs")
		}},
		// The two lines that name the work are gone and what is left still
		// joins up, so only the age tells.
		{"HEAD's log lost the work without leaving a gap", "this clone is over 30 days old, so git may have dropped lines from its logs", -41, func(t *testing.T, h heldFixture) {
			at(t, 40)
			byURL(t, h)
			at(t, 0)
			gitRun(t, h.clone, "fetch", "-q", "origin")
			body, err := os.ReadFile(h.refLog("HEAD"))
			if err != nil {
				t.Fatal(err)
			}
			var kept []string
			for _, line := range strings.SplitAfter(string(body), "\n") {
				// The lines git drops: the commit and the checkout away.
				if !strings.Contains(line, "my work") && !strings.Contains(line, "from theirs to main") {
					kept = append(kept, line)
				}
			}
			use(t, h)
			after, err := os.ReadFile(h.refLog("HEAD"))
			if err != nil {
				t.Fatal(err)
			}
			writeFile(t, h.refLog("HEAD"), strings.Join(kept, "")+strings.TrimPrefix(string(after), string(body)))
		}},
		// git takes a line's date from GIT_COMMITTER_DATE, and drops lines by
		// that date, so a young clone can lose one written with an old date.
		{"a line of HEAD's is dated before the clone", cloneDates, 0, func(t *testing.T, h heldFixture) {
			h.stale(t, "theirs")
			at(t, 40)
			use(t, h)
		}},
		{"a line of HEAD's is dated in the future", cloneDates, 0, func(t *testing.T, h heldFixture) {
			h.stale(t, "theirs")
			at(t, -2)
			use(t, h)
		}},
		{"the clone is dated in the future", cloneDates, 0, func(t *testing.T, h heldFixture) {
			at(t, -2)
			if err := os.RemoveAll(h.clone); err != nil {
				t.Fatal(err)
			}
			gitRun(t, h.instance, "clone", "-q", h.remoteURL, h.clone)
			h.stale(t, "theirs")
		}},
		{"a line of its own is dated before the clone", ownDates, 0, func(t *testing.T, h heldFixture) {
			at(t, 40)
			h.stale(t, "theirs")
		}},
		{"a line of its own is dated in the future", ownDates, 0, func(t *testing.T, h heldFixture) {
			at(t, -2)
			h.stale(t, "theirs")
		}},
		{"its own first line is gone", ownLog, 0, func(t *testing.T, h heldFixture) {
			h.stale(t, "theirs")
			h.dropLogLine(t, "refs/remotes/origin/theirs", 2, 0)
		}},
		{"its own middle line is gone", ownLog, 0, func(t *testing.T, h heldFixture) {
			h.stale(t, "theirs")
			h.dropLogLine(t, "refs/remotes/origin/theirs", 3, 1)
		}},
		{"its own last line is gone", ownLog, 0, func(t *testing.T, h heldFixture) {
			h.stale(t, "theirs")
			h.dropLogLine(t, "refs/remotes/origin/theirs", 3, 2)
		}},
		{"pushed with reflogs off for that command, then fetched", ownLog, 0, func(t *testing.T, h heldFixture) {
			h.inGoneWorktree(t, "theirs", "main", func(wt string) {
				commitFile(t, wt, "mine.txt", "mine\n", "my work")
				gitRun(t, wt, "-c", "core.logAllRefUpdates=false", "push", "-q", "origin", "theirs")
			})
			more(t, h)
			gitRun(t, h.clone, "fetch", "-q", "origin")
		}},
		{"came with the clone, then fetched again", ownLog, 0, func(t *testing.T, h heldFixture) {
			h.theirs(t, "theirs")
			if err := os.RemoveAll(h.clone); err != nil {
				t.Fatal(err)
			}
			gitRun(t, h.instance, "clone", "-q", h.remoteURL, h.clone)
			more(t, h)
			gitRun(t, h.clone, "fetch", "-q", "origin")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			at(t, max(tc.clonedAgo, -tc.clonedAgo))
			h := trackingFixture(t)
			tc.do(t, h)
			at(t, 0)
			if tc.clonedAgo > 0 {
				// The ages are given because git's defaults differ by version.
				// Its documented ones are 90 days, and 30 for a commit the ref
				// no longer reaches; from 2.50 until 2.98 they were swapped, so
				// a line for a commit still reached went after 30 days too.
				gitRun(t, h.clone, "reflog", "expire", "--expire=30.days.ago", "--expire-unreachable=30.days.ago", "--all")
			}
			h.gone(t, "theirs")
			keepWith(t, h.judge(t), "refs/remotes/origin/theirs ("+tc.why+")")
		})
	}
}

// A clone under 30 days old has lost nothing to git gc's expiry.
func TestHeldLetsGoAfterAnExpiryThatTrimsNothing(t *testing.T) {
	t.Setenv("GIT_COMMITTER_DATE", time.Now().AddDate(0, 0, -29).Format(time.RFC3339))
	h := trackingFixture(t)
	gitRun(t, h.clone, "checkout", "-q", "-b", "mine")
	commitFile(t, h.clone, "mine.txt", "mine\n", "my work")
	gitRun(t, h.clone, "push", "-q", "origin", "mine")
	gitRun(t, h.clone, "checkout", "-q", "main")
	gitRun(t, h.clone, "branch", "-q", "-D", "mine")
	h.stale(t, "theirs")
	gitRun(t, h.clone, "reflog", "expire", "--all")
	if v := h.judge(t); v.Kind != Reap {
		t.Fatalf("verdict %s %+v; want the fetched ref let go", v.Kind, v.Checks)
	}
}

// Past a bound on what is read, the refs keep.
func TestHeldKeepsATrackingRefPastABound(t *testing.T) {
	h := trackingFixture(t)
	h.stale(t, "theirs")
	func() {
		defer func(n int64) { maxTrackingLogBytes = n }(maxTrackingLogBytes)
		maxTrackingLogBytes = 100
		keepWith(t, h.judge(t), "(the clone's logs can't be read)")
	}()
	func() {
		defer func(n int) { maxTrackingLogFiles = n }(maxTrackingLogFiles)
		maxTrackingLogFiles = 2
		keepWith(t, h.judge(t), "(its log can't be read)")
	}()
	func() {
		defer func(n int) { maxTrackingCommits = n }(maxTrackingCommits)
		maxTrackingCommits = 0
		keepWith(t, h.judge(t), "(it has too many commits to check)")
	}()
}

// Only what git fetch and git pull write for the ref's own remote passes.
func TestIsFetchFrom(t *testing.T) {
	for msg, want := range map[string]bool{
		"fetch: storing head":                                            true,
		"fetch -q origin: fast-forward":                                  true,
		"fetch --prune --no-tags origin: forced-update":                  true,
		"fetch --multiple origin /srv/x: storing head":                   false,
		"fetch --depth 5 origin: forced-update":                          false,
		"fetch -o x origin /srv/x: storing head":                         false,
		"fetch -qo x origin /srv/x: storing head":                        false,
		"fetch -ox origin /srv/x: storing head":                          false,
		"fetch --server-option=x origin /srv/x: storing head":            false,
		"fetch --server-opt x origin /srv/x: storing head":               false,
		"fetch origin --upload-pack x: storing head":                     false,
		"pull -X origin /srv/x: storing head":                            false,
		"fetch origin +refs/heads/a:refs/remotes/origin/a: storing head": true,
		"pull --rebase origin main: fast-forward":                        true,
		"fetch fork: storing head":                                       false,
		"fetch origin2: storing head":                                    false,
		"fetch -o origin /srv/x: storing head":                           false,
		"fetch /srv/origin: storing head":                                false,
		"fetch https://h/o.git a: storing head":                          false,
		"fetch origin: updating tag":                                     false,
		"fetch origin":                                                   false,
		"update by push":                                                 false,
		"commit: storing head":                                           false,
		"":                                                               false,
	} {
		if got := isFetchFrom(msg, "origin"); got != want {
			t.Errorf("isFetchFrom(%q) = %v, want %v", msg, got, want)
		}
	}
}

// git clone logs its URL without the user, and that one difference passes.
func TestSameRepository(t *testing.T) {
	for _, tc := range []struct {
		logged, url string
		want        bool
	}{
		{"github.com:o/r.git", "git@github.com:o/r.git", true},
		{"ssh://github.com/o/r", "git@github.com:o/r.git", true},
		{"https://github.com/o/r.git", "https://github.com/o/r", true},
		{"https://github.com/o/r", "git@github.com:o/r.git", false},
		{"github.com:o/other.git", "git@github.com:o/r.git", false},
		{"other.example:o/r.git", "git@github.com:o/r.git", false},
		{"/srv/r", "git@github.com:o/r.git", false},
		{"/srv/r", "/srv/r", false},
		{"file:///srv/r", "file:///srv/r", false},
		{"", "git@github.com:o/r.git", false},
		{"", "", false},
	} {
		if got := sameRepository(tc.logged, tc.url, false); got != tc.want {
			t.Errorf("sameRepository(%q, %q) = %v, want %v", tc.logged, tc.url, got, tc.want)
		}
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

// The logs and commits of a clone's stale refs are read once, however many
// refs there are and however many worktrees list them: one walk of commits,
// and one configuration read for the clone and each of its worktrees.
func TestHeldReadsStaleRefsOnce(t *testing.T) {
	h := trackingFixture(t)
	h.staleMany(t, 40)
	innerWorktrees(t, h, "wt1", "wt2", "wt3")
	p := h.policy(t)
	walks, reads := 0, 0
	p.Env.observe = func(_ repoDirs, args []string) {
		switch {
		case args[0] == "rev-list" && slices.Contains(args, "--topo-order"):
			walks++
		case args[0] == "config" && slices.Contains(args, "--get-regexp"):
			reads++
		}
	}
	if v := Evaluate(context.Background(), h.unit(), p); v.Kind != Reap {
		t.Fatalf("verdict %s %+v; want the fetched refs let go", v.Kind, v.Checks)
	}
	if walks != 1 || reads != 4 {
		t.Errorf("%d commit walks and %d configuration reads for 40 refs and 3 worktrees, want 1 and 4", walks, reads)
	}
}

// staleMany leaves the clone with n fetched refs of branches gone from the
// remote, a commit each.
func (h heldFixture) staleMany(t *testing.T, n int) {
	t.Helper()
	push := []string{"push", "-q", "origin"}
	drop := []string{"push", "-q", "origin"}
	for i := range n {
		gitRun(t, h.other, "checkout", "-q", "--detach", "main")
		id := commitFile(t, h.other, "many.txt", fmt.Sprintf("many %d\n", i), fmt.Sprintf("work %d", i))
		push = append(push, fmt.Sprintf("%s:refs/heads/many-%d", id, i))
		drop = append(drop, fmt.Sprintf(":refs/heads/many-%d", i))
	}
	gitRun(t, h.other, push...)
	gitRun(t, h.clone, "fetch", "-q", "origin")
	gitRun(t, h.other, drop...)
}
