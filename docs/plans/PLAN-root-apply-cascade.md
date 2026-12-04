---
schema: plan/v2
status: Active
execution_mode: multi-pr
split_mode_source: judgment
split_rationale: |
  Hard Constraint. The design and this plan land in their own pull request,
  and the implementation lands after it in a single pull request of its own,
  so a docs pull request and a code pull request can't be one pull request.
  Steps 1 to 4 are slices of one change and share that implementation pull
  request.
tracking_level: none
upstream: docs/designs/DESIGN-root-apply-cascade.md
milestone: "Root apply refreshes the root unless asked to cascade"
step_count: 4
---

# PLAN: Root apply refreshes the root unless asked to cascade

## Status

Active

## Scope Summary

Implements `docs/designs/DESIGN-root-apply-cascade.md` for issue #655: a
`niwa apply` at a workspace root, or with a workspace name, refreshes only the
root-managed config by default, and re-converging the instances beneath it
takes `--cascade`. It covers the flag, the default flip, the skip line, the
help text, the guides, the release extension's description and the release
notes' migration line, with the tests that pin each. Apply inside an instance
or a worktree is out of scope and doesn't change.

## Decomposition Strategy

A walking skeleton first: step 1 flips the root default and adds `--cascade`
end to end, moving every test that relies on the cascade in the same commit so
the suite never goes red. Later steps add the flag rules and the stated
default around that path. Everything lands in one pull request, since a
release must never carry the new default without its tests and docs.

## Steps

### Step 1: a root apply leaves instances alone unless --cascade is passed

**Goal**: `niwa apply` at a workspace root writes the root-managed config,
updates the registry and stops, printing the skip line; `niwa apply --cascade`
re-converges every instance as a plain root apply does today.

**Acceptance Criteria**:

- [ ] At a root with two instances, `niwa apply` exits 0, rewrites the root
  settings file, leaves both instances' `LastApplied` and managed files as they
  were, and prints one stderr line naming 2 instances and `--cascade`
  (`TestRunApply_RootScopeDefaultSkipsInstances`).
- [ ] At the same root, `niwa apply --cascade` converges both instances
  (`TestRunApply_RootScopeCascadesIntoInstances`, now passing `--cascade`).
- [ ] At a root with no instances, `niwa apply` exits 0, refreshes the root and
  writes nothing to stderr (`TestRunApply_RootScopeNoInstancesPrintsNoSkipLine`).
- [ ] From outside the root, `niwa apply <workspace-name>` exits 0, leaves both
  instances' `LastApplied` unchanged and prints the skip line with the count 2
  (`TestRunApply_PositionalDefaultSkipsInstances`); `niwa apply
  <workspace-name> --cascade` converges both instances
  (`TestRunApply_PositionalCascadeConvergesInstances`).
- [ ] In the single-instance layout (empty `WorkspaceRoot`), a plain
  `niwa apply <name>` converges the instance and prints no skip line
  (`TestRunApply_SingleInstanceLayoutConverges`).
- [ ] The stray-directory scenario in `root-scope-safety.feature` and every
  functional scenario that asserts instance state after a root apply,
  `@critical` or not, pass `--cascade` and stay green.
- [ ] A new `@critical` functional scenario, "root apply refreshes the root and
  skips instances", pins the root-only default and the skip line.

**Check**: Run `go test ./internal/cli/` and see every test pass, the five
named above included; run `make test-functional` under an outer scratch
`HOME` and see every scenario pass, the new root-default scenario included.

**Dependencies**: None

**Files**: `internal/cli/apply.go`, `internal/cli/apply_test.go`,
`internal/cli/apply_removed_instance_unix_test.go`,
`internal/cli/fallback_notice_test.go`, `test/functional/features/`

**Type**: code

**Complexity**: testable

### Step 2: the scope flags refuse a contradiction and keep today's meaning elsewhere

**Goal**: `--cascade` and `--no-cascade` together are refused; `--no-cascade`
keeps its current behavior everywhere; `--cascade` changes nothing at an
instance or a worktree.

**Acceptance Criteria**:

- [ ] `niwa apply --cascade --no-cascade` exits non-zero naming both flags,
  before anything is written (`TestApplyCmd_CascadeAndNoCascadeRefused`).
- [ ] At a root, `niwa apply --no-cascade` refreshes the root and prints no
  skip line (`TestRunApply_RootScopeNoCascadePrintsNoSkipLine`).
- [ ] In the single-instance layout (empty `WorkspaceRoot`),
  `niwa apply <name> --no-cascade` converges nothing and prints no skip line
  (`TestRunApply_SingleInstanceNoCascadeConvergesNothing`).
- [ ] At an instance or a worktree, `niwa apply --cascade` exits 0 and leaves
  the same state a plain apply there leaves: the same files written, no other
  instance's `LastApplied` changed (`TestRunApply_CascadeAtInstanceIsNoOp`,
  `TestRunApply_CascadeAtWorktreeIsNoOp`).

**Check**: Run `go test ./internal/cli/ -v -run
'CascadeAndNoCascadeRefused|NoCascadePrintsNoSkipLine|NoCascadeConvergesNothing|CascadeAt'`
and see the five tests named above listed as PASS.

**Dependencies**: Step 1

**Files**: `internal/cli/apply.go`, `internal/cli/apply_test.go`

**Type**: code

**Complexity**: testable

### Step 3: niwa apply --help, the guides and the README state the root-only default

`niwa apply --help`, `docs/guides/ephemeral-session-instances.md`, `README.md` and the `internal/workspace/scope.go` comments state the root-only default and `--cascade`, with a test pinning the help text.

### Step 4: the release extension and the release notes describe the change

The after-release step's description in `.claude/shirabe-extensions/release.md` says it refreshes the root, and the minor release's notes carry the migration line to add `--cascade`.
