---
schema: design/v1
status: Current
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
  rules and the hooks that can refuse and before the first deletion, deletes
  in a fixed order with `instance.json` last, then runs the on-reap command
  and deletes the session mapping after the directory. Reap's rename-aside
  is retired. Apply, create and workspace retry take the instance lock at
  the command, wait briefly, and refuse any marker that isn't `ready`.
  `niwa list` labels the states.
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

Current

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
  owns the answer kinds and edits `actReap`, the
  cleanup-incomplete report path in `cleanup.go` and `cleanup_aside.go`, the
  removal sequence and `RemovalStartedError` in `destroy.go`, and
  `disagreementReason` in `pass_marked.go`. This design
  names where it touches the same places so the build can follow that merge.
- **Additive state files.** An older niwa reading a newer marker must not
  break.
- **No new flag or force path** (R16).
- **Testable in a scratch root** with a failure injected at a named step
  (R15), in the style of the existing function-variable seams
  (`removeTombstoneFunc` and similar). A test sets `HOME` (or the lock
  directory) to a temp directory and stubs the on-reap command and the
  `claude rm` seams, so nothing touches real sessions or `~/.niwa`.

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

**Where the flip lives.** The flip to `lifecycle: removing` is the first
destructive act on every route. It comes after the keep judgment and after
the hooks that can refuse (the before-remove gate), and before the
linked-worktree walk and before the agent entry's `claude rm`. Those two
steps run in the callers, in `internal/cli` (`destroyWorktrees.removeChecked`
in `destroy.go` and `cleanup.go`, `removeMovedWorktreeFunc` in
`pass_act.go`), and `internal/workspace` can't import that walk, so the flip
can't live only inside `DestroyPlan.Remove`. A helper in `internal/cli`,
`beginRemoval(dir, rejudge)`, writes the marker through
`workspace.MarkRemoving`, runs the route's own last re-read (`rejudge`), and
returns a `restore` func. The three routes call it before the removal record,
`claude rm` and the worktree walk, whichever of those their order starts with. `DestroyInstance` also flips when the marker isn't already
`removing`, so a caller that doesn't use the helper (a workspace destroy,
reset) gets the same order; the write is idempotent. `Remove` owns only what
comes after the worktrees and the agent entry.

A stop before the flip deletes nothing. A hook refusal, a keep or a kill
there leaves the marker `ready` and the instance an ordinary listed one,
which is correct: no removal had begun. From the flip on, a stop leaves
`removing`. Two exits restore the earlier lifecycle instead (`restore`
writes it back before the instance lock is released): the re-read right
after the flip keeps the instance, and a step after the flip but before the
first deletion refuses (the removal record can't be written, `claude rm`
fails with nothing moved). The re-read after the flip is extra work beyond
the keep rules that run on every attempt, and it is the only guard against
an unlocked writer, since a hook or a shell isn't bound by the lock and may
add work between the first judgment and the flip. Once the first deletion
has run, nothing restores: the marker stays `removing` and the retry
finishes. A crash between the flip and a `restore` leaves an intact
instance marked `removing`; it lists as half-removed, and removal on it
judges it by the keep rules like any other (push, `niwa release add` or copy
out, then run it again). That limitation is recorded under Consequences.

**Order inside a route.** (1) The keep judgment. (2) The hooks that can
refuse. (3) The flip and the re-read. (4) The removal record of released and
waived items, written after the last read and before the first deletion as
today, and taken back by today's rules when nothing was removed. (5) The
agent entry's `claude rm` and the linked worktrees, each route keeping its
existing relative order (destroy: worktrees, then entry; cleanup: entry,
then worktrees; reap: worktrees, then on a mark the marked sessions). Those
orders were settled by earlier designs for their own reasons, and the PRD's
single order covers the steps this design adds or moves. (6) `Remove`: prunes the Claude plugin records and
withdraws the trust grant (idempotent; on a retry the repos are gone and the
resolver emits its "repo gone, left in place" warnings, which are expected
and not failures); deletes clones and other top-level entries, each through
staging (linked worktrees are not staged; item 5 removes them in place); deletes the contents of `.niwa/` other than `instance.json`;
`instance.json`; the empty `.niwa/` and the instance directory; then the
instance's ledger and releases files, which live outside the directory. (7)
The on-reap command, then (8) the mapping deletion (Decision 4). The marker
is the last file inside the directory to go. The directory keeps its name
for the whole removal.

