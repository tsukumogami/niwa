---
schema: brief/v1
status: Accepted
problem: |
  A session's mode lives in niwa and its questions to a person live in koto.
  An auto session standing on the dialog for a question to its owner gets
  stopped like a stuck one, the answer never reaches it, and a mode changed
  where the workflow runs never reaches the observer.
outcome: |
  A workspace owner changes a session's mode in koto and the observer acts on
  the new mode by its next pass. An auto session waiting on its owner keeps
  its dialog, and when the owner answers on the same host the session is
  woken and told. koto behaves the same on a host with no niwa at all.
motivating_context: |
  The session-watch work gave niwa a mode record and a wait record, and the
  observer now stops a dialog nobody is there to answer. Workflows already
  record their questions to people in koto, and koto already keeps one record
  per agent session. Two systems answer "who is this session waiting on?"
  differently today, and the observer only asks one of them.
---

## Status

Accepted

Framing for making a session's mode a fact koto keeps and niwa reads, and
for niwa reading the questions a session has open to a person from koto.
The downstream PRD owns the requirements and acceptance criteria; the
DESIGN owns where the mode is kept on koto's side and how niwa reads it.

## Problem Statement

niwa decides what to do about a session standing on a dialog from two facts
it keeps itself: the session's mode (auto or interactive) and whether
someone recorded that the session waits for a person. Both are niwa's
records, set through niwa. A workflow running inside the session doesn't
use them. It records the questions it needs a person to answer in koto, and
koto keeps its own record of the agent session those questions came from.

That split shows up in three ways a workspace owner feels.

An auto session that does the right thing gets punished for it. A worker
hits a choice it can't make alone, raises the question to its owner the
way its workflow tells it to, and puts the dialog up. To the observer that
looks exactly like a session stuck on a dialog nobody is watching: it is
auto, the dialog has stood for ten minutes, and no wait record exists
because the question went to koto, not to niwa. So the observer stops the
dialog and resumes the session with a note saying nobody answered, which
is the opposite of what happened.

An answer never comes back. When the owner answers that question, nothing
tells the session. It sits on the dialog until someone looks at it, or
until the observer stops it for the wrong reason.

A mode changed where the work runs doesn't count. An owner who flips a
running session from auto to interactive through the workflow engine, or
a workflow that records the session's mode itself, changes nothing the
observer reads. niwa's record is the only one consulted, and it was
written at dispatch.

## User Outcome

A workspace owner running several dispatched sessions can trust one
answer to "what mode is this session in, and who is it waiting on?" When
they change a session's mode, wherever they change it, the observer acts
on the new mode by its next pass and says where it got it.

A worker in auto mode that asks its owner something keeps its dialog up
for as long as the question is open, and isn't stopped for being stuck.
When the owner answers on the same host, the worker is woken and told its
question was answered, so it picks the answer up without anyone having to
nudge it. An open question protects only the dialog that asks it: any
other dialog the worker stands on is treated as before.

Someone who uses koto without niwa sees none of this coupling. They can
set and read a session's mode and list its open questions, and nothing koto
prints mentions niwa.

## User Journeys

### Owner switches a running session to interactive

A workspace owner watching a dispatched worker decides they want to drive
it by hand for a while. They switch its mode to interactive through koto,
from any terminal on the host. By the observer's next pass, niwa's view of
the session shows it as interactive with koto named as where the mode came
from, and the observer stops treating its dialogs as abandoned. Asking koto
afterwards shows who set the mode and when.

### Auto worker asks its owner and waits

A worker in auto mode reaches a decision its brief reserves for the owner.
It raises the question to the owner in koto and stands on the dialog for
it. The observer sees an auto session on a dialog with no person typing,
but finds the open question behind that dialog and leaves it standing. The
owner answers from another terminal on the same host. At the observer's
next pass the worker is woken and told the question was answered, and it
carries on with the answer.

### Owner changes the mode through niwa after dispatch

An owner who reaches for niwa rather than koto switches a session's mode
with niwa after dispatching it. The switch reaches koto, so the mode koto
reports and the mode the observer acts on are the same, and koto's record
says the change came from outside the session.

### Answer given on another host

The owner answers a worker's question from a laptop, while the worker
runs on a desktop. The answer reaches koto's record eventually, but the
desktop's observer doesn't wake the worker for it. The dialog keeps
standing, and the owner, who chose to answer away from the host, resumes
the worker by hand.

### koto on its own

A developer uses koto's workflows on a machine where niwa isn't
installed. They set a session's mode, read it back with who set it and
when, and list the questions open for that session. Every command works,
and no help text or output names niwa.

## Scope Boundary

**In:**

- koto keeping each agent session's mode as its own fact, with who set it
  and when, readable fast enough to ask about every watched session on
  every pass
- koto having the final say on a session's mode in a workspace that
  connects niwa's questions to koto, with niwa's dispatch-time mode only
  as the starting value
- a mode switched through niwa after dispatch reaching koto
- niwa re-reading the mode on every pass and showing koto as its source
- an auto session's dialog left standing while it is the dialog for a
  question the session has open to a person
- waking that session through the observer, and telling it, when the
  question is answered on the same host
- koto keeping all of this working with niwa absent and naming niwa
  nowhere in what it prints

**Out:**

- waking an idle session that has nothing armed to wake it; that area is
  paused, and this feature only wakes a session standing on a dialog
- waking a session for an answer given on another host
- changing how open questions are raised, answered or stored in koto;
  this feature reuses the question records koto already keeps
- due-question wakes and orphaned-worker returns, which are their own
  features; this one keeps their shapes and shares their wake path
- workspaces that don't connect niwa's questions to koto, which keep
  today's behaviour unchanged
- removing niwa's own mode record; it stays as the starting value and the
  fallback when koto isn't connected
- other session runners than the one the observer already watches

## References

- `docs/designs/current/DESIGN-session-mode-record.md` -- niwa's mode and
  wait record this feature makes the starting value
- `docs/designs/current/DESIGN-session-unstick-dialog.md` -- the observer
  act that stops a dialog nobody is there to answer
