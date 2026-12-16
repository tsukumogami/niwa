---
schema: design/v1
status: Accepted
problem: |
  Four removals of one session worktree (destroy, the WorktreeRemove and
  SubagentStop teardowns, and the failed-WorktreeCreate rollback) guard the
  delete with worktree.DestroySession's bare git status and git branch -d.
  Neither sees ignored files or a commit on a detached HEAD. The removal rule
  that sees both, removal.Evaluate, judges whole instances and can't be
  pointed at one linked worktree as it stands.
decision: |
  A new removal.Env.EvaluateWorktree runs the sweep's single-worktree
  evaluation (walk, configuration check, ref record) and then the repository
  check's own read of that worktree, with its ref judgment narrowed to the
  worktree's detached HEAD and per-worktree refs, a detached commit any local
  ref reaches let go, and niwa's recorded ignored-file fingerprints counting
  as generated files. One cli helper calls it before DestroySession in the
  destroy command, both hook teardowns and the failed-create rollback, prints
  keeps in the rule's kept-line form, and hands DestroySession the swept
  remover. The rollback also keeps on any change against an in-memory
  fingerprint taken between niwa's install and the first workspace hook
  script, and removes an untouched failed worktree.
rationale: |
  Reusing the sweep's evaluation and the repository check's read keeps the
  rule's evidence and its hardening (no-follow walk, configuration check,
  filtered git environment, ref re-read before delete) without judging
  siblings, the shared branches or the instance's files. Evaluating the
  instance and filtering, or making the worktree its own unit, would either
  leak those in or change the rule's inputs. The design touches no removal
  gate, session facts or Evaluate input, so it stays clear of the concurrent
  sessions-ended change; the remaining overlap is a possible merge conflict
  in repo.go.
upstream: docs/prds/PRD-worktree-removal-keeps-work.md
decision_provenance: inline-resolved
---

# DESIGN: worktree removal keeps work

## Status

Accepted

## Context and Problem Statement

Every removal of a niwa session worktree ends in `worktree.DestroySession`
(`internal/worktree/worktree.go`). Without force it takes the attach lock,
asks `worktreeHasUncommittedChanges` (a `git status --porcelain` with no
`--ignored`), removes the worktree through the remover its caller passes, and
then tries `git branch -d` on the session branch, leaving the branch with a
warning when it holds unmerged commits. Four callers reach it without force:

- `destroySessionWorktrees` and `destroyOneWorktree` in
  `internal/cli/worktree_destroy_resolve.go`, behind `niwa worktree destroy`
  and its alias `niwa session destroy`, for a session, a worktree id or a
  path;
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
because nothing records them as niwa's in the instance's `managed_files`.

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
  reaches keeps; one some such ref reaches doesn't (R4). Commits on the
  session branch don't keep, since removal leaves the branch (R5).
- niwa's installed files, unchanged, read as nothing; one whose contents
  changed is governed by the `ignored_files` setting (R6).
- A keep prints `niwa: kept <worktree>: <check> check: <evidence>`, or
  `niwa: kept <worktree>: <reason>` when no verdict was reached, scrubbed
  with niwa's evidence scrub (R7).
- Destroy without `--force` exits non-zero on any keep, leaves the kept
  record active, still removes the targets it may, and `--force` still
  removes (R8). The hook teardowns keep, print and exit 0 (R9).
- A failed setup keeps the worktree when any file appeared, disappeared or
  changed since niwa finished installing and before the first workspace setup
  step ran, whatever `ignored_files` says, and names the first changed path
  (R10). With nothing to keep, the rollback removes the worktree and branch
  and marks the record ended (R11). An empty worktree is removed at session
  end (R12).
- Anything undecidable keeps with a reason (R13); in a hook the verdict runs
  under at most the 30-second budget the removal gate uses, and a timeout
  keeps (R14). Release-by-proof, the filtered removal `PATH`, the idle-grace
  floor and the attach lock released after the path check don't change
  (R15). Tests use scratch directories only (R16).

## Decision Drivers

- **No second idea of "work".** The keep must come from the rule's own check
  code and evidence words, so a worktree a reap would keep is one a
  session's end keeps, and a later change to the rule reaches both.
- **Leave the sessions-ended input alone.** Another change is moving how the
  rule's callers learn a unit's sessions have ended (the removal gate's
  environment and a new helper in `pass_act.go`, plus
  `internal/config/session.go`). This design must not edit that code; it
  should not need the removal gate at all.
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
  that narrows which refs it judges, with the zero value meaning what every
  existing call sees today.
