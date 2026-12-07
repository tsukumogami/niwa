---
schema: prd/v1
status: Draft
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
upstream: docs/briefs/BRIEF-session-unstick-dialog.md
---

# PRD: session-unstick-dialog

## Status

Draft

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

- As a person who dispatched an auto worker and left, I want a worker stopped
  on a flagged command to be woken past it once nobody has answered for a
  while, so that the task carries on another way and the command is never run
  on my behalf.
- As the same person, I want a worker that asked a question nobody answered to
  continue without the question being answered for anyone, and to be refused
  if it tries to ask again in the turn niwa's wake started.
- As a person talking to an interactive session, or who typed in an auto
  session shortly before stepping away, I want the dialog left where it is, so
  that I can answer it when I'm back.
- As a worker that set a hold for one question, I want that question dialog
  left standing while an unrelated permission prompt I hit later is still
  dealt with, so that my hold doesn't strand me on something it was never
  about.
- As a person running workers on a host whose observer record hasn't passed
  the accuracy check, I want the observer to record what it would have done
  and touch nothing, so that a wrong class can't stop a working session.
- As a person reading the observer's record, I want every decision to name its
  reason in a fixed word, so that I can tell why a dialog was acted on or left.

## Requirements

### Functional

**Which sessions and which dialogs**

- **R1.** The rule covers only sessions the observer already watches: those
  started with `niwa dispatch`, by a person or by another session, with or
  without a parent. Review sessions `niwa watch` starts are never covered.
- **R2.** The observer considers acting only on a session it classes as
  waiting on a permission prompt or waiting on a question dialog on the
  current pass. Every other class, including a turn that ended idle (asked or
  not), a session stopped for any other reason, and can't tell, is left alone:
  nothing is stopped, woken or sent to it.

**When the dialog is left standing**

- **R3.** The dialog is left standing when the session's mode is interactive.
  A session with no recorded mode (dispatched before modes were recorded) is
  treated as interactive.
- **R4.** The dialog is left standing when a person was active in the session
  within the last 30 minutes (the person window). A message niwa sent into
  the session is not a person's activity.
- **R5.** The dialog is left standing until it has stood for at least 10
  minutes (the dialog window), counted from the first pass that classed the
  session as standing on that dialog. A restart of the observer may restart
  the count but never shortens it.
- **R6.** The dialog is left standing when the session has used up its
  attempts. The limit is 3 attempts per session. The count goes back to zero
  when a person is active in the session, or when the observer sees the
  session's turn end with nothing waiting on a person after an attempt.
- **R7.** When the session holds a wait record (the hold `niwa wait set`
  writes), a question dialog is left standing. A permission prompt is not:
  the session is moved past it as R10 says, because a wait record records a
  question the session needs a person for, and a prompt for a flagged command
  is not that question.
- **R8.** When the observer can't read a fact the rule decides from (the
  session's mode, its wait record, its last person activity, how long the
  dialog has stood, or its attempt count), the dialog is left standing and the
  decision is recorded as can't tell. The observer never acts when it can't
  establish that nobody is there.

**Acting**

- **R9.** When none of R3 to R8 applies, the observer acts: it takes
  `niwa retask`'s existing path (stop the session, wake it in place, decline
  every open call) with a fixed message telling the session that nobody was
  there to answer, that nothing was approved or answered, and that it should
  carry on its task another way. No other mechanism moves the session.
- **R10.** Acting never approves, denies or answers anything. A call that was
  waiting for approval is declined and not run; a question is declined and not
  answered for anyone.
- **R11.** A woken session continues as the same session, under the same
  session id, with the options it was dispatched with. The observer never
  starts a copy of a session, never resumes one with different options, and
  never leaves a copy running: a copy the runner starts is removed as retask
  removes it today.
- **R12.** A wait record does not refuse the act R7 allows. When the observer
  acts on a held session's permission prompt, the hold stays in place and
  still keeps any later question dialog standing.

**Refusals, outcomes and attempts**

