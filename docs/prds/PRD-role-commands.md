---
schema: prd/v1
status: Draft
problem: |
  niwa's gate lets a session past an ask rule without a person only through a
  [gate.commands.authority] rule bound to merge-pr, close-issue or cut-release.
  Roles are bundles of those authorities that the gate never sees. So workspace
  upkeep commands borrow release power, authority rules match whole prefixes,
  read-only --help forms still ask, a session niwa didn't dispatch can hold
  nothing, and an overlay can't declare a role at all.
goals: |
  A role carries its own short list of exact command lines that answer ask rules
  for any session holding it, without any forge authority. Dispatched sessions
  take roles from their launch record and an undispatched instance root session
  from a protected machine setting. Help forms never ask, overlays can add roles
  only from commands the base config marks liftable, no role ever overrides a
  deny rule, and niwa authority check shows each held role and what it lifts.
upstream: docs/briefs/BRIEF-role-commands.md
source_issue: 1143
---

# PRD: role commands

## Status

Draft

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
- No session is asked about the help form of a gated command.
- Anyone reading `niwa authority check` or a session's authority block sees the
  roles it holds, where each came from, and the commands each one lifts.
- A role never goes past what the gate's author intended: it answers only exact
  literal command lines, never a deny rule, and an overlay role lifts only
  commands the public base config marks liftable.

## User Stories

- As the owner of a machine running an undispatched host correspondent at an
  instance root, I want to assign that instance a correspondent role in my
  machine config, so that the session updates plugins from declared marketplaces
  without asking me each time, and keeps doing so after a restart.
- As a coordinator dispatching a release session with a per-dispatch
  `cut-release` grant and a releaser role, I want the role to carry only the
  follow-up command lines that publish nothing on their own, so that release
  power still ends with the dispatch.
- As a coordinator in a workspace whose overlay declares a fleet-specific role,
  I want to dispatch a worker with `--role <overlay-role>`, so that the worker
  holds it the same way it would a base role, and I see a warning at config load
  if the overlay tried to redefine a base role or lift an unmarked command.
- As the owner checking what a session can do, I want `niwa authority check` to
  name its roles, their source and their commands, so that I can tell why a
  command did or didn't ask.
- As a worker a coordinator dispatched to fix a bug, I want `niwa apply --help` to
  print its help without a prompt, so that I don't stop and wait for a person to
  approve reading help.

## Requirements

### Functional

**Role commands**

- **R1.** A role table may carry a `commands` list beside `authorities`. Each
  entry is a command line written as space-separated literal words.
- **R2.** A session holding a role is allowed, without a prompt, a command whose
  argv matches one of the role's entries exactly: the same number of words, each
  word equal to the entry's word under the comparison rules command rules
  already use for case. Trailing words, missing words, and a different word all
  fail the match.
- **R3.** A role entry never matches when any of these hold: the command word
  carries a path (only a bare command name found through `PATH` matches); the
  command is preceded by an environment assignment; the command reaches the gate
  only through a wrapper or indirect form the classifier strips; any word is a
  run-time word (an expansion, a glob, or words `xargs` adds). Such a command is
  decided as if the session held no role.
- **R4.** A role entry answers only an ask that a `[gate.commands] ask` rule or
  a `[gate.commands.authority]` rule raises. It never answers a deny rule (declared
  or built in), an ask raised by a gate operation classifier, or the unresolved
  rule.
- **R5.** When a command matches both an authority rule and a held role's entry,
  either one is enough to allow it.
- **R6.** In a compound command line, each command is decided separately and the
  most restrictive verdict wins, as today. A role allows the line only when every
  command in it is otherwise allowed.
