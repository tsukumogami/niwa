---
schema: design/v1
status: Planned
problem: |
  Four removals of one session worktree (destroy, the WorktreeRemove and
  SubagentStop teardowns, and the failed-WorktreeCreate rollback) guard the
  delete with worktree.DestroySession's bare git status and git branch -d.
  Neither sees ignored files or a commit on a detached HEAD. The removal rule
  that sees both, removal.Evaluate, judges whole instances and can't be
  pointed at one linked worktree as it stands.
decision: |
  A new removal.Env.EvaluateWorktree runs the sweep's single-worktree
  evaluation (walk, configuration check, ref record), factored into an
  unexported helper that also returns the walk and member repositories, and
  then the repository check's own read of that worktree, narrowed to the
  worktree's detached HEAD, its per-worktree refs and the stash entries made
  from its session branch, with a detached commit any local ref reaches let
  go. A predicate the cli builds on the worktree package's fingerprints tells
  it which files are niwa's unchanged ones; an ignored directory reported as
  one entry is expanded and counts as niwa's only when every file under it
  does. niwa records that baseline on every create path and updates it for
  the files a re-sync rewrites. One cli helper calls the verdict before
  DestroySession in the destroy command, both hook teardowns and the
  failed-create rollback, prints keeps in the rule's kept-line form, and
  hands DestroySession the swept remover. The rollback keeps on any change
  against an in-memory fingerprint taken between niwa's install and the
  first workspace hook script; a failure before that point fingerprints at
  rollback time, since only niwa has written there.
rationale: |
  Reusing the sweep's evaluation and the repository check's read keeps the
  rule's evidence and its hardening (no-follow walk, configuration check,
  filtered git environment, ref re-read before delete) without judging
  siblings, the shared branches, other worktrees' stashes or the instance's
  files. Evaluating the instance and filtering, or making the worktree its
  own unit, would either leak those in or change the rule's inputs. A
  predicate keeps the removal package free of the worktree package, as its
  import-boundary test requires. The design touches no removal gate,
  session facts or Evaluate input. The sessions-ended change (niwa PR
  #1056) has landed on main and edited the removal gate, the pass files and
  the session config, none of which this design touches, and neither
  sweep.go nor repo.go, which it does; no overlap remains.
upstream: docs/prds/PRD-worktree-removal-keeps-work.md
decision_provenance: inline-resolved
---

# DESIGN: worktree removal keeps work

## Status

Planned

## Context and Problem Statement

Every removal of a niwa session worktree ends in `worktree.DestroySession`
(`internal/worktree/worktree.go`). Without force it takes the attach lock,
asks `worktreeHasUncommittedChanges` (a `git status --porcelain` with no
`--ignored`), removes the worktree through the remover its caller passes, and
then tries `git branch -d` on the session branch, leaving the branch with a
warning when it holds unmerged commits. Four callers reach it without force:

- `destroySessionWorktrees` in `internal/cli/worktree_destroy_resolve.go`
  and `destroyOneWorktree` in `internal/cli/session_lifecycle_cmd.go`,
  behind `niwa worktree destroy` and its alias `niwa session destroy`, for a
  session, a worktree id or a path;
- `teardownHookSession` in `internal/cli/session_from_hook_cmd.go`, behind the
  `WorktreeRemove` hook and, after its own unchanged check, `SubagentStop`;
- `reconcileFailedHookCreate` in the same file, the rollback when
  `WorktreeCreate`'s content install fails after the worktree exists.

Two kinds of work slip past that guard. Git-ignored files don't show in the
status, and `workspace.ApplyToWorktree` runs `EnsureRepoExclude` (step 4)
before `runWorktreeHooks` (step 5), so everything niwa installs is excluded
before any workspace hook script can fail. A script that writes into an
ignored path and then fails leaves a tree that reads clean, and the rollback
deletes it; that's niwa#285. A commit on a detached HEAD doesn't show either,
and `git branch -d` only protects the session branch.

niwa's removal rule, `removal.Evaluate` (`internal/removal/rule.go`), sees
both. Its repository check counts every worktree's HEAD as a ref
(`internal/removal/repo.go`), so a detached commit no live remote holds keeps
the unit, and its outside check classifies ignored files under the
workspace's `[session.removal] ignored_files` setting, keeping them when it
reads `unique`. But it judges an instance. Asked about the instance root, it
judges every sibling worktree, the shared clone's own branches (a session
branch with unpushed commits keeps everything), the instance's `.niwa/` files
and any process in the instance, so one worktree's verdict would be every
worktree's. Asked about the worktree directory as its own unit, its walk keeps
at once on an "external git directory", because a linked worktree's admin
directory sits in the clone's `.git/worktrees/`. And under `unique` the
files niwa's hook installs into a worktree (`.local.env`, `CLAUDE.local.md`,
`.claude/settings.local.json`, hook scripts, `.niwa/sessions/`) read as unique,
because nothing records them as niwa's in the instance's `managed_files`
until an instance-wide `niwa apply` refreshes the worktree. The only record
of them is the session record's `IgnoredFingerprints`, and only the
`WorktreeCreate` hook writes it (`recordIgnoredBaseline`); `niwa worktree
create` never does, and a re-sync rewrites niwa's files without updating it.

One piece of the instance machinery already judges a single worktree.
`(*removal.Env).EvaluateSweptWorktree` (`internal/removal/sweep.go`), used by
the reap sweep of hook worktrees, walks the instance, keeps on any walk rule
or configuration-check keep under the worktree, records its HEAD and
per-worktree refs, and returns a `SweptWorktree` that is both the git invoker
and the remover `DestroySession` takes; the remover re-reads those refs right
before removing and keeps on any change. What it doesn't do is the rule's
repository and outside checks for the worktree's own content.

So the technical problem has three parts. The rule's repository and outside
checks have to run on one worktree's HEAD, refs and files, without a sibling,
the shared clone's branches or the instance's own files deciding the
verdict. niwa's own installed files have to read as niwa's. And the
failed-setup rollback needs a record of what the worktree held before the
first workspace hook script ran, since the rule under the default setting
lets ignored output go and niwa#285's output is exactly that.

The requirements this design answers, stated in full so it stands without
the PRD:

- Every worktree removal (destroy in every target form, `WorktreeRemove`,
  `SubagentStop`, the failed-create rollback) asks the rule before removing,
  removes nothing when it keeps, and judges only the worktree being removed:
  a sibling's files or commits and the instance's own files never keep it.
  `SubagentStop` keeps its unchanged check as well (R1).
- The keep comes from the rule's own checks and evidence. The rule's inputs,
  in particular how it learns a unit's sessions have ended, don't change; a
  needed change to the function holding that input is named as an open risk
  (R2).
- Under `ignored_files = "unique"` an ignored file niwa didn't install keeps;
  under the default the destroy command and `WorktreeRemove` let it go (R3).
  What git status keeps today stays kept (R3a).
- A detached HEAD at a commit no local branch, tag or remote-tracking ref
  reaches keeps; one some such ref reaches doesn't (R4). Only stash entries
  naming the worktree's session branch (or no branch, while its HEAD is
  detached) keep (R4a). Commits on the session branch don't keep, since
  removal leaves the branch (R5).
- niwa's installed files, unchanged, read as nothing; one whose contents
  changed is governed by the `ignored_files` setting. niwa records them on
  every create path and updates the record for the files a re-sync
  rewrites; an ignored directory git reports once reads as niwa's only when
  every file under it does (R6).
- A keep the rule's evaluation returns, including one from a failed git
  call, walk or ref read, prints `niwa: kept <worktree>: repository check:
  <evidence>`. Only a workspace root that can't be found, an unreadable
  configuration, invalid removal settings and the timeout, which stop the verdict before or outside the evaluation,
  print `niwa: kept <worktree>: <reason>`. Both are scrubbed with niwa's
  evidence scrub (R7).
