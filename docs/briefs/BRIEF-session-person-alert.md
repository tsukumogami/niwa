---
schema: brief/v1
status: Accepted
problem: |
  A session on a host can stand on a permission prompt or a question dialog
  for hours when nobody is at that host. The watcher can see the wait, but
  nothing tells a person, and the sessions it must never act on (a person's
  own, the merge seat, supervised ones) have no other route to anyone.
outcome: |
  The person who can answer learns, wherever they are, that a named session
  waits on a named prompt or question; they're reminded while it waits and
  hear nothing more once it clears. Nothing is approved or answered for them,
  and a session that is merely idle never reaches them.
motivating_context: |
  The session watcher records dispatched sessions and, on an armed host, can
  get a dispatched auto session moving again. That leaves out every session
  it must not act on: ones whose authority has a person or dispatcher
  deciding, ones niwa didn't dispatch, and the merge seat. For those, a
  person is the only way forward, and today the person has to happen to look.
---

# BRIEF: session-person-alert

## Status

Accepted

## Problem Statement

Work on a host often runs in sessions nobody is watching: workers niwa
dispatched, a coordinator's merge seat, a person's own background session
left running while they step away. Any of them can stop on a permission
prompt (a Bash command waiting for approval) or a question dialog, and then
it does nothing until someone answers. The person who could answer is
usually somewhere else.

niwa's session watcher already reads the runner's listing every two minutes
and can tell a session waiting on a permission prompt or a question dialog
from one that is working or idle. On a host a person armed, it can stop and
wake a dispatched auto session that stands on a dialog with nobody there.
It can't do that for most of the sessions that stall:

- Sessions niwa didn't dispatch, such as a person's own sessions and the
  merge seat. The watcher writes no line for them at all today, so their
  waits aren't even recorded.
- Sessions whose authority has a person or dispatcher deciding (supervised
  and strict ones). The watcher must not act on these.
- Every session on a host nobody armed.

For all of these the wait ends only when a person happens to look. The
session's own remote connection isn't a dependable way to find out: it may
be off, and it only shows the session to someone already looking at it. So
a session can lose an afternoon to a single prompt that would have taken a
person ten seconds to answer, and the person never knew it was there.

## User Outcome

The person who owns the host's work, away from the host, hears within a
bounded time that a specific session is stopped on a prompt or a question,
and what it is stopped on: which Bash command wants approval, or which
question waits for an answer. They keep hearing about it at a steady
interval while it stands, so one missed message doesn't strand the session,
and they stop hearing about it once the wait clears, whether they answered
it or someone else did. They decide what to do and do it themselves; nothing
on the host approves, answers or dismisses anything for them.

What they don't get is noise. A session that finished its turn and is idle,
with no prompt or dialog open, never produces a message, and neither does a
session that is working. When the route to the person is down, the waits
are still in the watcher's record for when they look, and nothing acts in
their place.

## User Journeys

### A person's own session stalls on a Bash prompt while they're out

A developer starts a session on their workstation by hand, not through niwa
dispatch, with its remote connection off, and leaves for lunch. The session
asks to run a Bash command and waits. Within the set time after the watcher
first records that wait, the developer's phone shows a message naming the
session and the command it wants to run. Half an hour later it's still
open, and a second and third reminder have arrived. They get back, approve
it at the terminal, and the reminders stop.

### The merge seat waits on a question

The workspace owner runs a coordinator whose merge seat, a session niwa
didn't dispatch, lands pull requests while the owner is out. The merge seat
opens a question dialog asking which of two pull requests to land first. The
owner's phone shows a message naming the merge seat and the question it
asks. The owner answers it from where they are, through whatever route they
use to reach that session, and once the watcher records the wait cleared no
further reminder comes.

### An overnight batch leaves idle workers behind

The owner dispatches a batch of workers before going to bed. By morning
most have finished their turns and sit idle with nothing open, and one is
still working. The watcher records the idle ones as turns that ended and
the busy one as working, so the owner's phone stays silent all night: the
only messages they would have seen are for sessions that need an answer.

### The owner's alert route is down while a prompt waits

The owner is travelling, and the host loses its connection to the outside
just as a worker stops on a permission prompt. The watcher still records
the wait, no message gets out, and nothing approves or answers the prompt
in the owner's place. When the owner next opens the watcher's record, or
once the route comes back, the wait that is still open is there for them to
see and answer.

## Scope Boundary

**In:**

- Telling a person about any session the watcher can see on the host
  that stands on a permission prompt or a question dialog: dispatched or
  not, the merge seat included, whatever its authority.
- Naming the session and what it waits on in every message.
- A first message within a set time of the watcher's first record of the
  wait, repeats at a set interval while the wait stands, and an end to the
  repeats once the watcher records the wait cleared.
- A route that reaches a person who is away from the host and that doesn't
  depend on the waiting session's own remote connection.
- Recording the waits of sessions niwa didn't dispatch, which the watcher
  stopped recording when its accuracy work narrowed it to dispatched
  sessions, using the same classes it already applies to dispatched ones.
- The watcher running when there is a session to tell about, including on a
  host with no dispatched session at all.

**Out:**

- Approving, answering or dismissing anything, ever. The alert only tells.
- Getting a stuck session moving by stopping and waking it; that's the
  watcher's existing acting path, which stays limited to dispatched auto
  sessions on an armed host.
- Resuming sessions that stopped, and any other action on a session.
- Sessions that are idle, working, finished or gone, and sessions the
  watcher reads as can't tell: none of them produces an alert.
- Answering from the alert itself (reply-to-approve, buttons that act).
- Creating the accounts or credentials a route needs. A route that needs
  one nobody holds yet is named as a dependency, not set up here.
- Alerting about sessions on other hosts; each host's watcher covers its
  own sessions.
