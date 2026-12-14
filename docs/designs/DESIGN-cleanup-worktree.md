---
schema: design/v1
status: Proposed
problem: |
  niwa cleanup removes a worker's Claude Code entry with claude rm before it
  removes the instance directory, and claude rm keeps a session while the
  worktree path its WorktreeCreate hook made still exists. That path is a
  niwa linked worktree inside the instance, so for most dispatched workers
  claude rm fails, cleanup refuses cleanup-incomplete, and nothing is removed.
decision: |
  Once every check has passed and claude rm is about to run, cleanup writes a
  journal of original-to-aside pairs in the instance's .niwa directory, then
  renames each linked worktree it will remove to <name>.cleanup-aside (or
  -2 to -99) in the same parent directory with a no-replace rename, runs
  claude rm, and renames every worktree back however claude rm returned.
  With everything back, a removed entry lets removal go on as today and a
  kept entry refuses cleanup-incomplete with nothing removed, naming claude
  rm <short id> and niwa cleanup as the way out. A worktree that can't be put
  back refuses naming both paths and keeps the journal, which the next run
  reads under the instance lock before any check to put pairs back.
rationale: |
  A same-directory rename is atomic, never crosses a filesystem, touches
  nothing inside the worktree, and is undone by the same operation, so the
  existing guarantee that a failed claude rm removes nothing survives.
  Removing worktrees before claude rm was simpler but would lose work when
  claude rm fails for another reason; a holding directory could cross a
  mount; git worktree move rewrites git's admin files for no gain. A
  journal is needed because git treats a renamed worktree as prunable and
  niwa's discovery skips it, so a crashed run can't be recovered by scanning.
upstream: docs/prds/PRD-cleanup-worktree.md
decision_provenance: inline-resolved
---

# DESIGN: Cleanup Worktree

## Status

Proposed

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

All three questions sit at the standard level: the options are known and
the trade-offs aren't contested, so `/design` weighed them itself under
`/scope`.

### Decision 1: How the worktree path is made absent during `claude rm`

Resolved inline.

`claude rm` decides by whether the session's recorded worktree path exists.
cleanup has to make that path absent for the length of one call, and be able
to undo it exactly whatever the call does.

Key assumptions:

- `claude rm` checks only the recorded path; it doesn't follow a renamed
  directory, call the WorktreeRemove hook, or touch anything else (measured).
- A linked worktree renamed and then renamed back to the same path is the
  same worktree to git: its `.git` file and git's admin directory refer to
  each other by path, and neither path changed once it's back.

#### Chosen: Rename aside within the same parent directory

After every check has passed, cleanup renames each linked worktree it will
remove itself to `<name>.cleanup-aside` (then `-2`, `-3` and so on) in the
same parent directory, using a no-replace rename. It runs `claude rm`, then
renames every worktree back. A rename in one directory is one atomic
operation on one filesystem, so a worktree is always wholly at one of its two
paths, and undoing it is the same operation in reverse. Nothing is deleted
until `claude rm` has succeeded and everything is back, so the current
guarantee holds: when `claude rm` fails, nothing is removed.

#### Alternatives Considered

**Remove the worktrees before `claude rm`.** Swap the order: remove the
checked worktrees, then run `claude rm`, then the instance. It's the smallest
code change and fixes the common case. Rejected because when `claude rm`
fails for any other reason (it times out, the job directory fails its own
vet, Claude Code changes its rule) the worktrees are already gone, so a
refusal that used to mean "nothing removed" would now mean "your worktrees
are gone but the worker is still listed". The PRD's third acceptance
criterion forbids that.

**Move the worktrees into a holding directory under the instance's
`.niwa`.** One known place for every moved worktree would make recovery a
directory listing. Rejected because a linked worktree can sit on a different
mount from `.niwa` (a bind-mounted repo, for one), and then the move is a
copy and delete rather than one rename, which can be cut off halfway. It also
needs its own naming scheme to keep two worktrees with the same base name
apart, and it moves the worktree further from where a person looking for it
would expect it.

**`git worktree move`.** git's own command keeps its admin files pointing at
the new path, so the worktree stays valid while it's away. Rejected because
the worktree only needs to be away for one call, so its validity in between
buys nothing. It rewrites git's admin files twice, and if it fails between
the move and the metadata update it leaves a worktree that git and niwa both
misread. A plain rename touches nothing inside the worktree.

