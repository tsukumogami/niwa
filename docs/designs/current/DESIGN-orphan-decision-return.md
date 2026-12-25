---
schema: design/v1
status: Current
problem: |
  A dispatched worker that records a question in koto for the session that
  dispatched it, and ends its turn to wait, waits forever once that session
  is deleted and nothing above it is left to own the question. The observer
  leaves idle sessions alone on purpose, so nothing notices. niwa needs to
  tell a parent that is gone for good from one stopped for a while, find out
  whether anything above or after it still owns the question without
  depending on koto, and record the message it would send the worker, while
  acting on sessions stays switched off.
decision: |
  A second, pure decision path in the observer's pass handles idle workers.
  niwa reads the worker's observed or keyed Claude parent from its lineage
  and the parent's job entry three ways (present, absent, unknown), and
  counts the parent gone for good after 10 minutes absent. Only then does it
  ask the workspace's question-owner command, the fourth question of the
  [session.answers] contract, which a koto-backed command answers orphaned,
  owned, none or undecided. On orphaned, niwa walks its own lineage above the
  parent and any live or unreadable ancestor vetoes. A would-send is recorded
  as a would-act / orphaned decision line, written only when the result
  changes, built from a ReturnRequest that names a fixed message. The
  delivery is a ReturnDelivery interface that nothing calls until acting
  returns.
rationale: |
  Each tool answers only what it records: niwa whether sessions still
  exist, koto whether a question exists and who owns it now, including a
  successor niwa never sees. Requiring both, with niwa's walk able to veto,
  keeps a koto answer from overriding niwa's record, and with koto absent
  niwa has no question to act on, so it leaves the worker alone. The common
  case costs one directory read and no line. Rejected: koto alone, niwa's
  lineage alone, the walk before the koto read, a request kind on the live
  unstick act, and a decision line every pass.
---

# DESIGN: orphan-decision-return

## Status

Current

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

### Decision 1: How niwa tells a parent gone for good from one stopped for a while

Claude Code keeps a session's job entry under `~/.claude/jobs/` while the
session is working, idle, finished or stopped, and removes it when the
session is deleted. niwa's reap already treats a missing job entry as a
deleted session (`removal.SessionListed`). That read is too coarse for this
feature: it returns "not listed" both for a deleted session and when the
jobs directory can't be read or the home directory can't be resolved, and a
wrong "gone" here takes a decision away from a live parent.

The worker's lineage entry names its parent through the `parent_session`
link, whose source says how niwa came by the id. Since root dispatches gained
caller keys, a worker a coordinator dispatches from the workspace root has a
`keyed` link, not an `observed` one, so a rule that accepts only `observed`
would never apply to the main case.

Key assumptions:

- Claude Code removes a job entry only when the session is deleted, never on
  stop, idle or finish. If that's wrong, a stopped parent could read gone;
  the wait narrows that and decision 2's koto read closes it.
- A background session resumed from the Agent View keeps its session id and
  its job entry.
- A parent named by an `observed` or `keyed` link is a niwa-launched
  background session on the same host, so its job entry is under the jobs
  root this observer reads.

#### Chosen: A checked three-state job-entry read for an observed or keyed Claude parent, gone for good after 10 minutes absent

`internal/cli` supplies the parent's facts. It loads the worker's lineage
entry by the dispatch id on the worker's marker and returns a parent only
when the `parent_session` link has an id, its source is `observed` or
`keyed`, and the parent's own lineage entry (reached through
`parent_dispatch`) records agent `claude`. A `keyed` link that carries a
`mapped_session_id` doesn't qualify: the parent dispatch beside it is
another session's. That link, any other source (`handed`, `mapped`,
`unverified`, `stripped`, `none`, or one this niwa doesn't know),
a missing parent entry, or another agent reads `parent-unknown` and the
worker is left alone. A lineage store that can't be read reads
`lineage-unreadable`.

For a parent it returns, it reads the job entry once with
`jobstate.ReadChecked` under the jobs root the watcher already resolves,
mapped to three values:

