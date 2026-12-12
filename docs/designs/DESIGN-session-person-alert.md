---
schema: design/v1
status: Draft
problem: |
  niwa's session watcher (`niwa observe run`) already classes a dispatched
  session as waiting on a permission prompt or a question dialog, but it
  only writes that to a record on the host, reads only sessions that carry a
  dispatch marker, and exits when the last marker goes. Nothing leaves the
  host, so a person away from it learns of a stalled session only by coming
  back. The watcher needs an outbound alert path, a way to see undispatched
  sessions through its one classifier, per-wait alert state that survives a
  restart, and a reason to keep running when no dispatched session exists.
upstream: docs/prds/PRD-session-person-alert.md
---

# DESIGN: Session person alert

## Status

Draft

## Context and Problem Statement

The watcher lives in `internal/observe`. Each pass, every 2 minutes
(`DefaultInterval`), it reads the runner's listing (`claude agents --json
--all`), keeps only rows whose session has a dispatch marker under
`~/.niwa/observer/watched/`, and classes each from the listing, the job's
`state.json`, the transcript tail and the daemon log. It writes a session
line to its record when a row's class, reason or deciding values change.
Two of its classes mean a person has to act: "waiting on a permission
prompt" (confirmed across two passes from a pending tool call in the
transcript) and "waiting on a question dialog" (read from the listing's
state word alone). An armed host can act on dispatched sessions through
retask; that path is out of scope here and must stay as it is.

The PRD asks for four things the watcher can't do today.

First, it has to see sessions niwa didn't dispatch. The session-watcher
accuracy work removed them from the record on purpose, so this design
reverses that for hosts with an alert route: the listing row of an
undispatched session is classed by the same code path, with the transcript
path built from the row's own working directory, and its line is written
with `watched: false`. These lines never reach the acting path, never count
in `niwa observe summary`, and are written only while the listing shows a
live process for the session (PRD R1, R3, R4, R5).

Second, it has to send something off the host. niwa has no notification
code today; its only outbound HTTP is to GitHub, the vault provider and the
snapshot writer. The alert has to reach a person away from the host as a
phone push, depend on nothing inside the waiting session, and need no
credential niwa would have to create (R14, R15, R17). Delivery must never
hold a pass more than 10 seconds in total (R22), and a broken route must
change nothing but a log line per kind of fault (R18).

Third, it has to remember each open wait: its identity (session, class and,
for a readable permission prompt, the pending call's id), the time of its
first alert and whether any alert was accepted, so that a restart neither
repeats a first alert nor drops the repeat clock, and so a clear sends one
cleared message only when an alert went out (R8 to R13). None of the
session's text may be kept (R7, R13).

Fourth, it has to run when no dispatched session exists. Today the
watcher's start and exit both hinge on markers: `WatcherNeeded` and
`HasMarkers` in `lifecycle.go`, `leave()` in `watcher.go`, and the restart
check every niwa command makes. A configured route has to count as a reason
to run, while a host with no route keeps exactly today's behavior and the
restart check's cost of one directory read (R16, R20, R21, R23).

The alert's text also needs care. The label comes from the listing's launch
name or working directory; the detail is the pending call's tool and input,
or the question. That text is shaped by the session, so it is stripped of
control characters, has secret-shaped values replaced, is cut to fixed
lengths, and never reaches the record or the log (R6, R7).

## Decision Drivers

- **One classifier.** The manager's decision and PRD R3: undispatched rows go
  through the classifier dispatched rows use, with no new class.
- **The acting path stays as it is.** No change may let the watcher stop,
  wake or retask an undispatched session, and a dispatched session's
  decision lines must be identical with or without a route (R5).
- **No credential niwa creates.** A route needing a secret reads it from a
  place the operator put it, and the design names any such secret as a
  dependency (R17).
- **Reaches a phone away from the host** with nothing running in the waiting
  session (R14, R15).
- **Bounded pass time.** Sends happen under a total 10-second budget per pass,
  so a hung route can't stall classification (R22).
- **Off means today.** With no route configured, the watcher's start, exit,
  record, outbound traffic and restart-check cost are unchanged (R16, R23).
- **No session text at rest.** Neither the record, the log nor the kept wait
  state holds the command, question or label (R7, R13).
- **Package boundaries.** `internal/observe` may not import `internal/cli`,
  `workspace` or `guardrail` (its import test); anything those packages own
  reaches the watcher as a function on its `Config`, as `Unstick` and `Facts`
  do today.
- **Small surface.** One route type the guide documents, with room for a
  second without reshaping the code.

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
