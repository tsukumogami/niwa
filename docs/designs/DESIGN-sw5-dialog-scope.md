---
schema: design/v1
status: Proposed
problem: |
  The observer's decision table reads mode and the question hold only from
  niwa's own records and asks the workspace's commands after it has already
  decided, so a workspace that knows which question is blocking, or that a
  session's lease has lapsed, can't change the decision. Failures of those
  commands and refusals by niwa's own checks record `leave`, which hides
  doubt as a settled answer.
decision: |
  Both workspace inputs become facts read before the table runs, niwa matches
  the needs read itself, and the dialog wait gains a second start time. Every
  doubt goes to `cant-tell`, and retask's hold check admits a held session
  whose open question isn't a blocking need. Acting stays off.
rationale: |
  Reading the inputs before the table lets them move sessions as well as hold
  them back, without splitting one rule across two mechanisms. niwa's own
  matching makes each line's case show what niwa saw. A workspace with
  neither input sees one change: answer failures and `no-authority` record
  `cant-tell`.
upstream: docs/prds/PRD-sw5-dialog-scope.md
---

# DESIGN: sw5-dialog-scope

## Status

Proposed

## Context and Problem Statement

The session watcher (`internal/observe`) decides once every pass, for each
dispatched session standing on a permission prompt or a question dialog,
whether to leave it or get it moving. `Decide` in `internal/observe/decide.go`
walks a fixed table: prompt ownership, unreadable facts, `interactive`,
`held`, the attempt and rate limits, recent activity, `too-soon` (a 10-minute
dialog wait from the first pass that saw the dialog), then `act` or
`would-act`. The pass in `internal/observe/watcher.go` asks the workspace's
answer commands (`[session.answers]`, `internal/cli/answers.go`) only when the
table has already reached `act`/`would-act` with `nobody-there`, and an answer
can only add a leave. The act path (`internal/cli/observe_unstick.go`) checks
the same facts again inside retask's `PreStop` and `PreDeliver` hooks. Those
hooks don't run `Decide`. They run `observeFactsRefusal`, a shorter copy of
the fact rows that refuses `held` for any held session on a question dialog.

The requirements this design answers, stated here so the design reads on its
own:

- **Two inputs, each opt-in on its own.** A workspace may configure a needs
  read (a `needs` command under `[session.answers]`) and may set
  `final_say = true` on the `mode` table. Each replaces niwa's own record for
  its input only. A workspace with neither keeps today's inputs, but the
  doubt rows below change for every workspace (see Decision 4). niwa's Go
  code and messages never name koto.
- **Three question cases from the needs read.** The read lists the session's
  open needs, each with identity, kind, blocking true or false, and a dialog
  tag (the exact text `[need <identity>]`). niwa looks for each tag as an
  exact substring of the dialog's text: no listed tag found is `untagged`
  (moves), only non-blocking tags is `non-blocking` (moves), any blocking tag
  is `blocking` (stands, reason `blocking-need`). On a permission prompt only
  the pending calls to the question tool are matched; the text of any other
  pending call (a shell command, a file edit) is never read for tags. Every
  decision line where the read is connected carries `case`, with
  `unreadable` when the read couldn't be used.
- **The act moves what the record says it would.** A session holding a niwa
  wait record and standing on a `non-blocking` or `untagged` question dialog
  records `would-act`, so retask's hold check has to admit it on an armed
  host rather than refuse it as held for a person (Decision 5).
- **Mode final say.** Where `final_say` is set, the `mode` answer is the mode
  in both directions, asked before the `interactive` row. The request carries
  niwa's recorded mode, who set it, when, and the dispatch lease's end. An
  `auto` answer carries a required `since` time. A session with no mode
  recorded anywhere reads interactive.
- **Dialog wait after a lease.** The 10-minute wait counts from the later of
  the first pass that saw the dialog and the time the mode last turned auto.
- **Can't tell for doubt.** A failed, timed-out, undecided or unreadable
  `mode` answer, a needs read that fails, times out or returns an unknown
  version, an authority check that can't answer or answers no, and an
  unreadable hold record all record `cant-tell`, count no attempt, change no
  kept state, and are decided again next pass. `disarmed` stays `leave`.
- **Same rule in the act.** The `PreStop` and `PreDeliver` re-checks use the same
  sources and order, and refuse with `cant-tell` reasons `mode-changed` or
  `case-changed` when the mode's `since` is later than the pass's decision or
  the case changed.