- `present`: the read succeeds, the entry decodes and names the parent's
  full session id;
- `absent`: the jobs root was listed and no directory named by the id, or a
  leading slice of it, holds a `state.json`;
- `unknown`: everything else, including an unresolved jobs root, a jobs
  root that doesn't exist or can't be listed, and an entry that exists but
  fails the checked read. A missing jobs root is `unknown` because deleting
  a session never removes the root.

The time of the first `absent` reading is kept in the worker's unstick state
as `parent_gone_since`, and that pass reads `parent-gone-waiting`. An
`absent` reading at least 10 minutes later means gone for good. `present`
clears the time and reads `parent-live`. `unknown` leaves it as it is and
reads `parent-cant-tell`. Only gone for good lets the worker go on to the
owner read.

Ten minutes is five passes at the default interval, long enough to ride out
a transient rewrite of a directory niwa doesn't own, and the same wait the
observer gives a dialog. Nothing is sent today, so the wait only governs
when the decision would be recorded.

#### Alternatives Considered

- **The pre-amendment draft as written (`observed` parents only).**
  Rejected: every worker a coordinator dispatches from the workspace root is
  `keyed`, so the main case would never qualify. It also read a missing jobs
  root as absent and didn't check the parent's agent, and a Codex parent
  never has a job entry, so it would eventually read as gone.
- **The observer's own marker and class for the parent.** Rejected: a
  marker exists only for parents this observer watches, and the pass removes
  it after the first gone or finished line, so later passes have nothing to
  read short of scanning the record.
- **koto's reading that the parent's anchor closed.** Rejected as the first
  check: it says nothing with koto absent and runs a command for every live
  parent. It stays as part of decision 2's owner read.
- **Gone on the first absent reading, as reap does.** Rejected: no guard
  against a transient absence, and the cost of a wrong "gone" is a decision
  taken from a live parent.
- **A 30-minute wait.** Rejected: it triples the worker's wait with no
  evidence that absences last that long.

### Decision 2: Where "no owner left" is read from, what koto's absence decides, and whether a worker with no recorded question is covered

The two facts that make up "no owner left" live in two tools. niwa knows
who dispatched whom and whether a session still exists. koto knows whether a
question exists, who it waits on now, and the handovers from an ended
session to the one that continues it; its routing climbs past ended sessions
to a live successor or the next dispatcher up. niwa records no successor at
all. koto learns a session ended only from its own store, and reads a
session missing from that store, or a workflow cancelled under a live
session, as ended.

niwa reads koto only through `[session.answers]`. A koto answer can add a
reason to leave a session alone and never overrides niwa's own record.

Key assumptions:

- koto's anchor for a session is named after the runner's session id, so the
  workspace command can find the position the worker's questions were raised
  from, across a resume or a successor. If that's wrong, the command finds no
  open question and answers `none`, so the worker waits; that's safe.
- A coordinator's koto anchor is closed when its session ends, by the
  workspace's on-reap command for a dispatched session. If a coordinator's
  dispatcher in koto is a person's chat whose anchor nobody closes, koto
  answers `owned` and nothing is recorded; that's a wait, not a wrong send.
- A successor that took the worker on is recorded in koto as a link koto's
  routing follows.

#### Chosen: Both sources in a fixed order, niwa's parent check, then koto's owner read through the hook, then niwa's ancestor walk as a veto

For an idle worker, on each pass:

1. **Parent check (niwa only).** Decision 1. A parent that is present,
   unknown or not yet gone for 10 minutes ends the decision here, after one
   directory read and with no command run.
2. **Owner read (koto, through the hook).** Only for a worker whose parent
   is gone for good, niwa asks the workspace's `question-owner` command, the
   fourth question of the `[session.answers]` contract. The request carries
   `owner: {parent_session_id, parent_gone_since}`. The answer is
   `orphaned` with the identities of the questions whose owner line has
   ended, `owned` with the owners koto would reach, `none` when the worker
   has no open question waiting on a session, or `undecided`. Only
   `orphaned` goes on. `owned` reads `owner-live` and names the owners, so in
   the handover case the record shows the question waiting on the successor.
   `none` reads `no-open-question`. An unconfigured question, a failed,
   timed-out, budget-skipped or unreadable run, and `undecided` all leave the
   worker alone with the contract's word and are asked again on a later
   pass.
