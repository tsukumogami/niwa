---
schema: design/v1
status: Draft
problem: |
  Three inputs to niwa's removal decisions are read from places the judged
  agent session can write: the environment niwa copies into the on-reap and
  pre-removal commands (their PATH), the NIWA_REAP_IDLE_GRACE variable the
  reap reads from its own environment, and the worktree path in a session
  record that the hook teardown releases an attach lock under before checking
  it. Each needs a small change in internal/cli so the decision rests on
  values niwa controls.
upstream: docs/prds/PRD-removal-verdict-inputs.md
---

# DESIGN: removal verdict inputs

## Status

Draft

## Context and Problem Statement

niwa's removal pass (`internal/removal`) already starts git, ssh, claude, lsof
and gh from a filtered `PATH`: `filterPATH` in `internal/removal/git.go` drops
empty and relative entries, entries that don't resolve, and entries that
resolve through symlinks inside the workspace root. Three inputs to the same
decisions sit outside that rule, and each is a separate fix in `internal/cli`.

**The configured commands' PATH (tsukumogami/niwa#574).** The workspace's
`[session.on_reap]` command (`internal/cli/on_reap.go`) and
`[session.before_remove]` command (`internal/cli/removal_gate.go`) run under
`/bin/sh -c` with the workspace root as their working directory. Their whole
environment is built by `onReapEnv` and `removalGateEnv`, which copy `PATH`
and `HOME` from niwa's own environment with `os.LookupEnv`, add the values
that name the removal, and then add each name the workspace lists in the
command's `env`. A `seen` map keeps the first value of each name. Because
`PATH` is copied unfiltered, a relative entry (resolved against the workspace
root, the command's working directory) or an entry inside the root can supply
the program a command names. When niwa runs with `PATH` unset, the variable
is absent from the command's environment and `/bin/sh` falls back to its own
default search, which on some shells includes the current directory.

The requirements this design answers: both commands get the removal pass's
filtered `PATH` for the same workspace root, computed by the same filter so
the two can't disagree; when that filtered list is empty, including when niwa
itself has `PATH` unset or empty, they get the fixed list
`/usr/local/bin:/usr/bin:/bin` instead of an empty or missing value; a
workspace listing `PATH` in a command's `env` can't put the unfiltered value
back; and every other variable either command gets stays exactly as it is.

**The idle-grace override (tsukumogami/niwa#576).** `reapIdleGrace` in
`internal/cli/reap.go` reads `NIWA_REAP_IDLE_GRACE` and returns any positive
parsed duration, falling back to the 24-hour `defaultReapIdleGrace`
otherwise. It has four callers: the recorded-session check a reap and
`niwa destroy` make (`session_records.go`), the session liveness judgment
whose `IdleGrace` field drives the activity-record rule (`session_records.go`
again), the marked-instance pass's recorded-session check (`pass_marked.go`),
and the hook-made worktree sweep's age gate (`reap_worktrees.go`). A niwa an
agent starts reads the variable from that agent's environment.

The requirements: values below a 24-hour floor (the default itself) are
raised to it; values at or above it are used as given; unparseable, zero and
negative values keep falling back to the default. A raised value prints one
line on standard error, at most once per niwa process, reading exactly
`niwa: warning: NIWA_REAP_IDLE_GRACE=<given> is below the 24h0m0s floor; using 24h0m0s`.
Every one of the four readers sees the floored value.

**The teardown's attach-lock release (tsukumogami/niwa#584).**
`teardownHookSession` in `internal/cli/session_from_hook_cmd.go`, which the
WorktreeRemove and SubagentStop hook handlers call, reads the session record
and calls `worktree.RemoveAttachState(state.WorktreePath)` before
`worktree.DestroySession` runs `ValidateRecordFields` on the same path. The
release is a bare `os.Remove` of `<worktree_path>/.niwa/attach.state`, so a
record naming a directory outside the instance deletes a lock there.

The requirements: the teardown releases the lock only when the recorded path
passes the check worktree removal applies to the record, and when no path
component below the instance root, up to and including `attach.state` itself,
is a symbolic link; an empty or relative path, or one with a `..` component,
fails. On a failed check it deletes nothing, prints a warning naming the
session, and lets worktree removal refuse the record as it does today. None
of the three changes may remove anything niwa keeps today, and each lands as
its own pull request with its own tests and doc edits.

## Decision Drivers

- **One filter, not two.** The commands' `PATH` must come from the code that
  filters the pass's own `PATH`, so a later change to the filter changes both.
- **Stricter only.** Each change may keep more and must never remove more.
  Where a check can't decide, the answer is to keep.
- **No new configuration.** The fixes take no new key or flag; the fallback
  `PATH` reuses the value niwa already documents for its answer commands.
- **Independent delivery.** The three changes touch disjoint code and land as
  three pull requests in any order.
- **Testable without the real host.** Every behavior is reachable from unit
  tests in `internal/cli` and `internal/removal` with temporary directories,
  without running a reap against a real workspace.
- **Small surface.** Prefer reusing exported helpers already in
  `internal/removal` and `internal/worktree` over new abstractions.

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
