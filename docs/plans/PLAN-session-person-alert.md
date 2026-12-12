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

### Step 1: an undispatched session on a question dialog alerts a configured ntfy route

**Goal**: With a route set by `niwa observe alert set` and no dispatched
session on the host, the watcher starts, lists one live session niwa didn't
dispatch whose job state is a question dialog, records it as `watched: false`,
and posts one alert to a local HTTPS ntfy stand-in within one pass. This
crosses the alert command, the route file as the watcher's reason to run, the
listing's unwatched entries, the classifier, the planner and the sender, on the
functional suite's fake `claude`.

**Acceptance Criteria**:

- [ ] `niwa observe alert set --include-text` with an `https://` topic URL on
  stdin exits 0, prints no part of the URL, and leaves the route file at mode
  0600.
- [ ] The same command given an `http://` URL, or given no
  `--include-text`/`--withhold-text` choice, exits non-zero with a message that
  names the problem without echoing the URL.
- [ ] With the route set and no dispatch marker, a watcher is running after
  `alert set` (started if none was running, restarted if one was), and
  `niwa observe log` shows a line for the undispatched session with
  `watched: false` and `waiting_on_person: true`.
- [ ] The watcher's environment carries `SSL_CERT_FILE` from the caller only
  because a route exists, so it trusts the stand-in's certificate; with no
  route, the watcher's environment is the same list of variables as today.
- [ ] The local server receives one POST after the first pass that sees the
  wait, and no second POST after the pass that follows it (repeats at 15
  minutes are step 3's; here the planner may keep the accepted first alert in
  the watcher's memory, and step 3 makes it survive a restart). The POST's body names the session's label, its short
  session id, the host name and the words "question dialog".
- [ ] With no route file, the existing scenario "the watcher records nothing
  for a session niwa didn't dispatch" still passes unchanged.

**Check**: Run `make test-functional` with the new `@critical` scenario in
`test/functional/features/observe.feature` that sets a route pointing at the
suite's local TLS server (its certificate passed through `SSL_CERT_FILE`),
lists one undispatched session in the question-dialog state from the fake
`claude`, and waits for two passes. The scenario passes, and its server log
shows exactly one POST naming the session and "question dialog".

**Dependencies**: None

**Files**: `internal/cli/observe.go`, `internal/cli/observe_alert.go`,
`internal/cli/spawn_detached.go`, `internal/observe/`,
`internal/observe/ntfy/`, `internal/runner/`, `test/functional/features/observe.feature`

### Step 2: a permission prompt in an undispatched session alerts with its tool and cleaned command

**Goal**: An undispatched session waiting on a permission prompt is classed
exactly as a dispatched one would be, and its alert carries the tool name and
the pending command after control characters are stripped, credential-shaped
runs are redacted and the text is cut to its limit.

**Acceptance Criteria**:

- [ ] The same listing row, job state and transcript, recorded once behind a
  dispatch marker and once as an unwatched entry, give the same class and the
  same `waiting_on_person` value.
- [ ] A permission prompt for `Bash` whose command holds a token-shaped string
  and an escape sequence produces an alert body that names `Bash`, shows the
  command with the token replaced by the redaction marker, and contains no
  control character.
- [ ] A pending command longer than the alert's text limit appears cut at the
  limit with the cut marker, after redaction, so a secret that straddles the
  limit never shows in part.
- [ ] A listing row whose working directory or session id fails the name
  check gets no transcript read: a test transcript planted at the path such a
  value would name is never opened, and no alert carries its text.
- [ ] An unwatched entry never reaches the decide or act path: with a route
  set and acting armed, no decision line names an undispatched session.
- [ ] A dispatched session's decision lines are the same with and without a
  route configured, `niwa observe summary` prints the same figures with
  `watched: false` lines present as without them, and a listing row with no
  live process gets no record line.

**Check**: Run the `internal/observe` and `internal/runner` unit tests for the
cases above and see them pass; then run the step 1 scenario with the fake
`claude` reporting a permission prompt instead, and see the server's POST body
name `Bash` and the redacted command.

**Dependencies**: Step 1

**Files**: `internal/observe/`, `internal/runner/`

### Step 3: a wait repeats every 15 minutes and ends with one cleared message, across a watcher restart

The alert repeats at 15, 30 and 45 minutes while the wait lasts, one cleared message follows a class change or a session gone from a readable listing, and a restarted watcher neither re-sends a first alert nor loses a pending clear.

### Step 4: can't-tell passes, unreadable listings and a new pending call follow the wait rules

A can't-tell or unreadable pass neither clears nor starts a wait, and a new pending call id in the same class starts a new wait with its own first alert.

### Step 5: an unreachable or refusing route logs one fault line per kind, keeps each pass within 10 seconds, and alert test reports the outcome

Each send fault (unreachable, refused, timed out, credential missing) is logged once per kind without the topic URL, redirects and a route file that is a symlink, not owned by the user or oversized are refused, twenty due alerts against a silent server finish inside the pass budget, and `niwa observe alert test` prints which outcome it got.

### Step 6: the watcher outlives the last dispatched session with a route and exits after alert remove, while a host with no route keeps today's start, exit, environment and check cost

With a route the watcher stays running with no dispatch marker and exits after `alert remove`, the `claude` processes it starts carry no proxy variable, and with no route its start, exit and the restart check's cost match today's.

### Step 7: withhold-text, priority and the tokenless warning behave as set, and the guide and functional scenarios cover alerting

`--withhold-text` sends the session and wait kind with no command text, `--priority` sets the ntfy priority, a topic with no token warns at `alert set`, and `docs/guides/session-watcher.md` plus the `alert set`, `alert test` and `alert remove` scenarios document and cover it all.

## Implementation Sequence

The steps run in order, each on top of the last. Step 1 opens the whole path
and every later step thickens it; steps 3 to 7 are detailed by the plan's owner
once the step before them has finished.
