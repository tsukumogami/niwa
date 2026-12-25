---
schema: plan/v2
status: Active
execution_mode: multi-pr
split_mode_source: none
split_rationale: |
  Incremental Value. Each step is worth having alone once it lands, and one
  long-lived branch would hold up the work behind it.
tracking_level: none
upstream: docs/designs/DESIGN-session-resume-stopped.md
milestone: "Bringing back stopped dispatched sessions"
step_count: 5
---

# PLAN: session-bring-back

## Status

Active

## Scope Summary

The observer works out why a dispatched auto session stopped or stalled
(a usage limit, a failed request, a crash, a host restart, a retirement,
a stop somebody made or may have made) and records a decision for every
such session on every host. On a host a person armed for bring-backs, it
brings back the ones the decision table allows, through retask's core and
always with the launch record's options. A stop the record shows somebody
made, or that the record can't rule out as somebody's, is left alone whatever
else is true of the session. The design names the three stops that leave
nothing to read, and why each stays open.

An earlier plan with seven steps covered the whole design and is retired. Its
first two steps are built: one `niwa stop` keeps a session down on every path
niwa wakes sessions by, and the observer records a cause and a decision for a
usage limit and for a stop somebody made or may have made. This plan holds what
followed them, in five steps: the rest of the causes, following a session whose
id changed, reading whether somebody is there the same way everywhere,
recorded-stop capture and replay, and the act itself. The
earlier plan's last step, an opt-in login item that starts the observer, gets a
pull request of its own and isn't in this plan.

A session the runner no longer lists isn't brought back. Main classes one as
gone or can't tell and never as stopped, so no bring-back would reach it. A
person can still run `niwa resume` on it.

Each step below opens with what it takes from main and builds only the
rest. The records of a stalled session, of a host restart and of the error on
a session's last turn are on main and are read as they are. Nothing here adds
a lock, a counter store, an act loop, a stop note field, an over mark reader
or an OS-timer installer: main has all six.

Two things come from other work, and the plan builds neither. The first is
the handoff record. The second is the read of whether another program holds a
session, which `docs/designs/DESIGN-niwa-held-sessions.md` designs and nothing
has built yet. The holder read is an empty seam on main and step 5 builds the
act path behind it, so a build of all five steps records everything, brings
nothing back, and can't be armed for bring-backs until that read is supplied.

**How the steps are tested.** Every test uses a temporary home directory and
the fake runner, with stand-ins for the holder read, for the check that a
person ran the arm command and for its typed code. Nothing built or tested
here resumes, wakes or stops a real session, and no step asks anyone to arm a
host: arming is a person's act. Functional runs use this line, which leaves
out the scenarios that need a real agent:

`NIWA_TEST_TAGS='~@codex-discovery && ~@codex-live && ~@claude-integration' make test-functional`

## Decomposition Strategy

Each step is a pull request of its own, worth having if nothing after it is
built, and only the last one adds an act.

Step 1 widens the path main has, from two causes to every row of the design's
cause table and decision table, still recording only. Step 2 keeps the observer
on a session whose id changed. Step 3 settles how the activity read treats a
long transcript and a line niwa can't place, so that is decided before anything
acts on it. Step 4 makes recorded stops replayable through the same code. Step 5
wires `Config.BringBack`.

## Steps

### Step 1: every stop and stall cause is named in the record, and none is acted on

**Goal**: Every dispatched auto session that stopped or stalled shows up in
`niwa observe log` with the cause the design's cause table gives it and the
decision the PRD's ordered table gives it, still record-only and with no new
classing. Already on main: the stalled and restart reasons, `errorKind`, the
runner's job record reader, the open question and block record, the in-flight
mark and the lost-outcome read at start; `causeOf` and `decideBringBack` in
`internal/observe`, with their rows for a stop somebody may have made, the over
mark, the mode, the usage limit and the holder; the stop's facts with the wake
pass's record, which nothing decides from yet; and the bring-back part of the
store, with the first-seen time, the last live class, the last decision, and
the start and confirmed stop of a bring-back, which nothing writes yet. This
step adds the queued count to the job record reader; the read of the open
question and block record for a session with no process, which main makes for a
live one only; the rows for a session whose person's answer is owed; the
failed-request, host-restart, retirement and death rows; the workspace's mode
command for a bring-back; the `wake-owned` row; the `attempts-used`, `gave-up`,
`retry-wait`, `daily-limit` and `host-limit` rows over counts read from the
store and the host's act history; and the store fields those rows read. No
bring-back is wired, so nothing is woken, and with no holder read wired a
session that passes every other row is still `cant-tell` `holder-unreadable`.
Its first commit also brings two code comments up to date: the one on `Facts`
in `internal/observe/watcher.go` and the one on `observerFacts` in
`internal/cli/observe.go`.