**Staging inside the instance.** A delete that stops partway through a clone
leaves a clone the keep rules misread: tracked files gone read as
uncommitted changes, a missing `.git` reads as files outside every
repository. A retry would then keep the instance for good, contradicting
R3 and R14. So a clone or a plain top-level entry is never deleted in
place. Immediately before `Remove` deletes one, it renames the entry
atomically into a niwa-owned staging directory, `.niwa/removing/`, under a
unique name, and deletes it from there. The no-follow walk is unchanged and
runs on the staged path. The marker and the instance directory keep their
names, so the instance stays listed as half-removed; only entries move.

**The retry prelude.** Staged remains must never reach a judgment, because
`walkRoot` enters `.niwa/` and would find `.niwa/removing/<clone>/.git`, and
`ScanRepositories` and the reap snapshot's `hashRecords` would read it too. So
the first thing a retry does, under the instance lock, when and only when the
marker reads `removing`, and before the keep judgment, the hooks, the reap
snapshot hash and the repo scan, is the prelude: sweep stale marker temp files,
delete `.niwa/removing/` with the no-follow walk and no judgment, and finish
any linked worktree an earlier attempt began (below). A prelude that fails
stops the run as incomplete before any judgment, and the next retry runs it
again. With the sweep first, no judgment reads `.niwa/removing`, and the first
attempt creates it only after its last judgment, so teaching the repo walk,
the scan and `hashRecords` to skip it as well is not needed. Because the
sweep removes the directory itself, the staging name isn't added to the
generated set either: when the marker isn't `removing`, a `.niwa/removing`
is judged like any other unknown entry and is never swept. The sweep touches
only what an earlier attempt had already judged, so it adds no way past a
keep rule.

**Linked worktrees stay in place.** `removeWorktreeAt` removes the tree and its
admin directory in one walk, with the lock check read before the tree, again
before anything goes and again before the admin directory. A stop in that walk
isn't clean today: a half-deleted tree reads as changes, and a tree that is
gone with its admin directory left reads as a prunable worktree, which the scan
reports as a scan error and the hand routes refuse on. The build adds one
thing. After the worktree's last read-only check passes and before its first
delete, the walk writes a `niwa-removing` file in the worktree's admin
directory. The prelude finds such a mark (only under a `removing` marker),
runs `removeWorktreeAt` again for that worktree with the lock check and the
`.git`-to-admin-directory match still enforced, tolerates a half-deleted or
missing tree, and removes the admin directory. A worktree without the mark is
judged as before; one that is locked is kept.

This loosens no keep rule. A clone or entry moves only after its checks in
this attempt passed, which ran under the instance lock before the flip and
again after it; the move is a single `rename(2)`, so an entry is either in
place, whole and judged, or in staging, whole and already judged; and an entry
is half-deleted only inside staging, where nothing judges it. An unlocked
writer (a hook, a shell) that adds a file into staging is the window this
design already names for unlocked writers. Staging is not the reap
rename-aside Decision 1 retires: that renamed the whole instance directory,
hid it from `niwa list` and had to be undone on a keep, whereas here the
directory is never renamed and the marker never moves. The reasoning against
the rename-aside holds unchanged.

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
marker. This design makes list and the removal routes read as a
half-removed leftover only a directory directly under the root that holds
nothing but an empty `.niwa/`, whose instance lock is free. The leftover has
no marker, so it isn't an `EnumerateInstances` result (apply, the picker
and every `LoadState` caller keep seeing only marker-bearing directories). A
separate enumerator in `state.go` returns the leftovers; `niwa list` and the
pass read it; `niwa destroy <name>` and `niwa cleanup <name>` fall back to
matching the directory's base name when no marker matches
(`resolveInstanceByNameAtRoot` and `resolveInstanceByName`); and
`ValidateInstanceDir` and `cleanupInstanceOnDisk` gain a branch that accepts
such a leftover after checking it is a real directory with only an empty
`.niwa/` and a free lock. A stop at the last `rmdir`, after `.niwa/` is gone,
leaves a fully empty directory, which is deliberately unlisted: it loses
nothing, and it may be a create that is racing. A fully empty
directory is left alone: a create claims its directory with `os.Mkdir` and
may not have written anything yet, and niwa can't show it started anything
there. The test is also lock-safe, because a create takes the instance lock
before it first writes under `.niwa/`, so a directory a create is still
building fails the lock-free test. Finishing a leftover is `rmdir` after
`Lstat` confirms it is a real directory and not a symlink; `rmdir` removes
only an empty directory and fails if anything has appeared, and the empty
`.niwa/` goes first the same way, so the finish loses nothing that wasn't
already gone.

