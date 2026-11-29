---
schema: brief/v1
status: Accepted
problem: |
  Once niwa dispatches a background session, nothing deterministic watches it.
  A session stopped on a prompt, a limit or a dead process is noticed only where
  a coordinator was told to look and a script exists, and no reader of the
  runner's state today says reliably which sessions are stopped and why.
outcome: |
  On any host with only niwa installed, one watcher per host runs for as long
  as dispatched sessions exist and keeps a record a person can read of every
  pass: what each session looked like, the class it got, and what the watcher
  would have done. It acts on no session and never keeps a unit from removal.
motivating_context: |
  A worker on a host with no watch script sat on a permission prompt for about
  twelve hours while three messages queued behind it. Later work will get stuck
  sessions moving, but acting on a wrong class stops or wakes a healthy
  session, so the classification has to be observed and judged first.
---

# BRIEF: session-watcher

## Status

Accepted

## Problem Statement

niwa launches every background agent session in a workspace and then stops
paying attention to it. When a session stops, whether on a permission prompt,
a question dialog, a usage limit, a failed request, a crash or a deliberate
stop, nothing in niwa notices. What catches a stalled session today is a
shell loop that a coordinator was told to start in its brief, on a host where
that script happens to exist, waking the coordinator's model every time it
looks. Where the brief says nothing or the script is missing, a stall goes
unseen: one worker sat on a prompt for about twelve hours while three
messages from its coordinator waited unread behind it.

The fix the larger effort aims at is for niwa to get stuck sessions moving
again on its own. That can't start with acting. A program that stops, wakes
or messages a session on a wrong reading does real harm: it cuts off a
healthy turn, resumes a session someone stopped on purpose, or treats a live
idle worker as finished. And the runner's state is hard to read. No single
source tells a stuck session from a healthy one; each kind of stop looks
healthy somewhere. The session listing shows a standing dialog but calls a
session that ended its turn waiting on a person "idle". The job state file
lags turn boundaries and is written by a classifier over the agent's last
message. A usage limit shows only in the transcript's tail. A deliberate stop
and an idle retirement differ only in the daemon log. An unreadable listing
has already been misread as "stopped" and turned a live worker into a
finished one. niwa's one existing reader of this state reads a single file
and calls every blocked session "awaiting input".

So there are three gaps. Nothing runs on every host to look at all. Nothing
classifies what it sees in a way anyone has checked against what the session
did next. And nothing records the reading where a person, or the later work
that will act on it, can judge whether it was right.

## User Outcome

A person running dispatched workers on any host, with nothing installed
beyond niwa, finds a watcher already running whenever there is a dispatched
session to watch, and gone when the last one ends. There's one per host,
shared by every session dispatched there. If it dies, the next niwa command
of any kind says so and starts it again. Nobody sets up a timer or a service.

That person, or a reviewer, can open one host-level record and read, pass by
pass, what each dispatched session looked like, the class the watcher gave
it, and what the watcher would have done about it. A session the watcher
can't read clearly is recorded as "can't tell", never guessed into a
stronger class. A session is called finished or gone only when nothing is
still working in its tree, by the same test niwa's removal uses.

The watcher changes nothing. It stops, wakes, resumes and sends nothing, and
its process and record never stand in the way of niwa removing a finished
unit. Whoever later designs the milestones that do act can read the record,
plant known cases, and decide from evidence whether the classes are good
enough to act on, host by host.

## User Journeys

### A fresh host gets a watcher without setup

An operator installs niwa on a new machine and dispatches one worker. Within
a few minutes they see a watcher listed as running and its first pass in the
record. When that worker's session ends, the watcher ends too. They never
ran an install step or edited a service file.

### Many dispatches share one watcher

The same operator dispatches five more workers, some at the same moment and
from two different workspaces on the host. They still see exactly one
watcher process, the same one as before, and all six sessions in its record.
They end five of the sessions and the watcher keeps running for the sixth.

### A dead watcher comes back on the next command

The watcher's process is killed while sessions still exist. The operator
runs an unrelated niwa command and sees it report that the watcher was
missing and start it again. No session goes unwatched for longer than the
gap between niwa commands.

### A reviewer plants known stops and reads the classes

A reviewer runs throwaway sessions into a permission prompt, a question
dialog, a clean finish and a killed process. In the record they find each
one under the right class, with the runner's version and the action the
watcher would have taken. In the runner's own history for those sessions
they find nothing the watcher stopped, woke or sent. They also stop a worker
while a test run it started is still going, and see it recorded as "can't
tell" or still working until the run ends, never finished. They make the
runner's listing unreadable for one pass and see every session recorded as
"can't tell" for that pass.

### The accuracy check gates the acting work

Once a host's record holds at least two hundred classified stops, the person
deciding whether niwa may start acting on that host reads it. They plant one
known case of each class the later decisions turn on and see every one
classed correctly. They check that fewer than one stop in a hundred was
reported wrong by a person, and no more than one in five is "can't tell".
Missing any of the three means that host doesn't pass.

### Removal isn't held up by the watcher

With the watcher running, an operator has niwa remove a finished unit. The
unit is removed, and nothing about the watcher's process or its record is
named as a reason to keep it.

## Scope Boundary

**In:**

- A watcher process niwa starts for itself, one per host, reused by every
  dispatched session on that host, that ends when the last session it
  watches is gone.
- The check, run by every niwa command, that notices the watcher is missing
  while dispatched sessions exist, says so, and starts it.
- A classifier that gives each dispatched session a class, including
  "can't tell", from what the runner exposes, and treats an unreadable
  listing as "can't tell" for every session in that pass.
- A host-level record of every pass, outside every instance, that a person
  can read: what was seen, the class, the runner version, and the action
  the watcher would have taken.
- Using removal's own finished-or-gone test, shared rather than copied, and
  making sure the watcher's process and record never keep a unit.
- Keeping the watcher's classes in step with the working states the koto
  status work derives, without either depending on the other.
- What a reviewer needs to run the accuracy check against a host's record.

**Out:**

- Acting on any session: getting one past a dialog, bringing a stopped one
  back, or waking an idle one. Each is later work that reads this record.
- Recording per-session facts: a session's mode, a reason it is waiting on
  purpose, or when a person was last active in it.
- Starting the watcher at login or after a reboot with no niwa command; a
  later milestone offers that as an opt-in setting.
- Any change to removal's keep rule or to the koto call underneath it.
- Retiring the coordinator watch scripts and the session-armed keep-alive.
- Sending alerts or notifications of any kind, and approving prompts or
  answering questions for a person.
- Knowing whether a person is attached to or looking at a session.
- Watching sessions on another host.

