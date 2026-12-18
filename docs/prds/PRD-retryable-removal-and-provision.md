---
schema: prd/v1
status: Accepted
problem: |
  A removal or provision that stops partway leaves a directory niwa can't
  name or finish. A marker that goes before the clones hides the directory
  from `niwa list` while its work is still on disk, a marker that stays
  makes a half-deleted directory look like a working instance, and session
  records can outlive the directory. Nothing stops an apply from writing
  into a directory being removed.
goals: |
  Whatever a stopped removal or provision leaves is listed, named
  half-removed or half-made, and finished by running removal again under
  the same keep rules. The session's record goes when its directory does,
  an apply never writes into a directory being removed, and the design
  states the order of the removal steps and why.
upstream: docs/briefs/BRIEF-retryable-removal-and-provision.md
---

# PRD: retryable-removal-and-provision

## Status

Accepted

## Problem Statement

An instance removal has several steps: refuse or allow by the keep rules,
run the removal hooks, take down worktrees and clones, delete files, drop
the marker (`.niwa/instance.json`) that makes the directory an instance, and
settle the session records that lived in it. A provision has the mirror
sequence: make the directory, clone repositories, write generated files,
write the marker. Any step can fail or be killed.

Today the state left behind depends on where the stop landed, and niwa
reads none of it as a state:

- The marker is deleted inside the same recursive delete as everything
  else, in whatever order the filesystem lists entries. A stop can leave
  the marker with some clones gone (a directory that looks like a working
  instance and isn't) or clones without a marker (a directory `niwa list`
  doesn't show at all, with unpushed work possibly inside it).
- A provision writes the marker last, so a kill leaves a directory with
  clones and generated files and no marker. Nothing lists it, and nothing
  finishes or removes it by a rule.
- The two removal routes leave different leftovers after the same stop.
  The reap pass renames the directory aside before deleting it and renames
  it back when removal fails; hand removal (`niwa cleanup`, `niwa destroy`)
  deletes in place.
- A session's record can be left naming a directory that is gone, or the
  directory can outlive its record, because the two are settled at
  different points on different routes.
- `niwa apply` and `niwa create` don't take the per-instance lock that
  removal holds, so an apply can write new files into a directory a
  removal is deleting.

A developer who finds such a leftover can't tell from niwa's output whether
it is safe to delete, and the only way out they are shown is to force.

## Goals

- Every leftover of a stopped removal or provision is something niwa lists,
  names as half-removed or half-made, and can finish removing.
- Running a removal again finishes it, judged by the same keep rules as the
  first attempt; it is never a way past them.
- A session's record is removed when its directory is, and a session whose
  directory is gone doesn't keep appearing in `niwa sessions`.
- An apply and a removal of the same instance don't overlap.
- The design states the order of removal steps and the markers, with the
  reason.

## User Stories

- As a developer whose `niwa cleanup` failed partway, I want `niwa list` to
  show what is left as half-removed and a second run to finish it, so that
  I don't delete a directory by hand without knowing what is in it.
- As a developer whose `niwa create` was killed, I want the leftover shown
  as half-made, and removal to keep it if I have committed work in it, so
  that a partly built instance can't cost me a commit.
- As a coordinator that tears down finished workers, I want a refusal to
  name what makes the instance safe to remove, so that I act on it without
  a force flag.
- As a developer running `niwa apply` while something else removes the same
  instance, I want the apply to wait or refuse, so that I don't get files
  in a directory that is going away.
- As a maintainer, I want one removal order for every route, so that a stop
  leaves the same kind of leftover wherever it happened.

## Requirements

### Functional

**R1. Half-removed is a listed state.** After a removal stops partway at
any step after removal began, the leftover appears in `niwa list` as
half-removed, whether or not the marker survived. It is never absent from
the list and never shown as a healthy instance. Removal begins when the
marker is flipped to its removing state, which is the first destructive act:
it follows the keep-rule judgment and the hooks that can refuse, and it
precedes the agent entry's removal and the worktrees. A stop before that
point deletes nothing, so the instance stays an ordinary listed one.

**Removal steps.** The injection points used below are the removal's steps
in order: keep-rule judgment, removal hooks, marker flip, worktrees and
agent entry, clones and files, marker, on-reap command, session-record
deletion. Provision steps: directory made, provisioning marker written, each
clone, generated files, `ready` write.

**R2. Half-made is a listed state.** A provision that stopped before
finishing leaves a directory that `niwa list` shows as half-made. A
directory is half-made only when niwa can tell it from a directory it
doesn't own (R11). A provision that is still running isn't half-made:
`niwa list` shows it as being made.

**R3. Retry by running removal again.** Running `niwa cleanup` or `niwa
destroy` (and the reap pass) on a half-removed or half-made directory
applies the same keep rules as on any other instance and, when nothing
holds it, finishes the removal. The retry does not skip a rule because a
previous attempt got part of the way.

**R4. An incomplete removal says so.** A `niwa cleanup` that failed partway
exits non-zero and says it is incomplete, naming the step that failed and
what is left (the instance directory and the session record). The report uses the existing three answer kinds
(removed; kept because something holds it; kept because a check couldn't
run) and adds no fourth; their wording and JSON belong to the separate work
that defines them.

**R5. Half-made work is kept.** When a half-made directory holds a clone
with a commit nothing else holds, removal keeps the directory and names the
commit, by the same rule and in the same words as for any instance. A
half-made directory that holds nothing goes.

**R6. A half-made or half-removed directory is judged, never assumed
empty.** A directory whose marker is unreadable, or whose clone can't be
read, is kept by the existing handling of an instance whose state can't be
read, and is reported as kept because a check couldn't run, with a message
that names what can't be read and the way out (copy out what is needed and
remove the directory by hand). A directory with no marker at all isn't
listed and isn't claimed (R11).

