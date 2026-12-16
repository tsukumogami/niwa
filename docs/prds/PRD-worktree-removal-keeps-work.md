---
schema: prd/v1
status: In Progress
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
absorbed:
  - docs/briefs/BRIEF-worktree-removal-keeps-work.md
source_issue: 285
---

# PRD: worktree removal keeps work

## Status

In Progress

Absorbed [BRIEF-worktree-removal-keeps-work](docs/briefs/BRIEF-worktree-removal-keeps-work.md); carried in Absorbed Brief.

## Absorbed Brief

The feature exists because three of niwa's worktree removals (the destroy
command, the teardown when an agent's session leaves its worktree, and the
rollback of a failed setup) decide a worktree holds nothing from a plain git
status, which can't see ignored files or a commit on a detached HEAD. niwa#285
showed the sharpest form: niwa excludes its own files before any setup step can
fail, so a step that fails after writing into an ignored path leaves a tree that
reads clean, and the rollback deletes its output. The better-behaved the step,
the more certainly that output is lost. This document's Problem Statement states
the gap in full, including why asking git status for ignored files isn't a fix.

The outcome asked for is that whatever niwa's removal rule counts as work
survives every worktree removal, with a line naming why, in the words niwa
already uses for a kept instance; that a failed setup says it failed and leaves
what its steps wrote; and that a worktree holding nothing still goes away when
its session ends. That's this document's Goals.

The journeys (a setup step failing after writing files, a session ending with
ignored work in a workspace that marks ignored files unique, a person destroying
a worktree that holds a detached commit, and an empty worktree's session
ending) are the User Stories, with destroy by id or path and a failed setup
with nothing to keep added as their own stories.

The boundary held the feature to worktree removal calling the removal rule as it
is: instance removal, the rule's own checks and inputs (how it learns a unit's
sessions have ended above all), the protections removal already relies on, the
background sweep, forced removal and worktrees niwa didn't create are out. The
Requirements and Out of Scope carry that line. The rule's current shape and
inputs are in `docs/designs/current/DESIGN-session-removal-keep.md` and
`docs/designs/current/DESIGN-removal-verdict-inputs.md`, and the worktree
lifecycle and delegated hooks in `docs/guides/worktree.md`.

## Problem Statement

niwa removes a session's linked worktree in three situations. A person runs
`niwa worktree destroy` (or its alias `niwa session destroy`) on a session, a
worktree id or a path. Claude Code's `WorktreeRemove` or `SubagentStop` hook
fires when an agent's session leaves the worktree, and niwa tears it down. A
`WorktreeCreate` hook's setup fails after the worktree exists, and niwa rolls
back what it made. For the destroy command, the `WorktreeRemove` teardown and
the setup rollback, the only guard between "this worktree holds something" and
a recursive delete is whether `git status --porcelain` prints anything, plus
`git branch -d` on the session branch. `SubagentStop` adds a stricter unchanged
check, described below.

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
commits no remote holds, and more, and it names the check that kept a unit. Two
worktree paths already go further than git status: the background sweep of hook
worktrees during `niwa reap`, and the `SubagentStop` teardown, both apply an
unchanged check that compares the worktree's ignored files against a
fingerprint niwa records once setup succeeds, and keep a worktree whose HEAD or
branch moved. Neither consults the removal rule. The command, the
`WorktreeRemove` teardown and the setup rollback use neither the rule nor the
unchanged check, so one worktree can be something a reap would keep and
something a session's end deletes. Asking git status for ignored files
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
- As an agent whose worktree request failed before any setup step wrote
  anything, I want the hook's error to name the cause, and the half-made
  worktree, its record and its branch gone, so that the failure leaves no orphan
  behind.
- As a developer cleaning up by hand, when I destroy a worktree by its id or its
  path rather than by session, I want the same keep and the same kept line as
  destroying it by session, so that the form I typed doesn't decide whether my
  work survives.

## Requirements

### Functional

- **R1. One rule for every worktree removal.** The destroy command (every
  target form: session, worktree id, path), the `WorktreeRemove` teardown, the
  `SubagentStop` teardown and the failed-`WorktreeCreate` rollback each ask
  niwa's removal rule whether the worktree holds work before removing it, and
  remove nothing when the rule keeps. The verdict is about the one worktree
  being removed, not the whole instance around it: a sibling worktree's files
  or commits, or the instance's own files, never keep it. `SubagentStop` keeps
  its existing unchanged check as well; a worktree either one keeps stays.
