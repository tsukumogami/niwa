---
schema: plan/v2
status: Active
execution_mode: single-pr
split_mode_source: none
tracking_level: none
upstream: docs/designs/DESIGN-session-watcher-accuracy.md
milestone: "Session Watcher Accuracy"
step_count: 5
---

# PLAN: Session Watcher Accuracy

## Status

Active

## Scope Summary

Make the record `niwa observe run` writes correct for sessions started with
`niwa dispatch`, so niwa could later act on a stuck session from it. A session
the runner lists at a permission prompt while it's still working isn't
recorded as waiting on a person, and neither is one whose job state only says
blocked. Sessions dispatched before the observer started are filled in and
watched, sessions niwa didn't dispatch are no longer read, and the observer
exits once its sessions' instances are gone even when no process listing is
available.

## Decomposition Strategy

Walking skeleton. Step 1 takes one planted session at a permission prompt
through a full observer pass: the runner listing row, the transcript size and
pending tool calls the pass now reads, the R1 table in `Classify`, and the
session line written to the record. Each later step adds one behaviour on
that pass: the blocked-word rule, the dispatched-only scope, the fill-in at
start, and the exit without a process listing. Each step updates the
session-watcher PRD, design and guide for the behaviour it adds, and the last
one ticks steps 4 to 7 of the session-watcher plan where merged code meets
them; step 8 stays open.

## Steps

### Step 1: A session at a permission prompt whose transcript is still growing is recorded working, not waiting on a person

**Goal**: The observer no longer flags a dispatched session as waiting on a person just because the runner's listing says "permission prompt" while the session is mid-tool-call. Each pass records every live session's transcript size and, for a permission-prompt row, reads its pending tool calls, and the classification applies the R1 table. This is the walking skeleton: it crosses the runner listing row, the transcript size and pending-call reads in the pass, the classification, and the session line written to the record, on one planted session.

**Acceptance Criteria**:

- [ ] A planted dispatched session whose listing row reads "permission prompt", with a pending tool call and a transcript larger than at the previous pass, gets a session line with class `working` and `waiting_on_person` false.
- [ ] A planted permission-prompt row with a pending tool call and a transcript the same size as at the previous pass gets class `waiting on a permission prompt` with `waiting_on_person` true.
- [ ] A planted permission-prompt row with no pending tool call and a transcript the same size as at the previous pass also gets class `waiting on a permission prompt` with `waiting_on_person` true.
- [ ] A planted permission-prompt row whose transcript grew but holds no pending tool call gets class `can't tell` with the reason for "listing and transcript disagree", and `waiting_on_person` false.
- [ ] A planted permission-prompt row whose transcript can't be read gets class `can't tell` with reason `transcript-unreadable` and `waiting_on_person` false, even when the previous pass recorded a size for it.
- [ ] On the observer's first pass over a planted permission-prompt row, the line reads class `can't tell` with the reason for "no earlier transcript size" and `waiting_on_person` false; the next pass, with the transcript unchanged, reads `waiting on a permission prompt` with `waiting_on_person` true.
- [ ] A planted session recorded `working` (listing row not at a prompt) for two passes, then switched to a permission-prompt row with an unchanged transcript, is flagged `waiting on a permission prompt` on that third pass, with no `can't tell` line in between.
- [ ] A session whose marker is removed and later re-added reads `can't tell` with the "no earlier transcript size" reason on its first pass after re-adding, showing its earlier size was dropped.
- [ ] A pass whose record write fails doesn't consume the comparison: the next successful pass still compares against the size from the last recorded pass and classifies by the growth since then.
- [ ] A listing row that reports anything other than a permission prompt (working, question dialog, idle) gets the same class, reason and flag as before this step.
- [ ] `go test ./internal/observe/... -run TestEveryReasonIsReached` passes with the two new reasons in place, and `go test ./...` passes.

**Check**: Run `go test ./internal/observe/... -run 'Prompt' -v` and see a PASS for each planted case, with test output showing record lines that read `working` and unflagged for a growing transcript with a pending call; `waiting on a permission prompt` and flagged for an unchanged transcript (with and without a pending call, and on the third pass of the working-then-prompt case); and `can't tell` with the named reason for the first pass ("no earlier transcript size", also on a re-added marker), an unreadable transcript (`transcript-unreadable`), and growth with nothing pending ("listing and transcript disagree"). Then run `go test ./...` and see it exit 0.

**Dependencies**: None

**Files**: `internal/observe/watcher.go`, `internal/observe/classify.go`, `internal/observe/reasons.go`, `internal/observe/classify_test.go`, `internal/observe/watcher_person_test.go`

### Step 2: A session whose job state only says blocked is not recorded waiting on a person

