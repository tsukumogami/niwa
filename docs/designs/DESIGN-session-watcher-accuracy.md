---
schema: design/v1
status: Proposed
problem: |
  The observer's pass (`internal/observe`) classifies each marked session from
  the runner's listing row alone when that row says permission prompt, treats
  a job state of blocked as a hold for a person, learns of sessions only from
  markers a dispatch writes, reads every undispatched session on the host,
  and needs a process listing to let any session go. Each of those has to
  change inside the observe package's import and exec guards, without making
  the restart check that every niwa command runs any slower.
decision: |
  At start the observer asks package `cli`, through a new `Config.FillIn`
  reader, for every live dispatched session in every registered workspace and
  writes a marker for each that has none, so the pass still works from
  markers alone. Each pass also records every live session's transcript size
  and, for a permission-prompt row, its pending tool calls, and reads the job
  state's hold split into a block record, a stated need and a blocked state
  word; `Classify` uses them so a working session isn't flagged, a blocked
  word alone flags nobody, and real prompts and questions still are. A tree
  reading gains an instance-gone fact and a listing-failure kind, so a session
  whose instance directory is gone can be let go without a process listing,
  and each failure kind is logged once. The undispatched-session path and its
  two classes are removed.
rationale: |
  Every change rides on structures the observer already has: function fields
  on `Config` keep the import and exec guards intact, markers stay the one
  source of what is watched (so dedupe, removal and the restart check need no
  change), and `Classify` stays a pure function of the snapshot, testable by
  planting inputs. Transcript facts were chosen over job-state timestamps or
  freshness windows because they need no elapsed-time threshold; reading a gone
  instance's tree as quiet keeps every other check in force rather than adding
  a shortcut to gone; and removing the undispatched path whole leaves no dead
  classes or way back to reading a person's own sessions.
upstream: docs/prds/PRD-session-watcher-accuracy.md
decision_provenance: inline-resolved
---

# DESIGN: session-watcher-accuracy

## Status

Proposed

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
after a session reaches a prompt decidable, the observer has to record the
transcript size of every watched session with a live row on every pass, not
only on prompt rows. The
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

### Decision 1: Telling a working session from a real permission prompt

Resolved inline.

The runner's listing sometimes reports a session at a permission prompt while
it is running a tool call, and the observer flags it. The PRD's R1 decides
such a row from two transcript facts, a pending tool call and transcript
growth since the previous pass, and its table gives each combination a class.
R3 rules out any elapsed-time test, and the first pass after a session reaches
a prompt has to be decidable.

Key assumptions:

- `Config.Transcript` names the transcript of every marked session (it does
  today, through `sessionattach.TranscriptPath`).
- A session waiting at a permission prompt doesn't append to its transcript.

#### Chosen: Size every pass, pending calls on prompt rows, decided in `Classify`

The watcher keeps a map of each watched session's last transcript size. Every
pass stats the transcript of every marked session whose row is live and
compares it with the map, giving a growth value: grew, same, first (no earlier
size) or unreadable. For a row whose waiting-for text is "permission prompt",
the pass also calls `sources.ReadPendingCalls` on the same path, giving a
pending value: yes, no or unreadable. Both go on the `Snapshot`, and
`running()` applies R1's table, which this design takes as written from the
PRD: pending yes and growth grew is working, unflagged; growth same is waiting
on a permission prompt, flagged; growth grew with pending no is can't tell
(listing and transcript disagree); pending or growth unreadable is can't tell
(transcript unreadable); growth first is can't tell (no earlier transcript
size). The last two take precedence. The size map moves only when the pass is
recorded, as `last` does, so a failed write doesn't eat a comparison, and a
session's entry is dropped when its marker is removed.

#### Alternatives Considered

**The job state's `inFlight` or `updatedAt` as the working signal.** The job
state lags the transcript, and the PRD defines working in terms of the
transcript. Rejected.

**Transcript modification time against a freshness window.** Needs a threshold,
which is the elapsed-time test R3 forbids. Rejected.

**Reading the transcript only on prompt rows.** The first prompt pass after a
session has been working would have no earlier size and read can't tell, one
pass later than the PRD allows. Rejected.

### Decision 2: Splitting the job state's hold

