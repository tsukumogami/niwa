---
schema: plan/v2
status: Active
execution_mode: multi-pr
split_mode_source: judgment
split_rationale: |
  Hard Constraint. The design and this plan land in their own pull request,
  and the implementation lands after it in a single pull request of its own,
  so a docs pull request and a code pull request can't be one pull request.
  Steps 1 to 4 are slices of one change and share that implementation pull
  request.
tracking_level: none
upstream: docs/designs/DESIGN-retask-always-applies.md
milestone: "Retask always applies, and a session can wait on a person on purpose"
step_count: 4
---

# PLAN: Retask always applies, and a session can wait on a person on purpose

## Status

Active

## Scope Summary

Implements `docs/designs/DESIGN-retask-always-applies.md` for issue #664.
`niwa retask` stops refusing a session that is waiting on a person: it stops
the session, declines every call left open, and wakes it with a fixed block
that names those calls before the caller's prompt. A session that truly can't
move without a person sets a hold with `niwa wait set --reason`, and retask
refuses a held session with `held-for-person`. The plan covers the hold
record and `niwa wait`, the hold refusal, the decline and its block, the
listings and lifecycle commands that see or remove a hold, the help text and
the guides, with the tests that pin each. Prompts raised in a subagent's
sidechain stay out of scope, as #645 tracks.

## Decomposition Strategy

A walking skeleton first: step 1 lets a session put itself on hold and makes
retask refuse it, end to end, before anything else changes. That order means
a session already has a way to ask not to be woken by the time step 2 makes
retask stop refusing on prompts. Step 2 then turns every awaiting-input
refusal into a decline with its block. Later steps teach the listings and the
lifecycle commands about holds and bring the help text and the retask guide
up to date. Each word, kind or field reaches `docs/guides/program-results.md`
and `internal/clidoc` in the same commit that adds or retires it, so the
suite stays green at every commit. Everything lands in one pull request, so
no release carries the decline without the hold.

## Steps

### Step 1: a session can hold itself, and retask refuses a held session

**Goal**: `niwa wait set --reason <text>` run inside a dispatched session
writes a hold for that session, `niwa wait clear` removes it, and `niwa
wait clear --session <id>` lets a person remove it from outside a session.
`niwa retask` refuses a held session with the state word `held-for-person`,
before its stop and again after the settle.

**Acceptance Criteria**:

- [ ] Inside a session, `niwa wait set --reason "need the API key"` exits 0
  and writes `<root>/.niwa-launch/held/<sid>.json` with schema
  `niwa.held-for-person/v1`, the session id, the reason and `set_at`, mode
  0600 in a 0700 directory (`TestWaitSet_WritesHold`).
- [ ] `niwa wait set` refuses a reason over 512 bytes, or one holding a C0 or
  C1 control, a bidi or other format character, or a line break, with
  `reason-invalid`, and writes nothing (`TestWaitSet_RefusesInvalidReason`).
- [ ] `niwa wait set` refuses with `has-dependants` while a session whose
  job entry is still listed has a mapping naming this session as its parent,
  and the refusal says a session others depend on hands its question up
  (`TestWaitSet_RefusesWithLiveDependants`); a dependant whose job entry is
  gone doesn't count, and with no live dependant it succeeds
  (`TestWaitSet_IgnoresGoneDependants`).
- [ ] `niwa wait set` with no `CLAUDE_CODE_SESSION_ID`, a malformed one, or
  one with no dispatch-origin mapping refuses with `unbound-session` and
  writes nothing (`TestWaitSet_RefusesUnboundSession`); `niwa wait clear
  --session <id>` with `CLAUDE_CODE_SESSION_ID` set refuses with
  `session-context` (`TestWaitClearSession_RefusesInsideSession`); `niwa
  wait clear` and `niwa wait clear --session <id>` remove the hold and exit 0
  when there's none (`TestWaitClear_RemovesHold`).
- [ ] `niwa retask` on a held session exits with the retask refusal code, the
  state word `held-for-person`, the reason quoted as data, when the hold was
  set, its age, and both ways to clear it, and the session isn't stopped
  (`TestRetask_RefusesHeldSession`).
- [ ] A hold written after retask's pre-stop check is caught after the settle
  and refuses with `held-for-person` without a wake
  (`TestRetask_HoldSetAfterPreStopRefusesAfterStop`); an unreadable hold
  refuses with the same word (`TestRetask_UnreadableHoldRefuses`).
- [ ] `--json` prints `niwa.wait/v1`; `docs/guides/program-results.md` and
  `internal/clidoc` list the kind, the four refusal words and the
  `held-for-person` state word, and the clidoc page test passes.
- [ ] A `@critical` functional scenario sets, shows the refusal for, and
  clears a hold with `niwa wait` from outside a session.

