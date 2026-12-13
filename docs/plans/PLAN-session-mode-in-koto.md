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
observer pass, sends mode switches to koto, leaves a dialog standing while
its question is open, and wakes the session through the observer's dialog act
when that question is answered on the same host. This plan covers the whole
design, in six steps that each add one behaviour someone can run.

## Decomposition Strategy

Walking skeleton. Step 1 sets a mode in koto and shows it in `niwa sessions`
with koto as the source. That path crosses koto's anchor mode record, `koto
session mode get`, the `niwa answers koto` adapter, the final mode table and
niwa's session view, on one dispatched session. Step 2 makes the observer
decide on that value every pass. The later steps add the dispatch seed, the
switch from niwa, the dialog tie and the answered wake, each on top of what
already works. A step that needs koto lands koto's change in a koto release
first.

## Steps

### Step 1: a mode set in koto shows in niwa sessions with koto as the source

**Goal**: A session's mode, set through koto, reaches niwa's view of that
session. The path runs from koto's anchor mode record and `koto session mode
get`, through the hidden `niwa answers koto` adapter named in a
`[session.answers.mode]` table with `final = true`, to `niwa sessions`. It runs
on one dispatched session in a connected workspace. koto's half is the koto
issue "anchor mode record and `koto session mode set|get`", which lands and
ships in a koto release first. It also covers removing niwa's name from `koto
session anchor correct`'s help.

**Acceptance Criteria**:

- [ ] With koto installed and niwa absent, `koto session mode set
  --harness-session <id> attended` exits 0, and `koto session mode get
  --harness-session <id> --json` prints `"state": "recorded"`, `"value":
  "attended"`, `by`, `via`, `at` and `"origin": "set"`.
- [ ] `koto session mode get` on a session id koto has never seen exits 4.
  On a session with no mode it exits 0 with `"state": "absent"`.
- [ ] No koto command's help or output contains the word `niwa`.
- [ ] `koto session mode get` for one session returns in under two seconds
  on a store holding several thousand sessions.
- [ ] In a workspace whose mode table names `niwa answers koto --koto
  <abs path>` with `final = true`, after the koto set above, `niwa sessions
  <target> --json` shows the session's mode as `interactive` with source
  `koto`, who set it and when.
- [ ] In the same workspace, a session koto has no mode for shows its mode
  fields as `not-recorded` rather than niwa's own value.
- [ ] `final = true` on the `leave_standing` table, or on a mode table with
  no `command`, is refused when the config loads, and the error names the
  key.
- [ ] With the koto path pointing at a file others can write, `niwa answers
  koto` answers `undecided` and the session view shows the read failed. It
  shows no mode.

**Check**: In a test workspace with the koto release installed, run `koto
session mode set --harness-session <id> attended`, then `niwa sessions
<target> --json`, and see `"mode": "interactive"` with `"source": "koto"`
and a `set_at` matching the set. The functional scenario with a fake koto
(`test/functional/features/session-watcher-koto.feature`, "mode set in koto
shows in sessions") passes under `make test-functional`.

**Dependencies**: None

**Files**: `internal/cli/answers_koto.go`, `internal/cli/answers.go`,
`internal/config/session.go`, `internal/cli/session_facts.go`,
`internal/clidoc`

### Step 2: the observer decides each session on koto's mode at every pass

**Goal**: In a connected workspace, every observer pass reads each watched,
live session's mode from koto before deciding. The decision uses koto's
value, and niwa's own record follows it. A failed read leaves the session
alone for that pass.

**Acceptance Criteria**:

- [ ] A session dispatched `interactive` whose mode is then set to
  `unattended` in koto is decided as auto at the next pass. On an unarmed
  host its decision line reads would-act, with `mode_source: koto`.
- [ ] A mode changed in koto between two passes is acted on at the second
  pass, not later.
- [ ] After that pass, `niwa sessions <target>` shows the koto value even if
  `final` is then removed from the config.
- [ ] When koto exits non-zero or times out for a session, its decision line
  reads `answer-failed` or `answer-timeout` and the session is left alone.
  niwa's own mode is never used for it, and the next pass asks again.
- [ ] When koto has no mode for a session, its decision line reads
  `mode-no-record` and the session is left alone.
- [ ] A session whose koto anchor moved to a successor in another family
  reads `answer-undecided` and is left alone.
- [ ] With 20 watched sessions and every read under one second, every session
  is decided within one pass's 30-second budget. A session the budget skips
  is decided first at the next pass.
- [ ] A workspace without `final` decides exactly as before, and starts no
  koto process.

**Check**: Run `niwa observe run --once` twice over a test workspace with a
fake koto. Switch the fake's mode for one session from `attended` to
`unattended` between the runs, then read `niwa observe log --since` for that
session. The first line shows `leave` with mode interactive. The second
shows would-act with `mode_source: koto`. The functional scenario
"mode change between passes" passes.

**Dependencies**: Step 1

**Files**: `internal/observe/watcher.go`, `internal/observe/decide.go`,
`internal/observe/record.go`, `internal/cli/answers.go`

### Step 3: a dispatched session starts with its dispatch mode recorded in koto

In a connected workspace, dispatch seeds koto's mode once at anchor open with origin launch, and resume keeps it.

### Step 4: niwa mode set switches the mode koto holds

In a connected workspace, `niwa mode set` records the switch in koto, copies koto's record back, and refuses with a named word when koto refuses.

### Step 5: a dialog tied to an open person question is left standing

An auto session standing on the dialog for its own open owner question is left standing with reason question-open, while an open question shields no other dialog.

### Step 6: an answer given on this host wakes the standing session and tells it

When the tied question is answered on this host, the observer's pass wakes the session through its dialog act and tells it so, skipping a prompt with another owner; an answer given elsewhere wakes nothing.

## Implementation Sequence

Steps run in order. Step 4 needs only step 1 and can run beside steps 2 and
3. Step 6 follows step 5. No step's check arms the observer: the act paths
are shown as would-act lines on an unarmed host.

### koto issues to file

These koto changes are prerequisites. File each in tsukumogami/koto before
the niwa step that needs it, and land it in a koto release first. None of
them names niwa.

1. **Anchor mode record and `koto session mode set|get`** (before step 1).
   This is a host-local `koto/anchor/mode` file beside the authority record,
   holding value, by, via, at and origin. It's copied into every successor
   under the family lock, leaves a moved pointer in a predecessor, and is
   dropped on import. The set writes a `mode_set` event. The get uses exit
   codes 0 (recorded or absent), 3 (unreadable), 4 (unknown family) and 5
   (moved), and stays exact on large stores.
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
   person questions. With `--prompt`, it ties the pending dialog call by
   header tag, identity in the text or exact text, raised before the call.
   Each result carries identity, recipient, state, decider kind and `here`
   from the sealed note.
5. **Optional: an aimed index read for cloud stores** (no step waits on it).
   It lets `decisions raised` answer under an incomplete cloud index instead
   of refusing.

### Outside this plan

Step 6 depends on niwa#861, the prompt-owner skip for armed dialog acts. If
#861 hasn't landed, step 6 carries the skip itself. Step 6 also reuses the
`told` map and act kinds from the orphan-return and due-wake changes when
they've landed, and adds them in the same shape when not.
