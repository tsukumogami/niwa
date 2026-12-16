---
schema: plan/v1
status: Active
execution_mode: multi-pr
split_mode_source: flag
split_rationale: |
  Hard Constraint. The session-state reader for v2 (issue 2) must ship in a
  release before the change that writes v2 (issue 3) merges, so that rolling
  back from the writing release to the reading one leaves state files alone.
  The two can't share a pull request or a release. The check of two Claude
  Code behaviours (issue 8) starts and resumes real background sessions on a
  disposable VM, which can't run inside the other issues' pull requests, and
  the resume claims (issue 9) wait for its result. The remaining issues are
  split on Incremental Value: each moves one command, or one reader, onto
  the shared placement and is usable on its own.
tracking_level: none
upstream: docs/designs/DESIGN-actor-attribution.md
milestone: "Person and agent attribution"
issue_count: 11
---

# PLAN: actor-attribution

## Status

Active

## Scope Summary

This plan builds the attribution design: one shared test that places niwa's
caller as a person, an identified agent, an unidentified agent or unknown,
used by `niwa mode set`, `niwa wait clear`, `niwa retire`, `niwa observe arm`
and a new `niwa instance state-path`, with every fact those commands write
naming who set it. Resumes are claimed by a niwa-owned hook and read as
unattributed, and the session state moves to v2 across two releases.

## Decomposition Strategy

Horizontal, following the eleven issues the design lists. The shared
placement package (issue 1) is a prerequisite for every command that uses
it. The record shapes and their write path (issues 2 and 3) are a
prerequisite for every command that writes an attribution, so those land
first. Issue 3 owns every record's schema and write path, so each field
lives in one place, and the command issues only choose what attribution to
pass. After that the commands move onto the placement independently:
`mode set` and `wait clear` (issue 4) and `retire` (issue 5) need the
records; `state-path` (issue 6) and `observe arm` (issue 7) need only the
placement. The resume work is split three ways: the check of Claude Code's
behaviour on a disposable VM (issue 8), the claims themselves (issue 9), and
the removal and watcher readers that act on them (issue 10). The guides
issue (issue 11) comes last and checks that the sections each code issue
wrote agree.

A walking skeleton doesn't fit here: the first useful end-to-end path, an
agent's `mode set` recorded under its own name, already needs the placement,
the v2 reader released ahead of time and the v2 writer, so a thinner slice
would cross the release boundary the design requires.

## Issue Outlines

### Issue 1: refactor(callerplace): move caller placement into a shared package and harden the walk

**Goal**: Add `internal/attribution` (the `Attribution` type and its three kinds) and `internal/callerplace` (the ancestor walk and caller-key lookup moved out of dispatch, `Terminal`, `Place` and `Subtree`), harden the walk as the design's first decision says, and have dispatch read `Ancestry` and `KeySession` with its rules and texts unchanged.

**Acceptance Criteria**:
- [ ] `internal/attribution` imports only the standard library and defines `Attribution{Kind, Session, Evidence}` with kinds `person`, `agent` and `unknown`.
- [ ] `Place` returns `person` only when every ancestor was read, none is an agent, and the process has a controlling terminal; a test covers every row of the placement table.
- [ ] An ancestor whose environment can't be read, or a process with no controlling terminal, places as `unknown`, never `person`.
- [ ] A caller with its identity variables removed, and a caller run through `exec env -i` from an agent's tool shell, places as an agent.
- [ ] A reused pid (a parent that started after its child, or a parent pid that changed during the walk) doesn't splice two processes together; the walk gives `unknown`.
- [ ] An ancestor whose executable sits under Claude Code's versioned install directory counts as an agent binary even when its `argv[0]` is rewritten.
- [ ] Placement reads only variable names from an ancestor's environment, never values.
- [ ] `Subtree` follows lineage links over dispatch ids, only those marked `keyed` or `observed`, and returns the subtree across a resumed parent.
- [ ] `liveDependants` reads the same lineage links but counts the union, which changes what `wait set` counts: today it counts mappings whose `parent_session_id` names the session, one level; after this it also counts the direct children found through `keyed` or `observed` lineage links, so a child still counts after its parent is resumed under a new session id. A live child linked only by another source, or with no lineage entry or an unreadable one, still counts, because a hold over it would strand it; only the subtree, which grants authority, follows `keyed` and `observed` links alone. Tests pin each side: the resumed-parent child counts, an unverified child and one with no lineage entry still refuse `wait set`, and the subtree still leaves unverified links out.
- [ ] Dispatch's existing tests pass with only the seam they set changed (`readCallerAncestry` moves with the walk), and dispatch's warning texts are byte-identical.

