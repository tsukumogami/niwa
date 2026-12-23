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
  take roles from their launch record, and the one undispatched session a
  person bound as an instance's root session from a protected machine setting.
  A bare --help on a gated command never asks, overlays can add roles
  only from commands the base config marks liftable, no role ever overrides a
  deny rule, and niwa authority check shows each held role and what it lifts.
source_issue: 1143
---

# PRD: role commands

## Status

In Progress

The brief for this feature was absorbed into this PRD and is no longer a file
of its own; its content is carried in Absorbed Brief below.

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
  undispatched session is rooted in, on that machine, binds the one session
  that holds the role, and stops answering the same prompts. Workers
  dispatched into that instance, sessions in its worktrees, other sessions at
  its root and sessions the bound session starts don't inherit it.
- No session is asked about a bare `<tool> --help` on a gated command, or
  about help on niwa's own commands.
- Anyone reading `niwa authority check` or a session's authority block sees the
  roles it holds, where each came from, and the commands each one lifts.
- A role never goes past what the gate's author intended: it answers only exact
  literal command lines, never a deny rule, and an overlay role lifts only
  commands the public base config marks liftable.

## User Stories

- As the owner of a machine running an undispatched host correspondent at an
  instance root, I want to assign that instance a correspondent role in my
  machine config and bind the session I started, so that it runs `claude plugin
  list` without asking me each time, and keeps doing so when that session is
  compacted.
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
- **Launch record**: the instance's `.niwa/authority.json`, which only `niwa
  dispatch` writes. It names the dispatch's grant and roles.
- **Dispatch marker**: what tells the gate a session belongs to a dispatch even
  when it can't bind it: `NIWA_DISPATCH_MODE` set in the hook's environment, or
  a launch record in the session's instance. A session carrying one is never
  judged as undispatched.
- **Root session binding**: the record, kept under the instance's `.niwa`
  directory, of the one undispatched session a person chose to hold the
  instance's machine roles, by its session id.
- **Apply-pipeline command**: a niwa command whose run fetches the workspace
  config, the overlay or the personal config, or runs repo setup scripts. Today
  that is `niwa apply`, `niwa create`, `niwa init` and `niwa reset`.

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
  expansion such as `$X`, a glob such as `*`, or words `xargs` adds); or
  anything on the line runs before the command. A role entry matches only the
  line's first command: the leftmost command of its first statement, reached
  through `&&`, `||` and the first pipeline stage only. It never matches a
  command inside a loop, function, subshell, group, `if` or `time`, a later
  pipeline stage, a command after `;`, `&`, `&&` or `||`, or a command whose
  statement carries a redirect that expands. What runs earlier on a line can
  rebind what a bare name runs in more ways than a list can name, so no earlier
  command is trusted. Such a command is decided as if the session held no role.
  Commands after the first are decided on their own, as for any session.
- **R4.** A role entry answers only an ask that an ask rule raises. It never
  answers an authority rule, a deny rule, an operation ask, or the unresolved
  rule. A command an authority rule binds stays with that authority.
- **R5.** At config load, a role entry that an authority rule covers is refused
  like R7, naming the role, the command and the authority rule. A line the
  config tied to `merge-pr`, `close-issue` or `cut-release` never becomes
  reachable through a role, including a machine role.
- **R6.** In a compound command line, each command is decided separately and the
  most restrictive verdict wins, as today. A role allows the line only when every
  command in it is otherwise allowed.
- **R7.** At config load, a role entry that a deny rule covers is refused: niwa
  drops that entry and reports an error in the load-time report naming the role
  and the command. The rest of the role and the rest of the policy still load.
- **R8.** At config load, a role entry that no ask rule covers is dropped with a
  warning in the load-time report naming the role and the command, since it
  would lift nothing.
- **R9.** At config load, a role entry is refused like R7 when its command word,
  compared without case, is `niwa` and any later word, compared without case,
  names an apply-pipeline command. Which niwa commands count is decided by the
  command itself, not by a list of words: each apply-pipeline command is marked
  in niwa's command definitions, and a test fails when a command that reaches
  the pipeline isn't marked. Re-applying the workspace stays behind a
  per-dispatch grant or a person's answer.
- **R9a.** Role names are case-sensitive and must match the existing role-name
  pattern, lowercase letters, digits and `-`. `--role Upkeep` and a machine
  assignment naming `Upkeep` don't name `upkeep`.
- **R9b.** A lifted entry is a bare command name, so it runs whatever the
  session's working directory and `PATH` resolve that name to. R3 stops a
  change to either on the same line; a change made earlier in the session isn't
  seen. The guides say so beside the rule for choosing entries.
- **R10.** A session's role commands are resolved from the current config each
  time the gate decides, with no caching window, as role authorities are today.
  Editing a role's `commands` changes what running sessions holding it can do,
  and a role deleted from config lifts nothing.

**Where a session's roles come from**

- **R11.** A dispatched session holds the roles its launch record names. niwa
  dispatch already records them. A dispatched session never reads the machine
  setting.
- **R11a.** The launch record is written only by `niwa dispatch`. It sits under
  the instance's `.niwa` directory, which gate-write protects, so a gated
  session's write to it, with an edit tool or a shell command, is refused.
  Interpreter writes are the known gap named under Out of Scope.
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
- **R14.** A machine-assigned role applies only to the one session the
  instance's root session binding names (R14a), and only while all of these
  hold: niwa didn't dispatch it, it carries no dispatch marker, and it was
  launched at the instance's root directory as Claude Code reports the launch
  directory, not as the session's current directory. Every other session gets
  none: one launched in a worktree under the instance, one dispatched into the
  instance, another session launched at the same root, a session the bound
  session starts (it runs under its own session id), and any session when the
  binding, the session id or the launch directory can't be read. The bound
  session's own subagents run inside it, under its id, and hold its roles.
- **R14a.** A person binds the root session with `niwa authority bind-root`,
  run at the instance root outside any gated session. It records the session
  id given with `--session`, which is required: niwa never guesses the session,
  since the newest one at the root could be one a worker started. The session
  shows its own id in `niwa authority check`. Binding again replaces the
  earlier session, and `niwa authority bind-root --clear` removes the binding.
  Every gated session is denied the command whatever the workspace config
  says. The deny is decided from the parsed niwa command path, not a literal
  prefix, so it holds with global flags before the subcommand (`niwa
  --instance x authority bind-root`), a path to the binary, any case of the
  command word, and the command reached through `env`, `sh -c`, `bash -c`,
  `xargs`, `exec` or `nohup`. Beyond the parsed path, any command line in
  which the literal word `bind-root` appears, compared without case, is
  denied, so a wrapper the parser doesn't unwrap (`script`, `timeout`,
  `setsid`, `stdbuf` or one added later) can't carry it. That also denies a
  harmless line such as `grep bind-root docs`, which a session can rewrite. A renamed or copied niwa binary doesn't look like niwa on the
  line, so the command also refuses to run unless standard input and output
  are a terminal and the person types the session id back. The binding file
  sits under `.niwa`, so gate-write refuses a session's write to it, and
  renaming, removing, replacing or symlinking `.niwa` or a directory holding
  it is a gated write too; the reader also refuses a `.niwa` that is a symlink.
  Writes from inside an interpreter, and a renamed binary run under a
  pseudo-terminal the session made, are the gap tracked in #1144, as for the
  launch record.
- **R14b.** The binding names a session id and nothing else. Compaction keeps
  the id, so the bound session keeps its roles across it. `/clear` starts a new
  session id, so the role is gone after every `/clear` until a person binds
  again. A resume that Claude Code gives a new id, and a new session started
  fresh at the root, likewise hold no machine role until a person binds the
  new id. One bind per fresh start, `/clear` or re-identified resume is the
  cost of naming one session. The gate can't tell the owner's resume of the
  bound session from another process resuming it under the same id, a
  dispatched worker running `claude --resume <bound id>` at the root with
  `NIWA_DISPATCH_MODE` unset included; the bound id is readable in the binding
  file. That process continues the bound conversation and holds its roles.
  The worst case is the bound role's exact ask-rule commands, no authority,
  plus the bound conversation's context. A
  workspace whose ask rules cover `claude` asks before a gated session runs
  that line, but an interpreter or a renamed binary gets past that rule, so
  this is named under Known Limitations, not claimed as bounded.
- **R14c.** The launch directory is read from `CLAUDE_PROJECT_DIR`. A session
  that forges it, by starting a new session with the variable set to the
  instance root, gains nothing: the new session has its own session id, which
  the binding doesn't name. A session with no dispatch marker that a dispatched
  worker started, with `NIWA_DISPATCH_MODE` unset and the launch directory at
  the instance root, is refused the same way.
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
- **R19a.** The personal global config can't set roles, role `commands`,
  `role_liftable` or `instance_roles`. It carries no `[authority]` or `[gate]`
  table today and isn't a layer the gate reads; this feature keeps it that way,
  and a personal config holding any of those keys gets them ignored with a
  warning naming the key.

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
  A `role_liftable` entry that a deny rule or an authority rule covers, or that
  names an apply-pipeline command by R9, is dropped from `role_liftable` with an
  error in the load-time report.
- **R25.** `role_liftable` is read from the base config only. An overlay that
  sets it has it dropped with a warning naming the overlay. Base roles are not
  limited by `role_liftable`.
- **R26.** Roles from the base config and the overlay can both be named by
  `--role` and by a machine assignment.

**Help forms**

- **R27.** A command that an ask or authority rule would ask about is not asked
  when it is a help form as R28 defines it. This changes no deny rule,
  operation ask or the unresolved rule.
- **R28.** For niwa's own commands, a help form is `--help` or `-h` as a literal
  word, before any `--` terminator, and not the value of a preceding flag that
  takes one; which flags take a value comes from niwa's own command
  definitions. For any other tool, the only help form is the two-word line
  `<tool> --help`, with nothing before or after `--help`: `claude --help` is a
  help form, `claude plugin --help` and `docker run img --help` are not, since
  a launcher passes a trailing `--help` to the program it starts. `-h` on any
  other tool, and `--help=x` or any other form, are decided as before.
- **R29.** A niwa command run with its `--dry-run` flag is not asked only when
  the command is marked in niwa's command definitions as having a dry run that
  writes nothing. Today one command defines `--dry-run`: `niwa watch schedule
  install`. Its dry run writes no file and installs no timer, but it does start
  processes: it probes the OS scheduler and runs `gh` to check the token, which
  reaches GitHub. A test runs every marked dry run against a temporary home and
  workspace and fails if any file there changes, and a test fails when a niwa
  command defines `--dry-run` without being marked either way. Another tool's
  `--dry-run` is decided as before.
- **R30.** R27 to R29 need no role. They can ship before the rest of this
  feature, and they hold with a config that declares no roles.

**Showing roles**

- **R31.** `niwa authority check` lists each role the session holds, the source
  of each (`launch record` or `machine setting`), and the commands each lifts
  after load-time filtering. Its JSON output carries the same, as an addition to
  the current schema.
- **R32.** For an undispatched session holding machine roles, `niwa authority
  check` still reports that it holds no grant, and shows the roles separately.
  For any undispatched session at an instance root it prints the session's own
  id and whether the root session binding names it, so the owner can bind it.
- **R33.** The authority block given to a dispatched session names the roles it
  holds. Role names and command text in it pass through the same sanitizing the
  block applies to other operator text, so a control character or a line break
  in them can't start a new line of the block.
- **R34.** When a role decides a command, `niwa gate explain` and the verdict log
  name the role and the entry that matched, and `niwa authority check` gives the
  same verdict for that command as the gate.

### Non-functional

- **R35.** Role matching starts no process. The machine config is already read
  on every gate call. The new reads in a gate decision, the root session
  binding, the instance's recorded creation time and the machine identity,
  happen only for an undispatched session with no dispatch marker launched at
  an instance root that a machine assignment names.
- **R36.** `docs/guides/gate-policy.md` has a section on role commands naming
  `commands`, `role_liftable`, help forms, why apply-pipeline commands are not
  role-liftable, and that a lifted bare command runs whatever the working
  directory and `PATH` resolve it to. `docs/guides/authority-grants.md` has sections naming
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
- [ ] A session holding `merge-pr` and no role runs `gh pr view 1` as the
      authority rule decides it, and a session holding only `upkeep` gets it
      decided the same as a session holding nothing: no role reaches a command
      an authority rule binds.
- [ ] `--role upkeep` and `--role Upkeep` differ: the second is refused as an
      undeclared role.
- [ ] The line `claude plugin list && claude mcp list`, from a session holding
      only `upkeep`, is asked.

**Load-time checks**

- [ ] A role listing `curl example.com` loads with that entry dropped and an
      error in the load-time report naming the role and `curl example.com`. A
      role listing `niwa release add` is refused the same way, through the
      built-in deny rule. `claude mcp list` is still asked and `ls` still allowed
      under that config.
- [ ] A role listing `gh pr view 1`, which the `gh pr view` authority rule
      covers, loads with that entry refused and an error naming the role, the
      command and the authority rule.
- [ ] A role listing `git status` (no rule covers it) loads with a warning naming
      the role and `git status`, and the entry lifts nothing.
- [ ] A role listing `claude "plugin" list` or `claude plugin $X` loads with that
      entry refused and an error naming the role and the command.
- [ ] Roles listing `niwa apply`, `niwa apply --no-pull`, `NIWA Apply`, `niwa
      --instance x apply`, `niwa create`, `niwa init` and `niwa reset` each load
      with that entry refused and an error naming the role and the command.
- [ ] With the apply-pipeline mark removed from any of `apply`, `create`, `init`
      or `reset`, a test fails naming that command.
- [ ] A dispatched session's write to its instance's `.niwa/authority.json`, by
      an edit tool and by a shell redirect, is refused by gate-write.
- [ ] A personal global config holding `[authority.roles]`, `role_liftable` or
      `instance_roles` gets each ignored with a warning naming the key, and no
      session gains a role or a liftable entry from it.
- [ ] Removing `claude plugin list` from `upkeep` makes a running dispatched
      session holding it get that command asked on its next attempt, with no
      re-dispatch. Deleting `upkeep` from config has the same effect.

**Machine assignment**

- [ ] With an `[[instance_roles]]` entry naming instance root R, this host and
      `upkeep`, and session S launched at R and bound with `niwa authority
      bind-root --session S`, S runs `claude plugin list` with no prompt, and
      still does after compaction. A resume of S under a new id gets it asked
      until that id is bound. An undispatched session at R with no entry gets
      it asked.
- [ ] Under the same entry and binding, a second undispatched session launched
      at R gets the command asked, and so does a fresh session started at R
      after S ends, until `niwa authority bind-root --session <new id>` is run.
      `niwa authority bind-root` with no `--session` is refused.
- [ ] Under the same entry and binding, a session that S starts from its shell,
      and a session a dispatched worker starts at R with `NIWA_DISPATCH_MODE`
      unset and `CLAUDE_PROJECT_DIR` set to R, each get the command asked. A
      session carrying a dispatch marker at R gets it asked even when the
      binding names its id.
- [ ] From a gated session, each of these is denied: `niwa authority
      bind-root --session x`, `niwa --instance i authority bind-root --session
      x`, `/usr/local/bin/niwa authority bind-root`, `NIWA authority
      bind-root`, `env niwa authority bind-root`, `env -i PATH=/x niwa
      authority bind-root`, `sh -c 'niwa authority bind-root'`, `bash -c "niwa
      authority bind-root"`, `echo x | xargs niwa authority bind-root`, `exec
      niwa authority bind-root`, `nohup niwa authority bind-root`, `niwa
      $X bind-root`, `script -q /dev/null niwa authority bind-root --session
      x`, `timeout 5 niwa authority bind-root`, `setsid niwa authority
      bind-root`, `stdbuf -o0 niwa authority bind-root` and `x authority
      BIND-ROOT` (a renamed binary). `niwa authority check` is not denied.
- [ ] `niwa authority bind-root --session x` with standard input not a
      terminal, as a copy of the binary renamed `x` would be run from a gated
      session, is refused and writes nothing.
- [ ] A gated session's write to the binding file, and each of `mv .niwa y`,
      `mv y .niwa`, `rm -rf .niwa`, `ln -sfn y .niwa` and `mv <instance> y`
      run at the instance root, are refused by gate-write. With `.niwa`
      replaced by a symlink outside the gate, no machine role applies.
- [ ] After `/clear` in S, the new session id gets `claude plugin list` asked
      until it is bound.
- [ ] With no machine config, or one that can't be parsed, no machine role
      applies. An entry missing `roles` is ignored with a warning and a valid
      entry beside it still applies.
- [ ] During a gate decision for a session not launched at a root an entry
      names, or carrying a dispatch marker, no file is read beyond those the
      same decision reads with no machine assignment. A second session at the
      root an entry names reads the binding file and nothing more before it
      is refused.
- [ ] Under the same entry and binding, a session launched in a worktree under
      R, and a session dispatched into R, get the command asked. S changing
      directory into a worktree keeps the role.
- [ ] Under the same entry and binding, a session whose launch directory or
      session id can't be read gets the command asked.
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
- [ ] Base `role_liftable` entries `curl example.com`, `gh pr view 1` and `niwa
      apply` are each dropped with an error, and an overlay role listing any of
      them lifts nothing.
      An overlay role listing a `role_liftable` entry `git status`, which no rule
      covers, gets it dropped with a warning.
- [ ] Dispatching with an overlay role whose authority sits outside the
      resolved ceiling is refused the same way as for a base role, and `niwa
      authority policy` shows the role as outside the ceiling.

**Help forms**

- [ ] For a session with no role, under a config with no roles: `niwa apply
      --help` and `niwa apply -h` are not asked; `niwa apply --instance --help`
      is asked; `niwa apply -- --help` is asked; `claude --help` is not asked;
      `claude plugin --help` is asked; `claude -h` is asked; `claude $H` is
      asked; `claude --model x --help` is asked; `claude --help=x` is asked;
      `curl --help` is denied; `gh run rerun 1 --help` is decided as without
      `--help`.
- [ ] `niwa watch schedule install --dry-run` is not asked under a config that
      lists `niwa watch` as an ask rule. `claude plugin install x --dry-run` is
      asked.
- [ ] A test runs `niwa watch schedule install --dry-run` against a temporary
      home and workspace with a fake scheduler and finds no file changed and no
      install call made. A test adding a niwa command that defines `--dry-run`
      without the dry-run mark fails, naming the command.

**Showing roles**

- [ ] `niwa authority check` for a dispatched session holding `upkeep` lists
      `upkeep`, `launch record` and `claude plugin list`, in text and in JSON.
      For the bound root session with a machine role it lists the role with
      `machine setting`, its own session id and that the binding names it, and
      still says it holds no grant.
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
- **Re-applying the workspace through a role.** R9 keeps every apply-pipeline
  command out of role commands. `niwa apply` stays with a grant, as the issue
  settled. The grant the owner gives a host correspondent so it can run apply
  without a prompt is tracked as follow-up work in #1187, and is not dropped. A
  bounded apply form, one that fetches no remote config and runs no repo setup
  scripts, would also let a role carry it later.
- **Lineage verbs.** Stopping or removing only the workers a session started
  needs a lineage check no command-line pattern can express. Tracked in #1142.
- **Classifying CI re-runs.** Telling a re-run of a CI job from a re-run of a
  release job is #1117's parser work. Until it lands, `gh run rerun` and `gh
  workflow run` are decided by gate operations a role can't answer (R4).
- **Interpreter writes.** A script editing a protected file from inside an
  interpreter isn't seen by gate-write. That gap is tracked in #1144.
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
  undispatched session until the grant tracked in #1187 lands.
- A machine role names one session, so a fresh session at the root, every
  `/clear`, and a resume Claude Code gives a new id each need the owner to run
  `niwa authority bind-root` again before the session holds the role.
- A process running as the same user that resumes the bound session under its
  id continues that conversation with its roles. That includes a dispatched
  worker running `claude --resume <bound id>` at the root with the dispatch
  marker unset, since the bound id is readable. A workspace ask rule on
  `claude` asks for that line, but an interpreter or a renamed binary gets
  past it. The binding stops a new session from claiming the roles, not a
  takeover of the bound one.
- Writes from inside an interpreter, and a renamed niwa binary run under a
  pseudo-terminal the session made, can reach the binding file or the bind
  command without the gate seeing them (#1144).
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

<!-- decision:start id="undispatched-apply-path" status="confirmed" -->
**Decision:** `niwa apply` stays with a grant, and the grant the owner can give a
host correspondent is kept in scope as follow-up work, tracked in #1187. The
issue settled this: if apply can't be shown bounded as a role command, the owner
gets a grant they can give a host correspondent rather than typing each apply.
This feature doesn't build that grant, because it needs its own answer to the
setup-script exposure, but it adds the root session binding the grant can name
its session with. Alternative rejected: dropping the grant until a bounded apply
form exists, which the issue's review didn't allow.
<!-- decision:end -->

<!-- decision:start id="role-lifts-asks-only" status="confirmed" -->
**Decision:** A role answers only asks raised by ask rules. An entry an authority
rule covers is refused at load (R4, R5). A line the config tied to `merge-pr` or
`cut-release` stays with that authority; otherwise a machine role, which holds no
authority, would reach exactly the lines the config deliberately tied to one.
Alternative rejected: letting a role answer an authority rule's ask, which the
first draft allowed.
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

<!-- decision:start id="root-session-by-binding" status="confirmed" -->
**Decision:** "The root session" means one session: the one a person bound by its
session id with `niwa authority bind-root` (R14 to R14c). The launch directory,
the absence of a dispatch marker and the instance and host identifiers are
checked too, but none of them can tell two sessions at the same root apart, and
the dispatch marker is only an environment variable a worker can unset before
starting a session. The session id comes from Claude Code's hook payload, which
the session can't choose, so a session started by a worker, by the root session
or by anyone else at the root holds nothing until a person binds it. The cost is
one command per fresh start or `/clear`; compaction keeps the binding.
Alternatives rejected: any undispatched session launched at the root, which the
first draft allowed and which let a dispatched worker gain the role by starting
a session there; and walking the process ancestry for an agent or dispatched
parent, which fails once a process is re-parented to the system, as a detached
or OS-scheduled launch is.
<!-- decision:end -->

<!-- decision:start id="help-scope" status="confirmed" -->
**Decision:** The read-only forms are scoped to `--help` and `-h` on niwa's own
commands, the bare two-word `<tool> --help` on other tools, and `--dry-run` only
on niwa commands marked as having a dry run that writes nothing (R27 to R29).
niwa knows its own flags; for other tools it can't tell whether `-h` means help,
which flags take a value, or whether a word is a launcher handing `--help` to the
program it starts, so it trusts only the bare form. `niwa apply` has no
`--dry-run`, and another tool's `--dry-run` can't be trusted to change nothing.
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
