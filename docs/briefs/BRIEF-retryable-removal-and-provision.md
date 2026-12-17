---
schema: brief/v1
status: Accepted
problem: |
  When a niwa removal or provision stops partway, what it leaves behind is
  not something niwa can name or finish. The directory isn't listed as what
  it is, the same keep rules may not apply on a retry, and the session's
  record can outlive the directory it described.
outcome: |
  A developer whose removal or provision stopped partway sees the leftover
  in `niwa list` as half-removed or half-made. Running removal again
  finishes it under the same keep rules, and the session's record goes when
  the directory does.
motivating_context: |
  Removal now refuses to lose unpushed work, from every route, and that
  makes a half-finished removal more likely to matter: the rules are strict,
  the steps are several, and a failure between two of them is an ordinary
  event. The three-way removal answer (removed, kept because something holds
  it, kept because a check couldn't run) is being delivered separately; this
  feature settles the order of the steps and the markers so that answer has
  an accurate state to describe after a stop.
---

## Status

Accepted

Framing for making a stopped removal or provision something niwa lists,
names and can finish. It stops at the problem, the outcome, the journeys and
the boundary. The wording and JSON of the removal answer belong to the
separate work that defines its three kinds, so this brief refers to those
kinds and doesn't define any.

## Problem Statement

niwa removes an instance in several steps: it runs the instance's removal
hooks, takes down the clones and files, drops the marker that makes the
directory an instance, and forgets the sessions that lived in it. Any of
those steps can fail or be interrupted. A provision has the mirror problem:
it creates the directory, clones the repositories and writes the marker in
some order, and a kill between two of them leaves a directory that is
partly built.

What a developer finds afterwards depends on where the stop landed. If the
marker is already gone, `niwa list` no longer shows the directory at all,
yet clones, and any unpushed work in them, are still on disk. If the marker
is still there, the directory looks like a working instance although part
of it has been deleted. Re-running the command may or may not apply the same
keep rules, because the code that decides whether an instance can go reads
the state the first attempt left behind. A session's record can be left
pointing at a directory that no longer exists, or the directory can outlive
its record.

Two concurrent actions make it worse. An apply that starts while a removal
of the same instance is running can write new files into the directory being
removed, so the removal ends with something it didn't plan for. And the reap
pass already moves a directory aside before deleting it, while hand removal
doesn't, so the two routes leave different leftovers after the same kind of
stop.

The cost is that a stop partway, which should be a small inconvenience, turns
into a manual cleanup the developer can't safely do: they can't tell from
niwa's output whether a leftover is safe to delete, and the instruction niwa
gives, if any, is to force it.

## User Outcome

A developer whose removal failed partway, at any step after removal began,
runs the command again and it finishes, under the same rule as the first
attempt. Between the two runs,
`niwa list` shows the leftover as half-removed, not as a healthy instance and
not as nothing. Once the second run completes, the directory is gone and its
session no longer appears in `niwa sessions`.

A developer whose provision was killed sees a directory that `niwa list`
shows as half-made. If they have since committed work in one of its clones
and not pushed it, removing the directory keeps it and names the commit, with
the same ways out as any other kept instance: push, record a release, or copy
the work out. They are never asked to force the removal or to say what may be
deleted.

An apply that starts while a removal of the same instance is running either
waits for it or refuses, and no file appears in the directory being removed.

## User Journeys

### A removal fails after taking part of an instance down

A developer runs `niwa cleanup` and a step fails partway, such as a worktree
or a directory that can't be deleted. The command reports itself
incomplete. (A hook that refuses stops the removal before it deletes anything,
so the instance stays an ordinary listed one.) The developer runs `niwa list` and sees the instance marked as
half-removed. They fix whatever failed and run the command again; it picks up
the leftover, applies the same keep rules as before, finishes, and the session
is gone from `niwa sessions`.

### A provision is killed partway and has work in it

A developer's `niwa create` is interrupted after some repositories were
cloned. They see a half-made directory in `niwa list`. Before deciding what to
do, they commit in one of the clones. When they remove the directory, niwa
keeps it and names the unpushed commit; after they push it, the removal goes
through.

### An apply and a removal meet

A developer, or a background job, starts `niwa apply` on an instance while a
removal of that instance is mid-way. The apply doesn't proceed into the
directory: it waits until the removal ends or refuses with a message saying
why. When the removal finishes the directory is gone, with nothing the apply
added.

### The same stop on two routes

A developer's removal by hand and the reap pass both stop at the same point of
the same instance. Each leaves a leftover that `niwa list` shows the same way
and that either route can finish, because the order of the removal steps and
the markers is one order.

## Scope Boundary

### In

- Naming what a stopped removal and a stopped provision leave behind, so
  `niwa list` shows it as half-removed or half-made.
- Making a removal that stopped partway finishable by running it again,
  under the same keep rules, with the session's record removed when the
  directory is.
- Keeping a half-made instance that holds unpushed work, and naming the work.
- Making an apply and a removal of the same instance not overlap.
- Settling the order of the removal steps and where the markers sit, and
  saying whether the marker goes last or the directory is renamed aside
  first, as the reap pass already does.

### Out

- The three removal answers (removed, kept because something holds it, kept
  because a check couldn't run), their wording and their JSON. They are
  defined by separate work, and this feature expresses its states with them.
- Any change to the keep rules that hand removal, worktree removal and
  release by proof already apply.
- A new way to force a removal. A refusal names what makes an instance safe
  to remove, never a force flag as the expected next step.
- Other removal or provisioning work not about stopping partway.
