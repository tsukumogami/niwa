---
schema: design/v1
status: Draft
problem: |
  The workspace gate that decides merges, issue closes and releases for a
  session decides by matching the text of the Bash command, in a 2,400-line awk
  scanner inside a workspace hook script. Text can't say what a command does:
  routes reach a merge or close without the text the scanner looks for (a
  shirabe merge script run through find or xargs, eval and zsh -c text, a
  quoted flag ahead of a gh subcommand in niwa's own watch guard, a failed grant
  lookup that hands a dispatched session the undispatched verdict), and
  ordinary shell refuses where it only looks like a gated command (a case
  pattern read as a glob command name). Each fix adds a pattern and opens the
  next gap. The grant decides correctly once a command is classified; the
  classification is what's broken.
upstream: docs/prds/PRD-gates-honour-grant.md
---

# DESIGN: gates-honour-grant

## Status

Draft

## Context and Problem Statement

niwa 0.36.0 added authority grants: `niwa dispatch --grant <authority>` and
`--role <name>` resolve a set of named authorities (`merge-pr`,
`close-issue`, `cut-release`) and write them into the new instance as a record
before the worker launches
([DESIGN-authority-grants](current/DESIGN-authority-grants.md)). The first
version of this design, now implemented, made the grant decide at the gate:
`niwa authority check` binds a session id to its instance's dispatch through
the dispatch-written mapping, the lineage entry or, while capture is pending,
the agent's own session records; dispatch refuses a child wider than its
dispatcher; every settings document niwa writes carries `NIWA_BIN`; and the
workspace gate in tsukumogami/dot-niwa (`gate-online.sh`) asks `check` once for
a command that needs an authority and decides by a fixed table. Those parts
work and this revision keeps them.

What doesn't work is how the gate finds out which authority a command needs.
It reads the command's text. The scanner has grown to roughly 2,400 lines of
awk that track quotes, heredocs, wrappers, globs, brace expansion, `bash -c`
text, interpreter code and a dozen special cases, and it still can't be right,
for the reason niwa#320 sets out: whether a command merges a pull request is a
property of what it runs, not of the characters in it. The open reports show
both failure directions.

**Routes the text misses.** dot-niwa#91: `find ... -exec bash {}` over a
merge script, a merge script name fed to `xargs` through a pipe, and a GraphQL
call the scanner can't read inside `eval` or `zsh -c` text all reach a merge or
close. niwa#752: niwa's own posting guard for `niwa watch` review sessions is a
single `grep -E` whose flag spans stop at a quote, so `gh -R "o/r" pr close 5`
closes. dot-niwa#92: when the grant lookup fails, the gate gives a dispatched
session the verdict for an undispatched one, which allows closes and merge
scripts with no grant check at all.

**Refusals of commands that do nothing gated.** A poll loop of the form
`case "$st" in "verification gate_blocked running"|...) sleep 60;; esac` around
`koto next` and `jq` was refused as "command name is a glob pattern; could be
shirabe merge script merge-exec.sh". A `bash -c` check using
`case "$L" in "leg result: "*"; reason "$TAIL) ...` was refused the same way.
Neither ran a merge. The scanner split the case pattern into a command and
matched its `*` against the merge script names.

**Policy lives in a script.** Which commands need which authority, what's
denied outright (`curl`, `gh repo delete`, `niwa reap`), which instances are
exempt, and which workflows are releases are all written into the hook's awk
and shell. niwa#320 asks for the opposite: a workspace declares an operation
and its decision once, in configuration, and niwa enforces it on the operation
however the command is spelled.

The owner has settled four points this revision must hold to. Gates decide
from the parsed command, and the gate script gets no more text-pattern fixes.
The workspace hook is what enforces; shirabe asks niwa only where niwa is
present. A session acts on the grant it holds, and a brief narrows a grant
only by saying so. Nothing may contradict a future per-session GitHub identity
scoped to the session's grants.

Three limits frame the solution space. A `PreToolUse` hook sees one tool call:
for Bash, the command line the agent typed, never what a script or program it
starts does afterwards. GitHub actions can also arrive through tool calls that
aren't Bash, such as a GitHub tool server. And the threat model stays where
the PRD put it: the record, the mapping and the hook are files the session's
own user can edit, so the gate stops mistakes and injected instructions, not a
session set on going around it. The control that holds against that is a
credential that can't perform the operation.

## Decision Drivers

- **Classify by structure, not text.** A word is a command only when the shell
  would run it. Quoted strings, heredoc bodies, comments and case patterns are
  data, whatever they say.
- **Policy declared once, in niwa's configuration.** The workspace says which
  operations need which authority, or are denied or asked; the hook carries no
  rule of its own.
- **Never more permissive, except where the grant allows or the old reading
  was wrong.** A dispatched session must not gain a route; the only verdicts
  that loosen are a bound session's for an authority it holds, and commands
  that only mention a gated command in data.
- **Fail closed for dispatched sessions.** A detached session has nobody at a
  prompt, so an unclassifiable command or a gate that can't reach niwa is a
  deny there, with a reason the session can act on.
- **Keep the gate fast.** It runs before every Bash call; its cost has to be
  bounded and measured.
- **One classifier.** The workspace gate, niwa's watch posting guard and
  shirabe's prediction of the gate should read a command the same way.
- **Compatible with a per-session GitHub identity.** Policy is expressed in
  the grant's authorities, so a later credential scoped to the same
  authorities enforces the same thing at the forge.
- **Each repo ships on its own.** niwa, dot-niwa and shirabe release
  separately; any order of rollout stays safe.
- **No koto in niwa or the gate; no niwa requirement in shirabe.**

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
