---
schema: design/v1
status: Current
problem: |
  The session watcher's decision table reads three facts that only niwa
  keeps (mode, wait record, last person activity). A workspace whose own tools
  know more has no way to feed an answer in. Adding one means running a
  workspace's command from inside the observer, unattended, as an extra input
  to the same table and the same act-path re-reads, without opening a second
  decision path, slowing a pass past its interval, or letting any failure push
  a session forward.
decision: |
  An answer gate in package cli runs after observe.Decide, only when the
  decision would get a session moving (act or would-act, nobody-there), and
  again in retask's PreStop and PreDeliver hooks after the existing checks.
  It asks mode, then reason-gone for a recorded hold or leave-standing when
  there is none, through commands configured per question under
  [session.answers.*] in .niwa/workspace.toml. Each command gets one JSON
  request on stdin (niwa.session.question/v1) and returns one JSON answer on
  stdout (niwa.session.answer/v1), run by a runner shared with
  before_remove. A command's hold and the dialog's call id live in the
  existing unstick state; holds and failed runs become leave, and an
  unreadable answer or configuration becomes cant-tell, with new reason
  words, and decision lines name the question and command.
rationale: |
  Placing the gate after every existing row means a command can only turn an
  act into a leave, so niwa's own rows, limits, armed gate and authority check
  keep their meaning, and with nothing configured the gate is a pass-through
  that starts no process. Asking only at the point of acting keeps runs to
  the few sessions about to move and inside a 30 s pass budget. JSON carries
  the closed answer words, the echo and a reason that exit codes can't, and
  stays writable from a shell script. Reusing the before_remove runner and
  the unstick state avoids a second process runner and a second store.
upstream: docs/prds/PRD-session-workspace-answers.md
decision_provenance: inline-resolved
---

# DESIGN: session-workspace-answers

## Status

Current

## Context and Problem Statement

niwa's observer (`niwa observe run`) passes over dispatched sessions every 120
seconds. For a session standing on a permission prompt or a question dialog it
builds a `DecideInput` and calls `observe.Decide`, a pure function in
`internal/observe/decide.go`. The facts it decides from come through one seam:
`Config.Facts`, which package cli sets to `observerFacts`
(`internal/cli/observe.go`). That function reads the session's
`niwa.session.facts/v1` document and returns `SessionFacts{Mode, Wait,
LastPersonActivity}`. On an armed host an `act` runs `niwa retask` as the
`observe` caller; retask's `PreStop` and `PreDeliver` hooks check the armed
marker, then niwa's authority check for the point `observe-unstick`, then
`observeFactsRefusal`, which reads the facts again and hand-copies the
fact-dependent rows of `Decide`.

The PRD asks for three named questions about such a session, `mode`,
`leave-standing` and `reason-gone`, each answered by niwa as today and each
optionally pointed at a command in the workspace's `.niwa/workspace.toml`. A
command can only hold a session back or retire a reason it gave itself; it
never replaces niwa's own answer and never answers a dialog. Anything a command
can't settle (a non-zero exit, a timeout, a start failure, unreadable or
oversize output, an answer for another session or dialog, `undecided`, or an
unparseable configuration file) leaves the session standing with a named reason
word, counts no attempt, and is decided again next pass.

That creates several technical problems the code doesn't solve today:

- **Running a process from the observer.** The `internal/observe` package is
  forbidden by `import_test.go` from starting processes or importing
  `internal/cli`. The only process runner of this kind is the
  `[session.before_remove]` gate in `internal/cli/removal_gate.go`, which
  answers with its exit status alone and is tied to removal.
- **Dialog identity.** The kept state (`UnstickState` in
  `internal/observe/unstick_store.go`) knows a dialog only by its class and
  first-seen time, so two permission prompts in a row look like one dialog.
  The PRD requires a leave to cover only the dialog it was asked about, and
  the request to name that dialog's call.
- **A recorded reason that survives restart.** A command's `leave` reason must
  be kept with the session's unstick state and read back on later passes.
- **When to ask.** A command is asked only for a session niwa's own rows would
  otherwise get moving (`act` or `would-act` with reason `nobody-there`). The
  act path's re-reads before the stop and before the wake run under the
  instance lock and must ask again.
- **Time.** Passes are serial; one pass may spend at most 30 seconds on answer
  commands, each run is capped at its own limit (5 s default, 20 s maximum),
  and sessions skipped for budget go first next pass.
