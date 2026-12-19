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

The observer works out why a dispatched auto session stopped (a usage
limit, a failed request, a crash, a host restart, a retirement, a
deliberate stop or a handover) and records a decision for every such stop
on every host. On a host the shared arm marker arms, it brings back the
stops the decision table allows, waking the session in place through
retask's core or relaunching it through a resume core extracted from
`niwa resume`, always with the launch record's options. The plan also
covers recorded-stop capture and replay, and an opt-in login item that
starts the observer.

All six steps land in one pull request, after the dialog-unstick work it
builds on. Steps 1 to 3 build the record-only path, so a build stopped
there records causes and would-act lines and brings nothing back; step 5
turns acting on.

## Decomposition Strategy

Walking skeleton. Step 1 records one cause end to end: a session the
functional tests' fake runner stops on a usage limit crosses the
transcript reader, the new `Sources` fields, the per-session stop store,
the cause function, the stop decision function and the `decision` record
line, on an observer with no bring-back configured. Step 2 widens that
path to every cause in the design's table. Step 3 makes recorded stops
replayable through the same code. Step 4 extracts the resume core and
keeps the observer's marker on a re-keyed session, and step 5 wires
`Config.BringBack` so an armed host acts. Step 6, start at login, needs
only the observer itself and can run beside steps 2 to 5.

## Steps

### Step 1: a usage-limited session is recorded with its cause and reset time

**Goal**: A dispatched auto session that the functional tests' fake runner stops with a usage-limit error line carrying a reset time shows up in `niwa observe log` with its cause and the time the observer would wait until. The step crosses the transcript reader (error kind and numeric `resetsAt`), the new `Sources` fields, the `stop` block in the shared per-session store, the cause function, the stop decision function and the `decision` record line. The observer stays record-only (no bring-back is configured), so nothing is woken.

**Acceptance Criteria**:

- [ ] With no over mark source configured, the stopped session's line is `cant-tell` with reason `over-unreadable`, whatever the clock.
- [ ] With the scenario's over mark stand-in reporting the unit not over and the fake runner's clock before the reset time, the session's `niwa observe log` output has a `decision` line with cause `usage-limit`, decision `leave`, reason `before-reset` and the reset time.
- [ ] A pass at the reset time plus 1 minute still leaves the line at `leave` `before-reset`; the first pass past the reset time plus 2 minutes writes one more `decision` line for the same session with decision `would-act` and cause `usage-limit`; further passes with nothing changed write no further line, so the log holds exactly one line per change.
- [ ] A stopped session whose transcript error line has a missing or non-numeric `resetsAt`, or a reset time before the stop was first seen or more than 8 days after it, is recorded `cant-tell` with cause `reset-unknown`, and no reset time is shown on its line. A reset time exactly 8 days after first seen is read.
- [ ] The session line for the stopped session shows `error_kind` `rate_limit` and `resets_at` in its sources.
- [ ] After all of the above passes, the fake runner's log holds no wake and no resume call, and `niwa observe log` exits 0.

**Check**: Run `make test-functional` (or `make test-functional-critical` if the scenario is tagged `@critical`) and see the new scenario in `test/functional/features/` pass. The scenario dispatches an auto session, has the fake runner stop it with a usage-limit error line carrying a reset time, runs `niwa observe` passes at clock times before the reset, at reset plus 1 minute, after reset plus 2 minutes and again with nothing changed, and reads `niwa observe log`. It asserts the `cant-tell` `over-unreadable` line before the over mark stand-in is set, then the `leave` `before-reset` line with the reset time, then the single `would-act` line, the `error_kind` and `resets_at` values on the session line, and the `cant-tell` `reset-unknown` lines for sessions whose `resetsAt` is non-numeric, earlier than first seen, or 9 days out. It then asserts the fake runner's call log is empty of wake and resume entries.

**Dependencies**: None

**Files**: `internal/observe/sources/transcript.go`, `internal/observe/classify.go`, `internal/observe/cause.go`, `internal/observe/decide_stop.go`, `internal/observe/unstick_store.go`, `test/functional/features/`

### Step 2: every stop cause is named in the record, and none is acted on