- **Backstop and acting.** A permission prompt still standing after the
  dialog wait reaches `act` by the same rule whether or not an in-session
  decline exists. Acting stays off until the owner arms a host whose record
  passed the accuracy check.
- **Compatibility.** New decision-line fields are additive: the summary
  reads a record with them exactly as it reads the same record without them.
  The summary's counts by decision do change wherever a line's decision
  changes, which is the doubt rows moving from `leave` to `cant-tell`
  (Decision 4). The guide's reason table stays held to the code by the
  existing test.

Two pieces this design reads but doesn't define. The blocking mark is read
from the wait a session declares: an open need is blocking when the wait in
effect on the session that raised it names that need, and a question tool call
(or any call waiting on a person for a named need) doesn't end that wait. The
mode, its dispatch lease (900 seconds for a session dispatched interactive),
hand-set precedence and an agent's own switch to auto are the mode source's
rules. Both are dependencies, not parts of this design. The blocking mark and
its read are tracked in koto#1013.

## Decision Drivers

- **Doubt never moves a session.** Every input that can't be established
  yields `cant-tell`, never a path to `act`.
- **New inputs only by opt-in.** A workspace that configures neither input
  gets no new command calls and no new rows. The one change it does see is
  deliberate: answer failures and authority refusals record `cant-tell`
  instead of `leave` (Decision 4).
- **Tool independence.** niwa defines the documents it reads; a workspace
  adapter fits them. niwa doesn't link to, shell out to by name, or mention
  koto.
- **One rule, two places.** The pass and the act's re-checks share one
  function and one input set, so they can't drift.
- **The guide stays held to the code.** Every new reason word lands in
  `decisionReasons` and in the guide's generated table.
- **Bounded pass time.** New command calls fit inside the existing 30-second
  pass budget and per-command limits; a slow command reads as a timeout, not a
  stall.
- **Acting stays off.** Nothing here arms a host or changes the armed
  marker's conditions.

## Considered Options

### Decision 1: Where the two workspace inputs enter the decision

Resolved inline.

The table in `Decide` is pure and ordered, and the pass asks the workspace's
answer commands only once the table has reached `act` or `would-act` with
`nobody-there`. An answer there can only add a leave. The new inputs have to
be able to move a session niwa's own records would hold (a niwa wait record
on a non-blocking question, an interactive launch record whose lease lapsed),
and they have to be read the same way by the act's two re-checks.

Key assumptions:

- The needs read and the mode ask together fit the pass's 30-second budget,
  each bounded by today's per-command limit.

#### Chosen: Read both as facts before `Decide`

`decideInput` gathers two facts before `Decide` runs. `Facts.Needs` is absent,
or holds the session's needs list, or is unreadable. The mode fact is niwa's
recorded mode, or, where `final_say` is set, the mode answer with its `since`
time. `Decide` gets a new row, `blocking-need`, which takes the place of
`held` when the needs fact is present. The `interactive` row reads the
effective mode. The act's `PreStop` and `PreDeliver` hooks call the same
gatherer. Their `observeFactsRefusal` takes the same effective mode and needs
fact, and its `held` case is replaced by the same needs rows `Decide` uses.
So the pass and the act can't read different inputs.
An unreadable mode reaches the existing unreadable-facts rows first and
records `cant-tell`. So does an unreadable niwa wait record: its
`hold-unreadable` row stays ahead of `interactive`, even where the needs read
is configured. An unreadable needs read is checked later, at the row
where `blocking-need` sits, after `interactive`: a session that reads
interactive is left as `interactive` even while the needs read is broken, and
only a session that would otherwise go on to `blocking-need` records
`cant-tell` with `needs-unreadable`. The needs read is skipped altogether
when the mode already reads interactive.

#### Alternatives Considered

- **Override answers from the post-decision gate.** The gate would answer
  "move" as well as "leave" and a second pass of the table would follow. That
  splits one rule across two mechanisms, needs the same split in both act
  hooks, and breaks the documented promise that an answer only holds a
  session back, for workspaces that never opted in to anything.
- **A mode input to `Decide`, needs left in the gate.** Mode would be right,
  but the question case would still be decided after `held` and `too-soon`,
  so a niwa wait record would keep shielding non-blocking questions.

