---
schema: design/v1
status: Current
problem: |
  niwa launches Claude Code workers with the person's own PATH and plugin
  registry, and nothing in the dispatch, launch record, resume or retask path
  can carry a caller's PATH directories or plugin directories, so a program
  can't give a worker its own tools and hooks in a form that survives Claude
  Code's supervisor resume. Separately, create, apply, reset, destroy,
  dispatch and watch write the person's Claude Code configuration in six
  places, and no workspace setting can turn those writes off.
decision: |
  `niwa dispatch --environment <file|->` takes one JSON document with `path`
  and `plugin_dirs`, checked in full before anything is created and refused
  with the reason word `environment-unusable`. The PATH directories go ahead
  of niwa's PATH in both the worker's process environment and its settings
  document's `env`, and the plugin directories become `--plugin-dir` flags,
  for Claude Code only. A new optional launch-record field keeps the lists
  and the base PATH; resume replays them and admits exactly them, retask
  compares saved `--plugin-dir` values with them, and both check the
  directories again first. A `[claude] leave_user_config` setting stops the
  six writers through one predicate, leaves plugin names out of the instance
  settings, and supplies declared plugins and niwa's own as plugin
  directories from copies apply resolves into the instance.
rationale: |
  The settings document and `--plugin-dir` are the only two things Claude
  Code's supervisor keeps across a respawn, so they're the only carriers that
  survive. One document and one resolver put every refusal before creation
  and under one word. An optional record field, following the dispatch
  profile precedent, keeps a launch with nothing supplied and every older
  record byte-identical, and an exact match keeps resume as strict as it is.
  One predicate read at each writer's existing seam is shorter than blanking
  the developer home, which would also stop reads, and a functional test over
  the person's files proves the set of writers complete. Resolving declared
  plugins at apply keeps dispatch off the network.
upstream: docs/prds/PRD-niwa-launch-environment.md
decision_provenance: inline-resolved
---

# DESIGN: niwa launch environment

## Status

Current

## Context and Problem Statement

A dispatched Claude Code worker gets its environment from two places today.
Its process environment is niwa's own, shaped by `applyLaunchEnv`
(`internal/cli/dispatch_env.go`), and its settings document is the
`launchSettings` map built in `internal/cli/dispatch.go`, rendered to JSON and
passed as `--settings`. Neither carries anything a caller chose about PATH or
plugins: the worker finds the person's binaries first and loads the person's
installed plugins.

The obvious caller-side fix, exporting PATH before running `niwa dispatch`,
fails in a specific way. Claude Code 2.1.332 saves a background job's
settings document and its `--plugin-dir` flags with the job, and reuses them
when its supervisor respawns or re-attaches the session, but it gives the
resumed process the supervisor's own PATH. So the requirements ask for the
environment to ride in exactly the two places that survive: the settings
document's `env.PATH` and `--plugin-dir` flags (PRD R2, R3). Hooks and an MCP
server come with it for free, because a plugin directory can declare both.

That creates three technical problems.

**Getting the values onto the command line.** `agentplan.LaunchFlags` has no
plugin-directory spelling, and `buildLaunchArgs`
(`internal/cli/dispatch_launcher.go`) has no source for one. The settings
document's `env` holds only values niwa itself sets or a workspace's
`[session.dispatch_env]` passes. Codex has no settings flag at all, so it
can't carry a PATH across its own resume; the requirements ask that a Codex
dispatch with an environment be refused, as `--first-read` already is for an
agent that can't enforce it (R10).

**Keeping the values after the launch.** niwa's own resume rebuilds the
command line from the launch record (`reentryResumeArgs`,
`internal/cli/dispatch_reentry.go`), which has no plugin-directory source.
Its record check (`validateLaunchRecord` to `checkResumeSettings` to
`checkResumeEnv` in `internal/cli/resume.go`) refuses a settings-document
PATH that niwa didn't set, and retask's `savedOptionsDrift`
(`internal/cli/retask.go`) refuses any saved `--plugin-dir`. The requirements
ask that resume and retask keep a recorded environment, admit exactly that
environment and nothing more, and refuse, before launching, a recorded
directory that has gone (R4 to R6, R8). A launch record written before this
feature must still resume (R16), and a launch with nothing supplied must
produce byte-identical arguments, settings document and record (R15), which
the golden fixtures under `internal/cli/testdata/dispatch_profile/` pin.