**Change how `claude rm` is invoked, or teach it about niwa worktrees.**
Settled out of scope: niwa can't change Claude Code, and the PRD treats its
measured rule as fixed.

### Decision 2: What records the moves for a crashed run

Resolved inline.

git sees a renamed worktree as prunable (its recorded path is gone), and
niwa's worktree discovery skips prunable worktrees, so a run that starts
after a crash can't find a moved worktree through git. Something else has to
remember where each one went.

Key assumptions:

- The instance's `.niwa` directory is writable whenever cleanup is able to
  remove the instance at all.

#### Chosen: A JSON journal in the instance's `.niwa` directory

Before the first rename, cleanup writes `<instance>/.niwa/cleanup-aside.json`
listing every pair (original path, moved-aside path). It writes a temporary
file in the same directory, flushes it to disk, and renames it into place, so
the journal is either absent or complete. When some pairs can't be put back,
it rewrites the journal the same way with only those pairs. When every pair
is back, it removes the journal. The format carries a version number so a
later niwa can refuse a journal it doesn't understand instead of guessing.

#### Alternatives Considered

**Find moved worktrees by name.** A rerun could look for directories ending
in `.cleanup-aside` and rename them back. Rejected because a name alone can't
tell cleanup's directory from someone else's directory of the same name, and
it loses which original a `-2` suffix belonged to when the original name
itself is ambiguous. It also gives a crash between two renames no record of
which worktrees were meant to move.

**Keep the pairs in the session record.** The session record already
belongs to this worker. Rejected because the record lives outside the
instance and is removed by a later cleanup step, and an instance without a
session record (an orphaned instance) would have nowhere to keep its
journal. Keeping the journal inside the instance ties its life to the thing
it describes.

### Decision 3: Where the moves, the restore and the recovery sit

Resolved inline.

The moves must come after every check and only when `claude rm` will run.
The recovery must come before any check that reads worktrees, because the
checks can't see a moved worktree.

Key assumptions:

- `cleanupSession` holds the instance lock from before it reads the agent
  entry until it returns (the release is deferred).

#### Chosen: Recover after the lock, wrap only the `claude rm` call

`cleanupSession` runs the recovery right after it takes the instance lock and
before `cleanupReadEntry`, when the instance is on disk. `cleanupInstance`
does the moves after the job-directory vet, immediately around the
`removeClaudeSessionFunc` call, and puts everything back in a step that runs
however that call returns. Every other step, and the success output, stays
as it is.

#### Alternatives Considered

**Recover inside `cleanupInstance`.** Keeping all the new code in one
function is tidier. Rejected because `cleanupInstance` runs the worktree scan
first, and the scan would already have missed the moved worktrees: the
unpushed-work check would pass over work it should have seen, and the
removal step wouldn't know the worktrees exist.

**A separate recovery command.** A `niwa cleanup --recover` would keep
recovery out of the normal path. Rejected because a person whose run crashed
would have to know the command exists; the PRD asks that rerunning `niwa
cleanup` is enough.

## Decision Outcome

The three choices fit together as one bracket around `claude rm`. The
recovery at the start of a run, under the instance lock, puts the instance
back to the layout the checks expect, so the checks run on exactly what they
run on today. Once they've all passed and `claude rm` is about to run,
cleanup writes the journal, renames the removable linked worktrees aside in
their own directories, runs `claude rm`, and renames them back. The journal
is the only record of a move, written before the first one and removed after
the last restore, so any crash in between leaves a journal the next run's
recovery reads.

The outcomes follow from where the bracket ends. Entry removed and every
worktree back: the existing removal steps run unchanged. Entry kept and
every worktree back: refuse with nothing removed and the way out named. Any
worktree not back: refuse, remove nothing more, name both paths, keep the
journal. In every case the worker's files are at a path the output names:
their original path whenever every worktree is back, and the moved-aside
path the refusal names when one isn't.

## Solution Architecture

### Overview

The change adds one small unit, the aside set, and calls it from two places
in cleanup. The aside set owns the journal and the renames: it plans the
pairs, writes the journal, moves the worktrees aside, puts them back, and
recovers from a journal a previous run left. `cleanupSession` calls its
recovery; `cleanupInstance` calls its move and restore around `claude rm`.

