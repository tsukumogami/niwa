---
schema: plan/v2
status: Active
execution_mode: multi-pr
split_mode_source: flag
split_rationale: |
  Hard Constraint. Step 8's accuracy check reads the record a released
  watcher writes on real hosts over the days it takes to collect 200
  classified stops per host, so the code from steps 1 to 7 must be merged
  and released before step 8 can run. Step 8 can't share a pull request
  with steps 1 to 7, so the plan can't land as one pull request.
  Steps 1 to 6 are split from one another on Incremental Value: each lands
  behaviour a person can use on its own (one watcher and its log, finished
  by removal's test, every stop class, restart after a kill, a bounded
  record, then corrections and the summary), so each is its own pull
  request.
tracking_level: none
upstream: docs/designs/DESIGN-session-watcher.md
milestone: "Session watcher observes and records"
step_count: 8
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
corrections, planted cases and the summary. Step 7, added later, records
every session on the host that waits on a person, dispatched or not; it
lands with steps 5 and 6. Step 8 is the accuracy check on real hosts.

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

- [x] After one `niwa dispatch`, exactly one `niwa observe run` process
  exists (`pgrep -f "niwa observe run" | wc -l` prints 1), and
  `~/.niwa/observer/watched/<session>.json` exists for the dispatched
  session.
- [x] When six dispatches start at once, exactly one watcher process is
  still running afterwards, and every process that lost the lock exited 0.
- [x] `niwa observe log --session <id>` prints a session line for that
  session with class `working` when the fake runner lists it as busy with a
  live pid, and a pass line carrying the runner version the fake reported.
- [x] When the fake runner lists the session with any other shape (a stopped
  row, an unknown `status` value, no row, or output that isn't valid JSON),
  the session line says `can't tell` and gives a reason, never a stop class
  or `working`.
- [x] The watcher's working directory is `~/.niwa/observer`, and none of its
  open files or children lie inside any instance or job directory.
- [x] `go test ./internal/observe/...` fails with a message naming the
  import when `internal/observe` imports a package that stops, resumes,
  retasks, destroys, dispatches or attaches a session, and passes without
  such an import.
- [x] The runner wrapper returns an error for every argument vector besides
  `claude agents --json --all` and `claude --version`, and never starts the
  program for them (a test asserts the fake runner was not run).
- [x] When the watcher can't be spawned (for example the lock directory is
  unwritable), `niwa dispatch` still exits 0 with the session created and
  prints one extra line saying the watcher didn't start.
- [x] The watcher reads the listing once per pass however many sessions are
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

- [x] A dispatched worker that stopped while a test run it started is still
  going is recorded as can't tell with reason `tree-busy`, and no pass
  records it as finished while that run lives. `niwa observe log` for the
  session shows the `tree-busy` line.
- [x] Once that test run ends, the next pass records the session as
  finished, and its marker under `~/.niwa/observer/watched/` is removed.
- [x] A session whose row is done, whose pid is gone, whose transcript's
  last turn ends cleanly and whose tree has no running process is recorded
  as finished on the first pass that sees it; the same session with no
  clean turn end is recorded as can't tell.
- [x] With the watcher running, `niwa reap` still removes a finished unit:
  the watcher's process, working directory and open files never keep it, and
  the unit's removal output is the same as with no watcher.
- [x] A held instance lock (`~/.niwa/locks/i-<hash>.lock`) doesn't delay a
  pass: with the lock held by another process, the pass still completes in
  its usual time and records its readings.
- [x] Reap's existing unit tests and functional scenarios (for example
  `reap-loss-scan.feature`, `reap-proof-remotes.feature` and
  `reap-config-refusal.feature`) pass with no edits to them, and reap
  removes and keeps the same units as before the move.
- [x] One process listing taken per pass is shared by every unit that needs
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

### Step 3: Every stop class is recorded, and anything unclear is recorded as can't tell

**Goal**: The watcher gives every class the design names, not only working
and finished. Each pass reads, beside the listing: the job's `state.json`
through `internal/jobstate` (whether the job entry exists, and `needsAsk`,
which splits a turn that ended waiting on someone into asked and idle); the
transcript tail, which step 2's reader now also reads for the runner's
rate-limit and request-error lines; and the runner's daemon log, through a
new reader in `internal/observe/sources` that reads the log's last 4 MiB in
a pass with a stopped row to classify and keeps each watched job's last
settle, retire or claim. The watcher's Trees hook carries
`removal.ReadLiveness`'s verdict beside the tree, and whether a row's pid is
still in the pass's process listing, so gone and process died come from the
same one reading per session that step 2 takes. Anything the sources don't
settle is can't tell, with a reason naming what fell short. The class list,
each class's koto-derived state and its would-have action stay in the one
table in `internal/observe/classes.go`; the record's session line carries
the state from it, and `niwa observe` help and a new guide print the table
rendered from it.

