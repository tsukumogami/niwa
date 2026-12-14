---
schema: prd/v1
status: In Progress
problem: |
  niwa cleanup can't remove a finished worker that worked in a niwa worktree.
  It removes the agent entry first through claude rm, and claude rm keeps a
  session whose worktree directory exists. That directory lives inside the
  instance cleanup removes only after the entry, so cleanup refuses
  cleanup-incomplete with nothing removed, for most dispatched workers.
goals: |
  niwa cleanup removes a finished worker with clean worktrees in one run,
  keeps refusing with nothing removed whenever work could be lost or Claude
  Code keeps the entry for another reason, and never leaves a worktree moved
  aside without naming where it is or recovering it on the next run.
source_issue: 689
absorbed:
  - docs/briefs/BRIEF-cleanup-worktree.md
---

# PRD: cleanup-worktree

## Status

In Progress

Absorbed [BRIEF-cleanup-worktree](docs/briefs/BRIEF-cleanup-worktree.md); carried in Absorbed Brief.

The brief was folded into this PRD and has no separate file; the link above is the absorption record the document format requires, and the brief's content is the Absorbed Brief section below.

## Absorbed Brief

The person this serves dispatched a worker and wants it gone once its pull
request has merged. Today `niwa cleanup` can't remove a worker that worked in
a niwa worktree, which is most dispatched workers: Claude Code keeps the
session's entry while the worktree exists, and the worktree sits inside the
instance cleanup only removes after the entry. The person is left with stale
workers and no niwa command that removes them safely.

The outcome they should get is one `niwa cleanup` run that removes a finished
worker with clean worktrees, while every protection holds: unpushed work still
stops cleanup, an entry Claude Code keeps for another reason still stops it
with nothing removed and a way out named, and no failure leaves a worktree
somewhere they can't find. The four cases that exercise this are the User
Stories below, and the boundary is the Out of Scope list.

## Problem Statement

Someone who dispatched a worker runs `niwa cleanup <name>` once the worker's
pull request has merged, to remove what the worker left behind: its Claude
Code entry, its instance directory and its session record. cleanup checks the
instance for unpushed work first, then removes the agent entry through
`claude rm`, then the instance's linked worktrees and the instance directory,
then the session record. It stops at the first removal that fails.

Dispatched workers normally work in a niwa worktree under the instance's
`.niwa/worktrees/` directory. `claude rm` won't remove a session whose
worktree directory still exists, and it reports that it kept the session.
Since that directory is only removed after the entry, cleanup refuses with
`cleanup-incomplete` at the agent-entry step: "claude rm <id> didn't remove
the session's entry, so nothing else was removed". The instance and the
session record are `not-attempted`. Both workers tried on 2026-12-04 hit
this, each with a clean worktree whose branch head had merged.

The person is left with no niwa command that removes the worker. Deleting the
worktree by hand first would get past `claude rm`, but it throws away the
unpushed-work check that makes cleanup safe to run.

## Goals

A finished worker whose worktrees are clean is removed by one `niwa cleanup`
run, with no manual step before it.

Every protection cleanup gives today still holds: unpushed or uncommitted work
stops it with nothing removed, and an entry Claude Code keeps for any reason
stops it with nothing removed.

No run, failed or interrupted, leaves a worktree somewhere the person can't
find. A failure names where each moved worktree is, or the journal that
records it, and the next cleanup run puts it back.

## User Stories

1. As the owner of a worker whose pull request merged, I want `niwa cleanup
   <worker>` to remove its agent entry, worktree, instance directory and
   session record, so that finished workers don't pile up.
2. As the owner of a worker with a commit it never pushed, I want cleanup to
   refuse and name that work exactly as it does today, so that the fix can't
   cost me work.
3. As the owner of a worker Claude Code keeps for some other reason, I want
   cleanup to refuse with every worktree back in place and to tell me to run
   `claude rm <short id>` by hand, so that I can see the reason, settle it, and
   run cleanup again.
