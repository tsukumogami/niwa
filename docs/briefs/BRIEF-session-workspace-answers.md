---
schema: brief/v1
status: Accepted
problem: |
  niwa's session watcher decides alone whether a dispatched session standing on
  a dialog is waiting on purpose, from records only niwa keeps. A workspace
  whose own tools know better has no way to say so, and the questions niwa asks
  before it acts aren't written down anywhere another tool could build against.
outcome: |
  A workspace owner points any of niwa's questions about a session at their own
  command and sees niwa act on its answers, while a workspace with nothing
  configured behaves exactly as it does today and a command that breaks only
  ever leaves a session alone.
motivating_context: |
  The watcher now gets an auto session moving when it stands on a permission
  prompt or a question with nobody there to answer it. Its rule reads three
  facts niwa records itself: the session's mode, its wait record and when a
  person was last active. Workspaces that run their own workflow engine track
  some of the same things (which question a session has open to a person,
  which mode a person chose) and today must copy them into niwa by hand or
  watch niwa disagree with them.
---

# BRIEF: session-workspace-answers

## Status

Accepted

The framing for the per-workspace answers to niwa's questions about a
session. The PRD settles the questions' names, the request and answer
format, the time limits, and whether an installed plugin may declare an
answering command.

## Problem Statement

Before niwa's session watcher gets a stuck dispatched session moving, it asks
itself a small set of questions about that session: is it in auto mode, should
the dialog it stands on be left standing, and if it was left standing for a
reason, has that reason gone? niwa answers every one of them from its own
records: the mode `niwa mode set` recorded, the wait record `niwa wait set`
wrote, and the last time a person typed in the session.

That works when niwa is the only thing that knows about the session. It stops
working when the workspace runs other tools that know more. A workflow engine
can hold a session's open question to a person, or a person's choice of mode,
in its own store. niwa can't see either one, so it can get a session moving
past the very question the engine is waiting on a person to answer, or it can
leave a session standing long after the engine knows the wait is over. The
only workaround is for someone to copy the engine's state into niwa's records
by hand, every time it changes.

Two things make this harder than adding a config key. First, the questions
themselves are implicit. They live in niwa's decision code, so a tool author
who wants to answer them has to read that code to learn what is asked, when,
and what an answer may say. Second, the watcher acts on sessions with nobody
watching. An outside answer that is slow, wrong or missing can't be allowed to
push a session forward that niwa alone would have left standing, and it can't
be allowed to approve or answer a dialog for anyone.

## User Outcome

A workspace owner who runs their own tools beside niwa can point any of niwa's
questions about a session at a command those tools provide, in the workspace's
configuration, and watch niwa's decisions follow the command's answers. When
the command says a session's dialog should be left standing, niwa leaves that
dialog standing and its decision record names the command and the reason. When
the command later says the reason has gone, niwa gets the session moving on its
next pass. When the command fails, hangs or can't decide, the session is left
alone and the record says why.

A workspace owner who configures nothing sees no change at all.

A tool author can write a command that answers niwa's questions from a written
contract alone, without reading niwa's code, and see niwa accept it.

## User Journeys

### A workspace owner connects their workflow engine

A workspace owner runs a workflow engine that records when a session has a
question open to a person. They see niwa's watcher about to dismiss a question
dialog the engine is waiting on. They add a command to the workspace's
configuration that asks the engine whether the session has that question
open. On the next pass the watcher leaves the dialog standing, and the decision
record names their command and the engine's reason. When a person answers the
question in the engine, the command reports the reason gone and the watcher
gets the session moving.

### A tool author builds an answering command

A tool author is asked to make their tool answer niwa's questions. They open
niwa's written contract, see each question's name, what niwa sends, what it
accepts back and how long it waits, and write a small command from that alone.
They point a test workspace at it, dispatch a session that stops on a dialog,
and see niwa's record show the answer their command gave.

### A reviewer checks that a broken command is safe

A reviewer is about to turn the setting on in a workspace other people share,
and wants to know what a broken command does before it can strand anyone's
session. They configure a command for one question and then break it three
ways: it exits with an error, it hangs past its timeout, and it answers that it
can't decide. Each time the session it was asked about is left standing, and
the record names the command and which of the three happened. A permission
prompt the same session raises later, which the command wasn't asked to hold,
still gets moving.

### An owner with no configuration upgrades niwa

A workspace owner who has never heard of this feature upgrades niwa. Their
sessions are handled exactly as before: the same sessions are left standing
for the same reasons, and the same ones get moving.

## Scope Boundary

**IN:**

- A fixed, named set of questions niwa asks about a dispatched session
  standing on a dialog: its mode, whether that dialog should be left standing
  and for what reason, and whether a recorded reason has gone.
- niwa's own answer to each, which is what it answers today.
- A per-workspace setting that points any one of those questions at a command,
  with a time limit.
- The rule that a command which fails, times out or can't decide leaves the
  session alone, recorded as such.
- A written contract for the questions and their answers that a tool author
  can implement from alone.
- The decision record naming which command answered and with what reason.

**OUT:**

- An installed plugin declaring its own answering command. Only the
  workspace's configuration can point a question at a command; the PRD
  records why.
- Making the mode a record of the workflow engine, and the engine's own reads
  of it. That is separate work which answers these questions; this feature
  only gives it somewhere to plug in.
- Telling a person that a dialog was left standing. Alerting belongs to its own
  feature.
- A command answering or approving a dialog, or making niwa do so. A command
  can only make niwa leave a session alone or confirm that a reason to leave it
  has gone.
- Changing who may act on a session. niwa's authority check, the attempt and
  rate limits, the person-activity window and the armed-host gate stay as they
  are, and no answer bypasses them.
- Questions about sessions not standing on a dialog, such as idle sessions or
  sessions stopped for other reasons.
