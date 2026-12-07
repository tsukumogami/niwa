---
schema: brief/v1
status: Accepted
problem: |
  A worker started with `niwa dispatch` to run on its own can stop on a
  permission prompt or a question that nobody is there to see. It then sits
  until someone attaches, often for hours, while the observer records it as
  waiting on a person and does nothing about it.
outcome: |
  A dispatched auto worker standing on a dialog nobody answers gets moving
  again, as the same session, without anything approved or answered for a
  person, while a session someone is talking to or waiting on keeps its dialog.
motivating_context: |
  niwa already has the parts. `niwa retask` stops a session waiting on a
  person and wakes it in place, declining the open call (#666, #642, #679),
  and the observer tells a real prompt or question from a working session
  (#695). Nothing yet decides, on its own, when to take that path.
---

# BRIEF: session-unstick-dialog

## Status

Accepted

## Problem Statement

A person dispatches a worker in auto mode and walks away. Partway through its
task the worker runs a command the runner flags, or opens a question, and the
runner puts up a dialog. In a background session nobody sees that dialog. The
worker can't go on until someone attaches and answers, and nobody is going to,
because the whole point of an auto dispatch was that nobody has to. The worker
sits there, its task half done, its instance held, and any coordinator waiting
on it waits too.

The observer that `niwa dispatch` starts sees this. It classes the session as
waiting on a permission prompt or a question dialog and writes, in its record,
that acting work would have tried to get it unstuck. It acts on nothing. The
only way out today is a person running `niwa retask` by hand, which they can
only do once they notice, or a watch script written into a brief, which is
exactly the stopgap the observer exists to replace.

The fix can't be "dismiss every dialog". Some dialogs are meant to stand. An
interactive session is one a person will talk to, so its dialog is waiting for
them. A session a person typed in a few minutes ago probably has them close
by. A session that recorded on purpose that it waits on a person for one
question should keep that question open. A worker that keeps landing on the
same prompt after being woken isn't going to get past it by being woken again.
And when niwa wakes a worker, the woken turn must not count as a person
arriving, or the worker would ask its question again on the strength of niwa's
own message.

There is a trust problem too. The observer's classes have not yet been proved
accurate on every host. Acting on a wrong class stops a working session, so
acting has to wait until a host's record has shown that its classes can be
trusted.

## User Outcome

A person who dispatches an auto worker and leaves comes back to find it past
the dialog and working, with the flagged command not run and the question not
answered on their behalf, and the record saying what the observer did and why.
Nothing was approved, nobody's answer was invented, and the worker continued
as the same session with the options it was dispatched with.

A person who is talking to a session, who typed in it recently, or whose
session is waiting on purpose finds the dialog where they left it, with the
record giving the reason it was left. The same holds when the observer can't
read what it needs to decide, and when it has already tried as often as it
may.

On a host whose record hasn't passed the accuracy check, nothing changes in
what sessions experience: the observer records what it would have done and
leaves every dialog standing.

## User Journeys

### A worker on a flagged command, nobody around

**User:** a person who dispatched an auto worker and went to do something
else.

**Trigger:** the worker runs a command the runner flags, and the permission
prompt stands with nobody answering.

**Outcome shape:** once the prompt has stood past the patience window, the
observer stops the worker and wakes it in place. The woken worker is told the
call was declined, not approved, and carries on another way. The record shows
one attempt. If the worker can only move through that command and lands on it
again, the observer stops after its attempt limit and leaves the prompt
standing.

### A worker that asks a question nobody is there to answer

**User:** the same person, with a worker whose task leads it to open a
question.

**Trigger:** the question dialog stands with nobody answering.

**Outcome shape:** after the patience window the dialog is gone, the question
was not answered for anyone, and the worker continues. If the woken worker
tries to ask again in the turn niwa's message started, the question guard
refuses it as it refuses any question in a turn nobody typed.

### A session someone is with

**User:** a person who dispatched a session as interactive, or who typed in
an auto session shortly before stepping away.

**Trigger:** that session stands on a prompt or a question.

**Outcome shape:** the dialog stays up for the person. The record names the
reason: interactive, or a person active within the patience window.

### A session waiting on purpose

**User:** an auto worker that recorded, through `niwa wait set`, that one
question needs a person.

**Trigger:** the worker opens that question; later, still holding the record,
it runs a command the runner flags.

**Outcome shape:** the question dialog stays standing and the record names the
wait record as the reason. The unrelated permission prompt is handled like any
other: the worker is got moving past it.

### A host not yet trusted

**User:** a person running dispatched workers on a host whose observer record
hasn't passed the accuracy check.

**Trigger:** a worker stands on a prompt nobody answers.

**Outcome shape:** the record says what the observer would have done, and the
prompt stays standing. Once the host passes the check and a person turns
acting on, the same case is acted on.

## Scope Boundary

**IN:**

- Sessions started through niwa's dispatch, by a person or by another session,
  with or without a parent, as the observer already defines them.
- The rule that decides, per dialog, whether the observer acts or leaves it
  standing: mode, recent human activity, wait record, how long the dialog has
  stood, how many attempts were made, and whether the facts could be read.
- Acting through the existing retask path (stop, wake in place, decline the
  open call), never a new way of moving a session.
- How a wait record meets the rule: it keeps standing only the dialog asking
  its question.
- Treating a refusal from niwa's own checks as "can't tell", retried later
  with no attempt counted.
- The per-host gate: record only until the host's record passed the accuracy
  check.
- niwa's side of telling its own wake from a person's turn, so the question
  guard can treat the wake as a turn nobody typed.

**OUT:**

- A session idle with no dialog, such as a worker waiting on a background task
  or on its coordinator. It is left alone; a session idle with open work and
  nothing armed to wake it is parked for later and not designed for here.
- Sessions stopped by something other than a dialog (a usage limit, a failed
  request, a dead process). Bringing those back is separate work.
- A worker whose coordinator is gone.
- Telling a person about a dialog left standing. The alert is separate work;
  this feature only leaves the dialog and records why.
- Review sessions that niwa's pull request watcher starts.
- Recording each session's mode, wait record and last human activity. That is
  being built in parallel; this feature reads those facts.
- Refusing a prompt from a hook inside the running turn.
- Any forked copy of a session, and any resume with options other than the
  ones the session was dispatched with.

## References

- `docs/designs/current/DESIGN-retask-always-applies.md`: the stop, wake and
  decline path this feature reuses, and the hold set by `niwa wait set`.
- `docs/designs/current/DESIGN-session-watcher-accuracy.md` and
  `docs/guides/session-watcher.md`: the observer's classes and record.
- `docs/guides/dispatch-interactive-mode.md`: the dispatch mode each session
  carries.
