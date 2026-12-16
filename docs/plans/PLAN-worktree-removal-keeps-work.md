---
schema: plan/v2
status: Active
execution_mode: single-pr
split_mode_source: none
tracking_level: none
upstream: docs/designs/DESIGN-worktree-removal-keeps-work.md
milestone: "worktree removal keeps work"
step_count: 4
---

# PLAN: worktree removal keeps work

## Status

Active

## Scope Summary

Removing a niwa worktree, by `niwa worktree destroy` or `niwa session destroy`,
by the `WorktreeRemove` and `SubagentStop` hooks, or as the rollback of a failed
setup, asks the removal rule about that one worktree first. A worktree holding
an ignored file the workspace marks unique, or a commit on a detached HEAD that
no ref reaches, is kept and the reason is printed. A failed setup keeps any file
a hook script wrote, and a worktree holding nothing is still removed.

## Decomposition Strategy

Walking skeleton. Step 1 runs `niwa worktree destroy` on a scratch worktree
holding a unique ignored file and on one holding nothing. That crosses the whole
new path: the destroy command, the cli verdict helper, the removal package's
single-worktree evaluation, and `DestroySession` with the swept remover. Every
later step reuses that path. Step 2 adds the detached-commit judgment and wires
the session-end hooks. Step 3 adds the failed-setup boundary and rollback. Step 4
covers the cases where the verdict must fail toward keeping, and updates the
guide.

## Steps

### Step 1: niwa worktree destroy keeps a worktree holding a unique ignored file

**Goal**: `niwa worktree destroy` without `--force` asks the removal rule about the one worktree it's removing before deleting it, crossing the destroy command, the new cli verdict helper, the removal package's single-worktree evaluation (walk, configuration check, the repository check's read of the worktree, with niwa's recorded ignored-file fingerprints counting as generated) and `DestroySession` with the swept remover. It runs on a scratch workspace with `ignored_files = "unique"` holding one session worktree with an ignored file niwa didn't install, and one holding only niwa's installed files.

**Acceptance Criteria**:

- [ ] With `ignored_files = "unique"`, `niwa worktree destroy <session>` without `--force` on a worktree holding an ignored file niwa didn't install exits non-zero, leaves the worktree and the file on disk, leaves the session record active, and prints one stderr line `niwa: kept <worktree>: repository check: <evidence>` whose evidence names the file.
- [ ] The same keep, exit code, active record and kept line result when the target is the worktree id, the worktree path, and when the command is run as `niwa session destroy`.
- [ ] Under the same setting, destroying a worktree that holds only niwa's installed files, unchanged since setup, removes the worktree and its session branch, marks its record ended, prints no kept line and exits 0.
- [ ] Destroying a session with two worktrees, one holding the unique ignored file and one holding only niwa's files, removes the second, leaves the first on disk with its record active, prints exactly one kept line and exits non-zero.
- [ ] Under the default `ignored_files`, the same ignored file doesn't keep: destroy removes the worktree with no kept line.
- [ ] `niwa worktree destroy --force` on the worktree holding the unique ignored file removes it and marks its record ended, with no kept line.

**Check**: Run `go test ./internal/cli/ -run TestWorktreeDestroyVerdict -v`. The test builds its repository, instance, session records and worktrees under `t.TempDir()` and points `HOME`, the XDG directories and niwa's state and jobs roots there; it never runs destroy against a real path. Look for: the unique-file worktree still on disk after a non-forced destroy, stderr holding `niwa: kept <worktree>: repository check:` followed by the file's name, a non-zero exit, and its session record still `active`; the worktree holding only niwa's files gone with its record `ended`; and each target form (session, worktree id, path, `niwa session destroy`) plus the `--force` case passing as subtests.

**Dependencies**: None

**Files**: `internal/removal/worktree_verdict.go`, `internal/removal/worktree_verdict_test.go`, `internal/removal/repo.go`, `internal/cli/worktree_verdict.go`, `internal/cli/worktree_verdict_test.go`, `internal/cli/worktree_destroy_resolve.go`

### Step 2: the session-end hooks keep a worktree holding a detached commit no ref reaches

**Goal**: When an agent's session leaves its worktree, the `WorktreeRemove` and `SubagentStop` teardowns ask the removal rule about that one worktree before deleting it, so a commit made on a detached HEAD that no local branch, tag or remote-tracking ref reaches survives with a kept line, while niwa's own recorded files read as niwa's and an empty worktree still goes away.

**Acceptance Criteria**:

- [ ] With a session worktree's HEAD detached at a new commit that no local branch, tag or remote-tracking ref reaches, `WorktreeRemove` exits 0, the worktree and the commit are still on disk, the session record is still active, and stderr carries one line `niwa: kept <worktree>: repository check: <evidence>` whose evidence names the detached ref and commit; `SubagentStop` on the same state also keeps the worktree, leaves the record active and exits 0.
- [ ] With HEAD detached at a commit a local branch already reaches and nothing else in the worktree, `WorktreeRemove` removes the worktree and prints no kept line.
- [ ] A session worktree holding only niwa's installed files, unchanged since the record's ignored-file fingerprints were taken, is removed with its session branch by `WorktreeRemove` under `ignored_files = "unique"` and under the default, and by `SubagentStop`, with no kept line.
- [ ] Under `ignored_files = "unique"`, a worktree whose only change is an edit to a niwa-installed ignored file is kept by `WorktreeRemove` with a `niwa: kept <worktree>: repository check: ...` line naming that file, and the hook exits 0.
- [ ] In an instance with two session worktrees, where the first holds a unique ignored file and a detached commit no ref reaches and the second is empty, `WorktreeRemove` on the second removes it with no kept line and leaves the first, its file and its commit untouched.
- [ ] A worktree with commits on its session branch and nothing else is removed by `WorktreeRemove`; the session branch and its commit remain and the existing branch warning is printed.
- [ ] The existing `internal/removal` tests for `Evaluate` pass unchanged, so instance verdicts for reap, retire and destroy don't move.

**Check**: Run `go test ./internal/removal/ -run TestEvaluateWorktree -v` and `go test ./internal/cli/ -run TestHookTeardownVerdict -v`, both building their repositories, worktrees and workspaces under `t.TempDir()` with `HOME`, the XDG directories and niwa's state and jobs roots pointed there. Look for passing cases showing: the unreached detached commit keeps with a `repository check` kept line naming the ref and commit and exit 0; the branch-reached detached commit is removed; a baseline-matching niwa file doesn't keep while an edited one does under `unique`; the sibling's unique file and detached commit don't keep the empty worktree; the empty worktree is removed at session end with no kept line. Then run `go test ./internal/removal/` and see the existing `Evaluate` tests pass with no edits.

**Dependencies**: Step 1

**Files**: `internal/removal/worktree_verdict.go`, `internal/removal/worktree_verdict_test.go`, `internal/removal/repo.go`, `internal/cli/worktree_verdict.go`, `internal/cli/worktree_verdict_test.go`, `internal/cli/session_from_hook_cmd.go`

### Step 3: a failed worktree setup keeps what a hook script wrote and removes an untouched worktree

A fingerprint taken before the first worktree hook script runs is diffed by the rollback, which keeps any change with the setup-output line and otherwise runs the verdict and removes a worktree holding nothing.

### Step 4: the verdict fails toward keeping under a timeout, an edited remote and a hostile file name, and the worktree guide says what keeps a worktree

A verdict past its deadline keeps, an edited remote URL makes no network call and keeps, kept lines scrub control characters, and docs/guides/worktree.md describes the kept line.

## Implementation Sequence

The steps run in order, each on top of the one before, and all land in one
pull request.
