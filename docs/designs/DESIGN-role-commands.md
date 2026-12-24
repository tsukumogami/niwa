---
schema: design/v1
status: Planned
problem: |
  The gate decides each command with a Binding that knows only a session's
  authorities, so a role is invisible to it, and the only way past an ask rule
  is a [gate.commands.authority] prefix rule tied to a forge authority. Role
  commands need a resolved, filtered list of exact command lines on the
  Binding, a source for that list in undispatched sessions (a protected
  machine assignment), overlay roles bounded by a base-only liftable list,
  and a help-form read that never asks, all without widening any deny rule or
  giving a role a path to run `niwa apply` or any niwa command that
  runs the same pipeline.
decision: |
  At policy load niwa resolves a session's roles, from its launch record or,
  for the one undispatched session a person bound as an instance's root
  session, from an [[instance_roles]] entry in the protected machine config
  matched on launch directory, instance creation time and host id, into one
  filtered set of exact command lines on the Binding. Overlay roles may only
  add new names and lift only what the base role_liftable list allows; entries
  a deny rule or an authority rule covers, entries with shell syntax, and niwa
  commands that reach the apply pipeline are refused at load with a
  diagnostic. The gate checks the set with an exact, byte-equal match only
  inside ask-rule matches, and a separate help-form rule lets niwa help and
  marked dry-run forms, and a bare `<tool> --help`, run without asking.
rationale: |
  Checking inside the existing command-match closures leaves deny rules,
  operation asks and the unresolved rule untouched by construction, which a
  pseudo-authority or a hook pre-pass couldn't promise. One resolved set
  serves dispatch, the gate, check and explain, so no consumer sees an
  unfiltered entry. The machine identifiers keep a copied config or a
  re-created instance from inheriting a role, while the real control is
  gate-write protection on the config path niwa actually reads. The help rule
  is narrower than the PRD allows because a launcher passes a trailing
  `--help` to the program it starts.
upstream: docs/prds/PRD-role-commands.md
decision_provenance: inline-resolved
---

# DESIGN: role commands

## Status

Planned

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
   rule. It never answers an authority rule, a deny rule, an ask the gate
   raises from its operation catalog (such as `gh run rerun`), or the unresolved
   rule. In a compound line each command is decided on its own and the most
   restrictive verdict wins (R4 to R6).
3. **Load-time filtering.** At load, an entry that a deny rule or an authority
   rule covers, an entry that names an apply-pipeline command, or an entry
   holding shell syntax is refused with an error naming the role and the
   command. An entry no ask rule covers is dropped with a warning. The rest of the policy still loads
   (R1, R7 to R9). Role commands then resolve from the current config on every
   decision (R10).
4. **Where roles come from.** A dispatched session holds its launch record's
   roles and never reads the machine setting; a dispatched session may hand a
   worker only roles it holds (R11, R12). The launch record is written only by
   dispatch and sits under gate-write (R11a). Exactly one undispatched session
   per instance, the one a person bound by session id with `niwa authority
   bind-root`, takes roles from `[[instance_roles]]` entries in the machine
   config, each naming `instance`, `instance_created`, `host` and `roles`, and
   only while it carries no dispatch marker and its launch directory Claude
   Code reports (`CLAUDE_PROJECT_DIR`), not the payload's current directory,
   is the instance root. An entry applies only when all three identifiers
   match, and it gives commands only, never authorities. A missing or
   unreadable entry or binding gives nothing, the files are gate-write
   protected at the paths niwa reads, including under `XDG_CONFIG_HOME`, and
   `niwa config set` can't write the entries (R13 to R19, R14a to R14c).
5. **Overlay roles and help forms.** The overlay may add roles under new names;
   a redefinition of a base role is ignored with a warning. An overlay role
   entry survives only when it equals an entry of the base-only
   `[gate.commands] role_liftable` list, and then still passes the load checks.
   Overlay authorities stay inside the ceiling (R20 to R26). Separately, a
   niwa command run with `--help` or `-h`, a bare `<tool> --help`, or a niwa
   command run with a `--dry-run` it marks as writing nothing, is not asked,
   with or without roles (R27 to R30). `niwa authority check`, the authority block,
   `niwa gate explain` and the verdict log show roles and what decided (R31 to
   R34).

`niwa apply` is excluded from roles because every apply, `--no-pull` included,
re-fetches the workspace config, the overlay and the personal global config
from their remotes and runs `scripts/setup/*` from repo working trees that
gate-write doesn't protect. A session could plant a setup script and run a
lifted apply to execute it. `niwa create`, `niwa init` and `niwa reset` run the
same pipeline, so the design refuses them too.

## Decision Drivers

- **Never wider than written.** A role answers exactly the lines its config
  names and nothing else. Every ambiguity (a glob, an expansion, a wrapper, a
  path, an unknown launch directory, an unreadable assignment) resolves to the
  verdict the session would get with no role.
- **Deny, authority and operation checks stay untouched.** Roles plug in only
  where an ask command rule is already being decided, so the deny path,
  authority rules, the operation catalog and the unresolved rule need no
  change. A line the config tied to an authority stays with that authority.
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

### Decision 1: How role commands reach the gate's decision

Resolved inline.

The gate needs to know a session's role commands at the moment it decides an
ask-rule match, and only there: PRD R4 says a role never answers an authority
rule, a deny rule, an operation ask or the unresolved rule. The existing
`MatchCommand` is a prefix matcher that folds case and strips paths from the
command word, which is right for a rule that restricts and wrong for one that
allows (R2, R3). Role commands must follow the current config on every
decision, as role authorities already do through `CurrentGrant` (R10), and
`niwa authority check` must give the same verdict as the gate (R34).

Key assumptions:
- `shellops.Command` exposes the words as parsed, the environment assignments
  (`Assigns`), the indirection (`Via`) and run-time words (`NonLiteral`), so an
  exact matcher can refuse everything R3 lists.