- Destroy without `--force` exits non-zero on any keep, leaves the kept
  record active, still removes the targets it may, and `--force` still
  removes (R8). The hook teardowns keep, print and exit 0 (R9).
- A failed setup keeps the worktree when any file appeared, disappeared or
  changed since niwa finished installing and before the first workspace setup
  step ran, whatever `ignored_files` says, and names the first changed path
  (R10). With nothing to keep, the rollback removes the worktree and branch
  and marks the record ended, including after a failure inside niwa's own
  installation, unless a niwa file git doesn't ignore yet trips the status
  guard (R11). An empty worktree is removed at session end (R12).
- Anything undecidable keeps with a reason (R13); in a hook the verdict runs
  under at most the 30-second budget the removal gate uses, and a timeout
  keeps (R14). Release-by-proof, the filtered removal `PATH`, the idle-grace
  floor and the attach lock released after the path check don't change
  (R15). Tests use scratch directories only (R16).

## Decision Drivers

- **No second idea of "work".** The keep must come from the rule's own check
  code and evidence words, so a worktree a reap would keep is one a
  session's end keeps, and a later change to the rule reaches both.
- **Leave the sessions-ended input alone.** niwa PR #1056, now merged,
  changed how the rule's callers learn a unit's sessions have ended: the
  removal gate's environment (`removalGateEnv`, `checkEnded`, `askEnded`),
  the `sessionsEnded` helper and `unitSteps.tellsEnded` in `pass_act.go`,
  and `BeforeRemoveSessionsEndedEnv` in `internal/config/session.go`. This
  design must not edit that code; it should not need the removal gate at
  all.
- **One worktree, not its instance.** The verdict must ignore siblings, the
  shared clone's branches other than this worktree's HEAD, and the
  instance's `.niwa/` files.
- **Close the check-then-remove race.** Whatever the verdict reads must still
  hold when the delete runs, as the sweep's remover already guarantees.
- **Hook budgets.** `WorktreeRemove` and `SubagentStop` must finish inside
  Claude Code's hook timeout; the rule's held-ref check can reach a remote.
- **Fail toward keeping.** Every error path keeps, with a reason.
- **Small surface.** Prefer reusing `EvaluateSweptWorktree`, the outside
  check's managed-file predicate and the recorded ignored-file fingerprints
  over new walkers or new record formats.
- **Testable in scratch.** Every path must run under `t.TempDir()` fixtures
  with `HOME`, XDG directories and niwa's roots pointed there; the
  `internal/removal/removaltest` helpers and the existing
  `destroy_session_callers_test.go` and `removal_callers_test.go` set the
  pattern.

## Considered Options

### Decision 1: Pointing the rule at one worktree

Resolved inline.

The rule's checks have to judge one linked worktree's HEAD, refs and files.
`removal.Evaluate` judges an instance: its walk finds every repository in it,
the repository check reads every ref of each repository's common directory
and every worktree's HEAD, and the outside check walks the whole instance.
`EvaluateSweptWorktree` already narrows the walk to one worktree for the reap
sweep, but stops at the walk's keeps, the configuration check and a record of
HEAD and the per-worktree refs.

Key assumptions:

- The repository check's per-repository read (`readRepo` in
  `internal/removal/repo.go`) can take a field on its unexported `repoPolicy`
  that narrows which refs and stash entries it judges, with the zero value
  meaning what every existing call sees today.
- `EvaluateSweptWorktree`'s body can move into an unexported helper that
  also hands back what it computes today and throws away (the walk, the
  worktree's own `foundRepo`, its label and its member repositories with
  their configuration reads), with the exported function a thin wrapper
  whose behavior doesn't change.
- A detached commit that a local branch, tag or remote-tracking ref of the
  same repository reaches is safe to remove with the worktree, because the
  clone and its refs stay.

#### Chosen: a worktree verdict built on the sweep's evaluation

A new `(*removal.Env).EvaluateWorktree` runs the sweep's single-worktree
evaluation first, which keeps on any walk rule or configuration-check keep
under the worktree and records its refs. Today that evaluation's walk,
member repositories and worktree label are locals of
`EvaluateSweptWorktree` (`internal/removal/sweep.go`), which returns only
`(*SweptWorktree, string)`; a `repoTarget` rebuilt from that return would
have a nil walk, which silently skips the identity and work-tree
configuration checks `readRepo` relies on. So the body moves into an
unexported `sweepWorktree` that returns all of it (described under
Components), and both `EvaluateSweptWorktree` and `EvaluateWorktree` call
it.

`EvaluateWorktree` then runs `readRepo` on the worktree's own repository
target, the same read the repository check runs for every repository, with
three narrowings, all carried by one new `repoPolicy` field whose zero value
changes nothing:

- Refs: the ref judgment covers only this worktree's HEAD when it is
  detached, and the worktree's per-worktree refs (`refs/worktree/`,
  `refs/bisect/`, `refs/rewritten/`). The shared branches, tags, `refs/stash`
  as a ref and other worktrees' HEADs aren't judged. This worktree's HEAD is
  taken from the sweep's own `rev-parse` in its admin directory, not picked
  out of `git worktree list` by path, since git's recorded path and the
  walk's spelling can differ (Components, `repo.go`).
- Stashes: `refs/stash` lives in the shared common directory, so unnarrowed
  a stash made in any sibling worktree or the main clone would keep every
  worktree. The narrowed read lists entries with their messages
  (`git stash list -z --format=%gd%x00%gs`) and keeps only those whose
  message starts `WIP on <branch>:` or `On <branch>:` for the session
  branch, the match `worktree.WorktreeUnchanged` already makes. While the
  worktree's HEAD is detached, entries recorded `on (no branch)` keep as
  well, since git doesn't say which worktree made them.
- Directory entries: see Decision 2.

Before a detached HEAD is handed to the held-ref proof,
`git for-each-ref --contains` asks whether any local branch, tag or
remote-tracking ref reaches it; one that is reached is let go without a
network call. The rest of `readRepo` is unchanged: it reads the worktree's
status and its untracked and ignored files and classifies each with
`classifyLoose` (build tree, disposable pattern, generated, ignored under
`ignored_files`, unique), and a unique one keeps with the rule's own
evidence under the repository check. The session branch is never judged,
because `DestroySession` leaves it in place whenever it holds unmerged
commits (R5).

The verdict is the rule's: same check code, same evidence words, same
`removal.Check` values. Siblings, the shared clone's branches, other
worktrees' stashes and the instance's `.niwa/` files are never judged,
because neither the walk's filtering nor the narrowed read reaches them
(R1, R4a). No `Unit` or `Policy`
field the sessions-ended change uses is touched (R2).

#### Alternatives Considered

**Evaluate the instance and keep only checks whose paths fall under the
worktree.** Rejected: the repository check names a repository's relative path
on its keeps, and a linked worktree's refs are judged from the clone, so the
filter can't tell this worktree's detached commit from a sibling's, and a
session branch with unpushed commits in the shared clone keeps every worktree
in the instance. The outside check would also judge the instance's own files.

**Evaluate the worktree directory as its own unit, with a new Unit field that
accepts its external admin directory.** Rejected: it changes the walk and the
`Unit` type, the rule's inputs R2 asks to leave alone, and the repository
check would still list every ref of the shared common directory and every
sibling's HEAD from it.

### Decision 2: Recognizing niwa's own files

Resolved inline.

Under `ignored_files = "unique"` the rule counts an ignored file as unique
unless it is a build tree, matches a disposable pattern, or is "generated": a
`managed_files` entry in the instance's state whose content hash still
matches. The hook's installed files aren't in `managed_files`, so they keep.

Key assumptions:

- The session record's `IgnoredFingerprints`, once written on every create
  path and updated after every re-sync (below), holds every ignored file
  niwa and the workspace's setup scripts put in the worktree, with a
  content fingerprint.