3. **Ancestor walk (niwa only, on `orphaned` only).** niwa walks its own
   lineage above the parent through `parent_dispatch` links and reads each
   level's job entry the same three-state way. A present or unknown entry at
   any level reads `ancestor-live` or `ancestor-cant-tell` and leaves the
   worker alone; the line names the ancestor. The walk ends without a veto
   at a lineage root, at a link with no session id (`stripped`, `none`, a
   dispatch a person ran from a terminal) or at a dispatch not on record. An
   unreadable entry, a later schema version, a cycle or more than 32 levels
   reads `ancestor-cant-tell`, and so does an ancestor whose lineage entry
   records an agent other than Claude, since it has no job entry to read.
   Any link with a session id can veto, whatever its source; the walk only
   ever adds reasons to wait.

Only when all three hold does niwa record that it would tell the worker, for
the identities koto named.

**koto absent.** niwa decides from its own record, and on its own record the
decision is always to leave the worker alone. niwa keeps no record of a
question sent up, and its idle class holds every idle worker, so on niwa's
facts alone a stuck worker and a finished one look the same. The parent
check still runs, so a workspace without koto pays one directory read per
idle worker, and a worker whose parent is gone for good reads
`question-owner-unconfigured`. This isn't koto's absence overriding niwa:
niwa has no grounds of its own to send, so there's nothing to override. The
rule from the dialog path, that a missing koto is never a reason to leave a
session alone, is about a session niwa already has its own grounds to move.

**A worker with no recorded question is never covered.** That includes a
worker that asked in prose and ended its turn. koto answers `none` and the
worker is left alone. Covering it would be a general wake for idle sessions,
which is out of scope.

**What koto adds is a read, not a dependency.** koto gains a read-only
command, needing nothing from niwa, that lists for one session or anchor and
its predecessors each open question waiting on a session, with its identity,
its current addressee, and what koto's routing finds from that addressee: a
live owner (named) or none, with the sessions it climbed past. A workspace
command registered as `[session.answers.question_owner]` bridges the two: it
maps the request's `session_id` to the koto anchor, runs the read, and maps
the result to `orphaned`, `owned`, `none` or `undecided`. It exits non-zero
when koto isn't installed, which niwa reads as `answer-failed`. niwa never
runs koto for this.

#### Alternatives Considered

- **Parent check plus koto's owner read, no ancestor walk (the
  pre-amendment draft).** Rejected: koto reads a session missing from its
  store, or a cancelled workflow under a live session, as ended, so it could
  justify a send while niwa's own job entries show a live dispatcher above
  the worker. That would be a koto answer overriding niwa's record.
- **niwa's lineage walk only.** Rejected: niwa records no question and no
  handover. Sending when every ancestor is gone fails the handover and
  no-question cases; never sending fails the removed-coordinator case. The
  walk survives as the chosen option's veto, and with koto absent the chosen
  option reduces to its never-send form.
- **The walk before the koto read.** Rejected: under a live grandparent it
  skips the koto read, so in the handover case the record shows
  `ancestor-live` instead of the question waiting on the successor.
- **koto decides everything through the hook.** Rejected: it runs a command
  for every idle worker, live parent or not, and lets koto alone justify a
  send.

### Decision 3: The message, how a would-send is recorded, and the delivery interface

The observer records only. Acting, which covers sending a message into a
session, is deferred, and the delivery has to be an interface the acting path
fills when it returns. `Config.Unstick` is the observer's existing acting
function; package cli wires it to retask's stop-and-wake, which runs on any
armed host. Idle workers are common, and today the observer writes no
decision line for them.

Key assumptions:

- Acting returns as a function package cli supplies, as `Unstick` is today.
- A worker's unstick state is removed only with its marker, so what the
  observer keeps about it survives a restart and goes when the worker is
  reaped.