- **Record.** Decision lines (`DecisionLine` in `internal/observe/record.go`)
  have no field for a question or a command; the new reason words must join
  the `decisionReasons` table that renders the guide's reason table.

## Decision Drivers

- **One decision path (PRD R10).** Answers must enter the existing decision
  table and the existing act-path re-reads, so the authority check, the limits,
  the person window, the dialog wait and the armed gate all still apply in
  their current order. No second place decides a session.
- **Nothing configured means no change (R3).** With no `[session.answers]`
  table, the decision lines, reason words, timing and acts must be
  byte-for-byte today's, and no process starts. Existing tests must pass
  unchanged.
- **Additive only (R5).** A command can add `interactive` or a `leave`
  reason, or drop a reason it gave earlier. Nothing it says can drop niwa's own
  interactive or wait-record hold.
- **Fail safe (R9).** Every failure leaves the session alone with its own
  reason word, and never reads as a reason having gone. A failed run is
  `leave`; an answer or configuration that can't be read is `cant-tell`,
  like every other unreadable word.
- **Bounded time and output (R14, R15).** 5 s default, 20 s maximum per run,
  30 s per pass, process-group kill, 64 KiB read, 200-byte sanitized quote.
- **A contract an outsider can implement (R6, R12, R16).** The wire format must
  be simple enough for a shell script, versioned, and documented with a
  copyable example.
- **Package boundaries.** `internal/observe` stays free of process starts;
  command running lives in package cli, as `before_remove` does.
- **Reuse over new machinery.** The `before_remove` runner's mechanics (sh -c
  from the workspace root, fixed environment, process group, scrubbed quote)
  are already reviewed; sharing them beats a second copy.
- **Workspace trust only (R13).** Commands come only from the workspace
  configuration file, read per pass, never from a plugin.

## Considered Options

### Decision 1: Where answers enter the decision

Resolved inline.

The watcher decides a session with `observe.Decide`, a pure function over
`DecideInput`, and the act path checks the same facts again in retask's
`PreStop` and `PreDeliver` hooks through `observeFactsRefusal`. The PRD
requires answers to join that table and those re-reads (R10), to be asked only
when niwa's own rows would get a session moving (`act` or `would-act`,
reason `nobody-there`), and to leave every existing check in its current
order. The observe package can't start processes.

Key assumptions:

- The kept-state read that supplies a recorded command reason is available
  where the gate runs (Decision 3 provides it).

#### Chosen: An answer gate after Decide, called through a Config callback

`observe.Config` gains an `Answers` function that package cli supplies. The
watcher calls it only when `Decide` returns `act` or `would-act` with reason
`nobody-there`. Its verdict is either "carry on" or "leave, with this reason
word and detail"; a leave rewrites the pass's decision to `leave` before the
decision line is written and before any act starts. Retask's `PreStop` and
`PreDeliver` hooks call the same cli function after `observeFactsRefusal`, so
the re-reads before the stop and the wake ask the same questions. With no
callback set, or no `[session.answers]` table, the gate returns "carry on"
without starting anything, which keeps today's output exactly. Because the
gate sits after every existing row, the unreadable-fact rows, limits, person
window, dialog wait, armed gate and authority check run as they do now, and an
answer can only turn an act into a leave.

#### Alternatives Considered

- **Answer fields in `SessionFacts`, filled by `observerFacts`.** Rejected:
  it would run commands for every session on a dialog on every pass, including
  ones niwa already leaves, which the PRD forbids and the 30-second budget
  can't afford, and `Facts` doesn't receive the dialog's call identity.
- **New rows inside `Decide` fed by answers fetched beforehand.** Rejected:
  the same over-asking, and `Decide` would depend on IO done before anyone
  knows whether it matters.
- **A check in the actor only.** Rejected: an unarmed host records
  `would-act` without reaching the actor, so the record would disagree with
  what an armed host does.

### Decision 2: Wire format and runner

Resolved inline.

The PRD requires a closed set of answer words per question, an echo of the
session and dialog, a free-text reason, a contract version, and a contract a
shell-script author can implement (R5, R6, R12, R16). The only runner niwa has
for workspace commands is the `[session.before_remove]` gate, which answers
through its exit status.

Key assumptions:

- A command author doesn't need `jq`; the guide's example uses `printf` only.

#### Chosen: JSON on stdin and stdout, run through a shared runner

