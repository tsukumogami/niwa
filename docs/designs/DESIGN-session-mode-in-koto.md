---
schema: design/v1
status: Draft
problem: |
  The observer decides a dispatched session from a mode and a wait record that
  only niwa keeps, while workflows keep their questions to people, and the
  record of each agent session, in koto. niwa has no koto read for a
  session's mode, no way to tie a dialog to an open koto question, and no
  signal that such a question was answered on this host, so it stops workers
  that are waiting on purpose and never tells them an answer arrived.
upstream: docs/prds/PRD-session-mode-in-koto.md
---

# DESIGN: Session mode in koto

## Status

Draft

## Context and Problem Statement

niwa's observer (`internal/observe`) runs a pass every 120 seconds over the
dispatched sessions it watches. For each one it builds a facts document
(`niwa.session.facts/v1`) and feeds it to `Decide`, which walks its rows in a
fixed order: unreadable facts give can't-tell, a mode other than `auto` gives
leave, a wait record on a question dialog gives leave, then the rate limits,
then act. The mode comes from niwa's session-state record
(`.niwa-launch/session-state/<sid>.json`, a `ModeFact` with value, set-by, via
and set-at), written at dispatch and changed with `niwa mode set`. The wait
record comes from `niwa wait set`. An act stops the dialog and resumes the
session through `retaskCore`, recorded in the wake ledger.

koto keeps a different set of records. The start hook opens an anchor session
per agent session, named `anchor-<harness session id>`, with successors
`-s2`, `-s3` when the runner resumes or clears under the same id. Workflows
raise questions with `koto decisions record --kind escalate`, addressed to a
`person:`, `session:` or `anchor:` recipient, and close them with `koto
decisions answer` as answered, settled or withdrawn. Reading one session by
exact name is a path join and a stat; every variant of `koto decisions open`
scans the whole store, which took about four seconds on a host with about
9,900 sessions.

Three draft niwa changes already ask a workspace command about a session. The
workspace-answer contract sends a `niwa.session.question/v1` request on stdin
to a configured command and reads one `niwa.session.answer/v1` answer, with
per-question tables under `[session.answers.*]`, a 5-second default time
limit (20 seconds at most) and a 30-second budget per pass. Its `mode`
question is asked only when `Decide` reaches act, and its `auto` answer can
never override niwa's record. The orphan decision return adds a
`question-owner` question and a `told` map in the kept unstick state. The
due-question wake reads koto's open questions from a scheduled pass, writes
notices the observer picks up, and wakes through a `due-wake` request on the
same path.

The technical problem is to make koto the final word on a session's mode
without niwa reading koto's store or koto knowing niwa exists, to read it on
every pass inside the existing budget, and to let the observer tie a dialog
to an open question, notice when that question is answered on this host, and
wake the session through the one wake path, all on top of those three drafts
without changing their shapes.

What the requirements ask, in the terms this design answers:

- koto stores each agent session's mode (`attended` or `unattended`) with who
  set it (`person` or `agent`), how (`outside` or `in-session`), when, and its
  origin (`launch` or `set`); a successor record carries it forward (PRD R1 to
  R3).
- One session's mode is read without scanning other sessions, in under two
  seconds on a host with 5,000 sessions (R4, R20).
- A workspace opts in by marking its mode question final; in that workspace
  koto's answer is the mode for every decision and view, niwa's dispatch
  mode only seeds koto, and a switch through niwa reaches koto or fails
  loudly (R5 to R8).
- The mode is re-read every pass, its source, who, how and when are shown,
  and a failed read leaves the session alone without falling back (R9 to
  R11).
- A question dialog tied to an open question to a person, raised by the
  session's own record, stands; an answer by a person on this host wakes and
  tells the session through the existing wake path under the existing limits;
  an answer elsewhere wakes nothing; a question closed without an answer
  stops shielding (R12 to R15).
- niwa reads koto only by running koto commands, over the one workspace-answer
  contract widened in four named places; koto stands alone and never names
  niwa; the orphan and due-wake shapes are kept (R16 to R19, R22).
- Mode reads fit the 30-second pass budget, and skipped sessions are asked
  first next pass (R21).

## Decision Drivers

- **koto has no knowledge of niwa.** No koto command, help text, output, file
  read or environment read may name niwa. Anything niwa needs from koto must
  be a koto feature that makes sense on its own.
- **One contract.** niwa already has a way to ask a workspace command about a
  session. A second channel to koto would split configuration, budgets, time
  limits and failure handling.
- **Exact reads only.** Anything asked per session per pass must touch that
  session's own records. A store scan costs seconds at the scale hosts
  already reach.
- **Pass budget.** Every watched session gets a mode read every pass, inside 30
  seconds shared with the other workspace questions.
- **Fail safe.** A read that fails, times out or can't be tied leaves the
  session alone or decides it as today. Nothing in this feature may make the
  observer act where it would not have acted before, except the answered
  wake, and that one goes through the existing arming and limits.
- **Keep the drafts' shapes.** The orphan return and due-question wake keep
  their requests, answers, notices, `told` entries and decision lines; this
  feature adds values and optional fields only.
- **No wake without an armed observer, and none for an idle session.** The
  only new wake is for a session standing on the dialog of a question just
  answered on this host.
- **Small koto surface.** koto changes should be few, in koto's own words,
  and useful to a koto user who never installs niwa.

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
