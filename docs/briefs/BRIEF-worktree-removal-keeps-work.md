---
schema: brief/v1
status: Draft
problem: |
  Three of niwa's worktree removals (the destroy command, the teardown when an
  agent's session leaves its worktree, and the rollback of a failed setup) decide
  a worktree holds nothing from a plain git status. Ignored files and commits on
  a detached HEAD don't show there, so they're deleted with the worktree.
outcome: |
  Whatever niwa's removal rule counts as work survives every worktree removal,
  with a line naming why the worktree was kept. A failed setup says it failed and
  leaves what its steps wrote, and a worktree holding nothing still goes away.
motivating_context: |
  niwa#285 showed that a fatal error during worktree setup deletes the worktree,
  because niwa excludes its own files from git before any step can fail, and the
  rollback's only guard is a status check that can't see excluded files.
---

# BRIEF: worktree removal keeps work

## Status

Draft

## Problem Statement

niwa removes a session's worktree in several places. A person runs `niwa
worktree destroy`. An agent's session leaves the worktree, and Claude Code's
`WorktreeRemove` or `SubagentStop` hook asks niwa to tear it down. A worktree
setup started by the `WorktreeCreate` hook fails partway, and niwa rolls back
what it made. All three decide whether the worktree holds anything worth keeping
from one signal: whether `git status --porcelain` prints anything. Nothing else
stands between that answer and a recursive delete.

That signal misses two kinds of work. It doesn't list git-ignored files, and
niwa itself excludes every file it writes into a worktree so that a fresh one
reads clean. A setup step that fails after writing into an ignored path (a
dependency tree, a generated config, a build cache) leaves the tree reading
clean, and the rollback deletes the worktree with that output in it, while a
step that fails after writing an unignored file survives. The better-behaved the
step, the more certainly its output is lost. The same blind spot applies to a
person's own ignored files, such as a `.env.local` or notes, when the session
ends or the destroy command runs. The signal also can't see a commit made on a
detached HEAD. The branch guard protects only the session branch, so a commit no
branch points at disappears with the worktree.

niwa already has an answer to "does this hold work?" for instances: the removal
rule that reap, retire and an instance rollback consult, which reads ignored
files under the workspace's `ignored_files` setting, commits no remote holds, and
more, and names the reason when it keeps. The automatic sweep of hook worktrees
applies a stricter unchanged check too. The three worktree removals above use
neither, so the same worktree can be one a reap would keep and one a session's
end deletes. Making status stricter by asking for `--ignored` isn't a fix.
Every delegated worktree holds niwa's own ignored files, so every one would read
dirty and none would ever be cleaned up.

## User Outcome

A developer whose worktree holds something niwa counts as work finds it still on
disk after any removal, whether they ran the destroy command, their agent's
session ended, or the setup failed. The removal prints a line naming the
worktree and the reason it stayed, in the words niwa already uses when it keeps
an instance, so the developer can decide what to do with it instead of finding
out later that it's gone.

When a worktree setup fails, the agent and the developer see the failure
reported, and the files the failing step wrote are still there to inspect. The
failure doesn't quietly turn into a deletion.

A worktree that holds nothing beyond what niwa put there still goes away when
its session ends. Developers don't trade lost work for a pile of orphaned
worktrees they have to clean up by hand.

## User Journeys

### A setup step fails after writing files

A developer's agent asks for a worktree, and niwa's `WorktreeCreate` hook runs
the workspace's setup. A step writes a generated config into an ignored path and
then a later step fails. The hook reports the failure to the agent with its
cause, and the generated config is still in the worktree when the developer goes
to look. The failure message says whether the worktree was kept and why.

### An agent's session ends with ignored work in its worktree

An agent working in a delegated worktree writes notes into an ignored file, in a
workspace that marks ignored files as unique. Its session ends and Claude Code
fires `WorktreeRemove`. niwa keeps the worktree and prints a kept line naming the
check that held it, where today it deletes the directory because git status
reads clean.

### A person destroys a worktree holding a detached commit

A developer checked out a commit in their session worktree, committed a fix on
the detached HEAD, and later runs `niwa worktree destroy` on the session without
`--force`. niwa refuses to remove it and names the commit no branch holds as the
reason, the same reason a reap would give for an instance.

### An empty worktree's session ends

An agent's session ends in a worktree it never wrote to. niwa removes the
worktree and its session branch as it does today, with no kept line and nothing
left for the developer to clean up.

## Scope Boundary

### In

- The three worktree removals: a person destroying a session's worktree by
  command, the teardown when an agent's session leaves its worktree, and the
  rollback of a failed worktree setup.
- Each of them asking niwa's existing removal rule whether the worktree holds
  work, keeping it when the rule keeps, and naming the reason.
- The two cases the rule must catch for a worktree: an ignored file the
  workspace marks unique, and a commit reachable only from a detached HEAD.
- A failed setup reporting its failure and leaving behind what its steps wrote.
- Settling whether a failed setup that leaves nothing behind removes the empty
  worktree or keeps it, with the reason recorded.
- Tests that reproduce each case in a scratch directory.

### Out

- Instance removal (destroying, reaping and cleaning up whole instances),
  which already consults the removal rule.
- Changing the removal rule's own checks or its inputs, including how it reads
  whether a unit's sessions have ended. Worktree removal calls the rule as it is.
- Changing the merged protections worktree removal sits on: releases backed by
  a merged pull request, the narrowed search path removal commands run with,
  the 24-hour idle grace, and the attach lock being released only after the
  recorded worktree is checked.
- The automatic background sweep of hook worktrees, which already applies a
  stricter unchanged check than the three removals above.
- Forced removal: a person who forces the destroy still discards the worktree.
- Worktrees Claude Code made on its own that niwa didn't create.

## References

- `docs/designs/current/DESIGN-session-removal-keep.md` and
  `docs/designs/current/DESIGN-removal-verdict-inputs.md`: the removal rule's
  current shape and its inputs.
- `docs/guides/worktree.md`: the worktree lifecycle and the delegated hooks.
- niwa#285: the failed-setup rollback that deletes the worktree it was
  installing into.
