---
schema: design/v1
status: Current
problem: |
  Three inputs to niwa's removal decisions are read from places the judged
  agent session can write: the environment niwa copies into the on-reap and
  pre-removal commands (their PATH), the NIWA_REAP_IDLE_GRACE variable the
  reap reads from its own environment, and the worktree path in a session
  record that the hook teardown releases an attach lock under before checking
  it. Each needs a small change in internal/cli so the decision rests on
  values niwa controls.
decision: |
  Three independent changes. The on-reap and pre-removal commands get the
  removal pass's filtered PATH through a new exported removal.FilteredPATH,
  with /usr/local/bin:/usr/bin:/bin when that is empty, set before any
  declared env name so the workspace can't re-add the unfiltered value.
  reapIdleGrace raises values below a 24-hour floor to the floor and warns
  once per process. The hook teardown releases the attach lock only after
  the recorded path is absolute, passes worktree.ValidateRecordFields, and
  resolves through removal.ResolveRecorded with no link below the instance.
rationale: |
  Each change reuses a check niwa already has and tests, so the pass and the
  commands can't disagree about PATH, all four readers of the grace see one
  clamp, and the lock check matches what worktree removal applies plus the
  link rule removal already enforces. Every failure keeps rather than
  removes, and the three changes touch disjoint code so they land as
  separate pull requests.
upstream: docs/prds/PRD-removal-verdict-inputs.md
decision_provenance: inline-resolved
---

# DESIGN: removal verdict inputs

## Status

Current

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
is absent from the command's environment and `/bin/sh` falls back to a
built-in search list niwa doesn't control.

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

### Decision 1: Where the configured commands' PATH comes from

Resolved inline.

`onReapEnv` and `removalGateEnv` need a `PATH` that matches what the removal
pass starts its own programs from. The filter is `filterPATH` in
`internal/removal/git.go`, unexported. `removal.NewProcessEnv(pathEnv, root)`
is exported and exposes the filter's joined result as `Env.PATH`, but it also
looks up `lsof` on every call. The fallback for an empty result has to be a
fixed list of system directories, and niwa already documents one for its
answer commands: `config.DefaultAnswerPath`, `/usr/local/bin:/usr/bin:/bin`.

Key assumptions:

- Both callers already hold the workspace root (`onReapStep.workspaceRoot`
  and `removalGate.workspaceRoot`), so no new plumbing reaches them.
- The three fallback directories exist on every host niwa supports. Where one
  doesn't, a command misses a program the same way it would today with a
  short `PATH`.

#### Chosen: An exported `removal.FilteredPATH` and one cli helper for the fallback

`internal/removal` gains `FilteredPATH(pathEnv, root string) string`, which
canonicalizes `root` the way `NewProcessEnv` does and joins `filterPATH`'s
result with the list separator; `NewProcessEnv` calls it for its own `PATH`
field, so there's one code path. `internal/cli` gains
`configuredCommandPATH(root string) string`, which returns
`removal.FilteredPATH(os.Getenv("PATH"), root)`, or `config.DefaultAnswerPath`
when that's empty. Both env builders take the result as a parameter and add
it as the first `PATH` entry before any declared name, so the existing `seen`
map drops a `PATH` the workspace lists in `env`.

This keeps one filter for the pass and the commands (the first driver), adds
no lookup per run, and reuses a fallback value niwa already documents.

#### Alternatives Considered

- **Read `NewProcessEnv(...).PATH` in the cli.** It gives the same value, but
  it stats for `lsof` on every command run and ties the commands' environment
  to a struct built for a different purpose. Rejected for clarity.
- **Always give the commands a fixed `PATH`.** It would break a command that
  relies on a tool directory of the person's outside the workspace, which the
  filter keeps. Rejected, as the PRD decided.
- **Copy the filter into `internal/cli`.** Two copies can drift, which is
  exactly what the "one filter" driver forbids. Rejected.

### Decision 2: How the idle-grace floor is applied

Resolved inline.

`reapIdleGrace` has four callers and runs more than once in one process (a
reap reads it for each instance it judges). Unit tests in `internal/cli` set
`NIWA_REAP_IDLE_GRACE` to `1h` or `90m` to exercise the activity-record rule
without waiting a day, so the floor needs a way for tests to go under it that
an agent's environment can't reach.

Key assumptions:

- No production caller needs a grace under 24 hours. One that did would need
  a code-level setting, not the environment.

#### Chosen: Clamp inside `reapIdleGrace`, warn through `sync.Once`, lower the floor in tests through a package variable