**R7. The session record goes with the directory.** After a removal
finishes, the on-reap command has run and the session's mapping is deleted,
in that order, after the directory is gone, on every route. The session no
longer appears in `niwa sessions`, except a session that is still running or
whose on-reap command failed, which keeps its mapping for a later reap. A
removal that stops before the directory is gone leaves the record until the
retry finishes, and a record is never removed while its directory still
holds anything the keep rules hold.

**R8. No overlap with apply.** An apply (and a workspace retry) that starts while a removal of the same instance runs waits for
the removal or refuses with a message that says the instance is busy
(removal or apply in progress), because the lock doesn't say who holds it;
the message names the removal when the marker already says removing. If it
waits and the directory is gone when the removal ends, the apply fails with
a message that the instance no longer exists; it doesn't recreate the
directory. An apply or a workspace retry also refuses a marker that isn't `ready`.
No file written by a niwa command appears in the directory being removed
after the removal has judged it; a hook or a shell that doesn't take the
lock is outside this.

**R9. One removal order.** Every removal route uses the same order for the
steps this feature adds or moves (the marker flip, the deletion inside the
directory with the marker last, the on-reap command and the mapping
deletion), so the same stop leaves the same leftover on the reap pass,
`niwa cleanup` and `niwa destroy`. The existing relative order of the agent
entry's removal and the linked worktrees on each route is unchanged. The
same leftover means the same state label in `niwa list` and the same set of
items kept on a retry.

**R10. The design settles the marker question.** The design
(`docs/designs/current/DESIGN-retryable-removal-and-provision.md`) says whether
the marker is removed last or the directory is renamed aside first (as the
reap pass already does), and why, including what each choice leaves behind
after a stop at every step.

**R11. Ownership of half-made directories.** niwa lists as half-made only a
directory it can show it started provisioning, by a provisioning marker
written before the first clone (the marker and the provision record are one
file). A directory without that marker isn't listed, isn't claimed and is
left as it is. A directory directly under the root that holds nothing but an
empty `.niwa/`, with its instance lock free, is a half-removed leftover; a
fully empty directory is not, because a create may be racing; a stop at the
last step, after `.niwa/` is gone, leaves such an empty directory, which is
deliberately unlisted. `niwa destroy <name>` and `niwa cleanup <name>` find a
half-made instance by its name and the leftover by its directory name.

**R12. Refusals name the way out.** A refusal for a half-made or
half-removed directory names what makes it safe to remove (push, `niwa
release add`, copy the work out). It adds no force suggestion beyond the waiver line existing refusals
already print (the `--force` and `--discard-unpushed` lines earlier designs
require), and never states a waiver as the expected next step. The owner is
never asked whether to force or what may be deleted.

### Non-functional

**R13. Existing keep rules are unchanged.** Hand removal keeps the reap
set, worktree removal keeps work, and a release by proof is honoured as
they are today. This feature changes when they are asked, not what they
decide.

**R14. A retry is safe to repeat.** Running removal again at any point,
including while a stopped run's leftover is partly gone, finishes or
refuses without error from the earlier attempt's partial state, and never
removes anything the first attempt would have kept. An entry an
earlier attempt had already judged and begun deleting isn't judged again, and
nothing else is skipped.

**R15. Testable in a scratch root.** Every behaviour here can be
reproduced against a scratch workspace root, with failures injected at a
named step, without touching a real instance or session. Tests point `HOME`
(or the lock directory seam) at a temp directory and stub the on-reap command
and the `claude rm` seams, so nothing reaches real sessions or `~/.niwa`.

**R16. No new force path.** No new flag or configuration key waives a keep
for a half-removed or half-made directory.

