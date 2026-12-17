---
schema: plan/v2
status: Active
execution_mode: single-pr
split_mode_source: none
tracking_level: none
upstream: docs/designs/DESIGN-retryable-removal-and-provision.md
milestone: "Retryable removal and provision"
step_count: 6
---

# PLAN: retryable-removal-and-provision

## Status

Active

## Scope Summary

This plan builds what the design describes: a `lifecycle` field in the
instance marker, an ordered removal that deletes the marker last, the
instance lock in apply, create and workspace retry, and the session record
deleted after its directory. A stopped removal then shows in `niwa list` as
half-removed, a killed provision shows as half-made, and running removal
again finishes either under the same keep rules.

The plan stays out of the three removal answer kinds, their wording and
their JSON. The parallel work that defines them edits the reap pass's
tombstone keeps, the incomplete-cleanup report, the removal sequence in
`destroy.go` and the mark-disagreement text. Steps 1 and 2 touch none of
those places and can start now. Steps 3 to 5 change those places, so they
start after that work has merged.

## Decomposition Strategy

Walking skeleton. Step 1 crosses the whole path the design opens, from a
marker written early by `niwa create`, through a killed provision, to a
`half-made` row in `niwa list` and a removal that keeps it when a clone holds
an unpushed commit. Later steps thicken one layer each: the lock, the
ordered removal on hand routes, the reap pass, the settlement of leftovers,
and the cross-route scenarios. All six steps land in one pull request,
because each later step is small and can't be reviewed without the earlier
ones. The pull request opens when the refusal-kinds work has merged, so
steps 3 to 5 build on its final wording.

## Steps

### Step 1: a killed provision lists as half-made and keeps its unpushed work

**Goal**: `niwa create` takes the instance lock for the new name and holds it
until done, writes the instance marker (atomically, with `fsync`) with
`lifecycle: provisioning` before the first clone and `ready` last, and `niwa
list` labels a `provisioning` directory whose lock is free as half-made.
Removal keeps such a directory when a clone holds a commit nothing else
holds, and names the commit.

**Acceptance Criteria**:

- [ ] In a scratch workspace root, a create killed after the marker write and
  before the first clone leaves a directory that `niwa list` shows as
  half-made, in text and in JSON; so does one killed after the first clone.
- [ ] A create still running (its instance lock held) is shown as being made,
  not half-made.
- [ ] A create that completes lists with no label, and its text and JSON
  output match the output of an existing instance; a create that fails
  without being killed still removes its directory.
- [ ] A marker with no `lifecycle` field reads as `ready`.
- [ ] With a commit added to a clone of the half-made directory, `niwa
  destroy` on it keeps the directory and names the commit; with nothing
  held, one `niwa destroy` removes it.

**Check**: In a scratch root, run the create with a failure injected at a
named step, then `niwa list` and see the `half-made` row; add a commit in a
clone, run `niwa destroy <name>` and see it kept with the commit named; push
to the scratch remote, run it again and see the directory gone. All names and
paths are inside the scratch root.

**Dependencies**: None

**Files**: `internal/workspace/state.go`, `internal/workspace/apply.go`, `internal/cli/create.go`, `internal/cli/list.go`, `internal/workspace/enumerate.go`

### Step 2: apply, create and retry wait for a removal, then refuse

**Goal**: `niwa apply`, a create into an existing directory and `niwa
workspace retry` take the instance lock with a short bounded wait (a retry
loop added around today's single try), then read the marker. A lock that
doesn't free in time, a marker that isn't `ready`, or a missing directory
each refuse with a message that says why, and no file is written.

**Acceptance Criteria**:

- [ ] With the instance lock held by a test helper, an apply, a create into
  the directory and a workspace retry each wait, then refuse with a message
  naming the removal after the wait elapses, and the directory has no new
  file afterwards.
- [ ] If the helper releases the lock during the wait, the apply goes ahead
  and succeeds.
- [ ] An apply on a `provisioning` or `removing` marker refuses, names `niwa
  destroy` as the way to finish, and offers no force flag.
- [ ] An apply that waited and then finds the directory gone fails without
  recreating it.
- [ ] A root apply takes the workspace apply lock before the instance lock.

**Check**: In a scratch root, hold the lock from a test helper, run `niwa
apply` on the instance and see the refusal and an unchanged directory
listing; run it again with the helper releasing mid-wait and see it succeed.

**Dependencies**: Step 1

**Files**: `internal/workspace/apply.go`, `internal/cli/create.go`, `internal/cli/instance_lock.go`, `internal/cli/workspace_retry.go`

### Step 3: removal writes a removing marker and deletes in order, marker last

Add the failure-injection seams for each removal step, the atomic `removing` write with a re-judgment and restore on a keep, and the ordered no-follow delete with `instance.json` last on `niwa destroy` and `niwa cleanup`, with the failed step carried in `RemovalStartedError`; starts after the refusal-kinds work merges.

### Step 4: the reap pass uses the same order and stops renaming aside

Move the reap pass onto the ordered removal, retire its rename-aside and rename-back while keeping recovery of tombstones an older niwa left, and show the empty-directory leftover as half-removed.

### Step 5: the session record, ledger and releases leave with their directory

Delete the session mapping after the directory on every route and make the pass settle the ledger, releases and mappings of directories that are gone, including destroy of a name already gone.

### Step 6: a failure at each step leaves the same listing on every route

Add the scratch-root scenarios for a failure at each removal and provision step on cleanup, destroy and the reap pass, the retry that finishes, the older-binary check of the marker's schema version, and a guide entry on half-made and half-removed directories.

## Implementation Sequence

Steps 1 and 2 first, in order. Steps 3 to 6 wait for the refusal-kinds work to
merge, then run in order. The order within the plan is the order of the steps.
