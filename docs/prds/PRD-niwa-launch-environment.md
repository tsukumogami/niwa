---
schema: prd/v1
status: In Progress
problem: |
  A program that launches Claude Code sessions through `niwa dispatch` can't
  choose the tools, plugin copies and hooks those sessions run with: each one
  gets the person's own setup. A PATH set in the launching shell is lost when
  Claude Code's background supervisor resumes the session, so the session
  falls back to the person's tools without saying so. Creating and launching
  in a workspace can also write to the person's own Claude Code
  configuration, and no workspace can ask niwa not to.
goals: |
  A program supplies a session's PATH directories and plugin directories once,
  at dispatch, and the session has them from its first turn through every
  resume and retask. A missing directory is refused before anything is
  created, in a form a program can branch on. A workspace can keep niwa out of
  the person's Claude Code configuration while its sessions still get the
  workspace's plugins. A caller that supplies nothing sees no change at all.
absorbed:
  - docs/briefs/BRIEF-niwa-launch-environment.md
---

# PRD: A program chooses the environment of the sessions it launches

## Status

In Progress

Absorbed [BRIEF-niwa-launch-environment](docs/briefs/BRIEF-niwa-launch-environment.md); carried in Absorbed Brief.

## Absorbed Brief

The feature exists because a program that asks niwa for a session, such as
a desktop app, an editor extension or a CI job, gets a session running on the
person's own tools, plugins and hooks, with no way to name its own. That
breaks a program whose plugin must match the binary it calls, and one that
follows its sessions through hooks. Setting PATH in the launching shell isn't
a way out, because Claude Code's background supervisor drops it on resume,
while the settings document's `env` and the plugin directory flags survive.
The person pays as well: creating and launching in a workspace can change
their Claude Code configuration, and they can't ask niwa not to. This
document's Problem Statement states that in full.

The outcome asked for has four sides. A program names, once and at launch,
the directories a session finds tools in first and the plugin directories it
loads, with its hooks and tool server inside those plugins, and the session
keeps them through a resume or a new task. A plugin directory that isn't
there is refused before anything starts, with a reason a program can match
on. A workspace can keep niwa out of the person's Claude Code configuration.
Anyone who supplies nothing sees no change. Review sessions niwa starts for
itself keep today's environment. The Goals, User Stories and Out of Scope
below carry each of those.

## Problem Statement

niwa launches Claude Code sessions for people and for programs: a desktop
app, an editor extension or a CI job asks `niwa dispatch` for a worker and
then follows what it does. Every one of those sessions runs with the person's
own setup. The tools it finds first are the ones on the person's PATH, the
plugins it loads are the ones in the person's plugin registry, and the only
hooks that fire are the ones that registry carries. A program can't say "run
this session with my tools and my plugins, and attach my hooks."

That breaks three things a program needs. A program that ships a plugin
together with the binary the plugin calls needs the two to match, and a
session that finds the person's older binary first quietly mixes versions. A
program that follows sessions through hooks needs those hooks on every
session it starts, and today the only way to attach a hook is to install it
into the person's own configuration, where it fires for every session they
ever run. And the obvious workaround fails: on Claude Code 2.1.332, a PATH
set only in the shell that runs `niwa dispatch` is gone once the background
supervisor resumes the session, because the resumed process gets the
supervisor's PATH. A PATH carried in the `--settings` document's `env`, and
the `--plugin-dir` flags, do come back, because Claude Code saves them with
the job and reuses them.

The person pays a second cost. Creating, applying, resetting and destroying
an instance, and launching into one, can register plugin marketplaces,
install and update plugins, repair and prune plugin records, install niwa's
own plugin and add or withdraw trust entries in the person's Claude Code
configuration. A workspace run for a program has no reason to change any of
that, and the person has no way to ask niwa not to.

## Goals

- A program states a session's tool directories and plugin directories once,
  at launch, and its own hooks and tool server arrive inside those plugins.
- The session has that environment from its first turn, and still has it
  after it's resumed or handed a new task, without the program restating it.
- A directory that isn't there is refused before anything is created, with a
  reason a program can match on.
- A workspace can keep niwa from changing the person's Claude Code
  configuration, and its sessions still get the plugins it declares.
- A caller that supplies nothing, in a workspace that hasn't made that
  choice, sees exactly today's behavior.

## User Stories

- As a desktop app that ships its own copy of a toolkit and its plugin, I
  want to dispatch a worker naming my binaries directory and my plugin
  directories, so that the worker uses my matched copies and my hooks fire
  from its first prompt, while the person's own copies stay installed and
  unused by this worker. An editor extension or a CI job that launches
  workers has the same need.
