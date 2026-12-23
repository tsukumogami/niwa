---
schema: plan/v2
status: Active
execution_mode: single-pr
split_mode_source: none
tracking_level: none
upstream: docs/designs/DESIGN-session-resume-stopped.md
milestone: "Bringing back stopped dispatched sessions"
step_count: 6
---

# PLAN: session-resume-stopped

## Status

Active

## Scope Summary

The observer works out why a dispatched auto session stopped or stalled
(a usage limit, a failed request, a crash, a host restart, a retirement,
a deliberate stop) and records a decision for every such session on every
host. On a host whose arm marker covers bring-backs, it brings back the
ones the decision table allows, through retask's core or a resume core
extracted from `niwa resume`, always with the launch record's options.
The plan also covers recorded-stop capture and replay, and an opt-in
login item that starts the observer.

Much of what an earlier version of this plan built has landed on main.
Each step below opens with what it takes from main and builds only the
rest. Nothing here adds a lock, a counter store, an act loop, a stop note
field, an over mark reader or an OS-timer installer: main has all six.

Three things come from other work, and the plan builds none of them.
The first is the observer's record of a stalled session and of the error
on a session's last turn: the reasons `idle-rate-limit-line`,
`idle-request-error-line` and `stopped-by-reboot`, and the `sources`
fields `errorKind`, `errorAt`, `limitType`, `limitResets` and `rebooted`. That work
is in its own pull request and has to land before step 1 starts. The
second is the handoff record. The third is the read of whether another
program holds a session. Step 1 adds the holder read as an empty seam and step 5 builds the act
path behind it, so a build of all six steps records everything and
brings nothing back until that read is supplied.

## Decomposition Strategy

Walking skeleton. Step 1 records one cause end to end: a session the
functional tests' fake runner stops on a usage limit crosses the
`sources` fields the classing work provides, the facts the CLI hands the
pass, the cause function, the decision function and the decision line, on an
observer with no bring-back wired. Step 2 widens that to every row of the
design's cause table. Step 3 makes recorded stops replayable through the
same code. Step 4 extracts the resume core and keeps the observer on a
session whose id changed. Step 5 wires `Config.BringBack`. Step 6, start
at login, needs only the observer and the scheduler.

## Steps

### Step 1: a usage-limited session is recorded with its cause and reset time

**Already on main**: the stopped-by-a-usage-limit class, the decision
line kind, the per-session store (`UnstickState`), the session facts
(mode, wait record, last person activity), the stop note with its `by`
values and `StoppedOnPurpose()`, the over mark and `removal.ReadMark`,
and the wake pass's record. From the classing work, landed before this
step: `limitResets`, `limitType`, `errorKind` and `errorAt` in a session's
`sources`. None is rebuilt; this step doesn't touch the transcript
reader.

**Goal**: A dispatched auto session that the fake runner stops with a usage-limit error line shows up in `niwa observe log` with cause `usage-limit`, the reset time, the limit type, and the decision the table gives at each clock time. The step adds `StopFacts` and its wiring to the stop note, over mark and wake record readers, `causeOf`, `decideBringBack`, the bring-back fields on `UnstickState`, the `Config.Holder` seam (empty in the shipped build, with a test stand-in), and the pass step. No bring-back is wired, so nothing is woken.

**Acceptance Criteria**:

- [ ] With the observer's clock before the reset time, the session's log has a decision line with cause `usage-limit`, decision `leave`, reason `before-reset`, the reset time and the limit type.
- [ ] A pass at the reset time plus 1 minute still gives `leave` `before-reset`; the first pass at or past the reset time plus 2 minutes writes one more line, `cant-tell` `holder-unreadable`, since no holder read is wired; with the test's holder stand-in answering not held, that line is `would-act` `usage-limit` instead. Further passes with nothing changed write no line.
- [ ] A line with the reset time only under the quota limits, one with it only under the error's parameters, and one with both equal give the same decisions at the same times; one with the two differing waits for the later. This criterion checks the classing work's `limitResets` end to end and adds no reader of its own.
- [ ] A session with no `limitResets`, one at or before the error line's own time (`errorAt`), one more than 8 days after it, or one more than 8 days after the pass's clock is `cant-tell` `reset-unknown`. One exactly 8 days after the line's time is read. A session first seen 10 minutes after its reset time is due at once.
- [ ] The line's limit type is `five_hour` or `seven_day` as the transcript named it and `other` for an unknown or missing value, with the same decision and times in all three cases.
- [ ] A session whose unit is marked over with `niwa retire` is `leave` `over`; with a mark the ledger doesn't vouch for it is decided as not over; with an unparseable mark it is `cant-tell` `over-unreadable`. The mark and the ledger are unchanged afterwards.
- [ ] After all of the above, the fake runner's log holds no stop, wake or resume call.