## Acceptance Criteria

- [ ] AC1 (R1, R4, R3, R7). With a removal made to fail partway, `niwa
  cleanup` reports itself incomplete; `niwa list` shows the leftover as
  half-removed; running the command again finishes it; the session is gone
  from `niwa sessions`, unless it is still running or its on-reap command
  failed, in which case its mapping stays.
- [ ] AC2 (R1). A failure injected at each removal step from the marker flip
  on (agent entry, worktrees, clones and files, `.niwa/` contents, marker,
  `.niwa/`) leaves a leftover that is listed as half-removed: with the marker in
  place for every step before the marker goes, and as the empty-`.niwa/` leftover
  once it has. A failure at the last step, the instance directory's own removal,
  leaves an empty directory that is deliberately unlisted. A failure at the judgment or at a hook that refuses
  deletes nothing and leaves the instance listed as an ordinary one.
- [ ] AC3 (R2, R11). A provision killed after the provisioning marker and
  before the `ready` write, at each provision step, leaves a directory that
  `niwa list` shows as half-made; a directory with clones and no marker (a
  kill before the marker, or a directory niwa didn't start) is not shown as
  half-made and is left as it is.
- [ ] AC4 (R5, R12). With an unpushed commit added to a clone of a
  half-made directory, removal keeps it and names the commit and a way out
  (push, `niwa release add`, copy out), and the output adds no force
  suggestion beyond the existing waiver line. The same holds for a
  half-removed directory that still holds an unpushed commit.
- [ ] AC5 (R5). A half-made directory holding nothing is removed by one
  removal, by name.
- [ ] AC6 (R6). A directory with an unreadable marker, and one whose clone
  can't be read, is kept and reported as kept because a check couldn't run.
- [ ] AC7 (R8). An apply started while a removal of the same instance runs
  either waits until it ends or refuses with a message that the instance is
  busy (removal or apply in progress); afterwards no file created by the
  apply exists in the removed directory, and a waiting apply that finds the
  directory gone fails without recreating it. An apply or a workspace
  retry on a half-made or half-removed marker refuses and writes nothing.
- [ ] AC8 (R9). A failure injected at the same step on the reap pass and on
  `niwa cleanup` leaves a leftover that `niwa list` shows identically and
  that either route finishes.
- [ ] AC9 (R3, R14). After a stopped run, running removal twice ends in the
  same state as running it once (directory gone, mapping gone), and with a
  held item present both runs keep it and the held item is never removed.
- [ ] AC10 (R10). The design states whether the marker goes last or the
  directory is renamed aside first, with the reason and the leftover each
  option leaves at each step.
- [ ] AC11 (R4). No new answer kind, wording or JSON shape for the three
  kinds is introduced by this feature: a diff shows the answer-kind types and
  their JSON golden files unchanged.
- [ ] AC12 (R13). The existing tests for hand removal, worktree removal and
  release by proof pass, and a diff shows no edits to those test files.
- [ ] AC13 (R7). After a stopped removal, before the retry, the session
  record is still listed; a record whose directory still holds a kept item
  is not removed.
- [ ] AC14 (R11). A directory directly under the root that holds nothing but
  an empty `.niwa/`, with its instance lock free, is listed as half-removed
  and finished by one removal, found by its directory name; a fully empty
  directory is neither listed nor removed.

## Out of Scope

- The wording and JSON of the three answer kinds, and any fourth kind.
- Changes to the keep rules (hand removal keeps the reap set, worktree
  removal keeps work, release by proof).
- A force path for half-removed or half-made directories.
- How liveness of a session is read, and teardown scripts outside niwa.
- Repairing a half-made instance into a working one; the retry finishes
  removal only.

## Known Limitations

- A directory killed before the provisioning marker was written can't be told
  from a directory niwa doesn't own, so it isn't listed and not shown as
  half-made. An unreadable marker can't be flipped, so removal keeps it
  and the way out is to copy out and remove by hand.
- An older niwa reads a half-made or half-removed marker as a normal
  instance and ignores the new field; the schema version isn't raised.
- Waiting for a removal can make an apply slower; refusing is the fallback
  when waiting is not safe.

## Decisions and Trade-offs

- **Retry is removal, not repair.** A half-made instance is finished by
  removing it under the keep rules, not by resuming the provision, because
  resuming would need a record of every step and gives the developer no
  work they don't already get from `niwa create`.
- **The three answer kinds carry every state.** Incomplete, half-removed
  and half-made are expressed as removed, kept because held, or kept
  because a check couldn't run, so this feature doesn't compete with the
  work that defines them.
- **Order is a design question.** Whether the marker goes last or the
  directory is renamed aside first is settled in the design, with the
  evidence, not here.