- A record without fingerprints (written before that field existed, or whose
  recording failed) should fail toward keeping.
- The removal package can't read that record's fingerprint format itself:
  `TestImportBoundaries` (`internal/removal/imports_test.go`) forbids it
  importing `internal/worktree`, the format (`sha256:<hex> <perm>`,
  `symlink:<hex>`, `mode:<mode>`) is private to `fingerprintFile` in
  `internal/worktree/unchanged.go`, and the managed-files hash removal
  already has (`outside.go`) leaves out permission bits, so it would never
  match a recorded value.

#### Chosen: a predicate built on the worktree package's fingerprints

The cli passes `EvaluateWorktree` a `func(rel string) bool` that answers "is
this niwa's file, unchanged", for a path relative to the worktree. It is
built by a new `worktree.BaselineMatcher(ctx, worktreePath, files map[string]string)`,
which fingerprints the file at that path now with the same `fingerprintFile`
code that wrote the record and compares; a path not in the map, or one that
can't be read, is false. `removal` sees only the function, so its import
boundary holds and the format stays in one package. `EvaluateWorktree`
translates the instance-relative path `classifyLoose` hands its `generated`
predicate (`.niwa/worktrees/<id>/.local.env`) to the worktree-relative key
(`.local.env`) by stripping the worktree's label from the walk, and a path
is `ClassGenerated` when either the instance's `managed_files` or this
predicate says so, as a hashed `managed_files` entry is today. A niwa file
whose contents or mode changed no longer matches, so it is judged under
`ignored_files` like any other ignored file: unique under `unique`,
disposable under the default (R6). Setup-script output recorded at create is
niwa's too, which matches its purpose: it is reproducible and nobody wrote it
by hand. With no fingerprints the predicate is nil, so under `unique`
niwa's files keep and the worktree stays, with the evidence naming them.

**Runtime files.** niwa writes files into a worktree's `.niwa/` after setup,
which no baseline can hold. `niwa session attach` creates
`.niwa/attach.lock` (`sessionattach/attach.go`, through
`worktree.AttachLockPath`) and nothing ever deletes it: detach and the hook
teardown remove only `.niwa/attach.state`, and `WriteAttachState` stages that
file as `.niwa/attach.state.tmp`, which a crash between write and rename
leaves behind. Judged against the baseline alone, any worktree ever attached
to would keep on every non-forced destroy and session-end teardown under
`unique`. So `BaselineMatcher` answers true for these paths whatever the
map holds, without fingerprinting them: `.niwa/attach.lock` when it is a
regular file (by `Lstat`, so a link there is still judged), and
`.niwa/attach.state` and `.niwa/attach.state.tmp` when they are regular
files and `worktree.ReadAttachState(worktreePath, false)` reports no live
holder (`AttachAvailable` or `AttachStale`; a read or parse error counts as
no live holder, since only a live owner process makes the file anyone's
work). It never reaps the state, so the check has no side effect. An attach
state whose holder is running is not niwa's: under `unique` the worktree
keeps, and since `.niwa/` is excluded as a directory
(`internal/gitexclude`), git reports it as one entry and the evidence names
`.niwa/`, as for any directory whose expansion stops (Directory entries,
below). Under the default
`DestroySession`'s own attach check refuses it as it does now. The search
for other runtime files found none: `scaffoldWorktreeNiwa` creates
`.niwa/` and `.niwa/sessions/` at setup, the session records themselves live
under the instance's `.niwa/sessions/`, and an empty directory already reads
as generated. The list sits in `unchanged.go` next to the attach-state path
helpers, so a new runtime file is added in one place.

**Directory entries.** `readRepo` reads loose files with
`git status --porcelain=v2 -z --ignored=matching`, which reports a wholly
ignored directory once, as `.niwa/`, and `classifyLoose` never asks the
`generated` predicate about a directory. The recorded baseline, from
`git ls-files --others --ignored`, lists files. So under the narrowing,
`classifyLoose` expands a directory entry it would otherwise class as
ignored-disposable or unique: it walks the directory without following
links, and the directory is `ClassGenerated` only when every regular file
and link under it satisfies the predicate. A directory holding no files at
all is generated too, since removing it loses nothing. One file that fails
the predicate, an entry that is neither a file, a link nor a directory, an
unreadable entry, or more than 10,000 entries, ends the expansion and the
directory goes on to the `ignored_files` judgment as a whole, with the
evidence naming the directory. Build trees and disposable patterns are
tested first, as now, so a declared build tree is never expanded. The
expansion runs under the verdict's deadline.

**Where the baseline comes from.** Today only the `WorktreeCreate` hook
records `IgnoredFingerprints` (`recordIgnoredBaseline`,
`internal/cli/session_from_hook_cmd.go`). Its body moves to
`worktree.RecordIgnoredBaseline(ctx, sessionsDir, sessionID, worktreePath, git)`,
and the CLI create and re-sync paths use it or its refresh:

- `runSessionCreate` (`niwa worktree create`, `niwa session create`) records
  it after a successful content install, as the hook does. An install that
  fails leaves the worktree, as now, with no baseline; the error already
  tells the person to re-sync, and the re-sync records one.
- `runSessionApply` (`niwa worktree apply <id>`) and the worktree-scoped
  `niwa apply` (`runApplyWorktreeScope` in `internal/cli/apply.go`), after a
  successful re-sync, call a new `worktree.RefreshIgnoredBaseline` with the
  paths `ApplyToWorktree` returned as written plus the plugin-skill paths it
  delivered (below). It re-fingerprints those paths alone and replaces their entries, creating the record's map if it
  had none. A path not written in this re-sync keeps its old entry, so an
  agent's edit to a niwa file the re-sync didn't rewrite still reads
  changed, and an agent's own ignored file is never absorbed.
- The instance-wide `niwa apply`'s refresh of each live worktree
  (`internal/workspace/apply.go`) already hashes every path `ApplyToWorktree`
  returned as written into the instance's `managed_files`, and the verdict's
  `generated` predicate is `managed_files` or the baseline, so those files
  read as niwa's without touching the record. It gains one call: after a
  successful refresh it passes the delivered skill paths, and only those,
  to `worktree.RefreshIgnoredBaseline` for that worktree's session (the
  `workspace` package already imports `worktree`).

**Plugin skills.** `ApplyToWorktree`'s step 1b delivers plugin skills with
`InstallRepoSkills`, whose `RepoSkillsResult.Delivered` names each
delivery, a link to the plugin tree or, where links aren't available, a
copied tree. Today those paths reach neither `written` nor `managed_files`
(`apply.go` hashes only `written`), so a re-delivery whose link target or
copied contents moved no longer matches the record and isn't in
`managed_files`: under `unique` a worktree holding only niwa's files would
keep at every session end. They are not added to `written`: its consumers
hash each path as a regular file into `managed_files`, which drives the
status drift report and the removal of files no longer declared, and a
link to a directory or a copied tree would fail that hash and change what
those see. Instead `WorktreeApplyOptions` gains an out-field,
`DeliveredSkills *[]string`, filled the way `Setup` is, with every
`Delivered` path from step 1b. `RefreshIgnoredBaseline` takes a delivered
link as one entry (its fingerprint is the link text, as `git ls-files`
lists the link itself) and a copied tree as a prefix: it re-fingerprints
every ignored file under it and drops the record's entries under it that
are gone. At create, `RecordIgnoredBaseline` already fingerprints the
delivered skills along with every other ignored file.

A side effect of the two CLI refreshes: `SubagentStop`'s unchanged check
compares against the same record, so after `niwa worktree apply` or a
worktree-scoped `niwa apply` it no longer reads niwa's own rewrite as a
change. That is the record meaning what it says, and nothing a person or
agent wrote moves into it. After an instance-wide apply the unchanged check
behaves as it does today.