### Components

- **`internal/cli/cleanup_aside.go`** (new). The aside set:
  - `type asidePair struct { Original, Aside string }`.
  - `type asideSet struct { instance string; journal string; pairs []asidePair }`.
  - `planAside(instance string, worktrees []removal.Worktree) (*asideSet, error)`
    picks each pair's aside name: `<base>.cleanup-aside`, then `-2`, `-3`,
    up to `-99`, skipping any name an `os.Lstat` finds taken. Running out of
    names is a move failure: `claude rm` doesn't run and cleanup refuses.
  - `(*asideSet) moveAside() error` writes the journal, then renames each
    pair with the no-replace rename. If a rename finds its target taken at
    that moment, it tries the next suffix and rewrites the journal before
    the rename. On any failure it calls `restore` and returns an error that
    says which step failed.
  - `(*asideSet) restore() (notBack []asidePair, err error)` renames each
    pair back, tries every pair, and returns the pairs not back. With none
    left it removes the journal, and `err` reports a journal it couldn't
    remove; with some left it rewrites the journal to list only those.
  - `recoverAside(instance string) ([]asidePair, error)` reads a journal if
    one exists, validates it, and handles each pair by the four cases below.
    It moves back every pair it can, then removes the journal when none is
    left or rewrites it to list only the pairs not back. Before reading any
    journal it also sweeps `<instance>/.niwa/worktrees` for an entry named
    `*.cleanup-aside` or `*.cleanup-aside-<n>` that no journal pair lists,
    and refuses naming it, so a lost journal can't let a moved worktree slip
    past the unpushed-work scan.
- **Directory-relative renames.** Every rename, aside, back and in recovery,
  opens the pair's parent directory once with `O_DIRECTORY|O_NOFOLLOW` after
  checking it's inside the instance, and renames by name relative to that
  descriptor, so swapping the parent for a symlink after the check can't
  send a rename outside the instance.
- **The no-replace rename.** `renameNoReplace` in `internal/workspace` is
  unexported today and takes paths. Add a directory-descriptor form beside it
  (`workspace.RenameNoReplaceAt`) using `renameat2(RENAME_NOREPLACE)` on
  Linux and `renameatx_np` with `RENAME_EXCL` on macOS, the two platforms
  niwa ships for. Where neither call is available, cleanup doesn't fall back
  to a check-then-rename (a directory can replace an empty one that way); it
  skips the move, and the run refuses as a move failure.
- **`internal/cli/cleanup.go`.** `cleanupSession` calls `recoverAside` after
  `tryInstanceLockFunc` and before `cleanupReadEntry`, when `onDisk`.
  `cleanupInstance` builds the aside set from `worktrees.toRemove()` after
  the job-directory vet, when `p.removeEntry && p.onDisk`, and brackets the
  `removeClaudeSessionFunc` call with `moveAside` and `restore`.
- **`internal/cli/destroy_worktrees.go`.** No change to its logic.
  `toRemove()` already excludes the worktrees left to go with the instance,
  so those never enter the aside set, and `removeChecked` works on original
  paths, which are where the worktrees are again by the time it runs.
- **Help and guide.** The `newCleanupCmd` long help and
  `docs/guides/program-results.md` describe the move, the restore and the
  recovery. The `cleanup-incomplete` text in `reasons.go` covers the new
  causes.

### Key Interfaces

The journal, `<instance>/.niwa/cleanup-aside.json`:

```json
{
  "version": 1,
  "pairs": [
    {"original": "/abs/instance/.niwa/worktrees/niwa-1a2b",
     "aside": "/abs/instance/.niwa/worktrees/niwa-1a2b.cleanup-aside"}
  ]
}
```

A journal is acted on only when it is a regular file (opened with
`O_NOFOLLOW`) of at most 64 KiB, parses, carries version 1, lists at most 64
pairs, and every pair passes four checks: both paths are absolute and clean;
they share one parent directory; that parent is inside the instance
directory with no symlink anywhere between the instance and the parent; and
the moved-aside name is the original name plus `.cleanup-aside` or
`.cleanup-aside-<n>` for n from 2 to 99. Anything else refuses
`cleanup-incomplete`, moves nothing, and names only the journal's path.

