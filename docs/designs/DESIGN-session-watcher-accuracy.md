---
schema: design/v1
status: Draft
problem: |
  The observer's pass (`internal/observe`) classifies each marked session from
  the runner's listing row alone when that row says permission prompt, treats
  a job state of blocked as a hold for a person, learns of sessions only from
  markers a dispatch writes, reads every undispatched session on the host,
  and needs a process listing to let any session go. Each of those has to
  change inside the observe package's import and exec guards, without making
  the restart check that every niwa command runs any slower.
upstream: docs/prds/PRD-session-watcher-accuracy.md
---

# DESIGN: session-watcher-accuracy

## Status

Draft

## Context and Problem Statement

The observer is `niwa observe run`, a long-lived process whose loop lives in
`internal/observe/watcher.go`. Each pass reads the markers in
`~/.niwa/observer/watched/`, takes the runner's agent listing once, builds a
`Snapshot` per marked session, and hands it to `Classify` in
`internal/observe/classify.go`, which returns a class, a reason and the
waiting-on-a-person flag. The pass writes a line per changed session and one
pass line, removes the markers of finished and gone sessions, and the
observer exits after a pass that leaves no marker. The observe package may
not import niwa's workspace, config or removal packages (an import guard
test pins this), and the runner package may start only the programs on its
exec allowlist. Anything that needs those packages is supplied by package
`cli` through a function field on `observe.Config`, the way `Trees` supplies
removal's process-listing verdicts today.

Five behaviours have to change.

**A permission-prompt row is believed on its own.** `running()` classes a live
row whose waiting-for text is "permission prompt" as waiting on a permission
prompt, and `waitsOnPerson` sets the flag from that text. The PRD asks that
such a row be checked against the transcript: a pending tool call (a tool call
in the transcript's main chain with no result yet) and transcript growth (the
transcript larger than at the previous pass). Both present means the session
is working and is not flagged; no growth means a real prompt, flagged; growth
with no pending call, an unreadable transcript, or no earlier size to compare
against means can't tell, each with its own reason. To make the first pass
after a session reaches a prompt decidable, the observer has to record every
watched session's transcript size on every pass, not only on prompt rows. The
transcript is read today only for stopped sessions, through
`Config.Transcript`; `sources.ReadPendingCalls` already finds pending calls
but only the retask guard calls it.

**A blocked job state flags a person.** `sources.blockValue` folds three
different things into `JobBlockBlocked`: a `block` object, a `state` of
`blocked`, and a `tempo` of `blocked`; `JobBlock.Waits()` then treats any of
them, or a non-empty `needs`, as a hold. After a refused in-turn question the
runner leaves `state` or `tempo` at `blocked` with nothing pending, and the
session is flagged. The PRD's R2 sets the flag only for a `needsAsk` object, a
`block` object, a non-empty `needs`, or a listing row whose waiting-for text
names a question dialog or a permission prompt (the last subject to R1). A
`blocked` state alone sets nothing, and the session keeps its row's class.
R3 asks that a `needsAsk` object flag the session on the first pass that reads
it, which today happens only for idle rows, since `Ask` is read only when
`NeedsAsk(rows)` holds.

**Only markers bring a session in.** A marker is written only by
`handToObserver` in `internal/cli/spawn_detached.go`, at dispatch. A session
dispatched by an older niwa, or whose hand-over failed, never gets one. Every
field a marker holds can be rebuilt from the session mapping `niwa dispatch`
writes under `<workspace root>/.niwa/sessions/` (origin `dispatch`), and the
registered workspace roots come from the global config's registry. The PRD's
R4 asks the observer, when it starts, to watch every live dispatched session
in every registered workspace, where live means the mapping's instance
directory exists and the runner's listing holds a row for its session. A
mapping that doesn't parse is skipped and logged once, a workspace missing
from its registered root is skipped, a marker with no mapping is watched as
today, and each session appears in the record exactly once per pass while it
is live. R12 bounds the cost: local files only, no new program, no network,
and only at start, so the restart check (a marker read in every niwa command,
budgeted at 50 ms by the session-watcher PRD's R4) stays as it is.

**Undispatched sessions are recorded.** `readOthers`, `seedOthers`, the
`others` map, `Snapshot.Unwatched`, `unwatched()` and the classes "waiting on
a person" and "not waiting on a person" exist only to record sessions niwa
didn't dispatch (the session-watcher PRD's R8a). R5 and R6 remove that path:
the observer writes no line for any session without a marker, whatever its
mapping's origin, including review sessions `niwa watch` starts. A marker is
proof of dispatch, since only `niwa dispatch` writes one. Every dispatched
session stays in scope until it is recorded finished or gone; a can't-tell
pass doesn't drop it.

**No process listing, no exit.** Finished and gone both need removal's tree
verdict to read quiet, and `readTree` returns unreadable whenever the process
listing failed (issue #660: `lsof` hidden by a `PATH` without `/usr/sbin`).
R7 lets a session go without a listing when its instance directory no longer
exists and the runner's listing holds no live row for it: it is recorded gone
on the first pass that finds the directory missing, its marker is removed,
and the observer exits after the pass that leaves no dispatched session. If
the runner's listing can't be read either, the session reads can't tell. R8
asks that a process-listing failure be logged once per failure kind (program
missing, permission denied, exited with an error) per observer lifetime,
where today the watcher only sees "unreadable" and the session-listing
failure is logged on every pass.

Two more requirements shape the work without adding code paths. R9 has the
session-watcher PRD, design and guide say all of the above and call
`niwa observe run` "the observer" in the prose this work touches. R10 has
step 7 of the session-watcher plan restated to dispatched sessions, then
every item under steps 4 to 7 ticked only with a named, passing test, step 8
left open. R11 keeps the observer observe-only, with the import and exec
guards unchanged; R13 needs R1 to R8 on macOS and Linux; R14 needs
`go test ./...` and the session-watcher functional scenarios to pass, changed
only where they asserted the undispatched-session record.

## Decision Drivers

- **Observe-only and the guards (R11).** No new import of workspace, config
  or removal into `internal/observe`; no new program on the exec allowlist;
  nothing written to a session's instance.
- **Restart check unchanged (R12).** The fill-in must not run in the per-command
  restart check, and must read only local files.
- **Honest over confident (R1, R7).** Where the sources disagree or can't be
  read, the reading is can't tell with a reason, never a guessed class.
- **One pass, one listing.** A pass already takes at most one runner listing
  and one process listing; the new reads (transcript size, pending calls,
  instance directory) must not add a listing per session.
- **Testability through `Config`.** Every new input reaches the watcher
  through a `Config` field or the snapshot, so watcher tests can plant it as
  they plant `Trees` and `Transcript` today.
- **Platforms (R13).** File-size reads and directory checks only; nothing
  specific to Linux or macOS.
- **Small blast radius.** Prefer changing the snapshot and `Classify` over
  restructuring the pass, and remove the undispatched path whole rather than
  leaving it switched off.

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
