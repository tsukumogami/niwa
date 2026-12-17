---
schema: design/v1
status: Planned
problem: |
  `niwa cleanup` and an unforced `niwa destroy` decide with
  `workspace.ScanInstance`, which reads less than `removal.Evaluate`, the
  rule reap, rollback and `niwa watch discard` use. Hand removal has to keep
  at least what the rule keeps, name it in the rule's words, read the
  directories niwa doesn't list, and stop letting a typed name confirm past
  held work, without loosening anything the scan refuses today and without
  colliding with the worktree-removal change in flight.
decision: |
  Cleanup and destroy keep the hand-removal scan and add a new
  `removal.EvaluateHand`, which runs the rule's hold, records, repository and
  outside checks (not liveness) and refuses on the union of both judges, with
  the rule's own evidence lines and a `held` loss kind in JSON. A review
  clone is judged against a pull-request head niwa records in its host store
  before every fetch, read in the rule's own object store, for every route.
  Workspace-wide destroy judges every unlisted directory first. The typed
  name stops confirming past held work; the waivers list what they waive.
rationale: |
  Calling the rule keeps one definition of every check, so reap and hand
  removal can't drift and the evidence matches byte for byte; keeping the
  scan means nothing it refuses loosens. Leaving liveness to the commands
  avoids keeping the invoking shell's instance and an idle session's. A head
  recorded outside the instance is the only source the session under review
  can't move. The build waits for niwa#1057 and lands review heads first so
  no phase makes untouched reviews unremovable.
upstream: docs/prds/PRD-hand-removal-keeps-reap-set.md
decision_provenance: inline-resolved
---

# DESIGN: hand-removal-keeps-reap-set

## Status

Planned

## Context and Problem Statement

niwa has two judges for "may this instance go?". The removal rule,
`removal.Evaluate` in `internal/removal/rule.go`, runs six checks over a
unit: liveness, hold, records, repository, outside and named files. Its
repository check reads every ref (tags included), every worktree HEAD,
stashes, `git status` with ignored files the workspace's
`[session.removal]` settings mark unique, and the index flags
(skip-worktree, assume-unchanged) that hide an edit. Its outside check
reads every file in the instance outside every repository that isn't in
the instance's managed-files list. Reap, the rollback of a failed dispatch
(`keptByRule` in `internal/cli/rollback_rule.go`) and `niwa watch discard`
ask it.

`niwa cleanup` (`internal/cli/cleanup.go`) and `niwa destroy`
(`internal/cli/destroy.go`) ask `workspace.ScanInstance`
(`internal/workspace/scan.go`) instead. The scan reads `refs/heads` only,
`git status` without ignored files, no file outside a repository, no index
flags, and skips a review instance's pull-request clone altogether through
`reviewNotWork` in `destroy_worktrees.go`. It also finds things the rule
doesn't: a branch whose pull request merged or closed without its commits
(`unlanded`), a branch the forge couldn't be asked about (`unverified`), a
linked worktree outside the instance (`external-wt`), and disposable
untracked files. At a terminal, `niwa destroy` lists what the scan found
and goes ahead once the instance name is typed. `niwa destroy --workspace`
scans without reading releases and goes ahead once the workspace name is
confirmed, and both it and the empty-root path remove the whole root,
including any directory under it with clones and no `.niwa/instance.json`,
which `workspace.EnumerateInstances` never lists.

The requirements this design answers, stated so the design stands alone:

- Hand removal applies the rule's repository, outside, records and hold
  checks to every instance it would remove, and refuses any instance they
  keep (R1), while every loss kind the scan reports today still refuses
  (R2). The five holdings the scan misses (a local-only tag, an ignored
  file marked unique, an outside file, an index-hidden edit, a reviewer's
  commit in a pull-request clone) each refuse and are named (R3).
