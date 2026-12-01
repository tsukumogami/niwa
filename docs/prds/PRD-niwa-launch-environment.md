---
schema: prd/v1
status: Draft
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
upstream: docs/briefs/BRIEF-niwa-launch-environment.md
---

# PRD: A program chooses the environment of the sessions it launches

## Status

Draft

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
  unused by this worker.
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

### Functional

- **R1. Supply an environment at dispatch.** `niwa dispatch` accepts, as one
  optional input, an ordered list of directories to put first on the
  session's PATH and an ordered list of plugin directories for the session to
  load. Either list may be empty. Hooks and an MCP tool server reach the
  session by being declared inside a supplied plugin directory.
- **R2. The environment holds from the first turn.** A session dispatched
  with an environment finds the supplied directories ahead of every other
  PATH entry, in the order given, and loads every supplied plugin. A supplied
  plugin replaces a same-named plugin from the person's registry for that
  session only. Hooks and MCP servers declared in a supplied plugin are
  active from the session's first prompt.
- **R3. The environment survives Claude Code's own resume.** The
  environment is carried in values Claude Code saves with the job, so a
  session the background supervisor brings back (a respawn, or a supervisor
  restart followed by an attach) still has it.
- **R4. `niwa resume` restores it.** niwa records the environment with the
  launch. `niwa resume` relaunches the session with the recorded PATH
  directories and plugin directories, in the recorded order, without the
  caller restating them.
- **R5. `niwa retask` keeps it.** `niwa retask` accepts a session launched
  with an environment and hands it the next task with the environment
  intact.
- **R6. The checks stay as strict as they are.** The checks `niwa resume`
  and `niwa retask` run on a recorded launch keep refusing anything they
  refuse today. A launch record that carries an environment admits exactly
  that environment and nothing more; a record without one admits none.
- **R7. Refuse a missing directory at dispatch.** When a supplied plugin
  directory or PATH directory doesn't exist or isn't a directory, `niwa
  dispatch` refuses before creating any instance, worktree, launch record or
  session. The message names the directory, and the exit is non-zero.
- **R8. Refuse a missing directory at resume and retask.** When a directory
  recorded in the environment no longer exists, `niwa resume` and `niwa
  retask` refuse before launching anything, naming the directory.
- **R9. Refuse malformed input.** An environment input that can't be read,
  doesn't parse, names an unknown field, holds a relative path, or holds a
  path containing the PATH list separator (`:`), a control character or a NUL
  byte is refused before anything is created, naming what's wrong.
- **R10. Refuse an agent that can't carry it.** A dispatch that supplies an
  environment for an agent that has no way to carry PATH and plugin
  directories across its own resume (today, every agent but Claude Code) is
  refused before anything is created.
- **R11. A reason a program can match on.** Under `--json`, every refusal in
  R7 through R10, and the missing declared plugin in R13, is a
  `niwa.refusal/v1` document carrying a reason word that is new to this
  feature and documented in the program-results guide's reason-word table
  with the same meaning text as the code's reason list. Existing reason words
  and their wording don't change.
- **R12. A workspace can leave the person's configuration alone.** A
  workspace setting, off by default, makes every niwa operation in that
  workspace (create, apply, reset, destroy, dispatch, resume, retask, watch,
  and the session-start provisioner) leave the person's Claude Code
  configuration unchanged: no marketplace registration or registry update,
  no plugin install or update, no plugin record repair or prune, no install
  of niwa's own plugin, no trust entry added or withdrawn, and no write to
  the person's Claude Code settings. Turning the setting on doesn't undo
  writes niwa made before it was on, because undoing them is itself a write.
- **R13. That workspace's sessions still get its plugins.** With the setting
  on, the plugins the workspace declares, and niwa's own plugin, are supplied
  to each session niwa launches there as plugin directories, the same way R1
  supplies a program's, and are kept through resume and retask by R3 to R5.
  niwa takes them from copies it keeps itself, never from the person's plugin
  registry. The instance's own Claude Code settings don't ask Claude Code to
  fetch or install those plugins, so loading them can't write the person's
  registry either. A declared plugin niwa can't provide as a local directory
  fails the launch, naming the plugin, instead of starting a session without
  it.
- **R14. Conflicting settings are refused.** A workspace config that turns on
  both the leave-alone setting and instance trust is refused as invalid,
  naming both settings, because instance trust works only by writing the
  person's configuration.
- **R15. Nothing supplied, nothing changes.** With no environment supplied
  and the setting off, `niwa dispatch`, `niwa resume` and `niwa retask`
  produce byte-identical Claude Code arguments, `--settings` document text,
  launch record, standard output, standard error and exit codes to the
  release before this feature.
- **R16. Older records still work.** A launch record written before this
  feature resumes and retasks as it does today.
- **R17. Review sessions keep today's environment.** Sessions niwa starts to
  review a worker's changes take no supplied environment, and their existing
  refusal of plugin directories stays.

### Non-functional

- **R18. Held by tests.** Golden tests pin R15's byte-identical outputs.
  Functional scenarios cover a dispatch with an environment, a resume and a
  retask that keep it, a missing directory refused at dispatch and at resume
  with its reason word, and a leave-alone workspace whose Claude Code
  configuration files are byte-identical before and after create, dispatch,
  resume, apply, reset and destroy.
- **R19. Documented.** A guide page under `docs/guides/` explains the
  environment input, what resume and retask keep, the refusals and their
  reason word, and the workspace setting with its conflict with instance
  trust; niwa's contributor guide index points at it.

