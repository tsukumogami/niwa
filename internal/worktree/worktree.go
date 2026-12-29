// Package worktree holds the per-session git-worktree lifecycle: creating a
// worktree on a fresh branch, scaffolding its .niwa layout, persisting the
// session lifecycle state, and tearing the worktree down again. It is a leaf
// package — it imports neither internal/mcp nor internal/workspace — so the
// CLI and the bootstrap orchestrator share one implementation of the
// worktree+session primitives.
package worktree

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tsukumogami/niwa/internal/childoutput"
	"github.com/tsukumogami/niwa/internal/gitexclude"
	"github.com/tsukumogami/niwa/internal/mounts"
)

// GitInvoker is the test-injection seam for the session-create pipeline's
// git subprocess calls. It is the structural equivalent of
// workspace.GitInvoker — using a local interface here avoids an import
// cycle while letting production callers pass workspace.StdGitInvoker()
// directly. Go's structural typing makes the cross-package interface
// assignment compile without an explicit adapter.
type GitInvoker interface {
	CommandContext(ctx context.Context, args ...string) *exec.Cmd
}

// WorktreeRemover removes a linked worktree inside an instance without git:
// its work tree, then its admin directory. It is the structural equivalent
// of the removal package's no-follow walk (removal.NoFollowRemover), which
// opens every directory relative to its parent without following a link and
// stops, with the path named, on a link swapped in, another filesystem, a
// repository inside the tree or a locked worktree. A local interface here
// keeps this package from importing internal/removal. DestroySession removes
// through one; DiscardingGitWorktreeRemover is the one its callers pass that
// keep running a `git worktree remove --force` whose result is discarded,
// and GoneWorktreeRemover the one a forced destroy of an already gone
// worktree passes, which keeps git's exit code.
type WorktreeRemover interface {
	RemoveWorktree(instance, workTree, adminDir string) error
}

// CreateSessionParams collects the inputs to CreateSession. The struct is
// what the CLI builds for the `session/<sid>` default and what RunBootstrap
// builds for the `niwa-bootstrap/<sid>` prefix.
//
// BranchPrefix carries the load-bearing decision for branch naming. Empty
// means "session/" (back-compat for every existing caller); a non-empty
// value (e.g., "niwa-bootstrap/") prepends to the generated session ID. The
// resulting branch name is persisted into SessionLifecycleState.BranchName so
// destroy and the push-hint warning resolve to the right ref.
//
// GitInvoker is the seam the worktree-add and branch-delete subprocess calls
// flow through so unit tests can record argv and inject failures without
// forking real git.
type CreateSessionParams struct {
	InstanceRoot    string
	Repo            string
	Purpose         string
	ParentSessionID string
	BranchPrefix    string
	GitInvoker      GitInvoker
	// CreatedBy, ClaudeTranscriptPath, ClaudeSessionID and ClaudeJobListed
	// are copied into the session record; see SessionLifecycleState.
	CreatedBy            string
	ClaudeTranscriptPath string
	ClaudeSessionID      string
	ClaudeJobListed      *bool
}

// ErrSessionUnknownRole is returned by CreateSession when the named repo
// is not a cloned git repository in the workspace. Callers map this to the
// UNKNOWN_ROLE structured error code.
var ErrSessionUnknownRole = errors.New("unknown role")

// ErrSessionAttached is returned by DestroySession when the session's
// worktree is held by a live attach process and force is false. It guards
// the preserved worktree-attach primitive: destroying a worktree out from
// under a live `niwa session attach` process would force-remove a directory
// that process is actively using, risking loss of uncommitted work. Callers
// (e.g. the CLI destroy command) map this to the SESSION_ATTACHED structured
// error code. Passing force=true bypasses the guard.
var ErrSessionAttached = errors.New("session attached")

// ErrWorktreeDirty is returned by DestroySession when the session's worktree
// holds uncommitted changes, or anything in the folder of a submodule with no
// repository checked out, and force is false. It is the worktree analog of
// the dirty-tree part of destroy and reset's check: removing a worktree with
// uncommitted work would discard that work irrecoverably (the worktree dir is
// deleted by `git worktree remove --force`). Callers map this to an
// actionable message instructing the operator to commit/stash or pass --force.
// Passing force=true bypasses the guard.
var ErrWorktreeDirty = errors.New("worktree has uncommitted changes")

// branchNameForbiddenChars are the ASCII characters git rejects in a ref name
// and that would additionally be ambiguous or dangerous in the argv position
// destroy puts the branch name in. The set matches git-check-ref-format's
// rules for the characters callers most plausibly control.
const branchNameForbiddenChars = "~^:?*[\\"

// ValidateRecordFields checks the two session-record fields that reach git in
// an argv position: the worktree path and the branch name. A session record is
// a JSON file on disk that any process running as the user can write, so both
// fields are untrusted input by the time destroy reads them back; neither is
// validated on write. The guard runs immediately before the git calls rather
// than at read time so every teardown path gets it.
//
// It takes the fields individually rather than a SessionLifecycleState because
// workspace.DefaultDestroySession parses its own minimal struct out of the same
// JSON and must route through the same rules.
//
// worktreePath must resolve inside <instanceRoot>/.niwa/worktrees/ — the only
// directory CreateSession ever writes a worktree into. branchName must satisfy
// git's ref rules as they apply here: no leading dash (which git would read as
// an option, e.g. `--upload-pack=...`), no `@{` (`git branch -d -- '@{-1}'`
// deletes the previously checked-out branch), and no character that makes the
// name unprintable or ambiguous. It fails closed: an unverifiable field is a
// refusal, not a warning.
func ValidateRecordFields(instanceRoot, worktreePath, branchName string) error {
	if err := validateRecordWorktreePath(instanceRoot, worktreePath); err != nil {
		return err
	}
	return validateRecordBranchName(branchName)
}