#### Chosen: A fixed message, change-only decision lines, and a request type with no caller

The message is one constant, `observe.OrphanReturnMessage`, with nothing
filled in per worker:

> This turn was started by niwa, not by a person. The session you sent your
> question to is gone, and no session above it is left to own the question.
> The decision is yours again. Read the question back from where you
> recorded it. Decide it within your own authority and carry on, or record
> it as open to a person and ask it. Nothing was answered, approved or
> withdrawn on your behalf.

It names neither the parent nor the questions, so no text a workspace
command returned reaches the worker, and a test compares it word for word.
It names niwa only to say the turn isn't a person's, which the worker needs
to know before it asks anyone anything.

Decision lines for idle workers are written only when something changes. The
unstick state gains an optional `orphan` note holding the last decision,
reason, parent, `parent_gone_since` and the identities. A pass writes a line
only when the decision, reason, parent or identities differ from the note.
No note is the starting point, so a worker with a live parent writes no line
and keeps no note. Leaving the idle class drops the note, which restarts the
10-minute wait if the worker goes idle again.

A would-send is a line with decision `would-act`, reason `orphaned`, and
three additive fields: `parent`, `message` (`orphan-return`, a name for the
message, never its text) and `identities`.

`internal/observe` gains the delivery's types and nothing that calls them:

```go
type ReturnRequest struct {
    Parent     string
    GoneSince  time.Time
    Identities []string
    Message    string // the message's name, "orphan-return"
}

type ReturnResult struct {
    Delivered bool
    Outcome   string // retask's state word, or a refusal word
}

type ReturnDelivery interface {
    DeliverReturn(ctx context.Context, m Marker, req ReturnRequest) ReturnResult
}
```

The pass builds a `ReturnRequest` for every would-send and renders the line
from it, so the record is exactly what the delivery would be handed. The
request carries the message's name, not its text; `observe.ReturnMessage`
maps a name to its constant and refuses any other, so a delivery can only
ever send niwa's fixed words. The interface is kept although nothing calls
it yet, because the acting path's contract is the point of this milestone:
it says what a delivery is handed and must report, and the tests build
against it. No
`Config` field holds a `ReturnDelivery`; the acting path adds one when it
returns, together with the gates that belong to sending (the act's limits,
the person-activity window, the authority check, a re-read of every fact just
before the send) and the record of what was told.

The once-per-question record, `told`, isn't built: nothing has been told,
and entries written now would be false and would block a real tell later. Its
shape is reserved for the delivery: keyed by identity and then by the kind of
act that told it, written after a delivered message, as the due-question
wake's draft (tsukumogami/niwa#822) expects.

#### Alternatives Considered

- **The pre-amendment five statements verbatim.** Rejected: they never tell
  the worker the turn is niwa's and not a person's.
- **A message naming the parent and the question identities.** Rejected:
  the identities come from a workspace command's answer, and no command text
  may reach the worker.
- **A decision line every pass.** Rejected: it adds a line per idle worker
  per pass, every 120 seconds, to a record bounded at 64 MiB.
- **A separate record kind for would-sends.** Rejected: a second parser
  branch for nothing a change-only decision line doesn't already give.
- **A request kind on `Config.Unstick`.** Rejected: `Unstick` is live on
  armed hosts and stops sessions through retask, so the orphan request would
  sit one branch away from waking a session.
- **A `Config.Return` field left nil.** Rejected: a field nothing sets and
  nothing calls is a hook in name only, and the acting path will want to add
  it beside its own gates anyway. The request type and interface give the
  next author the same contract without a dead field.
- **No seam until acting returns.** Rejected: without the request type the
  next author re-derives what the line already records.

## Decision Outcome

The three decisions split the question by who holds each fact. niwa answers
whether the parent and everything above it is gone, from its lineage and the
runner's job entries, and it does that for every idle worker at the cost of
one directory read. koto answers, only when niwa has found the parent gone
for good, whether the worker has an open question waiting on a session and
whether anything after the parent took it on, through a command the workspace
configures. A would-send needs all three: the parent gone for 10 minutes,
koto's `orphaned`, and no live or unreadable ancestor in niwa's lineage.
Every doubt on either side leaves the worker alone and is asked again on a
later pass.