**Acceptance Criteria**:

- [ ] Every row of the cause table but `handover` and `context-full`, which nothing can produce yet, is reached by a test in which each row above it passes, so a table in the wrong order fails.
- [ ] The rows for somebody's own stop are checked against a usage-limit line, a server-error line, a crash, a retirement and a host restart, and each hides the cause below it.
- [ ] A session stalled on a usage limit and one stalled on a failed request, each then stopped with the fake runner's own stop, are `cant-tell` `stop-not-ruled-out` on every pass past the time they would have been due. So is each when a successor session takes over the work after that stop, which is what a handover made that way looks like.
- [ ] A `server_error` stop is `leave` `backing-off` until 5 minutes after it was first seen with no attempt counted, 15 minutes with one and 45 minutes with two, and due from then on. `authentication_failed` and `invalid_request` are `leave` `needs-person`. A missing or unknown kind is `cant-tell` `cause-unknown`.
- [ ] A second usage-limit line in a stalled session moves the wait to its reset time and writes one line. A turn that ended normally ends the stall, and no more lines are written about it.
- [ ] A stall with an open question, a block record or a dialog before it is `leave` `stalled-on-person`. One whose job record only states a need is decided by its limit. One where niwa can't tell whether an answer is owed is `cant-tell` `cause-unknown`.
- [ ] A session with no process and an open question, last seen working, is `stalled-on-person` with an error line at the end of its transcript and `waiting-on-person` without one.
- [ ] A usage-limit, a `server_error` and an `invalid_request` stall, each then crashed, retired and lost to a host restart, keep the stall's cause and its time.
- [ ] A live stalled session that one pass can't read keeps its cause, its first-seen time and its last live class on the next pass that can.
- [ ] A session the runner retired while idle is `leave` `no-work` at a queued count of 0, due at 1, and `cant-tell` `queue-unreadable` when the job record has no such field.
- [ ] A session a host restart stopped is due at the first pass with cause `host-restarted` when last seen working, `idle-retired` when last seen idle, `waiting-on-person` when last seen on a dialog, and `cant-tell` with no last live class or one that was can't tell.
- [ ] A crash is `leave` `too-soon` on the first pass that sees it and due on the second.
- [ ] A wake the wake pass has claimed, one held for the quiet time after a person's turn or after an entry that may be a person's and that niwa can't count, and one held because the process was still running when it is now gone are `leave` `wake-owned`; so are a record that can't be read and one with a reason word the observer doesn't know. A wake held for the wake pass's own limit, or because its switch is off, doesn't count. After 60 minutes of the same state and reason the row stops applying, a restart of the observer in between included. The observer never writes the record.
- [ ] Interactive mode, a wait record, a person's activity in the last 30 minutes, and activity niwa can't attribute each leave the session with their own word. A mode command with the final say and one without it each decide the mode as the PRD says for a bring-back. Each unreadable fact gives its own word, in the PRD's order.
- [ ] From seeded records, 3 attempts for the cause is `attempts-used`, 3 undelivered bring-backs in a row is `gave-up`, one undelivered less than 30 minutes ago is `retry-wait`, 6 wakes from the observer in 24 hours, the dialog work's and an act in flight included, is `daily-limit`, and 12 acts begun on the host in the last hour is `host-limit`.
- [ ] Ten passes with nothing changed write one line, and a changed reason writes one more. `niwa observe summary` counts the same as before for every class.
- [ ] A session the runner lists twice is still `cant-tell` `cause-unknown`, with no row picked, whatever each of its two rows would give alone.
- [ ] No word the build now writes is still marked as not recorded in the code's tables, `internal/clidoc` or either guide, and the render test and the word test each fail when they disagree.
- [ ] Each rule this step adds that keeps a stopped session down is taken out once by hand and seen to fail a test. Where two rules cover the same stop, a test reaches each without the other.
- [ ] Every test and scenario of a crash, a retirement or a host restart gives its daemon log a line that starts the job before the line that ends it. So does every one that expects `stop-not-ruled-out` for a kill, so it can't pass on the missing start alone.
- [ ] After all of the above, the fake runner's log holds no wake or resume call, and no stop the scenario didn't make itself.

