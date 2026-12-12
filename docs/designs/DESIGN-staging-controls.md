---
schema: design/v1
status: Draft
problem: |
  A scheduled `niwa watch --once` pass decides what to stage from the poll,
  the staged records and the staged cap, and nothing else. It has no
  per-workspace setting to stop staging, no ledger of when it staged, no
  record of a staged review's source or draft state to order by, and no
  bulk removal path. Four controls (pause, a priority list, discard by
  source, a rolling staging limit) have to be added to that pass and to
  three new commands without a resident process and without changing the
  staged cap.
upstream: docs/prds/PRD-staging-controls.md
---

# DESIGN: staging controls for scheduled watch passes

## Status

Draft

## Context and Problem Statement

`niwa watch --once` is one pass: it takes the workspace's pass lock, polls
GitHub for pull requests where the developer is a requested reviewer, prunes
staged reviews whose PR closed or whose session is gone, decides what to do
with each PR, and stages or continues reviews. `niwa watch schedule install`
runs the same pass as `niwa watch --once --scheduled` from a systemd user
timer, a crontab block or a launchd agent. Nothing runs between passes
except the session watcher (`niwa observe run`), which only records.

The pass lives in `runWatchPass` (`internal/cli/watch.go`). The order that
matters here is: prune, then a staging budget computed from the staged cap
(`StageBudget`, the smaller of the per-pass bound of three and the room
under `watch_max_staged`, default 5), then the decision from
`internal/watch` (`Decide`, which sorts PRs oldest first by creation time,
then repository and number), then a switch over each decision that stages,
continues or skips. When the budget runs out, the pass prints the cap
message and counts the rest as deferred. The schedule's outcome record
(`watch-status.json`, `PassStatus`) keeps the last pass's `staged` and
`deferred` counts, and `niwa watch schedule status` prints them in text and
in `niwa.watch.schedule.status/v1` JSON, reading local files only.

Each staged review is a `StagedRecord` in the workspace's watch state: its
handle, owner, repository, number, URL, the instance it runs in, the head it
was dispatched against, the Claude Code session id and short id, the reap
key, whether its continuation halted, and a settings digest. A record has no
source, no time it was staged, and no draft flag. Removing one goes through
`discardStagedRecord`, the path a pass uses for a dismissed review: it stops
the Claude Code session (`claude stop`), removes it (`claude rm`, never with
the option that discards unpushed work), runs the workspace's pre-removal
check and the on-reap command, and keeps the PR recorded at the head it was
staged against so the next pass doesn't stage it again.

What the controls need, then, is new state and a few new decision points in
one pass, plus three commands that read or change that state:

- **Pause** needs a per-workspace flag the pass reads before it stages or
  continues anything, a record of what paused passes saw, and a resume that
  reports from that record without a network call (PRD R1 to R7). Pause and
  resume take the pass lock with the 60-second wait the schedule commands
  already use, so a running pass finishes under the old setting.
- **The priority list** needs every staged record to carry what the order is
  computed from: the source, the request's age (for GitHub, the PR's
  creation time) and whether it's a draft, stored when the pass stages or
  continues it, since the list makes no network call (R8 to R11). The order
  is ready before draft, then oldest first, then repository and number, and
  uses no text the PR's author writes.
- **Discard by source** needs a loop over `discardStagedRecord` under the
  pass lock that never forces a removal, reports each failure with its
  reason, and exits non-zero on any (R12 to R18). It lists what it will
  remove and asks at a terminal, with `--yes` for scripts.
- **The staging limit** needs a per-user ledger of when each new staging
  happened, shared by every workspace on the host and updated one pass at a
  time, so the pass can count stagings in the last 24 hours and shrink its
  budget to what the limit has left (R19 to R24a). Continuations aren't
  counted. Held requests are attributed to the limit or to the cap, and the
  outcome record gains a `held_by_limit` count next to `deferred`.

Each of these has to be added without a resident process (R25), without
changing the cap's values or letting more sessions live than it allows
(R26), identically under every driver and in a hand-run pass (R27), by
adding fields only to the status JSON (R28), with state kept in niwa's
per-workspace and per-user directories (R29), and with the source passed
as data so a second source adds an entry rather than a command (R30).

## Decision Drivers

- **No resident process.** Every control acts when a pass or one of the new
  commands runs. A pause that ends at a set time, or a ledger that ages
  itself, would need one, so neither is allowed.
- **The staged cap stays the floor.** `watch_max_staged`, its default of 5
  and the per-pass bound of three keep their meaning. The limit and pause can
  only make a pass stage less, never more.
- **One code path for every driver.** The controls sit inside the pass, so
  systemd, cron, launchd and a hand-run pass all get them without
  driver-specific code.
- **Local reads for every report.** Resume, `niwa watch staged` and
  `niwa watch schedule status` read local files only, so they work offline
  and never block on GitHub.
- **Additive state.** New fields on the staged record and on the outcome
  record have to read back from files written by today's niwa, and today's
  readers have to keep working on files written by the new one.
- **Safe concurrency.** Passes in two workspaces can run at once, and a
  developer can run pause, resume or discard while a scheduled pass holds the
  lock. Per-workspace state is guarded by the existing pass lock; the shared
  ledger needs its own.
- **Testable without live sessions.** Contained review sessions can't run on
  the build host, so every behavior has to be reachable from tests with a
  recorded poll, a stubbed Claude Code, an injectable clock and an
  injectable lock timeout.
- **A second source plugs in.** The source is a value on the record and an
  entry in a registry the commands read, so adding one (Slack threads are the
  next) adds no command or flag, and the shared cap, lock and limit cover it.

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