- A detached commit that a local branch, tag or remote-tracking ref of the
  same repository reaches is safe to remove with the worktree, because the
  clone and its refs stay.

#### Chosen: a worktree verdict built on the sweep's evaluation

A new `(*removal.Env).EvaluateWorktree` runs `EvaluateSweptWorktree` first,
which keeps on any walk rule or configuration-check keep under the worktree
and records its refs. It then runs `readRepo` on the worktree's own
repository target, the same read the repository check runs for every
repository, with two narrowings. Its ref judgment covers only this
worktree's HEAD when it is detached, and the worktree's per-worktree refs
(`refs/worktree/`, `refs/bisect/`, `refs/rewritten/`); the shared branches,
tags and other worktrees' HEADs aren't judged. And before a detached HEAD is
handed to the held-ref proof, `git for-each-ref --contains` asks whether any
local branch, tag or remote-tracking ref reaches it; one that is reached is
let go without a network call. Everything else `readRepo` does is unchanged:
it reads the worktree's status and its untracked and ignored files and
classifies each with `classifyLoose` (build tree, disposable pattern,
generated, ignored under `ignored_files`, unique), and a unique one keeps
with the rule's own evidence under the repository check. The session branch
is never judged, because `DestroySession` leaves it in place whenever it
holds unmerged commits (R5).

The verdict is the rule's: same check code, same evidence words, same
`removal.Check` values. Siblings, the shared clone's branches and the
instance's `.niwa/` files are never read, because neither the walk's
filtering nor the narrowed read reaches them (R1). No `Unit` or `Policy`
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

- The session record's `IgnoredFingerprints`, written by
  `recordIgnoredBaseline` once `WorktreeCreate` setup succeeds, holds every
  ignored file niwa and the workspace's setup scripts put in the worktree,
  with a content fingerprint.
- A record without fingerprints (written before that field existed, or whose
  recording failed) should fail toward keeping.

#### Chosen: the recorded ignored-file fingerprints feed the generated predicate

`EvaluateWorktree` takes the worktree's baseline fingerprints and wraps
`readRepo`'s `generated` predicate: a path whose fingerprint matches the
baseline is `ClassGenerated`, as a hashed `managed_files` entry is today. A
niwa file whose contents changed no longer matches, so it is judged under
`ignored_files` like any other ignored file: unique under `unique`,
disposable under the default (R6). Setup-script output recorded at create is
niwa's too, which matches its purpose: it is reproducible and nobody wrote it
by hand. With no fingerprints the predicate adds nothing, so under `unique`
niwa's files keep and the worktree stays, with the evidence naming them.

#### Alternatives Considered

**Record each installed file in the instance's `managed_files` with its
hash**, as the pre-warmed settings fix in #1052 does for one file. Rejected:
every hook run would write instance-wide state that concurrent hook runs
share, every teardown would have to remove its entries, and setup-script
output wouldn't be covered.