// validateRecordWorktreePath asserts worktreePath lies at or under
// <instanceRoot>/.niwa/worktrees/, the only directory CreateSession ever puts a
// worktree in. A `..` component is refused outright rather than cleaned away:
// cleaning it is only correct when nothing along the path is a symlink, and a
// record that carries one was not written by CreateSession regardless. The
// containment test then runs on the symlink-resolved forms of both sides, so a
// symlinked instance root (/tmp on macOS, a symlinked home) does not produce a
// false refusal while a symlink planted inside the worktrees directory cannot
// point teardown at an unrelated tree.
func validateRecordWorktreePath(instanceRoot, worktreePath string) error {
	if worktreePath == "" {
		return errors.New("invalid session record: worktree_path is empty")
	}
	for _, part := range strings.Split(filepath.ToSlash(worktreePath), "/") {
		if part == ".." {
			return fmt.Errorf("invalid session record: worktree_path %q contains a %q component", worktreePath, "..")
		}
	}

	worktreesRoot := filepath.Join(instanceRoot, ".niwa", "worktrees")
	absRoot, err := filepath.Abs(worktreesRoot)
	if err != nil {
		return fmt.Errorf("invalid session record: resolving worktrees root %s: %w", worktreesRoot, err)
	}
	absPath, err := filepath.Abs(worktreePath)
	if err != nil {
		return fmt.Errorf("invalid session record: resolving worktree_path %q: %w", worktreePath, err)
	}

	if !pathWithin(resolveForContainment(absRoot), resolveForContainment(absPath)) {
		return fmt.Errorf("invalid session record: worktree_path %q is outside %s", worktreePath, absRoot)
	}
	return nil
}

// resolveForContainment returns p with every symlink along it resolved. A path
// that does not exist — the worktree of a session being destroyed a second
// time, or the worktrees directory of an instance that never created one — is
// resolved as far as its deepest existing ancestor, with the remaining
// components rejoined verbatim. That is sound here only because the caller has
// already refused `..` components, so the unresolved tail cannot walk upward.
func resolveForContainment(p string) string {
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		return filepath.Clean(resolved)
	}
	ancestor := p
	var tail []string
	for {
		parent := filepath.Dir(ancestor)
		if parent == ancestor {
			return filepath.Clean(p)
		}
		tail = append([]string{filepath.Base(ancestor)}, tail...)
		ancestor = parent
		if resolved, err := filepath.EvalSymlinks(ancestor); err == nil {
			return filepath.Clean(filepath.Join(append([]string{resolved}, tail...)...))
		}
	}
}

// pathWithin reports whether candidate is at or under root. Both arguments are
// expected to be absolute and to have had the same resolution applied.
func pathWithin(root, candidate string) bool {
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(candidate))
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// validateRecordBranchName asserts branchName is a plausible git branch ref.
// The rules are git-check-ref-format's, restricted to what a record can carry:
// no unprintable rune (which covers ASCII control bytes, DEL, and the Unicode
// bidirectional overrides that would let a crafted name reorder the recovery
// command destroy prints), no space, none of ~^:?*[\, no `..`, no leading dash,
// no trailing .lock, no leading/trailing or doubled slash, not a bare `@`, and
// no `@{` anywhere.
func validateRecordBranchName(branchName string) error {
	if branchName == "" {
		return errors.New("invalid session record: branch_name is empty")
	}
	if !utf8.ValidString(branchName) {
		return fmt.Errorf("invalid session record: branch_name %q is not valid UTF-8", branchName)
	}
	for _, r := range branchName {
		switch {
		case r == ' ':
			return fmt.Errorf("invalid session record: branch_name %q contains a space", branchName)
		case !unicode.IsPrint(r):
			return fmt.Errorf("invalid session record: branch_name %q contains a non-printable character (U+%04X)", branchName, r)
		case strings.ContainsRune(branchNameForbiddenChars, r):
			return fmt.Errorf("invalid session record: branch_name %q contains the forbidden character %q", branchName, r)
		}
	}
	if strings.Contains(branchName, "..") {
		return fmt.Errorf("invalid session record: branch_name %q contains %q", branchName, "..")
	}
	if strings.HasPrefix(branchName, "-") {
		return fmt.Errorf("invalid session record: branch_name %q starts with a dash", branchName)
	}
	if strings.HasSuffix(branchName, ".lock") {
		return fmt.Errorf("invalid session record: branch_name %q ends with %q", branchName, ".lock")
	}
	if strings.HasPrefix(branchName, "/") || strings.HasSuffix(branchName, "/") || strings.Contains(branchName, "//") {
		return fmt.Errorf("invalid session record: branch_name %q has a leading, trailing, or repeated %q", branchName, "/")
	}
	if branchName == "@" {
		return fmt.Errorf("invalid session record: branch_name %q is the single character %q", branchName, "@")
	}
	if strings.Contains(branchName, "@{") {
		return fmt.Errorf("invalid session record: branch_name %q contains %q", branchName, "@{")
	}
	return nil
}

