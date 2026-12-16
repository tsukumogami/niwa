---
schema: prd/v1
status: Draft
problem: |
  niwa removes a session worktree when a person destroys it by command, when the
  agent's session leaves it, and when a worktree setup fails and is rolled back.
  All three trust a plain git status, which can't see ignored files or commits
  on a detached HEAD, so that work is deleted with the worktree. The setup
  rollback is the worst case: niwa excludes its own files before any step can
  fail, so a step that wrote only into ignored paths leaves a tree that reads
  clean and is deleted (niwa#285).
goals: |
  Every worktree removal asks niwa's removal rule whether the worktree holds work
  and keeps it, naming the reason, when the rule keeps. A failed setup reports
  its failure and never deletes what its steps wrote. A worktree holding nothing
  but what niwa put there is still removed when its session ends.
upstream: docs/briefs/BRIEF-worktree-removal-keeps-work.md
source_issue: 285
---

# PRD: worktree removal keeps work

## Status

Draft

## Problem Statement

niwa removes a session's linked worktree in three situations. A person runs
`niwa worktree destroy` (or its alias `niwa session destroy`) on a session, a
worktree id or a path. Claude Code's `WorktreeRemove` or `SubagentStop` hook
fires when an agent's session leaves the worktree, and niwa tears it down. A
`WorktreeCreate` hook's setup fails after the worktree exists, and niwa rolls
back what it made. In all three the only guard between "this worktree holds
something" and a recursive delete is whether `git status --porcelain` prints
anything, plus `git branch -d` on the session branch.

That guard is blind to two kinds of work. It doesn't list git-ignored files, and
niwa excludes every file it installs into a worktree before any setup step that
can fail runs, so a fresh worktree reads clean by construction. A workspace
worktree-hook script that writes a generated config or a dependency tree into an
ignored path and then fails leaves a tree that reads clean, and the rollback
deletes it. A step that wrote an unignored file instead survives. The same
blindness reaches a person's or an agent's own ignored files, such as a
`.env.local` or notes, at session end and on the destroy command. The guard also
can't see a commit made on a detached HEAD: `git branch -d` protects only the
session branch, so a commit no ref points at is lost with the worktree.

niwa already answers "does this hold work?" for whole instances with its removal
rule, which reap, retire and an instance rollback consult. The rule reads
ignored files under the workspace's `[session.removal] ignored_files` setting,
commits no remote holds, and more, and it names the check that kept a unit. The
background sweep of hook worktrees applies a stricter unchanged check of its
own, and so does `SubagentStop`. The command, the `WorktreeRemove` teardown and
the setup rollback use neither, so one worktree can be something a reap would
keep and something a session's end deletes. Asking git status for ignored files
isn't a fix: every delegated worktree holds niwa's own ignored files, so every
one would read dirty and none would be cleaned up.

## Goals

A developer whose worktree holds something niwa's removal rule counts as work
finds it on disk after any worktree removal, and sees one line naming the
worktree and the reason it stayed, in the words niwa uses when it keeps an
instance.

When a worktree setup fails, the developer and the agent see the failure, and
the files the failing step wrote are still there to inspect.

A worktree holding nothing beyond what niwa installed still goes away when its
session ends, so keeping work doesn't come at the price of orphaned worktrees.

## User Stories

- As a developer whose agent asked for a worktree, when a workspace setup step
  writes a file into an ignored path and a later step fails, I want the hook to
  report the failure and leave that file on disk, so that I can see what the
  step produced and fix the setup.
- As a developer in a workspace that marks ignored files unique, when my agent's
  session ends after it wrote notes into an ignored file, I want the worktree
  kept with a line naming why, so that the notes aren't deleted silently.
- As a developer who committed a fix on a detached HEAD in my session worktree,
  when I run `niwa worktree destroy` without `--force`, I want niwa to refuse and
  name the commit no ref holds, so that I can save it before forcing.
- As a developer whose agent never wrote anything in its worktree, when its
  session ends, I want the worktree and its session branch removed as today, so
  that nothing piles up for me to clean by hand.

## Requirements

### Functional

- **R1. One rule for every worktree removal.** The destroy command (every
  target form: session, worktree id, path), the `WorktreeRemove` teardown, the
  `SubagentStop` teardown and the failed-`WorktreeCreate` rollback each ask
  niwa's removal rule whether the worktree holds work before removing it, and
  remove nothing when the rule keeps. The verdict is about the one worktree
  being removed, not the whole instance around it.
- **R2. The rule's own checks decide.** The keep decision for a worktree comes
  from the removal rule's existing checks and their evidence words (the
  repository check for commits, the outside or ignored-file classification for
  files), not from a separate worktree-only test. Worktree removal doesn't
  change those checks or the rule's inputs, including how the rule learns
  whether a unit's sessions have ended. If the worktree verdict can't be had
  without changing the function that holds that input, the design names it as
  an open risk.
