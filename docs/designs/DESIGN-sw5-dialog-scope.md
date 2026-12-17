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
