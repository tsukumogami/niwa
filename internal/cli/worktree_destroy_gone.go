package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
	"github.com/tsukumogami/niwa/internal/worktree"
)

// goneJudgement is what judgeGoneWorktree decided for a destroy that goes on.
type goneJudgement struct {
	gone, branchAbsent, repoAbsent bool
	// record is the removal record written for the items a release let go,
	// in the store of the workspace at root; empty when none was.
	root, record string
	// released is every item a release let go, which the record names.
	released []release.Release
}

// goneKeepRefusal is a keep of judgeGoneWorktree that has a reason word of
// its own for the niwa.refusal/v1 document. Its text and exit code are the
// wrapped error's.
type goneKeepRefusal struct {
	err  error
	word string
}

func (e *goneKeepRefusal) Error() string { return e.err.Error() }

func (e *goneKeepRefusal) Unwrap() error { return e.err }

// RefusalReason is the word emitRefusalIfJSON puts in the document.
func (e *goneKeepRefusal) RefusalReason() string { return e.word }

// goneLoadConfigFunc loads the workspace configuration for judgeGoneWorktree.
// A variable so a test can take the file away after the workspace was found.
var goneLoadConfigFunc = sessionlist.LoadWorkspaceConfig

// judgeGoneWorktree runs before a forced `niwa worktree destroy` of one
// session, on the --by-path route too. It acts only when the destroy is
// forced, the session record isn't terminal, its fields pass
// ValidateRecordFields and its worktree directory is gone: a failed Ended
// write after a successful removal leaves exactly that, and force alone
// would have deleted the session branch with whatever it held. Then the
// session branch, and the gone worktree's HEAD when git still lists one, is
// judged against the proof remotes through the removal pass's environment,
// after the repository's configuration and identity checks. So are the
// repositories of its submodules, which git keeps in the clone and the removal
// deletes; one that keeps is printed with the commands to go on
// (printKeptSubmodules).
//
// gone is set when the destroy goes on through the gone-worktree path, in
// one of three cases. The branch is fully held and no submodule's repository
// keeps, and the branch is deleted. git positively answers that the branch
// doesn't exist (branchAbsent) and no submodule's repository keeps, and no
// branch delete runs. Or the session's repository is positively absent from
// the instance (repoAbsent), so DestroySession runs no git call and deletes
// nothing. A branch that isn't fully held, or any read that fails or gives
// anything short of a positive absence, keeps: a line on stderr names the
// gone worktree and the reason, the record stays as it was, no git worktree or
// branch call runs, and the error is exit 1. A worktree path that can't be
// read keeps the same way. In every other case gone is false and the destroy
// runs as before.
func judgeGoneWorktree(cmd *cobra.Command, instanceRoot, sessionID string) (goneJudgement, error) {
	if !sessionDestroyForce {
		return goneJudgement{}, nil
	}
	st, err := worktree.ReadSessionLifecycleState(filepath.Join(instanceRoot, ".niwa", "sessions"), sessionID)
	if err != nil || st.Terminal() {
		return goneJudgement{}, nil
	}
	branch := st.EffectiveBranchName()
	if worktree.ValidateRecordFields(instanceRoot, st.WorktreePath, branch) != nil {
		return goneJudgement{}, nil
	}
	stderr := cmd.ErrOrStderr()
	path := removal.ScrubEvidence(st.WorktreePath, 400)
	id := removal.ScrubEvidence(st.SessionID, 200)
	name := removal.ScrubEvidence(branch, 200)
	keep := func(reason string) error {
		fmt.Fprintf(stderr, "worktree %s for session %s is already gone; keeping branch %s: %s\n",
			path, id, name, removal.ScrubEvidence(reason, 400))
		return &sessionattach.ExitCodeError{Code: 1}
	}

	if _, lerr := os.Lstat(st.WorktreePath); lerr == nil {
		return goneJudgement{}, nil
	} else if !errors.Is(lerr, fs.ErrNotExist) {
		fmt.Fprintf(stderr, "worktree %s for session %s can't be read; keeping branch %s: %s\n",
			path, id, name, removal.ScrubEvidence(lerr.Error(), 400))
		return goneJudgement{}, &sessionattach.ExitCodeError{Code: 1}
	}

	repoDir, ferr := worktree.FindRepoInWorkspace(instanceRoot, st.Repo)
	if ferr != nil {
		// Only a positive absence goes on: DestroySession finds no
		// repository either, so it runs no git call and deletes nothing; it
		// only ends the record. Anything it can't read keeps.
		if why := repoAbsentFromInstance(instanceRoot, st.Repo); why != "" {
			return goneJudgement{}, keep(why)
		}
		fmt.Fprintf(stderr, "worktree %s for session %s is already gone, and its repository isn't in the instance; no branch is deleted\n",
			path, id)
		return goneJudgement{gone: true, repoAbsent: true}, nil
	}

	class, cerr := workspace.ClassifyCwd(instanceRoot)
	if cerr != nil {
		return goneJudgement{}, keep("the workspace root can't be found: " + cerr.Error())
	}
	if class.WorkspaceRoot == "" {
		return goneJudgement{}, keep("the workspace root can't be found for this instance")
	}
	// A missing file keeps too: the workspace root was just found by it.
	cfg, cfgErr := goneLoadConfigFunc(class.WorkspaceRoot)
	if errors.Is(cfgErr, fs.ErrNotExist) {
		return goneJudgement{}, keep(removalpass.MissingConfigReason(class.WorkspaceRoot))
	}
	if cfgErr != nil {
		return goneJudgement{}, keep("the workspace configuration can't be read: " + cfgErr.Error())
	}

	env := removalpass.NewRemovalEnv(class.WorkspaceRoot, enginebase.HomeDir(), os.Getenv("PATH"))
	defer env.Close()
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, removalpass.PassDeadline)
	defer cancel()
	// The instance's releases, read from niwa's host store and bound to the
	// creation time the instance's state records. One that can't be read
	// is no release, so the judgement keeps what it finds.
	var created time.Time
	var releases release.Set
	if c, err := removal.InstanceCreated(instanceRoot); err == nil {
		created = c
		releases = release.Load(enginebase.HomeDir(), class.WorkspaceRoot, filepath.Base(instanceRoot), created)
	}
	absent, released, submodules, why := env.BranchHeld(ctx, instanceRoot, repoDir, branch, st.WorktreePath, releases, removalpass.RemovalPolicy(cfg, env))
	if why == "" && len(submodules) > 0 {
		// The branch may not exist, so this line doesn't say it is kept.
		fmt.Fprintf(stderr, "worktree %s for session %s is already gone; nothing was removed: %s\n",
			path, id, keptSubmodulesReason(len(submodules)))
		printKeptSubmodules(stderr, instanceRoot, st.WorktreePath, submodules)
		return goneJudgement{}, &sessionattach.ExitCodeError{Code: 1}
	}
	if why != "" {
		err := keep(why)
		printKeptSubmodules(stderr, instanceRoot, st.WorktreePath, submodules)
		return goneJudgement{}, err
	}
	judged := goneJudgement{gone: true, branchAbsent: absent}
	if len(released) > 0 {
		// The removal record of what a release lets go, written before
		// anything is deleted. A write that fails keeps the branch, and the
		// session's record as it was; a delete that fails after it takes the record back
		// (destroyOneWorktree).
		rec, err := removalpass.WriteRemovalRecord(class.WorkspaceRoot, release.Removal{
			Instance:      filepath.Base(instanceRoot),
			Created:       created,
			WorkspaceRoot: class.WorkspaceRoot,
			RemovedAt:     time.Now(),
			Released:      released,
		}, instanceRoot)
		if err != nil {
			reason := removalpass.RemovalRecordUnwritten + ": the removal record of the released items couldn't be written: " + err.Error()
			return goneJudgement{}, &goneKeepRefusal{
				err:  keep(reason),
				word: removalpass.RemovalRecordUnwritten,
			}
		}
		judged.root, judged.record, judged.released = class.WorkspaceRoot, rec, released
		for _, r := range released {
			fmt.Fprintf(stderr, "worktree %s for session %s is already gone; %s\n", path, id, releasedLine(r))
		}
	}
	if absent {
		fmt.Fprintf(stderr, "worktree %s for session %s is already gone; branch already absent: %s, so there is nothing to delete\n",
			path, id, name)
		return judged, nil
	}
	holder := "its proof remotes hold"
	if len(released) > 0 {
		holder = "its proof remotes and its releases hold"
	}
	fmt.Fprintf(stderr, "worktree %s for session %s is already gone; %s branch %s, so it is deleted\n",
		path, id, holder, name)
	return judged, nil
}

