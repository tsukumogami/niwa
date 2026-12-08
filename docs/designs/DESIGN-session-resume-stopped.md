---
schema: design/v1
status: Draft
problem: |
  The observer classes a stopped dispatched session from the listing, the
  job record, the transcript tail and the daemon log, and records whether
  acting work would bring it back, but it can't tell a usage limit's reset
  time, a retryable failed request from one only a person can fix, or a
  host restart from a crash, and nothing acts on its verdict. Bringing a
  session back means choosing between retask's wake in place and resume's
  relaunch, keeping the session's options and id, and sharing the
  dialog-unstick work's gate, limits and record.
upstream: docs/prds/PRD-session-resume-stopped.md
---

# DESIGN: session-resume-stopped

## Status

Draft

## Context and Problem Statement

The observer (`niwa observe run`, package `internal/observe`) runs a pass
every 120 seconds over the sessions that hold a marker in
`~/.niwa/observer/watched/`. For a session with no live process,
`stopped()` in `internal/observe/classify.go` reads, in a fixed order, the
listing row, removal's liveness verdict, the daemon log's last `bg` event
for the job, the transcript tail's turn end, and the row's `state`, and
returns one of the stopped classes: usage limit (`rate-limit-line`),
failed request (`request-error-line`), process died (`settled-crashed`,
`pid-gone`), retired by the runner (`retired-then-done`), stopped on
purpose (`stopped-killed`), or can't tell. Three of those carry
`would: bring-back`, and nothing acts on any of them.

The PRD asks the observer to decide, for each stopped dispatched session on
every pass, whether to bring it back and when, through a fixed ordered
table, and to bring it back only as the same session with the options it
was dispatched with. Several pieces of that are missing today:

- **Cause evidence.** The transcript reader decodes only `type`,
  `isSidechain`, `isApiErrorMessage`, `error` and `message.stop_reason`,
  and folds `server_error`, `invalid_request` and `authentication_failed`
  into one request-error value. The PRD needs those told apart: only a
  server or connection error is retried with a 5, 15, then 45 minute
  backoff; an authentication failure, a refused or rejected request, or an
  unknown error kind is `needs-person` and never brought back. It needs a
  usage limit's reset time, which the runner writes as a structured epoch
  value beside the error and which nothing reads today; the session comes
  back 2 minutes after it, and only when it lies after first seen and no
  more than 8 days out. It needs a host restart told from a crash: a stop
  whose boot time is later than the last pass that saw the session
  working. And it needs a session retired while standing on a dialog kept
  as waiting on a person, though the classifier sets the dialog flag only
  for live rows.
- **Who acts and how.** Two existing paths bring a session back, and each
  refuses the other's case. A session whose job entry the runner still
  lists is `niwa retask`'s: its core wakes a `stoppedWithEntry` worker in
  place with a flagless `claude --bg --resume <id> -- <task>`, and the
  runner re-applies the options it saved for the job. A session whose
  entry or instance is gone is `niwa resume`'s, which relaunches with the
  launch record's flags and may move the session to a new id. Retask
  accepts only the CLI and `niwa watch` callers today; the dialog-unstick
  design adds an `observe` caller. Resume has no in-process caller, and
  when it re-keys a session the observer's marker keeps the old id.
- **Shared gate, limits and record.** The dialog-unstick work defines the
  per-host arm marker, the record-only path (`Config.Unstick` nil), the
  `decision` line kind, the per-session and host stores, and the 3
  attempts, 6 delivered wakes a day and 12 acts an hour limits. The PRD
  requires this feature to use the same switch, line kind and limits, with
  the daily and host limits counting both features' wakes.
- **Facts the unit-lifecycle work will own.** The over mark and the
  handoff record don't exist yet. Until they do, the over fact is
  unreadable, which blocks every act (`over-unreadable`), and a stop on
  purpose with no `niwa stop` record is `cause-unknown`.
- **Start at login.** niwa installs nothing that runs at login today, and
  the session-watcher PRD said so on purpose. The PRD adds an opt-in
  `[global] start_observer_at_login` setting, off by default, that installs
  a per-user login item; with it off, every niwa command's existing
  restart check starts the observer after a reboot.
- **Acceptance without live causes.** A usage limit, a failed request, a
  full context and a host restart can't be produced on demand, so the PRD
  asks for recorded stops: captured structured inputs, with message text
  removed, replayed through the same classification and decision code at a
  clock the replay sets, never counted toward a host's accuracy record.

The observer's import guard forbids `internal/observe` from importing
`internal/cli`, `internal/workspace` or `internal/watch`, and its runner may
exec only the listing and `claude --version`. Every act therefore has to
reach retask and resume through a function the CLI layer puts in
`observe.Config`, the way the dialog-unstick design's `Config.Unstick`
does.

## Decision Drivers

- **Never act on a guess.** An unreadable fact, unreadable cause evidence,
  or a cause the observer can't establish gives `cant-tell` and no act
  (PRD R2, R12). The design must make "unreadable" a value every reader
  returns, not a zero value that reads as "not held" or "not over".
- **Same session, same options, no copy.** A bring-back continues the
  session through retask's wake in place or resume's relaunch, never
  `--fork-session`, and never with an option that differs from the launch
  record (PRD R13). A drift or a copy is a `cant-tell` outcome, not a
  retry.
- **One gate, one record, shared limits with the dialog work.** The
  switch, the `decision` line kind, the act queue and the daily and host
  counters must be the same objects the dialog-unstick design builds, so
  that "6 wakes a day" and "12 acts an hour" hold across both features
  (PRD R5 orders 7 and 8, R18, R21).
- **Record-only before acting.** Every commit before the acting step
  leaves a build that records and can't wake or resume anything (PRD R19).
- **Restart-safe waits.** Backoffs, reset waits, attempt counts and the
  last recorded decision survive the observer's own restarts, and a
  restart can only lengthen a wait (PRD R3).
- **No text read or written.** Causes come from structured fields only; no
  line carries message text, error text or model-written text (PRD R6,
  R23).
- **Observer boundaries hold.** No new import of `internal/cli` from
  `internal/observe`, no new exec in the observer, and a pass cost of at
  most 50 ms for 50 sessions with nothing to act on (PRD R30).
- **Testable without real limits or reboots.** The fake runner, a test
  boot time and recorded stops cover every cause, and the replay path is
  the production path, not a copy of it (PRD R26).
- **Low cost to reach the dialog work's state.** The dialog-unstick work
  isn't merged yet. This design should extend its objects where they
  exist and name the minimum it needs from them where they don't, so the
  two can land in either order.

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
