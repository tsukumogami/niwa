---
schema: prd/v1
status: In Progress
problem: |
  niwa's gate lets a session past an ask rule without a person only through a
  [gate.commands.authority] rule bound to merge-pr, close-issue or cut-release.
  Roles are bundles of those authorities that the gate never sees. So workspace
  upkeep commands borrow release power, authority rules match whole prefixes,
  read-only --help forms still ask, a session niwa didn't dispatch can hold
  nothing, and an overlay can't declare a role at all.
goals: |
  A role carries its own list of exact command lines that answer ask rules
  for any session holding it, without any forge authority. Dispatched sessions
  take roles from their launch record and an undispatched instance root session
  from a protected machine setting. --help on a gated command never asks, overlays can add roles
  only from commands the base config marks liftable, no role ever overrides a
  deny rule, and niwa authority check shows each held role and what it lifts.
absorbed:
  - docs/briefs/BRIEF-role-commands.md
source_issue: 1143
---

# PRD: role commands

## Status

In Progress

Absorbed [BRIEF-role-commands](docs/briefs/BRIEF-role-commands.md); carried in Absorbed Brief.

## Absorbed Brief

The brief framed this as a coupling problem: the gate lets a session past an ask
only through a forge authority, so workspace upkeep rides on release power, and
a session niwa didn't dispatch can hold nothing, leaving the owner to answer the
same prompt by hand after every restart. The outcome it set: an owner gives a
session a named job that answers a short, exact list of asks without release
power, a host upkeep session keeps that job across restarts, `--help` stops
asking, an overlay can add a job for its own fleet, and anyone can see what a
session holds. Its five journeys, the host correspondent, the release session's
CI follow-up, the coordinator with an overlay role, the owner checking a
session, and the worker reading help, are the User Stories below; the two it
could not promise in full, re-applying the workspace and re-running CI jobs,
are the Known Limitations. Its boundary, which keeps release publishing per
dispatch and leaves lineage verbs, the interpreter-write gap and the config
migration to other work, is the Out of Scope list below.

## Problem Statement

niwa's gate sorts each command a session runs into deny, ask or allowed. An ask
rule stops the session and waits for a person. The only way a session gets past
an ask rule on its own is a `[gate.commands.authority]` entry, which binds a
command to one of three forge authorities: `merge-pr`, `close-issue` or
`cut-release`. A role (`[authority.roles.<name>]`) is a named bundle of those
authorities that `niwa dispatch --role` expands into a grant. The gate never sees
the role itself.

That forces every command permission to borrow a forge authority, and the
pairings are arbitrary. The tsukumogami workspace config binds `niwa apply` and
`claude plugin list` to `cut-release`. A session that only keeps its host's tools
current must hold the power to publish a release, and a session handed
`cut-release` for one release can also re-apply the whole workspace.

The match is also wider than anyone meant. Command rules are prefix matches, so
an authority rule for `niwa apply` lets `niwa apply --cascade --force` through
too. And `niwa apply --help`, which changes nothing, asks.

Two kinds of session sit outside the mechanism. A session niwa didn't dispatch,
such as a host's long-running correspondent, has no launch record, so no grant
reaches it and the owner answers every gated command by hand, again after every
restart. And the overlay can't declare a role: its `[authority.roles]` table is
decoded only to warn that it has no effect, so a role that makes sense for one
private fleet has nowhere to live except the public base config.

## Goals

- The workspace owner describes a job, such as host upkeep or release follow-up,
  as a role, and gives it the exact command lines the job needs. A session
  holding the role runs those lines without a prompt and without any forge
  authority, and a session holding `cut-release` gets no upkeep commands with it.
- The owner of a host assigns a role once to the instance a long-running,
  undispatched session is rooted in, on that machine, and stops answering the
  same prompts. Workers dispatched into that instance, and sessions in its
  worktrees, don't inherit it.