The request is one JSON document on stdin, kind `niwa.session.question/v1`,
and the same key facts are set as environment variables so a trivial script
can branch without parsing JSON. The answer is one JSON document on stdout,
kind `niwa.session.answer/v1`, and exit 0 is required. The runner is
extracted from `removalGate.exec` into a shared `runWorkspaceCommand` in
package cli: `/bin/sh -c` from the workspace root, a fixed environment plus
the names the setting lists, its own process group killed on timeout, a
500 ms wait delay, at most 64 KiB of stdout read, and stderr kept only for the
last line of a failure's detail. The before_remove gate moves onto the same
runner with no change in behavior.

#### Alternatives Considered

- **Exit codes as answers.** Rejected: no room for a reason or the echo.
- **A text line such as `leave: <reason>`.** Rejected: fragile to parse and
  to extend within one version.
- **A long-running answer service on a socket.** Rejected: a daemon per
  workspace, and no precedent in niwa.

### Decision 3: Dialog identity and the kept reason

Resolved inline.

The kept state (`UnstickState`, schema `niwa.observe.unstick/v1`) identifies a
dialog by class and first-seen time. The PRD requires a leave to cover only
the dialog it was asked about, two prompts in a row on different calls to be
different dialogs (R7), and a command's reason to survive a restart (R8).

Key assumptions:

- `sources.ReadPendingCalls` returns the same call id for the same open
  call on every read. `readPending` today returns only whether a call is
  open; it's changed to return the dialog's call id as well: the question tool's call for a question dialog, otherwise the first open call. A dialog whose pending call can't be read is identified by class and
  first-seen time as today, and its requests carry an empty `call_id`.

#### Chosen: Call id and an answer hold in the unstick state

`UnstickState` gains two `omitempty` fields: `call_id`, the pending call's id
from `sources.PendingCall.ID`, and `answer_hold`, holding the question, the
command as configured, the sanitized reason, the call id and the time it was
set. `onDialog` treats a changed call id as a new dialog for answers only:
it drops `answer_hold` and `AnswerReleased`, even when the class is unchanged,
and leaves `first_seen` alone for a question dialog, so niwa's own dialog wait
is timed the same whether or not anything is configured. A permission prompt
that is another one starts `first_seen` again and drops both answers, on the
same call too (Decision 6 of DESIGN-session-unstick-dialog.md). `offDialog`
drops both. The schema name stays the same: older readers
ignore the fields, and older files read as having none.

#### Alternatives Considered

- **A separate answers store per session.** Rejected: a second file to keep
  in step with the unstick state, with its own lock and cleanup.
- **Keep class plus first-seen time.** Rejected: fails the two-prompts case.
- **Bump the schema to v2.** Rejected: nothing needs it, and a downgrade
  would discard every session's state.

### Decision 4: Configuration, time budget and plugins

Resolved inline.

The PRD puts the setting in `.niwa/workspace.toml` beside
`[session.before_remove]`, lets a workspace configure each question alone
with its own time limit, caps runs at 5 s by default and 20 s at most, caps a
pass at 30 s of command time, and excludes plugins (R4, R13, R14).

Key assumptions:

- An overlay merges `[session.answers]` the way it merges
  `[session.before_remove]`.

#### Chosen: One table per question, loaded per pass, with an exact budget

Three tables, `[session.answers.mode]`, `[session.answers.leave_standing]`
and `[session.answers.reason_gone]`, each with `command`, `timeout`, `path` and
`env`. A table key is the question's name with `_` for `-`; the owner
question (PRD R17), when its first caller adds it, is
`[session.answers.question_owner]` with the same keys. They're validated by the existing `checkTimeout` and env-name checks
(timeout above 0 and at most 20 s) and deep-copied as `before_remove` is. The
observer loads a workspace's configuration at most once per pass, cached by
workspace root and dropped when the pass ends, so an edit takes effect on the
next pass. The gate holds a 30-second budget per pass and starts a run only
when that run's whole time limit fits in what's left. A session refused for
budget goes onto an in-memory list and is asked first next pass; a restart
empties the list, which only delays a session. The list holds asks of any
question in the order they were skipped. A pass asks that list first, then
its new dialog questions, then any new `question-owner` asks, so an owner
ask only spends what the dialog questions leave but a skipped one isn't
pushed back behind them again. niwa reads answering commands
from this file and nowhere else.

#### Alternatives Considered

- **One command for all three questions.** Rejected: a workspace couldn't
  configure one question alone, and every question would share one limit.
- **Commands declared by plugins under a namespaced key.** Rejected: a
  plugin release would change what runs unattended without anyone reviewing
  the workspace file.