**Treat niwa's install paths as a fixed disposable pattern list.** Rejected:
patterns ignore content, so an edited `settings.local.json` or a hand-edited
`.local.env` would never keep, against R6.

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
every entry `git status --porcelain --untracked-files=all` reports, with
content hashes. On failure, `reconcileFailedHookCreate` fingerprints again
and compares. Any added, removed or changed path keeps the worktree, prints
`niwa: kept <worktree>: setup output: <first path>` and returns the original
error with "the worktree was kept". With no difference it asks the worktree
verdict, with the boundary fingerprints as its baseline (so niwa's install
reads as niwa's even with no record), and removes the worktree, branch and
record when the verdict lets it go (R11). A failure before the callback ran
means no workspace step ran, so only the verdict decides. A baseline that
couldn't be taken fails the create at that point.

This settles the question the PRD put to the design: a failed setup with
nothing to keep removes its worktree. The agent never gets the path of a
worktree whose create failed, the hook's error carries the cause, and an
empty leftover only brings back the orphans the rollback exists to prevent.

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
inner guard, so what git status keeps today stays kept (R3a), and its
`git branch -d` still leaves a session branch with unmerged commits. The
helper calls no removal gate, reads no session facts and lists no processes,
so it doesn't reach `removalGateEnv`, `removalGate`, the new sessions-ended
helper or `unitSessionFacts`. The deadline is a new constant,
`worktreeVerdictDeadline = 30 * time.Second`, equal to the removal gate's
budget but not that variable, which the concurrent change edits.

#### Alternatives Considered

**Put the verdict inside `DestroySession` behind a guard interface.**
Rejected: `DestroySession` also serves the forced bootstrap rollback and the
sweep, which has its own evaluation, and the `worktree` package would have to
carry a removal-rule dependency it doesn't have.

**Call the workspace's pre-removal command (the removal gate) as the sweep
does.** Rejected: the PRD doesn't ask for it, and its environment is exactly
the code the concurrent sessions-ended change rewrites.

## Decision Outcome

Every non-forced worktree removal asks one new removal-package function,
`EvaluateWorktree`, before it deletes anything. It is the sweep's existing
single-worktree evaluation followed by the repository check's own read of
that worktree, narrowed to the worktree's detached HEAD and per-worktree
refs, with niwa's recorded fingerprints counting as generated files. So the
evidence on a keep is the rule's, siblings and the shared branches don't
leak in, and niwa's installed files read as niwa's while an edited one is
judged like any other. The failed-setup rollback adds one thing the rule
can't give it: an in-memory fingerprint taken between niwa's install and the
first workspace hook script, so any setup output keeps the worktree whatever
`ignored_files` says, and an untouched failed worktree is removed as today.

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
narrowing field on the unexported `repoPolicy` and one new exported function.
That function is in the same package the concurrent change may also touch for
other reasons, so the open risk is a merge conflict in `repo.go`, not a
behavior conflict.

## Solution Architecture

### Overview

```
niwa worktree destroy  ─┐
WorktreeRemove hook     ├─► worktreeVerdict ─► removal.Env.EvaluateWorktree
SubagentStop hook*      │        │                 ├─ EvaluateSweptWorktree (walk, config check, refs)
failed-create rollback ─┘        │                 └─ readRepo(worktree, narrowed refs, baseline generated)
                                 │
                   keep ◄────────┴────────► SweptWorktree
              (kept line, exit/report)          │
                                                ▼
                         worktree.DestroySession(force=false, git=swept, remover=swept)
                         attach lock ─ git status guard ─ ref re-read ─ no-follow remove ─ branch -d

* SubagentStop runs worktree.WorktreeUnchanged first, as today.
```

### Components

**`internal/removal/worktree_verdict.go` (new).**
`func (e *Env) EvaluateWorktree(ctx context.Context, instance, workTree string, p Policy, baseline map[string]string) (*SweptWorktree, Verdict)`,
where `baseline` maps a path relative to the worktree to its recorded
fingerprint. `EvaluateWorktree` translates each key to the instance-relative
form `readRepo`'s `generated` predicate is called with, by prefixing the
worktree's label from the walk (the same `wtRel` `EvaluateSweptWorktree`
already computes), so a baseline entry `.local.env` matches the predicate's
`.niwa/worktrees/<id>/.local.env`.
It calls `EvaluateSweptWorktree`; a non-empty keep becomes a `Verdict` with
one `Check{Name: CheckRepository, Evidence: keep}`. Otherwise it builds the
worktree's `repoTarget` from the sweep's result and calls `readRepo` with a
`repoPolicy` whose `ignoredUnique`, `disposable` and build trees come from
`p` as the repository check builds them, whose `generated` predicate is the
instance's managed files or a baseline fingerprint match, and whose new
`judgeRefs` field selects only this worktree's detached HEAD and
per-worktree refs. A detached HEAD is first tested with
`git for-each-ref --contains <oid>` over `refs/heads/`, `refs/tags/` and
`refs/remotes/`; a hit drops it from the judged refs. The returned
`Verdict.Checks` are the read's keeps, each named `CheckRepository`;
`Verdict.Kind` is `Reap` only when there are none. With `p.ConfigError` set,
the same fail-toward-keeping substitution `Evaluate` makes applies.

The baseline is a plain map so `removal` gains no dependency on the
`worktree` package; the cli helper passes the record's
`IgnoredFingerprints.Files`, or the rollback's boundary fingerprint, which
has the same path-to-fingerprint shape with untracked entries added.

`EvaluateSweptWorktree` returns the walk's own keeps that name no path (an
unreadable instance directory, a failed walk) as keeps for every worktree.
That is deliberate: they are failures to read, and failing toward keeping
means a worktree can't be judged when its instance can't be walked.

`readRepo` runs on every member repository `EvaluateSweptWorktree` found
under the worktree (its own, then each submodule, gitlink and nested
repository), so a submodule's unique files and unheld commits keep the
worktree too; only the worktree's own read gets the narrowed refs, while a
nested repository's refs are judged in full, since its git directory goes
with the worktree.