// ValidRecordBranchName reports whether a session record's branch name passes
// the check DestroySession makes before the name reaches git
// (validateRecordBranchName).
func ValidRecordBranchName(branchName string) bool {
	return validateRecordBranchName(branchName) == nil
}

// worktreeHasUncommittedChanges reports whether worktreePath has uncommitted
// git changes. Unlike the check destroy and reset share, which runs through
// the removal pass's git, this guard still runs bare `git status --porcelain`
// in the worktree, with the repository's own configuration and hooks, and
// treats any non-empty output as dirty. All git access flows through
// gitInvoker so the destroy path stays test-injectable and the worktree
// package stays a leaf (no
// internal/workspace import). It fails closed: a worktree path that cannot be
// stat'd — missing, unreadable, a symlink loop — is an error, not a "clean"
// verdict. Reporting an unverifiable worktree as clean would let a record that
// points somewhere unexpected walk straight past the guard and into `git
// worktree remove --force`; the caller is better served by a refusal it can
// retry with --force.
func worktreeHasUncommittedChanges(ctx context.Context, worktreePath string, gitInvoker GitInvoker) (bool, error) {
	if worktreePath == "" {
		return false, errors.New("worktree path is empty")
	}
	if _, err := os.Stat(worktreePath); err != nil {
		return false, fmt.Errorf("checking worktree %s: %w", worktreePath, err)
	}
	out, err := gitInvoker.CommandContext(ctx, "-C", worktreePath, "status", "--porcelain").Output()
	if err != nil {
		return false, fmt.Errorf("checking git status for worktree %s: %w", worktreePath, err)
	}
	return len(strings.TrimSpace(string(out))) > 0, nil
}

// scaffoldWorktreeNiwa creates the minimal .niwa layout for a per-session
// worktree. It creates only:
//
//   - .niwa/sessions/
//
// where SessionLifecycleState files live. It does NOT create mcp.json or
// workspace-context.md — those are main-instance artifacts that are not
// needed in session worktrees.
func scaffoldWorktreeNiwa(worktreePath string) error {
	niwaDir := filepath.Join(worktreePath, ".niwa")
	dirs := []string{
		niwaDir,
		filepath.Join(niwaDir, "sessions"),
	}
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return fmt.Errorf("scaffoldWorktreeNiwa: creating %s: %w", d, err)
		}
	}
	return nil
}

// findRepoInWorkspace scans instanceRoot two levels deep for a directory
// named repoName that contains a .git entry, returning its absolute path.
// Returns an error if no such directory is found.
func findRepoInWorkspace(instanceRoot, repoName string) (string, error) {
	topEntries, err := os.ReadDir(instanceRoot)
	if err != nil {
		return "", fmt.Errorf("scanning workspace: %w", err)
	}
	for _, top := range topEntries {
		if !top.IsDir() || strings.HasPrefix(top.Name(), ".") {
			continue
		}
		groupDir := filepath.Join(instanceRoot, top.Name())
		subEntries, err := os.ReadDir(groupDir)
		if err != nil {
			continue
		}
		for _, sub := range subEntries {
			if !sub.IsDir() || sub.Name() != repoName {
				continue
			}
			candidate := filepath.Join(groupDir, sub.Name())
			if _, err := os.Stat(filepath.Join(candidate, ".git")); err == nil {
				return candidate, nil
			}
		}
	}
	return "", fmt.Errorf("repo %q not found in workspace %s", repoName, instanceRoot)
}

// FindRepoInWorkspace is the repository DestroySession removes a session's
// worktree from and deletes its branch in: the directory named repoName two
// levels under instanceRoot that holds a .git entry. A caller that judges
// the session branch before DestroySession runs uses it to judge the same
// repository.
func FindRepoInWorkspace(instanceRoot, repoName string) (string, error) {
	return findRepoInWorkspace(instanceRoot, repoName)
}