4. As the owner of a worker whose cleanup was interrupted, or failed while a
   worktree was moved aside, I want the refusal to name where the worktree is
   and the next `niwa cleanup` to put it back before it checks anything, so
   that nothing is stranded under a name I don't know.

## Requirements

Terms used below. The *short id* is the session id cleanup already passes to
`claude rm` (the one the session record holds). The *checks* are the ones
cleanup runs today before removing anything, in this order: the workspace's
before-removal gate, a process listing, the unpushed-work scan, the linked
worktrees' recheck, a second process listing, and the job-directory vet. The
*instance lock* is the lock cleanup already takes on the instance before it
reads the agent entry. A *pair* is one worktree's original path and the path
it is moved to.

### Functional

- **R1. Checks first, unchanged.** cleanup runs every check, in the same
  order and with the same refusals as today. No worktree is moved aside and
  nothing is removed until all of them pass. The only move that happens
  earlier is recovery of a previous run's moves (R10).
- **R2. When worktrees are moved.** cleanup moves worktrees aside only when
  it is going to run `claude rm` (the agent entry isn't already gone or not
  applicable) and the instance directory exists. Otherwise no worktree is
  moved and no journal is written. It moves each linked worktree it will
  remove itself; a worktree it leaves to go with the instance directory (one
  niwa won't remove on its own, or whose status couldn't be read) stays where
  it is.
- **R3. Names never collide.** Each worktree moves within its own parent
  directory. The first name tried is `<original name>.cleanup-aside`; while
  that name is taken by a file, directory or symlink, cleanup tries
  `<original name>.cleanup-aside-2`, `-3`, and so on. A move never replaces an
  existing entry: if the chosen name is taken at the moment of the move, the
  move isn't made and the next name is tried.
- **R4. Journal before the first move.** Before moving any worktree, cleanup
  writes a journal file in the instance's `.niwa` directory listing every
  pair. The journal is complete and flushed to disk before the first move.
- **R5. Failure before `claude rm`.** If the journal can't be written,
  cleanup moves nothing, doesn't run `claude rm`, and refuses
  `cleanup-incomplete` with nothing removed. If any move aside fails, cleanup
  doesn't run `claude rm`, puts back every worktree it already moved (R6),
  and refuses `cleanup-incomplete` with nothing removed.
- **R6. Always put back.** After `claude rm` returns, however it returned
  (entry removed, entry kept, an error, or niwa's time limit on it reached,
  60 seconds today), cleanup moves every worktree back to its original path,
  including when the time limit or a cancelled run context ended the call. It
  tries every pair even when an earlier one fails. Once every pair is back,
  it removes the journal; if the journal can't be removed, cleanup refuses
  `cleanup-incomplete` with nothing further removed and names the journal's
  path.
- **R7. Entry removed: removal goes on.** When `claude rm` exited
  successfully and every worktree is back, removal carries on as today: the
  linked worktrees, then the instance directory, then the session record,
  with the same outcomes and refusals as today.
- **R8. Entry kept: refuse with nothing removed.** When `claude rm` didn't
  exit successfully (it kept the entry, failed, or hit the time limit) and
  every worktree is back, cleanup refuses `cleanup-incomplete` with the agent
  entry `failed` and the instance and session record `not-attempted`. The
  detail text says the worktrees are back in place and names the way out:
  run `claude rm <short id>` by hand to see why it kept the entry, settle
  that, then run `niwa cleanup` again.
- **R9. A worktree that can't be put back.** When any worktree can't be
  moved back, cleanup refuses `cleanup-incomplete` and removes nothing more.
  The agent entry is `removed` if `claude rm` exited successfully and
  `failed` otherwise; the instance is `failed` when the entry was removed and
  `not-attempted` otherwise; the session record is `not-attempted`. The
  detail text names, for each worktree not back, the path it is at now and
  its original path. The journal stays, listing the pairs not back.
