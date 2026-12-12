---
schema: design/v1
status: Draft
problem: |
  niwa's session watcher decides only for sessions standing on a dialog, so a
  dispatched worker idle on a koto question to a parent whose session was
  deleted is never reached. Telling it needs a second decision path for the
  idle class, a parent-gone signal that doesn't confuse an unreadable jobs
  directory with a deleted session, an owner read from koto through the
  workspace-answers contract, and a once-per-question record, all delivered
  through the act and authority check the watcher already uses.
upstream: docs/prds/PRD-orphan-decision-return.md
---

# DESIGN: orphan-decision-return

## Status

Draft

## Context and Problem Statement

The observer (`niwa observe run`) classes every dispatched session on a pass
and acts on two classes only: a permission prompt and a question dialog. For
every other class, `Watcher.decide` keeps its bookkeeping and returns. A
worker that recorded a koto question for its coordinator and ended its turn
lands in `turn ended waiting on someone, idle`, whose would-have action is
`leave-alone`. That's right while the coordinator exists. When the
coordinator's session has been deleted and nothing above it owns the
question, the worker waits on a session that will never answer, and the
watcher never looks at it again.

The PRD asks the watcher to tell such a worker, once per question, that the
decision is its own again, and to tell nobody else. Building that touches
five places in niwa.

**The decision loop.** `Decide` and its table are written for dialogs: the
10-minute `DialogWait` runs from when a dialog was first seen, and its
attempt, daily and host limits are keyed to unsticks. The idle class needs
its own decision: a parent-gone wait instead of a dialog wait, and an owner
question instead of a dialog question, while the act's limits, armed-host
gate and person-activity window (30 minutes) still apply as they do to
every act (PRD R6).

**The parent and whether it's gone.** The `observe` package can't import
`internal/workspace` or `internal/cli`, so the parent has to come in through
a function `internal/cli` supplies, the way session facts do today. Three
records name a parent: the lineage entry's `ParentSession` link with its
source (`observed`, `handed`, `unverified`, `stripped`, `none`), the
authority record, and the display-only session mapping. The PRD accepts only
an `observed` lineage parent (R1). Whether that parent is gone comes from its
Claude Code job entry, which `removal.SessionListed` reads in one call that
returns "absent" both when the entry is gone and when the jobs directory
can't be read or the home directory can't be resolved. The PRD needs those
told apart (`parent-cant-tell`, R2), a first-seen-gone time that survives an
observer restart, a reset when the entry reappears, and a 10-minute wait.

**The owner.** niwa reaches koto only through workspace-configured commands
under the workspace-answers contract (tsukumogami/niwa#783). The PRD adds a
fourth question, `question-owner`, asked only for a worker whose parent is
gone for good, with answers `orphaned` (listing question identities),
`owned` (naming owners), `none` and `undecided`, and with nothing asked when
no command is configured (R3). An owner line has ended only when koto reads
every session or anchor in it as ended and no live successor or owner above
is left (R4). Neither the contract nor koto's draft reads carry this yet;
the PRD names the three changes for their owners (R16).

**The act.** Delivery to a live idle worker goes through retask's core: it
stops the worker, waits for the stop to settle, and wakes it with a fixed
prompt chosen by caller kind. Today the observe caller's prompt talks about a
declined dialog. This feature needs its own fixed message of five statements
(R5), the same caller kind `observe` (R6), re-reads of the worker's class,
the parent's entry and the owner answer just before the stop and again just
before the send (R6), and the authority check for a new point,
`observe-orphan-return`, which unlike `observe-unstick` doesn't refuse when
the decider is the dispatcher or a person (R7).

**The record.** The once-per-question rule needs identities kept as pending
before the stop and as told after a confirmed send, surviving a restart, and
removed when the worker is reaped (R8). The session ledger has no payload and
decision lines are kept 30 days, so neither fits. Every considered worker
gets one decision line per pass with one reason word, and the new words join
the reason table the session-watcher guide is rendered from (R15).

## Decision Drivers

- **One wake path.** The message goes out through the watcher's pass and the
  act it already uses (caller kind `observe`, the armed-host gate, the
  attempt, daily and host limits, the person-activity window), never through
  a second delivery route (PRD R6).
- **niwa decides nothing and reads koto only through the contract.** No koto
  write, no question text in the message, no koto binary called directly
  (R5, R13, R16).
- **Fail toward waiting.** Any doubt about the parent, the owner or the
  authority leaves the worker alone, counts no attempt, and is decided again
  next pass; a wrong "gone" costs a parent its decision, a wrong "can't tell"
  only a delay (R18).
- **No cost for the common case.** A worker whose parent is present or
  inside its 10-minute wait runs no command and no koto read (R17); the
  owner question runs inside the contract's 30-second pass budget, 20-second
  per-command limit and 64 KiB output cap.
- **The package boundary.** `internal/observe` can't import `internal/cli`
  or `internal/workspace`; facts about lineage, authority and job entries
  come in through functions `internal/cli` supplies.
- **Durable, restart-safe state in the place that already holds it.** The
  per-session unstick store under `~/.niwa/observer/unstick/` survives
  restarts and is written only by the pass.
- **Reason words stay single-sourced.** New words go into the observer's
  reason table, and the guide's table is rendered from it and checked by a
  test.
- **Test with stubs and an injected clock.** Every behaviour has to be
  reachable from niwa's functional tests with a stub runner and a stub koto
  behind the configured command.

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
