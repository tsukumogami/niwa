---
schema: plan/v2
status: Active
execution_mode: single-pr
split_mode_source: none
tracking_level: none
upstream: docs/designs/DESIGN-session-unstick-dialog.md
milestone: "Observer gets stuck dialogs moving"
step_count: 5
---

# PLAN: session-unstick-dialog

## Status

Active

## Scope Summary

The observer decides on every pass whether to get a dispatched session that's
standing on a permission prompt or question dialog moving again, and records
each decision with its reason. On a host a person has armed, it acts through
retask's stop, wake-in-place and decline path as an `observe` caller. The
work is built after the session-facts work lands, and reads that work's facts
and delivery ledger.

## Decomposition Strategy

Walking skeleton. Step 1 crosses the whole record-only path on one dispatched
auto session standing on a permission prompt: an observer pass, the facts
read, the decision table, the kept state and a `decision` line, with no
acting function in the build. Steps 2 and 3 thicken the record-only path with
the full table, restart-safe state and the per-host gate. Steps 4 and 5 add
the acting path: retask's observer caller, then acting on armed hosts. Every
step before step 5 leaves a build that records and never acts.

## Steps

### Step 1: the observer records a decision for a session standing on a permission prompt

**Goal**: One observer pass crosses the whole record-only path on one dispatched
auto session whose transcript ends standing on a permission prompt: the pass
classes it, cli's `Config.Facts` reads its mode, wait record and last person
activity from the session-facts document, the decision table decides, the
unstick state store records `first_seen`, and the pass writes a `decision`
line. `Config.Unstick` is nil, so nothing can act. The step needs the
session-facts work's real facts document; there's no stand-in facts source,
and the functional scenario writes that document for its fake session.

**Acceptance Criteria**:

- [ ] On the first pass that classes the session as standing on a permission
  prompt, `niwa observe log` prints a line of kind `decision` naming the
  session, class `permission prompt`, decision `leave` and reason `too-soon`.
- [ ] After that pass, `~/.niwa/observer/unstick/<session id>.json` reads back
  with schema `niwa.observe.unstick/v1` and a `first_seen` equal to that
  pass's time, and only its owner can read it.
- [ ] When the session-facts document reports activity `unknown`, the line's
  decision is `cant-tell` with reason `activity-unreadable`.
- [ ] `niwa observe summary` prints the same counts before and after decision
  lines are added to the record.
- [ ] The import-guard test still passes: `internal/observe` imports neither
  `internal/cli` nor `internal/workspace` and starts no process.

**Check**: Run `make test-functional` with the new scenario that dispatches a
fake auto session whose transcript ends on a permission prompt and runs one
observer pass; the scenario's `niwa observe log` output holds a line with
`"kind":"decision"`, `"decision":"leave"` and `"reason":"too-soon"` for that
session, and the run exits 0.

**Dependencies**: None

**Files**: internal/observe/decide.go, internal/observe/unstick_store.go,
internal/observe/record.go, internal/cli/observe.go, test/functional/features/

### Step 2: decision lines give every reason the table can reach, across restarts

**Goal**: Step 1's `Decide` in `internal/observe/decide.go` runs the
unreadable-facts, interactive, held, person-active and too-soon rows; this
step adds the attempts-used, daily-limit and host-limit rows in the PRD's
order (unreadable facts, interactive mode, held question, attempts used,
daily and host limits, person active, too soon, then `would-act` with
`nobody-there`), with their reason words beside step 1's `Why*` constants.
The 10-minute dialog window is measured from the kept `first_seen` and the
30-minute person window from the facts' last person activity, both against
the pass's clock: `observerFacts` in `internal/cli/observe.go` takes the
pass time instead of calling `time.Now()`. The kept state survives an
observer restart. The guide lists every decision and reason word, held to
the code by a test.

**Acceptance Criteria**:

- [ ] For each row of the table, a test gives the facts and state that reach
  it and gets exactly that row's decision and reason word, and a case
  matching two rows gets the earlier one.
- [ ] A session that has stood on a dialog for 10 minutes, in auto mode, with
  no hold, no person activity in 30 minutes and fewer than 3 attempts, gets
  `would-act` with reason `nobody-there`; at 9 minutes it gets `too-soon`.