**Goal**: Step 1's usage-limit path widens to the whole cause table, still record-only. A person reading `niwa observe log` sees, for every stopped dispatched session, a cause word, a decision and a reason: a failed request split by error kind (a server error is retried on a 5, 15, then 45 minute backoff; an authentication failure, a rejected request or an unknown kind is left for a person), a dead process (too soon on the first pass), a host restart told from a crash by the host's boot time against the session's last live pass, a session retired on a dialog (waiting on a person), an idle-retired session judged by the job record's queued count, a deliberate `niwa stop` (checked before every other cause, and an unreadable note gives cause-unknown), a handover read through the handoff interface, and cause-unknown otherwise. The over mark reads unreadable, so every stop that would act is held. The pass takes each session's `unstick/<sid>.lock` once per pass with a try-lock and reuses that hold for every write it makes to the session, every `host.json` write (`boot_time` included) re-reads and writes under `unstick/host.lock`, and start-up recovery settles an act that was in flight when the observer died. If niwa#822's lock issue has landed first, this step uses its lock helper, `unstick/host.lock`, skip and `act-pending` row and adds no second copy; otherwise this step adds them, in `internal/observe` and exported for the `internal/cli` callers, with these semantics. Nothing wakes or resumes anything. Every scenario but the over-mark one uses step 1's over mark stand-in reporting the unit not over, so the `would-act` lines below are reachable.

**Acceptance Criteria**:

