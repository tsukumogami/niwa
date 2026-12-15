---
schema: prd/v1
status: In Progress
problem: |
  niwa's removal decisions still take three inputs an agent session can set:
  the PATH the workspace's on-reap and pre-removal commands search, the
  NIWA_REAP_IDLE_GRACE value that sets how long a paused session counts as
  live, and the worktree path a hook teardown releases an attach lock under.
  A session that writes any of them can steer a removal about itself or
  another session, and the person running niwa can't see it happen.
goals: |
  Every removal decision rests on values the judged session can't set. The
  configured commands find their programs the way the removal pass finds git,
  an agent's environment can't shorten the idle window below niwa's default,
  and a hook teardown never deletes a file outside its instance. Nothing kept
  today is removed by the change.
absorbed:
  - docs/briefs/BRIEF-removal-verdict-inputs.md
---

# PRD: removal verdict inputs

## Status

In Progress

Absorbed [BRIEF-removal-verdict-inputs](docs/briefs/BRIEF-removal-verdict-inputs.md); carried in Absorbed Brief.

## Absorbed Brief

The feature exists because three values feeding niwa's removal decisions can
still be set by the agent sessions those decisions judge: the `PATH` the
workspace's on-reap and pre-removal commands search, the idle grace that says
how long a paused session stays live, and the worktree path a hook teardown
releases an attach lock under. The removal pass already refuses to take its
other inputs from places an agent can write, so these three are the gap. This
document's Problem Statement states that in full, naming the teardown's two
events as WorktreeRemove and SubagentStop.

The outcome it asked for is that a person can trust a removal decision without
auditing what their agents could have touched: the configured commands run the
programs the person meant, found the way the removal pass finds git; an agent
can't shorten how long a paused session counts as live, and the niwa that
ignores an override says so; a teardown only touches files inside its own
instance. None of it removes anything kept today. That is this document's
Goals. Its three journeys (a workspace owner whose `PATH` reaches into the
workspace, a person who stepped away from a paused session while an agent
dispatched with a one-second grace, and a person whose attached worktree a
corrupted record names) and the owner who sees no change are the User
Stories.

Its boundary kept the feature to the commands' environment and where they find
their programs, a lower bound and a warning on the idle-grace override, the
order of the attach-lock release and the inside-the-instance check, the
guide's wording for each, and tests that plant the hostile value. It left out
what the on-reap command does, the teardowns' remaining bare git calls,
writable directories outside the workspace, the answer commands, and other
inherited settings. Requirements and Out of Scope carry that boundary, and
this document also leaves out the `[session.over]` command and the attach and
detach commands a person runs.

## Problem Statement

niwa removes instances and worktrees on the person's behalf, without asking:
a reap (run directly, or first thing by `niwa dispatch`, `niwa create` and
`niwa watch`), `niwa destroy`, `niwa watch` discarding a staged review, and
the Claude Code hook teardowns. Each decides whether a session is still live
and whether what it left behind is safe to delete. The removal pass already
refuses to take most of its inputs from places an agent can write: it starts
git, ssh, claude, lsof and gh from a filtered `PATH` that drops empty,
relative and unresolvable entries and entries resolving inside the workspace
root, and it checks a session record's paths before running git there.

Three inputs still bypass that rule, each tracked as a public issue:

- The workspace's `[session.on_reap]` and `[session.before_remove]` commands
  run under `/bin/sh -c` from the workspace root with niwa's whole `PATH`
  (tsukumogami/niwa#574). A relative entry or one inside the workspace root
  can supply the program either command names, so a program an agent planted
  runs as the person during a reap, and a planted pre-removal check can
  approve a removal the workspace meant to refuse. When niwa runs with `PATH`
  unset, the shell's default search can reach the workspace root too.
- `NIWA_REAP_IDLE_GRACE` takes any positive duration (tsukumogami/niwa#576).
  It sets how long a session whose liveness is its activity record stays
  live, and how old a hook-made worktree must be before the sweep may remove
  it. A niwa an agent starts reads it from the agent's environment, so `1s`
  makes a session paused for a few seconds read as gone.
- The hook teardown that runs on WorktreeRemove and SubagentStop deletes
  `.niwa/attach.state` under the worktree path a session record names before
  anything checks that path is inside the instance (tsukumogami/niwa#584). A
  corrupted or edited record makes it delete another worktree's attach lock,
  outside the instance.

Each lets a session steer a removal decision by writing something it can
reach. The person sees nothing, and the cost lands on work they meant to keep.

## Goals

- A person can rely on a removal decision without auditing what their agents
  could have written: the commands they configured run the programs they
  meant, or don't run at all.
- A session the person stepped away from is judged on a window no shorter
  than niwa's documented default, whatever environment the reaping niwa
  inherited, and the niwa that ignored an override says so on its output.
- A hook teardown touches files only inside its own instance; a bad record
  costs a warning line.
- No change removes anything kept today; each can only keep more.

## User Stories

1. As a workspace owner whose `PATH` has a relative entry or a directory
   inside the workspace root, I want my `[session.before_remove]` and
   `[session.on_reap]` commands to find their programs the way niwa finds git,
   so that a same-named program an agent planted in the workspace never runs
   in their place or answers for them.
2. As a person who left a session paused over lunch, I want a niwa that one
   of my agents started with `NIWA_REAP_IDLE_GRACE=1s` to still treat that
   session as live, so that I come back to its instance and worktrees intact,
   and I want that niwa's output to say the value was ignored.
3. As a person with a worktree attached in one terminal, I want a teardown
   that reads a corrupted session record naming my worktree to leave my
   attach lock in place, so that my attachment isn't silently dropped.
4. As a workspace owner who already names programs by absolute path and
   never sets the idle grace, I want nothing to change for me beyond the
   guide's wording.

## Requirements

### Functional

- **R1. Configured commands search the filtered PATH.** The `PATH` that the
  `[session.on_reap]` and `[session.before_remove]` commands receive is the
  removal pass's filtered `PATH` for the same workspace root: the same filter,
  so the commands and the pass's own programs can't disagree about which
  entries count.
- **R2. The PATH is never empty or absent.** When the filtered `PATH` would be
  empty, including when niwa itself runs with `PATH` unset or empty, both
  commands receive the fixed `PATH` `/usr/local/bin:/usr/bin:/bin` (the list
  the `[session.answers]` commands use by default) instead of an empty or
  missing one.
- **R3. The workspace can't re-add the unfiltered PATH.** Listing `PATH` in a
  command's `env` list never replaces the value R1 and R2 set.
- **R4. The rest of the environment is unchanged.** Apart from `PATH`, both
  commands receive exactly the variables they receive today, with the same
  values.
- **R5. The idle grace has a floor.** `NIWA_REAP_IDLE_GRACE` values below a
  floor equal to the default idle grace (24 hours) are raised to the floor.
  Values at or above it are used as given. Values that don't parse or aren't
  positive keep falling back to the default, as today.
- **R6. A raised value is reported once.** When a value is raised to the
  floor, niwa prints one line on standard error, at most once per niwa
  process however many times the grace is read, reading exactly
  `niwa: warning: NIWA_REAP_IDLE_GRACE=<given> is below the 24h0m0s floor; using 24h0m0s`,
  where `<given>` is the value as set, with surrounding space trimmed.
- **R7. The floor applies everywhere the grace is read.** Every reader sees
  the floored value: the recorded-session check a reap and `niwa destroy`
  make, the session liveness judgment that applies the activity-record rule,
  the marked-instance pass's recorded-session check, and the hook-made
  worktree sweep's age gate.
- **R8. The attach lock is released only inside the instance.** The hook
  teardown releases a session's attach lock only when the session record's
  worktree path passes the same inside-the-instance check worktree removal
  applies to the record, and no path component below the instance root, up to
  and including the lock file (the worktrees directory, the worktree
  directory, its `.niwa` directory and `.niwa/attach.state`), is a symbolic
  link. An empty or relative worktree path, or one with a `..` component,
  fails the check.
- **R9. A refused release is reported and skipped.** When the check in R8
  fails, the teardown deletes nothing, prints a warning naming the session,
  and worktree removal goes on to refuse the record as it does today.

### Non-functional

- **R10. Stricter only.** None of the changes removes an instance, worktree or
  lock that niwa keeps today.
- **R11. Documentation matches behavior.** The ephemeral-session guide's
  description of the two commands' environment, its advice about which
  directories to deny writes to, and its description of
  `NIWA_REAP_IDLE_GRACE` say what the code does once each change lands, as
  do the other guides that name the variable (`worktree.md`, `codex-agent.md`)
  and the doc comments on the changed functions and configuration fields.
- **R12. Independent delivery.** Each of the three changes (R1-R4, R5-R7,
  R8-R9), with its tests and doc updates, can land on its own without the
  others.

## Acceptance Criteria

- [ ] A test plants an executable named like a program a `before_remove`
  command calls in a directory inside the workspace root, puts that directory
  on niwa's `PATH`, and shows the planted program doesn't run and the removal
  is refused (the path is kept).
- [ ] The same planting for an `on_reap` command shows the planted program
  doesn't run, the run counts as a failure, and the mapping's failure count
  goes up by one.
- [ ] A test with a relative `PATH` entry (for example `bin`) holding the
  planted program shows the same result for both commands.
- [ ] A test asserts both commands' `PATH` equals the removal pass's filtered
  `PATH` for the same workspace root and `PATH` input.
- [ ] Tests with niwa's `PATH` unset, with `PATH` set to the empty string,
  and with every entry inside the workspace root show both commands receive
  exactly `PATH=/usr/local/bin:/usr/bin:/bin`.
- [ ] A test with `env = ["PATH"]` in the command's configuration shows the
  command still receives the filtered `PATH`.
- [ ] The existing fixed-environment tests for both commands pass with only
  their `PATH` expectation changed: every other variable and value is as
  before.
- [ ] A test whose `PATH` holds only absolute directories outside the
  workspace root shows a command naming a program there, and one naming a
  program by absolute path, run with the same result as today.
- [ ] With `NIWA_REAP_IDLE_GRACE=1s`, a session whose activity record is one
  hour old (younger than the floor) is kept live by the reap.
- [ ] With `NIWA_REAP_IDLE_GRACE=1s`, a hook-made worktree one hour old isn't
  removed by the sweep.
- [ ] The resolved grace is 24h for `1s`, `90m` and `23h59m59s`, 24h for
  `24h`, 72h for `72h`, and 24h when unset, empty, unparseable, `0` or
  negative.
- [ ] With `NIWA_REAP_IDLE_GRACE=72h`, a session whose activity record is 48
  hours old is kept live (a value above the floor still lengthens the
  window).
- [ ] One niwa process that reads the grace several times with
  `NIWA_REAP_IDLE_GRACE=1s` prints exactly one line,
  `niwa: warning: NIWA_REAP_IDLE_GRACE=1s is below the 24h0m0s floor; using 24h0m0s`;
  with `24h`, `72h`, unset or an unparseable value it prints no such line.
- [ ] A test writes a session record whose `worktree_path` names a directory
  outside the instance, plants `.niwa/attach.state` there, runs the hook
  teardown, and finds the planted file still present, a warning naming the
  session on standard error, and the worktree left in place. The test runs
  once through the WorktreeRemove handler and once through the SubagentStop
  handler, with the same result for each.
- [ ] Records whose `worktree_path` is empty, relative, or has a `..`
  component leave a planted `attach.state` at the path they name in place.
- [ ] Three tests where the recorded path is inside the instance but, in
  turn, the worktrees directory, the worktree's `.niwa` directory, and
  `attach.state` itself is a symbolic link to an outside target each find the
  outside target still present.
- [ ] A test with a valid in-instance worktree shows the teardown still
  releases its attach lock, as today.
- [ ] The ephemeral-session guide's environment lists for the on-reap and
  pre-removal commands name the filtered `PATH` and the fallback
  `/usr/local/bin:/usr/bin:/bin`, and its advice about denying writes to the
  whole `PATH` for those commands is rewritten to match.
- [ ] `git grep -n "accepts any positive duration" docs/` returns nothing,
  and every passage `git grep -n NIWA_REAP_IDLE_GRACE docs/guides` finds
  names the 24-hour floor or links to the passage that does.
- [ ] Every existing test that expects a session, instance, worktree or lock
  to be kept still passes unchanged; only tests asserting the old `PATH` value
  or a sub-24h grace change their expectations.
- [ ] Each change merges as its own pull request against `main` with its own
  tests and doc edits, and builds and passes its tests without the other
  two.
- [ ] `go build ./...`, `go vet ./...`, `gofmt -l .` and `go test ./...` pass.

## Out of Scope

- **What the on-reap command does, and which removal hooks exist.** Separate
  work on the removal hooks owns that; this changes only the environment the
  commands run in.
- **The `[session.over]` command's environment.** It copies `PATH` the same
  way, but no issue covers it yet; it deserves its own decision.
- **The hook teardowns' remaining bare git calls.** Moving WorktreeRemove,
  SubagentStop and the failed-create reconcile onto the removal pass's git is
  a separate decision, left open on the issue that tracks it.
- **Writable directories outside the workspace root**, such as a per-user
  program directory. niwa can't tell them from the person's own; the guide's
  advice to deny writes there stays.
- **The `[session.answers]` commands**, which already run with a fixed `PATH`.
- **Other inherited settings** (`HOME`, `CLAUDE_CONFIG_DIR`, `CODEX_HOME`)
  a niwa started by an agent reads from that agent; each needs its own
  analysis.
- **`niwa session attach` and `niwa session detach`**, which also release
  attach locks under a recorded worktree path (and `detach --force` reads
  that path unchecked). They're commands a person runs, not automatic
  removals, and belong in their own issue.

## Known Limitations

- A workspace whose configured command depends on a program found only
  through a relative or in-root `PATH` entry stops finding it. A pre-removal
  command then keeps every path, and an on-reap command fails, is retried at
  later reaps, and is dropped after its tenth failure. The guide has to say
  this plainly.
- The idle-grace warning goes to the standard error of whichever niwa read
  the value. When an agent started that niwa, the line lands in the agent's
  output rather than in front of the person; the floor protects the session
  either way.
- A 24-hour floor means no one can watch the activity-record rule act sooner
  than a day by setting the variable. Tests set the grace through code rather
  than the environment.
- The filter can't stop an agent that writes a directory outside the
  workspace root that is on the person's `PATH`.

## Decisions and Trade-offs

- **Floor equal to the default (24h), not a smaller minimum.** Any floor
  below a day still lets an agent reclaim a session paused over lunch or
  overnight, which is the case the default exists to cover. The cost is that
  the override can only lengthen the window; no guide or functional test
  relies on a shorter one, and only unit tests that set `1h` or `90m` change.
- **Raise and warn, not ignore silently.** Ignoring the value silently hides
  a misconfiguration; raising it with one line tells the person what niwa
  used.
- **A fixed fallback PATH rather than refusing to run when the filtered PATH
  is empty.** Refusing would turn every on-reap run into a counted failure
  and every pre-removal check into a keep for a person whose niwa simply
  started with an empty `PATH`. A fixed list of system directories keeps
  working setups working and never searches the workspace root.
- **The same filter the pass uses, not a separate fixed PATH always.** A fixed
  `PATH` would break commands that rely on the person's own tool directories
  outside the workspace; reusing the pass's filter keeps those and drops only
  what an agent can plant inside the root.
- **Lock release gated on the record check plus no links below the
  instance.** Worktree removal's own check resolves links along the path, so
  on its own it would accept a path whose worktrees directory, or a `.niwa`
  directory inside the worktree, is a link out of the instance. Requiring no
  link below the instance root closes that without changing what worktree
  removal accepts.
- **The teardown runs on WorktreeRemove and SubagentStop.** The issue named
  SessionEnd; the SessionEnd handler doesn't tear down, so the requirement
  names the two events that do.