### Decision 2: The needs document and who matches dialogs to needs

Resolved inline.

The rule needs to tell three cases apart for each standing dialog: no known
need, a non-blocking need, a blocking need. Someone has to connect the
dialog on screen to the need it asks.

Key assumptions:

- The observer can read the dialog's text: a question dialog's question, and
  the input of each pending question-tool call on a permission prompt. The
  classifier already reads the transcript tail these come from.

#### Chosen: niwa reads a needs list and matches tags itself

The `needs` command gets its request the way every `[session.answers]`
command does, as one JSON document on standard input, carrying the same
`session_id` (the harness session id) and `dispatch_id` the other questions
carry, with `question` set to `needs`. It prints one JSON
document. niwa reads `v` (only `1` is known), `session`, and `needs`, an
array of `{identity, need_kind, blocking, dialog_tag}`. Every other key is
ignored.

That is the shape the blocking-mark work's read prints, but that read takes
its session as an argument, not on standard input, so a workspace needs a
small wrapper as its `needs` command. The wrapper reads `session_id` from the
request and runs `koto wait show --harness-session <session_id> --format v1`.
The guide gives the wrapper as a worked example; niwa's code still knows only
its own documented shape.

niwa checks the document before it uses it:

- `session` must name the session asked about; a document for another
  session reads as unreadable.
- Each entry's `dialog_tag` must be exactly `[need <identity>]` for that
  entry's own `identity`. An empty tag, or one naming another identity, makes
  the document unreadable. It is never matched.
- A document that fails to parse, has an unknown `v`, or has a malformed
  entry is unreadable, never an empty list.

