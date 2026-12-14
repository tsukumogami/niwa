---
schema: design/v1
status: Draft
problem: |
  A dispatched worker that records a question in koto for the session that
  dispatched it, and ends its turn to wait, waits forever once that session
  is deleted and nothing above it is left to own the question. The observer
  leaves idle sessions alone on purpose, so nothing notices. niwa needs to
  tell a parent that is gone for good from one stopped for a while, find out
  whether anything above or after it still owns the question without
  depending on koto, and record the message it would send the worker, while
  acting on sessions stays switched off.
---

# DESIGN: orphan-decision-return

## Status

Draft

## Context and Problem Statement

The observer (`niwa observe run`) classes every dispatched session on each
pass. It decides only for the two dialog classes, a permission prompt and a
question dialog. A worker that recorded a question for its coordinator and
ended its turn lands in `turn ended waiting on someone, idle`, whose
would-have action is `leave-alone`, and `Watcher.decide` returns without a
decision line. That's right while the coordinator exists. When the
coordinator's session has been deleted and no session above it owns the
question, the worker waits on a session that will never answer.

The behaviour wanted: niwa notices that the parent no longer exists and that
nothing above it or after it is left to own the question, and tells the
worker the decision it sent up is its own again. The worker then decides
within its own authority, or records the question as open to a person and
asks it. niwa never decides the question. A worker whose parent is still
there is told nothing, however long it has waited. A worker whose parent
handed over to a successor that took the worker on is told nothing, and its
question shows as waiting on the successor. A worker that ended its turn
without recording a question is left alone.

Three constraints shape it now.

**The observer records only.** Acting on sessions, which includes sending a
message into one, is deferred. This design decides when niwa would send the
message and what it says, records that on the observer's record, and leaves
the sending as an interface that the observer's acting path fills when it
returns. Nothing built here wakes or messages a session.

**No tool depends on another.** koto depends on nothing, and niwa depends on
nothing. niwa learns of a question recorded in koto only through the
`[session.answers]` hook, which runs a command the workspace configures and
reads its JSON answer. With koto absent, niwa decides from its own record,
and a missing answer never pushes a session forward.

**Two facts live in two places.** niwa records who dispatched whom (the
dispatch lineage), and the runner keeps a job entry per session that
disappears when the session is deleted. koto records the questions, who each
waits on now, and the handovers from an ended session to the one that
continues it. Neither tool alone can say "this worker's question has no
owner left".

A draft scoped before acting was deferred (tsukumogami/niwa#786) designed
the same behaviour around a stop-and-wake. This design keeps its detection
and its contract question and replaces the delivery with a recorded decision
and an interface.

## Decision Drivers

- **niwa never decides the question.** It doesn't answer, settle, withdraw
  or re-address it, and no text a workspace command returned reaches the
  worker.
- **Fail toward waiting.** Any doubt about the parent, the sessions above it
  or the owner leaves the worker alone and is decided again on the next
  pass. A wrong "gone" takes a decision away from a live parent; a wrong
  "can't tell" costs only a delay.
- **The dependency rule.** niwa reads koto only through a configured
  command. With koto absent the decision comes from niwa's own record, and
  the absence is never read as a reason to send.
- **Nothing is sent.** The decision is recorded as what the observer would
  send; delivery is an interface with no implementation wired in.
- **No cost for a live parent.** A worker whose parent's job entry is
  present costs one directory read and runs no command.
- **The package boundary.** `internal/observe` can't import
  `internal/cli`, `internal/workspace` or `internal/lineage` readers; facts
  about lineage and job entries come in through functions `internal/cli`
  supplies, as session facts do today.
- **The record stays readable.** Idle workers are common, so this path must
  not add a decision line per worker per pass.
- **Testable without a live session.** Every case in the roadmap's evidence
  must be reachable from unit and functional tests with a stub runner, stub
  job entries and a stub answer command.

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