## Acceptance Criteria

- [ ] A dispatch that supplies two PATH directories and one plugin directory
  starts a session whose argument list and settings document put those PATH
  directories first, in order, and load that plugin. (R1, R2)
- [ ] A supplied plugin named like a plugin in the person's registry is the
  one the session loads, and the person's registry is unchanged. (R2)
- [ ] The settings document and arguments niwa passes carry the PATH
  directories and plugin directories in the values Claude Code saves for a
  background job (the settings document's `env` and the plugin directory
  flags), not only in niwa's process environment. (R3)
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
  or session behind. The same holds for a missing PATH directory and for a
  path that is a file. (R7)
- [ ] Removing a recorded plugin directory and then running `niwa resume` or
  `niwa retask` on that session exits non-zero, names the directory, and
  launches nothing. (R8)
- [ ] An environment input that is unreadable, not valid, holds an unknown
  field, holds a relative path, or holds a path with `:`, a control
  character or a NUL byte is refused before anything is created, with a
  message naming the problem. (R9)
- [ ] A dispatch that supplies an environment to a Codex worker is refused
  before anything is created. (R10)
- [ ] Under `--json`, each refusal above prints a `niwa.refusal/v1` document
  whose reason word appears in the code's reason list and in the
  program-results guide's table with identical meaning text, and the guide's
  page test passes. (R11)
- [ ] In a workspace with the leave-alone setting on, the person's Claude
  Code user config file, `~/.claude/settings.json` and `~/.claude/plugins/`
  (excluding plugin data directories Claude Code itself creates) are
  byte-identical before and after `niwa create`, `niwa apply`,
  `niwa dispatch`, `niwa resume`, `niwa retask`, `niwa reset` and
  `niwa destroy`. (R12)
- [ ] In that workspace, a dispatched session loads every plugin the
  workspace declares and niwa's own plugin from niwa's own copies, the
  instance's Claude Code settings name no plugin or marketplace for Claude
  Code to install, and a resume keeps the plugins. (R13)
- [ ] In that workspace, a declared plugin niwa has no local copy of makes
  the dispatch exit non-zero naming the plugin, and no session starts. (R13)
- [ ] A workspace config that sets both the leave-alone setting and instance
  trust fails config validation with a message naming both. (R14)
- [ ] With no environment supplied and the setting off, golden tests show
  the Claude Code arguments, settings document text and launch record are
  byte-identical to the previous release's for dispatch, resume and retask,
  and the existing functional suite passes unchanged. (R15, R18)
- [ ] A launch record written by the previous release resumes and retasks
  with no new output or refusal. (R16)
- [ ] A review session started by niwa carries no supplied environment, and
  a review asked to carry a plugin directory is refused as it is today.
  (R17)
- [ ] The guide page exists, covers the input, resume and retask, the
  refusals and reason word, and the setting with its instance-trust
  conflict, and niwa's contributor guide index links it. (R19)

## Out of Scope

- **Producing the tools and plugins.** The program brings directories that
  already hold them; building or installing them (for example with a package
  manager's private home) is the program's business.
- **Keeping an application's environment current.** Updating copies across
  releases, or choosing which versions go together.
- **The consuming program.** Its process, its record of sessions, and how it
  reads the hooks it attaches.
- **Hooks or an MCP server outside a plugin directory.** Accepting them
  directly as dispatch input is left to the design to weigh; these
  requirements need only the plugin route.
- **Sessions niwa doesn't launch.** A session the person starts with Claude
  Code directly gets nothing from this. In a workspace with the setting on,
  such a session doesn't get the workspace's declared plugins either.
- **Commands whose whole job is writing there.** `niwa plugins install`, run
  by the person on purpose, still installs niwa's plugin.
- **Isolating the Claude Code login or the background supervisor.**
  Sessions still run under the person's account and share that supervisor.
- **A live probe under an isolated home directory.** It's a manual
  acceptance check run separately, not part of these requirements' tests.

## Known Limitations

- Claude Code creates an empty plugin data directory under the person's
  `~/.claude/plugins/data/` for each plugin directory it loads. That write is
  Claude Code's, not niwa's, and the leave-alone setting can't prevent it.
- With the setting on, destroying an instance no longer prunes plugin records
  an earlier apply wrote for it, so records from before the setting was on
  stay until the person removes them.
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
  thing to record and check. A direct route stays open for the design.
- **A missing PATH directory is refused too, not only a missing plugin
  directory.** A PATH entry that isn't there makes the session fall back to
  the person's tools without saying so, which is the failure this feature
  exists to remove.
- **Paths must be absolute.** A relative path would resolve against whatever
  directory a later resume runs in, so the recorded environment could mean
  something different on resume than at dispatch.
- **The setting covers every operation in the workspace, not only
  dispatch.** Most writes to the person's configuration happen at create,
  apply, reset and destroy; a setting that stopped only the dispatch-time
  ones would leave the person's files changing anyway.
- **Turning the setting on doesn't clean up.** Withdrawing earlier trust
  entries or pruning earlier plugin records would write the very files the
  setting promises to leave alone, so the setting means "from now on" and the
  guide says so.
- **The setting and instance trust can't both be on.** Letting one silently
  win would hide a choice the person made; refusing the config names the
  contradiction where it's cheap to fix.
- **One new reason word for all environment refusals.** The message names
  the directory or the problem; a program needs one word to know the
  environment it supplied was refused, and existing words aren't reworded.