**Check**: Run `go test ./internal/workspace/ -run Hold` and `go test
./internal/cli/ -run 'Wait|RefusesHeldSession|HoldSet|UnreadableHold|Clidoc'`
and see every test named above listed as PASS; CI's `make
test-functional` shows the new `niwa wait` scenario passing.

**Dependencies**: None

**Files**: `internal/workspace/hold.go`, `internal/workspace/hold_test.go`,
`internal/cli/wait.go`, `internal/cli/wait_test.go`, `internal/cli/root.go`,
`internal/cli/retask.go`, `internal/cli/retask_test.go`, `internal/clidoc/`,
`docs/guides/program-results.md`, `test/functional/features/`

**Type**: code

**Complexity**: testable

### Step 2: retask declines a pending prompt instead of refusing

**Goal**: A session blocked on a permission prompt, an open
`AskUserQuestion` or `ExitPlanMode`, or an open koto question is stopped
without `--interrupt`, settled and woken. Its task starts with the fixed
decline block naming every call still open after the stop, labelled waiting
or cut by the design's labelling rule, followed by the caller's prompt. With
nothing declined the task is the caller's prompt byte for byte.

**Acceptance Criteria**:

- [ ] `ReadPendingCalls` returns each pending call's input as
  `json.RawMessage` (`TestReadPendingCalls_KeepsInput`).
- [ ] `composeTask` with no calls returns the prompt unchanged
  (`TestComposeTask_EmptyReturnsPrompt`); with calls it matches the golden
  block under `internal/cli/testdata/` (`TestComposeTask_Golden`).
- [ ] Every rune that isn't printable, and every backtick, in a call's input
  is escaped as `\uXXXX`; a tool name outside `[A-Za-z0-9_.:-]{1,64}` renders
  as `(unnamed tool)`; a fuzz target finds no input that puts a line break,
  a backtick or a format character inside the block
  (`TestComposeTask_EscapesInput`, `FuzzComposeTask`).
- [ ] Each input is cut at 512 escaped bytes with a `...[N bytes cut]`
  marker; the block, its fixed text, the names-lost line and the `and N
  more` tail stay within 4096 bytes and 16 calls (`TestComposeTask_Caps`).
- [ ] `labelDeclined` labels a person-prompt tool waiting, a lone call seen
  before the stop of a live-waiting session waiting, a lone call a waiting
  stop note names waiting, and every other call cut, two open calls
  included (`TestLabelDeclined`). The golden data has a block with both
  headings and a cut-only block with the waiting heading left out.
- [ ] A live session waiting on a permission prompt is stopped without
  `--interrupt` and woken with a task whose block names the prompted call
  under "Declined while waiting for approval (not run):" exactly once,
  followed by the caller's prompt. The only command the deliverer sends is
  the resume with that task: nothing approves, denies or answers the call
  (`TestRetask_DeclinesPermissionPrompt`).
- [ ] A busy session with no waiting signal still refuses `busy` without
  `--interrupt` (`TestRetask_BusyStillNeedsInterrupt`).
- [ ] The post-stop read decides what's declined: a call answered between
  the reads is left out, and a call seen only after the stop is named once
  and labelled cut (`TestRetask_DeclinesPostStopCalls`).
- [ ] Retask's stop of a live-waiting session writes the stop note with
  prior class `awaiting-input` or `attached`; a delivered wake removes the
  note and a failed wake keeps it (`TestRetask_StopNoteForWaitingSession`).
- [ ] A session with an open `AskUserQuestion` call, and a session whose only
  person-facing item is an open koto question, are retasked rather than
  refused (`TestRetask_AppliesToOpenAskUserQuestion`,
  `TestRetask_AppliesToOpenKotoQuestion`).
- [ ] Inputs retask can't read cost names, not the wake. An unreadable
  transcript or a cut tail (`ErrPendingUnknown`) wakes with the fallback
  line. An unreadable stop note wakes with labels from the first two cases
  of the labelling rule. A failed koto read or a missing anchor wakes with
  nothing added. A missing transcript still refuses `transcript-gone`
  (`TestRetask_ReadFailuresWake`).
- [ ] A prompt over `maxArgStringBytes - 4096` is refused before the stop
  (`TestRetask_PromptReserve`); `TestRetaskPromptByteIdentical` still passes
  for an idle session.
- [ ] The text result says `declined N call(s)` and the JSON result carries
  `declined` as `[{tool, label}]` and `names_lost`, never the input;
  `awaiting-input` leaves retask's words in `program-results.md` and
  `internal/clidoc`, and the existing tests that pinned it now assert the
  decline.
- [ ] An opt-in live check, run like the guide's other live checks, shows a
  session resumed on the floor build recording an open call as interrupted
  without running it; the guide records the build it last passed on.

**Check**: Run `go test ./internal/observe/sources/ -run PendingCalls` and
`go test ./internal/cli/ -run
'ComposeTask|LabelDeclined|Retask|Clidoc'` and see every test named above
listed as PASS; run the live check by hand on the floor build and see the
open call recorded as interrupted and not run.

**Dependencies**: Step 1

**Files**: `internal/observe/sources/transcript_calls.go`,
`internal/observe/sources/transcript_calls_test.go`,
`internal/cli/retask_decline.go`, `internal/cli/retask_decline_test.go`,
`internal/cli/retask.go`, `internal/cli/retask_guard.go`,
`internal/cli/retask_deliver.go`, `internal/cli/retask_questions.go`,
`internal/cli/retask_test.go`, `internal/cli/retask_guard_test.go`,
`internal/cli/testdata/`, `internal/clidoc/`,
`docs/guides/program-results.md`

**Type**: code

**Complexity**: critical

### Step 3: the listings show a hold, and the lifecycle commands remove it

`niwa sessions` shows a `held` marker and a `held_for_person` field (an unreadable hold included), `niwa stop` and `niwa resume` report a hold without clearing it, and reap and destroy remove holds and stop notes, with tests for each and the field in `docs/guides/program-results.md` and `internal/clidoc`.

### Step 4: retask's help text and the retask guide describe the decline and the hold

`niwa retask --help` and the retask section of `docs/guides/ephemeral-session-instances.md` describe the decline, the block and its labels, `niwa wait` and the `held-for-person` refusal, and drop the warning against a hand resume.
