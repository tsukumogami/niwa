---
schema: brief/v1
status: Accepted
problem: |
  A dispatched auto session that stops for a reason unrelated to its work
  stays stopped until a person notices and brings it back by hand, and
  nothing tells that person which stops are safe to undo and which must
  never be.
outcome: |
  A person who dispatched auto sessions comes back to find the accidental
  stops running again in their dispatched posture, at a sensible time, and
  every other stop left alone with its cause written down.
---

# BRIEF: Bring back dispatched sessions that stopped by accident

## Status

Accepted

## Problem Statement

`niwa dispatch` starts a session so it can work while nobody watches it.
An auto session is the extreme case: nobody is expected to approve
anything or answer anything, and the person who dispatched it, or the
coordinator session that did, has usually moved on.

Such a session stops for many reasons that have nothing to do with the
work. The account hits its usage limit and every session on it stops
until the limit resets. A request to the model fails because the laptop
slept or the network dropped. The process is killed, or crashes. The
runner retires a session that has sat idle. The host restarts overnight.
Each of these leaves a session that could pick up exactly where it was,
and today it doesn't: it stays stopped until a person happens to look,
works out what happened, and runs `niwa retask` or `niwa resume` by
hand. For a session dispatched at night, that can be the whole night.

The session watcher already sees these stops. It classes each one
(stopped by a usage limit, stopped by a failed request, process died,
retired by the runner, stopped on purpose, can't tell) and writes a line
saying what acting work would have done. Nothing acts on that line.

Acting is not as simple as resuming everything that stopped. Some stops
must stay stopped: a person or a coordinator stopped the session on
purpose, a successor took over the unit at a handover, the unit's
removal marked it over, or the session filled its context and a resume
would only fail again. Some stops need patience: a usage limit lifts at
a named time, and resuming before then burns an attempt for nothing.
Some stops can't be explained from what niwa can read, and guessing
would be worse than waiting. A person coming back to a host today has
none of this worked out for them: every stopped session looks the same
until they investigate it.

## User Outcome

The person who dispatched auto sessions, or the coordinator session
reading their results, finds that sessions stopped by an accident of
the environment are running again. Each came back as the same session
with the options it was dispatched with, at a time that made sense: a
session stopped by a usage limit came back after the limit's reset, not
before; one whose process died came back on the watcher's next look.
Each left a line in the watcher's record naming the cause and what niwa
did about it.

Sessions that must stay stopped are still stopped, and the record says
why: stopped on purpose, handed over, unit over, context full, or can't
tell. The person reads one record instead of investigating each
session. A session that was waiting on a person when the runner retired
it is still shown as waiting on a person, not as finished.

On a host whose watcher record hasn't yet passed the accuracy check
(the watcher's existing per-host bar: enough recorded stops, every
planted case classed right, few corrections, few stops it couldn't
explain), nothing is acted on: the record shows what the watcher would have done,
so a person can judge the rule before letting it act.

## User Journeys

### A usage limit lifts overnight

A person dispatches three auto sessions in the evening and goes to bed.
At 02:00 the account's usage limit stops all three, with a reset at
05:00. The watcher records each stop with the reset time it read, holds
off until 05:00 has passed, then brings each session back in the same
session with the same options. In the morning the person sees three
sessions that kept working and three record lines explaining the gap.

### A coordinator's worker dies mid-task

A coordinator session dispatches a worker to implement an issue. The
worker's process is killed partway through. On its next pass the
watcher classes the stop as a process death, brings the worker back as
the same session, and records the reason. The coordinator never has to
notice the gap.

### The host restarts

A laptop reboots for an update while two dispatched sessions are
working. Start-at-login is off, which is the default. The next time the
person runs any niwa command, the watcher starts again, sees the two
sessions the restart stopped, and brings them back. A person who wants
this to happen without running a command turns start-at-login on.

### A handover is not undone

A coordinator stops its predecessor worker so a successor can take the
unit over. The watcher sees a deliberate stop and never brings the
predecessor back; its record line names the deliberate stop. The
successor keeps the unit to itself.

### A person checks the rule before letting it act

Before turning acting on for a host, a person reads the watcher's
record. For each stop it shows the cause and what the watcher would
have done (bring back now, bring back after a time, or leave), without
having done it. Once the host's record passes the accuracy check, the
person arms the host and the same decisions start being carried out.

## Scope Boundary

**In:**

- Sessions dispatched through niwa, by a person or by another session,
  whose current mode is auto, including sessions with no parent.
- Every cause such a session can stop for other than a dialog: a usage
  limit, a failed request, a process death, idle retirement by the
  runner, a host restart, a full context, a deliberate stop or handover,
  a unit marked over, and a stop whose cause can't be established.
- For each cause, whether the watcher brings the session back, when, or
  leaves it with the cause recorded.
- Bringing a session back through niwa's existing resume paths, as the
  same session with its recorded launch options.
- A record-only mode: on a host that hasn't passed the accuracy check,
  the watcher records what it would have done and does nothing else.
- Start-at-login for the watcher, as a setting that is off by default.

**Out:**

- Sessions stopped on a permission prompt or a question dialog. Getting
  those moving is its own piece of work, whose per-host switch and
  record-only path this one shares rather than duplicates.
- Sessions in interactive mode, and review sessions that `niwa watch`
  starts.
- A session idle with open work and nothing set to wake it. It hasn't
  stopped; whether to wake it is a separate question left for later.
- Alerting a person that a session is waiting on them.
- A worker whose coordinator session is gone.
- Writing the handover record or the mark that says a unit is over.
  Both belong to the unit-lifecycle work; this feature only reads them.
- Retrying a session that a resume cannot help, such as one that needs
  a person to log in again.