- **R2. The rule's own checks decide.** The keep decision for a worktree comes
  from the removal rule's existing checks and their evidence words (the
  repository check for commits, the outside or ignored-file classification for
  files), not from a separate worktree-only test. Worktree removal doesn't
  change those checks or the rule's inputs, including how the rule learns
  whether a unit's sessions have ended. If the worktree verdict can't be had
  without changing the function that holds that input, the design names it as
  an open risk.
- **R3. Ignored files the workspace marks unique keep.** An ignored file here
  is one the repository's own ignore rules match (its `.gitignore` files,
  `.git/info/exclude` and an excludes file its own configuration names),
  the files the rule reads as ignored; a file only the user's global excludes
  match counts as untracked (R3a, Known Limitations). With `[session.removal]
  ignored_files = "unique"`, a worktree holding an ignored file that niwa didn't
  install is kept by every removal in R1. Under the default setting the rule
  lets such a file go, so the destroy command and `WorktreeRemove` remove it
  as they do today; `SubagentStop`'s unchanged check and the failed-setup rule
  (R10) still keep it.
- **R3a. What git status keeps today stays kept.** A worktree with uncommitted
  changes to tracked files, or with untracked files git doesn't ignore, is kept
  by every removal in R1, under either `ignored_files` setting, as the
  `git status` guard keeps it now. Whether the rule or the existing guard
  supplies that keep is for the design.
- **R4. A commit no ref holds keeps.** A worktree whose HEAD is detached at a
  commit that no local branch, tag or remote-tracking ref in the repository
  reaches is kept by every removal in R1. A detached HEAD at a commit some such
  ref reaches doesn't keep by itself.
- **R4a. Only this worktree's stashes keep.** The stash is shared by every
  worktree of a repository, so a stash entry keeps the worktree only when its
  message names the worktree's session branch (or, while the worktree's HEAD
  is detached, names no branch), as `SubagentStop`'s unchanged check already
  matches entries. A stash made in a sibling worktree or in the main clone
  never keeps it.
- **R5. Commits on a surviving branch don't keep.** A commit reachable from the
  session branch, which the removal already leaves in place when it holds
  unmerged commits, doesn't by itself keep the worktree on the destroy command,
  `WorktreeRemove` or the setup rollback. The branch is the record of that
  work, as it is today. `SubagentStop`'s unchanged check still keeps a
  worktree whose branch moved, as it does now. "Commits of its own" means
  commits the session branch holds beyond the base commit the worktree was
  created from.
- **R6. niwa's own files don't keep.** The files niwa installs into a worktree
  (its context, settings, hooks, environment files and session records) don't
  count as work, under either `ignored_files` setting. A worktree holding only
  those, unchanged, reads as holding nothing. A niwa-installed file whose
  contents changed after installation is treated as any other ignored file the
  workspace's setting governs: it keeps under `unique` and doesn't under the
  default, except where R10 or `SubagentStop`'s unchanged check keeps it.
  niwa's own files are known by a record of what it installed: niwa records
  the worktree's ignored files and their contents when setup succeeds on
  every create path (the `WorktreeCreate` hook, `niwa worktree create` and
  `niwa session create`), and updates the entries for the files it rewrites
  when `niwa worktree apply`, or `niwa apply` run inside the worktree,
  re-syncs it. An instance-wide `niwa apply` already records each file it
  rewrites in a worktree, with its hash, among the instance's managed files,
  which the rule reads as niwa's; it updates the record only for the plugin
  skills it re-delivers, which the managed files don't cover. Re-delivered
  plugin skills count as files niwa rewrote on every re-sync. Output a
  workspace setup script wrote during a successful create is part of that
  record. An update never absorbs a file niwa didn't write in that re-sync,
  so a person's or an agent's ignored file stays theirs. A directory git
  reports as one ignored entry (such as `.niwa/`) reads as niwa's only when
  every file under it is in the record unchanged. The runtime files niwa
  writes into a worktree's `.niwa/` after setup are niwa's whatever the
  record says: the attach lock `niwa session attach` creates and never
  deletes (`.niwa/attach.lock`), and the attach state (`.niwa/attach.state`,
  or its `.tmp` staging copy) once the process that wrote it has exited. A
  worktree that was attached to and then detached reads as holding nothing
  more than before. An attach state whose holder is still running is not
  niwa's, so a destroy under `unique` keeps the worktree while a session is
  attached to it.
