---
schema: prd/v1
status: In Progress
problem: |
  A session dispatched through niwa in auto mode that stops for a reason
  unrelated to its work (a usage limit, a failed request, a dead process,
  idle retirement, a host restart) stays stopped until a person brings it
  back by hand. The observer already classes these stops and records that
  acting work would bring three of them back, but it acts on nothing, and
  some stops (a deliberate stop, a handover, a unit marked over, a full
  context, a cause nobody can establish) must never be undone.
goals: |
  The observer brings a stopped dispatched auto session back as the same
  session with its dispatched options, at the time its cause allows,
  through niwa's existing wake-in-place and resume paths. It leaves every
  stop it must not undo, or can't explain, with the cause recorded, acts on
  a host only after that host's record has passed the accuracy check, and
  offers starting the observer at login as a setting that is off by default.
absorbed:
  - docs/briefs/BRIEF-session-resume-stopped.md
---

# PRD: session-resume-stopped

## Status

In Progress

Absorbed [BRIEF-session-resume-stopped](docs/briefs/BRIEF-session-resume-stopped.md); carried in Absorbed Brief.

## Absorbed Brief

**Why this exists.** A session started with `niwa dispatch` in auto mode can
stop for a reason that has nothing to do with its work: a usage limit, a
failed request, a dead process, idle retirement, a host restart. It stays
stopped until a person notices and brings it back by hand. The observer
already classes these stops and records that acting work would bring some of
them back, but it acts on nothing, and some stops (a deliberate stop, a
handover, a unit marked over, a full context, a cause nobody can establish)
must never be undone.

**The outcome a user should get.** A person who dispatches auto sessions and
leaves, or the coordinator reading their results, comes back to find that
sessions stopped by an accident of the environment are running again as the
same sessions with the options they were dispatched with, each brought back
no earlier than its cause allows. Every session that must stay stopped is
still stopped, with its cause in the record, and a session that was waiting
on a person when the runner retired it still shows as waiting on a person.
Nothing acts on a host until that host's record has passed the accuracy
check; until then the record shows what would have been done.

**Who it serves.** The person who dispatched and left; a coordinator session
whose worker died; a person whose host restarted overnight; a coordinator
that stopped a predecessor at a handover and needs it to stay stopped; a
person reviewing a host's record before letting the observer act.

**Where it ends.** In: the decision for each stopped dispatched session, by
cause; bringing sessions back through `niwa retask`'s and `niwa resume`'s
existing paths with their recorded options; the shared per-host switch and
record-only path; recording causes; reading the over mark and handoff record
the unit-lifecycle work writes; start-at-login as a setting off by default;
recorded stops for acceptance. Out: sessions standing on a dialog, review
sessions `niwa watch` starts, idle sessions with open work and nothing set to
wake them, alerting a person, a worker whose coordinator is gone, and writing
the over mark or handoff record.

## Problem Statement

`niwa dispatch` starts a session so it can work while nobody watches it,
and an auto session is the case where nobody is expected to approve or
answer anything. When such a session stops for a reason that has nothing
to do with its work, it stays stopped until a person notices and runs
`niwa retask` or `niwa resume` by hand. The account's usage limit stops
every session on it until the limit resets. A request to the model fails
because the laptop slept or the network dropped. The process is killed or
crashes. The runner retires a session that sat idle. The host restarts. A
session dispatched in the evening can lose the whole night to any of
these.

The observer (`niwa observe`) already watches every dispatched session and
classes each stop: stopped by a usage limit, stopped by a failed request,
process died, retired by the runner, stopped on purpose, can't tell. For
the first three it records `would: bring-back`. Nothing acts on that.

Bringing everything back would be wrong. A session a person or a
coordinator stopped on purpose, or one a successor replaced at a handover,
must stay stopped. So must a session whose unit has been marked over, one
that filled its context (a resume would fail the same way), and one whose
request failed for a reason only a person can fix, such as a login that
expired. A usage limit lifts at a named time, and a resume before then
only fails again. Some stops can't be explained from what niwa can read,
and acting on a guess is worse than leaving the session for a person.

