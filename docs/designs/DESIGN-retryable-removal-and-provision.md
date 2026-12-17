---
schema: design/v1
status: Planned
problem: |
  A removal or provision that stops partway leaves a directory niwa can't
  name or finish. The marker (`.niwa/instance.json`) goes inside the same
  recursive delete as everything else, so a stop can hide a directory that
  still holds work or leave a half-deleted one looking healthy. A provision
  writes the marker last, so a kill leaves clones nothing lists. Reap
  renames the directory aside and hand removal doesn't, session records are
  settled at different points on each route, and apply and create never
  take the instance lock removal holds.
decision: |
  The instance marker gains a `lifecycle` field (`provisioning`, `ready`,
  `removing`). Create writes `provisioning` before the first clone and
  `ready` last; every removal route flips it to `removing` after the keep
  rules, deletes in a fixed order with `instance.json` last, and deletes the
  session mapping after the directory. Reap's rename-aside is retired.
  Apply, create and workspace retry take the instance lock, wait briefly,
  and refuse any marker that isn't `ready`. `niwa list` labels the states.
rationale: |
  Keeping the marker until last and carrying the state in it keeps every
  leftover listed and self-describing, which a rename-aside can't (tombstone
  names are skipped by list). The lock plus the marker state replace the
  only barrier the rename gave, and one order on every route makes the same
  stop leave the same leftover. The keep rules run on every attempt, so a
  retry never loosens them.
upstream: docs/prds/PRD-retryable-removal-and-provision.md
decision_provenance: inline-resolved
---

# DESIGN: retryable-removal-and-provision

## Status

Planned

## Context and Problem Statement

niwa removes an instance on three routes: the reap pass (`actReap` in
`internal/cli/pass_act.go`), `niwa cleanup` (`cleanupInstance` in
`internal/cli/cleanup.go`) and `niwa destroy` (`runDestroyInstance` in
`internal/cli/destroy.go`). All three judge the instance with the keep rules
the earlier removal designs settled (the removal rule, the hand-removal
entry point `removal.EvaluateHand`, the worktree verdict, releases by proof)
and then delete it with `DestroyPlan.Remove` in
`internal/workspace/destroy.go`, which calls `os.RemoveAll` on the instance
directory. The requirements this design answers are in the PRD for this
feature; stated so this document stands alone:

- A removal that stops partway leaves something `niwa list` shows as
  half-removed, and running removal again finishes it under the same keep
  rules (R1, R3, R14).
- A provision that stops partway leaves something `niwa list` shows as
  half-made, and removal keeps it when a clone holds a commit nothing else
  holds, naming the commit (R2, R5, R11).
- The session's record goes when its directory does (R7).
- An apply that starts while a removal of the same instance runs waits or
  refuses, and no file appears in the directory being removed (R8).
- Every route uses one order of steps and one handling of the marker (R9),
  and this design says whether the marker goes last or the directory is
  renamed aside first, as the reap pass already does, and why (R10).
