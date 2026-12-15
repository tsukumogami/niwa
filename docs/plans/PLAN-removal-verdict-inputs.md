---
schema: plan/v1
status: Active
execution_mode: coordinated
split_mode_source: intent
split_rationale: |
  Incremental Value. Each change closes one agent-writable input to a removal
  decision on its own (the configured commands' PATH, the idle-grace floor,
  the teardown's lock release), with its own tests and guide edits, and each
  is tracked by its own public issue.
tracking_level: none
upstream: docs/designs/DESIGN-removal-verdict-inputs.md
milestone: "removal verdict inputs"
issue_count: 3
---

# PLAN: removal verdict inputs

## Status

Active

## Scope Summary

Three independent fixes so niwa's removal decisions rest on values the judged
session can't set: a filtered `PATH` for the on-reap and pre-removal commands
(tsukumogami/niwa#574), a 24-hour floor under `NIWA_REAP_IDLE_GRACE`
(tsukumogami/niwa#576), and a checked attach-lock release in the hook teardown
(tsukumogami/niwa#584).

## Decomposition Strategy

**Horizontal.** The three changes touch disjoint code and share no runtime
path, so there's no end-to-end flow to build a walking skeleton around. Each
work item is one pull request in its own group, and they can merge in any
order. Another lane edits the removal hooks and the on-reap command, so a
merge may need a small rebase; these changes touch only the commands'
environment.

## Issue Outlines

### Issue 1: fix(reap): run on-reap and before_remove commands with the filtered PATH

**Repo**: tsukumogami/niwa

**Group**: command-path

**Goal**: The `[session.on_reap]` and `[session.before_remove]` commands run with the removal pass's filtered `PATH` for the same workspace root, or `/usr/local/bin:/usr/bin:/bin` when that filtered list is empty, and a `PATH` the workspace lists in a command's `env` can't put the unfiltered value back (tsukumogami/niwa#574).

**Acceptance Criteria**:
- [ ] `internal/removal` exports `FilteredPATH(pathEnv, root string) string`, which canonicalizes `root` as `NewProcessEnv` does and returns `filterPATH`'s result joined with the list separator; `NewProcessEnv` takes its `PATH` field from it, and a unit test shows the two return the same value for the same input.
- [ ] An executable planted in a directory inside the workspace root, and one in a relative `PATH` entry, named like the program a `before_remove` command calls, doesn't run, and the removal path is kept.
- [ ] The same planted program for an `on_reap` command doesn't run; the run counts as a failure and the mapping's failure count goes up by one.
- [ ] With niwa's `PATH` unset, empty, or holding only entries inside the root, both commands see exactly `PATH=/usr/local/bin:/usr/bin:/bin`.
- [ ] A command whose `env` lists `PATH` still sees the filtered value, and its environment holds exactly one `PATH` entry.
- [ ] A `PATH` of absolute directories outside the root, and a command naming its program by absolute path, behave as today.
- [ ] `TestRemovalGate_FixedEnvironment` and `TestOnReap_FixedEnvironment` change only their `PATH` expectation; every other variable either command gets is unchanged.
- [ ] `docs/guides/ephemeral-session-instances.md` states the `PATH` both commands get, the fallback, what happens to a command that loses its program (name it by absolute path), and keeps its advice to deny agent writes to the directories on the filtered `PATH`.
- [ ] `go test ./...` and `go vet ./...` pass.

**Dependencies**: None

### Issue 2: fix(reap): put a 24-hour floor under NIWA_REAP_IDLE_GRACE

**Repo**: tsukumogami/niwa

**Group**: idle-grace-floor

**Goal**: `NIWA_REAP_IDLE_GRACE` values below a 24-hour floor are raised to the floor, with one warning line per niwa process, and all four readers of `reapIdleGrace` see the floored value (tsukumogami/niwa#576).

**Acceptance Criteria**:
- [ ] `reapIdleGrace` returns `24h0m0s` for a positive value below `reapIdleGraceFloor` (a package variable initialized to `defaultReapIdleGrace`), returns values at or above the floor as given, and returns the default without a warning for unparseable, zero and negative values; a table test covers each row.
- [ ] A raised value prints exactly `niwa: warning: NIWA_REAP_IDLE_GRACE=<given> is below the 24h0m0s floor; using 24h0m0s` to `idleGraceWarnOut`, and several reads in one process print it once (`idleGraceFloorWarning` is a replaceable `*sync.Once`).
- [ ] With `NIWA_REAP_IDLE_GRACE=1s`, a session whose activity record is one hour old is kept, and a hook-made worktree one hour old is kept by the sweep.
- [ ] With `NIWA_REAP_IDLE_GRACE=72h`, a record 48 hours old is kept.
- [ ] Tests that set `1h` or `90m` (`session_from_hook_subagent_test.go`, `reap_activity_test.go`, `reap_worktrees_test.go`, `hook_sweep_rule_test.go`, `pass_test.go`) lower `reapIdleGraceFloor` alongside and restore it with `t.Cleanup`, and still pass.
- [ ] The `NIWA_REAP_IDLE_GRACE` passages in `docs/guides/ephemeral-session-instances.md`, `docs/guides/worktree.md` and `docs/guides/codex-agent.md` state the floor and the warning.
- [ ] `go test ./...` and `go vet ./...` pass.

**Dependencies**: None

### Issue 3: fix(session): release a hook teardown's attach lock only inside the instance

**Repo**: tsukumogami/niwa

**Group**: teardown-lock

**Goal**: The hook teardown releases a worktree's attach lock only after the recorded `worktree_path` is absolute, passes `worktree.ValidateRecordFields`, and resolves through `removal.ResolveRecorded` with no symbolic link below the instance root; otherwise it deletes nothing and warns (tsukumogami/niwa#584).

**Acceptance Criteria**:
- [ ] `teardownHookSession` calls a new `releaseHookAttachLock(stderr, instanceRoot, sessionID, state)` in place of the bare `worktree.RemoveAttachState` call, and its doc comment describes the check.
- [ ] A record naming a directory outside the instance, run once through the WorktreeRemove handler and once through SubagentStop: the planted `attach.state` there survives, stderr carries `niwa: warning: not releasing attach lock for session <id>: <reason>`, and the worktree is left in place.
- [ ] Empty, relative and `..` recorded paths each leave any lock in place and print the warning.
- [ ] A linked worktrees directory, a linked `.niwa` directory and a linked `attach.state`, each pointing outside the instance, leave the outside file in place and print the warning.
- [ ] A missing lock under a valid path (an error wrapping `fs.ErrNotExist`) prints nothing.
- [ ] A valid in-instance worktree still has its lock released and is removed by the teardown, as today.
- [ ] The removal deletes the path `ResolveRecorded` returned, immediately after the check.
- [ ] If `docs/guides/worktree.md` describes the teardown's lock release, it gains the refusal and points to `niwa worktree destroy` for cleanup.
- [ ] `go test ./...` and `go vet ./...` pass.

**Dependencies**: None

## Dependency Graph

```mermaid
graph TD
    I1["Issue 1: filtered PATH for configured commands"]
    I2["Issue 2: idle-grace floor"]
    I3["Issue 3: teardown lock release"]

    classDef done fill:#c8e6c9
    classDef ready fill:#bbdefb
    classDef blocked fill:#fff9c4
    classDef needsDesign fill:#e1bee7
    classDef needsPrd fill:#b3e5fc
    classDef needsSpike fill:#ffcdd2
    classDef needsDecision fill:#d1c4e9
    classDef tracksDesign fill:#FFE0B2,stroke:#F57C00,color:#000
    classDef tracksPlan fill:#FFE0B2,stroke:#F57C00,color:#000

    class I1,I2,I3 ready
```

**Legend**: Green = done, Blue = ready, Yellow = blocked, Purple = needsDesign, Light blue = needsPrd, Red = needsSpike, Lavender = needsDecision, Orange = tracksDesign, Orange = tracksPlan

## Implementation Sequence

There's no critical path longer than one item: all three start at once and
merge in any order. Issues 1 and 2 both edit
`docs/guides/ephemeral-session-instances.md`, in different passages, so
whichever lands second may need a trivial rebase.