- **R10. Recovery on the next run.** When cleanup starts on an instance whose
  `.niwa` directory holds a journal, it handles each pair while holding the
  instance lock and before any check:
  - moved-aside path exists, original path free: move it back;
  - original path exists, moved-aside path absent: already back, nothing to
    do;
  - both exist: the original path is taken, so the pair can't be put back;
  - neither exists: the worktree is missing, so the pair can't be put back.
  When every pair is back, cleanup removes the journal and goes on with a
  normal run. When any pair can't be put back, cleanup still moves back the
  pairs it can, rewrites the journal to list only the pairs not back, and
  refuses `cleanup-incomplete` with nothing removed and `claude rm` not run.
  The detail text names both paths of each pair not back and says to clear
  the original path or find the worktree, then run `niwa cleanup` again.
- **R11. Only safe journals are acted on.** A journal that can't be parsed,
  or holds a pair whose two paths don't share one parent directory under the
  instance directory, or whose path goes through a symlink, is not acted on:
  cleanup moves nothing, refuses `cleanup-incomplete` with nothing removed,
  and names the journal's path.

### Non-functional

- **R12. Output changes only where stated.** The success output of `niwa
  cleanup` (human lines and the `--json` document) is unchanged. The refusal
  document gains no new members; paths appear in its detail text.
- **R13. Docs match.** `niwa cleanup --help` and the program-results guide's
  account of cleanup's order and outcomes cover moving worktrees aside for
  `claude rm`, putting them back, and the recovery a rerun makes.
- **R14. Tested against a stand-in for Claude Code.** The tests fake `claude
  rm` with Claude Code's measured rule: it keeps a session while that
  session's worktree path exists, removes the entry once the path is gone,
  and doesn't touch the moved-aside directory.

## Acceptance Criteria

Unless a criterion says otherwise, "the fake" is a `claude rm` stand-in that
fails (keeps the entry) while the worker's original worktree path exists and
succeeds once it is gone.

- [ ] With a finished worker whose clean, pushed linked worktree is at
      `<instance>/.niwa/worktrees/<repo>-<id>`, `niwa cleanup <worker>`
      succeeds with the fake and reports the agent entry, the instance and the
      session record `removed`; the instance directory no longer exists.
- [ ] The test in the previous criterion is committed, and run against the
      code before the fix it fails with a `cleanup-incomplete` refusal at the
      agent entry.
- [ ] With a linked worktree holding an uncommitted change, and separately one
      holding an unpushed commit, cleanup refuses `unpushed-work`, the fake is
      never called, no journal is written, and the worktree, the instance
      directory and the session record still exist at their original paths.
- [ ] With a before-removal gate that refuses, cleanup refuses as today, the
      fake is never called, and no worktree is moved.
- [ ] Inside the fake: the original worktree path doesn't exist, the path
      `<original>.cleanup-aside` exists in the same parent directory, and a
      journal in `<instance>/.niwa/` lists both paths.
- [ ] With two linked worktrees, inside the fake both original paths are gone
      and the journal lists both pairs; after a successful run both are
      removed with the instance.
- [ ] A worktree cleanup leaves to go with the instance directory is still at
      its original path inside the fake.
- [ ] With a fake that always fails, cleanup refuses `cleanup-incomplete`;
      agent entry `failed`, instance and session record `not-attempted`; the
      worktree is at its original path with its files unchanged; no journal
      remains; the detail text contains "back in place", `claude rm <short
      id>` and `niwa cleanup`.
- [ ] With a fake that returns a time-limit error after cancelling the run
      context, the outcome matches the previous criterion.
- [ ] With a fake that removes the entry and then creates a file at the
      original worktree path, cleanup refuses `cleanup-incomplete`; agent
      entry `removed`, instance `failed`, session record `not-attempted`; the
      instance directory, the moved-aside directory and the journal still
      exist; the detail text names the moved-aside path and the original
      path.
- [ ] With two worktrees and a fake that blocks only the first one's original
      path, the second worktree is back at its original path, the journal
      lists only the first pair, and the detail text names the first pair's
      two paths.
- [ ] When the instance's `.niwa` directory can't be written, cleanup refuses
      `cleanup-incomplete`, the fake is never called, and every worktree is at
      its original path.
