---
schema: plan/v2
status: Active
execution_mode: multi-pr
split_mode_source: default
split_rationale: |
  Hard Constraint. niwa's launch variables must be released before koto
  v0.57.0 (tsukumogami/koto#1031) refuses signal-less `time` and `checks`
  items at `wait set`, so that step lands and releases on its own ahead of
  the rest. The review step can't merge until the review guard's allow list
  and the `review-followup` caller kind from the watch session roles plan are
  on main, and dialog clearing can't merge until the VM probe passes on the
  pinned Claude Code version. Each step before those gates lands a behaviour
  a person can use on its own.
tracking_level: none
upstream: docs/designs/DESIGN-wake-pass.md
milestone: "wake pass"
step_count: 10
---

# PLAN: wake-pass

## Status

Active

## Scope Summary

This plan builds the wake pass design in niwa. A session niwa started, a
dispatched worker or a `niwa watch` review, that stops on a koto wait gets
one turn once an item of that wait is met or the need it raised is settled.
`niwa wake run` finds those sessions, reads each one's wait through the
workspace's `[session.answers.waits]` command, and delivers the turn through
`niwa retask`'s path as caller kind `wake`. Every wake is held until the
owner runs `niwa wake on` on that host. A session still running is never
stopped; it's held and, past three passes with an item met, raises the
lost-wake alert. Dialog clearing for a live session waiting on a question
comes last and only behind `niwa observe arm`.

Two pieces live in other repositories and are tracked there:
tsukumogami/shirabe#2867 (template waits get an ender) and
tsukumogami/koto#1031 (the `watcher-off` reason, the `item_needs_signal`
refusal and the `closed` field on `need` items). This plan's step 2 must be
released before koto#1031 ships in v0.57.0.

## Decomposition Strategy

Walking skeleton. Step 1 wakes one stopped dispatched worker whose `time`
wait is met, on a host with the switch on. That crosses the whole path:
discovery from the registry and mappings, the `waits` read and `readWaits`,
the wake record under the instance lock, caller kind `wake` in `retaskCore`,
the delivery, and the outcome in the record and the log. Each later step
adds one behaviour on that path:

- the launch variables koto reads;
- the switch-off hold and what status shows for it;
- the removal keep dated from the wait;
- `checks` items read through the forge;
- the limits (once per wait record, the wake limit, the quiet period, a stop
  on purpose, the eight-way bound);
- the running hold and the lost-wake alert;
- review sessions;
- the process-lifetime probe;
- dialog clearing behind the arm.

Step 2 doesn't depend on step 1 and may land first. It's the step koto's
release waits on, so landing it early keeps koto#1031 unblocked.

Tests and guide text go in the step whose behaviour they cover, so no step
leaves its behaviour undocumented in `session-watcher.md`,
`ephemeral-session-instances.md` or `program-results.md`.

The review step is blocked until the review guard's allow list and the
`review-followup` caller kind from `DESIGN-watch-session-roles.md` are on
main. Until then reviews are found and held with reason
`review-path-missing`. Dialog clearing is blocked on the probe in step 9.

## Steps

### Step 1: a stopped dispatched worker with a met time wait gets one turn from the wake pass

**Goal**: A person who has run `niwa wake on` sees a dispatched worker that
stopped on a koto `time` wait woken once the wait's time passes, with no
retask by hand. This crosses discovery, the workspace's `waits` command,
`readWaits`, the wake record under the instance lock, caller kind `wake` in
`retaskCore` and the delivery, run in the functional harness on one fake
dispatched worker whose stand-in `waits` command reports one met `time` item.

**Acceptance Criteria**:

- [ ] With `niwa wake on` run and a stopped dispatched worker whose stand-in
  `waits` command prints a `v1` document with one `time` item whose `at` has
  passed, one run of `niwa wake run` delivers exactly one turn to that
  worker, and the fake claude records the wake's fixed turn text.
- [ ] After the turn, `niwa sessions --json` shows that worker's `wake`
  object with `state` `delivered` and the wait id the stand-in reported, and
  `niwa wake log` shows one line with `event` `delivered` for it.