- **R7. A kept worktree is named with its reason.** Each keep the rule makes
  prints one line on standard error in the form niwa prints for a kept
  instance: `niwa: kept <worktree>: <check> check: <evidence>`. For a
  worktree `<check>` is always `repository`: its keeps all come from the
  rule's repository check, including a git call, a walk or a ref read that
  failed (R13), which print `niwa: kept <worktree>: repository check:
  <evidence>` with the failure as the evidence. Only a verdict that never
  ran, because the workspace root, its configuration or its removal settings
  couldn't be read or the deadline expired (R13, R14), prints
  `niwa: kept <worktree>: <reason>`. `<worktree>` is the
  worktree's path relative to its instance (such as
  `.niwa/worktrees/niwa-1a2b3c4d`), short enough that the scrub's length cap
  never cuts the part that tells two worktrees apart. The worktree name and the
  evidence or reason pass niwa's existing evidence scrub (control characters
  removed, length capped) before printing. `SubagentStop`'s existing notice for
  a keep by its unchanged check stays as it is.
- **R8. The command reports a keep as a refusal.** `niwa worktree destroy`
  without `--force` exits non-zero when it keeps any worktree it was asked to
  remove, and leaves that worktree's session record active so a later destroy
  or sweep can try again. When it was asked to remove several worktrees (a
  session with more than one), it still removes the ones the rule lets go,
  keeps the rest, and exits non-zero if it kept any. `--force` still removes
  the worktree.
- **R9. Hook teardowns never fail the session.** The `WorktreeRemove` and
  `SubagentStop` teardowns keep a worktree the rule keeps, print the kept line,
  leave its session record active, and still exit 0, as these hooks do today.
- **R10. A failed setup leaves what its steps wrote.** When `WorktreeCreate`
  setup fails after the worktree exists, the hook exits non-zero with an error
  naming the original cause and whether the worktree was kept or removed. Any
  file that appeared, disappeared or changed contents in the worktree after
  niwa finished installing its own files is left on disk with the worktree,
  whatever the workspace's `ignored_files` setting and whether git ignores the
  file, since nobody has yet decided whether that output is disposable. The
  baseline is the worktree's file set and contents at the moment niwa's own
  installation ends and before the first workspace setup step runs; a kept
  worktree's line names the first changed path.
- **R11. A failed setup with nothing to keep removes the worktree.** When the
  rule keeps nothing and no setup step left a file (R10), the rollback removes
  the worktree directory and its session branch and marks its session record
  ended, as it does today. When setup fails before niwa's own installation
  ends, no workspace step has run and only niwa has written into the
  worktree, so everything it holds at the rollback counts as niwa's and the
  worktree is removed unless the rule keeps it for another reason. One case
  still keeps: a failure that comes before niwa has recorded its git
  excludes can leave a niwa file git doesn't ignore, and the existing
  `git status` guard keeps that worktree (R3a), with an error ending
  `(the worktree was kept: it has uncommitted changes)`, the same form every
  kept rollback uses.
- **R12. An empty worktree's session end removes it.** A worktree that holds
  only niwa's own files (R6), on a session branch with no commits of its own, is
  removed with its branch when `WorktreeRemove` or `SubagentStop` fires, with no
  kept line. A file only the user's global excludes ignore isn't niwa's, so a
  worktree holding one isn't empty (R3).

### Non-functional

- **R13. Fail toward keeping.** Anything the rule can't decide for a worktree
  (a git error, an unreadable configuration, a remote it can't reach, a deadline
  that expires) keeps the worktree and names why, in the line form R7 gives
  that case. No removal in R1 deletes on a verdict it couldn't reach.
- **R14. Bounded in a hook.** The rule's verdict in a hook path runs under a
  deadline no longer than the 30-second budget niwa's removal gate already
  uses, and an expired deadline keeps the worktree with a reason that says the
  verdict timed out (R13). Tests can shorten the deadline.
- **R15. Merged behavior unchanged.** Release-by-proof, the filtered `PATH`
  removal commands run with, the 24-hour idle-grace floor and the attach lock
  being released only after the recorded path is checked behave as they do now.
- **R16. Scratch-only reproduction.** Each case in the acceptance criteria is
  reproduced by an automated test that builds its repository, worktree and
  workspace in a temporary directory and touches no real session, instance or
  path on the host. The test points `HOME`, the XDG directories and niwa's own
  state and jobs roots at that temporary directory.

## Acceptance Criteria

Destroy command and hooks, unique ignored files (R1, R3, R7, R8, R9):

