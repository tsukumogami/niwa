package workspace

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/mirror"
)

// originRefs is the only namespace a stale ref is ever dropped from: niwa's
// copies of the remote's branches, which the next fetch makes again for any
// branch the remote still has.
const originRefs = "refs/remotes/origin/"

// remoteAnswerLimit bounds one question to the remote about a stale ref, and
// staleRefLimit all of them for one clone. Refs left over when it runs out are
// kept, and the next apply goes on with them.
const (
	remoteAnswerLimit = time.Minute
	staleRefLimit     = 5 * time.Minute
)

// unreadableRef is a ref, or the detached HEAD of a worktree, whose commit the
// clone can't read. git fetch refuses to fetch anything while one exists.
type unreadableRef struct {
	Ref    string // the full ref name, or HEAD for a detached HEAD
	Commit string
	// Dir is the worktree of a detached HEAD, and the clone otherwise.
	Dir string
	// Why says why niwa left the ref in place. Empty for one it dropped.
	Why string
	// Retry marks a ref left only because nobody answered this time: the
	// connection was lost, or time ran out. The next apply asks again, so it's
	// a warning and never a clone that needs a person.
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
// fetched into the clone, which makes its ref readable again. Local branches,
// tags, the stash, HEAD and other remotes' refs are never changed.
func clearStaleRefs(ctx context.Context, repoDir string, gone goneFromMirror) (dropped, left []unreadableRef, cleared bool) {
	refs, err := unreadableRefs(ctx, repoDir)
	if err != nil || len(refs) == 0 {
		return nil, nil, false
	}
	ctx, cancel := context.WithTimeout(ctx, staleRefLimit)
	defer cancel()
	if _, err := boundedGit(ctx, "-C", repoDir, "ls-remote", "--quiet", "origin", "HEAD"); err != nil {
		return nil, nil, false
	}

	answers := map[string]remoteAnswer{}
	for _, r := range refs {
		if !strings.HasPrefix(r.Ref, originRefs) {
			r.Why = "it isn't a remote-tracking ref of origin, so niwa leaves it to you"
			left = append(left, r)
			continue
		}
		if _, asked := answers[r.Commit]; !asked {
			answers[r.Commit] = askRemote(ctx, repoDir, r.Commit)
		}
		switch answers[r.Commit] {
		case remoteServes:
			continue
		case remoteUnsure:
			r.Why, r.Retry = "the remote didn't say whether it still has the commit", true
			left = append(left, r)
			continue
		case remoteWontSay:
			r.Why = "the remote doesn't answer for a commit by its id, so niwa can't prove the commit is gone"
			left = append(left, r)
			continue
		}
		if why := dropRef(ctx, repoDir, r, gone); why != "" {
			// A question cut short by the time limit isn't an answer either.
			r.Why, r.Retry = why, ctx.Err() != nil
			left = append(left, r)
			continue
		}
		dropped = append(dropped, r)
	}
	return dropped, left, len(left) == 0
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
		return "deleting it failed: " + mirror.CleanText(strings.TrimSpace(out+" "+err.Error()))
	}
	return ""
}

// remoteAnswer is what origin said about one commit.
type remoteAnswer int

const (
	remoteUnsure  remoteAnswer = iota // no answer, or one that proves nothing
	remoteServes                      // the commit was fetched
	remoteRefuses                     // "not our ref": the remote doesn't have it
	remoteWontSay                     // it takes no request by id, now or later
)

// askRemote asks origin for commit by id. The fetch's exit status doesn't
// decide: git fails it while any other ref is unreadable, even after the
// commit arrived. Only the server's own refusal of this very commit counts as
// a no, and only a commit the clone can now read counts as a yes. No ref and
// no FETCH_HEAD is written.
func askRemote(ctx context.Context, repoDir, commit string) remoteAnswer {
	out, err := boundedGit(ctx, "-C", repoDir, "fetch", "--no-auto-maintenance", "--no-tags", "--no-prune", "--no-write-fetch-head",
		"--no-recurse-submodules", "--refmap=", "origin", commit)
	if missing, merr := missingObjects(ctx, repoDir, []string{commit}); merr != nil {
		return remoteUnsure
	} else if !missing[commit] {
		return remoteServes
	}
	if err == nil {
		return remoteUnsure
	}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasSuffix(line, "upload-pack: not our ref "+commit) {
			return remoteRefuses
		}
		if strings.HasSuffix(line, "Server does not allow request for unadvertised object "+commit) {
			return remoteWontSay
		}
	}
	return remoteUnsure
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

// blockedClone is a clone that gets no updates until a person deals with the
// refs in it.
type blockedClone struct {
	Repo, Dir, DefaultBranch string
	Refs                     []unreadableRef
}

// FetchBlockedError is what Apply returns when everything was applied but one
// or more clones can't be fetched, now or on any later apply, because a ref
// niwa won't drop names a commit that can't be read. A remote that can't be
// reached, or is lost part way through the questions, isn't one: that is a
// warning, and the next apply tries again.
type FetchBlockedError struct{ clones []blockedClone }

func (e *FetchBlockedError) Error() string {
	var b strings.Builder
	b.WriteString("everything else was applied, but these clones get no updates until you fix them, then run niwa apply again")
	for _, c := range e.clones {
		fmt.Fprintf(&b, "\n  %s in %s was not fetched:", c.Repo, c.Dir)
		for _, r := range c.Refs {
			fmt.Fprintf(&b, "\n    %s names commit %s, which can't be read; %s\n      to clear it: %s",
				r.Ref, r.Commit, r.Why, r.remedy(c.DefaultBranch))
		}
	}
	return b.String()
}

// remedy is the command that gets r out of the way of a fetch. A branch and a
// detached HEAD are moved rather than deleted, which leaves the files in the
// working tree alone. Deleting refs/stash would take every stash entry with
// it, so only the newest, the one the ref names, is removed.
func (r unreadableRef) remedy(defaultBranch string) string {
	if defaultBranch == "" {
		defaultBranch = "main"
	}
	git := "git -C " + shellQuotePath(r.Dir)
	switch {
	case r.Ref == "HEAD":
		return git + " update-ref --no-deref HEAD " + originRefs + defaultBranch
	case strings.HasPrefix(r.Ref, "refs/heads/"):
		return git + " update-ref " + shellQuotePath(r.Ref) + " " + originRefs + defaultBranch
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
