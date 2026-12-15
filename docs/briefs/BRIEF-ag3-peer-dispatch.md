---
schema: brief/v1
status: Accepted
problem: |
  Every session niwa dispatches becomes the child of the session that ran the
  dispatch, so work a person asks a session to start on the person's behalf
  ends up reporting to, waiting on and taking direction from that session,
  and the authority text planned for every dispatched session would say so.
outcome: |
  A session its person asks to start work that isn't its own starts it as a
  peer: the new session reports to the person and asks the person, takes no
  direction from the session that launched it, and still can't hold more
  than that session holds, at launch or later.
motivating_context: |
  niwa draft PR #827 plans an authority block that names each dispatched
  session's parent as its escalation target. Before that ships, the parent
  link has to be able to say "launched by" without saying "reports to".
---

# BRIEF: Peer dispatch

## Status

Accepted

## Problem Statement

A dispatched session sometimes starts work for its person rather than for
itself. A person working in one session says "start a manager for the
release lane" or "kick off a review of that other repository for me", and the
session runs `niwa dispatch`. The work it starts is the person's: the person
wants its reports and its questions, and the session that typed the command
has no further part in it.

niwa can't express that today. Every dispatch records the launching session
as the new session's parent, and that one link means two things at once. It
caps the new session: a dispatch never gives its child more than the
dispatcher holds, and narrowing the dispatcher later narrows the child. It
also makes the launcher the new session's director. `niwa authority check`
names the launcher as the dispatcher seat a step goes to, the launcher may
change the new session's mode, clear its wait and retire it, the new
session's workflow questions go to the launcher, and the session watcher
treats the new session as an orphan when the launcher goes away.

For person-owned work the first meaning is right and the rest are wrong. The
launcher ends up answering questions it doesn't own, holding steps that
should reach the person, and able to stop or reshape work it was only asked
to start. The planned authority block in niwa draft PR #827 would make this
worse: it tells each session, from niwa's record and nothing in the brief,
that its parent is its escalation target. A line in the brief saying
"report to the person" can't override that, by design.

Dropping the parent link isn't an answer. The link is what caps the new
session, and a session that could start work with no recorded launcher would
be the first way to shed a dispatcher's limits and keep authority.

## User Outcome

A person who asks a session to start work on their behalf gets a session that
answers to them. Its questions land on the person's pending list, its
`niwa authority check` names a person as the seat a reserved step goes to,
and the launching session can't change its mode, clear its wait, retire it or
change its authority. The person can still see in `niwa lineage show` which
session launched it.

The safety model doesn't move. The new session holds no more than its
launcher does at launch, and when the launcher's authority later narrows, the
new session's narrows with it. An older niwa reading the new session's record
treats it as an ordinary child, which is the narrower reading.

An agent using the `/dispatch` skill knows which kind to start: a child for
work it will direct and read the result of, a peer for work its person asked
it to start that isn't its own.

## User Journeys

### A session starts a manager for its person

**User:** a person working in a dispatched session who wants a second lane
run by its own manager.

**Trigger:** the person tells the session "start a manager for this other
roadmap; it reports to me, not to you".

**Outcome shape:** the session starts the manager as a peer. The manager's
authority check names a person as its supervising seat and no dispatcher;
its questions reach the person's pending list; the launching session can't
retire it. The manager holds no authority its launcher lacks.

### A session starts a unit it will direct

**User:** a coordinator session running a lane.

**Trigger:** the coordinator dispatches a worker for one issue.

**Outcome shape:** nothing changes from today. The worker is a child: the
coordinator is its dispatcher seat, receives its questions, and may set its
mode, clear its wait and retire it.

### The launcher's authority narrows after a peer is running

**User:** a person who removes `merge-pr` from the role a launching session
runs under.

**Trigger:** the workspace config changes while a peer started by that
session is running.

**Outcome shape:** the peer's next `niwa authority check --point merge-pr`
reports the authority no longer held, exactly as a child's would.

### An agent mistypes the new flag

**User:** an agent following the `/dispatch` skill.

**Trigger:** it passes a misspelled or malformed peer flag to
`niwa dispatch --json`.

**Outcome shape:** the command fails with a usage error naming the flag,
before any policy load or launch, and nothing is started.

## Scope Boundary

**In:**

- A way to start a session as a peer, and how niwa's records mark one while
  still recording which session launched it.
- The places that read the launch link as "reports to" (the seat a reserved
  step goes to, the set of sessions a launcher may reconfigure, wait on or
  retire, where a worker's workflow questions go, and what the session
  watcher does when a launcher goes away) leaving a peer alone, while the cap
  keeps following the link.
- How a session's authority record grows so that several features can add to
  it, a later rewrite never drops what another feature added, and an older
  niwa reads a newer record as holding less.
- The dispatch skill's guidance on when to start a peer versus a child, and on
  choosing a dispatch profile (niwa#601).
- Reporting a mistyped dispatch option as a usage error, before the
  workspace's authority policy is read (niwa#876).
- What shirabe's worker dispatch does when the host's niwa can't start a peer.
- The amendments niwa draft PR #827's requirements and plan need for the peer
  case, proposed here and landed by that work's holder.

**Out:**

- Changing a running session's authority after launch. A later feature adds
  it; this one only leaves room for it and keeps a launcher from using it on
  a peer.
- Letting a session pass on an authority it doesn't hold.
- A role-level or workspace-level switch restricting who may start peers. Any
  session allowed to dispatch may start one; a switch can follow if it's
  misused.
- Editing niwa draft PR #827 itself.
- A session shedding its launcher altogether, or a peer with no recorded
  launcher.

## Downstream Artifacts

- `docs/prds/PRD-ag3-peer-dispatch.md`: the requirements for peer dispatch.
  The open framing details (the flag's name, how the record marks a peer,
  what `niwa authority check` prints for one, whether koto changes, and what
  shirabe's worker dispatch does on an older niwa) are settled there and in
  the design.