**Dependencies**: None

**Type**: code
**Complexity**: critical
**Files**: `internal/attribution/attribution.go`, `internal/callerplace/`, `internal/cli/dispatch_ancestry.go`, `internal/cli/dispatch_caller_key.go`, `internal/cli/wait.go`

### Issue 2: feat(state): read session-state v2 and never set aside a newer schema (release A)

**Goal**: Teach every session-state reader and writer to read both `niwa.session-state/v1` and `v2`, and to refuse, with a clear error, a write to a file whose schema is newer than its own instead of setting that file aside. Nothing new is written.

**Acceptance Criteria**:
- [ ] A v2 state file, including entries of the `outside-resume` kind and mode facts carrying an attribution, reads without error and without losing its interactive mode.
- [ ] A write (any ledger append: retask, resume, watch, observer) against a file whose schema is newer than the binary's refuses with an error naming the schema, and leaves the file byte-identical on disk.
- [ ] Every write still produces a v1 file; a test asserts no v2 field is written.

**Dependencies**: None

**Type**: code
**Complexity**: testable
**Files**: `internal/workspace/session_state.go`

### Issue 3: feat(state): own the attribution schema and write path for every record, and write session-state v2 (release B)

**Goal**: Define and write the `attribution` object in every record the design names (the session state's mode fact, the launch record's caller, the removal mark, the wait record and document, `niwa.mode/v1` and `niwa.retire/v1`), write `niwa.session-state/v2` whenever a fact needs a v2 field, and read legacy facts as unverified. The command issues pass an attribution into these writers; none of them changes a record's shape.

**Acceptance Criteria**:
- [ ] Each record named above carries an `attribution` object of the shape in the design's Key Interfaces when written by this version, and a record without one reads as it does today.
- [ ] A unit test writes a v2 state file from fixture facts (an attribution, a `via` value and an `outside-resume` entry) and checks its shape; the commands that produce `via` and `outside-resume` come in issues 4 and 9.
- [ ] A state file moves to v2 only when a fact needs a v2 field; a file that gains none stays v1.
- [ ] A mode fact written by a person before the upgrade reads as a person fact marked unverified, and the removal rule's keep line says "unverified".
- [ ] A mode fact written by an agent produces the keep line "mode interactive, set by agent <id>", naming the agent session.
- [ ] `internal/clidoc` and `docs/guides/program-results.md` list the new fields under the versioning rule, and the page test passes.
- [ ] The pull request carries the release-note text for release B: release A is the downgrade floor, and a downgrade below it sets v2 files aside.
- [ ] This issue isn't merged until a release carrying <<ISSUE:2>> is published.

**Dependencies**: Blocked by <<ISSUE:1>>, <<ISSUE:2>>

**Type**: code
**Complexity**: testable
**Files**: `internal/workspace/session_state.go`, `internal/attribution/attribution.go`, `internal/cli/launch_records.go`, `internal/cli/session_hold.go`, `internal/removal/mark.go`, `internal/removal/session_keep.go`, `internal/clidoc/`, `docs/guides/program-results.md`

### Issue 4: feat(mode): place the caller for `niwa mode set` and `niwa wait clear`

**Goal**: `niwa mode set` and `niwa wait clear`, with or without `--session`, stop choosing a session from `CLAUDE_CODE_SESSION_ID` (`wait set` keeps that lookup) and follow the design's caller table: a person acts on any dispatched session, an identified agent on its own session and its subtree recorded as the agent, a mode or hold a person asked for refuses `person-set`, and an unplaced caller refuses `caller-unplaced`, with refusal texts that tell an agent to ask a person.

