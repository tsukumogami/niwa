---
schema: design/v1
status: Draft
problem: |
  niwa cleanup removes a worker's Claude Code entry with claude rm before it
  removes the instance directory, and claude rm keeps a session while the
  worktree path its WorktreeCreate hook made still exists. That path is a
  niwa linked worktree inside the instance, so for most dispatched workers
  claude rm fails, cleanup refuses cleanup-incomplete, and nothing is removed.
upstream: docs/prds/PRD-cleanup-worktree.md
---

# DESIGN: Cleanup Worktree

## Status

Draft

## Context and Problem Statement

`niwa cleanup` removes one finished worker in a fixed order. It runs its
checks first: the workspace's before-removal gate, a process listing, the
unpushed-work scan over the instance's repos and linked worktrees, the linked
worktrees' recheck, a second process listing, and the job-directory vet that
`claude rm` itself makes. Then it removes the agent's Claude Code entry with
`claude rm <short id>`, then the linked worktrees and the instance directory,
then the session record. The order is deliberate: if `claude rm` fails,
nothing else has been touched and the worker can still be resumed.

A dispatched worker that called `EnterWorktree` has a niwa linked worktree at
`<instance>/.niwa/worktrees/<repo>-<id>`, made by niwa's WorktreeCreate hook.
Claude Code records that path on the session, and its measured behaviour is
that `claude rm` keeps a session whose recorded worktree path exists and
removes the entry once the path is gone. It doesn't call the WorktreeRemove
hook and doesn't look anywhere else. Because the worktree lives inside the
instance that cleanup removes only after the entry, `claude rm` fails every
time, and cleanup refuses `cleanup-incomplete` at the agent entry with nothing
removed. That's the common case for dispatched workers, so cleanup doesn't
work for them at all.

The technical problem is to make the worktree path absent while `claude rm`
runs, without giving up what the current order protects. Removing the
worktrees before `claude rm` would fix the entry but would lose the "nothing
removed" guarantee whenever `claude rm` fails for another reason. So the
worktree has to disappear from its path in a way that can be undone exactly,
and every way the run can end, including a hang, a cancelled context or a
crash, has to leave either the original layout or something the next run
puts right.

The code involved is `cleanupSession` and `cleanupInstance` in
`internal/cli/cleanup.go`, the linked-worktree bookkeeping in
`internal/cli/destroy_worktrees.go` (`destroyWorktrees`, with its `toRemove`,
`recheck` and `removeChecked`), and the `claude rm` call through
`removeClaudeSessionFunc`, which has a 60-second time limit and judges only
by exit code. niwa already has a no-replace rename for tombstoning instances
(`renameNoReplace` in `internal/workspace`), which gives an atomic "fail if
the target exists" rename on Linux and macOS.

The PRD's requirements this design answers, stated here so the design stands
on its own:

- The checks run first and unchanged; nothing moves until all of them pass
  (R1). Worktrees move only when `claude rm` is going to run and the instance
  exists, and a worktree cleanup leaves to go with the instance directory
  stays where it is (R2).
- Each worktree moves within its own parent directory to
  `<name>.cleanup-aside`, then `-2`, `-3` and so on, and a move never replaces
  an existing entry (R3).
- A journal listing every pair is written to the instance's `.niwa`
  directory and flushed before the first move (R4). If the journal or any
  move fails, `claude rm` doesn't run, moved worktrees go back, and cleanup
  refuses `cleanup-incomplete` with nothing removed (R5).
- After `claude rm` returns, however it returned, including the time limit
  or a cancelled context, every pair is put back, each tried even when an
  earlier one fails, and the journal is removed (R6).
- Entry removed and everything back: removal goes on as today (R7). Entry
  kept and everything back: refuse `cleanup-incomplete` with the agent entry
  `failed`, the rest `not-attempted`, and a detail text that says the
  worktrees are back in place and names `claude rm <short id>` and `niwa
  cleanup` as the way out (R8).
- A worktree that can't be put back: refuse, remove nothing more, name the
  path the worktree is at now and its original path, and keep the journal
  listing the pairs not back (R9).
- The next run, under the instance lock and before any check, puts back each
  journal pair whose original path is free, treats a pair whose original is
  present and moved-aside path absent as already back, and refuses naming
  both paths for a pair that's taken or missing (R10). A journal that can't
  be parsed, whose pair paths don't share one parent under the instance, or
  that goes through a symlink, isn't acted on (R11).
- Success output and the refusal document's members are unchanged (R12);
  the help text and the program-results guide cover the new steps (R13);
  tests fake `claude rm` with the measured rule (R14).

## Decision Drivers

- **No new loss path.** Every way the run ends must leave the worker's work
  where it was, or somewhere the refusal names, or somewhere the next run
  restores. A worktree must never be left renamed with nobody told.
- **Undo is exact.** Putting a worktree back must restore the same directory
  at the same path, with git's own bookkeeping for it valid again, without
  rewriting git metadata.
- **No collision.** A move must never overwrite or merge with something
  already at the target name, including a file or symlink an attacker or a
  stale run left there.
- **Crash recovery without new scanning.** git sees a renamed worktree as
  prunable, and niwa's worktree discovery skips prunable worktrees. Recovery
  can't rely on rediscovering moved worktrees through git; it needs its own
  record.
- **Small blast radius.** The change should stay inside cleanup's existing
  flow and seams (`destroyWorktrees`, `removeClaudeSessionFunc`, the instance
  lock, the refusal contract) so destroy, reap and the success output don't
  change.
- **Testable with fakes.** The existing cleanup test fixture fakes `claude
  rm` and the worktree remover; the new behaviour has to be driveable through
  the same seams, including a fake that follows Claude Code's measured rule.
- **Same filesystem, atomic moves.** A rename within one parent directory is
  atomic and never crosses a filesystem, so it can't half-copy a worktree.

## Considered Options

Not written yet: a later /design phase replaces this line.

## Decision Outcome

Not written yet: a later /design phase replaces this line.

## Solution Architecture

Not written yet: a later /design phase replaces this line.

## Implementation Approach

Not written yet: a later /design phase replaces this line.

## Security Considerations

Not written yet: a later /design phase replaces this line.

## Consequences

Not written yet: a later /design phase replaces this line.