The four cases the roadmap names come out as follows. A coordinator removed
with nothing above it: parent gone, koto `orphaned`, the walk reaches the
root, and the observer records `would-act` / `orphaned` with the parent, the
message name and the identities. A coordinator still running: one directory
read, no line written, nothing run. A coordinator handed over to
a successor: koto answers `owned` and the line names the successor. A worker
that recorded no question: koto answers `none` and the worker is left alone.
In a workspace without koto, nothing is ever recorded as a would-send.

What's recorded is what would be sent, and nothing sends it. The request type
and interface are the contract the deferred acting path implements, and the
message is fixed text that test and guide both read from one constant.

## Solution Architecture

### Overview

A second decision path in the observer's pass handles the class `turn ended
waiting on someone, idle`. It runs where `Watcher.decide` returns today for a
session on no dialog, after the in-flight and pending-wake recovery. It reads
the parent's facts through a function package cli supplies, keeps its timing
in the worker's unstick state, asks the workspace's `question-owner` command
only once the parent is gone for good, asks package cli for the ancestor walk
only on `orphaned`, and writes a decision line only when its result changes.
Its strongest result is `would-act` / `orphaned`, built from a
`ReturnRequest`. It never acts: the dialog path's `CanAct` and `Unstick` play
no part in it.

### Components

```
internal/observe
  orphan.go        DecideOrphan (pure), OrphanInput, OrphanNote,
                   ParentFacts, Presence, AncestorFacts, OwnerAnswer,
                   ReturnRequest, ReturnResult, ReturnDelivery,
                   OrphanReturnMessage, ReturnMessage, the new words
  watcher.go       Config.Parent, Config.Ancestors, Config.Owner;
                   Watcher.decideOrphan called from Watcher.decide
  unstick_store.go UnstickState.Orphan *OrphanNote
  record.go        DecisionLine.Parent, .Message, .Identities, .Owners,
                   .Ancestor (all omitempty)
  decide.go        decisionReasons gains the new rows
  answers.go       QuestionOwner = "question-owner"

internal/jobstate
  presence.go      ReadPresence(jobsDir, sessionID, uid) Presence: wraps
                   ReadChecked, after checking the jobs root is a
                   directory the user owns that only the user can write

internal/config
  session.go       [session.answers.question_owner]

internal/cli
  observe.go         wires Config.Parent, Config.Ancestors and Config.Owner
                     where Facts, PromptOwner and Answers are wired today
  observe_orphan.go  observerParent, observerAncestors (lineage store +
                     jobstate.ReadPresence, mapped to observe.Presence)
  answers.go         answerGate.owner: the question-owner run, request
                     owner object, answer words orphaned/owned/none/undecided

docs/guides/session-watcher.md  the orphan path, its words, the message,
                                the question_owner table and an example
```

### Key Interfaces

Facts package cli supplies:

```go
// observe.Presence; package cli maps jobstate.Presence onto it, so
// internal/observe imports nothing new.
type Presence int // PresenceUnknown, PresencePresent, PresenceAbsent

type ParentFacts struct {
    OK        bool     // false: the lineage store couldn't be read
    SessionID string   // "" when the lineage names no usable parent
    Presence  Presence // the parent's job entry
}

type AncestorFacts struct {
    Live    string // the first ancestor whose entry is present
    Unknown string // the first ancestor that couldn't be read, or "walk"
}

