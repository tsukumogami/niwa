---
schema: plan/v2
status: Active
execution_mode: multi-pr
split_mode_source: flag
split_rationale: |
  Hard Constraint. Step 7's accuracy check reads the record a released
  watcher writes on real hosts over the days it takes to collect 200
  classified stops per host, so the code from steps 1 to 6 must be merged
  and released before step 7 can run. Step 7 can't share a pull request
  with steps 1 to 6, so the plan can't land as one pull request.
  Steps 1 to 6 are split from one another on Incremental Value: each lands
  behaviour a person can use on its own (one watcher and its log, finished
  by removal's test, every stop class, restart after a kill, a bounded
  record, then corrections and the summary), so each is its own pull
  request.
tracking_level: none
upstream: docs/designs/DESIGN-session-watcher.md
milestone: "Session watcher observes and records"
step_count: 7
---

# PLAN: session-watcher

## Status

Active

## Scope Summary

This plan builds the observing watcher the design describes. It's a hidden
`niwa observe run` process that niwa spawns for itself. A lifetime lock holds
it to one per host. Dispatch starts it, and any niwa command restarts it when
it's missing. Every two minutes it classifies each dispatched session from the
runner's listing, job state, transcript tail and daemon log, and records each
reading under `~/.niwa/observer/`. When it can't tell, it says so. It calls a
session finished or gone only through removal's own exported verdict.

The watcher acts on no session. The plan keeps it that way from the first
step: the watcher package can't import acting code, and its runner wrapper
runs only the listing and the version query. Every step observes and records.
Acting on what the record shows is later work and isn't part of this plan.

## Decomposition Strategy

Walking skeleton. Step 1 crosses the whole path on one dispatched session with
a stub runner. Dispatch writes a marker and spawns the watcher, which takes the
lock, reads the listing and writes the record, and `niwa observe log` prints
the record. The no-act checks land in that first step.

Each later step adds one behaviour on top. Step 2 brings in removal's shared
liveness verdict, so finished means what reap means by it. Step 3 adds every
stop class and the single class-to-state table. Step 4 adds restart after a
kill and the watcher's own exit. Step 5 bounds the record. Step 6 adds
corrections, planted cases and the summary. Step 7 is the accuracy check on
real hosts.

## Steps

### Step 1: A dispatch starts one host watcher whose passes `niwa observe log` shows

**Goal**: After `niwa dispatch`, one detached `niwa observe run` process
holds the host lock and reads the session listing every pass, and `niwa
observe log` prints what it recorded. This crosses the whole path: dispatch
writes the watched marker and spawns `niwa observe run`; the watcher takes
the lifetime lock on `~/.niwa/locks/o-observer.lock`, reads `claude agents
--json --all` once per pass, appends a pass line and a session line under
`~/.niwa/observer/record/`, and `niwa observe log` prints them. It runs on
one dispatched session, with the fake `claude` that the dispatch functional
tests already put on PATH standing in for the runner. In this step the
classes come from the listing alone: working for a live busy row, can't tell
for everything else, with no stop classes yet.

**Acceptance Criteria**:

- [ ] After one `niwa dispatch`, exactly one `niwa observe run` process
  exists (`pgrep -f "niwa observe run" | wc -l` prints 1), and
  `~/.niwa/observer/watched/<session>.json` exists for the dispatched
  session.
- [ ] When six dispatches start at once, exactly one watcher process is
  still running afterwards, and every process that lost the lock exited 0.
- [ ] `niwa observe log --session <id>` prints a session line for that
  session with class `working` when the fake runner lists it as busy with a
  live pid, and a pass line carrying the runner version the fake reported.
- [ ] When the fake runner lists the session with any other shape (a stopped
  row, an unknown `status` value, no row, or output that isn't valid JSON),
  the session line says `can't tell` and gives a reason, never a stop class
  or `working`.
- [ ] The watcher's working directory is `~/.niwa/observer`, and none of its
  open files or children lie inside any instance or job directory.
- [ ] `go test ./internal/observe/...` fails with a message naming the
  import when `internal/observe` imports a package that stops, resumes,
  retasks, destroys, dispatches or attaches a session, and passes without
  such an import.
- [ ] The runner wrapper returns an error for every argument vector besides
  `claude agents --json --all` and `claude --version`, and never starts the
  program for them (a test asserts the fake runner was not run).
- [ ] When the watcher can't be spawned (for example the lock directory is
  unwritable), `niwa dispatch` still exits 0 with the session created and
  prints one extra line saying the watcher didn't start.
- [ ] The watcher reads the listing once per pass however many sessions are
  watched (the fake runner's call log shows one `agents` call for a pass
  with two watched sessions).

**Check**: Run `make test-functional-critical` and see the new `@critical`
scenarios in `test/functional/features/observe.feature` pass: one dispatch
leaves one watcher, six simultaneous dispatches leave one, `niwa observe
log --session <id>` prints the session line and a pass line with the runner
version, and a failed spawn leaves the dispatch exiting 0. Then run
`go test ./internal/observe/... ./internal/cli/...` and see the import test
and the argument-vector test pass. For a manual walkthrough on a scratch
workspace with a fake `claude` first on PATH that answers `agents --json
--all` and `--version`: run `niwa dispatch hello-task --detach`; run
`pgrep -f "niwa observe run" | wc -l` and see `1`; run `niwa observe log`
and see a pass line with the runner version and a session line with class
`working`; run `lsof -p $(pgrep -f "niwa observe run")` and see the working
directory is `~/.niwa/observer` and no path lies inside the instance. The
fake is a local script, with no download and no network.

