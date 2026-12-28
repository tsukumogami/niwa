---
schema: prd/v1
status: Done
problem: |
  A worker started with `niwa dispatch` in auto mode can stop on a permission
  prompt or a question dialog that nobody is there to see. It sits until a
  person attaches, often for hours. The observer already classes such a
  session as waiting on a person and records that acting work would get it
  unstuck, but it acts on nothing, and the only way out is a person running
  `niwa retask` by hand once they notice.
goals: |
  The observer gets a dispatched auto session standing on a dialog nobody
  answers moving again, through retask's existing stop, wake-in-place and
  decline path, without approving or answering anything for a person. It
  leaves the dialog standing whenever a person may be there or the session is
  waiting on purpose, records every decision and its reason, acts on a host
  only after that host's record has passed the accuracy check, and niwa's
  wake never counts as a turn a person typed.
absorbed:
  - docs/briefs/BRIEF-session-unstick-dialog.md
---

# PRD: session-unstick-dialog

## Status

Done

Absorbed [BRIEF-session-unstick-dialog](docs/briefs/BRIEF-session-unstick-dialog.md); carried in Absorbed Brief.

## Absorbed Brief

**Why this exists.** A worker started with `niwa dispatch` in auto mode can
stop on a permission prompt or a question nobody is there to see, and sit for
hours while the observer records it as waiting on a person and does nothing.
niwa already has the parts: `niwa retask` stops a session waiting on a person
and wakes it in place, declining the open call (#666, #642, #679), and the
observer tells a real prompt or question from a working session (#695).
Nothing decides, on its own, when to take that path, and the decision can't
be "dismiss every dialog": some dialogs are meant to stand, the observer's
classes aren't yet proved accurate on every host, and niwa's own wake must not
pass for a person arriving.

**The outcome a user should get.** A person who dispatches an auto worker and
leaves comes back to find it past the dialog and working, with nothing
approved or answered for them, as the same session with its dispatched
options, and the record saying what was done and why. A person talking to a
session, who typed in it recently, or whose session waits on purpose finds
the dialog where they left it, with the reason recorded. On a host whose
record hasn't passed the accuracy check, the observer only records.

**Who it serves.** The person who dispatched and left; a coordinator session
waiting on a worker; a person who is with a session or about to come back to
it; a worker that set a hold for a question it needs a person for; and a
person reading the record to see why a dialog was acted on or left.

**Where it ends.** In: the per-dialog rule, acting through retask's existing
path, how a wait record meets the rule, refusals from niwa's own checks
treated as can't tell, the per-host gate, and niwa's side of telling its wake
from a person's turn. Out: idle sessions with no dialog, stops not caused by a
dialog, workers whose coordinator is gone, the alert to a person, `niwa watch`
review sessions, recording mode, wait record and person activity, refusing a
prompt from a hook in the running turn, and any session copy or resume with
other options.

## Problem Statement

A person dispatches a worker in auto mode and walks away. Partway through its
task the worker runs a command the runner flags, or opens a question, and the
runner puts up a dialog. In a background session nobody sees it. The worker
can't continue until someone attaches and answers, and in an auto dispatch
nobody is expected to. Its task stays half done, its instance stays held, and
any coordinator waiting on it waits too.

The observer that `niwa dispatch` starts sees the stop. It classes the session
as waiting on a permission prompt or a question dialog, writes that acting
work would have tried to unstick it, and stops there
(`docs/guides/session-watcher.md`). The mechanism to move such a session
already exists: `niwa retask` stops a session waiting on a person, wakes it in
place as the same session with its saved options, and tells it which calls
were declined, never approving or answering any of them
(`docs/designs/current/DESIGN-retask-always-applies.md`). What's missing is
the decision to use it without a person asking.

That decision can't be "dismiss every dialog". An interactive session's
dialog is waiting for the person who will talk to it. A session someone typed
in a few minutes ago probably has them nearby. A session that set a hold with
`niwa wait set` is waiting on a person on purpose. A worker that lands on the
same prompt after every wake won't get past it by being woken again. The
observer's classes haven't yet been proved accurate on every host, and acting
on a wrong class stops a working session. And when niwa wakes a worker, the
runner records the wake exactly like a person's typed turn, so today shirabe's
question guard would let the woken worker ask its question again and would
treat the next 30 minutes as a person being present.

## Goals

- A person who dispatches an auto worker and leaves comes back to find it past
  the dialog and working, with nothing approved or answered for them and the
  record saying what the observer did and why.
- A session someone is with, or one waiting on purpose, keeps its dialog, and
  the record gives the reason.
- The observer never acts when it can't establish that nobody is there, and
  never acts on a host whose record hasn't passed the accuracy check.
- niwa's own wake can't be mistaken for a person arriving.

## User Stories

- As a person who dispatched an auto worker and left, I want a worker standing
  on a permission prompt to be woken past it once the prompt has stood 10
  minutes with nobody there, so that the task carries on without it and the
  flagged command is never run on my behalf.
- As the same person, I want a worker that asked a question nobody answered to
  continue without the question being answered for anyone.
- As a coordinator session that dispatched a worker and is waiting on its
  result, I want a worker stuck on a dialog to be moved by the observer, and my
  own `niwa retask` of that worker not to count as a person arriving, so that
  my wait ends without me watching for dialogs.
- As a person talking to an interactive session, or who typed in an auto
  session shortly before stepping away, I want the dialog left where it is, so
  that I can answer it when I'm back.
- As a worker that set a hold with `niwa wait set` because it needs a person
  for a question, I want my question dialog left standing while a permission
  prompt I hit is still dealt with, so that my hold doesn't strand me on
  something it was never about.
- As a person running workers on a host whose observer record hasn't passed
  the accuracy check, I want the observer to record what it would have done
  and touch nothing, so that a wrong class can't stop a working session.
- As a person reading the observer's record, I want every decision to carry
  its reason as a fixed word, so that I can tell why a dialog was acted on or
  left.

## Requirements

### Terms

- **Mode**: the dispatch mode a session carries, `interactive` or `auto`, as
  `docs/guides/dispatch-interactive-mode.md` describes it.
- **Dialog**: the runner's permission prompt or question dialog, as the
  observer classes it (class `permission prompt` or `question dialog` in
  `docs/guides/session-watcher.md`). A session stands on a dialog for as long
  as consecutive passes give it the same one of those two classes; any other
  class, or the other dialog class, ends that dialog.
- **Person activity**: a turn a person started in the session after its opening
  task, or a person's answer to a dialog in it. The opening task given at
  dispatch is not person activity, and neither is any turn niwa delivered
  (R22 to R24).
- **Attempt**: one act whose wake retask reports as delivered, meaning the
  session is running again under its own session id (retask's `delivered`
  outcome).
- **Pass**: one run of the observer, every 120 seconds.

### Facts the rule reads

- **R1.** The rule reads five facts per session: its mode, whether it holds a
  wait record (the hold `niwa wait set` writes), the time of its last person
  activity, how long its current dialog has stood, and its attempt count. Mode,
  wait record and last person activity are recorded by separate work; this
  feature reads them through a named interface and doesn't record them. Until
  that interface returns a fact, the fact counts as unreadable (R9).
- **R2.** A launch record that is readable and has no mode (a session
  dispatched before modes were recorded) gives mode `interactive`. A launch
  record that is missing, unreadable or malformed gives an unreadable mode.
- **R3.** The dialog's age is counted from the first pass that classed the
  session as standing on it. The observer keeps that time, the attempt count,
  the time of the latest attempt and any pending wake (R15) in a store that
  survives its own restarts. When the store has no time for a dialog, the age
  counts from the first pass that sees it, so a restart can lengthen the wait
  but never shorten it. The age is unknown (`age-unknown`) only when the store
  can't be read.

### Which sessions and dialogs

- **R4.** The rule covers only sessions the observer already watches: those
  started with `niwa dispatch`, by a person or by another session, with or
  without a parent. Review sessions `niwa watch` starts are never stopped,
  woken or sent anything by it.
- **R5.** The observer decides only for a session its current pass classes as
  standing on a dialog, or one with a pending wake (R15). Any other session in
  any other class (working, a turn that
  ended idle whether it asked or not, stopped for another reason, can't tell)
  gets no decision and is not stopped, woken or sent anything.

### The decision

- **R6.** For a session standing on a dialog, each pass makes exactly one
  decision, checking these in order and stopping at the first that applies:

  | Order | Check | Decision | Reason word |
  |-------|-------|----------|-------------|
  | 1 | a fact (R1) is unreadable | `cant-tell` | `mode-unreadable`, `hold-unreadable`, `attempts-unreadable`, `activity-unreadable` or `age-unknown` |
  | 2 | mode is `interactive` | `leave` | `interactive` |
  | 3 | the session holds a wait record and the dialog is a question dialog, or a permission prompt with a question among its pending calls | `leave` | `held` |
  | 4 | the attempt count is 3 | `leave` | `attempts-used` |
  | 5 | the session had 6 delivered wakes in the last 24 hours, an act still in flight counting as one | `leave` | `daily-limit` |
  | 6 | the host began 12 acts in the last hour | `leave` | `host-limit` |
  | 7 | person activity within the last 30 minutes | `leave` | `person-active` |
  | 8 | the dialog has stood less than 10 minutes | `leave` | `too-soon` |
  | 9 | none of the above | `act` (acting on) or `would-act` (acting off) | `nobody-there` |

  Unreadable facts are checked in the order mode, wait record, attempt count,
  person activity, dialog age; the first unreadable one names the reason. The
  attempt count's fact includes the session's wake history and the host's act
  history, so either being unreadable gives `attempts-unreadable`. Because the
  attempt count is checked before dialog age, an unreadable session state
  file gives `attempts-unreadable`, never `age-unknown`.
  Between checks 3 and 4, #2025 added the ones that leave a dialog niwa can't be
  sure of: at a permission prompt a question open anywhere behind it, a sandbox
  request, no open call or an attached terminal, and at either dialog a
  subagent's call niwa can't tell from another open one or a record it can't
  read. Check 8's 10 minutes belong to one permission prompt and start again
  with the next. The reason words are in the guide's decision table, and
  Decision 6 of DESIGN-session-unstick-dialog.md says why.
  The two limits hold whatever the attempt count resets to (R8): the daily
  limit counts every delivered wake in 24 hours, and the host limit bounds a
  host at 288 acts a day.
- **R7.** A wait record leaves a question dialog standing (order 3) but not a
  permission prompt: a prompt on a held session goes on through the table and
  can be acted on, unless one of the calls pending with it is a question, in
  which case it's left standing with `held` like a question dialog. A question
  that only a subagent has open leaves it too, with a word of its own. An
  unreadable wait record gives `cant-tell`, `hold-unreadable`. The hold stays
  in place after such an act and still leaves a later question dialog
  standing.
- **R8.** The attempt count goes back to zero when the session shows person
  activity, when a pass after its latest attempt classes it as a turn that
  ended with nothing waiting on a person, or when 30 minutes have passed since
  its latest attempt with no pass classing it as standing on a dialog. Being
  classed as working right after a wake doesn't reset the count, so a worker
  that returns to the same prompt after every wake reaches the limit.
- **R9.** The observer never acts when a fact is unreadable. It records
  `cant-tell` and decides again on the next pass.

### Acting

- **R10.** An `act` decision takes `niwa retask`'s existing path for the
  session: stop it, wake it in place, and decline every open call, with this
  fixed message after retask's decline block: "niwa's observer stopped this
  session because a dialog stood with nobody there to answer it. Nothing was
  approved and no question was answered. Don't retry the declined call or
  reach its result another way. The stop may also have ended background
  commands, monitors, timers, scheduled tasks or a self-paced loop you had
  started. If you had any, first check what is still running and list your
  scheduled tasks. Start again only what is missing, still needed and safe to
  repeat. Then carry on with work that doesn't need the declined call, or end
  your turn if you can't." No other mechanism moves the session.
- **R11.** Immediately before the stop, the observer reads the facts again and
  goes ahead only if the table still gives `act`. Last of all it looks at the
  dialog once more and refuses unless the session still stands on the one the
  pass decided on (#2025). After the stop and before the
  wake, it reads mode, wait record and person activity again; if those now
  forbid acting, it leaves the session stopped with a pending wake (R15) and
  records `leave` with the table's reason word (`interactive`, `held` or
  `person-active`), or `cant-tell` with the unreadable fact's word.
- **R12.** Acting never approves, denies or answers anything. Every call that
  was open at the stop, including several open at once, is declined and not
  run; a question is declined and answered for nobody.
- **R13.** A woken session continues as the same session, under the same
  session id, with the options it was dispatched with. The observer never
  starts a copy of a session and never resumes one with different options. A
  copy the runner starts anyway is removed as retask removes it today, and the
  act is recorded as `cant-tell`.
- **R14.** An act whose retask outcome is `delivered` is recorded as one `act`
  line with outcome `delivered`. Any other outcome counts no attempt and is
  recorded as one `cant-tell` line with retask's own state word as the reason
  (no `act` line). This covers
  refusals before the stop (for example `concurrency` when the instance lock is
  held), refusals after it (for example `settle-timeout`), a started copy, and
  `wake-unconfirmed`. An act the observer began but whose outcome it never
  recorded, because it restarted mid-act, is read at the next start: a
  session the observer's own stop is shown to have stopped gets a pending wake
  (R15). One that is stopped where that can't be shown, or that a person
  interrupted, gets a mark and no wake, since the stop may be that person's. It
  is recorded as `cant-tell` with `outcome-lost` and counts no attempt, and so
  is a running session, or one whose turn since the act began has ended by
  itself. A stop whose command failed also leaves a mark and no wake.
- **R15.** When an act stopped the session but no wake was delivered, the
  observer keeps a pending wake for it. Each later pass wakes it in place with
  the same message, through retask's path for a stopped session, after
  checking: mode, wait record and person activity readable (order 1, for those
  three facts), mode not `interactive` (order 2), the wait record judged as
  for a permission prompt (R7: a readable wait record passes unless a call
  pending at the stop was a question; one that was gives `held`), and no
  person activity within 30 minutes (order 7). Dialog age, attempt count and
  the limits were satisfied when the stop was taken and aren't checked again.
  A delivered wake there is the attempt and clears the pending wake. If a
  check forbids it, the session stays stopped and the line gives that check's
  reason word. A pending wake is cleared without a wake, with a `cant-tell`
  line naming `wake-stale`, when the session is no longer stopped on the turn
  the stop recorded (a person resumed it) or its instance is gone, and when
  it's 24 hours old, which leaves the session stopped for a person.
- **R16.** The observer sends nothing about a session to any other session.

### The per-host gate

- **R17.** On a host where acting is off, the observer records `would-act`
  where it would have acted and acts on nothing.
- **R18.** A person turns acting on for a host with a niwa command run on that
  host. The command refuses, exits non-zero and names each failing condition
  unless the host's record passes all four accuracy conditions at that moment:
  at least 200 stops, every planted case judged right, fewer than 1 in 100
  stops corrected, and no more than 1 in 5 stops can't tell (`niwa observe
  summary`). It also refuses unless the person passes a flag stating that
  shirabe's question guard on this host reads niwa's wake record (R19).
  Acting stays on across observer restarts until a person turns it off with a
  niwa command, or until the observer's daily re-check of the same four
  conditions finds one no longer holding, when the observer turns it off
  itself and writes a decision line with reason `disarmed` naming the
  condition. The first pass after either records instead of acting.
- **R19.** The gate's documentation says that acting should not be turned on
  before shirabe's question guard reads niwa's wake record (R22), and why;
  that the turn-on flag stating so isn't verified by niwa; and that acting
  should be turned off if the guard stops reading it.

### The record

- **R20.** Every pass writes one decision line for each session it decides for
  (R5), carrying the session, its dialog class, the decision, the reason word,
  the attempt count after the decision, and for an `act` its outcome. An
  `act` decision's line is written by the pass that drains its outcome, not by
  the pass that began it, and is `act` or `cant-tell` as R14 says.
- **R21.** The decision words, reason words and their meanings are listed in
  `docs/guides/session-watcher.md`, and a test fails when the list there and
  the code disagree. Decision lines don't change the stop, can't-tell and
  correction counts `niwa observe summary` reports.

### niwa's wake is not a person's turn

- **R22.** niwa records every wake it delivers into a session, from every
  caller (the observer, `niwa retask` run by a person or a session, and
  `niwa watch`), before the wake is sent. This wake record is one record
  shared with the session-facts work: the delivery ledger in each session's
  state file, which that work keeps for last person activity. It lives
  outside the session's instance, under niwa's own launch store, where the
  woken session isn't given write access.
- **R23.** The wake record lets a reader name the turn niwa's wake started
  using only the runner's structured transcript fields (session id and turn
  time), never message text. Its location, fields and matching rule are a
  stable contract documented in niwa, so that shirabe's question guard can
  treat a matched turn as a turn nobody typed, both for the question it guards
  and for its window of a person having typed recently. An observer wake is
  recorded with its own kind, so a reader can tell it from a person's
  `niwa retask`.
- **R24.** Last person activity (R1) excludes every turn a wake record matches.

### Non-functional

- **R25.** An act in progress, including one that takes retask's longest run
  without a copy (about 110 seconds: up to 30 seconds settling the stop, 60
  for the wake and 20 confirming it), doesn't delay any pass's record lines by
  more than one pass interval (120 seconds). The observer runs at most one act per
  session at a time.
- **R26.** A failure anywhere in acting (a refusal, a timeout, an unreadable
  fact) leaves the dialog standing or the session stopped, never a call
  approved, a question answered, a copy left running, or a resume with other
  options.
- **R27.** Acting doesn't change which instances `niwa reap` removes.

## Acceptance Criteria

Unless a criterion says otherwise, each case uses an auto session started with
`niwa dispatch`, with no person activity in the 30 minutes before the decision,
no wait record, and acting on. "Decision pass" means the first pass at which
the dialog has stood 10 minutes, which falls no later than 12 minutes after
the first pass that classed it.

**Acting and leaving**

- [ ] A worker standing on a permission prompt gets a decision line `act`,
  `nobody-there` on the decision pass; retask reports `delivered`; the
  transcript shows a new turn after the wake under the same session id; the
  flagged command was not run; the line's attempt count is 1.
- [ ] A worker standing on a question dialog gets the same decision and
  outcome, and the question has no answer in the transcript.
- [ ] With two calls open at the stop, both are declined in the woken turn's
  message and neither ran.
- [ ] The woken turn's message contains, verbatim, the fixed message quoted in
  R10.
- [ ] The same prompt on an interactive session gives a `leave`, `interactive`
  line on every pass; on a session whose readable launch record has no mode it
  gives the same.
- [ ] The same prompt on a session with a typed turn 5 minutes before the
  dialog appeared gives `leave`, `person-active` until 30 minutes after that
  turn, then `act`. The same holds when that activity is a person's answer to
  an earlier dialog instead of a typed turn.
- [ ] A worker that stands on a prompt 10 minutes after dispatch, with no turn
  but its opening task, gets `act` on the decision pass (the opening task is
  not person activity).
- [ ] A prompt classed for 8 minutes gives `leave`, `too-soon` and no act.
- [ ] A question dialog on a session holding a wait record gives `leave`,
  `held` on every pass. A permission prompt on that session gives `act`,
  `nobody-there`, and afterwards the wait record still exists and a new
  question dialog in that session gives `leave`, `held`.
- [ ] A worker that lands on the same prompt after every wake, classed as
  working on a pass between, gets 3 `act` lines with attempt counts 1, 2 and
  3, then `leave`, `attempts-used`; no fourth act happens.
- [ ] After 2 attempts, a pass classing the session as a turn that ended with
  nothing waiting, then a new prompt, gives `act` with attempt count 1. The
  same holds with person activity, or with 30 minutes since the latest attempt
  and no dialog pass, in place of the ended turn.
- [ ] After the observer restarts while a prompt has stood 6 minutes, the
  prompt is decided `act` at 10 minutes from its first classing, not earlier;
  a session with 2 attempts before the restart gets attempt count 3 on its
  next act.
- [ ] A worker in each of these classes gets no decision line and is not
  stopped or woken: working, a turn that ended idle (asked and not asked),
  stopped for a usage limit, can't tell.
- [ ] A review session `niwa watch` started, standing on a prompt for 15
  minutes, gets no decision line and is not stopped or woken.
- [ ] A worker dispatched by another session, with a parent recorded, gets the
  same `act` as one a person dispatched.

**Can't tell and refusals**

- [ ] With each of the five facts made unreadable in turn (launch record
  removed, wait record unreadable, the observer's store unreadable for the
  attempt count, activity interface returning unreadable, the observer's store
  unreadable for the dialog's first-seen time), the decision is `cant-tell`
  with the matching reason word, and the dialog stays standing.
- [ ] With the instance lock held by another process on the decision pass, the
  line is `cant-tell`, `concurrency`, attempt count 0; on the first pass after
  the lock is released the line is `act` with attempt count 1.
- [ ] With the wake made to fail after the stop (a test double for the runner
  returning `wake-unconfirmed`), the line is `cant-tell`, `wake-unconfirmed`,
  attempt count 0; the next pass wakes the stopped session and records `act`,
  `delivered`, attempt count 1.
- [ ] With a runner test double that leaves the process running past the
  settle bound, the line is `cant-tell`, `settle-timeout`, attempt count 0,
  and the next pass finishes the wake as for `wake-unconfirmed`.
- [ ] After a failed wake, each of these before the next pass leaves the
  session stopped with the named line: a typed turn (`leave`,
  `person-active`), the mode changed to interactive (`leave`, `interactive`),
  a wait record set (`leave`, `held`), the launch record removed (`cant-tell`,
  `mode-unreadable`).
- [ ] A wait record set after the stop and before the wake (a test hook between
  the two) leaves the session stopped with a `leave`, `held` line and a pending
  wake.
- [ ] With a runner test double that starts a copy on wake, the copy is gone
  afterwards, the line is `cant-tell`, `copy-started`, and the session list
  shows only the original session id.
- [ ] A typed turn written between the decision and the stop makes the
  observer not stop the session, and the line is `leave`, `person-active`.
- [ ] Across all cases above, no session is resumed with options other than
  its launch record's, and the observer sends no message to any other
  session.

**The gate**

- [ ] With acting off, the permission-prompt case gives `would-act`,
  `nobody-there`, no stop, and the prompt still standing; the
  question-dialog and held cases give the same `leave` lines as with acting on.
- [ ] Turning acting on exits non-zero and names the failing condition against
  each of: a record with 199 stops, one with a planted case judged wrong, one
  with 1 correction per 100 stops, and one with more than 1 in 5 stops can't
  tell. Against a record passing all four it still refuses without the
  question-guard flag, and with it succeeds, and the next pass acts.
- [ ] Acting stays on after the observer restarts. After acting is turned off,
  the next pass records `would-act` instead of acting.
- [ ] When the daily re-check finds a condition no longer holding, the
  observer writes a `disarmed` line naming it and the next pass records
  `would-act` instead of acting.
- [ ] A session with 6 delivered wakes in the last 24 hours gets `leave`,
  `daily-limit` even after its attempt count resets; with 12 acts begun on the
  host in the last hour, a session that would otherwise be acted on gets
  `leave`, `host-limit`.
- [ ] `docs/guides/session-watcher.md` states the question-guard dependency
  R19 names.

**The record**

- [ ] A prompt standing for 20 minutes on an interactive session has one
  decision line per pass. Every decision line carries session, class,
  decision, reason word and attempt count, and an `act` line carries outcome
  `delivered`.
- [ ] A test fails when a decision or reason word in the code is missing from
  `docs/guides/session-watcher.md` or the reverse.
- [ ] `niwa observe summary` reports the same stops, can't tell and corrected
  counts for a record with decision lines as for the same record with them
  removed.

**The wake record**

- [ ] A wake from the observer, from `niwa retask` run by hand, and from
  `niwa watch` each leaves a wake record whose write time precedes the wake's
  send.
- [ ] Given the transcript after each such wake, with no person typing in
  the matching window, the documented matching rule names exactly the turn
  the wake started, using only session id and turn time; a person's typed
  turn 5 minutes later is not matched.
- [ ] An observer wake's record carries a kind distinct from `niwa retask`'s
  and `niwa watch`'s.
- [ ] The wake record's path is outside the woken session's instance.
- [ ] After a wake by `niwa retask` run by hand, the session's last person
  activity is unchanged.
- [ ] The wake record's location, fields and matching rule are documented in
  niwa's guides.

**Non-functional**

- [ ] With a retask made to take 110 seconds (R25), the passes during it
  still write their lines no more than 120 seconds late, and no second act
  starts on the same session.
- [ ] `niwa reap` over the same set of sessions removes the same instances with
  acting on as with acting off.

## Out of Scope

- A session idle with no dialog, such as a worker waiting on a background task
  or on its coordinator. It is left alone. A session idle with open work and
  nothing armed to wake it is not addressed here.
- Sessions stopped by something other than a dialog (a usage limit, a failed
  request, a dead process).
- A worker whose coordinator is gone.
- Telling a person about a dialog left standing. This feature leaves the
  dialog and records why; the alert is separate work.
- Review sessions that `niwa watch` starts.
- Recording each session's mode, wait record and last person activity, and
  letting a person change the mode. Separate work builds those facts; this
  feature reads them (R1).
- The change inside shirabe's question guard that reads the wake record. This
  feature provides the record and its contract (R22, R23); the guard change
  ships in shirabe.
- Refusing a prompt from a hook inside the running turn.
- Prompts raised inside a subagent's sidechain, which retask already leaves
  unnamed.

The commands that turn acting on and off for a host (R18) are in scope.

## Decisions and Trade-offs

- **Stop and wake, not an in-turn refusal.** A permission-request hook can
  deny a prompt in a background session and the agent carries on in the same
  turn, even with a person looking. It was set aside: it covers permission
  prompts but not question dialogs, needs a hook in every session's launch
  settings (which `niwa resume` refuses today), does nothing for sessions
  already running, and would hold a hook process open for the whole patience
  window. Retask's stop and wake already covers both dialog kinds and every
  running session.
- **A 10-minute dialog window and a 30-minute person window.** The person
  window matches the 30 minutes shirabe's question guard already treats a
  person who typed as present, so the two never disagree about whether
  someone is around. Ten minutes is long enough that a person who stepped away
  for a moment isn't overridden, and short enough that a worker doesn't sit
  most of an hour. The evidence to tune them is the record once acting runs.
- **The opening task isn't person activity.** Counting it would make every
  worker that hits a dialog in its first half hour wait out the person window,
  when the person who dispatched it has, by the nature of an auto dispatch,
  gone.
- **An attempt limit of 3, reset by progress.** One attempt can't tell a
  one-off prompt from a loop; unlimited attempts would wake a worker forever on
  a command it can only run with approval. The reset on progress or a person's
  activity means a long task that hits several unrelated prompts isn't
  stranded by the count.
- **A wait record keeps question dialogs, not prompts.** niwa's hold is
  recorded per session, not per question, so "the dialog asking its question"
  can't be matched exactly. Keeping every question dialog standing while a
  hold exists errs toward leaving a dialog for a person; acting on permission
  prompts keeps the hold from stranding a worker on a command it never meant
  to wait on.
- **An attempt is a delivered wake.** Counting refusals would let niwa's own
  transient checks (a held lock, a copy the runner started) use up a session's
  attempts without the session ever being woken.
- **The gate is a person's explicit step, checked against the record.**
  Checking the accuracy bar on every pass would read the whole record each
  time, and retention pruning old days could drop a host back below the bar
  with no one deciding it should. A person turning acting on, refused unless
  the bar holds, makes the moment acting starts a decision someone took.
- **niwa records its wakes for every caller.** A wake from `niwa retask` run by
  a coordinator has the same problem as the observer's: the runner records it
  as a typed turn. Recording only the observer's wakes would leave the guard
  fooled by every other one.

## Known Limitations

- Until shirabe's question guard reads the wake record, a worker the observer
  wakes can still open a question in that turn, and the guard treats the
  following 30 minutes as a person being present. R19 makes the documentation
  say so; nothing in niwa enforces it.
- The wake record lives in the launch store, and only the worker sandbox's
  deny list keeps a worker from forging or deleting it. A worker that could
  delete its own record would make niwa's woken turn read as typed, so the
  question guard would allow a question in it. niwa can't stop that turn; the
  observer notices a missing entry for a wake it delivered and turns acting
  off for the host before its next act. A worker that deletes the record and
  writes a forged entry in its place isn't noticed. The spend limits rest on
  the observer's own files under `~/.niwa/`, which the same deny list
  protects, so they too hold only while workers are sandboxed. Hosts whose dispatched workers run without sandbox write
  restrictions shouldn't turn acting on.
- The wake record is matched to a turn by time, so it can err both ways. A
  person who types just after niwa's wake may have their turn matched to the
  wake and their question refused. A person who types in the two minutes just
  before niwa's wake lands may have their turn matched instead, so niwa's own
  turn reads as typed and the question guard would allow a question in it.
  The second needs a person typing into a session the observer judged
  unattended for 30 minutes, and the design records it as an accepted risk.
- A dialog may stand up to one pass (two minutes) longer than the window
  before it's decided on.
- A session that stays held, keeps working and asks an unrelated question
  keeps that question standing too, because the hold doesn't say which
  question it's for.
- Until the separate work recording mode, wait record and last person
  activity lands, every decision is `cant-tell`, so nothing acts.
