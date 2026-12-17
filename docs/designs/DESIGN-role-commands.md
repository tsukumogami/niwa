---
schema: design/v1
status: Draft
problem: |
  The gate decides each command with a Binding that knows only a session's
  authorities, so a role is invisible to it, and the only way past an ask rule
  is a [gate.commands.authority] prefix rule tied to a forge authority. Role
  commands need a resolved, filtered list of exact command lines on the
  Binding, a source for that list in undispatched sessions (a protected
  machine assignment), overlay roles bounded by a base-only liftable list,
  and a help-form read that never asks, all without widening any deny rule or
  giving a role a path to run `niwa apply`.
upstream: docs/prds/PRD-role-commands.md
---

# DESIGN: role commands

## Status

Draft

## Context and Problem Statement

The gate (`internal/gate`) splits a command line into items and gives each one a
severity. Command rules come from `[gate.commands]`: `MatchCommand` in
`internal/gate/commands.go` matches each rule as a literal-word prefix against
the parsed command, checking deny, then niwa's built-in deny rules (`niwa
release add`, `niwa release withdraw`), then ask, then authority. `commandItems`
in `internal/gate/decide.go` turns each match into an item. An authority rule
gets a closure that asks the session's `Binding` whether it holds the
authority. The `Binding` carries `Held` authorities, the level and the
decision-point answers, and nothing about roles.

Roles live in `internal/authority/config.go`. A role table accepts only
`authorities` and `reason`, so `commands` is an invalid key today. `niwa
dispatch --role` expands roles into a grant, and the launch record
(`.niwa/authority.json`) stores the role names. `CurrentGrant` re-reads each
named role from the current policy on every check, so a role's authorities are
already resolved live. The overlay's `[authority.roles]` table is decoded only
to print a warning that it has no effect (`internal/config/authority.go`).

A session niwa didn't dispatch binds as not-dispatched and holds nothing. The
machine config (`config.toml`, `internal/config/registry.go`) is loaded on every
gate call already, and `[global] gate_exempt_instances` shows the shape of a
machine-only widening key that neither the workspace nor the overlay can set.
The gate protects `~/.config/niwa` from writes, but builds that path from the
home directory, so a machine config under `XDG_CONFIG_HOME` elsewhere is
unprotected. `niwa config set` is not gated.

Five technical problems follow from the PRD:

1. **Matching.** A role entry has to match the whole argv exactly: the same
   words, case-sensitive, bare command name, no environment assignment, no
   wrapper, and no run-time word such as `$X`, a glob or words `xargs` adds (PRD
   R1 to R3). The existing matcher is a prefix match, compares command words
   case-insensitively, and accepts any path ending in the command name, so it
   can't be reused as is.
2. **Scope of a lift.** A role entry may answer only an ask raised by an ask
   rule or an authority rule. It never answers a deny rule, an ask the gate
   raises from its operation catalog (such as `gh run rerun`), or the unresolved
   rule. In a compound line each command is decided on its own and the most
   restrictive verdict wins (R4 to R6).
3. **Load-time filtering.** At load, an entry that a deny rule covers, an entry
   that is any `niwa apply` form, or an entry holding shell syntax is refused
   with an error naming the role and the command. An entry no ask or authority
   rule covers is dropped with a warning. The rest of the policy still loads
   (R1, R7 to R9). Role commands then resolve from the current config on every
   decision (R10).
4. **Where roles come from.** A dispatched session holds its launch record's
   roles and never reads the machine setting; a dispatched session may hand a
   worker only roles it holds (R11, R12). An undispatched session launched at an
   instance root, judged by the launch directory Claude Code reports
   (`CLAUDE_PROJECT_DIR`), not the payload's current directory, takes roles from
   `[[instance_roles]]` entries in the machine config, each naming `instance`,
   `instance_created`, `host` and `roles`. An entry applies only when all three
   identifiers match, and it gives commands only, never authorities. A missing
   or unreadable entry gives nothing, the file is gate-write protected at the
   path niwa reads, including under `XDG_CONFIG_HOME`, and `niwa config set`
   can't write it (R13 to R19).
5. **Overlay roles and help forms.** The overlay may add roles under new names;
   a redefinition of a base role is ignored with a warning. An overlay role
   entry survives only when it equals an entry of the base-only
   `[gate.commands] role_liftable` list, and then still passes the load checks.
   Overlay authorities stay inside the ceiling (R20 to R26). Separately, a
   gated command run with `--help` (or `-h` for niwa's own commands), or a niwa
   command run with a `--dry-run` flag it defines, is not asked, with or
   without roles (R27 to R30). `niwa authority check`, the authority block,
   `niwa gate explain` and the verdict log show roles and what decided (R31 to
   R34).

`niwa apply` is excluded from roles because every apply, `--no-pull` included,
re-fetches the workspace config, the overlay and the personal global config
from their remotes and runs `scripts/setup/*` from repo working trees that
gate-write doesn't protect. A session could plant a setup script and run a
lifted apply to execute it.

## Decision Drivers

- **Never wider than written.** A role answers exactly the lines its config
  names and nothing else. Every ambiguity (a glob, an expansion, a wrapper, a
  path, an unknown launch directory, an unreadable assignment) resolves to the
  verdict the session would get with no role.
- **Deny and operation checks stay untouched.** Roles plug in only where an ask
  or authority command rule is already being decided, so the deny path, the
  operation catalog and the unresolved rule need no change.
- **Fail closed per entry, not per policy.** A bad role line must not make
  every gated call fail, which is what a policy load error does today.
- **Live resolution.** Role commands follow the current config the way role
  authorities already do, with no new cache.
- **Cheap gate calls.** The gate runs on every tool call. Matching starts no
  process, and the machine config is already loaded on every call.
- **Older niwa builds.** A config using `commands` makes an older niwa reject
  the role key, which refuses dispatch rather than widening. The guides state
  the first version that reads the key.
- **One place for each rule.** Exact matching, the liftable filter and the
  help-form read each live in one function the gate, `niwa authority check`
  and `niwa gate explain` share, so the three can't disagree.

## Considered Options

Not written yet: a later /design phase replaces this line.

## Decision Outcome

Not written yet: a later /design phase replaces this line.

## Solution Architecture

Not written yet: a later /design phase replaces this line.

## Implementation Approach

Not written yet: a later /design phase replaces this line.

## Security Considerations

Not written yet: a later /design phase replaces this line.

## Consequences

Not written yet: a later /design phase replaces this line.