- **R3. Ignored files the workspace marks unique keep.** With `[session.removal]
  ignored_files = "unique"`, a worktree holding an ignored file that niwa didn't
  install is kept by every removal in R1.
- **R4. A commit no ref holds keeps.** A worktree whose HEAD is detached at a
  commit that no branch, tag or remote ref holds is kept by every removal in R1.
- **R5. Commits on a surviving branch don't keep.** A commit reachable from the
  session branch, which the removal already leaves in place when it holds
  unmerged commits, doesn't by itself keep the worktree. The branch is the
  record of that work, as it is today.
- **R6. niwa's own files don't keep.** The files niwa installs into a worktree
  (its context, settings, hooks, environment files and session records) don't
  count as work, under either `ignored_files` setting. A worktree holding only
  those, unchanged, reads as holding nothing.
- **R7. A kept worktree is named with its reason.** Each keep prints one line on
  standard error naming the worktree and the rule check that kept it with its
  evidence, in the form niwa uses for a kept instance. Path and evidence text
  pass niwa's existing scrub before printing.
- **R8. The command reports a keep as a refusal.** `niwa worktree destroy`
  without `--force` exits non-zero when it keeps any worktree it was asked to
  remove, and leaves that worktree's session record active so a later destroy
  or sweep can try again. `--force` still removes the worktree.
- **R9. Hook teardowns never fail the session.** The `WorktreeRemove` and
  `SubagentStop` teardowns keep a worktree the rule keeps, print the kept line,
  and still exit 0, as these hooks do today.
- **R10. A failed setup leaves what its steps wrote.** When `WorktreeCreate`
  setup fails after the worktree exists, the hook exits non-zero with an error
  naming the original cause and whether the worktree was kept or removed. Any
  file that appeared or changed in the worktree after niwa finished installing
  its own files is left on disk with the worktree, whatever the workspace's
  `ignored_files` setting, since nobody has yet decided whether that output is
  disposable.
- **R11. A failed setup with nothing to keep removes the worktree.** When the
  rule keeps nothing and no setup step left a file (R10), the rollback removes
  the worktree, its session record and its session branch, as it does today.
- **R12. An empty worktree's session end removes it.** A worktree that holds
  only niwa's own files (R6), on a session branch with no commits of its own, is
  removed with its branch when `WorktreeRemove` or `SubagentStop` fires, with no
  kept line.

### Non-functional

- **R13. Fail toward keeping.** Anything the rule can't decide for a worktree
  (a git error, an unreadable configuration, a remote it can't reach, a deadline
  that expires) keeps the worktree and names why. No removal in R1 deletes on a
  verdict it couldn't reach.
- **R14. Bounded in a hook.** The rule's verdict in a hook path runs under a
  deadline no longer than the hook's own, and an expired deadline keeps (R13).
- **R15. Merged behavior unchanged.** Release-by-proof, the filtered `PATH`
  removal commands run with, the 24-hour idle-grace floor and the attach lock
  being released only after the recorded path is checked behave as they do now.
- **R16. Scratch-only reproduction.** Each case in the acceptance criteria is
  reproduced by an automated test that builds its repository, worktree and
  workspace in a temporary directory and touches no real session, instance or
  path on the host.

## Acceptance Criteria

- [ ] A test creates a session worktree in a scratch workspace with
  `ignored_files = "unique"`, writes an ignored file that niwa didn't install,
  and runs the destroy command without `--force`: the worktree and the file are
  still on disk, the command exits non-zero, the session record is still active,
  and standard error carries one kept line naming the worktree and the rule
  check.
- [ ] The same worktree state, torn down through the `WorktreeRemove` path, is
  kept with the same kept line, and the hook exits 0.
- [ ] The same worktree state, torn down through the `SubagentStop` path, is
  kept, and the hook exits 0.
- [ ] A test detaches a session worktree's HEAD, commits on it, and runs each of
  the destroy command, the `WorktreeRemove` teardown and the failed-setup
  rollback: each keeps the worktree, the commit is still reachable in the
  repository, and the kept line names the repository check.