#### Alternatives Considered

**Record each installed file in the instance's `managed_files` with its
hash**, as the pre-warmed settings fix in #1052 does for one file. Rejected:
every hook run would write instance-wide state that concurrent hook runs
share, every teardown would have to remove its entries, and setup-script
output wouldn't be covered.

**Treat niwa's install paths as a fixed disposable pattern list.** Rejected:
patterns ignore content, so an edited `settings.local.json` or a hand-edited
`.local.env` would never keep, against R6.

**Pass the fingerprints as a map and move `fingerprintFile` to a leaf
package both import**, as `internal/scrub` is shared. Rejected: it works,
but it moves a function `WorktreeUnchanged` and the record writer depend on
for one more caller, where a predicate needs no move and keeps the format
private to the package that writes it.

**Re-record the whole baseline after every re-sync.** Rejected: it would
absorb whatever the agent wrote into ignored paths since create, so a
re-sync would quietly turn a person's notes into niwa's files.

### Decision 3: The failed-setup baseline and the empty failed worktree

Resolved inline.

R10 keeps any file that appeared, disappeared or changed after niwa finished
installing and before the first workspace setup step ran, whatever
`ignored_files` says. The rule alone can't do that: under the default it
lets ignored output go, which is niwa#285. And `IgnoredFingerprints` isn't
recorded on a failed create.

Key assumptions:

- The rollback runs in the same process as the create, right after
  `ApplyToWorktree` returns its error, so an in-memory baseline survives to
  it.
- If the boundary fingerprint can't be taken, the create can fail there,
  before any workspace hook script runs.

#### Chosen: an in-memory fingerprint at the install-to-hooks boundary

`WorktreeApplyOptions` gains a `BeforeWorktreeHooks func() error` callback
that `ApplyToWorktree` calls after `EnsureRepoExclude` and before
`runWorktreeHooks`. The `WorktreeCreate` hook passes one that fingerprints
the worktree: every ignored file (`worktree.FingerprintIgnoredFiles`) plus
every entry `git status --porcelain -z --untracked-files=all` reports, with
content hashes. On failure, `reconcileFailedHookCreate` fingerprints again
and compares. Any added, removed or changed path keeps the worktree, prints
`niwa: kept <worktree>: setup output: <first path>` and returns the original
error with "the worktree was kept". With no difference it asks the worktree
verdict, with the boundary fingerprints as its baseline (so niwa's install
reads as niwa's even with no record), and removes the worktree, branch and
record when the verdict lets it go (R11). A baseline that couldn't be taken
fails the create at that point, before any hook script runs.

**A failure before the callback.** Most of what can fail does so in
`ApplyToWorktree`'s steps 1 to 4 (repo content, plugin skills, the payload
configuration, materializers, `EnsureRepoExclude`), before the callback.
Then there is no boundary fingerprint, and with no baseline the verdict
under `unique` would read niwa's partly installed files as unique and keep
an orphan. But at that point no workspace script has run and the agent has
never been given the path, so everything in the worktree was written by
niwa. The rollback therefore fingerprints the worktree at rollback time
(`FingerprintWorktree`, ignored and untracked entries) and uses that as the
verdict's baseline: every file reads as niwa's, and only the rest of the
rule (the walk, the configuration check, HEAD and per-worktree refs) can
keep. The same applies when the callback itself failed, since its failure
is what stopped the create before step 5.

Which failure points remove and which keep, with nothing else in the way:

| Failure point | Outcome | Why |
|---|---|---|
| Steps 1 to 3, niwa's files already covered by the clone's git excludes | removed | the rollback-time baseline covers every file; `git status` is clean |
| The workspace configuration can't be loaded (`applyContentToWorktree` fails before step 1) | kept, error names the configuration | the verdict can't read the removal settings, so it fails toward keeping (R13) |
| Steps 1 to 4, a niwa file not yet covered by the excludes (step 4 records them) | kept, `(the worktree was kept: it has uncommitted changes)` | `DestroySession`'s `git status` guard sees an untracked file; the rollback doesn't force past it (R3a) |
| The boundary callback (fingerprint failed or timed out) | removed | as for steps 1 to 3; step 4 has run, so `git status` is clean |
| Step 5, a hook script failed, nothing changed since the boundary | removed | the diff is empty and the verdict, with the boundary baseline, lets it go |
| Step 5, a hook script failed after changing any file | kept, setup-output line | R10, whatever `ignored_files` says |
| Step 5, a hook script deleted a tracked file | kept, setup-output line naming the path | a clean tree has no status entry for the file at the boundary; after the deletion `git status` lists ` D <path>` and `FingerprintWorktree` records it as `deleted`, so the diff shows it added (R10) |
| Step 5, a hook script deleted an ignored file niwa installed | kept, setup-output line naming the path | the boundary fingerprint holds the path and the rollback's does not, so the diff shows it removed (R10) |
| The rollback's own fingerprint (the step 5 re-fingerprint, or the rollback-time baseline before the boundary) fails or outlives the deadline | kept, `(the worktree was kept: <reason>)` naming the fingerprint failure | without it nothing shows the worktree holds only niwa's files, so it fails toward keeping (R13); nothing is removed |

