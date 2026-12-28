package workspace

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/childoutput"
	"github.com/tsukumogami/niwa/internal/mirror"
)

// originRefs is the only namespace a stale ref is ever dropped from: niwa's
// copies of the remote's branches, which the next fetch makes again for any
// branch the remote still has.
const originRefs = "refs/remotes/origin/"

// remoteAnswerLimit bounds one git command run about a stale ref, most of them
// questions to the remote.
const remoteAnswerLimit = time.Minute

// staleRefLimit bounds all the questions about one clone's refs, and then,
// afresh, dropping the ones proven gone. A ref not asked about in time is kept,
// and the next apply asks again, with fewer refs to ask about. It's a variable
// for the tests.
var staleRefLimit = 5 * time.Minute

// unreadableRef is a ref, or the detached HEAD of a worktree, whose commit the
// clone can't read. git fetch refuses to fetch anything while one exists.
type unreadableRef struct {
	Ref    string // the full ref name, or HEAD for a detached HEAD
	Commit string
	// Dir is the worktree of a detached HEAD, and the clone otherwise.
	Dir string
	// PruneFrom is set for the HEAD of a worktree git calls prunable, most
	// often because its directory is gone: the clone to prune it from. Git
	// never says that of a locked one, so Locked is set too for a locked
	// worktree that is gone by git's own test, a .git file that isn't there.
	PruneFrom string
	Locked    bool
	// Why says why niwa left the ref in place. Empty for one it dropped.
	Why string
	// Retry marks a ref left only because the remote couldn't be reached, or
	// time ran out. The next apply asks again, so it's a warning and never a
	// clone that needs a person.
	Retry bool
}

// goneFromMirror reports which commits no store of the clone's host mirror
// holds, or an error when that can't be told for certain (mirror.GoneFrom).
type goneFromMirror func(ctx context.Context, clone string, ids []string) (map[string]bool, error)

// clearStaleRefs is called when a fetch of repoDir failed. It drops each
// remote-tracking ref of origin whose commit is proven gone, so the fetch can
// be tried again, and returns the refs it dropped and the unreadable refs it
// left. cleared says no unreadable ref is left of the ones there were, so
// fetching again is worth it.
//
// With no unreadable ref, or a remote that doesn't answer, the failure is an
// ordinary one: nothing is touched, and nothing is returned.
//
// A ref is dropped only on two positive answers: origin refuses its commit by
// id with "not our ref", and gone finds it in no store of the host mirror.
// Every other outcome keeps the ref. A commit the remote still serves is
// fetched into the clone, whatever ref names it, which makes the ref readable
// again. Local branches, tags, the stash, HEAD and other remotes' refs are
// never changed.
func clearStaleRefs(ctx context.Context, repoDir string, gone goneFromMirror) (dropped, left []unreadableRef, cleared bool) {
	refs, err := unreadableRefs(ctx, repoDir)
	if err != nil || len(refs) == 0 {
		return nil, nil, false
	}
	limited, cancel := context.WithTimeout(ctx, staleRefLimit)
	defer cancel()
	if !remoteReachable(limited, repoDir) {
		return nil, nil, false
	}

	// Every question comes before any verdict: a commit fetched for one ref
	// can make another ref readable too.
	type reply struct {
		answer remoteAnswer
		words  string
	}
	replies := map[string]reply{}
	var ids []string
	for _, r := range refs {
		if _, asked := replies[r.Commit]; !asked {
			answer, words := askRemote(limited, repoDir, r.Commit)
			replies[r.Commit] = reply{answer, words}
			ids = append(ids, r.Commit)
		}
	}
	missing, err := missingObjects(ctx, repoDir, ids)
	if err != nil {
		return nil, nil, false
	}

	// Time spent asking doesn't count against the drops: a run that got any
	// ref refused has to get rid of it, or a clone with enough of them would
	// never be done.
	dropping, cancelDropping := context.WithTimeout(ctx, staleRefLimit)
	defer cancelDropping()
	for _, r := range refs {
		if !missing[r.Commit] {
			continue
		}
		reply := replies[r.Commit]
		switch {
		case reply.answer == remoteUnreachable:
			r.Why, r.Retry = "the remote couldn't be reached to ask whether it still has the commit", true
			if limited.Err() != nil {
				r.Why = "time ran out before the remote said whether it still has the commit"
			}
		case !strings.HasPrefix(r.Ref, originRefs):
			r.Why = "it isn't a remote-tracking ref of origin, so niwa leaves it to you"
		case reply.answer != remoteRefuses:
			r.Why = "the remote's answer doesn't prove the commit is gone: " + reply.words
		default:
			// A question cut short by the time limit isn't an answer.
			if r.Why = dropRef(dropping, repoDir, r, gone); r.Why != "" {
				r.Retry = dropping.Err() != nil
			}
		}
		if r.Why == "" {
			dropped = append(dropped, r)
		} else {
			left = append(left, r)
		}
	}
	return dropped, left, len(left) == 0
}

