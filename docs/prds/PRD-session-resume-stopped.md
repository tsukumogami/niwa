---
schema: prd/v1
status: Draft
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
  session with its dispatched options, at the right time for its cause,
  through niwa's existing wake-in-place and resume paths. It leaves every
  stop it must not undo, or can't explain, with the cause recorded, acts on
  a host only after that host's record has passed the accuracy check, and
  offers starting the observer at login as a setting that is off by default.
upstream: docs/briefs/BRIEF-session-resume-stopped.md
---

# PRD: session-resume-stopped

## Status

Draft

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
it was dispatched with, brought back at a time that suits its cause. Every
stop the observer decided about has a line in its record naming the cause
and what the observer did or would have done. Sessions that must stay
stopped are still stopped, and the record says why. A session that was
waiting on a person when the runner retired it is still shown as waiting
on a person.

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
  restart stopped to come back the next time I use niwa, or at login if I
  turned that on, so that a restart costs minutes, not a morning.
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
- **Stop**: the observer's class for a session moving from any class that
  isn't a stopped class to one that is, as `docs/guides/session-watcher.md`
  defines a stop. A stop lasts until a pass classes the session as working,
  as standing on a dialog, as a turn that ended, as finished or as gone.
- **Cause**: what this feature decides the stop was caused by, one of the
  cause words in R6. The cause is decided from the observer's class and
  the structured fields the runner wrote; it is never read from message
  text or from text a model wrote.
- **Bring back**: wake the stopped session so it runs again as the same
  session with the launch options it was dispatched with (R13).