- Each rule keep is named with the check's name (`repository`, `outside`,
  `records`, `hold`) and the exact evidence text the rule produced, one
  line per keeping check, not only the first (R4). Under `--json`, a
  destroy refusal uses reason `unpushed-work` and the `losses` array that
  cleanup uses, with a new loss kind `held` carrying `check`, `evidence`
  and `paths` (R5).
- A review instance's pull-request clone is judged the same way by every
  route: commits the pull request's recorded head holds aren't work,
  anything else in the clone is (R6). The recorded head lives outside the
  instance, outlives a refused discard, and is written before niwa fetches
  a new head into the clone (R7). Without it, the clone keeps.
- Destroying a workspace or an empty root reads every unlisted directory
  under the root first; held work, a file that isn't provisioning output,
  or an unreadable directory keeps the root (R8).
- Typing the instance name no longer confirms past held work; choosing an
  instance from the pick and confirming the workspace name stay, as
  target confirmations (R9). `destroy --force` and `cleanup
  --discard-unpushed` waive held items, print each one they waived and
  record them; neither waives the instance lock or the job-directory
  check (R10). `--workspace` takes no waiver.
- A refusal ends with the next step per kind of item (push, `niwa release
  add`, copy out and delete, remove the hold marker) and names the waiver
  only at a terminal (R11). Every route reads releases, `--workspace`
  included (R12). `niwa destroy` run from a shell inside the instance
  still works (R13). The commands keep their own session checks and don't
  take on the rule's session-activity keeps (R14). An instance holding
  nothing goes with no prompt for a named instance (R15).
- Nothing a hand route keeps today is removed by it afterwards, except a
  released item under `--workspace` and a review instance holding only its
  pull request's commits (R16). Anything the rule can't read keeps (R17).
  No new configuration key or flag (R18). Everything is testable against a
  scratch root (R19).