- As the same app, after the developer's machine restarts or I stop the
  worker to free resources, I want `niwa resume` or `niwa retask` to bring it
  back with the same tools, plugin copies and hooks, so that I never have to
  restate the environment or wonder which copy it used.
- As the same app after an update removed one of my plugin directories, I
  want the dispatch (or a later resume) refused with the directory named and
  a reason word under `--json`, so that I can repair my install instead of
  getting a session that silently runs without my hooks.
- As a person whose workspace an app uses, I want to set that workspace so
  niwa leaves my Claude Code configuration alone, so that my plugin registry,
  marketplace list, trust entries and settings are the same after a day of
  launches as before, while the sessions still get the workspace's plugins.
- As a developer who has used `niwa dispatch`, `niwa resume` and
  `niwa retask` for months and supplies nothing new, I want an upgrade to
  change nothing in what niwa prints, passes to Claude Code or records.

## Requirements

Terms used below. The **environment** is the pair of ordered lists a caller
supplies: PATH directories and plugin directories. The person's **Claude
Code configuration** is the user config file Claude Code reads
(`$CLAUDE_CONFIG_DIR/.claude.json` when that variable is set, otherwise
`~/.claude.json`) and Claude Code's config home (`$CLAUDE_CONFIG_DIR`, or
`~/.claude`): its `settings.json` and its `plugins/` tree. **Instance trust**
is the existing `[claude] trust_instances` workspace setting. An instance's
own `.claude/settings.json` is the instance's, not the person's. A
plugin's **name** is the `name` in its `.claude-plugin/plugin.json`
manifest. A session's **recorded plugin directories** are every plugin
directory niwa passed at launch: the caller's and, under R13, the
workspace's and niwa's own. The **leave-alone operations** are `niwa create`, `niwa apply`, `niwa reset`,
`niwa destroy`, `niwa dispatch`, `niwa resume`, `niwa retask`, `niwa watch`
and the session-start provisioner (`niwa instance from-hook`).

### Functional

- **R1. Supply an environment at dispatch.** `niwa dispatch` accepts one
  optional input: a JSON object, read from a file the caller names on the
  command line, or from standard input when the name given is `-`, with at
  most two fields, an ordered list of directories to put first on the
  session's PATH and an ordered list of plugin directories for the session
  to load. Either list may be empty or left out. An environment whose two
  lists are both empty or absent is the same as no environment. An empty
  file or empty standard input isn't valid JSON and is refused under R9. Hooks and an MCP tool server reach the session by being
  declared inside a supplied plugin directory. The flag and field names are
  the design's to choose.
- **R2. The environment holds from the first turn.** A session dispatched
  with an environment has the supplied PATH directories at the front of its
  PATH, in the order given, ahead of every other entry, including any niwa
  adds; an entry that also appears later in the PATH stays there. Each
  supplied plugin directory is passed to Claude Code as a plugin directory,
  in the order given. A supplied plugin replaces a same-named plugin from the
  person's registry for that session only. Hooks and MCP servers declared in
  a supplied plugin are active from the session's first prompt.
