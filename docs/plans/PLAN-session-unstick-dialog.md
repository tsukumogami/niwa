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

`niwa observe arm` refuses naming each failing accuracy condition or a missing `--guard-reads-wake-record`, `disarm` removes the marker, a daily re-check disarms on regression with a `disarmed` line, and the gate's documentation adds `.niwa-launch/session-state/` to the deny list by name, while the build still has no acting function.

### Step 4: niwa retask accepts the observer as a caller

retask runs as caller kind `observe` on a live idle, live waiting or stopped-with-entry worker (a pending wake skips the stop), running both the CLI's option checks and `PreStop` (a change to the core's exclusive step-4 arms), the stop's time and turn id returned in the result, the new `PreDeliver` hook, hook refusals returning their reason word, ledger kind `observe`, and a held session's permission prompt admitted unless a question tool is pending, each refusal shown by a retask test.

### Step 5: on an armed host the observer gets a stuck auto session moving

An armed host's observer stops and wakes a session that stood 10 minutes on a dialog with nobody there, recording `act` with retask's state word, finishing pending wakes, recovering `in_flight` after a restart, disarming with `ledger-missing` when `Config.WakeLedgered` finds no entry for a delivered wake, with the import guard proving `Config.Unstick` is the only route to retask.

## Implementation Sequence

The steps run in order, in one pull request. Step 4 uses the reason-word
constants step 2 completes, so it follows step 2, and can be built beside
step 3; step 5 needs both step 3 and step 4.