// remoteReachable reports whether origin answers at all.
func remoteReachable(ctx context.Context, repoDir string) bool {
	_, err := boundedGit(ctx, "-C", repoDir, "ls-remote", "--quiet", "origin", "HEAD")
	return err == nil
}

// dropRef deletes r, whose commit the remote refused, once gone says the host
// mirror lost it too. The delete names the commit, so a ref that moved since
// it was read stays. It returns why the ref was kept, or "".
func dropRef(ctx context.Context, repoDir string, r unreadableRef, gone goneFromMirror) string {
	if gone == nil {
		return "there's no host mirror to check for the commit"
	}
	lost, err := gone(ctx, repoDir, []string{r.Commit})
	if err != nil {
		return "niwa can't tell whether the host mirror has the commit: " + mirror.CleanText(err.Error())
	}
	if !lost[r.Commit] {
		return "a store of the host mirror still holds the commit"
	}
	if out, err := boundedGit(ctx, "-C", repoDir, "update-ref", "--no-deref", "-d", r.Ref, r.Commit); err != nil {
		return "deleting it failed: " + mirror.CleanText(strings.TrimSpace(childoutput.Scrub(ctx, out)+" "+err.Error()))
	}
	return ""
}

// remoteAnswer is what origin said about one commit.
type remoteAnswer int

const (
	remoteUnreachable remoteAnswer = iota // no answer: it can't be reached, or time ran out
	remoteServes                          // the commit was fetched
	remoteRefuses                         // "not our ref": the remote doesn't have it
	remoteUnclear                         // it can be reached, and said anything else
)

// askRemote asks origin for commit by id. The fetch's exit status doesn't
// decide: git fails it while any other ref is unreadable, even after the
// commit arrived. Only the server's own refusal of this very commit counts as
// a no, and only a commit the clone can now read counts as a yes. No ref and
// no FETCH_HEAD is written. The question goes over protocol version 2,
// whatever the machine's git configuration says: over an older one git turns
// the request down itself, and the server never gives its own refusal.
//
// Any other outcome is a lost connection or an answer niwa doesn't know, and
// git's words don't tell those apart reliably. So niwa asks origin something
// it can always answer: if that fails, the remote is unreachable. If it
// works, the commit is asked for once more, in case the connection only
// dropped for a moment, and a second odd answer is remoteUnclear, returned
// with what git said.
func askRemote(ctx context.Context, repoDir, commit string) (answer remoteAnswer, words string) {
	for range 2 {
		out, _ := boundedGit(ctx, "-C", repoDir, "-c", "protocol.version=2", "fetch", "--no-auto-maintenance", "--no-tags",
			"--no-prune", "--no-write-fetch-head", "--no-recurse-submodules", "--refmap=", "origin", commit)
		if missing, err := missingObjects(ctx, repoDir, []string{commit}); err == nil && !missing[commit] {
			return remoteServes, ""
		}
		for _, line := range strings.Split(out, "\n") {
			if strings.HasSuffix(strings.TrimSpace(line), "upload-pack: not our ref "+commit) {
				return remoteRefuses, ""
			}
		}
		if !remoteReachable(ctx, repoDir) {
			return remoteUnreachable, ""
		}
		words = gitComplaint(childoutput.Scrub(ctx, out))
	}
	return remoteUnclear, words
}

// gitComplaint is the first error line of what git printed, made safe to
// show, or words saying there was none.
func gitComplaint(out string) string {
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "fatal: ") || strings.HasPrefix(line, "error: ") {
			return mirror.CleanText(line)
		}
	}
	return "git printed no error"
}

