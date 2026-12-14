---
schema: plan/v2
status: Active
execution_mode: single-pr
split_mode_source: none
tracking_level: none
upstream: docs/designs/DESIGN-cleanup-worktree.md
milestone: "Cleanup Worktree"
step_count: 1
---

# PLAN: Cleanup Worktree

## Status

Active

## Scope Summary

`niwa cleanup` stops with nothing removed for most dispatched workers,
because `claude rm` keeps a session while the niwa linked worktree it records
still exists inside the instance. This plan lands the fix the design settles:
once every check has passed, cleanup writes a journal of original-to-aside
pairs in the instance's `.niwa` directory, renames each removable linked
worktree aside in its own directory without ever replacing an existing name,
runs `claude rm`, and puts every worktree back however `claude rm` returned.
A kept entry refuses with nothing removed and names the way out; a worktree
that can't be put back refuses naming both paths; a rerun of `niwa cleanup`
recovers a crashed run's moves before its checks.

## Decomposition Strategy

Walking skeleton, one step. Step 1 runs `niwa cleanup` end to end on a
finished worker whose clean linked worktree still exists, through the checks,
the move aside, `claude rm` (faked with Claude Code's measured rule), the
restore and the removal, and carries the restore, refusal and recovery
behaviour with it. The pieces only make sense together, so they land as one
step in one pull request.

## Steps

### Step 1: niwa cleanup removes a finished worker whose clean niwa worktree still exists

**Goal**: `niwa cleanup <worker>` on a finished worker whose clean, pushed linked worktree is at `<instance>/.niwa/worktrees/<repo>-<id>` removes the agent entry, the instance directory and the session record in one run. The run crosses the whole path: the checks, the move aside of each removable worktree, `claude rm` (faked with Claude Code's measured rule: it keeps the entry while the original worktree path exists, removes it once the path is gone, and never touches the moved-aside directory), the restore of every worktree, and the removal. Whenever a run can't finish, no worktree is left renamed without the refusal or the next run saying where it is.

**Fixes**: tsukumogami/niwa issue 689: niwa cleanup refuses cleanup-incomplete with nothing removed for a finished worker whose niwa worktree still exists

**Acceptance Criteria**:

Unless a criterion says otherwise, "the fake" is a `claude rm` stand-in that fails (keeps the entry) while the worker's original worktree path exists and succeeds once it is gone.

- [ ] With a finished worker whose clean, pushed linked worktree is at `<instance>/.niwa/worktrees/<repo>-<id>`, `niwa cleanup <worker>` exits 0 with the fake and reports the agent entry, the instance and the session record `removed`; the instance directory no longer exists.
- [ ] The test for the previous criterion is committed, and run against the code before the fix it fails with a `cleanup-incomplete` refusal at the agent entry.
- [ ] With a linked worktree holding an uncommitted change, and separately one holding an unpushed commit, cleanup refuses `unpushed-work`, the fake is never called, no journal exists in `<instance>/.niwa/`, and the worktree, the instance directory and the session record are still at their original paths.
- [ ] With a before-removal gate that refuses, cleanup refuses as it does today, the fake is never called, no worktree is moved and no journal is written.
- [ ] Inside the fake, the original worktree path doesn't exist, `<original>.cleanup-aside` exists in the same parent directory, and a journal in `<instance>/.niwa/` lists both paths. The journal is already on disk before the first rename.
- [ ] With two linked worktrees, inside the fake both original paths are gone and the journal lists both pairs; after a successful run both are removed with the instance.
- [ ] A worktree cleanup leaves to go with the instance directory is still at its original path inside the fake. When the agent entry is already gone or not applicable, or the instance directory doesn't exist, no worktree is moved and no journal is written.
- [ ] With a fake that always fails, cleanup refuses `cleanup-incomplete` with the agent entry `failed` and the instance and session record `not-attempted`; the worktree is back at its original path with its files unchanged; no journal remains; the detail text contains "back in place", `claude rm <short id>` and `niwa cleanup`.
- [ ] With a fake that returns a time-limit error after cancelling the run context, the outcome is the same as for the always-failing fake: every worktree is put back, no journal remains, and the same refusal is shown.
- [ ] With a fake that removes the entry and then creates a file at the original worktree path, cleanup refuses `cleanup-incomplete` with the agent entry `removed`, the instance `failed` and the session record `not-attempted`; the instance directory, the moved-aside directory and the journal still exist; the detail text names the moved-aside path and the original path, so the worktree is never left renamed without saying so.
- [ ] With two worktrees and a fake that blocks only the first one's original path, the second worktree is back at its original path, the journal lists only the first pair, and the detail text names the first pair's two paths. The same holds when the fake fails instead of succeeding: the agent entry is `failed` and the instance `not-attempted`.
- [ ] When the instance's `.niwa` directory can't be written, cleanup refuses `cleanup-incomplete` with nothing removed, the fake is never called, and every worktree is at its original path. When a move aside fails part way, the worktrees already moved are put back, the fake is never called, and the refusal says nothing was removed.
- [ ] When a regular file already exists at `<original>.cleanup-aside`, and in a separate case a symlink, the worktree is moved to `<original>.cleanup-aside-2` and the existing file or symlink is unchanged after the run.
- [ ] With an instance seeded with a journal and a moved-aside worktree whose original path is free, `niwa cleanup` moves it back before any check runs, removes the journal and succeeds with the fake. A crash between the move aside and the restore therefore leaves something a rerun recovers.
- [ ] With a seeded journal and a before-removal gate that refuses, the worktree is back at its original path and the refusal is the gate's.
- [ ] With a seeded journal whose pair is already back (the original path exists and the moved-aside path is absent), cleanup removes the journal and succeeds.
- [ ] With a seeded journal whose original path is taken, and separately one whose two paths are both absent, cleanup refuses `cleanup-incomplete`, the fake is never called, nothing is removed, the journal still exists listing only the pairs not back, and the detail text names both paths of each such pair. When the journal also holds a pair that can be put back, that pair is put back.
- [ ] With a seeded journal that can't be parsed, one with a path outside the instance, one with a path containing `..`, and one whose path goes through a symlink, cleanup refuses `cleanup-incomplete`, moves nothing, removes nothing, and the detail text names only the journal's path.
- [ ] With a `*.cleanup-aside` or `*.cleanup-aside-<n>` entry under `<instance>/.niwa/worktrees` that no journal pair lists (including when no journal exists), cleanup refuses `cleanup-incomplete` naming that entry, moves nothing and removes nothing.
- [ ] In every refusal above, the `--json` refusal document carries only the members it carries today, and the success output (human lines and the `--json` document) is unchanged from before the fix.
- [ ] The existing cleanup tests for successful removals pass with their assertions on output unchanged; the only existing tests whose assertions change are those on the agent-entry refusal's detail text.
- [ ] `niwa cleanup --help` and the program-results guide each describe moving worktrees aside for `claude rm`, putting them back, and that a rerun puts back worktrees a previous run left moved aside.

**Check**: Run `go test ./internal/cli/ -run 'Cleanup' -v` and see every cleanup test pass, including the new ones for the main success case, the always-failing fake, the time-limit fake, the fake that blocks the original path, the name collisions with a file and a symlink, each recovery case, each unsafe-journal case and the unlisted moved-aside sweep, with no existing cleanup test failing. Run `go test ./internal/workspace/...` and `go vet ./...` and see both pass. Then check the fail-on-base criterion: create a scratch worktree of the base commit the branch started from with `git worktree add <scratch> $(git merge-base HEAD origin/main)`, copy the new main-success test (and the fake it uses) from `internal/cli/cleanup_test.go` into it, run `go test ./internal/cli/ -run 'Cleanup'` there, and see that test fail with a `cleanup-incomplete` refusal at the agent entry; remove the scratch worktree afterwards. Finally run `go run ./cmd/niwa cleanup --help` and `grep -n 'cleanup-aside' docs/guides/program-results.md` and see both describe the move aside, the restore and the rerun recovery.

**Dependencies**: None

**Files**: `internal/cli/cleanup_aside.go`, `internal/cli/cleanup_aside_test.go`, `internal/cli/cleanup.go`, `internal/cli/cleanup_test.go`, `internal/workspace/...` (the rename), `internal/cli/reasons.go`, `docs/guides/program-results.md`

## Implementation Sequence

Step 1 is the whole plan and lands in one pull request.