**Dependencies**: None

**Files**: `internal/observe/`, `internal/observe/runner/`,
`internal/observe/import_test.go`, `internal/cli/observe.go`,
`internal/cli/dispatch.go`, `internal/cli/spawn_detached.go`,
`internal/hostdir/`, `test/functional/features/observe.feature`,
`test/functional/steps_test.go`

**Type**: code

**Complexity**: testable

### Step 2: A stopped session is called finished only when removal's quiet-tree verdict agrees

**Goal**: The watcher stops guessing that a stopped session is finished.
The liveness reading that reap uses moves behind one exported verdict in
`internal/removal`, `removal.ReadLiveness`, and both reap and the watcher
call it. This step also adds the transcript tail reader in
`internal/observe/sources`, since finished needs a clean turn end. A session whose
row is done, with no live pid, a clean turn end at its transcript's tail and
a quiet tree, is recorded as finished; one
with a process still running in its tree is recorded as can't tell with
reason `tree-busy`.

**Acceptance Criteria**:

- [ ] A dispatched worker that stopped while a test run it started is still
  going is recorded as can't tell with reason `tree-busy`, and no pass
  records it as finished while that run lives. `niwa observe log` for the
  session shows the `tree-busy` line.
- [ ] Once that test run ends, the next pass records the session as
  finished, and its marker under `~/.niwa/observer/watched/` is removed.
- [ ] A session whose row is done, whose pid is gone, whose transcript's
  last turn ends cleanly and whose tree has no running process is recorded
  as finished on the first pass that sees it; the same session with no
  clean turn end is recorded as can't tell.
- [ ] With the watcher running, `niwa reap` still removes a finished unit:
  the watcher's process, working directory and open files never keep it, and
  the unit's removal output is the same as with no watcher.
- [ ] A held instance lock (`~/.niwa/locks/i-<hash>.lock`) doesn't delay a
  pass: with the lock held by another process, the pass still completes in
  its usual time and records its readings.
- [ ] Reap's existing unit tests and functional scenarios (for example
  `reap-loss-scan.feature`, `reap-proof-remotes.feature` and
  `reap-config-refusal.feature`) pass with no edits to them, and reap
  removes and keeps the same units as before the move.
- [ ] One process listing taken per pass is shared by every unit that needs
  a verdict: a test that counts calls to removal's process-listing hook sees
  one call for a pass with ten stopped sessions.

**Check**: Run `go test ./internal/removal/... ./internal/cli/...` and see
every package report `ok`, including the existing reap tests with no test
file changed. Then run `make test-functional` and see the new scenarios in
`test/functional/features/session-watcher-finished.feature` pass: one starts
a fake worker whose test run (a child `sleep`) outlives the stopped row and
checks the record says can't tell with `tree-busy`, then ends the `sleep`
and checks the next pass says finished; one holds the instance lock and
checks a pass still completes; one runs `niwa reap` with the watcher up and
checks the finished unit is removed. The existing `reap-*.feature` scenarios
must pass in the same run. The scenarios use the local fake runner and local
process tree, with no network and no download.

**Dependencies**: Step 1

**Files**: `internal/removal/liveness.go`, `internal/removal/liveness_test.go`,
`internal/removal/rule.go`, `internal/cli/reap.go`, `internal/cli/pass.go`,
`internal/cli/job_state.go`, `internal/cli/session_records.go`,
`internal/observe/`, `internal/observe/sources/transcript.go`,
`test/functional/features/session-watcher-finished.feature`

**Type**: code

**Complexity**: testable

### Step 3: every stop class is recorded, and anything unclear is recorded as can't tell
Each stop class, gone included (gone through step 2's `removal.ReadLiveness`), is read from state.json, step 2's transcript tail reader and the daemon log, with sources that disagree, unknown values or an unreadable source or listing recorded as can't tell, and the class list, its mapping to the four states and each class's would-have action kept in one table in `internal/observe` that matches the design's and is the one place the record, `niwa observe` help and the docs cite.

### Step 4: any niwa command restarts a killed watcher, and the watcher ends on its own
After a kill, the next niwa command of any kind starts a new watcher, and the watcher exits after its last watched session is finished or gone.

### Step 5: the record keeps thirty days of stops within its size bound
Day files stay under 64 MiB per host with thirty days of stops kept, and `niwa observe log` filters by session id and by time.

### Step 6: people correct the record and plant cases, and the summary scores it
`niwa observe correct` and `niwa observe plant` record corrections and planted cases, and `niwa observe summary` reports the four accuracy conditions.

### Step 7: each host passes the accuracy check
Each host's summary shows at least 200 classified stops, every planted case right, fewer than 1 in 100 reported wrong, and no more than 1 in 5 can't tell.

## Implementation Sequence

Each step lands in its own pull request, for the reasons the split rationale
gives. Step 1 lands first. Step 2 follows it, and step 3 follows step 2, since
it reads through `removal.ReadLiveness`. Step 5 touches only the record, so it
can run beside steps 2 and 3. Step 4 needs step 2's marker removal, and step 6
needs steps 3 and 5. Step 7 runs last, on real hosts, once steps 1 to 6 have
merged and been released. The plan's owner details each step from step 3 on
once the step before it reaches its terminal.