**Acceptance Criteria**:

- [x] A row with a live process is recorded as working (status busy, as in
  step 1, whatever its state), waiting on a permission prompt (`waitingFor`
  permission prompt or sandbox request), waiting on a question dialog (input
  needed, dialog open or goal proposal), or turn ended waiting on someone,
  asked or idle (status idle, no `waitingFor`, split by whether the job's
  `state.json` carries `needsAsk`).
- [x] A row with no live process and a quiet tree is recorded as process
  died (the daemon log settles the job `crashed`, or the row's pid is in no
  process of the pass's listing), stopped by a usage limit (the transcript's
  last turn is the runner's `rate_limit` error line), stopped by a failed
  request (a `server_error`, `invalid_request` or `authentication_failed`
  line), retired by the runner (the log retires the job for a reason other
  than its having settled, then settles it `done`), finished (state done, a
  clean turn end, and the log's last word for the job a plain `done`, a
  `killed` or nothing), or stopped on purpose (state stopped and the log
  settles the job `killed`), checked in that order, since the runner settles
  finished and rate-limited jobs `killed` too.
- [x] A session with no row, a gone verdict from `removal.ReadLiveness`
  (which already means no job entry) and a quiet tree is recorded as gone,
  and its marker is removed as a finished session's is. The verdict reaches
  the watcher in the value the Trees hook returns per session; nothing calls
  removal a second time for it.
- [x] Each of these is recorded as can't tell, with its own reason and a
  test: sources that disagree (an idle row with a `waitingFor`, a status with
  no pid, a row with no status whose pid is still live, no row while removal
  finds the session live, state done with no clean turn end); an unknown
  value (`waitingFor`, status, a transcript error kind, a settle reason); an
  unreadable source (the listing, `state.json`, the transcript, the daemon
  log, the process listing, removal's verdict); a job the daemon log shows
  retiring, or claimed again with no settle after; and a stopped row the
  sources don't place.
- [x] The class table in `internal/observe` still matches the design's class
  list, mapping and would-have actions; each session line carries the
  class's koto-derived state from it; `niwa observe` help and
  `docs/guides/session-watcher.md` print the table rendered from it, and a
  test fails when either differs from the rendering.
- [x] The watcher still acts on nothing: step 1's import test and exec
  allowlist pass with no edit, and the daemon log reader only reads (no
  symlink, a regular file the user owns, a byte cap per pass and a line cap)
  and keeps only lines naming a watched job. Reap's unit tests and
  `reap-*.feature` scenarios pass with no test file changed.

**Check**: Run `go test ./internal/observe/... ./internal/cli/...` and see
the classifier's tests cover every class and every can't tell reason above,
the reader's tests read a captured daemon log, and the help and guide
drift tests pass. Then run the functional suite on the new feature and the
existing ones it sits beside, and see the new scenarios
in `test/functional/features/session-watcher-classes.feature` pass: a
session the fake listing shows waiting on a permission prompt is recorded so
with would-have `unstick-dialog`; one whose job the daemon log settles
`killed` is stopped on purpose with `leave-alone`; one whose transcript ends
on a rate-limit line is stopped by a usage limit; one deleted from the Agent
View is gone and loses its marker; and an unreadable daemon log makes a
stopped session can't tell. The existing `observe.feature`,
`session-watcher-finished.feature` and `reap-*.feature` scenarios pass in the
same run. The fakes are local scripts and files, with no network.

**Dependencies**: Step 2

**Files**: `internal/observe/classes.go`, `internal/observe/classify.go`,
`internal/observe/watcher.go`, `internal/observe/record.go`,
`internal/observe/sources/transcript.go`,
`internal/observe/sources/daemonlog.go`,
`internal/observe/sources/jobstate.go`, `internal/observe/reasons.go`,
`internal/observe/render.go`, `internal/cli/observe.go`,
`docs/guides/session-watcher.md`, `docs/designs/DESIGN-session-watcher.md`,
`test/functional/features/session-watcher-classes.feature`,
`test/functional/observe_classes_steps_test.go`

**Type**: code

**Complexity**: testable

### Step 4: any niwa command restarts a killed watcher, and the watcher ends on its own

**Goal**: A killed watcher comes back without a dispatch, and a watcher with
nothing left to watch goes away. Every niwa command, in
`rootPersistentPreRun`, reads `~/.niwa/observer/watched/`; when it holds a
marker, the command probes the lifetime lock without waiting, and when no
watcher holds it, prints one line, starts `niwa observe run` the way dispatch
does and carries on with its own work. A watcher whose pass leaves no marker
writes the flag file `~/.niwa/observer/exiting`, reads the watched directory
once more, records a final pass and exits; a checker that finds the lock held
with that flag set starts a new watcher, which waits for the lock. A checker
that starts one writes the time to `~/.niwa/observer/spawned` and starts no
other while that file is under 60 seconds old, so a watcher that dies before
taking the lock isn't started again by every command. A watcher deletes both
files once it holds the lock. Dispatch's own start goes through the same
check. The watcher still acts on no session.

**Acceptance Criteria**:

- [x] After the watcher is killed, the next niwa command of any kind (`niwa
  list` in the check) that finds a watched-session marker and no lock holder
  prints one line saying it started the session watcher again, and exactly
  one `niwa observe run` process then holds the lock.
- [x] While a live process holds the lifetime lock, a niwa command starts no
  watcher and prints nothing about one. With no marker under
  `~/.niwa/observer/watched/` it starts none, prints nothing and doesn't open
  the lock file, so the check costs a command one directory read; a benchmark
  of the check with no marker and with a live watcher reports its time per
  command.
- [x] A command that starts a watcher writes `~/.niwa/observer/spawned`, and
  while that file is under 60 seconds old and the lock is free no command
  starts another. A file older than that, or one whose time can't be read, is
  ignored. A watcher deletes it, and any `exiting` flag, once it holds the
  lock.
- [x] A watcher whose pass leaves no marker writes `~/.niwa/observer/exiting`,
  reads the watched directory once more, records a final pass (a pass line
  with `"final": true`) and exits 0, which releases the lock. When that rescan
  finds a marker it removes the flag, records no final pass and keeps
  watching, so a final pass line is always the record's last. A marker file the
  watcher can't use still counts as a marker, for the watcher and for the
  check alike, so the two never disagree about whether a watcher is needed.
- [x] A command or dispatch that finds the lock held with the `exiting` flag
  set starts a watcher, which waits for the lock and takes over once the
  exiting one is gone. A dispatch after a watcher exited starts a new one.
- [x] The restarted watcher runs with `~/.niwa/observer` as its working
  directory and holds nothing open in the workspace, the instance or the jobs
  directory, even when the command that started it ran inside an instance, so
  reap's tree guard (a live process whose working directory or an open file
  lies in the instance) never matches it. Reap's unit tests and
  `reap-*.feature` scenarios pass with no test file changed, and step 1's
  import test and the runner's exec allowlist pass with no edit.
- [x] `niwa observe run` never runs the check, since a watcher waiting for
  the lock would otherwise start a copy of itself.

**Check**: Run `go test ./internal/observe/... ./internal/cli/...` and see
the check's tests (no marker, a live holder, a free lock, the `exiting` flag,
a fresh and a stale `spawned` file), the watcher's exit and rescan tests and
the benchmark pass. Then run the functional suite on the new
`test/functional/features/session-watcher-restart.feature` beside
`observe.feature`, `session-watcher-finished.feature`,
`session-watcher-classes.feature` and the `reap-*.feature` scenarios, and see
the new scenarios pass: a watcher killed after a dispatch is started again by
`niwa list`, which prints one line, and the new one runs in its observer
directory with nothing open in the instance; a second `niwa list` prints
nothing and still leaves one watcher; with the lock held by another process
`niwa list` starts none; a watcher whose session is deleted from the Agent
View records it gone, records a final pass and exits, after which `niwa list`
starts none and a new dispatch starts one. The fakes are local scripts and
files, with no network.