**`internal/removal/repo.go` (changed).** `repoPolicy` gains
`judgeRefs func(ref) bool`; nil judges every ref, as now. The ref loop in
`readRepo` skips a ref the function rejects. No exported type, no `Unit` or
`Policy` field and no check order changes.

**`internal/cli/worktree_verdict.go` (new).**
`func worktreeVerdict(w io.Writer, workspaceRoot, instanceRoot string, st worktree.SessionLifecycleState, baseline map[string]string, deadline time.Duration) (swept *removal.SweptWorktree, kept bool)`.
It loads the workspace configuration (an unreadable one, or invalid removal
settings, keeps with that reason), builds `newRemovalEnv` and
`removalPolicy(cfg, env)` as `keptByRule` does, runs `EvaluateWorktree`
under `context.WithTimeout(deadline)`, and on a keep prints each line from
`keptUnitLines(<worktree path>, verdict)` through `reportKeptUnit`, so the
name and evidence pass `removal.ScrubEvidence`. A context that expired keeps
with "the worktree's verdict timed out after 30s". Teardown and destroy pass
`st.IgnoredFingerprints.Files` (nil when the record has none).
`worktreeVerdictDeadline = 30 * time.Second`.

**`internal/cli/worktree_destroy_resolve.go` (changed).** Without `--force`,
`destroySessionWorktrees` and `destroyOneWorktree` call `worktreeVerdict`
per worktree; a keep leaves that record active, the loop goes on to the next
worktree, and the command returns an error once all were tried, so it exits
non-zero if any was kept (R8). With `--force` nothing changes.

**`internal/cli/session_from_hook_cmd.go` (changed).**
`teardownHookSession` calls `worktreeVerdict` after `releaseHookAttachLock`
and before `DestroySession`; a keep returns with the record active and exit
0 (R9). `runFromHookSubagentStop` keeps `WorktreeUnchanged` in front, then
reaches the same teardown. The `WorktreeCreate` handler holds the boundary fingerprint
in a local variable its `BeforeWorktreeHooks` closure fills, and passes it to
`reconcileFailedHookCreate` as a new `boundary *worktree.WorktreeFingerprint`
argument (nil when the closure never ran). The rollback fingerprints again
as its first act after `ApplyToWorktree` returns; niwa writes nothing into
the worktree between a failing hook script and that read, because
`ApplyToWorktree` returns on the script's error before its step 6 and the
handler's own records live under the instance's `.niwa/sessions/`, outside
the worktree. A difference keeps with the setup-output line; otherwise it
calls `worktreeVerdict` with `boundary.Files` and removes through the swept
remover. A test pins that a failure with no script output removes the
worktree, so a later niwa write in that window would show up as a failing
test rather than a silent keep.

**`internal/workspace/worktree_content.go` (changed).**
`WorktreeApplyOptions.BeforeWorktreeHooks func() error`, called between step
4 (`EnsureRepoExclude`) and step 5 (`runWorktreeHooks`); its error fails the
create there.

**`internal/worktree/unchanged.go` (changed).** A `WorktreeFingerprint`
type (`Files map[string]string`, the same shape as `IgnoredFingerprints`) and
a `FingerprintWorktree(ctx, path, git)` that adds the
`git status --porcelain --untracked-files=all` entries, with content hashes,
to the ignored-file fingerprints, plus a `Diff` that returns the sorted
added, removed and changed paths. Files are opened with `O_NOFOLLOW` and
`O_NONBLOCK`, and only regular files are read, so a FIFO or a link swapped in
can't hang or redirect the read; a link is fingerprinted by its target text.
The boundary fingerprint runs under the same 30-second deadline, and an
expiry fails the create before any hook script runs.

### Key Interfaces

- `EvaluateWorktree` returns `(*SweptWorktree, Verdict)`. A nil swept
  worktree always comes with a keeping verdict.
- Kept lines: `niwa: kept <worktree path>: repository check: <evidence>` for a
  rule keep; `niwa: kept <worktree path>: <reason>` when no verdict was
  reached (config unreadable, timeout, walk or ref read failure);
  `niwa: kept <worktree path>: setup output: <path>` for a failed setup's
  output. All pass `ScrubEvidence` (name capped at 80, evidence at 400).
- Failed-create error text: the existing
  `niwa: error: installing content into worktree <id>: <cause>` followed by
  `(the worktree was kept: <reason>)` or `(the partially created worktree was
  rolled back)`.
- Destroy exit: an error naming every kept worktree, after every target was
  tried.

### Data Flow