- [ ] After the observer is stopped and started again, the same session's
  next decision line measures its wait from the `first_seen` written before
  the restart, not from the restart.
- [ ] An unreadable unstick state file gives `cant-tell` with
  `attempts-unreadable`, and the file's bytes are unchanged afterwards.
- [ ] With seeded history, a session holding 6 delivered wakes in the last 24
  hours and an attempt count of 0 gets `leave`, `daily-limit`, and with 12
  acts in `host.json` in the last hour a session that would otherwise get
  `would-act` gets `leave`, `host-limit`; an entry 25 hours or 61 minutes old
  doesn't count.
- [ ] `docs/guides/session-watcher.md` lists every decision and reason word,
  including `outcome-lost`, `wake-stale`, `daily-limit`, `host-limit` and
  `disarmed` with its `ledger-missing` condition, and the test comparing that list with the code's constants
  passes.

**Check**: Run `go test ./internal/observe/...` under umask 022 and see the
table test's case for every reason word pass; then run the functional
scenario that restarts the observer between two passes and see the second
pass's decision line read `would-act`, `nobody-there` once 10 minutes of
injected clock have passed since the first.

**Dependencies**: Step 1

**Files**: internal/observe/decide.go, internal/observe/decide_test.go,
internal/observe/unstick_store.go, internal/observe/unstick_host.go,
internal/observe/watcher.go, internal/cli/observe.go,
test/functional/features/session-watcher-decision.feature,
docs/guides/session-watcher.md

### Step 3: niwa observe arm and disarm turn acting on and off per host