niwa then looks for each entry's `dialog_tag` as an exact substring of the
dialog text. On a question dialog that is the question. On a permission
prompt it is only the input of pending calls to the question tool. The input
of any other pending call is text the agent writes freely (a shell command, a
file's contents), so it is never matched. Any blocking tag found makes the
case `blocking`; only non-blocking tags makes it `non-blocking`; nothing
found, including an empty list, makes it `untagged`.

#### Alternatives Considered

- **`leave_standing` judges each dialog and answers with a case word.** The
  case would then rest on whatever the adapter said, every adapter would
  repeat the match, and the record couldn't show what niwa actually saw.
- **niwa runs a named external command.** Ties niwa to one tool and breaks
  the rule that the tools stay independent.

### Decision 3: The dialog wait after a lease or a late switch to auto

Resolved inline.

`first_seen` is set when a dialog first appears and isn't reset on a mode
change. A dialog that stood through a 15-minute lease would be moved the pass
after the lease lapsed.

Key assumptions:

- An `auto` mode answer always carries `since`; one without it is unreadable.

#### Chosen: A second start time, `auto_since`

The unstick store keeps `auto_since` per session. Where `final_say` is set it
is the mode answer's `since`. Where niwa's own record decides, it comes from
the record the mode was read from: the session state's `mode.set_at` when
that mode is set and reads auto (a person's or the agent's change through
`niwa mode`), and otherwise the launch record's dispatch time, since a mode
taken from the launch record never changes after launch. The `too-soon` row
measures from the later of `first_seen` and
`auto_since`. A `since` in the future reads as now. The act stores the `since`
its decision used, and each hook refuses with `mode-changed` when the fresh
answer's `since` is later.

#### Alternatives Considered

- **Reset `first_seen` on each mode change.** Loses the dialog's real age
  from the record, and a mode that flips back and forth would restart the
  wait with nothing on the line saying why.
- **Add the lease length to the wait.** Builds the mode source's lease rule
  into niwa, which is the thing the mode read exists to avoid.

### Decision 4: How doubt becomes "can't tell"

Resolved inline.

Today `answer-failed`, `answer-timeout`, `answer-undecided` and `no-authority`
record `leave`, and retask's unreadable hold record reads as `held`.

#### Chosen: Edit the rows in `decisionReasons`

Those four words move to `cant-tell`, and retask's unreadable hold record
takes the observer's existing word for an unreadable wait record,
`hold-unreadable`, which is already `cant-tell`. Four new words are added:
`needs-unreadable`, `mode-changed` and `case-changed` (all `cant-tell`) and
`blocking-need` (`leave`). `refusalDecision` already takes both the pass's and
the act's decision from these rows, so one edit changes both. `disarmed`
stays `leave`. Attempts are counted only when a wake is delivered, and a
refusal never reaches the store writes a stop makes. So nothing about
attempts or kept state changes.

This change reaches every workspace, whether or not it configures either new
input, and it's deliberate. A workspace whose answer commands fail, time out
or answer undecided today records `leave` for those sessions; after this
change it records `cant-tell` for them. The decision itself doesn't change:
both leave the session standing, count no attempt and ask again next pass.
What changes is the record, the summary's counts by decision, and an alert
route filtering on `leave`. The same holds for `no-authority`. On an armed
host, a session whose authority gives the unstick point to its dispatcher or
to a person is refused by the act's authority check on every pass, so it
records `cant-tell` on every pass, not `leave`. Its line names
`no-authority`, so a reader can tell it apart from a broken command.

The parent-gone path's `question_owner` answers use the same failure words.
Its lines record only and send nothing. It moves with the table, and the
guide says so.

#### Alternatives Considered

- **A separate "can't tell" flag beside the reason.** Two sources of truth
  for one decision, and the guide test would hold only one of them.
- **Keep `question_owner` failures at `leave` with separate words.** Adds
  three words to keep a recording-only path's answer unchanged. The record
  is more honest with them at `cant-tell` too.

### Decision 5: How the three-way rule meets retask's hold check

Resolved inline.

With the needs read connected, a session that holds a niwa wait record
(`niwa wait set`) and stands on a `non-blocking` or `untagged` question dialog
records `would-act`. On an armed host that `act` would go through retask, and
retask's hold check (`checkHold` in `internal/cli/retask_hold.go`) refuses any
session with a readable hold as `held-for-person`. The one exception is
`AdmitHeldPrompt`, which the observer sets only for permission prompts
(`internal/cli/observe_unstick.go`). It admits the hold only when no open call
is a question-tool call. Before retask's check is ever reached, the
observer's own `PreStop` and `PreDeliver` hooks run `observeFactsRefusal`
(`internal/cli/observe_unstick.go`), which refuses `held` outright for any
held session on a question dialog. So two checks would refuse exactly the
dialogs the record says it would move, and the record would overstate what an
armed host does. Both refusals also lose their reason: retask reports every
hold refusal as `held-for-person`, and the actor (`settleAct` in
`internal/observe/actor.go`) records that as `leave held`, so an unreadable
input there can't be recorded as `cant-tell`.

Key assumptions:

- The hold record's purpose under the blocking-mark work is the same as the
  wait it mirrors: to keep a person's question standing. A question that the
  needs read says isn't blocking isn't what the hold protects.

#### Chosen: Admit a held session for a dialog that isn't a blocking need

Both checks change, and both say why they refuse.

**The observer's hooks.** `observeFactsRefusal` loses its `held` case. Where
the needs read is connected, it takes in its place the same two rows `Decide`
uses after `interactive`, fed by the same fresh needs read: `needs-unreadable`
(`cant-tell`) when the read can't be used, and `blocking-need` (`leave`) when
the case is `blocking`. Where the read isn't connected, the `held` case stays
as it is, so a held question dialog without the read is still refused there.

**retask's hold check.** `retaskCaller.AdmitHeldPrompt` (a bool) becomes
`AdmitHeld`, a function the caller supplies. It returns a verdict, not a
bool: whether to admit, and when not, the reason word. retask calls it with
the open calls it read before the stop and again after it. A nil function
keeps today's refusal for every readable hold, so `niwa retask` from the
command line and `niwa watch` are unchanged.

Today the reason the observer records reaches it only from a hook refusal:
`unstickResult` (`internal/cli/observe_unstick.go`) copies the reason word
from a returned `retaskHookRefusal`. retask's own result, `retaskResult`, has
no reason field, and the hold check refuses with a state word only. So
`retaskResult` gains a `Reason` field. The hold check fills it from the
verdict when it refuses, and `unstickResult` copies it into the observer's
`UnstickResult.Reason` when no hook refusal supplied one. retask also adds
one state word, `hold-unreadable`, used instead of `held-for-person` when the
hold record can't be read or the verdict's reason is `hold-unreadable`, so
the command line's own output is right too. `settleAct` already takes a
result's `Reason` before its state word and maps it through
`refusalDecision`, so `hold-unreadable` records
`cant-tell` and `blocking-need` records `leave`. Its explicit mapping gains
`hold-unreadable` as `cant-tell`, and `held-for-person` with no reason stays
`leave held`.

The observer passes one function for both classes:

- On a permission prompt with no needs read configured, it is today's rule:
  admit when no open call is a question-tool call.
- With the needs read configured, on a permission prompt or a question
  dialog, it reads the needs again (the same read the hook's check already
  made for `case-changed`). It admits when every open question-tool call
  matches as `non-blocking` or `untagged`. It refuses with `blocking-need`
  when any matches `blocking`. When the read is unreadable, or the open calls
  can't be read, it refuses with `hold-unreadable`.
- On a question dialog with no needs read configured, it is nil. Without the
  read, niwa's wait record is the only thing that marks a question as wanted,
  so the hold still refuses, as it does today, and the pass records `held`
  before it ever asks.

An unreadable hold record still refuses whatever the function says, with
state and reason `hold-unreadable` (`cant-tell`), as Decision 4 sets.

#### Alternatives Considered

- **Let the record say `held` whenever a wait record exists.** That keeps
  retask as it is, but it brings back the shield the three-way rule exists to
  remove. The record and the act would agree only by giving up the rule.
- **Clear the session's hold before the act.** niwa would be writing to a
  record the session owns, and a hold set for a different, blocking question
  would be lost.

## Decision Outcome

The five choices fit together as one change to the observer's inputs and
table, plus the one retask change that lets an armed act do what the record
says. Both workspace inputs become facts that
are read before the table runs, which is what lets them move sessions as well
as hold them back. The needs read is data, and niwa matches it itself, so
each line's `case` shows exactly what niwa saw. The dialog wait gains a
second start time, so a lease is never followed by an immediate move. Every
doubt, whether from a workspace command or from niwa's own checks, goes
through the existing unreadable-facts and refusal rows to `cant-tell`. A
workspace that configures neither input reads the same facts and makes the
same command calls as today. The only difference it sees is that answer
failures and `no-authority` record `cant-tell` where they recorded `leave`.

Acting stays off, and the conditions for switching it on don't change: the
armed marker, its person-placement rule, the daily re-check and the ledger
check all stay as they are. What an armed host does changes in one place.
retask's hold check admits a held session whose open question is not a
blocking need (Decision 5), so a would-act line for such a session becomes a
stop and wake rather than a `held-for-person` refusal. When the owner arms a
host whose record has passed `niwa observe summary`'s accuracy check, the
same table decides and `act` lines become stops and wakes through retask. A
permission prompt that an in-session decline missed is one of those `act`
lines, reached after the same 10-minute wait.

### Owner question: coordinators without a sandbox on an armed host

The owner settled where sandboxing sits on 2026-12-14: "put sandboxing into
the backlog, I dont think session watch is the main requirement for it, we
should definitely support sandboxing at some point, but not only because of
session watch, and it should definitely not block session watch". Those words
take sandboxing off this feature's path. Nothing here waits on a sandbox, and
the guide's line "Don't arm a host whose dispatched workers run without
sandbox write restrictions" is rewritten as a stated risk, not a
precondition.

The words don't settle one narrower point: whether a coordinator may stay
unsandboxed on a host where acting is switched on. They were said before the
acting conditions of 2026-12-17, and they don't speak to the risk itself. An
unsandboxed session can rewrite or delete the wake ledger and clear its own
limit history. The `ledger-missing` check still disarms the host when the
ledger disappears, but a rewritten ledger goes unseen. The recommendation is
to allow it and have the owner confirm that risk when arming each host. The
question goes to the owner with that recommendation. The design doesn't
depend on the answer: either way, arming stays the owner's step.

## Solution Architecture

### Overview

Three places in `internal/observe` change, plus two in `internal/cli`:

- the fact gatherer, which feeds `Decide` the effective mode and the needs
  fact;
- `Decide` and its reason table, which take the new row and the changed rows;
- the unstick store, which keeps `auto_since`;
- the workspace-answers contract in `internal/cli/answers.go`, which gains the
  `needs` command, `final_say`, and the new request and answer fields;
- retask's hold check in `internal/cli/retask_hold.go` and `retask.go`, which
  admits a held session through a caller-supplied function.

The act path reuses the first four through the hooks it already has.

### Components

- **Needs reader** (`internal/cli/answers.go`, new `needs` table). Runs the
  configured command with today's fixed environment and per-command time
  limit, sending the request on standard input as the other answer commands
  get theirs. It parses the v1 document into `observe.Needs`. It checks that
  `session` names the session asked about and that every `dialog_tag` is
  `[need <identity>]` for its own entry. Any failure becomes
  `Needs{Unreadable: true, Why: needs-unreadable}`.
- **Tag matcher** (`internal/observe/needs.go`, new). A pure function from
  dialog text and `Needs` to a case: `untagged`, `non-blocking` or
  `blocking`. The dialog text is a question dialog's question, or the inputs
  of a prompt's pending question-tool calls and no other call's. Exact
  substring match, with no normalization.
- **Mode source** (`internal/cli/answers.go`, `mode` table). With
  `final_say = true`, it is asked in the fact gatherer rather than in the
  post-decision gate. The request adds `starting_value` (`mode`, `set_by`,
  `set_at`, `lease_until`). The answer adds `since`, which is required for
  `auto`, and an optional `basis`. Without `final_say` the table behaves as
  today.
- **Fact gatherer** (`decideInput` in `internal/observe/watcher.go`). Calls the
  needs reader and the mode source when they're configured, and fills
  `Facts.Needs`, `Facts.Mode` and `Facts.AutoSince`.
- **Decision table** (`internal/observe/decide.go`).
  - Where `Facts.Needs` is present, the `held` row becomes two rows after
    `interactive`: `needs-unreadable` (`cant-tell`) when the read couldn't be
    used, then `blocking-need` (`leave`) when the case is `blocking`. An
    interactive session never reaches either.
  - `too-soon` measures from `max(FirstSeen, AutoSince)`.
  - `decisionReasons` gains the new words and moves the changed ones to
    `cant-tell`.
- **Unstick store** (`unstick_store.go`). Adds `auto_since` and the decided
  `since`.
- **Act hooks** (`internal/cli/observe_unstick.go`). The `PreStop` and
  `PreDeliver` hooks re-gather facts through the same gatherer, including the
  effective mode and one fresh needs read per hook. They add two refusals:
  `mode-changed` when the fresh `since` is later than the stored one, and
  `case-changed` when the fresh case differs from the decided one. The caller
  sets `AdmitHeld` (below) for both dialog classes.
- **Hook fact check** (`observeFactsRefusal`, `internal/cli/observe_unstick.go`).
  Where the needs read is connected, its `held` case gives way to
  `needs-unreadable` and `blocking-need`, fed by the hook's fresh needs read
  and placed after `interactive` as in `Decide`. Where it isn't connected,
  `held` stays.
- **Retask hold admission** (`internal/cli/retask.go`, `retask_hold.go`).
  `retaskCaller.AdmitHeldPrompt bool` becomes
  `AdmitHeld func(open []sources.PendingCall) holdVerdict`, where
  `holdVerdict` is `{Admit bool; Reason string}`. `checkHoldUnder` calls it
  with the open calls it reads before the stop and after it, in place of
  `heldPromptAdmissible`. A refusal writes the verdict's reason into the new
  `retaskResult.Reason`. A nil function refuses every readable hold, as the
  command line and `niwa watch` do today. The observer's function applies
  Decision 5's three cases. An unreadable hold record refuses before the
  function is consulted, with `Reason` set to `hold-unreadable`.
- **Retask result** (`retaskResult`, `internal/cli/retask.go`). Gains a
  `Reason` field, empty except on a hold refusal that carries a verdict's
  reason or an unreadable hold record. It also gains the state word
  `hold-unreadable`, used in place of `held-for-person` when the hold record
  or the verdict's inputs can't be read.
- **Result copy** (`unstickResult`, `internal/cli/observe_unstick.go`). Copies
  the reason from a returned `retaskHookRefusal`, as today, and otherwise
  from `retaskResult.Reason`, into the observer's `UnstickResult.Reason`.
- **Actor mapping** (`settleAct`, `internal/observe/actor.go`). A result's
  `Reason` is already read first through `refusalDecision`. The state-word
  mapping gains `hold-unreadable` as `cant-tell` with that reason, and
  `held-for-person` with no reason stays `leave held`.
- **Decision line** (`internal/observe/render.go`). Adds `case` when the needs
  fact is present, and `mode_source` (`niwa` or `workspace`) when
  `final_say` is set. Both fields are additive.

### Key Interfaces

```toml
[session.answers.needs]
command = "<workspace command>"

[session.answers.mode]
command = "<workspace command>"
final_say = true
```

The `needs` command reads the request on standard input. A workspace using
the blocking-mark read points it at a wrapper that takes `session_id` from the
request and runs `koto wait show --harness-session <session_id> --format v1`.
That read prints:

```json
{"v": 1, "session": "<session>", "needs": [{"identity": "n-12",
  "need_kind": "question", "blocking": true, "dialog_tag": "[need n-12]"}]}
```

The mode request adds the following object, and an `auto` answer adds `"since":
"<RFC 3339>"` and may add `"basis": "set" | "lease-lapsed" | "self-switch"`.

```json
"starting_value": {"mode": "interactive", "set_by": "dispatch",
  "set_at": "<RFC 3339>", "lease_until": "<RFC 3339>"}
```

### Data Flow

Each pass, for a session on a dialog:

1. The classifier finds the dialog and its text.
2. The fact gatherer reads niwa's facts and, if configured, asks the mode
   source and the needs reader.
3. The tag matcher sets the case.
4. `Decide` walks the table.
5. The decision line is written with `case` and `mode_source`.
6. On an armed host an `act` starts retask. Its `PreStop` and `PreDeliver`
   hooks repeat steps 2-3, run `observeFactsRefusal` with the needs rows in
   place of `held`, and refuse on `mode-changed` or `case-changed`. Its hold
   check admits a held session through the observer's `AdmitHeld`, and any
   refusal carries its reason word back to `settleAct`.

On an unarmed host step 6 never runs.

## Implementation Approach

### Phase 1: Doubt rows

Move `answer-failed`, `answer-timeout`, `answer-undecided` and `no-authority`
to `cant-tell`. Add retask's `hold-unreadable` state word for its unreadable
hold record, with its `settleAct` mapping to `cant-tell`. Regenerate the
guide table and update the doc comments that call these
`leave`. This phase stands alone. It changes the record for every workspace,
opted in or not: sessions behind a failing answer command, or refused by the
authority check, record `cant-tell` where they recorded `leave`. The decision
to leave them standing doesn't change. The guide and the release notes say
so.

### Phase 2: Mode final say and `auto_since`

Add `final_say` and the request and answer fields. Move the mode ask into the
fact gatherer when `final_say` is set. Add `auto_since` to the store and the
`too-soon` row. Add the `mode-changed` hook refusal. Tests cover the lease
timeline and both override directions.

### Phase 3: Needs read and the three cases

Add the `needs` table, the v1 parser with its session and tag checks, the tag
matcher, the `needs-unreadable` and `blocking-need` rows, `case` on the line,
and the `case-changed` hook refusal. Tests cover:

- each case, mixed tags, and empty lists;
- unknown versions, a mismatched `session`, and empty or wrong tags;
- a permission prompt with a tagged question-tool call;
- a blocking tag in a shell call's input, which is ignored;
- an interactive session with a broken read, which records `interactive`.

### Phase 4: Retask hold admission

Replace `AdmitHeldPrompt` with `AdmitHeld` and its verdict, have the observer
pass Decision 5's function, and replace `observeFactsRefusal`'s `held` case
with the needs rows where the read is connected. Tests cover a held session
on an untagged, a non-blocking and a blocking question dialog, with the read
connected and without it, through both the hooks and the hold check. They
check the recorded line for each: `act` for the first two, `leave
blocking-need` for the third, `cant-tell hold-unreadable` for an unreadable
read, and `leave held` without the read. Today's prompt cases keep passing
unchanged.

### Phase 5: Guide and acting text

Document the new tables and fields in `docs/guides/session-watcher.md`.
Rewrite the "Don't arm a host…" line as a stated risk, and state what an armed
host does with the new rows. No arming happens in any phase.

## Security Considerations

**Untrusted input.** The observer now reads output from two commands the
workspace configures (`needs` and `mode`), and the text of a standing dialog
or its pending calls from the session's transcript. All of it comes from the
workspace or the instance, so none of it is trusted.

- *A session forging a blocking tag to keep a dialog standing.* A tag only
  counts when the same session's read lists that need as blocking, when the
  tag is exactly `[need <identity>]` for it, and when it appears in a
  question dialog's question or a pending question-tool call. Text the agent
  writes into any other call (a shell command's arguments, a file it edits)
  is never matched. So an agent can't keep a permission prompt for its own
  command standing by writing a tag into that command, and the backstop
  still reaches such prompts. The most a tag can do is keep standing a
  question that the session's own wait marks as blocking, which is what the
  rule intends.
- *A read for the wrong session.* A document whose `session` doesn't name the
  session asked about is unreadable, so one session's needs never decide
  another's dialog.
- *A read that reports every need as blocking.* The effect is the same: the
  session is left alone, and the line's `case` shows the owner why.
- *Inputs that move a session.* Only three inputs can do that: an `auto` mode
  answer, and a `non-blocking` or `untagged` case. Each comes from the
  workspace's own configured command, the same trust the workspace already
  gives its answer commands.
- *Bad timestamps.* A `since` in the future reads as now. An absent or
  unparseable `since` on `auto` is unreadable.
- *Oversized, malformed or slow output.* Both commands run under today's
  answer-command limits: size cap, time limit, fixed environment, their own
  process group, run from the workspace root. Any failure reads as
  `cant-tell` and never as an empty needs list.
- *Text reaching the record.* Decision lines carry only closed words (`case`,
  reason, `mode_source`) and identities that pass the existing scrubber.
  Dialog text and answer text are never written.

**Permissions.** Nothing gains a permission. Acting still needs the armed
marker, the person-placement rule, the daily re-check, retask's own checks
and the ledger. retask's hold check admits more on an armed host: a held
session whose open question isn't a blocking need. It admits only through
the observer's function, which refuses on any doubt. The command line and
`niwa watch` pass none, so they still refuse every readable hold.

**Residual risk on an armed host.** A dispatched session that can write to
`~/.niwa/` can rewrite the wake ledger or clear its limit history. The
`ledger-missing` check disarms a host whose ledger disappears, but it
doesn't catch a rewritten ledger. This was true before this design. Two
things change here:

- The guide's "don't arm without sandbox write restrictions" line becomes a
  stated risk instead of a precondition. The owner said sandboxing must not
  block session watch.
- Whether coordinators may stay unsandboxed on an armed host goes to the
  owner, with the recommendation to allow it and confirm the risk for each
  host.

**Dependencies and data.** There's no new dependency, and niwa names no
external tool. The needs request carries the session identity and harness
session id to the workspace's command, as the mode request already does.
Only need identities and closed words reach the host's observer log.

## Consequences

### Positive

- The record says which question case each dialog was. The owner can check a
  week of lines against the rule before arming a host.
- A broken workspace command or a refusal by niwa's own check is visible as
  `cant-tell` rather than hidden behind a reason that reads as settled.
- A person who dispatches interactive and comes back within the lease, plus
  10 minutes, finds their dialog where they left it.
- Workspaces that configure nothing get no new command calls or rows.
- On an armed host, what the record says would move is what the act moves:
  retask no longer refuses a held session over a question the session
  doesn't mark as blocking.

### Negative

- Each pass can run up to two more commands per dialog session, which takes
  more of the 30-second pass budget.
- A blocking question asked without its tag is moved. The rule depends on the
  session tagging its dialogs.
- `cant-tell` lines are more frequent while a workspace command is unhealthy,
  and a session behind one is left standing for as long as it stays broken.
- The parent-gone path's answer failures also become `cant-tell`.
- Every workspace's record changes: answer failures and `no-authority` read
  `cant-tell`. A session whose authority gives the unstick point to its
  dispatcher or a person reads `cant-tell` on every pass of an armed host.
- A held session can now be stopped and woken on an armed host. That's
  correct only as long as the session tags its blocking questions.

### Mitigations

- Commands run under today's per-command limit, and the pass's existing
  skip-first order keeps a slow workspace from starving other sessions.
- `case: untagged` on a line where the session holds a blocking need makes a
  missing tag visible in the record.
- `cant-tell` reasons name the failing input, and the existing alert route can
  report a session that stays standing.
- The guide names the parent-gone change, which affects only the record.
- The guide and release notes name the record change for every workspace,
  and the line's reason word tells `no-authority` apart from a broken command.
- Arming stays the owner's per-host step after the accuracy check, so the
  tagging habit is seen in a week of `case` lines before any act depends on it.