- [ ] A second run of `niwa wake run` against the same wait id delivers
  nothing more, and the log shows no second `delivered` line.
- [ ] With the stand-in reporting the `time` item's `at` still in the
  future, `niwa wake run` delivers nothing and writes no record.
- [ ] With no `koto` on `PATH`, the pass still runs: it reads waits only
  through the workspace command and never calls koto itself.
- [ ] While the test holds the worker's instance lock, `niwa wake run`
  delivers no turn and no file appears under `~/.niwa/wake/sessions/` for
  that worker. Once the lock is released, the next run delivers the turn and
  writes the record.

**Check**: Run the new `@critical` wake scenario in
`test/functional/features/` with `make test-functional-critical`, and see
the scenario named for the met `time` wait pass, with the fake claude's turn
log holding one wake turn.

**Dependencies**: None

**Files**: `internal/wake/`, `internal/cli/wake.go`, `internal/cli/retask.go`,
`test/functional/features/`

### Step 2: dispatch, watch, resume and retask launches tell koto that niwa's wake pass is the watcher

**Goal**: A koto that understands the flag can tell whether a wait will be
ended by niwa's wake pass, because every session niwa launches carries
`KOTO_WAKE_WATCHER=niwa` and `KOTO_WAKE_WATCHER_ON` naming the switch
marker. Against today's koto nothing changes, so this step is released
before koto v0.57.0.

**Acceptance Criteria**:

- [ ] A worker started by `niwa dispatch` sees `KOTO_WAKE_WATCHER` equal to
  `niwa` and `KOTO_WAKE_WATCHER_ON` equal to the absolute path of
  `~/.niwa/wake/on` in its environment, as the fake claude's recorded
  environment shows.
- [ ] A review started by `niwa watch`, a session brought back by
  `niwa resume` and a worker handed a turn by `niwa retask` see the same two
  values.
- [ ] A value of either variable set in the caller's own environment never
  reaches the launched session: a caller with `KOTO_WAKE_WATCHER=other`
  launches a worker that sees `niwa`.
- [ ] Each launch that writes a session mapping touches
  `~/.niwa/wake/needed`.
- [ ] Against koto v0.56.0, a dispatched worker's `koto wait set` with one
  `time` item exits 0 and `koto wait show --format v1` prints the same
  document it printed from a build of the base commit.

**Check**: Run `go test ./internal/cli/ -run Wake` and the functional
scenario for launch variables, and see the recorded environment of each
of the four launches holding `KOTO_WAKE_WATCHER=niwa`.

**Dependencies**: None

**Files**: `internal/cli/dispatch.go`, `internal/cli/watch_continue.go`,
`internal/cli/resume.go`, `internal/cli/retask.go`

### Step 3: with the switch off, a due wake is held and status says so

**Goal**: On a host where nobody has run `niwa wake on`, a person can see
which sessions a wake is waiting for and why: each due wake is recorded
`held` with reason `switch-off`, and `niwa wake status`, `niwa wake log` and
`niwa sessions --json` say so. A wake that was claimed and never settled is
found and marked lost, not skipped in silence, and the log doesn't grow by
the same refusal on every pass.

**Acceptance Criteria**:

- [ ] With the switch off and a stopped dispatched worker whose stand-in
  `waits` command reports a met `time` item, `niwa wake run` delivers no
  turn. The wake's PreStop writes the worker's record under the instance lock
  with `state` `held`, `reason` `switch-off`, the wait id and the met items.
  `niwa sessions --json` shows that `wake` object, and `niwa wake log` shows
  one `held` line with reason `switch-off`.
- [ ] `niwa wake status` prints the switch (on or off), who set it and when
  as the switch marker records them, and one line per dispatched session with
  a wake record, giving its state, reason and wait id. With the switch never
  set, it says the switch is off and names no one.
- [ ] A `held` record never replaces a `delivered` or `sent-unconfirmed`
  record for the same wait id, nor a `claimed` record whatever its wait id.
  Once the switch is turned on, the next run delivers the held wake and the
  record moves to `delivered`.