- **A persisted skip list.** Rejected: a file for a fairness detail that a
  restart harmlessly resets.

## Decision Outcome

The four choices fit together as one small gate. The watcher decides each
session exactly as it does today. Only when the result would get a session
moving does it call the answer gate, which package cli supplies. The gate loads
the workspace's `[session.answers]` tables for this pass. It reads the
session's kept answer hold and asks, in order: `mode`; then `reason-gone`
when a hold is recorded for this dialog's call, or `leave-standing` when none
is. Each question goes to the shared runner as a JSON request on stdin, and
the gate reads one JSON answer back. A leave, an `interactive`, a kept hold or
a failed run turns the decision into `leave` with a reason word, an answer or
configuration that can't be read turns it into `cant-tell`, and the decision
line names the question and the command. A `gone` drops the hold, and
the session goes on to act on that same pass. The act path asks the same gate
again before the stop and before the wake. Since the gate only ever subtracts
acts, niwa's own rows, limits and authority check keep their meaning. With
nothing configured, the gate is a pass-through that starts no process.

### Implicit decisions

Two choices in the text above could have gone another way. Both are recorded
here.

- **`mode` is asked before the hold questions.** It could have come last.
  Asking it first means an interactive answer settles the session with one
  run, and it matches the order of niwa's own rows, where `interactive`
  comes before `held`.
- **After `gone`, `leave-standing` isn't asked again for that dialog.** It
  could have been. Asking again would let a `leave-standing` command that
  still says `leave` re-hold the dialog at once, so `reason-gone` could never
  release it. The release sticks for that call, on later passes and in the
  act, until the session leaves the dialog; `mode` is still asked.

## Solution Architecture

### Overview

A new answer gate in package cli sits between `observe.Decide` and the
decision line, and between `observeFactsRefusal` and the act in retask's
hooks. It runs workspace commands through a runner shared with the
`before_remove` gate and keeps a command's reason in the existing unstick
state.

### Components

- **`internal/config/session.go`**: `SessionAnswersConfig` with `Mode`,
  `LeaveStanding` and `ReasonGone`, each a `SessionAnswerCommand{Command, Path,
  Timeout, Env}`; validation in `validateSessionDeclaration`; deep copy in
  `internal/vault/resolve/deepcopy.go`.
- **`internal/cli/workspace_command.go`** (new): `runWorkspaceCommand(ctx,
  spec) (result, error)`, extracted from `removalGate.exec`, with stdin, a
  stdout cap and the process-group kill. `removal_gate.go` calls it.
- **`internal/cli/answers.go`** (new): the gate.
  `answerGate.decide(m Marker, d Dialog, st UnstickState) AnswerVerdict`
  loads configuration through a per-pass cache, builds requests, runs
  commands, parses answers, applies the rules below, and keeps the budget and
  the skip-first list. It never writes the kept state: its verdict says
  whether to set or drop the hold, and the watcher applies that to the state
  it already holds for the session, before the save it already makes, so no
  second writer can race it.