- An ask item can carry a decide closure without any change to `finish()`,
  which already takes the most restrictive item across the line (R6).

#### Chosen: resolve roles into the Binding, check them in `commandItems`

`Binding` gains `RoleCommands`, the held roles' filtered entries, each with the
role name, the entry words and the source (`launch record` or `machine
setting`). `commandItems` gives every non-possible ask match a closure that
first runs a new `RoleMatch` against the binding. Authority matches keep
today's closure unchanged. A match allows the item with rule `role:<name>` and a
reason naming the entry; no match falls back to today's verdict. `RoleMatch`
lives beside `MatchCommand` but shares none of its comparison rules: the
command word must be bare (no `/`), the word count must be equal, each word
must be equal byte for byte, `Assigns` must be empty, `Via` must be empty, and
no word may be non-literal (a word `shellops` marks as `NonLiteral`: an
expansion, a glob, or words `xargs` adds). The line around the command is pinned
too: a role entry matches only the line's first command, with nothing run
before it (`shellops.Command.First`: the leftmost call of the first statement,
through `&&`, `||` and the first pipeline stage only, with no assignment prefix
and no redirect that expands). Anything earlier on the line could change what a
bare command name runs, in more ways than a list of rebinding forms can name. A "possible" match below means a `MatchCommand` match reached only
through a glob word, which the gate already treats as unresolved. Deny
matches, built-in deny matches, authority matches, operation items from
`opItem`, possible (glob) matches and unresolved items never get the closure,
so R4 holds by construction. Since the load filter refuses every entry an
authority rule covers (R5), a command line reaching an authority rule never
also matches a surviving role entry; the gate doesn't rely on that, because
the authority closure never consults roles. `MatchCommand` returns every
match: when a line matches both an ask rule and an authority rule, both items
are decided and `finish()` keeps the stricter one, so a role answering the ask
item still leaves the authority item asking a session without the authority.

#### Alternatives Considered

**Generate a pseudo-authority per role and authority rules from role
entries.** This would reuse `authorityCell`, but the generated rules would
inherit prefix matching, case folding and path stripping, and authority rules
ask every undispatched session, so machine roles would need a second path
anyway. Rejected.

**A pre-pass in the hook that allows the line when every command matches a
role entry.** It skips per-item verdicts, so it couldn't keep a deny rule or an
operation ask on the same command, and it would duplicate `finish()`. Rejected.

### Decision 2: Identifying the root session and machine assignments

Resolved inline.

PRD R13 to R16 and R14a to R14c fix the observable behavior: an
`[[instance_roles]]` entry in the machine config names `instance`,
`instance_created`, `host` and `roles`; it applies only to the one undispatched
session a person bound at that instance's root, on that host, to that instance
and not a later one at the same path, and it gives commands only. The design
has to choose where each identity comes from, and how one session is told
apart from every other session at the same root.

Key assumptions:
- Claude Code sets `CLAUDE_PROJECT_DIR` in the hook environment and a
  `session_id` in every hook payload. The session can't choose its own id.
  Where either is missing, no machine role applies.
- Supported Linux hosts have `/etc/machine-id`.

#### Chosen: a person-bound session id, plus launch directory, recorded creation time and an OS machine id

The entries are a declared field of `GlobalConfig`, so niwa's own rewrites of
`config.toml` keep them, and they have no `niwa config set` setter (R19).

