---
schema: design/v1
status: Draft
problem: |
  `niwa retask` refuses any dispatched session that looks like it is waiting
  on a person: a pending permission prompt, an open AskUserQuestion or
  ExitPlanMode call, a waiting job state, or an open koto question. A session
  blocked that way can only wait for someone to attach, and a hand resume
  leaves it carrying on without an answer or, in one case, re-running the
  prompted command. Issue #664 asks for retask to apply to every session, to
  decline a pending prompt rather than answer it, and for a session that truly
  can't move without a person to say so itself.
---

# DESIGN: Retask always applies, and a session can wait on a person on purpose

## Status

Draft

## Context and Problem Statement

`niwa retask <target> <prompt>` hands a dispatched session its next task in
the same session: it stops a live session under the instance lock, waits for
the stop to settle, and wakes it with `claude --bg --resume <sid> -- <prompt>`
(`internal/cli/retask.go`, `retaskCore`; the wake in
`internal/cli/retask_deliver.go`). The prompt reaches the session byte for
byte; `TestRetaskPromptByteIdentical` pins that.

Before it stops anything, and again once the stop settles, retask refuses
with the state word `awaiting-input` under every flag, `--interrupt`
included, when any of these hold:

- the job state carries a block or a `needs` value, or the listing row reads
  `waiting` (`classify`, through `activityOf` in
  `internal/cli/worker_observe.go`);
- the transcript ends on an unanswered `AskUserQuestion` or `ExitPlanMode`
  call, or the transcript can't be read (`guardTranscript` in
  `internal/cli/retask_guard.go`);
- for a stopped session, the transcript ends on an unanswered call that no
  stop note of niwa's names, which is how a bare permission prompt shows up,
  since it leaves only the call; or the stop note's prior class reads
  `awaiting-input` or `attached`;
- the session's koto workflows hold an open question addressed to a person,
  or those questions can't be read (`questionsRefusalText`).

The help text adds a warning: don't resume such a session by hand with
`claude --bg --resume`, because Claude Code records the prompt as
interrupted and the session carries on without the person's answer. Issue
#664 records a worse case, where a plain respawn re-ran the prompted command
as written.

So a session blocked on a prompt has one way forward: a person attaches and
answers. A person who has seen the prompt and knows the command shouldn't run
has no supported way to decline it and redirect the session. The refusal also
covers sessions that other sessions depend on. A coordinator in a dispatched
fleet that stops on a prompt holds up every worker waiting on it, and retask
can't move it.

Issue #664 sets the requirements. Its section "Requirement: retask always
applies" says retask covers every dispatched session, workers and
coordinators alike; a pending prompt, an open `AskUserQuestion` or an open
`ExitPlanMode` doesn't exempt a session; and the retasked session decides for
itself whether it still needs to wait. A pending prompt is declined, never
answered, and the woken session's task names the declined call (the tool and
its input as the transcript shows it) and carries a hint that it was declined
and must not be re-run as written. A session that really can't move until a
person answers sets a deliberate "waiting on a person, on purpose" state for
itself, and only that state exempts it from retask. The session sets it, the
session clears it, and retask's refusal names it.

The issue's first section asked for the decline as an explicit route, with
retask's refusal unchanged without it. The later requirement that retask
always applies supersedes that: declining is what retask does to a pending
prompt, and there is no separate form.

The issue leaves three questions open: how the deliberate state is set,
cleared, recorded and shown by `niwa stop`, `niwa resume` and the listings;
how the declined call is recorded so a later retask, stop or resume doesn't
treat it as a call niwa cut (#644); and what happens when a subagent raised
the prompt (#645).

Two related issues shape the edges. #643 shows a stop note outliving its stop
and refusing a session that nothing blocks any more, with a refusal that
doesn't name the note. #644 shows two windows in which a person's prompt is
written into a stop note as a call niwa cut, so a later retask wakes the
session past the prompt.

Out of scope: prompts raised inside a subagent's sidechain. The transcript
reader skips sidechain lines, and whether such a prompt reaches the main
session's job state at all hasn't been observed (#645). The edge cases in
#482 are also out of scope.

## Decision Drivers

- **Retask never approves or answers anything.** The only thing it may do to
  a pending call is decline it. The worst a retask can do is cancel a call,
  never run one.
- **Always applies.** Being blocked on a prompt or an open question never
  exempts a session, coordinator or worker. Only a state the session set for
  itself refuses.
- **The woken session decides.** Retask doesn't judge whether the session
  still needs a person; it hands over what was declined and lets the session
  choose to wait again.
- **A declined call is named and fenced.** The woken session sees which call
  was declined and is told not to re-run it as written, so the re-run failure
  #664 records is addressed in the task itself.
- **Nothing changes for the plain case.** With nothing declined, the task
  stays byte-identical to the caller's prompt.
- **No stale refusals.** The deliberate state can't outlive the session or
  refuse silently: the refusal names it and says how it is cleared, unlike the
  stop note in #643.
- **Fits the existing stores and words.** Records live in the launch store
  next to stop notes, and refusals use retask's closed set of state words in
  `docs/guides/program-results.md`.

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