Resolved inline.

`sources.blockValue` folds a `block` object, a `state` of `blocked` and a
`tempo` of `blocked` into one value, `JobBlockBlocked`, and `Waits()` treats
it as a hold for a person. R2 keeps the flag for a `needsAsk` object, a
`block` object, a non-empty `needs`, and a question-dialog or real
permission-prompt row, and drops it for a `blocked` state or tempo alone. R3
wants a `needsAsk` object flagged on the first pass, whatever the row's
status.

Key assumptions:

- The record's `job_block` value is read by people and by the guide's
  generated table, so adding a value breaks no consumer.

#### Chosen: Two values where there was one, and `Ask` read for every live row

`JobBlockBlocked` becomes `JobBlockRecord` (a `block` object) and
`JobBlockStateBlocked` (`state` or `tempo` reads `blocked`, with no block
object and empty `needs`). `blockValue` checks the block object first, then
`needs`, then the state words, so a real hold is never hidden behind the state
word. `Waits()` returns true for `JobBlockRecord` and `JobBlockNeeds` only. The
pass sets `Snapshot.Ask` for every live row from the same state.json read it
already makes, and the flag becomes: `Ask` is asked, or `Job.Waits()`, or the
row names a question dialog, or the row names a permission prompt and R1
classes it waiting on a permission prompt.

#### Alternatives Considered

**Filter in `waitsOnPerson` by re-reading state.json.** Two readers of one file
can disagree between reads. Rejected.

**Drop `state` and `tempo` from `blockValue` entirely.** The record would stop
showing why a blocked-looking session wasn't flagged. Rejected.

### Decision 3: Filling in dispatched sessions at start

Resolved inline.

R4 asks the observer, when it starts, to watch every live dispatched session
in every registered workspace. The import guard keeps the workspace and config
packages out of `internal/observe`, and R12 keeps the work out of the
per-command restart check.

Key assumptions:

- A mapping carries the session id, instance path and creation time. The
  dispatch id comes from the workspace's lineage entry for the session
  (`workspace.ListLineageEntries`); when no entry names the session the marker
  carries the fixed bare name `fill-in`, since the watcher reads the dispatch
  id only to validate it.
- The registry read is a local file read.

#### Chosen: A `Config.FillIn` reader from `cli` that returns markers, written once at start

`observe.Config` gains
`FillIn func(ctx context.Context, listing runner.Listing) ([]Marker, []error)`.
`Run` calls it once, after it holds the lifetime lock and before its first
pass, with one runner listing; when that listing can't be read, `Run` skips
the fill-in, logs it once, and the restarted observer's next start tries
again. Package `cli` supplies it: it lists the
registered workspaces, skips a root that no longer exists, reads each root's
`.niwa/sessions/` mappings, keeps those with origin `dispatch` whose instance
directory exists and whose session the listing holds a row for, and returns
each as a `Marker`: `SessionID` from the mapping's session id, `Instance`
from its instance path, `WorkspaceRoot` from the registered root,
`DispatchedAt` from its creation time, and `DispatchID` from the lineage
entry (or `fill-in`). An instance path outside its workspace root is
skipped. A mapping that doesn't parse comes back as an error naming the file
and the kind of fault, never its content. The start-up reads run under a
short context deadline, so a registered root on a hung mount can't stall the
observer. `Run`
writes each returned marker with `WriteMarker` unless a marker for that
session id already exists, and logs each error once. From the first pass on,
the pass is unchanged: everything it watches is a marker.

#### Alternatives Considered

**Hold filled-in sessions in memory and merge them into each pass.** Two
sources to dedupe on every pass, marker removal no longer covers them, and the
per-command restart check can't see them after the observer is killed.
Rejected.

**Fill in during the per-command restart check.** Scanning every registered
workspace on every niwa command breaks the 50 ms budget R12 keeps. Rejected.

**Scan only the workspace the observer was started from.** Misses hosts with
more than one registered workspace (R4). Rejected.

### Decision 4: Letting a session go without a process listing

Resolved inline.

