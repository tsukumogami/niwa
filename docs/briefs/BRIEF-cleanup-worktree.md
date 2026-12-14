---
schema: brief/v1
status: Draft
problem: |
  niwa cleanup can't remove a finished worker that worked in a niwa worktree.
  Claude Code keeps a session's entry while its worktree directory exists, and
  that worktree sits inside the instance cleanup only removes after the entry
  is gone, so cleanup stops with nothing removed.
outcome: |
  Running niwa cleanup on a finished worker with clean worktrees removes the
  worker in one run. Unpushed work still stops it, a kept entry still refuses
  with every worktree back in place and a way out named, and no failure leaves
  a worktree moved aside without saying where it is.
---

# BRIEF: cleanup-worktree

## Status

Draft

## Problem Statement

Someone who dispatched a worker wants it gone once its pull request has
merged. `niwa cleanup <name>` is the command for that: it checks the instance
for unpushed work, removes the worker's Claude Code entry, then removes the
instance directory and the session record. For most workers it can't finish.

Dispatched workers normally do their work in a niwa worktree, a linked
checkout under the instance's `.niwa/worktrees/` directory. cleanup removes the
agent entry first, through `claude rm`, and stops if that fails. `claude rm`
won't remove a session whose worktree directory still exists, and that
directory is part of the instance cleanup was going to remove next. So
`claude rm` keeps the entry, cleanup refuses with `cleanup-incomplete` at the
agent-entry step, and the instance and session record are left as they were.
It happened to both workers tried on 2026-12-04, each with a clean worktree
whose branch had merged (niwa#689).

The person is stuck. niwa told them the worker was safe to remove, then
refused to remove it, and the only remedies left are removing directories by
hand or leaving stale workers to pile up. Checking `claude rm <id>` by hand
shows the reason, but nothing in niwa's output points there, and the fix it
implies (delete the worktree first) throws away the safety check cleanup
exists to make.

## User Outcome

A person who runs `niwa cleanup` on a finished worker whose worktrees are
clean gets the worker removed: the agent entry, the worktrees, the instance
directory and the session record, in one run, with no manual step before it.

The safety cleanup gives today doesn't weaken. A worktree holding uncommitted
or unpushed work still stops cleanup before anything is removed. When Claude
Code keeps a worker's entry for some reason that has nothing to do with the
worktree, cleanup still refuses with nothing removed, the worktrees sit where
they were, and the message tells the person what to run to find out why.

A failure partway through never strands work somewhere the person can't find.
If cleanup is interrupted or something goes wrong after it has moved a
worktree, its output names where the worktree is, and running cleanup again
puts it back.

## User Journeys

### Removing a finished worker

The owner of a worker whose pull request merged runs `niwa cleanup
<worker>`. Its worktree is clean and its branch is pushed. cleanup removes the
agent entry, the worktree, the instance directory and the session record, and
reports each as removed. This is the journey niwa#689 blocks today.

### A worktree still holds work

The owner runs cleanup on a worker whose worktree has a commit that was never
pushed. cleanup refuses as it does now, names the unpushed work, and removes
nothing. The fix mustn't change this.

### Claude Code keeps the entry for another reason

The owner runs cleanup and every check passes, but Claude Code keeps the
worker's entry for a reason other than the worktree. cleanup refuses with
nothing removed, every worktree is back at its original path, and the message
names running `claude rm <short id>` by hand to see why, settling that, and
running `niwa cleanup` again.

### cleanup is interrupted mid-run

cleanup has moved a worktree aside and then dies, or something fails before
the worktree is back. The owner sees, either in the refusal or on the next
run, where the worktree is. Running `niwa cleanup` again puts every moved
worktree back before it checks anything, and goes on from there.

## Scope Boundary

**In scope:**

- How `niwa cleanup` gets Claude Code to remove the entry of a worker whose
  niwa worktrees are clean and still exist inside the instance.
- What cleanup reports and leaves on disk when Claude Code keeps the entry
  anyway, including the way out its message names.
- Recovery when cleanup stops between moving a worktree aside and putting it
  back: what the refusal says, and what a rerun does.
- Tests that fake `claude rm` keeping the entry while the worktree path exists.

**Out of scope:**

- Changing how Claude Code's `claude rm` treats worktrees. The fix lives in
  niwa, which can't depend on Claude Code changing its rule.
- A job directory's mode blocking `claude rm` (niwa#687). It stops cleanup at
  the same step, but it's a separate cause with its own fix.
- Weakening or skipping the unpushed-work scan, the worktree recheck, the
  process listings or the job-directory vet. Every check cleanup runs today
  still runs, and still runs first.
- `niwa destroy` and the reap path. They remove the same kinds of things but
  aren't where this failure was reported; this brief covers `niwa cleanup`.
- Releasing niwa with the fix.