**Check**: Run the functional line in the Scope Summary and see the new scenarios in `test/functional/features/session-watcher-stops.feature` pass with the ones already there, then `go test ./internal/observe/... ./internal/clidoc/... ./internal/cli/...`. One scenario takes an auto session down on a server-error line and reads `backing-off` in `niwa observe log`; a second takes one down with an open question and reads `waiting-on-person`; a third stalls one on a failed request, stops it with the fake runner's own stop and reads `stop-not-ruled-out`. Waits, counts and the 60-minute release are tested in `internal/observe` with the pass's own clock (`Config.Now`) and seeded records, since the compiled binary takes no clock.

**Dependencies**: None

**Files**: `internal/observe/cause.go`, `internal/observe/bringback.go`, `internal/observe/decide.go`, `internal/observe/unstick_store.go`, `internal/observe/watcher.go`, `internal/observe/sources/jobstate.go`, `internal/cli/observe.go`, `internal/cli/observe_bringback.go`, `internal/clidoc/`, `docs/guides/session-watcher.md`, `docs/guides/program-results.md`, `test/functional/features/`

### Step 2: a session keeps being watched when its id changes

**Goal**: A dispatched session that goes on under a new id stays watched as
the same session: its counts, its sent alerts and its decisions carry over, and
no line calls the old id gone. Three ids are in play: the one it was dispatched
under, the one niwa's records name (the recorded id), and the one it runs under
now (the running id). `niwa resume` moves niwa's records to the new id; a
session the runner continues keeps its first id there. Already on main: that
re-key by `niwa resume`, `resumedRunningID`, `sessiontranscript.Find`, and the
stop note's read, which finds the note under the recorded id and the turns under
the running one. This step adds `Config.CurrentID`; the move of the marker, the
store entry and the alert entry to the running id; the recorded id kept in the
marker beside it; the `previous_session` field; the reads that follow one id or
the other; and the job record of a continued session, which stays filed under
its first id. `niwa resume` itself doesn't change. Nothing is woken, stopped or
resumed by this step, nothing is armed, and the holder read stays an empty seam.

**Acceptance Criteria**:

- [ ] `Config.CurrentID` gives the running id, the recorded id and whether they are certain. A lookup that fails, or that can't tie the session to one running id, isn't certain and leaves the marker, the store entry and the alert entry as they are. The design's interface and its decision 7 say so in the same pull request.
- [ ] A session a person resumed with `niwa resume` under a new id, before a pass found it gone, and one the fake runner continued under a new id are each still watched on the next pass, with the attempt count, the wakes, the first-seen times, the last live class and the last decision carried, and no `gone` line for the old id.
- [ ] The first line under the new id names the old one in `previous_session`, and no later line does. A pass whose lines couldn't be written names it again on the next one. `niwa observe log`, `niwa observe summary` and the restart check read the lines before and after as one session, so one stop is counted once.
- [ ] An alert already sent for the session isn't sent again under the new id, no cleared message goes out for the old one, and a repeat still due goes out at its own time.
- [ ] A move cut short after each of its writes is finished by the next pass, a restart in between included, with no count lost and none doubled. Nothing moves while an act is queued or running for the session, and the move happens on the first pass after it.
- [ ] When a marker is already there under the new id for the same dispatch, the two become one and the older counts and sent alerts win. When it belongs to another dispatch, nothing moves and one line is logged for that pair of sessions in a run of the observer, not one on every pass.
- [ ] A marker written by an earlier niwa, with neither of the new fields, is read and moved like any other.
- [ ] A stop note written after the change, under the recorded id, reads `stopped-on-purpose`. `niwa stop` itself refuses a continued session until tsukumogami/niwa#1865 is fixed; the guide says so, and that issue has the criterion for the command. A session `niwa resume` moved to a new id, then stopped with `niwa stop`, reads `stopped-on-purpose`. A stop note, a claimed wake and a wait record under the recorded id, and the instance's over mark, are still read after it.
- [ ] The mode, the wait record, the owner of the session's prompts and removal's liveness are read under the recorded id. The listing row, the status record, the transcript and the ledger's entries are read under the running id. The workspace's answer commands are given the running id. A test for each fails when the other id is used.
- [ ] A person's activity is read from the transcripts of both ids, and the later time wins. When the first id's transcript is there and can't be read, the activity can't be told. When it's missing, it says nothing.
- [ ] A session the runner continued under a new id, then stopped on a usage limit with nothing asked, is `usage-limit`. With an open question it's `stalled-on-person` or `waiting-on-person` by the same rules as any other. With two job records naming the running id it's `cant-tell` `cause-unknown`.
- [ ] A job record that names the running id, while niwa's records name a different first id, or that first id for another instance, is `cant-tell` `cause-unknown`. So is one that fails any check of its file.
- [ ] A second continuation, under a third id, is recognized the same way, from a made-up record that keeps the first id and names the third. The requirement marks both what the runner writes on a continuation and what it writes on a second one as assumed, not measured.
- [ ] A session brought back by `niwa resume` under a new id, then stopped on its usage limit with nothing asked, is `usage-limit`. What the runner writes into the fresh entry is marked as assumed, not measured.
- [ ] A session with no job entry gets no bring-back: its line, where it has one, is `cant-tell` `cause-unknown`, on a host with acting on as well.
- [ ] No dialog act starts for a session whose running id isn't its recorded one, and no wake still owed to it is sent. Its line is `cant-tell` `state-unknown`, on an armed host and an unarmed one. Ten passes on an armed host add nothing to the host's act history, to the session's attempts or to its wakes, and another session's dialog is still acted on. The owed wake is kept until its 24 hours are over. A session `niwa resume` moved, whose two ids are the same again, is acted on as before.
- [ ] The parent, the over mark and the daemon's log read the same before and after a change. The parent is looked up by the dispatch id: a test moves an idle worker's id and gets the same parent, the same ancestors and one line. The over mark is looked up by the instance: a test moves the id of a unit that is over and it still reads as over. The daemon's log is looked up by the listing row's short id: a test continues a session, settles its first short id in the log and gets that settle under the new id.
- [ ] A session resumed after a `gone` line is filled in at the observer's next start, under its new id, with its own dispatch id and fresh counts. A session the runner continued that has no marker is filled in under its running id with the recorded id beside it, and one that has a marker gets no second one. `docs/guides/session-watcher.md` says that a session resumed after a `gone` line isn't watched until then.
- [ ] A spell in which the kept state can't be read, after an earlier one ended, writes its own `attempts-unreadable` line.
- [ ] niwa's texts no longer state as measured that the runner resumes a session under a new id, and use the held-sessions design's wording: `internal/agentplan/dispatch.go`, `docs/guides/ephemeral-session-instances.md` and `docs/guides/authority-grants.md`. The text on `wake-owned` in `internal/observe/decide.go`, `docs/guides/session-watcher.md` and the PRD also names a wake held for an entry that may be a person's and that niwa can't count.
- [ ] R16 of the PRD says when a job record filed under the first id is the session's own, and the PRD has the criterion that goes with it. The PRD's line about this plan no longer counts its steps. `docs/guides/session-watcher.md` says what follows which id, what `previous_session` is, and that no dialog act is made for a continued session yet.
- [ ] Each rule this step adds is taken out once by hand and seen to fail a test, then put back.
- [ ] After all of the above, the fake runner's log holds no wake or resume call the test didn't make itself, and no stop.

**Check**: Run the functional line in the Scope Summary and see the new scenarios in `test/functional/features/session-watcher-stops.feature` pass with the ones already there, then `go test ./internal/observe/... ./internal/clidoc/... ./internal/cli/... ./internal/removalpass/... ./internal/jobstate/...`. One scenario has the fake runner continue a watched session under a new id and reads the next line in `niwa observe log` under that id with the old one in `previous_session` and no `gone` line; a second stops that session on its usage limit and reads `usage-limit`; a third moves a session to a new id with `niwa resume`, runs `niwa stop` on it and reads `stopped-on-purpose`. Moves cut short, counts and times are tested in `internal/observe` with the pass's own clock and seeded records.

**Dependencies**: Step 1