**Refusing early, in a form a program can match.** A missing or unreadable
directory, a plugin directory with no named manifest, malformed input
(relative or empty paths, `:`, control characters, NUL, duplicates, two
plugins of one name) and an agent that can't carry the environment must all
be refused before dispatch creates an instance, worktree, record or session
(R7, R9, R10). Under `--json` every such refusal is a `niwa.refusal/v1`
document with one new reason word, `environment-unusable`, added to
`internal/clidoc/reasons.go` and to the reason-word table in
`docs/guides/program-results.md` (R11).

The second half is the person's configuration. niwa writes it in six places:
the plugin prewarm (`claude plugin marketplace add`, `install` and `update`
at local scope, `internal/cli/dispatch_plugins.go`), the install of niwa's own
plugin (`internal/plugin/installer.go`, called from the apply pipeline and,
for a legacy config repo, from `niwa init` in `internal/cli/init.go`), the
dangling-record heal and the
known-marketplaces reconcile in the apply pipeline
(`internal/workspace/apply.go`), the record prune at destroy
(`internal/workspace/destroy.go`), and the trust grants and withdrawals in
`~/.claude.json` (`internal/workspace/claude_trust.go`, plus the review-trust
seed in `internal/cli/watch.go`). Only some have an opt-out today, and none
at workspace level. The requirements ask for one workspace setting, off by
default, under which none of these run in any of init, create, apply, reset,
destroy, dispatch, resume, retask, watch or the session-start provisioner
(R12; init installs niwa's plugin before it fetches the overlay, so it reads
the setting from `workspace.toml` alone), while the workspace's declared plugins and niwa's own reach each
Claude Code worker as plugin directories from copies niwa keeps itself,
after the caller's, with the caller's winning a name clash, and a missing
copy failing the dispatch (R13). The setting conflicts with
`[claude] trust_instances`, which works only by writing the person's
configuration, so a merged config that turns on both is invalid (R14).
Review sessions keep today's environment and their refusal of
`--plugin-dir` (R17).

## Decision Drivers

- **Survive the supervisor's resume.** Only the settings document and the
  `--plugin-dir` flags come back after a respawn; anything carried only in
  niwa's process environment is lost (R3).
- **Byte-identical when nothing is supplied.** No new key, flag, record field
  or output line appears unless a caller supplied an environment or the
  workspace turned the setting on; the existing golden fixtures stay
  unchanged (R15, R16).
- **Resume and retask stay as strict as today.** Admitting a recorded
  environment can't widen what an unrecorded launch admits (R6).
- **Refuse before creating anything.** Every check on the caller's input
  runs before reap, admission and provisioning, next to the `--first-read`
  check that already sits there (R7, R9, R10).
- **One place decides the leave-alone question.** Six writers across three
  packages must agree; a gate threaded separately into each risks one being
  missed, which a byte-identity test over the person's files would catch only
  after the fact (R12, R18).
- **No network or registry read at launch.** Declared plugins come from
  niwa's own copies, made by create and apply as today (R13).
- **Follow existing precedents.** `DispatchProfile` for an `omitempty`
  launch-record field, `trust_instances` for a `[claude]` boolean with an
  overlay counterpart, `resolveFirstRead` for an agent capability refusal,
  `refusalReasoner` for a typed refusal word.
- **Small public surface.** One dispatch flag, one config key, one reason
  word, documented in one guide page (R19).

## Considered Options

### Decision 1: How the environment reaches the worker

Resolved inline.

Claude Code 2.1.332 keeps a background job's settings document and its
`--plugin-dir` flags across a supervisor respawn, and gives the respawned
process the supervisor's PATH rather than the launching shell's. Whatever
carries the caller's PATH has to live in the settings document, and whatever
carries plugins has to be a `--plugin-dir` flag. Codex has no settings flag,
so it has nowhere to keep a PATH across its own resume.

Key assumptions:
- Claude Code applies the settings document's `env.PATH` to the session's
  tool shells from the first turn. This was measured on 2.1.332, and the
  manual probe confirms it again on the version the probe runs.
- A plugin directory can declare hooks and an MCP server, which Claude Code
  loads from `--plugin-dir` the same way it loads an installed plugin's.

#### Chosen: PATH in both environments, plugins as flags, one capability row

The composed PATH is the supplied directories joined by `:`, then `:`, then
the PATH niwa would have passed anyway. It goes into the worker's process
environment and into the settings document's `env` object. It's the
worker's PATH only: niwa's own helper commands, such as git and the lookup of
the agent binary, keep the PATH niwa started with, so a caller's directory
can't stand in for a binary inside niwa itself. A new
`LaunchFlags.PluginDir` spelling gives Claude Code's `--plugin-dir`, emitted
once per directory after `--settings`. A new `agentplan` capability,
`DispatchLaunchEnvironment`, is implemented for Claude Code and not for
Codex, and one `agentplan.Lookup` decides whether an agent can carry an
environment, the same way `DispatchFirstReadGuard` decides `--first-read`.

