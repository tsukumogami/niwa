---
schema: plan/v2
status: Active
execution_mode: single-pr
split_mode_source: none
tracking_level: none
upstream: docs/designs/DESIGN-session-person-alert.md
milestone: "Session person alert"
step_count: 7
---

# PLAN: Session person alert

## Status

Active

## Scope Summary

The session watcher sends a person an alert over ntfy when any session the
runner's listing shows, dispatched or not, waits on a permission prompt or a
question dialog. The alert names the session and what it waits on, repeats
every 15 minutes while the wait lasts, ends with one cleared message, and
never approves or answers anything. A host with a route configured keeps its
watcher running with no dispatched session; a host without one behaves as it
does today.

## Decomposition Strategy

**Walking skeleton.** Step 1 crosses every integration the design adds, on one
session: `niwa observe alert set` writes the route file, the route file keeps
the watcher running with no dispatch marker, an unmarked live listing row goes
through the existing classifier as an unwatched entry, the planner decides a
first alert, and the ntfy sender posts it to a local HTTPS server. Everything
past that one path (permission prompt text, repeats, clearing, the can't-tell
rules, faults, the no-route guarantees, the withhold setting and the guide)
thickens a path that already runs. Each later step adds one behaviour a person
can see, and the whole plan lands as one pull request.

## Steps

Every path below was checked against main. Paths marked "new" don't exist
yet. The runner's listing code is in `internal/observe/runner/`, not
`internal/runner/`. Functional scenarios can't wait two minutes for a second
pass: the suite gets a next pass by restarting the watcher, whose first pass
runs at start (see `test/functional/observe_finished_steps_test.go`). Timing
across passes is therefore checked in unit tests with an injected clock,
and functional scenarios check what one pass, or one restart, does.

### Step 1: an undispatched session on a question dialog alerts a configured ntfy route

**Goal**: With a route set by `niwa observe alert set` and no dispatched
session on the host, the watcher starts, lists one live session niwa didn't
dispatch whose job state is a question dialog, records it as `watched: false`,
and posts one alert to a local HTTPS ntfy stand-in on that pass. This
crosses the alert command, the route file as the watcher's reason to run, the
listing's unwatched entries, the classifier, the planner and the sender, on the
functional suite's fake `claude`.

**Acceptance Criteria**:

- [ ] `niwa observe alert set --include-text` with an `https://` topic URL on
  stdin exits 0, prints no part of the URL, and leaves
  `~/.niwa/observer/watched/alert-route` at mode 0600, holding `schema`,
  `kind: "ntfy"`, `url`, `withhold_text: false`, and `ca_file` copied from
  the caller's `SSL_CERT_FILE` when it is set.
- [ ] The same command given an `http://` URL, a malformed one, or no
  `--include-text`/`--withhold-text` choice, exits non-zero with a message
  that names the problem without echoing the URL, and writes no route file.
- [ ] `HasMarkers` returns true for a watched directory that holds only
  `alert-route`, in the same single directory read; `ReadMarkers` still
  returns no marker for it.
- [ ] After `alert set` with no watcher running, exactly one watcher is
  running (started through `ensureWatcher`), and `niwa observe log` shows a
  session line for the undispatched session with `watched: false`,
  `waiting_on_person: true` and the question-dialog class.
- [ ] The watcher's launch environment is today's `observerEnvKeys` list
  whether or not a route exists; the sender trusts the stand-in's
  certificate only because the route file's `ca_file` names it.
- [ ] The stand-in receives one POST on the watcher's first pass. Its body
  names the session's label, the first 8 characters of its session id, the
  host name and the words "question dialog"; it carries a `Title` header and
  no `Authorization` header (no token was given).
- [ ] A unit test drives two passes through the watcher with a fake listing
  and a fake `Send`, and the second pass sends nothing. In this step the
  accepted first alert may live in the watcher's memory; step 3 makes it
  survive a restart.
- [ ] With no route file, the existing scenario "the watcher records nothing
  for a session niwa didn't dispatch" still passes unchanged, as does
  `TestRunEndsWhileAnUndispatchedSessionStillWaits`.

