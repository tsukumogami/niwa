---
schema: design/v1
status: Draft
problem: |
  The observer's decision table reads mode and the question hold only from
  niwa's own records and asks the workspace's commands after it has already
  decided, so a workspace that knows which question is blocking, or that a
  session's lease has lapsed, can't change the decision. Failures of those
  commands and refusals by niwa's own checks record `leave`, which hides
  doubt as a settled answer.
upstream: docs/prds/PRD-sw5-dialog-scope.md
---

# DESIGN: sw5-dialog-scope

## Status

Draft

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
the same facts again inside retask's pre-stop and pre-wake hooks.

The requirements this design answers, stated here so the design reads on its
own:

- **Two inputs, each opt-in on its own.** A workspace may configure a needs
  read (a `needs` command under `[session.answers]`) and may set
  `final_say = true` on the `mode` table. Each replaces niwa's own record for
  its input only; a workspace with neither behaves exactly as today. niwa's
  Go code and messages never name koto.
- **Three question cases from the needs read.** The read lists the session's
  open needs, each with identity, kind, blocking true or false, and a dialog
  tag (the exact text `[need <identity>]`). niwa looks for each tag as an
  exact substring of the dialog's text: no listed tag found is `untagged`
  (moves), only non-blocking tags is `non-blocking` (moves), any blocking tag
  is `blocking` (stands, reason `blocking-need`). A permission prompt is
  `blocking` only when one of its pending calls carries a blocking tag. Every
  decision line where the read is connected carries `case`, with
  `unreadable` when the read couldn't be used.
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
- **Same rule in the act.** The pre-stop and pre-wake re-checks use the same
  sources and order, and refuse with `cant-tell` reasons `mode-changed` or
  `case-changed` when the mode's `since` is later than the pass's decision or
  the case changed.
- **Backstop and acting.** A permission prompt still standing after the
  dialog wait reaches `act` by the same rule whether or not an in-session
  decline exists. Acting stays off until the owner arms a host whose record
  passed the accuracy check.
- **Compatibility.** New decision-line fields are additive and leave
  `niwa observe summary` unchanged; the guide's reason table stays held to the
  code by the existing test.

Two pieces this design reads but doesn't define. The blocking mark is read
from the wait a session declares: an open need is blocking when the wait in
effect on the session that raised it names that need, and a question tool call
(or any call waiting on a person for a named need) doesn't end that wait. The
mode, its dispatch lease (900 seconds for a session dispatched interactive),
hand-set precedence and an agent's own switch to auto are the mode source's
rules. Both are dependencies, not parts of this design.

## Decision Drivers

- **Doubt never moves a session.** Every input that can't be established
  yields `cant-tell`, never a path to `act`.
- **No change without opt-in.** A workspace that configures neither input
  sees identical decisions, command calls and order.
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
effective mode. The act's pre-stop and pre-wake hooks call the same gatherer
and the same `Decide`, so the pass and the act can't read different inputs.
Unreadable inputs reach the existing unreadable-facts rows first and record
`cant-tell`.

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
  the input text of each pending call on a permission prompt. The classifier
  already reads the transcript tail these come from.

#### Chosen: niwa reads a needs list and matches tags itself

The `needs` command prints one JSON document. niwa reads `v` (only `1` is
known) and `needs`, an array of `{identity, need_kind, blocking, dialog_tag}`.
Every other key is ignored. That is the shape the blocking-mark work's read
prints, so a workspace using it can name that command directly, and niwa's
code still only knows its own documented shape. niwa looks for each entry's
`dialog_tag` as an exact substring of the dialog text. Any blocking tag found
makes the case `blocking`; only non-blocking tags makes it `non-blocking`;
nothing found, including an empty list, makes it `untagged`. A document that
fails to parse, has an unknown `v`, or has a malformed entry is unreadable,
never an empty list.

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

The unstick store keeps `auto_since` per session: the mode answer's `since`
where `final_say` is set, or the time niwa's own mode record last changed to
auto. The `too-soon` row measures from the later of `first_seen` and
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

Those four words move to `cant-tell`, and retask's unreadable hold record gets
its own word, `hold-unreadable`, also `cant-tell`. Four new words are added:
`needs-unreadable`, `mode-changed` and `case-changed` (all `cant-tell`) and
`blocking-need` (`leave`). `refusalDecision` already takes both the pass's and
the act's decision from these rows, so one edit changes both. `disarmed`
stays `leave`. Attempts are counted only when a wake is delivered, and a
refusal never reaches the store writes a stop makes. So nothing about
attempts or kept state changes.

The parent-gone path's `question_owner` answers use the same failure words.
Its lines record only and send nothing. It moves with the table, and the
guide says so.

#### Alternatives Considered

- **A separate "can't tell" flag beside the reason.** Two sources of truth
  for one decision, and the guide test would hold only one of them.
- **Keep `question_owner` failures at `leave` with separate words.** Adds
  three words to keep a recording-only path's answer unchanged. The record
  is more honest with them at `cant-tell` too.

## Decision Outcome

The four choices fit together as one change to the observer's inputs and
table. Nothing is added around them. Both workspace inputs become facts that
are read before the table runs, which is what lets them move sessions as well
as hold them back. The needs read is data, and niwa matches it itself, so
each line's `case` shows exactly what niwa saw. The dialog wait gains a
second start time, so a lease is never followed by an immediate move. Every
doubt, whether from a workspace command or from niwa's own checks, goes
through the existing unreadable-facts and refusal rows to `cant-tell`. A
workspace that configures neither input reads exactly the facts it reads
today, so its decisions and command calls are unchanged.