// CreateSession validates the role, generates a session ID, creates a git
// worktree on a new branch, scaffolds the .niwa layout, and writes the
// session state file. On any failure after the worktree is created the
// worktree is removed before returning.
//
// params.BranchPrefix controls the branch name: empty == historic
// `session/<sid>`, non-empty == `<prefix><sid>` (e.g. `niwa-bootstrap/<sid>`
// for the bootstrap orchestrator). The chosen branch name is persisted into
// SessionLifecycleState.BranchName via NewSessionLifecycleState so destroy
// and warning paths resolve correctly.
//
// All git invocations route through params.GitInvoker so unit tests can
// record argv and inject faults without a real git binary. Returns
// (sessionID, worktreePath, branchName, error). A non-nil error may have a
// non-empty branchName when the caller needs to clean up after CreateSession
// partially succeeded.
func CreateSession(ctx context.Context, params CreateSessionParams) (sessionID, worktreePath, branchName string, err error) {
	if params.Repo == "" {
		return "", "", "", errors.New("repo is required")
	}
	if params.Purpose == "" {
		return "", "", "", errors.New("purpose is required")
	}
	if params.GitInvoker == nil {
		return "", "", "", errors.New("git invoker not configured")
	}

	// Validate the repo exists as a cloned git repository in the workspace.
	// This is the genuine precondition for a session: a worktree can only
	// be added to a real repo. A missing repo maps to UNKNOWN_ROLE.
	repoPath, repoErr := findRepoInWorkspace(params.InstanceRoot, params.Repo)
	if repoErr != nil {
		return "", "", "", fmt.Errorf("%w: %v", ErrSessionUnknownRole, repoErr)
	}

	// Generate a session ID.
	sessionsDir := filepath.Join(params.InstanceRoot, ".niwa", "sessions")
	if mkErr := os.MkdirAll(sessionsDir, 0o700); mkErr != nil {
		return "", "", "", fmt.Errorf("creating sessions dir: %w", mkErr)
	}
	sid, idErr := newSessionLifecycleID(sessionsDir)
	if idErr != nil {
		return "", "", "", fmt.Errorf("generating session ID: %w", idErr)
	}

	// Worktree under <instanceRoot>/.niwa/worktrees/<repo>-<sid>/.
	worktreesDir := filepath.Join(params.InstanceRoot, ".niwa", "worktrees")
	if mkErr := os.MkdirAll(worktreesDir, 0o700); mkErr != nil {
		return "", "", "", fmt.Errorf("creating worktrees dir: %w", mkErr)
	}
	wtPath := filepath.Join(worktreesDir, params.Repo+"-"+sid)
	prefix := params.BranchPrefix
	if prefix == "" {
		prefix = "session/"
	}
	branch := prefix + sid

	// Create the worktree on a new branch via the injected invoker.
	addCmd := params.GitInvoker.CommandContext(ctx, "-C", repoPath, "worktree", "add", wtPath, "-b", branch)
	out, addErr := addCmd.CombinedOutput()
	if addErr != nil {
		return "", "", "", fmt.Errorf("git worktree add: %w\n%s", addErr, childoutput.Scrub(ctx, string(out)))
	}

	// From here, any failure must clean up the worktree.
	cleanupWorktree := func() {
		removeCmd := params.GitInvoker.CommandContext(ctx, "-C", repoPath, "worktree", "remove", "--force", wtPath)
		_ = removeCmd.Run()
	}

	// Scaffold the .niwa layout in the worktree.
	if scaffoldErr := scaffoldWorktreeNiwa(wtPath); scaffoldErr != nil {
		cleanupWorktree()
		return "", "", branch, fmt.Errorf("scaffold: %w", scaffoldErr)
	}

	// Record niwa's ignore coverage in the repo's shared .git/info/exclude so
	// the worktree's .niwa/ scaffolding stays invisible to git status. Fail
	// closed: a worktree we cannot keep clean is removed rather than left with
	// niwa-authored files showing as untracked.
	if exErr := gitexclude.EnsureRepoExclude(context.Background(), wtPath); exErr != nil {
		cleanupWorktree()
		return "", "", branch, fmt.Errorf("recording git exclude coverage: %w", exErr)
	}

	// Write the session state file. The branch name is persisted so destroy
	// and the push-hint warning resolve to the right ref.
	state := NewSessionLifecycleState(sid, params.Repo, params.Purpose, params.ParentSessionID, wtPath, branch)
	state.CreatedBy = params.CreatedBy
	state.ClaudeTranscriptPath = params.ClaudeTranscriptPath
	state.ClaudeSessionID = params.ClaudeSessionID
	state.ClaudeJobListed = params.ClaudeJobListed
	// The base commit is best-effort: without it the session is simply never
	// a candidate for automatic teardown, which is the safe direction.
	if headOut, headErr := params.GitInvoker.CommandContext(ctx, "-C", wtPath, "rev-parse", "HEAD").Output(); headErr == nil {
		state.BaseCommit = strings.TrimSpace(string(headOut))
	}
	if writeErr := WriteSessionLifecycleState(sessionsDir, state); writeErr != nil {
		cleanupWorktree()
		return "", "", branch, fmt.Errorf("writing session state: %w", writeErr)
	}

	return sid, wtPath, branch, nil
}

// DestroySession tears down the worktree and branch for a session: it reads
// the session state, removes the worktree through remover, marks the session
// ended, and deletes the session branch.
//
// The removal goes through remover, never through a `git worktree remove` of
// DestroySession's own. remover is handed the instance root, the work tree and
// the worktree's admin directory under the repository's .git/worktrees/. When
// remover returns an error the removal stopped: DestroySession returns that
// error with the worktree path named, writes nothing to the session record (it
// stays as it was, Active included, so a later DestroySession tries again) and
// deletes no branch, forced or not. The record goes Ended only once the
// removal has succeeded.
//
// When force is false the branch is kept, with a BranchWarning naming the
// `git branch -D` that removes it: only DestroySessionProving deletes a
// branch without force, on a proof. When force is true `git branch -D`
// removes the branch regardless of merge status.
//
// DestroySession is idempotent: a session already in a terminal status is
// returned unchanged with no git operations performed.
//
// When the session's worktree is held by a live attach process and force is
// false, DestroySession performs no teardown and returns ErrSessionAttached
// so the preserved attach primitive is not clobbered. force=true bypasses
// this guard.
//
// When the worktree holds uncommitted changes, or anything in the folder of a
// submodule with no repository checked out, and force is false,
// DestroySession performs no teardown and returns ErrWorktreeDirty (the
// worktree analog of the dirty-tree part of destroy and reset's check) so unsaved
// work is not discarded. force=true bypasses this guard. The guard order for
// a live (non-terminal) session is: idempotent-terminal early-return, then the
// attach-lock guard, then the dirty guard, then teardown. Both guards refuse
// before remover is called.
func DestroySession(ctx context.Context, instanceRoot, sessionID string, force bool, gitInvoker GitInvoker, remover WorktreeRemover) (SessionLifecycleState, error) {
	return destroySession(ctx, instanceRoot, sessionID, force, gitInvoker, remover, nil)
}