`reapIdleGrace` parses the variable as today. A positive value below
`reapIdleGraceFloor`, a package variable initialized to
`defaultReapIdleGrace`, returns the floor, after
`idleGraceFloorWarning.Do` prints the PRD's line once to `idleGraceWarnOut`,
a package writer that defaults to `os.Stderr`. Values at or above the floor
are returned as given; unparseable, zero and negative values return the
default without a warning. Tests that need a short grace lower
`reapIdleGraceFloor` and set the variable, restoring both with `t.Cleanup`.
Because a `sync.Once` can't be reset, `idleGraceFloorWarning` is a package
variable (`*sync.Once`) that a warning test replaces with a fresh one and
restores the same way. The printed value has already parsed as a duration,
so it holds only digits, a sign, a decimal point and unit letters, and can't
carry a newline or an escape sequence into the line.

Clamping at the one function every reader calls covers all four readers.
`sync.Once` follows the pattern already in
`internal/vault/infisical/bounds.go`.

#### Alternatives Considered

- **Treat a sub-floor value as invalid and fall back silently.** It hides a
  misconfiguration from whoever set it. Rejected, as the PRD decided.
- **Validate once when the root command starts.** Readers that run outside
  that path, such as the hook handlers, would miss it, and it adds a global
  start-up step. Rejected.
- **A separate test-only variable that lowers the floor.** An agent can set
  it as easily as the original. Rejected.

### Decision 3: How the teardown checks the lock path before releasing it

Resolved inline.

`teardownHookSession` must decide, before `DestroySession` runs, whether the
recorded `worktree_path` is one it may release a lock under. Two checks
already exist. `worktree.ValidateRecordFields` is what `DestroySession`
applies: it refuses an empty path and a `..` component and checks the path
sits under `<instance>/.niwa/worktrees/` after resolving symlinks on both
sides. It doesn't refuse a relative path, and because it resolves links it
accepts a worktree whose `.niwa` directory is a link out of the instance.
`removal.ResolveRecorded(base, rel)` walks a relative path from a base with
`Lstat` and refuses a symbolic link or a change of device at any component,
the last one included.

Key assumptions:

- The session record holds `worktree_path` spelled under the same instance
  root the hook resolves, so a valid record's lock path is lexically below
  the instance root. The check also tries the symlink-resolved form of the
  root, so a record spelled through it is still released. A record spelled
  through any other form of the root gets its lock kept, and
  `DestroySession`'s attach guard then keeps the worktree, which is the
  stricter result.

#### Chosen: Refuse a relative path, apply `ValidateRecordFields`, then resolve the lock path with `ResolveRecorded`

A new helper, `releaseHookAttachLock`, takes the instance root, the session
id and the record. It refuses a path that isn't absolute, runs
`worktree.ValidateRecordFields` on the path and the record's branch, computes
the lock's path relative to the instance root with `filepath.Rel`, and
resolves it with `removal.ResolveRecorded(removal.Base{Instance: root}, rel)`.
Only a nil error leads to removing the lock, and the removal deletes the
path `ResolveRecorded` returned. An error wrapping
`fs.ErrNotExist` means there's no lock to release and is silent. Any other
error prints the warning and skips the release.

Both checks already exist and are tested; together they cover the containment
check worktree removal applies and the "no link below the instance" rule.

#### Alternatives Considered

- **Move the release after `DestroySession` validates the record.**
  `DestroySession` checks the attach lock right after validation and refuses
  an attached worktree, so every teardown of a worktree its own agent had
  attached would stop there. Rejected.
- **Only `ValidateRecordFields`.** It follows links, so a linked worktrees
  directory or `.niwa` directory leads out of the instance. Rejected.
- **A new `Lstat` walker in `internal/worktree`.** It would duplicate
  `ResolveRecorded`. Rejected.

## Decision Outcome

The three decisions don't touch each other's code: the first changes how two
environment builders get `PATH`, the second changes one function that returns
a duration, and the third adds a check before one call in the teardown. That
matches the requirement that each change lands as its own pull request, in
any order.

They share one shape. Each moves an input from a value niwa copies or trusts
to a value niwa computes, and each reuses a check niwa already has
(`filterPATH`, the existing default grace, `ValidateRecordFields` and
`ResolveRecorded`) rather than adding a new one. Each fails toward keeping:
an empty filtered `PATH` gets fixed system directories rather than nothing, a
short grace becomes the long default, and a lock path that can't be proven
inside the instance is left alone, after which worktree removal refuses or
keeps exactly as it does today.

## Solution Architecture

### Overview

Three independent changes, each in the code that reads one input.

### Components

- **`internal/removal/liveness.go`**: new exported
  `FilteredPATH(pathEnv, root string) string`. `NewProcessEnv` uses it.
- **`internal/cli/workspace_command.go`**, beside
  `runConfiguredCommand`: new `configuredCommandPATH(root string)
  string`, applying `config.DefaultAnswerPath` when the filtered value is
  empty.