**Goal**: The job state's hold splits into a block record, a stated need and a blocked state word, and the open question (`needsAsk`) is read for every live row, not only idle ones. A dispatched session left at `state` or `tempo` `blocked` with nothing pending keeps its row's class and isn't flagged, while a block record, a stated need, an open question or a question-dialog row still flags it on the first pass.

**Acceptance Criteria**:

- [ ] A planted dispatched session whose job state reads `"state":"blocked"`, with no `block`, no `needsAsk`, empty `needs` and a busy listing row, gets a record line with class working, `waiting_on_person` false and `job_block` `state-blocked`.
- [ ] The same planted session with `"tempo":"blocked"` in place of the state word gets the same record line: class working, not flagged, `job_block` `state-blocked`.
- [ ] A planted session whose job state carries a `block` object, including one whose `state` also reads `blocked`, is flagged waiting on a person on the first pass, and its record line shows `job_block` `block`.
- [ ] A planted session whose job state has a non-empty `needs` string, including one whose `tempo` also reads `blocked`, is flagged on the first pass, and its record line shows `job_block` `needs`.
- [ ] A planted session with a `needsAsk` object and a busy, non-idle listing row with no waiting-for text is flagged on the first pass that reads it; its record line shows `ask` `asked` and keeps the class its row gives (working).
- [ ] A planted session whose listing row's waiting-for text names a question dialog (`input needed`) is flagged on the first pass, with no job-state hold at all.
- [ ] Reading a job state with a block object, a `needs` string and a blocked state word in one entry gives `block`, so the state word never hides a real hold; one with a `needs` string and a blocked state word gives `needs`.
- [ ] A job state that can't be read still gives `job_block` `unreadable` and sets no flag, as before.
- [ ] Step 1's permission-prompt cases still give their R1 results: working with reason `prompt-call-running` when a call is pending and the transcript grew, flagged when the transcript didn't grow, and can't tell with the `listing-transcript-disagree`, `transcript-unreadable` and `no-earlier-transcript-size` reasons.
- [ ] `go test ./...` passes from the repo root, started under umask 022 (on a host whose umask is 0002, unrelated retask and destroy tests refuse a group-writable job directory).

**Check**: Run `go test ./internal/observe/... -run 'JobBlock|Blocked|Waits|Ask' -v` and see the planted `state`-blocked and `tempo`-blocked sessions pass with class working, unflagged and `job_block` `state-blocked`, and the block-record, needs, busy-row ask and question-dialog sessions pass flagged with `job_block` `block` and `needs` where they apply. Then run `go test ./...` under umask 022 and see every package report `ok`, step 1's permission-prompt tests among them.

**Dependencies**: Step 1

**Files**: `internal/observe/sources/jobstate.go`, `internal/observe/sources/jobstate_test.go`, `internal/observe/classify.go`, `internal/observe/classify_test.go`, `internal/observe/watcher.go`, `internal/observe/watcher_person_test.go`

### Step 3: Sessions niwa didn't dispatch are no longer read into the record

**Goal**: The observer reads and records only sessions it holds a marker for. The undispatched path goes: `Snapshot.Unwatched`, `unwatched()`, `readOthers`, `seedOthers`, the `others` map and the pass loop that writes others' lines, the classes "waiting on a person" and "not waiting on a person", and the reasons `permission-prompt`, `job-blocked`, `job-needs`, `not-waiting` and `not-listed`. A dispatched session's waiting-on-a-person flag, as step 2 left it (open question, block record, stated need, question-dialog row, confirmed permission prompt; never a bare `state` or `tempo` of blocked), is unchanged. The session-watcher PRD, DESIGN and guide say the observer records dispatched sessions only, and call `niwa observe run` the observer in the prose they change.

**Acceptance Criteria**:

- [ ] A pass over a listing that holds, beside a dispatched session, a session with no marker waiting on a permission prompt and one whose job state carries a block record writes a line for the dispatched session only; no line has `watched: false`.
- [ ] A watcher started over a record whose last lines show an undispatched session waiting on a person writes no line for that session on any later pass, and keeps no state for it.
- [ ] The class table and reason table no longer list "waiting on a person", "not waiting on a person" or the five undispatched reasons, and `go test ./internal/observe/... -run TestEveryReasonIsReached` passes with them gone.
- [ ] Step 2's dispatched cases still hold: a planted session at `state` or `tempo` `blocked` alone is working, unflagged, `job_block` `state-blocked`; block record, needs, busy-row `needsAsk` and question-dialog rows are flagged on the first pass.
- [ ] Step 1's permission-prompt cases still give their R1 results.
- [ ] Old record lines with `watched: false` still decode, and `niwa observe summary` and `niwa observe log` still read a record holding them without error.
- [ ] `docs/prds/PRD-session-watcher.md`, `docs/designs/DESIGN-session-watcher.md`, `docs/guides/session-watcher.md` and the CLAUDE.md guide summary say the observer records dispatched sessions only, and sessions started by `niwa watch` are out of its scope; the prose they change calls `niwa observe run` the observer, never the watch; the guide's class and reason tables are regenerated and its test passes.
- [ ] Functional scenarios in `test/functional/features/session-watcher-*.feature` and `observe.feature` that asserted undispatched lines are updated or removed, and the suite passes.
- [ ] `go test ./...` passes from the repo root, started under umask 022.