**Files**: `internal/observe/marker.go`, `internal/observe/unstick_store.go`, `internal/observe/alert_store.go`, `internal/observe/alert.go`, `internal/observe/watcher.go`, `internal/observe/actor.go`, `internal/observe/bringback.go`, `internal/observe/decide.go`, `internal/observe/record.go`, `internal/observe/log.go`, `internal/observe/summary.go`, `internal/observe/sources/jobstate.go`, `internal/jobstate/jobstate.go`, `internal/removalpass/resumed_session.go`, `internal/cli/observe.go`, `internal/cli/observe_bringback.go`, `internal/cli/observe_prompt_owner.go`, `internal/cli/answers.go`, `internal/cli/answers_mode.go`, `internal/cli/stopped_job_entry_test.go`, `internal/agentplan/dispatch.go`, `docs/prds/PRD-session-resume-stopped.md`, `docs/designs/DESIGN-session-resume-stopped.md`, `docs/guides/session-watcher.md`, `docs/guides/ephemeral-session-instances.md`, `docs/guides/authority-grants.md`, `test/functional/`

### Step 3: whether somebody is there is read the same way everywhere

**Goal**: Before any step adds a bring-back, the 30-minute rule gives the same
answer in the pass and right before an act, for a dialog and for a stop, on a
short transcript and on a long one. Already on main:
`activity.QuietBeyondRead`, which trusts the first dated line it read and is
used for stops and by the wake pass; `activity.MaybeNewer`, which gives the
latest time an entry niwa can't place may have been written; the release read of
a stop note, which passes over a compaction summary; and, from step 2, the
pass's read of both transcripts of a session whose id changed. This step makes
the read right before a dialog act follow the ids the same way, pins the
compaction summary, and, in one commit of its own, takes the latest of the first
dated lines, uses the rule for the dialog table too, and counts a recent line
niwa can't place as somebody being there.

**Acceptance Criteria**:

- [ ] The read right before a dialog act takes a person's activity from both transcripts of a session whose id changed, as the pass does: the later time wins, a first transcript that can't be read means the activity can't be told, and a missing one says nothing.
- [ ] A dialog act on a continued session goes ahead under its running id with the facts niwa's records hold under the recorded one, and the line step 2 wrote in its place is gone. A person's turn under either id within 30 minutes refuses it before the stop and again before the wake.
- [ ] A compaction summary newer than a stop note doesn't lift the stop: nobody typed it. The session stays `stopped-on-purpose`, with the summary alone and with it on a long transcript, and a person's turn after it still lifts the stop.
- [ ] A wrong old time on the first dated line, with a newer turn just before the part niwa reads, no longer counts as nobody there. `activity.QuietBeyondRead` takes the latest time among the first dated lines it read.
- [ ] Somebody really gone for more than 30 minutes still counts as gone, on a long transcript, for a dialog and for a stop.
- [ ] A dialog on a long transcript is decided by the 30-minute rule in the pass and in the read right before the act. A test for each place fails when that place alone goes without the rule.
- [ ] A recent line niwa can't place counts as somebody being there, for a dialog and for a stop, in the pass and right before an act, whether or not a known earlier turn stands beside it. It stops counting 30 minutes after the latest time it may have been written.
- [ ] `docs/guides/session-watcher.md` says so, with the cost: such a line can hold a session nobody is in for up to 30 minutes.
- [ ] The wake pass, which uses the same read, passes its own tests, unchanged but for a case this step changes on purpose, which the pull request names.
- [ ] The change to `activity.QuietBeyondRead`, its use for dialogs and the rule for a line niwa can't place are one commit, with their tests.
- [ ] Each rule this step adds is taken out once by hand and seen to fail a test, then put back.
- [ ] No bring-back is wired, and nothing is armed.

**Check**: Run the functional line in the Scope Summary and see the scenarios in `test/functional/features/session-watcher-act.feature` and `test/functional/features/session-watcher-stops.feature` pass, then `go test ./internal/activity/... ./internal/sessionlist/... ./internal/observe/... ./internal/cli/...`. A new scenario leaves a dialog standing on a long transcript nobody has typed in for more than 30 minutes, on a host armed in its temporary home, and sees the fake runner stopped and woken once; the same with a line niwa can't place written a minute ago reads as somebody there and stops nothing.

**Dependencies**: Step 2

**Files**: `internal/activity/activity.go`, `internal/sessionlist/activity.go`, `internal/cli/observe.go`, `internal/cli/observe_unstick.go`, `internal/observe/watcher.go`, `internal/observe/actor.go`, `internal/cli/stop_standing_test.go`, `internal/cli/wake_hooks_test.go`, `docs/guides/session-watcher.md`, `test/functional/features/`