- **`internal/observe/watcher.go`**: `Config.Answers func(Marker, Dialog,
  UnstickState, time.Time) AnswerVerdict`, called in the dialog path after
  `Decide` when the result is `act` or `would-act` with `nobody-there`, and
  `Config.PassBegin func(time.Time)` and `Config.PassEnd func()`, called at
  the start and end of `Pass` so the gate can reset its budget and cache. The
  pass gate's state (budget, cache, skip-first list) is touched only from the
  pass's own goroutine. The watcher builds the `Dialog{Kind, CallID,
  FirstSeen}` from the pass's snapshot: the kind from the class, the call id
  from the call id `readPending` now returns, the first-seen time from
  the kept state.
- **`internal/observe/unstick_store.go`**: `CallID`, `AnswerHold` and
  `AnswerReleased` fields, with `onDialog` and `offDialog` handling them.
  `AnswerReleased` records the dialog whose hold a `gone` dropped (its call
  id, or its class and first-seen time when the call id is empty); it's
  cleared when the dialog changes. `settleAct`, which clears `Class` and
  `FirstSeen` without going through `offDialog`, clears these three as well.
  A verdict's `DropHold` also sets `AnswerReleased`.
- **`internal/observe/decide.go`**: the reason words `workspace-held`,
  `answer-failed`, `answer-timeout`, `answer-unreadable`,
  `answer-undecided` and `answers-config-unreadable`, each with a row in
  `decisionReasons` carrying the decision in the word table below, which
  renders the guide's table.
- **`internal/observe/record.go`**: `DecisionLine` gains `question`,
  `command`, `detail` and `answers` (all `omitempty`). `answers` lists every
  answer word the decision consulted, as `question=word` pairs, so a line
  that acted because a command said `auto`, `go` or `gone` shows that too.
- **`internal/cli/observe_unstick.go`**: the `check` closure calls the gate
  after `observeFactsRefusal` and turns a leave into a
  `retaskHookRefusal{Reason, Detail, Question, Command}`; `UnstickResult`
  gains `Question`, `Command`, `Detail` and `Answers` (the `question=word`
  pairs the act's gate consulted), and `settleAct` copies them onto the
  decision line. The hooks don't use the pass gate: `PreStop` and
  `PreDeliver` each build an act gate of their own, with its own
  configuration load, its own registry read and its own 20 s budget, and
  nothing shared with any pass. One budget shared by both hooks would let a
  question whose timeout is the whole 20 s pass `PreStop` and then always
  fail `PreDeliver` after the session was stopped, leaving it stopped with
  no wake until `wake-stale`. Acts run on the actor's goroutine, alongside the rest of the
  pass and possibly past its end, so sharing the pass gate would race. `UnstickRequest` gains `CallID`, set
  from the pass's `Dialog`, and the gate loads the session's kept state
  read-only from the unstick store, so the hooks have what the pass had. The
  act path never sets or drops a hold: a leave there refuses the act, and the
  next pass records what the command says. `Decide` is also called from the
  actor's pending-wake finish (`finishPending`); an act started there goes
  through the same hooks, so the gate runs on it too, and its decision line
  takes `question` and `command` from the hook's refusal the same way. A
  finish act (`UnstickRequest.Finish`) delivers a wake owed after a stop that
  already ended the dialog, and it may carry no call id, so its gate asks
  `mode` only and never asks `leave-standing` or `reason-gone`.
- **`docs/guides/session-watcher.md`**: a "Workspace answers" section holding
  the contract and a copyable example command.

### Key Interfaces

Configuration:

```toml
[session.answers.leave_standing]
command = ".niwa/answers/engine.sh"   # keep the program outside every instance
timeout = "5s"          # optional; >0 and <=20s
path = "/usr/local/bin:/usr/bin:/bin" # optional; PATH for the run
env = ["ENGINE_URL"]    # optional; names passed through
```

Environment of every run: `PATH` (from the setting's `path`, or the fixed
default), `HOME` (from the user database), the listed names, and
`NIWA_ANSWER_CONTRACT=1`, `NIWA_QUESTION`, `NIWA_SESSION_ID` and
`NIWA_DISPATCH_ID`. The working directory is the workspace root.

Request on stdin:

```json
{
  "schema": "niwa.session.question/v1",
  "question": "leave-standing",
  "session_id": "4b1c...",
  "dispatch_id": "d-20261212-...",
  "workspace_root": "/home/me/ws",
  "instance": "/home/me/ws/ws-3",
  "dialog": {"kind": "question", "call_id": "toolu_01...", "first_seen": "2026-12-12T03:00:00Z"},
  "hold": null
}
```

`dialog.kind` is `permission` or `question`. For `reason-gone`, `hold` is
`{"question": "leave-standing", "command": "...", "reason": "..."}`.

Answer on stdout, exit 0:

```json
{"schema": "niwa.session.answer/v1", "question": "leave-standing",
 "session_id": "4b1c...", "call_id": "toolu_01...",
 "answer": "leave", "reason": "engine waits on a person's review"}