// in Config:
Parent    func(m Marker) ParentFacts
Ancestors func(m Marker, parent string) AncestorFacts
Owner     func(m Marker, parent string, goneSince, now time.Time) OwnerAnswer
```

`OwnerAnswer` carries the word (`orphaned`, `owned`, `none`, `undecided`),
the identities or owners, and, when the command didn't answer, the
contract's reason word and detail, as `AnswerVerdict` does. `Owner` nil, or a
workspace with no `question_owner` table, reads
`question-owner-unconfigured`.

The kept note:

```go
type OrphanNote struct {
    Decision   Decision       `json:"decision"`
    Reason     DecisionReason `json:"reason"`
    Parent     string         `json:"parent,omitempty"`
    GoneSince  time.Time      `json:"parent_gone_since,omitzero"`
    Identities []string       `json:"identities,omitempty"`
}
```

The contract question, as `DESIGN-session-workspace-answers.md` reserves it:

```json
{"schema": "niwa.session.question/v1", "question": "question-owner",
 "session_id": "...", "dispatch_id": "...", "workspace_root": "...",
 "instance": "...",
 "owner": {"parent_session_id": "...", "parent_gone_since": "..."}}
```

```json
{"schema": "niwa.session.answer/v1", "question": "question-owner",
 "session_id": "...", "answer": "orphaned",
 "identities": ["<raiser session id>/<decision id>"]}
```

`owned` carries `owners` instead of `identities`. Each list holds at most 32
entries, each identity must match `<session id>/<decision id>` and each owner
must be a bare name; anything else reads `answer-unreadable`. The answer
echoes `question` and `session_id` and carries no `call_id`; a request for
this question has none. The optional `open` list the reserved shape allows is
not sent by this path and is ignored on an answer.

The would-send line:

```json
{"t": "...", "kind": "decision", "session": "...",
 "class": "turn ended waiting on someone, idle",
 "decision": "would-act", "reason": "orphaned", "attempts": 0,
 "parent": "...", "message": "orphan-return",
 "identities": ["<raiser session id>/<decision id>"],
 "answers": ["question-owner=orphaned"]}
