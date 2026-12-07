---
schema: brief/v1
status: Accepted
problem: |
  The observer's record of sessions started with `niwa dispatch` can't be
  trusted: busy sessions read as waiting on a person, sessions dispatched
  before the observer started go unwatched, sessions niwa never started are
  recorded, and the observer can outlive every dispatched session.
outcome: |
  A person reading the observer's record, and later niwa itself, can take
  what it says about dispatched sessions at face value: a session flagged
  as waiting on a person really is, every live dispatched session is
  covered, nothing else is recorded, and the observer ends when its work does.
motivating_context: |
  The observer (`niwa observe run`) was built to show which dispatched
  sessions are stuck, so niwa can one day act on them. Running it on real
  hosts turned up false waits, missed sessions and an observer that never
  exits (issues #620, #660, #652, #616). Acting on a record with those faults
  would wake or retask sessions that were fine and miss the ones that weren't.
---

# BRIEF: session-watcher-accuracy

## Status

Accepted

This brief extends the session watcher feature described in
`docs/prds/PRD-session-watcher.md` and `docs/designs/DESIGN-session-watcher.md`.
It frames the accuracy work that has to land before anything acts on the
observer's record.

## Problem Statement

The observer exists so a person can find out, from one record, which of the
sessions they started with `niwa dispatch` are stuck and why. Today that
record is wrong often enough that nobody can act on it.

It reports busy sessions as waiting on a person. Claude Code's agent listing
sometimes says a session is at a permission prompt while the session is
running a tool call and its transcript is still growing. And the runner's job
state can stay "blocked" after a session asked a question inside its turn and
the question was refused, with no question or dialog left open. In both cases
the observer flags the session as waiting on a person when nobody is needed.

It misses dispatched sessions. The observer only watches a session that a
dispatch handed it at launch. A session dispatched before the observer first
ran, or while it was down, is never watched, even after the observer starts
again.

It records sessions niwa never started. Since the waiting-on-person record was
added, the observer writes a line for any Claude Code session on the host that
waits on a person, including a person's own interactive sessions. That widens
what the observer reads past the sessions niwa is responsible for, and it
mixes them into the record people use to judge dispatched work.

It can run forever. When the process listing it relies on can't be read (on
macOS, a `PATH` without `/usr/sbin` hides `lsof`), every session reads "can't
tell", no session is ever let go, and the observer never exits, long after the
last dispatched session was destroyed.

Each fault alone makes the record misleading. Together they mean a person
still has to check every session by hand, and any automation built on the
record would wake, retask or alert on the wrong sessions.

## User Outcome

A person who dispatches workers can open the observer's record and believe
it. When a dispatched session is flagged as waiting on a person, it really is
sitting on a prompt or an open question that needs them. When a session is
busy, it reads busy. Every live session they dispatched is in the record,
whether it was dispatched before the observer started, while it was down, or
after a reboot, because the next niwa command brings the observer back and it
picks them all up. Their own sessions, started outside `niwa dispatch`, never
appear. When the last dispatched session is gone, the observer goes too, even
on a host where it can't list processes.

That trust is what lets later work have niwa act on a stuck session from the
record, instead of a person confirming each one first.

## User Journeys

### Finding the worker that needs an answer

A developer has six dispatched workers running and wants to know which ones
are waiting on them. They run `niwa observe log` and filter for sessions
waiting on a person. The two it lists are the two sitting on a permission
prompt. The worker that is mid-way through a long test run, which Claude
Code's listing shows as a permission prompt, reads as working. The worker
whose in-turn question was refused, leaving the runner's job state blocked,
reads as working or idle, not as waiting on them.

### Coming back after the observer was down

A developer dispatched three workers with an older niwa, then upgraded; or the
observer was killed; or the host rebooted. They run any niwa command. The
observer starts, and its first passes record all three live dispatched
sessions, not only the ones dispatched after it came up. Nothing has to be
installed to start it at boot: the next niwa command or dispatch does it.

### Running their own sessions alongside

A developer keeps an interactive Claude Code session open in another terminal
and leaves it on a permission prompt over lunch. The observer, running for
their dispatched workers, writes nothing about that session. A review session
started by `niwa watch` is likewise left out. The record holds only sessions
started with `niwa dispatch`, whether the dispatch came from another session
or from a person at a shell.

### Tearing down on a host with no process listing

A developer on macOS dispatches from a minimal environment whose `PATH` lacks
`/usr/sbin`, then destroys the only instance. The observer can't take a
process listing, but it can still tell the dispatched session is gone, lets
it go, and exits after its next pass. The next dispatch starts a fresh one.

## Scope Boundary

**In scope:**

- Not flagging a dispatched session as waiting on a person when the listing
  says permission prompt but the session is working (a tool call in progress,
  its transcript advancing).
- Not flagging a dispatched session as waiting on a person when the runner's
  job state reads blocked but no question or permission dialog is pending.
- Watching every live session started with `niwa dispatch`, including ones
  dispatched before the observer started or while it was down (the first item
  of issue #620).
- Limiting what the observer records to sessions started with `niwa dispatch`,
  narrowing the every-session waiting-on-person record added in #649, and
  saying so in the session-watcher PRD, design and guide.
- Ending the observer once no dispatched session is left, even when the
  process listing can't be read (#660).
- Making the session-watcher documents say what the observer already does,
  so they record which of its planned steps have landed.
- Showing that each of the two false-wait cases is now read correctly.

**Out of scope:**

- Acting on a session in any way: retasking, resuming, waking, messaging or
  alerting. The observer stays observe-only; acting on stuck sessions is later
  work this feature prepares for.
- Running the observer on a host with no dispatched session, or starting it at
  boot. The next dispatch or niwa command restarts it (#652 is settled this
  way, not by a host service).
- Sessions started by `niwa watch`, a person's own sessions, and any other
  session niwa didn't dispatch.
- Any change to `niwa watch`.
- A class or rule for sessions that sit idle with open work and nothing armed
  to wake them. That case is parked.
- The per-host accuracy run of 200 stops (step 8 of the session-watcher plan),
  which needs this work released first.
- Viewing the record across hosts (#694).
- The other follow-ups in #620 (a status view of the observer, a stricter
  guard on what the observer's code may use, and odd formatting in the
  runner's waiting reason), the planted case for a process that dies mid-turn
  (#650), and the record growing past its size bound (#651).