- **R7.** At config load, a role entry that a deny rule covers (declared, or one
  of niwa's built-in deny rules) is refused: niwa drops that entry and reports an
  error naming the role and the command. The rest of the role and the rest of
  the policy still load.
- **R8.** At config load, a role entry that no ask or authority rule covers is
  dropped with a warning naming the role and the command, since it would lift
  nothing.
- **R9.** At config load, a role entry whose first two words are `niwa apply` is
  refused like R7, naming the role and the command. Re-applying the workspace
  stays behind a per-dispatch grant or a person's answer.
- **R10.** A session's role commands are resolved from the current config each
  time the gate decides, as role authorities are today. Editing a role's
  `commands` changes what running sessions holding it can do, and a role removed
  from config lifts nothing.

**Where a session's roles come from**

- **R11.** A dispatched session holds the roles its launch record names. niwa
  dispatch already records them. A dispatched session never reads the machine
  setting.
- **R12.** A dispatched session can hand a worker a role only when it holds that
  role itself. A session niwa didn't dispatch is not limited by this rule, and
  the existing authority cap still applies.
- **R13.** The machine config (`config.toml` under niwa's config directory) can
  assign roles to an instance. An assignment names the instance and the host it
  applies on, and the roles.
- **R14.** A machine-assigned role applies only to a session that niwa didn't
  dispatch and that was launched at the instance's root directory, as Claude Code
  reports the launch directory, not as the session's current directory. It
  doesn't apply to a session launched in a worktree under the instance, to a
  session dispatched into the instance, or to any session when the launch
  directory can't be determined. Any number of such sessions may hold it at once.
- **R15.** A machine assignment applies only on the host it names, and only to
  the instance it was made for. An instance created later at the same path, for
  example after a destroy and re-create, doesn't inherit it.
- **R16.** A machine-assigned role grants its commands only. Its `authorities`
  are never granted to an undispatched session.
- **R17.** The machine config file is protected by gate-write at the path niwa
  actually reads it from, including when `XDG_CONFIG_HOME` points elsewhere.
- **R18.** `niwa config set` can't write the role assignment. It is set only by
  editing the machine config file by hand.

**Overlay roles**

- **R19.** The overlay may declare roles under `[authority.roles]` with names the
  base config doesn't declare. The warning that overlay roles have no effect goes
  away.
- **R20.** An overlay role whose name the base config already declares is
  ignored whole, with a warning naming the overlay and the role. The overlay
  can't extend or narrow a base role.
- **R21.** An overlay role's authorities are checked against the resolved
  ceiling the same way a base role's are: a dispatch asking for an authority
  outside the ceiling is refused, and the policy report marks it.
- **R22.** The base config's `[gate.commands]` table may carry a
  `role_liftable` list of command lines. An overlay role entry is kept only when
  it equals a `role_liftable` entry exactly. Every other overlay role entry is
  dropped with a warning naming the overlay, the role and the command.
- **R23.** `role_liftable` is read from the base config only. An overlay that
  sets it has it dropped with a warning naming the overlay. Base roles are not
  limited by `role_liftable`.
- **R24.** Roles from the base config and the overlay can both be named by
  `--role` and by a machine assignment.

**Help forms**

- **R25.** A gated command whose argv is its help form is not asked: `--help`,
  and `-h` where that command defines it as help. This applies to commands
  matched by ask and authority rules, and doesn't change any deny rule.
- **R26.** A word counts as the help flag only when it is a literal word, comes
  before any `--` terminator, and isn't the value of a preceding flag that takes
  one. When niwa can't tell, the command is decided as before.
- **R27.** A gated niwa command that declares a `--dry-run` flag is not asked
  when run with it. Other tools' `--dry-run` flags are not trusted.
- **R28.** R25 to R27 work without any role and can ship before the rest of this
  feature.

**Showing roles**

- **R29.** `niwa authority check` lists each role the session holds, the source
  of each (launch record or machine setting), and the commands each lifts after
  load-time filtering. Its JSON output carries the same, as an addition to the
  current schema.
- **R30.** For an undispatched session holding machine roles, `niwa authority
  check` still reports that it holds no grant, and shows the roles separately.
- **R31.** The authority block given to a dispatched session names the roles it
  holds. Role names and command text in it pass through the same sanitizing the
  block applies to other operator text.
- **R32.** When a role decides a command, the gate's explain output and log name
  the role and the entry that matched, and `niwa authority check` agrees with
  the gate's verdict for that command.

### Non-functional

- **R33.** Role matching adds no new process launch or file read to a gate
  decision beyond what binding a session already does.
- **R34.** A workspace config whose roles carry `commands` needs a niwa version
  that understands the key. The gate-policy guide states the minimum version, as
  it does for `[gate.commands.authority]`.
- **R35.** `docs/guides/gate-policy.md` and `docs/guides/authority-grants.md`
  describe role commands, the machine assignment, overlay roles,
  `role_liftable`, help forms, and why `niwa apply` is not role-liftable.

## Acceptance Criteria

- [ ] A dispatched session holding a role whose `commands` lists `claude plugin
      list`, with no `cut-release`, gets `claude plugin list` allowed without a
      prompt. A session holding `cut-release` and no such role, under a config
      with no authority rule for it, gets it asked. Both are tested.
- [ ] A session holding that role gets `claude plugin list --json` asked (a
      trailing word), and `/tmp/x/claude plugin list`, `FOO=1 claude plugin
      list` and `claude plugin $X` asked as well.
- [ ] A role listing `curl example.com` (deny-covered in the test config) loads
      with that entry dropped and an error naming the role and `curl
      example.com`. A role listing `niwa release add` is refused the same way.
      Other gated commands still decide normally under that config.
- [ ] A role listing a command no ask or authority rule covers loads with a
      warning naming the role and the command, and the entry lifts nothing.
- [ ] A role listing `niwa apply --no-pull` loads with that entry refused and an
      error naming the role and the command.
- [ ] Removing an entry from a role in config makes a running dispatched session
      holding the role get that command asked on its next attempt, with no
      re-dispatch.
- [ ] The line `claude plugin list && gh auth token`, from a session whose role
      lifts only the first command, is asked.
- [ ] An undispatched session launched at an instance root, on a host and
      instance with a machine assignment naming the role, gets the role's
      command allowed. An undispatched session in the same instance with no
      assignment gets it asked.
- [ ] Under the same assignment, a session launched in a worktree under that
      instance, and a session dispatched into that instance, get the command
      asked. A root session that changes directory into a worktree keeps the role.
- [ ] Under the same assignment, a session whose launch directory can't be
      determined gets the command asked.
- [ ] An assignment naming a different host doesn't apply. An instance destroyed
      and re-created at the same path doesn't get the old assignment.
- [ ] A machine-assigned role listing `cut-release` in `authorities` gives an
      undispatched session no `cut-release`: a command bound to `cut-release`
      is still asked.
- [ ] A gated write to the machine config file is refused by gate-write both at
      the default path and when `XDG_CONFIG_HOME` points elsewhere.
- [ ] `niwa config set` of the role assignment key is refused.
- [ ] A dispatched session not holding role X that dispatches a worker with
      `--role X` is refused. The same dispatch from a session holding X succeeds.
- [ ] An overlay declaring a new role with a `role_liftable` command makes that
      role usable with `--role` and in a machine assignment, and it lifts the
      command.
- [ ] An overlay table redefining a base role is ignored with a warning naming
      the overlay and the role, and the base role's commands are unchanged.
- [ ] An overlay role command not in the base `role_liftable` list is dropped
      with a warning naming the overlay, the role and the command.
- [ ] An overlay setting `role_liftable` has it dropped with a warning naming the
      overlay.
- [ ] Dispatching with an overlay role whose authority sits outside the
      resolved ceiling is refused the same way as for a base role.
- [ ] `niwa apply --help` and `niwa apply -h` are not asked for a session holding
      no role. `niwa apply --instance --help` is asked. `curl --help` is still
      denied where `curl` is deny-covered.
- [ ] A gated niwa command with a declared `--dry-run` flag is not asked with it.
- [ ] `niwa authority check` for a dispatched session with a role lists the role,
      `launch record` as its source, and its commands, in text and JSON. For an
      undispatched root session with a machine role it lists the role with
      `machine setting` as the source and still says it holds no grant.
- [ ] The authority block of a dispatched session with a role names the role.
- [ ] For a command a role decides, gate explain names the role and the matching
      entry, and `niwa authority check` gives the same verdict as the gate.
- [ ] The two guides describe every config surface in R35.
- [ ] A follow-up change to the tsukumogami workspace config, moving its
      `[gate.commands.authority]` rules to roles, is listed in the PR that
      completes this feature. It is not made here.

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
  machine assignment can't name one ahead of time.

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
to widen or to narrow it (R19, R20). The issue body said the overlay could drop a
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
**Decision:** The read-only forms are scoped to help flags, plus `--dry-run` only
on niwa commands that declare it (R25 to R27). None of the commands in the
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
niwa reads, including `XDG_CONFIG_HOME`, and has no `niwa config set` setter (R17,
R18). Today the protected tree is built from the home directory only, and `niwa
config set` isn't gated, so either gap would let a session assign itself a role.
<!-- decision:end -->