#### Alternatives Considered

- **PATH in the process environment only.** That's exactly what a supervisor
  respawn loses, so it fails the problem this feature exists for.
- **PATH in the settings document only.** It's right after a resume, but niwa's
  own work before the session starts and the first spawn would read a
  different PATH. Setting both costs nothing.
- **A wrapper script that sets PATH and execs `claude`.** Claude Code's
  supervisor relaunches `claude` itself, not the wrapper, so the wrapper's
  PATH is gone after the first respawn.
- **A separate hooks and MCP input written into the settings document.** It
  would widen what resume has to admit (hooks are refused today, see issue
  #561) and gives nothing a plugin directory doesn't.

### Decision 2: The dispatch input and where it's checked

Resolved inline.

A program needs one way to hand niwa a list of PATH directories and a list
of plugin directories. Every malformed or unusable value has to be refused
before dispatch creates anything, and every refusal has to carry one word a
program can match.

Key assumptions:
- A plugin's name is the `name` in its `.claude-plugin/plugin.json`, which is
  what Claude Code reads.

#### Chosen: `--environment <file|->`, one JSON document, one resolver

`niwa dispatch --environment <file>` reads a JSON object from the file, or
from standard input when the value is `-`. The object holds `path` and
`plugin_dirs`, both lists of strings, and the decoder refuses any other
field. One function, `resolveLaunchEnvironment`, reads and checks it in a
fixed order, and dispatch calls it right next to `resolveFirstRead`, before
reap, admission and provisioning. The checks, in order: the read itself
(capped at 64 KiB); the decode; the agent's capability; each path's shape
(absolute, not empty, no `:`, no NUL, no character in U+0001 to U+001F,
U+007F or U+0080 to U+009F); duplicates within each list; the filesystem (`os.Stat`, which
follows symlinks, must report a directory that isn't writable by everyone,
and the directory must open and list); each plugin directory's `.claude-plugin/plugin.json` must exist and
name the plugin; and no two plugin directories may share a name. Each
failure is a typed error whose `refusalReasoner` method returns
`environment-unusable`, so the existing `--json` refusal path renders it
with no change.

#### Alternatives Considered

- **Repeatable `--path-dir` and `--plugin-dir` flags.** There's no place to
  put the unknown-field and empty-input rules, and a program passing many
  directories gets a long argument list.
- **An inline JSON value on the flag.** Every caller has to quote it. A file
  or `-` covers both the one-off and the piped case.
- **Resolving symlinks and recording the resolved path.** It records
  something the caller didn't name, and resume's check compares strings.

### Decision 3: Recording, replay, and the resume and retask checks

Resolved inline.

niwa resume rebuilds the command line from the launch record, and both
resume and retask refuse anything the record doesn't explain. The recorded
environment has to come back on resume, has to be admitted by both checks,
and mustn't widen what a record without one admits.

Key assumptions:
- Claude Code saves `--plugin-dir` in a job's options in the order given, as
  it does `--settings`.

#### Chosen: one optional record field, replayed and checked as strings

`LaunchRecord` gets an `omitempty` pointer field, `Environment`, holding
`path_dirs`, `base_path` and `plugin_dirs`. It lists every PATH directory and
every plugin directory niwa passed: the caller's and, when the workspace's
leave-alone setting is on, the declared plugins' and niwa's own.
`base_path` is the PATH niwa would have passed without them. Resume appends
one `--plugin-dir` per recorded plugin directory after `--settings`. PATH is
recorded in both the record's `Env` (the process environment a resume
restores) and its settings document, and one rule admits it in each: the
value must equal `path_dirs` joined by `:`, then `:`, then `base_path`,
exactly. A record without `path_dirs` admits PATH only as it does today.
Retask's `savedOptionsDrift` reads saved `--plugin-dir` values in order and
refuses unless they equal the recorded list. Before either restores or
wakes a worker, each recorded directory is checked again as at dispatch,
including the plugin-name uniqueness check, which reads the names from the
manifests again since the record holds only paths. One that fails is
refused with `environment-unusable`.

#### Alternatives Considered

- **Reading the plugin list back from Claude Code's saved options on
  resume.** It trusts exactly what the check exists to verify.
- **Resolving declared plugins again at resume.** It could switch copies
  without anyone noticing, against the requirement that a recorded directory
  that has gone refuses.