- **`internal/cli/on_reap.go`**: `onReapEnv(declared, r, commandPATH)` adds
  `PATH=<commandPATH>` first; the `os.LookupEnv("PATH")` copy goes. `HOME` is copied
  as today. The caller passes `configuredCommandPATH(s.workspaceRoot)`.
- **`internal/cli/removal_gate.go`**: `removalGateEnv(declared, path, step,
  sessionIDs, commandPATH)` changes the same way (`path` there stays the
  removal path behind `NIWA_REMOVE_PATH`); `exec` passes
  `configuredCommandPATH(g.workspaceRoot)`.
- **`internal/cli/reap.go`**: `reapIdleGrace` clamps to `reapIdleGraceFloor`
  and warns once through `idleGraceFloorWarning` (a `sync.Once`) to
  `idleGraceWarnOut`.
- **`internal/cli/session_from_hook_cmd.go`**: `teardownHookSession` calls a
  new `releaseHookAttachLock(stderr, instanceRoot, sessionID, state)` in place
  of the bare `RemoveAttachState` call.

### Key Interfaces

```go
// internal/removal
func FilteredPATH(pathEnv, root string) string

// internal/cli
func configuredCommandPATH(root string) string
var reapIdleGraceFloor = defaultReapIdleGrace
func releaseHookAttachLock(stderr io.Writer, instanceRoot, sessionID string,
    state worktree.SessionLifecycleState)
```

The warning text is fixed:
`niwa: warning: NIWA_REAP_IDLE_GRACE=<given> is below the 24h0m0s floor; using 24h0m0s`,
where `<given>` is the trimmed value passed through `removal.ScrubEvidence`
(cut to 64 characters), and `24h0m0s` is the floor formatted with
`time.Duration.String`. The refused-release warning follows the teardown's
existing form:
`niwa: warning: not releasing attach lock for session <id>: <reason>`.

### Data Flow

For a configured command: niwa's `PATH` goes through `filterPATH` against the
canonical workspace root; the joined result, or the fallback, becomes the one
`PATH` in the command's environment; declared names are added after it, so a
declared `PATH` is ignored.

For the idle grace: each of the four readers calls `reapIdleGrace`, which
returns a value at or above the floor; the first sub-floor read in a process
prints the warning.

For the teardown: the record is read as today. `releaseHookAttachLock` checks
the path (absolute, `ValidateRecordFields`, `ResolveRecorded` of the lock's
relative path) and only then removes the lock. `DestroySession` runs next,
unchanged, and makes its own decision: it refuses a record that fails
validation, and refuses an attached worktree whose lock is still in place.

## Implementation Approach

The three phases are independent; each is one pull request against `main`
with its own tests and doc edits, and they can merge in any order.

### Phase 1: Filtered PATH for the configured commands (tsukumogami/niwa#574)

Add `removal.FilteredPATH`, `configuredCommandPATH`, and the new parameter on
both env builders. Tests:

- plant an executable named like the program a `before_remove` command calls
  in a directory inside the workspace root, and in a relative entry, put it on
  `PATH`, and show it doesn't run and the path is kept;
- the same for an `on_reap` command, showing the run counts as a failure and
  the mapping's failure count goes up by one;
- `PATH` unset, empty, and with every entry inside the root gives exactly
  `/usr/local/bin:/usr/bin:/bin`;
- `env = ["PATH"]` still gets the filtered value;
- a `PATH` of absolute outside directories, and a command naming a program by
  absolute path, behave as today;
- `TestRemovalGate_FixedEnvironment` and `TestOnReap_FixedEnvironment` change
  only their `PATH` expectation.

Deliverables: `internal/removal` (new function and test), `on_reap.go`,
`removal_gate.go`, their tests, and the ephemeral-session guide's environment
lists for both commands and its advice about denying writes to the whole
`PATH` for them.

### Phase 2: The idle-grace floor (tsukumogami/niwa#576)

Clamp and warn in `reapIdleGrace`; add the floor variable. Update the tests
that set `1h` or `90m` (`session_from_hook_subagent_test.go`,
`reap_activity_test.go`, `reap_worktrees_test.go`, `hook_sweep_rule_test.go`,
`pass_test.go`) to lower the floor variable alongside. Add tests for the
resolved values in the PRD's table, the single warning line across several
reads, a session kept at one hour with `1s`, a worktree one hour old kept by
the sweep with `1s`, and a 48-hour-old record kept with `72h`.

Deliverables: `reap.go` and tests; the ephemeral-session guide's
`NIWA_REAP_IDLE_GRACE` passage, `worktree.md` and `codex-agent.md`.

### Phase 3: The teardown's lock release (tsukumogami/niwa#584)

Add `releaseHookAttachLock` and call it from `teardownHookSession`. Tests
build an instance with `setRecordedWorktreePath` and
`worktree.WriteAttachState`:

- a record naming an outside directory, run once through the WorktreeRemove
  handler and once through SubagentStop: the planted lock survives, the
  warning names the session, the worktree is left in place;
