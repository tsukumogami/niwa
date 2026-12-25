---
schema: prd/v1
status: In Progress
problem: |
  A session dispatched through niwa in auto mode that stops or stalls for a
  reason unrelated to its work (a usage limit, a failed request, a dead
  process, idle retirement, a host restart) stays that way until a person
  brings it back by hand. A usage limit or a failed request usually leaves
  the process alive and idle, so nothing even looks stopped. The observer
  classes these stops and stalls and acts on none of them, and some stops
  must never be undone: one a person or a manager made, one nobody can rule
  that out for, a handover, a unit marked over, a full context.
goals: |
  The observer brings a stopped or stalled dispatched auto session back as
  the same session with its dispatched options, at the time its cause
  allows, through niwa's existing path for waking a session in place. A stop
  niwa can see a person or a manager made is never undone, and neither is one
  it can't rule that out for; R8 names the three stops that leave nothing to
  read. Every stop it leaves has its cause recorded. It never starts or stops a session another program holds, acts
  on a host only after that host's record has passed the accuracy check and
  a person armed it for bring-backs, and offers starting the observer at
  login as a setting that is off by default.
absorbed:
  - docs/briefs/BRIEF-session-resume-stopped.md
---

# PRD: session-resume-stopped

## Status

In Progress

Two plans build this. The first had seven steps and is retired: its steps one
and two are built, the `niwa stop` that keeps a session down and the record of
causes and decisions for a usage limit and for somebody's own stop, which acts
on nothing.
[PLAN-session-bring-back](docs/plans/PLAN-session-bring-back.md) holds the
steps that followed them, one pull request each. The first plan's last step,
starting the observer at login (R27), gets a pull request of its own and isn't
in the second plan. Where this document says what niwa does "today", it means
niwa before the first of those steps.

Absorbed [BRIEF-session-resume-stopped](docs/briefs/BRIEF-session-resume-stopped.md); carried in Absorbed Brief.

## Absorbed Brief

**Why this exists.** A session started with `niwa dispatch` in auto mode can
stop for a reason that has nothing to do with its work: a usage limit, a
failed request, a dead process, idle retirement, a host restart. It stays
stopped until a person notices and brings it back by hand. The observer
already classes these stops, but it acts on nothing, and some stops (a
deliberate stop, a handover, a unit marked over, a full context, a cause
nobody can establish) must never be undone.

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
cause, including a session whose process is still alive and idle after a
usage limit or a failed request; bringing sessions back through `niwa
retask`'s existing path with their recorded options;
the per-host switch and record-only path the dialog work already has;
recording causes; reading the over mark niwa already writes; start-at-login
as a setting off by default; recorded stops for acceptance. Out: sessions
the runner no longer lists (a narrowing this PRD made; see R4), sessions
standing on a dialog, review sessions `niwa watch` starts, idle sessions
with open work and nothing set to wake them, alerting a person that a session
is waiting on them, a worker whose coordinator is gone, writing the over
mark, and the handoff record and the read of who else holds a session, which
other work owns.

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

