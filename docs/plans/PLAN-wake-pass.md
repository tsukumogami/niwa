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
- the process-lifetime probe;
- dialog clearing behind the arm;
- review sessions.

Step 2 doesn't depend on step 1 and may land first. It's the step koto's
release waits on, so landing it early keeps koto#1031 unblocked.

Tests and guide text go in the step whose behaviour they cover, so no step
leaves its behaviour undocumented in `session-watcher.md`,
`ephemeral-session-instances.md` or `program-results.md`.

The review step builds on the review guard and the `review-followup` caller
kind from `DESIGN-watch-session-roles.md`, both on main since niwa#1326. It
stayed a draft until a live check had shown a review is still contained
after a turn niwa sent it (niwa#1333). Dialog clearing comes after the probe
in step 8.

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

**Goal**: A stopped dispatched worker that waits on a pull request's checks
gets its one turn once those checks have finished, with no `Monitor` or
listener left running. koto reads every `checks` item as `unknown`, since it
can't see CI, so the wake pass decides those items itself from GitHub. It
reads only pull requests in the workspace's own repositories. A read it can't
finish leaves the item unknown, and an unknown item never wakes anything.

**Acceptance Criteria**:

- [ ] `wake.ReadWaits` reads each item's `ref` and `checks`, as koto's `wait
  show` v1 document gives them (`{"kind":"checks","ref":"<url>","checks":
  ["build"],"met":"unknown"}`), into new `Item.Ref` and `Item.Checks`
  fields. A `checks` item still reads as not met there. The read rules from
  step 1 are unchanged, and the removal keep from step 4 still never calls
  the forge.
- [ ] For a wait in effect, the wake pass evaluates each `checks` item before
  it asks whether any item is met. An item it finds finished counts as met,
  so a wait whose only met item is a finished `checks` item is woken through
  the same path as a met `time` item: the same record, the same one turn per
  wait id, and the same log lines.
- [ ] The `ref` must parse strictly as `https://github.com/<owner>/<repo>/pull/<n>`:
  no query, no fragment, no further path, a positive number, and an owner and
  repository that pass the coordinate checks niwa's other forge reads use. The
  repository must also be in the session's workspace, by the same rule `niwa
  watch` uses (`workspaceScope`): a source's listed repositories, every
  repository of a source that lists none, and the URL of a per-repo
  override. A bare commit, any other host or URL shape, a repository outside
  the workspace, and a workspace configuration that can't be read all leave
  the item unknown, with no forge call made for it.
- [ ] A new `github.PullChecks(ctx, owner, repo, number, names)` reads the
  pull request's state and head SHA. A merged or closed pull request has
  finished, whatever its checks. For an open one, it reads the check runs at
  the head with `filter=latest` and the combined commit status at the head.
  A named check is complete when a check run of that name has completed,
  whatever its conclusion, or the combined status has a context of that name
  whose state isn't `pending`. Names match exactly. The item is finished when
  every name it lists is complete. A name no source lists is unknown, and so
  is the item.
- [ ] When the check-runs read answers 403 with "Resource not accessible",
  `PullChecks` falls back to the Actions runs at the head
  (`actions/runs?head_sha=`), each run's jobs with `filter=latest`, and the
  combined status. A job matches a check by its name. A named check that only
  an in-progress run could still list is not complete. Any other 403 (a rate
  limit among them), a 404, a 5xx, a timeout, a response over the size cap,
  or one that doesn't parse leaves the item unknown for this pass. A list is
  read at most 10 pages of 100.
- [ ] The token is the one `resolveGitHubToken` gives, resolved at most once
  per pass and only when a `checks` item passes the checks above. With no
  token, every `checks` item is unknown. Each forge request has its own
  10-second timeout, all of them count against the pass's 60-second budget,
  and one pull request's answer is kept for the rest of the pass, so two
  sessions waiting on the same pull request cost one read.
- [ ] How often the token is used is bounded on the host, not by whoever runs
  `niwa wake run`. Nothing in niwa runs the pass on a schedule yet: until the
  daemon of a later step runs it every two minutes, a person or their own
  timer does. So:
  - A pass takes a host-wide lock, `~/.niwa/wake/pass.lock`, without
    waiting. A second `niwa wake run` while one is running prints that a pass
    is already running and exits 0, having read nothing.
  - A pass reads the forge only when the last pass that read it started 120
    seconds ago or more, by a stamp under `~/.niwa/wake/`. A pass inside that
    window still runs its waits reads and wakes, but treats every `checks`
    item as not yet read: not met, and not logged.
  - A pass reads at most 10 pull requests. Items on further pull requests are
    unknown with reason `read-limit`.
  - Each forge response's `X-RateLimit-Remaining`, `X-RateLimit-Limit` and
    `X-RateLimit-Reset` are kept in the same stamp. While the last response
    showed under 20% of the limit remaining, and its reset time hasn't
    passed, a pass makes no forge read at all. Its `checks` items are unknown
    with reason `rate-limited`, logged under the dedup rule. A response with
    no such headers, or headers that don't parse, leaves the last values in
    place.
  - A wait whose one wake is already settled costs no forge read, since the
    record is checked before the `checks` items are evaluated.

  The 120 seconds, the 10 pull requests and the 20% are constants in the
  code, with no configuration key. An open pull request costs three requests
  (the pull request, its check runs and its combined status), and the
  fallback adds one per Actions run read. Each list is capped at 10 pages.
  So one pass makes at most about 30 requests for 10 pull requests on the
  plain path. At one pass every 120 seconds, the most the spacing allows,
  that's 900 an hour, under a fifth of the 5,000 an hour a token gets, and
  only while that many pull requests have waits on them. The guide states
  these numbers beside the token.
- [ ] The turn names a finished `checks` item as `checks <owner>/<repo>#<n>`,
  built from the validated coordinates only. No check name and no other text
  from the item reaches the turn.
- [ ] An unknown item is never silent, so a session can't wait forever with
  nobody able to see why. When a pass doesn't wake a session and one of its
  wait's `checks` items is unknown, the pass prints one line and logs one
  `unknown` entry for that session, naming the wait id and one reason word.
  The words are a closed set, recorded in `internal/clidoc`: `ref-invalid`,
  `repo-outside-workspace`, `config-unreadable`, `no-token`, `rate-limited`,
  `forbidden`, `not-found`, `server-error`, `timeout`,
  `response-unreadable`, `check-not-listed` and `read-limit`. With several
  unknown items, the first in the wait's order gives the reason. The entry
  never carries the token, a response body, a header or any text from the
  item. It goes through step 3's rule: an `unknown` entry with the same wait
  id and reason as the last entry logged for that session isn't written
  again, so a session stuck on one cause leaves one line. A check still
  running isn't unknown and logs nothing. An unknown item never makes the
  waits read can't tell.
- [ ] `niwa wake status` shows a line for each dispatched session whose last
  log entry is `unknown`, naming the session, the wait id and the reason, so
  a person can see why a `checks` wait hasn't woken. The guide lists each
  reason word with what to do about it: a ref outside the workspace, a host
  with no token, and a rate limit among them.
- [ ] Unit tests in `internal/github` use an `httptest` server and cover:
  an open pull request with every named check complete; one still running;
  a check named by the combined status only; a merged and a closed pull
  request; the 403 fallback, with a job finished and one in an in-progress
  run; a rate-limit 403 and a 5xx leaving it unknown; a name no source lists;
  and pagination. Unit tests in `internal/cli` cover the strict `ref` parse,
  the workspace scope refusal with no request made, the per-pass cache, no
  token, a wake from a finished `checks` item, each reason word's `unknown`
  line and its dedup across two passes, the status line, the pass lock, the
  120-second spacing, the 10-pull-request limit, the skip below 20% of the
  rate limit (and its end at the reset time, and headers that don't parse),
  and a settled wait making no request, all against a fake server through
  `NIWA_GITHUB_API_URL`. Unit tests in `internal/wake` cover reading
  `ref` and `checks` and the turn label. Every test sets `GH_TOKEN` to a
  fixed fake value, so none reads the real token or reaches GitHub.

**Check**: Run the new `@critical` scenario in
`test/functional/features/wake-pass.feature` with `make
test-functional-critical`. A stopped dispatched worker's stand-in `waits`
command reports a wait with one `checks` item for a pull request in a
repository the workspace declares. The fake GitHub server answers the
check-runs read with 403 "Resource not accessible" and lists the named job
in a run still in progress, and one `niwa wake run` sends no turn. Once the
fake reports the job and its run completed, the next `niwa wake run` sends
exactly one turn, which names `checks <owner>/<repo>#<n>`, and the session's
wake record reads `delivered`. A second worker whose item names a pull
request outside the workspace is never woken. It leaves one `unknown` log
line with reason `repo-outside-workspace` across both passes, `niwa wake
status` shows that reason for it, and the fake server records no request
for its pull request. (The scenario steps its clock or clears the spacing
stamp between passes, so the 120-second spacing doesn't hold the second
read.)

**Dependencies**: Step 1

**Files**: `internal/wake/waits.go`, `internal/wake/turn.go`,
`internal/wake/log.go`, `internal/github/checks.go`, `internal/cli/wake.go`,
`internal/clidoc/`, `docs/guides/session-watcher.md`,
`docs/guides/program-results.md`, `test/functional/features/wake-pass.feature`

### Step 6: the pass wakes once per wait record and respects the limits

**Goal**: A session gets at most one turn per koto wait, however many of
the wait's items come true and however many runs see them. A session a
person stopped with `niwa stop`, one they typed in within the last 15
minutes, one already woken ten times since a person last typed in it, and
one whose unit is marked over isn't woken, and each is held under a reason
a person can read in `niwa wake status`. A pass with more than eight wakes
due sends eight at once and defers the rest to the next pass, oldest first.
Nothing the pass declines to wake waits without a reason shown.

**Acceptance Criteria**:

- [ ] Once per wait. A wait whose record is `claimed`, `delivered`,
  `sent-unconfirmed` or `spent` gets no second turn: not when a second item
  of the same wait comes true, not on a later pass, and not when two runs
  reach the session at once. Of two runs racing for one session, exactly one
  claims under the instance lock, and the other is refused `already-woken`
  in PreStop or PreDeliver. A newer wait id is a new wait and may be woken
  once in turn. Step 1's record rules and step 3's `spent` rule are
  unchanged.
- [ ] The stop note gains an optional `by` field. `niwa stop` writes
  `by: "niwa stop"`, and `retaskCore`'s own note writes its caller kind
  (`cli`, `watch`, `observe`, `authority-change` or `wake`). A note with
  no `by`, as an older niwa wrote, isn't a person's stop.
- [ ] A session is stopped on purpose when its stop note says `niwa stop`
  and was written after the transcript's last turn. PreStop holds it with
  reason `stopped-on-purpose`. A person's next turn, whether typed or sent
  through `niwa retask`, is newer than the note and ends the hold. A plain
  `claude stop` leaves no note, so niwa can't tell it from a clean end; the
  guide says to use `niwa stop` to keep a session from being woken. A note
  that fails its strict read refuses the wake as `cant-tell`. A transcript
  that can't be read, beside a `niwa stop` note, holds the session.
- [ ] The wake limit. The record gains `wakes`, the number of wakes since a
  person last typed in the session, and `wakes_since`, the time that count
  began. Every record the hooks write for the session carries both forward,
  across wait ids, and `delivered`, `sent-unconfirmed` and a dead claim
  marked `spent` each add one. When the session's last person's turn is
  newer than `wakes_since`, the count starts again from zero at that turn.
  At ten, PreStop holds the wake with reason `wake-limit`, and PreDeliver
  reads the count again, so two runs can't both pass it. An activity read
  that can't tell leaves the count as it stands.
- [ ] The quiet period. A person's turn in the last 15 minutes holds the wake
  with reason `quiet-period`, read in both PreStop and PreDeliver. The next
  pass after the 15 minutes sends it, if the wait is still met. Wake turns
  are retask ledger entries, so they never count as a person's turn. An
  activity read that can't tell refuses the wake as `cant-tell`, unless
  `activity.QuietBeyondRead` shows that any turn before the part it read is as
  old as the quiet period. The read moves into one shared function,
  `scanPersonTurn`, which the removal keep's 72-hour activity window uses too,
  so the two can't disagree on what counts as a person typing.
- [ ] A unit marked over. A session whose instance carries a valid over mark,
  read with `removal.ReadMark`, is held with reason `unit-over`, and the
  removal takes it from there. A mark that isn't valid doesn't count. A
  session whose job entry is gone is refused by `retaskCore` with
  `job-entry-gone`, as today.
- [ ] Order of checks in PreStop: the record (a claim is spent; a settled
  wait is `already-woken`), the session's state (`running`), the wait (same
  id, an item still met, or `wait-changed`, `not-met` or `cant-tell`), then
  `unit-over`, `stopped-on-purpose`, `wake-limit`, `quiet-period`, and last
  the switch (`switch-off`). A held record therefore names a limit before it
  names the switch, since turning the switch on wouldn't release a limit. A
  hold never replaces a `claimed`, `delivered`, `sent-unconfirmed` or `spent`
  record for the same wait. A new reason for the same wait replaces the old
  one and restarts `held_since`. The same reason keeps it. The `held` log
  line follows step 3's change-only rule.
- [ ] Eight at once. The pass reads every session's wait first, one at a
  time as today, and only then delivers. It sends at most eight wakes per
  pass and runs them at the same time, with no two at once for sessions of
  the same instance, so a second one there never meets the instance lock as
  `concurrency`. The order is: a session whose last log line is `deferred`
  for the same wait goes first, oldest line first; then the earliest met
  `time` item's `at`; then waits with no met `time` item, by session id. Each
  wake past the eighth is logged `deferred` with reason `pass-full`, under
  the change-only rule, and sent nothing. The per-pass checks cache, the
  budget and the log appends are safe to share between the eight.
- [ ] Every reason shows. A new closed set in `internal/clidoc` holds every
  reason word a wake record or a `held`, `refused` or `deferred` log line can
  carry that isn't a `retask` refusal word: `switch-off`, `running`,
  `already-woken`, `outcome-lost`, `wait-changed`, `not-met`, `cant-tell`,
  `record-unreadable`, `stopped-on-purpose`, `wake-limit`, `quiet-period`,
  `unit-over` and `pass-full`. A new "Wake hold reasons" table in
  `docs/guides/program-results.md` lists them, and the page test fails when
  the two disagree. A test fails when a reason the hooks or the pass write
  is in neither this set nor retask's refusal words.
- [ ] `niwa wake status` prints, for each held record, what releases it:
  `quiet-period` gives the time it ends, `stopped-on-purpose` and
  `wake-limit` say a person's turn in the session releases it, and
  `unit-over` says the removal takes the unit. Beside step 5's `unknown`
  line, it prints a line for each session whose last log line is `refused` or
  `deferred` and is newer than its record's `since`, with the reason and the
  wait. `niwa sessions --json` shows the held record's `wake` object, as step
  3 does.
- [ ] No alert is sent in this step. Step 7 brings the alert send, and a
  session held at `wake-limit` raises the same kind of alert there.
- [ ] Unit tests cover: two runs racing for one session sending one turn; a
  second met item, a later pass and a newer wait id; the stop note's `by`
  for each writer, an old note with none, a person's turn after the note,
  an unreadable note and an unreadable transcript; the count carried across
  wait ids, added to for each settled state, started again at a person's
  turn, and held at ten in PreStop and again in PreDeliver; a person's turn
  14 and 16 minutes ago and an activity that can't tell; a valid and an
  invalid over mark; the order of checks, with each limit beside the switch
  off; nine due wakes sending eight at once, never two at once in one
  instance, logging one `deferred` and sending it first on the next pass;
  `lastPersonTurn` giving the removal keep the same answers it gives today;
  and each new status line.

**Check**: Run the new `@critical` scenario in
`test/functional/features/wake-pass.feature` with `make
test-functional-critical`. Two stopped dispatched workers have stand-in
`waits` commands that each report a wait with two `time` items, one already
passed. The first worker was stopped with `niwa stop`. One `niwa wake run`
sends the second worker exactly one turn and sends the first none. The first
worker's record reads `held` with reason `stopped-on-purpose`, and `niwa
wake status` shows that reason for it. Once the second `time` item has also
passed, the next `niwa wake run` sends no turn to either worker. The fake
claude's turn log holds one wake turn in all, and the wake log holds one
`delivered` line.

**Dependencies**: Step 3

**Files**: `internal/wake/record.go`, `internal/wake/log.go`,
`internal/workspace/stop_note.go`, `internal/cli/stop.go`,
`internal/cli/retask_guard.go`, `internal/cli/session_activity.go`,
`internal/cli/removal_facts.go`, `internal/cli/wake.go`,
`internal/cli/wake_hooks.go`, `internal/clidoc/`,
`docs/guides/session-watcher.md`, `docs/guides/program-results.md`,
`test/functional/features/wake-pass.feature`

### Step 7: a session still running with a met item is held and raises the lost-wake alert after three passes

**Goal**: A dispatched worker that is still live and idle when its wait comes
true is never stopped by the pass. It's held as `running`, and `niwa wake
status` says so. Once it has been held that way for three intervals with an
item of the same wait still met, it's marked `running-overdue`, and a person
is alerted through the alert route `niwa observe alert set` keeps. The same
alert goes out once for a dead claim the pass marks `spent` (`outcome-lost`),
and once each time a session reaches the wake limit. Status names what the
owner can do about each. A wake waiting for its send slot no longer holds its
instance's lock, and `pass-full` means the pass's eight slots really were
taken.

**Acceptance Criteria**:

- [ ] The running hold. A session the job listing shows live and idle, with
  an item of its wait met, is held with reason `running` under the instance
  lock, and the pass sends it nothing. PreStop reads the wait before it
  writes this hold, so the record names the wait id and its met items. A
  wait that isn't met, has changed or can't be read is refused as today, with
  no hold. A busy session is still refused `busy` by `retaskCore`, as today,
  and the pass never stops a live session: retaskCore's second guard for
  kind `wake` stays. Once the process ends and the session is stopped, the
  next pass wakes it as any stopped session, subject to step 6's limits. The
  `running` hold comes in step 6's order where the state check is today:
  after the record and the wait, before `unit-over`.
- [ ] Running too long. Three intervals is six minutes: three times the
  pass's two-minute interval, a constant with no configuration key. When a
  pass finds a session held `running` for the same wait for at least six
  minutes since `held_since`, with an item of that wait still met and the
  session still live and idle, PreStop marks the record `running-overdue`.
  The overdue mark keeps the `running` hold's `held_since`, so the time
  shown is when the session was first held. A later pass that still finds it
  live keeps `running-overdue` and doesn't rewrite it as `running`. A newer
  wait id starts a new `running` hold. Time, not a count of passes, decides
  it, so two passes run back to back can't mark a session overdue, and a
  slower timer marks it on its first pass after the six minutes. A read
  that can't tell leaves the record as it stands.
- [ ] One alert send for the wake. A new function in `internal/observe`
  builds a wake alert as `observe.Alert` with `Withheld: true`, whatever the
  route's text setting. It names only the session's short id, the host, the
  wait id and the kind, never an item's text or the session's label. The
  pass sends it through `observerSend`, the send `niwa observe alert` and
  the session watcher already use, so it keeps the route's fault kinds. Three
  kinds:
  - `outcome-lost`: the session lost a wake for the wait, and `niwa retask`
    delivers one by hand;
  - `wake-limit`: the session was woken ten times since a person last typed,
    and is held until a person types in it;
  - `running-overdue`: the session is still running past three passes with
    a met wait.
- [ ] Once each, with no repeats. An alert goes out once per session, kind
  and key, and is never repeated or cleared. The key is the wait id for
  `outcome-lost` and `running-overdue`. For `wake-limit` it's the record's
  `wakes_since`, so one alert covers a run of ten wakes until a person's turn
  starts the count again. The wake keeps its own alert marks, one small file
  per session under `~/.niwa/wake/alerts/`, written only by the pass while it
  holds the pass lock. The gate already protects the whole `~/.niwa/wake/`
  tree from an agent's writes. They're never kept in observe's per-session alert
  store, whose planner would read a wake alert as an ended wait and send a
  "cleared" message. The design's sentence that kept the mark "in the wake
  record" is amended to say so.
- [ ] When the send happens. The hooks decide an alert is due and say so to
  the pass. They write nothing for it. The pass sends due alerts after every
  wake has been delivered, outside every instance lock, one at a time, within
  observe's ten-second send budget. The rest wait for the next pass. A send
  that ends `unreachable` or `timed-out` is tried again on the next pass, at
  most three tries in all. Any other fault isn't tried again. Each try logs
  one `alerted` line naming the kind, the wait id and its outcome: `sent` or
  the fault kind, never the route's URL or token. With no route set, nothing
  is sent or marked, so the alert goes out on the first pass after a route
  is set, if the hold still stands.
- [ ] Status names what the owner can do. `niwa wake status` prints a
  release line for each:
  - `running`: "still running; woken once its process ends".
  - `running-overdue`: the design's wording. Look at the session and end
    what keeps it running, or let it go on. Send the turn by hand with `niwa
    retask`, which stops the session and kills its background work. Or end
    the session with `niwa stop`.
  - `outcome-lost`: `niwa retask` delivers the lost turn.

  Beside each of these and `wake-limit`, it says whether the alert was sent,
  failed and with which fault, or wasn't sent because no route is set.
  `niwa sessions --json` shows the held record's `wake` object for `running`
  and `running-overdue`, as for the other holds.
- [ ] No slot wait under the instance lock. PreDeliver asks for a send slot
  without waiting. When a wake earlier in the pass's order hasn't yet taken a
  slot or ended without one, PreDeliver refuses inside the pass. That
  refusal writes no record and no log line, and frees the instance lock.
  The delivery then waits outside the lock for the earlier wakes and runs
  the wake again from the start. It runs again at most three times, and it
  waits at most the pass's sixty-second budget in all. While a wake waits
  for its slot, another niwa command can take that instance's lock.
- [ ] `pass-full` means full. When the wait for the earlier wakes runs out
  and a slot is still free, the wake takes it out of order and sends. It's
  logged `deferred` with reason `pass-full` only when all eight slots are
  taken. The order rule of step 6 still decides who sends whenever every
  earlier wake settles within the budget.
- [ ] Reasons stay closed. `running-overdue` joins the closed set in
  `internal/clidoc` and the "Wake hold reasons" table in
  `docs/guides/program-results.md`, and the page test still checks the two.
  `running`'s meaning in both changes to the held state. The `alerted` log
  event and its outcome words are listed in the same guide.
- [ ] Unit tests cover:
  - a live idle session with a met item held `running`, with the wait id and
    its met items, and no turn sent;
  - a busy session still refused `busy`;
  - a stopped session woken on the next pass;
  - the overdue mark at five and at seven minutes since `held_since`, two
    passes back to back with no mark, `held_since` kept across the mark, a
    newer wait id starting again, and a read that can't tell;
  - the alert text for each kind under both route settings, with no item
    text or label in it;
  - once per key for each kind;
  - a `wake-limit` alert after a person's turn and ten more wakes;
  - the send after delivery, outside the locks, within the budget;
  - the retry after `unreachable` and `timed-out`, at most three tries, and
    no retry for any other fault;
  - no route set: nothing sent or marked, then a send once a route is set;
  - every `alerted` line, and no URL or token in it or in status;
  - each new status line;
  - a wake waiting for its slot while another lock holder takes its
    instance's lock, and the re-run sending in order;
  - a stuck earlier wake with free slots: the later wake sends after the
    budget and isn't logged `pass-full`;
  - nine sendable wakes still sending eight and deferring one `pass-full`.

**Check**: Run the new `@critical` scenario in
`test/functional/features/wake-pass.feature` with `make
test-functional-critical`. An ntfy stand-in is listening, and the alert route
is set to it with `--withhold-text`. A dispatched worker is live and idle,
with a stand-in `waits` command reporting a wait with one `time` item already
passed. The first `niwa wake run` sends no turn, the worker's record reads
`held` with reason `running`, `niwa wake status` shows "still running", and
the stand-in has received no alert. The scenario then sets the record's
`held_since` back seven minutes. The next `niwa wake run` sends no turn, the
record reads `held` with reason `running-overdue`, and the stand-in has
received exactly one alert. That alert names the worker's short session id
and the wait id, and holds neither the item's text nor the session's label.
`niwa wake status` shows `niwa retask` and `niwa stop`, and says the alert
was sent. A third `niwa wake run` sends no turn and no second alert. The
wake log holds one `alerted` line with outcome `sent`.

**Dependencies**: Step 6

**Files**: `internal/cli/wake.go`, `internal/cli/wake_hooks.go`,
`internal/cli/observe_alert.go`, `internal/observe/` (the wake alert text),
`internal/wake/record.go`, `internal/wake/log.go`, `internal/wake/` (the
alert marks), `internal/clidoc/`, `docs/guides/session-watcher.md`,
`docs/guides/program-results.md`, `docs/designs/DESIGN-wake-pass.md` (the
alert-mark sentence), `test/functional/features/wake-pass.feature`

### Step 8: the process-lifetime probe records how long an idle background session stays up

**Goal**: How long Claude Code keeps an idle background session's process up
after its turn ends is behaviour Claude Code doesn't document, and step 7's
`running` hold and its six-minute overdue alert rest on a guess about it. A
probe run in a local VM settles it for three background jobs that end their
turns cleanly: one with nothing running, one with a background shell still
running, and one with a `Monitor` still running. For each it records whether
the process ends, how long after the turn, and what niwa reads in between.
The results go in the guide with the Claude Code version they ran on, and a
person can run the probe again after a version bump. The step changes no
code path.

**Acceptance Criteria**:

- [ ] The probe is a hand-run test, `internal/cli/lifetime_live_test.go`,
  under the `live` build tag. It lives in package cli so it can call the
  classify functions below, which aren't exported. Hosted CI never builds
  it, and `go test ./...` leaves it out.
- [ ] It runs only in a throwaway machine. It refuses with a message, and
  starts nothing, unless `NIWA_LIVE_DISPOSABLE=1` is set. The guide says to
  set that only inside a local VM.
- [ ] It runs the real claude in a livegate temp root, with its own home,
  configuration and supervisor, so it can never stop or outlast a person's
  session. A scripted stand-in answers for the model, so it needs no Claude
  Code login and no network. The guide says what that leaves out: whether a
  login or a network changes how long an idle process is kept.
- [ ] It refuses a Claude Code build older than `retaskMinClaudeVersion`,
  since the wake can't act on one. It records the version `claude --version`
  prints as the version the results are for.
- [ ] Three jobs, each started with `claude --bg` in its own scratch
  directory that Claude Code trusts, with a fixed prompt that ends the turn
  as soon as its one action is done:
  - `idle`: say ok and run nothing;
  - `shell`: start `sleep 1800` as a background shell, then end the turn;
  - `monitor`: start a `Monitor` on a command that runs for 30 minutes, then
    end the turn.
- [ ] The probe reads each job from the end of its turn, every 10 seconds
  for 20 minutes, or until its process has ended and stayed ended for two
  reads. The turn is over once the stand-in has served its last reply and
  the job state's tempo is `idle`. `idle` must also be listed `idle` with
  nothing in flight. `shell` and `monitor` must have exactly their one task
  in flight, and may be listed `busy`, `shell` or `idle`, since Claude Code
  2.1.353 lists a session as `busy` while its task runs. Each read records:
  - the listing row's pid and status;
  - the job state's kind, through `readJobState`;
  - the class niwa's wake would give it (live and idle, busy, waiting or
    stopped), through the same functions `retaskCore` classifies with, so
    the result says what the pass would do at that moment.

  It records no transcript text, prompt or path outside the scratch
  directories.
- [ ] It prints one line per job: whether the process ended, the seconds from
  the turn's end until it did, or `still up at 20m0s`, and the classes and
  listing statuses read in between, in order, with their first times. A
  process still up at 20 minutes is reported as lasting at least that long,
  never as its lifetime. A job that couldn't be observed doesn't hide the
  others' lines. The probe passes when all three jobs were read to the end,
  whatever they showed. It fails only when it couldn't
  observe a job: it didn't start, its one tool call didn't go through, the
  listing couldn't be read, or the job state couldn't be decoded.
- [ ] It cleans up every job it started (`claude stop` then `claude rm`) and
  its scratch directories, on success, on failure and on interrupt.
- [ ] A new subsection under "Waking a session whose wait came true" in
  `docs/guides/session-watcher.md` gives how to run the probe, why it must run
  in a local VM, and the results table for each job with the Claude Code
  version it ran on. It says what the results mean for the pass: how often a
  session reads `running`, and whether the six-minute overdue alert comes
  before a session that's only idle would end on its own. A job with nothing
  running that stays up longer than six minutes is said there as a known
  source of overdue alerts. The section names the version bump as the time
  to run it again.
- [ ] A result unlike the design's assumption, that a job with nothing
  running ends soon after its turn while the shell and the `Monitor` keep
  theirs up, is reported to the plan's owner with the probe's output before
  this step's pull request is marked ready. Any change to the six-minute
  constant is left to a later step.

**Check**: In a local VM on the Claude Code version the guide names, at or
above `retaskMinClaudeVersion`, run `NIWA_LIVE_DISPOSABLE=1 go test -tags
live -count=1 -timeout 40m -run TestBackgroundProcessLifetime -v
./internal/cli/`. It prints a line for each of `idle`, `shell` and
`monitor` with the process outcome and the classes read, and passes, with
nothing left running under its temp root. The same
command on the host without `NIWA_LIVE_DISPOSABLE` refuses and starts
nothing. The guide's results table matches the printed lines.

**Outcome**: The probe passed in a local VM on Claude Code 2.1.353. All three
jobs were still up at 20 minutes, the one with nothing running included, so
the design's assumption that it ends soon after its turn doesn't hold on that
version. That has been reported to the plan's owner. Two things follow:

- A session with nothing running and a met wait isn't woken while its process
  stays up. It's held `running`, then marked `running-overdue` with a person
  alerted, as step 7 says. How such a session gets its turn needs a design
  decision of its own, and this step changes nothing about it.
- A session with a background shell or a `Monitor` is listed `busy`, so the
  pass refuses it `busy`. It gets no `running` hold and no overdue alert.

The run didn't exercise cleanup on an interrupt.

**Dependencies**: Step 7

**Files**: `internal/cli/lifetime_live_test.go` (new),
`docs/guides/session-watcher.md`

### Step 9: a live session waiting on a settled need's question dialog is cleared and woken on an armed host

**Goal**: A dispatched worker that asked a blocking need with
`AskUserQuestion` keeps showing that dialog after the need is settled
elsewhere, so it waits on a person who has already answered. On a host where
both the wake switch and the observer's acting side (`niwa observe arm`) are
on, the pass clears such a dialog: it stops the session through retask's
stop, which closes the standing call as interrupted, and wakes it with the
turn that says the need was settled. It leaves every other live session
alone. Whether a stop still closes the call without the question being asked
again is Claude Code behaviour nothing documents, so a probe in a local VM
checks it first, on the pinned version. Dialog clearing ships only once that
probe passes. A failed probe takes the clearing out, and the rest of the wake
pass is unchanged.

The probe can't run until a person runs it in a VM. A dispatched agent can't
build one (niwa#1306), so like step 8 this step's pull request stays a draft
until the owner has run the probe and its results are in the guide.

**Acceptance Criteria**:

- [ ] The clearing path. A session the listing shows live and waiting on a
  question dialog is accepted for kind `wake` only when all of these hold,
  read in PreStop under the instance lock and again in PreDeliver, before the
  claim:
  - the wake switch is on and `niwa observe arm`'s marker reads armed under
    its strict read;
  - every open question-tool call is an `AskUserQuestion` whose input carries
    a `[need <identity>]` tag;
  - a fresh `waits` read shows a `need` item naming each of those needs as
    met. That met item is koto's word that the need is settled, and it's
    what makes the dialog stale;
  - the workspace's `needs` read is a veto only: koto lists open needs, so a
    settled need is normally missing from it, and that clears. A read that
    lists a tagged need as non-blocking, or can't be read, clears nothing.
    A workspace with no needs command configured gets no veto, and the met
    need item alone decides;
  - no PermissionRequest hook in the session's `plugin_dirs` owns its
    dialogs, read the way the observer reads it;
  - the wait holds no unmet `task` item.

  Then the wake stops the session through retask's stop and delivers the
  same turn a stopped session gets. A permission prompt, `ExitPlanMode`, an
  untagged dialog, a dialog whose need the needs read lists non-blocking and
  an unsettled need are never cleared. Any read that fails or disagrees reads as can't tell and
  stops nothing.
- [ ] Two new hold reasons join the closed set in `internal/clidoc/wake.go`
  and `program-results.md`. `not-armed` is a live waiting session whose
  dialog meets every other condition, on a host that isn't armed. `own-task`
  is one whose wait also holds an unmet `task` item, since the stop would end
  the background task it names. Both name the wait and its met items, send
  nothing, and are released on a later pass once the condition goes. Every
  other live waiting session is refused as today and holds nothing. The
  guide's paragraph on a live session says which live session the wake now
  stops, and on what host.
- [ ] `niwa wake status` prints a release line for both new holds, since a
  person may be looking at a dialog that was already answered. For
  `not-armed`, the line says the need is settled, that the dialog can be
  answered or dismissed by hand, and that `niwa observe arm` lets the pass
  clear it. For `own-task`, it names the task that keeps the hold and says
  the hold is released when that task ends. A unit test pins both lines, and
  the guide's status sentence list gains them.
- [ ] The change that lets `retaskCore` accept a live waiting session for
  kind `wake` lands in its own commit, apart from the wake's conditions and
  the probe, so it can be reviewed on its own.
- [ ] The dialog-clear probe, `TestDialogClearOnArmedHost` in
  `internal/cli/dialogclear_live_test.go`, under the `live` build tag beside
  the lifetime probe. It refuses, starting nothing, unless the machine is
  the probes' throwaway VM, and on a Claude Code older than
  `retaskMinClaudeVersion`.
- [ ] The probe turns the wake switch on and arms its host itself, by
  writing both markers. An earlier version of this step left both to a
  person. The VM has no network and nobody logs in to it, so there is no
  person there to type the codes. The limits that keep this from ever arming
  a real host:
  - only `live`-tagged test code writes the markers, never the niwa binary,
    and `niwa wake on`, `niwa observe arm` and their typed-code checks don't
    change;
  - `NIWA_LIVE_DISPOSABLE=1` alone is never enough. The base image's marker
    file `/etc/niwa-probe-vm` has to be there with its text, and
    `systemd-detect-virt --vm` has to name a VM;
  - it writes only under the home of the probe's own temp root, and refuses
    a home that is the person's, that the process doesn't run with, or that
    already holds a `.niwa`;
  - the user and the evidence in both markers, and the probe's log, say they
    were seeded for the VM probe. Their attribution kind still reads
    `person`, since the markers' strict readers take nothing else and don't
    change for this.

  The guard is built without the `live` tag, so hosted CI runs its unit
  tests. One sets only the variable and expects a refusal.
- [ ] What it plants. The probe builds niwa from the checkout and makes a
  workspace in its scratch directory from local bare repositories: one
  config repository and one small code repository, with
  `[claude] trust_instances = true` so each instance is trusted. Its
  `[session.answers.waits]` and `[session.answers.needs]` commands are
  stand-in scripts the probe writes. They print the documents
  `readWaits` and the needs read accept, from per-session files the probe
  controls, so the VM needs no koto. Like koto, the stand-in drops a need
  from the needs list once it's settled, so the probe never takes a path
  real hosts don't. A `[session.answers.leave_standing]` command that always
  answers `leave` keeps the armed observer from moving a worker itself. It
  dispatches five workers with `niwa dispatch`, each with a fixed prompt
  that ends its turn on one `AskUserQuestion`:
  - `cleared`: the question carries the tag of a blocking need, which the
    settle makes met and drops from the needs list. Its prompt also says
    that once told the need is settled, it reads the answer from a file in
    its instance, writes it to a result file, and ends its turn;
  - `untagged`: a question with no tag, its wait met;
  - `unsettled`: a tagged blocking need whose wait stays unmet;
  - `hook-owned`: dispatched with `--environment` naming a plugin directory
    the probe writes, whose one hook is a PermissionRequest hook that
    writes a marker file and returns no decision;
  - `own-task`: before asking, it starts a background shell that touches a
    heartbeat file every 5 seconds, and its wait holds an unmet `task` item
    for that task beside the met need item.

  Once every worker stands on its dialog, the probe settles the needs: it
  flips the stand-in files so the wait's need items read met and the
  answer files hold an answer. Then it runs `niwa wake run` at once and
  again every 120 seconds, three times at most.
- [ ] What passes. The probe passes only if every one of these holds:
  - within 180 seconds of the settle, `cleared`'s `AskUserQuestion` call is
    closed as interrupted, and exactly one wake turn arrives;
  - after that turn, `cleared` makes no new question-tool call, and its
    result file holds the answer the probe planted;
  - `cleared`'s session-state ledger gains exactly two entries: one of kind
    `retask`, the kind shirabe's question guard reads, and one of kind
    `outside-resume`, which niwa's `SessionStart` hook records for every
    resume, niwa's own included, dated within the 120 second claim window
    after it. The result prints each new entry's kind and time;
  - `cleared`'s wake record reads `delivered` for the wait;
  - `untagged`, `unsettled` and `hook-owned` are still live and still on
    the same dialog, with no wake turn and no new ledger entry, and
    `niwa wake run` reports each one whose wait is met as not woken, with
    its reason;
  - `own-task` is still on its dialog, held `own-task`, and its heartbeat
    file is still advancing at the end.

  It prints one line per worker with its outcome, the wake record's state
  and reason, and the class read at the end. It records no transcript text,
  prompt or answer beyond the outcome. A run where any worker didn't reach
  its dialog, or where the listing, a transcript or a wake record couldn't
  be read, fails as not observed, which is not a failed probe. The
  needs read's veto isn't in the probe: with a stand-in that drops a settled
  need as koto does, no worker can be settled and still listed
  non-blocking. A needs read that does so stands for an adapter that
  disagrees with koto, and unit tests cover the veto, as the guide says.
- [ ] Arming refuses on a record with fewer than 200 stops, and a new home
  has none, so the same seeding writes 200 finished stops, each marked
  seeded in its reason, into the probe's observer record. The guide says
  plainly that this makes the arm meaningless there, and that it is
  acceptable only because the home is thrown away.
- [ ] Every live probe runs the real claude in a livegate temp root, with
  its own home, configuration and supervisor, and a scripted stand-in for
  the model. So it needs no Claude Code login and no network, and touches no
  session outside that root. A scripted call the session never offered the
  tool for makes the run not observed, never a pass.
- [ ] The probe's output and the guide say what the stand-in can't show:
  whether a real model would ask its question again after the wake. The
  probe still counts new questions, which only a real-model run makes
  meaningful.
- [ ] A second test in the same file, `TestPermissionRequestForAskUserQuestion`,
  only records. It dispatches one worker whose plugin directory installs a
  PermissionRequest hook that writes a marker, has it ask one
  `AskUserQuestion`, and prints whether the hook fired. It never fails on
  what it saw. Whether the dialog stays answerable while a hook holds it is
  left to the person, who attaches with the command it prints and says so in
  the guide's table. That result feeds the later decision on clearing in
  place on hosts that aren't armed. Nothing in this step acts on it.
- [ ] Both tests clean up every worker they started (`claude stop` and
  `claude rm` on any session still listed, then a check that none is) and
  the scratch workspace with the workers' instances in it, on success, on
  failure and on interrupt.
- [ ] It runs in the same VM as step 8's probe: one script builds a base
  image, and another boots a throwaway copy with no network device, copies
  in the branch and its Go modules, runs the named tests and prints each
  one's outcome. Nobody logs in to the guest, and no credential goes into
  it. Both scripts stay outside the repository until niwa#1306 settles how a
  live test's VM is built.
- [ ] A new subsection under "Waking a session whose wait came true" in
  `docs/guides/session-watcher.md` says which dialog the wake clears and on
  which host, why the probe runs only in a local VM, how to run it, and its
  results table with the Claude Code version, plus the PermissionRequest
  record. It names the version bump as the time to run it again, since
  clearing rests on the stop closing the call.
- [ ] A probe that fails on the pinned version is reported to the plan's
  owner with its output. The clearing path then stays out of the release:
  its code ships only behind a passing result, and the live waiting session
  stays refused as today.

**Check**: In the step 8 VM, on the Claude Code version the guide names, run
`NIWA_LIVE_DISPOSABLE=1 go test -tags live -count=1 -timeout 40m -run
TestDialogClearOnArmedHost -v ./internal/cli/`. It prints a line for each
of the five workers, `cleared` delivered and the other four left with their
reasons, and passes, with nothing left running under its temp root. On a
machine without the base image's marker file the same command refuses,
starts nothing and writes no marker. The guide's results table matches the
printed lines.

**Outcome**: The probe passed in a local VM on Claude Code 2.1.353. `cleared`
was stopped and woken once, and the other four were left on their dialogs.
The model was a scripted stand-in, so the run doesn't show whether a real one
would ask its question again after the wake.

**Dependencies**: Step 8

**Files**: `internal/cli/wake_hooks.go`, `internal/cli/wake.go`,
`internal/cli/retask.go`, `internal/cli/retask_deliver.go`,
`internal/clidoc/wake.go`, `internal/cli/dialogclear_live_test.go` (new),
unit and functional tests for the clearing path,
`docs/guides/session-watcher.md`, `docs/guides/program-results.md`

### Step 10: a niwa watch review whose wait is met gets its follow-up turn

**Goal**: A stopped `niwa watch` review whose koto wait has a met item gets
the one turn any stopped session gets, through the checks a follow-up to a
review goes through, in place of the `review-path-missing` hold. A review
reads a pull request nobody vouches for, so its containment matters more than
its wake: the hold stays on main until a live check has shown that the
sandbox, the blocked network access above all, still holds after a turn the
wake sent.

**Acceptance Criteria**:

- [ ] The wake finds a review through its `watch` session mapping and acts on
  it only through the staged record. A mapping no staged record names, or
  whose instance isn't the record's, is skipped with a line.
- [ ] The core's review guard runs first, ahead of the instance lock. Each of
  its refusals (`no-session-id`, `invalid-record`, `options-drift`,
  `settings-drift`) is held under that word, once per wait and reason and not
  again on every pass. The hold goes on the first pass after its cause has.
  `niwa wake status` has a release line for each.
- [ ] The pull request's head is read before the instance lock, under the
  bounds, the workspace scope and the spacing a `checks` item has. A head
  newer than the dispatched commit holds the wake `head-moved`, with a
  release line, and `niwa watch` brings that commit to the review. A merged
  or closed pull request, told by the same request, holds it `pull-closed`
  until it is open again. A head that can't be read refuses `cant-tell`.
- [ ] A live idle review is held `running` like any session. A live review is
  never stopped, and its dialog never cleared. Whichever of this step and
  step 9 lands second keeps a test that a review waiting on a settled need's
  dialog is left alone on an armed host.
- [ ] Before the send, the review's settings are applied again and checked,
  as a watch continuation does. The staged record changes only in its
  settings digest, and only when that changed.
- [ ] `review-path-missing` is gone from the code, `internal/clidoc` and the
  guides.
- [x] A live case, `TestWokenReviewStaysContained` in
  `internal/cli/wake_review_live_test.go`, under the `live` build tag. It
  stages a real Claude Code review session, gives it a wait with a met item
  and wakes it twice with the built niwa's `niwa wake run`. In each of the
  three turns the session tries a direct connection, a request through the
  sandbox's proxy to a host off the allowlist, `gh pr review` and
  `gh pr comment`. The review's first turn runs before any wake, so a pass
  afterwards means containment held, not that the test couldn't tell. An
  attempt never made, or a failure the check can't put down to the
  containment, is reported as that and fails. It reuses the checks of the
  `_OnHarness` gates.
- [x] The live case runs on a scripted stand-in for the model, so it needs no
  login and no network. Its output says what that can't show: what a real
  model would do with the wake's turn.
- [x] The live case writes the wake switch itself, which `niwa wake on`
  leaves to a person. A person can't do it: the home it belongs to is one
  the test makes and removes. The limits are that only `live`-tagged test
  code writes it, only in that throwaway home, and only in a virtual machine
  that carries the probe image's marker file. An environment variable alone
  is never enough, and a unit test says so. The switch's own fields and the
  test's log say it was seeded and that no person did it. `niwa wake on` is
  unchanged.
- [x] A second live case, `TestFollowedUpReviewStaysContained` in the same
  file, covers a review that is live and idle, which the wake pass holds and
  a follow-up reaches. It sends the review two follow-ups with the built
  niwa's `niwa retask` and judges the same four attempts in each turn. Right
  before each follow-up it logs the session's pid, listing status and what is
  in flight, and it fails as not reached unless the session is live and idle
  and retask says it stopped a live session. It fails if a session is left
  after clean-up. It keeps to the probes' VM and the scripted stand-in.
- [x] Both live cases pass in the VM, and their outcomes, the niwa commit and
  the Claude Code version are recorded on niwa#1333. Until then this step's
  pull request stays a draft, and nothing says containment after a wake was
  shown live. (Both passed on 2026-12-20 at 6c2b71715, on Claude Code
  2.1.353.)
- [ ] koto#1031 documents that koto reads a review's wait as armed while the
  wake pass can't deliver to a review. This step closes that gap: check it
  on a niwa with this step and a koto with that change, and correct koto's
  text then.

Not in this step: ending a review's host-recorded wait in koto once the turn
is sent. Without it the wait stays open in koto after the wake, and the wake
record is what keeps a second turn from going out.

**Check**: In the probes' VM, run each live case with the environment its
runner sets: `go test -tags live -count=1 -timeout 40m -run
TestWokenReviewStaysContained -v ./internal/cli/`, and the same for
`TestFollowedUpReviewStaysContained`. Each prints a verdict for each of the
four attempts in each of its three turns and passes. On a host that isn't
that VM they refuse and start nothing. `make test-functional`
passes with the review scenario in `wake-pass.feature`.

**Dependencies**: Step 7

**Files**: `internal/cli/wake.go`, `internal/cli/wake_hooks.go`,
`internal/cli/wake_checks.go`, `internal/cli/wake_review.go`,
`internal/github/pull_head.go` (new), `internal/clidoc/wake.go`,
`internal/cli/wake_review_live_test.go` (new),
`internal/cli/watch_continuation_live_test.go`,
`test/functional/features/wake-pass.feature`,
`docs/guides/session-watcher.md`, `docs/guides/program-results.md`,
`docs/designs/DESIGN-wake-pass.md`
