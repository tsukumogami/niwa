---
schema: design/v1
status: Draft
problem: |
  niwa launches Claude Code workers with the person's own PATH and plugin
  registry, and nothing in the dispatch, launch record, resume or retask path
  can carry a caller's PATH directories or plugin directories, so a program
  can't give a worker its own tools and hooks in a form that survives Claude
  Code's supervisor resume. Separately, create, apply, reset, destroy,
  dispatch and watch write the person's Claude Code configuration in six
  places, and no workspace setting can turn those writes off.
upstream: docs/prds/PRD-niwa-launch-environment.md
---

# DESIGN: niwa launch environment

## Status

Draft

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
plugin (`internal/plugin/installer.go`), the dangling-record heal and the
known-marketplaces reconcile in the apply pipeline
(`internal/workspace/apply.go`), the record prune at destroy
(`internal/workspace/destroy.go`), and the trust grants and withdrawals in
`~/.claude.json` (`internal/workspace/claude_trust.go`, plus the review-trust
seed in `internal/cli/watch.go`). Only some have an opt-out today, and none
at workspace level. The requirements ask for one workspace setting, off by
default, under which none of these run in any of create, apply, reset,
destroy, dispatch, resume, retask, watch or the session-start provisioner
(R12), while the workspace's declared plugins and niwa's own reach each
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