Today the observer's record also loses information a person needs: the
class "failed request" lumps a dropped connection together with an expired
login, a host restart leaves sessions the observer can't explain, a
session the runner retired while it stood on a dialog reads as retired
rather than as waiting on a person, and nothing tells a stop caused by a
full context from one that finished.

## Goals

The person who dispatched auto sessions, or the coordinator session
reading their results, finds that sessions stopped by an accident of the
environment are running again, each as the same session with the options
it was dispatched with, brought back no earlier than the time R6 sets for
its cause. Every stop the observer decided about has a line in its record
naming the cause and what the observer did or would have done. Sessions
that must stay stopped are still stopped, and the record says why. A
session that was waiting on a person when the runner retired it is still
shown as waiting on a person.

Acting is switched on per host, with the same switch the dialog-unstick
work uses, and only once the host's record passes the accuracy check;
until then the record shows what would have been done. A person who wants
sessions back after a restart without typing a niwa command turns on
start-at-login; everyone else gets them back at their next niwa command.

## User Stories

- As a person who dispatched auto sessions before bed, I want sessions a
  usage limit stopped to come back after the limit resets, so that I
  don't lose the rest of the night and they don't fail again by coming
  back early.
- As a coordinator session that dispatched workers, I want a worker whose
  process died to come back as the same session on its own, so that I
  don't have to notice the gap and resume it.
- As a person whose laptop restarted overnight, I want the sessions the
  restart stopped mid-work to come back the next time I use niwa, or at
  login if I turned that on, so that a restart costs minutes, not a
  morning.
- As a coordinator handing a unit to a successor, I want the predecessor I
  stopped to stay stopped, so that two sessions never work the same unit.
- As a person who stopped a session on purpose, I want it to stay stopped
  until I bring it back, so that the observer never overrides me.
- As a person reviewing a host before letting the observer act, I want
  the record to show, for every stop, its cause and what the observer
  would have done, so that I can judge the rule on my own sessions first.
