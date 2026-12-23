---
schema: plan/v2
status: Active
execution_mode: single-pr
split_mode_source: none
tracking_level: none
upstream: docs/designs/DESIGN-session-resume-stopped.md
milestone: "Bringing back stopped dispatched sessions"
step_count: 7
---

# PLAN: session-resume-stopped

## Status

Active

## Scope Summary

The observer works out why a dispatched auto session stopped or stalled
(a usage limit, a failed request, a crash, a host restart, a retirement,
a stop somebody made or may have made) and records a decision for every
such session on every host. On a host a person armed for bring-backs, it
brings back the ones the decision table allows, through retask's core and
always with the launch record's options. It starts with `niwa stop`: one run
of it keeps a session down on every path niwa wakes sessions by. A stop the
record shows somebody made, or that the record can't rule out as somebody's,
is left alone whatever else is true of the session. The design names the three
stops that leave nothing to read, and why each stays open. The plan also
covers recorded-stop capture and replay, and an opt-in login item that starts
the observer.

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
session (tsukumogami/niwa#1641). Step 2 adds the holder read as an empty seam
and step 6 builds the act path behind it, so a build of all seven steps records
everything, brings nothing back, and can't be armed for bring-backs until
that read is supplied.

**How the steps are tested.** Every test uses a temporary home directory and
the fake runner, with stand-ins for the holder read, for the check that a
person ran the arm command and for its typed code. Nothing built or tested
here resumes, wakes or stops a real session, and no step asks anyone to arm a
host: arming is a person's act. Functional runs use this line, which leaves
out the scenarios that need a real agent:

`NIWA_TEST_TAGS='~@codex-discovery && ~@codex-live && ~@claude-integration' make test-functional`

## Decomposition Strategy

Step 1 stands alone. It closes the ways a session stopped with `niwa stop` is
woken today, before anything new can wake one, and it's worth having if
nothing after it is built. Steps 2 to 6 read the check it adds.

Step 2 is the walking skeleton of the rest. It records one cause end to end:
a session the functional tests' fake runner takes down on a usage limit
crosses the `sources` fields main has, the facts the CLI hands the pass, the
cause function, the decision function and the decision line, on an observer
with no bring-back wired. It carries the rows that rule somebody's own stop
out from the start, so no later step can add a cause ahead of them. It also
carries the rest of the new words, `decide.go` and the guide's rendered table,
because the package's own tests compare them and a step that wrote a new word
without them would fail. Step 3 widens the path to every row of the design's
cause table. Step 4 makes recorded stops replayable through the same code.
Step 5 keeps the observer on a session whose id changed. Step 6 wires
`Config.BringBack`. Step 7, start at login, needs only the observer and the
scheduler.

## Steps

### Step 1: one niwa stop keeps a session down

**Goal**: After `niwa stop`, only somebody waking the session on purpose releases it: a turn a person typed in it or their answer to a permission prompt, or a `niwa retask` or `niwa resume`. From main it takes the stop note and `StoppedOnPurpose()`, the activity read, the session's ledger, retask's core with its instance lock, the dialog work's owed wake and the wake pass's stopped-on-purpose hold. It adds one shared check of the note, run in retask's core under the instance lock for the `observe`, `wake`, `watch` and `authority-change` callers, before a stop and again right before the wake is sent; the same check in place of the wake pass's own read; an owed dialog wake dropped when the note stands; the note's second write once the process has gone; the note for a listed session with no process; its removal by `niwa resume`; the text of a `niwa stop` refused while an act holds the lock; and the words these write, in `decide.go`, `internal/clidoc` and the guide.

**Acceptance Criteria**:

- [ ] The dialog work stops a session and its wake is refused, so it owes the session one. `niwa stop` run then writes its note over the one there, and no later pass wakes the session, with the observer restarted before the first of them in one case and not in another. The first pass writes `leave` `stopped-on-purpose` and drops the owed wake.
- [ ] A turn the fake writes after `niwa stop` begins and before the process is gone, once as a task notification and once as a prompt a person typed, leaves the session `stopped-on-purpose`. The note on disk is dated after the process went and names the same cut calls as the first write.
- [ ] With the second write made to fail, `niwa stop` exits non-zero and says the session is down and to run it again; run again, it writes the note.
- [ ] After a `niwa stop`, a later turn labelled as a task notification, a scheduled self-wake, another session's message or the harness's own leaves the session `stopped-on-purpose`, and so does a turn the ledger gives to the observer or to a review continuation. A turn with no label, one the ledger can't settle who sent, a resume made outside niwa, and a transcript or ledger that can't be read make the shared check answer that it can't tell: the core refuses with `release-unknown`, the wake pass holds, an owed dialog wake is dropped with a `cant-tell` `release-unknown` line, and nothing is stopped or woken.
- [ ] A turn a person typed after the note, a person's answer to a permission prompt, a `niwa retask`, a `niwa resume` with a prompt and one without each release the stop. A session `niwa authority change` finds stopped on purpose isn't woken, and its notice stays pending.
- [ ] A `niwa resume` that is refused or fails to launch, with a prompt and without, and a `niwa retask` refused before it acts, leave the note as it was, and no later pass wakes the session.
- [ ] A wake the wake pass sent just before `niwa stop`, whose turn lands in the transcript after the note, doesn't release the stop: a `retask` entry counts only when the entry itself is newer than the note.
- [ ] A stop note that is there and can't be read makes each path that wakes by itself refuse with `stop-note-unreadable`, and the fake's log holds no stop and no wake.
- [ ] A session with a standing note that somebody has opened again, with no turn in it yet, is neither stopped nor woken by any of those paths.
- [ ] A session woken by the wake pass and then stopped with one `niwa stop` while it runs stays down through 10 passes of the observer and of the wake pass, a restart of both, a boot time change and a changed session id. So does one that crashed, or was recorded stopped, before `niwa stop` was run on it. `niwa stop` fails when it can't write the note for a session already down.
- [ ] On each of the three paths that exist (the dialog work's owed wake, the wake pass and a review continuation) a stop note recorded after the pass has read the session and before the core takes the lock stops the wake, and so does one put on disk between the core's first check and its last. The fake's log holds no wake.
- [ ] `niwa stop` run while one of those acts holds the instance lock exits non-zero, says the session isn't stopped and to run it again once the act is over, and writes no note. Run again after the act, it succeeds, and no later pass wakes the session.
- [ ] The guide says what releases a `niwa stop`, that a refused one has stopped nothing, and that Claude or a person can still start the session. The word test and the render test fail when guide and code disagree.

**Check**: Run the functional line in the Scope Summary and see the new scenarios in `test/functional/features/` pass, then `go test ./internal/observe/... ./internal/clidoc/... ./internal/workspace/... ./internal/cli/...`. One scenario runs `niwa stop` on a session the wake pass has a wait for, adds a task notification to its transcript, runs the pass and sees no wake in the fake runner's log; it then runs `niwa retask` and sees the session running. The turns written during a stop, the held lock and the note put on disk between the two checks are tested in `internal/cli`, with stand-ins for the runner.

**Dependencies**: None

**Files**: `internal/cli/stop_standing.go`, `internal/cli/stop.go`, `internal/cli/resume.go`, `internal/cli/retask.go`, `internal/cli/wake_hooks.go`, `internal/cli/observe_unstick.go`, `internal/observe/actor.go`, `internal/observe/decide.go`, `internal/clidoc/`, `docs/guides/session-watcher.md`, `docs/guides/program-results.md`, `test/functional/features/`

### Step 2: a usage-limited session is recorded with its cause, and a stop somebody may have made is left alone

**Goal**: A dispatched auto session that dies on a usage-limit error line shows up in `niwa observe log` with cause `usage-limit`, the reset time, the limit type and the decision the table gives at each clock time, unless somebody stopped it or may have. From main it takes the stop classes, `errorKind`, `errorAt`, `limitType` and `limitResets` in a session's `sources`, the daemon's settle, the decision line kind, the per-session store (`UnstickState`), the session facts, the over mark and the wake pass's record. From step 1 it takes `stopStanding` in `internal/cli/stop_standing.go`, the one read of whether a `niwa stop` stands, with its words `stopped-on-purpose`, `release-unknown` and `stop-note-unreadable`; `StopFacts` calls it and adds only what it doesn't answer, whose note it is and when it was written. It adds the log reader's answer to whether the log shows any other end since the job's last claim, kept when a later settle or retirement overwrites the event, and the time of its last settle; the cause, decision and reason words the rest of the feature writes in `decide.go` and `internal/clidoc` with the guide's rendered table; `StopFacts` and its wiring; `causeOf` with the stop note rows, the settle row, the can't-tell row and the usage-limit rows, every other stop reading `cause-unknown` until step 3; `decideBringBack`; the typed unreadable answer from `removal.ReadMark`, with a ledger read for the observer that never removes a ledger; the store's own first-seen time, last live class, last recorded decision and time of a bring-back's confirmed stop, which the clearing of the dialog fields on every pass without a dialog leaves alone; the `Config.Holder` seam, empty in the shipped build; and the pass step, which reads the raw class and reason and not what `DecidedClass` maps them to. No bring-back is wired, so nothing is woken.

**Acceptance Criteria**:

- [ ] For a session on a usage-limit line that the fake's daemon log settles as crashed, with the observer's clock before the reset time, the log has a decision line with cause `usage-limit`, decision `leave`, reason `before-reset`, the reset time and the limit type.
- [ ] A pass at the reset time plus 1 minute still gives `leave` `before-reset`; the first pass at or past the reset time plus 2 minutes writes one more line, `cant-tell` `holder-unreadable`, since no holder read is wired; with the test's holder stand-in answering not held, that line is `would-act` `usage-limit` instead, and with it answering held it is `leave` `held-elsewhere`. Further passes with nothing changed write no line, a restart of the observer between two of them included.
- [ ] The same session stopped with the runner's own stop (settled `killed`, listed `stopped`) is `cant-tell` with cause `cause-unknown` and reason `stop-not-ruled-out` on every pass, the reset time long past included, and the line carries the settle word. So is one settled `killed` and listed `done`, one settled `done` with no retirement before it, one with a settle niwa doesn't know, one killed and then retired, one with no line in the daemon log, one whose log can't be read, and one settled as crashed, one retired and then settled `done`, and one started and never settled, each with a listing that shows `stopped`. A kill before the job's last claim doesn't count against it.
- [ ] A retirement or a crash rules out somebody's stop only when the log shows no other end since the job last started. A job settled with a word niwa doesn't know, or settled `done` with no retirement before it, and then retired or crashed, is `cant-tell` `stop-not-ruled-out` in all four orders, and the line's settle word names the earlier end. A new start after such an end clears it, and a line that retires a job already settled changes nothing. The PRD, the design and the guide state the same rule.
- [ ] A session stopped with `niwa stop` is `leave` `stopped-on-purpose` on every pass, a usage-limit line at the end of its transcript included, and so is a session already down that `niwa stop` is run on afterwards; one whose later turn has no label is `cant-tell` `release-unknown`. A stop note naming a retask caller, with no turn since and no bring-back in the store, is `leave` `retask-stopped`. A `niwa stop` note older than a turn a person typed, and a note with no `by`, leave the cause to the rest of the table. An unreadable note is `cant-tell` `stop-note-unreadable`. The note is found for a session that runs under another id than niwa's records hold.
- [ ] The observer reads the note twice, once for a retask's note and once for a standing `niwa stop`. A note the first read can't read, and one that is first written, changed or removed between the two reads, is `cant-tell` `stop-note-unreadable` for that pass, unless the second read finds a stop that stands, which wins. After a `niwa resume` that is refused or fails to launch, a test compares the note byte for byte with the one before.
- [ ] A session with no `limitResets`, one at or before the error line's own time (`errorAt`), one more than 8 days after it, or one more than 8 days after the pass's clock (with an `errorAt` ahead of the clock, so that the line's own bound passes) is `cant-tell` `reset-unknown`. One exactly 8 days after the line's time is read. A session first seen 10 minutes after its reset time is due at once.
- [ ] A line with the reset time only under the quota limits, one with it only under the error's parameters, and one with both equal give the same decisions at the same times; one with the two differing waits for the later.
- [ ] The line's limit type is `five_hour` or `seven_day` as the transcript named it and `other` for an unknown or missing value, with the same decision and times in all three cases.
- [ ] A session whose unit is marked over with `niwa retire` is `leave` `over`. With a mark the ledger doesn't vouch for, and with another instance's mark and ledger copied in, it is decided as not over. With a mark that can't be read or parsed, a ledger that can't be read beside a mark, a `.niwa` directory that can't be used, or an instance creation time that can't be read beside a mark, it is `cant-tell` `over-unreadable`. The mark and the ledger are byte for byte unchanged afterwards in every case, the copied-in ledger included, and the removal pass and the wake pass treat each of these marks as they did before.
- [ ] The first-seen time and the last live class survive ten passes that find no dialog, and a restart of the observer. The dialog work's own fields, counts and decision lines are the same as before for every class.
- [ ] The guide lists every cause, decision and reason word this plan adds, and the render test and the word test each fail when guide and code disagree.
- [ ] The guide's section on what a `niwa stop` holds says that a `niwa retask` refused before it acts releases nothing, that one that acts and then fails still counts as a deliberate wake, so niwa may wake the session later, and that running `niwa stop` again keeps it down.
- [ ] A test runs the benchmark for deciding, on the fixture the PRD's criterion describes, up to three times. It passes on the first mean of 50 milliseconds or less per pass and fails when all three are over, because a busy machine can push one measurement over the limit and a real slowdown fails all three. With a delay put in by hand that takes the mean over 50 milliseconds, the test is seen to fail.
- [ ] Each rule that keeps a stopped session down (the stop note rows, the settle row and each settle word it covers, the other end kept since the last claim, a note that changes between the two reads, the over mark, the unreadable answers, the holder row) is taken out once by hand and seen to fail a test.
- [ ] After all of the above, the fake runner's log holds no wake or resume call, and no stop the scenario didn't make itself.

**Check**: Run the functional line in the Scope Summary and see the new scenarios in `test/functional/features/` pass, then `go test ./internal/observe/... ./internal/clidoc/... ./internal/removal/... ./internal/cli/...`. One scenario takes an auto session down on a usage-limit line whose reset time is ahead of now and then one whose reset time is past, and reads `niwa observe log` (`before-reset`, then `cant-tell` `holder-unreadable`). A second stops the same session with the fake runner's own stop and reads `stop-not-ruled-out`. The plus 1 and plus 2 minute boundaries, the 8-day bounds and the holder stand-in are tested in `internal/observe` with the pass's own clock (`Config.Now`), since the compiled binary takes neither a clock nor a stand-in.

**Dependencies**: Step 1

**Files**: `internal/observe/decide.go`, `internal/observe/cause.go`, `internal/observe/bringback.go`, `internal/observe/unstick_store.go`, `internal/observe/sources/daemonlog.go`, `internal/observe/watcher.go`, `internal/removal/mark.go`, `internal/removal/ledger.go`, `internal/cli/observe_bringback.go`, `internal/cli/stop_standing_test.go`, `internal/clidoc/`, `docs/guides/session-watcher.md`, `docs/prds/PRD-session-resume-stopped.md`, `docs/designs/DESIGN-session-resume-stopped.md`, `test/functional/features/`

### Step 3: every stop and stall cause is named in the record, and none is acted on

Already on main: the stalled and restart reasons, `errorKind`, the runner's job record reader, the open question and block record, the in-flight mark and the lost-outcome read at start. This step widens step 2's path to the whole cause table and the whole decision table, still record-only and with no new classing: it adds the queued count, the read of the open question and block record for a session with no process, which main makes for a live one only, the rows for a session whose person's answer is owed, the failed-request, restart, retirement and death rows, the workspace's mode command for a bring-back, the `wake-owned` rows over the wake pass's record step 2 reads, and the holds and limits. Tests show every row of the cause table but `handover` and `context-full`, which nothing can produce yet, reached with each row above it passing, so a table in the wrong order fails, and the rows for somebody's own stop checked against a usage-limit line, a server-error line, a crash, a retirement and a host restart; a session stalled on a usage limit and one stalled on a failed request, each then stopped with the fake runner's own stop, and the same stop followed by a successor session taking over the work, which is what a handover made that way looks like, all `cant-tell` `stop-not-ruled-out` on every pass past the time they would have been due; a `server_error` stop due 5, 15 and 45 minutes on, `authentication_failed` and `invalid_request` as `needs-person`, and a missing or unknown kind as `cause-unknown`; a second usage-limit line moving the wait and a normal turn ending the stall; a stall with an open question, a block record or a dialog before it as `stalled-on-person`, one whose job record only states a need decided by its limit, and one niwa can't tell about left; a session with no process and an open question, last seen working, as `stalled-on-person` with an error line and `waiting-on-person` without; a usage-limit, a `server_error` and an `invalid_request` stall, each then crashed, retired and lost to a host restart, keeping its stall's cause and time; a retired session `no-work` at a queued count of 0, due at 1 and `queue-unreadable` with no field; a restart death due at once when last seen working, `idle-retired` when last seen idle, `waiting-on-person` when last seen on a dialog and can't tell with no last live class; a crash `too-soon` on the first pass and due on the second; the wake pass's claimed and held wakes as `wake-owned`, with the 60-minute release and the two holds that don't count; interactive mode, a wait record, recent person activity, a mode command with and without the final say, each unreadable fact's word, and every limit and wait from seeded records; and one line for ten unchanged passes, one more for a changed reason, and `niwa observe summary` counting the same as before.

### Step 4: a captured stop replays to the same decision it got live

Already on main: nothing of this. `niwa observe capture` writes a recorded stop from a fixed list of fields (the error fields in `sources`, the settle, the listing state, the last live class and step 3's queued count among them) with ids replaced and no text, path or name, and a replay test takes each session down with the fake runner, keeps the decision the pass gave it, runs the capture on it and puts the output through the production cause and decision functions at named clock times, which give the same decision: every cause that is brought back, every one that isn't and that this build can produce, `stopped-on-purpose` and a unit marked over included, and a usage-limit and a failed-request stall that were then stopped with the runner's own stop. A marker string placed in every string field of a session's files, an unknown settle, listing state, error kind and limit type among them, appears in no fixture and no line, and a test doesn't read any host's record.

### Step 5: a session keeps being watched when its id changes

Already on main: `niwa resume`'s re-key of niwa's records to a new id, `resumedRunningID` and `sessiontranscript.Find`. This step adds `Config.CurrentID`, the move of the marker, the store entry and the alert entry to the new id, and the `previous_session` field, and it reads the stop note, the wake record and the over mark through the id niwa's own records hold; `niwa resume` itself doesn't change. Tests show a session a person resumed under a new id, and one the fake runner continues under a new id, each still watched on the next pass with counts carried, no `gone` line for the old id and no second alert for one already sent; a `niwa stop` made after the change read as `stopped-on-purpose`, and an over mark and a claimed wake recorded under the first id still read after it; and a session with no job entry getting no bring-back decision.

### Step 6: on a host armed for bring-backs, a session comes back with its recorded options

Already on main: `Config.Unstick` and its wiring, retask's core with the `observe` caller, its hooks before the stop and before the wake and its notice of the calls that were cut, the job record's count of running tasks, the instance lock and the `concurrency` refusal, the limits and the host file, the arm marker, its daily re-check and `disarmed` line. This step adds `Config.BringBack` wired to retask's core; its own read of work in flight, which answers none, some or can't tell; the admission of a session that died mid-turn, on no live process and a quiet tree, read again under the lock and interrupting nothing; `Recheck`, the facts read and the whole table run again under the instance lock before a stop and again before the wake, with the mode command, the arming and the authority checked at both; the fixed wake message, which tells the session to check before it repeats anything outside the machine and to stop and say so when it can't tell; the act's kind in the store; the armed-acts list on the marker; arming's refusal to cover bring-backs while no holder read is wired; arming's text, which says in plain words before the code is typed that a session cut off mid-step may push, release, comment or call a service twice, names the three stops that may not hold (a session already down and then stopped from Claude's own controls may come back, so may one whose process was killed, and one stopped from Claude's own controls at the moment niwa is acting on it may be woken again), and says `niwa stop` is the way to keep a session down, though Claude or a person can still start it; the same words in the guide's section on arming; the settle's time, read so that a stop dated before the observer's own is left alone; the observer's own counts, the 30-minute wait after an undelivered act, the shorter one of 10 to 30 minutes after `concurrency`, so one locked instance can't use up the host's hourly acts, and the give-up after three; the outcome lines; and the guide's entry for `.niwa-launch/stop-notes/` among the places to deny an agent writes to. Tests, all in a temporary home with the fake runner and a holder stand-in answering not held, show: a session killed mid-turn woken in place with launch options equal field by field; one with a process or a changed file in its tree, or whose process or tree can't be read, refused with nothing stopped or woken, whether that was so when the pass read the session or came after it and before the act took the lock; the wake's text in the fake's log telling the session to check before repeating anything outside the machine and to stop and say so when it can't tell; a stalled session stopped and woken at its time and not before, and not stopped while a background shell or any other task runs, one that started after the pass read the session included, or when the count can't be read; a usage-limit stall and a failed-request stall each stopped with the runner's own stop, and a handover made that way, left alone past the due time with `stop-not-ruled-out` in the record; the same stop, a `niwa stop`, a person's turn or an over mark that lands after the `act` decision stopping and waking nothing, and one that lands between the observer's stop and its wake sending no wake; the same at both points for a session another program now holds, a host disarmed, an authority check that no longer passes and a mode command that now holds the session; a session that passes every row recorded `would-act`, with nothing stopped or woken, on a host never armed and on one armed for dialogs only; the runner's own stop settled after the first check has passed and before retask writes its note, which leaves the session down; one `niwa stop`, run on a session a bring-back woke while it runs and on one a bring-back stopped and couldn't wake, keeping each down through later passes, an observer restart and a boot time change; a `niwa stop` refused while the act holds the lock and then run again, which does the same; an old confirmed stop that doesn't vouch for a later note; an observer's stop that failed or never settled, followed by the runner's own stop, left alone with `stop-not-ruled-out`; a session a bring-back stopped and couldn't wake, opened again by somebody with no turn typed and then stopped with the runner's own stop, left alone the same way, as is a bring-back's own stop when the daemon's log doesn't show when the session last started; a stalled session whose wake is refused three times keeping its cause through each retry and ending `gave-up`; a bring-back whose observer dies after the stop recorded as `outcome-lost`, counted as an attempt and as a wake, and never finished by the dialog path; a wake sent and not confirmed (`copy-started`, `copy-left`, `wake-unconfirmed`, `woke-with-drift`) counted as an attempt; a session that stalls again after each delivered wake stopped by its attempt limit, and by its daily limit across causes, and a host stopped by its hourly limit, all counted from acts the test ran and none from seeded records; an arming for dialogs only that still covers dialogs only after an upgrade, both as a marker with no list, which main writes today, and as one whose list names dialogs alone; the text an arming for bring-backs prints before it asks for the code carrying the repeat, each of the three stops that may not hold and `niwa stop`, a dialogs-only arming's text carrying none of them, and the guide carrying the same; an arming made while the holder read doesn't exist, which arms dialogs, writes a list of dialogs only and says why bring-backs aren't covered, and which isn't widened when that read lands; a held lock ending the act `cant-tell` `concurrency` with nothing stopped, retried after the shorter wait; every refusal word of retask's recorded as the reason; and, with the stand-in removed, nothing stopped or woken.

### Step 7: niwa observe at-login installs and removes the login item

Already on main: `internal/watch/scheduler` with its systemd, launch agent and crontab drivers, its records, proof step and removal, and the restart check every niwa command runs. This step adds a job kind to the scheduler's `Spec` for a oneshot at login with its unit shapes, the host-keyed record, a guide section, `niwa observe ensure` (the restart check and nothing else), and `niwa observe at-login on|off|status`, where `on` and `off` make the person check `niwa observe arm` makes and refuse a caller inside an agent session. Tests, in a temporary home with a stand-in for the host's service manager, show `on` and `off` refused for a caller inside an agent session, and for one outside it that fails the person check, with no call to the service manager, one login item installed and removed through each driver, a watch schedule and the login item each removed without touching the other, and `niwa watch schedule status` listing watch jobs only; a real restart is checked by hand on Linux, in a disposable virtual machine with no host armed, and recorded in the pull request. Start-at-login on macOS is covered by the automated tests alone.

## Implementation Sequence

Steps 1, 2 and 3 run in order, and each passes its own tests with nothing from
a later one. Step 1 needs nothing from the rest and is useful if the work
stops there. Step 4 depends on step 3. Step 5 depends only on step 2 and can be built beside steps 3 and 4. Step 6, the
only step that adds an act, depends on steps 3 and 5. Step 7 depends on
nothing here and can be built at any point.

The holder read lands separately. When it does, it fills step 6's seam and
nothing else in this plan changes: a host armed before it stays armed for what
it was armed for, and a person arms it again to cover bring-backs.