- The states are carried by the three answer kinds the parallel
  refusal-kinds work defines (removed; kept because something holds it; kept
  because a check couldn't run). This design adds no fourth kind and no
  wording or JSON for them (R4).

What the code does today, read from the tree:

- **The marker has no place in the order.** `os.RemoveAll` deletes entries
  in whatever order the filesystem lists them. A stop can leave the marker
  with some clones gone (a directory that looks healthy and isn't), or
  clones without a marker (a directory `workspace.EnumerateInstances`
  doesn't list, because it requires `.niwa/instance.json`). `RemovalStartedError`
  records that a delete began, and the callers use it only to decide whether
  to take back the removal record.
- **Reap renames aside; hand removal doesn't.** `actReap` renames the
  instance to `.niwa-tombstone-<name>-<8hex>` under a shared tombstone lock,
  removes inside the tombstone, and on failure renames it back
  (`renameBack`). A later pass recovers leftover tombstones
  (`recoverTombstones`). `EnumerateInstances` skips every name starting
  `.niwa-`, so a tombstone is never listed. `niwa cleanup` and `niwa
  destroy` delete in place.
- **Provision writes the marker last.** `niwa create` claims a name with
  `os.Mkdir` and a `.niwa-claim` file, then `Applier.CreateWith` makes the
  directory contents, clones, and calls `saveInstanceState`, which writes
  `instance.json` last. A failure removes the directory; a kill leaves clones
  and generated files with no marker. `isDeadClaim` only reclaims a
  directory holding nothing but a dead claimer's claim file.
- **Session records settle at different points.** Destroy settles the
  record (`removeOwningSessionsListed`) before the directory goes, cleanup
  (`settleSessionRecord`) after, and the pass last. A stop leaves either a
  record naming a directory that is gone or a directory that outlived its
  record. `niwa sessions` sets `HasInstance` from `os.Lstat`, so a record
  whose directory is gone keeps appearing.
- **Apply and create don't lock the instance.** Removal, cleanup, reap, the
  pass and `niwa workspace retry` take the per-instance flock
  (`takeInstanceLock`). `niwa apply` takes only the workspace apply lock for
  a root apply, and `niwa create` takes the instance lock only to reclaim a
  dead claim. Reap's rename is the only barrier: a writer using the old path
  gets `ENOENT` afterwards.

## Decision Drivers

- **One order, one marker rule.** A stop at the same step must leave the same
  leftover whichever route ran (PRD R9).
- **The leftover must be listed.** Anything that hides it from `niwa list`
  (a tombstone name, a missing marker) fails R1 and R2.
- **A retry never loosens a rule.** The retry runs the same judgment as the
  first attempt, from the directory's current contents (R3, R14).
- **Fail toward keeping.** A directory whose state can't be read is kept and
  reported as kept because a check couldn't run (R6).
- **Small change to what the parallel work edits.** The refusal-kinds work
  owns the answer kinds and edits `actReap`, `cleanupIncomplete`,
  `cleanup_aside.go`, the removal sequence and `RemovalStartedError` in
  `destroy.go`, and `disagreementReason` in `pass_marked.go`. This design
  names where it touches the same places so the build can follow that merge.
- **Additive state files.** An older niwa reading a newer marker must not
  break.
- **No new flag or force path** (R16).
- **Testable in a scratch root** with a failure injected at a named step
  (R15), in the style of the existing function-variable seams
  (`removeTombstoneFunc` and similar).

## Considered Options

### Decision 1: Marker last, or rename the directory aside first

Resolved inline.

Both choices make a stop recoverable. They differ in what a stop leaves, and
whether it is visible.

Key assumptions:

- Removal already holds the per-instance flock for its whole run, and the OS
  drops a flock when its holder dies, so a retry can always take it.
- The keep rules are re-evaluated on every attempt from the directory's
  contents, not from a record of the earlier attempt.

#### Chosen: write a removing state into the marker, delete in a fixed order, remove the marker last

Before the first deletion, and after the keep rules and the hooks that can
refuse have run, removal rewrites the marker with `lifecycle: removing`
(Decision 2 defines the field). Right after the write it judges the
directory again with the same keep rules; work added between the first
judgment and the write (a hook or a shell isn't bound by the lock) is
caught there, and a keep restores the marker's earlier lifecycle and ends
the removal as a refusal. It then deletes in a fixed order. The steps, as
`DestroyPlan` runs them today plus the new ones, are: prune the Claude
plugin records and withdraw the trust grant (both idempotent, so a retry
runs them again); linked worktrees; clones and other top-level entries; the
contents of `.niwa/` other than `instance.json`; `instance.json`; the empty
`.niwa/` and the instance directory; then the instance's ledger and releases
files, which live outside the directory; then the session mapping
(Decision 4). The marker is the last file inside the directory to go. No
rename is involved; the directory keeps its name for the whole removal.

The walk never follows a symlink. It `Lstat`s every entry, removes a symlink
as a link, and recurses only into real directories. Before it reads or
rewrites `.niwa/` or `instance.json`, it checks with `Lstat` that each is a
real directory or regular file, and a symlink there keeps the directory
(answer kind: kept because a check couldn't run). Linked worktrees go through
the existing no-follow `removeChecked` walk, so a `.git` file pointing
outside the instance is never followed.

After a stop at any step before `instance.json` goes, the directory is still
listed, because its marker exists, and it is labeled half-removed because
the marker says `removing`. One window remains: `instance.json` is gone and
the empty directory is not (the directory can't be removed, say). Today
nothing visits such a directory, because `EnumerateInstances` requires the
marker. This design makes list and the pass read a directory directly under
the root that holds nothing but an empty `.niwa/` (or nothing) as a
half-removed leftover: list shows it, and removal finishes it with `rmdir`
after `Lstat` confirms it is a real, empty directory and not a symlink. If a
stop leaves the marker unreadable or corrupt, the directory is judged by the
existing rule for directories niwa doesn't list, which keeps it when it
can't read it. The `lifecycle` value is never an input to the keep rules:
a stale `removing` marker on a directory that has since gained work is
judged like any instance, and a forged `ready` or `provisioning` marker
exempts nothing.

A retry is the same command. It reads the marker, sees `removing`, runs the
keep rules from the current contents (the rules fail toward keeping, so what
is left is judged the same as before), and continues the deletion order.

This is also why the marker, and not a journal elsewhere, carries the state:
the state and the instance it describes are in one file, one directory and
one rename-atomic write, so they can't disagree.

#### Alternatives Considered

**Rename aside first, for every route (what reap does today).** Hand removal
would rename the directory to a tombstone name, delete inside it and rename
it back on failure. It gives a clean barrier against a writer using the old
path. Rejected because the leftover is hidden: tombstone names start with
`.niwa-`, which `EnumerateInstances` skips, so after a stop `niwa list` shows
nothing until a later pass renames it back, which fails the first
requirement. Making list read tombstones would add a second naming scheme
and a second recovery path for the same state. The rename also moves a
directory that a shell, an editor or an agent may have as its working
directory, which is a larger surprise for a hand removal than for reap, and
the name can be taken again before the rename back (`recoverTombstones`
already has a case for that). A tombstone also keeps its leftover out of
every listing until a later pass finds it. The barrier the rename gave is replaced by the
lock and the marker state (Decision 3).

**Marker first, then everything else.** Deleting `instance.json` first would
make the directory vanish from `niwa list` at once, and any stop afterwards
leaves clones, and possibly unpushed work, in a directory no command lists.
Rejected: it is the failure this feature exists to fix.

**Rename aside for reap only, marker last for hand removal.** Rejected: two
orders mean the same stop leaves two different leftovers, which breaks R9.

### Decision 2: Where the half-made and half-removed states live

Resolved inline.

Key assumptions:

- `InstanceState` in `internal/workspace/state.go` already carries optional
  fields with `omitempty` so old binaries ignore them.
- `niwa create` can write the marker before cloning, because `Apply` and
  `workspace make` already read and write it mid-run (`workspace make` writes
  state before cloning and records repos that failed to clone).

#### Chosen: one `lifecycle` field in the instance marker

`InstanceState` gains an optional `lifecycle` field with three values:
`provisioning`, `ready` and `removing`. A marker with no field means `ready`,
so every existing instance is unchanged and an older niwa reading a newer
marker ignores the field. `niwa create` writes the marker with
`lifecycle: provisioning` immediately after it claims the name and before the
first clone, replacing the claim file's role as the record that niwa started
this directory. The final `saveInstanceState` writes `ready`. Removal writes
`removing` (Decision 1).

`niwa list` reads the field and shows a state label: nothing for `ready`,
`half-made` for `provisioning`, `half-removed` for `removing`. A
create holds the instance lock (Decision 3) from the claim until it writes
`ready`, so a `provisioning` directory whose instance lock can be taken is
half-made, and one whose lock is held is being made and is shown as such.
`list` probes with a non-blocking try-lock and releases it at once. The
claim file's pid isn't used for this: `apply.go` deletes the claim file
right after the directory is made, before any clone, so by the time a
`provisioning` marker sits beside clones there is no claim file, and a pid
can be stale or reused. The claim file keeps its one job, reserving the
number. The label appears in the list's text and in its JSON as a state
field. It is a list state; it is not an answer kind, and the removal answer
for such a directory is one of the three kinds.

A provision killed before the marker is written (after `os.Mkdir` and before
the first write, a few lines apart) leaves a directory with at most a claim
file. `reclaimDeadClaims` already removes that; a directory with other
content and no marker is an unlisted directory and gets the existing rule
for those (PRD R11).

`Apply` and `workspace retry` refuse a marker whose `lifecycle` isn't `ready`
(see Decision 3), so they can't write a `ready` marker over a `removing` one.

#### Alternatives Considered

**A separate provision record file (`.niwa/provisioning`).** Two files
(marker and record) can disagree after a kill between writes, and every
reader needs both. Rejected.

**Reuse the claim file's pid as the liveness signal.** The claim file is
removed before the clones start, and a pid can be stale or reused. Rejected
for the instance lock, which the OS releases when its holder dies.

**Infer the state from what is on disk** (clones without a marker is
half-made, a marker without clones is half-removed). Cannot distinguish a
killed provision from a directory niwa never started, and cannot tell a
half-removed instance from a freshly provisioned one with no repos.
Rejected.

**A removal journal in the root's `.niwa/`** listing instances being
removed. A second place to keep consistent and a new thing for the pass to
reap. Rejected for the same reason as the separate record.

### Decision 3: Keeping apply and removal apart

Resolved inline.

Key assumptions:

- `takeInstanceLock` is a non-blocking flock; the lock file is on the local
  home filesystem, where flock is released when the holder dies.
- `niwa create` and `niwa apply` both reach the instance directory through
  `Applier` entry points (`CreateWith`, `Apply`).

#### Chosen: apply and create take the instance lock, then re-read the marker

`Apply`, `CreateWith` on an existing directory, and `workspace retry` take
the per-instance flock before they read or write anything in the instance.
They wait for it for a short bounded time (a removal usually takes seconds)
and refuse after that with a message naming the removal as the reason. The
bounded wait is new code: today's `tryInstanceLockFunc` is a single
non-blocking try, so the build adds a short retry loop around it. A holder
that is alive but hung is the same case as a long removal, and the refusal
on timeout covers it. A root apply takes the workspace apply lock first and
the instance lock second, everywhere, so the two never invert. `CreateWith`
for a name that doesn't exist yet takes the lock after the claim and before
the first write; the lock file lives under `~/.niwa/locks` and is keyed by
the instance path, so it doesn't need the directory to exist. After
they hold the lock they read the marker: a missing directory fails with a
message that the instance no longer exists and creates nothing; a
`lifecycle` of `removing` or `provisioning` refuses, naming `niwa destroy`
or `niwa cleanup` as the way to finish and never offering a force flag. Only
a `ready` marker proceeds.

Because the removal holds the lock from before the judgment to after the last
deletion and flips the marker before the first deletion, an apply can't
start between the two, and one that began earlier holds the lock, so the
removal waits for it on its own lock attempt as it does for other writers
today.

#### Alternatives Considered

**Rely on the rename for reap and nothing for hand removal.** Leaves the
hand-removal gap the PRD names. Rejected.

**Make apply refuse immediately when the lock is held, with no wait.**
Simpler. A background apply started a moment before a removal would fail for
a transient reason. The bounded wait costs one retry loop that already
exists. Chosen the wait; the refusal on timeout keeps the safe fallback.

**A shared/exclusive lock split.** Not needed: apply and removal are the
only parties and both write.

### Decision 4: When the session record goes

Resolved inline.

Key assumptions:

- The on-reap command and the removal of the agent's own entry (`claude rm`)
  are separate from deleting the mapping file
  (`<root>/.niwa/sessions/<session_id>.json`).
- A retry can find the record by the directory path it names even when the
  directory is gone, which `cleanupInstanceOnDisk` already does for cleanup
  (outcome `already-gone`).

#### Chosen: delete the mapping last, after the directory

The mapping file is deleted as the final step of every route, after the
marker and the directory are gone. The on-reap command and the agent entry
removal keep their current place, before the directory. A stop between the
directory going and the ledger, releases or mapping going leaves a record
whose directory is gone; a retry (cleanup by session, or the pass, which
now settles the ledger, releases and mappings of every directory that is
gone) finishes it. Destroy of a name that is already gone, with a mapping
still naming it, gets the same `already-gone` settle cleanup has today.
The agent-entry removal and the on-reap command are idempotent on a retry:
an entry already gone counts as removed, and the on-reap command keeps its
existing failure count. A mapping is never deleted while its
directory still holds anything the keep rules hold, which is automatic: the
directory is there.

The build checks whether any on-reap command needs the instance directory
present. The commands run before the directory goes in all three routes
today, which this keeps.

#### Alternatives Considered

**Settle the record first** (destroy today). A stop leaves a directory with
no record, and a retry can't tell which session owned it. Rejected.

**Settle the record in the middle** (between worktrees and clones). Doesn't
match a "goes when its directory does", and adds a third state. Rejected.

## Decision Outcome

Every removal route runs: judge under the instance lock, run the hooks that
can refuse, flip the marker to `lifecycle: removing`, delete worktrees, clones
and other entries, delete the rest of `.niwa/`, delete `instance.json`,
remove the empty directory, delete the session mapping. Reap's rename-aside
is retired. `niwa create` writes the marker as `provisioning` before the
first clone and as `ready` at the end. `niwa list` labels `provisioning` as
half-made (when its instance lock is free) and `removing` as half-removed. `Apply`,
create and workspace retry take the instance lock and refuse any marker that
isn't `ready`.

The reasons: the marker is the one file that makes a directory an instance,
so keeping it until last and carrying the state in it keeps the leftover
listed and self-describing; the lock plus the state replace the only barrier
the rename gave; and one order makes the same stop leave the same leftover on
every route.

## Solution Architecture

### Overview

A new `lifecycle` field on `InstanceState`; an ordered `DestroyPlan.Remove`
in place of `os.RemoveAll`; the instance lock in the apply and create
entries; list labels; and mapping deletion moved to the end. Failure
injection is through function-variable seams on each step.

### Components

- **`internal/workspace/state.go`.** `InstanceState.Lifecycle` (`provisioning`,
  `ready`, `removing`; empty reads as `ready`), a helper that writes the
  marker atomically with a given lifecycle, and `IsReady`.
- **`internal/workspace/destroy.go`.** `DestroyPlan.Remove` becomes an
  ordered removal: mark `removing`, then the fixed order of Decision 1, then
  the empty directory. A failure returns `RemovalStartedError` with the step
  that failed, as today. This is where the build touches the code the
  refusal-kinds work edits.
- **`internal/workspace/apply.go`, `create` path.** Marker written as
  `provisioning` after the claim and as `ready` last; lock taken in `Apply`,
  `CreateWith` on an existing directory, and `workspace retry`; refusal on a
  non-`ready` marker.
- **`internal/workspace/enumerate`.** `EnumerateInstanceRecords` returns the
  lifecycle with each record; a `provisioning` record whose instance lock
  can be taken is half-made (Decision 2).
- **`internal/cli/list.go`.** A state label and JSON field.
- **`internal/cli/destroy.go`, `cleanup.go`, `pass_act.go`.** The three routes
  call the same removal and settle the mapping last. `actReap` no longer
  renames; `recoverTombstones` stays for one release (Phase 4). `cleanup_aside.go`'s worktree
  move-aside around `claude rm` is a different mechanism (it protects linked
  worktrees from `claude rm`) and stays.
- **`internal/cli/sessions_cmd.go`, `pass.go`.** The pass settles mappings
  whose directory is gone.

### Key Interfaces

- `workspace.MarkRemoving(dir) error` and `workspace.MarkProvisioning(dir)`
  write the marker atomically.
- `DestroyPlan.Remove(dir)` removes in the fixed order and returns
  `*RemovalStartedError{Step, Err}`.
- `InstanceRecord.Lifecycle` read by list, apply and the pass.

### Data Flow

Removal: lock, judge (keep rules, same as today), before-remove gate, write
`removing`, judge again, prune plugin records and trust, remove worktrees,
remove clones and other entries, remove the rest of `.niwa/`, remove
`instance.json`, remove the directory, remove the ledger and releases, delete
the mapping. A stop at any arrow leaves a directory the next run judges
again.

What a stopped removal reports (PRD R4) and what a refusal says (R12):
`cleanup` exits non-zero and says it is incomplete, naming the failed step
(from `RemovalStartedError`) and what remains (directory, record). Which of
the three answer kinds carries that report is the refusal-kinds work's call;
this design supplies the step and the leftovers and nothing else. A refusal
for a half-made or half-removed directory lists the held items with the same
next steps as any kept instance (push, `niwa release add`, copy out and
delete) and never offers a force flag.

Provision: claim, write `provisioning`, clone and write contents, write
`ready`.

## Where this touches the refusal-kinds work

The parallel work defines the three answer kinds and edits these places.
This design changes the same places and should be built after it merges:

- `actReap` in `internal/cli/pass_act.go`: its tombstone and `renameBack`
  keeps go, replaced by the ordered removal. The refusal-kinds work rewrites
  the keeps that follow a rename; the build removes the rename after those
  keeps carry the new kinds.
- `cleanupIncomplete` in `internal/cli/cleanup.go` and `cleanup_aside.go`:
  this design supplies the facts of an incomplete run (the failed step, the
  directory still present, the record still present); which of the three
  kinds the incomplete report uses, and its wording, are that work's.
- The removal sequence and `RemovalStartedError` in
  `internal/workspace/destroy.go`: this design adds the step to the error and
  reorders the deletes.
- `disagreementReason` in `internal/cli/pass_marked.go`: unchanged here; the
  retry path doesn't use the mark, so the build only confirms a half-removed
  directory is judged as an ordinary unit.

Everything else in this design (the marker field, list labels, create and
apply locks, mapping order) doesn't touch those places and could go first.

## Implementation Approach

### Phase 1: Marker state and list labels

Add `Lifecycle`, the atomic write helpers, and the list label and JSON field.
`niwa create` writes `provisioning` and `ready`. Tests: a create killed after
the marker (injected after each clone) lists as half-made; one whose
create still holds the instance lock lists as being made.

### Phase 2: Locks and refusal in apply, create and retry

Take the instance lock with a bounded wait; refuse non-`ready` markers and
missing directories. Tests: an apply started during a held removal lock waits
then refuses; a waiting apply that finds the directory gone creates nothing.

### Phase 3: Ordered removal (after the refusal-kinds work merges)

Replace `os.RemoveAll` with the ordered removal and the `removing` write; add
the step to `RemovalStartedError`; move the mapping delete last; retire the
reap rename. Tests: a failure injected at each step of each route leaves a
half-removed listing, a retry finishes it under the same keep rules, an
unpushed commit in a half-made clone keeps it and is named, and the same
injected step on cleanup and on the reap pass leaves the same listing.

### Phase 4: Settlement sweep and old tombstones

The pass settles the ledger, releases and mappings of directories that are
gone, and lists and finishes the empty-directory leftover. Phase 3 stops
creating tombstones; `recoverTombstones` stays for one release so tombstones
an older niwa left are still recovered, and a recovered tombstone with no
marker is judged as an unlisted directory. It is removed in the release
after.

## Security Considerations

- **Marker writes.** The `removing`, `provisioning` and `ready` writes create
  a temp file in `.niwa/` with a random name and `O_EXCL`, write it, `fsync`
  it, rename it over `instance.json` and `fsync` the directory, with the
  marker's existing mode, so a reader never sees a partial file and a
  pre-planted symlink at the temp path is never followed. A retry deletes
  stale temp files it finds there. The path is the one `ValidateInstanceDir`
  already checks to be a real directory directly under the root, not a
  symlink, and the removal keeps the existing no-follow walk for worktrees.
- **Ordered deletion.** The order doesn't widen what is deleted: it is the
  same set `os.RemoveAll` removed, walked with `Lstat` and `Remove` without
  following symlinks. A symlink inside the instance is removed, never
  followed.
- **Older binaries.** An older niwa reads a marker with a new `lifecycle` as
  a normal instance and could apply into it. The build checks how an older
  binary reads a marker whose `schema_version` is higher; if it refuses one,
  the non-`ready` states are written with the higher version so older
  binaries refuse instead of applying, and if it doesn't, the limitation is
  documented in the guide.
- **A marker is untrusted input on retry.** A `removing` marker found on disk
  doesn't skip the keep rules; they run on every attempt, so a marker written
  by anything other than niwa can't make a removal go past held work.
- **Lock files.** No new lock file. The instance lock is the existing flock
  on the local home filesystem and the OS releases it when its holder dies;
  a network home directory, where flock may not hold, is outside what the
  existing removal guarantees too.
- **Unlocked writers.** Hooks and shells don't take the lock, so work can
  appear after the first judgment. The re-judgment after the `removing`
  write narrows the window, and the keep rules run again at every retry.
- **No new force path.** Nothing in this design adds a flag, and refusals for
  half-made and half-removed directories name push, `niwa release add` and
  copying out.

## Consequences

### Positive

- A stop leaves a listed, labeled, finishable directory on every route.
- Reap and hand removal leave the same leftover.
- An apply can't write into a directory being removed.
- The session record and its directory leave together.

### Negative

- A marker written early means an older niwa listing a `provisioning` or
  `removing` directory shows it as a normal instance.
- Reap loses its rename barrier; the lock and the state replace it, and a
  process that writes without taking the lock (a hook, a shell) can still
  write into a directory mid-removal, though it can't be an niwa apply.
- Ordered deletion is slower than one `RemoveAll` on a large instance by the
  cost of the extra marker writes, which is small.

### Mitigations

- The list label and the refusal message name the leftover, and the apply and
  create refusals name `niwa destroy`.
- The keep rules read the directory on every attempt, so a late write by an
  unlocked process is judged, not ignored.
