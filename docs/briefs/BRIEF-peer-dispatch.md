---
schema: brief/v1
status: Accepted
problem: |
  Every session niwa dispatches becomes the child of the session that ran the
  dispatch. Work that stands on its own still reports to, waits on and takes
  direction from its launcher, and loses authority whenever that session does.
outcome: |
  A session can start another session that has no parent. The new session reports to the person, takes its questions to the person, and takes no direction from the session that launched it.
  The launching agent decides which kind fits: a child when it will manage the work, parentless when the work stands on its own. It follows what the person said, uses judgment when they didn't say, and asks when it's unclear.
  At launch, the new session can't be given more than the launching session may give.
  After that, its authority is its own, and the person can add or remove grants as with any other session.
motivating_context: |
  niwa's authority block names each dispatched session's parent as its
  escalation target, and the rest of the parent rule in niwa draft PR #827
  builds on that line. The records have to be able to say "launched by"
  without saying "reports to", and without tying the new session's authority
  to its launcher for good.
---

# BRIEF: Parentless dispatch

## Status

Accepted

## Problem Statement

A dispatched session sometimes starts work that it isn't going to manage. A
person working in one session says "start a manager for the release lane", or
a session finds work that belongs to nobody in its own lane and starts it
elsewhere. Once it's running, the session that typed the command has no
further part in it: the person wants its reports and its questions.

niwa can't express that today. Every dispatch records the launching session
as the new session's parent, and that one link means two things at once. It
makes the launcher the new session's director: `niwa authority check` names
the launcher as the seat a step goes to, the launcher may change the new
session's mode and authority, clear its wait, stop it and retire it, the new
session's workflow questions go to the launcher, and the session watcher
treats the new session as an orphan when the launcher goes away. It also ties
the new session's authority to the launcher's for as long as it runs: every
read of the new session's grant reads the launcher's again, so taking an
authority from the launcher takes it from the new session, and a person can't
give the new session a grant the launcher lacks.

For work that stands on its own both are wrong after launch. The launcher
ends up answering questions it doesn't own, holding steps that should reach
the person, and able to stop or reshape work it only started. A change the
person makes to the launcher silently changes a session that has nothing to do
with it. The authority block makes this sharper: it tells each session, from
niwa's record and nothing in the brief, that its parent is its escalation
target and its director. A line in the brief saying "report to the person"
can't override that, by design.

Not recording the launcher at all isn't an answer either. The launch is the
moment authority is handed over, and a session that could start work without
that check would be handing out more than it may give. It would also leave no
trace of where the new session came from.

## User Outcome

A session can start another session that has no parent. The new session
reports to the person, takes its questions to the person, and takes no
direction from the session that launched it. The launching agent decides
which kind fits: a child when it will manage the work, parentless when the
work stands on its own. It follows what the person said, uses judgment when
they didn't say, and asks when it's unclear. At launch, the new session can't
be given more than the launching session may give. After that, its authority
is its own, and the person can add or remove grants as with any other
session.

## User Journeys

### A person asks for a manager that answers to them

**User:** a person working in a dispatched session who wants a second lane
run by its own manager.

**Trigger:** the person tells the session "start a manager for this other
roadmap; it reports to me, not to you".

**Outcome shape:** the person said which kind, so the session starts the
manager parentless. The manager's authority check names a person as its
supervising seat and no dispatcher; its questions reach the person's pending
list; the launching session can't change, stop or retire it. At launch the
manager is given nothing the launching session couldn't give.

### A person asks for work the session will manage

**User:** a person working with a coordinator session that runs a lane.

**Trigger:** the person says "get someone on that failing test".

**Outcome shape:** the person asked for it, but the work belongs to the
coordinator's lane: the coordinator will read the result and act on it. It
starts a child, and nothing changes from today. The coordinator is the
child's dispatcher seat, receives its questions, and may change it and retire
it.

### The agent can't tell which kind fits

**User:** an agent following the `/dispatch` skill.

**Trigger:** it's asked to start a piece of work, and neither what was said
nor the work itself settles whether it will manage the result.

**Outcome shape:** the agent asks, once, before it dispatches. When the work
makes the answer plain it doesn't ask.

### The person changes authority after launch

**User:** a person with a launching session and a parentless session it
started, both running.

**Trigger:** the person takes `merge-pr` from the launching session, and
later wants the parentless session to hold `close-issue`, which the launching
session never had.

**Outcome shape:** taking `merge-pr` from the launcher leaves the parentless
session's `merge-pr` where it is. The person adds `close-issue` to the
parentless session with `niwa authority change`, and takes `merge-pr` from it
the same way if they want it gone there too. A child of the launcher started
beside it loses `merge-pr` with the launcher, as today.

### An agent mistypes the new flag

**User:** an agent following the `/dispatch` skill.

**Trigger:** it passes a misspelled or malformed form of the new flag to
`niwa dispatch --json`.

**Outcome shape:** the command fails with a usage error naming the flag,
before any policy load or launch, and nothing is started.

## Scope Boundary

**In:**

- A way to start a session with no parent, and how niwa's records mark one
  while still recording which session launched it.
- The check at launch: the new session is given no more than its launcher may
  give, which includes what the launcher may pass on without holding.
- What bounds the new session after launch: the workspace's grant ceiling,
  the root share and its own role as configured now, as for a session a
  person dispatched, and no longer its launcher.
- The places that read the launch link as "reports to" (the seat a reserved
  step goes to, the set of sessions a launcher may change, wait on, stop or
  retire, where a session's workflow questions go, what its authority block
  says, and what the session watcher does when a launcher goes away) leaving a
  parentless session alone.
- A mark in the records, written on every new dispatch, that no later rewrite
  drops. A mark niwa can't read makes the session read as parentless, so the
  fault shows; records with no mark, from sessions running now, read as a
  child.
- Which session is the launcher: the calling session, which niwa identifies
  itself wherever it runs, the workspace root included. A dispatch from inside
  a session makes a child by default, `--no-parent` makes it parentless, and
  a dispatch from outside any session makes a parentless one. `--parent-from`
  is removed.
- The dispatch skill's guidance on judging which kind fits, and on choosing a
  dispatch profile (niwa#601).
- Reporting a mistyped dispatch option as a usage error, before the
  workspace's authority policy is read (niwa#876).
- The amendments niwa draft PR #827's documents need for a parentless
  session, proposed here and landed by that work's holder.

**Out:**

- Any change to how child sessions are capped. A child keeps following its
  dispatcher's authority on every read.
- The command that changes a running session's authority. It exists
  (`niwa authority change`); this feature decides only how it treats a
  parentless session.
- Who may give a session the right to pass on an authority it doesn't hold.
  That exists too, with one addition here: a launcher may give a parentless
  session, at launch, the right for an authority it holds or may itself pass
  on, which a successor needs, and that session may do the same down a line
  of successors. Whether a session may give the right to a child is left to
  whatever the simplest build gives.
- A role-level or workspace-level switch restricting who may start
  parentless sessions. Any session allowed to dispatch may start one, with no
  restricting setting for now.
- Editing niwa draft PR #827 itself.
- Turning a running child into a parentless session or back, and a session
  started from inside another with no launcher recorded. A command that binds
  a session to a parent is future work, not scoped here.
- Anything kept only so an older niwa or older records keep working, apart
  from reading records with no mark as a child. The work is before general
  availability and builds forward.

## Downstream Artifacts

- `docs/prds/PRD-peer-dispatch.md`: the requirements for parentless dispatch.
  The open framing details (the flag's name, how the record marks a parentless
  session, what `niwa authority check` prints for one, and whether koto
  changes) are settled there and in the design.