```

The allowed `answer` words: `mode` takes `interactive`, `auto` or
`undecided`; `leave-standing` takes `leave`, `go` or `undecided`;
`reason-gone` takes `gone`, `standing` or `undecided`. `reason` is required
with `leave` and ignored otherwise; a `leave` whose `reason` is missing or
empty reads as `answer-unreadable`. Unknown fields are ignored. An unknown
answer word, a missing or mismatched `session_id`, `call_id` or `question`,
output over 64 KiB, or anything that isn't one JSON object reads as
`answer-unreadable`.

Gate verdict: `AnswerVerdict{Leave bool; Reason DecisionReason; Question,
Command, Detail string; SetHold *AnswerHold; DropHold bool}`. `Leave` means
"don't act"; the decision written is the one the reason's row gives, so
`answer-unreadable` and `answers-config-unreadable` land as `cant-tell`
and every other verdict word as `leave`. In the hooks the same row decides
through the existing `refusalDecision`, which returns `leave` only for a
`leave` row.

### The word table

Every word this feature adds has a row in `decisionReasons`. The rule is
main's: a word that says a read failed is `cant-tell`, and a word that says
the session is held back is `leave`. The orphan decision return
(tsukumogami/niwa#786) and the due-question wake (tsukumogami/niwa#822) read
these rows as given.

| Word | Decision | Meaning |
|------|----------|---------|
| `workspace-held` | `leave` | a command answered `leave` or `interactive`, or a reason it gave hasn't gone |
| `answer-failed` | `leave` | the command exited non-zero or couldn't be started |
| `answer-timeout` | `leave` | the command ran past its time limit, or the budget couldn't fit it (detail `pass budget spent`) |
| `answer-undecided` | `leave` | the command answered `undecided` |
| `answer-unreadable` | `cant-tell` | the answer couldn't be read: not one JSON object, over 64 KiB, an unknown word, a wrong echo, or a `leave` with no reason |
| `answers-config-unreadable` | `cant-tell` | the workspace configuration exists but couldn't be read or parsed |

### The owner question's shape

PRD R17 fixes the shape of `question-owner`; its first caller builds it.
Request:

```json
{
  "schema": "niwa.session.question/v1",
  "question": "question-owner",
  "session_id": "4b1c...",
  "dispatch_id": "d-20261212-...",
  "workspace_root": "/home/me/ws",
  "instance": "/home/me/ws/ws-3",
  "owner": {
    "parent_session_id": "9e2a...",
    "parent_gone_since": "2026-12-12T03:00:00Z",
    "open": ["<raiser session id>/<decision id>"]
  }
}
```

There's no `dialog` and no `hold`. `open` is optional. An `owner` whose
`parent_session_id` is empty and whose `parent_gone_since` is absent reads
as "not an orphan return". `NIWA_QUESTION` is `question-owner`; the owner
facts ride the JSON only.

Answer:

```json
{"schema": "niwa.session.answer/v1", "question": "question-owner",
 "session_id": "4b1c...", "answer": "orphaned",
 "identities": ["<raiser session id>/<decision id>"],
 "open": ["<raiser session id>/<decision id>"]}