A marker that is unreadable or corrupt can't be flipped, because the flip
reads the marker. Such a directory is kept by the existing handling of an
instance whose state can't be read (`ValidateInstanceDir` and
`cleanupInstanceOnDisk` refuse it, reported as kept because a check
couldn't run), with a message that says what niwa can't read and that the
way out is to copy out what is needed and remove the directory by hand. No
route judges a directory with no `instance.json` as an instance today, and
this design doesn't add one. The `lifecycle` value is never an input to the
keep rules: a stale `removing` marker on a directory that has since gained
work is judged like any instance, and a forged `ready` or `provisioning`
marker exempts nothing.

A retry is the same command. It reads the marker, sees `removing`, runs the
prelude (stale temp files, staging, a worktree an earlier attempt began), then
runs the keep rules on what is still in place (the rules fail toward keeping,
so what is left is judged the same as before), and continues the deletion
order.

**Generated files.** The marker's temp file pattern (`.niwa/instance.json.tmp-*`, matched by
prefix, since the map is exact-name) is niwa's own, so
`niwaGenerated` in `internal/removal/outside.go` gains it. This
adds niwa's own files to the generated set and changes no keep rule for user
content. A kill between creating a temp file and renaming it would otherwise
leave a file the keep rules call unique, holding the instance on every
retry. The removal routes and `SaveState` also sweep stale temp files under
the instance lock before judging.

This is also why the marker, and not a journal elsewhere, carries the state:
the state and the instance it describes are in one file, one directory and
one rename-atomic write, so they can't disagree.

#### The reap sequence once the rename is retired

Reap's re-read and tombstone check compare a hash of every record under
`.niwa/`, `instance.json` included, before and after the rename
(`reread`, `tombstoneCheck`, `lastSessionCheck`). The flip changes
`instance.json`, so a retained compare would flag a diff on every reap. The
new sequence keeps the checks and moves the snapshot point:

1. Gate, then the re-read and its sessions, facts and worktree checks, all
   on the instance's own path as today, taking the snapshot.
2. `PrepareDestroy` (its root and symlink checks).
3. The flip (`beginRemoval`). Its `rejudge` is the check that replaces
   `tombstoneCheck`: it compares the instance's records, helpers, forms and
   worktrees against the re-read's snapshot with the `lifecycle` field
   normalised out of `instance.json`, so the flip itself isn't a diff and
   any other change is. It also runs the per-worktree `RecheckConfig` and
   the last session check (`lastSessionCheck`, or the marked variant) that
   used to follow the rename. A diff restores the marker, keeps the unit
   with the same reason text, and writes no record.
4. The removal record write; a failure restores the marker and keeps the
   unit, as `renameBack` kept it before.
5. The worktree walk, then on a mark `removeMarkedSessions`. These come
   after the flip, so a refusal from `removeMarkedSessions` (it can refuse
   after the worktrees are gone) leaves `removing` rather than coming back
   under its name: the disagreement is recorded as today, the unit is listed
   as half-removed, and a retry judges it under the keep rules.
6. `Remove`, the ledger, the on-reap command, the mapping.

The removal-record rules carry over unchanged (R13): `takeBack` still drops
the record whenever nothing was removed, and `removalRecordStays` still
keeps it once the walk has begun and a released detached HEAD may be gone.
What changes is the trigger: those keys today are the rename-back path, and
they become "restored the marker" and "the walk has begun".

#### Alternatives Considered

