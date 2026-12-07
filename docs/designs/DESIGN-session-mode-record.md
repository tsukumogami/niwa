---
schema: design/v1
status: Draft
problem: |
  niwa can't say whether a person is expected in a dispatched session, shows
  the session's own reason to wait only as a retask guard, and has no record
  of when a person last typed in it. The mode is baked into launch settings
  Claude Code re-applies on every wake, so it can't change, and Claude Code
  labels niwa's own command-line prompts as typed, so the transcript alone
  can't separate a person from niwa.
upstream: docs/prds/PRD-session-mode-record.md
---

# DESIGN: Session mode record

## Status

Draft

## Context and Problem Statement

The PRD asks niwa to record three facts for every session started with
`niwa dispatch` and show them together: the current mode (`interactive` or
`auto`) with who set it, the session's wait record and reason, and the time a
person last typed in it. Each runs into a different part of niwa.

**The mode can't live where it lives today.** `niwa dispatch` resolves the
mode once and writes it in three places: `NIWA_DISPATCH_MODE` in the process
environment, the same variable in the `env` object of the `--settings`
document passed to `claude --bg`, and `dispatch_mode` on the launch record
(`.niwa-launch/<dispatch_id>.json`) and session mapping
(`.niwa/sessions/<id>.json`). Claude Code saves the `--settings` document with
the job and re-applies it on every wake. `niwa retask` refuses a wake whose
saved options differ from the launch record, and `niwa resume` refuses unless
the record's env, settings env and mode agree. So the value can't be changed
without relaunching the session. The PRD requires that switching the mode
change none of this (its R10): no edit to the launch record, the saved
settings or the variable, no new process, nothing appended to the transcript,
no wake. The current mode has to be a new record, seeded from the dispatched
one, and the variable keeps meaning "the mode at dispatch".

**The wait record already exists.** `niwa wait set --reason` writes
`niwa.held-for-person/v1` at `.niwa-launch/held/<session>.json` with strict
reads (no symlink, owner, 0600, size, schema, session match), and `niwa
sessions`, `niwa stop` and `niwa resume` show it as `held_for_person`. The
PRD wants one record, not two (R12), shown under the name `wait` in the facts,
with retask's `held-for-person` refusal and the existing member left alone.

**Nothing separates a person's turn from niwa's.** niwa puts text into a
session only as a command-line prompt: `claude --bg -- <prompt>` from
dispatch, resume and the watch review launch, and `claude --bg --resume <id>
-- <prompt>` from retask and watch continuation. Claude Code writes each
transcript entry with origin labels (`turnOrigin`, `promptSource`,
`origin.kind`), and it labels a dispatch prompt `human`/`typed`, exactly like
a person's input, while it labels messages from other sessions, task
notifications and its own turns as not human. No niwa code reads these
labels today. The PRD defines a person-typed turn as one the agent tool marks
as a person's that niwa did not deliver (R13), counts Remote Control typing,
excludes keep-alive self-wakes, and requires an unreadable origin to count as
not a person's. Activity must read `unknown`, never `none`, when niwa can't be
sure (R15), with reasons `no-transcript`, `agent-unsupported` (Codex) and
`beyond-read`. niwa may read at most 8 MiB of a transcript per call (R25) and
must never print, log or store message text (R16).

**Who is acting.** `niwa wait` decides inside versus outside by whether
`CLAUDE_CODE_SESSION_ID` is set; the PRD adopts that rule. A person changes
the mode from outside (R5) at any time; the agent can switch to `auto` in any
turn (R6) and to `interactive` only when the turn the call runs in is
person-typed, recorded then as the person's change arriving
`in-session-turn` (R7); anything else is refused `person-turn-required`. A
call inside one session naming another is refused `session-context` (R8).

**Surfaces and lifecycle.** A one-session facts read prints the reserved
`niwa.session.facts/v1` document and a text form (R17); `niwa sessions` gains
mode and activity in text and JSON (R18); both stay lock-free and write
nothing (R25). The facts belong to the session: they survive `niwa stop` and
`niwa resume` and a resume that rebuilds a gone instance (R20), follow the
session when resume gives it a new id (R21, which also fixes the hold being
left behind under the old id today), and go when reap or destroy ends the
session (R22). Reap and destroy never read them (R23). Only dispatched
sessions (mapping `Origin == "dispatch"`) have facts; others are refused
`not-dispatched` (R1). Docs follow (R24).

## Decision Drivers

- **Never touch launch posture.** The current mode must be readable and
  writable without changing anything resume and retask compare (R10).
- **One record per fact, in the launch store.** The mode record should sit
  beside `held/` and `stop-notes/` under `.niwa-launch/`, outside every
  instance, 0600 in 0700 (R26), with the same strict-read pattern, and the
  wait record stays the existing hold file (R12).
- **Fail safe on origin.** Any doubt about who typed a turn resolves to "not
  a person": an unknown label, a missing label, a parse failure, or a niwa
  delivery niwa can't rule out (R13, R15).
- **No message text leaves memory.** Reading activity may not write, print or
  log transcript text (R16).
- **Reads are cheap and lock-free.** `niwa sessions` reads every session;
  activity must read at most 8 MiB per session and take no lock (R25).
- **Works for sessions already running.** Workers dispatched before this
  change can't gain new hooks (their saved settings are frozen), so activity
  can't depend on a hook installed at dispatch.
- **Follows existing lifecycle paths.** Removal already runs
  `removeLaunchNotes` on reap and destroy and resume already re-keys the
  mapping; the new record should ride those paths, not add new ones.
- **Stable program output.** New members and refusal words go into the
  documented `program-results` contract; `held_for_person` and existing
  refusal words don't change.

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