Finished and gone need removal's tree verdict to read quiet, and `readTree`
reads unreadable whenever the process listing failed, so on a host where
`lsof` can't be found (#660) nothing is ever let go. R7 allows a session to go
when its instance directory no longer exists and the runner's listing holds no
live row for it. R8 wants one log line per failure kind per observer lifetime.

Key assumptions:

- Removal's liveness verdict is file-based and reads gone for a destroyed
  instance the runner no longer lists live.
- A live row for a session whose instance is gone stays can't tell, as the
  PRD's known limitations accept.

#### Chosen: An instance-gone fact on the tree reading, read as quiet

`TreeReading` gains `InstanceGone bool` and `ListFailure string`. The cli
`Trees` supplier sets `InstanceGone` when `os.Lstat` on the instance path
reports it doesn't exist, and maps a process-listing error to a kind:
`missing` (the program can't be found), `denied` (permission) or `failed`
(anything else). In `Classify`, an unreadable tree is read as quiet when
`InstanceGone` is set and the session has no live row (a row with a pid and
a status, as `live()` defines it; a stopped row is not live); every check
after that
(liveness, daemon log, transcript end) still runs. The watcher keeps a set of
kinds it has logged and writes each new kind once; the session-listing failure
line, logged on every pass today, goes under the same rule.

#### Alternatives Considered

**Class gone directly on a missing directory.** Skips the liveness check and
would let go of a session the runner still lists live, against R7. Rejected.

**Run `lsof` from a fixed path such as `/usr/sbin/lsof`.** Adds a path to the
exec allowlist and still fails where the program isn't installed; it treats
#660's cause on one kind of host rather than its effect on all. It can be a
separate change. Rejected here.

### Decision 5: Removing the undispatched-session path

Resolved inline.

R5 and R6 stop the observer recording sessions niwa didn't dispatch. The code
that records them (`readOthers`, `seedOthers`, `Watcher.others`,
`Snapshot.Unwatched`, `unwatched()`, the two classes and their reasons) could
be switched off or removed.

#### Chosen: Remove it whole

The path, its two classes ("waiting on a person", "not waiting on a person"),
their reasons and their tests are deleted, and the guide's generated tables
are regenerated. A line in the record always means a marked, dispatched
session.

#### Alternatives Considered

**Keep the code behind a switch that defaults off.** Leaves dead code, two
classes in the table that never appear, and a way back to reading a person's
own sessions. Rejected.

## Decision Outcome

The five decisions change four places, and the pass keeps its shape. At start,
`Run` takes the lock, asks `cli` for the live dispatched sessions, and writes
a marker for each one that has none (Decision 3), so the rest of the
observer still works from markers alone and the restart check that every
command runs needs no change. Each pass then reads, beside what it reads
today, each marked session's transcript size and, for a permission-prompt row,
its pending tool calls (Decision 1), and the job state's split hold and open
question for every live row (Decision 2). `Classify` decides with those facts:
a working session at a reported prompt reads working, a blocked state alone
flags nobody, and real prompts and questions are still flagged on the first
pass that can decide them. When the process listing fails, a session whose
instance directory is gone and that the runner no longer lists live reads a
quiet tree, so it can be classed gone and its marker removed, and the observer
exits after the last one, each failure kind logged once (Decision 4). The
undispatched path is gone (Decision 5), so every record line is a dispatched
session.

The parts are independent enough to land in one pull request in a few
commits: none changes another's inputs, and each has its own planted tests.

## Solution Architecture

### Overview

The observer stays a loop of passes over marked sessions. Three new inputs
reach the pass (transcript size, pending calls, instance-gone with a listing
failure kind), one input changes meaning (the job state's hold), one start-up
step writes markers for sessions that lack them, and one path is removed.

### Components

- `internal/observe/watcher.go`
  - `Config.FillIn` (new): start-up reader supplied by `cli`.
  - `Run`: after the lock, takes one listing, calls `FillIn`, writes missing
    markers with `WriteMarker`, logs errors once. Drops `seedOthers`.
  - `Watcher`: adds `sizes map[string]int64` and `loggedKinds map[string]bool`;
    drops `others`.
  - `Pass`: for every marker with a live row, stats the transcript into a
    growth value; for a permission-prompt row, reads pending calls; reads
    `Ask` for every live row; logs a tree reading's `ListFailure` and the
    session-listing failure once per kind; moves `sizes` with `last` after a
    recorded pass, dropping a session's size when its marker is removed.
    Drops `readOthers` and the others loop.
- `internal/observe/classify.go`
  - `Snapshot`: adds `Growth` and `Pending`; drops `Unwatched`.
  - `TreeReading`: adds `InstanceGone` and `ListFailure`.
  - `running()`: the R1 table for a "permission prompt" row.
  - `waitsOnPerson`: the R2 rule.
  - `noRow()` and `stopped()`: an unreadable tree with `InstanceGone` and no
    live row reads as quiet.
  - `unwatched()`: removed.
- `internal/observe/classes.go`, `reasons.go`: remove the two undispatched
  classes and their reasons; add reasons for "listing and transcript
  disagree" and "no earlier transcript size", reuse
  `ReasonTranscriptUnreadable` for an unreadable prompt-row transcript, and
  add a reason for a gone instance read without a listing.
- `internal/observe/sources/jobstate.go`: `JobBlockRecord` and
  `JobBlockStateBlocked` replace `JobBlockBlocked`; `blockValue` order;
  `Waits()`.
- `internal/cli/observe.go`
  - `observerFillIn(home)` (new): registry, mappings, lineage entries,
    instance check, listing match.
  - `observerTrees`: sets `InstanceGone` and `ListFailure`.
- Documents: `docs/prds/PRD-session-watcher.md` (R8a rewritten to dispatched
  sessions only, fill-in, the R1 and R2 rules, exit without a listing),
  `docs/designs/DESIGN-session-watcher.md` (the same, and the backfill it
  promised now pointing at `FillIn`), `docs/guides/session-watcher.md` (the
  same, regenerated tables), and `docs/plans/PLAN-session-watcher.md` (step 7
  restated, steps 4 to 7 ticked with named tests, step 8 open).

### Key Interfaces

```go
// observe.Config
FillIn func(ctx context.Context, listing runner.Listing) ([]Marker, []error)

// observe.TreeReading
InstanceGone bool   // the instance directory does not exist
ListFailure  string // "", "missing", "denied" or "failed"

// observe.Snapshot
Growth  Growth  // "", grew, same, first, unreadable
Pending Pending // "", yes, no, unreadable

// sources.JobBlock
JobBlockRecord       JobBlock = "block"
JobBlockStateBlocked JobBlock = "state-blocked"
```

The record's session line keeps its fields; `job_block` can carry the two new
values, and the line's `watched` field is always true now.

### Data Flow

1. A niwa command or dispatch starts the observer when a marker exists (the
   restart check, unchanged).
2. `Run` takes the lifetime lock, lists the runner once, calls `FillIn`, and
   writes a marker for each returned session that has none.
3. Each pass reads markers, lists the runner, and per marker: a live row means
   job state (hold and `Ask`), transcript size, and pending calls on a prompt
   row; no live row means a tree query, which `cli` answers with removal's
   reading plus `InstanceGone` and `ListFailure`.
4. `Classify` returns class, reason and flag per session; the pass writes
   changed lines and the pass line, then moves `last` and `sizes`.
5. Finished and gone markers are removed; with none left, the observer writes
   its final pass and exits.

## Implementation Approach

### Phase 1: The false-wait rules

Split the job state's hold, read `Ask` for every live row, add transcript size
and pending calls to the snapshot, and apply R1 and R2 in `Classify`. Planted
tests for every R1 row, the working-then-prompt case, each R2 trigger and the
blocked-alone case.

Deliverables:

- `internal/observe/sources/jobstate.go` and its tests
- `internal/observe/classify.go`, `watcher.go`, `reasons.go` and their tests

### Phase 2: Only dispatched sessions

Remove the undispatched path and its classes, update the tests and functional
scenarios that asserted it, and regenerate the guide's tables.

Deliverables:

- `internal/observe/watcher.go`, `classify.go`, `classes.go`, `reasons.go`
- `internal/observe/watcher_person_test.go`, `classes_test.go`,
  `summary_test.go`, `lifecycle_test.go`
- `test/functional/features/session-watcher-*.feature` where they assert it

### Phase 3: Fill-in at start

Add `Config.FillIn`, call it from `Run`, and implement `observerFillIn` in
`cli`. Tests: two registered workspaces with live dispatched mappings and no
markers; one with a marker already; a removed instance; a session the listing
doesn't hold; an unparsable mapping; a missing workspace root; another origin;
and a check that no program is started and no other niwa command reads a
mapping.

Deliverables:

- `internal/observe/watcher.go` and tests
- `internal/cli/observe.go` and tests

### Phase 4: Exit without a process listing

Add `InstanceGone` and `ListFailure`, read a gone instance's unreadable tree
as quiet, and log failure kinds once. Tests for the two-session exit, a
present directory, a directory gone with the runner still listing the session,
both listings failing, and the once-per-kind log lines including a restart.

Deliverables:

- `internal/observe/classify.go`, `watcher.go` and tests
- `internal/cli/observe.go` and tests

### Phase 5: Documents and the plan checklist

Update the session-watcher PRD, design and guide; restate step 7 of the plan
and tick steps 4 to 7 with named tests.

Deliverables:

- `docs/prds/PRD-session-watcher.md`, `docs/designs/DESIGN-session-watcher.md`,
  `docs/guides/session-watcher.md`, `docs/plans/PLAN-session-watcher.md`

## Security Considerations

**Permissions.** The observer stays observe-only and gains no permission. It
reads local files the user owns, writes markers only in its own private
directory (`~/.niwa/observer/watched/`, checked as today), starts no new
program and makes no network call. The import guard and the runner's exec
allowlist are unchanged, and their tests pin that. Nothing is written to a
session's instance, no input is sent to a session, and no process is
signalled.

**Inputs from other code.** The new reads (session mappings, lineage entries,
the workspace registry, transcript sizes and pending tool calls) come from
files other niwa and runner code write. A filled-in marker passes the same
validation a dispatch's marker does (bare-name ids, absolute and clean paths)
before it is written. The transcript path is derived as today, through
`sessionattach.TranscriptPath`, not taken from the mapping. Pending calls come
from a tail read bounded at 64 KiB (`sources.TailBytes`). A filled-in
marker's instance path must sit under its registered workspace root, or it is
skipped. A mapping that doesn't parse is skipped and logged once, naming the
file and the fault's kind, never its content. Start-up reads run under a
short deadline, so a hung mount can't stall the observer. No dependency is added and nothing is downloaded.

**Data exposure.** The record carries less than before: sessions niwa didn't
dispatch, including a person's own interactive sessions, are no longer read
into it. The new reads keep only a size and a pending yes or no; no
transcript, question or need text reaches the record or the log, and log lines
name a failure kind, not file contents.

**Residual risk.** A corrupted or hand-edited mapping can at worst add a
marker for a session, which is then classed and let go like any other. It
cannot make the observer act on a session. An instance directory that is
missing only for a while (an unmounted volume) with no live runner row is
recorded gone and its marker removed, so the record loses that session; no
session is affected.

## Consequences

### Positive

- A flagged dispatched session is one a person needs to answer, so later work
  can act on the flag.
- Sessions dispatched before the observer started, or by an older niwa, are in
  the record from the observer's first pass.
- The record holds only dispatched work; a person's own sessions are never
  read into it.
- The observer exits on hosts without a usable process listing, and says once
  why it couldn't list processes.

### Negative

- A session at a permission prompt when the observer starts reads can't tell
  for one pass, and a real prompt in that case is flagged one pass (two
  minutes by default) later than today.
- Every pass stats every live session's transcript, one more file read per
  session.
- Filled-in markers for sessions with no lineage entry carry a stand-in
  dispatch id.
- A destroyed instance the runner still lists live keeps the observer running
  while the process listing is unavailable.
- Anyone who read the undispatched lines loses them.

### Mitigations

- The first-pass can't-tell carries its own reason, so a reader can tell it
  from a real disagreement.
- The stat is a single metadata call; no listing is added.
- The watcher reads the dispatch id only to validate it; the stand-in is a
  fixed, documented bare name.
- The runner clears its own stale rows; the session reads can't tell with a
  reason until it does.
- Covering only dispatched sessions was decided before this work; the guide
  and the session-watcher PRD say so.
