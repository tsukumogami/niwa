---
schema: brief/v1
status: Draft
problem: |
  `niwa cleanup` and an unforced `niwa destroy` judge an instance with the
  hand-removal scan, which reads less than the removal rule `niwa reap` uses,
  so removing an instance by hand deletes work reap would have kept, and
  destroy at a workspace root removes unlisted directories unread.
outcome: |
  Removing an instance by hand is never less careful than reap. On default
  flags, cleanup and destroy refuse whatever reap would keep and name each
  item with reap's reason, an unlisted directory is read before it goes, and
  a refused caller knows what makes the instance safe to remove.
---

# BRIEF: hand-removal-keeps-reap-set

## Status

Draft

## Problem Statement

niwa removes instances along two routes that judge them differently. The
automatic reap asks niwa's removal rule, which reads every ref in every
repository, the instance's files outside any repository, ignored files the
workspace marks unique, and index flags that hide edits, and keeps the
instance when any of them holds something no remote has. `niwa cleanup` and
an unforced `niwa destroy` ask the hand-removal scan instead. It catches dirty and
untracked files, local branches with commits no remote has, stashes and a
detached HEAD, and nothing else.

So the route a person or a coordinator picks when they want to be careful
is the one that loses work. A local tag on a commit nothing else holds, an
ignored file the workspace has said is unique, a notes file written beside
the repositories, an edit hidden behind a skip-worktree flag, and an
unpushed commit in a review instance's pull-request clone all go without a
word. Reap would have kept every one of them and said why.

A third gap sits at the workspace root. A directory an interrupted
provision or destroy left behind has clones in it but no instance marker,
so niwa doesn't list it. `niwa destroy` run at the root removes such a
directory along with the root, without reading what its clones hold.

The two routes also disagree in their words. When the hand-removal scan does refuse, it
names the item in its own terms, which don't match what reap would print
for the same instance, so a reader can't tell whether the two routes agree.

## User Outcome

A person who removes an instance by hand gets at least the protection the
automatic reap gives. On default flags, `niwa cleanup` and `niwa destroy`
refuse every instance reap would keep and name each held item with the
reason reap gives for it. A directory under the workspace that niwa doesn't
list is read before anything in it goes, and kept with its held work named
when there is any. An instance that holds nothing is removed exactly as it
is today.

A coordinator tearing down a finished worker can act on a refusal without
a waiver. The refusal says what makes the instance safe to remove: push the
work, or release the one item whose content is already on the forge with
`niwa release add`. The coordinator retries unforced, and a refusal after
that is a defect to report, not a reason to force.

## User Journeys

### A person removes an instance holding a local-only tag

Someone tagged a commit in an instance's repository and never pushed the
tag. They run `niwa destroy <instance>`. The command refuses, names the
tag and the repository, and leaves the instance on disk. `niwa reap` would
have kept the same instance and named the same tag.

### A coordinator clears finished workers

A coordinator runs `niwa destroy` without `--force` on each finished
worker's instance. One is refused for an unpushed commit on a branch whose
pull request was squash-merged. The coordinator releases that branch by
naming the merged pull request, retries the same unforced command, and the
instance goes. Another is refused for a file written outside every
repository; the coordinator moves it somewhere durable and retries.

### A person cleans up a whole workspace

Someone runs `niwa cleanup` over a workspace. Instances that hold nothing
are removed. Instances reap would keep, such as a review instance whose
pull-request clone holds an unpushed commit, are kept and listed with the
reason for each, so the person knows which to look at.

### A person destroys a workspace root with a leftover directory

A provision was interrupted months ago and left a directory with clones
but no instance marker. Someone runs `niwa destroy` at the workspace root.
The leftover directory is read, one of its clones has an unpushed commit,
and the directory is kept with that commit named.

## Scope Boundary

### In

- Removing one instance, picking an instance at a workspace root, cleaning
  up a workspace, and destroying a whole workspace: each refuses, on default
  flags, every instance the automatic reap would keep, for the same named
  reasons reap gives.
- The five holdings the hand-removal scan misses today: a local tag on a commit
  nothing else holds, an ignored file the workspace marks unique, a file
  outside any repository, an edit hidden by an index flag, and an unpushed
  commit in a review instance's pull-request clone.
- Directories under a workspace root that hold clones but no instance
  marker: read before removal, and kept with their held work named.
- What a person at a terminal may still confirm past, and what the
  existing waivers still waive once hand removal judges as reap does.
- What a refused coordinator does to make an instance safe to remove
  (push the work, or release one item by proof) before retrying without a
  waiver.

### Out

- Removing a worktree, whether by command, by the hook that fires when
  its session ends, or as the rollback of a failed setup.
- How a release by proof is checked and recorded; this feature uses the
  existing release as it is.
- Telling "held" apart from "couldn't check" in a refusal, and how reap
  counts its keeps in its summary.
- How niwa reads whether a session is still running, and how a dead
  session's unfinished run stops holding its instance.
- Coordinator and seat teardown scripts outside niwa, and how they call
  niwa.
- Retrying a directory a failed removal left half-deleted.

## Open Questions

- What a person at a terminal may still confirm past, and whether the
  existing waivers keep waiving everything found, is in scope; the answer
  is deferred to the PRD, which states the behavior and why.
