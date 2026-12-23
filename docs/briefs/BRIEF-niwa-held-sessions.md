---
schema: brief/v1
status: Accepted
problem: |
  A person can stop a niwa session and carry on with it in another program that
  hosts Claude Code. niwa doesn't notice. It keeps treating the session as
  stopped, so it can delete the folder that program is working in, or start a
  second copy of the conversation beside it.
outcome: |
  A person can open a stopped niwa session elsewhere and trust niwa to leave it
  and its files alone for as long as it's open there. niwa says who has it, and
  once the other program lets go the session works in niwa as it did before.
motivating_context: |
  A hand check on macOS in December 2026 stopped a niwa session and opened it in
  another program that hosts Claude Code. niwa's listing showed nothing about
  it, and asking niwa to hand the session a task made Claude Code start a copy,
  which niwa then removed. Whether a removal would have taken the folder wasn't
  tried, but nothing in niwa was found that looks for this case by name.
---

# BRIEF: Held Sessions

## Status

Accepted

The brief stops at the problem, the outcome and the boundary. What niwa reads
to see that another program has a session, the word it prints for it, and what
force does to a process niwa didn't start are left to the documents below.

## Problem Statement

niwa starts Claude Code sessions in the background, each in its own folder with
its own clones. A person often wants to pick one up by hand: stop it, then open
the same conversation in Claude Desktop or another program that hosts Claude
Code. Claude Code allows this once the session is stopped, and the conversation
continues in the same folder with its history. For as long as that program has
the session open, this document calls the session held.

From niwa's side nothing has changed. The session it started is stopped, and a
stopped session is one niwa may clean up. Removal passes run without anyone
asking for them, including one before each new launch in the workspace. So a
person can be typing in a session while an unrelated launch decides that the
folder under it is finished with. niwa has checks that keep a folder holding unpushed work or a
running process, but none of them knows about this case, so whether the folder
survives depends on where the other program happens to be working and on what it
has changed.

Deleting files is the worst case, not the only one. When niwa hands the session
a new task or tells it about a changed grant, it tries to wake a conversation
that's already open somewhere else, and Claude Code answers by starting a copy.
niwa's background passes can make the same attempt with nobody watching. And a
person who asks niwa about the session is told it's stopped, with a last
activity time that doesn't move while they work, so the one place they'd look
for the truth misleads them.

Guessing makes it worse. If niwa can't read what it needs to
tell whether a session is open elsewhere, "nobody has it" is the dangerous
guess, because a wrong guess deletes work.

## User Outcome

A person who stops a niwa session and opens it in another program can work there
for an hour or a week without thinking about niwa. The folder stays, and so does
any worktree niwa made for the session. No second copy of the conversation
appears. If they or a colleague look at the session in niwa, they see that
another program has it and what niwa knows about that program.

When they ask niwa for something it won't do while the session is open
elsewhere, the answer names what's in the way and how to get past it. When niwa
can't tell, it says so and leaves everything in place. Once they close the
session in the other program, they can hand it a task, resume it or let it be
cleaned up as if it had never left.

## User Journeys

### Carrying on by hand while the workspace keeps launching

A developer stops a session that has gone as far as it can alone and opens it in
Claude Desktop to finish the work by conversation. While they type, a colleague's
script launches three new sessions in the same workspace, and each launch clears
out finished ones first. The finished ones go. The developer's folder is still
there, with its uncommitted changes, and they never learn that a cleanup ran.

### Finding out why a session won't take a task

A coordinator hands a stopped session its next task and is refused. The refusal
says another program has the session open, gives what niwa can see of it, and
says what would let the task through. The coordinator asks the person to close
it, sends the task again, and the session wakes in place with its full history,
including what was said in the other program.

### Clearing up on purpose

An operator wants a session's folder gone and asks niwa to remove it. niwa
declines because the session is open elsewhere. The operator reads who has it,
decides the work isn't needed, and uses the way past that the refusal named. The
folder goes only once no program is running in it.

### Meeting a machine niwa can't read

An operator runs a cleanup on a machine whose Claude Code keeps its records in a
form this niwa doesn't know. niwa can't say whether some stopped sessions are
open elsewhere. It lists them as undecided with the reason, removes none of
them, and still removes the ones it can be sure about.

### Waiting on something that arrives during the hold

A session was stopped while waiting for a review. Its owner opens it in another
program, and the review lands. niwa doesn't wake a second copy to deliver the
news. After the owner closes the session, the wait is still there to be met, and
niwa's usual pass wakes the session with it.

## Scope Boundary

### In

- Telling that a session niwa started is now open in another program on the same
  machine, on macOS and Linux, and saying when that can't be told.
- What niwa shows for such a session, to people and to programs reading its
  output.
- Every way niwa can remove a session's folder or worktree, asked for or not.
- Every way niwa can start, stop, wake or message a session, asked for or not.
- What a person can force, and what force will never do.
- The session's return to ordinary use after the other program lets go.

### Out

- Sessions another program started fresh. niwa has no folder of its own to
  protect there, and adopting them is separate work.
- Asking the other program anything, such as whether its user is finished. This
  feature only observes.
- Letting a program announce ahead of time that it's taking a session. Later
  work adds that, and what programs read from this feature has to leave room for
  it.
- Moving a session from one program to another on niwa's initiative.
- Sessions open on a different machine, which niwa can't see.
- Agents other than Claude Code, whose sessions haven't been seen changing hands
  this way.