Step 6 (the repository's own setup scripts) reports failures as data and
never fails the create, so it never reaches the rollback. The rollback
doesn't pass `force` in the uncommitted-changes row: that would also turn `git branch -d`
into `-D` and skip the attach check, and keeping one worktree whose cause
the error names is the safe direction.

This settles the question the PRD put to the design: a failed setup with
nothing to keep removes its worktree, whether it failed in niwa's
installation or in a workspace script that changed nothing. The agent never
gets the path of a worktree whose create failed, the hook's error carries
the cause, and an empty leftover only brings back the orphans the rollback
exists to prevent.

#### Alternatives Considered

**Run the verdict with `ignored_files` forced to `unique` for the rollback.**
Rejected: without a baseline niwa's own installed files read unique too, so
every failed worktree would be kept, against R11.

**Keep every failed-setup worktree.** Rejected for the reason above: it has
no reader and it accumulates.

### Decision 4: Call sites, deadline and reporting

Resolved inline.

Four callers need the verdict before `DestroySession`, and the verdict has to
still hold when the delete runs.

Key assumptions:

- The sweep's remover, `SweptWorktree`, which re-reads HEAD and the
  per-worktree refs and the configuration check right before a no-follow
  removal, works for hook and command removals as it already does for the
  sweep with `DestroySession`.
- The caller's own event is a sound liveness verdict: a person running
  destroy, Claude Code reporting the session left, or a create that failed.

#### Chosen: one cli helper ahead of DestroySession, using the swept remover

A new `worktreeVerdict` in `internal/cli/worktree_verdict.go` builds the
removal environment and policy the way `keptByRule` does, asks
`EvaluateWorktree` under its own deadline, and returns either a keep (printed
in the rule's kept-line form through `reportKeptUnit`) or the
`SweptWorktree` the caller then passes to `DestroySession` as git invoker and
remover. `DestroySession`'s attach lock and `git status` guard stay as the
inner guard, so what git status keeps today stays kept (R3a). Run through
the swept invoker, that guard reads no global excludes, as the verdict
doesn't either, so a file only those ignore now keeps (Consequences,
Negative). Its `git branch -d` still leaves a session branch with unmerged commits. The
helper calls no removal gate, reads no session facts and lists no processes,
so it doesn't reach `removalGateEnv`, `removalGate`, the new sessions-ended
helper `sessionsEnded` or `unitSessionFacts`. The deadline is a new package
variable, `worktreeVerdictDeadline = 30 * time.Second`, which tests shorten,
equal to the removal gate's `defaultRemovalGateBudget` but not that
variable, so the gate's budget and the verdict's can change apart.

#### Alternatives Considered

**Put the verdict inside `DestroySession` behind a guard interface.**
Rejected: `DestroySession` also serves the forced bootstrap rollback and the
sweep, which has its own evaluation, and the `worktree` package would have to
carry a removal-rule dependency it doesn't have.

**Call the workspace's pre-removal command (the removal gate) as the sweep
does.** Rejected: the PRD doesn't ask for it, and its environment is exactly
the code the sessions-ended change (niwa PR #1056) rewrote.

## Decision Outcome

Every non-forced worktree removal asks one new removal-package function,
`EvaluateWorktree`, before it deletes anything. It is the sweep's existing
single-worktree evaluation followed by the repository check's own read of
that worktree, narrowed to the worktree's detached HEAD, its per-worktree
refs and the stash entries made from its session branch, with a cli-built
predicate over niwa's recorded fingerprints counting as generated files. So
the evidence on a keep is the rule's, siblings, their stashes and the shared
branches don't leak in, and niwa's installed files read as niwa's while an
edited one is judged like any other. niwa records those fingerprints on
every create path and updates them for what a re-sync rewrites. The
failed-setup rollback adds one thing the rule can't give it: an in-memory
fingerprint taken between niwa's install and the first workspace hook
script, so any setup output keeps the worktree whatever `ignored_files`
says, while a failure inside niwa's install, or an untouched failed
worktree, is removed as today.

The verdict sits in one cli helper the four callers share, ahead of
`DestroySession`, and the `SweptWorktree` it returns becomes `DestroySession`'s
remover, so the refs and configuration it judged are read again right before
the delete, and `DestroySession`'s status guard sees any unignored file
written since. An ignored file written in that window isn't re-read; the
Security Considerations name that as accepted residual risk.
`DestroySession`'s own guards stay as the inner layer. The design touches no
function the sessions-ended change edits: no removal gate call, no session
facts, no change to `Evaluate`, `Unit`, `ReadLiveness` or
`internal/config/session.go`. Its changes inside the removal package are one
narrowing field on the unexported `repoPolicy` read by `readRepo` and
`classifyLoose`, the move of `EvaluateSweptWorktree`'s body into an
unexported helper, and one new exported function. The helper move rewrites
most of `EvaluateSweptWorktree` in `sweep.go` as a diff even though its
behavior doesn't change. The sessions-ended change has since merged to
main without touching `internal/removal`, so `sweep.go` and `repo.go` carry
no edit of its to merge with, and this branch merges main cleanly. Nothing
here reads or writes the sessions-ended input or the removal gate, so there
is no behavior overlap either. The only remaining exposure is ordinary: a
later change to `sweep.go`, `readRepo` or `classifyLoose` would need a hand
merge against the helper move.

## Solution Architecture

### Overview

```
niwa worktree destroy  ─┐
WorktreeRemove hook     ├─► worktreeVerdict ─► removal.Env.EvaluateWorktree
SubagentStop hook*      │        │                 ├─ sweepWorktree (walk, config check, refs, members)
failed-create rollback ─┘        │                 └─ readRepo(members, narrowed refs and stashes,
                                 │                            baseline predicate, directory expansion)
                   keep ◄────────┴────────► SweptWorktree
              (kept line, exit/report)          │
                                                ▼
                         worktree.DestroySession(force=false, git=swept, remover=swept)
                         attach lock ─ git status guard ─ ref re-read ─ no-follow remove ─ branch -d

* SubagentStop runs worktree.WorktreeUnchanged first, as today.
```

### Components

**`internal/removal/sweep.go` (changed).** `EvaluateSweptWorktree`'s body
moves into
`func (e *Env) sweepWorktree(ctx context.Context, instance, workTree string, p Policy) (sweptWalk, string)`,
where `sweptWalk` holds the walk (`*found`), the worktree's own
`*foundRepo`, its label `wtRel`, each member repository as the `repoTarget`
it was opened with (with `walk` set) and the `repoConfig` its configuration
read returned, and the `*SweptWorktree`. The walk is run with `p`, so each
target carries the clone URL and build trees the repository check would give
it; `EvaluateSweptWorktree` passes `Policy{}` as it does today and returns
`(w.swept, keep)`, so the reap sweep's behavior doesn't change. A test pins
that its results don't move.

**`internal/removal/worktree_verdict.go` (new).**

```go
type WorktreeQuery struct {
    Instance, WorkTree string
    // Branch is the session branch, for attributing stash entries.
    Branch string
    // Baseline reports whether the file at rel, relative to the worktree,
    // is one niwa recorded and still holds what it recorded. Nil: none.
    Baseline func(rel string) bool
}

func (e *Env) EvaluateWorktree(ctx context.Context, q WorktreeQuery, p Policy) (*SweptWorktree, Verdict)
```

It calls `sweepWorktree`; a non-empty keep becomes a `Verdict` with one
`Check{Name: CheckRepository, Evidence: keep}`. Otherwise it calls
`readRepo` on each member from the helper, with the member's own target and
configuration read, and a `repoPolicy` whose `ignoredUnique`, `disposable`
and proof policy come from `p` as the repository check builds them, whose
`generated` predicate is the instance's managed files or `q.Baseline` (the
path stripped of `wtRel` + `/` first), and whose new `worktree` narrowing is
set for the worktree's own repository (below). A detached HEAD is first
tested with `git for-each-ref --contains <oid>` over `refs/heads/`,
`refs/tags/` and `refs/remotes/`; a hit drops it from the judged refs. The
returned `Verdict.Checks` are the reads' keeps, each named
`CheckRepository`; `Verdict.Kind` is `Reap` only when there are none. With
`p.ConfigError` set, the same fail-toward-keeping substitution `Evaluate`
makes applies.

The walk's own keeps that name no path (an unreadable instance directory, a
failed walk) keep every worktree. That is deliberate: they are failures to
read, and failing toward keeping means a worktree can't be judged when its
instance can't be walked.

Members other than the worktree's own repository (each submodule, gitlink
and nested repository under it) are read without the narrowing, so their
refs and stashes are judged in full, since their git directories go with
the worktree.

**`internal/removal/repo.go` (changed).** `repoPolicy` gains
`worktree *worktreeNarrowing`; nil means every existing call's behavior.
`worktreeNarrowing` holds `judgeRefs func(ref) bool` (only this worktree's
per-worktree refs pass; every HEAD from `git worktree list` is dropped),
`head *ref` (this worktree's HEAD, added to the judged refs when detached),
`stashBranch string` and
`detached bool` (which stash messages keep), and
`generatedDir func(rel string) bool` (the directory expansion). `readRepo`
skips a ref `judgeRefs` rejects, reads stash entries with their messages
and keeps only the attributed ones when the narrowing is set, and
`classifyLoose` asks `generatedDir` about a directory entry after the
build-tree and disposable tests and before the `ignored_files` judgment. No
exported type, no `Unit` or `Policy` field and no check order changes.

How this worktree's HEAD is found matters, because getting it wrong fails
open. `readRepo` labels listing entries with `headLabel`, which compares
git's recorded path with the target's work tree as text; git records the
resolved path, while the walk spells the worktree under the instance as
given, and the two differ under a linked temporary directory or a linked
home (which is why `instanceSpelling` exists in `sweep.go`). Picking the
entry by that label could treat this worktree's HEAD as a sibling's, drop
it, and delete an unreached commit. So the narrowed read doesn't pick from
the listing. `EvaluateWorktree` takes HEAD from `sweepWorktree`'s own reads
in the worktree's admin directory (the `SweptWorktree`'s `HEAD` and
`HEAD (its name)` entries, from `rev-parse --verify HEAD` and
`rev-parse --symbolic-full-name HEAD`): a symbolic name of `HEAD` means
detached, and the recorded OID becomes `head`, labelled `HEAD`. It also
checks the listing for an entry naming this worktree, matched with
`sameDir` (text or resolved links); when none matches, the worktree keeps
with "git's worktree listing has no entry for this worktree", and a listing
that can't be read keeps as it does now.