// destroySession is DestroySession, with the branch deleted through
// proveAndDeleteBranch when prover is set and force isn't.
func destroySession(ctx context.Context, instanceRoot, sessionID string, force bool, gitInvoker GitInvoker, remover WorktreeRemover, prover BranchProver) (SessionLifecycleState, error) {
	if gitInvoker == nil {
		return SessionLifecycleState{}, errors.New("git invoker not configured")
	}
	if remover == nil {
		return SessionLifecycleState{}, errors.New("worktree remover not configured")
	}
	sessionsDir := filepath.Join(instanceRoot, ".niwa", "sessions")
	state, err := ReadSessionLifecycleState(sessionsDir, sessionID)
	if err != nil {
		return SessionLifecycleState{}, err
	}

	// Idempotent: already terminal.
	if state.Terminal() {
		return state, nil
	}

	worktreePath := state.WorktreePath

	// Validate the two record fields that reach git in an argv position before
	// any git invocation — including the dirty check's `git status -C <path>`.
	// The record was read from a JSON file that is not validated on write, so
	// this is the first place the fields are checked at all.
	if err := ValidateRecordFields(instanceRoot, worktreePath, state.EffectiveBranchName()); err != nil {
		return state, err
	}

	// Reject when an attach lock is held by a live process and force is not
	// set. This protects the preserved worktree-attach primitive: removing the
	// worktree out from under a live `niwa session attach` process would
	// force-delete a directory it is actively using. reapStale is false so a
	// genuinely live holder is never silently reaped. The message references
	// the recovery command and the holder PID; callers pattern-match the
	// ErrSessionAttached sentinel to surface the SESSION_ATTACHED error code.
	//
	// The session is named by the id this was called with, which reading the
	// record already checked is 8 lowercase hex, not by the record's
	// session_id field, which nothing checks.
	if attachState, attachAvail, _ := ReadAttachState(worktreePath, false); attachAvail == AttachAttached && !force {
		return state, fmt.Errorf(
			"%w: session %s is currently attached (pid=%d, started=%s); "+
				"run `niwa session detach %s --force` to release the attach lock first, "+
				"or pass force=true to destroy regardless",
			ErrSessionAttached, sessionID, attachState.OwnerPID, attachState.StartedAt, sessionID,
		)
	}

	// Reject when the worktree holds uncommitted changes and force is not set.
	// Like the check destroy and reset share, it refuses a dirty tree, though
	// it still runs bare git status (see worktreeHasUncommittedChanges): the
	// removal deletes the worktree directory, so destroying a dirty worktree
	// would discard unsaved work. The check runs BEFORE any teardown (before
	// remover is called and before the terminal-state write) so a refused
	// destroy leaves the session fully intact. force=true bypasses this guard.
	if !force {
		dirty, dirtyErr := worktreeHasUncommittedChanges(ctx, worktreePath, gitInvoker)
		if dirtyErr != nil {
			return state, dirtyErr
		}
		if dirty {
			// Files in a folder mounted there read as uncommitted ones, and
			// --force doesn't let go of a mount.
			if err := refuseMounted(worktreePath); err != nil {
				return state, err
			}
			return state, fmt.Errorf(
				"%w: worktree %s has uncommitted changes; commit or stash them, "+
					"or pass --force to destroy and discard them",
				ErrWorktreeDirty, worktreePath,
			)
		}
		unseen, unseenErr := unseenSubmoduleFiles(ctx, worktreePath, gitInvoker)
		if unseenErr != nil {
			return state, unseenErr
		}
		if unseen != "" {
			// As above: a folder mounted there can hold these files too.
			if err := refuseMounted(worktreePath); err != nil {
				return state, err
			}
			return state, fmt.Errorf(
				"%w: worktree %s has %s; move it out of the worktree, "+
					"or pass --force to destroy and discard it",
				ErrWorktreeDirty, worktreePath, unseen,
			)
		}
	}

	// Find the git repo to remove the worktree and delete the branch. Without
	// one there is nothing to remove, and the session is only marked ended.
	repoPath, repoErr := findRepoInWorkspace(instanceRoot, state.Repo)
	haveRepo := repoErr == nil && worktreePath != ""

	// Remove the worktree through remover. A removal that stops returns here,
	// before the terminal-state write and before any branch delete, so the
	// record on disk is left exactly as it was read and the next destroy (or
	// sweep, which takes only Active records) tries again.
	if haveRepo {
		adminDir := worktreeAdminDir(repoPath, worktreePath)
		if err := remover.RemoveWorktree(instanceRoot, worktreePath, adminDir); err != nil {
			return state, fmt.Errorf("removing worktree %s: %w", worktreePath, err)
		}
	}

	// Write terminal state, only now that the removal succeeded.
	state.Status = SessionStatusEnded
	if err := WriteSessionLifecycleState(sessionsDir, state); err != nil {
		return state, fmt.Errorf("writing session state: %w", err)
	}

	// A remover that judged the branch positively absent asks for no branch
	// delete: there is nothing to delete.
	if skip, ok := remover.(interface{ skipsBranchDelete() bool }); ok && skip.skipsBranchDelete() {
		haveRepo = false
	}

	// Resolve the branch name from session state so bootstrap-created
	// sessions and historic `session/<sid>` sessions both delete the correct
	// ref. EffectiveBranchName falls back to `session/<sid>` for pre-v1.1
	// state files that pre-date the BranchName field.
	branchName := state.EffectiveBranchName()

	if haveRepo && !force {
		// Without force the branch goes only on a proof that loses nothing,
		// never by `git branch -d`: that deletes a branch whose upstream
		// holds its tip, which a branch pushed and never merged has, and one
		// merged only into the clone's own HEAD. With no prover nothing is
		// proved, so the branch stays.
		if prover != nil {
			state.BranchWarning = proveAndDeleteBranch(ctx, gitInvoker, repoPath, branchName, prover)
		} else {
			state.BranchWarning = fmt.Sprintf(
				"branch %s was not deleted: nothing was asked to show its commits are merged; review it and delete it by hand",
				branchName,
			)
			state.BranchByHand = &BranchByHand{RepoPath: repoPath, Branch: branchName}
		}
		haveRepo = false
	}

	if haveRepo {
		// Forced: git branch -D removes the branch regardless of merge
		// status. The `--` terminator keeps git from reading the branch name
		// as an option even if a future change relaxes the leading-dash rule
		// in ValidateRecordFields. git's standard error is kept, when the
		// invoker left it unset, so a failing delete can be named; a failure
		// is still no error here, and only the caller decides whether to
		// report it.
		branchCmd := gitInvoker.CommandContext(ctx, "-C", repoPath, "branch", "-D", "--", branchName)
		var branchStderr bytes.Buffer
		if branchCmd.Stderr == nil {
			branchCmd.Stderr = &branchStderr
		}
		if err := branchCmd.Run(); err != nil {
			state.BranchDeleteError = gitFailure(err, childoutput.Scrub(ctx, branchStderr.String()))
		}
	}

	return state, nil
}