- [ ] A test creates a session worktree in a scratch workspace with
  `ignored_files = "unique"`, writes an ignored file that niwa didn't install,
  and runs `niwa worktree destroy` without `--force` by session: the worktree
  and the file are still on disk, the command exits non-zero, the session
  record is still active, and standard error carries one line
  `niwa: kept <worktree>: repository check: ...` naming the file (the rule
  judges a loose file inside a work tree under its repository check).
- [ ] The same case passes when the target is the worktree id, the worktree
  path, and when the command is run as `niwa session destroy`.
- [ ] The same worktree state, torn down through `WorktreeRemove`, is kept with
  the same kept line, the session record stays active, and the hook exits 0.
- [ ] The same worktree state, torn down through `SubagentStop`, is kept, the
  session record stays active, stderr names the worktree and why it was kept,
  and the hook exits 0.
- [ ] A failed `WorktreeCreate` whose setup step wrote that ignored file under
  `unique` keeps the worktree and the file.
- [ ] Under the default `ignored_files`, a person's ignored file that niwa
  didn't install doesn't keep the worktree on the destroy command or on
  `WorktreeRemove`: both remove it.

Uncommitted and unignored changes (R3a):

- [ ] A test leaves an untracked, unignored file in a session worktree and
  another test modifies a tracked file; under the default `ignored_files`, the
  destroy command without `--force`, `WorktreeRemove`, `SubagentStop` and the
  failed-setup rollback each keep the worktree.

Detached commits (R4):

- [ ] A test detaches a session worktree's HEAD, commits on it, and runs each of
  the destroy command, `WorktreeRemove`, `SubagentStop` and the failed-setup
  rollback: each keeps the worktree, the commit is still reachable in the
  repository, and the destroy and `WorktreeRemove` kept lines read
  `repository check`.
- [ ] A test detaches HEAD at a commit a local branch already reaches, with
  nothing else in the worktree, and runs the destroy command and
  `WorktreeRemove`: both remove the worktree.

One worktree's verdict (R1, R4a):

- [ ] A test makes two session worktrees in one instance, gives the first a
  unique ignored file and a detached commit, and leaves the second empty:
  `WorktreeRemove` on the second removes it, and the first is untouched.
- [ ] A test stashes a change in a sibling worktree and another in the main
  clone, then destroys an empty session worktree of the same repository: it
  is removed. A stash entry made from the worktree's own session branch keeps
  it with a `repository check` kept line naming the stash.

Multiple targets (R8):

- [ ] A test destroys a session holding two worktrees, one the rule keeps and
  one it doesn't: the unkept one is removed, the kept one stays with its record
  active, one kept line is printed, and the command exits non-zero.

Failed setup (R10, R11):

- [ ] A test makes a workspace worktree-hook step write a file into an ignored
  path and then fail during `WorktreeCreate`, with `ignored_files` at its
  default: the hook exits non-zero, its error names the original cause and says
  the worktree was kept, and the file is still on disk.
- [ ] The same holds when the step instead writes an unignored file, and when it
  changes the contents of a file niwa installed.
- [ ] A test makes `WorktreeCreate` setup fail at the boundary, after niwa's
  own installation and git excludes are done and before the first workspace
  setup step runs: the hook exits non-zero naming the cause and says the
  worktree was removed; the worktree directory and its session branch are
  gone and its session record is marked ended.
- [ ] A test makes niwa's own installation fail partway, after niwa has
  written some of its files and while git ignores all of them: the worktree,
  its branch and record are removed in the same way, under `ignored_files =
  "unique"` too.
- [ ] A test makes niwa's installation fail before it records its git
  excludes, leaving a niwa file git doesn't ignore: the hook exits non-zero
  naming the cause and ending `(the worktree was kept: it has uncommitted
  changes)`, and the worktree is on disk.

Empty worktrees and the session branch (R5, R6, R12):

- [ ] A test creates a session worktree holding only niwa's installed files,
  with `ignored_files = "unique"`, and fires `WorktreeRemove`: the worktree and
  its session branch are removed and no kept line is printed. The same holds
  under the default setting, and when `SubagentStop` fires instead.
- [ ] Under `unique`, a session worktree whose only change is an edit to a
  niwa-installed ignored file is kept by `WorktreeRemove` with a
  `repository check` kept line.
- [ ] A test commits on the session branch in a worktree that holds nothing
  else and fires `WorktreeRemove`: the worktree is removed and the session
  branch and its commit remain. (The hook teardown prints no branch warning,
  as today.)

What niwa recorded as its own (R6):

- [ ] A worktree made by `niwa worktree create`, holding only niwa's
  installed files, is removed by `niwa worktree destroy` under `unique` with
  no kept line.