**`internal/worktree/unchanged.go` (changed).**
- `BaselineMatcher(ctx context.Context, worktreePath string, files map[string]string) func(rel string) bool`,
  which fingerprints a path with `fingerprintFile` and compares it with
  `files[rel]`; a missing key, a read error or an expired `ctx` is false.
  niwa's runtime files (`.niwa/attach.lock`, and `.niwa/attach.state` and
  its `.tmp` copy with no live holder) are true whatever `files` holds, as
  the Runtime files paragraph in Decision 2 says.
- `RecordIgnoredBaseline(ctx, sessionsDir, sessionID, worktreePath, git) error`,
  the body of today's cli `recordIgnoredBaseline`, and
  `RefreshIgnoredBaseline(ctx, sessionsDir, sessionID, worktreePath string, written []string, git) error`,
  which re-fingerprints only the `written` paths that sit inside the
  worktree (given absolute, as `ApplyToWorktree` returns them) and replaces
  their entries. Callers pass the delivered skill paths in the same list; a
  path that is a directory is refreshed as a prefix (every ignored file
  under it re-fingerprinted, entries under it that are gone dropped).
- A `WorktreeFingerprint` type (`Files map[string]string`, the same shape as
  `IgnoredFingerprints`), `FingerprintWorktree(ctx, path, git)`, which adds
  the `git status --porcelain -z --untracked-files=all` entries (NUL
  separated, so a name with a newline or quote is read whole; a rename
  entry's second path is read too), with content
  hashes, to the ignored-file fingerprints, and a `Diff` that returns the
  sorted added, removed and changed paths. A status entry whose path no
  longer exists (a deleted tracked file, ` D <path>`) is recorded with a
  `deleted` marker instead of failing the fingerprint, so a deletion is a
  difference, not an error; any other read failure still fails it.

`fingerprintFile` changes. Today it calls `os.Lstat` and then a plain
`os.Open`, so a FIFO or a link swapped in between the two is opened and
followed, and the read takes no context, so the verdict's deadline can't
stop it. It becomes: `Lstat`; for a link, the target text as now; for a
regular file, an open with `O_NOFOLLOW` and `O_NONBLOCK`, an `Fstat` of
the opened descriptor that must still be a regular file with the same
device and inode the `Lstat` saw (otherwise the fingerprint is an error,
which reads as changed), and a copy that checks `ctx` between 64 KiB
chunks. It takes a `ctx`; `FingerprintIgnoredFiles` and
`WorktreeUnchanged` pass theirs. The fingerprint text for an unchanged
file is the same as today, so existing records still match. The format
stays private to this package.

**`internal/cli/worktree_verdict.go` (new).**
`func worktreeVerdict(w io.Writer, instanceRoot string, st worktree.SessionLifecycleState, baseline map[string]string, deadline time.Duration) (swept *removal.SweptWorktree, keptReason string)`.
A nil `swept` always comes with a non-empty `keptReason`: the first kept
line's text after the worktree name, which the rollback puts in its
`(the worktree was kept: <reason>)` error.
It first finds the workspace root, since none of the four callers holds
one: `teardownHookSession` and `reconcileFailedHookCreate` get only the
instance `ResolveHookInstance` returned, and `destroyOneWorktree` only the
instance `resolveInstanceRoot` found. The parent is checked first. When
`workspace.IsWorkspaceRoot(filepath.Dir(instanceRoot))` holds (a new export
of today's unexported `isWorkspaceRoot`: the directory holds
`.niwa/workspace.toml`) and that root's `EnumerateInstances` lists this
instance, compared with links resolved, the parent is the root: the
derivation `checkWorktreeMirror`, `workspace/status.go` and
`workspace/apply.go` already use, and also the hook anchor when an
ephemeral session was launched at the workspace root. Then no
configuration inside the instance is ever read. Otherwise `instanceRoot` is
the root only when `IsWorkspaceRoot(instanceRoot)` and
`IsSingleInstanceLayout(instanceRoot)` both hold, the single-instance
layout the reap sweep and `resolveDestroyScope` recognize. The order
matters: `IsSingleInstanceLayout` expects a workspace root and returns true
for any directory with a named `instance.json` and no child instances,
which every ordinary child instance is, since apply writes its
`instance_name`; asked first, it would read a config planted inside a
child instance. Anything else keeps with "the instance's workspace root
can't be found".
The configuration is then read
with `loadWorkspaceConfig(root)`, the fixed path under the root that
`keptByRule`'s callers use, never with `config.Discover` from the instance,
which `applyContentToWorktree` uses and which would take a
`.niwa/workspace.toml` an agent planted inside the instance. `newRemovalEnv`
gets the same root, so its `PATH` filter drops every entry under the root,
the instance included. In the multi-instance layout neither the
configuration nor the filter's root is ever read from inside the instance.
In the single-instance layout the configuration is the instance's own, as
it is for every other niwa command there (apply, the reap sweep, worktree
create), so a session there that can write it can steer the verdict; that
layout has no root outside the instance to read instead. It loads the workspace configuration (an
unreadable one, or invalid removal settings, keeps with that reason), builds
`newRemovalEnv` and
`removalPolicy(cfg, env)` as `keptByRule` does, builds the query with
`st.EffectiveBranchName()` and `worktree.BaselineMatcher(ctx, st.WorktreePath, baseline)`
(nil when `baseline` is nil), runs `EvaluateWorktree` under
`context.WithTimeout(deadline)`, and on a keep prints each line from
`keptUnitLines(<name>, verdict)` through `reportKeptUnit`, so the name and
evidence pass `removal.ScrubEvidence`. The name is the worktree's path
relative to its instance (`.niwa/worktrees/<dir>`), not the absolute path:
`reportKeptUnit` cuts a name at 80 characters, and a real or `t.TempDir()`
absolute path often runs past that, cutting off the part that tells two
worktrees apart. A context that expired keeps with "the worktree's verdict
timed out after <d>", where `<d>` is the deadline actually used, so a test
that shortens it sees its own value. Teardown and destroy pass
`st.IgnoredFingerprints.Files` (nil when the record has none).
`worktreeVerdictDeadline = 30 * time.Second`, a package variable tests can
shorten.

**`internal/cli/worktree_destroy_resolve.go` and
`internal/cli/session_lifecycle_cmd.go` (changed).** Without `--force`,
`destroySessionWorktrees` (in `worktree_destroy_resolve.go`) and
`destroyOneWorktree` (in `session_lifecycle_cmd.go`, the id and path forms)
read the record first and call `worktreeVerdict` only for one whose status
is active. `isWorktreeIDOf` matches ended and abandoned records too, and
`DestroySession` returns a terminal record unchanged, so destroying an
already-ended worktree succeeds today; a terminal record goes straight to
`DestroySession` with no verdict, as now. For an active record they call
`worktreeVerdict` per worktree and pass the returned `SweptWorktree` to
`DestroySession`; a keep leaves that record active, the loop goes on to the
next worktree, and the command returns an error once all were tried, so it
exits non-zero if any was kept (R8). `destroySessionWorktrees` has no
forced branch: a session target with `--force` is refused with exit 2
before it runs, and it always calls `DestroySession` with `force=false`, so
it always asks the verdict. `--force` reaches only `destroyOneWorktree`
(a worktree id or `--by-path`), which keeps today's forced path unchanged:
the discarding remover, or `GoneWorktreeRemover` when the worktree
directory is already gone. Without `--force`, both commands settle an
active record whose worktree directory is confirmed gone (`os.Lstat`
returns `fs.ErrNotExist`) before the verdict: the record is ended with no
git call at all, and the session branch, the worktree admin directory under
`.git/worktrees` and every ref are left alone. Any other `Lstat` error, such
as a permission error or an unmounted path, keeps the record with a kept
line naming the read error, and the command exits non-zero. In the
same file, `runSessionCreate` calls `worktree.RecordIgnoredBaseline` after a
successful install, `runSessionApply` calls `RefreshIgnoredBaseline` with
the paths it wrote and the skill paths it delivered, and `applyContentToWorktree` gains a
`beforeHooks func() error` parameter it puts on `WorktreeApplyOptions` (nil
for every caller but the `WorktreeCreate` hook).

**`internal/cli/apply.go` (changed).** `runApplyWorktreeScope` calls
`RefreshIgnoredBaseline` after a successful re-sync, with the written and
delivered skill paths.

**`internal/workspace/apply.go` (changed).** The live-worktree refresh
passes `DeliveredSkills` to `ApplyToWorktree` and, after a successful
refresh, calls `worktree.RefreshIgnoredBaseline` for that worktree's session
with the delivered paths only. Its `managed_files` hashing of `written` is
unchanged.

**`internal/cli/session_from_hook_cmd.go` (changed).**
`teardownHookSession` calls `worktreeVerdict` after `releaseHookAttachLock`
and before `DestroySession`; a keep returns with the record active and exit
0 (R9). `runFromHookSubagentStop` keeps `WorktreeUnchanged` in front, then
reaches the same teardown. `recordIgnoredBaseline` calls the moved
`worktree.RecordIgnoredBaseline`. The `WorktreeCreate` handler holds the
boundary fingerprint in a local variable its `beforeHooks` closure fills,
and passes it to `reconcileFailedHookCreate` as a new
`boundary *worktree.WorktreeFingerprint` argument (nil when the closure
never ran or failed). The rollback fingerprints the worktree as its first
act after `ApplyToWorktree` returns; niwa writes nothing into the worktree
between a failing hook script and that read, because `ApplyToWorktree`
returns on the script's error before its step 6 and the handler's own
records live under the instance's `.niwa/sessions/`, outside the worktree.
With a boundary, a difference keeps with the setup-output line; otherwise,
or with no boundary, it calls `worktreeVerdict` with a baseline (the
boundary's files, or the rollback-time fingerprint's when there is no
boundary) and removes through the swept remover. `DestroySession` runs
without force, so its `git status` guard still keeps a niwa file git
doesn't ignore yet. That keep's error changes from today's
`(worktree retained: it has uncommitted changes)` to
`(the worktree was kept: it has uncommitted changes)`, so every kept
rollback ends the same way; the stderr notice that says it is "retaining
it" stays. Tests pin
that a failure at the boundary, and one inside niwa's install with every
file ignored, removes the worktree, so a later niwa write in that window
would show up as a failing test rather than a silent keep.

**`internal/workspace/worktree_content.go` (changed).**
`WorktreeApplyOptions.BeforeWorktreeHooks func() error`, called between step
4 (`EnsureRepoExclude`) and step 5 (`runWorktreeHooks`); its error fails the
create there. The boundary fingerprint runs under the 30-second deadline,
and an expiry fails the create before any hook script runs.
`WorktreeApplyOptions.DeliveredSkills *[]string`, an out-field filled with
step 1b's `RepoSkillsResult.Delivered` paths, so re-sync callers can refresh
the record for them; `written` and so `managed_files` don't change.

### Key Interfaces

- `EvaluateWorktree` returns `(*SweptWorktree, Verdict)`. A nil swept
  worktree always comes with a keeping verdict.
- `WorktreeQuery.Baseline` is the only way the removal package learns what
  niwa installed; it never reads a fingerprint itself.
- Kept lines name the worktree by its path relative to the instance:
  `niwa: kept <worktree>: repository check: <evidence>` for anything
  `EvaluateWorktree` keeps, including a failed walk, configuration read,
  ref read or git call; `niwa: kept <worktree>: <reason>` only when the
  verdict was never reached (workspace root not found, configuration
  unreadable, invalid removal settings, timeout);
  `niwa: kept <worktree>: setup output: <path>` for a failed setup's
  output. All pass `ScrubEvidence` (name capped at 80, evidence at 400).
- Failed-create error text: the existing
  `niwa: error: installing content into worktree <id>: <cause>` followed by
  `(the worktree was kept: <reason>)` or `(the partially created worktree was
  rolled back)`.
- Destroy exit: an error naming every kept worktree, after every target was
  tried.

### Data Flow

1. The caller has the session record (`SessionLifecycleState`) with its
   validated worktree path, its branch and, for teardown and destroy, its
   recorded `IgnoredFingerprints`; the rollback has its boundary or
   rollback-time fingerprints.
2. `worktreeVerdict` reads the workspace configuration, builds the policy
   and the baseline predicate; no session facts or process lists are read.
3. `EvaluateWorktree` walks the instance (no git), runs the configuration
   check on every repository under the worktree, records HEAD and
   per-worktree refs, then reads each member's status, loose files (with
   ignored directories expanded), attributed stashes and narrowed refs.