**Check**: Run `go test ./internal/observe/... -v -run 'Person|Undispatched|Reason|Class|JobBlock|Prompt'` and see a dispatched-plus-undispatched listing pass with one line, for the dispatched session, and step 1's and step 2's cases still passing. Then run `go test ./...` and the session-watcher and observe functional features under umask 022 and see them pass.

**Dependencies**: Step 2

**Files**: `internal/observe/watcher.go`, `internal/observe/classify.go`, `internal/observe/classes.go`, `internal/observe/reasons.go`, `internal/observe/record.go`, `internal/observe/watcher_person_test.go`, `internal/observe/classify_test.go`, `internal/observe/classes_test.go`, `internal/observe/summary_test.go`, `internal/observe/lifecycle_test.go`, `test/functional/features/session-watcher-*.feature`, `test/functional/features/observe.feature`, `docs/prds/PRD-session-watcher.md`, `docs/designs/DESIGN-session-watcher.md`, `docs/guides/session-watcher.md`, `CLAUDE.md`

### Step 4: Sessions dispatched before the observer started are watched from its first pass

**Goal**: When the observer starts, it fills in a marker for every live dispatched session, in every registered workspace, that has none, so the first pass records it. `observe.Config` gains `FillIn func(ctx context.Context, listing runner.Listing) ([]Marker, []error)`. `Run` calls it once, after it holds the lifetime lock and before its first pass, with one runner listing; when that listing can't be read, `Run` skips the fill-in and logs it once. `Run` writes each returned marker with `WriteMarker` unless a marker for that session id already exists, and logs each returned error once. Package `cli` supplies it as `observerFillIn(home)`: it lists the registered workspaces, skips a root that no longer exists, reads each root's `.niwa/sessions/` mappings, keeps those with origin `dispatch` whose instance directory exists, lies inside the workspace root and has a row in the listing, and returns each as a `Marker` (session id, instance path, registered root, the mapping's creation time as `DispatchedAt`, and the dispatch id from the workspace's lineage entry for the session via `workspace.ListLineageEntries`, or the fixed bare name `fill-in` when no entry names it). A mapping that doesn't parse comes back as an error naming the file and the kind of fault, never its content. The start-up reads run under a short context deadline. From the first pass on the pass is unchanged: step 3 left it reading markers only, so a filled-in session is watched the same way as one whose marker dispatch wrote. The session-watcher PRD, DESIGN (the backfill it promised now pointing at `FillIn`) and guide describe the fill-in.

**Acceptance Criteria**:

- [ ] A test starts the observer on a home with two registered workspaces, each holding a live dispatched mapping and no marker; the first pass records both sessions as watched.
- [ ] The same set-up with a marker already present for one session shows that session exactly once in each pass's lines, and the existing marker is not rewritten.
- [ ] A dispatched mapping whose instance directory was removed, one the listing holds no row for, one whose instance lies outside its workspace root, and a mapping with another origin (a review session `niwa watch` started, among them) each get no marker and no line.
- [ ] A mapping that doesn't parse is skipped and logged once, naming the file and not its content; a registered root that no longer exists is skipped without failing the start.
- [ ] A session with no lineage entry gets a marker whose dispatch id is `fill-in`, and that marker passes `WriteMarker`'s validation and is read back by the pass.
- [ ] When the start-up listing can't be read, `Run` writes no filled-in marker, logs it once, and still runs its passes over the markers that exist.
- [ ] A test runs the fill-in with program starts and network dials recorded and sees neither beyond the one runner listing; a niwa command other than `niwa observe run` (the restart check) reads no mapping.
- [ ] `docs/prds/PRD-session-watcher.md`, `docs/designs/DESIGN-session-watcher.md` and `docs/guides/session-watcher.md` describe the start-up fill-in, calling `niwa observe run` the observer.
- [ ] `go test ./...` passes from the repo root, started under umask 022.

**Check**: Run `go test ./internal/observe/... ./internal/cli/... -v -run 'FillIn|Observe'` and see the two-workspace start record both sessions on the first pass, the already-marked session appear once, and the removed, unlisted, outside-root, other-origin and unparsable mappings left out. Then run `go test ./...` and the observe and session-watcher functional features under umask 022 and see them pass.