**Check**: Run `make test-functional` and see the new scenario in `test/functional/features/` pass, then `go test ./internal/observe/...`. The scenario dispatches an auto session, has the fake runner stop it with a usage-limit line whose reset time is ahead of now and then one whose reset time is past, and reads `niwa observe log` (`before-reset`, then `cant-tell` `holder-unreadable`) and the fake runner's call log. The plus 1 and plus 2 minute boundaries, the 8-day bounds and the holder stand-in are tested in `internal/observe` with the pass's own clock (`Config.Now`), since the compiled binary takes neither a clock nor a stand-in.

**Dependencies**: None

**Files**: `internal/observe/cause.go`, `internal/observe/bringback.go`, `internal/observe/unstick_store.go`, `internal/observe/watcher.go`, `internal/cli/observe_bringback.go`, `test/functional/features/`

### Step 2: every stop and stall cause is named in the record, and none is acted on

**Already on main**: every stopped class, the runner's job record reader, the guide-and-code word test (`internal/clidoc`), the in-flight mark and the lost-outcome read at start. From the classing work: the stalled and restart reasons and `errorKind`. This step reads them by name and adds no classing.

**Goal**: Step 1's path widens to the whole cause table and the whole decision table, still record-only. A person reading `niwa observe log` sees a cause, a decision and a reason for every stopped or stalled dispatched session: the stop note read as main writes it, a failed request split by error kind, a dead process, an idle-retired session judged by the queued count, a session the wake pass owns, the interactive, wait-record, person-activity and limit rows, and `cause-unknown` otherwise.

**Acceptance Criteria**:

- [ ] A session stopped with `niwa stop` is `leave` `stopped-on-purpose` on every pass. A note naming a retask caller, with no turn since, is `leave` `retask-stopped`. A `niwa stop` note older than the session's last turn, and a note with no `by`, each leave the cause to the class. An unreadable note is `cant-tell` `cause-unknown`. A note naming the `observe` caller, for an act the store records, keeps the stall's cause and is decided by it; with no such act in the store it is `retask-stopped`.
- [ ] A `server_error` or `connection_failed` stop is `leave` `backing-off` until 5 minutes after first seen, then due; 15 minutes after one counted attempt and 45 after two. An `authentication_failed`, `invalid_request`, `unknown` or unrecognised kind, and a refused request, are `leave` `needs-person` on every pass. An undecodable kind is `cant-tell` `cause-unknown`.
- [ ] A killed session is `leave` `too-soon` on the first pass and due on the second. A session retired on a dialog stays `waiting-on-person`. An idle-retired session with a queued count of 0 is `leave` `no-work`, with 1 it is due, and with the field removed it is `cant-tell` `queue-unreadable`.
- [ ] A session stopped with the runner's own stop command and no note is `cant-tell` `cause-unknown`, as is a stopped session classed can't tell.
- [ ] A session for which the wake pass's record holds an unsettled wake is `leave` `wake-owned` with the wake pass's switch on and off, and is decided by its cause once the wake settles. An unparseable record reads as unsettled.
- [ ] Interactive mode, a wait record and person activity 10 minutes old give `leave` `interactive`, `held` and `person-active`; each unreadable fact gives its `cant-tell` word, the first in the table's order naming the reason.
- [ ] A session alive and idle after a usage-limit line (reason `idle-rate-limit-line`) is decided as in step 1, a second error line with a later reset time moves the wait and writes one line, and a turn that then ends normally ends the decision lines. One alive and idle after a server-error line (reason `idle-request-error-line`) backs off as above, and one after an authentication failure is `needs-person`.
- [ ] A session that died at a host restart (reason `stopped-by-reboot`) is `host-restarted` and due at the first pass when it was last seen working, `idle-retired` when last seen with its turn ended, and `waiting-on-person` when last seen on a dialog. A session stopped with `niwa stop` before the restart stays `stopped-on-purpose`.
- [ ] From seeded store and host records, in `internal/observe`: 3 counted attempts for a cause is `leave` `attempts-used`; three undelivered tries in a row is `gave-up`; one undelivered try 10 minutes ago is `retry-wait`; 6 delivered wakes in 24 hours is `daily-limit`; 12 host acts in an hour is `host-limit`; a holder stand-in answering held is `held-elsewhere`; an unreadable attempt history is its `cant-tell` word. Each is checked with the row above it passing, so a table in the wrong order fails.
- [ ] A session left for 10 passes with an unchanged decision has one decision line, and a change of reason adds exactly one. `niwa observe summary` reports the same stop, can't-tell and correction counts after those 10 passes as before them.
- [ ] The guide lists every cause, decision and reason word added, and the word test fails when guide and code disagree.