1. The caller has the session record (`SessionLifecycleState`) with its
   validated worktree path and, for teardown and destroy, its recorded
   `IgnoredFingerprints`; the rollback has its boundary fingerprints.
2. `worktreeVerdict` reads the workspace configuration and builds the policy;
   no session facts or process lists are read.
3. `EvaluateWorktree` walks the instance (no git), runs the configuration
   check on every repository under the worktree, records HEAD and
   per-worktree refs, then reads the worktree's status, loose files and
   narrowed refs.
4. A keep prints and returns. A let-go hands the `SweptWorktree` to
   `DestroySession`, which takes the attach lock, runs `git status`, and
   removes through the swept remover, which re-reads the refs and the
   configuration first and keeps with "changed during the pass" on any
   difference.
5. Nothing new is persisted. The record's `Status` moves to `ended` only when
   `DestroySession` removes the worktree, as today.

## Implementation Approach

### Phase 1: The worktree verdict in the removal package

Add `judgeRefs` to `repoPolicy`, the reachability pre-check, and
`EvaluateWorktree`, with table tests in `internal/removal` built on
`removaltest` fixtures: a unique ignored file under `unique` and under the
default, a baseline-matching niwa file, an edited niwa file, an untracked
unignored file, a detached commit held by no ref, one a local branch
reaches, a sibling worktree with its own unique file and detached commit,
a session branch with unpushed commits, an unreadable configuration and a
git failure.

Deliverables:
- `internal/removal/worktree_verdict.go`, `internal/removal/worktree_verdict_test.go`
- `internal/removal/repo.go` (the narrowing field)

### Phase 2: The fingerprint boundary in worktree setup

Add `FingerprintWorktree` and its diff, and the `BeforeWorktreeHooks`
callback in `ApplyToWorktree`, with tests that a callback error fails the
create before any worktree hook script runs.

Deliverables:
- `internal/worktree/unchanged.go`, `internal/worktree/unchanged_test.go`
- `internal/workspace/worktree_content.go` and its test

### Phase 3: Wire the four callers

Add `worktreeVerdict` and call it from the destroy resolver (every target
form and the `session destroy` alias), the hook teardown, `SubagentStop` and
the failed-create rollback. Update `destroy_session_callers_test.go` and
`removal_callers_test.go` where they pin the old remover, and add the PRD's
acceptance cases as scratch-directory tests that point `HOME`, the XDG
directories and niwa's state and jobs roots at `t.TempDir()`, including a
shortened deadline for the timeout case and a control character in a kept
file's name for the scrub. Run them with targeted `go test ./internal/cli/
-run <Name>`; hosted CI runs the whole package.

Deliverables:
- `internal/cli/worktree_verdict.go`, `internal/cli/worktree_verdict_test.go`
- `internal/cli/worktree_destroy_resolve.go`, `internal/cli/session_from_hook_cmd.go`
- updated caller tests

### Phase 4: Guide

Describe what keeps a worktree, the kept line, and that a failed setup keeps
its output, in `docs/guides/worktree.md`.

Deliverables:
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
worktree and its admin directory. The rollback's baseline is kept in memory,
so nothing new is written to disk.

**Network and credentials.** For a detached commit no local ref reaches, the
held-ref proof may query a remote with the user's credential helpers. The
proof reuses the rule's `selectProofs`, which accepts a remote only when its
normalized URL equals the clone URL the workspace configuration gives the
repository, so an agent that edits the clone's remote URL gets no network
call to its host: no proof remote is found and the worktree keeps. Every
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
- No code the concurrent sessions-ended change edits is touched.

### Negative

- Under `unique`, a worktree whose agent produced a build or dependency tree
  is kept at session end unless the workspace declares it disposable or a
  build tree.
- A detached commit held only by a remote the host can't reach keeps the
  worktree; offline session ends leave worktrees behind.
- A worktree record without fingerprints keeps under `unique`, so worktrees
  made before the fingerprint field existed stay until a person destroys
  them.
- Hook teardowns now pay a walk of the instance and, for a detached HEAD, a
  possible network call, inside the hook's time.
- `repo.go` gains a narrowing field; a reader of `readRepo` has one more
  thing to hold in mind.

### Mitigations

- Every keep names the check and the path, and `niwa worktree destroy
  --force` removes it once a person has looked.
- The local reachability pre-check avoids the network for the common
  detached case, and the 30-second deadline bounds the rest; a timeout keeps.
- `judgeRefs` is nil for every existing caller, and the Phase 1 tests pin
  that `Evaluate`'s results don't move.