Two pieces of code in flight bound the change. The worktree-keep work
(niwa#1057) edits `internal/removal/repo.go` (`readRepo`, `classifyLoose`,
`listStashes`, `repoPolicy`, adding `worktreeNarrowing`, `listOwnStashes`
and `listsWorktree`) and renames `isWorkspaceRoot` to `IsWorkspaceRoot` in
`internal/workspace/state.go`. Release by proof (#959) and the earlier
removal-rule work (#1039, #1040, #1041, #1056) are shipped and their
behavior stays as it is.

## Decision Drivers

- **One rule.** Later work defines refusal verdicts once and retries
  half-removed directories against the rule; a second copy of the rule's
  checks inside the scan would drift from it.
- **Stricter only.** Every refusal the scan produces today survives,
  including the forge-backed `unlanded` and `unverified` checks the rule
  doesn't make.
- **Same words.** A refusal's evidence for a rule keep has to be
  byte-identical to the evidence reap prints, so it comes from the same
  `Check.Evidence` value, not from a reformatting of it.
- **Liveness belongs to the caller.** Destroy and cleanup already decide
  about running sessions (preflight, `[session.before_remove]`); the
  rule's liveness and session-activity checks were written for a removal
  nobody asked for and would refuse a person's own worker, or the shell
  the person typed the command in.
- **Fail toward keeping.** Unreadable settings, a missing recorded head,
  an unreadable directory: each keeps, with the reason named.
- **Small surface against niwa#1057.** The change should touch as few of
  the functions #1057 edits as it can, and name the ones it can't avoid,
  so the build can rebase onto #1057 once it merges.
- **No new configuration** and no new flag; the PRD rules both out.
- **Testable offline.** Functional scenarios build scratch roots with
  `localGitServer` bare remotes; nothing reaches a real workspace.

## Considered Options

### Decision 1: How cleanup and destroy apply the removal rule

Resolved inline.

`removal.Evaluate` runs six checks from a table in rule order and returns
every keeping check with its evidence. Hand removal needs four of them:
hold, records, repository and outside (R1). It must not take on liveness,
whose process-tree read keeps any instance a live process has its working
directory in, the shell that ran `niwa destroy` included (R13), nor the
session-activity keeps inside the hold check (R14).

Key assumptions:

- `sessionKeeps` returns nothing for a `Unit` with no `Sessions`, so the
  hold check reduces to the `.niwa/dispatch-retain` marker.
- The scan's forge calls (`unlanded`, `unverified`) stay as they are.

#### Chosen: a hand-removal entry point beside Evaluate

`removal.EvaluateHand(ctx, u, p)` runs the same check functions as
`Evaluate`, in the same order, minus `checkLiveness` and the named-files
placeholder. The caller fills `Unit` with the instance path, its
`Releases` and its review heads, and no `Sessions`; `Marked` is false, so
the records check keeps only an unreadable `.niwa` or `.niwa/pids`.
Because the evidence comes from the same functions, a refusal's text for a
rule keep is the text reap prints for it (R4). Cleanup and destroy keep
running `workspace.ScanInstance` and refuse on the union of its losses and
`EvaluateHand`'s checks, so every kind the scan reports still refuses
(R2) and the forge-backed checks the rule doesn't make survive.

#### Alternatives Considered

**Widen `workspace.ScanInstance`.** Teach the scan to read tags, ignored
files the workspace marks unique, outside files and index flags. Rejected:
a second copy of four checks that would drift from the rule, with words
that differ from reap's.

**Call `keptByRule`, as the failed-dispatch rollback does.** Rejected: it
runs liveness (which keeps the instance of the shell that ran niwa), loads
no releases, and keeps an idle interactive session; bending it to fit
would change a rollback helper's contract.

**Call `Evaluate` with `Liveness` set to gone and drop liveness and
session checks from its result.** Rejected: the process listing still has
to be built, and filtering checks after they ran hides what should never
have run.

### Decision 2: Telling a reviewer's commit from the pull request's

Resolved inline.

A review instance's pull-request clone is a shallow, detached clone of the
pull request's head with no remote. The rule gives it no proof remote, so
`checkHeld` keeps every review instance; the scan skips the clone through
`reviewNotWork`, so a reviewer's own commit there goes unread. R6 wants
one judgment for every route, against a head the session under review
can't change; R7 wants that head to outlive a refused discard and to be
written before niwa fetches a new head.

Key assumptions:

- A review repository's clone holds one fetched head at a time.
- A review created before this change has no record and keeps until a
  person waives it (the PRD's Known Limitations accept this).

#### Chosen: a review-head record in niwa's host store

`niwa watch` writes `~/.niwa/w-<key>/review-heads/<instance>.json`, bound
to the instance's creation time the way the release store is, listing for
each review repository the pull-request head it is about to fetch. It
writes the record before the fetch, on the first stage and on every
continuation, and never deletes it while the instance exists; destroy,
cleanup and reap delete it with the instance. Every caller of the rule
loads it into a new `Unit.ReviewHeads` field, as it loads `Releases`. In
the repository check, a commit that a recorded head for that repository
contains counts as held (the way a proof remote's tip holds it), so the
pull request's commits never keep and anything beyond them does.
The ancestry read doesn't trust the clone: the rule copies the clone's
commits into its own object store (the store `checkHeld` already uses for
proof remotes, where every object is hash-verified) and walks from the
recorded head there, with replace objects off and no graft or shallow
file of the clone's in effect. A recorded head that isn't a commit in
that store keeps. The scan keeps skipping the pull-request clone through
`reviewNotWork`, as it does today, so its forge checks never read the
pull request's commits as `unlanded`; the rule is the clone's only judge,
for destroy, cleanup, discard, the review rollbacks and reap alike. That
means the rule itself stops receiving `reviewNotWork`: today `niwa watch
discard` (`teardownStagedRecord`) and the review rollbacks
(`rollbackUnit.NotWork` in `watch.go` and `rollback_rule.go`) pass it as
`Policy.NotWork`, and `checkRepositories` skips a `NotWork` repository
before `readRepo` runs, so the recorded head would never be read on those
routes and a reviewer's commit would go with the instance. Those callers
pass the review heads instead and leave `NotWork` empty; `reviewNotWork`
stays only as the scan's skip list. A review instance with no record then
keeps on every route, which is the fail-toward-keeping case R6 names.

#### Alternatives Considered

**The staged record under `<root>/.niwa/watch/<handle>.json`.** Rejected:
watch deletes it even when the rule keeps the instance, and a continuation
saves the new head only after fetching it.

**A ref inside the clone (`refs/niwa/review-head`).** Rejected: the
session under review can move it.

**Keep skipping the clone in hand removal altogether.** Rejected: leaves the
reviewer's commit unprotected and disagrees with the rule.

**Judge the clone like any repository.** Rejected: every review instance
becomes unremovable without a waiver.

### Decision 3: Reading directories niwa doesn't list

Resolved inline.

`niwa destroy --workspace` and the empty-root path remove the whole root
with `os.RemoveAll`. A directory under it holding clones and no
`.niwa/instance.json` is never listed by `workspace.EnumerateInstances`
and never read (R8). The rule tolerates a missing `.niwa`, but without a
managed-files list every file niwa generated reads as an outside file.

Key assumptions:

- What provisioning writes at an instance's top level can be listed from
  the workspace configuration without provisioning.

#### Chosen: enumerate, then judge each with the hand entry point

`workspace.UnlistedDirs(root)` lists every entry directly under the root
that is a real directory, isn't dot-prefixed (the root's own state, such
as `.niwa` and `.claude`) and has no `.niwa/instance.json`, whatever its
name. Both workspace-wide paths call it before any removal and
judge each directory with `EvaluateHand` plus the scan's repository
losses. For a directory with no managed-files record, the outside check
treats the top-level names the configuration has provisioning write as
provisioning output (a new `Policy.ProvisionedNames`, read only when the
instance has no managed-files list). Any keep, or a directory that can't
be read, refuses the whole root and names the directory; nothing is
removed.

#### Alternatives Considered

**Keep every unlisted directory.** Rejected: one interrupted provision
would block every workspace destroy until someone cleared it by hand,
which the PRD's criterion for a clean leftover rules out.

**Read only the repositories in an unlisted directory.** Rejected: a
person's loose file there would go unread.

**Write an instance marker into the directory and destroy it as an
instance.** Rejected: it writes before reading, and the directory would
look like a real instance to every other command.

### Decision 4: Refusals, confirmation and waivers

Resolved inline.

Cleanup refuses held work with reason `unpushed-work` and a `losses`
array; destroy refuses without a terminal with a plain error and, at a
terminal, lists losses and goes ahead on the typed instance name. Reap's
`keptUnitLines` prints only the first keeping check. R4, R5, R9, R10 and
R11 fix what the output must hold.

Key assumptions:

- The removal record can carry a new `waived` list; it is a host-side
  record, and the program results guide documents the field.

#### Chosen: one refusal value for both commands

A `handRefusal` value in `internal/cli` holds the union verdict. Its text
form prints one line per keeping check, `<check> check: <evidence>`, from
`Verdict.Checks`; then the scan's loss lines as today; then one next-step
line per kind present; and, only when stdin is a terminal, one last line
naming the waiver. Its JSON form is the refusal document cleanup already
prints, with reason `unpushed-work` and a new loss kind `held` whose
fields are `check`, `evidence` and `paths`. Destroy's typed-name prompt
for held work goes away; the pick at a root and the `--workspace` name
confirmation stay. `--force` and `--discard-unpushed` render the same
items as `waived <check> check: <evidence>` lines and add them to the
removal record written before the first deletion.

#### Alternatives Considered

**A new reason word for rule keeps.** Rejected: two reasons for one
condition, and the PRD fixes `unpushed-work`.

**Keep the typed-name confirmation and list held items above it.**
Rejected: the habitual-confirmation gap the PRD closes.

**Reuse reap's `keptUnitLines`.** Rejected: it prints the first keeping
check only.

### Decision 5: Ordering the build against the worktree-keep change

Resolved inline.

The worktree-keep change (niwa#1057) is open and edits
`internal/removal/repo.go` and `internal/workspace/state.go`. Decision 2
has to reach `readRepo`, where the per-repository proof set is built.

#### Chosen: build after niwa#1057 merges, review heads first

The whole build starts from a main that holds niwa#1057, so no phase
rebases across it. The review heads land first: once the hand entry point
reads review clones through the rule, an untouched review instance would
otherwise keep until a waiver, which R16 rules out.

#### Alternatives Considered

**Build in parallel and rebase.** Rejected: both changes edit `readRepo`'s
ref gathering and `internal/workspace/state.go`; rebasing across them
risks dropping one side's behavior.

**Hand entry point first, review heads later.** Rejected: between the two,
cleanup and destroy would refuse every review instance.


## Decision Outcome

The commands keep their scan and add the rule. `niwa cleanup` and
`niwa destroy` (one instance, the pick, each instance under
`--workspace`) call `removal.EvaluateHand` beside `workspace.ScanInstance`
and refuse on the union; the evidence lines come from the rule's own
checks, so they match reap's text exactly. Liveness stays with the
commands: the rule's process and session-activity reads never run for a
hand removal, which is also why a shell inside the instance no longer
matters. A review clone is judged against a head niwa records in its host
store before every fetch, so the pull request's commits go and a
reviewer's commit keeps, on every route including reap. The workspace-wide
paths enumerate directories niwa doesn't list and judge each the same
way before removing the root. One refusal value renders text and JSON for
both commands, drops the typed-name confirmation for held work, and
renders the waivers' listing. The build starts once niwa#1057 has merged,
with the review heads first.

## Solution Architecture

### Overview

Two new pieces in `internal/removal` (the hand entry point and the
review-head input), a new `internal/reviewhead` package for the record,
one in `internal/workspace` (unlisted-directory
enumeration), one in `internal/watch` (writing the review-head record),
and one refusal value in `internal/cli` that cleanup and destroy share.

### Components

- **`removal.EvaluateHand`** (`internal/removal/rule.go`). Filters
  `Evaluate`'s own check table to `checkHold`, `checkRecords`,
  `checkRepositories` and `checkOutside`, runs them in `checkOrder` with
  the same `evalState`, and returns a `Verdict`. The check table, a map
  local to `Evaluate` today, moves to a package-level function both call,
  along with the `ConfigError` handling, so neither copies the other;
  `Evaluate`'s behavior is unchanged. Every hand route builds the
  `Policy.Env` the repository check runs git with, not only the unforced
  route that has worktrees to judge, as `destroyWorktrees` does today.
- **Review heads** (`internal/removal/rule.go`, `repo.go`, `held.go`).
  `Unit.ReviewHeads []ReviewHead{Repo, Commit}`. `readRepo` passes the
  heads for its repository through `repoPolicy` into the proof set it
  builds; `checkHeld` treats a ref whose commit a recorded head contains
  (an ancestry read in the rule's own object store, never in the clone's; a parent missing from a shallow fetch, or any read error, keeps) as held. With no head for a remote-less
  clone, nothing changes: it keeps, as today.
- **Review-head store** (new package `internal/reviewhead`, shaped like
  `internal/release`). `Load` and `Write` as in Key Interfaces; the file `~/.niwa/w-<key>/review-heads/<instance>.json`,
  written by temp-file-and-rename, same binding and permissions as the
  release store. It accumulates: every head watch fetches is added and
  none is dropped while the instance exists, so a force-pushed pull
  request's earlier head still holds its commits.
- **Watch writer** (`internal/cli/watch.go`, `watch_continue.go`,
  `internal/watch/fetch.go`). Writes the record before the clone's first
  fetch and before every continuation fetch; deletion only with the
  instance.
- **`workspace.UnlistedDirs`** (`internal/workspace/state.go` or a new
  file beside it). Returns the unlisted directories under a root.
- **`Policy.ProvisionedNames`** (`internal/removal/rule.go`,
  `outside.go`). Top-level names counted as provisioning output when an
  instance has no managed-files record; built by the caller from the
  configuration. Only a regular file (or, for a directory provisioning
  writes, a real directory) with such a name counts; a link or other
  type with that name is judged like any outside file.
- **`Policy.JudgedWorktrees`** (`internal/removal/rule.go`, `outside.go`).
  The instance-relative paths of the linked worktrees under
  `.niwa/worktrees` that a hand caller judges itself. Destroy and cleanup
  already read each linked worktree's configuration and a fresh status,
  so they pass every worktree they found; the outside check then walks
  `.niwa/worktrees` and skips only those paths, so a stray file beside
  them still keeps. A hand caller passes a non-nil slice even when it
  found no worktree. Reap passes one too, built per unit from
  `removal.FindWorktrees` on the unit's instance, so reap and a hand
  removal give one answer on an instance holding a clean linked worktree.
  The rule's walk finds each linked worktree as a repository, so the
  repository check still reads its status and branches; the slice only
  stops the outside check from counting the worktree directories again. Nil
  counts `.niwa/worktrees` whole and is left only to a caller that judges
  no worktree itself.
- **`handRefusal`** (`internal/cli/hand_refusal.go`, new). Built from a
  `workspace.ScanResult` and a `removal.Verdict`; methods `Text(tty bool)`
  and `JSON()`; next-step lines from a table keyed by check name and loss
  kind.
- **Callers.** `runCleanup` (`cleanup.go`), `runDestroy` and its pick
  (`destroy.go`), `runDestroyWorkspace` and `runDestroyEmptyWorkspace`
  (`destroy.go`), `niwa watch discard` (`watch_discard.go`), the review
  rollbacks (`watch.go`), and reap's unit builder (`pass.go`) load
  releases and review heads into the `Unit`. Destroy, cleanup and reap's
  pass each set `JudgedWorktrees` on their policy; the pass sets it per
  unit, on its own copy.

- **Removal record** (`internal/cli/pass_act.go`,
  `writeInstanceRemovalRecord`). Gains a `waived` list of
  `{check, evidence, paths}` entries beside the released items, written
  before the first deletion as today.
- **Unlisted-directory unit.** `Name` is the directory's name,
  `InstancePath` its path; it has no instance record, so no creation time,
  no releases and no review heads.

### Key Interfaces

```go
// internal/removal
func EvaluateHand(ctx context.Context, u Unit, p Policy) Verdict

type ReviewHead struct {
    Repo   string // repository path relative to the instance
    Commit string // the pull-request head niwa recorded
}

// Unit gains
ReviewHeads []ReviewHead

// Policy gains
ProvisionedNames []string
JudgedWorktrees  []string // nil: count .niwa/worktrees whole

// internal/workspace
func UnlistedDirs(root string) ([]string, error)

// internal/reviewhead
func Load(home, workspaceKey, instance string, created time.Time) ([]removal.ReviewHead, error)
func Write(home, workspaceKey, instance string, created time.Time, heads []removal.ReviewHead) error
```

The JSON loss entry:

```json
{"kind": "held", "check": "repository",
 "evidence": "local tags no proof remote lists at the same object: tag v1",
 "paths": ["repo-a"]}
```

### Data Flow

Hand removal of one instance:

1. The command resolves the instance and runs its existing preflight
   (lock, running session, `[session.before_remove]`, job directory).
2. It loads the instance's releases and review heads, builds `Policy` from
   the workspace's `[session.removal]` settings (an invalid table sets
   `ConfigError`, which the rule turns into keeping), and calls
   `ScanInstance` and `EvaluateHand`.
3. Union empty: it removes the instance as today. Union not empty and no
   waiver: it builds a `handRefusal`, prints it (text or JSON), exits with
   the refusal status and removes nothing. With a waiver: it prints the
   waived lines, writes them into the removal record, then removes.

Whole workspace: take every listed instance's lock (as `--workspace`
already does) and hold them until the root is gone; enumerate listed
instances and `UnlistedDirs`; judge each listed instance, then rename
each unlisted directory to a holding name and judge it there; if any keeps,
rename the unlisted directories back, refuse naming each kept instance or
directory and remove nothing; otherwise remove the root as today.

Review stage: write the review-head record, then fetch; on discard or
rollback, judge through the rule with the record loaded.

## Implementation Approach

### Phase 1: Review heads

`internal/reviewhead`, the watch writer (a failed write stops the fetch
and the stage), `Unit.ReviewHeads`, the change to `readRepo`, `repoPolicy`
and `checkHeld` with the ancestry read in the rule's own store, and the
callers (reap's unit builder, discard, the review rollbacks) loading the
record. Reap and discard then remove an untouched review instance and
keep one with a reviewer's commit.

### Phase 2: The hand entry point and the refusal

`removal.EvaluateHand`, `handRefusal`, and cleanup and destroy of one
instance (named or picked) calling both judges, with `--json` output, the
dropped typed-name prompt, the waiver listing and the removal-record
entries. Functional scenarios for the four non-review holdings, the scan
kinds, the waivers and the next-step text. Updates `destroy` and
`cleanup` help text and `docs/guides/program-results.md`, and the existing
tests that type the instance name past a loss
(`internal/cli/destroy_confirm_test.go` and the destroy scenarios that use
it).

### Phase 3: Whole-workspace removal and unlisted directories

`workspace.UnlistedDirs`, `Policy.ProvisionedNames`, releases read by
`--workspace`, and both workspace-wide paths judging every listed instance
and unlisted directory before removal. Updates
`test/functional/features/root-scope-safety.feature`, which today relies
on `--workspace` removing an unmarked directory, and the guides that
describe the workspace destroy.

### Functions shared with niwa#1057

The worktree-keep change edits these, and this design touches them:
`readRepo` and `repoPolicy` in `internal/removal/repo.go` (Phase 1), and
`internal/workspace/state.go`, where it renames `isWorkspaceRoot` to
`IsWorkspaceRoot` and Phase 3 adds `UnlistedDirs` next to it. It also edits
`internal/cli/destroy_session_callers_test.go`, which Phase 2's destroy
changes may need to update. This design doesn't touch `classifyLoose`,
`listStashes`, `worktreeNarrowing`, `listOwnStashes`, `listsWorktree` or
`sweep.go`.

## Security Considerations

This design changes what niwa refuses to delete, so its risks are about
deleting something it should keep, or letting an untrusted party steer
that.

**Untrusted input: the instance's own files.** Every file the rule reads
comes from an instance an agent may have written. The rule already reads
them with no-follow opens, byte caps and the `.niwa` usability checks;
`EvaluateHand` reuses those functions, so it inherits that treatment. An
unlisted directory is read the same way, and one that can't be read
keeps the root.

**Who can change the review head.** The record that decides which commits
in a review clone are the pull request's lives in `~/.niwa/w-<key>/`,
outside the instance and outside the workspace root, so the session under
review can't write it through the instance. A session that can write the
home directory could forge a head that holds its own commit and let a
removal take it; the host-store files already carry that exposure for
releases, and the ephemeral-session guide already lists `~/.niwa/` among
the places to deny agent writes. The record is bound to the instance's
creation time, so a re-made instance with the same name doesn't inherit
it. A missing or unreadable record keeps.

**The clone's own git state.** The session under review can write the
clone: replace refs, a grafts file, the shallow file. Any of these could
make its commit look like an ancestor of the recorded head if the
ancestry were read in the clone. The rule doesn't read it there: it copies
the clone's commits into its own store, verifies each object's hash, and
walks from the recorded head with replace objects off and none of the
clone's graft or shallow files in effect. A recorded head that isn't a
commit there keeps.

**A failed record write.** If watch can't write the review-head record,
it doesn't fetch, so the clone never holds commits the record doesn't
cover.

**Provisioning names in an unlisted directory.** Only a regular file or
real directory with a name provisioning writes counts as its output; a
link with that name is an outside file and keeps.

**Judge-then-remove.** Hand removal drops the rule's liveness read, so
nothing in the rule stops a session starting between the judgment and the
removal. The commands already hold the instance lock across preflight and
removal; the workspace path already takes every listed instance's lock
before checking anything and keeps them until the root is removed. An
unlisted directory has no lock, so the workspace path first renames each
one into a niwa-owned holding name under the root (the rename is one
filesystem operation, so a writer that had the old path open keeps
writing into the same directory and nothing new can reach it by name),
then judges it there, after every listed instance. If any directory keeps,
every renamed directory is renamed back and nothing is removed; a rename
back that fails is reported with both names and the root is left in
place.

**Copying from a clone the agent controls.** The copy into the rule's
store runs with the clone's configuration, hooks, alternates and gitfile
redirect ignored, under the same size and time caps the rule's other
store reads use; over a cap, or any error, keeps. The recorded head is
checked to be a full object ID before it is written, the instance name
is the store's file name only after `ValidName`, and a recorded `Repo`
must resolve to a repository inside the instance.

**Names in the output.** Tags, branches and paths in a refusal or in the
`waived` list are chosen by whoever wrote the instance, possibly an
agent. They're printed with control characters escaped and a length cap,
as the rule's evidence already is, and every next-step line is fixed
text, so a program (or a model) reading the refusal gets no instruction
from a name.

**What changes between judging and removing.** The instance lock stops
other niwa commands, not another process writing into the instance after
the judgment; the same window exists for reap today and is accepted. The
workspace path enumerates the root again just before removal and refuses
if anything new appeared. An unlisted directory is judged only after it
has been renamed to its holding name, so a write into it by a process that
had it open before the rename is the only change left in that window,
the same window a listed instance has.

**Permission scope.** No new privilege: the commands read files the user
owns and write one small JSON file per review instance in a directory
niwa already writes. No network call is added; the scan's existing forge
calls are unchanged.

**Supply chain.** No new dependency.

**Data exposure.** Refusal text and JSON now name more paths (tags,
outside files, ignored files). They print to the person's own terminal or
to the calling program, as the scan's losses do today; a file's contents
are never printed.

**Residual risk.** A waiver (`--force`, `--discard-unpushed`) still
deletes held work; it now lists every item first and records it. A
dispatched session can pass a waiver flag without a terminal, as it can
today; the gate's command rules are where a workspace denies that. Reap,
discard and the rollbacks will now remove an untouched review instance
on their own, a new automated removal whose safety rests on the
store-based ancestry read above; a reviewer's commit, stash or dirty file
still keeps. The build carries negative tests for a planted replace ref,
a grafts file, a swapped alternates file and a reviewer commit on top of
the recorded head. A
process with write access to `~/.niwa/` can forge a review head or a
release; that is outside this design and named in the guide.

## Consequences

### Positive

- One rule decides what hand removal and reap keep; a fix to a check
  reaches both.
- A coordinator gets a refusal that names the next step and never needs
  `--force`.
- A reviewer's own commit is protected everywhere, and an untouched
  review goes without a waiver, from reap as well.
- Leftover directories under a root are read before they go.

### Negative

- Hand removal runs two judges and reads more, so a destroy of a large
  instance is slower.
- People used to typing the instance name past a loss now have to waive
  with a flag.
- A review created before this change keeps until waived.
- A workspace destroy with any held instance now refuses entirely.
- The build can't start until niwa#1057 merges.

### Mitigations

- The rule's reads are bounded by the same caps reap uses; no network
  call is added.
- The refusal at a terminal names the waiver as the person's choice, so
  the path forward is in the output.
- The Known Limitation for old reviews is in the guide, with the waiver.
- The refusal names every kept instance, so they can be cleared one by
  one.