- empty, relative and `..` paths;
- a linked worktrees directory, a linked `.niwa`, and a linked
  `attach.state`, each pointing outside;
- a valid in-instance worktree still has its lock released and is removed.

Deliverables: `session_from_hook_cmd.go` and its tests; the doc comment on
`teardownHookSession`; `worktree.md`'s note on the attach lock if it
describes the teardown's release.

## Security Considerations

This design is a security fix: each change narrows what an agent session can
influence in a removal decision niwa makes as the person. It downloads
nothing and adds no network access, dependency or stored data.

**Permission scope.** All three changes run inside niwa's existing process,
as the person. The configured commands still run as the person under
`/bin/sh -c`; what changes is only where they search for programs. The
teardown change removes fewer files, never more.

**Attack vectors covered.** A program planted in a relative or in-root
`PATH` directory no longer runs in place of a configured command's program,
including through an `env = ["PATH"]` entry or an empty `PATH` falling back
to the shell's own list. An agent-set `NIWA_REAP_IDLE_GRACE` can't shorten
the liveness window or the worktree sweep's age gate below 24 hours. A
session record naming a path outside the instance, a relative or `..` path,
or a path reaching outside through a symbolic link at any component below the
instance root (the worktrees directory, the worktree, its `.niwa` directory,
or `attach.state`) can't direct the teardown's lock release.

**Residual risk.** The filter can't tell a writable directory outside the
workspace root on the person's `PATH` (for example a per-user program
directory) from the person's own; an agent running as the person can still
plant a program there. The guide keeps its advice to deny agent writes to
those directories. The fallback directories are system locations an agent
running as an ordinary user normally can't write. A program inside an
outside directory that is itself a link into the root would still be run by
the shell, which doesn't apply the pass's per-program link check; planting it
needs the same write access to an outside directory as above.

Other values niwa copies from its own environment stay as they are: `HOME`,
and each name a workspace lists in a command's `env`. A workspace that lists a
loader or shell variable such as `LD_PRELOAD`, `DYLD_INSERT_LIBRARIES`,
`BASH_ENV` or `ENV` hands an agent-set value to its command; that list is the
workspace's own choice, and narrowing it, along with the `[session.over]`
command's `PATH` and the inherited `CLAUDE_CONFIG_DIR` and `CODEX_HOME`, is
left for separate issues. Readers shouldn't take this design as closing them.

The lock check bounds the release to the instance's worktrees directory, not
to the session's own worktree: a record for one session naming a sibling
session's worktree inside the same instance still passes, as it does for
worktree removal today. Writing that record already needs write access inside
the instance.

A check-then-remove race remains: an agent that swaps a path component for a
link between `ResolveRecorded` and the removal could redirect the delete. The
window is microseconds, the swap needs write access inside the instance, and
the most it can remove is one file named `attach.state`. The implementation
narrows it further by removing the path `ResolveRecorded` returned,
immediately after the check.

A very large `NIWA_REAP_IDLE_GRACE` is still used as given, so an agent can
keep its own session's instance from being reaped. That only keeps more,
which the stricter-only rule allows; the person can remove it with
`niwa destroy`.

No residual risk needs escalation beyond those separate issues.

**Data exposure.** No new data is read or sent. The idle-grace warning prints
a value that has already parsed as a duration, so it can't carry control
characters. The release warning prints the session id the teardown's
existing warnings already print, which the record read checks is well formed.

## Consequences

### Positive

- A program planted in the workspace root can't stand in for a program the
  person's configured commands name, and an empty `PATH` no longer hands the
  search to the shell's built-in list.
- An agent's environment can't make a paused session read as gone sooner
  than a day.
- A corrupted or edited record can't make a teardown delete a lock outside
  its instance.
- Each change reuses an existing, tested check, so the new code is small.

### Negative

- A workspace whose command relied on a program found only through a relative
  or in-root `PATH` entry stops finding it: its pre-removal check keeps every
  path, and its on-reap command fails and is dropped after ten failures.
- Nobody can shorten the idle window below a day through the environment, so
  observing the activity-record rule by hand takes a day.
- A refused lock release leaves the worktree attached, so `DestroySession`
  keeps a worktree it might otherwise have removed. That's the intended
  direction, but the person has to clean it up by hand. Because
  `ResolveRecorded` also refuses a component on another device, a worktree
  mounted from another filesystem below the instance keeps its lock too.
- Tests that exercised short graces now depend on a package variable.

### Mitigations

- The ephemeral-session guide says plainly which `PATH` the commands get and
  what happens to a command that loses its program, so a person can name the
  program by absolute path.
- The idle-grace warning names the value given and the value used.
- The refused-release warning names the session, and the guide points to
  `niwa worktree destroy` for the cleanup.
- The floor variable is unexported and set only from test files.