A usage limit or a failed request usually doesn't end the process: the
runner writes the error as the turn's reply and the session sits alive and
idle. The observer's record names that case too, as stopped by a usage
limit or by a failed request with a reason of its own, and names a death at
a host restart. Both are recorded only. Everything in the observer that
decides something (the dialog work, alerts, the idle workers' path) still
treats those sessions as it did before the record named them.

Bringing everything back would be wrong. A session a person or a coordinator
stopped on purpose, or one a successor replaced at a handover, must stay
stopped, and so must one that may have been stopped that way: the runner
writes the same word when it kills a job itself and when someone tells it
to, so a stalled session a coordinator then stopped can look like one the
limit stopped. So must a session whose unit has been marked over, one that
filled its context (a resume would fail the same way), and one whose request
failed for a reason only a person can fix, such as a login that expired. A
usage limit lifts at a named time, and a wake before then only fails again.
A session cut off in the middle of a step may already have pushed, released
or posted something whose result it never saw, and it can do that twice when
it comes back. A session another program holds (one a person has open in a
terminal or an app, for example) isn't niwa's to stop or start unasked. Some
stops can't be explained from what niwa can read, and acting on a guess is
worse than leaving the session for a person.

Today the observer's record also loses information a person needs. A
session the runner retired while it stood on a dialog reads as retired
rather than as waiting on a person, a stop `niwa stop` made reads the same
as one a retask or the runner made, and nothing tells a stop caused by a
full context from one that finished.

## Goals

The person who dispatched auto sessions, or the coordinator session
reading their results, finds that sessions stopped or stalled by an
accident of the environment are running again, each as the same session
with the options it was dispatched with, brought back no earlier than the
time R6 sets for its cause. Every stop and stall the observer decided
about has a line in its record naming the cause and what the observer did
or would have done. Sessions niwa can tell must stay stopped, or can't rule
that out for, are still stopped, and the record says why. A session that was waiting on a person when the
runner retired it is still shown as waiting on a person. A session another
program holds is never stopped or started by the observer.

Acting is switched on per host, with the switch the dialog work already has,
and only once the host's record passes the accuracy check and a person arms
it for bring-backs, having been told what can go wrong; until then the
record shows what would have been done. A person who wants sessions back
after a restart without typing a niwa command turns on start-at-login;
everyone else gets them back at the next niwa command run on the host.

## User Stories

- As a person who dispatched auto sessions before bed, I want sessions a
  usage limit stopped or stalled to come back after the limit resets, so
  that I don't lose the rest of the night and they don't fail again by
  coming back early.
- As a coordinator session that dispatched workers, I want a worker whose
  process died to come back as the same session on its own, so that I
  don't have to notice the gap and resume it.
- As a person whose laptop restarted overnight, I want the sessions the
  restart stopped mid-work to come back the next time niwa runs, or at
  login if I turned that on, so that a restart costs minutes, not a
  morning.
- As a coordinator handing a unit to a successor, I want the predecessor I
  stopped to stay stopped, so that two sessions never work the same unit.
- As a person who stopped a session on purpose, I want it to stay stopped
  until I bring it back, whatever else was wrong with it, and one
  `niwa stop` to be enough, so that niwa never overrides me.
- As a person arming a host, I want to be told before I confirm that a
  session cut off mid-step may push, release or comment twice, which stops
  niwa can miss, and that `niwa stop` is the way to keep a session down, so
  that I choose those risks knowingly, and so that an upgrade never chooses
  them for me.
- As a person with a session open in a terminal or an app, I want the
  observer to leave that session alone, so that nothing stops or restarts
  it under me.
- As a person reviewing a host before letting the observer act, I want
  the record to show, for every stop and stall, its cause and what the
  observer would have done, so that I can judge the rule on my own
  sessions first.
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
- **Mode**: the session's current mode, `interactive` or `auto`, as
  `niwa sessions` reports it.
- **Last person activity**: the time `niwa sessions` reports for the last
  time a person acted in the session. Turns niwa itself sent are not a
  person's.
- **Stop**: the observer's class for a session moving from any class that
  isn't a stopped class to one that is, as `docs/guides/session-watcher.md`
  defines a stop. A stop lasts until a pass classes the session as working,
  as standing on a dialog, as a turn that ended, as finished or as gone.
- **Stall**: a session whose process is alive and idle and whose last turn
  ended on an error the runner wrote in place of the model's reply: its
  usage-limit error or a failed request. A stall is never a turn that ended
  normally. It lasts until a pass finds the session working, standing on a
  dialog, stopped, or idle with a last turn that isn't such an error.
- **First seen**: the host-clock time of the first pass that classed a
  stop or a stall. Every wait in this document is measured from it unless
  it says otherwise. A stop or stall that follows a delivered bring-back,
  and one whose cause differs from the cause the last pass decided, has a
  first seen of its own: the first pass that classes it after the
  bring-back or with the new cause.
- **Cause**: what this feature decides the stop or stall was caused by,
  one of the cause words in R6. The cause is decided from the observer's
  class and the structured fields the runner and niwa wrote; it is never
  read from message text or from text a model wrote.
- **Bring back**: wake the session so it runs again as the same session
  with the launch options it was dispatched with (R15).
- **Attempt**: one bring-back whose wake was sent, or may have been: its
  outcome is `delivered`, or one of the words R19 lists for a wake that was
  sent and not confirmed, or `outcome-lost`.
- **Attempt count**: the number of attempts for one session and one
  cause. A pass that classes the session's turn as ended normally sets
  every count for that session to 0. Nothing else does: a stop or stall
  that follows a bring-back with no turn ending normally in between keeps
  every cause's count as it was, whatever its own cause.
- **Pass**: one run of the observer, every 120 seconds.
- **Last live class**: how the observer last classed the session while its
  process ran (working, standing on a dialog, turn ended and somebody asked,
  turn ended and nobody asked, stalled, can't tell), with the time of that
  pass. A turn that ended with a need stated for a person counts as somebody
  asked. A stall also keeps whether a person's answer was owed (R9a).
- **Settle**: the line the runner's daemon writes in its own log when a
  job's process ends. It has one word for how the process ended and says
  neither who asked nor why.
- **Acting on / off**: the per-host switch `niwa observe arm` and `niwa
  observe disarm` set, which the dialog work already uses. On a host
  where acting is off, the observer records what it would have done and
  changes nothing.
- **Accuracy check**: the four conditions `niwa observe summary` scores a
  host's record against, as `docs/guides/session-watcher.md` lists them:
  at least 200 stops, every planted stop classed as planted, fewer than 1
  in 100 stops corrected, and no more than 1 in 5 stops classed can't
  tell.
- **Stop note**: the note niwa writes before it stops a session, with a
  `by` field naming who stopped it: `niwa stop`, or the kind of retask
  caller that stopped the session in order to wake it.
- **Over mark**: the mark niwa's removal writes on a unit's instance when
  the workspace's over command answers that the unit is over, or when a
  person or an ancestor session runs `niwa retire`.
- **Wake pass**: `niwa wake run`, the separate program that wakes a
  session whose wait has an item that was met. It has its own switch, its
  own record and its own count of wakes, which holds a session after 10
  wakes since a person last typed in it, however many days that takes.
- **Held by another program**: a session whose conversation a live program
  other than niwa's own background worker has open, in a plain terminal or
  an app for example. A session with a terminal attached to it counts as
  held too, by a check of its own (R23).

### Facts the rule reads

- **R1.** For each stopped or stalled dispatched session the rule reads:
  its mode, whether it holds a wait record (the hold `niwa wait set`
  writes), its last person activity, whether its unit is marked over, its
  stop note, whether the wake pass has a wake waiting for it (R12), its
  attempt counts and times, whether another program holds it (R23), and
  the cause with that cause's evidence (R6). Mode, wait record and last
  person activity are the facts `niwa sessions` reports. This feature
  reads all of these and writes none of them.
- **R2.** A fact that can't be read, including a fact whose reader isn't
  present in the build, counts as unreadable. An unreadable fact never leads
  to acting. What it leads to is given where the fact is read: R5's order 1
  and order 14, R9 for the queued count, R9a for whether an answer is owed,
  R10 for the boot time, R12 for the wake pass's record, R15 for work in
  flight and R17 for the authority check. Evidence a cause needs that can't
  be read (an error kind, a reset field, a queued-work field, a stop note
  that is there and fails its read) makes the cause `cause-unknown`, or the
  specific word R6 and R9 give for it.
- **R3.** The observer keeps, for each session, the first-seen time, the
  cause it decided, the attempt counts and attempt times, the times of
  bring-backs that ended without delivery (R19), the reason of the last one,
  whether a person was told that the observer stopped trying (R20), any
  reset time it read,
  the session's last live class and its time, when it first saw the wake
  pass's record as it now stands (R12), and the last decision and
  reason it recorded, in a store that survives its own restarts. After the
  observer restarts it takes these from the store, so a restart can
  lengthen a wait but never shorten it and never resets a count. For an act
  the store also holds which kind it is, a dialog wake or a bring-back, and
  for a bring-back that stopped a stalled session, that retask confirmed the
  stop was the observer's. A store that can't be read makes the attempt
  history unreadable. An entry an older niwa wrote, with no kind, is a
  dialog wake.

### Which sessions

- **R4.** The rule decides for dispatched sessions the runner still lists
  and its current pass classes in one of two ways. The first is stopped for
  a reason other than finishing: the classes for a usage limit, a failed
  request, a dead process, retirement by the runner, a stop on purpose, and
  a stopped session it can't tell about. The second is stalled: alive and
  idle, with the class for a usage limit or a failed request and the reason
  the observer's record gives that case (`idle-rate-limit-line`,
  `idle-request-error-line`). The record also carries the error kind, the
  limit type and the reset time for such a session, and names a death at a
  host restart (`stopped-by-reboot`). This feature reads the class, the
  reason and those fields as the observer first read them, and not the
  older class the dialog work, the alerts and the idle workers' path map
  them back to. Those three keep the mapped class and behave as they do
  today.

  A session the runner no longer lists is never brought back and gets no
  decision. The observer has nothing to decide on: it classes such a session
  as gone, or as can't tell when it can't rule out that the session still
  runs, and never as stopped, so no cause can be read for it. `niwa retask`
  can't wake it either and refuses with `job-entry-gone`. A person can still
  bring one back with `niwa resume`.

  A session the current pass classes as standing on a dialog belongs to
  the dialog work and gets no decision here; a stopped session that last
  stood on a dialog does get one (`waiting-on-person`, R6). None of these
  gets a decision either: a working session, one whose turn ended normally,
  a finished session, one the runner already relaunched by itself, and a
  session that isn't a dispatched session.

### The decision

- **R5.** For each such session, each pass makes exactly one decision,
  checking these in order and stopping at the first that applies:

  | Order | Check | Decision | Reason word |
  |-------|-------|----------|-------------|
  | 1 | a fact is unreadable: over mark, mode, wait record, attempt history, person activity, activity niwa can't attribute, in that order | `cant-tell` | `over-unreadable`, `mode-unreadable`, `hold-unreadable`, `attempts-unreadable`, `activity-unreadable` or `unattributed-unreadable` |
  | 2 | the session's unit is marked over | `leave` | `over` |
  | 3 | mode is `interactive` | `leave` | `interactive` |
  | 4 | the cause is one that is never brought back (R6) | `leave` or `cant-tell` | the word R6 gives |
  | 5 | the session holds a wait record | `leave` | `held` |
  | 6 | the wake pass has a wake waiting for the session (R12) | `leave` | `wake-owned` |
  | 7 | the session's attempt count for this cause is 3 | `leave` | `attempts-used` |
  | 8 | 3 bring-backs in a row ended without delivery (R19) | `leave` | `gave-up` |
  | 9 | a bring-back ended without delivery less than 30 minutes ago, or found the instance locked and that shorter wait isn't over (R18, R19) | `leave` | `retry-wait` |
  | 10 | the observer sent the session 6 wakes in the last 24 hours, counting the dialog work's wakes and an act still in flight (R11) | `leave` | `daily-limit` |
  | 11 | the host began 12 observer acts in the last hour, counting the dialog work's acts (R11) | `leave` | `host-limit` |
  | 12 | a person acted in the session within the last 30 minutes, or activity niwa can't attribute did | `leave` | `person-active` or `unattributed-active` |
  | 13 | the cause's time to bring back hasn't come (R6), or for `idle-retired` the queued count can't be read (R9) | `leave`, or `cant-tell` for the unreadable count | the cause's waiting word from R6, or `queue-unreadable` |
  | 14 | whether another program holds the session, or for a stalled session whether a terminal is attached to it, can't be read (R23) | `cant-tell` | `holder-unreadable` |
  | 15 | another program holds the session, or a terminal is attached to a stalled one (R23) | `leave` | `held-elsewhere` |
  | 16 | none of the above | `act` (acting on) or `would-act` (acting off) | the cause's word from R6 |

  The first unreadable fact at order 1 names the reason. The over mark
  comes before mode because a unit marked over is never brought back
  whatever posture its session is in. The read of who holds the session
  comes last because it is the one fact whose reader this feature doesn't
  have yet (R23): placed last, the record still shows each session's
  cause and wait, and shows that the holder read is all that stands
  between it and an act.

  A long transcript is read from its end. When that read stops before the
  session's start but reaches back at least 30 minutes and finds nothing a
  person did, no person was active in the last 30 minutes, and the fact isn't
  unreadable. It stays unreadable when those 30 minutes hold a line that
  couldn't be read, or when a person's turn is dated ahead of now. It stays
  unreadable too when the part read holds a person's answer to a permission
  prompt with no time on it, however old, and when no line in that part has a
  time. It also stays unreadable for 30 minutes after niwa's own last prompt, because the
  read could take a person's turn for niwa's. So a second bring-back of such
  a session can come later than its cause's 5 or 15 minutes. That counts no
  attempt, and the next pass decides again. The same holds for activity niwa
  can't attribute. For a session on a dialog the fact stays unreadable for
  now, as before; the second plan has the dialog work use this rule too,
  before anything is brought back.
- **R5a.** A workspace that configures a mode command under
  `[session.answers]` is asked it for a bring-back as it is for a dialog.
  With `final_say` the answer is the session's mode at order 3. Without it
  the command is asked only when the table gives `act` or `would-act`, and
  can only hold the session back: `interactive` gives `leave`
  `workspace-held`. A command that can't answer leaves the session alone
  with the dialog work's word for it, as `cant-tell`. A pass that has no time
  left to ask it leaves the session alone too, and writes no line when the
  session already has one for the same cause and reset time, so sessions
  about which nothing changed don't take turns at `answer-timeout`. The
  workspace's other questions are about a dialog that is standing and aren't
  asked here.

- **R6.** The cause decides whether a stop or stall is ever brought back,
  and when. The rows are checked in order and the first that applies is the
  cause. Everything that could be somebody's own stop comes before every
  cause that is brought back, so a usage limit or a failed request never
  hides one. Rows 3 to 5, 9 and 16 to 19 are about a session with no live
  process. Every other row applies whether the process is gone or alive and
  idle.

  | # | Cause | Cause word | Brought back | When (order 13 waiting word) |
  |---|-------|-----------|--------------|------------------------------|
  | 1 | Stopped by `niwa stop`, and not woken on purpose since (R8) | `stopped-on-purpose` | no; decision `cant-tell`, reason `release-unknown`, when what came after can't be told | |
  | 2 | A stop note that is there and fails its read | `cause-unknown`, reason `stop-note-unreadable` | no; decision `cant-tell` | |
  | 3 | Stopped by a niwa retask whose wake wasn't delivered, unless the observer's store shows the stop was a bring-back's (R8) | `retask-stopped` | no | |
  | 4 | A handoff record names the stop (R22; nothing writes one yet) | `handover` | no | |
  | 5 | Somebody may have stopped it: the runner's record doesn't rule that out, and it isn't a bring-back's own confirmed stop (R8) | `cause-unknown`, reason `stop-not-ruled-out` | no; decision `cant-tell` | |
  | 6 | The observer can't tell about the stop | `cause-unknown` | no; decision `cant-tell` | |
  | 7 | Full context (R13) | `context-full` | no | |
  | 8 | Stalled while a person's answer is owed (R9a), whether or not the process has gone since | `stalled-on-person` | no | |
  | 9 | Retired by the runner, dead, or stopped by a host restart, while a person's answer is owed (R9a), with no error line at the end of its transcript | `waiting-on-person` | no | |
  | 10 | Whether a person's answer is owed can't be told (R9a), or how the session's last turn ended can't be read from its transcript | `cause-unknown` | no; decision `cant-tell` | |
  | 11 | Usage limit, stopped or stalled, with a readable reset time (R7) | `usage-limit` | yes | at or after 2 minutes past the reset time (`before-reset`) |
  | 12 | Usage limit with no readable reset time | `reset-unknown` | no; decision `cant-tell` | |
  | 13 | Failed request a retry can fix (the runner's server error kind), stopped or stalled | `request-failed` | yes | at or after 5 minutes past first seen when the attempt count is 0, 15 minutes when it is 1, 45 minutes when it is 2 (`backing-off`) |
  | 14 | Failed request only a person can fix (an authentication failure, a request the model refused or the API rejected), stopped or stalled | `needs-person` | no | |
  | 15 | A failed request whose error kind can't be read, or is one niwa doesn't know | `cause-unknown` | no; decision `cant-tell` | |
  | 16 | Host restart, last seen working (R10) | `host-restarted` | yes | on the first pass the observer makes after the restart, with no wait |
  | 17 | Host restart, with no last live class kept, or one that was can't tell (R10) | `cause-unknown` | no; decision `cant-tell` | |
  | 18 | Retired by the runner while idle, or idle at a host restart | `idle-retired` | yes, once work arrives (R9) | until work is queued for it (`no-work`) |
  | 19 | Process died, with no host restart | `process-died` | yes | on the second consecutive pass that classes the stop, the first-seen pass being the first (`too-soon`) |
  | 20 | Anything else, or cause evidence that can't be read | `cause-unknown` | no; decision `cant-tell` | |

  A row marked "decision `cant-tell`" gives decision `cant-tell` at order 4,
  with the cause word as the reason unless the row names another; every
  other never-brought-back cause gives `leave`.

  A session the runner lists more than once is one the observer can't tell
  about, whatever each listing would give alone: `cause-unknown`, decision
  `cant-tell`. This is checked right after row 2, so a stop somebody recorded
  still names itself.

  Rows 11 to 15 come before the deaths and the retirement on purpose. A
  session that stalled and was then retired, crashed, or was cut off by a
  host restart keeps the cause its stall had, with that cause's own wait, so
  a restart or a crash never brings a session back before its limit lifts.
  The transcript shows the stall: its last turn is the runner's error line.

  A dropped connection has an error kind of its own that niwa's reader
  doesn't know. A session stopped on one is can't tell and falls to row 6.
  A session alive and idle on one keeps the turn-ended class it had, so it
  gets no decision here. Both are left alone. Adding the kind to the reader
  takes a captured sample of the line and is work of its own; once the
  reader knows it, it belongs in row 13.
- **R7.** A usage limit's reset time is read from the runner's
  usage-limit error line, the last turn of the session's transcript. The
  runner writes it as a number of seconds since the epoch in two places on
  that line, one under the error's own parameters and one under the
  account's quota limits; some lines carry both and some only the second.
  The observer reads both. When both are there and differ it takes the
  later one; when one is there it takes that one. The reset time is
  readable only when it is later than the error line's own timestamp, no
  later than 8 days after it, and no later than 8 days after the time of
  the pass that reads it. Any other value, a value that isn't a
  whole number, or a line with neither field gives `reset-unknown`. A
  reset time that has already passed when the observer first sees the
  session is still readable: the limit has lifted, and the 2 minutes are
  already over.

  The same line names which limit was hit, the five-hour one or the
  seven-day one. That changes nothing about whether or when the session
  comes back: both are waited out to the reset time, and the 8-day bound
  covers the longer one. The observer carries it on the decision line as a
  closed word, `five_hour`, `seven_day`, or `other` for any value it
  doesn't know, so a person reading the record sees which wait it is. A
  limit type that is missing or unknown doesn't make the reset time
  unreadable.

  A stalled session can write further error lines while it waits, as its
  own scheduled work runs into the limit again. Each pass reads the last
  turn as it stands, so the reset time is always the newest line's.
- **R8.** A stop niwa can see a person or a manager made is never undone,
  whatever else is true of the session, and one niwa can't rule that out for
  is left alone too, with the reason recorded. Three reads carry the rule, and
  three stops that leave nothing to read are named after them.

  *niwa's own stop.* A stop is `stopped-on-purpose` when the session's stop
  note says `niwa stop` wrote it and nobody has woken the session on purpose
  since. Two things wake it on purpose: a turn a person typed in it, or a
  person's answer to a permission prompt; and a `niwa retask` or `niwa
  resume` somebody ran on it. Nothing else releases the stop: not a task
  notification, a scheduled self-wake, queued work or another session's
  message, not a host restart or a changed session id, and not a turn the
  observer or the wake pass sent. When niwa can't tell what a later turn came
  from, or can't read the transcript or its own record of the turns it sent,
  the session stays down: the cause is still `stopped-on-purpose`, and the
  decision is `cant-tell` with reason `release-unknown`.

  Every path on which niwa brings a session back by itself reads the note
  this way, with one shared check, under the instance lock and right before
  it sends the wake: this feature's bring-backs, the wake the dialog work
  still owes a session it stopped, the wake pass, and a review `niwa watch`
  continues. `niwa authority change` reads it too: telling a session about a
  change isn't a reason to wake one somebody stopped, so the notice waits for
  the session's next wake. The dialog work, `niwa watch` and `niwa authority
  change` don't read the note today, and the wake pass counts any later turn
  as a release.

  The note has to hold against a turn that lands while the process is ending.
  So `niwa stop` writes it before the stop, and writes it again with a new
  time once the process has gone. When the second write fails, `niwa stop`
  fails, says the session is down and says to run it again.

  `niwa stop` can't run while one of niwa's own acts holds the instance lock.
  It then fails, says the session isn't stopped, and says to run it again
  when the act is over. Run again, it stops the session, or notes one that is
  already down, and the session stays down.

  This holds niwa. It doesn't hold the runner or a person: either can still
  start the session, and niwa stops neither. The note stands over a session
  started that way until somebody wakes it on purpose, so niwa doesn't bring
  it back when it next goes down.

  `niwa stop` writes that note today only when there is a process to stop: on
  a session that is already down it reports success and records nothing, so a
  person who runs it on a session waiting for its limit to lift, or on one a
  bring-back or the dialog work stopped and couldn't wake, would be
  overridden. This feature has `niwa stop` write the note for every listed
  session with no process, in place of any note already there,
  and fail rather than report success when it can't write it. A wake the
  dialog work owes the session is dropped at the next pass.

  *A stop niwa made in order to wake.* A note that names a retask caller,
  with no turn since, is a stop niwa made in order to wake the session and
  then didn't deliver the wake for; the command that made it has already
  reported that to whoever ran it, so it is `retask-stopped` and left. The
  one exception is a bring-back's own stop: the observer's store records the
  act as a bring-back and holds retask's confirmation of the stop with this
  note's time, and the note was written after the runner last started the
  session. The session then keeps the cause its stall had and is decided by
  the table as any stopped session with that cause, R19's wait and give-up
  included. When the store records the bring-back but not the confirmation,
  because the observer never got to store it, somebody else may have made
  the stop: row 3 doesn't apply and row 5 does. With no bring-back in the
  store at all, row 3 applies. A stop the dialog work made is not a
  bring-back's.

  *The runner's own stop.* The runner's stop command leaves no note. The
  runner's daemon settles a job `killed` when it kills a finished job, when
  it kills a job a usage limit stopped, and when somebody told it to stop
  one, and `done` when a person leaves the session themselves; nothing it
  writes says which. So a stop is ruled out as somebody's only when the last
  thing the daemon's log says about the job is one of these and the runner's
  listing doesn't show the job as `stopped`:

  - the process crashed;
  - the daemon retired the job itself and then settled it `done`;
  - the job was started and never settled, and its process is gone.

  A retirement or a crash rules out somebody's stop only if the log shows no
  other end since the runner last started the job. An unknown reason, or
  `done` with no retirement before it, counts as such an end, as a kill does.
  An earlier retirement or crash doesn't, so a job that crashed twice still
  rules out a stop.
  A `retire: settled` line, which the daemon writes about a job that has
  already settled, changes nothing. The decision line's settle word names the
  end that isn't ruled out, `killed` when there was a kill.

  The observer reads only the last part of a long log. When that part holds
  no start of the job, nothing in it rules out a stop, because an earlier end
  may lie before it.

  Every other stop is `cause-unknown` with `stop-not-ruled-out`: a job
  settled `killed`, one settled `done` with no retirement before it, one
  with a settle niwa doesn't know, one retired and not settled yet, one the
  log says nothing about, or nothing in the part of it the observer reads,
  one whose last start isn't in that part, whatever comes after it there, and
  one whose log can't be read. A usage-limit or failed-request line at the
  end of the transcript changes none of this. It says why the session
  stalled, not who stopped it.

  A bring-back's own stop is told from somebody else's by one more read: the
  runner's settle has to be dated at or after the note retask wrote just
  before it stopped the session. An earlier settle is somebody else's stop,
  and the session is left down.

  *What stays out of reach.* Three stops leave nothing that shows somebody
  asked, so the session may come back:

  - A process killed with a signal looks like a crash, and a session whose
    process died has to come back.
  - The runner's own stop, given to a job that is already down (crashed,
    retired, or stopped by a bring-back whose wake didn't go through), has no
    process to end. If the runner then lists the job as `stopped`, the listing
    check above leaves it. If it records nothing at all, the session keeps the
    cause it had. Leaving those down would leave down every crashed or retired
    session.
  - The runner's own stop, given while the observer is stopping the same
    session, shares one settle with the observer's stop. Leaving those down
    would leave down every stalled session the observer stopped.

  `niwa stop` is the way to keep a session down. It is recorded in the first
  two cases, and in the third it is refused until the act is over and holds
  when it is run again.

  A note with no `by`, as an older niwa wrote, is not a person's stop, and
  neither is a `niwa stop` note that a wake on purpose came after: in both
  cases the cause comes from the rest of R6, the runner's own stop included.
  The observer reads the note and never writes or removes one itself; retask
  writes its own note for a stop it makes, as it does today.
- **R9.** Work has arrived for an idle-retired session when the runner's job
  record for the session shows a queued count above 0. Work handed to the
  session through `niwa retask` already wakes it and needs nothing here.
  When the runner's queued count can't be read, the decision at order 13 is
  `cant-tell` with `queue-unreadable`. When work has arrived, order 13
  passes and order 16 acts with cause `idle-retired`.
- **R9a.** A person's answer is owed to a session when it has an open
  question, when the runner holds a block record for it, or when its last
  live class was a dialog or a turn that ended with somebody asked. For a
  stall, that is the last live class from before the stall. A stall with an
  answer owed is `stalled-on-person`, and so is one whose process has gone
  since; any other stop with an answer owed is `waiting-on-person`. The
  session isn't stopped and isn't woken, because a wake would take the
  question away from the person it was put to.

  The runner also writes a stated need into the job record of a session a
  usage limit stalled, so a stated need by itself does not mean a person was
  asked. It can't be told whether an answer is owed in two cases, and both
  are row 10, whatever error line the transcript ends on: a stated need with
  no last live class to judge it by, and an open question or a block record
  that can't be read.
- **R10.** A stop is caused by a host restart when the observer's record
  gives it that reason (`stopped-by-reboot`): the runner started the session
  before the host's boot time and never settled it, the session's last line
  in the record before the boot shows it alive, and the observer hasn't seen
  it alive since. This feature takes the restart from that reason and
  doesn't work out the boot time a second time. A session that was already
  stopped when the host restarted isn't one of these and keeps the cause it
  had. What the session was doing comes from its last live class (R3):
  working is `host-restarted`; stalled keeps the stall's cause; waiting on a
  person, on a dialog or after asking a question, is `waiting-on-person`;
  turn ended with nobody asked is `idle-retired`. A session whose transcript
  ends on the runner's error line is a stall whatever the store holds, and
  rows 8 to 15 decide it. For any other, with no last live class in
  the store, or one that was itself can't tell, the cause is
  `cause-unknown`: niwa doesn't guess that a session was working. A death
  that isn't a host restart needs no last live class to be `process-died`.
  When the boot time can't be read, or the runner started the session after
  it, the observer doesn't give that reason. It classes such a session as
  can't tell or as a dead process, and the cause follows the class.
- **R11.** A bring-back counts against the observer's own limits and no
  other: 3 attempts for a cause, 6 wakes a session in 24 hours, and 12 acts
  a host in an hour. The last two are the dialog work's counters, and a
  dialog wake and a bring-back count in them alike. A wake that was sent and
  not confirmed counts in both the attempts and the 6. The wake pass keeps
  its own count of the wakes it sends, in its own record. Its wakes don't
  count against the observer's limits, and a bring-back doesn't count
  against the wake pass's. A bring-back's turn is entered in the session's
  ledger as niwa's, so neither the wake pass nor the read of last person
  activity takes it for a person's turn.
- **R12.** A session both the observer and the wake pass could wake is the
  wake pass's, for as long as the wake pass is really going to wake it. That
  is the case when its record for the session shows:

  - a wake it has claimed and not settled; or
  - a wake held for the quiet time after a person's turn, or after an entry
    that may be a person's and that niwa can't count; or
  - a wake held because the session's process was still running, or a
    terminal was attached to it, when the process is now gone.

  A wake held for any other reason doesn't make the session the wake pass's.
  Its own limit of 10 and its switch being off are two of them: neither
  clears by itself, so waiting on them could keep the session down for good.
  A wake that shows one of the three for 60 minutes, with the record's state
  and reason word the same on every pass, stops counting as well, since a
  wake pass that runs settles each of them sooner. The observer reads that
  record and never writes it. A record that is there and fails its read, or
  holds a reason word the observer doesn't know, counts as a wake waiting
  for as long as it does. While one is waiting the observer records `leave`
  `wake-owned`, and decides the session again once it isn't.
- **R13.** A stop is a full-context stop only when the runner wrote a
  structured field for it that the design names from a captured sample.
  Until that detector is present, such a stop takes the cause its class
  gives, which for a stop the observer can't tell about is
  `cause-unknown`.
- **R14.** The observer never brings back a session when a fact is
  unreadable. It records the decision R2 points to for that fact and
  decides again on the next pass.

### Bringing a session back

- **R15.** An `act` decision brings the session back through `niwa retask`'s
  existing path and no other. A stalled session, whose process is alive and
  idle, is stopped and woken through that path's handling of a live idle
  session. A stopped session is woken in place. A session the runner no
  longer lists is never brought back, and an instance that was removed is
  never restored (R4).

  A session whose process died in the middle of a turn still reads as
  working in the runner's job record, and retask refuses such a session as
  `busy` today. For a bring-back, retask takes it as a stopped session when,
  and only when, two reads made under the instance lock agree: the runner
  shows no live process for it, and nothing is running in its instance.
  Nothing is interrupted: a session with a process, or with anything running
  in its instance, is still refused, and so is one where either read fails.
  No other caller of retask gets this.

  The wake carries a fixed message naming the cause: "niwa's observer
  brought this session back after it stopped (<cause>). Nothing was approved
  or answered for you. Your last steps may have finished without their
  result being recorded. Before you repeat anything that reaches outside
  this machine (a push, a release, a comment, a message, a call to a
  service), check whether it already happened. If you can't tell, stop and
  say so instead of repeating it. Otherwise carry on with the task you were
  working on." Retask's own notice of the calls that were cut while running
  goes with it, unchanged. niwa can ask the session to check and can't make
  it (R21).

  The continued session has the launch options it was dispatched with
  (permission mode, name, model, settings, plugin directories,
  environment). The observer never asks for a copy and never wakes a session
  with different options: when retask reports that a launch option would
  differ from the launch record (its `options-drift` word) or that a policy
  now forces a stricter permission mode (`policy-tightened`), the session
  isn't brought back. A bring-back passes no admission check, as a hand-run
  `niwa retask` passes none.

  A stalled session with work of its own in flight (a background shell, a
  monitor or any other task its job record counts) is not stopped. The read
  just before the stop answers one of three things: none, some, or can't
  tell. Some gives `leave` `work-in-flight`; can't tell, which a missing
  count is, gives `cant-tell` `in-flight-unreadable`; only none goes ahead.
- **R16.** A session runs under a session id that can differ from the one
  it was dispatched under: `niwa resume` can move niwa's records to a new
  id, and the runner can continue a session under a new id while niwa's
  records keep the first. Either way the observer watches the session
  under the id it runs under now and keeps its store entry (R3) with it.
  Lines written from the pass that finds the change carry the new id, and
  the first of them also carries the id it replaced, so a session brought
  back by a person's `niwa resume` or by the observer isn't recorded as gone
  and then as a stranger.

  When the runner continues a session under a new id, its job record stays
  filed under the first id and names both. That is assumed, not measured, and
  so is that a second continuation keeps the first id and names the third. The
  observer recognizes that record as the session's own, and reads from it
  whether an answer is owed (R9a), the queued count (R9) and the work in flight
  (R15), only when exactly one record names the running id as its current id,
  niwa's records name that record's first id for the same instance, and the
  record passes the same checks of its file as any other. Otherwise the job
  record counts as one that can't be read.
- **R17.** The observer reads every fact again and runs the whole table (R5)
  again while its act holds the instance lock (R18), at two points: before
  it stops a stalled session, and before it sends any wake. It goes ahead
  only if the table still gives `act` for the same cause. For a stopped
  session the first point comes before retask does anything to it. When the
  session is no longer stopped or stalled, or would now be brought back for
  another cause, the act ends `leave` `cause-changed`. Reading before the
  lock is taken isn't enough: another niwa command could change the session
  between the read and the lock. Nor is a result kept from an earlier pass:
  a pass that only records a decision may reuse what it read of a transcript
  that hasn't changed since, and an act reads it afresh at both points.

  At both points the act in progress doesn't count against its own limits
  (orders 10 and 11), so a session's sixth wake and a host's twelfth act
  aren't refused by themselves. At the second point of a stalled session the
  stop is the observer's own, so the cause is the stall's (R8). If that read
  fails, the session is left stopped (R31).

  At both points the observer also runs the two checks the dialog work runs
  before it acts, unchanged: that the host is still armed for this act
  (R21), and the dialog work's authority check for the session. When the
  table or a check says no, the observer records the decision and the word it
  now gives, and changes nothing more. The checks' words are the dialog
  work's: `leave` `disarmed`, `cant-tell` `no-authority` and `cant-tell`
  `authority-unreadable`.
- **R18.** An act runs under the instance lock niwa already takes for `niwa
  resume`, `niwa retask`, `niwa stop` and the wake pass, taken the way those
  take it: one try, with no wait. When another niwa command holds it, the
  act ends with retask's `concurrency` word, nothing is stopped or woken,
  and the session is decided again after a short wait (this one outcome
  doesn't start the 30-minute wait of R19). The wait is there so that one
  instance another command holds for long can't use up the host's 12 acts an
  hour. It is at least 10 minutes and less than 30, and the exact length
  belongs to the build. During it the session is `leave` `retry-wait` (order
  9). A hand-run `niwa resume`, `niwa retask` or `niwa stop` on a session
  the observer is acting on is refused the same way, as it is today for any
  two niwa commands on one instance. A refused `niwa stop` has stopped
  nothing and says so, and running it again once the act is over stops the
  session for good. This feature adds no lock of its own.
- **R19.** An act's outcome is `delivered` when retask reports the same
  session running again. It is recorded as one `act` line with outcome
  `delivered`, counts one attempt, and ends any row of acts without
  delivery. When retask gives any other outcome it is recorded as one
  `cant-tell` line whose reason is retask's reason word, from the list in
  `docs/guides/program-results.md`. One word is recorded differently: a
  refusal with `open-elsewhere`, which says another program has the session
  open, is recorded as `leave` `held-elsewhere`, the word the table has for
  the same fact. That holds for a dialog act too. When the observer's own
  reads called the act off (R15's read of work in flight, R17's table and
  checks) the line carries the decision and the word they gave.

  Some of those outcomes come after the wake was sent: `copy-started`,
  `copy-left`, `wake-unconfirmed` and `woke-with-drift`. The session may
  have taken the turn, so each counts one attempt, as a delivered one does.
  The rest, such as the words for a session whose transcript or start
  directory can't be used (`transcript-gone`, `transcript-dir-gone`,
  `hooks-missing`, `dir-not-trusted`), sent nothing and count none.

  After an act that ended without delivery for any reason but `concurrency`,
  the session isn't tried again for 30 minutes (`retry-wait`), and after 3
  such acts in a row it is left (`gave-up`) until a pass classes it as
  working or as a turn that ended normally. The `gave-up` line also carries
  the reason word of the last of those three acts, in a field of its own, so
  the record says why niwa stopped trying. A `concurrency` outcome neither
  counts toward the 3 nor starts the row again, and neither does an act the
  observer's own reads called off: those facts change by themselves, so it
  starts the 30 minutes and counts no attempt. An act retask refused with
  `open-elsewhere` is treated the same way, whether the refusal came before
  the stop or after it, since whoever has the session open can close it at
  any time. Every act that began counts in the host's 12, however it ended.

  An act the observer began but whose outcome it never recorded, because it
  restarted mid-act, is read at the next start and recorded as `cant-tell`
  with `outcome-lost`. It counts one attempt and one of the session's 6
  wakes, since the wake may have been sent, and one act without delivery.
  The session is then decided again from the start by the table (R31).
- **R20.** The observer sends nothing about a session to any other session.
  It tells a person in one case: when it stops trying to bring a session
  back, which is when the session first becomes `attempts-used` or
  `gave-up`. One alert then goes out over the route `niwa observe alert set`
  configured. It names the session the way that route allows, says niwa
  stopped trying to bring it back, and gives a reason word: the stop's cause
  for `attempts-used`, the last act's word for `gave-up`. It holds no message
  or error text, and has no repeats and no cleared message. It isn't sent
  again until a pass has seen the session working or its turn ended
  normally, whichever of the two words the session has meanwhile, and a
  restart or a changed session id doesn't change that. One the route didn't
  accept is tried again on a later pass. With no route set nothing is sent,
  and the line is the same. `daily-limit` tells nobody, since it ends by
  itself.

### The per-host gate

- **R21.** This feature uses the dialog work's per-host switch: `niwa
  observe arm` turns acting on after the host's record passes the accuracy
  check, the daily re-check turns it off when the record no longer
  passes, and the same `disarmed` line records it. There is no separate
  switch per feature or per cause. Arming stays a person's act: it refuses
  any other caller, as it does today.

  *What an arming covers.* The marker arming writes lists the acts the
  person agreed to: dialogs, or dialogs and bring-backs. A marker with no
  list, as every niwa before this one writes, covers dialogs only. What a
  marker covers never grows by itself. Installing a niwa that can bring
  sessions back doesn't add bring-backs to it, and neither does anything
  else that changes in the build; a person runs `niwa observe arm` again.

  *Bring-backs need the holder read.* While the build has no holder read
  (R23), `niwa observe arm` refuses to cover bring-backs. It arms dialogs,
  writes a marker that lists dialogs only, and says that bring-backs aren't
  covered and why. The holder read arriving later doesn't widen that marker.

  *What the person is told.* Before the person types the code that confirms
  an arming that covers bring-backs, the command says in plain words that it
  arms two things, clearing dialogs and bringing stopped sessions back, and
  that a session cut off in the middle of a step may push, release, comment
  or call a service a second time: niwa tells the session to check first and
  can't make it. It then names three stops that may not hold: a session that
  is already down and is then stopped from Claude's own controls may come
  back, so may one whose process was killed, and a session stopped from
  Claude's own controls at the moment niwa is acting on it may be woken again.
  It says `niwa stop` is the way to
  keep a session down, and what that means: niwa won't bring the session back
  until somebody wakes it, though Claude or a person can still start it. The
  guide says the same. An arming that covers dialogs only mentions none of
  this, and doesn't claim to cover bring-backs.

  On a host where acting is off, or armed for dialogs only, every decision
  this feature would act on is recorded as `would-act` and nothing is
  stopped or woken. A niwa whose observer has no bring-back path wired in
  records `would-act` where a wired one would act, and brings nothing back,
  whatever the marker says.

### What this feature reads and doesn't own

- **R22.** The over mark is read the way the wake pass reads it for its
  `unit-over` hold: a mark that niwa's ledger vouches for means the unit
  is over. No mark, or a mark that doesn't count (one niwa didn't write,
  or one for another instance), means not over. A mark or a ledger entry
  that is there and can't be read is unreadable (R5, order 1), and the
  session is left alone. niwa's reader reports that case and an absent mark
  alike as no mark today, with only the wording of its reason between them;
  this feature needs an answer that tells the two apart. The
  observer never writes or clears the mark and never runs the workspace's
  over command; removal and `niwa retire` do both.

  The handoff record says that a stop was a handover to a successor and
  names the stopped session. Nothing in niwa writes one today; it is
  other work's to add. Until it exists, the observer has no handover
  cause: a stop on purpose that `niwa stop` didn't record is
  `cause-unknown` with `stop-not-ruled-out` and is left alone. When it
  exists, the observer reads it and never writes it.
- **R23.** Nothing niwa does on its own starts or stops a session another
  program holds. For this feature that means the observer never stops a
  stalled session, and never wakes a stopped one, while
  another program holds it (R5, orders 14 and 15). How niwa learns that a
  session is held is designed in `docs/designs/DESIGN-niwa-held-sessions.md`,
  and this feature depends on the read that design describes: until it is
  present in the build the fact is unreadable, and a session that reaches
  order 14 is recorded `cant-tell` `holder-unreadable`. The decisions before
  it are recorded as they are.

  That read answers "not held" for a session whose own background process
  runs with a terminal attached to it, and stopping such a session would
  close somebody's terminal. So a session with a terminal attached counts as
  held here, and this comes from a check of its own: for a stalled session
  that still runs, the observer also reads whether a terminal is attached, in
  the pass, and again under the instance lock right before the stop. Attached
  is order 15 (`leave` `held-elsewhere`). Can't tell is order 14 (`cant-tell`
  `holder-unreadable`). A session with no process has no terminal attached to
  it, and isn't asked. The check is the one the wake pass has. What the wake
  pass does with its answers doesn't change, and neither does the dialog
  work's check of who owns a prompt.

### The record

- **R24.** The observer writes a decision line, in the line kind the dialog
  work defines, carrying the session, its class, the cause word, the
  decision, the reason word, the runner's settle word when the reason is
  `stop-not-ruled-out`, the attempt count for the cause, the reset time and
  the limit type when the cause is `usage-limit`, for an act its outcome,
  and for `gave-up` the reason of the last act (R19). It writes one when a
  session's decision or reason differs from the last one recorded for it (R3)
  or the reset time on it changed, and one for every act outcome, and no other.
  The one exception is a pass with no time left to ask the workspace's mode
  command, which writes no line about a stop that already has one (R5a). An act
  writes its outcome line and no line before it. Decision lines don't change
  the stop, can't-tell and correction counts `niwa observe summary` reports.
- **R25.** The classes, cause words, decision words and reason words this
  feature adds, and their meanings, are listed in
  `docs/guides/session-watcher.md`, and a test fails when the list there
  and the code disagree.
- **R26.** No line carries message text, error text, or any text a model
  wrote (the runner's job detail, for example).

### Start at login

- **R27.** niwa offers a setting that starts the observer when the person
  logs in to the host. It is off by default, and the design names the
  command that turns it on and off and where the setting is kept. The
  command refuses to turn it on or off for a caller inside an agent session,
  so an agent can't install the item by accident. Turning it on installs
  a per-user login item that starts the observer for sessions it already
  watches; turning it off removes that item; with it off, niwa has no login item for the observer installed. The item is
  installed, inspected and removed through the scheduler niwa already has
  for `niwa watch schedule` (a user service on Linux with systemd, a user
  launch agent on macOS, a crontab entry on Linux without a user systemd),
  not through a second installer.
- **R28.** With start-at-login off, after a host restart the observer
  starts at the next niwa command run on the host, through the restart
  check every niwa command already makes, and its first pass decides for
  the sessions the restart stopped. A scheduled `niwa watch` pass is such
  a command, so a host with a watch schedule installed already gets the
  observer back at its first scheduled pass. With start-at-login on, the
  observer starts at login with no niwa command run.

### Recorded stops for acceptance

- **R29.** Stops and stalls that can't be produced on demand (a usage
  limit, a failed request, a full context, a host restart) can be captured
  from a real host as a recorded stop holding only the structured inputs
  the observer read (listing row, job state fields, transcript error
  fields, daemon log events, boot time, the clock), with ids replaced and
  all message text removed. A recorded stop is replayed through the same
  classification and decision code a live stop takes, with the decision
  evaluated at each clock time the replay names rather than on pass
  boundaries. Replayed stops never count toward a host's accuracy record.

### Non-functional

- **R30.** An act runs apart from the pass loop: while an act is in
  progress, every pass still starts on schedule and writes its lines. The
  observer runs at most one act per session at a time, shared with the
  dialog work. The pass stays the only writer of the observer's store.
- **R31.** A failure anywhere in acting (a refusal, a timeout, an
  unreadable fact) leaves a stopped session stopped. A stalled session
  the observer stopped and couldn't wake is left stopped with retask's
  stop note. Later passes decide it again from the start by this feature's
  table, with R19's wait and limits. An interrupted bring-back is decided
  the same way. The dialog work's rule for finishing a wake it began never
  applies to a bring-back, and a bring-back leaves nothing for that rule to
  find. When the observer was interrupted after the stop and before retask's
  confirmation of it was stored, the stop can't be told from somebody
  else's, so the table gives `cause-unknown` and the session stays stopped
  (R8). A failure never leaves a copy running, a session woken with other
  options, or a call approved.
- **R32.** Acting doesn't change which instances `niwa reap` removes.
- **R33.** Deciding adds no more than 50 milliseconds, as the mean over
  100 passes in the package's Go benchmark, to a pass for 50 watched
  sessions with nothing to act on.

## Acceptance Criteria

Criteria marked replay run on recorded stops (R29) because the cause can't
be produced on demand. Criteria marked fake run against the functional
tests' fake runner, which writes the listing, job records and transcript
fields a test sets and logs every stop, wake and resume call it receives
and every message sent to a session. No criterion that names the fake or a
replay touches a real session: tests use a temporary home directory and
stand-ins, and nothing they run stops or wakes a session of the host.
An armed host is one where the switch is on and covers bring-backs (R21);
a test makes it one by writing the marker and a passing record in its
temporary home. No criterion asks a program to arm a real host. A replay is
decided as on an armed host unless it says otherwise. Unless a
criterion says otherwise, the test's stand-in for the holder read (R23)
answers that no other program holds the session, a killed session is
one the fake's daemon log settles as crashed, and a replayed usage-limit or
failed-request stop is one settled as crashed. A criterion that arms runs
the arming code in a temporary home, with stand-ins for the check that a
person ran it and for the typed code. "On every pass" means each pass decides
the same; the record has one line for it (R24).

Bringing back:

- [ ] Fake: a working dispatched auto session whose process is killed on
      an armed host gives `leave` `too-soon` on the first pass that sees
      the stop, then `act` `process-died` with outcome `delivered` on the
      next; the fake logs one wake in place for the same session id, and
      the session's permission mode, name, model, settings, plugin
      directories and environment equal its launch record.
- [ ] Fake: the same session killed while its job record reads working is
      brought back the same way. With a process still running in its
      instance on the pass that sees it, it is `cant-tell` `cause-unknown`.
      One that appears after the decision and before the act takes the lock
      gives the same words from the read under the lock, and one that
      appears after that read ends the act `cant-tell` with retask's `busy`
      word. In all three, and with either read failing, nothing is stopped
      or woken. A hand-run `niwa retask` on such a session is refused as
      `busy`, as today.
- [ ] Fake: the same session with its job entry removed and its instance
      still there gets no decision line, whether the observer classes it
      as gone or as can't tell, and the fake logs no wake and no resume. The
      same holds with its instance removed as well.
- [ ] Fake: the wake message the fake receives is the fixed message from
      R15 with the cause word filled in, the check-before-repeating text
      included; when the session was cut off with a call running, retask's
      notice naming that call is in the same turn.
- [ ] Fake: the same kill on a host where acting is off leaves the session
      stopped, logs no wake or resume, and records `would-act`
      `process-died`.
- [ ] Fake: on a host armed for dialogs only, by a marker with no list and
      by one that lists dialogs, the same kill records `would-act`
      `process-died` and logs no wake, while a session on a permission
      prompt on the same host is still acted on by the dialog work. The
      result is the same after the observer is replaced by a newer build
      with the bring-back path, and after it is replaced by one with the
      holder read: the marker is byte-for-byte unchanged and nothing is
      brought back. Once the marker lists bring-backs, the next kill is
      acted on.
- [ ] With no holder read in the build, arming writes a marker that lists
      dialogs only and prints that bring-backs aren't covered and why. With
      the stand-in present, it writes one that lists both.
- [ ] Fake: an observer with no bring-back path wired in, on an armed
      host, records `would-act` `process-died` for a killed session on its
      second pass, and logs no stop or wake for any cause.
- [ ] Replay: a usage-limit stop whose reset time is 05:00 gives `leave`
      `before-reset` at 04:50, 05:01 and 05:01:59, and `act`
      `usage-limit` at 05:02; the line carries the reset time.
- [ ] Replay: a usage-limit stop with no reset field, one whose reset
      time is at or before the error line's timestamp, one more than 8
      days after it, and one that isn't a whole number each give
      `cant-tell` `reset-unknown`; one exactly 8 days after it gives
      `leave` `before-reset`. A stop first seen 10 minutes after its
      reset time gives `act` `usage-limit` once the rest of the table
      allows.
- [ ] Replay: a usage-limit line with the reset time only under the
      quota limits, one with it only under the error's parameters, and
      one with both equal each give the same decision at the same times;
      one with the two differing waits for the later.
- [ ] Replay: the decision line for a usage-limit stop carries limit type
      `five_hour` or `seven_day` as the line named it, and `other` for a
      value the observer doesn't know or a missing one; the decision and
      its times are the same for all three.
- [ ] Replay: a server error stop gives `leave`
      `backing-off` at 4 minutes after first seen and `act`
      `request-failed` at 5; after one delivered attempt and a new stop
      with no turn ended, `backing-off` at 14 minutes and `act` at 15;
      after two, `backing-off` at 44 and `act` at 45.
- [ ] Replay: an authentication failure stop and a refused-request stop
      each give `leave` `needs-person` on every pass; a failed-request stop
      whose error kind can't be read, and a stop on an error kind niwa
      doesn't know, a dropped connection among them, give `cant-tell`
      `cause-unknown`. A session alive and idle on an unknown error kind
      gets no decision line.
- [ ] Fake: an idle-retired session whose job record shows a queued count
      of 0 gives `leave` `no-work`; when the fake sets the count to 1, the
      next pass gives `act` `idle-retired` and the fake logs one wake for
      the same session id. With the count field removed, the decision is
      `cant-tell` `queue-unreadable`.
- [ ] Fake: a session retired while standing on a permission prompt is
      recorded with cause `waiting-on-person` on every pass after the
      retirement and no wake or resume is logged. The same holds for one
      retired after a turn that ended with somebody asked, for one that
      crashed after either, and for one that crashed with an open question or
      a block record and no last live class in the store. One whose open
      question or block record can't be read is `cant-tell` `cause-unknown`.

Stalled sessions:

- [ ] Fake: a dispatched auto session whose process stays alive and idle
      after its last turn ended on a usage-limit error line with reset time
      05:00 has a session line classed stopped by a usage limit with the
      stalled reason, not a turn-ended class, and gives `leave`
      `before-reset` until 05:02. On an armed host the pass at 05:02 gives
      `act` `usage-limit` with outcome `delivered`, and the fake logs one
      stop and one wake for the same session id and no other session.
- [ ] Fake: the same session on a host where acting is off is recorded
      `would-act` `usage-limit` at 05:02, and the fake logs no stop and
      no wake.
- [ ] Fake: a stalled session that writes a second usage-limit error line
      with reset time 10:00 before the first reset is recorded `leave`
      `before-reset` with reset time 10:00 from the next pass on.
- [ ] Fake: a stalled session that takes a turn of its own which ends
      normally, before the observer acts, has a turn-ended session line on
      the next pass, gets no further decision line, and the fake logs no
      stop and no wake for it.
- [ ] Fake: a session alive and idle after a server-error line gives `leave`
      `backing-off` then `act` `request-failed` at the R6 times, classed
      stopped by a failed request with the stalled reason; one alive and
      idle after an authentication-failure line gives `leave` `needs-person`
      on every pass and is never stopped.
- [ ] Fake: a stalled session whose job record counts a background shell is
      not stopped at its reset time plus 2 minutes, and the line is `leave`
      `work-in-flight`; with a task of any other kind it is the same; with
      the job record unreadable, or with a count missing from it, it is
      `cant-tell` `in-flight-unreadable`.
- [ ] Fake: a session stalled on a usage limit with an open question, one
      with a block record, and one whose last pass before the stall was on a
      question dialog are each `leave` `stalled-on-person` past the reset
      time, and the fake logs no stop and no wake. One whose job record
      states a need, with no question and no block record, and whose last
      pass before the stall was working, is brought back; the same one with
      no last live class in the store is `cant-tell` `cause-unknown`, and so
      is one whose open question or block record can't be read. One whose turn
      before the stall ended with somebody asked is `stalled-on-person`, and
      stays so after its process crashes or the runner retires it.
- [ ] Fake: a session stalled on a usage limit that the fake then stops the
      way the runner's own stop command does (settled `killed`, listed
      `stopped`) is `cant-tell` with cause `cause-unknown` and reason
      `stop-not-ruled-out` on every pass, past the reset time included, and
      no wake is logged. The same holds for one stalled on a server error,
      for one settled `killed` and listed `done`, for one settled `done`,
      and for one the daemon log has no line for. This is what a handover
      made with the runner's own stop looks like, and the line says why the
      session was left. It holds as well when the log's last word is crashed,
      retired or started, each with the listing showing `stopped`; when the
      log shows a crash, a new start and then a kill; when the part of the
      log the observer reads holds a crash or a retirement but no start of the
      job; and when the log can't be read. A job settled `killed`, settled
      with a word niwa doesn't know, or settled `done` with no retirement
      before it, and then retired or crashed, reads the same in every one of
      those orders, and the line's settle word names the earlier end. A new
      start after such an end clears it, and a `retire: settled` line after a
      crash leaves the crash ruling out a stop.
- [ ] Fake: a session stalled on a usage limit whose process then crashes,
      and one the runner then retires, each keep cause `usage-limit` and are
      not woken before 2 minutes past the reset time.
- [ ] Fake: a usage-limit line whose own timestamp is 30 days ahead of
      the pass's clock, with a reset time a day after that, gives
      `cant-tell` `reset-unknown`.
- [ ] Fake: a session alive and idle whose last turn ended normally, and
      a session that is working while its transcript holds an older error
      line, each get no decision line.
- [ ] Fake: when the fake stops a stalled session and then refuses the
      wake, the session is left stopped with retask's stop note, no
      attempt is counted and the line is `cant-tell` with retask's reason
      word. The next passes record `leave` `retry-wait`, and the first
      pass 30 minutes after the refusal gives `act` `usage-limit` with the
      fake logging a wake and no stop. With the observer's store entry for
      the session removed, the same session is `leave` `retask-stopped`.
- [ ] Fake: an observer killed after it stopped a stalled session and before
      it stored retask's confirmation records `outcome-lost` at its next
      start and then `cant-tell` `stop-not-ruled-out`; the dialog work's
      finishing wake is never sent for it. With the confirmation stored, the
      session is decided by its stall's cause after the 30-minute wait.
- [ ] Fake: a stalled session that ends a turn normally between the
      observer's decision and its stop is not stopped. For each of the table's
      facts, changed by the test after the act takes the instance lock and
      before its stop, the session isn't stopped; changed between the stop and
      the wake, the session is left stopped and not woken, and the line has
      the word the table gives for that fact.
- [ ] Fake: a session whose transcript the observer read in an earlier pass
      and kept the result of, and whose transcript gains a person's turn
      after the decision to act, is decided from the new turn at both points,
      and nothing is woken. The test fails when the act uses the kept result.
- [ ] Fake: a session with 5 wakes in the last 24 hours, and one on a host
      with 11 acts in the last hour, are each brought back when due, stalled
      and stopped alike.
- [ ] Fake: an act called off because work was in flight counts no attempt
      and is followed by `retry-wait` for 30 minutes; after three of them in
      a row the session is not `gave-up`, and it is brought back once the
      work has ended.
- [ ] Fake: an act retask refuses with `open-elsewhere` is recorded as `leave`
      `held-elsewhere`, counts no attempt, counts in the host's 12 acts an
      hour, and is followed by `retry-wait` for 30 minutes. After three of
      them in a row the session is not `gave-up`, and it is brought back once
      no other program has it open, for one refused before its stop and one
      refused after it. One that comes between two undelivered tries leaves
      the count of tries in a row where it was. A dialog act refused this way
      has the same decision and reason. When a person used the session in the
      other program before closing it, it is decided from what it looks like
      then: a turn they typed counts as their activity, and a turn that ended
      normally there ends the stall.
- [ ] Fake: three acts in a row that retask refuses with `state-unknown` end
      in `gave-up`.
- [ ] `niwa observe summary` counts each stall once as a stop under its
      class.

Host restart and start at login:

- [ ] Fake, with the host's boot time set by the test: sessions last seen
      working before a boot time change stay stopped while no niwa command
      runs; the first niwa command starts the observer, and its first pass
      records `host-restarted` for each and, on an armed host, logs a wake
      for each. A session last seen with its turn ended is recorded
      `idle-retired`, one last seen on a dialog `waiting-on-person`, and one
      last seen stalled on a usage limit `usage-limit`, which isn't woken
      before 2 minutes past its reset time. One last seen stalled on a
      server error is `request-failed` with that cause's wait. One with no
      last live class in the store, or a can't-tell one, and no error line
      is `cant-tell` `cause-unknown` and isn't woken; one with a usage-limit
      line, no stated need and no last live class is `usage-limit`. One
      whose transcript can't be read is `cant-tell` `cause-unknown` and
      isn't woken, and so is a crashed one. One settled as crashed before
      the boot is still `process-died`.
- [ ] The same boot time change with the observer's store kept across an
      observer restart gives the same decisions. With the boot time made
      unreadable the session is `cant-tell` `cause-unknown` and isn't woken.
      One the runner started after the boot time, whose process then goes
      without a settle, is `process-died`.
- [ ] Turning start-at-login on installs one login item for the observer
      through the scheduler's driver for the host (the systemd user unit,
      the launch agent or the crontab entry) and `niwa watch schedule
      status` still lists only watch schedules; turning it off removes the
      item; a host that never turned it on has none. A test that installs
      a watch schedule and the login item on one host shows each removed
      without touching the other.
- [ ] `niwa observe at-login on`, run from inside a dispatched session,
      is refused and installs nothing.
- [ ] Fake: with start-at-login off and a watch schedule installed, a
      scheduled `niwa watch` pass after a boot time change starts the
      observer.
- [ ] On a host with start-at-login on, a real restart starts the observer
      with no niwa command run, and its first pass records
      `host-restarted` for a session the restart stopped mid-work (a
      manual check, run once on Linux with a user systemd, in a disposable
      virtual machine with no host armed, and recorded in the pull request).

Leaving alone:

- [ ] Fake: a session stopped with `niwa stop` is recorded `leave`
      `stopped-on-purpose` on every pass, including when a boot time
      change follows the stop and when the row afterwards reads as a dead
      process.
- [ ] Fake: a session a bring-back woke, then stopped with one `niwa stop`
      while it runs, stays down with no wake logged through 10 later passes,
      an observer restart, a boot time change and a changed session id. So
      does one that had already gone down again when `niwa stop` was run.
- [ ] Fake: a session the dialog work stopped and still owes a wake, on which
      `niwa stop` is then run, gets no wake at any later pass, an observer
      restart between the two included, and the owed wake is dropped. The
      note names `niwa stop`.
- [ ] Fake: a turn written after `niwa stop` begins and before the process is
      gone, a person's queued prompt among them, doesn't release the session.
      When the second write of the note fails, `niwa stop` fails and says to
      run it again.
- [ ] Fake: after a `niwa stop`, a later turn labelled as a task
      notification, a scheduled self-wake, another session's message or the
      harness's own leaves the session `stopped-on-purpose`, and so does one
      niwa's record gives to the observer. A later turn with no label, one
      after a resume made outside niwa, and a transcript or turn record that
      can't be read give `cant-tell` `release-unknown`. A later turn a person
      typed, a `niwa retask`, and a `niwa resume` with or without
      a prompt, each release it. `niwa authority change` doesn't wake it. In every
      case the wake pass gives the same answer on the same session.
- [ ] Fake: a `niwa stop` recorded after a pass begins and before the wake is
      sent stops the wake on each path: a bring-back, the dialog work's owed
      wake, the wake pass, and a review `niwa watch` continues. The fake logs
      no wake.
- [ ] Fake: a `niwa stop` run while one of those acts holds the instance lock
      exits non-zero and says the session isn't stopped and to run it again.
      Run again after the act, it succeeds, and the session stays down at
      every later pass.
- [ ] Fake: a session a usage limit stopped, whose process has crashed and
      which is waiting for its reset time, is `leave` `stopped-on-purpose`
      from the pass after `niwa stop` is run on it, past the reset time
      included, and the fake logs no wake. When the note can't be written,
      `niwa stop` fails and says so. A session with a `niwa stop` note and a
      transcript that can't be read has cause `stopped-on-purpose` too.
- [ ] Fake: a stalled session the observer stopped and couldn't wake, on
      which a person then runs `niwa stop`, is `leave` `stopped-on-purpose`
      from the next pass on, and no wake is logged. A later `observe` note
      that isn't the one an earlier bring-back's confirmed stop was recorded
      with doesn't count as confirmed.
- [ ] Fake: a session whose stop note names a retask caller, with no turn
      since, written by a retask the observer didn't make, is recorded
      `leave` `retask-stopped`, and so is one whose note is from the dialog
      work's own stop. A session with a `niwa stop` note older than
      a turn a person typed, and one whose note has no `by`, each take the cause the rest of
      R6 gives: crashed afterwards, each is `process-died`; stopped
      afterwards with the runner's own stop, each is `cause-unknown`. A
      session whose stop note is there and fails its read is `cant-tell`
      with cause `cause-unknown` and reason `stop-note-unreadable`.
- [ ] Fake: a session stopped with the runner's own stop command, with no
      stop note, is `cant-tell` with cause `cause-unknown` and reason
      `stop-not-ruled-out`, and its line names the settle word.
- [ ] Fake: a stopped session the observer classes as can't tell is
      recorded `cant-tell` `cause-unknown`.
- [ ] Fake: a session whose unit is marked over with `niwa retire`'s mark
      and ledger entry, then whose process is killed, is recorded `leave`
      `over`. With a mark file the ledger doesn't vouch for, the session
      is decided as not over. With a mark file that can't be parsed, it
      is `cant-tell` `over-unreadable`, and the same with a ledger that can't
      be read beside a mark. With a valid mark and ledger
      entry for a different instance copied in, it is decided as not
      over. Across all these cases the mark file and the ledger are
      byte-for-byte unchanged and the test's over command logs no run.
- [ ] Fake: a session the holder stand-in reports as held by another
      program, otherwise due, is recorded `leave` `held-elsewhere` and
      the fake logs no stop or wake, for a stopped session and
      for a stalled one; with the stand-in removed,
      as in a build without the holder read, the same session is
      `cant-tell` `holder-unreadable`, and a session still waiting for
      its reset time is recorded `leave` `before-reset` as before.
- [ ] Fake: a stalled session, otherwise due, whose holder stand-in answers
      not held, with a terminal attached to it when the pass reads it, is
      recorded `leave` `held-elsewhere`; where the check can't tell, it is
      `cant-tell` `holder-unreadable`. The fake logs no stop and no wake in
      either case.
- [ ] Fake: the same two answers, given only once the act holds the instance
      lock and before its stop, end the act with the same two decisions, with
      no stop and no wake in the fake's log. A stopped session isn't asked,
      and the wake pass's own holds for an attached terminal are the same as
      before.
- [ ] Fake: a killed session for which the wake pass's record holds a
      claimed wake, one held for the quiet time, or one held because the
      process was still running or a terminal was attached, is recorded
      `leave` `wake-owned`; once the record shows the wake settled, or after
      60 minutes of the same record, the next pass decides the session by
      its cause. One held at the wake pass's limit, or because its switch is
      off, is decided by its cause at once. With the record unparseable, or
      with a reason word the observer doesn't know, it is `leave`
      `wake-owned`.
- [ ] Fake: a session that got 10 wakes from the wake pass since a person
      last typed in it, and none from the observer, is not at `daily-limit`;
      after a bring-back, the wake pass's count for the session is unchanged
      and `niwa sessions` reports the same last person activity as before.
- [ ] Fake: a stopped session the observer can't tell about, in a build
      with no full-context detector, gives `cant-tell` `cause-unknown`.
- [ ] Fake: a killed session in interactive mode, one holding a wait
      record, and one with person activity 10 minutes ago are recorded
      `leave` `interactive`, `held` and `person-active`. The last gives
      `act` once its activity is 31 minutes old. One whose last activity,
      10 minutes ago, is a turn the ledger attributes to nobody is
      `leave` `unattributed-active`.
- [ ] Fake: with a workspace mode command that answers `interactive`, a
      killed session is `leave` `workspace-held`, or `leave` `interactive`
      when the command has `final_say`; with one that exits non-zero it is
      `cant-tell` `answer-failed`. Nothing is woken in any of the three.
- [ ] Fake, for the table's order: a killed session whose unit is marked
      over and whose mode is interactive is `over`; one stopped with `niwa
      stop` that holds a wait record is `stopped-on-purpose`; one holding a
      wait record with an unsettled wake in the wake pass's record is
      `held`; one stopped with `niwa stop` after a usage limit stalled it is
      `stopped-on-purpose`; one at 3 attempts and at the daily limit is
      `attempts-used`; one before its reset time that another program holds
      is `before-reset`.
- [ ] Fake: with each of mode, wait record, attempt store and person
      activity made unreadable in turn, a killed session is recorded
      `cant-tell` with `mode-unreadable`, `hold-unreadable`,
      `attempts-unreadable` and `activity-unreadable`; with mode and wait
      record both unreadable the reason is `mode-unreadable`.
- [ ] Fake: none of these gets a decision line: a session standing on a
      dialog, a finished session, a gone session, a session the runner
      relaunched by itself, and a review session `niwa watch` started.

Limits and failures:

- [ ] Fake: a session killed again after each of three delivered attempts,
      with no turn ended in between, is recorded `leave` `attempts-used`
      at the fourth stop; the same session whose turn ends after the third
      attempt is brought back at its next kill. A session with 3
      delivered `process-died` attempts that then stops on a server error,
      with no turn ended, is brought back for `request-failed` and still
      reads `attempts-used` at its next kill.
- [ ] Fake: a session that becomes `attempts-used` gets exactly one alert,
      which gives the stop's cause. Ten more passes, a restart and a changed
      session id add none, and neither does a change to `gave-up` or back
      with no work in between. A session that works again and then stops for
      good gets one more. One at `daily-limit` gets none.
- [ ] Fake: a session sent 6 wakes in the last 24 hours, made of
      this feature's and the dialog work's, is recorded `leave`
      `daily-limit`; with 12 acts begun on the host in the last hour, a
      different session is recorded `leave` `host-limit`. Each is acted on
      at the first pass after the oldest counted wake is 24 hours old, or
      the oldest counted act an hour old. A session sent 5 wakes
      and an act in flight is at `daily-limit`. A session the dialog work
      has an act in flight for gets no second act begun.
- [ ] Fake: a session whose mode the test switches to interactive between
      the decision and the wake is not woken, and the line records `leave`
      `interactive`. A host disarmed between the decision and the wake
      wakes nothing and the line records `leave` `disarmed`. With the dialog
      work's authority check failing, or its input unreadable, at that point,
      the line records `cant-tell` `no-authority` or `authority-unreadable`
      and nothing is woken.
- [ ] Fake: when the fake starts a copy on wake, the copy is removed by
      retask, one attempt is counted, and the line is `cant-tell`
      `copy-started`; when the copy can't be removed it is `copy-left` and
      when the session wakes with other options it is `woke-with-drift`, one
      attempt each; when the fake accepts the wake and never shows the
      session running, one attempt is counted and the line is `cant-tell`
      `wake-unconfirmed`; when the fake refuses the wake, none is counted,
      the line is `cant-tell` with retask's reason word and the session is
      still stopped. After three wakes that were sent and not confirmed the
      session is `attempts-used`.
- [ ] Fake: a wake in place for a session whose settings differ from its
      launch record is not delivered, the line is `cant-tell`
      `options-drift`, and no copy is left running.
- [ ] Fake: a session whose transcript's directory was removed is not
      brought back, and the line is `cant-tell` `transcript-dir-gone`; the
      next passes record `leave` `retry-wait` and the fake logs no second
      try until 30 minutes have passed. After three tries with no delivery
      the line is `leave` `gave-up`, and no further try is logged until the
      session is seen working, which clears it; a session at `gave-up` that
      takes a turn which ends normally, then is killed, is brought back. A
      try that ends `concurrency` between two undelivered tries leaves the
      count of tries in a row where it was.
- [ ] Fake: when a policy would apply a stricter permission mode than the
      launch record holds, no wake is logged and the line is `cant-tell`
      `policy-tightened`.
- [ ] Fake: a stalled session that is still running, under a policy stricter
      than its launch record, is refused three times 30 minutes apart, and
      the fake logs no stop and no wake. Then one `gave-up` line names
      `policy-tightened` and exactly one alert is sent. Ten more passes, a
      restart and a changed session id add neither. With no route set the
      line is the same and nothing is sent. Once the session works again,
      a later row of three gives one more line and one more alert.
- [ ] Fake: with free disk under the launch floor, a killed session on an
      armed host is brought back as with free disk above it.
- [ ] Fake: an observer killed while bringing back a session that was
      already stopped, then restarted, records `cant-tell` `outcome-lost`
      once and counts one attempt. If the session is running it gets nothing
      more; if it is still stopped it is `retry-wait`, then decided by its
      cause.
- [ ] Fake: with a second process holding a session's instance lock, the
      observer's act on that session ends `cant-tell` `concurrency`, the
      fake logs no stop or wake, the pass finishes on schedule with every
      other session decided, and the session is `leave` `retry-wait` until
      it is tried again, no sooner than 10 minutes and before 30 minutes
      after the refusal. A lock held for an hour doesn't use up the host's
      12 acts: another due session is still brought back. A hand-run `niwa
      resume` started while the observer's act holds the lock is refused and
      starts nothing. A `niwa stop` run then is refused and says nothing was
      stopped; run again after the act it stops the session, which is
      `stopped-on-purpose` from the next pass on.
- [ ] Fake: after an observer restart, a request-failed session's
      backoff, its attempt count and the host's act counts read the same
      as before the restart.
- [ ] Fake: a session a person resumed by hand with `niwa resume` under a
      new id, and one the fake continues under a new id on a wake in
      place, are each still watched on the next pass, with the attempt
      count carried, no `gone` line written for the old id, and the first
      line under the new id naming the old one.
- [ ] Fake: a session the runner continued under a new id, then stopped on a
      usage limit with nothing asked, is `usage-limit`; with an open question
      it's `stalled-on-person` or `waiting-on-person` by the same rules as any
      other; with two records naming the running id it's `cant-tell`
      `cause-unknown`.
- [ ] Fake: with the fake holding a wake for 5 minutes, passes still start
      every 120 seconds and write their lines.
- [ ] Fake: during every bring-back above, the fake logs no message sent
      to any other session.
- [ ] `niwa reap` removes the same instances on a host where acting is on
      as where it is off, for the same sessions.
- [ ] The daily re-check on a host whose record no longer passes the
      accuracy check turns acting off for dialogs and bring-backs alike
      and writes one `disarmed` line; the next kill is recorded
      `would-act`.
- [ ] An arming that covers bring-backs prints, before it asks for the code,
      that it arms dialogs and bring-backs, and that a session cut off
      mid-step may push, release, comment or call a service twice and niwa
      can ask it to check but can't make it. Before the code it also prints
      that a session already down and then stopped from Claude's own controls
      may come back, that one whose process was killed may too, that one
      stopped from Claude's own controls at the moment niwa is acting on it
      may be woken again, that `niwa stop` is the way to keep a
      session down, and that Claude or a person can still start it. An arming
      that covers dialogs only prints none of these. Refusing at that
      point writes no marker. Run from inside a dispatched session, `niwa observe arm` is
      refused and writes none, as today.
- [ ] The session watcher guide names the same three stops that may not hold,
      and says `niwa stop` is the way to keep a session down and that Claude
      or a person can still start it.

Record:

- [ ] Fake: a session left stopped for 10 passes with an unchanged
      decision has one decision line; a change of reason adds one more,
      and every act outcome adds one. Each line has the session, class,
      cause, decision, reason and attempt count, and a usage-limit line
      has the reset time and the limit type.
- [ ] `niwa observe summary` reports the same stop, can't-tell and
      correction counts before and after decision lines and replayed
      stops are added to a host's record.
- [ ] The guide lists every class, cause, decision and reason word this
      feature adds, and the test holding guide and code together passes.
- [ ] Fake: for a session whose transcript messages, error text and job
      detail each carry a marker string, no line the observer writes
      contains that string, and a recorded stop captured from it contains
      neither the string nor the session's or the job's original id.
- [ ] The Go benchmark for deciding over 50 watched sessions with nothing
      to act on reports a mean of 50 milliseconds or less per pass.

Deferred, each checked by the work that supplies what it needs and not
part of this feature being done:

- [ ] With a handoff record naming a session stopped by the runner's own
      stop command, the session is `leave` `handover` (needs the handoff
      record's form, R22).
- [ ] With the full-context detector present, a full-context stop is
      `leave` `context-full` (needs a captured sample, R13).

## Out of Scope

- Sessions standing on a permission prompt or a question dialog. The
  dialog work owns them; this feature shares its switch, decision line and
  act limits instead of adding its own.
- Review sessions `niwa watch` starts.
- A session that ended its turn normally with open work and nothing set
  to wake it. It hasn't stopped or stalled, so it gets no decision here;
  waking it is other work.
- A session left idle after `niwa dispatch` refused it a worker because
  free disk was under the launch floor (niwa#963). The refused dispatch
  created nothing, so there is no stopped session to bring back, and the
  session that sits idle is the caller, which ended its turn normally.
  That is the case in the item above.
- A session the runner no longer lists. The observer never classes one as
  stopped, so it has no cause to act on (R4). A person can use `niwa
  resume`.
- Teaching the observer's reader the error kind of a dropped connection
  (R6), and telling the daemon's own kill from somebody's stop (R8). Each
  needs a record niwa doesn't have today.
- Changing what the dialog work, the alerts and the idle workers' path do
  with a stalled session or one a restart stopped. They keep the class they
  use today.
- Building the read of whether another program holds a session. This feature
  states the rule and reads the answer (R23);
  `docs/designs/DESIGN-niwa-held-sessions.md` designs the read.
- Alerting a person that a session is waiting on them, and a worker whose
  coordinator session is gone. Both are separate work. The one alert this
  feature sends says niwa stopped trying to bring a session back (R20).
- Writing the over mark, running the over command, or writing the handoff
  record. Removal and `niwa retire` write the mark; the handoff record is
  other work's (R22).
- Restoring an instance that was removed in order to bring its session
  back.
- Re-presenting a dialog that stood when the runner retired a session. The
  runner decides what a session shows when it is next opened.
- Retrying a stop a resume can't help, such as a login that expired.
- Changing the wake pass: its switch, its limits and its record stay as
  they are.
- Any cross-host view of decisions.

## Decisions and Trade-offs

**One switch for dialogs and stops, armed knowingly.** Acting is turned on
per host with the dialog work's switch, not one per feature or per cause. A
second switch would gate the same risk (niwa putting a turn into a session
nobody is watching) behind the same accuracy record, and would let a host
end up acting on one half and not the other with no record of why. But a
host that was armed when the observer could only clear dialogs was armed for
that, so the marker lists what the person agreed to and only a person arming
again adds to it. An upgrade doesn't, and neither does the holder read
landing later. Alternative: one switch per cause, so a host could act on
process deaths before usage limits. Rejected: the accuracy record counts all
classes together, so a per-cause switch would claim a precision the record
can't back. Alternative: let an existing marker cover bring-backs. Rejected:
the person who armed it agreed to something narrower.

**A stall is brought back like a stop.** A session alive and idle after a
limit or a failed request is in the same position as one the limit
stopped: its work is cut off and nothing will restart it except work it
scheduled itself. The rule treats both alike and tells them apart only in
how the wake is delivered. Alternative: leave stalled sessions to the work
that wakes idle sessions. Rejected: that work is about turns that ended
normally, and a limit has a reset time that only this rule reads.

**A stop niwa can't rule out as somebody's is never undone.** This beats every
other cause. R8 names the three stops that leave nothing to read. The runner's record can't tell a coordinator's stop of a stalled
session from the runner's own kill of one, so the rule asks what the record
rules out instead of what it suggests: only a crash, a retirement or a
death the runner never settled is safe to undo. The cost is real. A
session a usage limit stalled and the runner then killed on its own stays
down until a person brings it back. Alternative: treat the error line at the
end of the transcript as the cause, as the observer's class does. Rejected:
that line says why the session stalled and not who stopped it, and a
handover or a person's stop would be undone on the strength of it. The rule
could loosen only if something recorded who asked for a kill.

**An unlisted session is left to a person.** An earlier draft brought back a
session whose job entry was gone through `niwa resume`'s path. The observer
never classes such a session as stopped, only as gone or can't tell, so no
cause could ever reach that path. Building it would have meant acting on
"can't tell". `niwa resume` stays the way back, run by a person.

**A session is told to check before it repeats anything.** A session cut off
mid-step doesn't know whether its last call went through. niwa can't know
either, so the wake says so and asks it to check, and to stop when it can't
tell. That's a request to a model, not a guarantee, which is why the person
who arms the host is told about the risk first. Alternative: bring back only
sessions with no call open. Rejected: a call that finished without its
result being recorded leaves nothing open, so the check would promise
something it can't deliver.

**An interrupted bring-back starts over.** The dialog work finishes a wake it
stopped a session for. That rule is right for a dialog the observer just
cleared and wrong here: hours can pass, and the facts that allowed the
bring-back may no longer hold. So a bring-back never leaves a wake to finish
and is decided again from the top.

**A stated need isn't a question.** The runner writes a stated need into the
job record of every session a usage limit stalls. Reading it as a person
being asked would leave every one of them down. The rule goes by an open
question, a block record and what the session was doing before it stalled.

**A session that recovers is left alone.** A stalled session can take a
turn of its own once the limit lifts, if it had scheduled work. Each pass
reads the last turn as it stands, so a session that got going again
simply stops being stalled, and the read just before the act catches one
that recovers at the last moment.

**Queued work is the runner's signal, not niwa's.** niwa keeps no queue,
and work handed through `niwa retask` already wakes a retired session.
What's left is work the runner itself holds for the session, which its own
job record counts. Alternative: treat a cross-session message to the
session as work. Rejected for now: niwa can't see such a message without
reading message content. This leaves R9 resting on a runner field no
recorded host has yet shown above 0; see Known Limitations.

**A usage limit is waited out, not told from a spend limit.** The runner
writes one error kind for every limit it stops a session on, and the
credit signals it writes sit beside a reset time that is still present.
The rule therefore keys on the reset time: a readable one within 8 days of
the error is waited for, anything else is `reset-unknown` and left. The
limit type is recorded and decides nothing. If the limit doesn't lift, the
session stops again and the three-attempt limit ends it.

**The reset time is judged against the error line, not against first
seen.** An observer that wasn't running when the limit hit first sees the
session after the reset has passed. Judged against first seen, that reset
time would be unreadable and the session would never come back. Judged
against the error line's own timestamp, it is a past reset, and the
session is due.

**Failed requests are split by what a retry can fix.** The observer's
existing class puts server errors, authentication failures and rejected
requests together. Only the first is helped by a retry; bringing back the
others would loop until the attempt limit. The split is made on the
runner's structured error kind.

**A wake that was sent counts, confirmed or not.** A session that took the
turn may have repeated a step, whether or not niwa saw it running. Counting
only confirmed wakes would let one that never confirms be woken without end.

**Attempts count until the work moves.** A bring-back that ends its stop
doesn't reset the count; only a turn that ends normally does, because
that is the first sign the session got past whatever stopped it. Counting
per stop instead would let a session that dies a minute after every wake
be brought back forever.

**A try that fails waits before the next.** Most refusals from retask
(a removed worktree, a directory the runner won't start in,
drifted options) need a person and don't change between passes. Trying
every pass would spend the host's 12 acts an hour on one session. So a
try that ends without delivery waits 30 minutes, and three in a row end
it. A session another program has open is the exception: it waits the 30
minutes and never counts toward the three, because closing that program is
all it takes. A person is told once when three in a row end it, because most
of these refusals need one and nothing else would say so.

**A deliberate stop needs a record to be called deliberate.** The runner
writes the same settle event when it kills a finished job, a job a usage
limit stopped, and a job someone stopped. Only a stop `niwa stop` recorded,
or one a handoff record names, is called deliberate. Anything else that
looks deliberate is `cause-unknown`, which is also left alone: the
difference is only in what the record tells a person.

**One `niwa stop` holds until somebody wakes the session.** The wake pass
counts a note as a person's stop only when `niwa stop` wrote it, and lets any
later turn end it. A turn nobody asked for, such as a task notification or a
message from another session, would then undo a person's stop. So a stop ends
only on a deliberate wake, and the wake pass takes the same rule, so no two
programs disagree about one session. The cost is that a session a coordinator
starts again with a message, and not through niwa, stays held. Alternative: read
a note with no `by` as a person's stop, to be safe. Rejected: `niwa stop`
goes through the runner's own stop, which is `cause-unknown` and left alone
without the note, so the stricter reading protects nothing and would keep a
session stopped on the strength of a note about some earlier stop.

**The wake pass's wakes aren't counted here.** The two programs wake for
different reasons: the wake pass because something the session itself
waited for arrived, the observer because the environment cut the session
off. Each bounds its own loop. Counting the wake pass's wakes in the
observer's daily limit would let a session that waits often use up the
budget meant for crashes. The cost is that one session can get both
programs' wakes in a day; see Known Limitations. A session both could
wake goes to the wake pass, because its wake carries the reason the
session is waiting for and the observer's doesn't. That holds only while
the wake pass is going to wake it: a wake held at its limit or behind its
switch would otherwise keep a stopped session down with neither program
acting.

**No new lock.** niwa already runs resume, retask, stop and the wake pass
one at a time per instance, each with a single try at the instance lock.
The observer's acts go through the same cores, so they are serialized
with those commands already, and the pass stays the only writer of the
observer's store. An earlier draft added a lock per session and one for
the host file to make room for a second writer; nothing on niwa's main
branch is that second writer. If one is added later, that work brings the
lock it needs.

**The holder read blocks acting until it exists.** The rule about
sessions another program holds can't be kept by guessing. Until the read
exists the observer records decisions and acts on none that reach it.
Alternative: act in the meantime using the wake pass's attached-terminal
check alone. Rejected: it answers for a terminal attached to a running
background session and for nothing else, so an app or a plain terminal with
the conversation open would be missed. It is needed beside the holder read,
not in place of it.

**Lines on change, not every pass.** A stopped session can stay stopped
for days, and a line every 120 seconds would fill the record with
repeats. Lines are written when the decision, the reason or the reset time
changes and for every act outcome.

## Known Limitations

- A session the runner killed on its own after a usage limit or a failed
  request is left down, because nothing records that nobody asked for it
  (R8).
- A person who kills a session's process with a signal, rather than stopping
  it with `niwa stop` or the runner's own stop, leaves what looks like a
  crash, and the session is brought back. The runner's own stop, given to a
  session that is already down (crashed, retired, or stopped by a bring-back
  whose wake didn't go through), may record nothing either, since there is
  no process to stop; what the runner's listing shows afterwards hasn't been
  captured. `niwa stop` is recorded in both cases (R8).
- `niwa stop` holds niwa and nothing else. The runner and a person can each
  still start a session it stopped (R8).
- The runner's own stop, given while the observer's own stop of a stalled
  session is under way, can't be told from the observer's, and the session may
  be woken again. One that settled before the observer's stop began is told
  apart. `niwa stop` can't land there: it needs the instance lock the act
  holds, so it is refused, says the session isn't stopped, and holds when it
  is run again after the act (R8, R18).
- A session that finished its work, sat idle and then crashed is brought
  back as `process-died` and told to carry on, which costs a turn.
- A session cut off mid-step can repeat what it was doing. The wake asks it
  to check first and niwa can't make it (R15, R21).
- A bring-back interrupted between its stop and the record of that stop
  leaves the session down as `cause-unknown` (R31).
- A session stopped by a dropped connection isn't brought back (R6).
- Nothing is brought back on any host until the holder read (R23), which is
  designed and not yet built, exists. Everything before it, including every
  cause and wait in the record, works without it.
- Until a handoff record exists, a session a coordinator stopped at a
  handover with the runner's own stop command is recorded `cause-unknown`,
  not `handover`. It is left alone either way.
- A unit that is over but not yet marked can be brought back; removal
  marks it at its next pass, and the mark then holds it.
- The observer's limits and the wake pass's are separate, so one session
  can get up to the observer's 6 wakes in a day and the wake pass's own
  on top. The wake pass's limit of 10 isn't a daily one: it counts since a
  person last typed in the session.
- R9 depends on the runner's queued count, which no recorded host has yet
  shown above 0. If the design finds it can't be relied on, an
  idle-retired session stays stopped until a person or a coordinator hands
  it work with `niwa retask`, which already works.
- The full-context stop has no recorded sample yet. Until one is captured
  and the detector named (R13), a full-context stop is recorded as its
  class gives, which leaves it alone.
- The accuracy record a host passes counts all classes together, so a host
  can pass with few usage-limit or process-death stops in it.
- A usage limit is account-wide, so every stalled session on a host
  becomes due at the same reset time. The host's 12 acts an hour spread
  them; the rest are recorded `host-limit` and taken in later hours.
- A session left for good (unit over, handover, stopped on purpose,
  context full) keeps its observer marker, so the observer keeps running
  while such a session exists, as it does today.
- Starting the observer at login is checked on a real restart by hand, once
  on Linux, in a disposable virtual machine with no host armed; the automated
  tests simulate the restart by changing the boot time the observer reads.
- Start-at-login on macOS is covered by automated tests; a real macOS restart
  and login weren't checked.