- [ ] A run that finds the session's record `claimed`, whatever its wait id,
  while it holds the instance lock, marks the record `spent` and logs one
  `outcome-lost` line with the session and the record's own wait id. It sends
  no turn, and no later run sends one for that wait id. The pass passes a `claimed` record to
  the wake's hooks rather than skipping it before the lock.
- [ ] `retaskCore` no longer discards an error from a caller's PostCommit
  hook. It writes the error to stderr with the session id and the caller kind,
  for every caller kind, and the run's result is unchanged. A wake whose
  rollback failed leaves its claim, and the next run marks it `spent` as
  above.
- [ ] A `refused` or `held` line isn't written again while its session, wait
  id and reason all match the last line logged for that session. A pass that
  meets the same refusal again writes nothing; one where any of the three
  changes writes a new line.
- [ ] The gate refuses an agent's write to `~/.niwa/wake/on`, to a file
  under `~/.niwa/wake/sessions/` and to `~/.niwa/wake/needed`, with a reason
  naming the wake pass's files.
- [ ] Unit tests cover: a `liveIdle` session sent through `retaskCore` with
  caller kind `wake` is refused and nothing is stopped or sent;
  `wakeCandidates` skips a watch-origin mapping and a session with no launch
  record; and `runWakePass` with the switch off delivers nothing and writes
  the `held` record.

**Check**: Run the new `@critical` switch-off scenario in
`test/functional/features/` with `make test-functional-critical`. See the
worker's `wake` object in `niwa sessions --json` read `held` with reason
`switch-off`, `niwa wake status` name the switch as off, and the fake
claude's turn log hold no wake turn until `niwa wake on` runs. Then see one
wake turn after the next run.

**Dependencies**: Step 1

**Files**: `internal/wake/`, `internal/cli/wake.go`,
`internal/cli/wake_hooks.go`, `internal/cli/retask.go`, `internal/gate/`,
`docs/guides/session-watcher.md`, `docs/guides/program-results.md`,
`test/functional/features/`

### Step 4: removal keeps an instance whose session waits on koto until the wait's keep date

**Goal**: A stopped dispatched worker parked on a koto wait keeps its
instance through the reap, so the wake pass still has somewhere to send the
turn. The keep says which wait holds the unit and when a person should look
at it again, and a wait niwa can't read keeps the unit rather than letting it
go. Once the instance is removed, by the reap or by a person's `niwa
destroy`, `niwa cleanup` or `niwa reset`, its sessions leave no wake record
behind.

**Acceptance Criteria**:

- [ ] When the hold check judges a unit, `unitSessionFacts` asks the
  workspace's `[session.answers.waits]` command about each session mapped to
  the unit, on the unit's existing 20-second answer gate, and asks again in
  the re-read after the flip to `removing`. The answer arrives on a new
  `SessionFacts.KotoWait`. The removal keep never calls the forge and never
  reuses the wake pass's last read.
- [ ] A wait in effect keeps the unit whatever its items say, met or not,
  with a `held` keep whose evidence is `held by session <id>: waits on koto
  (<wait id>)`. The keep's look-again date is fixed by the wait, never by the
  time of the reap: the earliest `time` item's `at` when the wait has one,
  and otherwise the wait's `recorded_at` plus the keep length below. An `at`
  in the future is trusted as the date. `wake.ReadWaits` reads the wait's
  `recorded_at` for this, which step 1 didn't need. A date that can't be parsed (an `at`
  or a missing or unparseable `recorded_at`) gives no date, and the keep is
  due at once.
- [ ] The kept line uses the wording every dated keep already prints, for
  example `niwa: kept test-ws-7: held: hold check: held by session <id>:
  waits on koto (w-0123456789ab); look again 2026-12-26T12:00:00Z`, with `,
  due` appended once the date has passed. Past the date the keep still keeps,
  as every dated session keep does. The unit goes only once koto reports no
  wait in effect, the session is deleted, or a person removes it by hand.
- [ ] The keep length comes from a new optional `[session.removal]
  wait_keep` key, a positive Go duration such as `"336h"`. Left out, it is
  336h, the 14 days `KeepReview` already gives niwa's own wait record and an
  interactive mode. A value that doesn't parse or isn't positive is a
  configuration error naming the key, as `trim_after` is.
- [ ] A waits read that can't be told keeps the unit with a `could not
  check` keep, `session <id>: its koto wait can't be read (<reason>)`, looked
  at again `AnswerReview` (one hour) after the ask, as the mode command's
  can't-tell keep is. A workspace configuration that can't be read is can't
  tell. A workspace with no `[session.answers.waits]` table isn't: it adds no
  keep and no error, and niwa's own wait record decides as it does today.
