---
schema: brief/v1
status: Accepted
problem: |
  A program that drives sessions through niwa has to read text written for
  people to learn what happened, and several things it needs to do (stop one
  session, see every session on the host, clean up one session) have no way in
  at all. Every such program ends up matching on wording that can change.
outcome: |
  A program starts, follows up, resumes, stops, lists, checks and cleans up
  sessions through niwa, and reads every answer, refusals included, as data in
  one versioned form, so niwa's human wording can change without breaking it.
---

# BRIEF: Program-readable session results

## Status

Accepted

## Problem Statement

niwa's session commands were written for a person at a terminal. When a person
dispatches a worker, the command prints a few lines saying which instance it
made and how to get back into the session; when they hand that worker a
follow-up or bring it back after its instance is gone, the answer is again a
few lines of prose. That works for a person, who reads the lines and knows what
to do next. It doesn't work for a program sitting in front of niwa, such as a
desktop app that shows a person their sessions, an editor extension, or a
script that runs a batch of workers overnight.

Such a program has to pull the session's identity out of sentences meant for
people. It has to guess whether a failure was "that session doesn't exist" or
"that session is busy" from the wording of an error, and the wording isn't a
promise: it's improved whenever someone makes it clearer for people, which is
exactly when a program that matched on it breaks. Some commands already offer
machine-readable output, but they don't agree on a shape: the reap verdicts and
the lineage and authority reads carry a version marker, while the instance
listing and the worktree listing are bare lists, so a program can't tell which
shape it is reading or when it changed.

Other things a program needs have no way in at all. There is no way to stop one
running session and leave the others alone; niwa stops a worker internally when
it hands it a follow-up, but nothing lets a caller ask for just the stop. A
listing of sessions covers one workspace, so a program that shows everything on
the host has to find every workspace itself and ask each one. There is no
listing of the workspaces niwa knows on the machine, no way to ask whether a
folder holds a valid workspace, and no way to clean up one named session's
instance and its records on request: the existing cleanup only reclaims an
instance once its session has already been deleted.

The result is that anyone building on niwa either reimplements parts of it,
reading its stores and the agent's files directly, or ships an integration that
breaks on the next release.

## User Outcome

A developer building a program on top of niwa can drive the whole life of a
session through niwa's own commands: start it, send it a follow-up, bring it
back, stop it, list it alongside every other session on the host, and clean it
up when it's done. Each answer comes back as data the program can parse, in a
single form that says which version of itself it is, so the program knows what
it's reading and can tell when that changes.

When something goes wrong, the program gets a refusal it can branch on rather
than a sentence it has to interpret: what was asked for, why niwa said no, and
a non-zero exit. A session or folder that doesn't exist is answered the same
way everywhere.

People using niwa at a terminal see no difference. The text they read today
stays as it is, and a program only gets the parseable form when it asks for it.
The developer building on niwa stops tracking niwa's wording, and the person
using their program sees a front end that keeps working across niwa releases.

## User Journeys

### A desktop front end starts and follows up a session

A developer is building a desktop app where a person picks a workspace, types a
task and watches the session run. When the person clicks start, the app asks
niwa to dispatch the task and reads back the new session's identity: which
instance it landed in and the identifiers that name the session later. When the
person types a follow-up, the app hands it to that same session through niwa
and reads back a result naming the session it reached. When a session has lost
its instance, the app brings it back the same way. At no point does the app
read a sentence to find out what happened.

### An editor extension shows every session on the host and stops one

A developer maintains an editor extension with a panel listing the sessions on
the machine. The panel asks niwa for every session across every workspace it
knows, each tagged with its workspace, and for the list of workspaces with their
paths and how many repositories and instances each holds. When the person
clicks stop on one session, the extension asks niwa to stop that session alone,
and the others keep running.

### A script checks a folder and cleans up after a finished session

A developer has a script that prepares work in a folder and later tidies up.
Before acting, it asks niwa whether the folder holds a valid workspace and gets
a parseable yes, or a parseable refusal naming the folder with a non-zero exit.
When a session's work is merged, the script asks niwa to clean up that one
session: its instance and its session record go, every other session is
untouched, and the script reads back what was removed and what was kept.

### A program asks about something that isn't there

Any of these programs, holding a stale identifier after a person deleted a
session by hand, asks niwa to stop, follow up or clean up that session. niwa
answers with a parseable refusal naming the session it couldn't find and exits
non-zero, the same way for every request, so the program can mark the entry gone
instead of showing a person an error it doesn't understand.

## Scope Boundary

**In scope:**

- A parseable result, carrying the session's identity, when a program starts a
  session, sends it a follow-up, or brings it back.
- Stopping one named session while leaving every other session running.
- Listing the sessions on a host across every workspace niwa knows, each
  tagged with its workspace.
- Listing the workspaces niwa knows on the machine, with each one's location
  and its repository and instance counts.
- Checking whether a folder holds a valid workspace, with a parseable answer
  either way.
- Cleaning up one named session's instance and its session record on request,
  with a parseable account of what was removed and what was kept.
- A parseable refusal, naming what was asked for, with a non-zero exit, for a
  session or folder that doesn't exist.
- One versioned output form shared by every parseable result above, with named
  room for the two later additions listed under out of scope.

**Out of scope:**

- A per-session facts read (what state a session is in, what it's waiting on,
  since when, why it stopped, and any mode set from outside). The output form
  leaves room for it; this feature doesn't build it.
- Step-by-step progress while niwa makes a workspace, per repository with
  retries. The output form leaves room for it; this feature doesn't build it.
- Changing where niwa learns which sessions exist; the listing reads the same
  session records niwa reads today.
- Any change to what a dispatched session runs or how it is launched; the work
  changes what niwa reports, not what it starts.
- Any change to the text people read at a terminal, and any break in the
  machine-readable listings other programs already parse.
- Treating a follow-up niwa sends as a person's activity in the session; niwa
  keeps counting it as niwa's own.