**Dependencies**: Step 2

**Files**: `internal/observe/lifecycle.go`,
`internal/observe/lifecycle_test.go`, `internal/observe/watcher.go`,
`internal/observe/record.go`, `internal/hostdir/observer.go`,
`internal/cli/root.go`, `internal/cli/spawn_detached.go`,
`internal/cli/observe.go`, `docs/guides/session-watcher.md`,
`test/functional/features/session-watcher-restart.feature`,
`test/functional/observe_restart_steps_test.go`

**Type**: code

**Complexity**: testable

### Step 5: the record keeps thirty days of stops within its size bound

**Goal**: The record and everything beside it stay under 64 MiB per host
while every stop, correction and planted case of the last thirty days is
kept. The watcher prunes once when it takes the lock and again on the first
pass of each new UTC day. Day files older than thirty days go. If the
directory is still over the bound, the oldest day files are compacted, one
at a time, by dropping their pass lines and keeping every session line,
written to a temporary file and renamed over the day file. The
corrections and planted files count toward the bound and are never
dropped. `niwa observe log` gains `--since` and `--until` beside its session
filter.

**Acceptance Criteria**:

- [x] A day file older than thirty days is deleted at the next prune, and a
  file inside the window is kept.
- [x] With the record over 64 MiB, a prune compacts the oldest day files
  until the total is under the bound. A compacted file holds every session
  line it held before, in order, and no pass line, so the stops the summary
  counts from it are unchanged (a test counts them before and after).