- [ ] Any one keep keeps the unit. A separate change will add a keep for a
  session's open asks, and the two compose: either one, alone or with the
  other, keeps the unit, and each prints its own kept line. Neither change
  may make one keep's presence or absence suppress the other.
- [ ] Every removal route (the reap, `niwa destroy`, `niwa cleanup`, `niwa
  reset`, and the cleanup after a failed dispatch or a discarded `niwa
  watch` stage) removes the wake record of each session mapped to the
  instance with `wake.RemoveRecord`. It does this after the instance directory
  is gone, under the instance lock the route already holds, and before the
  on-reap command and the session record are settled. A record already gone
  is no error. A failed removal prints a warning naming the session and
  doesn't fail the route. The record is never removed before the directory:
  a removal that then stopped would lose a live wake. A crash between the two
  leaves a record for a missing instance, which nothing can wake, and which a
  later pass that finds it `claimed` under the lock spends as lost, as step 3
  does.
- [ ] `niwa reap --verdict-only` shows the koto wait keeps and the
  can't-tell keep without removing anything or touching a wake record.
- [ ] Unit tests cover `sessionKeeps` for a wait in effect with and without
  a `time` item, a future `at`, an unparseable `at` and a missing
  `recorded_at`, a can't-tell read, the unconfigured workspace, a `wait_keep`
  value and its load-time refusals, a koto wait keep beside a wait-record
  keep, and the record removal running after the directory is gone and never
  before it.

**Check**: Run the new `@critical` scenario in `test/functional/features/`
with `make test-functional-critical`. A stopped dispatched worker whose
stand-in `waits` command reports a wait in effect with a `time` item is kept
by `niwa reap`, which prints the `waits on koto` kept line with that item's
`at` as the look-again date. With the stand-in switched to report no wait,
the next `niwa reap` removes the instance, and the session's file under
`~/.niwa/wake/sessions/` is gone.

**Dependencies**: Step 1

**Files**: `internal/wake/waits.go`, `internal/removal/session_keep.go`,
`internal/cli/removal_facts.go`, `internal/cli/destroy_session.go`,
`internal/config/session.go`, `docs/guides/ephemeral-session-instances.md`,
`docs/guides/session-watcher.md`, `test/functional/features/`

### Step 5: a met checks item wakes the session once the pull request's checks finish

The pass reads `checks` items through `PullChecks`, falling back to Actions runs and the commit status on a 403, and wakes on a finished check run.

### Step 6: the pass wakes once per wait record and respects the limits

A second met item on the same wait id, a session stopped by `niwa stop`, the wake limit and the quiet period hold the wake with their reason, and at most eight wakes run at once with the rest logged `deferred`.

### Step 7: a session still running with a met item is held and raises the lost-wake alert after three passes

The pass never stops a running session; it holds it as `running`, then marks it `running-overdue` and raises one alert per wait id through observe's alert route, with status naming what the owner can do. The same route raises one alert for each `outcome-lost` line, the dead claim step 3 marks `spent`.

### Step 8: a niwa watch review whose wait is met gets its follow-up turn

Blocked until the review guard's allow list and the `review-followup` caller kind are on main: the wake runs watch's checks for the review, refuses `head-moved`, and delivers through the review path, replacing the `review-path-missing` hold.

### Step 9: the process-lifetime probe records how long an idle background session stays up

A local VM run of three background jobs (nothing running, a background shell, a Monitor) on the pinned Claude Code version records whether and when each process ends, written into the guide.

### Step 10: a live session waiting on a settled need's question dialog is cleared and woken on an armed host

Blocked on step 9 passing: on a host where `niwa observe arm` is on, the wake stops a live waiting session through retask's stop and delivers its turn, and leaves every other live session alone.