```

`answer` is `orphaned` (with `identities`), `owned` (with `owners`, each a
session or anchor id), `none` or `undecided`. When the request carried
`open`, every answer word carries `open`, the listed identities koto still
shows open. Identities match `<raiser session id>/<decision id>`, and each
list holds at most 32 entries. The answer echoes `question` and
`session_id`; there's no call id to echo. Anything else reads
`answer-unreadable`.

A command that can't be started reads `answer-failed`, as a non-zero exit
does. A run the pass budget can't fit reads `answer-timeout`, with the detail
`pass budget spent` so the line tells it apart from a real timeout. When the
dialog's call couldn't be read, the request's `call_id` is the empty string
and the answer must echo the empty string.

### Data Flow

1. A pass finds a session on a dialog. `Decide` runs as today. Any result
   other than `act` or `would-act` with `nobody-there` is recorded as today,
   and the gate isn't called.
2. Otherwise the watcher calls `Answers`. The gate loads the workspace
   configuration, at most once per pass. A parse failure gives
   `answers-config-unreadable`. No `[session.answers]` table gives "carry on".
3. If `mode` is configured, ask it. `interactive` gives a leave with
   `workspace-held`. A failure gives a leave verdict with its failure word. `auto`
   carries on.
4. If the kept state holds an `answer_hold` for this call: when `reason_gone`
   is configured, ask it; when it isn't, ask `leave_standing` and read `go` as
   gone. `gone` drops the hold and carries on. `standing` or `leave` keeps
   the hold and gives a leave with `workspace-held` and the recorded reason. A
   failure keeps the hold and gives a leave verdict with its failure word. When the
   kept state holds an `answer_hold` and neither `reason_gone` nor
   `leave_standing` is configured any more, the verdict's `DropHold` drops it
   without recording a release, and the pass carries on.
5. If there's no hold, the dialog isn't recorded in `AnswerReleased`, and
   `leave_standing` is configured, ask it. `leave`
   records the hold, with the reason sanitized and cut to 200 bytes, and gives
   a leave with `workspace-held`. `go` carries on. A failure gives a leave with
   its word.
6. A leave verdict becomes the pass's decision, the one the word table
   gives its reason word (`cant-tell` for `answer-unreadable` and
   `answers-config-unreadable`, `leave` for every other), and the
   decision line carries `question`, `command` and `detail`. No attempt is
   counted. "Carry on" keeps `act` or `would-act`, and the act proceeds
   through the existing actor.
7. In the act, `PreStop` and then `PreDeliver` run the armed check, the
   authority check and `observeFactsRefusal`, then call the gate again (steps
   2 to 5, read-only) through the act's own gate. The pass that decided the
   act saved its state before the actor started, so a hold a `gone` dropped
   is gone and the dialog is in `AnswerReleased`; the act asks `mode` only,
   so the pass where a reason went is the pass that moves the session. A
   leave refuses the act with the reason word. The act runs on the actor's
   goroutine, alongside its pass and possibly after it ends, so it draws on no
   pass budget: each of the act's two hooks has its own budget of 20 s, and a
   run that can't fit in it reads `answer-timeout`, with the same detail
   `pass budget spent`, and refuses the act.
8. When the budget can't fit a run, that run reads `answer-timeout` with the
   detail `pass budget spent` and the ask goes onto the skip-first list,
   which the next pass asks before its new dialog questions and its new
   owner asks.

## Implementation Approach

The work lands as one pull request, built in this order so each step's tests
pass before the next starts.

### Phase 1: Shared runner

Extract `runWorkspaceCommand` from `removalGate.exec` with stdin and a stdout
cap, and move the before_remove gate onto it. The existing before_remove tests
must pass unchanged.

Deliverables:
- `internal/cli/workspace_command.go`, `internal/cli/removal_gate.go`

### Phase 2: Configuration

Add the `[session.answers.*]` tables, their validation and their deep copy,
with tests for the 20 s boundary, 0 and negative values, and unknown keys.

Deliverables:
- `internal/config/session.go`, `internal/vault/resolve/deepcopy.go`

### Phase 3: Kept state and record

Add `CallID`, `AnswerHold` and `AnswerReleased` to `UnstickState` with the
`onDialog`, `offDialog` and `settleAct` rules, and make `readPending` return
the dialog's call id. Add the reason words and their table rows, and the
`DecisionLine` fields. Regenerate the guide table.

Deliverables:
- `internal/observe/unstick_store.go`, `decide.go`, `record.go`, `render`
  output in `docs/guides/session-watcher.md`

### Phase 4: The gate in the pass

Add `Config.Answers` and the pass hooks to the watcher, and write
`internal/cli/answers.go` with the request, answer parsing, rules, budget and
skip-first list. Unit tests use fixture scripts for every answer and failure
kind. A test seam counts command starts.

Deliverables:
- `internal/observe/watcher.go`, `internal/cli/answers.go`,
  `internal/cli/observe.go`

### Phase 5: The act path

Call the gate from the `check` closure in `observe_unstick.go` after
`observeFactsRefusal`, for both `PreStop` and `PreDeliver`.

Deliverables:
- `internal/cli/observe_unstick.go`

### Phase 6: Contract and end-to-end checks

Write the guide's contract section and its example command. Add a test that
extracts the example from the guide and runs it against the gate. Add
functional scenarios for the leave-then-permission case, the three failures,
and reason-gone on the next pass.

Deliverables:
- `docs/guides/session-watcher.md`, `test/functional/features/`

## Security Considerations

**What an answer can do.** Whatever a command answers, the gate can only turn
an act into a leave, or release a hold a command recorded earlier. A hostile
or broken command can therefore hold every session in the workspace, for as
long as it stays configured, which shows on the decision lines as
`workspace-held` or a failure word with the command named. That is a denial
of the unstick feature, not an escalation: it can't get a session moving that
niwa alone would leave, and niwa's authority check still runs before every
act.

**Who chooses what runs.** The observer runs the configured command as the
person, unattended, outside any agent's sandbox. The command comes only from
`.niwa/workspace.toml`, which is already on the list of files the
ephemeral-session guide tells owners to deny agents, and which already
installs `[session.before_remove]` at the same trust. The file is the
snapshot `niwa apply` materializes from the workspace's config sources and
overlay, so a change pushed to a config source or overlay repository takes
effect at the next apply, and from then on runs on every pass rather than once
per removal. Overlays may declare answers, as they may declare
`before_remove`; whoever can push to a workspace's config sources already
chooses what niwa runs. Plugins can't declare answering commands, so a plugin
release can't change what runs.

**The environment a command gets.** The observer can be started by any niwa
command, including one a dispatched agent runs, so its own environment isn't
trusted to choose what runs. The runner sets `PATH` to the value the setting
gives in its optional `path` key, or to `/usr/local/bin:/usr/bin:/bin` when
there's none, and `HOME` from the user database rather than the environment.
The command string and `PATH` therefore both come from the workspace file. The
names the setting lists in `env` are passed through from the observer's
environment; the guide says their values may come from whatever started the
observer, so a command must treat them as data and never let them pick the
program it runs.

**An agent-writable program.** If the program a command runs lives where a
dispatched agent can write, such as a script in a repo inside an instance, the
agent can change code the observer later runs outside the agent's sandbox. The
guide's contract section tells owners to keep the program outside every
instance: under the workspace root's `.niwa/`, or on the person's own `PATH`.
The ephemeral-session guide's deny list gains "the program a configured
answer command runs". niwa can't check where a `sh -c` command's program
lives, so this stays a residual risk that the documentation carries.

**Secrets in the record.** A decision line carries the command as configured
and a failure's last stderr line, and the decision log is kept thirty days.
The detail passes through the same evidence scrubber `before_remove` uses
before it's cut and quoted. The guide tells owners never to put a credential
in the command string and to pass one through `env` instead.

**Untrusted output.** At most 64 KiB of stdout is read, and it must parse as
one JSON object with a closed answer word. Anything else is
`answer-unreadable`, a `cant-tell`. A reason, and a failure's last stderr line, are
sanitized: control and bidirectional-override characters are replaced, the
text is cut to 200 bytes, and it's quoted as data on the decision line, the
rule `before_remove` already follows. Nothing a command returns is passed
into the session, so a command can't put text in front of the worker.

**Data sent.** A request carries the session and dispatch ids, the workspace
root and instance paths, the dialog's kind, call id and first-seen time, and,
for `reason-gone`, the command's own earlier reason. It carries no transcript
text, no tool input and no credential. The environment is `PATH`, `HOME`, the
four `NIWA_` values and only the names the setting lists. Values travel in the
environment, never on a command line.

**Resource use.** Each run is capped at its limit, 20 s at most, and killed
with its whole process group. A pass spends at most 30 s on answer commands,
and each act spends at most 20 s more on its re-reads, so answer time is
bounded per pass and per act whatever a command does. The re-reads add at
most 20 s to the time retask holds the instance lock, and only for a session
about to be acted on.
The skip-first list keeps one slow workspace from starving the others across
passes. A child that leaves the process group (with `setsid`, say) escapes the
kill; that's a residual risk the guide names, as it does for `before_remove`.

**Hold lifetime.** A hold has no time limit by design: the command that set it
releases it. It's dropped when the session leaves the dialog or the dialog's
call changes, and also when neither `reason_gone` nor `leave_standing` is
configured any more, so removing a command releases what it held. When a
dialog's call can't be read, the hold is tied to the dialog's class and
first-seen time, as niwa's own identity is today, and a `gone` can only release
that one.

## Consequences

### Positive

- One gate serves both the pass and the act path, so an answer can't be
  honored in one place and missed in the other.
- No configuration means no behavior change, and the existing tests prove it
  without a new baseline.
- The before_remove gate and the answer gate share one reviewed runner.
- A shell script with `printf` can implement the contract.

### Negative

- Commands run inside the act path's hooks while retask holds the instance
  lock, adding up to the 20 s act budget to how long the lock is held.
- A workspace with a slow command gets fewer sessions asked per pass, and
  sessions wait longer to move.
- Dialog identity now depends on the transcript's call id. A dialog whose call
  can't be read falls back to today's coarser identity.
- The decision line format grows four fields that readers of the log must
  tolerate.

### Mitigations

- The act path's re-reads have their own 20 s budget in each of the two
  hooks, so the lock is held at most 40 s longer, only on an armed host, and
  only for a session about to be acted on.
- Answers are read only for a workspace root in the registry `niwa list`
  reads. A marker's `workspace_root` can name any path, and the
  configuration load follows symlinks, so an unregistered root (a symlink to
  a registered one included) has no answer commands, and a registry that
  can't be read gives `answers-config-unreadable`.
- The skip-first list keeps a session from being starved across passes.
- The fallback identity is the one niwa uses today, so the coarser case is no
  worse than now.
- The new fields are `omitempty`, and the record parser already tolerates
  added fields.
