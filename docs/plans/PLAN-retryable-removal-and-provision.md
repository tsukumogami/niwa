---
schema: plan/v2
status: Active
execution_mode: multi-pr
split_mode_source: flag
split_rationale: |
  Hard Constraint. Steps 1 and 2 (the marker lifecycle with list labels, and
  the instance lock in apply, create and workspace retry) touch none of the
  code the parallel refusal-kinds change edits, so they land now as one pull
  request. Steps 3 to 5 change that code (`actReap`, the incomplete-cleanup
  report, the removal sequence and `RemovalStartedError` in `destroy.go`),
  and building them before that change merges would conflict with it and
  rebuild on wording that is still moving, so they land as a second pull
  request after it merges.
tracking_level: none
upstream: docs/designs/DESIGN-retryable-removal-and-provision.md
milestone: "Retryable removal and provision"
step_count: 5
---

# PLAN: retryable-removal-and-provision

## Status

Active

## Scope Summary

This plan builds what the design describes: a `lifecycle` field in the
instance marker, a flip to `removing` before the first destructive act,
an ordered removal that deletes the marker last, the instance lock at the
apply, create and workspace retry entry points, and the on-reap command and
session mapping run after the directory is gone. A stopped removal then shows
in `niwa list` as half-removed, a killed provision shows as half-made, and
running removal again finishes either under the same keep rules.

The plan stays out of the three removal answer kinds, their wording and
their JSON. The parallel work that defines them edits the reap pass's
tombstone keeps, the incomplete-cleanup report, the removal sequence in
`destroy.go` and the mark-disagreement text. Steps 1 and 2 touch none of
those places and can start now. Steps 3 to 5 change those places, so they
start after that work has merged.

Every test in the plan runs against a scratch workspace root with `HOME` (or
the lock-directory seam) set to a temp directory and the on-reap command and
`claude rm` seams stubbed, so nothing touches real sessions or `~/.niwa`.

## Decomposition Strategy

Walking skeleton. Step 1 crosses the whole path the design opens, from a
marker written early by `niwa create`, through a killed provision, to a
`half-made` row in `niwa list` and a removal that keeps it when a clone holds
an unpushed commit. Later steps thicken one layer each: the lock, the
ordered removal on the hand routes, the reap pass, and the session
settlement with its guide. Each step carries its own scenario tests, so no
step is a test-only step.

The work lands in two pull requests, for the reason the split rationale
gives. Pull request A is steps 1 and 2. Pull request B is steps 3 to 5 and
opens once the refusal-kinds pull request has merged, so those steps build
on its final wording.

## Steps

### Step 1: a killed provision lists as half-made and keeps its unpushed work

**Goal**: `niwa create` takes the instance lock for the new name and holds it
until done, writes the instance marker (atomically; `SaveState` itself becomes
write-then-rename) with `lifecycle: provisioning` after it makes the directory
and before it writes `.gitignore`, drops the claim file after that, and writes
`ready` last. `niwa list` labels a `provisioning` directory whose lock is free
as half-made and one whose lock is held as being made. Removal keeps a
half-made directory when a clone holds a commit nothing else holds, and names
the commit.

**Acceptance Criteria**:

- [ ] A create killed after the marker write and before the first clone
  leaves a directory that `niwa list` shows as half-made, in text and in
  JSON; so does one killed after the first clone, and one killed after the
  `.gitignore` write and before the claim file goes.
- [ ] A create killed after `os.Mkdir` and before the marker leaves only the
  claim file, which `reclaimDeadClaims` removes; a directory with clones and
  no marker is not listed and is left as it is. A test fails if the marker is
  written after the claim file is dropped, because that order leaves a
  `.gitignore`-only directory nothing reclaims.
- [ ] A create still running (its instance lock held) is shown as being made,
  not half-made.
- [ ] A create that completes lists with no label, and its text and JSON
  output match the output of an existing instance; a create that fails
  without being killed still removes its directory.