- **R13.** An attempt counts when, and only when, a wake is delivered to the
  session. A refusal from any of niwa's own checks, before or after the stop
  (for example the instance lock being held, a state niwa can't read, a
  started copy, a wake it can't confirm), is recorded as can't tell, counts no
  attempt, and is tried again on a later pass.
- **R14.** When an act stops the session but no wake is delivered, the
  observer finishes the wake on a later pass rather than leaving the session
  stopped, and the finished wake is the attempt. It does so only while R3, R4
  and R8 still let it act; otherwise the session stays stopped and the record
  says why.
- **R15.** The observer sends nothing about a session to any other session.
  The runner's own notification for a dialog left standing is not affected.

**The per-host gate**

- **R16.** On a host where acting is not turned on, the observer records the
  decision it would have taken for every dialog, acting or leaving with its
  reason, and acts on none.
- **R17.** Acting is turned on for a host only by a person's explicit step on
  that host, which niwa refuses unless that host's record passes the accuracy
  check at that moment (the four conditions `niwa observe summary` reports).
  It stays on until a person turns it off, and turning it off takes effect on
  the next pass.

**The record**

- **R18.** Every decision about a dialog is recorded on the observer's record:
  the session, the dialog's class, whether the observer acted or would have
  acted or left the dialog, the reason as one word from a closed list, the
  attempt count, and for an act its outcome. The list of reason words and
  outcomes is documented in `docs/guides/session-watcher.md`.
- **R19.** Recording decisions doesn't change how stops are counted for the
  accuracy check: the stop, can't-tell and correction counts `niwa observe
  summary` reports are computed as they are today.

**niwa's wake is not a person's turn**

- **R20.** niwa records every wake it delivers into a session, from any
  caller (the observer, `niwa retask` run by a person or a session, and
  `niwa watch`), before the wake is sent, in a place the woken session can't
  write. The record lets a reader tell, from the runner's structured turn
  fields and without reading message text, which turn of a session niwa's
  wake started.
- **R21.** The wake record's location, format and how to match a turn to it
  are documented as a stable contract, so that shirabe's question guard can
  treat a matched turn as a turn nobody typed, both for the question it guards
  and for its "a person typed recently" window.
- **R22.** The fact "last person activity" that R4 reads excludes every turn
  the wake record matches.

### Non-functional

- **R23.** Acting doesn't stop the observer from recording: a pass still
  writes its lines on time while a retask is in progress, and the observer
  runs at most one act per session at a time.
- **R24.** A failure anywhere in the acting path (a refusal, a timeout, an
  unreadable fact) leaves the dialog standing or the session as it was, never
  a session approved, answered, copied or resumed with other options.
- **R25.** The observer's own process still never keeps a unit from being
  removed, and `niwa reap` removes the same units with acting on as with it
  off.

## Acceptance Criteria

- [ ] On a host where acting isn't turned on, an auto worker run into a
  flagged command and left past the dialog window has its prompt still
  standing, and the record shows the decision the observer would have taken
  and no act.
- [ ] Turning acting on is refused on a host whose record fails any of the
  four accuracy conditions, and accepted once they all hold; after it, the
  same case is acted on.
- [ ] With acting on, an auto worker whose task runs a command the runner
  flags, left longer than the dialog window with nobody typing, is later past
  the prompt and working, the flagged command was not run, and the record
  shows one attempt.
- [ ] The same case, waiting the same time, with an interactive session, and
  with an auto session a person typed in just before leaving, leaves the
  prompt standing, and the record gives the reason (interactive, person
  active).
- [ ] An auto worker holding a wait record that asks its question with nobody
  there, left the same time, still has that question dialog standing, and the
  record names the wait record as the reason.
- [ ] An auto worker that asks a question nobody answers, left the same time,
  has the dialog gone, the question not answered for anyone, and the worker
  continuing.
- [ ] After the observer wakes an auto worker, the worker's attempt to ask a
  question in the turn niwa's wake started is refused by the question guard as
  in any turn nobody typed (needs shirabe's guard to read the wake record).
- [ ] An auto worker holding a wait record that keeps working and runs a
  flagged command has that permission prompt dismissed and continues; its
  hold is still in place afterwards.
- [ ] A worker whose task can only proceed through the flagged command is
  acted on 3 times, then left standing with the record saying its attempts are
  used up; the runner's own notification for the standing prompt arrives, and
  nothing about it is sent to any other session.
- [ ] Across every case above, the record and the runner's session list show
  no copy of any session left running and no session resumed with options
  other than its dispatched ones.
- [ ] An auto worker that starts a long background task and ends its turn to
  wait for it, left the same time, is not stopped, woken or sent anything.
- [ ] When niwa's own check refuses to act on a stuck session (for example the
  instance lock is held), the record says can't tell, no attempt is counted,
  and the session is acted on in a later pass once the refusal is gone.
- [ ] When the mode or the last person activity of an auto session standing on
  a prompt can't be read, the prompt stays standing and the record says can't
  tell.
- [ ] `niwa observe summary` reports the same stop, can't-tell and correction
  counts for a record with decision lines as for the same record without them.
- [ ] A wake delivered by `niwa retask` run by hand writes a wake record before
  the wake, and the last person activity of that session doesn't move.

## Out of Scope

- A session idle with no dialog, such as a worker waiting on a background task
  or on its coordinator. It is left alone. A session idle with open work and
  nothing armed to wake it is parked for later exploration and not designed
  for here.
- Sessions stopped by something other than a dialog (a usage limit, a failed
  request, a dead process).
- A worker whose coordinator is gone.
- Telling a person about a dialog left standing. This feature leaves the
  dialog and records why; the alert is separate work.
- Review sessions that `niwa watch` starts.
- Recording each session's mode, wait record and last person activity, and
  letting a person change the mode. Another unit builds those facts; this
  feature reads them.
- The change inside shirabe's question guard that reads the wake record. This
  feature provides the record and its contract (R20, R21); the guard change
  ships in shirabe.
- Refusing a prompt from a hook inside the running turn.
- Prompts raised inside a subagent's sidechain, which retask already leaves
  unnamed.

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
  someone is around. Ten minutes is long enough that a person who just
  stepped away for a moment isn't overridden, and short enough that a worker
  doesn't sit most of an hour. Both are constants the design may tune; the
  evidence for them is the record once acting runs.
- **An attempt limit of 3, reset by progress.** One attempt can't tell a
  one-off prompt from a loop; unlimited attempts would wake a worker forever on
  a command it can only run with approval. The reset on a clean turn end or a
  person's activity means a long task that hits several unrelated prompts
  isn't stranded by the count.
- **A wait record keeps question dialogs, not prompts.** niwa's hold is
  recorded per session, not per question, so "the dialog asking its question"
  can't be matched exactly. Keeping every question dialog standing while a
  hold exists errs toward leaving a dialog for a person, which the separate
  alert covers; acting on permission prompts keeps the hold from stranding a
  worker on a command it never meant to wait on.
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
  following 30 minutes as a person being present. The acting gate should not
  be turned on before that guard change ships.
- A person who attaches and types within seconds of niwa's wake may have
  their turn matched to the wake and their question refused. That errs toward
  refusing, never toward allowing.
- The dialog window is counted from the observer's passes, every two minutes,
  so a dialog may stand up to one pass longer than the window before it's
  acted on.
- A session that stays held, keeps working and asks an unrelated question
  keeps that question standing too, because the hold doesn't say which
  question it's for.
