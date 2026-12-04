---
schema: plan/v2
status: Active
execution_mode: single-pr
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
  were, and prints one stderr line naming 2 instances and `--cascade`.
- [ ] At the same root, `niwa apply --cascade` converges both instances.
- [ ] `niwa apply <workspace-name>` from outside the root behaves the same way
  as a plain root apply.
- [ ] `TestRunApply_RootScopeCascadesIntoInstances`, the stray-directory
  scenario in `root-scope-safety.feature`, and every functional scenario that
  asserts instance state after a root apply pass `--cascade` and stay green.
- [ ] A new `@critical` functional scenario pins the root-only default and the
  skip line.

**Check**: Run `go test ./internal/cli/ -run 'RootScope'` and see every test
pass; run `make test-functional-critical` and see the new root-default
scenario pass.

**Dependencies**: None

**Files**: `internal/cli/apply.go`, `internal/cli/apply_test.go`,
`internal/cli/apply_removed_instance_unix_test.go`,
`internal/cli/fallback_notice_test.go`, `test/functional/features/`

**Type**: code

**Complexity**: testable

### Step 2: the scope flags refuse a contradiction and keep today's meaning elsewhere

**Goal**: `--cascade` and `--no-cascade` together are refused; `--no-cascade`
keeps its current behavior everywhere; the single-instance layout still
converges its instance on a plain apply.

**Acceptance Criteria**:

- [ ] `niwa apply --cascade --no-cascade` exits non-zero naming both flags,
  before anything is written.
- [ ] At a root, `niwa apply --no-cascade` refreshes the root and prints no
  skip line.
- [ ] In the single-instance layout (empty `WorkspaceRoot`), a plain
  `niwa apply <name>` converges the instance and `--no-cascade` converges
  nothing.
- [ ] At an instance or a worktree, `--cascade` is accepted and changes
  nothing.

**Check**: Run `go test ./internal/cli/ -run 'Cascade'` and see the
mutual-exclusion, no-skip-line, single-instance and instance-scope tests pass.

**Dependencies**: Step 1

**Files**: `internal/cli/apply.go`, `internal/cli/apply_test.go`

**Type**: code

**Complexity**: testable

### Step 3: niwa apply --help, the guides and the README state the root-only default

`niwa apply --help`, `docs/guides/ephemeral-session-instances.md`, `README.md` and the `internal/workspace/scope.go` comments state the root-only default and `--cascade`, with a test pinning the help text.

### Step 4: the release extension and the release notes describe the change

The after-release step's description in `.claude/shirabe-extensions/release.md` says it refreshes the root, and the minor release's notes carry the migration line to add `--cascade`.