- No session is asked about `--help` on a gated command.
- Anyone reading `niwa authority check` or a session's authority block sees the
  roles it holds, where each came from, and the commands each one lifts.
- A role never goes past what the gate's author intended: it answers only exact
  literal command lines, never a deny rule, and an overlay role lifts only
  commands the public base config marks liftable.

## User Stories

- As the owner of a machine running an undispatched host correspondent at an
  instance root, I want to assign that instance a correspondent role in my
  machine config, so that a correspondent session runs `claude plugin
  marketplace update` without asking me each time, and keeps doing so after a restart.
- As a coordinator dispatching a release session with a per-dispatch
  `cut-release` grant and a releaser role, I want the role to carry only the
  follow-up command lines that publish nothing on their own, so that release
  power still ends with the dispatch.
- As the maintainer of the public base config, I want to list in
  `role_liftable` the command lines an overlay role may carry, so that a private
  overlay can't lift a command the public config never agreed to.
- As a coordinator in a workspace whose overlay declares a fleet-specific role,
  I want to dispatch a worker with `--role <overlay-role>`, so that the worker
  holds it the same way it would a base role, and I see a warning at config load
  if the overlay tried to redefine a base role or lift an unmarked command.
- As a coordinator holding a role, I want a worker I dispatch to get that role
  only if I hold it, so that dispatch never hands out more than I can do.
- As the owner checking what a session can do, I want `niwa authority check` to
  name its roles, their source and their commands, so that I can tell why a
  command did or didn't ask.
- As a worker a coordinator dispatched to fix a bug, I want `niwa apply --help` to
  print its help without a prompt, so that I don't stop and wait for a person to
  approve reading help.

## Requirements

### Terms

- **Ask rule**: an entry in `[gate.commands] ask`.
- **Authority rule**: an entry in `[gate.commands.authority]`.
- **Deny rule**: an entry in `[gate.commands] deny`, or one of niwa's built-in
  deny rules (today `niwa release add` and `niwa release withdraw`).
- **Operation ask**: an ask the gate raises from its operation catalog (for
  example a `gh run rerun`), not from a command rule.
- **Unresolved rule**: the gate's handling of a command it can't read for
  certain, as `docs/guides/gate-policy.md` defines it under "The unresolved
  rule".
- **Covers**: a rule covers a role entry when the rule would match the entry's
  words as a command line.
- **Load-time report**: the warnings and errors niwa prints on stderr when it
  loads the gate policy (in `niwa apply`, `niwa authority policy` and `niwa gate
  explain`), and that `niwa authority policy` lists.
- **Instance identity**: the instance root path together with the creation time
  niwa records for the instance when it creates it.

### Functional

**Role commands**

- **R1.** A role table may carry a `commands` list beside `authorities`. Each
  entry is a command line written as literal words separated by whitespace, and
  is compared as that list of words. An entry holding a quote character, a
  backslash, `$`, a glob character or a shell operator is refused at load like
  R7.
- **R2.** A session holding a role is allowed, without a prompt, a command whose
  argv matches one of the role's entries exactly: the same number of words, each
  word equal to the entry's word, case-sensitive. Trailing words, missing words,
  a different word and a word differing only in case all fail the match.
- **R3.** A role entry never matches when any of these hold: the command word
  carries a path (only a bare command name matches); the command is preceded by
  an environment assignment; the first word as typed is not the command word the
  gate decides on (any wrapper, such as `env`, `command`, `nice`, `timeout` or
  `sudo`, or a `sh -c`, `bash -c` or `eval` string); any word is a run-time word (an
  expansion such as `$X`, a glob such as `*`, or words `xargs` adds). Such a
  command is decided as if the session held no role.
- **R4.** A role entry answers only an ask that an ask rule or an authority rule
  raises. It never answers a deny rule, an operation ask, or the unresolved rule.
- **R5.** When a command matches both an authority rule whose authority the
  session holds and a held role's entry, it is allowed. Either one alone is
  enough.