**The dispatch marker.** The gate already computes a marker: it is set when
`NIWA_DISPATCH_MODE` is non-empty in the hook's environment, or when the
instance holds a launch record (`.niwa/authority.json`). A session with a
marker is never judged undispatched, so it never reads `[[instance_roles]]`.
The marker alone can't close the path the boundary review found: a dispatched
worker can start a new session at the instance root with `NIWA_DISPATCH_MODE`
unset, and an instance with no launch record (the workspace's main instance is
the usual host correspondent's) gives that session no marker. Its launch
directory is the root, and `CLAUDE_PROJECT_DIR` is the worker's to set. Neither
the environment nor the launch directory tells that session from the owner's.

**The root session binding.** So the machine role names one session by id. A
new command, `niwa authority bind-root --session <id>`, run by a person at the
instance root, writes `.niwa/root-session.json` in the instance: the schema,
the session id, the time it was bound, and the host identity. `--session` is
required; niwa doesn't guess, since the newest session at the root could be
one a worker started. `--clear` removes the file. `niwa authority check`,
which any session may run, prints the session's own id so the owner can copy
it.

**Keeping the bind from sessions.** niwa writes the binding file itself, so
gate-write never sees that write; the control is keeping every gated session
from running the command. A literal `BuiltinDenyRules` prefix would miss `niwa
--instance x authority bind-root`, so the deny is decided from the parsed
command instead, by `rootBindItem` in `commandItems`. For each command
`shellops` parses whose command word, compared without case and with any path
stripped, is `niwa`, it walks the words through the cobra `FlagTable` Decision
4 builds, skipping global flags and the values of those that take one, to the
subcommand path; R9's apply-pipeline check walks the same way. A path of
`authority bind-root` gives a deny item with rule `builtin:bind-root`. On top
of the path walk, a line in which the literal word `bind-root` appears
anywhere, compared without case, in any parsed command's words or in the
line's own words before parsing, gives the same deny item. The parser doesn't
unwrap every wrapper: `script -q /dev/null niwa authority bind-root` both
hides the command and supplies a terminal, and `timeout`, `setsid` and
`stdbuf` aren't unwrapped either. Adding wrappers to the unwrap list one by
one would leave the next unknown wrapper open, so the word check is chosen
instead; its cost is that a harmless line naming the word, such as `grep
bind-root docs`, is denied too, and the session rewrites it. `shellops` already unwraps
`env` (with or without `-i` and assignments), `sh -c` and the other shells'
`-c` strings, `xargs`, `exec`, `nohup` and `command` into the commands it
parses, so the check sees the inner `niwa` in each. The deny runs for every
gated session, whatever its binding, and no role or grant answers it.

A renamed or copied binary (`cp "$(command -v niwa)" x; ./x authority
bind-root`) doesn't look like niwa on the line. So the command checks too: it
refuses unless standard input and standard output are terminals, prints the
session id it is about to bind, and requires the person to type that id back.
A Bash tool call has no terminal, so a renamed copy run from a session is
refused. A session that makes a pseudo-terminal through an interpreter or
`script` and drives the prompt itself gets past this, which is the same gap
as a write from inside an interpreter, tracked in #1144.

**Keeping the file from sessions.** The file sits under the instance's `.niwa`
directory, which gate-write already protects (`internal/gate/protect.go`
covers every `.niwa` directory except `worktrees/` and `dispatch-briefs/`).
Renaming, removing or replacing `.niwa` is a gated write, since `.niwa` is a
protected path, and so is renaming or removing a directory that holds it
(`holdsProtected`), and a symlink created at `.niwa` (`ln -sfn`) is a write
to the protected path. The reader adds its own check: it opens `.niwa` with
`Lstat` and refuses a symlink, so a `.niwa` swapped for a link outside the
gate's view gives no machine role. A write to the file, or a swap of `.niwa`,
from inside an interpreter isn't seen by gate-write (#1144); that is the same
residual the launch record has.

A session qualifies only when all of these hold (R14):

1. its binding is not-dispatched and it carries no dispatch marker;
2. `CLAUDE_PROJECT_DIR`, read without `HookAnchor`'s fallback to the current
   directory, resolves (symlinks followed, as `FindInstance` does) to the
   instance root;
3. an entry's `instance`, resolved the same way, equals that root;
4. the payload's `session_id` equals the id in `.niwa/root-session.json`, read
   as a regular file owned by the current user, opened without following a
   symlink, no larger than 4 KiB, and the file's host identity equals this
   host's;
5. the entry's `instance_created` equals the `created` time in the instance's
   `.niwa/instance.json`, compared as a time, and its `host` equals the
   machine identity: the host UUID from the `gethostuuid` system call on macOS
   (the hardware platform UUID, stable across OS updates; no process),
   `/etc/machine-id` on Linux. Any other platform, or a failed read, gives no
   identity and so no match (R15).

The binding file, the instance file and the machine identity are read only
after checks 1 to 3 pass, so no other gate call pays for them. Matching entries
give their roles' commands and never their authorities (R16); a role name no
layer declares is skipped with a warning (R17).

What each path gets:

- A session the bound session starts (`claude -p` from its shell, a background
  job) runs under its own session id, so it gets nothing. The bound session's
  subagents run inside it under its id and hold its roles, as they hold
  everything else the session holds.
- A session a dispatched worker starts at the root, with `NIWA_DISPATCH_MODE`
  unset and `CLAUDE_PROJECT_DIR` set to the root, passes checks 1 to 3 and fails
  check 4. A forged `CLAUDE_PROJECT_DIR` buys only check 2.
- Compaction keeps the session id. `/clear` starts a new id, so the role is
  gone after every `/clear` until a person binds again. A resume Claude Code
  gives a new id needs a new bind too (R14b). The design doesn't follow resumes through the agent's
  session records, as `resumedTie` does for dispatched sessions: a record tying
  a new id to the bound one is written by any same-user process, so following
  it would hand the roles to whoever writes the record.
- A process that resumes the bound session under the bound id continues
  that conversation and holds its roles; the worst case is the bound role's
  exact ask-rule commands, no authority, plus the bound conversation's
  context. That includes a dispatched worker
  running `claude --resume <bound id>` at the root with `NIWA_DISPATCH_MODE`
  unset: the bound id is readable in the binding file, and the resumed
  session carries no marker. The gate sees the same id and the same launch
  directory, so it can't tell the takeover apart. Nothing built into the gate
  asks before a dispatched session launches `claude`; a workspace whose ask
  rules cover `claude` asks for that line, but an interpreter or a renamed
  binary gets past a command rule. So this is not bounded; it is the cost of
  binding by id, named in the guides and the PRD's Known Limitations.

The binding costs the owner one command per fresh correspondent session, per
`/clear`, and per resume that gets a new id.
`niwa authority check` in a session at the root says whether the binding names
it, so a missing bind is visible rather than a silent prompt.

#### Alternatives Considered

**Any undispatched session launched at the instance root.** The first draft did
this. A dispatched worker starting a session at the root with the marker
variable unset gets the role, and the gate can't tell two root sessions apart.
Rejected after the boundary review.

**Walk the process ancestry for an agent or dispatched parent.** A process
started detached, or re-parented to the system when its parent exits, has no
ancestry to walk, and a terminal launch through an OS scheduler looks the same
as the owner's. Rejected.

**Follow resumes through the agent's session records.** The records are
written by any same-user process, so the tie would be forgeable. Rejected; a
new id needs a new bind.

**Key by instance base name, as `gate_exempt_instances` does.** It matches
worktree sessions and re-created instances. Rejected.

**`os.Hostname` as the host.** On macOS it changes with the network. Rejected.

**`kern.uuid` through `sysctl` on macOS.** It identifies the kernel build, so
it is shared by machines on the same release and changes on OS updates.
Rejected.

**A host id file niwa generates under `~/.niwa`.** A synced home directory
carries it to another machine, which defeats the host check. Rejected.

**The payload's current directory for the root test.** It follows the agent's
`cd`, so any session could gain the role by changing directory. Rejected.

### Decision 3: Merging overlay roles and filtering role entries

Resolved inline.

PRD R5, R7 to R9 and R20 to R25 describe what survives: entries a deny rule
or an authority rule covers, entries naming an apply-pipeline command and
entries holding shell syntax are refused with an error; entries no ask rule
covers are dropped with a warning; overlay
roles may only use new names and only entries equal to a base `role_liftable`
line; `role_liftable` comes from the base config only, and is itself checked.
Nothing here may fail the whole policy.

Key assumptions:
- The gate policy and the authority policy are loaded together, through
  `authcheck.LoadPolicyLayers`, so the role filter can see the merged command rules.

#### Chosen: filter once at policy load into one resolved role set

The authority validator that builds `Policy.Roles` produces, for each role, its
authorities, its filtered commands and its source layer, plus a list of load
diagnostics (severity, layer, role, command, reason). The base raw layer gains
`role_liftable`; the overlay raw layer gains `Roles`, and the tombstone warning
goes. A name collision drops the overlay role whole with a warning. Entry words
must match the allowlist `[A-Za-z0-9._,:=@/+-]+` and must not start with `~` or
`#`; anything else is refused as shell syntax. The refused niwa commands are
found by capability, not by name: every niwa cobra command whose run reaches
the apply pipeline (the code that fetches workspace, overlay or personal
config, or runs repo setup scripts) carries an annotation, and a test walks the
tree and fails when a command that reaches the pipeline lacks it. Today that
is `apply`, `create`, `init` and `reset`. An entry is refused when its command
word, compared without case, is `niwa` and any later word, compared without
case, names an annotated command. This is the single rule for apply-pipeline
entries, and PRD R9 states the same one. Coverage is tested by running
`MatchCommand` on the entry's words as a literal command, so "covers" means
exactly "the rule would match this line". An entry with any authority match,
certain or possible, is refused as `authority-covered`: a line the config tied
to an authority stays with that authority. Only then is ask coverage checked.
Role names keep the existing pattern, lowercase letters, digits and `-`, and
are compared byte for byte, so `Upkeep` is an undeclared role, not `upkeep`.
The personal global config (`GlobalConfigOverride`) has no `[authority]` or
`[gate]` table and isn't one of `authcheck.LoadPolicyLayers`' layers; the design keeps it
that way. Its parser gains a check that warns and ignores `authority`, `gate`
and `instance_roles` keys there, so a personal config can't add a role, a
liftable entry or a machine assignment. Diagnostics go to the
load-time report and never make the load fail. Dispatch, `CurrentGrant`, the
gate binding and `niwa authority check` all read the one resolved set, so no
path sees an unfiltered overlay entry.

#### Alternatives Considered

**Filter where each consumer reads roles.** Dispatch, the gate, `niwa
authority check` and `niwa gate explain` would each need their own copy of the
filter, and any one of them missing a check would see an unfiltered overlay
entry. Both options run on every gate call, since the policy is loaded per
call; the difference is one implementation instead of four. Rejected.

**Fail the policy on a bad entry.** One bad line would make every gated call
fail closed. Rejected.

### Decision 4: Recognizing help and dry-run forms

Resolved inline.

PRD R27 to R30 say a help form on a gated command isn't asked: `--help` or
`-h` on niwa's own commands, when the word is literal, before any `--`, and
not a flag's value; for any other tool only the two-word line `<tool>
--help`; and `--dry-run` only on a niwa command marked as having a dry run
that writes nothing. None of this may start a process.

Key assumptions:
- The gate hook runs inside the niwa binary that holds the command tree, as
  `niwa gate hook` does.

#### Chosen: niwa's own cobra tree for niwa, a narrow rule for other tools

`niwa gate hook` builds a flag table once from the in-process cobra root: each
subcommand path, its flags, which take a value, and whether it carries the
`niwa.dry-run-safe` annotation. Only a command with that annotation has its
`--dry-run` trusted. Today one niwa command defines `--dry-run`, `niwa watch
schedule install`, and it gets the annotation: its dry run returns before
`replaceOldSchedule` and before any record is written, so it writes no file
and installs no timer. It does start processes before returning, the scheduler
probe (`systemctl` or `crontab` listing) and the `gh` token check, which reach
the OS scheduler and GitHub; the guides say so. A test runs it with
`--dry-run` against a temporary home and workspace through the fake scheduler
seam and fails when any file there changes or an install call is made, and a
test walks the cobra tree and fails when a command defines `--dry-run` without
the annotation or an explicit `niwa.dry-run-unsafe` one. A `HelpForm` check in `commandItems` runs where an ask or
authority match would ask. For a `niwa` command it walks the words to the
subcommand path, honoring flags that take values, and accepts `--help`, `-h`,
or an annotated subcommand's `--dry-run` as a literal word before any `--`
(the bare word only: `--dry-run=false` and `--help=x` don't count). For any
other tool it accepts only the two-word line `<tool> --help`, as in `claude
--help`, exactly as PRD R28 states: after a positional word, a launcher such
as `docker run img`, `python x.py` or `make target` passes `--help` to the
program it starts instead of reading it, so the command would run unasked. Deny matches, operation items and unresolved items
are untouched (R27).

#### Alternatives Considered

**A config table of help-capable commands.** It drifts from the real flags and
widens by a config edit. Rejected.

**Trust every niwa `--dry-run` a command defines.** A future command could
define one that writes. The annotation makes each one a reviewed choice, with
a test behind it. Rejected.

**Trust `--help` and `-h` anywhere.** `-h` means other things for many tools,
and a flag value of `--help` would pass. Rejected.

**`--help` after any literal positional words, for other tools.** The first
draft of PRD R28 read this way, and it lets `docker run img --help` or `python
evil.py --help` run unasked. Rejected.

### Decision 5: Protecting the machine config under `XDG_CONFIG_HOME`

Resolved inline.

PRD R18 requires gate-write protection at the path niwa actually reads the
machine config from. Today the protected tree is built from the home directory
only.

#### Chosen: protect the resolved niwa config directory

`PathEnv` carries `config.GlobalConfigDir()`, the same function that locates
`config.toml`, and `newAnchors` protects that directory in addition to
`~/.config/niwa`. The overlay and personal-config clones under it are covered
by the same anchor.

#### Alternatives Considered

**Ignore `XDG_CONFIG_HOME` for `[[instance_roles]]` and read machine roles only
from `~/.config/niwa`.** The rest of niwa would read one file and the role
lookup another, and the overlay clones under an XDG directory would stay
unprotected. Rejected.

## Decision Outcome

The five decisions fit together around one resolved role set. At policy load,
the authority validator merges base and overlay roles, applies the
`role_liftable` filter and the deny, apply, syntax and coverage checks, and
records every refusal as a diagnostic instead of failing the load. A session's
binding then carries the filtered commands of the roles it holds: from its
launch record when it was dispatched, from matching `[[instance_roles]]` entries
when it is the one session a person bound at an instance root. The gate
consults those commands only inside the closures `commandItems` builds for ask
matches, through an exact matcher that refuses paths, assignments, wrappers
and run-time words, so authority rules, deny rules, operation asks and the
unresolved rule never see a role. Help and dry-run forms are recognized at
the same point from niwa's own command tree, independent of roles, and can
ship first. No niwa command that reaches the apply pipeline appears in a
resolved role, because the load check refuses every entry that names one. And
the machine config that grants machine roles is protected at the path niwa
reads it from, including under `XDG_CONFIG_HOME`.

## Solution Architecture

### Overview

Role commands add one data path and one decision point. The data path runs
from config to the session's `Binding`: the role tables in the base config and
the overlay, the base `role_liftable` list and the machine config's
`[[instance_roles]]` entries are resolved, filtered and attached to the binding
of each session that holds a role. The decision point is `commandItems` in
`internal/gate/decide.go`, where an ask command match can now be allowed by an
exact role entry, and an ask or authority command match by a help form. Everything else in the gate
keeps its current behavior.

### Components

- **Role config (`internal/authority/config.go`, `internal/config/authority.go`).**
  A role table accepts `commands` beside `authorities` and `reason`. The base
  `[gate.commands]` table accepts `role_liftable`. The overlay raw layer keeps
  its `[authority.roles]` table instead of discarding it, and the tombstone
  warning is removed.
- **Role resolver (`internal/authority`, new `rolecommands.go`).** Builds the
  resolved role set described under Key Interfaces, with diagnostics, from the
  raw layers and the merged gate command rules. Runs once per policy load.
- **Exact matcher (`internal/gate/rolematch.go`, new).** `RoleMatch(cmd
  shellops.Command, entries []RoleCommand) (RoleCommand, bool)`.
- **Help-form check (`internal/gate/helpform.go`, new).** `HelpForm(cmd
  shellops.Command, t FlagTable) bool`, plus the `FlagTable` type built in
  `internal/cli` from the cobra root.
- **Machine assignment (`internal/config/registry.go`, new
  `internal/authority/machineroles.go`).** `GlobalConfig.InstanceRoles
  []InstanceRole` with `Instance`, `InstanceCreated`, `Host`, `Roles`;
  `MachineIdentity()` per platform (`machineid_darwin.go` calling
  `gethostuuid`, `machineid_linux.go` reading `/etc/machine-id`, a stub
  elsewhere); and `MachineRoles(found, launchDir, sessionID, cfg, policy)`.
- **Root session binding (`internal/authority/rootsession.go`, new, and
  `internal/cli/authority_bindroot.go`, new).** `niwa authority bind-root
  --session <id> | --clear` writes or removes `.niwa/root-session.json`;
  `ReadRootSession(instance)` reads it with the checks Decision 2 lists. `niwa
  authority bind-root` is denied to every gated session by `rootBindItem` in
  `internal/gate/decide.go`, from the parsed command path. The command
  requires a terminal and the session id typed back.
- **Launch record (`internal/authority/record.go`).** Unchanged: only `niwa
  dispatch` writes `.niwa/authority.json`. A test asserts gate-write refuses a
  session's edit-tool write and shell-redirect write to it.
- **Binding (`internal/gate/decide.go`, `internal/cli/gate.go`).** `Binding`
  gains `RoleCommands []RoleCommand` and `Roles []HeldRole` (a role name and its
  source, kept even when the role lifts nothing, for reporting). `bind()` fills them
  from `CurrentGrant` for a bound session, or from `MachineRoles` for a
  not-dispatched session with no marker.
- **Dispatch cap (`internal/authority/check.go`).** `CapByDispatcher` refuses
  a requested role the dispatcher doesn't hold, naming it, when the dispatcher
  is itself a dispatched session. An undispatched dispatcher, with or without
  machine roles, is not limited by this rule (PRD R12) and keeps today's
  authority cap.
- **Gate-write protection (`internal/gate/protect.go`).** `PathEnv` gains the
  resolved niwa config directory (`config.GlobalConfigDir()`, which honors
  `XDG_CONFIG_HOME`), and `newAnchors` protects it beside `~/.config/niwa`.
- **Config setter (`internal/cli/config.go`).** `niwa config set` and `unset`
  refuse `instance_roles` with a message saying it is hand-edited.
- **Personal config (`internal/config/config.go`).** `ParseGlobalConfigOverride`
  warns about and ignores `authority`, `gate` and `instance_roles` keys under
  `[global]` and `[workspaces.*]`.
- **Reporting (`internal/authority/check.go`, the authority block renderer,
  `internal/cli/gate_explain.go`, the verdict log).** Roles and their source and
  commands, and the role entry that decided a command.

### Key Interfaces

```go
// internal/authority
type RoleCommand struct {
    Role   string   // role name
    Words  []string // the entry, split on whitespace
    Source string   // "launch record" or "machine setting"
}

type ResolvedRole struct {
    Name        string
    Layer       string      // "base" or "overlay"
    Authorities []Authority
    Commands    [][]string  // after load-time filtering
}

type RoleDiagnostic struct {
    Severity string // "error" or "warning"
    Layer    string
    Role     string
    Command  string
    Reason   string // see the table below
}

// internal/gate
type FlagTable map[string]FlagSpec // keyed by subcommand path, such as "apply"
type FlagSpec struct {
    TakesValue map[string]bool // long and short flag names
    DryRun     bool            // the subcommand defines --dry-run
}
```

| Reason | Severity |
|--------|----------|
| `deny-covered` | error |
| `authority-covered` | error |
| `apply-pipeline` | error |
| `shell-syntax` | error |
| `uncovered` | warning |
| `not-liftable` | warning |
| `base-role-redefined` | warning |
| `role-liftable-in-overlay` | warning |
| `unknown-role` | warning |
| `instance-roles-invalid` | warning |

`Policy.Roles` keeps its current authority map for existing callers, and
`Policy.ResolvedRoles` and `Policy.RoleDiagnostics` are added beside it.

Config shapes:

```toml
# workspace.toml (base)
[authority.roles.upkeep]
authorities = []
commands = ["claude plugin list", "gh pr checks"]

[gate.commands]
role_liftable = ["gh run list"]

# ~/.config/niwa/config.toml (machine)
[[instance_roles]]
instance = "/Users/me/dev/ws/ws"
instance_created = "2026-11-02T10:14:03Z"
host = "6F1C2A9E-..."
roles = ["upkeep"]
```

`niwa authority check --json` gains an additive `roles` array of `{name,
source, commands}`, a `machine` object with `identity` and `instance_created`,
and a `root_session` object with the session's own `session_id` and whether
the binding names it (`bound`). Existing fields keep their meaning.

The binding file:

```json
{"schema": "niwa.root-session/v1", "session_id": "...", "bound_at": "2026-12-17T10:00:00Z", "host": "6F1C2A9E-..."}
```

### Data Flow

1. `authcheck.LoadPolicyLayers` reads the base config, the overlay and the machine
   config as today. The gate command policy is merged first.
2. The role resolver walks base roles, then overlay roles. For each entry it
   refuses shell syntax, any niwa apply-pipeline command, deny coverage
   (declared or built in) and authority coverage with an error; for overlay
   entries it then requires an exact `role_liftable` match; it drops entries no
   ask rule covers with a warning. `role_liftable` entries get the deny,
   authority and apply checks too. Diagnostics are printed on stderr by `niwa apply`, `niwa authority
   policy` and `niwa gate explain`, and `niwa authority policy` also lists them
   in its output.
3. On a gate call, `bind()` resolves the session. A bound session's roles come
   from its record through `CurrentGrant`, each mapped to the resolved role's
   commands with source `launch record`. A not-dispatched session with no
   marker gets `MachineRoles`: if `CLAUDE_PROJECT_DIR` is set and resolves to
   the instance root and an `[[instance_roles]]` entry's `instance` matches, it
   reads `.niwa/root-session.json` and compares the payload's `session_id`;
   only on a match does it read `.niwa/instance.json` and the machine identity.
   Entries that match give their roles' commands with source `machine
   setting`.
4. `Decide` builds items. For an ask match, the closure checks `HelpForm`
   first, then `RoleMatch`, then falls back to the current verdict. For an
   authority match, it checks `HelpForm`, then falls back to the current
   verdict; it never consults roles.
   `finish()` takes the most restrictive item across the line, unchanged.
5. The verdict carries the deciding role and entry to `niwa gate explain` and
   the verdict log. `niwa authority check` runs the same binding and matcher.

## Implementation Approach

### Phase 1: Help and dry-run forms

Independent of roles (PRD R30), so it lands first and removes the most common
needless prompt.

Deliverables:
- `internal/gate/helpform.go` and its tests (every help case in the PRD's
  acceptance criteria)
- The `niwa.dry-run-safe` annotation on `niwa watch schedule install`, the
  no-write test of its dry run and the tree-walk test
- `FlagTable` built from the cobra root in `internal/cli/gate.go`
- The `HelpForm` call in `commandItems`
- A help-forms section in `docs/guides/gate-policy.md`

### Phase 2: Role config, resolver and load diagnostics

Accept `commands` and `role_liftable`, keep overlay roles, resolve and filter.

Deliverables:
- Raw-layer changes in `internal/authority/config.go` and
  `internal/config/authority.go` (tombstone removed)
- `internal/authority/rolecommands.go` with `ResolvedRole`,
  `RoleDiagnostic` and the resolver, and its tests
- Diagnostics wired into `niwa apply`, `niwa authority policy` and `niwa gate
  explain`

### Phase 3: Exact matching for dispatched sessions

Depends on Phase 2.

Deliverables:
- `internal/gate/rolematch.go` and its tests
- `Binding.RoleCommands` and `Binding.Roles`, filled in `bind()` from
  `CurrentGrant`
- The role closure in `commandItems`, with rule `role:<name>` in explain and
  the log
- The held-role check in `CapByDispatcher`

### Phase 4: Machine assignment

Depends on Phase 3.

Deliverables:
- `GlobalConfig.InstanceRoles` and its validation
- `machineid_darwin.go`, `machineid_linux.go` and the stub
- `niwa authority bind-root` with its terminal check, the binding file and
  its reader (refusing a symlinked `.niwa`), and `rootBindItem`
- Deny tests for `niwa authority bind-root` with global flags before the
  subcommand, a path, any case, `env` and `env -i`, `sh -c`, `bash -c`,
  `xargs`, `exec`, `nohup`, a run-time word before the path, and the word
  check for `script -q /dev/null`, `timeout`, `setsid`, `stdbuf` and a
  renamed binary; a refusal
  test for a run without a terminal (the renamed-copy case); gate-write tests
  for the binding file and for `mv`, `rm -rf` and `ln -sfn` on `.niwa` and on
  the instance directory
- `MachineRoles` and its use in `bind()` for not-dispatched sessions, with the
  session id check
- `niwa config set` refusal for `instance_roles`, and the personal-config
  warning
- XDG config directory in `PathEnv` and `newAnchors`

### Phase 5: Reporting and guides

Depends on Phases 3 and 4.

Deliverables:
- `roles`, `machine` and `root_session` in `niwa authority check` text and
  JSON
- Role names in the authority block, through its existing sanitizer
- Role-commands section in `docs/guides/gate-policy.md` and the machine and
  overlay sections in `docs/guides/authority-grants.md`, with the first niwa
  version that reads role `commands`

## Security Considerations

This feature widens what a session can run without a person, so its risks are
about a session, or a config change, lifting more than the owner wrote. The
threats are a session that wants to run a gated command unasked, and a config
change that a reviewer reads less carefully than the gate trusts it.

**Matching too much.** A role entry could be satisfied by a command that only
looks like it: a path to another binary named `claude`, an environment
assignment such as `XDG_CONFIG_HOME=/tmp/x` that changes what the command
reads, a wrapper, a `sh -c` string, or a word that expands at run time.
`RoleMatch` refuses all of these: the command word must be bare, the word count
and every word must be equal byte for byte, and `Assigns`, `Via` and
non-literal words must be empty. What a bare name runs can also change earlier
on the same line, so a role matches only the line's first command, with
nothing run before it. Entry words must fit the allowlist
`[A-Za-z0-9._,:=@/+-]+`, so brace expansion, `~`, `#`, quotes and operators
can't make the shell run an argv other than the one the owner reviewed.
Compound lines are decided per command with the most restrictive verdict, so a
lifted command can't carry an unlifted one along.

**Help forms.** The help rule applies to every session, so it is held
narrow. For niwa it follows niwa's own flag definitions; for
other tools only `<tool> --help`, with nothing else on the line, is trusted.
After a positional word a launcher passes `--help` to the program it starts
(`docker run img --help`, `python x.py --help`), so that form still asks. The
bare word counts: `--dry-run=false` and `--help=x` don't. A niwa `--dry-run`
is trusted only on a command annotated as writing nothing, and a test checks
each annotated dry run against a temporary home. The one such command today,
`niwa watch schedule install --dry-run`, still starts the scheduler probe and
runs `gh` to check the token; it writes and installs nothing.

**Lifting what must never be lifted.** Roles are consulted only inside the
closures for ask-rule matches, so an authority rule, a deny rule, niwa's
built-in deny rules for release publishing, the bind-root deny, an operation ask
(a `gh run rerun`, a push, a merge) and the unresolved rule are never answered
by a role. At load, an entry a deny rule or an authority rule covers is
refused. The authority refusal matters most for machine roles: a machine role
holds no authority, so without it a role could reach the very lines the config
tied to `merge-pr`, `close-issue` or `cut-release`. Every niwa command that reaches
the apply pipeline (`apply`, `create`, `init`, `reset` today), found by an
annotation a test keeps complete and compared without case, since `NIWA` runs
the same binary on a case-insensitive file system. That pipeline re-fetches
the workspace config, the overlay and the personal config from their remotes
and runs `scripts/setup/*` from repo working trees that gate-write doesn't
protect, so lifting it would let a session plant a setup script and run it.

**Lifted commands that run code.** The gate itself downloads and runs nothing,
but a lifted command is still a command: `claude plugin marketplace update`
fetches plugin content, and `claude mcp list` starts the configured MCP
servers, which is why neither appears in this design's examples. Whatever a
lifted command can run, a session holding the role can run unasked, and from
there it can reach files gate-write can't see. A lifted entry is also a bare
name: it runs whatever the session's working directory and `PATH` resolve it
to. The matcher trusts only a line's first command, so nothing on the line
changes either before it, but a
change made earlier in the session, by an earlier command or a file the
session wrote into a directory on `PATH`, isn't on the line and isn't seen. That is
the owner's choice per entry, so the guides carry a vetting rule: a role or
`role_liftable` entry should name only commands that read state and neither
start configured processes nor load code from the working tree.

**Self-assignment.** A session could try to give itself a role by editing the
machine config, the launch record or the root session binding, by running
`niwa config set` or `niwa authority bind-root`, or by pointing niwa at a
config it controls. The machine config is gate-write protected at the path
niwa reads, including under `XDG_CONFIG_HOME`; the launch record
(`.niwa/authority.json`, written only by `niwa dispatch`) and the binding
(`.niwa/root-session.json`) sit under the instance's `.niwa` directory, which
gate-write protects; `niwa config set` refuses the key; `niwa authority
bind-root` is denied to every gated session from the parsed command path and
needs a terminal; and an environment assignment on a command
can't match a role entry. A dispatched session never reads the machine
setting, and it can hand a worker only roles it holds itself.

**Starting a new root session.** A dispatched worker, or the bound session
itself, can start a new `claude` at the instance root. Inheriting
`NIWA_DISPATCH_MODE` would make it bind as dispatched, but the variable is the
starter's to unset, and an instance with no launch record then gives the new
session no dispatch marker. Its `CLAUDE_PROJECT_DIR` is the starter's to set,
too, so the launch-directory check can be forged. Neither matters: Claude Code
gives the new session its own session id, which the binding doesn't name, so
it gets no machine role. Process ancestry would not have closed this, since a
detached or re-parented process has none to walk.

**Taking over the bound session.** A same-user process that resumes the bound
session under the bound id continues that conversation and holds its roles.
The gate sees the same id and launch directory and can't tell it from the
owner. A dispatched worker can do this: the bound id is readable in the
binding file, and `claude --resume <bound id>` run at the root with
`NIWA_DISPATCH_MODE` unset carries no marker. Nothing built into the gate asks
before a session launches `claude`; a workspace ask rule on `claude` does, and
an interpreter or a renamed binary gets past it. The binding stops new
sessions from claiming roles; it doesn't stop a takeover of the bound one. A resume under a new id gets nothing until
the owner binds it, which is why the design doesn't follow resumes through
session records any same-user process can write.

The three identifiers on a machine assignment, the launch directory, the
instance's recorded creation time and the host UUID, are not secrets: they
keep a copied config or a re-created instance from inheriting a role. The
controls against a session are the write protection on the files and the
person-only bind.

**Policy sources.** Role commands resolve live, so whoever can write the
policy the gate reads can widen a role at once. The gate reads the base config
from `<root>/.niwa/workspace.toml` and the overlay from a clone under niwa's
config directory; both are gate-write protected. The personal config can't set
roles, `role_liftable` or `instance_roles`: its parser warns about and ignores
those keys. Base role
entries are bounded by review of merges to the workspace config repository,
overlay entries also by `role_liftable`.

**Injection into what a person reads.** Role names and command text appear in
the authority block, `niwa authority check` and `niwa gate explain`. They pass
through the block's existing sanitizer, so a line break or control character in
a config value can't forge a new line of the block.

**Residual risk.** These risks remain and are named in the guides. The bound
session can be taken over by a same-user process resuming it under its id, a
dispatched worker included. A renamed niwa binary driven through a
pseudo-terminal the session made can run the bind, and an interpreter can
write the binding file or swap `.niwa` (#1144). Gate-write
doesn't see writes made from inside an interpreter, and a lifted command that
runs code is a new way to reach that gap without a person; the vetting rule is
the mitigation until the gap is closed separately. Live resolution means a
merged change that widens a role takes effect at once for every session
holding it, including machine-role sessions that persist across restarts; the
bound is merge review on the config repositories. A changed `XDG_CONFIG_HOME`
between sessions leaves the old directory unprotected, which matters only if
it still holds a config niwa reads. Hosts with no `CLAUDE_PROJECT_DIR`, no
session id in the payload or no readable host UUID get no machine roles, which
fails closed.

The feature reads the config files above, `.niwa/root-session.json`,
`.niwa/instance.json` and the host UUID. It sends nothing off the machine, and the host UUID and creation time it
prints in `niwa authority check` are identifiers, not secrets.

## Consequences

### Positive

- A role carries exactly the lines a job needs and no forge authority, so
  upkeep no longer rides on `cut-release`.
- Authority rules, deny rules, operation asks and the unresolved rule are
  untouched by construction, because roles are consulted only inside ask-rule
  closures, and entries an authority rule covers are refused at load.
- A machine role reaches one person-chosen session, so a worker that starts a
  new session at the root gets nothing. A worker that resumes the bound
  session itself is not stopped; see Negative.
- One resolved role set serves dispatch, the gate, `niwa authority check` and
  `niwa gate explain`, so they can't disagree.
- A bad role line costs one entry and a diagnostic, not every gated call.
- Help forms stop asking for every session, with or without roles.

### Negative

- The host correspondent's main chore, `niwa apply`, still asks, and so do
  `niwa create`, `niwa init` and `niwa reset`.
- Help forms for other tools are narrow: `claude plugin --help` still asks,
  because only a bare `<tool> --help` is trusted.
- A gate call for the session an entry names reads `.niwa/root-session.json`,
  `.niwa/instance.json` and, on Linux, `/etc/machine-id` (PRD R35).
- The owner runs `niwa authority bind-root` once per fresh correspondent
  session, and again after every `/clear` and every resume that gets a new id.
- A process that resumes the bound session under its id, a dispatched worker
  running `claude --resume <bound id>` included, holds the bound session's
  roles. Only a workspace ask rule on `claude` stands in the way, and an
  interpreter or renamed binary gets past it.
- A lifted command could do the work an authority rule guards only if the
  owner moves that line out of the authority rule, which is a reviewed config
  change.
- An entry must be updated by hand after the instance is re-created, and the
  owner has to copy the machine identity and creation time from `niwa
  authority check`.
- Role commands resolve live, so a merged config change that widens a role
  widens every running session holding it on its next decision.
- Exact matching means a job whose commands carry varying arguments can't be
  expressed as a role.
- An older niwa rejects a role with `commands`, so dispatch from it fails
  until it is upgraded.

### Mitigations

- `niwa apply` stays with a per-dispatch grant or a person's answer. A grant
  the owner can give a host correspondent is tracked as follow-up work in
  #1187, and can name its session through the same root session binding. The
  binding names a session and carries nothing else: no authority, and never
  `cut-release`. Whatever #1187 grants, it grants on its own terms; the
  binding only says which session it reaches.
- `niwa authority check` prints the session's own id and whether the binding
  names it, so binding is a copy, and a missing bind shows as a line rather
  than a puzzling prompt.
- A tool can be given a wider help rule later, once its handling of `--help`
  after positional words is known; the narrow rule is the safe default.
- The extra reads happen only after an entry's `instance` already matches the
  session's launch root, so every other gate call reads nothing new, and no
  read starts a process.
- `niwa authority check` prints both identifiers, so updating an entry is a
  copy, not a lookup.
- Live resolution is the same exposure role authorities already have; it is
  bounded by review of merges to the config repositories, and `role_liftable`
  bounds what an overlay merge can add.
- The guides state the first version that reads `commands`, so a host can
  upgrade before its config uses the key.
