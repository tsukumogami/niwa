---
schema: brief/v1
status: Accepted
problem: |
  Three values that feed niwa's removal decisions can still be set by the
  agent sessions those decisions judge: the PATH the on-reap and pre-removal
  commands search, the idle grace that says how long a paused session stays
  live, and the worktree path a hook teardown releases an attach lock under.
outcome: |
  A person can trust that a removal decision rests on values the judged
  session can't set: the workspace's own commands run the programs the person
  meant, an agent can't shorten how long a paused session stays live, and a
  teardown never deletes a lock outside the instance.
---

# BRIEF: removal verdict inputs

## Status

Accepted

## Problem Statement

niwa removes instances and worktrees on the person's behalf. A reap, `niwa
destroy`, `niwa watch` discarding a review, and the Claude Code hook teardowns
all decide, without asking, whether a session is still live and whether what
it left behind is safe to delete. The decision is only as good as its inputs,
and niwa's removal pass already refuses to take most of them from places an
agent can write: it runs git, ssh, claude, lsof and gh from a `PATH` with
relative and in-workspace entries dropped, and it checks a session record's
paths before git runs there.

Three inputs still slip past that rule.

The workspace's own `[session.on_reap]` and `[session.before_remove]` commands
run with niwa's whole `PATH`, not the filtered one (tsukumogami/niwa#574). When
the person's `PATH` holds a relative entry or a directory inside the workspace
root, a bare program name in either command can resolve to a file an agent
wrote. That program runs as the person during a reap, and a replaced
pre-removal check can approve a removal the workspace meant to refuse.

`NIWA_REAP_IDLE_GRACE` takes any positive duration (tsukumogami/niwa#576). It
sets how long a session whose liveness is a recent activity record stays live,
and how old a hook-made worktree must be before the sweep may remove it. When
an agent starts niwa itself, by dispatching, creating, watching or running a
bare reap, the value comes from the agent's environment, so `1s` makes a
session that paused for a few seconds read as gone.

The hook teardown on SessionEnd and SubagentStop deletes `attach.state` under
whatever worktree path the session record names, before anything checks that
path is inside the instance (tsukumogami/niwa#584). A corrupted or edited
record can make it delete another worktree's attach lock outside the instance.

Each of these lets a session, by writing something it can reach, steer a
removal decision about itself or another session. The person has no way to see
it happen, and the cost lands on work they meant to keep.

## User Outcome

The person running niwa can rely on the removal decision without auditing what
their agents could have touched. The on-reap and pre-removal commands they
configured run the programs they meant, found the same way the removal pass
finds git, so a program an agent planted in the workspace never runs in their
place and never answers for them.

An agent can no longer shorten how long a paused session counts as live. A
session the person stepped away from is judged on the window niwa documents,
whatever the environment of the niwa that runs the reap says, and the person
hears about it when a value was ignored.

A hook teardown only touches files inside the instance it belongs to. A bad
session record costs a warning line, not another worktree's lock.

None of these changes removes anything that is kept today. Each change can only keep
more, so a workspace that already names its programs by absolute path and
never sets the idle grace sees no difference beyond the guide's wording.

## User Journeys

### A workspace owner whose PATH reaches into the workspace

A person has `bin` or a directory under the workspace root on their `PATH` and
configures `[session.before_remove]` as `my-check-tool "$NIWA_REMOVE_PATH"`.
An agent writes its own `my-check-tool` into that directory. When the next
reap asks the pre-removal check, niwa runs the person's real program, or none
at all, and the planted one never decides the removal. The same holds for the
on-reap command after a session is removed.

### A person who stepped away from a paused session

A person leaves a session paused over lunch; its liveness is its activity
record. Meanwhile one of their agents runs `niwa dispatch` with
`NIWA_REAP_IDLE_GRACE=1s` in its environment, and the dispatch reaps first.
When the person comes back, the paused session's instance and its hook-made
worktrees are still there. The dispatch's output carries one line saying the
value was below the floor and what niwa used instead.

### A person whose other worktree holds an attach lock

A person has a worktree attached in one terminal, holding its attach lock.
In another instance, a session record has been corrupted or edited so that its
worktree path names that attached worktree. When that other session ends and
its teardown runs, the person's attach lock is still in place and their
worktree stays attached; the teardown prints a warning naming the session it
couldn't release, and the worktree removal refuses the record as it does
today.

## Scope Boundary

**In scope:**

- The environment the workspace's on-reap and pre-removal commands run with,
  and in particular where those commands find the programs they name; plus
  the guide's description of that environment.
- How niwa reads the person's idle-grace override: a lower bound on it, the
  warning when a value falls below that bound, and the guide's description of
  the override.
- When the hook teardown releases a worktree's attach lock relative to
  checking that the worktree belongs to the instance, and the warning when it
  doesn't.
- Tests that plant the hostile value in each case and show the removal
  decision doesn't move.

**Out of scope:**

- What the on-reap command does, or which removal hooks exist. That's separate
  work on the removal hooks; this feature changes only the environment they
  run in.
- The other version-control calls the hook teardowns still make outside the
  removal pass's hardened environment. Moving them is its own decision, left
  open on the issue that tracks it.
- Writable directories outside the workspace, such as a per-user program
  directory. niwa can't tell those from the person's own, so the guide's
  advice to deny writes there stays as it is.
- The workspace's answer commands for the session watcher, which already run
  with a fixed search path of their own.
- Other settings a niwa started by an agent inherits from that agent, such as
  its home and agent configuration directories. Each needs its own analysis.

## References

- `docs/guides/ephemeral-session-instances.md`: the guide that describes the
  removal pass, the on-reap and pre-removal commands' environment, and
  `NIWA_REAP_IDLE_GRACE`.
- `docs/guides/worktree.md`: the hook-made worktree lifecycle and attach lock.