The journal is written to a temporary file created with `O_EXCL` and mode
0600 in `.niwa`, flushed, renamed into place, and followed by a flush of the
`.niwa` directory itself, so after a crash it is either absent or complete.

Recovery's four cases for each pair:

| Aside path | Original path | Action |
|------------|---------------|--------|
| exists | free | rename back |
| absent | exists | already back |
| exists | exists | taken: can't put back |
| absent | free | missing: can't put back |

The refusals use the existing `cleanupRefuseWith` and `clidoc.RecordOutcome`
records. No new document member: paths go in the detail text.

| Case | Agent entry | Instance | Session record | Detail names |
|------|-------------|----------|----------------|--------------|
| Journal can't be written, or a move fails, every worktree back | `not-attempted` | `not-attempted` | `not-attempted` | the step that failed; worktrees back in place |
| A move fails and a worktree moved before it can't be put back | `not-attempted` | `not-attempted` | `not-attempted` | each pair's moved-aside and original path; the journal stays |
| `claude rm` failed, every worktree back | `failed` | `not-attempted` | `not-attempted` | "back in place", `claude rm <short id>`, `niwa cleanup` |
| `claude rm` succeeded, a worktree not back | `removed` | `failed` | `not-attempted` | each pair's moved-aside and original path |
| `claude rm` failed, a worktree not back | `failed` | `not-attempted` | `not-attempted` | each pair's moved-aside and original path |
| Journal removal fails after a full restore | as the `claude rm` result | `not-attempted` | `not-attempted` | the journal's path |
| Recovery can't put a pair back | `not-attempted` | `not-attempted` | `not-attempted` | each pair's two paths |
| The journal is unsafe, or the sweep finds an unlisted moved-aside entry | `not-attempted` | `not-attempted` | `not-attempted` | the journal's path, or the entry's path |

The instance is `failed`, not `not-attempted`, when `claude rm` removed the
entry and a worktree isn't back: its agent entry is gone, so the instance can
no longer be resumed through Claude Code and its removal has in effect begun,
and the PRD's R9 fixes that outcome. Nothing further is removed in that case.

Every path a refusal names, including those read from a journal, passes
through the existing evidence scrubbing with a length bound, and a refusal
lists at most eight pairs with a count of the rest.

### Data Flow

1. `cleanupSession` takes the instance lock. If the instance is on disk and
   a journal exists, `recoverAside` puts back what it can. A clean recovery
   removes the journal and the run goes on; anything else refuses here.
2. The checks run, unchanged.
3. When `claude rm` will run and the instance is on disk, `planAside`
   picks names for `worktrees.toRemove()`, and `moveAside` writes the
   journal and renames. With no worktrees to move, no journal is written.
4. `removeClaudeSessionFunc` runs, with its 60-second limit.
5. `restore` runs however step 4 returned. It uses no context, so a
   cancelled or timed-out context doesn't stop it.
6. With every pair back, the journal is gone and the outcome of step 4
   decides: success goes on to `removeChecked`, the instance directory and
   the session record as today; failure refuses with nothing removed. With a
   pair not back, cleanup refuses and keeps the journal.

## Implementation Approach

### Phase 1: The aside set

Write `cleanup_aside.go` with the pair planning, the journal write, rewrite
and removal, the moves, the restore and the recovery, and export the
no-replace rename from `internal/workspace`. Unit-test it directly on a
temporary directory: name collisions with a file and a symlink, a target
that appears between planning and the move, a partial restore, each
recovery case, and each unsafe-journal case.

Deliverables:

- `internal/cli/cleanup_aside.go`, `internal/cli/cleanup_aside_test.go`
- `internal/workspace` exported `RenameNoReplace`

### Phase 2: Wire it into cleanup

Call `recoverAside` from `cleanupSession` and bracket the `claude rm` call in
`cleanupInstance`, mapping each outcome to the record table above. Extend the
cleanup test fixture with a `claude rm` fake that follows Claude Code's
measured rule (keeps the entry while the original worktree path exists,
removes it once the path is gone, never touches the moved-aside directory),
and add the PRD's acceptance tests, including the one that fails on the code
before the fix.

Deliverables:

- `internal/cli/cleanup.go`, `internal/cli/cleanup_test.go`

### Phase 3: Docs

Update the `niwa cleanup` long help, the program-results guide's account of
cleanup's order and outcomes, and the `cleanup-incomplete` reason text.