- [ ] A session stopped with `niwa stop` and then caught by a boot-time change right after (the stop note written after the session's last live pass, the boot time later than that pass) is logged `leave` `stopped-on-purpose` on every pass, never `host-restarted`. A stop note with no `by` field (written before the field existed) reads the same way, and a stop note the observer can't read gives `cant-tell` `cause-unknown`.
- [ ] A session the observer saw live after the boot time (its last live pass is later than the boot time) that later crashes is logged `process-died`, never `host-restarted`; a session first seen after the boot time, or run with an unreadable boot time, gets no `host-restarted` cause. A session last seen working before the boot time is logged `host-restarted` on the first pass after it, and the same decisions come back after an observer restart with the store kept. Last seen with its turn ended gives `idle-retired`; last seen on a dialog gives `waiting-on-person`.
- [ ] A failed request with error kind `authentication_failed`, `invalid_request` or `other` is logged `leave` `needs-person` on every pass, however many passes or restarts go by, and no attempt is ever counted for it. A `server_error` stop is logged `leave` `backing-off` until 5 minutes after first seen (then `would-act` `request-failed`), 15 after one recorded attempt and 45 after two. A failed request whose error kind is unreadable is `cant-tell` `cause-unknown`.
- [ ] A killed session is logged `leave` `too-soon` on the first pass that sees the stop and `would-act` `process-died` on the second. A session retired while on a dialog stays `waiting-on-person` on every pass. An idle-retired session with a queued count of 0 is `leave` `no-work`, with the count at 1 it is `would-act` `idle-retired`, and with the field removed it is `cant-tell` `queue-unreadable`.
- [ ] A stop the runner's own stop command caused, with a test fixture handoff record naming it, is logged `leave` `handover`; with no handoff record it is `cant-tell` `cause-unknown`. A stopped session classed can't tell is `cant-tell` `cause-unknown`.
- [ ] With no over mark stand-in, a killed session that would otherwise act is logged `cant-tell` `over-unreadable`, and no line in that scenario carries decision `act` or `would-act`.
- [ ] A session left stopped for 10 passes with an unchanged decision has one decision line, and a change of reason adds exactly one more. `niwa observe summary` reports the same stop, can't-tell and correction counts before and after the decision lines are added.
- [ ] An observer killed while a stop's `in_flight` entry is set and restarted records `cant-tell` `outcome-lost` for a session that is running again, counts no attempt, and decides a still-stopped session again on the first pass with no attempt counted. The entry stays in the host's act list.
- [ ] A pass with a second process holding a session's `unstick/<sid>.lock` throughout skips that session without waiting: the pass finishes on schedule, every other session is decided, the held session gets one `leave` `act-pending` line and no stop line, its stop block is unchanged, and a drained outcome for it is put back. The first pass after the lock is released settles that outcome and decides the session, and the store file parses after every pass.
- [ ] The pass takes each session's lock exactly once per pass: a test counts one try-lock and one unlock per held session across a pass that drains an outcome, updates the stop block and drops a finished marker, and asserts the lock is held during each of those writes (no second descriptor, no lock per write).
- [ ] An observer started while a second process holds a session's lock leaves that session's `in_flight` entry in place and settles it on the first pass that takes the lock.
- [ ] Every `host.json` write takes `unstick/host.lock` and re-reads the file under it: a test appends an `acts` entry from a second writer between the pass's read and its `boot_time` write and shows both the entry and the new `boot_time` in the file afterward.
- [ ] The session-watcher guide lists every cause word, decision word and reason word this step adds, and the unit test that compares the guide with the code's constants fails when a word is added to one and not the other.

**Check**: Run the repo's functional test command (`make test-functional`) and see every scenario for the causes above pass, then run `go test ./internal/observe/... -run GuideWords` and see it pass. In each functional scenario, read the fake runner's call log and confirm it holds no wake and no resume call.

**Dependencies**: Step 1

**Files**: `internal/observe/sources/transcript.go`, `internal/observe/sources/jobstate.go`, `internal/observe/sources/boot.go`, `internal/observe/classify.go`, `internal/observe/cause.go`, `internal/observe/decide_stop.go`, `internal/observe/recover.go`, `internal/observe/unstick_store.go`, `internal/observe/unstick_host.go`, `internal/observe/watcher.go`, `internal/observe/actor.go`, `internal/cli/stop.go`, `internal/cli/retask.go`, `docs/guides/session-watcher.md`, `test/functional/features/`

### Step 3: a captured stop replays to the same decision it got live

`niwa observe capture` writes a recorded stop with ids replaced and no text, and a replay test run over the fixtures for every cause reproduces the decision each got live, without touching the host record.

### Step 4: a hand-run niwa resume keeps the observer watching the new session id

After `niwa resume` re-keys a session, `niwa observe log` follows it under the new id with its attempt counts intact, and the observer resume caller refuses a stricter policy mode with `policy-tightened` instead of downgrading. A hand-run `niwa resume` and `niwa retask` take `unstick/<sid>.lock`, blocking, in their CLI commands, never inside the retask core or `resumeCore`; a test shows the cores take no `unstick/` lock, one shows a hand-run resume waiting until a held lock is released, and one shows the marker and store move made under the old id's lock.

### Step 5: on an armed host a stopped session comes back with its recorded options

With the shared arm marker set, a session whose table says act is woken in place, or resumed when its entry is gone, with the same launch options, and the record shows one `act` line with outcome `delivered`. `startAct` writes `stop.in_flight` under the pass's hold and appends to `acts` under `unstick/host.lock`, releasing both before it enqueues; `BringBack` takes the session lock with a try-lock in `internal/cli` and holds it for the whole core call, and a lock a hand-run command took in between ends the act `leave` `act-pending` with nothing woken and no attempt counted. A test shows `in_flight` set for the whole act, so niwa#822's due path reads it as another act in flight.

### Step 6: niwa observe at-login installs and removes the login item

`niwa observe at-login on` writes the systemd user unit or LaunchAgent that starts the observer at login, `off` removes it, and every niwa command prints a notice when the key and the item disagree.

## Implementation Sequence

The steps run in order. Step 6 depends only on step 1 and can be built
beside steps 2 to 5; step 4 depends only on step 2 and can be built beside
step 3. Step 5, the only step that acts, comes after the record-only path
and the replay are in place.

The per-session and host locks are shared with niwa#822, whose lock issue
also needs them. Whichever lands first adds the lock helper with
`unstick/<sid>.lock`, `unstick/host.lock`, the observer's try-lock held
once per session per pass, and the `act-pending` skip; the other uses it.
If niwa#822's lock issue lands before this build, step 2 checks that the
landed helper has those semantics and adds nothing; step 4 then wires
`niwa resume` and `niwa retask` to it.