- **R6.** In a compound command line, each command is decided separately and the
  most restrictive verdict wins, as today. A role allows the line only when every
  command in it is otherwise allowed.
- **R7.** At config load, a role entry that a deny rule covers is refused: niwa
  drops that entry and reports an error in the load-time report naming the role
  and the command. The rest of the role and the rest of the policy still load.
- **R8.** At config load, a role entry that no ask or authority rule covers is
  dropped with a warning in the load-time report naming the role and the
  command, since it would lift nothing.
- **R9.** At config load, a role entry whose command word is `niwa` and which
  holds the word `apply` anywhere after it is refused like R7, naming the role and the command. Re-applying the workspace
  stays behind a per-dispatch grant or a person's answer.
- **R10.** A session's role commands are resolved from the current config each
  time the gate decides, with no caching window, as role authorities are today.
  Editing a role's `commands` changes what running sessions holding it can do,
  and a role deleted from config lifts nothing.

**Where a session's roles come from**

- **R11.** A dispatched session holds the roles its launch record names. niwa
  dispatch already records them. A dispatched session never reads the machine
  setting.
- **R12.** A dispatched session can hand a worker a role only when it holds that
  role itself. A dispatch refused for this names the role. A session niwa didn't
  dispatch is not limited by this rule, and the existing authority cap still
  applies to it.