// BranchProver decides, for DestroySessionProving, whether a session branch
// may be deleted.
type BranchProver interface {
	// LiveDefault reads the repository's default branch, and the commit it
	// is at, from the remote the workspace configuration names, never from
	// the clone's own refs or remotes. When it can't, name or tip is "" and
	// why says what failed.
	LiveDefault(ctx context.Context, repoPath string) (name, tip, why string)
	// ProveBranch reports whether branch, at tip, in the repository at
	// repoPath may be deleted and, when it may not, the warning that says
	// why.
	ProveBranch(ctx context.Context, repoPath, branch, tip string) (ok bool, kept string)
}

// BranchProofDeadline bounds the whole proof DestroySessionProving makes
// for one branch: the live read and ProveBranch's calls together. A proof
// still running then keeps the branch, whatever it answers later. A
// variable so tests can shorten it.
var BranchProofDeadline = 30 * time.Second

// DestroySessionProving is DestroySession without force, deleting the
// session's branch only on a proof that loses nothing, never by `git branch
// -d`: that deletes a branch whose upstream holds its tip, which a branch
// pushed and never merged has. The branch is deleted, with `git update-ref
// -d` naming the proven tip, when its tip is in the default branch's live
// tip (prover's LiveDefault, which the clone must already hold: nothing is
// fetched), or when prover proves it. Otherwise, or when the proof hasn't
// finished within BranchProofDeadline, it is kept and BranchWarning says
// why. The worktree is removed either way, as DestroySession removes it.
func DestroySessionProving(ctx context.Context, instanceRoot, sessionID string, gitInvoker GitInvoker, remover WorktreeRemover, prover BranchProver) (SessionLifecycleState, error) {
	if prover == nil {
		return SessionLifecycleState{}, errors.New("branch prover not configured")
	}
	return destroySession(ctx, instanceRoot, sessionID, false, gitInvoker, remover, prover)
}

// proveAndDeleteBranch deletes branch in the repository at repoPath when
// nothing is lost by it, and returns the warning for a branch it keeps or
// fails to delete, or "".
func proveAndDeleteBranch(ctx context.Context, git GitInvoker, repoPath, branch string, prover BranchProver) string {
	tip, err := gitLine(ctx, git, repoPath, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch+"^{commit}")
	if err != nil || !fullCommitID(tip) {
		return fmt.Sprintf("branch %s was not deleted: its tip can't be read", branch)
	}
	if ok, kept := proveWithin(ctx, git, repoPath, branch, tip, prover, BranchProofDeadline); !ok {
		return kept
	}
	// update-ref skips the check git branch -d makes for a branch another
	// worktree has checked out, so it is made here: deleting such a branch
	// would leave that checkout on a branch that no longer exists.
	if where, ok := checkedOutAt(ctx, git, repoPath, branch); !ok {
		return fmt.Sprintf("branch %s was not deleted: the worktrees that may have it checked out can't be read", branch)
	} else if where != "" {
		return fmt.Sprintf("branch %s was not deleted: it is checked out in %s", branch, where)
	}
	// The delete names the proven tip as the old value, so git refuses it
	// when the branch moved after the proof, and a commit made since is kept.
	cmd := git.CommandContext(ctx, "-C", repoPath, "update-ref", "-d", "refs/heads/"+branch, tip)
	var stderr bytes.Buffer
	if cmd.Stderr == nil {
		cmd.Stderr = &stderr
	}
	if err := cmd.Run(); err != nil {
		return fmt.Sprintf("branch %s was not deleted: it moved after its commits were shown merged, or deleting it failed: %s", branch, gitFailure(err, childoutput.Scrub(ctx, stderr.String())))
	}
	return ""
}