- As a person coming back to a host, I want each session that stays
  stopped to carry its cause (context full, needs a person's login, unit
  over, can't tell), so that I read one record instead of investigating
  every session.

## Requirements

### Terms

- **Dispatched session**: a session the observer watches, meaning one
  started with `niwa dispatch` by a person or by another session, with or
  without a parent. Review sessions `niwa watch` starts are not dispatched
  sessions here.
- **Mode**: the session's current mode, `interactive` or `auto`, as the
  session-facts work (niwa#697) records it.
- **Last person activity**: the time the session-facts work reports for
  the last time a person acted in the session, as `niwa sessions` shows
  it.
- **Stop**: the observer's class for a session moving from any class that
  isn't a stopped class to one that is, as `docs/guides/session-watcher.md`
  defines a stop. A stop lasts until a pass classes the session as working,
  as standing on a dialog, as a turn that ended, as finished or as gone.
- **First seen**: the host-clock time of the first pass that classed a
  stop. Every wait in this document is measured from it unless it says
  otherwise.
- **Cause**: what this feature decides the stop was caused by, one of the
  cause words in R6. The cause is decided from the observer's class and
  the structured fields the runner wrote; it is never read from message
  text or from text a model wrote.
- **Bring back**: wake the stopped session so it runs again as the same
  session with the launch options it was dispatched with (R13).
- **Attempt**: one bring-back whose outcome is `delivered` (R16).
- **Attempt count**: the number of attempts for one session and one
  cause. A pass that classes the session's turn as ended sets every count
  for that session to 0. A stop whose cause differs from the cause of the
  session's previous stop sets the counts of every cause except the new
  one to 0, and keeps the new cause's count. A stop that follows a
  bring-back with no turn ending in between, and has the same cause,
  keeps the count.
- **Pass**: one run of the observer, every 120 seconds.
- **Acting on / off**: the per-host switch shared with the dialog-unstick
  work (niwa#696). On a host where acting is off, the observer records
  what it would have done and changes nothing.
- **Accuracy check**: the four conditions `niwa observe summary` scores a
  host's record against, as `docs/guides/session-watcher.md` lists them:
  at least 200 stops, every planted stop classed as planted, fewer than 1
  in 100 stops corrected, and no more than 1 in 5 stops classed can't
  tell.

### Facts the rule reads

- **R1.** For each stopped dispatched session the rule reads: its mode,
  whether it holds a wait record (the hold `niwa wait set` writes), its
  last person activity, whether its unit is marked over, its attempt
  counts and attempt times, and the stop's cause with that cause's
  evidence (R6). Mode, wait record and last person activity come from the
  session-facts work through the interface niwa#697 merged; the over mark
  and the handoff record come from the unit-lifecycle work through the
  interfaces R20 names. This feature reads them and writes none of them.
- **R2.** A fact that can't be read, including a fact whose interface
  isn't present in the build, counts as unreadable. An unreadable fact
  never leads to acting (R5, order 1). Evidence a cause needs that can't
  be read (an error kind, a reset field, a queued-work field) makes the
  cause `cause-unknown`, or the specific word R6 and R9 give for it.
- **R3.** The observer keeps, for each session, the stop's first-seen
  time, the cause it decided, the attempt counts and attempt times, any
  reset time it read, and the last decision and reason it recorded, in a
  store that survives its own restarts. After the observer restarts it
  takes these from the store, so a restart can lengthen a wait but never
  shorten it and never resets a count. A store that can't be read makes
  the attempt history unreadable.

### Which sessions

- **R4.** The rule decides only for dispatched sessions its current pass
  classes as stopped for a reason other than finishing or being gone: the
  classes for a usage limit, a failed request, a dead process, retirement
  by the runner, a stop on purpose, and a stopped session it can't tell
  about, whichever of these the session's stop is attributed to by R10. A
  session the current pass classes as standing on a dialog belongs to the
  dialog-unstick work and gets no decision here; a stopped session that
  last stood on a dialog does get one (`waiting-on-person`, R6). A finished or gone session gets none, and neither does a
  session that isn't a dispatched session.

### The decision

- **R5.** For each such session, each pass makes exactly one decision,
  checking these in order and stopping at the first that applies:

  | Order | Check | Decision | Reason word |
  |-------|-------|----------|-------------|
  | 1 | a fact (R1) is unreadable | `cant-tell` | `over-unreadable`, `mode-unreadable`, `hold-unreadable`, `attempts-unreadable` or `activity-unreadable` |
  | 2 | the session's unit is marked over | `leave` | `over` |
  | 3 | mode is `interactive` | `leave` | `interactive` |
  | 4 | the cause is one that is never brought back (R6) | `leave` or `cant-tell` | the cause's word from R6 |
  | 5 | the session holds a wait record | `leave` | `held` |
  | 6 | the session's attempt count for this cause is 3 | `leave` | `attempts-used` |
  | 7 | the session had 6 delivered wakes in the last 24 hours, counting the dialog-unstick work's wakes and an act still in flight | `leave` | `daily-limit` |
  | 8 | the host began 12 acts in the last hour, counting the dialog-unstick work's acts | `leave` | `host-limit` |
  | 9 | last person activity within the last 30 minutes | `leave` | `person-active` |
  | 10 | the cause's time to bring back hasn't come (R6) | `leave` | the cause's waiting word from R6 |
  | 11 | none of the above | `act` (acting on) or `would-act` (acting off) | the cause's word from R6 |

  Unreadable facts are checked in the order over mark, mode, wait record,
  attempt history, person activity; the first unreadable one names the
  reason. The over mark comes before mode because a unit marked over is
  never brought back whatever posture its session is in.

- **R6.** The cause decides whether a stop is ever brought back, and
  when:

  | Cause | Cause word | Brought back | When (order 10 waiting word) |
  |-------|-----------|--------------|------------------------------|
  | Usage limit with a readable reset time (R7) | `usage-limit` | yes | at or after 2 minutes past the reset time (`before-reset`) |
  | Usage limit with no readable reset time | `reset-unknown` | no; decision `cant-tell` | |
  | Failed request a retry can fix (the runner's server or connection error kind) | `request-failed` | yes | at or after 5 minutes past first seen when the attempt count is 0, 15 minutes when it is 1, 45 minutes when it is 2 (`backing-off`) |
  | Failed request only a person can fix (an authentication failure, a request the model refused or the API rejected, an unknown error kind) | `needs-person` | no | |
  | Process died | `process-died` | yes | on the second consecutive pass that classes the stop, the first-seen pass being the first (`too-soon`) |
  | Host restart (R10) | `host-restarted` | yes | on the first pass the observer makes after the boot time, with no wait |
  | Retired by the runner while idle, or idle at a host restart | `idle-retired` | yes, once work arrives (R9) | until work is queued for it (`no-work`) |
  | Retired by the runner, or stopped by a host restart, while standing on a dialog | `waiting-on-person` | no | |
  | Full context (R11) | `context-full` | no | |
  | Stopped on purpose, with a handoff record naming the stop | `handover` | no | |
  | Stopped on purpose by `niwa stop` | `stopped-on-purpose` | no | |
  | Stopped on purpose with neither record | `cause-unknown` | no; decision `cant-tell` | |
  | Any stop the observer can't tell about, or whose cause evidence can't be read | `cause-unknown` | no; decision `cant-tell` | |

  A cause marked "decision `cant-tell`" gives decision `cant-tell` at
  order 4; every other never-brought-back cause gives `leave`.
- **R7.** A reset time the runner wrote is readable only when, at first
  seen, it is later than the host clock and no later than 8 days after
  it. Any other value is unreadable and gives `reset-unknown`.
- **R8.** A session whose cause is `waiting-on-person` keeps that cause
  in the record for as long as it stays stopped, and is never brought back
  by this feature.
- **R9.** Work has arrived for an idle-retired session when the runner's
  job record for the session shows a queued count above 0. Work handed to
  the session through `niwa retask` already wakes it and needs nothing
  here. When the runner's queued count can't be read, the decision is
  `cant-tell` with `queue-unreadable`. When work has arrived, order 10
  passes and order 11 acts with cause `idle-retired`.
- **R10.** A stop is caused by a host restart when the host's boot time
  is later than the last pass that classed the session as working and the
  session isn't running now. A session whose last such pass showed it
  standing on a dialog is `waiting-on-person`; one whose last such pass
  showed its turn ended is `idle-retired`. A session with no pass before
  the boot time recorded isn't a host-restart stop and takes the cause its
  class gives. The observer keeps the boot time it last saw and each
  session's last live class and its time in the store (R3). A boot time
  that can't be read skips this check, and the cause comes from the class.
- **R11.** A stop is a full-context stop only when the runner wrote a
  structured field for it that the design names from a captured sample.
  Until that detector is present, such a stop takes the cause its class
  gives, which for a stop the observer can't tell about is
  `cause-unknown`.
- **R12.** The observer never brings back a session when a fact is
  unreadable. It records `cant-tell` and decides again on the next pass.

### Bringing a session back

- **R13.** An `act` decision brings the session back through niwa's
  existing paths and no other: a session whose job entry the runner still
  lists is woken in place through `niwa retask`'s path for a stopped
  session, and a session whose job entry or instance is gone is brought
  back through `niwa resume`'s path with the session's launch record. The
  wake carries a fixed message naming the cause: "niwa's observer brought
  this session back after it stopped (<cause>). Nothing was approved or
  answered for you. Carry on with the task you were working on." The
  continued session has the launch options it was dispatched with
  (permission mode, name, model, settings, plugin directories,
  environment). The observer never asks for a copy and never resumes with
  different options: when retask or resume reports that any launch option
  would differ from the launch record (its `options-drift` word, or
  resume's refusal for a permission mode a policy now forces), the session
  isn't brought back.
- **R14.** When resume moves a session to a new session id, the observer
  keeps watching it under the new id and carries its store entry (R3) to
  it, the way resume already carries the session's facts.
- **R15.** Immediately before the wake, the observer reads every fact
  again and runs the whole table (R5) again; it goes ahead only if the
  table still gives `act`. Otherwise it records what the table now gives.
- **R16.** An act's outcome is `delivered` when retask or resume reports
  the same session running again. A delivered act is recorded as one `act`
  line with outcome `delivered` and counts one attempt. Any other outcome
  counts no attempt and is recorded as one `cant-tell` line whose reason
  is retask's or resume's reason word, from the list in
  `docs/guides/program-results.md` (for example `copy-started` when the
  runner started a copy, which retask removes, or `wake-unconfirmed`). An
  act the observer began but whose outcome it never recorded, because it
  restarted mid-act, is read at the next start: a still-stopped session is
  decided again with no attempt counted, and a running one is recorded as
  `cant-tell` with `outcome-lost` and counts no attempt.
- **R17.** The observer sends nothing about a session to any other
  session, and alerts nobody.

### The per-host gate

- **R18.** This feature uses the dialog-unstick work's per-host switch
  unchanged: the same command turns acting on for both, after the host's
  record passes the accuracy check; the same daily re-check turns it off
  for both when the record no longer passes, and the same `disarmed` line
  records it. There is no separate switch per feature or per cause. On a
  host where acting is off, every decision this feature would act on is
  recorded as `would-act` and nothing is woken or resumed.
- **R19.** A build with the record-only behavior and without the acting
  behavior records every decision this feature would make and can't wake
  or resume anything, whatever the switch says.

### Interfaces to the unit-lifecycle work

- **R20.** This feature reads two facts it doesn't own. The over mark says
  whether removal has marked a session's unit as over; it answers over,
  not over, or unreadable. The handoff record says that a stop was a
  handover to a successor and names the stopped session. Both come from
  the unit-lifecycle work. Until the over mark's interface is present, the
  over fact is unreadable (R2). Until the handoff record's interface is
  present, a stop on purpose that `niwa stop` didn't record is
  `cause-unknown`. The observer never writes or clears either.

### The record

- **R21.** The observer writes a decision line, in the line kind the
  dialog-unstick work defines, carrying the session, its class, the cause
  word, the decision, the reason word, the attempt count for the cause,
  the reset time when the cause is `usage-limit`, and for an act its
  outcome. It writes one when a session's decision or reason differs from
  the last one recorded for it (R3), and one for every act outcome, and
  no other. Decision lines don't change the stop, can't-tell and
  correction counts `niwa observe summary` reports.
- **R22.** The cause words, decision words and reason words this feature
  adds, and their meanings, are listed in `docs/guides/session-watcher.md`,
  and a test fails when the list there and the code disagree.
- **R23.** No line carries message text, error text, or any text a model
  wrote (the runner's job detail, for example).

### Start at login

- **R24.** niwa offers a setting that starts the observer when the person
  logs in to the host. It is off by default. The setting is the
  `[global] start_observer_at_login` key, `false` unless set; the design
  names the command that sets it. Turning it on installs a per-user login
  item that starts the observer (a user service on Linux, a user launch
  agent on macOS); turning it off removes that item; with it
  off, niwa has no login item installed.
- **R25.** With start-at-login off, after a host restart the observer
  starts at the next niwa command run on the host, through the restart
  check every niwa command already makes, and its first pass decides for
  the sessions the restart stopped. With it on, that happens at login with
  no niwa command run.

### Recorded stops for acceptance

- **R26.** Stops that can't be produced on demand (a usage limit, a failed
  request, a full context, a host restart) can be captured from a real
  host as a recorded stop holding only the structured inputs the observer
  read (listing row, job state fields, transcript error fields, daemon log
  events, boot time, the clock), with ids replaced and all message text
  removed. A recorded stop is replayed through the same classification and
  decision code a live stop takes, with the decision evaluated at each
  clock time the replay names rather than on pass boundaries. Replayed
  stops never count toward a host's accuracy record.

### Non-functional

- **R27.** An act runs apart from the pass loop: while an act is in
  progress, every pass still starts on schedule and writes its lines. The
  observer runs at most one act per session at a time, shared with the
  dialog-unstick work. This feature's own act in flight on a session
  counts as another act in flight for the due-question-wake work
  (niwa#822), which leaves such a session alone with `act-pending`.
  A pass never waits on a session another act holds. While a
  hand-run `niwa resume` or `niwa retask`, or the due-question-wake
  work's wake, holds a session, the pass skips that session, records it
  `leave` `act-pending`, and decides it on the first pass after the hold
  ends; nothing it would have written for that session is lost. A
  hand-run `niwa resume` or `niwa retask` on a session the observer is
  acting on waits for the act to end rather than running beside it.
  The host's act and boot-time record has more than one
  writer (the observer and the due-question-wake work's scheduled pass).
  No write to it, the boot time included, drops an act another writer
  recorded.
- **R28.** A failure anywhere in acting (a refusal, a timeout, an
  unreadable fact) leaves the session stopped. It never leaves a copy
  running, a session resumed with other options, or a call approved.
- **R29.** Acting doesn't change which instances `niwa reap` removes.
- **R30.** Deciding adds no more than 50 milliseconds, as the mean over
  100 passes in the package's Go benchmark, to a pass for 50 watched
  sessions with nothing to act on.

## Acceptance Criteria

Criteria marked replay run on recorded stops (R26) because the cause can't
be produced on demand. Criteria marked fake run against the functional
tests' fake runner, which writes the listing, job records and transcript
fields a test sets and logs every wake and resume call it receives. An
armed host is one where the shared switch is on (R18); a test arms it with
a record that passes the accuracy check.

Bringing back:

- [ ] Fake: a working dispatched auto session whose process is killed on
      an armed host gives `leave` `too-soon` on the first pass that sees
      the stop, then `act` `process-died` with outcome `delivered` on the
      next; the fake logs one wake in place for the same session id, and
      the session's permission mode, name, model, settings, plugin
      directories and environment equal its launch record.
- [ ] Fake: the same session with its job entry and instance removed is
      brought back through resume (the fake logs a resume, not a wake in
      place), with the same launch options compared field by field.
- [ ] Fake: the wake message the fake receives is the fixed message from
      R13 with the cause word filled in.
- [ ] Fake: the same kill on a host where acting is off leaves the session
      stopped, logs no wake or resume, and records `would-act`
      `process-died`.
- [ ] Fake: a build with only the record-only behavior, on an armed host,
      logs no wake or resume for any cause.
- [ ] Replay: a usage-limit stop whose reset time is 05:00 gives `leave`
      `before-reset` at 04:50, 05:01 and 05:01:59, and `act`
      `usage-limit` at 05:02; the line carries the reset time.
- [ ] Replay: a usage-limit stop with no reset time, one already past at
      first seen, and one more than 8 days after first seen each give
      `cant-tell` `reset-unknown`; one exactly 8 days ahead gives `leave`
      `before-reset`.
- [ ] Replay: a server or connection error stop gives `leave`
      `backing-off` at 4 minutes after first seen and `act`
      `request-failed` at 5; after one delivered attempt and a new stop
      with no turn ended, `backing-off` at 14 minutes and `act` at 15;
      after two, `backing-off` at 44 and `act` at 45.
- [ ] Replay: an authentication failure stop, a refused-request stop and
      a stop with an error kind the rule doesn't know each give `leave`
      `needs-person` on every pass; a failed-request stop whose error kind
      can't be read gives `cant-tell` `cause-unknown`.
- [ ] Fake: an idle-retired session whose job record shows a queued count
      of 0 gives `leave` `no-work`; when the fake sets the count to 1, the
      next pass gives `act` `idle-retired` and the fake logs one wake for
      the same session id. With the count field removed, the decision is
      `cant-tell` `queue-unreadable`.
- [ ] Fake: a session retired while standing on a permission prompt is
      recorded with cause `waiting-on-person` on every pass after the
      retirement and no wake or resume is logged.

Host restart and start at login:

- [ ] Fake, with the host's boot time set by the test: sessions last seen
      working before a boot time change stay stopped while no niwa
      command runs; the first niwa command starts the observer, and its
      first pass records `host-restarted` for each and, on an armed host,
      logs a wake for each. A session last seen with its turn ended is
      recorded `idle-retired`, and one last seen on a dialog
      `waiting-on-person`.
- [ ] The same boot time change with the observer's store kept across an
      observer restart gives the same decisions. With the boot time made
      unreadable, or for a session first seen after the boot time, no
      `host-restarted` cause is recorded and the cause comes from the
      class.
- [ ] On Linux, turning start-at-login on installs niwa's user service and
      enables it; turning it off removes it; a host that never turned it
      on has none. On macOS, the same holds for niwa's user launch agent.
- [ ] On a host with start-at-login on, a real restart brings back a
      session the restart stopped mid-work with no niwa command run (a
      manual check, run once per platform and recorded in the pull
      request).

Leaving alone:

- [ ] Fake: a session stopped with `niwa stop` is recorded `leave`
      `stopped-on-purpose` on every pass.
- [ ] Fake: a session stopped with the runner's own stop command and a
      handoff record naming it (written by a test fixture in the
      unit-lifecycle interface's form) is recorded `leave` `handover`;
      without the handoff record it is `cant-tell` `cause-unknown`.
- [ ] Fake: a stopped session the observer classes as can't tell is
      recorded `cant-tell` `cause-unknown`.
- [ ] Fake: a session whose unit a test fixture marks over, then whose
      process is killed, is recorded `leave` `over`; with the over mark's
      interface absent from the build, the same session is `cant-tell`
      `over-unreadable`.
- [ ] Replay: with the full-context detector absent, a full-context stop
      gives `cant-tell` `cause-unknown`; with it present (once a sample is
      captured), `leave` `context-full`.
- [ ] Fake: a killed session in interactive mode, one holding a wait
      record, and one with person activity 10 minutes ago are recorded
      `leave` `interactive`, `held` and `person-active`. The last gives
      `act` once its activity is 31 minutes old.
- [ ] Fake: with each of mode, wait record, attempt store and person
      activity made unreadable in turn, a killed session is recorded
      `cant-tell` with `mode-unreadable`, `hold-unreadable`,
      `attempts-unreadable` and `activity-unreadable`; with mode and wait
      record both unreadable the reason is `mode-unreadable`.
- [ ] Fake: none of these gets a decision line: a session standing on a
      dialog, a finished session, a gone session, and a review session
      `niwa watch` started.

Limits and failures:

- [ ] Fake: a session killed again after each of three delivered attempts,
      with no turn ended in between, is recorded `leave` `attempts-used`
      at the fourth stop; the same session whose turn ends after the third
      attempt is brought back at its next kill.
- [ ] Fake: a session with 6 delivered wakes in the last 24 hours, made of
      this feature's and the dialog-unstick work's, is recorded `leave`
      `daily-limit`; with 12 acts begun on the host in the last hour, a
      different session is recorded `leave` `host-limit`.
- [ ] Fake: a session whose mode the test switches to interactive between
      the decision and the wake is not woken, and the line records `leave`
      `interactive`.
- [ ] Fake: when the fake starts a copy on wake, the copy is removed by
      retask, no attempt is counted, and the line is `cant-tell`
      `copy-started`; when the fake refuses the wake, the line is
      `cant-tell` with retask's reason word and the session is still
      stopped.
- [ ] Fake: when resume would apply a stricter permission mode than the
      launch record holds, no resume is logged and the line is
      `cant-tell` with resume's reason word.
- [ ] Fake: an observer killed mid-act and restarted records `cant-tell`
      `outcome-lost` for a session that is running and decides again for
      one still stopped; neither counts an attempt.
- [ ] Fake: a session whose lock a hand-run `niwa resume` holds through
      a pass is recorded `leave` `act-pending` on that pass, the pass
      finishes on schedule with every other session decided, and the
      first pass after the resume ends decides the session from its kept
      state.
- [ ] Fake: a boot time written by the observer at the same moment the
      due-question-wake work's scheduled pass records an act leaves both
      the boot time and the act in the host's record.
- [ ] Fake: after an observer restart, a request-failed session's
      backoff, its attempt count and the host's act counts read the same
      as before the restart.
- [ ] Fake: a session brought back through resume under a new session id
      is still watched under the new id, with its attempt count carried.
- [ ] Fake: with the fake holding a wake for 5 minutes, passes still start
      every 120 seconds and write their lines.
- [ ] Fake: during every bring-back above, the fake logs no message sent
      to any other session.
- [ ] `niwa reap` removes the same instances on a host where acting is on
      as where it is off, for the same sessions.
- [ ] The daily re-check on a host whose record no longer passes the
      accuracy check turns acting off for both features and writes one
      `disarmed` line; the next kill is recorded `would-act`.

Record:

- [ ] Fake: a session left stopped for 10 passes with an unchanged
      decision has one decision line; a change of reason adds one more,
      and every act outcome adds one. Each line has the session, class,
      cause, decision, reason and attempt count, and a usage-limit line
      has the reset time.
- [ ] `niwa observe summary` reports the same stop, can't-tell and
      correction counts before and after decision lines and replayed
      stops are added to a host's record.
- [ ] The guide lists every cause, decision and reason word this feature
      adds, and the test holding guide and code together passes.
- [ ] Replay: no line written for a recorded stop whose text fields carry
      a marker string contains that string.
- [ ] The Go benchmark for deciding over 50 watched sessions with nothing
      to act on reports a mean of 50 milliseconds or less per pass.

## Out of Scope

- Sessions standing on a permission prompt or a question dialog. The
  dialog-unstick work (niwa#696) owns them; this feature shares its
  switch, decision line and act limits instead of adding its own.
- Review sessions `niwa watch` starts.
- A session idle with open work and nothing set to wake it. It hasn't
  stopped, so it gets no decision here.
- Alerting a person that a session is waiting on them, and a worker whose
  coordinator session is gone. Both are separate work.
- Writing the handoff record or the over mark. The unit-lifecycle work
  writes both; this feature only reads them (R20).
- Re-presenting a dialog that stood when the runner retired a session. The
  runner decides what a session shows when it is next opened.
- Retrying a stop a resume can't help, such as a login that expired.
- Any cross-host view of decisions.

## Decisions and Trade-offs

**One switch for dialogs and stops.** Acting is turned on per host with
the dialog-unstick work's switch, not one per feature or per cause. A
second switch would gate the same risk (niwa putting a turn into a session
nobody is watching) behind the same accuracy record, and would let a host
end up acting on one half and not the other with no record of why.
Alternative: one switch per cause, so a host could act on process deaths
before usage limits. Rejected: the accuracy record counts all classes
together, so a per-cause switch would claim a precision the record can't
back.

**Queued work is the runner's signal, not niwa's.** niwa keeps no queue,
and work handed through `niwa retask` already wakes a retired session.
What's left is work the runner itself holds for the session, which its own
job record counts. Alternative: treat a cross-session message to the
session as work. Rejected for now: niwa can't see such a message without
reading message content. This leaves R9 resting on a runner field no
recorded host has yet shown above 0; see Known Limitations.

**A usage limit is waited out, not told from a spend limit.** The runner
writes one error kind for every limit it stops a session on, and the only
credit signal it writes sits beside a reset time that is still present.
The rule therefore keys on the reset time: a readable one in the next 8
days is waited for, anything else is `reset-unknown` and left. If the
limit doesn't lift, the session stops again and the three-attempt limit
ends it.

**Failed requests are split by what a retry can fix.** The observer's
existing class puts server errors, authentication failures and rejected
requests together. Only the first is helped by a retry; bringing back the
others would loop until the attempt limit. The split is made on the
runner's structured error kind.

**Attempts count until the work moves.** A bring-back that ends its stop
doesn't reset the count; only a turn that ends does, because that is the
first sign the session got past whatever stopped it. Counting per stop
instead would let a session that dies a minute after every wake be brought
back forever.

**A deliberate stop needs a record to be called deliberate.** The runner
writes the same settle event when it kills a finished job, a job a usage
limit stopped, and a job someone stopped. Only a stop `niwa stop` recorded,
or one a handoff record names, is called deliberate. Anything else that
looks deliberate is `cause-unknown`, which is also left alone: the
difference is only in what the record tells a person.

**Lines on change, not every pass.** A stopped session can stay stopped
for days, and a line every 120 seconds would fill the record with
repeats. Lines are written when the decision or reason changes and for
every act outcome.

## Known Limitations

- R9 depends on the runner's queued count, which no recorded host has yet
  shown above 0. If the design finds it can't be relied on, an
  idle-retired session stays stopped until a person or a coordinator hands
  it work with `niwa retask`, which already works.
- The full-context stop has no recorded sample yet. Until one is captured
  and the detector named (R11), a full-context stop is recorded as its
  class gives, which leaves it alone.
- The accuracy record a host passes counts all classes together, so a host
  can pass with few usage-limit or process-death stops in it.
- A session left for good (unit over, handover, stopped on purpose,
  context full) keeps its observer marker, so the observer keeps running
  while such a session exists, as it does today.
- Starting the observer at login is checked on a real restart by hand,
  once per platform; the automated tests simulate the restart by changing
  the boot time the observer reads.