- **R13.** The machine config (`config.toml` under niwa's config directory) can
  carry `[[instance_roles]]` entries. Each entry has `instance` (an instance
  root path), `instance_created` (the creation time `niwa status` reports for
  that instance), `host` (the machine identity `niwa authority check` prints)
  and `roles` (role names). A missing or unreadable machine config gives no
  machine roles. An entry missing a field, or that can't be parsed, is ignored
  with a warning in the load-time report, and other entries still apply.
- **R14.** A machine-assigned role applies only to a session that niwa didn't
  dispatch and that was launched at the instance's root directory, as Claude Code
  reports the launch directory, not as the session's current directory. It
  doesn't apply to a session launched in a worktree under the instance, to a
  session dispatched into the instance, or to any session when the launch
  directory can't be determined. Any number of such sessions may hold it at once.
- **R15.** A machine assignment applies only when its `host` equals the machine
  identity, which stays the same across restarts and network changes, and its
  `instance` and `instance_created` equal the instance's root path and recorded
  creation time. An instance destroyed and created again at the same path has a
  new creation time, so the entry doesn't match until the owner updates
  `instance_created`. The design chooses where the machine identity comes from.
- **R16.** A machine-assigned role grants its commands only. Its `authorities`
  are never granted to an undispatched session.
- **R17.** A machine assignment naming a role no layer declares is ignored for
  that role, with a warning in the load-time report naming the role.
- **R18.** The machine config file is protected by gate-write at the path niwa
  actually reads it from, including when `XDG_CONFIG_HOME` points elsewhere.
- **R19.** `niwa config set` refuses to write `instance_roles`. It is set only by
  editing the machine config file by hand.

**Overlay roles**

- **R20.** The overlay may declare roles under `[authority.roles]` with names the
  base config doesn't declare. The warning that overlay roles have no effect goes
  away.
- **R21.** An overlay role whose name the base config already declares is
  ignored whole, with a warning naming the overlay and the role. The overlay
  can't extend or narrow a base role.
- **R22.** An overlay role's authorities are checked against the resolved
  ceiling the same way a base role's are: a dispatch asking for an authority
  outside the ceiling is refused, and `niwa authority policy` shows the role as
  outside the ceiling.
- **R23.** The base config's `[gate.commands]` table may carry a
  `role_liftable` list of command lines, compared as word lists. An overlay role
  entry passes this check only when it equals a `role_liftable` entry word for
  word, case-sensitive. Every other overlay role entry is dropped with a warning
  naming the overlay, the role and the command.
- **R24.** An overlay role entry that passes R23 still goes through R7, R8 and R9.
  A `role_liftable` entry that a deny rule covers, or that is a `niwa apply`
  form, is dropped from `role_liftable` with an error in the load-time report.
- **R25.** `role_liftable` is read from the base config only. An overlay that
  sets it has it dropped with a warning naming the overlay. Base roles are not
  limited by `role_liftable`.
- **R26.** Roles from the base config and the overlay can both be named by
  `--role` and by a machine assignment.

**Help forms**

- **R27.** A command that an ask or authority rule would ask about is not asked
  when it is a help form: `--help` as a word, or `-h` for niwa's own commands.
  `-h` on any other tool is decided as before. This changes no deny rule,
  operation ask or the unresolved rule.
- **R28.** A word counts as the help flag only when it is a literal word, comes
  before any `--` terminator, and isn't the value of a preceding flag that takes
  one. For niwa's own commands, which flags take a value comes from niwa's own
  command definitions. For other tools, `--help` counts only when every word
  before it is a literal word that doesn't start with `-`.
- **R29.** A niwa command that defines a `--dry-run` flag in its own command
  definitions is not asked when run with it. Another tool's `--dry-run` is
  decided as before.
- **R30.** R27 to R29 need no role. They can ship before the rest of this
  feature, and they hold with a config that declares no roles.

**Showing roles**

- **R31.** `niwa authority check` lists each role the session holds, the source
  of each (`launch record` or `machine setting`), and the commands each lifts
  after load-time filtering. Its JSON output carries the same, as an addition to
  the current schema.
- **R32.** For an undispatched session holding machine roles, `niwa authority
  check` still reports that it holds no grant, and shows the roles separately.
- **R33.** The authority block given to a dispatched session names the roles it
  holds. Role names and command text in it pass through the same sanitizing the
  block applies to other operator text, so a control character or a line break
  in them can't start a new line of the block.
- **R34.** When a role decides a command, `niwa gate explain` and the verdict log
  name the role and the entry that matched, and `niwa authority check` gives the
  same verdict for that command as the gate.

### Non-functional

- **R35.** Role matching starts no process. The only new file read in a gate
  decision is the machine config, for an undispatched session launched at an
  instance root.
- **R36.** `docs/guides/gate-policy.md` has a section on role commands naming
  `commands`, `role_liftable`, help forms and why `niwa apply` is not
  role-liftable. `docs/guides/authority-grants.md` has sections naming
  `instance_roles` and overlay roles. Both state the first niwa version that
  reads role `commands`.

## Acceptance Criteria

Unless a criterion says otherwise, the test config declares `claude` as an ask
rule, `niwa apply` and `niwa watch` as ask rules, `curl` as a deny rule and `gh
pr view` as an authority rule bound to `merge-pr`, and a base role `upkeep` with
`commands = ["claude plugin list"]`.

**Matching**

- [ ] A dispatched session holding `upkeep` and no authority runs `claude plugin
      list` with no prompt. A session holding `cut-release` and no role gets it
      asked.
- [ ] A session holding `upkeep` gets each of these asked: `claude plugin list
      --json`, `claude plugin`, `claude Plugin list`, `/usr/bin/claude plugin
      list`, `FOO=1 claude plugin list`, `env claude plugin list`, `sh -c 'claude
      plugin list'`, `claude plugin $X`, `claude plugin l*`, and `echo list |
      xargs claude plugin`.
- [ ] A session holding `upkeep` gets `curl example.com` denied, and `gh run
      rerun 123` decided exactly as for a session with no role.
- [ ] With a role whose `commands` holds `gh pr view 1`, a session holding the
      role and `merge-pr` runs `gh pr view 1` with no prompt, and so does a
      session holding only the role.
- [ ] The line `claude plugin list && claude mcp list`, from a session holding
      only `upkeep`, is asked.

**Load-time checks**

- [ ] A role listing `curl example.com` loads with that entry dropped and an
      error in the load-time report naming the role and `curl example.com`. A
      role listing `niwa release add` is refused the same way, through the
      built-in deny rule. `claude mcp list` is still asked and `ls` still allowed
      under that config.
- [ ] A role listing `git status` (no rule covers it) loads with a warning naming
      the role and `git status`, and the entry lifts nothing.
- [ ] A role listing `claude "plugin" list` or `claude plugin $X` loads with that
      entry refused and an error naming the role and the command.
- [ ] Roles listing `niwa apply`, `niwa apply --no-pull` and `niwa --instance x
      apply` each load with that entry refused and an error naming the role and
      the command.
- [ ] Removing `claude plugin list` from `upkeep` makes a running dispatched
      session holding it get that command asked on its next attempt, with no
      re-dispatch. Deleting `upkeep` from config has the same effect.

**Machine assignment**

- [ ] With an `[[instance_roles]]` entry naming instance root R, this host and
      `upkeep`, an undispatched session launched at R runs `claude plugin list`
      with no prompt. Two such sessions at once both do, and a session restarted
      at R still does. An undispatched session at R with no entry gets it asked.
- [ ] With no machine config, or one that can't be parsed, no machine role
      applies. An entry missing `roles` is ignored with a warning and a valid
      entry beside it still applies.
- [ ] During a gate decision for an undispatched session launched at R, the
      only file read beyond those the same decision reads with no machine
      config is the machine config.
- [ ] Under the same entry, a session launched in a worktree under R, and a
      session dispatched into R, get the command asked. A session launched at R
      that changes directory into a worktree keeps the role.
- [ ] Under the same entry, a session whose launch directory can't be determined
      gets the command asked.
- [ ] An entry naming a different `host` doesn't apply. After R is destroyed and
      created again at the same path, the entry doesn't apply; once
      `instance_created` is set to the new creation time, it does.
- [ ] A machine-assigned role whose `authorities` lists `cut-release` gives an
      undispatched session no `cut-release`: a command bound to `cut-release` by
      an authority rule is still asked.
- [ ] An entry naming a role no layer declares loads with a warning naming the
      role, and the entry's other roles still apply.
- [ ] A gated write to the machine config file is refused by gate-write both at
      the default path and when `XDG_CONFIG_HOME` points elsewhere.
- [ ] `niwa config set instance_roles ...` is refused.

**Dispatch**

- [ ] A dispatched session not holding `upkeep` that dispatches a worker with
      `--role upkeep` is refused with a message naming `upkeep`. The same
      dispatch from a session holding `upkeep` succeeds, and so does the same
      dispatch from an undispatched session. An undispatched session dispatching
      with `--role` naming a role whose authority it isn't allowed to hand out is
      refused as today.

**Overlay**

- [ ] With `role_liftable = ["claude mcp list"]` in the base config, an overlay
      role `fleet` with `commands = ["claude mcp list"]` can be named with
      `--role fleet` and in an `[[instance_roles]]` entry, and lifts the
      command.
- [ ] Loading an overlay with an `[authority.roles]` table no longer prints the
      warning that overlay roles have no effect.
- [ ] An overlay `[authority.roles.upkeep]` table is ignored with a warning
      naming the overlay and `upkeep`, and `upkeep`'s commands are unchanged.
- [ ] An overlay role entry `claude mcp list --json` or `claude MCP list` is
      dropped with a warning naming the overlay, the role and the command.
- [ ] A base role listing a command not in `role_liftable` keeps it.
- [ ] An overlay setting `role_liftable` has it dropped with a warning naming
      the overlay.
- [ ] Base `role_liftable` entries `curl example.com` and `niwa apply` are each
      dropped with an error, and an overlay role listing either lifts nothing.
      An overlay role listing a `role_liftable` entry `git status`, which no rule
      covers, gets it dropped with a warning.
- [ ] Dispatching with an overlay role whose authority sits outside the
      resolved ceiling is refused the same way as for a base role, and `niwa
      authority policy` shows the role as outside the ceiling.

**Help forms**

- [ ] For a session with no role, under a config with no roles: `niwa apply
      --help` and `niwa apply -h` are not asked; `niwa apply --instance --help`
      is asked; `niwa apply -- --help` is asked; `claude --help` is not asked;
      `claude -h` is asked; `claude $H` is asked; `claude --model x --help` is
      asked; `curl --help` is denied; `gh run rerun 1 --help` is decided as
      without `--help`.
- [ ] `niwa watch schedule install --dry-run` is not asked under a config that
      lists `niwa watch` as an ask rule. `claude plugin install x --dry-run` is
      asked.

**Showing roles**

- [ ] `niwa authority check` for a dispatched session holding `upkeep` lists
      `upkeep`, `launch record` and `claude plugin list`, in text and in JSON.
      For an undispatched root session with a machine role it lists the role with
      `machine setting` and still says it holds no grant.
- [ ] The authority block of a dispatched session holding `upkeep` names it. A
      role named with an embedded line break renders on one line of the block.
- [ ] For `claude plugin list` from a session holding `upkeep`, `niwa gate
      explain` and the verdict log name `upkeep` and `claude plugin list`, and
      `niwa authority check` gives the same verdict.
- [ ] A test counts process starts during a gate decision for a session holding
      `upkeep` and finds none beyond those the same decision starts with no role.
- [ ] `docs/guides/gate-policy.md` has a role-commands section whose text names
      `commands`, `role_liftable`, `--help` and `niwa apply`.
      `docs/guides/authority-grants.md` names `instance_roles` and overlay roles.
      Both name the first niwa version that reads role `commands`.

## Out of Scope

- **Release publishing in a long-lived role.** `cut-release` and any other step
  that publishes on its own stay a per-dispatch grant. Roles carry only follow-up
  commands that publish nothing by themselves.
- **Re-applying the workspace through a role.** R9 keeps every `niwa apply` form
  out of role commands. A bounded apply form, one that fetches no remote config
  and runs no repo setup scripts, is separate follow-up work that would let a role
  carry it.
- **Lineage verbs.** Stopping or removing only the workers a session started
  needs a lineage check no command-line pattern can express. Tracked in #1142.
- **Classifying CI re-runs.** Telling a re-run of a CI job from a re-run of a
  release job is #1117's parser work. Until it lands, `gh run rerun` and `gh
  workflow run` are decided by gate operations a role can't answer (R4).
- **Interpreter writes.** A script editing a protected file from inside an
  interpreter isn't seen by gate-write. That gap belongs in its own issue.
- **Placeholders in role commands.** A role entry has no wildcard or argument
  slot. A command whose words vary per run isn't role-liftable.
- **Migrating the tsukumogami workspace config.** Moving its
  `[gate.commands.authority]` rules to roles is a follow-up change to that
  config. `[gate.commands.authority]` keeps working unchanged.
- **Ephemeral session instances.** Their instance is created per session, so a
  machine assignment can't name one ahead of time; an entry naming a path where
  one later appears doesn't match it, by R15.

## Known Limitations

- The host correspondent's original need, running `niwa apply` without a prompt,
  isn't met by this feature. The owner keeps answering apply asks for an
  undispatched session until a bounded apply form exists.
- The release session's CI follow-up is limited the same way until #1117
  classifies re-runs, since those commands are asked by gate operations rather
  than command rules.
- An older niwa reading a workspace config with role `commands` treats the key as
  invalid, so dispatch from that older niwa refuses until it is upgraded.
- Role commands resolve live, so a merged config change that widens a role widens
  every running session holding it on the next decision. That is the same
  exposure role authorities already have, and it is bounded by review of merges to
  the config repos.

## Decisions and Trade-offs

<!-- decision:start id="apply-not-role-liftable" status="confirmed" -->
**Decision:** `niwa apply` is not role-liftable in any form (R9). The issue asked
the design to show a `--no-pull` apply is bounded or else keep apply with a grant.
The code shows it isn't bounded: `--no-pull` only skips fast-forwarding existing
clones, while every apply still re-fetches the workspace config, the overlay and
the personal global config from their remotes, rewrites hooks and the gate shim,
and runs `scripts/setup/*` from repo working trees that gate-write doesn't
protect. A session could plant a setup script and run a lifted apply to execute
it, with no merge involved. Alternative rejected: let a role carry `--no-pull`
forms on the issue's original argument, which the code contradicts.
<!-- decision:end -->

<!-- decision:start id="undispatched-apply-path" status="assumed" -->
**Decision:** This feature adds no other path for an undispatched host
correspondent to run `niwa apply` without a prompt. The issue suggested a grant the
owner could give a correspondent instead. A grant reaching an undispatched session
would carry the same setup-script exposure as a role, so the fix belongs with a
bounded apply form. Assumes the owner accepts answering apply prompts until then.
<!-- decision:end -->

<!-- decision:start id="exact-literal-match" status="confirmed" -->
**Decision:** Role entries match the whole literal argv, the bare command name,
no environment assignments, no wrappers and no run-time words, with no placeholder
syntax (R2, R3). Every reviewer on the issue said a prefix is too wide. The
existing command-word comparison accepts any path ending in the name, which is
fine for a rule that restricts and unsafe for one that allows.
<!-- decision:end -->

<!-- decision:start id="overlay-new-roles-only" status="confirmed" -->
**Decision:** The overlay may add new roles but can't touch a base role, either
to widen or to narrow it (R20, R21). The issue body said the overlay could drop a
role's commands; its later comment says an overlay may not redefine or extend a
base role, and the comment overrides the body. No mechanism for narrowing a base
role from the overlay is added.
<!-- decision:end -->

<!-- decision:start id="bad-entry-drops-entry" status="confirmed" -->
**Decision:** A deny-covered or apply role entry is dropped with an error, and the
rest of the policy loads (R7, R9). Failing the whole policy would make the gate
fail closed on every gated call because of one bad role line. The issue's
"refused at config load, with a message naming it" is met by refusing the entry.
<!-- decision:end -->

<!-- decision:start id="root-session-by-launch-dir" status="confirmed" -->
**Decision:** "Root session" means any undispatched session launched at the
instance root, judged by the launch directory Claude Code reports, not the
session's current directory (R14). The current directory follows the agent's
`cd`, so it would let any session gain the role by changing directory. The gate
can't tell one root session from another, so the requirement doesn't pretend to.
<!-- decision:end -->

<!-- decision:start id="help-scope" status="confirmed" -->
**Decision:** The read-only forms are scoped to `--help`, `-h` on niwa's own
commands, and `--dry-run` only on niwa commands that define it (R27 to R29).
niwa knows its own flags; for other tools it can't tell whether `-h` means help
or which flags take a value, so it trusts only `--help` there. None of the commands in the
current ask lists has a `--dry-run` flag, `niwa apply` included, and another
tool's `--dry-run` can't be trusted to change nothing.
<!-- decision:end -->

<!-- decision:start id="machine-roles-commands-only" status="confirmed" -->
**Decision:** A machine-assigned role grants commands only (R16), and a dispatcher
can hand only roles it holds (R12). Machine roles never pass through dispatch, so
granting their authorities would put release power into a long-lived setting,
which the issue rules out. The dispatcher cap today checks authorities only, so
without R12 a worker could get commands its parent can't run.
<!-- decision:end -->

<!-- decision:start id="machine-key-protection" status="confirmed" -->
**Decision:** The machine role assignment is protected by gate-write at the path
niwa reads, including `XDG_CONFIG_HOME`, and has no `niwa config set` setter (R18,
R19). Today the protected tree is built from the home directory only, and `niwa
config set` isn't gated, so either gap would let a session assign itself a role.
<!-- decision:end -->