// unreadableRefs lists the refs of repoDir, and the detached HEADs of its
// worktrees, whose object the clone can't read. A symbolic ref is left out:
// the ref it names is listed itself.
func unreadableRefs(ctx context.Context, repoDir string) ([]unreadableRef, error) {
	out, err := gitCommand(ctx, "-C", repoDir, "for-each-ref", "--format=%(objectname) %(refname) %(symref)").Output()
	if err != nil {
		return nil, fmt.Errorf("listing refs: %w", err)
	}
	var all []unreadableRef
	for _, line := range strings.Split(string(out), "\n") {
		if f := strings.Fields(line); len(f) == 2 {
			all = append(all, unreadableRef{Commit: f[0], Ref: f[1], Dir: repoDir})
		}
	}
	out, err = gitCommand(ctx, "-C", repoDir, "worktree", "list", "--porcelain").Output()
	if err != nil {
		return nil, fmt.Errorf("listing worktrees: %w", err)
	}
	var dir, head string
	for _, line := range strings.Split(string(out), "\n") {
		if v, ok := strings.CutPrefix(line, "worktree "); ok {
			dir = v
		} else if v, ok := strings.CutPrefix(line, "HEAD "); ok {
			head = v
		} else if line == "detached" {
			all = append(all, unreadableRef{Commit: head, Ref: "HEAD", Dir: dir})
		} else if n := len(all) - 1; n < 0 || all[n].Ref != "HEAD" || all[n].Dir != dir {
			continue
		} else if strings.HasPrefix(line, "prunable") {
			all[n].PruneFrom = repoDir
		} else if strings.HasPrefix(line, "locked") {
			if _, err := os.Lstat(filepath.Join(dir, ".git")); err != nil {
				all[n].PruneFrom, all[n].Locked = repoDir, true
			}
		}
	}

	ids := make([]string, 0, len(all))
	for _, r := range all {
		ids = append(ids, r.Commit)
	}
	missing, err := missingObjects(ctx, repoDir, ids)
	if err != nil {
		return nil, err
	}
	var unreadable []unreadableRef
	for _, r := range all {
		if missing[r.Commit] {
			unreadable = append(unreadable, r)
		}
	}
	return unreadable, nil
}

// missingObjects returns which of ids repoDir can't read.
func missingObjects(ctx context.Context, repoDir string, ids []string) (map[string]bool, error) {
	cmd := gitCommand(ctx, "-C", repoDir, "cat-file", "--batch-check")
	cmd.Stdin = strings.NewReader(strings.Join(ids, "\n") + "\n")
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("reading objects: %w", err)
	}
	missing := map[string]bool{}
	for _, line := range strings.Split(string(out), "\n") {
		if id, ok := strings.CutSuffix(line, " missing"); ok {
			missing[id] = true
		}
	}
	return missing, nil
}

// boundedGit runs git under remoteAnswerLimit and returns everything it
// printed, untranslated, since askRemote reads git's words.
func boundedGit(ctx context.Context, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, remoteAnswerLimit)
	defer cancel()
	cmd := gitCommand(ctx, args...)
	if cmd.Env == nil {
		cmd.Env = os.Environ()
	}
	cmd.Env = append(cmd.Env, "LC_ALL=C")
	if cmd.WaitDelay == 0 {
		// A transport process that outlives a killed git would hold the
		// output pipe open.
		cmd.WaitDelay = gitWaitDelay
	}
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// droppedRefLine is the line that names one dropped ref.
func droppedRefLine(repo string, r unreadableRef) string {
	return fmt.Sprintf("%s: dropped the stale %s in %s: its commit %s is gone from the remote and from the host mirror",
		repo, r.Ref, r.Dir, r.Commit)
}

// undecidedRefNote is what the fetch warning says about a ref marked Retry.
func undecidedRefNote(r unreadableRef) string {
	return fmt.Sprintf("%s names commit %s, which can't be read, and %s; niwa left the ref in place, and the next niwa apply asks again",
		r.Ref, r.Commit, r.Why)
}

// moveTarget returns what a local branch or a detached HEAD of repoDir can be
// moved to so it stops blocking the fetch: origin's copy of the default branch
// where the clone can read it. That copy may be stale itself, and just dropped,
// and nothing makes it again while the fetch is blocked. Then it's the id of
// the remote's own tip of that branch, or of its HEAD when it has no such
// branch, fetched into the clone. It returns "" when neither can be had. No ref
// is changed.
func moveTarget(ctx context.Context, repoDir, defaultBranch string) string {
	tracking := originRefs + defaultBranch
	if gitCommand(ctx, "-C", repoDir, "cat-file", "-e", tracking+"^{commit}").Run() == nil {
		return tracking
	}
	ctx, cancel := context.WithTimeout(ctx, remoteAnswerLimit)
	defer cancel()
	for _, name := range []string{"refs/heads/" + defaultBranch, "HEAD"} {
		out, err := boundedGit(ctx, "-C", repoDir, "ls-remote", "--quiet", "origin", name)
		if err != nil {
			return ""
		}
		for _, line := range strings.Split(out, "\n") {
			// ls-remote matches the end of a name too, so the name is checked.
			if f := strings.Fields(line); len(f) == 2 && f[1] == name {
				if answer, _ := askRemote(ctx, repoDir, f[0]); answer == remoteServes {
					return f[0]
				}
				return ""
			}
		}
	}
	return ""
}

