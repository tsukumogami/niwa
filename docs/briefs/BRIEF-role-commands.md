---
schema: brief/v1
status: Draft
problem: |
  The gate can let a session past an ask rule only through one of the three
  forge authorities, so workspace upkeep such as re-applying config or updating
  plugins is tied to release power, and a session niwa didn't dispatch has no
  way to hold any of it: the owner answers the same ask by hand every time.
outcome: |
  An owner gives a session a named job that answers a short, exact list of
  asks for it, without handing it release power. Host upkeep sessions keep that
  job across restarts, read-only forms of gated commands stop asking, and the
  public base config still bounds what any job, base or overlay, can lift.
---

# BRIEF: role commands

## Status

Draft

## Problem Statement

niwa's gate sorts commands into deny, ask and allowed. An ask rule stops a
session and waits for a person, which is right for most of what it covers. The
only way a session can get past an ask rule without a person is a
`[gate.commands.authority]` entry that binds the command to one of three forge
authorities: `merge-pr`, `close-issue` or `cut-release`. A role
(`[authority.roles.<name>]`) is just a bundle of those authorities that `--role`
expands at dispatch; the gate never sees the role itself.

So every command permission has to borrow a forge authority, and the pairing is
arbitrary. The tsukumogami workspace config binds `niwa apply` and
`claude plugin list` to `cut-release`. A session whose whole job is keeping its
host's tools current has to hold the power to publish a release before it can
run `niwa apply`. A session handed `cut-release` to ship one release can also
re-apply the whole workspace. Neither of those is what anyone meant to grant.

The bundle is also too coarse. An authority rule matches by argv prefix, so a
rule for `niwa apply` also covers `niwa apply --cascade --force` and a pulling
apply that moves every instance's clones to config nobody reviewed. And read-only
forms like `niwa apply --help` or `--dry-run` ask today, even though they change
nothing.

Two kinds of session fall outside the mechanism entirely. A session niwa didn't
dispatch, such as a host's long-running correspondent, has no launch record, so
no grant or role ever reaches it: every apply or plugin update is a prompt the
owner answers by hand, again after each restart. And the workspace overlay can't
declare a role at all (its `[authority.roles]` table is decoded only to warn that
it has no effect), so a role that only makes sense for one private fleet, a host
correspondent or a releaser, has nowhere to live except the public base config.

## User Outcome

The workspace owner can describe a job, such as host upkeep or release
follow-up, as a role, and give that role the exact commands the job needs. A
session holding the role gets those commands through the gate without a prompt
and without holding `cut-release` or any other forge authority. A session
holding `cut-release` for one release gets no workspace upkeep along with it.

The owner of a host stops answering the same `niwa apply` prompt for the
long-running session they started by hand. They assign the role to that
instance once, on that machine, and the session it roots holds it across
restarts and compaction, while workers dispatched into the same instance don't
inherit it.

Every session stops being asked about `--help` and `--dry-run` forms of a gated
command. Anyone reading `niwa authority check` or a session's authority block
can see which roles it holds and what each one lets through.

A role never goes past what the gate's author intended: it answers only exact
command lines, never a whole prefix; it never stands in for a deny rule; and an
overlay can add a role only from the commands the public base config marks as
liftable, so no overlay merge can widen what a session can do on its own say-so.

## User Journeys

### Host correspondent keeps a machine current

The owner of a machine runs a long-lived Claude session at an instance root that
niwa didn't dispatch. When a new niwa or plugin release lands, the session needs
to re-apply the workspace without pulling new config, and to update plugins from
the marketplaces the workspace already declares. Today each of those is a prompt
the owner answers. With the owner's machine setting naming a correspondent role
for that instance, the session runs the exact command lines the role lists
without asking, and still gets asked for anything else, including a pulling
apply or adding a new marketplace. If re-applying turns out to need more than a
role can safely carry, the owner gives the correspondent a grant for it instead
of answering each apply by hand.

### Release session follows up on CI

A coordinator dispatches a release session with a per-dispatch `cut-release`
grant and a releaser role. After the release is cut, a CI run fails. The session
re-runs the failed jobs of that run, or starts a named CI workflow, through the
role's exact command forms. It can't re-run a Release or Finalize run or start a
prepare-release, because those aren't the exact forms the role lists, and the
`cut-release` grant ends with that dispatch rather than living in the role.

### Coordinator dispatches with an overlay role

A coordinator in a workspace whose overlay declares a fleet-specific role
dispatches a worker with `--role <overlay-role>`. The worker holds it the same
way it would a base role. If the overlay tried to redefine a base role, or listed
a command the base config doesn't mark liftable, the owner sees a warning at
config load naming the overlay and the role or command, and that part has no
effect.

### Owner checks what a session can do

Before handing work to a session, or when a prompt surprises them, the owner runs
`niwa authority check` or reads the session's authority block. It names the roles
the session holds, where they came from, and the commands each one lifts, so the
answer to "why didn't this ask?" or "why did this ask?" is on the screen.

### A dispatched worker reads help

A worker a coordinator dispatched to fix a bug is unsure how `niwa apply`
behaves, so it runs `niwa apply --help`, or tries a `--dry-run`. Today that
stops the worker until the owner answers a prompt for a command that changes
nothing. With this feature it gets the output straight away, whatever roles it
holds.

## Scope Boundary

**In scope:**

- A role carrying its own command permissions alongside its authorities, and the
  gate deciding an ask-covered command from the roles a session holds.
- Matching a role's commands against the whole command line rather than its
  start, and refusing at config load a role that lists a command a deny rule
  covers.
- Treating the help and dry-run forms of gated commands as reads that never ask.
- Where a session's roles come from: its launch record when niwa dispatched it,
  and a per-machine assignment for the root session of an instance nobody
  dispatched, with that assignment protected the way other gate-relevant files
  are.
- The overlay declaring new roles, bounded by the authority ceiling and by a
  list of liftable commands only the public base config can set.
- Showing held roles and the commands they lift wherever a session's authority
  is reported today.
- The case for whether a role may carry a workspace re-apply that pulls no new
  config, or whether re-applying stays behind a per-dispatch grant.

**Out of scope:**

- Putting release publishing, or any other step that publishes on its own, into
  a long-lived role. Grants stay per dispatch; a role carries only follow-up
  commands that publish nothing by themselves.
- Letting a session stop or remove only the workers it started. "Only mine"
  needs a check on who launched what, which no command-line pattern can
  express; that is separate work.
- Telling a re-run of a CI job apart from a re-run of a release job. This
  feature lets a role hold one narrow form; teaching the gate the difference is
  separate parser work.
- Writes made from inside an interpreter, such as a script editing a settings
  file, that the gate can't see from the command line. Closing that gap is its
  own issue.
- Moving the existing authority-bound command rules in the tsukumogami
  workspace config over to roles. That is a follow-up change to the workspace
  config, listed by this work and not made by it.

## Open Questions

- Which exact re-apply command lines a role may list. The PRD records the
  decision, and the design has to show such a role stays bounded (it re-applies
  only config already on disk, which changes only through reviewed merges);
  where it can't, re-applying stays behind a grant and the correspondent journey
  uses that grant.

None of these questions block the brief.