- **Admitting any PATH when the record has an environment.** It widens what
  resume admits beyond what the requirements allow.
- **Admitting the recorded prefix followed by any tail.** It's shorter, but a
  record could then carry any tail, which a record without an environment
  can't.
- **Settling issue #561 (first-read hooks refused by resume) in the same
  change.** It's a separate widening of the settings check and stays a known
  limitation.

### Decision 4: Declaring and enforcing the leave-alone setting

Resolved inline.

Six code paths write the person's Claude Code configuration, in three
packages. A workspace needs one boolean that stops all of them, set either in
the workspace config or in its overlay, and refused when it's combined with
`trust_instances`.

Key assumptions:
- The six writers the requirements research found are the complete set. The
  functional test that compares the person's files byte for byte across
  every leave-alone operation catches one that was missed. Three writes stay
  outside the setting on purpose: `niwa plugins install`
  (`internal/cli/plugins.go`), whose whole job is installing niwa's plugin;
  the `claude rm` that removing a dispatched session's instance runs
  (`internal/cli/destroy_session.go`), which deletes session state under
  `~/.claude/jobs/`, not configuration; and destroy's record prune for an
  instance whose state can't be read when `workspace.toml` can't say the
  setting is on either (`internal/workspace/destroy.go`). Destroy reads the
  setting from the instance state, and from `workspace.toml` when the state
  can't be read; with it on there, the prune is skipped and a warning says the
  records can be removed by hand.
- The instance settings' `enabledPlugins` and `extraKnownMarketplaces` are what
  make Claude Code install declared plugins into the person's registry.

#### Chosen: `[claude] leave_user_config`, one predicate at each writer's seam

`[claude] leave_user_config` is a `*bool` beside `trust_instances`. Its overlay
counterpart merges the same way, so a value in the workspace config wins over
the overlay's. The merged-config validation refuses a config where both are
true, with `config-invalid`. A method on the workspace config,
`LeavesUserConfig()`, answers the question, and each writer reads it at its
existing seam. Apply records the answer in the instance state, so destroy and
watch can read it without loading the config.

#### Alternatives Considered

- **Blanking `Applier.DeveloperHome` under the setting.** It's shorter, but it
  also stops plugin-skill delivery and the MCP-name read, neither of which
  writes the person's config.
- **A per-person global setting.** The requirements ask for a workspace
  choice. A global one can follow later and read the same predicate.
- **Letting the setting quietly win over `trust_instances`.** It hides a
  choice the person wrote down.

### Decision 5: Supplying declared plugins and niwa's own

Resolved inline.

Under the setting, the workspace's declared plugins and niwa's own plugin
can't come from the person's registry. They have to reach each Claude Code
worker as plugin directories from copies niwa keeps, without a network read
at launch.

Key assumptions:
- The tree root `ResolvePluginTrees` returns for a plugin is the directory
  `--plugin-dir` expects, the one holding `.claude-plugin/plugin.json`.