Deliverables:

- `internal/cli/cleanup.go` (help text), `docs/guides/program-results.md`,
  `internal/cli/reasons.go`

## Security Considerations

**The journal is input a later run acts on.** It's the only new thing cleanup
reads, and a journal another process edited could try to steer the renames
at paths outside the worker's worktrees. cleanup acts on a journal only when
it parses, carries version 1, and every pair's two paths are absolute and
clean, share one parent directory, and that parent sits inside the instance
directory with no symlink anywhere between the instance and the parent,
and every moved-aside name is the original name plus the `.cleanup-aside`
suffix, so a forged journal can't name an arbitrary directory. The file is
read with `O_NOFOLLOW` and capped at 64 KiB and 64 pairs, and written through
an exclusive 0600 temporary file. Recovery only renames, never deletes, and
every rename is no-replace and made relative to a parent directory opened
with `O_NOFOLLOW`, so a journal can't make cleanup overwrite, remove, or
reach outside the instance. Where the platform has no atomic no-replace
rename, cleanup moves nothing rather than fall back to check-then-rename.
Anything it doesn't accept refuses with the journal's path named and nothing
moved.

**The worker is the realistic adversary.** A dispatched worker is an agent
that can be steered by what it reads, and it can write anywhere in its
instance. Cleanup acts on what the worker left, so the checks above assume
the worker may have planted the journal, a moved-aside name, or a symlink.

**A lost journal.** If the journal is deleted while a worktree is moved
aside, git's discovery skips the moved worktree as prunable and the
unpushed-work scan wouldn't see it. The sweep of `.niwa/worktrees` for
unlisted moved-aside entries refuses in that case instead of letting a later
removal delete the instance with the work inside.

**Permission scope doesn't grow.** cleanup already removes the whole
instance. The new code renames directories inside it and writes one file in
its `.niwa` directory; it launches nothing beyond the existing `claude rm`
and uses no network. A symlink or file planted at a moved-aside name can't
redirect anything, because the no-replace rename refuses a taken name and
the removal that follows works on the original paths, which are checked as
they are today.

**No new dependency.** The no-replace rename already exists for instance
tombstones, built on `golang.org/x/sys`.

**Paths in refusals.** The refusal detail text now names absolute paths
under the instance, which can include the user's home directory. Other
cleanup refusals already name instance paths. Because other agents read
refusals too, every journal-derived path passes through the existing
evidence scrubbing with a length bound, and at most eight pairs are listed.

**Residual risk.** Renaming relative to a parent descriptor opened with
`O_NOFOLLOW` closes the window between checking a path and renaming in it.
Two risks remain and are accepted. A worker can plant a bad journal or a
moved-aside name and so block cleanup of its own instance until a person
removes it; the refusal names the file, and blocking is the safe failure.
The sweep covers only `.niwa/worktrees`, where niwa's hook makes worktrees;
a moved worktree elsewhere whose journal was deleted isn't caught, which
needs both a crash mid-run and the journal's deletion afterwards.

## Consequences

### Positive

- `niwa cleanup` removes the common dispatched worker, one with a clean
  niwa worktree, in one run.
- The "nothing removed when `claude rm` fails" guarantee survives, and the
  refusal now tells the person how to find out why.
- A crash, a hang or a cancelled run leaves either the original layout or a
  journal the next `niwa cleanup` acts on, so a worktree is never left renamed
  with nobody told.

### Negative

- Cleanup gains a second place that can refuse before its checks: a journal
  it can't act on stops every later run on that instance until someone deals
  with it.
- For the length of one `claude rm` call, a worktree isn't at its path. A
  tool that looks at the instance in that window (an editor, a file watcher)
  sees it vanish and come back.
- The fix depends on Claude Code's measured rule. If `claude rm` starts
  checking something else, the bracket stops helping, though it does no harm.

### Mitigations

- An unsafe journal refuses with the journal's path named, and a stuck pair
  refuses with its two paths named, so a person can rename the worktree back
  by hand and delete the journal. The refusal says so.
- The window is bounded by the 60-second limit on `claude rm`, and it happens
  only after the process listings have found no live worker.
- The test fake encodes the measured rule; if Claude Code changes, the
  refusal still names `claude rm <short id>` as the way to see why.
