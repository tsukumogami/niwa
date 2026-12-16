---
schema: design/v1
status: Draft
problem: |
  Four removals of one session worktree (destroy, the WorktreeRemove and
  SubagentStop teardowns, and the failed-WorktreeCreate rollback) guard the
  delete with worktree.DestroySession's bare git status and git branch -d.
  Neither sees ignored files or a commit on a detached HEAD. The removal rule
  that sees both, removal.Evaluate, judges whole instances and can't be
  pointed at one linked worktree as it stands.
upstream: docs/prds/PRD-worktree-removal-keeps-work.md
---

# DESIGN: worktree removal keeps work

## Status

Draft

## Context and Problem Statement

Every removal of a niwa session worktree ends in `worktree.DestroySession`
(`internal/worktree/worktree.go`). Without force it takes the attach lock,
asks `worktreeHasUncommittedChanges` (a `git status --porcelain` with no
`--ignored`), removes the worktree through the remover its caller passes, and
then tries `git branch -d` on the session branch, leaving the branch with a
warning when it holds unmerged commits. Four callers reach it without force:

- `destroySessionWorktrees` and `destroyOneWorktree` in
  `internal/cli/worktree_destroy_resolve.go`, behind `niwa worktree destroy`
  and its alias `niwa session destroy`, for a session, a worktree id or a
  path;
- `teardownHookSession` in `internal/cli/session_from_hook_cmd.go`, behind the
  `WorktreeRemove` hook and, after its own unchanged check, `SubagentStop`;
- `reconcileFailedHookCreate` in the same file, the rollback when
  `WorktreeCreate`'s content install fails after the worktree exists.

Two kinds of work slip past that guard. Git-ignored files don't show in the
status, and `workspace.ApplyToWorktree` runs `EnsureRepoExclude` (step 4)
before `runWorktreeHooks` (step 5), so everything niwa installs is excluded
before any workspace hook script can fail. A script that writes into an
ignored path and then fails leaves a tree that reads clean, and the rollback
deletes it; that's niwa#285. A commit on a detached HEAD doesn't show either,
and `git branch -d` only protects the session branch.

niwa's removal rule, `removal.Evaluate` (`internal/removal/rule.go`), sees
both. Its repository check counts every worktree's HEAD as a ref
(`internal/removal/repo.go`), so a detached commit no live remote holds keeps
the unit, and its outside check classifies ignored files under the
workspace's `[session.removal] ignored_files` setting, keeping them when it
reads `unique`. But it judges an instance. Asked about the instance root, it
judges every sibling worktree, the shared clone's own branches (a session
branch with unpushed commits keeps everything), the instance's `.niwa/` files
and any process in the instance, so one worktree's verdict would be every
worktree's. Asked about the worktree directory as its own unit, its walk keeps
at once on an "external git directory", because a linked worktree's admin
directory sits in the clone's `.git/worktrees/`. And under `unique` the
files niwa's hook installs into a worktree (`.local.env`, `CLAUDE.local.md`,
`.claude/settings.local.json`, hook scripts, `.niwa/sessions/`) read as unique,
because nothing records them as niwa's in the instance's `managed_files`.

One piece of the instance machinery already judges a single worktree.
`(*removal.Env).EvaluateSweptWorktree` (`internal/removal/sweep.go`), used by
the reap sweep of hook worktrees, walks the instance, keeps on any walk rule
or configuration-check keep under the worktree, records its HEAD and
per-worktree refs, and returns a `SweptWorktree` that is both the git invoker
and the remover `DestroySession` takes; the remover re-reads those refs right
before removing and keeps on any change. What it doesn't do is the rule's
repository and outside checks for the worktree's own content.

So the technical problem has three parts. The rule's repository and outside
checks have to run on one worktree's HEAD, refs and files, without a sibling,
the shared clone's branches or the instance's own files deciding the
verdict. niwa's own installed files have to read as niwa's. And the
failed-setup rollback needs a record of what the worktree held before the
first workspace hook script ran, since the rule under the default setting
lets ignored output go and niwa#285's output is exactly that.