- **Attempt**: one bring-back whose wake niwa reports as delivered.
- **Pass**: one run of the observer, every 120 seconds.
- **Acting on / off**: the per-host switch shared with the dialog-unstick
  work (niwa#696). On a host where acting is off, the observer records
  what it would have done and changes nothing.

### Facts the rule reads

- **R1.** For each stopped dispatched session the rule reads: its mode,
  whether it holds a wait record (the hold `niwa wait set` writes), the
  time of its last person activity, whether its unit is marked over, its
  attempt history, and the stop's cause with that cause's evidence (R6).
  Mode, wait record and last person activity come from the session-facts
  work through the interface niwa#697 merged; the over mark and the
  handoff record come from the unit-lifecycle work through the interfaces
  R20 names. This feature reads them and writes none of them.
- **R2.** A fact that can't be read, including a fact whose interface
  isn't present in the build, counts as unreadable. An unreadable fact
  never leads to acting (R5, order 1).
- **R3.** The observer keeps, for each stop, the time it first saw it, the
  cause it decided, the attempt count and the times of its attempts, and
  any reset time it read, in a store that survives its own restarts. A
  restart of the observer can lengthen a wait but never shorten it. The
  store can't be read means the attempt history is unreadable.

### Which sessions

- **R4.** The rule decides only for dispatched sessions its current pass
  classes as stopped for a reason other than finishing or being gone: the
  classes for a usage limit, a failed request, a dead process, retirement
  by the runner, a stop on purpose, and a stopped session it can't tell
  about, plus the causes this feature adds (a host restart and a full
  context). A session standing on a dialog belongs to the dialog-unstick
  work and gets no decision here. A finished or gone session gets none.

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
  | 6 | this stop's attempt count is 3 | `leave` | `attempts-used` |
  | 7 | the session had 6 delivered wakes in the last 24 hours, counting the dialog-unstick work's wakes and an act still in flight | `leave` | `daily-limit` |
  | 8 | the host began 12 acts in the last hour, counting the dialog-unstick work's acts | `leave` | `host-limit` |
  | 9 | person activity within the last 30 minutes | `leave` | `person-active` |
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
  | Usage limit with a readable reset time | `usage-limit` | yes | not before 2 minutes after the reset time the runner named (`before-reset`) |
  | Usage limit with no readable reset time | `reset-unknown` | no; recorded as `cant-tell` | |
  | Failed request a retry can fix (the runner's server or connection error) | `request-failed` | yes | 5 minutes after the stop for the first attempt, 15 for the second, 45 for the third (`backing-off`) |
  | Failed request only a person can fix (an authentication failure, a request the model refused or the API rejected, an unknown error kind) | `needs-person` | no | |
  | Process died | `process-died` | yes | once a second pass in a row still sees it stopped (`too-soon`) |
  | Host restart (R10) | `host-restarted` | yes | on the first pass after the observer starts following the restart |
  | Retired by the runner while idle | `idle-retired` | yes, once work arrives (R9) | until work is queued for it (`no-work`) |
  | Retired by the runner while standing on a dialog | `waiting-on-person` | no | |
  | Full context | `context-full` | no | |
  | Stopped on purpose, with a handoff record naming the stop | `handover` | no | |
  | Stopped on purpose by `niwa stop` | `stopped-on-purpose` | no | |
  | Stopped on purpose with neither record | `cause-unknown` | no; recorded as `cant-tell` | |
  | Any stop the observer can't tell about | `cause-unknown` | no; recorded as `cant-tell` | |

  A cause recorded as `cant-tell` gives decision `cant-tell` at order 4;
  every other never-brought-back cause gives `leave`.
- **R7.** A reset time the runner wrote is used only when it lies in the
  future at the stop and no more than 8 days after it. Any other value is
  unreadable and gives `reset-unknown`.
- **R8.** A session retired while it stood on a dialog stays in the record
  as waiting on a person for as long as it stays stopped, and is never
  brought back by this feature.
- **R9.** Work has arrived for an idle-retired session when the runner's
  own record of the session shows work queued for it. Work handed to the
  session through `niwa retask` already wakes it and needs nothing here.
  When the runner's queued-work field can't be read, the session's
  decision is `cant-tell` with `queue-unreadable`.
- **R10.** A stop is caused by a host restart when the host's boot time is
  later than the last pass that saw the session working, waiting or
  standing on a dialog, and the session isn't running now. The observer
  keeps the boot time it last saw, and the time of each session's last
  such pass, so the comparison survives the observer's own restart.
- **R11.** The observer never brings back a session when a fact is
  unreadable. It records `cant-tell` and decides again on the next pass.

### Bringing a session back

- **R12.** An `act` decision brings the session back through niwa's
  existing paths and no other: a session whose job entry the runner still
  lists is woken in place through `niwa retask`'s path for a stopped
  session, and a session whose job entry or instance is gone is brought
  back through `niwa resume`'s path with the session's launch record. The
  wake carries a fixed message naming the cause, for example: "niwa's
  observer brought this session back after it stopped because a usage
  limit was reached. Nothing was approved or answered for you. Carry on
  with the task you were working on."
- **R13.** A session brought back continues as the same session with the
  launch options it was dispatched with (permission mode, name, model,
  settings, plugin directories, environment). The observer never starts a
  copy of a session and never resumes one with different options. When
  resume would change an option (for example a policy now forces a
  stricter permission mode), the observer doesn't bring the session back
  and records `cant-tell` with resume's own reason word.
- **R14.** When resume moves a session to a new session id, the observer
  keeps watching it under the new id and carries its stop's history (R3)
  to it, the way resume already carries the session's facts.
- **R15.** Immediately before the wake, the observer reads the facts again
  and goes ahead only if the table still gives `act`. Otherwise it records
  what the table now gives.
- **R16.** An act whose outcome is delivered is recorded as one `act` line
  with outcome `delivered` and counts one attempt. Any other outcome counts
  no attempt and is recorded as one `cant-tell` line with the retask or
  resume state word as the reason. An act the observer began but whose
  outcome it never recorded, because it restarted mid-act, is read at the
  next start: a still-stopped session is decided again, and a running one
  is recorded as `cant-tell` with `outcome-lost` and counts no attempt.
- **R17.** The observer sends nothing about a session to any other
  session, and alerts nobody.

### The per-host gate

- **R18.** This feature uses the dialog-unstick work's per-host switch
  unchanged: the same command turns acting on for both, under the same
  four accuracy conditions (`niwa observe summary`), the same daily
  re-check turns it off for both, and the same `disarmed` line records
  it. There is no separate switch per feature or per cause. On a host
  where acting is off, every decision this feature would act on is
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
  dialog-unstick work defines, for each session it decides for, carrying
  the session, its class, the cause word, the decision, the reason word,
  the attempt count, the reset time when the cause is a usage limit, and
  for an act its outcome. A line is written when a session's decision or
  reason changes, and for every act outcome. Decision lines don't change
  the stop, can't-tell and correction counts `niwa observe summary`
  reports.
- **R22.** The cause words, decision words and reason words this feature
  adds, and their meanings, are listed in `docs/guides/session-watcher.md`,
  and a test fails when the list there and the code disagree.
- **R23.** No line carries message text, error text, or any text a model
  wrote (the runner's job detail, for example).

### Start at login

- **R24.** niwa offers a setting that starts the observer when the person
  logs in to the host. It is off by default. Turning it on registers the
  observer to start at login on macOS and Linux; turning it off removes
  that registration; with it off, niwa installs nothing that runs at
  login.
- **R25.** With start-at-login off, after a host restart the observer
  starts at the next niwa command run on the host (the restart check every
  niwa command already makes), and its first pass decides for the
  sessions the restart stopped. With it on, that happens without any niwa
  command.

### Recorded stops for acceptance

- **R26.** Stops that can't be produced on demand (a usage limit, a failed
  request, a full context, a host restart) can be captured from a real
  host as a recorded stop holding only the structured inputs the observer
  read (listing row, job state fields, transcript error fields, daemon log
  events, boot time, the clock), with ids replaced and all message text
  removed. A recorded stop is replayed through the same classification and
  decision code a live stop takes, at a clock the replay sets. Replayed
  stops never count toward a host's accuracy record.

### Non-functional

- **R27.** An act in progress, including one that takes retask's or
  resume's longest run, doesn't delay any pass's record lines by more than
  one pass interval. The observer runs at most one act per session at a
  time, shared with the dialog-unstick work.
- **R28.** A failure anywhere in acting (a refusal, a timeout, an
  unreadable fact) leaves the session stopped. It never leaves a copy
  running, a session resumed with other options, or a call approved.
- **R29.** Acting doesn't change which instances `niwa reap` removes.
- **R30.** Deciding adds no more than 50 milliseconds to a pass for 50
  watched sessions on a host with nothing to act on.

## Acceptance Criteria

The criteria marked replay run on recorded stops (R26) because the cause
can't be produced on demand; the rest run against a real runner or the
functional tests' fake runner.

- [ ] A working dispatched auto session whose process is killed is, on an
      armed host, running again within three passes as the same session id
      with the same permission mode, name, model and settings, and the
      record carries an `act` line with cause `process-died` and outcome
      `delivered`.
- [ ] The same kill on a host where acting is off leaves the session
      stopped and records `would-act` with cause `process-died`.
- [ ] Replay: a usage-limit stop whose reset time is 05:00 gives `leave`
      with `before-reset` at 04:50 and at 05:01, and `act` with
      `usage-limit` at 05:03; the line names the reset time.
- [ ] Replay: a usage-limit stop with no reset time, or one more than 8
      days ahead, gives `cant-tell` with `reset-unknown` and is never
      brought back.
- [ ] Replay: a server or connection error stop gives `leave`
      `backing-off` 4 minutes after the stop and `act` `request-failed`
      after 5 minutes.
- [ ] Replay: an authentication failure stop and a refused-request stop
      each give `leave` with `needs-person` on every pass and are never
      brought back.
- [ ] Replay: a full-context stop gives `leave` with `context-full` and is
      never brought back.
- [ ] An idle-retired session with no work queued gives `leave` `no-work`;
      when the runner's record shows work queued for it, the next pass
      gives `act` with cause `idle-retired`, and the
      session runs again as the same session.
- [ ] A session retired while standing on a permission prompt is recorded
      with cause `waiting-on-person` on every pass after the retirement and
      is never brought back.
- [ ] With start-at-login off, after a host restart the sessions it
      stopped stay stopped until a niwa command is run; within one pass of
      that command each is decided with cause `host-restarted` and, on an
      armed host, brought back.
- [ ] With start-at-login on, after a host restart those sessions are
      brought back with no niwa command run. Turning the setting off
      removes the registration, and a host that never turned it on has
      none.
- [ ] A session stopped with `niwa stop` is recorded as `leave`
      `stopped-on-purpose` on every pass and never brought back.
- [ ] A session stopped with the runner's own stop command, with a handoff
      record naming it, is recorded as `leave` `handover` and never brought
      back; a successor dispatched for its unit keeps the unit alone.
- [ ] A session stopped with the runner's own stop command and no handoff
      record is recorded as `cant-tell` `cause-unknown` and never brought
      back.
- [ ] A stopped session whose cause the observer can't tell is recorded as
      `cant-tell` `cause-unknown` and never brought back.
- [ ] A session whose unit is marked over, then whose process is killed,
      is recorded as `leave` `over` and never brought back; with the over
      mark's interface absent, the same session is recorded as `cant-tell`
      `over-unreadable`.
- [ ] A session in interactive mode, one holding a wait record, and one
      with person activity in the last 30 minutes are each recorded as
      `leave` with `interactive`, `held` and `person-active`, and none is
      brought back.
- [ ] A session that stops for the same cause after each of three
      delivered attempts is recorded as `leave` `attempts-used` at the
      fourth stop.
- [ ] A session brought back through resume under a new session id is
      still watched, under the new id, with its attempt count carried.
- [ ] When resume would apply a stricter permission mode than the one
      recorded, the session is not brought back and the line is `cant-tell`
      with resume's reason word.
- [ ] No session is ever running twice after an act: a copy the runner
      starts anyway is removed and the act is recorded as `cant-tell`.
- [ ] The guide lists every cause, decision and reason word this feature
      adds, and the test holding guide and code together passes.
- [ ] `niwa observe summary` reports the same stop, can't-tell and
      correction counts before and after decision lines are added to a
      record.
- [ ] A build with only the record-only behavior, on an armed host, wakes
      and resumes nothing.
- [ ] No record line written by this feature contains message text, error
      text or job detail text (checked against a recorded stop whose text
      fields carry a marker string).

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
recorded host has yet shown non-zero; see Known Limitations.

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

- R9 depends on the runner's queued-work field, which no recorded host has
  yet shown holding work. If the design finds it can't be relied on, an
  idle-retired session stays stopped until a person or a coordinator hands
  it work with `niwa retask`, which already works.
- The full-context stop has no recorded sample yet. Until one is captured,
  a full-context stop is likely recorded as `cause-unknown`, which is also
  left alone.
- The accuracy record a host passes counts all classes together, so a host
  can pass with few usage-limit or process-death stops in it.
- A session left for good (unit over, handover, stopped on purpose,
  context full) keeps its observer marker, so the observer keeps running
  while such a session exists, as it does today.