- [ ] When a file already exists at `<original>.cleanup-aside`, and in a
      separate case a symlink, the worktree is moved to
      `<original>.cleanup-aside-2` and the existing entry is unchanged after
      the run.
- [ ] With an instance seeded with a journal and a moved-aside worktree whose
      original path is free, cleanup moves it back, removes the journal and
      succeeds with the fake.
- [ ] With a seeded journal and a before-removal gate that refuses, the
      worktree is back at its original path and the refusal is the gate's.
- [ ] With a seeded journal whose pair is already back (original exists,
      moved-aside absent), cleanup removes the journal and succeeds.
- [ ] With a seeded journal whose original path is taken, and separately one
      whose two paths are both absent, cleanup refuses `cleanup-incomplete`,
      the fake is never called, nothing is removed, the journal still exists,
      and the detail text names both paths.
- [ ] With a seeded journal that can't be parsed, one with a path outside the
      instance, one with a path containing `..`, and one whose path goes
      through a symlink, cleanup refuses `cleanup-incomplete`, moves nothing,
      and the detail text contains the journal's path.
- [ ] In every refusal above, the `--json` refusal document carries only the
      members it carries today.
- [ ] The existing cleanup tests for successful removals pass with their
      assertions on output unchanged; the only existing tests whose
      assertions change are those on the agent-entry refusal's detail text.
- [ ] `niwa cleanup --help` and the program-results guide each mention moving
      worktrees aside for `claude rm`, putting them back, and that a rerun
      puts back worktrees a previous run left moved aside.

## Out of Scope

- **Changing how Claude Code's `claude rm` treats worktrees.** niwa can't
  depend on Claude Code changing its rule, so the fix lives in niwa.
- **A job directory's mode blocking `claude rm` (niwa#687).** It stops
  cleanup at the same step, but has a separate cause and fix.
- **niwa#693.** Separate work.
- **`niwa destroy` and the reap path.** They aren't where the failure was
  reported; this PRD covers `niwa cleanup`.
- **Signal handling during the move window.** An interrupt is recovered by the
  journal and the next run (R10); catching signals isn't required.
- **Releasing niwa with the fix.**

## Known Limitations

- A worktree cleanup leaves to go with the instance directory (one niwa won't
  remove on its own, or whose status can't be read) isn't moved aside (R2).
  When such a worktree is the session's worktree, `claude rm` still keeps the
  entry and cleanup refuses as in R8, with nothing removed.
- Between the move and the move back, git reports the moved worktree as
  prunable. Nothing in cleanup runs git in that window, and recovery (R10) runs
  before any check, so a rerun never scans or removes a worktree while it is
  moved aside.
- `claude rm`'s exit status is the only signal of whether it removed the
  entry. A kept entry, an error and a time-out all lead to the same refusal
  (R8), which is safe because nothing has been removed.

## Decisions and Trade-offs

- **Fix in niwa, by moving worktrees aside.** Alternatives were removing the
  worktrees before `claude rm` (loses them if `claude rm` then keeps the entry
  for another reason) and removing the instance before the entry (breaks the
  guarantee that nothing is removed when the entry can't be). Moving aside and
  always moving back keeps that guarantee and gives `claude rm` nothing to
  protect. Settled before this PRD.
- **Journal plus rerun recovery.** cleanup has no signal handling, and git
  treats a moved worktree as prunable, which niwa's worktree discovery skips;
  a rerun that didn't put worktrees back first could remove one unscanned.
  The journal written before the first move, and recovery before any check,
  close that gap. Settled in review.
- **One refusal for kept, failed and timed-out `claude rm`.** Telling them
  apart would need a second listing after `claude rm`. Nothing has been
  removed in any of the three cases, and the way out (run `claude rm <short
  id>` by hand) is the same, so one refusal serves.
- **Paths in detail, no schema change.** The refusal document has no member
  for moved paths. Adding one would change `niwa.refusal/v1`; naming paths in
  the detail text follows existing refusals that quote stored paths.
