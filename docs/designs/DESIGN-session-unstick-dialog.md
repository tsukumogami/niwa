---
schema: design/v1
status: Draft
problem: |
  The observer (`internal/observe`) classes a dispatched session standing on a
  permission prompt or question dialog but is built to act on nothing: its
  package may not import `internal/cli` or `internal/workspace`, and it can't
  start processes. Acting needs the dispatch mode, the hold, person activity,
  kept per-dialog state and retask's stop-and-wake core, all of which live
  outside it, plus a way to keep niwa's own wake from reading as a typed turn
  to shirabe's question guard.
upstream: docs/prds/PRD-session-unstick-dialog.md
---

# DESIGN: session-unstick-dialog

## Status

Draft

## Context and Problem Statement

The observer started by `niwa dispatch` runs one pass every 120 seconds on a
single goroutine (`internal/observe/watcher.go`). Each pass reads the runner's
session listing, job state, transcript tail and liveness, gives every
dispatched session a class, and appends a session line to a private record
under `~/.niwa/observer/record/` when the session's reading changes. Two
classes, `permission prompt` and `question dialog`, carry `would:
unstick-dialog`. Nothing stands behind that word: the package doc and the
import guard (`internal/observe/import_test.go`) keep the observer from
importing `internal/cli`, `internal/workspace` or `internal/watch`, from using
`os/exec` outside its runner, and from sending signals. Facts from those
packages reach it only through function fields on `observe.Config` that
`internal/cli/observe.go` fills in.

The mechanism to move a stuck session exists in `internal/cli`. `retaskCore`
(`internal/cli/retask.go`) takes a worker view and a caller: it checks the
hold (`held-for-person`, `internal/cli/retask_hold.go`), stops a session
waiting on a person without `--interrupt`, re-reads its pending calls after
the stop, writes a decline block naming each call `waiting` or `cut`, wakes it
with `claude --bg --resume <sid> -- <task>` and no flags (flags would start a
copy), verifies the same session is running again, and removes any copy the
runner started. Two callers use it today, the CLI and `niwa watch`
(`retaskCallerWatch`, with a fixed prompt), and the deliverer accepts only
those two kinds. A worst-case retask takes about 110 seconds, close to a whole
pass.

The PRD asks for five things this design has to supply.

First, a decision per session standing on a dialog, made in a fixed order: if
any of the session's mode, wait record, attempt count, last person activity
or dialog age can't be read, record `cant-tell` and do nothing; leave an
`interactive` session (a readable launch record with no mode counts as
interactive) with `interactive`; leave a question dialog on a session holding
a wait record with `held`; leave a session with 3 attempts with
`attempts-used`; leave a session with person activity in the last 30 minutes
with `person-active`; leave a dialog younger than 10 minutes with `too-soon`;
otherwise `act`, or `would-act` when acting is off. Person activity means a
turn a person started after the opening task, or a person's answer to a
dialog, and never a turn niwa delivered. The dialog's age, the attempt count,
the latest attempt time and any pending wake survive observer restarts; the
count resets on person activity, on a clean turn end after an attempt, or 30
minutes after the latest attempt with no dialog seen.

Second, the act itself: retask's existing path with a fixed message, facts
re-read just before the stop and again between the stop and the wake, every
open call declined and nothing approved or answered, the same session id and
options, no copy left running. Only a `delivered` wake is an attempt; every
other retask outcome is `cant-tell` with retask's state word, and a session
stopped without a delivered wake keeps a pending wake that a later pass
finishes, after re-checking mode, wait record and person activity.

Third, a per-host gate: acting stays off until a person turns it on with a
niwa command that refuses unless all four accuracy conditions `niwa observe
summary` reports hold (at least 200 stops, every planted case right, fewer
than 1 in 100 corrected, no more than 1 in 5 can't tell). It stays on across
restarts until turned off.

Fourth, a decision line per deciding pass with the session, class, decision,
reason word, attempt count and outcome, listed in
`docs/guides/session-watcher.md` and held to the code by a test, without
moving the summary's counts.

Fifth, a wake record niwa writes before every wake from every caller (the
observer, `niwa retask`, `niwa watch`), outside the session's instance, that
names the woken turn from structured transcript fields and is documented as a
contract shirabe's question guard can read. Last person activity excludes the
turns it matches. Today a flagless `claude --bg --resume` turn is recorded
exactly like a person's typed later turn, so the guard allows a question in it
and starts its 30-minute "typed recently" window.

Mode, wait record and last person activity are recorded by separate work
running in parallel. This design reads them through an interface and doesn't
build them. Acting also has to wait on the host's accuracy record and on a
shirabe guard change that is out of this repository.

## Decision Drivers

- **No new way to move a session.** Retask's stop, wake-in-place and decline
  is the only mechanism; no forked copies, no resume with different options,
  no hook in launch settings (which `niwa resume` refuses).
- **The observer stays a recorder by construction.** Whatever acts must be
  supplied by `internal/cli`; the import guard must still prove the observer
  can't start processes or signal anything on its own.
- **Never act on doubt.** Every unreadable fact, every refusal and every
  unconfirmed outcome lands on `cant-tell` or leaves the session stopped, never
  on an approval, an answer or a copy.
- **Recording keeps its cadence.** A 110-second retask can't hold up the pass
  that records every other session.
- **The record-only path ships first and is useful alone.** Decisions,
  reasons and the gate must work and be readable before any acting code runs.
- **The parallel facts are an interface, not an assumption.** Until mode,
  wait record and last person activity exist, the rule decides `cant-tell`.
- **The wake record is a cross-repo contract.** shirabe's guard reads it under
  a 4-second watchdog, so it must be cheap to find, stable to parse, and fail
  toward refusing.
- **Restarts don't shorten a wait or lose a count.** Per-session state
  persists in a private store beside the record.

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