**Acceptance Criteria**:
- [ ] With the session variables removed, from an agent's process tree, `mode set` isn't recorded as a person's change: it is refused or recorded as the agent.
- [ ] An identified agent switches a worker in its subtree, and the fact is recorded with the agent's attribution.
- [ ] An identified agent targeting a session outside its subtree is refused `session-context`.
- [ ] A coordinator can't move a worker off a mode a person asked for, including an in-session interactive switch and a person-dispatched mode; it is refused `person-set`.
- [ ] An unidentified agent is refused `unbound-session`; an unknown caller is refused `caller-unplaced`.
- [ ] An agent switching its own session during a person-labelled, unclaimed turn is recorded `via: in-session-turn`.
- [ ] `wait clear --session` applies the same rows, with `person-set` for a hold a person asked for, and the wait set records whether its turn was person-labelled.
- [ ] `wait clear` without `--session` places the caller and clears only the session its caller key maps to: an agent that sets `CLAUDE_CODE_SESSION_ID` to another session's id doesn't lift that session's hold, and an agent clearing a hold a person asked for, its own included, is refused `person-set`.
- [ ] `wait set` keeps finding its session through the `CLAUDE_CODE_SESSION_ID` lookup on purpose, since adding a hold is the safe direction, and the hold's attribution comes from `Place`, never from the looked-up id: a test sets the variable to another session's id and checks the hold records the caller's placement, not that session.
- [ ] A dispatcher that isn't an identified agent keeps: an interactive mode whose launch record has no dispatcher attribution (written before release B, or dropped by a release A resume), records kind `unknown`, or records an agent with no identified session, holds as an unverified person's, and an agent's switch to auto, on its own session or one in its subtree, is refused `person-set`. Tests cover a launch record with no attribution, one with kind `unknown`, and one with an unidentified agent.
- [ ] A hold with no attribution, or no record of whether a person's turn set it, reads as one a person asked for: an agent's `wait clear`, with or without `--session`, is refused `person-set`. A test covers a hold with neither.
- [ ] `mode set` no longer returns `person-turn-required`, and the word stays in the closed set.
- [ ] A functional scenario runs the person-at-a-terminal path under `testhook.AncestryStopPID` with a pseudo-terminal, and a person's `mode set` still works.

**Dependencies**: Blocked by <<ISSUE:3>>

**Type**: code
**Complexity**: critical
**Files**: `internal/cli/mode.go`, `internal/cli/wait.go`, `test/functional/features/`

### Issue 5: feat(retire): place the caller for `niwa retire` and check the caller isn't under the target

**Goal**: `niwa retire` uses placement and the subtree for who may retire, replaces the inside-instance refusal with a not-under-target check that fails closed, requires a person for `--override-not-over`, passes the caller's attribution to the mark writer from issue 3, and shows it in `retire --json` and the kept lines.

**Acceptance Criteria**:
- [ ] With `NIWA_*` unset, from an agent's process tree, retire is refused or recorded as the agent, never as a person.
- [ ] A coordinator retires its stopped worker, and the mark carries the coordinator's attribution.
- [ ] `retire --json` carries the attribution, and a kept unit's line names who marked it.
- [ ] The caller's working directory, or any ancestor's, inside the target instance is refused; an agent's own instance is no longer a reason to refuse when it isn't the target.
- [ ] When the instances can't be enumerated or the listing can't be read, retire refuses `state-unknown`.
- [ ] An identified agent holding a pseudo-terminal can't use `--override-not-over`.
- [ ] The `NIWA_REAP_KEY` refusal stays.
- [ ] A functional scenario under `testhook.AncestryStopPID` with a pseudo-terminal shows a person at a terminal retiring as before.

**Dependencies**: Blocked by <<ISSUE:3>>

**Type**: code
**Complexity**: critical
**Files**: `internal/cli/retire.go`, `internal/cli/guard.go`, `test/functional/features/`

### Issue 6: feat(instance): add `niwa instance state-path` with the caller-key check

**Goal**: Add `niwa instance state-path [--json]`, which honours `NIWA_RESUMED_FROM` only when the caller's `NIWA_CALLER_KEY` hashes to the `caller_key_sha256` in the named session's mapping, and write the no-writer rule and the reader order into the program-results guide.