**Rename aside first, for every route (what reap does today).** Hand removal
would rename the directory to a tombstone name, delete inside it and rename
it back on failure. It gives a clean barrier against a writer using the old
path. Rejected because the leftover is hidden (after a stop at any step, the
instance sits under a tombstone name, and a stop between the rename and the
first delete, or after the last, leaves nothing listed at all): tombstone
names start with
`.niwa-`, which `EnumerateInstances` skips, so after a stop `niwa list` shows
nothing until a later pass renames it back, which fails the first
requirement. Making list read tombstones would add a second naming scheme
and a second recovery path for the same state. The rename also moves a
directory that a shell, an editor or an agent may have as its working
directory, which is a larger surprise for a hand removal than for reap, and
the name can be taken again before the rename back (`recoverTombstones`
already has a case for that). The barrier the rename gave is replaced by the
lock and the marker state (Decision 3), and the snapshot re-check by the
post-flip check (the reap sequence above).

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
marker ignores the field. The provision record and the marker are one file:
`niwa create` writes the marker with `lifecycle: provisioning`, `InstanceName`
and `Created` after the claim and before the first clone, and the final
`saveInstanceState` writes `ready`. Because the marker carries the name, a
half-made instance is found by `niwa destroy <name>` and `niwa cleanup <name>`
through the existing name match.

`CreateWith` today writes `.gitignore`, then removes the claim file, then
clones. The `provisioning` write goes before the `.gitignore`, so the order is:
claim (which makes the directory), instance lock, write `provisioning`, write
`.gitignore`, drop the claim file, clone. A kill before the marker rename
leaves a directory holding the claim file, possibly with the empty `.niwa/`
that `SaveState` made. `isDeadClaim` is extended to accept that shape (the
claim file plus an empty `.niwa/`), so `reclaimDeadClaims` removes it. A kill
after the rename leaves a directory with the marker (and possibly the claim
file), which is listed as half-made and judged. Writing the marker after the
claim file went (the order that would leave `.gitignore` alone in a directory
nothing reclaims) is what this order avoids. A directory with other content
and no marker is an unlisted directory, which no route judges as an instance
today; it is left as it is (PRD R11).

`niwa list` reads the field and shows a state label: nothing for `ready`,
`half-made` for `provisioning`, `half-removed` for `removing`. The JSON
carries the value in a `state` field of each instance: `half-made`,
`half-removed` or `being-made`, omitted for `ready`. Deliberately, one more
list state is added beyond the PRD's two: a `provisioning` directory whose
instance lock is held is shown as `being made`, because a create runs for
minutes and `list` would otherwise call a live create half-made. A `removing` marker whose
lock is held, a removal running, has no such analogue: it lists as
half-removed throughout, deliberately, since a removal is short and the label
is true either way. `list`
probes with a non-blocking try-lock and releases it at once; a removal whose
single try lands in that instant sees the lock held and spares or refuses as
for any holder, and a retry succeeds. The claim file's pid isn't used for
this: the claim file goes right after the marker is written and before any
clone, so a pid can be stale or reused. The claim file keeps its one job,
reserving the number. These are list states, not answer kinds; the removal
answer for such a directory is one of the three kinds.

Every `EnumerateInstances` caller now sees a `provisioning` marker with empty
`Repos`: the picker, resolve-by-name, `IsSingleInstanceLayout` and the
sessions listing, not only list, apply and the pass. Plan step 1 audits each caller
(and `resume`, `retask` and the worktree commands, which still act on a
`removing` instance unless the audit decides otherwise) and decides whether it
shows, skips or refuses a non-`ready` instance. `niwa sessions` sets
`HasInstance` from `os.Lstat` and needs no change: a half-removed directory
still exists, so its session still shows until the directory goes.

