---
schema: plan/v1
status: Active
execution_mode: multi-pr
split_mode_source: flag
split_rationale: |
  Hard Constraint. The session-state reader for v2 (issue 2) must ship in a
  release before the change that writes v2 (issue 3) merges, so that rolling
  back from the writing release to the reading one leaves state files alone.
  The two can't share a pull request or a release. Issue 5 also starts with a
  check of two Claude Code behaviours on a live host, which can't run inside
  the other issues' pull requests. The remaining issues are split on
  Incremental Value: each moves one command, or one reader, onto the shared
  placement and is usable on its own.
tracking_level: none
upstream: docs/designs/DESIGN-actor-attribution.md
milestone: "Person and agent attribution"
issue_count: 9
---

# PLAN: actor-attribution

## Status

Active

## Scope Summary

This plan builds the attribution design: one shared test that places niwa's
caller as a person, an identified agent, an unidentified agent or unknown,
used by `niwa mode set`, `niwa retire`, `niwa wait clear`, `niwa observe arm`
and a new `niwa instance state-path`, with every fact those commands write
naming who set it. Resumes are claimed by a niwa-owned hook and read as
unattributed, and the session state moves to v2 across two releases.

## Decomposition Strategy

Horizontal, following the nine issues the design lists. The shared placement
package (issue 1) is a prerequisite for every command that uses it, and the
record shape (issues 2 and 3) is a prerequisite for every command that writes
an attribution, so those land first. After that the commands move onto the
placement independently: `mode set` and `wait clear` (issue 4), resumes
(issue 5) and `retire` (issue 6) need the records; `state-path` (issue 7) and
`observe arm` (issue 8) need only the placement. The guides issue (issue 9)
comes last and checks that the sections each code issue wrote agree.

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
- [ ] `Subtree` follows lineage links over dispatch ids, only those marked `keyed` or `observed`, returns the subtree across a resumed parent, and shares its join with `liveDependants`.
- [ ] Dispatch's existing tests pass with only the seam they set changed (`readCallerAncestry` moves with the walk), and dispatch's warning texts are byte-identical.

**Dependencies**: None

**Type**: code
**Complexity**: critical
**Files**: `internal/attribution/attribution.go`, `internal/callerplace/`, `internal/cli/dispatch_ancestry.go`, `internal/cli/dispatch_caller_key.go`

### Issue 2: feat(state): read session-state v2 and never set aside a newer schema (release A)

**Goal**: Teach every session-state reader and writer to read both `niwa.session-state/v1` and `v2`, and to refuse, with a clear error, a write to a file whose schema is newer than its own instead of setting that file aside. Nothing new is written.

**Acceptance Criteria**:
- [ ] A v2 state file, including entries of the `outside-resume` kind and mode facts carrying an attribution, reads without error and without losing its interactive mode.
- [ ] A write (any ledger append: retask, resume, watch, observer) against a file whose schema is newer than the binary's refuses with an error naming the schema, and leaves the file byte-identical on disk.
- [ ] Every write still produces a v1 file; a test asserts no v2 field is written.
- [ ] The release notes for the release carrying this issue say it is the downgrade floor for the v2 writer.

**Dependencies**: None

**Type**: code
**Complexity**: testable
**Files**: `internal/workspace/session_state.go`

### Issue 3: feat(state): record an attribution with every fact and write session-state v2 (release B)