The requirements this design answers, stated in full so it stands without
the PRD:

- Every worktree removal (destroy in every target form, `WorktreeRemove`,
  `SubagentStop`, the failed-create rollback) asks the rule before removing,
  removes nothing when it keeps, and judges only the worktree being removed:
  a sibling's files or commits and the instance's own files never keep it.
  `SubagentStop` keeps its unchanged check as well (R1).
- The keep comes from the rule's own checks and evidence. The rule's inputs,
  in particular how it learns a unit's sessions have ended, don't change; a
  needed change to the function holding that input is named as an open risk
  (R2).
- Under `ignored_files = "unique"` an ignored file niwa didn't install keeps;
  under the default the destroy command and `WorktreeRemove` let it go (R3).
  What git status keeps today stays kept (R3a).
- A detached HEAD at a commit no local branch, tag or remote-tracking ref
  reaches keeps; one some such ref reaches doesn't (R4). Commits on the
  session branch don't keep, since removal leaves the branch (R5).
- niwa's installed files, unchanged, read as nothing; one whose contents
  changed is governed by the `ignored_files` setting (R6).
- A keep prints `niwa: kept <worktree>: <check> check: <evidence>`, or
  `niwa: kept <worktree>: <reason>` when no verdict was reached, scrubbed
  with niwa's evidence scrub (R7).
- Destroy without `--force` exits non-zero on any keep, leaves the kept
  record active, still removes the targets it may, and `--force` still
  removes (R8). The hook teardowns keep, print and exit 0 (R9).
- A failed setup keeps the worktree when any file appeared, disappeared or
  changed since niwa finished installing and before the first workspace setup
  step ran, whatever `ignored_files` says, and names the first changed path
  (R10). With nothing to keep, the rollback removes the worktree and branch
  and marks the record ended (R11). An empty worktree is removed at session
  end (R12).
- Anything undecidable keeps with a reason (R13); in a hook the verdict runs
  under at most the 30-second budget the removal gate uses, and a timeout
  keeps (R14). Release-by-proof, the filtered removal `PATH`, the idle-grace
  floor and the attach lock released after the path check don't change
  (R15). Tests use scratch directories only (R16).

## Decision Drivers

- **No second idea of "work".** The keep must come from the rule's own check
  code and evidence words, so a worktree a reap would keep is one a
  session's end keeps, and a later change to the rule reaches both.
- **Leave the sessions-ended input alone.** Another change is moving how the
  rule's callers learn a unit's sessions have ended (the removal gate's
  environment and a new helper in `pass_act.go`, plus
  `internal/config/session.go`). This design must not edit that code; it
  should not need the removal gate at all.
- **One worktree, not its instance.** The verdict must ignore siblings, the
  shared clone's branches other than this worktree's HEAD, and the
  instance's `.niwa/` files.
- **Close the check-then-remove race.** Whatever the verdict reads must still
  hold when the delete runs, as the sweep's remover already guarantees.
- **Hook budgets.** `WorktreeRemove` and `SubagentStop` must finish inside
  Claude Code's hook timeout; the rule's held-ref check can reach a remote.
- **Fail toward keeping.** Every error path keeps, with a reason.
- **Small surface.** Prefer reusing `EvaluateSweptWorktree`, the outside
  check's managed-file predicate and the recorded ignored-file fingerprints
  over new walkers or new record formats.
- **Testable in scratch.** Every path must run under `t.TempDir()` fixtures
  with `HOME`, XDG directories and niwa's roots pointed there; the
  `internal/removal/removaltest` helpers and the existing
  `destroy_session_callers_test.go` and `removal_callers_test.go` set the
  pattern.

## Considered Options

Not written yet: a later /design phase replaces this line.

## Decision Outcome

Not written yet: a later /design phase replaces this line.

## Solution Architecture

Not written yet: a later /design phase replaces this line.

## Implementation Approach

Not written yet: a later /design phase replaces this line.

## Security Considerations

Not written yet: a later /design phase replaces this line.

## Consequences

Not written yet: a later /design phase replaces this line.