### Step 4: a captured stop replays to the same decision it got live

Already on main: nothing of this. `niwa observe capture` writes a recorded stop from a fixed list of fields (the error fields in `sources`, the settle, its time, any earlier end the log shows and the time a wake was claimed, the listing state, the last live class and step 1's queued count among them) with ids replaced and no text, path or name, and a replay test takes each session down with the fake runner, keeps the decision the pass gave it, runs the capture on it and puts the output through the production cause and decision functions at named clock times, which give the same decision: every cause that is brought back, every one that isn't and that this build can produce, `stopped-on-purpose` and a unit marked over included, and a usage-limit and a failed-request stall that were then stopped with the runner's own stop. A test shows a recorded stop carrying the earlier end, the last settle's time and the claim time, which `sources` doesn't hold, and a replay without each of them giving another decision. A marker string placed in every string field of a session's files, an unknown settle, listing state, error kind and limit type among them, appears in no fixture and no line, and a test doesn't read any host's record.

### Step 5: on a host armed for bring-backs, a session comes back with its recorded options

Already on main: `Config.Unstick` and its wiring, retask's core with the `observe` caller, its hooks before the stop and before the wake and its notice of the calls that were cut, the job record's count of running tasks, the instance lock and the `concurrency` refusal, the limits and the host file, the arm marker, its daily re-check and `disarmed` line, and the wake pass's attached-terminal check. This step adds `Config.BringBack` wired to retask's core; `Config.Attached`, the wake pass's attached-terminal check asked for a stalled session that still runs, in the pass and again under the lock right before the stop, with attached recorded `leave` `held-elsewhere` and can't tell recorded `cant-tell` `holder-unreadable`; its own read of work in flight, which answers none, some or can't tell; the admission of a session that died mid-turn, on no live process and a quiet tree, read again under the lock and interrupting nothing; `Recheck`, the facts read and the whole table run again under the instance lock before a stop and again before the wake, with the bring-back's own facts (`Config.BringBackFacts`, not the dialog act's), read afresh and never from a result kept from an earlier pass, with the listing and the daemon's log both read again right before the act, and with the mode command, the arming and the authority checked at both; the fixed wake message, which tells the session to check before it repeats anything outside the machine and to stop and say so when it can't tell; the act's kind in the store; the armed-acts list on the marker; arming's refusal to cover bring-backs while no holder read is wired; arming's text, which says in plain words before the code is typed that a session cut off mid-step may push, release, comment or call a service twice, names the three stops that may not hold (a session already down and then stopped from Claude's own controls may come back, so may one whose process was killed, and one stopped from Claude's own controls at the moment niwa is acting on it may be woken again), and says `niwa stop` is the way to keep a session down, though Claude or a person can still start it; the same words in the guide's section on arming; the settle's time, read so that a stop dated before the observer's own is left alone; the observer's own counts, the 30-minute wait after an undelivered act, the shorter one of 10 to 30 minutes after `concurrency`, so one locked instance can't use up the host's hourly acts, and the give-up after three; a retask refusal with `open-elsewhere` recorded as `leave` `held-elsewhere`, for a bring-back and a dialog act alike, with the guide saying so, which starts the 30-minute wait, counts no attempt, neither counts toward the give-up nor restarts that count, and counts in the host's hourly acts; the `gave-up` line's field with the last act's reason; the one alert for `attempts-used` and `gave-up`, with its one mark in the session's bring-back entry, cleared where a pass sees the session live and not stalled; the guide's text on what a person can do about each; and the outcome lines. Tests, all in a temporary home with the fake runner, a holder stand-in answering not held and an attached stand-in answering not attached, show: a session killed mid-turn woken in place with launch options equal field by field; one with a process or a changed file in its tree, or whose process or tree can't be read, refused with nothing stopped or woken, whether that was so when the pass read the session or came after it and before the act took the lock; the wake's text in the fake's log telling the session to check before repeating anything outside the machine and to stop and say so when it can't tell; a stalled session stopped and woken at its time and not before, and not stopped while a background shell or any other task runs, one that started after the pass read the session included, or when the count can't be read; a stalled session with a terminal attached, and one where that can't be told, each at the pass and each again under the lock before the stop, with nothing stopped or woken, and each of the four failing with the check taken out; a stalled session on a long transcript brought back, and one on a long transcript with a standing `niwa stop` left alone, each through a whole pass; a transcript that changed after the pass kept its result and before the act, decided from what it holds then, with the test failing when the act uses the kept result; a runner's stop still in progress when the act begins never read as a job that was never settled; a usage-limit stall and a failed-request stall each stopped with the runner's own stop, and a handover made that way, left alone past the due time with `stop-not-ruled-out` in the record; the same stop, a `niwa stop`, a person's turn or an over mark that lands after the `act` decision stopping and waking nothing, and one that lands between the observer's stop and its wake sending no wake; the same at both points for a session another program now holds, a host disarmed, an authority check that no longer passes and a mode command that now holds the session; a session that passes every row recorded `would-act`, with nothing stopped or woken, on a host never armed and on one armed for dialogs only; the runner's own stop settled after the first check has passed and before retask writes its note, which leaves the session down; one `niwa stop`, run on a session a bring-back woke while it runs and on one a bring-back stopped and couldn't wake, keeping each down through later passes, an observer restart and a boot time change; a `niwa stop` refused while the act holds the lock and then run again, which does the same; an old confirmed stop that doesn't vouch for a later note; an observer's stop that failed or never settled, followed by the runner's own stop, left alone with `stop-not-ruled-out`; a session a bring-back stopped and couldn't wake, opened again by somebody with no turn typed and then stopped with the runner's own stop, left alone the same way, as is a bring-back's own stop when the daemon's log doesn't show when the session last started; a stalled session whose wake is refused three times keeping its cause through each retry and ending `gave-up`; three acts in a row refused with `state-unknown` still ending `gave-up`; three acts in a row refused with `open-elsewhere` not ending `gave-up`, and the session brought back once it's free, for one refused before the stop, which stops nothing, and one refused after it; one such refusal between two undelivered tries leaving the count where it was; a dialog act refused that way before the stop leaving no pending wake, and one refused after it keeping its pending wake, tried again within its time limit; a bring-back refused that way after the stop keeping no pending wake and decided again by the whole table after the wait with its confirmed stop kept; the same bring-back when a person used the session in the other program before closing it, decided from what the session looks like then, so a turn they typed counts as their activity, a turn that ended normally there ends the stall, and no wake based on the earlier facts is sent on top of it; a stalled session refused three times with `policy-tightened`, with no stop and no wake, giving one `gave-up` line that names the word and exactly one alert, with ten more passes, a restart and a changed session id adding neither, no alert sent when no route is set, and one more line and alert for a later row of three once the session has worked again; a session that becomes `attempts-used` giving exactly one alert with the stop's cause, none added by later passes, a restart, a changed session id or a change to `gave-up` or back with no work in between, one more once it has worked and stopped for good again, and none for `daily-limit`; a bring-back whose observer dies after the stop recorded as `outcome-lost`, counted as an attempt and as a wake, and never finished by the dialog path; a wake sent and not confirmed (`copy-started`, `copy-left`, `wake-unconfirmed`, `woke-with-drift`) counted as an attempt; a session that stalls again after each delivered wake stopped by its attempt limit, and by its daily limit across causes, and a host stopped by its hourly limit, all counted from acts the test ran and none from seeded records; an arming for dialogs only that still covers dialogs only after an upgrade, both as a marker with no list, which main writes today, and as one whose list names dialogs alone; the text an arming for bring-backs prints before it asks for the code carrying the repeat, each of the three stops that may not hold and `niwa stop`, a dialogs-only arming's text carrying none of them, and the guide carrying the same; an arming made while the holder read doesn't exist, which arms dialogs, writes a list of dialogs only and says why bring-backs aren't covered, and which isn't widened when that read lands; a held lock ending the act `cant-tell` `concurrency` with nothing stopped, retried after the shorter wait; every refusal word of retask's but `open-elsewhere` recorded as the reason; and, with the holder stand-in removed, nothing stopped or woken.

## Implementation Sequence

Step 2 depends on step 1, and step 3 on step 2. Step 4 depends on step 1 and is
built after step 3. Step 5, the only step that adds an act, depends on steps 1,
2 and 3. Each step passes its own tests with nothing from a later one.

The holder read (designed in `docs/designs/DESIGN-niwa-held-sessions.md`) lands
separately. When it does, it fills step 5's seam and nothing else in this plan
changes: a host armed before it stays armed for what it was armed for, and a
person arms it again to cover bring-backs.
