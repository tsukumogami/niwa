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

retask runs as caller kind `observe` on a live idle, live waiting or stopped-with-entry worker (a pending wake skips the stop), running both the CLI's option checks and `PreStop` (a change to the core's exclusive step-4 arms), the stop's time and turn id returned in the result, the new `PreDeliver` hook, hook refusals returning their reason word, ledger kind `observe`, and a held session's permission prompt admitted unless a question tool is pending, each refusal shown by a retask test.

### Step 5: on an armed host the observer gets a stuck auto session moving

An armed host's observer stops and wakes a session that stood 10 minutes on a dialog with nobody there, recording `act` with retask's state word, finishing pending wakes, recovering `in_flight` after a restart, disarming with `ledger-missing` when `Config.WakeLedgered` finds no entry for a delivered wake, with the import guard proving `Config.Unstick` is the only route to retask.

## Implementation Sequence

The steps run in order, in one pull request. Step 4 uses the reason-word
constants step 2 completes, so it follows step 2, and can be built beside
step 3; step 5 needs both step 3 and step 4.