// blockedClone is a clone that gets no updates until a person deals with the
// refs in it. MoveTo is what its branches and detached HEADs can be moved to
// (moveTarget).
type blockedClone struct {
	Repo, Dir, MoveTo string
	Refs              []unreadableRef
}

// FetchBlockedError is what Apply returns, joined with a setup step's error if
// there is one, when one or more clones can't be fetched until someone acts,
// because a ref niwa won't drop names a commit that can't be read. A
// remote that can't be reached, or is lost part way through the questions,
// isn't one: that is a warning, and the next apply tries again.
//
// The message speaks for these clones alone. Much of what can go wrong beside
// them is only a warning, so it can't say the rest of the apply went well.
type FetchBlockedError struct {
	clones []blockedClone
}

func (e *FetchBlockedError) Error() string {
	var b strings.Builder
	b.WriteString("these clones get no updates until you fix them, then run niwa apply again")
	for _, c := range e.clones {
		fmt.Fprintf(&b, "\n  %s in %s was not fetched:", c.Repo, c.Dir)
		for _, r := range c.Refs {
			// The commit isn't proven gone for any of these: an old store of
			// the mirror may still hold it.
			fmt.Fprintf(&b, "\n    %s names commit %s, which can't be read; %s\n      to clear it, if you don't need that commit: %s",
				r.Ref, r.Commit, r.Why, r.remedy(c.MoveTo))
		}
	}
	return b.String()
}

// moved reports whether remedy moves r, rather than removing it.
func (r unreadableRef) moved() bool {
	return r.PruneFrom == "" && (r.Ref == "HEAD" || strings.HasPrefix(r.Ref, "refs/heads/"))
}

// remedy is the command that gets r out of the way of a fetch. A branch and a
// detached HEAD are moved to moveTo rather than deleted, which leaves the files
// in the working tree alone. With no moveTo, the person has to pick the commit.
// Deleting refs/stash would take every stash entry with it, so only the newest,
// the one the ref names, is removed.
func (r unreadableRef) remedy(moveTo string) string {
	git := "git -C " + shellQuotePath(r.Dir)
	target := shellQuotePath(moveTo)
	if moveTo == "" {
		target = "COMMIT, where COMMIT is one this clone can read"
	}
	switch {
	case r.PruneFrom != "":
		clone := "git -C " + shellQuotePath(r.PruneFrom)
		prune := clone + " worktree prune, which forgets the worktree at " + shellQuotePath(r.Dir) +
			" and any other whose directory is gone"
		if r.Locked {
			return clone + " worktree unlock " + shellQuotePath(r.Dir) + " && " + prune +
				"; it's locked, so if it's only on a drive that isn't mounted, mount that and run niwa apply again instead"
		}
		return prune
	case r.Ref == "HEAD":
		return git + " update-ref --no-deref HEAD " + target
	case strings.HasPrefix(r.Ref, "refs/heads/"):
		return git + " update-ref " + shellQuotePath(r.Ref) + " " + target
	case r.Ref == "refs/stash":
		return git + " reflog delete --updateref --rewrite 'refs/stash@{0}', which removes the newest stash entry alone; if " +
			git + " stash list then prints nothing, also " + git + " update-ref -d refs/stash"
	default:
		// Not fetch --prune for a remote-tracking ref: that clears it only when
		// the remote no longer has a branch of that name.
		return git + " update-ref --no-deref -d " + shellQuotePath(r.Ref)
	}
}

// shellQuotePath quotes s for a shell when it holds anything but the plain
// characters of a path.
func shellQuotePath(s string) string {
	for _, c := range s {
		if !strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789/._-+@:", c) {
			return shellSingleQuote(s)
		}
	}
	return s
}

// goneFromMirrorOf returns the mirror half of a stale ref's proof for repo, or
// nil when the Applier has no home to look for a mirror in.
func (a *Applier) goneFromMirrorOf(instanceRoot, repo string) goneFromMirror {
	if a.DeveloperHome == "" {
		return nil
	}
	return func(ctx context.Context, clone string, ids []string) (map[string]bool, error) {
		return mirror.GoneFrom(ctx, a.DeveloperHome, filepath.Dir(instanceRoot), repo, clone, ids)
	}
}