**Check**: Run `make test-functional` and see every scenario above pass, then `go test ./internal/observe/... ./internal/clidoc/...`. In each scenario the fake runner's call log holds no stop, wake or resume.

**Dependencies**: Step 1

**Files**: `internal/observe/cause.go`, `internal/observe/bringback.go`, `internal/observe/sources/jobstate.go`, `internal/observe/watcher.go`, `internal/cli/observe_bringback.go`, `internal/clidoc/reasons.go`, `docs/guides/session-watcher.md`, `test/functional/features/`

### Step 3: a captured stop replays to the same decision it got live

Already on main: nothing of this. `niwa observe capture` writes a recorded stop from a fixed list of fields with ids replaced and no text, path or name, including the classing work's five `sources` fields and step 2's queued count. A replay test runs the fixtures for every cause through the production cause and decision functions at named clock times and reproduces the decision each got live, without touching a host's record. A marker string placed in a session's messages, error text and job detail appears in no fixture and no line.

### Step 4: a session keeps being watched when its id changes

Already on main: `niwa resume`'s re-key of niwa's records to a new id, `resumedRunningID`, `sessiontranscript.Find`, and the refusal words for a moved or missing transcript folder. This step extracts `resumeCore` from `runResume` with no change to what the command does, and gives the core the two options the observer's caller sets: refuse a removed instance, and refuse with `policy-tightened` where the command would downgrade. It adds `Config.CurrentID`, the marker and store move, and the `previous_session` field. Tests show `niwa resume` behaving as before, and a session resumed by hand under a new id, and one the fake runner continues under a new id, each still watched on the next pass with counts carried and no `gone` line for the old id.

### Step 5: on a host armed for bring-backs, a session comes back with its recorded options

Already on main: `Config.Unstick` and its wiring, retask's core with the `observe` caller and its check between stop and wake, the wake pass's read of work in flight, the instance lock and the `concurrency` refusal, the three limits and the host file, the arm marker, its daily re-check and `disarmed` line. From step 1: the `Config.Holder` seam. This step adds `Config.BringBack` wired to retask's core and `resumeCore`, `Recheck` (the facts read again and the table run again before the first change and, for a stall, again between stop and wake), the call to the in-flight read before a stalled session is stopped, the armed-acts list on the marker with `niwa observe arm` printing what it arms, the 30-minute wait after an undelivered try and the give-up after three, and the outcome lines. Tests, with a holder stand-in answering not held, show a killed session woken in place and one with no job entry resumed, each with launch options equal field by field; a stalled session stopped and woken at its time and not before, and not stopped at all while a background shell keeps it busy; a marker from before this step arming dialogs only; a held instance lock ending the act `cant-tell` `concurrency` with nothing stopped; a person's turn or an over mark that appears after the `act` decision stopping nothing, and one that appears between the stop and the wake sending no wake; every refusal word recorded as the reason with the session still stopped; and, with the stand-in removed, nothing stopped, woken or resumed.

### Step 6: niwa observe at-login installs and removes the login item

Already on main: `internal/watch/scheduler` with its systemd, launch agent and crontab drivers, its records, proof step and removal, and the restart check every niwa command runs. This step adds a job kind to the scheduler's `Spec` for a oneshot at login with its unit shapes, the host-keyed record, a guide section, `niwa observe ensure` (the restart check and nothing else), and `niwa observe at-login on|off|status`, which refuses a caller inside an agent session. Tests show one login item installed and removed through the host's driver, a watch schedule and the login item each removed without touching the other, and `niwa watch schedule status` listing watch jobs only. A real restart is checked by hand in a disposable virtual machine and recorded in the pull request.

## Implementation Sequence

Steps 1 and 2 run in order. Step 3 depends on step 2. Step 4 depends
only on step 1 and can be built beside steps 2 and 3. Step 5, the only
step that acts, depends on steps 2 and 4. Step 6 depends on nothing here
and can be built at any point.

The classing work lands before step 1. The holder read lands after: when it
does, it fills step 5's seam and nothing else in this plan changes.