- [ ] A marker with no `lifecycle` field reads as `ready`. A marker written
  by this build with `provisioning` loads in the previous loader (the test
  reads it with the field unknown) and is treated as a normal instance, which
  is the documented limitation; `schema_version` is unchanged.
- [ ] `SaveState` writes a temp file and renames it: a test that fails the
  rename leaves the previous `instance.json` intact.
- [ ] Each `EnumerateInstances` caller (picker, resolve-by-name,
  `IsSingleInstanceLayout`, sessions, list, apply, the pass) has a test or a
  recorded decision for how it treats a `provisioning` marker with empty
  `Repos` and `InstanceName`.
- [ ] With a commit added to a clone of the half-made directory, `niwa
  destroy` on it keeps the directory and names the commit and a way out, and
  the output adds no force suggestion beyond the existing waiver line; with
  nothing held, one `niwa destroy` removes it. A directory with an unreadable
  marker, and one whose clone can't be read, is kept and reported as kept
  because a check couldn't run. The existing hand-removal, worktree and
  release-by-proof tests pass with no edits to those test files.
- [ ] The tests set `HOME` (or the lock-directory seam) to a temp directory
  and stub the on-reap command and `claude rm`; a test run leaves `~/.niwa`
  untouched.

**Check**: In a scratch root, run the create with a failure injected at a
named step, then `niwa list` and see the `half-made` row; add a commit in a
clone, run `niwa destroy <name>` and see it kept with the commit named; push
to the scratch remote, run it again and see the directory gone. All names and
paths are inside the scratch root, and `HOME` points at a temp directory.

**Dependencies**: None

**Files**: `internal/workspace/state.go`, `internal/workspace/apply.go`, `internal/cli/create.go`, `internal/cli/instance_from_hook.go`, `internal/cli/create_claim.go`, `internal/cli/list.go`

### Step 2: apply, create and retry wait for a removal, then refuse

**Goal**: `niwa apply`, `niwa create`, `niwa workspace retry`, and the other
callers of `CreateWith` take the instance lock at the command, with a short
bounded wait (new code: a `takeInstanceLockWait` helper that retries today's
single try, with the header comment in `instance_lock.go` updated). `Applier`
takes no lock. After the lock, apply and retry read the marker; a lock that
doesn't free in time, a marker that isn't `ready`, or a missing directory
each refuse with a message that says why, and no file is written.

**Acceptance Criteria**:

- [ ] With the instance lock held by a test helper, an apply, a create into
  the directory and a workspace retry each wait, then refuse with a message
  that the instance is busy (removal or apply in progress) after the wait
  elapses, and the directory has no new file afterwards. When the marker says
  `removing`, the message names the removal.
- [ ] If the helper releases the lock during the wait, the apply goes ahead
  and succeeds.
- [ ] An apply and a workspace retry on a `provisioning` or `removing` marker
  refuse, name `niwa destroy` as the way to finish, and offer no force flag.
  In the cascade apply loop the instance is skipped with a warning and the
  other instances still apply.
- [ ] An apply that waited and then finds the directory gone fails without
  recreating it. A reset, an init and a `workspace make` that create a
  directory take the lock for their path and still succeed with no marker to
  find.
- [ ] `workspace retry` takes the instance lock once: a test that holds no
  other lock shows it doesn't deadlock on its own hold.
- [ ] A root apply takes the workspace apply lock before the instance lock,
  and the pass's trim, holding the instance lock, still only tries the apply
  lock without waiting; a comment names both so neither becomes blocking.
- [ ] Tests set `HOME` to a temp directory, so no lock file lands in the
  real `~/.niwa/locks`.

**Check**: In a scratch root, hold the lock from a test helper, run `niwa
apply` on the instance and see the refusal and an unchanged directory
listing; run it again with the helper releasing mid-wait and see it succeed.

**Dependencies**: Step 1

**Files**: `internal/cli/apply.go`, `internal/cli/create.go`, `internal/cli/instance_from_hook.go`, `internal/cli/reset.go`, `internal/cli/init.go`, `internal/cli/workspace_make.go`, `internal/cli/instance_lock.go`, `internal/cli/workspace_retry.go`