// checkedOutAt returns the path of a worktree of repoPath, the main clone
// included, that has branch checked out, or "" when none has. It reads
// for-each-ref's worktreepath, not git worktree list: the removal sweep's
// invoker refuses every git worktree call. false means the read failed, so
// it can't be told.
func checkedOutAt(ctx context.Context, git GitInvoker, repoPath, branch string) (string, bool) {
	ref := "refs/heads/" + branch
	out, err := git.CommandContext(ctx, "-C", repoPath, "for-each-ref", "--format=%(refname)%00%(worktreepath)", ref).Output()
	if err != nil {
		return "", false
	}
	for _, line := range strings.Split(string(out), "\n") {
		if name, path, ok := strings.Cut(line, "\x00"); ok && name == ref {
			return path, true
		}
	}
	return "", true
}

// proofAnswer is one proof's result.
type proofAnswer struct {
	ok   bool
	kept string
}

// proveWithin runs proveBranch under deadline. The proof runs on its own
// goroutine with a context that ends at the deadline, and the wait for it
// ends there too, so a prover that ignores its context still can't hold the
// caller (a hook, a reap pass) past it: the branch is kept, and whatever the
// proof answers later is dropped.
func proveWithin(ctx context.Context, git GitInvoker, repoPath, branch, tip string, prover BranchProver, deadline time.Duration) (bool, string) {
	pctx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()
	done := make(chan proofAnswer, 1)
	go func() {
		ok, kept := proveBranch(pctx, git, repoPath, branch, tip, prover)
		done <- proofAnswer{ok: ok, kept: kept}
	}()
	timer := time.NewTimer(deadline)
	defer timer.Stop()
	select {
	case a := <-done:
		return a.ok, a.kept
	case <-timer.C:
		return false, fmt.Sprintf("branch %s was not deleted: the proof that its commits are merged didn't finish within %s", branch, deadline)
	}
}

// proveBranch reports whether branch, at tip, may be deleted: its tip is in
// the default branch's live tip, or prover proves it. When it may not, the
// string says why.
func proveBranch(ctx context.Context, git GitInvoker, repoPath, branch, tip string, prover BranchProver) (bool, string) {
	name, live, why := prover.LiveDefault(ctx, repoPath)
	if liveDefaultHolds(ctx, git, repoPath, branch, tip, name, live) {
		return true, ""
	}
	ok, kept := prover.ProveBranch(ctx, repoPath, branch, tip)
	if ok {
		return true, ""
	}
	if kept == "" {
		kept = fmt.Sprintf("branch %s was not deleted: nothing shows its commits are merged", branch)
		if why != "" {
			kept += "; the default branch couldn't be read: " + why
		}
	}
	return false, kept
}

// liveDefaultHolds reports whether tip is in live, the commit the default
// branch name is at on the remote. A session branch or the branch being
// deleted is never the default, nor is a name git would read as an option or
// one holding white space; live must be a full commit id, never a name the
// clone's refs could answer for. The clone must hold live already: nothing is
// fetched, and a commit it lacks shows nothing.
func liveDefaultHolds(ctx context.Context, git GitInvoker, repoPath, branch, tip, name, live string) bool {
	if name == "" || name == branch || strings.HasPrefix(name, "session/") ||
		strings.HasPrefix(name, "-") || strings.ContainsAny(name, " \t\r\n") || !fullCommitID(live) {
		return false
	}
	return git.CommandContext(ctx, "-C", repoPath, "merge-base", "--is-ancestor", tip, live).Run() == nil
}

// gitLine runs git in dir through git and returns its output's first line.
func gitLine(ctx context.Context, git GitInvoker, dir string, args ...string) (string, error) {
	cmd := git.CommandContext(ctx, append([]string{"-C", dir}, args...)...)
	var out bytes.Buffer
	if cmd.Stdout == nil {
		cmd.Stdout = &out
	}
	if err := cmd.Run(); err != nil {
		return "", err
	}
	line, _, _ := strings.Cut(strings.TrimSpace(out.String()), "\n")
	return line, nil
}

// fullCommitID reports whether s is a full SHA-1 or SHA-256 commit id.
func fullCommitID(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// StdGitInvoker is the production GitInvoker. Sibling of
// workspace.StdGitInvoker() — duplicated here so the worktree package stays a
// leaf and does not import workspace.
type StdGitInvoker struct{}

// CommandContext delegates to exec.CommandContext(ctx, "git", args...).
func (StdGitInvoker) CommandContext(ctx context.Context, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, "git", args...)
}

// worktreeAdminDir is the admin directory of the linked worktree at
// worktreePath in the repository at repoPath, always a direct child of
// repoPath's .git/worktrees/. Its name is the one the worktree's .git file
// gives when that file is a regular file (opened without following a link or
// blocking) naming a directory directly under that .git/worktrees/; otherwise
// it is the work tree's base name, the name git gives a worktree it adds.
// The .git file is read only for that name: the no-follow walk's remover
// checks the file against the result again and stops on a mismatch, and
// DiscardingGitWorktreeRemover takes only the repository from it, which is
// repoPath whatever the file says.
func worktreeAdminDir(repoPath, worktreePath string) string {
	parent := filepath.Join(repoPath, ".git", "worktrees")
	fallback := filepath.Join(parent, filepath.Base(worktreePath))
	f, err := os.OpenFile(filepath.Join(worktreePath, ".git"), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return fallback
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return fallback
	}
	buf := make([]byte, 4096)
	n, _ := io.ReadFull(f, buf)
	line, _, _ := strings.Cut(string(buf[:n]), "\n")
	gitdir, ok := strings.CutPrefix(strings.TrimSpace(line), "gitdir: ")
	if !ok || gitdir == "" {
		return fallback
	}
	if !filepath.IsAbs(gitdir) {
		gitdir = filepath.Join(worktreePath, gitdir)
	}
	gitdir = filepath.Clean(gitdir)
	if filepath.Dir(gitdir) != parent {
		return fallback
	}
	return gitdir
}

