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

### Decision 1: Where the idle-class decision and its state live

Resolved inline.

The observer's `Decide` reads a dialog's first-seen time against a 10-minute
dialog wait and keys its limits to unsticks. The idle worker needs a different
wait (from when the parent was first found gone) and a different question
(who owns the worker's koto questions), while sharing the act's limits and
person window. It also needs durable per-worker state: when the parent was
first found gone, and which question identities have been told.

Key assumptions:

- The pass removes a session's unstick state only when it removes the
  session's marker (a finished or gone session), not on a change of class.
- Optional fields added to the unstick state need no schema bump; the reader
  checks the schema name and attempt count only.

#### Chosen: A sibling decision function and new fields on the unstick state

`DecideOrphan` sits beside `Decide` in `internal/observe`, and `Watcher.decide`
calls it for `turn ended waiting on someone, idle` instead of returning. It
returns a decision word and one reason word, and calls the limits helper
`Decide` already uses, so the attempt limit (3), the daily wakes (6 per 24
hours), the host acts (12 per hour) and the 30-minute person window are one
piece of code for both. Its state goes into three optional fields on
`UnstickState`: `parent_session`, `parent_gone_since`, and `told`, a map
from question identity to `{state: pending|told, at}`. The store already
survives an observer restart and is removed when the watcher drops the
worker's marker, which is when the worker is reaped; that's the PRD's
"record goes at reap" for free.

#### Alternatives Considered

- **Idle rows in `Decide`'s table.** Rejected: it gives `FirstSeen` and
  `DialogWait` a second meaning and mixes dialog and idle reasons in one
  table and one table test.
- **A separate store under `~/.niwa/observer/orphan/`.** Rejected: it repeats
  the restart, lock and cleanup handling the unstick store already has.

### Decision 2: How niwa tells a parent gone for good from one stopped for a while

Resolved inline.

Claude Code keeps a session's job entry while the session is working, idle or
stopped, and removes it when the session is deleted. That's the line the PRD
draws. The existing read, `removal.SessionListed`, returns "absent" for a
deleted session and also when the home directory can't be resolved or the
jobs directory can't be read, and the PRD needs those apart
(`parent-cant-tell`).

Key assumptions:

- A job entry is removed only on deletion, never on stop or idle.
- The worker's lineage entry is reachable from the dispatch id on its
  watcher marker, under the marker's workspace root.

#### Chosen: A three-state job-entry read, an observed lineage parent, and two readings 10 minutes apart

`jobstate.Presence(jobsDir, sessionID)` returns `present`, `absent` or
`unknown`. It's `unknown` when `jobsDir` is empty or the directory can't be
read, `absent` only after a successful read finds no entry by full id or
prefix (the layouts `Find` already matches), and `present` when an entry
exists even if its `state.json` doesn't decode. `internal/cli` supplies
`ParentFacts` to the watcher: it loads the worker's lineage entry, returns
the parent's session id only when the `ParentSession` link's source is
`observed` (otherwise the reason is `parent-unknown`), and the job entry's
`Presence`. The first `absent` sets `parent_gone_since`; an `absent` at
least 10 minutes later means gone for good; `present` clears it; `unknown`
changes nothing. The act calls `Presence` again before the stop and before
the send.

#### Alternatives Considered

- **`SessionListed` plus a directory check in the caller.** Rejected: two
  reads can disagree, and every caller would repeat the check.
- **koto's anchor-closed reading alone.** Rejected: it puts the cheap
  first filter behind a command run, against the PRD's rule that a present
  parent costs no command. koto's reading is kept as the second, independent
  check (decision 4).
- **A host field in lineage to rule out parents on another host.** Rejected:
  a schema change for a case the PRD puts out of scope, which koto's ended
  check already covers.

### Decision 3: How the message is delivered and checked

Resolved inline.

The act is retask's core with caller kind `observe`: the armed gate, the
facts refusal (mode `auto`, no hold, no person in the last 30 minutes), the
saved-options checks, a stop, a settle, a flagless resume carrying a fixed
prompt, and an `observe` ledger entry. The prompt today is
`observeUnstickPrompt`, about a declined dialog, and the authority point is
`observe-unstick`, which refuses unless the worker decides the point itself.

Key assumptions:

- Stopping a live idle worker cuts nothing: it's between turns.
- A worker Claude Code has already stopped classes as stopped, not idle,
  and isn't considered.

#### Chosen: A request kind on the existing act

`UnstickRequest` gains `Kind` (`unstick`, the zero value, or
`orphan-return`) and `Identities`. `observerUnstick` branches on `Kind` in
three places and nowhere else. The prompt for `orphan-return` is a new
constant, `observeOrphanPrompt`, holding the PRD's five statements in order.
The authority point is `observe-orphan-return`, accepted when the record is
bound and the decider is `session`, `dispatcher` or `person`, refused with
`no-authority` when the worker isn't its instance's dispatched session with a
usable record, and with `authority-unreadable` when the check can't answer.
The PreStop and PreDeliver hooks, which already re-check authority, also
call a supplied `RecheckOrphan` that re-reads the worker's class, the
parent's `Presence` and the `question-owner` answer, and refuse with
`not-idle`, `parent-live`, `owner-live` or `no-open-question`. PreStop marks
the identities `pending` just before the stop; a delivered wake marks them
`told`; a refusal removes them; a failed stop or send leaves them `pending`.

#### Alternatives Considered

- **A new caller kind, `observe-orphan`.** Rejected: the PRD fixes `observe`,
  and the ledger, the question guard and the decision lines key on it.
- **A delivery function outside retask.** Rejected: a second wake path.
- **Reusing `observe-unstick`.** Rejected: its session-only rule refuses the
  supervised and strict workers whose deciding dispatcher is the one that's
  gone.

### Decision 4: Where "no session above is left to own it" is read from

Resolved inline.

niwa reaches koto only through workspace commands under the workspace-answers
contract (tsukumogami/niwa#783). koto's routing already walks an ended
dispatcher to a live successor, then upward, and only koto can see a
handover; niwa's lineage records the original parent and never re-parents.

Key assumptions:

- The contract lands first and accepts a fourth question under its version.
- koto adds the two reads the PRD names: the open questions waiting on a
  session or anchor for one runner chain, and a read-only owner read.
- A koto anchor closes when the workspace's reap hook runs
  `koto session anchor close`; without it the parent never reads ended and
  nothing is sent.

#### Chosen: A fourth question on the contract's runner, with a typed answer

`question-owner` uses the same `[session.answers.question-owner]`
configuration (`command`, `timeout` up to 20 seconds and 5 by default,
`path`, `env`), the same 30-second pass budget and 64 KiB cap, and the same
failure words as the other three. The request is `niwa.session.question/v1`
with the common fields plus an `owner` object (`parent_session_id`,
`parent_gone_since`). The answer is `niwa.session.answer/v1` with `answer`
set to `orphaned`, `owned`, `none` or `undecided`, `identities` for
`orphaned` (each matching `<raiser session id>/<decision id>`) and `owners`
for `owned` (each a session or anchor id). Anything else reads
`answer-unreadable`. With no command configured nothing is asked and the line
reads `question-owner-unconfigured`. The workspace command reads koto; niwa's
guide carries a reference script once koto has the reads.

#### Alternatives Considered

- **niwa walking lineage upward for a live ancestor.** Rejected: a successor
  is invisible to lineage, so a handed-over worker would be told wrongly.
- **niwa calling koto directly.** Rejected: it breaks the contract boundary.
- **A separate configuration key for this command.** Rejected: a second
  runner with second budgets for the same kind of call.

## Decision Outcome

The four choices form one pipeline on each pass. The watcher classes a worker
idle and, instead of returning, calls `DecideOrphan`. Cheap local reads come
first: the mode answer, the lineage parent (only an `observed` one), and the
parent's job entry through the three-state read. A present parent ends the
work for that worker at a file read, an unreadable jobs directory ends it at
`parent-cant-tell`, and an absent one starts or continues the 10-minute wait
recorded on the worker's unstick state. Only a parent absent on readings 10
minutes apart reaches the contract's runner, which asks `question-owner`, and
only an `orphaned` answer with an identity not yet told reaches the act. The
act is the existing observe act with a request kind that swaps in the fixed
message, the `observe-orphan-return` authority point and the re-read hooks,
so the armed gate, the limits, the person window, the ledger entry and the
question guard all apply unchanged. niwa never decides the question: the
message is a constant, koto is read only by the workspace's command, and
nothing is written to koto.

The answers the coordinator asked about. A parent gone for good is told from
one stopped for a while by its Claude Code job entry: a stopped or idle
session keeps it, a deleted one loses it, the read is three-state so an
unreadable directory never counts as gone, and it has to stay gone across
readings 10 minutes apart and again at the act. "No session above is left to
own it" is read from koto, through the contract's fourth question, because
koto's routing is the only place a handover or a live owner above is
recorded; niwa's own finding is necessary but never enough. The message is
five fixed statements: the session the question went to is gone with no
session above to own it; the decision is the worker's again; read the
question back where it was raised; decide it within your own authority or
record it as open to a person and ask; nothing was answered, approved or
withdrawn for you. A worker waiting with no recorded question is never
covered: the owner answer is `none` and nothing is sent.

## Solution Architecture

### Overview

The feature adds an idle branch to the observer's decision step, a
three-state job-entry read, a parent-facts function supplied from the CLI
layer, a fourth question on the workspace-answers runner, and a request kind
on the observe act. No new process, store or delivery route is added.

### Components

- **`internal/jobstate` — `Presence`.** Three-state read of a session's job
  entry: `present`, `absent`, `unknown`.
- **`internal/cli` — `parentFacts`.** Loads the worker's lineage entry from
  the marker's workspace root by dispatch id; returns
  `ParentFacts{SessionID, Source, Presence}`; `SessionID` is empty unless the
  source is `observed`.
- **`internal/observe` — `DecideOrphan`.** Pure function over the worker's
  facts, its `ParentFacts`, its unstick state, the `question-owner` answer
  (when one was asked) and the clock. Returns a decision, a reason word, and
  the state update.
- **`internal/observe` — `UnstickState` fields.** `parent_session`,
  `parent_gone_since`, `told`.
- **`internal/observe` — reason table.** New rows: `mode-not-auto`,
  `parent-unknown`, `parent-live`, `parent-cant-tell`, `parent-gone-waiting`,
  `question-owner-unconfigured`, `no-open-question`, `owner-live`, `orphaned`,
  `already-told`, `not-idle`. The guide's table is rendered from it.
- **The answers runner (from tsukumogami/niwa#783) — `question-owner`.**
  Request and answer types, the identity and owner grammars, and the
  `question-owner-unconfigured` path.
- **`internal/cli` — the observe act.** `UnstickRequest.Kind` and
  `Identities`; `observeOrphanPrompt`; the `observe-orphan-return` check;
  `RecheckOrphan` in PreStop and PreDeliver; the `told` transitions.

### Key Interfaces

```go
// internal/jobstate
type Presence int
const (PresenceUnknown Presence = iota; PresencePresent; PresenceAbsent)
func Presence(jobsDir, sessionID string) Presence

// internal/observe
type ParentFacts struct {
    SessionID string           // empty unless Source is "observed"
    Source    string           // lineage link source
    Presence  jobstate.Presence
}
type OwnerAnswer struct {
    Answer     string   // orphaned | owned | none | undecided
    Identities []string // orphaned
    Owners     []string // owned
    Failure    string   // contract failure word, when the ask failed
}
type OrphanDecision struct {
    Decision string // leave-alone | ask-owner | act | would-act
    Reason   string
    State    UnstickState
    Tell     []string // identities to tell when Decision is act
}
func DecideOrphan(now time.Time, f Facts, p ParentFacts, st UnstickState,
    owner *OwnerAnswer, armed bool) OrphanDecision

// internal/observe, UnstickRequest
Kind       string   // "" (unstick) | "orphan-return"
Identities []string
```

`DecideOrphan` runs at most twice per worker per pass: once without an owner
answer, returning `ask-owner` when the parent is gone for good and a command
is configured, and once with the answer, returning `act`, `would-act` or
`leave-alone`.

### Data Flow

1. The pass classes the worker `turn ended waiting on someone, idle`.
2. `DecideOrphan` checks the mode answer (`mode-not-auto`), then
   `ParentFacts` (`parent-unknown`, `parent-cant-tell`, `parent-live`), then
   the wait on `parent_gone_since` (`parent-gone-waiting`).
3. Gone for good with no command configured: `question-owner-unconfigured`.
   Otherwise the runner asks `question-owner` inside the pass budget.
4. A failure word, `none`, or `owned` ends at that reason. `orphaned`
   filters out identities already `told`; none left is `already-told`.
5. The limits and the person window apply; an unarmed host records
   `would-act`.
6. The act runs with `Kind: orphan-return`: authority check, facts refusal,
   PreStop (authority, `RecheckOrphan`, mark `pending`), stop and settle,
   PreDeliver (authority, `RecheckOrphan`), resume with
   `observeOrphanPrompt`, ledger entry, then mark `told`.
7. The decision line carries the reason word, the parent's session id, the
   answer, the owners or identities, and the decider.

## Implementation Approach

### Phase 1: Parent facts

- `internal/jobstate`: `Presence` with tests for an empty jobs dir, an
  unreadable one, a full-id entry, a prefix entry, an undecodable entry and
  no entry.
- `internal/cli`: `parentFacts` over the lineage store, with tests for each
  link source and a missing entry.

### Phase 2: The idle decision

- `internal/observe`: `UnstickState` fields, `DecideOrphan`, the new reason
  rows and their guide rendering; `Watcher.decide` calling it for the idle
  class.
- Unit tests over an injected clock: the 9:59 and 10:00 boundaries, the
  reset on reappearance, a restart keeping `parent_gone_since`, the
  unknown read changing nothing, and each reason word.

### Phase 3: The owner question

- Depends on tsukumogami/niwa#783 landing.
- The `question-owner` request and answer types, grammars, the unconfigured
  path, and runner tests with a stub command (each answer, each failure,
  the pass budget).

### Phase 4: The act

- `UnstickRequest.Kind` and `Identities`, `observeOrphanPrompt`, the
  `observe-orphan-return` check, `RecheckOrphan`, the `told` transitions.
- Functional tests with a stub runner and a stub koto behind the command:
  the PRD's acceptance criteria, including both re-read points, the
  authority levels, the gates and the once-per-question cases.

### Phase 5: Guide and live check

- The session-watcher guide: the idle branch, the reason rows, the
  `question-owner` question and a reference command, once koto has the
  reads.
- The reviewer checks on a real host, after koto's reads exist.

## Security Considerations

**Untrusted command output.** The `question-owner` answer comes from a
workspace command that reads koto, so its output is untrusted. Three things
keep it from steering the worker. The message is a constant, so no answer
text reaches the session. The answer is parsed into a fixed type: an
`answer` from a closed set, `identities` matching
`<raiser session id>/<decision id>`, and `owners` matching the contract's id
grammar. Anything else reads `answer-unreadable` and sends nothing. Output
is capped at 64 KiB and the command at 20 seconds. Only grammar-checked ids
reach the decision line, so an answer can't write arbitrary text into the
record. A command that lies `orphaned` about a worker whose parent is
present can't cause a send, because niwa's own job-entry read has to find
the parent gone first, at the pass and again before the stop and the send.

**Waking a session.** The act stops and resumes a live worker, which is
the same power the unstick act already has. It runs only on an armed host,
under the attempt (3), daily (6 per 24 hours) and host (12 per hour)
limits, outside the 30-minute person window, and not on a worker with a
hold. Each question identity is told once. The `observe-orphan-return`
check refuses a worker that isn't its instance's dispatched session or
whose record can't be read. The difference from the unstick act is
deliberate: a dispatcher or person decider doesn't refuse the act. The
message grants nothing. A worker can only do what its own authority
already allowed, and for anything else it's told to ask a person, so
waking it can't widen what it may do.

**Forged inputs on the host.** The lineage entry that names the parent is
a file under the workspace root, which an agent in that workspace could
write. A forged entry would still need its source to read `observed`, the
named session's job entry to be absent across 10 minutes, and koto to read
the question's owner line as ended. Even then, the worst result is a
worker told to decide or ask a person about its own question. The job
entries and the unstick store sit under the user's home, which the
ephemeral-session guide already lists as places to deny agent writes. The
three-state read treats a directory it can't read as "can't tell", never
as gone.

**Data exposure.** Decision lines carry session ids, the parent's session
id, question identities, owner ids and the authority decider, and never
question text or command output. The `question-owner` request carries the
contract's fields plus the parent's session id and a time. These are
identifiers niwa's record already holds for other questions.

**Supply chain.** No new dependency. The command is configured in the
workspace's own `.niwa/workspace.toml`, with the same trust as the
contract's other commands. It runs with the contract's `path` and `env`
handling, which puts no credentials on its command line.

**Residual risk.** A command that answers `orphaned` falsely, for a parent
that koto would still read as live, can tell a worker its decision is back
too early, but only after niwa has seen the parent's session gone for 10
minutes. The cost is a worker deciding or asking a person sooner than its
coordinator would have answered. That's accepted and isn't escalated: the
command is the workspace's own, configured by its maintainer.
## Consequences

### Positive

- A worker left idle on a question to a deleted coordinator gets moving
  again without a person finding it, and without niwa deciding anything.
- Every existing safety on the act applies with no copy: the armed gate,
  the limits, the person window, the ledger entry and the question guard.
- The common case costs one file read: a present parent never reaches a
  command.
- The three-state job read fixes a read that conflated "can't read" with
  "gone", which other callers can adopt.

### Negative

- The feature does nothing until the contract and koto's reads land and a
  workspace configures `question-owner`.
- A workspace whose reap doesn't close koto anchors never sees a parent as
  ended, so its workers are never told.
- The act stops and resumes an idle worker to deliver a message, counting
  against the same limits as an unstick.
- The act's two re-reads re-ask `question-owner`, spending more of the
  30-second pass budget on a pass that acts.
- A crash between a send and its `told` mark can repeat the message once.

### Mitigations

- The unconfigured and no-reap cases fail safe and say so on the decision
  line (`question-owner-unconfigured`, `owner-live`), so a reader can tell
  why nothing was sent.
- The re-asks happen only on a pass that acts, and the host limit caps acts
  at 12 an hour.
- The repeated message is the same fixed text; a worker that already acted
  on it reads the question back and finds it settled.