```

### The word table

| Word | Decision | Meaning |
|------|----------|---------|
| `lineage-unreadable` | `cant-tell` | the worker's lineage entry couldn't be read |
| `parent-unknown` | `leave` | the lineage names no parent niwa can check: no link, a source other than `observed` or `keyed`, or a parent that isn't a Claude session |
| `parent-live` | `leave` | the parent's job entry is present |
| `parent-cant-tell` | `cant-tell` | the parent's job entry couldn't be read |
| `parent-gone-waiting` | `leave` | the parent's job entry is absent, for less than 10 minutes |
| `question-owner-unconfigured` | `leave` | no `question_owner` command is configured, so niwa has no record of a question |
| `no-open-question` | `leave` | the command answered `none` |
| `owner-live` | `leave` | the command answered `owned`; the line names the owners |
| `ancestor-live` | `leave` | a session above the parent still has its job entry; the line names it |
| `ancestor-cant-tell` | `cant-tell` | a session above the parent couldn't be read or isn't a Claude session, or the walk couldn't finish |
| `orphaned` | `would-act` | the parent and everything above it is gone and koto reads the question as owned by nobody |
| `state-unreadable` | `cant-tell` | the worker's unstick state couldn't be read |

The contract's failure words (`answer-failed`, `answer-timeout`,
`answer-undecided`, `answer-unreadable`, `answers-config-unreadable`) keep
the rows the contract gives them.

### Data Flow

1. The pass classes the worker `turn ended waiting on someone, idle`.
   `Watcher.decide` reads its unstick state (an unreadable state writes a
   `state-unreadable` line when the note can't say it already did, which is
   once per observer run) and, after recovery, calls `decideOrphan`.
2. `Config.Parent(m)`. Not OK: `lineage-unreadable`. No parent:
   `parent-unknown`. Present: `parent-live`, clear `GoneSince`. Unknown:
   `parent-cant-tell`, keep `GoneSince`. Absent: set `GoneSince` if zero;
   under 10 minutes, `parent-gone-waiting`.
3. Gone for good: `Config.Owner(...)`, inside the pass's answer budget.
   The pass makes these asks after every dialog decision in the pass, so a
   crowd of orphaned workers can't use up the budget a dialog's answers
   need; a worker the budget can't reach reads `answer-timeout` and goes
   first next pass. Anything but `orphaned` ends with its word.
4. `orphaned`: `Config.Ancestors(m, parent)`. A live ancestor:
   `ancestor-live`; an unknown one: `ancestor-cant-tell`.
5. Otherwise build `ReturnRequest{Parent, GoneSince, Identities,
   OrphanReturnMessage}` and decide `would-act` / `orphaned`.
6. Compare decision, reason, parent and identities with `st.Orphan`. A
   result of `parent-live` or `parent-unknown` with no note is the normal
   state of an idle worker: it writes no line and keeps no note. Any other
   change writes the line and the note, and a return to `parent-live` or
   `parent-unknown` from a kept note writes its line and drops the note. No
   change writes only a changed `GoneSince`. A worker in any other class
   drops its note.

## Implementation Approach

### Phase 1: The decision and its record

`internal/observe/orphan.go` with `DecideOrphan`, the types, the message
constant and the words; `OrphanNote` on the unstick state; the line's new
fields; the reason rows; the watcher's call from `decide` with change-only
writing. The `Config` functions are nil-safe: a nil `Parent` reads as no
parent, which writes nothing, so no existing test changes.

Deliverables:
- `internal/observe/orphan.go`, `orphan_test.go` (the table, one row per
  word, and the message compared word for word)
- `watcher.go`, `unstick_store.go`, `record.go`, `decide.go`
- `watcher_orphan_test.go`: the four evidence cases, koto absent, the
  10-minute wait across a restart, change-only lines, and that a would-send
  starts no act on an armed host with `Unstick` set

### Phase 2: The facts and the contract question

`jobstate.ReadPresence`; package cli's parent and ancestor functions over the
lineage store; `[session.answers.question_owner]` in config; the
`question-owner` run on the existing answer gate's runner and budget.

Deliverables:
- `internal/jobstate/presence.go` and tests (missing root is unknown)
- `internal/cli/observe_orphan.go` and tests (sources, agent, walk ends,
  cycle and depth)
- `internal/observe/answers.go` (`QuestionOwner`), `internal/config/session.go`,
  `internal/cli/answers.go` and tests
- `internal/cli/observe.go`: wiring the three functions
- `test/functional/features/session-watcher-orphan.feature` with a stub
  answer command

### Phase 3: The guide

`docs/guides/session-watcher.md` gains the orphan path, the rendered word
table, the message, the `question_owner` table and an example command that
answers from a file, and says that nothing is sent.

Outside niwa, and not blocking this build: koto's read-only owner read, the
workspace's bridge command, and closing a chat's koto anchor when the chat
ends. Until those land, a workspace records `question-owner-unconfigured` and
never a would-send.

## Security Considerations

**What it does to sessions.** Nothing. The path reads files and runs one
workspace command, and its strongest outcome is a line on the observer's
record. It holds no reference to `Config.Unstick` and takes no `CanAct`, so
an armed host behaves exactly as an unarmed one for this path; a test pins
that. A forged "orphaned" today costs a misleading record line, not an act.

**Untrusted input from the workspace command.** The `question-owner` answer
is a workspace program's output and is read under the contract's existing
rules: at most 64 KiB, exactly one JSON object, a closed set of answer words,
echoed `question` and `session_id`. This path adds its own checks: at most 32
identities or owners, each identity matching `<session id>/<decision id>`,
each owner a bare name. Anything else reads `answer-unreadable` and leaves
the worker alone. Identities and owners reach the record as data, shown and
never acted on, and never reach the worker: the message is a constant with
no fields. The command runs on the existing runner with its fixed
environment, per-command limit and pass budget, so a hanging or flooding
command costs at most the budget and a leave.

**Files a worker could write.** Every fact this path reads is a file on
the worker's own host: the lineage store under the workspace root, Claude
Code's jobs directory, the observer's unstick state under `~/.niwa/`, and
koto's store, which the worker writes to by design when it records and
cancels its own questions and workflows. The three conditions are
therefore not independent against a worker that wants to forge them. On a
host that doesn't deny workers writes to these places, a worker can delete
its parent's job entry, edit its lineage or unstick state, or shape koto's
answer, and get a would-send line recorded about itself. What it can't do
today is make anything happen: nothing reads the line to act, and the
message names no authority, so even when delivery returns it tells the
worker to decide within the authority niwa's record already gives it.
Forging an entry so a session reads live only leaves the worker alone.

The job-entry read itself is the existing checked read: it opens
`state.json` without following symlinks and without blocking, reads only a
regular file the user owns, and caps its size. `ReadPresence` adds a check
that the jobs root is a directory the user owns and that no one else can
write; anything else reads `unknown`.

**The workspace command and its configuration.** The `question_owner`
command decides what `orphaned` means, so it carries the same trust as the
other three answer commands: it's named in `.niwa/workspace.toml` at the
workspace root, which is on the guide's deny-write list, and the guide's
advice to keep the program outside every instance applies. The guide's
example command answers from a file; that file goes outside every instance
for the same reason. The koto read the bridge runs is read-only by design.

**Load on the pass.** The `question-owner` asks run after the pass's dialog
decisions, inside the existing 30-second budget, so they can delay each
other but never a dialog's answers. A worker writes a line only when its
result changes, and the result changes only when a fact does, so a worker
can't flood the record faster than it can change its own facts.

**A false line read by a person.** A forged `orphaned` line could lead a
person to act on a coordinator that's still running. The line names the
parent, so the person can check its session before acting, and the guide
says the line is the observer's reading, not a verified fact.

**Paths built from recorded values.** The parent's and ancestors' session
and dispatch ids come from lineage entries. They're used only after the
existing bare-name checks (`lineage` validation, `jobstate.ReadChecked`'s
refusal of separators and dot names), so no recorded value can name a path
outside the jobs directory or the lineage store. The walk stops at 32 levels
and on a repeated dispatch id.

**Data exposure.** The request to the workspace command carries the
worker's and parent's session ids, the dispatch id, the workspace and
instance paths and a time, the same kind of facts the other three questions
already send. No question text is read or recorded; the record holds
identities and owner names. The record and the unstick state keep their
existing private permissions.

**Residual risk.** The safety case for sending is deferred with the
sending. Every fact the decision rests on can be written by a worker on a
host that doesn't deny it, so the record can be made to say niwa would tell
a worker something untrue. That's acceptable while the line is only read,
and it's a hard prerequisite for the acting path: delivery must not ship
until the facts it sends on are ones a worker can't write, or until it has
another check that doesn't rest on them. The same open question already
holds acting back on the dialog path (person-versus-agent attribution
resting on caller-controlled values, tsukumogami/niwa#920).

## Consequences

### Positive

- A worker abandoned by a deleted coordinator shows up on the record, with
  its parent and the questions involved, for the first time.
- The common case costs one directory read and no line, so the record and
  the pass budget stay as they are.
- Each tool answers only what it records. niwa never reads koto's store, and
  koto gains a read that knows nothing of niwa.
- The acting path inherits a finished decision, a fixed message and a request
  type; it adds only the sending and its gates.

### Negative

- In a workspace without koto, or before the koto read and the workspace's
  bridge command exist, nothing is ever recorded as a would-send.
- A coordinator that koto still reads as open, such as one dispatched from a
  person's chat whose anchor nobody closes, keeps its workers waiting.
- A long-lived ancestor that koto no longer routes to keeps the worker
  waiting for that ancestor's lifetime.
- A parent whose lineage link is `handed`, `mapped`, `unverified` or
  `stripped`, or that isn't a Claude session, is never checked.
- For a worker whose parent is gone for good, the workspace command runs
  every pass until something changes.

### Mitigations

- `question-owner-unconfigured` is recorded once per worker whose parent is
  gone for good, so a workspace can see the feature is idle and why.
- `owner-live` and `ancestor-live` lines name the session holding the worker,
  so a person can close or remove it.
- `parent-unknown` is written only when it changes from a kept note, and the
  guide says which sources are checked.
- The command runs inside the existing 30-second pass budget, where a
  skipped run is a leave. If that budget comes under pressure, the next step
  is to reuse the last answer while niwa's facts are unchanged.
