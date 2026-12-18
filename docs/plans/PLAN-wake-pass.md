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

`niwa wake status`, `niwa wake log` and `niwa sessions --json` show a due wake on a host without `niwa wake on` as `held`, with who set the switch and when, and the gate refuses an agent's write to `~/.niwa/wake/on`, a wake record or the `needed` stamp.

### Step 4: removal keeps an instance whose session waits on koto until the wait's keep date

The reap keeps a stopped unit whose wait has an unmet item, dated from the earliest `time` item's `at` or from the wait's `recorded_at` plus the keep, and drops the reaped instance's wake record.

### Step 5: a met checks item wakes the session once the pull request's checks finish

The pass reads `checks` items through `PullChecks`, falling back to Actions runs and the commit status on a 403, and wakes on a finished check run.

### Step 6: the pass wakes once per wait record and respects the limits

A second met item on the same wait id, a session stopped by `niwa stop`, the wake limit and the quiet period hold the wake with their reason, and at most eight wakes run at once with the rest logged `deferred`.

### Step 7: a session still running with a met item is held and raises the lost-wake alert after three passes

The pass never stops a running session; it holds it as `running`, then marks it `running-overdue` and raises one alert per wait id through observe's alert route, with status naming what the owner can do.

### Step 8: a niwa watch review whose wait is met gets its follow-up turn

Blocked until the review guard's allow list and the `review-followup` caller kind are on main: the wake runs watch's checks for the review, refuses `head-moved`, and delivers through the review path, replacing the `review-path-missing` hold.

### Step 9: the process-lifetime probe records how long an idle background session stays up

A local VM run of three background jobs (nothing running, a background shell, a Monitor) on the pinned Claude Code version records whether and when each process ends, written into the guide.

### Step 10: a live session waiting on a settled need's question dialog is cleared and woken on an armed host

Blocked on step 9 passing: on a host where `niwa observe arm` is on, the wake stops a live waiting session through retask's stop and delivers its turn, and leaves every other live session alone.