- [ ] After `niwa apply` and, separately, `niwa worktree apply` rewrite
  niwa's files in a worktree with different contents, destroy under `unique`
  still removes a worktree holding only niwa's files; an ignored file the
  agent wrote before the re-sync still keeps it.
- [ ] A directory git reports as one ignored entry, every file under it
  niwa's and unchanged, doesn't keep under `unique`; a file added under it
  keeps, with the kept line naming the directory.

Kept-line scrub (R7):

- [ ] A test keeps a worktree whose kept file's name carries a control
  character: the printed line has the control character removed.

Undecidable verdicts and the deadline (R13, R14):

- [ ] A test makes the workspace configuration unreadable and runs each of the
  destroy command, `WorktreeRemove`, `SubagentStop` and the failed-setup
  rollback: each keeps the worktree, and the kept line names the reason.
- [ ] A test makes git fail for the worktree's repository and runs the destroy
  command and `WorktreeRemove`: each keeps the worktree with a
  `repository check` kept line whose evidence carries the git failure.
- [ ] A test shortens the hook deadline and makes the verdict outlast it: the
  `WorktreeRemove` teardown keeps the worktree with a reason that says the
  verdict timed out, and exits 0.

Forced removal and merged behavior (R8, R15):

- [ ] The destroy command with `--force`, given a worktree id or
  `--by-path`, on a worktree the rule would keep removes it. (A session
  target with `--force` is refused with exit 2, as today.)
- [ ] The existing tests for release-by-proof, the filtered removal `PATH`, the
  idle-grace floor and the attach-lock path check pass unchanged.

Scratch isolation (R16):

- [ ] Every new test builds its fixtures under a temporary directory and sets
  `HOME`, the XDG directories and niwa's state and jobs roots to it, so nothing
  it reads or writes, apart from the git binary, sits outside it.

## Out of Scope

- **Instance removal.** `niwa destroy`, `niwa reap`, `niwa cleanup` and `niwa
  retire` already consult the removal rule for whole instances; nothing about
  them changes here.
- **The rule's checks and inputs.** Worktree removal calls the rule as it is.
  How the rule learns whether a unit's sessions have ended was changed
  separately (niwa PR #1056, merged) and isn't touched here.
- **The background sweep of hook worktrees.** It already applies the rule and
  a stricter unchanged check during `niwa reap`, and nothing about it changes.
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
- When the rule's commit check has to ask a remote and can't reach it, it
  can't prove a detached commit is held elsewhere, so the worktree is kept
  (R13). Offline session ends may leave worktrees a later destroy or reap
  removes.
- A worktree created before niwa recorded what it installs has no such
  record, so under `unique` its own niwa files keep it until a person
  destroys it with `--force` or re-syncs it with `niwa worktree apply`, which
  records the files it writes.
- A setup script that writes new files when a re-sync runs it again doesn't
  have that output added to the record, so under `unique` the worktree is
  kept afterwards. Only files niwa itself wrote in the re-sync are recorded.
- A file only the user's global excludes ignore (`.DS_Store`, `.envrc`,
  `.idea/`, editor swap files matched by `~/.config/git/ignore` or a global
  `core.excludesFile`) keeps its worktree under either `ignored_files`
  setting, because the rule's git doesn't read global configuration. Today's
  `git status` guard reads such a file as ignored, so this is a change for
  those worktrees. The instance rule and `niwa reset` already behave this
  way; adding the pattern to the repository's `.gitignore` or
  `.git/info/exclude` clears it.
- `SubagentStop` stays stricter than the other removals: its unchanged check
  keeps a worktree whose session branch moved or whose ignored files changed,
  under either setting. That's today's behavior, kept.

## Decisions and Trade-offs

- **A failed setup with nothing to keep removes the worktree.** Alternatives:
  keep every failed-setup worktree for inspection, or keep only the empty ones.
  Chosen: remove when the rule keeps nothing and no step left a file. The agent
  never enters a worktree whose create failed, Claude Code doesn't hand it the
  path, and the hook's error already carries the cause, so an empty leftover has
  no reader and only adds the orphans the original rollback exists to prevent.
  A failure that left output is kept (R10), which is the case worth inspecting.
  A failure before niwa's installation ends is removed the same way, because
  only niwa has written there, so nothing in it can be anyone's work; the one
  exception, a niwa file git doesn't ignore yet, stays kept by today's
  `git status` guard rather than by forcing past it (R11).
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