- A plugin `ResolvePluginTrees` reports as missing (an unsupported source, or
  a marketplace that couldn't be fetched) fails the dispatch, naming it.

#### Chosen: resolve at apply, record in the instance, merge at dispatch

Under the setting, apply resolves the declared plugins' trees with
`ResolvePluginTrees`, as it already does for skill delivery, and puts niwa's
own plugin in the instance with `ensureNiwaPluginTree`. It writes the ordered
result, each entry's name and root plus the names that didn't resolve, to
`.niwa/launch-plugins.json` in the instance. Dispatch reads that file after
provisioning, appends the declared plugins after the caller's in config
order, drops any whose name the caller already supplied, adds niwa's own
last (dropped the same way), and checks each directory. A missing directory
or an unresolved plugin fails the dispatch through the rollback that already
removes the instance on a failed launch.

#### Alternatives Considered

- **Calling `ResolvePluginTrees` at dispatch.** It may fetch a github
  marketplace, which is a network read at launch.
- **Reading installed plugin paths from the person's registry.** The setting
  exists so that niwa doesn't depend on it.
- **Keeping declared plugins in a second record list apart from the
  caller's.** Resume would check two lists and nothing reads them
  separately.

### Decision 6: Where the resolved plugin list lives

Resolved inline.

Decision 5 needs apply to hand dispatch a list. The instance state file and a
file of its own were both open.

#### Chosen: a file of its own under the instance's `.niwa/`

`.niwa/launch-plugins.json` carries a schema line and is written atomically by
apply only when the setting is on, and removed by apply when it's off. It
gets the launch record's protections: written at 0600, checked for owner and
mode on read, every root required, as written, to sit under the instance
root (a link there may point into niwa's own store under `~/.niwa`, so that
check doesn't resolve links) or in the workspace root's managed copy of one
of the instance's repos (exactly `.niwa/marketplaces/<repo>/current` or
below, clean as written, and with links resolved inside that repo's own
`checkouts`), and each root's manifest required to name the plugin the file
says it is.
Every copy already lives in one of the two: niwa's own at
`.niwa/plugin/niwa` and a github marketplace's under the instance's
`.niwa/`, and a `repo:` marketplace in the workspace root's managed copy of
that repo, which every instance shares, or in the instance's own clone when
the managed copy isn't checked out or the instance's parent isn't a
workspace root. Dispatch decides whether to
read the file from the effective config's leave-alone answer, not from
whether the file exists, so a file left by an earlier apply is never read
with the setting off, and a missing file with the setting on fails the
dispatch. The one exception is an instance state file that can't be read,
where the recorded answer is unknown: a file that is there then counts as
the setting being on, since apply writes it only under the setting. A file of its own keeps `InstanceState`'s shape stable for older
binaries, and dispatch reads one small document.

#### Alternatives Considered

- **A field in `InstanceState`.** It mixes a per-apply resolution result into
  a file whose fields are mostly set once at init.

## Decision Outcome

The caller hands `niwa dispatch` one JSON document. Dispatch checks
everything in it before creating anything, refuses with
`environment-unusable` when something doesn't hold, and otherwise carries
the PATH in the two environments a Claude Code worker reads and the plugins
as `--plugin-dir` flags. The launch record keeps the lists, and resume and
retask replay and admit exactly those lists and nothing else, checking the
directories again first. A launch with nothing supplied doesn't touch any of
this, so its arguments, settings document and record stay byte-identical,
and a record written before the field existed reads as one with no
environment.

The leave-alone setting sits on the same mechanism. Turned on, it stops the
six writers through one predicate, keeps the instance settings from naming
plugins, and replaces what the person's registry used to supply with plugin
directories niwa resolved at apply. Those directories join the caller's in
the same record field, so resume and retask need no separate path for them.
The two halves meet only there: a caller's environment works the same with
the setting on or off, and the setting works with no caller environment at
all.

## Solution Architecture

### Overview

The feature adds one input, one record field, one config key, one instance
file, one capability row and one reason word. Everything else is a change at
an existing seam: the dispatch command's pre-create checks, the launch
argument builder, the launch environment shaper, the resume record check,
retask's options check, and the six writers of the person's configuration.

### Components

- **`internal/cli/dispatch_environment.go` (new).** `resolveLaunchEnvironment`
  reads and checks the `--environment` document and returns a
  `launchEnvironment{PathDirs, PluginDirs []string; PluginNames []string}`.
  `checkEnvironmentDirs` is shared with resume and retask.
  `errEnvironmentUnusable` is the typed error whose `RefusalReason()` returns
  `environment-unusable`.
- **`internal/cli/dispatch.go`.** Registers `--environment`. Calls
  `resolveLaunchEnvironment` beside `resolveFirstRead`, in the checks that
  run before reap. `niwa watch` launches review sessions without this flag
  and has no way to take one, so a review session never carries a caller's
  environment.
  After provisioning, under the setting, merges the instance's declared
  plugin list in with `mergeDeclaredPlugins`. Passes the result to the
  launch environment shaper and the argument builder, and puts it on the
  launch record.
- **`internal/cli/dispatch_env.go`.** `launchEnvShape` gets a `PathPrefix
  []string` field. When it's non-empty, `shapeLaunchEnv` sets PATH to the
  prefix joined by `:`, then `:`, then the base PATH, in both the process
  environment and the settings env. When it's empty, nothing changes.
- **`internal/agentplan`.** `LaunchFlags.PluginDir` holds `--plugin-dir` for
  Claude Code and stays empty for Codex. `DispatchLaunchEnvironment` is a new
  capability, `StateImplemented` for Claude Code and refused for Codex with a
  reason the refusal prints.
- **`internal/cli/dispatch_launcher.go`.** `pluginDirArgs` builds a
  `PluginDir, dir` pair per directory, and dispatch and resume append them
  after `--settings` when the spelling exists.
- **`internal/workspace/launch_store.go`.** A new `LaunchRecord` field,
  `Environment`, a pointer to `LaunchEnvironment` serialized as
  `environment` with `omitempty`. `LaunchEnvironment` holds `PathDirs`
  (`path_dirs`), `BasePath` (`base_path`) and `PluginDirs` (`plugin_dirs`),
  each `omitempty`.
- **`internal/cli/dispatch_reentry.go` and `internal/cli/resume.go`.**
  `reentryResumeArgs` appends the recorded plugin directories.
  `validateLaunchRecord` checks the shape of every recorded entry
  (`checkRecordedLaunchEnvironment`, the dispatch entry rules plus no
  repeats), and passes the recorded PATH directories to
  `checkResumeEnv`, whose PATH case admits the composed value, and
  `resolveWorkerAt`, which resume and retask share, calls
  `checkRecordedEnvironmentDirs` before anything is restored or stopped.
- **`internal/cli/retask.go`.** `savedOptionsDrift` collects `--plugin-dir`
  values in order and compares them with the record, before the stop and
  again after the wake.
- **`internal/clidoc/reasons.go`.** `ReasonEnvironmentUnusable =
  "environment-unusable"` and its table row.
- **`internal/config`.** `ClaudeConfig.LeaveUserConfig *bool`, its overlay
  counterpart and merge rule, `(*WorkspaceConfig).LeavesUserConfig() bool`,
  and the merged-config conflict check with `trust_instances`.
- **`internal/workspace`.** `InstanceState.LeaveUserConfig bool
  \`json:"leave_user_config,omitempty"\``, written by apply. The apply
  pipeline skips the prewarm, the install of niwa's own plugin, the heal,
  the reconcile and the trust grant and withdrawal when the effective config
  says so. `buildSettingsDoc` leaves out `enabledPlugins` and
  `extraKnownMarketplaces`. Destroy skips `prunePluginRecords` when the state
  says so. A new `writeLaunchPlugins` writes `.niwa/launch-plugins.json`.
- **`internal/cli/watch.go`.** Skips `seedReviewTrust` when the instance
  state says so. Containment's refusal of `--plugin-dir` stays.
- **`docs/guides/`.** The new reason word joins the table in
  `program-results.md`, and one guide page describes `--environment` and the
  setting.

### Key Interfaces

The input document:

```json
{
  "path": ["/opt/tools/bin"],
  "plugin_dirs": ["/opt/tools/plugin"]
}
```

Both fields are optional, and both lists empty means no environment. An empty
document, a document that isn't an object, an unknown field, or a value of
the wrong type is refused.

The workspace key:

```toml
[claude]
leave_user_config = true
```

The instance file, written only under the setting:

```json
{
  "schema": "niwa.launch-plugins/v1",
  "plugins": [
    {"name": "shirabe", "root": "/.../instance/.niwa/plugins/shirabe"},
    {"name": "niwa", "root": "/.../instance/.niwa/plugin/niwa"}
  ],
  "unresolved": []
}
```

The launch record field, present only when niwa passed an environment:

```json
"environment": {
  "path_dirs": ["/opt/tools/bin"],
  "base_path": "/usr/local/bin:/usr/bin:/bin",
  "plugin_dirs": ["/opt/tools/plugin", "/.../shirabe", "/.../niwa"]
}
```

The refusal, under `--json`: a `niwa.refusal/v1` document with reason
`environment-unusable`, and a message naming the field, the entry and what was
wrong with it, never the file's whole content. Any value the message quotes
is escaped and cut to a fixed length, since a rejected value is the text most
likely to hold control characters. A path keeps its end, where its own name
is; a decode error keeps its start, where its cause is.

### Data Flow

At dispatch: flag parse, then `resolveLaunchEnvironment` (refuse, or a
`launchEnvironment`), then reap, admission and provisioning as today. Apply,
under the setting, writes `.niwa/launch-plugins.json`. After provisioning,
when the effective config says to leave the person's configuration alone,
`mergeDeclaredPlugins` reads it for a Claude Code worker that isn't a review
session, refusing through the rollback when an entry is unresolved or a
directory is gone. Then `shapeLaunchEnv` composes PATH, `pluginDirArgs`
builds the plugin flags, the launch record is written with `Environment`, and the
worker starts.

At resume: read the record, `validateLaunchRecord` (which now checks the
recorded entries' shape and admits the composed PATH), `checkRecordedEnvironmentDirs` on the recorded directories,
then `reentryResumeArgs` rebuilds the arguments with `--settings` and each
`--plugin-dir`, and the restore runs.

At retask: read the record, `checkRecordedEnvironmentDirs` runs, then
`savedOptionsDrift` compares the saved `--plugin-dir` values in order, then
the stop and the wake, and `savedOptionsDrift` runs once more on what the wake
saved.

## Implementation Approach

### Phase 1: Leave-alone setting

The config key, its overlay rule and its conflict check, then the predicate
at each writer, the instance-state field, and the instance settings without
plugin names. It stands alone: with the setting on and nothing else built,
the person's files stay untouched and declared plugins simply aren't
available yet.

Deliverables:
- `internal/config`: the key, the overlay merge, `LeavesUserConfig`, the
  validation.
- `internal/workspace`: the apply-pipeline gates (both
  `PrewarmDeclaredPlugins` call sites, which every dispatch's provisioning
  passes through, the install of niwa's own plugin, the heal, the reconcile,
  and the trust grant and withdrawal), `buildSettingsDoc`, the destroy gate,
  the state field.
- `internal/cli/watch.go`: the review-trust gate.
- Tests, including a fake-HOME test that compares the person's config files
  byte for byte across create, apply, reset, destroy and watch.

### Phase 2: Caller environment at dispatch

The input, its checks, the capability row, the reason word, the PATH
composition, the flag spelling and the record field. Depends on nothing in
Phase 1. It ships together with Phase 3, in one change: on its own it would
write records that resume refuses.

Deliverables:
- `internal/cli/dispatch_environment.go` and its tests.
- `internal/agentplan`: `PluginDir` and `DispatchLaunchEnvironment`.
- `internal/cli/dispatch.go`, `dispatch_env.go`, `dispatch_launcher.go`.
- `internal/workspace/launch_store.go`: `Environment`.
- `internal/clidoc/reasons.go` and the reason table in
  `docs/guides/program-results.md`.
- Golden-fixture tests confirming no change with nothing supplied.

### Phase 3: Resume and retask

Replay and admission of the recorded environment, and the directory check
again before either acts. Depends on Phase 2's record field, and lands with
it.

Deliverables:
- `internal/cli/dispatch_reentry.go`, `resume.go`, `retask.go` and their
  tests, including a record written before the field existed.

### Phase 4: Declared plugins as plugin directories

Apply writes `.niwa/launch-plugins.json` under the setting, and dispatch merges
it. Depends on Phase 1 for the setting and on Phases 2 and 3 for the record
field and its replay, without which a worker launched with declared plugins
couldn't be resumed.

Deliverables:
- `internal/workspace`: `writeLaunchPlugins`.
- `internal/cli`: `mergeDeclaredPlugins` and its rollback path.
- Tests for order, name clash, missing copy and the Codex and review
  exclusions.

### Phase 5: Guide and functional scenarios

One guide page for `--environment` and the setting, and functional scenarios
for the dispatch refusals, the byte-identical person's config, and resume.
The manual probe of survival across a supervisor respawn runs once, alone,
on the finished build.

Deliverables:
- `docs/guides/launch-environment.md`.
- Functional scenarios under the existing functional test tree.

## Security Considerations

A caller's environment is code. The `--environment` document names
directories that go first on the worker's PATH and that Claude Code loads as
plugins, and a plugin directory can declare hooks and an MCP server.
Everything in them runs as the invoking user, with the worker's permissions.
niwa checks that each directory is absolute, well formed, a readable
directory that isn't writable by everyone, and, for a plugin, holds a
manifest naming it. It doesn't inspect, sign, pin or sandbox what's inside,
and it doesn't vouch for it. The guide says a caller should treat the
document and the directories it names as code it trusts. Symlinks are
followed, not resolved, so a link pointed somewhere else after dispatch
changes what a later resume loads. Resume checks the directory again before
it acts, but it can't hold the content still between that check and Claude
Code's start.

Input handling runs before anything is created: a 64 KiB cap, a decoder
that refuses unknown fields, absolute paths with no `:`, NUL or control
characters, no duplicates, and unique plugin names read from a size-capped
manifest. Resume and retask run the same shape and existence checks on the
recorded lists, so a hand-edited record can't carry a value dispatch would
have refused. Any value a refusal quotes back, whether an entry, a plugin
name, or a path from the record or the instance file, is escaped and cut to
a fixed length.

Resume admits the recorded environment and nothing more. A PATH must equal
the recorded directories, `:`, and the recorded base PATH, exactly, so
neither `/opt/tools/bin-other` nor an added tail gets through, and a record
with no environment admits exactly what it admits today. The record is a
0600 file in a 0700 directory with owner and mode checks on read.
`.niwa/launch-plugins.json` is treated the same way, and each root must be
written clean and sit in one of two places. The first is under the instance
root, compared as written or against the instance root with its own links
resolved, never with the copy's: links
aren't resolved, so a link the same user plants there is followed. The second
is the workspace root's managed copy of one of the instance's `repo:`
marketplaces, `.niwa/marketplaces/<repo>/current`, accepted only when the
path lands inside that repo's `checkouts` once its links are resolved. Each root's manifest must name the plugin the file lists. The input file, when it isn't `-`, and every
`plugin.json` must be regular files, so a FIFO or a device can't stall the
check.

These checks stop other users and accidents; they don't stop the same user.
Two residual risks follow from that and are for whoever approves this
design. First, the caller is trusted as the person: any program allowed to
run `niwa dispatch` can now have hooks and MCP servers run in the worker,
with the worker's environment and the workspace secrets it holds, and
without a permission prompt for that code. That's a step beyond today,
where such a program chooses the worker's prompt but not code that runs
outside the agent's tool calls. A program that shouldn't run code as the
person shouldn't be allowed to run `niwa dispatch`. Second, a worker runs as
the same user and can write its own launch record and the instance's copies,
so it could add a plugin directory that loads on its next resume. It can
already do the same through the instance's `.claude/settings.json` hooks, so
the feature adds a second route rather than the first. Content digests of
plugin roots, checked at resume, were considered and left out: apply
replaces copies in place as a matter of course, and a digest the worker can
rewrite alongside the copy proves nothing. A caller's plugin wins a name
clash with a declared plugin or with niwa's own, so a caller can replace
niwa's plugin by giving theirs the same name. That's intended, and the guide
says so.

Declared plugins under the leave-alone setting come from the copies apply
made from the sources the workspace names. Dispatch reads no network and no
registry, so exposure to a changed upstream stays at apply, where it is
today. niwa doesn't verify those copies, and an apply that replaces a copy
at the same path changes what a resumed worker loads. The setting only
reduces what niwa writes to the person's configuration. The overlay can
supply it only when the workspace config leaves it unset, and the
merged-config check refuses it alongside `trust_instances`. It doesn't undo
earlier trust grants or registry entries.

The composed PATH is the worker's. niwa's own helper commands keep the PATH
niwa started with. Neither the settings document nor the record holds a
credential, but the directory paths are recorded, written into `--settings`
and `--plugin-dir` arguments that the process list shows, and quoted in
refusals, so a caller shouldn't put secrets in directory names. Review
sessions keep today's environment and still refuse `--plugin-dir`.

## Consequences

### Positive

- A program can give a worker its own tools, hooks and MCP servers, and they
  survive a supervisor respawn, a niwa resume and a retask without the
  program doing anything after dispatch.
- Every bad input is refused before an instance exists, with one word a
  program can match, so there's nothing to clean up after a refusal.
- A dispatch with nothing supplied is untouched, which the existing golden
  fixtures prove on every CI run.
- A workspace can promise a person that niwa won't write their Claude Code
  configuration, and one functional test holds niwa to it.

### Negative

- Under the setting, review sessions get no declared plugins, because the
  instance settings no longer name them and review sessions refuse
  `--plugin-dir`.
- A resumed worker gets the base PATH recorded at dispatch, not the one the
  person has now, so a tool installed since then isn't on it.
- With the setting off, a caller's plugin may share a name with one the
  person installed. niwa doesn't read the registry to find out, and Claude
  Code decides which one loads.
- A declared plugin's copy replaced at the same path by a later apply is
  what a resumed worker loads, and a copy moved to a new path makes resume
  refuse until the worker is dispatched again.
- Turning the setting on doesn't remove what niwa wrote earlier: trust
  grants and registry entries stay until the person removes them.
- Under the setting niwa grants no trust, and Claude Code refuses a
  background session in a directory it doesn't trust, so the person trusts
  the workspace root once. Outside a git repository that covers the
  directories beneath it, and an instance root isn't one. A refused hand-off
  reaches the dispatch refusal as the last line of its error stream,
  scrubbed to one bounded line, so the reason isn't lost.
- The directory check at resume and the launch that follows aren't atomic. A
  directory removed between the two reaches Claude Code, which reports it.

### Mitigations

- The guide page says review sessions keep today's environment, and that a
  workspace relying on declared plugins in review sessions should leave the
  setting off.
- That's the same PATH the worker had before the resume, which is what a
  resume promises. A new dispatch picks up the current one.
- The guide page says that niwa leaves a name clash with an installed plugin
  to Claude Code, and suggests the setting for a caller that needs to know
  exactly which plugins load.
- The guide page says that an apply which moves a declared plugin's copy
  refuses resume for workers dispatched before it, and what to do.
- The guide page says what the setting doesn't undo, and names the files.
- The window is the same one any launch has between niwa's checks and
  Claude Code's own start. Claude Code's error names the directory.
