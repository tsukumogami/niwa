---
schema: brief/v1
status: Draft
problem: |
  A program that starts Claude Code sessions through niwa can't choose what
  those sessions run with: each one gets the person's own tools, plugins and
  hooks. A PATH set in the launching shell is lost when Claude Code resumes
  the session, and a launch can write to the person's Claude Code config.
outcome: |
  A program hands niwa the tools, plugin copies and hooks a session should
  have, and the session keeps them through a resume or a new task. A missing
  plugin copy is refused before anything starts. A workspace can keep niwa out
  of the person's Claude Code config, and nothing changes for anyone else.
---

# BRIEF: niwa launch environment

## Status

Draft

## Problem Statement

niwa starts Claude Code sessions for people and, more and more, for programs:
an editor extension, a desktop app or a CI job that asks niwa for a worker and
then follows what it does. Every one of those sessions runs with the person's
own setup. The tools it finds first are the ones on the person's PATH, the
plugins it loads are the ones in the person's plugin registry, and the only
hooks that fire are the ones that registry carries. A program has no way to
say "run this session with my tools and my plugins, and attach my hooks."

That matters for three reasons.

First, a program that ships a plugin together with the binary that plugin
calls needs the two to match. If the session finds the person's older binary
first, the plugin and binary disagree, and the program can't tell from outside
which one the session used.

Second, a program that follows sessions through hooks (to show their progress,
or to answer what they ask) needs those hooks attached to every session it
starts, and still attached after the session is resumed. Today the only way to
attach a hook is to install it into the person's own configuration, which
attaches it to every session they ever run.

Third, the obvious workaround doesn't hold. A program can put its own
directories first on PATH in the shell that runs `niwa dispatch`, and the
session does see them at first. On Claude Code 2.1.332, when the background
supervisor resumes a session, the resumed process gets the supervisor's PATH
and the launching shell's is gone, so the session quietly falls back to the
person's tools. Values carried in the `--settings` document and the
`--plugin-dir` flags do come back, because Claude Code saves them with the job
and reuses them on resume.

There's a related cost on the person's side. Creating the instance a dispatch
runs in can register plugin marketplaces, install plugins, prune plugin
records and write trust entries in the person's own Claude Code
configuration. A program that only wants to run a task in a workspace it owns
has no reason to change any of that, and the person has no way to ask niwa
not to.

## User Outcome

A program that launches sessions through niwa states, once and at launch, the
directories the session should find tools in first and the plugin directories
it should load, and its own hooks and tool server arrive inside those plugins.
The session has that environment from its first turn. When the session is
stopped and resumed, or handed its next task, it still has the same tools,
the same plugin copies and the same hooks, without the program restating
anything.

If the program names a plugin directory that isn't there, niwa says which one
and starts nothing, and a program reading niwa's machine-readable results gets
a refusal it can act on without parsing text.

A person who runs a workspace for such a program can tell niwa to leave their
own Claude Code configuration alone. Launching sessions in that workspace then
leaves their plugin registry, marketplace list, trust entries and settings
exactly as they were.

A person who launches sessions the way they do today, supplying nothing,
notices no difference: the same output, the same exit codes, the same
sessions.

## User Journeys

### A program launches a session with its own environment

A desktop app that ships its own copy of a toolkit and its plugin asks niwa to
dispatch a background worker, naming a directory of its binaries and two
plugin directories: the toolkit's plugin and a small plugin of its own that
carries the hooks it reads progress from. The worker starts, finds the app's
binaries first, loads the app's plugin copies in place of the person's
same-named ones, and the app's hooks fire from the first prompt. The person's
older copies of the same tools stay installed and unused by this session.

### The session is resumed and keeps its environment

The developer using the app restarts their machine, or the app stops the same
worker to free resources. Later the app brings the worker back with
`niwa resume`, or hands it its next task with `niwa retask`. The resumed session finds the app's
binaries first, loads the app's plugin copies and fires the app's hooks, the
same as before the stop. The app supplied nothing again.

### A plugin copy has gone missing

The app names a plugin directory that an update removed. niwa refuses the
dispatch with a message naming that directory, exits non-zero, and creates no
instance and no session. Under `--json` the refusal is a `niwa.refusal/v1`
document with a reason word the app can match on. If the directory disappears
between a dispatch and a later resume, the resume is refused the same way
instead of bringing the session back without it.

### A workspace leaves the person's configuration alone

A person sets the workspace the app uses so that niwa doesn't touch their
Claude Code configuration. They launch several sessions in it and compare
their plugin registry, marketplace list and settings before and after: the
files are identical.

### Someone who supplies nothing

A developer who has used `niwa dispatch`, `niwa resume` and `niwa retask` for
months upgrades niwa and keeps working the same way. Nothing in what niwa
prints, what it passes to Claude Code, or what it records changes for them.

## Scope Boundary

### In

- A way for a program that asks niwa for a session to state that session's
  environment: where it finds tools first and which plugin copies it loads,
  with the program's hooks and tool server carried inside those plugins.
- Keeping that environment for the session's later life: bringing a stopped
  session back, or handing it its next task, restores it without the program
  restating it.
- Refusing to start, before anything is created, when a named plugin copy
  isn't there, both at launch and when a session is brought back, in a form a
  program can read.
- A per-workspace choice that keeps niwa from changing the person's own
  Claude Code configuration in every operation it runs in that workspace.
- Unchanged behavior for anyone who supplies nothing and leaves the choice
  off, held to identical output by tests.

### Out

- Building or installing the tools and plugins a program supplies. The
  program brings copies that already exist; producing them (for example with
  a package manager's private home) is the program's business.
- Keeping an application's environment up to date across releases, or
  choosing which versions go together.
- The program that consumes sessions: its own process, its record of
  sessions, and how it reads the hooks it attaches.
- Attaching hooks or a tool server any way other than inside a plugin copy.
  The design weighs a direct route; the outcome above needs only the plugin
  route.
- Sessions niwa doesn't launch: a session the person starts with Claude Code
  directly gets nothing from this, even in a workspace that made the choice.
- The review sessions niwa starts on its own behalf to check a worker's
  changes. They keep today's environment.
- Isolating the person's Claude Code login or its background supervisor.
  Sessions still run under the person's account and share that supervisor.

## Open Questions

- Whether a caller may also attach hooks or an MCP tool server directly,
  outside a plugin directory. Deferred to the PRD and design.
- The name of the workspace setting and which configuration files it covers.
  Deferred to the PRD.