Acting is untouched. The armed marker, its person-placement rule, the daily
re-check and the ledger check all stay as they are. When the owner later arms
a host whose record has passed `niwa observe summary`'s accuracy check, the
same table decides, and `act` lines become stops and wakes through retask as
they do today. A permission prompt that an in-session decline missed is one
of those `act` lines, reached after the same 10-minute wait.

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

Three places in `internal/observe` change, plus one in `internal/cli`:

- the fact gatherer, which feeds `Decide` the effective mode and the needs
  fact;
- `Decide` and its reason table, which take the new row and the changed rows;
- the unstick store, which keeps `auto_since`;
- the workspace-answers contract in `internal/cli/answers.go`, which gains the
  `needs` command, `final_say`, and the new request and answer fields.

The act path reuses all four through the hooks it already has.

### Components

- **Needs reader** (`internal/cli/answers.go`, new `needs` table). Runs the
  configured command with today's fixed environment and per-command time
  limit, passing the session identity and harness session id in the request.
  It parses the v1 document into `observe.Needs`. Any failure becomes
  `Needs{Unreadable: true, Why: needs-unreadable}`.
- **Tag matcher** (`internal/observe/needs.go`, new). A pure function from
  dialog text (or a prompt's pending-call texts) and `Needs` to a case:
  `untagged`, `non-blocking` or `blocking`. Exact substring match, with no
  normalization.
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
  - The unreadable-facts rows gain `needs-unreadable`.
  - Where `Facts.Needs` is present, the `held` row becomes `blocking-need`,
    which applies when the case is `blocking`.
  - `too-soon` measures from `max(FirstSeen, AutoSince)`.
  - `decisionReasons` gains the new words and moves the changed ones to
    `cant-tell`.
- **Unstick store** (`unstick_store.go`). Adds `auto_since` and the decided
  `since`.
- **Act hooks** (`internal/cli/observe_unstick.go`). Each of the pre-stop and
  pre-wake checks re-gathers facts and re-runs `Decide`. They add two
  refusals: `mode-changed` when the fresh `since` is later than the stored
  one, and `case-changed` when the fresh case differs from the decided one.
  Each check fetches the needs read once, alongside the facts it already
  re-reads.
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

```json
{"v": 1, "needs": [{"identity": "n-12", "need_kind": "question",
  "blocking": true, "dialog_tag": "[need n-12]"}]}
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
6. On an armed host an `act` starts retask, whose pre-stop and pre-wake hooks
   repeat steps 2-4 and refuse on `mode-changed` or `case-changed`.

On an unarmed host step 6 never runs.

## Implementation Approach

### Phase 1: Doubt rows

Move `answer-failed`, `answer-timeout`, `answer-undecided` and `no-authority`
to `cant-tell`. Add `hold-unreadable` for retask's unreadable hold record.
Regenerate the guide table and update the doc comments that call these
`leave`. This phase stands alone and changes only the record.

### Phase 2: Mode final say and `auto_since`

Add `final_say` and the request and answer fields. Move the mode ask into the
fact gatherer when `final_say` is set. Add `auto_since` to the store and the
`too-soon` row. Add the `mode-changed` hook refusal. Tests cover the lease
timeline and both override directions.

### Phase 3: Needs read and the three cases

Add the `needs` table, the v1 parser, the tag matcher, the `blocking-need` row,
`needs-unreadable`, `case` on the line, and the `case-changed` hook refusal.
Tests cover each case, mixed tags, empty lists, unknown versions, and a
permission prompt with a tagged pending call.

### Phase 4: Guide and acting text

Document the new tables and fields in `docs/guides/session-watcher.md`.
Rewrite the "Don't arm a host…" line as a stated risk, and state what an armed
host does with the new rows. No arming happens in any phase.

## Security Considerations

**Untrusted input.** The observer now reads output from two commands the
workspace configures (`needs` and `mode`), and the text of a standing dialog
or its pending calls from the session's transcript. All of it comes from the
workspace or the instance, so none of it is trusted.

- *A session forging a blocking tag in its own dialog.* Leaving a session
  alone is the safe direction, and a tag only counts when that same session's
  read lists the need as blocking. So the worst a forged tag can do is keep
  its own dialog standing.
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
and the ledger.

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
- Workspaces that configure nothing see no change.

### Negative

- Each pass can run up to two more commands per dialog session, which takes
  more of the 30-second pass budget.
- A blocking question asked without its tag is moved. The rule depends on the
  session tagging its dialogs.
- `cant-tell` lines are more frequent while a workspace command is unhealthy,
  and a session behind one is left standing for as long as it stays broken.
- The parent-gone path's answer failures also become `cant-tell`.

### Mitigations

- Commands run under today's per-command limit, and the pass's existing
  skip-first order keeps a slow workspace from starving other sessions.
- `case: untagged` on a line where the session holds a blocking need makes a
  missing tag visible in the record.
- `cant-tell` reasons name the failing input, and the existing alert route can
  report a session that stays standing.
- The guide names the parent-gone change, which affects only the record.