- [ ] A test makes a workspace worktree-hook step write a file into an ignored
  path and then fail during `WorktreeCreate`, with `ignored_files` at its
  default: the hook exits non-zero, its error names the original cause and says
  the worktree was kept, and the file is still on disk.
- [ ] A test makes `WorktreeCreate` setup fail before any step writes a file:
  the hook exits non-zero naming the cause and says the worktree was removed;
  the worktree directory, its session record's active status and its session
  branch are gone.
- [ ] A test creates a session worktree holding only niwa's installed files,
  with `ignored_files = "unique"`, and fires `WorktreeRemove`: the worktree and
  its session branch are removed and no kept line is printed. The same holds
  under the default setting.
- [ ] A test commits on the session branch in a worktree that holds nothing
  else and fires `WorktreeRemove`: the worktree is removed, the session branch
  and its commit remain, and the existing branch warning is printed.
- [ ] A test makes the rule's verdict fail (for example, an unreadable
  workspace configuration) on each removal in R1: the worktree is kept and the
  kept line names the reason.
- [ ] The destroy command with `--force` on a worktree the rule would keep
  removes it.
- [ ] The existing tests for release-by-proof, the filtered removal `PATH`, the
  idle-grace floor and the attach-lock path check pass unchanged.
- [ ] Every new test builds its fixtures under a temporary directory, and none
  reads or writes outside it apart from the git binary.

## Out of Scope

- **Instance removal.** `niwa destroy`, `niwa reap`, `niwa cleanup` and `niwa
  retire` already consult the removal rule for whole instances; nothing about
  them changes here.
- **The rule's checks and inputs.** Worktree removal calls the rule as it is.
  How the rule learns whether a unit's sessions have ended is being changed
  separately and isn't touched here.
- **The background sweep of hook worktrees.** It already applies a stricter
  unchanged check during `niwa reap`, and it keeps that check.
- **Forced removal.** `--force` still discards a worktree whatever it holds.
- **`niwa worktree create`'s own failure path.** It keeps the worktree and tells
  the person to re-sync; it never rolls back, so it has nothing to fix.
- **The bootstrap rollback in `niwa init`.** It tears down its own scratch
  session with a forced removal while bootstrapping a new workspace, which isn't
  a session worktree anyone has worked in.
- **Worktrees niwa didn't create**, such as Claude Code's own
  `.claude/worktrees/` checkouts.

## Known Limitations

- With `ignored_files = "unique"`, a build or dependency tree an agent produced
  keeps its worktree at session end unless the workspace declares it disposable
  or as a build tree. That's the rule's existing behavior for instances, applied
  to worktrees.
- When a remote can't be reached, the commit check can't prove a detached
  commit is held elsewhere, so the worktree is kept (R13). Offline session ends
  may leave worktrees a later destroy or reap removes.

## Decisions and Trade-offs

- **A failed setup with nothing to keep removes the worktree.** Alternatives:
  keep every failed-setup worktree for inspection, or keep only the empty ones.
  Chosen: remove when the rule keeps nothing and no step left a file. The agent
  never enters a worktree whose create failed, Claude Code doesn't hand it the
  path, and the hook's error already carries the cause, so an empty leftover has
  no reader and only adds the orphans the original rollback exists to prevent.
  A failure that left output is kept (R10), which is the case worth inspecting.
- **Setup output keeps the worktree whatever `ignored_files` says.** The rule
  under its default lets ignored files go, which would delete exactly what
  niwa#285 reports. Alternatives: rely on the rule's verdict alone, or require
  workspaces to set `ignored_files = "unique"`. Chosen: R10 keeps anything a
  step wrote on the failure path, because nobody has looked at that output and
  the cost of keeping one worktree is small.
- **Commits on the session branch don't keep the worktree.** The rule would
  keep a unit whose branch holds commits no remote has. Alternatives: keep the
  worktree too, or rely on the branch that removal already leaves in place.
  Chosen: rely on the branch (R5). The work survives, removal stays as it is
  today for committed work, and keeping every committed-but-unpushed worktree
  would bring back orphan accumulation.
- **niwa's own files are recognized, not ignored wholesale.** Asking git status
  for ignored files would make every worktree read dirty. Alternatives: exclude
  every ignored path from the check, or record what niwa installs. Chosen: R6
  requires niwa's own installed files to read as niwa's, so only files niwa
  didn't install can keep a worktree.
- **The verdict covers one worktree.** Judging the whole instance would let a
  sibling worktree's commits or the instance's own files keep an unrelated
  worktree. R1 scopes the verdict to the worktree being removed; how the rule's
  checks are pointed at one worktree is for the design.