### Step 3: destroy and cleanup flip to removing, delete in order, and finish on retry

**Goal**: `niwa destroy` and `niwa cleanup` call a shared `beginRemoval`
helper in `internal/cli`, after the keep judgment and the hooks that can
refuse and before the linked-worktree walk and `claude rm`. The helper writes
`lifecycle: removing`, re-judges, and returns a `restore`. `DestroyPlan.Remove`
then deletes in the fixed order with `instance.json` last, carries the failed
step in `RemovalStartedError`, and `niwa list` shows a half-removed leftover,
including a directory holding nothing but an empty `.niwa/` with its lock
free. Running the command again finishes it under the same keep rules.

**Acceptance Criteria**:

- [ ] With a failure injected at each step from the flip on (agent entry,
  worktrees, clones and files, `.niwa/` contents, `instance.json`, the
  directory), on `niwa destroy` and on `niwa cleanup`, `niwa list` shows the
  leftover as half-removed, with the marker kept in one run and removed in the
  other; cleanup exits non-zero, says it is incomplete, and names the failed
  step and what remains.
- [ ] A hook refusal, a keep, and a failed flip each delete nothing and leave
  the marker `ready`; a test fails if the flip comes after the worktree walk
  or after `claude rm` on either route.
- [ ] A re-read after the flip that finds new work restores the marker to
  `ready` and keeps the instance; after the first deletion nothing restores.
- [ ] A second run of removal after a stopped run ends with the directory
  gone; run twice, the end state equals one run. With an unpushed commit in a
  clone left in the leftover, both runs keep it, name the commit and a way out,
  and add no force suggestion beyond the existing waiver line.
- [ ] A directory holding only an empty `.niwa/`, with its instance lock free,
  is listed as half-removed and one removal finishes it with `rmdir`; a fully
  empty directory is neither listed nor removed; a directory holding only an
  empty `.niwa/` whose lock is held is not touched.
- [ ] `DestroyInstance` called by a caller that doesn't use the helper (a
  workspace destroy, reset) still flips to `removing` before its first
  deletion.
- [ ] A symlink at `.niwa/` or `instance.json` keeps the directory as kept
  because a check couldn't run, and a symlink elsewhere in the instance is
  removed as a link and never followed. An unreadable marker is kept with a
  message that names what is unreadable and the copy-out way out.
- [ ] The removal record is taken back whenever nothing was removed and stays
  once the worktree walk has begun, as today; the existing keep-rule tests
  pass with no edits to those test files, and a diff shows the answer-kind
  types and their JSON golden files unchanged.
- [ ] Tests set `HOME` to a temp directory and stub the on-reap command and
  `claude rm`.

**Check**: In a scratch root, inject a failure at the worktree step of `niwa
cleanup` on an instance, run `niwa list` and see the `half-removed` row, run
`niwa cleanup` again and see the directory gone; repeat with `niwa destroy`.
Names and paths are inside the scratch root.

**Dependencies**: Step 2

**Blocked by**: the removal-answer (refusal-kinds) work in niwa, scoped in #1159; this step starts once that work's code is on main.

**Files**: `internal/cli/removal_begin.go`, `internal/cli/destroy.go`, `internal/cli/cleanup.go`, `internal/cli/cleanup_aside.go`, `internal/cli/list.go`, `internal/workspace/destroy.go`, `internal/workspace/state.go`

### Step 4: the reap pass uses the same order and stops renaming aside

**Goal**: `actReap` calls `beginRemoval` in place of the rename. The re-read's
snapshot is taken before the flip, and the check that replaced
`tombstoneCheck` runs after it with the `lifecycle` field normalised out of
`instance.json`; `RecheckConfig` and the last session check run in the same
place. The worktree walk and `removeMarkedSessions` follow the flip. The pass
finishes the empty-`.niwa/` leftover. The rename, `renameBack` and the
tombstone lock go; `recoverTombstones` stays.

**Acceptance Criteria**:

- [ ] A reap with nothing changed since the re-read removes the instance: the
  flip alone raises no diff. A change under `.niwa/` between the re-read and
  the flip (a helper pid record, say) keeps the unit with the same reason text
  as before, restores the marker, writes no removal record and leaves the
  directory at its own name.
- [ ] A failure injected at the same step on the reap pass and on `niwa
  cleanup` leaves a leftover `niwa list` shows identically, and either route
  finishes it, for each step from the flip on.
- [ ] A `removeMarkedSessions` refusal after the worktrees are gone leaves the
  unit listed as half-removed, records the disagreement as before, and a
  retry judges it under the keep rules; the removal record stays when a
  released detached HEAD may be gone and is taken back otherwise.
- [ ] The pass never renames an instance: after a reap no `.niwa-tombstone-*`
  name appears at any point, and the existing `recoverTombstones` tests pass
  unchanged.
- [ ] A directory holding only an empty `.niwa/`, with its lock free, is
  finished by the pass; a fully empty one is left alone.
- [ ] The existing reap-pass keep-rule tests pass with no edits to those test
  files, and the answer-kind types and JSON golden files are unchanged.
- [ ] Tests set `HOME` to a temp directory and stub the on-reap command,
  `claude rm` and the tombstone seams.

**Check**: In a scratch root, run the reap pass with a failure injected at the
clone-removal step, run `niwa list` and see the `half-removed` row, run the
pass again and see the directory gone and no tombstone name in the root.

**Dependencies**: Step 3

**Files**: `internal/cli/pass_act.go`, `internal/cli/pass_marked.go`, `internal/cli/pass_unit.go`, `internal/workspace/destroy.go`, `internal/removal/reread.go`

### Step 5: the on-reap command and the session record run after the directory, on every route

**Goal**: Destroy's `settle` unit in `destroy_session.go` is split into a step
that runs the on-reap command and a step that deletes the mapping.
`removeOwningSessionsListed` keeps `claude rm` and the running-session keep
and returns the mappings; destroy runs the command and then the deletion after
`DestroyInstance` returns, as cleanup and reap already do. A failed command
keeps the mapping. A guide entry describes half-made and half-removed
directories.

**Acceptance Criteria**:

- [ ] On destroy, cleanup and the reap pass, a test that records call order
  sees the directory gone first, the on-reap command next, and the mapping
  deletion last; the command receives the instance's original path.
- [ ] A stop injected after the directory is gone and before the command
  leaves the mapping and lists the session in `niwa sessions`; the retry runs
  the command and the mapping is gone. A stop before the directory is gone
  leaves the mapping too, and a mapping whose directory still holds a kept
  item is never deleted.
- [ ] A failing on-reap command keeps the mapping and the removal reports it,
  as today; a running session keeps its mapping.
- [ ] After a finished removal `niwa sessions` no longer lists the session,
  unless it is running or its command failed.
- [ ] A mapping whose directory is already gone is settled by the pass's
  existing settlement and by `niwa cleanup` of the session; no ledger or
  releases sweep is added.
- [ ] `docs/guides/` gains an entry on half-made and half-removed directories
  that says what each means, how to finish it, that a hand-removal of an
  unreadable marker is the way out for that case, and the older-niwa
  limitation.
- [ ] Tests set `HOME` to a temp directory and stub the on-reap command and
  `claude rm`.

**Check**: In a scratch root, destroy an instance that has a mapped session
with the on-reap command stubbed to record its call, and see the log show the
directory removed, then the command, then the mapping file gone; fail the
command and see the mapping remain.

**Dependencies**: Step 3, Step 4

**Files**: `internal/cli/destroy_session.go`, `internal/cli/destroy.go`, `internal/cli/cleanup.go`, `internal/cli/pass_act.go`, `internal/cli/pass.go`, `docs/guides/`

## Implementation Sequence

Pull request A is steps 1 and 2, in order, and starts now. Pull request B is
steps 3 to 5, in order, and starts after the removal-answer (refusal-kinds)
pull request in niwa has merged. Step 5 needs step 4 only for the reap route's
call order; the other routes could go first, but one pull request carries all
three.