`Apply` and `workspace retry` refuse a marker whose `lifecycle` isn't `ready`
(see Decision 3), so they can't write a `ready` marker over a `removing` one.
`SaveState` itself becomes atomic (a temp file `instance.json.tmp-*` in
`.niwa/`, written and renamed over `instance.json`), so the `ready` write at
the end of a create and the early writes share one pattern; `MarkRemoving`
and `MarkProvisioning` call it.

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
  home filesystem, where flock is released when the holder dies. The lock is
  taken at the command, never inside `workspace` helpers (the header of
  `internal/cli/instance_lock.go` says so, and flock isn't reentrant across
  file descriptors, so a second take in a helper would deadlock on the
  command's own hold).
- `niwa create` and `niwa apply` reach the instance through `internal/cli`
  entry points, which already claim names and loop over instances.

#### Chosen: the cli entry points take the instance lock, wait briefly, then re-read the marker

The lock, the bounded wait and the marker check live in cli helpers, called
by each entry point; `workspace.Applier` takes no lock.

- **Bounded wait.** New code. Today's `tryInstanceLockFunc` is a single
  non-blocking try and the file's header says nobody waits; the build adds a
  `takeInstanceLockWait` helper that retries the try for a short time (a
  removal usually takes seconds) and updates that header. A holder that is
  alive but hung looks like a long removal, and the refusal on timeout covers
  it. The message reads "instance is busy (removal or apply in progress)", and
  names the removal only when the marker already says `removing`, because the
  lock can't say who holds it.
- **apply.** The instance loop in `apply.go` takes the lock around each
  `applier.Apply` and re-reads the marker. A `ready` marker proceeds. A
  missing directory fails with a message that the instance no longer exists
  and creates nothing; this rule belongs to apply alone. A non-`ready`
  marker refuses on a single-instance apply, and in the cascade loop the
  instance is skipped with a warning, as `instanceRemoved` does today,
  rather than failing the whole run.
- **create.** `create.go` and `instance_from_hook.go` claim the name and then
  take the lock for the claimed path before calling `applier.Create`,
  holding it until `ready`. A create always works on a directory it just
  claimed, so it reads no marker; the refusal of a non-`ready` marker belongs
  to apply and retry. Plan step 1 owns the create lock; plan step 2 adds the bounded
  wait. The lock file lives under `~/.niwa/locks`, keyed
  by the instance path, so it doesn't need the directory to exist.
- **reset, init and workspace make.** `reset.go` and `init.go` also reach
  `CreateWith`, with no claim; `workspace_make.go` makes the directory itself
  once it holds the lock, and passes that as its claim. Reset calls
  `DestroyInstance` and then `Create`, so it takes the lock once across both
  (neither takes it again), and an apply can't slip between them. Init and
  workspace make take the lock for the path they are about to create. None
  reads a marker or fails on a missing directory, since creating it is their
  job.
- **workspace retry.** `workspace_retry.go` already takes the instance lock
  at the command. Only two things are new: the bounded wait replaces its
  single try, and after `LoadState` it refuses a non-`ready` marker. It
  writes into the instance (clone, content, state), so it belongs here.

Lock order. A root apply takes the workspace apply lock first and the
instance lock second. The pass's trim takes the instance lock and then
try-locks the apply lock (`pass_trim.go`), the reverse order. That is safe
only because the try never blocks and the apply's wait is bounded. A
comment at both places says so, so nobody makes either blocking later.

Because the removal holds the lock from before the judgment to after the last
deletion and flips the marker before the first deletion, an apply can't
start between the two. An apply that began earlier holds the lock, and the
removal's single lock try finds it held and spares or refuses as before; the
removal routes don't wait.

#### Alternatives Considered

**Rely on the rename for reap and nothing for hand removal.** Leaves the
hand-removal gap the PRD names. Rejected.

**Take the lock inside `Applier`.** Rejected for the reasons in the key
assumptions: the file's rule is command level only, and workspace retry
already holds the lock, so a second take would deadlock.

**Make apply refuse immediately when the lock is held, with no wait.**
Simpler. A background apply started a moment before a removal would fail for
a transient reason. The bounded wait is new code, a short loop around the
single try; the refusal on timeout keeps the safe fallback. Chosen the wait.

**A shared/exclusive lock split.** Not needed: apply and removal are the
only parties and both write.

### Decision 4: When the session record goes

Resolved inline.

Key assumptions:

- The on-reap command and the removal of the agent's own entry (`claude rm`)
  are separate from deleting the mapping file
  (`<root>/.niwa/sessions/<session_id>.json`).
- The on-reap command runs from the workspace root with the instance's
  original path as an argument, so it doesn't need the directory present.
- A retry can find the record by the directory path it names even when the
  directory is gone, which `cleanupInstanceOnDisk` already does for cleanup
  (outcome `already-gone`).

#### Chosen: on-reap after the directory, then the mapping, on every route

Today cleanup (`settleSessionRecord`) and reap (the settle at the end of
`actReap`, which says "the instance is gone ... on-reap runs now") run the
on-reap command after the directory is gone. Destroy runs it before: in
`removeOwningSessionsListed`, `onReap.settle` runs the command and deletes
the mapping in one call, ahead of `DestroyInstance`. This design picks the
cleanup and reap order for all three, which settles the open question of
whether any on-reap command needs the directory (it doesn't, per the
assumption above).

Every route ends: the directory is gone; the on-reap command runs; the
mapping file is deleted, and only once the command succeeded (the existing
rule: a failed command keeps the mapping for a later reap). The agent
entry's `claude rm` stays where each route has it, inside the removal
order of Decision 1. To make this one order, destroy's `settle` unit in
`destroy_session.go` is split into two steps, one that runs the command and
one that deletes the mapping. `removeOwningSessionsListed` keeps the
`claude rm` and the running-session keep, and returns the mappings to
settle; destroy runs the two steps for them after `DestroyInstance`
returns. `removeOwningSessionsListed` is shared with workspace and
multi-instance destroy and returns `keptRunning` for a workspace root that
goes; the split applies to the single-instance route, and the other callers
keep the current call and the `keptRunning` contract. A running session is still kept with its mapping, as today.

A stop between the directory going and the mapping going leaves a record
whose directory is gone. The pass's existing `settleStoredMappings` covers a
mapping whose directory is gone, and `niwa cleanup` of the session finishes
it by its `already-gone` outcome; the build only confirms both, and a gap it
finds is reported as a finding, not added to this scope. The ledger and the releases files go in the same ordered run
(Decision 1, item 6), and a retry by name covers them. The agent-entry
removal and the on-reap command are idempotent on a retry: an entry already
gone counts as removed, and the on-reap command keeps its existing failure
count. A mapping is never deleted while its directory still holds anything
the keep rules hold, which is automatic: the directory is there.

#### Alternatives Considered

**Settle the record first** (destroy today). A stop leaves a directory with
no record, and a retry can't tell which session owned it. Rejected.

**Settle the record in the middle** (between worktrees and clones). Doesn't
match a "goes when its directory does", and adds a third state. Rejected.

**On-reap before the directory on every route.** Would change cleanup and
reap, which run it after the directory today, with no gain. Rejected.

## Decision Outcome

Every removal route runs: judge under the instance lock, run the hooks that
can refuse, flip the marker to `lifecycle: removing` (through a cli helper
the three routes call before their worktree step), remove the agent entry and
the linked worktrees, delete clones and other entries, delete the rest of
`.niwa/`, delete `instance.json`, remove the empty directory, run the on-reap
command, delete the session mapping. Reap's rename-aside is retired. `niwa
create` writes the marker as `provisioning` before the first clone and as
`ready` at the end. `niwa list` labels `provisioning` as half-made (when its
instance lock is free) and `removing` as half-removed. Apply, create and
workspace retry take the instance lock at the command and refuse any marker
that isn't `ready`.

The reasons: the marker is the one file that makes a directory an instance,
so keeping it until last and carrying the state in it keeps the leftover
listed and self-describing; the lock plus the state replace the only barrier
the rename gave; and one order makes the same stop leave the same leftover on
every route.

## Solution Architecture

### Overview

A new `lifecycle` field on `InstanceState`; a cli helper that flips the
marker before the first destructive act; an ordered `DestroyPlan.Remove` in
place of `os.RemoveAll`; the instance lock in the cli apply, create and retry
entries; list labels; and the on-reap command and mapping deletion moved to
the end. Failure
injection is through function-variable seams on each step.

### Components

- **`internal/workspace/state.go`.** `InstanceState.Lifecycle` (`provisioning`,
  `ready`, `removing`; empty reads as `ready`), an atomic `SaveState`, helpers
  that write the marker with a given lifecycle, and `IsReady`.
  `EnumerateInstanceRecords` (also in this file) returns the lifecycle with
  each record. A separate enumerator returns the empty-`.niwa/` leftovers.
  `MarkProvisioning` writes `InstanceName` and `Created`.
- **`internal/removal/outside.go`.** `niwaGenerated` gains the marker temp
  file pattern.
- **`internal/workspace/destroy.go`.** `DestroyPlan.Remove` becomes an
  ordered removal from the plugin prune on (Decision 1, item 6);
  `DestroyInstance` flips the marker when it isn't already `removing`. A
  failure returns `RemovalStartedError` carrying the step that failed (the
  type holds only `Err` today, so `Step` is new). This is where the build
  touches the code the refusal-kinds work edits.
- **`internal/cli/removal_begin.go` (new).** `beginRemoval(dir, rejudge)`,
  the flip, the re-read and `restore`, called by the three routes.
- **`internal/workspace/apply.go`, create path.** `CreateWith` writes
  `provisioning` between making the directory and writing `.gitignore`, and
  `ready` last.
- **`internal/cli/apply.go`, `create.go`, `instance_from_hook.go`,
  `reset.go`, `init.go`, `workspace_make.go`, `workspace_retry.go`,
  `instance_lock.go`.** The lock, the bounded wait and the marker check at
  the command (Decision 3); the `takeInstanceLockWait` helper.
- **`internal/cli/list.go`.** A state label and JSON field.
- **`internal/cli/destroy.go`, `cleanup.go`, `pass_act.go`,
  `destroy_session.go`.** The three routes call `beginRemoval` and the same
  removal, then run on-reap and delete the mapping last; `settle` is split.
  `actReap` no longer renames (the reap sequence above). `recoverTombstones`
  stays as it is, with its exclusive tombstone-lock take, so tombstones an
  older niwa left are still recovered, with no removal scheduled here; only
  `actReap`'s shared hold goes, and `TombstoneInstance`,
  `UntombstoneInstance` and the lock function stay. `cleanup_aside.go`'s worktree move-aside around
  `claude rm` is a different mechanism (it protects linked worktrees from
  `claude rm`) and stays.
- **`internal/cli/pass.go`.** The pass's existing mapping settlement covers
  mappings whose directory is gone.

### Key Interfaces

- `workspace.MarkRemoving(dir) error` and `workspace.MarkProvisioning(dir)`
  write the marker through the atomic `SaveState`.
- `beginRemoval(dir, rejudge) (restore func(), err error)` in `internal/cli`.
- `DestroyPlan.Remove(dir)` removes in the fixed order and returns
  `*RemovalStartedError{Step, Err}`.
- `takeInstanceLockWait(instancePath, command)` in `internal/cli`.
- `InstanceRecord.Lifecycle` read by list, apply and the pass.

### Data Flow

Removal: lock, judge (keep rules, same as today), before-remove gate, flip to
`removing`, judge again, removal record, agent entry and worktrees (each
route's order), prune plugin records and trust, move each clone and other
entry into staging and delete it there, remove the rest of `.niwa/`, remove `instance.json`, remove the
directory, remove the ledger and releases, run the on-reap command, delete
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

Provision: claim (which makes the directory), take the instance lock, write
`provisioning`, write `.gitignore`, drop the claim file, clone and write
contents, write `ready`.

## Where this touches the refusal-kinds work

The parallel work defines the three answer kinds and edits these places.
This design changes the same places, so the build lands in two pull
requests: the first holds what touches none of them, and the second follows
the refusal-kinds merge.

- `actReap` in `internal/cli/pass_act.go`: its tombstone and `renameBack`
  keeps (`renameBack` is a closure inside `actReap`) go, replaced by the
  flip and the post-flip check. The refusal-kinds work rewrites the keeps
  that follow a rename; the build removes the rename after those keeps carry
  the new kinds.
- The cleanup-incomplete report path in `internal/cli/cleanup.go` (the
  `cleanupIncomplete` kind-name constant and the code that builds its
  report) and `cleanup_aside.go`: this design supplies the facts of an
  incomplete run (the failed step, the directory still present, the record
  still present); which of the three kinds the incomplete report uses, and
  its wording, are that work's.
- The removal sequence and `RemovalStartedError` in
  `internal/workspace/destroy.go`: this design adds the step to the error and
  reorders the deletes.
- `disagreementReason` in `internal/cli/pass_marked.go`: unchanged here; the
  retry path doesn't use the mark, so the build only confirms a half-removed
  directory is judged as an ordinary unit.

Everything else (the marker field, list labels, the create, apply and retry
locks) doesn't touch those places. It is the first pull request and can go
now.

## Implementation Approach

Two pull requests. The first is Phases 1 and 2; the second is Phases 3 to 5
and starts after the refusal-kinds pull request merges.

### Phase 1: Marker state, create lock and list labels (first pull request)

Add `Lifecycle`, the atomic `SaveState` and the marker helpers, the create
lock, and the list label and JSON field; add the temp file pattern to the
generated set and extend `isDeadClaim`; audit every `EnumerateInstances`
caller. `niwa create` writes `provisioning` and `ready`. Check how an older
loader reads a marker with a `lifecycle` field; `schema_version` stays as it
is (Consequences). Tests (with `HOME` pointed at a temp directory and the
on-reap and `claude rm` seams stubbed): a create killed after the marker,
injected after each clone, lists as half-made; one whose create still holds
the instance lock lists as being made; a half-made clone with an unpushed
commit is kept by the existing refusal path and the commit is named.

### Phase 2: The bounded wait and refusal in apply, create and retry (first pull request)

Add the bounded wait at the cli entry points; refuse non-`ready` markers;
fail apply on a missing directory; hold the lock across reset. Tests: an apply
started during a held lock waits then refuses; a waiting apply that finds the
directory gone creates nothing; a cascade apply skips a non-`ready` instance.

### Phase 3: Ordered removal on destroy and cleanup (second pull request)

`beginRemoval`, staging, the ordered `Remove`, the step in
`RemovalStartedError`, the empty-directory leftover on the hand routes with
its name resolution. Tests: a failure injected at each step of each hand
route leaves a half-removed listing, a stop in the middle of a clone then a
retry finishes, a retry finishes under the same keep rules, and an unreadable
marker or clone is kept as a check that couldn't run.

### Phase 4: The reap pass (second pull request)

Move the pass onto the flip and the post-flip check, retire the rename, and
finish the empty-directory leftover on the pass. Tests: the same injected step
on cleanup and on the reap pass leaves the same listing; the existing
`recoverTombstones` tests pass unchanged.

### Phase 5: The session record (second pull request)

Split destroy's `settle`, move the on-reap command and the mapping deletion
after the directory on every route. Tests: a mapping stays after a stop and is
gone after the retry; a failed on-reap command keeps it.

## Security Considerations

- **Marker writes.** `SaveState` becomes write-then-rename: a temp file in
  `.niwa/` created with `O_EXCL`, written, synced and renamed over
  `instance.json`, with the marker's existing mode, so a reader never sees a
  partial file and a pre-planted symlink at the temp path is never followed.
  What is new is only that atomicity and the sweep of stale temp files under the
lock before judging (their names are in the generated set); the
  path is the one `ValidateInstanceDir` already checks to be a real
  directory directly under the root, not a symlink, and the removal keeps the
  existing no-follow walk for worktrees.
- **Ordered deletion.** The order doesn't widen what is deleted: it is the
  same set `os.RemoveAll` removed, walked with `Lstat` and `Remove` without
  following symlinks. A symlink inside the instance is removed, never
  followed.
- **Older binaries.** An older niwa reads a marker with a new `lifecycle` as
  a normal instance and could apply into it. Raising `schema_version` for the
  non-`ready` states would make older binaries refuse the instance, but it
  would also make them fail to read it at all, in list and in removal. The
  decision is to leave `schema_version` alone and document the limitation in
  the guide; plan step 1 adds a test that an older loader ignores the field, so
  the limitation is checked, not assumed.
- **A marker is untrusted input on retry.** A `removing` marker found on disk
  doesn't skip the keep rules; they run on every attempt, so a marker written
  by anything other than niwa can't make a removal go past held work.
- **Lock files.** No new lock file. The instance lock is the existing flock
  on the local home filesystem and the OS releases it when its holder dies;
  a network home directory, where flock may not hold, is outside what the
  existing removal guarantees too.
- **Unlocked writers.** Hooks and shells don't take the lock, so work can
  appear after the first judgment. The re-judgment after the `removing`
  write narrows the window, and the keep rules run again at every retry. The
  guarantee that no file appears after the judgment covers niwa's own
  commands, which take the lock.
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
- A crash between the flip and a restore leaves an intact instance marked
  `removing`, which lists as half-removed until removal finishes it or keeps
  it under the keep rules.
- A trust grant written by a provision killed before its `ready` save isn't in
  the marker's record and can remain after the removal.
- A marker that is unreadable can't be flipped; its way out is copying out
  and removing by hand.

### Mitigations

- The list label and the refusal message name the leftover, and the apply and
  create refusals name `niwa destroy`.
- The keep rules read the directory on every attempt, so a late write by an
  unlocked process is judged, not ignored.