**Check**: `go test ./internal/observe/... ./internal/cli/... ./internal/hostdir/...`
passes, then `make test-functional-critical` passes with a new `@critical`
scenario in `test/functional/features/observe_alert.feature`. The scenario sets a
route pointing at a local TLS stand-in (its certificate passed through
`SSL_CERT_FILE` to `alert set`), has the fake `claude` list one undispatched
session in the question-dialog state, and finds one POST in the stand-in's
log naming the session and "question dialog".

**Dependencies**: None

**Files**: `internal/hostdir/observer.go` (route path and alert directory),
`internal/observe/alert_route.go` (new: route type, strict read, write),
`internal/observe/lifecycle.go` (`HasMarkers`),
`internal/observe/watcher.go` (`Config.Send`, unwatched entries in `Pass`,
the send step), `internal/observe/alert.go` (new: planner, first alerts
only), `internal/observe/alert_text.go` (new: title and body, no redaction
yet), `internal/observe/ntfy/ntfy.go` (new: sender and transport from the
route file), `internal/observe/runner/listing.go` (`Row.Cwd`, `Row.Name`),
`internal/cli/observe.go` (`alert` command group, `Send` in
`observerConfig`), `internal/cli/observe_alert.go` (new: `alert set`),
`test/functional/features/observe_alert.feature`,
`test/functional/observe_steps_test.go` (question-dialog variant of the
undispatched-session step), `test/functional/observe_alert_steps_test.go`
(new: route and stand-in steps), `test/functional/ntfy_fake_server_test.go`
(new: TLS stand-in that logs POSTs, modelled on
`test/functional/infisical_fake_server.go`); tests beside each in
`internal/observe/lifecycle_test.go`, `internal/observe/watcher_test.go`,
`internal/observe/runner/listing_test.go`, `internal/cli/observe_test.go`
and new `_test.go` files for the new files.

### Step 2: a permission prompt in an undispatched session alerts with its tool and cleaned command

**Goal**: An undispatched session waiting on a permission prompt is classed
exactly as a dispatched one would be, and its alert carries the tool name and
the pending command after control characters are stripped, credential-shaped
runs are redacted and the text is cut to its limit. Every line the feature
writes parses with main's `parseRecordLine`.

**Acceptance Criteria**:

- [ ] The same listing row, job state and transcript, classed once behind a
  dispatch marker and once as an unwatched entry, give the same class and the
  same `waiting_on_person` value.
- [ ] The unwatched entry's transcript is named through `Config.Transcript`
  with the row's `cwd` standing in for the instance path; a row whose `cwd`
  is the home directory still has its transcript read.
- [ ] A permission prompt for `Bash` whose command holds `API_TOKEN=abc123`,
  `--password hunter2`, an `Authorization: Bearer x` header, a 40-character
  run of letters and digits and an escape sequence produces an alert body
  that names `Bash`, shows each of the four values as `[redacted]`, and
  contains no control character.
- [ ] A 300-character command arrives cut at 200 characters followed by
  `[cut]`, after redaction, so a secret that straddles the limit never shows
  in part; a 100-character label arrives cut at 64; the `Title` header holds
  only printable ASCII.
- [ ] A listing row whose `cwd` isn't absolute and clean, or whose session
  id fails `runner.BareName`, gets no transcript read: a transcript planted
  at the path such a value would name is never opened, and no alert carries
  its text. A transcript that is a symlink or not owned by the user is not
  read.
- [ ] With a route set and acting armed in a unit test, no decision line
  names an undispatched session and `Config.Unstick` is never called for
  one; a dispatched session's decision lines are the same with and without
  a route.
- [ ] Every session line an unwatched entry produces round-trips through
  `parseRecordLine`: `kind: "session"`, a `session` that passes
  `runner.BareName`, a non-empty `class`, and `watched: false` written out.
  The pass line's `unchanged` includes unwatched sessions' short ids and its
  `counts` counts watched entries only. The `SessionLine` comment in
  `record.go` says when a line is unwatched.
- [ ] `niwa observe summary` prints the same figures with `watched: false`
  lines present as without them, and a listing row with no live process gets
  no record line.
