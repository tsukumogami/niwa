---
schema: brief/v1
status: Draft
problem: |
  A dispatched worker that sends a decision up to the session that dispatched
  it, records the question in koto and ends its turn, waits for an answer. When
  that parent session is removed and nothing above it is left to own the
  question, no answer can ever come, and the worker waits for good.
outcome: |
  A worker in that position is told, by one message from niwa's session
  watcher, that its parent is gone and the decision is its own again. It then
  decides within its own authority or asks a person on purpose. A worker whose
  parent is still there, or was handed to a successor, is told nothing.
motivating_context: |
  niwa's session watcher already gets a dispatched session stuck on a dialog
  moving (tsukumogami/niwa#696, tsukumogami/niwa#778), and two drafts let it
  read a session's open koto questions through a workspace command
  (tsukumogami/niwa#783, tsukumogami/koto#926). A worker idle on a question to
  a vanished coordinator is the one idle case the dialog handling deliberately
  left out.
---

# BRIEF: orphan-decision-return

## Status

Draft

## Problem Statement

A coordinator dispatches workers with `niwa dispatch`. When a worker reaches a
decision that isn't its own to make, the escalation ladder tells it to record
the question in koto for the session that dispatched it and wait. The worker
does that and ends its turn. It's idle: no dialog, nothing running, nothing
armed to wake it. The answer is meant to reach it when its coordinator replies.

Coordinators don't always stay. A person deletes a coordinator's session, a
coordinator's machine is cleaned up, or a run is abandoned. When the parent's
session is removed and no successor took its workers on, the question in koto
still waits on a session that will never read it, and nothing above that
session is left to pass it to. The worker has no way to learn this. It sits
idle on a question nobody can answer until a person happens to look.

niwa's session watcher is the one part of the system that watches every
dispatched session on a host, and since #696 it gets a session stuck on a
dialog moving. It deliberately leaves idle sessions alone, because a worker
waiting on its coordinator's word isn't stuck. That rule is right while the
coordinator exists. It's wrong in exactly one case: the coordinator is gone,
so the wait can never end.

## User Outcome

A worker whose parent session is gone, and that has an open question waiting
on that parent with nothing above to take it over, gets one message from niwa
saying its parent is gone and the decision it sent up is its own again. The
worker carries on: it decides within its own authority, or it records the
question in koto as open to a person and asks it, waiting on purpose. That
dialog is left standing by the watcher, so the person gets the question rather
than having it dismissed.

Nothing changes for any other worker. A worker whose parent is still there is
told nothing, however long it waits. A worker whose coordinator was handed to
a successor that took it on is told nothing, and its question reads as waiting
on that successor. A worker that ended its turn without recording a question
is left alone. niwa never answers, decides or withdraws the question itself;
it only says the decision is back with the worker.

## User Journeys

**The coordinator is deleted.** A person runs a coordinator that dispatches
three workers. One worker records a question for the coordinator and ends its
turn. The person deletes the coordinator's session. On a later pass, the
watcher finds the worker idle, its parent's session gone, and its question
waiting on that parent with no live owner above. It sends the worker one
message. The worker reads its question back, finds it can decide within its
own authority, records the decision and carries on. A second worker in the
same run, with a question it can't decide, records it as open to the owner and
asks; the watcher leaves that dialog standing and the runner notifies the
owner.

**The coordinator is still there.** The same setup, but the coordinator is
only idle, or stopped and resumable. The worker waits as long as the
coordinator takes. The watcher sends nothing, and its record says why.

**The coordinator was handed over.** The coordinator's session ends after it
hands its run to a successor, and the successor takes the worker on. The
watcher sends nothing. Anyone asking koto or niwa who the worker's question
waits on sees the successor.

**The worker recorded nothing.** A worker ends its turn waiting for its
coordinator but never recorded a question in koto. The coordinator is deleted.
The watcher leaves the worker alone, as it leaves every other idle session.

## Scope Boundary

**In:**

- Dispatched workers, idle with no dialog, holding at least one open koto
  question that waits on a session, where that session is gone for good and
  no session above it is left to own the question.
- How niwa tells a parent that is gone for good from one that's stopped for a
  while, and where "nothing above is left to own it" is read from.
- One fixed message from the watcher's pass, sent through the watcher's
  existing act path and authority check, at most once per question.
- What a worker reads in the message, so it can decide or ask a person.
- The record: a decision line for every worker this considers, including the
  ones it leaves alone and why.
- Reading koto only through the workspace-answers contract drafted in
  tsukumogami/niwa#783, using the koto reads drafted in tsukumogami/koto#926,
  and naming any change those drafts need.

**Out:**

- Waking idle sessions in general. A session idle with open work and nothing
  armed to wake it is a separate question that's on hold; this covers only a
  worker whose question's owner is gone.
- niwa deciding, answering, withdrawing or re-addressing the question. The
  worker decides; koto records.
- Passing the question up to a live session above the gone parent. When one
  exists, koto's own routing owns that, and niwa sends nothing.
- Handing a worker over to a successor. That's the coordinator's handover;
  this only reads its result.
- Workers whose parent ran on another host, where niwa can't see whether the
  parent's session still exists.
- Changes to the contract or to koto's reads themselves. The documents name
  what they need; the contract's owner makes the change.
- Interactive sessions, and sessions niwa didn't dispatch.

## Open Questions

- How long, if at all, niwa should wait after a parent's session disappears
  before it treats the parent as gone for good. Too short, and a parent that's
  briefly missing gets its decision taken back; too long, and the worker waits
  for nothing.