**Goal**: Write `niwa.session-state/v2` whenever a fact needs it (an attribution, `via` on an agent's change, an `outside-resume` entry), and add the optional `attribution` object to the mode fact, the launch record's caller, the removal mark, the wait record and document, `niwa.mode/v1` and `niwa.retire/v1`, with legacy facts read as "unverified".

**Acceptance Criteria**:
- [ ] Each record named above carries an `attribution` object of the shape in the design's Key Interfaces when written by this version, and a record without one reads as it does today.
- [ ] A mode fact written by a person before the upgrade reads as a person fact marked unverified, and the removal rule's keep line says "unverified".
- [ ] A state file moves to v2 only when a fact needs a v2 field; a file that gains none stays v1.
- [ ] `internal/clidoc` and `docs/guides/program-results.md` list the new fields under the versioning rule, and the page test passes.
- [ ] This issue isn't merged until a release carrying <<ISSUE:2>> is published.

**Dependencies**: Blocked by <<ISSUE:1>>, <<ISSUE:2>>

**Type**: code
**Complexity**: testable
**Files**: `internal/workspace/session_state.go`, `internal/attribution/attribution.go`, `internal/clidoc/`, `docs/guides/program-results.md`

### Issue 4: feat(mode): place the caller for `niwa mode set` and `niwa wait clear --session`

**Goal**: `niwa mode set` and `niwa wait clear --session` stop branching on `CLAUDE_CODE_SESSION_ID` and follow the design's caller table: a person acts on any dispatched session, an identified agent on its own session and its subtree recorded as the agent, a mode or hold a person asked for refuses `person-set`, and an unplaced caller refuses `caller-unplaced`, with refusal texts that tell an agent to ask a person.

**Acceptance Criteria**:
- [ ] With the session variables removed, from an agent's process tree, `mode set` isn't recorded as a person's change: it is refused or recorded as the agent.
- [ ] An identified agent switches a worker in its subtree, and the fact is recorded with the agent's attribution.
- [ ] An identified agent targeting a session outside its subtree is refused `session-context`.
- [ ] A coordinator can't move a worker off a mode a person asked for, including an in-session interactive switch and a person-dispatched mode; it is refused `person-set`.
- [ ] An unidentified agent is refused `unbound-session`; an unknown caller is refused `caller-unplaced`.
- [ ] An agent switching its own session during a person-labelled, unclaimed turn is recorded `via: in-session-turn`.
- [ ] `wait clear --session` applies the same rows, with `person-set` for a hold a person asked for, and the wait set records whether its turn was person-labelled.
- [ ] `mode set` no longer returns `person-turn-required`, and the word stays in the closed set.
- [ ] A functional scenario runs the person-at-a-terminal path under `testhook.AncestryStopPID` with a pseudo-terminal, and a person's `mode set` still works.

**Dependencies**: Blocked by <<ISSUE:3>>

**Type**: code
**Complexity**: critical
**Files**: `internal/cli/mode.go`, `internal/cli/wait.go`, `test/functional/features/`

### Issue 5: feat(resume): claim resumed turns through a niwa-owned hook and read them as unattributed

**Goal**: After first checking on a live host the two Claude Code behaviours the design's fifth decision relies on, add a `SessionStart` hook with matcher `resume` to dispatch's settings document, a hidden `niwa instance resumed-hook` that appends an `outside-resume` ledger entry, kind-aware `Resolve` with the pairing rule, the `last_unattributed_at` fact and checkpoint field, the removal keep and mark voiding, and the watcher's `unattributed-active` row.

**Acceptance Criteria**:
- [ ] The issue records the result of checking, on a live host, that a background job's resume re-applies `hooks` from the saved settings document and that a daemon-hosted `--bg` resume fires `SessionStart` with source `resume`; if either fails, the issue stops and reports instead of building on it.
- [ ] The hook rides the shared `hooks` key through `GuardedNiwaHookCommand`, and `renderLaunchSettings` documents the exception.
- [ ] `resumed-hook` resolves the payload's id to the mapped id or the recorded id through the resume tie, never creates a state file under an unmapped id, and writes nothing when neither resolves.
- [ ] A resumed turn an agent starts isn't counted as a person's: it reads unattributed, keeps the unit for `ActivityWindow` and leaves the session.
- [ ] niwa's own relaunch (retask, watch continuation, observer wake, resume) claims one turn and never reads `ambiguous-claim`.
- [ ] A hook firing before a prompted `niwa resume` moves the state doesn't block the move.
- [ ] Unattributed activity voids a removal mark like a person's later activity does, with its own keep line.
- [ ] The watcher's `Decide` has the `unattributed-active` (leave) row after `person-active`, an unreadable fact gives `cant-tell`, and the rendered class table test passes.

**Dependencies**: Blocked by <<ISSUE:3>>

**Type**: code
**Complexity**: critical
**Files**: `internal/cli/instance_resumed_hook.go`, `internal/activity/`, `internal/cli/session_activity.go`, `internal/removal/session_keep.go`, `internal/removal/mark.go`, `internal/observe/`

### Issue 6: feat(retire): place the caller for `niwa retire` and check the caller isn't under the target

**Goal**: `niwa retire` uses placement and the subtree for who may retire, replaces the inside-instance refusal with a not-under-target check that fails closed, requires a person for `--override-not-over`, and records the attribution in the mark.

**Acceptance Criteria**:
- [ ] With `NIWA_*` unset, from an agent's process tree, retire is refused or recorded as the agent, never as a person.
- [ ] A coordinator retires its stopped worker, and the mark carries the coordinator's attribution.
- [ ] The caller's working directory, or any ancestor's, inside the target instance is refused; an agent's own instance is no longer a reason to refuse when it isn't the target.
- [ ] When the instances can't be enumerated or the listing can't be read, retire refuses `state-unknown`.
- [ ] An identified agent holding a pseudo-terminal can't use `--override-not-over`.
- [ ] The `NIWA_REAP_KEY` refusal stays.
- [ ] A functional scenario under `testhook.AncestryStopPID` with a pseudo-terminal shows a person at a terminal retiring as before.

**Dependencies**: Blocked by <<ISSUE:3>>

**Type**: code
**Complexity**: critical
**Files**: `internal/cli/retire.go`, `internal/cli/guard.go`, `test/functional/features/`

### Issue 7: feat(instance): add `niwa instance state-path` with the caller-key check

**Goal**: Add `niwa instance state-path [--json]`, which honours `NIWA_RESUMED_FROM` only when the caller's `NIWA_CALLER_KEY` hashes to the `caller_key_sha256` in the named session's mapping, and write the no-writer rule and the reader order into the program-results guide.

**Acceptance Criteria**:
- [ ] A forged `NIWA_RESUMED_FROM` naming another mapped session is ignored, and the caller's own file is printed.
- [ ] A keyless caller gets its own file, with no fallback through the resume tie.
- [ ] A real prompted resume reads its entry before the move through `state-path`.
- [ ] No writer (ledger appends, mode writes, the resume hook) resolves its target through `NIWA_RESUMED_FROM` or `state-path`; a test asserts the write paths resolve through mappings and the resume tie only.
- [ ] `docs/guides/program-results.md` points readers at `state-path` and tells an outside reader to apply the same key check.

**Dependencies**: Blocked by <<ISSUE:1>>

**Type**: code
**Complexity**: critical
**Files**: `internal/cli/instance_state_path.go`, `docs/guides/program-results.md`

### Issue 8: feat(observe): require a person placement to arm the watcher (#922)

**Goal**: `niwa observe arm` requires a person placement and then the typed code, records `armed_by.attribution` in the marker, and the observer's strict read requires `kind: person`.

**Acceptance Criteria**:
- [ ] Arm from a dispatched session is refused and writes no marker.
- [ ] Arm with the identity variables removed, from an agent's process tree, is refused.
- [ ] A marker without a person attribution doesn't arm, including one written before the upgrade.
- [ ] `disarm` stays open to every caller.
- [ ] A functional scenario under `testhook.AncestryStopPID` with a pseudo-terminal shows a person at a terminal can still arm and disarm.

**Dependencies**: Blocked by <<ISSUE:1>>

**Type**: code
**Complexity**: critical
**Files**: `internal/cli/observe.go`, `internal/observe/armed.go`, `test/functional/features/`

### Issue 9: docs(guides): bring the guides into agreement on attribution and list the residuals

**Goal**: Check that the guide sections the code issues wrote agree with each other, point "Who is calling" in `authority-grants.md` at the shared test, and list one set of residuals, saying the tree escape stays open until worker sandboxing (#908) lands.

**Acceptance Criteria**:
- [ ] `ephemeral-session-instances.md` describes retire's refusals and the agent route.
- [ ] `session-watcher.md` describes the `unattributed-active` row, arm's person check and the re-arm needed after the upgrade.
- [ ] `authority-grants.md` points at the shared placement test and lists the residuals once.
- [ ] `dispatch-interactive-mode.md` says who records a mode change and how sticky it is.
- [ ] `program-results.md` agrees with the new fields, `state-path` and the v2 note for outside programs.
- [ ] No guide describes how a caller can read as a person.

**Dependencies**: Blocked by <<ISSUE:4>>, <<ISSUE:5>>, <<ISSUE:6>>, <<ISSUE:7>>, <<ISSUE:8>>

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
    I5["5: resume claims"]
    I6["6: retire"]
    I7["7: instance state-path"]
    I8["8: observe arm"]
    I9["9: guides"]

    I1 --> I3
    I2 --> I3
    I3 --> I4
    I3 --> I5
    I3 --> I6
    I1 --> I7
    I1 --> I8
    I4 --> I9
    I5 --> I9
    I6 --> I9
    I7 --> I9
    I8 --> I9
```

## Implementation Sequence

Issues 1 and 2 start together. Issue 2 has to be released before issue 3
merges, so it goes first in the release order: cut release A with issue 2 in
it, then merge issue 3 for release B.

The critical path is issue 2, its release, issue 3, then the longest of
issues 4 to 6, then issue 9. Issue 5 is likely the longest, because it
starts with the live-host check of two Claude Code behaviours and stops if
either fails.

Once issue 1 lands, issues 7 and 8 can run alongside issues 2 and 3, since
they need only the placement. Once issue 3 lands, issues 4, 5 and 6 can run
side by side. Issue 9 waits for issues 4 to 8.

The design's follow-up, scoping `niwa stop`, `niwa retask` and `niwa resume`
to the caller's subtree using `Subtree`, isn't part of this plan.