4. A keep prints and returns. A let-go hands the `SweptWorktree` to
   `DestroySession`, which takes the attach lock, runs `git status`, and
   removes through the swept remover, which re-reads the refs and the
   configuration first and keeps with "changed during the pass" on any
   difference.
5. The verdict persists nothing. The record's `Status` moves to `ended` only
   when `DestroySession` removes the worktree, as today. The only new
   writes are the baseline records on create and re-sync.

## Implementation Approach

The PLAN lands these as five steps in one pull request.

### Phase 1: The worktree verdict and the destroy command

The `sweepWorktree` refactor, the `repoPolicy` narrowing (refs, stashes,
directory expansion), `EvaluateWorktree`, `BaselineMatcher`, and
`worktreeVerdict` wired into both destroy functions.

Deliverables:
- `internal/removal/sweep.go`, `internal/removal/repo.go`,
  `internal/removal/worktree_verdict.go` and its test
- `internal/worktree/unchanged.go` and its test
- `internal/cli/worktree_verdict.go` and its test,
  `internal/cli/worktree_destroy_resolve.go`,
  `internal/cli/session_lifecycle_cmd.go`

### Phase 2: Baselines on every create path and after re-sync

`RecordIgnoredBaseline` and `RefreshIgnoredBaseline`, called from
`runSessionCreate`, the hook, `runSessionApply` and `runApplyWorktreeScope`.

Deliverables:
- `internal/worktree/unchanged.go`, `internal/cli/session_lifecycle_cmd.go`,
  `internal/cli/session_from_hook_cmd.go`, `internal/cli/apply.go` and their
  tests

### Phase 3: The session-end hooks

The detached-HEAD reachability pre-check, and `worktreeVerdict` in
`teardownHookSession` for `WorktreeRemove` and `SubagentStop`.

Deliverables:
- `internal/removal/worktree_verdict.go`, `internal/cli/session_from_hook_cmd.go`
  and their tests; `destroy_session_callers_test.go` and
  `removal_callers_test.go` where they pin the old remover

### Phase 4: The failed-setup boundary and rollback

`FingerprintWorktree` and its diff, the `BeforeWorktreeHooks` callback, the
`applyContentToWorktree` parameter, and the rollback.

Deliverables:
- `internal/worktree/unchanged.go`, `internal/workspace/worktree_content.go`,
  `internal/cli/session_lifecycle_cmd.go`,
  `internal/cli/session_from_hook_cmd.go` and their tests

### Phase 5: Failing toward keeping, and the guide

Unreadable configuration, git failure, timeout and scrub cases across the
callers, and `docs/guides/worktree.md` on what keeps a worktree.

Deliverables:
- tests in `internal/cli` and `internal/removal`
- `docs/guides/worktree.md`

## Security Considerations