- [ ] No record line, log line or alert-store file contains the command, the
  question or the label.
- [ ] If niwa#822 (due-question-wake) has landed, a test shows its notice
  reader is never called for an unwatched entry and never reads
  `alert-route` as a marker; if it hasn't, #822 adds that test.

**Check**: `go test ./internal/observe/...` passes with the cases above;
then the step 1 scenario, with the fake `claude` and a planted transcript
reporting a permission prompt instead, finds a POST body naming `Bash` and
the redacted command.

**Dependencies**: Step 1

**Files**: `internal/observe/watcher.go` (unwatched transcript path,
`readPending` for unwatched entries, decide skipped, pass-line counts),
`internal/observe/alert_text.go` (cleaning, redaction, cut),
`internal/observe/record.go` (`SessionLine` comment only),
`internal/observe/summary.go` (unchanged; its test gains the unwatched
case); tests in `internal/observe/watcher_test.go`,
`internal/observe/summary_test.go`, `internal/observe/alert_text_test.go`
(new) and a record round-trip test beside `record.go`;
`test/functional/observe_alert_steps_test.go` (permission-prompt variant).

### Step 3: a wait repeats every 15 minutes and ends with one cleared message, across a watcher restart

**Goal**: Each wait's alert state lives in a per-session store that survives
a restart, so repeats fall due at 15, 30 and 45 minutes from the first
accepted alert, a clear sends one cleared message only when an alert went
out, and a restarted watcher neither repeats a first alert nor drops a
pending clear.

**Acceptance Criteria**:

- [ ] The alert store writes one 0600 file per session at
  `~/.niwa/observer/alert/<session id>.json`, named only by an id that passes
  `runner.BareName`, holding a schema string, the class, the pending call's
  id, the first-alert time, the count of accepted repeats and whether a
  cleared message is owed, and nothing else. Reading refuses a symlink, a
  file not owned by the user, group or other access, or a file over the
  size bound, as `unstick_store.go` does.
- [ ] With an injected clock, the planner sends a first alert on the first
  pass that records a dialog class, a repeat on the first pass at or after
  15, 30 and 45 minutes from the first accepted alert, and nothing between.
- [ ] A class change to anything but can't tell, or the session missing from
  a readable listing, sends one cleared message when an alert was accepted
  for the wait and none when none was; the store file goes once the clear is
  accepted or none was owed.
- [ ] A watcher restarted mid-wait sends no second first alert and keeps the
  repeat clock; one restarted after a clear whose message wasn't yet
  accepted sends it once.
- [ ] Sends run after the pass's record lines are written, cleared messages
  first, then first alerts, then repeats.
- [ ] Removing the in-memory first-alert state from step 1 leaves step 1's
  tests passing.