**Acceptance Criteria**:
- [ ] A forged `NIWA_RESUMED_FROM` naming another mapped session is ignored, and the caller's own file is printed.
- [ ] A keyless caller gets its own file, with no fallback through the resume tie.
- [ ] No writer (ledger appends, mode writes) resolves its target through `NIWA_RESUMED_FROM` or `state-path`; a test asserts the write paths resolve through mappings and the resume tie only.
- [ ] `docs/guides/program-results.md` points readers at `state-path` and tells an outside reader to apply the same key check.

**Dependencies**: Blocked by <<ISSUE:1>>

**Type**: code
**Complexity**: critical
**Files**: `internal/cli/instance_state_path.go`, `docs/guides/program-results.md`

### Issue 7: feat(observe): require a person placement to arm the watcher (#922)

**Goal**: `niwa observe arm` requires a person placement and then the typed code, records `armed_by.attribution` in the marker, and the observer's strict read requires `kind: person`.

**Acceptance Criteria**:
- [ ] Arm from a dispatched session is refused and writes no marker.
- [ ] Arm with the identity variables removed, from an agent's process tree, is refused.
- [ ] A marker without a person attribution doesn't arm, including one written before the upgrade.
- [ ] `disarm` stays open to every caller.
- [ ] A functional scenario under `testhook.AncestryStopPID` with a pseudo-terminal shows a person at a terminal can still arm and disarm.
- [ ] The pull request carries the release-note text for the upgrade: a host armed before it reads as disarmed until a person arms it again.

**Dependencies**: Blocked by <<ISSUE:1>>

**Type**: code
**Complexity**: critical
**Files**: `internal/cli/observe.go`, `internal/observe/armed.go`, `test/functional/features/`

### Issue 8: task(resume): verify on a disposable VM that background resumes keep niwa's hooks

**Goal**: Check the two Claude Code behaviours the design's fifth decision relies on, and record the result where issue 9 can read it: that a background job's resume re-applies `hooks` from the saved settings document, and that a daemon-hosted `--bg` resume fires `SessionStart` with source `resume`.

