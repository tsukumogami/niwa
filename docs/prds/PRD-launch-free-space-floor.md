---
schema: prd/v1
status: Accepted
problem: |
  `niwa dispatch` starts a launch without reading the host first. A launch on
  a machine that's short of disk space goes ahead: it clones the instance's
  repos, starts a session, and fails partway through, or crowds out the work
  already running there. The only guard is a free-space floor that people
  and launch tooling outside niwa check by hand before each launch, with a
  different value per machine.
goals: |
  On a machine whose free disk is under that machine's floor, a launch is
  refused before it creates anything, with a reason and a way to free space.
  A person can launch anyway on purpose, restoring an existing session is
  never refused, a machine can turn the check off, and more readings can join
  the check later without a redesign.
---

# PRD: A launch under the free-space floor is refused

## Status

Accepted

## Problem Statement

`niwa dispatch` creates an instance, clones its repos and starts a session
without looking at how much disk the machine has left. On a machine that's
short of space the launch goes ahead anyway. It either fails partway through
or succeeds and squeezes the work already running there.

The only guard today sits outside niwa: people and launch tooling check free
space by hand before each launch, and each machine has its own number. When
that check is skipped or uses the wrong number, nothing stops the launch.

## Goals

- A launch on a machine under its floor is refused before anything is
  created, and the refusal says what to do about it.
- The floor is niwa's to hold, set per machine with a workspace level, not a
  number kept by hand outside it.
- Work that already exists can always be brought back.

## User Stories

- As someone launching a worker with `niwa dispatch` on a nearly full disk, I
  want the launch refused up front with the reading and the floor, so I don't
  get a half-created instance and a failed session.
- As the same person, I want the refusal to tell me what instance cleanup
  would remove and what it keeps and why, so I know whether freeing space is
  in niwa's hands or mine.
- As someone who knows the launch is small and needs it now, I want to launch
  anyway by saying so explicitly, and see that the floor was bypassed.
- As someone bringing back a session with `niwa resume`, I want it restored
  whatever the disk reads, because the work already exists.
- As someone who doesn't want the check on a machine, I want a way to turn
  it off that gives me today's behavior.

## Requirements

- **R1. Refuse under the floor.** On a machine whose free disk is under that
  machine's floor, `niwa dispatch` refuses the launch before creating
  anything, and exits non-zero.
- **R2. Say why.** The refusal names the resource that was short, what it
  read, and what the floor is.
- **R3. Give a way out.** The refusal says how to free space: what instance
  cleanup would remove, or what it is keeping and why.
- **R4. Delete nothing.** The check decides whether a launch may start. It
  removes nothing to make room.
- **R5. Bypass on purpose.** A person who needs to launch anyway can say so
  explicitly, and the launch says the floor was bypassed.
- **R6. Nothing extra over the floor.** With free disk over the floor, a
  launch needs no extra step and behaves as it does today.
- **R7. Read what `df` reads.** The reading agrees with `df` on the volume
  that holds the workspace (on macOS, the data volume).
- **R8. Restores aren't refused.** Restoring an existing session with
  `niwa resume` is never refused.
- **R9. A machine can turn it off.** Turning the check off for a machine gives
  today's behavior.
- **R10. Levels.** The floor can be configured for a machine and for a
  workspace.
- **R11. Every provisioning path has an answer.** `niwa create`, staging from
  `niwa watch`, the session-start provisioner, the session watcher's
  automatic restore, and any other path that creates an instance each have a
  stated behavior under the floor, since they don't all pass through one
  function. A path that restores an existing instance is never refused, and
  a path that doesn't exist yet gets that answer for when it does.
- **R12. Room for more readings.** The check can take more readings later,
  such as memory, without a redesign.

## Acceptance Criteria

Each can be checked by setting the floor above the machine's current free
space, which needs no full disk.

- [ ] With the floor above the free space, `niwa dispatch` exits non-zero, the
  message names the resource, the reading, the floor and the way out, and no
  instance is created. (R1, R2, R3)
- [ ] The same launch with the bypass goes ahead, and its output says the
  floor was bypassed. (R5)
- [ ] With the floor under the free space, the launch goes ahead with nothing
  extra to do. (R6)
- [ ] The reading in a refusal agrees with `df` on the volume that holds the
  workspace, on macOS the data volume. (R7)
- [ ] With the floor above the free space, `niwa resume` restores an existing
  session whose instance was destroyed. (R8)
- [ ] With the check turned off for the machine, the refusing setup launches
  as it does today. (R9)
- [ ] With the floor above the free space, `niwa create` exits non-zero and
  creates no instance, as `niwa dispatch` does. (R1, R11)
- [ ] With the floor above the free space, a `niwa watch` pass stages no new
  instance for a PR it would otherwise stage, and the PR is tried again on a
  later pass. (R11)
- [ ] With the floor above the free space, a session started at the workspace
  root is told the reading and the floor. (R11)
- [ ] With the floor above the free space, every other path that creates an
  instance has a written behavior under the floor, and does what is written;
  a path that rebuilds or restores an existing instance isn't refused. (R8,
  R11)

R4, R10 and R12 are checked by reading the design: it removes nothing, it
names the setting at each level, and a later reading joins as a new input.

## Out of Scope

- **Freeing space.** Removing instances or anything else to make room. The
  way out points at instance cleanup; it doesn't run it.
- **When cleanup runs.** The schedule and rules for removing instances stay
  where they are.

## Known Limitations

- The way out can only name what instance cleanup knows about. Space used by
  things niwa doesn't manage is outside what it can report.

## Decisions and Trade-offs

Two questions are left open for the design to answer with a recommendation,
not decide: whether a bypass leaves a record, and whether a machine or a
workspace can forbid the bypass.
