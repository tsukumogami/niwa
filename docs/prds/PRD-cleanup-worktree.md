---
schema: prd/v1
status: Draft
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
upstream: docs/briefs/BRIEF-cleanup-worktree.md
source_issue: 689
---

# PRD: cleanup-worktree

## Status

Draft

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
find. A failure names where each moved worktree is, and the next cleanup run
puts it back.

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

### Functional

- **R1. Checks first, unchanged.** cleanup runs every check it runs today, in
  the same order and with the same refusals: the before-removal gate, the
  first process listing, the unpushed-work scan, the worktree recheck, the
  second process listing and the job-directory vet. Nothing is moved or
  removed until all of them pass.
- **R2. Worktrees set aside for claude rm.** When the agent entry is to be
  removed and the instance is on disk, cleanup moves each linked worktree it
  would remove to a new name in the same parent directory after every check
  has passed and before it runs `claude rm`. Worktrees cleanup isn't going to
  remove itself (those it leaves to go with the instance directory) are not
  moved.
- **R3. Names never collide.** The name a worktree is moved to is one no file
  or directory has at the moment of the move, and the move never replaces an
  existing entry. A move that would replace one is not made.
- **R4. Journal before the first move.** Before moving any worktree, cleanup
  writes a journal file in the instance's `.niwa` directory that lists every
  original path and the name it is about to be moved to. The journal is
  complete on disk before the first move.
- **R5. Always put back.** After `claude rm` returns, however it returned
  (entry removed, entry kept, an error, or its time limit reached), cleanup
  moves every worktree back to its original path. It tries every pair even
  when an earlier one fails, and the move back doesn't depend on a context
  that may already have ended. Once every pair is back, cleanup removes the
  journal.
- **R6. Entry removed: removal goes on.** When `claude rm` removed the entry
  and every worktree is back, removal carries on as today: the linked
  worktrees, then the instance directory, then the session record, with the
  same outcomes and refusals as today.
- **R7. Entry kept: refuse with nothing removed.** When `claude rm` didn't
  remove the entry (it kept it, failed, or ran out of time) and every
  worktree is back, cleanup refuses `cleanup-incomplete` with the agent entry
  `failed` and the instance and session record `not-attempted`. Its message
  says the worktrees are back in place and names the way out: run `claude rm
  <short id>` by hand to see why it kept the entry, settle that, then run
  `niwa cleanup` again.
- **R8. A worktree that can't be put back.** When any worktree can't be moved
  back, cleanup refuses `cleanup-incomplete` and removes nothing more, whatever
  `claude rm` did. The message names, for each worktree not back, the path it
  is at now and its original path. The journal stays.
- **R9. Recovery on the next run.** When cleanup starts on an instance whose
  `.niwa` directory holds a journal, it moves back every listed worktree whose
  original path is free and whose moved-aside path exists, while holding the
  instance lock and before any check in R1. When every pair is back, it removes
  the journal and goes on with a normal run. When any pair can't be put back
  (its original path is taken or its moved-aside path is missing), cleanup
  refuses `cleanup-incomplete` with nothing removed, keeps the journal, and
  names both paths of each such pair.
- **R10. Only listed paths.** Recovery acts only on journal entries whose two
  paths both lie in the same parent directory inside that instance. An entry
  naming any other path is not acted on, and cleanup refuses with nothing
  removed, naming the journal.

### Non-functional

- **R11. Public behaviour only changes where stated.** The success output of
  `niwa cleanup` (human lines and the `--json` document) is unchanged. The
  refusal document gains no new members; moved paths appear in the refusal's
  detail text.
- **R12. Docs match.** The command's help text and the program-results guide's
  description of cleanup's order and outcomes describe the new behaviour.
- **R13. Tested against a stand-in for Claude Code.** The tests fake `claude
  rm` with Claude Code's measured rule: it keeps a session while that
  session's worktree path exists, removes the entry once the path is gone,
  and never touches the moved-aside directory.

## Acceptance Criteria