// DiscardingGitWorktreeRemover is the WorktreeRemover for the callers of
// DestroySession that keep the teardown they had before DestroySession took
// a remover: it runs `git -C <repo> worktree remove --force <workTree>`
// through Git, with Ctx, and discards the result, so a git that fails never
// stops a removal. A mount in the worktree or its admin directory does, since
// git would empty the folder mounted there. The repository is the one whose
// .git/worktrees/ holds adminDir, which is where DestroySession's admin
// directory always lies.
type DiscardingGitWorktreeRemover struct {
	Ctx context.Context
	Git GitInvoker
}

// refuseMounted is an error when something is mounted in one of dirs, or when
// that can't be told. One that is gone has nothing mounted in it.
func refuseMounted(dirs ...string) error {
	for _, dir := range dirs {
		if err := mounts.Under(dir); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// RemoveWorktree runs the discarded `git worktree remove --force`. It returns
// an error, with nothing removed, only when no git invoker is set or when
// refuseMounted does.
func (r DiscardingGitWorktreeRemover) RemoveWorktree(instance, workTree, adminDir string) error {
	if r.Git == nil {
		return errors.New("git invoker not configured")
	}
	ctx := r.Ctx
	if ctx == nil {
		ctx = context.Background()
	}
	if err := refuseMounted(workTree, adminDir); err != nil {
		return err
	}
	repoPath := filepath.Dir(filepath.Dir(filepath.Dir(adminDir)))
	_ = r.Git.CommandContext(ctx, "-C", repoPath, "worktree", "remove", "--force", workTree).Run()
	return nil
}

// GoneWorktreeRemover is the WorktreeRemover for a forced destroy of a
// session whose worktree directory is already gone, once the caller has
// judged the session branch held, or the branch or the repository
// positively absent, and has found no submodule's repository that must stay.
// It keeps git's exit code: a work tree
// that is there again stops the removal, an admin directory that is already
// gone too leaves nothing for git worktree remove to clear and is skipped,
// and otherwise `git -C <repo> worktree remove --force <workTree>` runs
// through Git, with Ctx, and a failure stops the removal with git's last
// line.
//
// BranchAbsent is set when git positively answered that the session branch
// doesn't exist: DestroySession then runs no branch delete. RepoAbsent is set
// when the session's repository was positively absent from the instance:
// DestroySession then finds none and never calls the remover, so a call
// means a repository is there now, and the removal stops before anything is
// removed or deleted.
type GoneWorktreeRemover struct {
	Ctx          context.Context
	Git          GitInvoker
	BranchAbsent bool
	RepoAbsent   bool
}

// skipsBranchDelete tells DestroySession to run no branch delete.
func (r GoneWorktreeRemover) skipsBranchDelete() bool { return r.BranchAbsent || r.RepoAbsent }

// RemoveWorktree clears the gone worktree's admin directory through git, or
// does nothing when that directory is gone too.
func (r GoneWorktreeRemover) RemoveWorktree(instance, workTree, adminDir string) error {
	if r.RepoAbsent {
		return fmt.Errorf("the session's repository was absent from %s when it was checked, and one is there now", instance)
	}
	if r.Git == nil {
		return errors.New("git invoker not configured")
	}
	ctx := r.Ctx
	if ctx == nil {
		ctx = context.Background()
	}
	if _, err := os.Lstat(workTree); err == nil {
		return fmt.Errorf("worktree %s is there again; it was gone when the branch was judged", workTree)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("worktree %s can't be read: %w", workTree, err)
	}
	if _, err := os.Lstat(adminDir); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return fmt.Errorf("admin directory %s can't be read: %w", adminDir, err)
	}
	if err := refuseMounted(adminDir); err != nil {
		return err
	}
	repoPath := filepath.Dir(filepath.Dir(filepath.Dir(adminDir)))
	cmd := r.Git.CommandContext(ctx, "-C", repoPath, "worktree", "remove", "--force", workTree)
	var stderr bytes.Buffer
	if cmd.Stderr == nil {
		cmd.Stderr = &stderr
	}
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("git worktree remove --force: %s", gitFailure(err, childoutput.Scrub(ctx, stderr.String())))
	}
	return nil
}

// gitFailure names a failed git call by git's last fatal: or error: line,
// else its last line on standard error, else the exit status. stderr has been
// through childoutput.Scrub.
func gitFailure(err error, stderr string) string {
	var last, fatal string
	for _, line := range strings.Split(stderr, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		last = line
		if strings.HasPrefix(line, "fatal:") || strings.HasPrefix(line, "error:") {
			fatal = line
		}
	}
	switch {
	case fatal != "":
		return fatal
	case last != "":
		return last
	}
	return err.Error()
}
