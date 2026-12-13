---
schema: plan/v2
status: Active
execution_mode: multi-pr
split_mode_source: intent
split_rationale: |
  Hard Constraint. Each step's niwa change calls koto commands that must ship
  in a koto release first, so the work lands across two repositories in order:
  koto's change for a step, then niwa's.
tracking_level: none
upstream: docs/designs/DESIGN-session-mode-in-koto.md
milestone: "Session mode in koto"
step_count: 6
---

# PLAN: Session mode in koto

## Status

Active

## Scope Summary

koto keeps each agent session's mode, with who set it, how and when, and
answers exact reads of that mode and of the session's own questions to a
person. niwa reads both through the workspace-answer contract on every
observer pass and in every removal decision, sends mode switches to koto,
leaves a dialog standing while its question is open, and wakes the session
through the observer's dialog act when that question is answered on the same
host. This plan covers the whole design, in six steps that each add one
behaviour someone can run.

## Decomposition Strategy

Walking skeleton. Step 1 sets a mode in koto and has the observer decide on
it at the next pass, with `niwa sessions` showing the same value and koto
named as the source. That path crosses koto's anchor mode record, `koto
session mode get`, the `niwa answers koto` adapter, the final mode table, the
observer's pass and niwa's session view, on one dispatched session. The view
and the decision land together, so no build shows a mode the observer doesn't
act on. Step 2 makes removal take the same value. The later steps add the
seed and backfill, the switch from niwa, the dialog tie and the answered
wake, each on top of what already works. A step that needs koto lands koto's
change in a koto release first.

## Steps

### Step 1: the observer decides on the mode koto holds, and niwa sessions shows it

**Goal**: In a connected workspace, every observer pass reads each watched,
live session's mode from koto before deciding, and `niwa sessions` shows the
same value with koto as the source. The path runs from koto's anchor mode
record and `koto session mode get`, through the hidden `niwa answers koto`
adapter named in a `[session.answers.mode]` table with `final = true`, to the
observer's decision and the session view. Because a session niwa called
interactive can now read unattended and be acted on, this step applies #861's
prompt-owner skip to every act it starts, and carries the skip itself if
#861 hasn't landed. koto's half is the koto issue "anchor mode record and
`koto session mode set|get`", which lands and ships in a koto release first.
Until step 2, removal keeps reading niwa's record, which this step's copy
keeps within one pass of koto's.

**Acceptance Criteria**:

- [ ] With koto installed and niwa absent, `koto session mode set
  --harness-session <id> attended` exits 0, and `koto session mode get
  --harness-session <id> --json` prints `"state": "recorded"`, `"value":
  "attended"`, `by`, `via`, `at` and `"origin": "set"`.
- [ ] `koto session mode get` exits 0 with `"state": "unknown"` for a session
  id koto has never seen, and `"state": "absent"` for a session with no mode.
  `koto session mode set` on an unknown id exits 2 with `"error":
  "unknown-session"`.
- [ ] No koto command's help or output contains the word `niwa`.
- [ ] `koto session mode get` for one session returns in under two seconds
  on a store holding several thousand sessions.
- [ ] After a koto set to `attended`, `niwa sessions <target> --json` shows
  the session's mode as `interactive` with source `koto`, who set it and
  when.
- [ ] A session dispatched `interactive` whose mode is then set to
  `unattended` in koto is decided as auto at the next pass. On an unarmed
  host its decision line reads would-act, with `mode_source: koto`, and
  `niwa sessions` shows `auto` from koto.
- [ ] A mode changed in koto between two passes is acted on at the second
  pass, not later.
- [ ] A session whose prompt has another owner, set to `unattended` in koto,
  reads `leave` with reason `prompt-owned` and is never acted on.
- [ ] When koto exits non-zero, times out, answers `unreadable` or reports a
  moved family, the decision line reads `answer-failed`, `answer-timeout` or
  `answer-undecided` and the session is left alone. niwa's own mode is never
  used for it, and the next pass asks again.
- [ ] When koto has no mode for a session, its decision line reads
  `mode-no-record`, the session is left alone, and `niwa sessions` shows the
  mode fields as `not-recorded` rather than niwa's own value.
- [ ] With 20 watched sessions and every read under one second, every session
  is decided within one pass's 30-second budget. A session the budget skips
  is decided first at the next pass. `niwa sessions` past its 30-second
  budget shows the remaining sessions' mode as `answer-timeout`.
- [ ] `final = true` on the `leave_standing` table, or on a mode table with
  no `command`, is refused when the config loads, and the error names the
  key.
- [ ] With the koto path pointing at a file others can write, `niwa answers
  koto` answers `undecided`. The session is left alone and the view shows no
  mode.
- [ ] A workspace without `final` decides exactly as before and starts no
  koto process.

**Check**: Run `niwa observe run --once` twice over a test workspace with a
fake koto. Switch the fake's mode for one session from `attended` to
`unattended` between the runs, then read `niwa observe log --since` for that
session and run `niwa sessions <target> --json`. The first line shows `leave`
with mode interactive; the second shows would-act with `mode_source: koto`,
and the view shows `auto` from koto. The functional scenarios "mode set in
koto shows in sessions" and "mode change between passes" in
`test/functional/features/session-watcher-koto.feature` pass under `make
test-functional`.

**Dependencies**: None

**Files**: `internal/cli/answers_koto.go`, `internal/cli/answers.go`,
`internal/config/session.go`, `internal/observe/watcher.go`,
`internal/observe/decide.go`, `internal/observe/record.go`,
`internal/cli/session_facts.go`, `internal/clidoc`

### Step 2: removal never takes an instance whose session koto holds attended

**Goal**: In a final workspace, the removal rule takes each session's mode
from koto, in the reap pass, in every cleanup that applies the rule, and in
the re-read just before a removal. A unit whose session's koto mode is
attended, or whose mode read is unreadable, is never removed, whether through
#854's over seam or a retire mark. An absent koto mode falls back to niwa's
record for keeps only. This step is written against niwa#854's code: rebase
onto it before starting, so the stopped-unit path and the marked-unit path
go through the same rule and re-read.

**Acceptance Criteria**:

- [ ] A stopped unit with a valid retire mark, whose session koto holds
  `attended`, is kept by a reap pass with the interactive-mode keep reason
  and is still on disk afterwards.
- [ ] A unit the over command names as over, whose session koto holds
  `attended`, is kept the same way.
- [ ] A unit whose koto read fails, times out or answers `unreadable` is kept
  with "its mode record can't be read", whatever its liveness or mark.
- [ ] A unit whose session is set to `attended` in koto between the rule's
  read and the re-read before removing is not removed.
- [ ] A unit whose session koto holds `unattended`, and that nothing else
  keeps, is removed as before.
- [ ] A unit whose session koto has no mode for, with niwa's record holding
  `interactive` set by a person, is kept. With niwa's record holding nothing,
  it adds no mode keep.
- [ ] `TestSessionFactReadersHaveOnlyKnownCallers` passes with `kotoModeFact`
  in `factReaders` and an entry for its use in `unitSessionFacts`; destroy,
  reset and cleanup still don't reach any fact reader.
- [ ] A workspace without `final` removes exactly as before and starts no
  koto process.

**Check**: Over a test workspace with a fake koto and two stopped, marked
units, set one unit's session to `attended` and the other's to `unattended`
in the fake, then run a reap pass. The attended unit's instance remains and
`niwa observe log` names the mode keep; the other is removed. Make the fake
fail for a third unit and see it kept as unreadable. `go test
./internal/cli/... ./internal/removal/...` passes.

**Dependencies**: Step 1

**Files**: `internal/cli/removal_facts.go`,
`internal/cli/removal_facts_test.go`, `internal/cli/answers.go`

### Step 3: koto starts from niwa's current mode, and older sessions are backfilled

In a connected workspace, dispatch, resume and retask seed koto with niwa's current recorded mode, an older session gets niwa's mode copied into koto once, and a final setting under an unregistered root leaves the session alone as answers-unregistered with a warning.

### Step 4: niwa mode set switches the mode koto holds

In a connected workspace, `niwa mode set` records the switch in koto, copies koto's record back, and refuses with a named word when koto refuses.

### Step 5: a dialog tied to an open person question is left standing

An auto session standing on the dialog for its own open owner question, or one raised by a workflow it runs that the dialog names, is left standing with reason question-open, while an open question shields no other dialog.

### Step 6: an answer given on this host wakes the standing session and tells it

When the tied question is answered on this host, the observer's pass wakes the session through its dialog act and tells it so, skipping a prompt with another owner; an answer given elsewhere wakes nothing.

## Implementation Sequence

Steps run in order. Step 2 waits for niwa#854 to land and rebases onto it.
Step 4 needs only step 1 and can run beside steps 2 and 3. Step 6 follows
step 5. No step's check arms the observer: the act paths are shown as
would-act lines on an unarmed host.

### koto issues to file

These koto changes are prerequisites, each landed in a koto release before
the niwa step that needs it. None of them names niwa. Items 1 to 4 are filed
as tsukumogami/koto#945, #946, #947 and #948; item 5 isn't filed, since no
step waits on it.

| Item | koto issue | Needed before |
|------|-----------|---------------|
| 1 | tsukumogami/koto#945 | step 1 |
| 2 | tsukumogami/koto#946 | step 1 |
| 3 | tsukumogami/koto#947 | step 3 |
| 4 | tsukumogami/koto#948 | step 5 |
| 5 | not filed | none |

1. **Anchor mode record and `koto session mode set|get`** (before step 1).
   This is a host-local `koto/anchor/mode` file beside the authority record,
   holding value, by, via, at and origin. It's copied into every successor
   under the family lock: the clear branch, which already carries the
   observed marker, and the `-sN` and new-id resume branches, which carry
   nothing today. A clear or new-id resume leaves a moved pointer in the
   predecessor, and the file is dropped on import. The set writes a
   `mode_set` event. The get reports every outcome as a JSON state word with
   exit 0 (`recorded`, `absent`, `unknown`, `unreadable`, `moved`); the set
   exits 2 with an error word (`unknown-session`, `moved`). Non-zero exits
   stay koto's own, so 4 still means only a read deadline. Both stay exact on
   large stores.
2. **Remove niwa's name from `koto session anchor correct`'s help** (before
   step 1).
3. **Seed the mode at anchor open** (before step 3). `koto session anchor
   open --record-mode` reads `KOTO_SESSION_MODE` and records it with origin
   `launch` only when no mode is recorded or carried. The start hook passes
   the flag, retries without it on an older koto, and unsets the variable in
   session shells.
4. **`koto decisions raised --harness-session <id> [--prompt=<sid>/<call
   id>] --json`** (before step 5). This is an exact walk of the session's
   anchor family through the bounded index, which refuses rather than scans
   and stops at a fixed member count. Without `--prompt`, it lists open
   person questions. With `--prompt`, it ties the pending dialog call by a
   new rule: any one of the header tag, the identity in the text, or exact
   text, raised before the call. This is not the existing check before a
   person answer is recorded, which needs header, text, labels and the
   calling session all to match and stays unchanged; the two share only the
   transcript reader. A question whose identity the dialog names may also
   come from a raiser outside the family, accepted after one exact read of
   that raiser finds a held-by link to a member of the family. Each result
   carries identity, recipient, state, decider kind and `here` from the
   sealed note.
5. **Optional: an aimed index read for cloud stores** (no step waits on it).
   It lets `decisions raised` answer under an incomplete cloud index instead
   of refusing.

### Outside this plan

Step 2 is written against niwa#854 (the over seam, retire mark and ledger)
and rebases onto it; it doesn't start until #854 lands. Steps 1 and 6 use
niwa#861's prompt-owner skip for armed dialog acts; if #861 hasn't landed,
step 1 carries the skip itself and step 6 reuses it. Step 6 also reuses the
`told` map and act kinds from the orphan-return (#786) and due-wake (#822)
changes when they've landed, and adds them in the same shape when not.