**Acceptance Criteria**:
- [ ] The check runs only on a disposable VM, never on a developer's machine, because it starts and resumes real background sessions.
- [ ] The issue records the Claude Code version, the commands run, and a yes or no for each behaviour, with the evidence (the hook's own output or log line).
- [ ] If either behaviour is missing, the issue says so and issue 9 doesn't start.

**Dependencies**: None

**Type**: task
**Complexity**: testable

### Issue 9: feat(resume): claim resumed turns through a niwa-owned hook and read them as unattributed

**Goal**: Add a `SessionStart` hook with matcher `resume` to dispatch's settings document, a hidden `niwa instance resumed-hook` that appends an `outside-resume` ledger entry, kind-aware `Resolve` with the pairing rule, and the `last_unattributed_at` fact and checkpoint field.

**Acceptance Criteria**:
- [ ] The hook rides the shared `hooks` key through `GuardedNiwaHookCommand`, and `renderLaunchSettings` documents the exception.
- [ ] `resumed-hook` resolves the payload's id to the mapped id or the recorded id through the resume tie, never creates a state file under an unmapped id, and writes nothing when neither resolves.
- [ ] A resumed turn an agent starts reads unattributed, not as a person's, and `last_unattributed_at` reports it in the sessions document and survives in the activity checkpoint.
- [ ] niwa's own relaunch (retask, watch continuation, observer wake, resume) claims one turn and never reads `ambiguous-claim`.
- [ ] A hook firing before a prompted `niwa resume` moves the state doesn't block the move.
- [ ] In a test fixture standing in for a prompted resume (not a live Claude Code session), the hook's entry is written before the move and `niwa instance state-path` reads it.

**Dependencies**: Blocked by <<ISSUE:3>>, <<ISSUE:6>>, <<ISSUE:8>>

**Type**: code
**Complexity**: critical
**Files**: `internal/cli/dispatch_settings.go`, `internal/cli/instance_resumed_hook.go`, `internal/activity/`, `internal/cli/session_activity.go`

### Issue 10: feat(removal): keep units and leave sessions on unattributed activity

**Goal**: The removal rule and the watcher read the unattributed fact from issue 9: `SessionFacts` gains `UnattributedActivity` in removal and `LastUnattributedActivity` in the watcher, which keep, void a mark and leave a session the way a person's activity does.

**Acceptance Criteria**:
- [ ] An unattributed turn keeps the unit for `ActivityWindow`, with its own keep line.
- [ ] Unattributed activity after a removal mark voids the mark, as a person's later activity does.
- [ ] The watcher's `Decide` has the `unattributed-active` (leave) row after `person-active`, an unreadable fact gives `cant-tell`, and the rendered class table test passes.

**Dependencies**: Blocked by <<ISSUE:9>>

**Type**: code
**Complexity**: critical
**Files**: `internal/removal/session_keep.go`, `internal/removal/mark.go`, `internal/observe/`

### Issue 11: docs(guides): bring the guides into agreement on attribution and list the residuals

**Goal**: Check that the guide sections the code issues wrote agree with each other, point "Who is calling" in `authority-grants.md` at the shared test, and list one set of residuals, saying the tree escape stays open until worker sandboxing (#908) lands.

**Acceptance Criteria**:
- [ ] `ephemeral-session-instances.md` describes retire's refusals and the agent route.
- [ ] `session-watcher.md` describes the `unattributed-active` row, arm's person check and the re-arm needed after the upgrade.
- [ ] `authority-grants.md` points at the shared placement test and lists the residuals once.
- [ ] The guides say that a person on a host whose `/proc` is mounted with `hidepid` is placed unknown and refused, and that `ssh -t` gives a scripted call a terminal.
- [ ] `dispatch-interactive-mode.md` says who records a mode change and how sticky it is.
- [ ] `program-results.md` agrees with the new fields, `state-path` and the v2 note for outside programs.
- [ ] No guide describes how a caller can read as a person.

**Dependencies**: Blocked by <<ISSUE:4>>, <<ISSUE:5>>, <<ISSUE:6>>, <<ISSUE:7>>, <<ISSUE:9>>, <<ISSUE:10>>

**Type**: docs
**Complexity**: simple
**Files**: `docs/guides/ephemeral-session-instances.md`, `docs/guides/session-watcher.md`, `docs/guides/authority-grants.md`, `docs/guides/dispatch-interactive-mode.md`, `docs/guides/program-results.md`

## Dependency Graph

```mermaid
graph TD
    I1["1: shared placement"]
    I2["2: v2 reader (release A)"]
    I3["3: attribution in records (release B)"]
    I4["4: mode set and wait clear"]
    I5["5: retire"]
    I6["6: instance state-path"]
    I7["7: observe arm"]
    I8["8: verify resume hooks (disposable VM)"]
    I9["9: resume claims"]
    I10["10: removal and watcher readers"]
    I11["11: guides"]

    I1 --> I3
    I2 --> I3
    I3 --> I4
    I3 --> I5
    I1 --> I6
    I1 --> I7
    I3 --> I9
    I6 --> I9
    I8 --> I9
    I9 --> I10
    I4 --> I11
    I5 --> I11
    I6 --> I11
    I7 --> I11
    I9 --> I11
    I10 --> I11
```

## Implementation Sequence

Issues 1, 2 and 8 start together. Issue 8 needs a disposable VM and nothing
from the code, so it can run while everything else is built.

Issue 2 has to be released before issue 3 merges. The release step for
release A cuts it with issue 2 in it; its notes need nothing special. Then
issue 3 merges, and the release step for release B puts issue 3's
release-note text in B's notes: release A is the downgrade floor. The
release that carries issue 7 puts its re-arm note in its notes the same way.

The critical path is issue 2, release A, issue 3, issue 9, issue 10, then
issue 11. Issue 9 also waits for issue 8's result and for issue 6, and stops
if issue 8 found either behaviour missing.

Once issue 1 lands, issues 6 and 7 can run alongside issues 2 and 3, since
they need only the placement. Once issue 3 lands, issues 4, 5 and 9 can run
side by side. Issue 11 waits for issues 4 to 7, 9 and 10.

The design's follow-up, scoping `niwa stop`, `niwa retask` and `niwa resume`
to the caller's subtree using `Subtree`, isn't part of this plan.