// releasedLine says which release let an item go: "released <kind> <name>
// in <repo> at <commit> on <proof>", followed by releaseServer's " via
// <api base>" for a release checked against another server, the record's
// names scrubbed for a terminal.
func releasedLine(r release.Release) string {
	return fmt.Sprintf("released %s %s in %s at %s on %s%s", r.Item.Kind, removal.ScrubEvidence(r.Item.Name, 200),
		removal.ScrubEvidence(r.Item.Repo, 200), r.Commit, removal.ScrubEvidence(r.Proof, 400), releaseServer(r.APIBase))
}

// takeBackGoneRecord drops the removal record judgeGoneWorktree wrote, for a
// destroy that then deleted nothing after all, so the log shows no removal
// that didn't happen. A branch that isn't there any more keeps its record. A
// failure is said on w.
func takeBackGoneRecord(w io.Writer, instanceRoot string, j goneJudgement) {
	if branchesStillThere(instanceRoot, j.released) {
		takeBackRemovalRecord(w, j.root, j.record)
	}
}

// repoAbsentFromInstance returns "" only when repo is positively absent from
// instanceRoot: the instance root lists, and every place DestroySession's
// search would find it, <instance>/<group>/<repo> under each top-level
// directory that isn't hidden, reports ENOENT to Lstat. Otherwise it says
// why the absence can't be shown: the root can't be listed, a candidate
// can't be read (a group directory that can't be searched among them), or
// something is there that the search doesn't take for the repository.
func repoAbsentFromInstance(instanceRoot, repo string) string {
	entries, err := os.ReadDir(instanceRoot)
	if err != nil {
		return "the instance root can't be read, so the session's repository can't be shown absent: " + err.Error()
	}
	for _, top := range entries {
		if !top.IsDir() || strings.HasPrefix(top.Name(), ".") {
			continue
		}
		candidate := filepath.Join(instanceRoot, top.Name(), repo)
		_, lerr := os.Lstat(candidate)
		switch {
		case lerr == nil:
			return candidate + " is there but isn't a repository the destroy can use"
		case !errors.Is(lerr, syscall.ENOENT):
			return candidate + " can't be read: " + lerr.Error()
		}
	}
	return ""
}