**Goal**: Add `niwa observe arm` and `niwa observe disarm`, which turn
acting on and off for a host. The build still has no acting function. `arm`
runs `observe.ReadSummary` once. It refuses, exiting non-zero, and names each
of the four accuracy conditions that fails (the summary's condition names).
It also refuses without `--guard-reads-wake-record`. Otherwise it writes
`~/.niwa/observer/armed` with schema `niwa.observe.armed/v1`, holding
`armed_at`, the summary it passed and `guard_ack`. The file is private and
written by atomic rename, like the unstick store (`writeUnstickFile` in
`internal/observe/unstick_store.go`). `disarm` removes the marker. Every pass
reads the marker strictly. A marker that doesn't parse, has another schema
or lacks `guard_ack` counts as unarmed. The pass feeds the result into
`DecideInput.CanAct` only together with a non-nil acting function; there is
none yet, so CanAct stays false and lines still read `would-act`. Once a day
the pass runs `ReadSummary` again. If a condition no longer holds, the pass
removes the marker and writes a decision line with reason `disarmed`
(`WhyDisarmed`, already a constant in `internal/observe/decide.go` and listed
in the guide's reason table) and names the failing condition. This needs a
new field on `DecisionLine` for the condition, documented in the guide's
"Decision lines" field list. The day's check time is kept so a restart
doesn't re-check early. The gate's documentation says acting shouldn't be
armed before shirabe's question guard reads niwa's wake record, that niwa
doesn't verify the flag, and that acting should be disarmed if the guard
stops reading it. The documentation also adds `.niwa-launch/session-state/`
by name to the ephemeral-instance guide's deny list.

**Acceptance Criteria**:

- [ ] On a record failing any accuracy condition, `niwa observe arm
  --guard-reads-wake-record` exits non-zero, names each failing condition,
  and writes no marker.
- [ ] On a passing record, `niwa observe arm` without
  `--guard-reads-wake-record` exits non-zero, names the flag, and writes no
  marker. With the flag it writes a private marker carrying schema
  `niwa.observe.armed/v1`, `armed_at`, the summary it passed and `guard_ack`.
- [ ] `niwa observe disarm` removes the marker. Run when no marker exists, it
  succeeds.
- [ ] A marker that doesn't parse, has another schema or lacks `guard_ack`
  reads as unarmed.
- [ ] With a marker in place and the record regressed, the first pass on or
  after a day since the last check removes the marker. That pass writes one
  decision line with reason `disarmed`, naming the failing condition in its
  new field. A restart before the day is up doesn't re-check.
- [ ] With the host armed, a session that reaches the table's last row still
  gets `would-act`, because the build has no acting function.
- [ ] `docs/guides/session-watcher.md` documents arm, disarm, the guard
  caveat and the daily re-check. The ephemeral-instance guide's deny list
  names `.niwa-launch/session-state/`. The guide-versus-code table tests
  (`TestGuideTablesMatchTheCode`, `TestDecisionTablesNameEveryConstant`)
  still pass.

**Check**: Run `go test ./internal/observe/... ./internal/cli/` under umask
022 and see the arm, disarm, strict-marker and daily re-check tests pass.
Then run the functional scenario that arms on a seeded passing record,
regresses it, and restarts the observer with the last check moved back a
day. Its next pass's record should hold a decision line reading `disarmed`
with the failing condition, and the marker should be gone.

**Dependencies**: Step 2

**Files**: internal/observe/armed.go, internal/observe/armed_test.go,
internal/observe/watcher.go, internal/observe/record.go,
internal/observe/watcher_decision_test.go, internal/cli/observe.go,
internal/cli/observe_test.go, test/functional/features/session-watcher-arm.feature,
test/functional/observe_arm_steps_test.go, docs/guides/session-watcher.md,
docs/guides/ephemeral-session-instances.md

### Step 4: niwa retask accepts the observer as a caller

**Goal**: Add a third caller kind, `retaskCallerObserve = "observe"`, to the
retask core in `internal/cli/retask.go`, beside `cli` and `watch`. The
resume-wake deliverer (`resumeWakeDeliverer.Accepts` in
`internal/cli/retask_deliver.go`) accepts it for a live idle, live waiting or
`stoppedWithEntry` worker, never `liveBusy`; a `stoppedWithEntry` worker is
how a pending wake is finished, so no stop runs first. In the core's step 4,
where the CLI runs `checkOptionsAndPolicy` and watch runs `PreStop` as
exclusive arms, `observe` runs both, the option check first. `observe` also
runs `checkAfterWake` like the CLI, so a woken session never carries other
options. The host-mode step of `resolveWorkerTarget` moves into a helper
both the cobra path and `resolveRetaskTarget` call, so a view built without
cobra still has the host's `dispatch_permission_mode` for the
`policy-tightened` check. `retaskLockCommand` names the lock holder
`observe`, and `retaskLedgerKind` gives the wake ledger kind `observe` (a
new `workspace.LedgerKind` constant). A new hook, `PreDeliver`, runs after
the final re-read and before the ledger append, so a `PreDeliver` refusal
leaves no ledger entry; the order is `PreWake`, final re-read,
`PreDeliver`, ledger append, `Deliver`, `PostCommit`. The result carries the
stop's time and the transcript's last turn id. A refusal from `PreStop` or
`PreDeliver` returns its reason word instead of a generic hook failure. A
new caller field, `AdmitHeldPrompt`, set only by the observer, lets a
readable hold pass both hold checks when no pending call read before the
stop, nor after it, is a question tool (the same tool set the observer's
question-dialog class recognizes, from one shared list). A question tool
among the pending calls, or an unreadable hold, still refuses
`held-for-person`. The fixed observer message is a constant checked once by
`checkRetaskPrompt` in a test. The CLI and watch paths behave as before.
Nothing in `internal/observe` changes in this step beyond sharing the
question-tool list: `Config.Unstick`, added in step 3 and still set by no
build, is wired to this caller in step 5, which may reshape its return into
a result with a reason word.

**Acceptance Criteria**:

- [ ] A retask with caller kind `observe` on a live idle, live waiting or
  stopped-with-entry worker reaches delivery; on a `liveBusy` worker it
  refuses with the unsupported-agent reason word. A stopped-with-entry
  worker is woken without a stop.
- [ ] For `observe`, step 4 runs `checkOptionsAndPolicy` and then
  `PreStop`; an options or policy refusal stops before `PreStop` runs. The
  CLI still runs only the option check and watch only `PreStop`.
- [ ] A view resolved without cobra gets the host's dispatch permission
  mode from the shared helper, and a tightened policy refuses
  `policy-tightened` for `observe`.
- [ ] `PreDeliver` runs after the final re-read and before the ledger
  append. A `PreDeliver` refusal returns its reason word and leaves no
  ledger entry; a `PreStop` refusal returns its reason word and stops
  nothing.
- [ ] The result of a delivered `observe` retask carries the stop's time
  and the transcript's last turn id.
- [ ] The ledger entry for an `observe` wake has kind `observe`, and the
  instance lock names `observe` as its holder.
- [ ] With `AdmitHeldPrompt`, a readable hold whose pending calls hold no
  question tool before and after the stop is retasked; a question tool
  among them, or an unreadable hold, refuses `held-for-person`. Without the
  field (CLI, watch) a hold refuses as before.
- [ ] Each refusal above is shown by a retask test, and the existing
  retask, watch-continue and golden tests pass unchanged.

**Check**: Run `go test ./internal/cli/ ./internal/workspace/
./internal/observe/...` under umask 022 and see the new observe-caller
tests pass beside the unchanged retask and watch tests. `go vet ./...`
stays clean.

**Dependencies**: Step 2

**Files**: internal/cli/retask.go, internal/cli/retask_deliver.go,
internal/cli/retask_hold.go, internal/cli/retask_observe_test.go,
internal/workspace/session_state.go, internal/observe/watcher.go

### Step 5: on an armed host the observer gets a stuck auto session moving

**Goal**: Wire the observer's act to the retask caller step 4 added. A new
`internal/cli/observe_unstick.go` implements `Config.Unstick`: it builds the
worker view through `resolveRetaskTarget` (which already applies the host's
dispatch permission mode) and calls `retaskCore` with kind `observe`, the
`observeUnstickPrompt` constant as the task, `AdmitHeldPrompt` for a
permission prompt only, and `PreStop` and `PreDeliver` hooks that re-read
the session's facts and refuse with the decision table's reason word as a
`retaskHookRefusal`. `Config.Unstick`'s signature changes from returning a
string to `func(ctx, Marker, UnstickRequest) UnstickResult`, as the design
gives: `UnstickRequest` carries the class and, for `Finish`, the pending
wake's `StoppedAt` and `TurnID`; `UnstickResult` carries retask's state
word, the refusal reason word, whether a stop ran, and the `StoppedAt` and
`TurnID` step 4's result carries (an empty `TurnID` reads as unknown, so a
pending wake without one is never finished and clears as `wake-stale`). A
`held-for-person` refusal is recorded as `leave` with reason `held`. A new
`internal/observe/actor.go` runs one actor goroutine, started only when
`Config.Unstick` is set and the host is armed, with a one-slot-per-session
queue and an outcome channel. The pass stays the unstick store's only
writer: it writes `in_flight` and appends to the host's `acts` before it
enqueues, and when it drains an outcome it writes the attempt, appends a
delivered wake's time to the session's `wakes`, or writes the pending wake
when the session was stopped without a delivered wake. Each pass drains
outcomes before it decides anything. A pending wake is finished (`Finish`
set, no second stop) only while the session is still stopped on the turn
the stop recorded, which the `PreStop` hook checks; a session that moved on,
whose instance is gone, or whose pending wake is 24 hours old clears it with
a `cant-tell` line naming `wake-stale` and stays stopped for a person. A
restart that finds `in_flight` with no outcome reads the session: stopped
means a pending wake built from `in_flight`'s time and the transcript's last
turn id, and running means `cant-tell` with `outcome-lost` and no attempt
counted. A delivered wake is checked through `Config.WakeLedgered`, which
cli supplies over the session-state ledger for the window from `in_flight`
to the drain; when it finds no `observe` entry, or the ledger can't be read,
the observer disarms the host with a `disarmed` line naming
`ledger-missing`. Every act writes a `decision` line `act` with retask's
state word as its outcome. The guides `docs/guides/session-watcher.md` and
`docs/guides/program-results.md` stop saying niwa never writes the
`observe` ledger kind, and describe acting on an armed host. The attempt
count goes back to zero, as the PRD's R8 says, when the session shows person
activity, when a pass after its latest attempt classes it as a turn that
ended with nothing waiting on a person, or when 30 minutes have passed since
its latest attempt with no pass classing it as standing on a dialog; a pass
classing it as working right after a wake does not reset it. The reset
clears `attempts` only: `wakes` and host `acts` keep counting, so the daily
and host limits hold. When the pass can't read the session's store while it
settles an outcome, it leaves the outcome to be settled on a later pass
rather than leaving `in_flight` to be misread as `outcome-lost`.

**Acceptance Criteria**:

- [ ] On an armed host, a fake auto session that stands on a permission
  prompt for 10 minutes with nobody active is stopped and woken through
  `retaskCore` with kind `observe` and the fixed message. The pass records
  a `decision` line `act` whose outcome is retask's state word, appends the
  act to host `acts` and the delivered wake to the session's `wakes`, and
  the session-state ledger holds an `observe` entry.
- [ ] A disarmed host, or a build whose `Config.Unstick` is nil, records
  `would-act` and starts no actor.
- [ ] A `PreStop` or `PreDeliver` refusal comes back as the table's reason
  word and is recorded as `leave` or `cant-tell` with that word. A
  `held-for-person` refusal is recorded as `leave` with reason `held`.
- [ ] A session stopped without a delivered wake keeps a pending wake with
  the stop's time and turn id, and a later pass finishes it with `Finish`
  set and no second stop.
- [ ] A pending wake whose session moved past the recorded turn, whose turn
  id is empty, or which is 24 hours old is cleared with `cant-tell`,
  `wake-stale`, and no wake is sent.
- [ ] A restart that finds `in_flight` with no outcome writes a pending wake
  for a stopped session and records `cant-tell` with `outcome-lost` and no
  attempt for a running one.
- [ ] A delivered wake with no `observe` entry in the ledger window, or with
  a ledger that can't be read, disarms the host with condition
  `ledger-missing`, and the next pass records `would-act`.
- [ ] The import guard (`internal/observe/import_test.go`) still proves
  `internal/observe` imports nothing new, and gains a test that
  `Config.Unstick` is the only route to retask.
- [ ] No decision the observer's unstick path produces carries a
  `permissionDecision.source` starting with `user_`.
- [ ] A session that keeps returning to the same prompt, classed as working
  on a pass between each wake, gets `act` lines with attempt counts 1, 2
  and 3, then `leave`, `attempts-used`, and no fourth act.
- [ ] After 2 attempts, a pass classing the session as a turn that ended
  with nothing waiting, then a new prompt, gives `act` with attempt count 1.
  The same holds after person activity, and after 30 minutes since the
  latest attempt with no pass classing it as standing on a dialog. A session
  whose count reset still gets `daily-limit` once 6 wakes fall in 24 hours.
- [ ] An outcome drained while the session's store can't be read leaves no
  `outcome-lost` line on a later pass; the outcome is settled once the store
  reads again.
- [ ] The two guides no longer say niwa never writes `observe`, and the
  guide-versus-code table tests still pass.

**Check**: Run `go test ./internal/cli/ ./internal/observe/...
./internal/workspace/` under umask 022 and see the new actor, unstick,
pending-wake and restart tests pass beside the existing observer and retask
tests; `go vet ./...` and `gofmt -l` stay clean. Then run the functional
scenario that arms a host on a seeded passing record, starts a stub auto
session standing on a permission prompt with its first-seen time moved back
10 minutes, and runs an observer pass: the record should hold a decision
line `act`, the ledger an `observe` entry, and the stub should have been
woken with the fixed message.

**Dependencies**: Step 3, Step 4

**Files**: internal/cli/observe.go, internal/cli/observe_unstick.go,
internal/cli/observe_unstick_test.go, internal/observe/watcher.go,
internal/observe/actor.go, internal/observe/actor_test.go,
internal/observe/unstick_store.go, internal/observe/record.go,
internal/observe/import_test.go,
test/functional/features/session-watcher-act.feature,
test/functional/observe_act_steps_test.go,
docs/guides/session-watcher.md, docs/guides/program-results.md

## Implementation Sequence

The steps run in order, in one pull request. Step 4 uses the reason-word
constants step 2 completes, so it follows step 2, and can be built beside
step 3; step 5 needs both step 3 and step 4.