- **R3. The environment survives Claude Code's own resume.** The
  environment is carried in values Claude Code saves with the job (the
  settings document's `env` and the plugin directory flags), so a session the
  background supervisor brings back (a respawn, or a supervisor restart
  followed by an attach) still has it. niwa's tests check that the values
  are carried in those fields. The survival itself is established for Claude
  Code 2.1.332 and confirmed by the manual probe: after a supervisor restart
  and attach, the session's PATH still starts with the supplied directories
  and a hook from a supplied plugin still fires.
- **R4. `niwa resume` restores it.** niwa records the environment with the
  launch. `niwa resume` relaunches the session with the recorded PATH
  directories and plugin directories, in the recorded order. Neither
  `niwa resume` nor `niwa retask` takes an environment input.
- **R5. `niwa retask` keeps it.** Today `niwa retask` refuses a session whose
  saved Claude Code options carry a plugin directory. It accepts a session
  launched with an environment, delivers the next task, and the session
  carries the same environment afterwards.
- **R6. The checks stay as strict as they are.** The settings and
  saved-options checks `niwa resume` and `niwa retask` run on a recorded
  launch keep refusing every case their existing tests refuse. A record
  admits exactly its recorded PATH directories and recorded plugin
  directories, compared as strings in order, and nothing more; a record with
  neither admits none.
- **R7. Refuse a missing directory at dispatch.** When a supplied plugin
  directory or PATH directory doesn't exist, isn't a directory, or can't be
  read and searched by niwa's user (a symlink counts as what it points to),
  or a supplied plugin directory has no manifest giving the plugin a name,
  `niwa dispatch` refuses before creating any instance, worktree, launch
  record or session. The message names the directory, and the exit is
  non-zero.
- **R8. Refuse a missing directory at resume and retask.** When a recorded
  PATH directory or recorded plugin directory fails R7's test, `niwa resume`
  and `niwa retask` refuse before launching anything, naming the directory.
- **R9. Refuse malformed input.** An environment input that can't be read,
  isn't valid JSON, has a field other than the two lists, holds an empty or
  relative path, holds a path containing `:` (the PATH list separator on the
  systems niwa supports), a control character (U+0001 to U+001F, or U+007F)
  or a NUL byte, repeats a path
  within one list, or names two plugin directories holding plugins of the
  same name, is refused before anything is created, naming what's wrong.
- **R10. Refuse an agent that can't carry it.** A dispatch that supplies an
  environment for an agent that has no way to carry PATH and plugin
  directories across its own resume (today, every agent but Claude Code) is
  refused before anything is created.
- **R11. One reason a program can match on.** Under `--json`, every refusal
  in R7 through R10, and the missing plugin copy in R13, is a
  `niwa.refusal/v1` document whose `reason` is `environment-unusable`, a word
  new to this feature. It's added to niwa's reason list
  (`internal/clidoc/reasons.go`) and to the reason-word table in
  `docs/guides/program-results.md` with the same meaning text in both.
  Existing reason words and their meaning text don't change.
- **R12. A workspace can leave the person's configuration alone.** A boolean
  workspace setting in the `[claude]` section, off by default and settable in
  the workspace config or its overlay the way instance trust is, makes every
  leave-alone operation in that workspace leave the person's Claude Code
  configuration unchanged: no marketplace registration or registry update, no
  plugin install or update, no plugin record repair or prune, no install of
  niwa's own plugin, no trust entry added or withdrawn, and no write to the
  person's Claude Code settings. Turning the setting on doesn't undo writes
  niwa made before it was on, because undoing them is itself a write. With
  the setting off, every leave-alone operation writes exactly what it writes
  today.
- **R13. That workspace's Claude Code sessions still get its plugins.** With
  the setting on, every Claude Code worker session niwa launches there gets
  the plugins the workspace declares, and niwa's own plugin, as plugin
  directories: the caller's first, then the declared plugins in the order
  the workspace config lists them, then niwa's own. They're recorded with the
  launch and kept through resume and retask by R3 to R5. niwa takes them from
  copies it keeps itself, made by create and apply as today, never from the
  person's plugin registry, and never fetches one at launch. When the caller
  supplies a plugin with the same name as a declared one, the caller's is
  used and the declared one isn't passed. The instance's own Claude Code
  settings name no plugin or marketplace for Claude Code to install, so
  loading them can't write the person's registry either. A declared plugin,
  or niwa's own, with no copy on disk at launch fails the dispatch before a
  session starts, naming the plugin. Codex workers and review sessions get
  their plugins the way they do today; R13 doesn't apply to them.
- **R14. Conflicting settings are refused.** A workspace config whose merged
  result (workspace config plus overlay) turns on both the leave-alone
  setting and instance trust fails validation, with a
  message naming both settings, because instance trust works only by writing
  the person's configuration.
- **R15. Nothing supplied, nothing changes.** With no environment supplied
  and the setting off, `niwa dispatch`, `niwa resume` and `niwa retask`
  produce the same Claude Code arguments, `--settings` document text,
  launch record, standard output, standard error and exit codes as before
  this feature, measured against the golden files committed before it, which
  this feature leaves unchanged.
- **R16. Older records still work.** A launch record written before this
  feature resumes and retasks as it does today.
- **R17. Review sessions keep today's environment.** Sessions niwa starts to
  review a worker's changes take no supplied environment and no declared
  plugin directories, and their existing refusal of plugin directories
  stays. With the setting on, `niwa watch` still makes no write to the
  person's configuration.

### Non-functional

- **R18. Held by tests.** Golden tests pin R15's outputs. Functional
  scenarios cover a dispatch with an environment, a resume and a retask that
  keep it, a missing directory refused at dispatch and at resume with its
  reason word, and a leave-alone workspace whose Claude Code configuration is
  byte-identical before and after each leave-alone operation.
- **R19. Documented.** A guide page under `docs/guides/` has sections on the
  environment input, what resume and retask keep, the refusals and their
  reason word, and the workspace setting with its conflict with instance
  trust; niwa's contributor guide index links it.

## Acceptance Criteria

- [ ] A dispatch that supplies PATH directories `/a` and `/b` and one plugin
  directory starts a session whose settings document's `env.PATH` begins
  `/a:/b:`, ahead of any entry niwa itself adds, and whose arguments carry
  that plugin directory as a plugin directory flag. Whether its hooks fire is
  Claude Code's part and is checked by the manual probe. (R1, R2)
- [ ] A dispatch with two plugin directories passes them in the order
  supplied, and a supplied PATH directory already on the person's PATH
  appears first and again at its later position. (R2)
- [ ] A dispatch whose environment omits both lists, or gives both empty,
  produces the same arguments, settings document and launch record as a
  dispatch with no environment. (R1, R15)
- [ ] A supplied plugin with the same name as one in the person's registry
  is passed as a plugin directory, and the person's registry file is
  byte-identical after the dispatch. (R2)
- [ ] The PATH directories appear in the settings document's `env` and the
  plugin directories in the arguments, not only in niwa's process
  environment. Survival across a live supervisor respawn is checked by the
  manual probe, not by these tests. (R3)
- [ ] `niwa resume` of a session dispatched with an environment relaunches it
  with the same PATH directories and plugin directories in the same order,
  with no environment input on the resume command line. (R4)
- [ ] `niwa retask` of a session dispatched with an environment delivers the
  task, and the relaunched session carries the same environment. (R5)
- [ ] A resume or retask whose launch record has no environment, but whose
  saved Claude Code options carry a plugin directory or an extra PATH, is
  refused as it is today. A record with an environment whose saved options
  carry one plugin directory more than it recorded is refused too. (R6)
- [ ] A dispatch naming a plugin directory that doesn't exist exits non-zero,
  names the directory, and leaves no new instance, worktree, launch record
  or session behind. The same holds for a missing PATH directory, a path
  that is a file, a dangling symlink, a plugin directory with no named
  manifest, and a directory niwa's user can't read (that last case is
  skipped when the tests run as root). (R7)
- [ ] Removing a recorded plugin directory, or a recorded PATH directory, and
  then running `niwa resume` or `niwa retask` on that session exits non-zero,
  names the directory, and launches nothing. (R8)
- [ ] Each of these environment inputs is refused before anything is
  created, with a message naming the problem: an unreadable file, an empty
  file or empty standard input, invalid JSON, an unknown field, an empty path, a relative path, a path with `:`, a
  path with a control character, a path with a NUL byte, a path repeated in
  one list, and two plugin directories with the same plugin name. (R9)
- [ ] A dispatch that supplies an environment to a Codex worker is refused
  before anything is created; a Codex dispatch with no environment behaves
  as today. (R10)
- [ ] Under `--json`, each refusal in the criteria for R7 to R10 and R13
  prints a `niwa.refusal/v1` document with `reason` `environment-unusable`;
  the word and identical meaning text appear in `internal/clidoc/reasons.go`
  and in `docs/guides/program-results.md`, the existing reason-list and
  guide-page tests pass, and no existing word or meaning text changed. (R11)
- [ ] A workspace config that doesn't set the leave-alone setting runs every
  leave-alone operation as today: the existing tests of plugin install,
  record repair, marketplace reconcile, destroy prune and instance trust pass
  unchanged. (R12)
- [ ] In a workspace with the setting on, the person's user config file,
  `settings.json` and `plugins/` tree (excluding the plugin data directories
  Claude Code itself creates) are byte-identical before and after each
  leave-alone operation. (R12, R18)
- [ ] A workspace applied with instance trust on, then switched to the
  leave-alone setting with trust off and applied again, keeps the earlier
  trust entry in the user config file. (R12)
- [ ] In that workspace, a dispatched Claude Code worker gets every declared
  plugin and niwa's own plugin as plugin directories from niwa's copies, in
  the order caller's, declared in config order, niwa's own; the instance's
  Claude Code settings name no plugin or marketplace to install; and a
  resume keeps them. (R13)
- [ ] In that workspace, removing the copy of a declared plugin after a
  dispatch makes `niwa resume` and `niwa retask` of that session exit
  non-zero with `environment-unusable`, naming the directory. (R8, R13)
- [ ] The leave-alone setting set only in the workspace overlay takes
  effect. (R12)
- [ ] In that workspace, a caller-supplied plugin with a declared plugin's
  name is passed and the declared copy of that name isn't. (R13)
- [ ] In that workspace, a declared plugin with no copy on disk, and a
  missing copy of niwa's own plugin, each make the dispatch exit non-zero
  naming the plugin, and no session starts. (R13)
- [ ] A workspace config that sets both the leave-alone setting and
  `trust_instances` fails validation with a message naming both, and so
  does one that sets the leave-alone setting in the overlay and
  `trust_instances` in the workspace config; either one alone validates.
  (R14)
- [ ] With no environment supplied and the setting off, the golden files for
  dispatch, resume and retask arguments, settings document and launch record
  are unchanged and pass, and the existing functional suite passes
  unchanged. (R15, R18)
- [ ] A launch record fixture in the previous release's format resumes and
  retasks with no new output or refusal. (R16)
- [ ] A review session started by niwa carries no supplied environment and
  no declared plugin directories, with the setting on or off, and a review
  asked to carry a plugin directory is refused as it is today. (R17)
- [ ] The guide page exists with a section for each of the input, resume and
  retask, the refusals and reason word, and the setting with its
  instance-trust conflict, and niwa's contributor guide index links it.
  (R19)

## Out of Scope

- **Producing the tools and plugins.** The program brings directories that
  already hold them; building or installing them (for example with a package
  manager's private home) is the program's business.
- **Keeping an application's environment current.** Updating copies across
  releases, or choosing which versions go together.
- **The consuming program.** Its process, its record of sessions, and how it
  reads the hooks it attaches.
- **Hooks or an MCP server outside a plugin directory.** These requirements
  don't need a direct route; the design may add one without changing them.
- **Sessions niwa doesn't launch.** A session the person starts with Claude
  Code directly gets nothing from this. In a workspace with the setting on,
  such a session doesn't get the workspace's declared plugins either.
- **Commands whose whole job is writing there.** `niwa plugins install`, run
  by the person on purpose, still installs niwa's plugin.
- **Isolating the Claude Code login or the background supervisor.**
  Sessions still run under the person's account and share that supervisor.
- **A live probe under an isolated home directory.** It's a manual
  acceptance check run separately, not part of these requirements' tests;
  R3 states what it confirms.

## Known Limitations

- Claude Code creates an empty plugin data directory under the person's
  `~/.claude/plugins/data/` for each plugin directory it loads. That write is
  Claude Code's, not niwa's, and the leave-alone setting can't prevent it.
- With the setting on, destroying an instance no longer prunes plugin records
  an earlier apply wrote for it, so records from before the setting was on
  stay until the person removes them.
- Directories are checked once, before niwa creates anything. One removed
  after that check and before Claude Code starts isn't caught by niwa.
- A resumed session uses the plugin copies recorded at launch. If an apply
  has since replaced the workspace's copy of a declared plugin and removed
  the old one, the resume is refused under R8 rather than silently switched
  to the new copy.
- A session started with a first-read guard is refused by `niwa resume` and
  `niwa retask` today, because its settings carry hooks the resume check
  doesn't admit (issue #561). Supplying an environment doesn't change that;
  whether the same change settles #561 is the design's call.
- The environment is fixed at dispatch. Changing a running session's tools
  or plugins means a new dispatch.

## Decisions and Trade-offs

- **Hooks and the MCP server ride inside plugin directories.** The
  alternative was a separate dispatch input for hooks and MCP servers.
  Claude Code already loads both from a plugin directory and keeps plugin
  directories across a resume, so one route covers all three needs with one
  thing to record and check.
- **The input is one JSON document, from a file or standard input.** Two
  repeatable flags would also work, but a document lets the refusal rules
  (unknown field, duplicates) apply to one thing and lets a program write it
  once and reuse it.
- **A missing PATH directory is refused too, not only a missing plugin
  directory.** A PATH entry that isn't there makes the session fall back to
  the person's tools without saying so, which is the failure this feature
  exists to remove.
- **Paths must be absolute and are compared as written.** A relative path
  would resolve against whatever directory a later resume runs in, and
  resolving symlinks at dispatch would record something other than what the
  caller named.
- **The caller's plugins win over the workspace's.** The caller is the one
  that knows which copy its binaries match; a workspace default shouldn't
  override it.
- **The setting covers every leave-alone operation, not only dispatch.** Most
  writes to the person's configuration happen at create, apply, reset and
  destroy; a setting that stopped only the dispatch-time ones would leave the
  person's files changing anyway.
- **Turning the setting on doesn't clean up.** Withdrawing earlier trust
  entries or pruning earlier plugin records would write the very files the
  setting promises to leave alone, so the setting means "from now on" and the
  guide says so.
- **The setting and instance trust can't both be on.** Letting one silently
  win would hide a choice the person made; refusing the config names the
  contradiction where it's cheap to fix.
- **One new reason word for all environment refusals.** The message names
  the directory or the problem; a program needs one word to know the
  environment it was launching with couldn't be used, and existing words
  aren't reworded.