**Dependencies**: Step 3

**Files**: `internal/observe/watcher.go`, `internal/observe/watcher_test.go`, `internal/observe/lifecycle_test.go`, `internal/cli/observe.go`, `internal/cli/observe_test.go`, `internal/cli/observe_restart_test.go`, `test/functional/features/observe.feature`, `test/functional/observe_steps_test.go`, `docs/prds/PRD-session-watcher.md`, `docs/designs/DESIGN-session-watcher.md`, `docs/guides/session-watcher.md`

### Step 5: The observer exits once its sessions' instances are gone, even with no process listing

**Goal**: A watched session whose instance directory no longer exists stops holding the observer up when the process listing can't be read (#660). Today `readTree` reads unreadable whenever the process listing failed, so finished and gone never read quiet and the observer never reaches the pass that leaves no marker. `TreeReading` gains `InstanceGone bool` and `ListFailure string`. The cli `Trees` supplier sets `InstanceGone` when `os.Lstat` on the marker's instance path reports it doesn't exist, and maps a process-listing error to a kind: `missing` (the program can't be found), `denied` (permission) or `failed` (anything else). In `Classify`, an unreadable tree is read as quiet when `InstanceGone` is set and the session has no live row (a row with a pid and a status, as `live()` defines it; a stopped row is not live); every later check (liveness, daemon log, transcript end) still runs. A live row for a session whose instance is gone stays can't tell. The watcher keeps a set of failure kinds it has logged and writes each new kind once per observer lifetime; the session-listing failure line, logged on every pass today, goes under the same rule. Markers step 4 fills in at start-up carry the instance path, so a pre-existing session's gone instance is seen the same way. The session-watcher DESIGN, PRD and guide describe both, calling `niwa observe run` the observer. The steps of `docs/plans/PLAN-session-watcher.md` from step 4 to step 7 have their acceptance boxes ticked wherever code on `main` plus this pull request's steps 1 to 5 meets them, and left unticked otherwise; step 8 (the per-host accuracy run) stays open.

**Acceptance Criteria**:

- [ ] A test runs a pass with the process listing failing. A marked session whose instance directory was removed and whose runner listing holds no live row reads its tree as quiet and is recorded finished or gone. Its marker is removed, and when it was the last marker the observer writes the exiting flag and ends.
- [ ] The same pass with an instance directory that exists keeps that session's tree `unreadable` and its marker in place.
- [ ] A session whose instance is gone but whose runner row is still live stays can't tell and keeps its marker.
- [ ] A session filled in at start-up (step 4) whose instance is removed after the start ends the same way as one whose marker dispatch wrote.
- [ ] A process listing failing with the program missing maps to kind `missing`, a permission error to `denied`, anything else to `failed`.
- [ ] A session listing that fails on several passes in a row, and a process listing that fails on several passes in a row, each log one line per kind of fault for the observer's lifetime, not one per pass.
- [ ] `docs/designs/DESIGN-session-watcher.md`, `docs/prds/PRD-session-watcher.md` and `docs/guides/session-watcher.md` say a gone instance with no live row reads as quiet and that listing failures are logged once per kind.
- [ ] `docs/plans/PLAN-session-watcher.md` steps 4 to 7 have each acceptance box ticked whose criterion the code meets, and none ticked that it doesn't; step 8's boxes stay unticked.
- [ ] `go test ./...` passes from the repo root, started under umask 022.

**Check**: Run `go test ./internal/observe/... ./internal/cli/... -v -run 'Gone|Quiet|Unreadable|Observe|Kind'` and see the removed-instance session recorded and its marker removed with the process listing failing, the present-instance and live-row sessions kept, the three failure kinds mapped, and each repeated listing failure logged once. Then run `go test ./...` and the observe and session-watcher functional features under umask 022 and see them pass, and read `docs/plans/PLAN-session-watcher.md` to see steps 4 to 7 ticked only where met and step 8 open.

**Dependencies**: Step 4

**Files**: `internal/observe/classify.go`, `internal/observe/classify_test.go`, `internal/observe/watcher.go`, `internal/observe/watcher_test.go`, `internal/observe/lifecycle_test.go`, `internal/cli/observe.go`, `internal/cli/observe_test.go`, `test/functional/features/observe.feature`, `test/functional/observe_steps_test.go`, `docs/prds/PRD-session-watcher.md`, `docs/designs/DESIGN-session-watcher.md`, `docs/guides/session-watcher.md`, `docs/plans/PLAN-session-watcher.md`

## Implementation Sequence

The steps run in order in one pull request. Each one touches `classify.go`
and `watcher.go`, so none runs beside another.