**Untrusted worktree content.** The verdict reads what an agent or a setup
script left in the worktree: file names, file contents for fingerprints, and
git metadata. A crafted name could carry control characters or terminal
escapes; every name and evidence string passes `removal.ScrubEvidence` before
it reaches stderr. A link planted in the worktree can't steer a read or the
delete outside it: the walk and the swept remover follow no link, and
`EvaluateSweptWorktree` refuses a path that isn't the very worktree the walk
found. A repository configuration that names a program git would run
(`core.fsmonitor` and the like) keeps the worktree before any other git call,
because the sweep's configuration check runs first and again right before the
removal, and every git call goes through the removal package's
`gitCommand` with the filtered `PATH`. Fingerprints read regular files only,
and the deadline bounds the whole verdict; a timeout keeps.

**Untrusted record path.** A session record is a file any process running as
the user can write. Its worktree path is checked with
`worktree.ValidateRecordFields` and must match the walk's spelling under the
instance before any read at that path, as the sweep does today. The attach
lock is still released only after that check.

**Permission scope.** Nothing runs with more than the user's rights, and the
only deletion is `DestroySession`'s existing removal of one recorded
worktree and its admin directory. The rollback's baseline is kept in memory.
The only new writes are the ignored-file fingerprints in the session record
on create and re-sync, through the record writer niwa already uses, and a
re-sync rewrites only the entries for files it wrote itself.

**Network and credentials.** For a detached commit no local ref reaches, the
held-ref proof may query a remote with the user's credential helpers. The
proof reuses the rule's `selectProofs`, which accepts a remote only when its
normalized URL equals the clone URL the workspace configuration at the
workspace root gives the repository (in the multi-instance layout never a
configuration read from inside the instance; see `worktree_verdict.go`), so an agent that edits the clone's remote URL gets no network
call to its host: no proof remote is found and the worktree keeps. A query
that fails, a credential failure included (no prompt can run, with
`GIT_TERMINAL_PROMPT=0` and an empty `GIT_ASKPASS`), proves nothing, so
`EvaluateWorktree` keeps with that evidence, as the instance path does. Every
git call goes through the removal package's `gitCommand`, whose environment
sets `GIT_CONFIG_NOSYSTEM`, a null global config, `GIT_TERMINAL_PROMPT=0`, an
empty `GIT_ASKPASS`, `GIT_ALLOW_PROTOCOL` and its own `GIT_SSH_COMMAND`, and
drops the caller's `GIT_*` variables; the program-naming configuration check
covers per-worktree configuration and `include` chains it reads, and filter
drivers can't run because no command the verdict issues checks files out.
The local reachability check comes first, so the common case makes no call.
A test pins that an edited remote URL makes no network call and keeps.

**Data exposure and transcript injection.** Kept lines put paths in the
user's own worktree and ref evidence (names, commit ids) on stderr, which a
hook's output can carry into the agent's transcript. An agent-chosen file or
branch name is printable text after the scrub and could read as an
instruction to the next agent that sees it; the scrub caps it at 400
characters and the line's fixed `niwa: kept <path>: <check> check:` prefix
marks it as data, the same exposure a reap's kept line has today. Remote URLs
never appear in this design's evidence; where the rule's evidence names one,
its user-info part is stripped before printing. File contents are only
hashed, never printed or stored.

**Supply chain.** No new dependency, download or executable; git is the host
binary niwa already runs.

**The recorded baseline is trusted as the record is.** A process that can
write the session record can forge `IgnoredFingerprints` so a valuable file
reads as generated. Such a process can already delete the file itself, so
the record is inside the same trust boundary as the worktree; the design
accepts this rather than signing the record.

**What goes with the admin directory.** The worktree's HEAD reflog and its
per-worktree refs are deleted with its admin directory, as today. The
verdict judges those refs before the delete, so a commit only they reach
keeps the worktree.

**Hook timeout.** Claude Code kills a hook that outlives its timeout (60
seconds unless the installed hook sets another). The verdict's 30-second
deadline leaves the rest for the walk and the delete. A hook killed during
the delete leaves the no-follow walk's partial removal and an active
record, which the reap sweep already treats as a worktree to try again.

**Residual risk.** A slow remote or a very large ignored tree makes the
verdict time out, which keeps the worktree, the safe direction; a person can
remove it with `--force`. An ignored file an agent writes in the moments
between the verdict and the delete is removed with the worktree; the
session is ending when that window opens, so this is accepted.

## Consequences

### Positive

- A reap, a session's end and a person's destroy now agree on what counts as
  work in a worktree, using the same evidence words.
- niwa#285's case is fixed whatever the workspace's `ignored_files` says.
- The verdict-to-delete window is narrowed the way the sweep narrows it:
  refs and configuration are read again, and `DestroySession`'s status
  guard sees any new unignored file, right before the delete.
- No code the sessions-ended change (niwa PR #1056) edited is touched.

### Negative

- Under `unique`, a worktree whose agent produced a build or dependency tree
  is kept at session end unless the workspace declares it disposable or a
  build tree.
- A detached commit held only by a remote the host can't reach keeps the
  worktree; offline session ends leave worktrees behind.
- A worktree record without fingerprints keeps under `unique`, so worktrees
  made before this change by `niwa worktree create` stay until a person
  destroys them with `--force` or re-syncs them with `niwa worktree apply`.
- A setup script whose re-run on a re-sync writes new files leaves output the
  record doesn't cover, which keeps under `unique`.
- After `niwa worktree apply` or a worktree-scoped `niwa apply`,
  `SubagentStop`'s unchanged check no longer counts niwa's own rewrite as a
  change, since it reads the same record.
- Hook teardowns now pay a walk of the instance and, for a detached HEAD, a
  possible network call, inside the hook's time.
- `repo.go` gains a narrowing field; a reader of `readRepo` and
  `classifyLoose` has one more thing to hold in mind.
- `EvaluateSweptWorktree`'s body moves into a helper, a large diff in
  `sweep.go` for no change in behavior.
- A file only the user's global excludes ignore (`~/.config/git/ignore` or a
  global `core.excludesFile`: `.DS_Store`, `.envrc`, `.idea/`, swap files)
  now keeps the worktree under either `ignored_files` setting, where today's
  `StdGitInvoker` status guard reads it as ignored and removes it. The
  rule's git runs with a null global configuration and, when the repository
  names no excludes file, `-c core.excludesFile=` (`internal/removal/git.go`),
  so `readRepo` already reports such a file as untracked and unignored, and
  the swept invoker's status guard (`--untracked-files=all`) agrees. For
  most such names (`.envrc`, `.idea/`) the verdict keeps the file first,
  with a `repository check` kept line naming it, so moving the guard back to
  the caller's invoker wouldn't help. Names in the rule's shipped disposable
  list (`removal.ShippedDisposable`: `.DS_Store`, `*.swp`, `*.swo`, `*~`,
  `.#*`, `__pycache__/`, `.pytest_cache/`) are let go by `classifyLoose`
  before anything else, so the verdict passes them; `DestroySession`'s
  status guard, through the swept invoker, then sees an untracked file and
  refuses with `ErrWorktreeDirty`. The destroy command prints that as an
  error naming the worktree, "has uncommitted changes; commit or stash
  them, or pass --force to destroy and discard them", and the hook
  teardown prints its "retaining it" notice; no kept line is printed. This is the instance rule's behavior, which
  `niwa reset` already documents; the fix is the same, adding the pattern to
  the repository's `.gitignore` or `.git/info/exclude`. A per-user ignore
  file isn't read because it's outside the workspace's control and would let
  any file be declared ignored.

### Mitigations

- Every keep names why: a rule keep its check and path, a verdict that
  never ran its reason. `niwa worktree destroy --force` removes the worktree
  once a person has looked.
- The local reachability pre-check avoids the network for the common
  detached case, and the 30-second deadline bounds the rest; a timeout keeps.
- The narrowing is nil for every existing caller, and the Phase 1 tests pin
  that `Evaluate`'s and `EvaluateSweptWorktree`'s results don't move.