- [x] A torn last line is never rewritten by compaction: the compacted file
  holds only the valid lines, and a file whose temporary copy can't be
  written is left as it was, with the reason in the watcher's own log.
- [x] `niwa observe log --since <time> --until <time>` prints only the pass
  entries in that span, and combines with `--session`. A time that doesn't
  parse is refused with a message naming the accepted forms (RFC 3339, or
  a date).

**Check**: `go test ./internal/observe/... ./internal/cli/...`; the prune
and compaction tests write day files with set times and sizes into a temp
home.

**Dependencies**: Step 1

**Files**: `internal/observe/retention.go`, `internal/observe/record.go`,
`internal/observe/watcher.go`, `internal/observe/log.go`,
`internal/cli/observe.go`, `docs/guides/session-watcher.md`

**Type**: code

**Complexity**: testable

### Step 6: people correct the record and plant cases, and the summary scores it

**Goal**: A person can mark a stop as wrongly classed and register a planted
case, and `niwa observe summary` reports the four accuracy conditions from
the record. `niwa observe correct <session> --at <time> --class <class>`
names a stop entry by its session and the time of its session line and the
class the person says is right, with an optional `--note` giving the
person's reason, kept on the line as the design's `note`. It's refused when
no stop entry has that session and time, or the class isn't in the table. `niwa observe plant
<session> --class <class>` registers a planted case. Both append one line
to `corrections.jsonl` or `planted.jsonl` beside the record, through the same
private-file checks the record uses. The watcher never writes either file.
`niwa observe summary` (and `--json`) counts stops by PRD R9a from the
session lines of dispatched sessions, skipping `listing-unreadable` lines.
It prints the number of stops, the can't-tell count and share, the
corrected count and share, each planted case with the class it should get
and the class its first stop got (or "no stop recorded yet, not judged"),
and whether each of the four conditions holds. A planted case with no stop
recorded is not judged, and it fails the planted condition until it is, so a
mistyped session id or a session niwa didn't dispatch can't pass the bar
unseen (PRD R26).

**Acceptance Criteria**:

- [x] `niwa observe correct` on a recorded stop appends one correction line
  naming the session, the stop's time, the recorded class, the corrected
  class and the note when one is given. The same command on a time that
  isn't a stop of that session, with an unknown class, or with a note over
  1024 bytes, is refused, and nothing is written.
- [x] `niwa observe plant` appends one planted line; the summary lists the
  case with the class it should get and the class it got.
- [x] A planted case with no stop recorded (its stop not yet happened, a
  mistyped id, or a session niwa didn't dispatch) is listed as not judged
  and fails the planted condition; it is never counted as right.
- [x] A functional scenario plants the known cases on a test host (the
  design's Phase 5): dispatched sessions with the fake `claude` are driven
  into a permission prompt, a question dialog, a usage-limit stop, a
  deliberate stop and a clean finish, each is planted with the class it
  should get, and the summary scores every one right and the planted
  condition passing; a case planted on a session with no stop then shows as
  not judged and the condition fails.
- [x] The summary counts a stop once per leaving of working, under the class
  of its first line, can't tell included. A `listing-unreadable` line
  neither starts nor ends a stop, and sessions niwa didn't dispatch count
  toward none.
- [x] The summary's four conditions read: at least 200 stops; every planted
  case classed as planted; fewer than 1 in 100 stops corrected; no more
  than 1 in 5 stops can't tell. Each prints pass or fail, and the record
  passes only when all four do. A test builds records on each side of each
  boundary.
- [x] No code under `internal/observe` that the watcher's pass runs opens
  `corrections.jsonl` or `planted.jsonl` for writing (the import test's
  allowlist stays as it is).

**Check**: `go test ./internal/observe/... ./internal/cli/...`; then the
functional suite on `test/functional/features/session-watcher-classes.feature`,
whose planted-cases scenario passes.

**Dependencies**: Step 3, Step 5

**Files**: `internal/observe/corrections.go`, `internal/observe/summary.go`,
`internal/cli/observe.go`, `docs/guides/session-watcher.md`,
`test/functional/features/session-watcher-classes.feature`,
`test/functional/observe_summary_steps_test.go`

**Type**: code

**Complexity**: testable

### Step 7: every session on the host waiting on a person is recorded, dispatched or not

**Goal**: The design's Decision 5. Each pass reads the job state of every
listing row with a live process and sets `waiting_on_person` on every
session line where the row's `waitingFor` is "permission prompt" or the job
state reads blocked or needs, decided from that state alone. A dispatched
session keeps its class and carries the flag and `watched: true`. A row with
no marker, seen waiting, gets a line with `watched: false` and class
"waiting on a person", and a line with class "not waiting on a person" once
it stops; it is never classed further, and its line names no workspace or
instance. A pass whose listing can't be read records every session last
seen waiting, watched or not, as can't tell. The watcher still acts on
nothing, and a session without a marker never keeps it running.

**Acceptance Criteria**:

- [ ] A listing row niwa didn't dispatch, with `waitingFor` "permission
  prompt", is recorded as "waiting on a person" with `watched: false` and
  `waiting_on_person: true` on the first pass that reads it, with no earlier
  pass needed. The same holds for a row whose job state reads `block`,
  `needs` or state or tempo `blocked`.
- [ ] Once that row reads anything else, the next pass records it as "not
  waiting on a person", and nothing more is written for it while that stays
  so. A row that never waits on a person is never written.
- [ ] A dispatched session at a permission prompt keeps the class "waiting on
  a permission prompt" and carries `waiting_on_person: true`. An idle
  dispatched row whose job state reads blocked or needs keeps its turn-ended
  class and carries the flag; the flag's flip alone writes a line.
- [x] A dispatched session the listing holds more than one row for stays
  can't tell with reason `duplicate-rows`, and carries the flag when any of
  its live rows waits on a person.
- [x] An unreadable job state sets no flag and turns no class the listing
  settled into can't tell.
- [ ] With the listing unreadable, a pass records every session whose last
  line said it waited on a person as can't tell with reason
  `listing-unreadable`, beside the watched sessions.
- [x] A watcher whose only listed sessions have no marker exits as before,
  and a pass records nothing for a session without a marker that doesn't
  wait. A session without a marker that still waits on a person doesn't
  keep the watcher running once the last dispatched session's marker is
  gone.
- [ ] The class table renders the two new classes with their states and
  "leave alone", and the guide's generated tables match it.

**Check**: `go test ./internal/observe/... ./internal/cli/...`; a functional
scenario with the fake `claude` lists a session niwa didn't dispatch at a
permission prompt beside a dispatched worker and sees it in `niwa observe
log` after one pass.

**Dependencies**: Step 3

**Files**: `internal/observe/classes.go`, `internal/observe/classify.go`,
`internal/observe/watcher.go`, `internal/observe/record.go`,
`internal/observe/sources/jobstate.go`, `internal/observe/log.go`,
`docs/guides/session-watcher.md`

**Type**: code

**Complexity**: testable

### Step 8: each host passes the accuracy check
Each host's summary shows at least 200 classified stops, every planted case right, fewer than 1 in 100 reported wrong, and no more than 1 in 5 can't tell.

## Implementation Sequence

Each step lands in its own pull request, for the reasons the split rationale
gives. Step 1 lands first. Step 2 follows it, and step 3 follows step 2, since
it reads through `removal.ReadLiveness`. Step 5 touches only the record, so it
can run beside steps 2 and 3. Step 4 needs step 2's marker removal, and step 6
needs steps 3 and 5. The accuracy check, now step 8, runs last, on real
hosts, once steps 1 to 7 have merged and been released. The plan's owner
details each step from step 3 on once the step before it reaches its
terminal.

Step 7 was added on 2026-12-03, when the merge reviewer settled that every
session on the host waiting on a person is recorded (the design's Decision
5); the accuracy check moved from step 7 to step 8. On the same day the
reviewer had steps 5, 6 and 7 land together in one pull request, since all
three change the record and its reading commands and the accuracy check
needs all of them released.