**Check**: `go test ./internal/observe/...` passes with an
`alert_test.go` table that walks each timing case and an
`alert_store_test.go` that covers the strict read; then a functional
scenario sets a route, lets one pass alert, restarts the watcher (the
suite's next-pass step), and finds still exactly one POST in the stand-in's
log; after the fake `claude` stops listing the session and the watcher is
restarted again, the log holds one more POST whose body says the wait
cleared.

**Dependencies**: Step 2

**Files**: `internal/observe/alert_store.go` (new),
`internal/observe/alert.go` (repeats and clears),
`internal/observe/watcher.go` (store read and write around the send step),
`internal/hostdir/observer.go` (alert directory, if step 1 didn't add it);
tests in `internal/observe/alert_test.go` and
`internal/observe/alert_store_test.go` (new);
`test/functional/features/observe_alert.feature` and
`test/functional/observe_alert_steps_test.go`.

### Step 4: can't-tell passes, unreadable listings and a new pending call follow the wait rules

**Goal**: The planner holds the PRD's rules for passes that can't see the
wait clearly, and tells one wait from the next by the pending call's id.

**Acceptance Criteria**:

- [ ] A wait recorded, then can't tell for two passes, then a pass whose
  listing is unreadable (the pass line's `unreadable`), then recorded again
  sends no cleared message and no new first alert, and a repeat that fell
  due during those passes is sent on the pass that records the wait again.
- [ ] An unreadable listing changes no store file and starts no wait.
- [ ] A session that answers one prompt and stops on another with a new
  pending call id within one pass gets a first alert for the new prompt and
  no cleared message for the old one; the same holds for a move from a
  permission prompt to a question dialog.
- [ ] A permission prompt whose pending call can't be read alerts with "detail
  unreadable" and an empty call id, and a later pass that reads the id
  doesn't start a second wait.

**Check**: `go test ./internal/observe/...` passes with these cases added to
the planner's table in `internal/observe/alert_test.go`; each case drives
the planner through a list of pass readings and the injected clock and
compares the sends and the stored state.

**Dependencies**: Step 3

**Files**: `internal/observe/alert.go`, `internal/observe/alert_test.go`,
`internal/observe/alert_text.go` ("detail unreadable").

### Step 5: an unreachable or refusing route logs one fault line per kind, keeps each pass within 10 seconds, and alert test reports the outcome

**Goal**: A broken route changes nothing but one log line per fault kind,
never holds a pass past its budget, never leaks the topic URL, and
`niwa observe alert test` tells the operator what happened.

**Acceptance Criteria**:

- [ ] Against local servers that accept, answer 4xx or 5xx, never answer,
  and close the connection, the sender returns sent, `refused`, `timed-out`
  and `unreachable`; a redirect is refused and not followed; a route file
  that is missing, a symlink, not owned by the user, group- or
  other-readable or over the size bound gives `credential-missing`.
- [ ] Each fault kind is logged once per watcher lifetime through
  `reportFault` with `alert` as the source, however many passes hit it, and
  one more line appears when the kind changes. A faulted send stays due and
  is sent on the first pass after the route works again.
- [ ] With 20 alerts due and a server that never answers, the send step
  returns within 10 seconds plus a small margin, each send getting at most 5
  seconds of what's left; the record lines for that pass were already
  written.
- [ ] A forced network failure whose Go error contains the topic URL puts no
  part of the URL or token in the watcher's log, or in the output of
  `alert set` or `alert test`.
- [ ] `niwa observe alert test` sends one alert through the same `Send` the
  watcher uses and prints `delivered`, or the fault kind, exiting non-zero on
  a fault.
- [ ] A proxy given to `alert set` through `HTTPS_PROXY` is stored in the
  route file and used by the sender (a local CONNECT proxy sees the ntfy
  host name and not the topic path); `NO_PROXY` naming the host bypasses
  it.

**Check**: `go test ./internal/observe/... ./internal/cli/...` passes, with
`internal/observe/ntfy/ntfy_test.go` running the sender against
`httptest` TLS servers for each outcome and the send-step budget test in
`internal/observe/watcher_test.go` timing 20 sends against a silent server;
then a functional scenario runs `alert test` against the stand-in once
accepting (prints `delivered`) and once refusing (prints `refused`).

**Dependencies**: Step 4

**Files**: `internal/observe/ntfy/ntfy.go` and `ntfy_test.go`,
`internal/observe/watcher.go` (send budget, `reportFault` use),
`internal/observe/alert_route.go` (strict read faults),
`internal/cli/observe_alert.go` (`alert test`),
`internal/cli/observe.go` (`Send` shared by the watcher and `alert test`);
tests in `internal/observe/watcher_test.go` and
`internal/cli/observe_test.go`; `test/functional/features/observe_alert.feature`
and `test/functional/observe_alert_steps_test.go`.

### Step 6: the watcher outlives the last dispatched session with a route and exits after alert remove, while a host with no route keeps today's start, exit, environment and check cost

**Goal**: The route file is the watcher's reason to run, and removing it
returns the host to today's lifecycle exactly.

**Acceptance Criteria**:

- [ ] With a route and a dispatched session, the watcher is still running
  after the last dispatched session is recorded finished and its marker
  goes; `leave()` keeps it while `alert-route` is there.
- [ ] With a route and no watcher, any niwa command's restart check starts
  one; a killed watcher comes back on the next command.
- [ ] `niwa observe alert remove` deletes the route file, prints nothing
  of the URL, and the watcher exits after the next pass that finds neither a
  marker nor the route, writing its final pass line. A running watcher is
  never restarted by `alert set` or `alert remove`; a route set while it
  runs is used at its next send.
- [ ] With no route, `TestWatcherNeededWithNoMarkerOpensNoLock` and the
  restart check's one-directory-read cost hold unchanged,
  `TestRunEndsWhileAnUndispatchedSessionStillWaits` passes, and the watcher
  makes no outbound request.
- [ ] The watcher's launch environment (`observerEnv`) is identical with and
  without a route, and the `claude` processes the runner starts carry the
  same environment they do today.
- [ ] If niwa#822 has landed, a session kept by its kept marker is never
  also an unwatched entry, and the watcher exits once the last kept marker
  drops with no route; if it hasn't, #822 adds that test.

**Check**: `go test ./internal/observe/... ./internal/cli/...` passes, with
the lifecycle cases in `internal/observe/lifecycle_test.go` and the
environment case in `internal/cli/spawn_detached_test.go`; then
`make test-functional-critical` passes with a scenario in
`test/functional/features/observe_alert.feature` that sets a route with no
dispatched session, sees the watcher still running after a pass, runs
`alert remove`, restarts the watcher and sees it exit with a final pass
line. The case where the last dispatched session finishes while a route is
set runs in `internal/observe/lifecycle_test.go`, where the session's end
can be timed without a real worker.

**Dependencies**: Step 5

**Files**: `internal/observe/lifecycle.go`, `internal/observe/watcher.go`
(`leave`), `internal/cli/observe_alert.go` (`alert remove`),
`internal/cli/spawn_detached.go` (unchanged list; test only); tests in
`internal/observe/lifecycle_test.go`,
`internal/cli/spawn_detached_test.go`,
`internal/observe/runner/runner_test.go`;
`test/functional/features/observe_alert.feature` and
`test/functional/observe_alert_steps_test.go`.

### Step 7: withhold-text, priority and the tokenless warning behave as set, and the guide and functional scenarios cover alerting

**Goal**: The operator's choices at `alert set` show in what the person
receives, and the guide tells an operator everything they need to set
alerting up and read its faults.

**Acceptance Criteria**:

- [ ] With `--withhold-text`, the title and body carry only the short id,
  the host and the kind of wait: no label, tool, command or question.
- [ ] `--priority 1` to `5` sets the ntfy `Priority` header; a value outside
  that range is refused without writing the route; no flag sends ntfy's
  default.
- [ ] A topic given with no token makes `alert set` print one warning, on
  any server; a token goes as `Authorization: Bearer` and is never printed.
- [ ] `docs/guides/session-watcher.md` gains a section on alerting: setting a
  route, choosing a long random topic, the read leak and `--withhold-text`,
  the include-or-withhold choice `alert set` requires, ntfy.sh's daily
  limit, each fault line and what to do about it, rerunning `alert set`
  after a proxy or certificate change, and that alerting covers only
  sessions the runner's listing shows.
- [ ] `test/functional/features/observe_alert.feature` has `@critical` scenarios
  for `alert set` (including its refusals), `alert test` and `alert
  remove`, each with its own setup that dispatches no session.

**Check**: `go test ./...` and `make test-functional-critical` pass; the
withheld scenario's stand-in log holds a body with the short id, host and
"question dialog" and none of the label or question (a question dialog,
since a permission prompt takes two passes two minutes apart; the withheld
permission prompt runs in `internal/observe/alert_text_test.go`); the guide's new
section names every flag of `alert set`, `alert test` and `alert remove`.

**Dependencies**: Step 6

**Files**: `internal/cli/observe_alert.go`, `internal/observe/alert_text.go`,
`internal/observe/ntfy/ntfy.go`, `docs/guides/session-watcher.md`,
`test/functional/features/observe_alert.feature`,
`test/functional/observe_alert_steps_test.go`; tests in
`internal/cli/observe_test.go` and `internal/observe/alert_text_test.go`.

## Implementation Sequence

The steps run in order, each on top of the last. Step 1 opens the whole path
and every later step thickens it. Each step's check runs from the plan alone;
a builder who learns something in one step that changes a later step's
criteria updates the plan in the same pull request.
