---
schema: design/v1
status: Draft
problem: |
  niwa needs a long-lived, host-level process that observes every session it
  dispatched, classifies stopped ones from what the runner exposes, says
  "can't tell" when it can't, and records every pass for people to judge,
  while acting on nothing and never keeping a unit from removal. niwa has no
  such process today: every command is short-lived, the one reader of runner
  state reads a single file, and removal's finished-or-gone test isn't
  exposed for another caller.
upstream: docs/prds/PRD-session-watcher.md
---

# DESIGN: session-watcher

## Status

Draft

## Context and Problem Statement

niwa is a set of short-lived commands. Each one reads workspace config and
on-disk records, does its work and exits; the opportunistic removal pass runs
inside `create`, `dispatch` and `watch` and nowhere else. The keep-alive
design made that a stated rule, staying daemon-free so niwa never carries a
long-lived per-session supervisor. The PRD asks for the first long-lived niwa
process: one per host, observing only. This design supersedes the
daemon-free decision for the watcher alone. The removal pass still runs
inside niwa commands, and nothing else becomes resident.

What the code offers today:

- `claude agents --json --all` is already read by `realListClaudeSessions`
  (`internal/cli/destroy_session.go`), which decodes only id, session id,
  cwd, pid and status. On the runner release in use (2.1.332) the call takes
  under a tenth of a second for 87 rows. Its rows carry `state` (done,
  stopped, working, blocked), a `status` (busy, idle, waiting) only while a
  process lives, and `waitingFor` only while a dialog stands. The row `id`
  names the job directory under `~/.claude/jobs/`; the `sessionId` doesn't.
- Job files `state.json` and `timeline.jsonl` exist for every row.
  `state.json` isn't a stable interface and lags turn boundaries. The
  runner's daemon log is the only place a deliberate stop (`settled` after
  a kill) differs from an idle retirement (`retire`, then `settled`).
- `watch.ClassifySessionActivity` (`internal/watch/continuation.go`) reads
  only `state.json` and maps every blocked state to "attached".
- Removal's rule (`internal/removal/rule.go`) takes a caller-supplied
  liveness verdict. The code that produces it (`sessionState`,
  `rereadLiveness`, `instanceHasLiveJob`, `instanceHasRecordedSession`) and
  the process-tree check (`checkLiveness`, using `Env.ListProcesses`) are
  unexported in package `cli` and `removal`. Nothing answers "is this unit
  finished or gone" for another caller.
- Things that make removal keep a unit, and so must never come from the
  watcher: a process whose working directory is inside the instance; a file
  inside the instance opened between removal's two process listings; the
  instance lock `~/.niwa/locks/i-<hash>.lock`; any unknown entry in the
  instance's `.niwa/`; an extra file in a job directory.
- Host-level state lives under `~/.niwa/` (`internal/hostdir`): per-workspace
  `w-<hash>/` directories and `~/.niwa/locks/`. Locks are `flock` based
  (`internal/filelock`) and never unlinked. The one fully detached spawn,
  `startDetachedWorker`, uses `Setsid` and `Process.Release`.
- Every command passes through `rootPersistentPreRun` (`internal/cli/root.go`);
  `worktree` overrides it and calls it explicitly.
- Dispatched sessions are recorded per workspace root in
  `.niwa/sessions/<sessionId>.json` with `origin=dispatch`; workspaces are
  listed in the `[registry]` of `~/.config/niwa/config.toml`. There's no
  host-wide session index.
- `niwa watch` is taken by the pull-request review stager.

## Decision Drivers

- Acts on nothing (PRD R20-R22), and that has to hold by construction, not
  by care: a reviewer should be able to see why the watcher can't act.
- Finished or gone comes only from removal's own test, reached through niwa's
  code, never copied and never through the koto call beneath it (R12).
- The watcher never keeps a unit: its working directory, open files, locks
  and children stay outside every instance and job directory (R14, R22).
- One per host under racing starts, and nothing a dead watcher left behind
  blocks the next one (R2).
- The every-command check is cheap: local files only, under 50 ms with 100
  sessions, no subprocess (R4).
- Nothing installed (R5); works on macOS and Linux (R27).
- Can't tell over a wrong class, everywhere a source is missing, stale,
  unknown or unreadable (R10, R11, R28).
- The record is plain text a person can grep, bounded at 64 MiB, and
  supports corrections and planted cases without being edited (R15-R19).
- Classes line up with the four koto-derived states without either side
  depending on the other (R23, R24).
- Runner surfaces change often; the classifier must be testable against
  captured snapshots without a live runner.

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