- [ ] With a finished worker whose clean, pushed linked worktree is at
      `<instance>/.niwa/worktrees/<repo>-<id>`, and a fake `claude rm` that
      fails (keeps the entry) whenever that path exists and succeeds
      otherwise, `niwa cleanup <worker>` succeeds and reports the agent entry,
      the instance and the session record removed; the instance directory no
      longer exists.
- [ ] The test in the previous criterion fails on the base commit (cleanup
      refuses `cleanup-incomplete` at the agent entry) and passes with the
      fix.
- [ ] With a linked worktree holding an uncommitted change, and separately
      one holding an unpushed commit, cleanup refuses `unpushed-work`, the
      fake `claude rm` is never called, and the worktree, the instance
      directory and the session record all still exist at their original
      paths.
- [ ] With a fake `claude rm` that keeps the entry whether or not the
      worktree exists, cleanup refuses `cleanup-incomplete`; the agent entry
      is `failed`, the instance and session record are `not-attempted`; the
      worktree is at its original path with its files unchanged; no journal
      remains; and the detail text contains `claude rm <short id>` and
      `niwa cleanup`.
- [ ] With a fake `claude rm` that returns a time-limit error, the outcome is
      the same as the previous criterion: refusal, worktree back, journal
      gone.
- [ ] Inside the fake `claude rm`, the original worktree path does not exist,
      a journal in `<instance>/.niwa/` lists the original path and the
      moved-aside path, and the moved-aside path exists in the same parent
      directory.
- [ ] When a fake `claude rm` creates a file at the original worktree path (so
      the move back can't happen), cleanup refuses `cleanup-incomplete`, the
      instance directory and session record still exist, the moved-aside
      directory still exists, the journal still exists, and the detail text
      names both the moved-aside path and the original path.
- [ ] When a directory already exists at the name cleanup would first choose
      for the moved-aside worktree, cleanup moves the worktree to a different
      name and that existing directory's contents are unchanged after the run.
- [ ] With an instance seeded with a journal and a moved-aside worktree whose
      original path is free, `niwa cleanup <worker>` moves it back, removes
      the journal, and goes on to succeed when the fake `claude rm` succeeds
      once the path is gone.
- [ ] With an instance seeded with a journal whose original path is taken,
      cleanup refuses `cleanup-incomplete`, the fake `claude rm` is never
      called, nothing is removed, the journal still exists, and the detail
      text names both paths.
- [ ] With an instance seeded with a journal whose moved-aside path is
      missing, cleanup refuses `cleanup-incomplete` with nothing removed, the
      journal still exists, and the detail text names both paths.
- [ ] With a journal entry naming a path outside the instance, cleanup
      refuses with nothing removed, moves nothing, and the detail text names
      the journal.
- [ ] Every existing cleanup test passes unchanged, apart from tests that
      assert the old wording of the agent-entry refusal.
- [ ] `niwa cleanup --help` and the program-results guide describe moving the
      worktrees aside for `claude rm`, putting them back, and the recovery a
      rerun makes.

## Out of Scope

- **Changing how Claude Code's `claude rm` treats worktrees.** niwa can't
  depend on Claude Code changing its rule, so the fix lives in niwa.
- **A job directory's mode blocking `claude rm` (niwa#687).** It stops
  cleanup at the same step, but has a separate cause and fix.
- **niwa#693.** Separate work.
- **`niwa destroy` and the reap path.** They aren't where the failure was
  reported; this PRD covers `niwa cleanup`.
- **Signal handling during the move window.** An interrupt is recovered by the
  journal and the next run (R9); catching signals isn't required.
- **Releasing niwa with the fix.**

## Known Limitations

- A worktree cleanup leaves to go with the instance directory (one niwa won't
  remove on its own, or whose status can't be read) isn't moved aside (R2).
  When such a worktree is the session's worktree, `claude rm` still keeps the
  entry and cleanup refuses as in R7, with nothing removed.
- Between the move and the move back, git reports the moved worktree as
  prunable. Nothing in cleanup runs git in that window, and recovery (R9) runs
  before any check, so a rerun never scans or removes a worktree while it is
  moved aside.
- `claude rm`'s exit status is the only signal of whether it removed the
  entry. A kept entry, an error and a time-out all lead to the same refusal
  (R7), which is safe because nothing has been removed.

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
