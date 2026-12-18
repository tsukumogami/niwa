---
schema: plan/v2
status: Active
execution_mode: single-pr
split_mode_source: none
tracking_level: none
upstream: docs/designs/DESIGN-pass-on-authority.md
milestone: "Passing on an authority without holding it"
step_count: 7
---

# PLAN: Pass-on authority

## Status

Active

## Scope Summary

The design adds a pass-on right that a person gives a session: the session may grant a named authority, such as `merge-pr`, to the work it dispatches, without holding that authority itself. The right lives in a new `pass_on` member of the authority record, is read only from the workspace-root copy, is counted by the dispatcher walk when it caps a child's grant (never as held), and marks the passed entries with the `pass-on:dispatcher` and `pass-on:lineage` sources.

This plan covers the whole design in one pull request: giving the right at dispatch and in place, taking it away, the refusals that keep it person-only and one hop, the read-back in `show` and `check`, the lineage and mixed-dispatcher cases, compatibility with the v0.57.0 reader, and the guide.

## Decomposition Strategy

Walking skeleton. Step 1 runs one real case end to end: a person dispatches a coordinator with `--pass-on merge-pr`, the coordinator dispatches a worker with `--grant merge-pr`, and `niwa authority check` shows the worker holding `merge-pr` while the coordinator doesn't. That one run crosses the dispatch flag, the record writer, the resolver's passable set and child share, the never-wider cap, `CurrentGrant`'s live walk and the check read-back. Each later step adds one behaviour a person can see on top of it: removal, refusals, read-back, deeper lineage, older-reader safety and the guide.

## Steps

### Step 1: a worker dispatched by a pass-on coordinator holds merge-pr while the coordinator doesn't

**Goal**: A person who runs `niwa dispatch --pass-on merge-pr` gets a coordinator that holds nothing but can dispatch a worker with `--grant merge-pr`, and that worker holds `merge-pr` while the coordinator still doesn't. This is the walking skeleton: it crosses the dispatch flag, the authority record writer, the grant resolver's passable set and child share, the dispatch-time never-wider cap, the live dispatcher walk in `CurrentGrant`, and `niwa authority check`'s read-back, all on one real run in a workspace whose ceiling allows `merge-pr` at level `autonomous`. Removing the right, giving it in place, the `person-only` and other refusals, `show` output, grandchildren and older-release compatibility are left out or hard-coded.

**Acceptance Criteria**:

- [ ] From the workspace root, as a person, `niwa dispatch <task> --detach --pass-on merge-pr` with no `--grant` exits 0 and launches the coordinator.
- [ ] After that dispatch, the coordinator's authority record at the workspace root (under `.niwa-lineage-authority/`) has a `pass_on` member naming `merge-pr` and an empty `grant`.
- [ ] From inside the coordinator's instance, `niwa dispatch <task> --detach --grant merge-pr` exits 0 and launches a worker, where the same dispatch from a coordinator dispatched with no `--pass-on` is still refused at authority resolution with "authority merge-pr (requested by --grant) is wider than the dispatcher's grant".
- [ ] `niwa authority check --json --session <worker session> -C <worker instance> --point merge-pr` exits 0 with `"state": "bound"`, a `grant` entry for `merge-pr` whose `sources` is exactly `["pass-on:dispatcher"]`, and the `merge-pr` point answering decider `session`.
- [ ] `niwa authority check --json --session <coordinator session> -C <coordinator instance> --point merge-pr` exits 0 with `"state": "bound"`, an empty `grant`, and the `merge-pr` point answering decider `person`, author exclusion `on`, with a source ending in `needs merge-pr`; the coordinator's check never reports `merge-pr` held at any point in the run.
- [ ] A session dispatched by a person with plain `--grant merge-pr` and no `--pass-on` still checks with a `merge-pr` entry sourced `dispatch` and decider `session`, exactly as before this step.

**Check**: Add a functional scenario (for example in `test/functional/features/authority-pass-on.feature`, using the `coordinator-lands` authority fixture and fake claude sessions as `authority-never-wider.feature` does) that runs `niwa dispatch hello-task --detach --pass-on merge-pr` from the workspace root, then `--grant merge-pr` from inside the dispatch instance, then `niwa authority check --json --session <id> -C {instance} --point merge-pr` for each of the two sessions. Run it with `make build-test && NIWA_TEST_BINARY=$PWD/niwa-test NIWA_TEST_PATHS=features/authority-pass-on.feature go test -v -count=1 -run TestFeatures ./test/functional/...` and see the scenario pass, with the worker's document showing the `pass-on:dispatcher` entry with decider `session`, and the coordinator's showing an empty grant with decider `person` and `needs merge-pr`.

**Dependencies**: None

**Files**: `internal/authority/record.go`, `internal/authority/check.go`, `internal/authority/current.go`, `internal/cli/grant_resolve.go`, `internal/cli/dispatch.go`, `internal/cli/dispatch_authority.go`, `test/functional/features/authority-pass-on.feature`

### Step 2: taking the right away makes the worker read merge-pr as not held

**Goal**: A person can give a running coordinator the right to pass `merge-pr` on with `niwa authority change --session <id> --add-pass-on merge-pr`, and take it away with `--remove-pass-on merge-pr`. Removal reaches the worker it dispatched on the worker's next read, with nothing written to the worker; the right counts only when the coordinator's workspace-root copy carries it, and a worker whose dispatchers can't be walked never holds a passed authority.

**Acceptance Criteria**:

- [ ] A person runs `niwa authority change --session <coordinator> --add-pass-on merge-pr` on a running coordinator dispatched with no grant and no right; it exits 0, and the coordinator's own `niwa authority check --point merge-pr` still reports merge-pr not held.
- [ ] After that in-place change, the coordinator's `niwa dispatch --grant merge-pr` is accepted, and the worker's `niwa authority check --point merge-pr` reports merge-pr held.
- [ ] A change carrying only `--add-pass-on` or only `--remove-pass-on`, with no `--add`, `--remove` or `--level`, is accepted as a change on its own rather than refused as an empty request.
- [ ] A person then runs `niwa authority change --session <coordinator> --remove-pass-on merge-pr`; it exits 0, and the worker's next `niwa authority check --point merge-pr` reports merge-pr not held, though nobody touched the worker and its record file is byte-identical to what it was before the removal.
- [ ] Running the same `--remove-pass-on merge-pr` again reports no change, and the worker still reads merge-pr as not held.
- [ ] `niwa authority show` on the coordinator lists one history entry for the in-place give and one for the removal, each naming the right's authority, `person` as who, and when; the no-change repeat adds no entry.
- [ ] With the right written into the coordinator's instance copy of its record only (its workspace-root copy carries none), the coordinator's `niwa dispatch --grant merge-pr` is refused as wider than the dispatcher and nothing is launched; and a worker already holding merge-pr through a right that only the instance copy still carries reads merge-pr as not held.
- [ ] While the coordinator still carries the right, a worker holding merge-pr through it reads merge-pr as not held when its dispatchers can't be established (its lineage entry unreadable), so the record-alone answer never holds a passed authority.

**Check**: A functional scenario in `test/functional/features/authority-pass-on.feature`, tagged `@pass-on` and run with `make build-test` then `NIWA_TEST_BINARY=$PWD/niwa-test NIWA_TEST_TAGS=@pass-on go test -v -count=1 -run TestFeatures ./test/functional/...`: a person dispatches a coordinator with no grant, runs `niwa authority change --session <coordinator> --add-pass-on merge-pr`, has the coordinator run `niwa dispatch --grant merge-pr`, and sees the worker's `niwa authority check --point merge-pr` report held; the scenario records the worker's record file bytes, runs `niwa authority change --session <coordinator> --remove-pass-on merge-pr`, then sees the worker's `niwa authority check --point merge-pr` report not held and the worker's record file byte-identical to the recorded bytes.

**Dependencies**: Step 1

**Files**: `internal/cli/authority_change.go`, `internal/authority/change.go`, `internal/cli/grant_resolve.go`, `internal/authority/current.go`, `test/functional/features/authority-pass-on.feature`, `test/functional/authority_pass_on_steps_test.go`

### Step 3: a session asking for the right, or past its bounds, is refused with the right word

**Goal**: Every request for the pass-on right, at dispatch (`niwa dispatch --pass-on`) and in place (`niwa authority change --add-pass-on`), is placed with `callerplace.Place` and checked against its bounds before anything is written. A session asking is refused with the new reason `person-only`; an unplaced caller with `caller-unplaced`; a right outside the workspace's grant ceiling with the outside-the-grant-ceiling refusal at dispatch and `past-ceiling` in place; a right the dispatcher (or, for a parentless session, the root share) doesn't hold with `past-dispatcher`. The checks run in the documented order: usage, target, then `caller-unplaced`, `self-change`, `not-dispatcher`, `person-only`, then `past-ceiling`, `past-changer`, `past-dispatcher`. Removing the right (`--remove-pass-on`) keeps the grant-removal rule: a person or the target's direct dispatcher.

**Acceptance Criteria**:

- [ ] `internal/clidoc/reasons.go` defines `ReasonPersonOnly = "person-only"` with its documented meaning ("a session asked to give the pass-on right, which only a person at a terminal gives; nothing was written or launched"), and it appears in the reasons table the docs check reads.
- [ ] A dispatched session running `niwa dispatch --pass-on merge-pr` is refused with `person-only`; no instance, record file or lineage entry is created and no worker launches.
- [ ] A dispatched session running `niwa authority change --session <its child> --add-pass-on merge-pr` is refused with `person-only` (after `not-dispatcher` and `self-change`, which still win for a non-dispatcher or its own session); both record copies of the target are byte-identical afterwards and no history entry is added.
- [ ] A caller niwa can't place asking for the right, at dispatch or in place, is refused with `caller-unplaced`, nothing written.
- [ ] A person asking for a right outside the workspace's grant ceiling is refused at dispatch with the existing outside-the-grant-ceiling refusal and in place with `past-ceiling`, the detail naming the authority and the ceiling's source; nothing written or launched.
- [ ] A person asking for a right the target's dispatcher doesn't hold (or, for a session no other session dispatched, outside the root share) is refused with `past-dispatcher`, the detail naming the dispatcher's session; nothing written or launched. `ChangeBounds` gains `RightDispatcher`, and `CheckBounds` checks a right addition against the ceiling and `RightDispatcher`.
- [ ] When a request is wrong in more than one way, the refusal named is the first in the documented order; a combined `--add merge-pr --add-pass-on close-issue` (or `--grant` with `--pass-on`) checks the grant by the never-wider rule and the right by its own bounds, and the refusal names the one that failed.
- [ ] The right stays one hop: a person running `niwa authority change --session <worker> --add-pass-on merge-pr` on a worker whose dispatcher carries the right to pass merge-pr on but doesn't hold it is refused with `past-dispatcher`, because `RightDispatcher` reads the dispatcher's `held`, never what it passes on; nothing is written.
- [ ] A dispatched session that is the target's direct dispatcher may still run `--remove-pass-on`; a non-dispatcher session is refused with `not-dispatcher`; removal by a person still works as in step 2.

**Check**: Functional scenarios in `test/functional/features/authority-pass-on.feature`, tagged `@pass-on`, run with `make build-test` then `NIWA_TEST_BINARY=$PWD/niwa-test NIWA_TEST_TAGS=@pass-on go test -v -count=1 -run TestFeatures ./test/functional/...`: a coordinator session runs `niwa dispatch --pass-on merge-pr` and `niwa authority change --session <child> --add-pass-on merge-pr` and both exit with `person-only` and nothing written (record bytes compared); a person asks for a right outside the ceiling and one outside the dispatcher and sees the matching refusals with nothing written. Unit tests in `internal/authority` pin `CheckBounds` with `RightDispatcher` and the refusal order, and `go test ./internal/cli/ ./internal/authority/ ./internal/clidoc/` passes.

**Dependencies**: Step 2

**Files**: `internal/clidoc/reasons.go`, `internal/cli/authority_change.go`, `internal/authority/change.go`, `internal/cli/dispatch_authority.go`, `internal/cli/dispatch.go`, `internal/cli/grant_resolve.go`, `internal/cli/authority_change_pass_on_test.go`, `internal/authority/pass_on_change_test.go`, `test/functional/features/authority-pass-on.feature`, `test/functional/authority_pass_on_steps_test.go`

### Step 4: show and check say what a session may pass on

**Goal**: A session's pass-on right reads back the way niwa counts it. `niwa authority check` and `niwa authority show` report the live passable set (the grantResolver's `passable`, read from the workspace-root copy and bounded by the ceiling and what the dispatchers hold), never the stored `pass_on` member as written, and never show a passable authority as held. The retask notice a change sends after adding or removing the right names the passable set after the change. Held answers, deciders and gate verdicts stay those of a session without the right.

**Acceptance Criteria**:

- [ ] The `niwa.authority.check/v1` document gains a top-level `pass_on` array holding the live passable set (empty array when none), and each point gains `may_pass_on: true` when its authority is in that set; `held`, `decider` and `verdict` are unchanged for that point. The text output adds one line per such point saying the session may pass the authority on to the sessions it dispatches and doesn't hold it.
- [ ] A carrier given `--pass-on merge-pr` at dispatch, checked with `niwa authority check --json --point merge-pr`, reports the point not held, decided by `person`, with `may_pass_on: true` and `pass_on: ["merge-pr"]`.
- [ ] A right written into the instance copy only (not the workspace-root copy) reads as no right in check and show: `pass_on` is empty and no point carries `may_pass_on`.
- [ ] `niwa authority show` prints a `May pass on:` line from the passable set, apart from the held list, and leaves it out when the set is empty; `show --json` carries the same set. An authority the session may pass on but doesn't hold never appears in the held list.
- [ ] `show` prints the live "held now" line whenever the record has a `change` member or any grant entry with a `pass-on:` source, so a worker whose carrier lost the right reads as not holding the passed authority.
- [ ] The retask notice that ends a change adding or removing the right names the full passable set after the change, and says so when that set is empty.
- [ ] Existing check, show and notice output for sessions with no right is byte-identical to before.

**Check**: Functional scenarios in `test/functional/features/authority-pass-on.feature`, tagged `@pass-on`, run with `make build-test` then `NIWA_TEST_BINARY=$PWD/niwa-test NIWA_TEST_TAGS=@pass-on go test -v -count=1 -run TestFeatures ./test/functional/...`: a carrier dispatched at a terminal with `--pass-on merge-pr` shows `may_pass_on` and `pass_on` in `check --json` and a `May pass on: merge-pr` line in `show`; its worker granted merge-pr shows a "held now" line that drops merge-pr once the carrier's root copy loses the right; a right in the instance copy only shows nothing. Unit tests cover the check document members, show's line and its omission, and the notice text, and `go test ./internal/cli/ ./internal/authority/` passes.

**Dependencies**: Step 3

**Files**: `internal/cli/authority_check.go`, `internal/cli/authority_show.go`, `internal/cli/retask_notice.go`, `internal/cli/grant_resolve.go`, `internal/authority/change.go`, `internal/authority/recordtext.go`, `internal/cli/authority_check_test.go`, `internal/cli/authority_show_test.go`, `internal/cli/retask_notice_test.go`, `docs/guides/program-results.md`, `test/functional/features/authority-pass-on.feature`, `test/functional/authority_pass_on_steps_test.go`

### Step 5: passed authorities behave right one level further down and across two dispatchers

**Goal**: An authority passed on keeps the rules one level below the worker that received it, and across sessions with more than one dispatcher. A worker that holds `merge-pr` through its carrier's right can dispatch a grandchild with `--grant merge-pr`; the grandchild holds it with a `pass-on:lineage` source and stops holding it on its next read once the carrier's workspace-root copy loses the right, with nothing written to the worker or the grandchild. A session whose dispatchers are one that holds `merge-pr` and one that only carries the right to pass it on is allowed `merge-pr` by the two together. A carrier may add `merge-pr` in place to a running child it dispatched, bounded by its passable set rather than its held list. Step 4's read-back (`pass_on`, `may_pass_on`, `May pass on:` and the live "held now" line) is how each of these is observed; none of it changes here.

**Acceptance Criteria**:

- [ ] A worker granted `merge-pr` by a carrier dispatched at a terminal with `--pass-on merge-pr` runs `niwa dispatch <task> --detach --grant merge-pr`; it exits 0, and the grandchild's `niwa authority check --json --point merge-pr` reports a `merge-pr` grant entry whose sources include `pass-on:lineage`, the point held with decider `session`.
- [ ] The worker itself carries no right: its `check --json` has an empty `pass_on` (or none) and no point with `may_pass_on`, so the right stays one hop while the held authority travels down.
- [ ] After a person runs `niwa authority change --session <carrier> --remove-pass-on merge-pr`, both the worker's and the grandchild's next `check --point merge-pr` report merge-pr not held, and neither record file has changed (bytes compared); `show` on each prints a "held now" line without merge-pr.
- [ ] A session with two dispatchers, one holding `merge-pr` and one carrying only the right to pass it on, is allowed `--grant merge-pr` at dispatch and holds it; with either dispatcher alone lacking both, the same request is refused as wider than the dispatcher and nothing launches.
- [ ] A carrier (a dispatched session that is the child's direct dispatcher and carries the right to pass `merge-pr` on without holding it) runs `niwa authority change --session <child> --add merge-pr`; it exits 0, the child's next check reports merge-pr held with a `pass-on:` source, and the history entry names the carrier as who. The same change from a dispatcher without the right is still refused with `past-changer`, nothing written.
- [ ] A person runs `niwa authority change --session <child> --add merge-pr` on a running child whose dispatcher carries the right to pass `merge-pr` on without holding it; it is accepted, and the entry carries `pass-on:dispatcher`. Adding `close-issue`, which that carrier neither holds nor may pass on, is refused with `past-dispatcher` (a person has no changer bound) and nothing is written.
- [ ] Sessions with no right anywhere in their lineage check, show and dispatch exactly as before.

**Check**: Functional scenarios in `test/functional/features/authority-pass-on.feature`, tagged `@pass-on`, run with `make build-test` then `NIWA_TEST_BINARY=$PWD/niwa-test NIWA_TEST_TAGS=@pass-on go test -v -count=1 -run TestFeatures ./test/functional/...`: carrier, worker and grandchild dispatched in turn, the grandchild's check showing `pass-on:lineage` and held, then the carrier's right removed and the worker and grandchild reading not held with their record bytes unchanged; a two-dispatcher session allowed `merge-pr`; and a carrier's in-place `--add merge-pr` on its running child accepted where a carrier without the right is refused. Unit tests in `internal/cli` pin the resolver's lineage walk for the grandchild and the two-dispatcher union, and `go test ./internal/cli/ ./internal/authority/` passes.

**Dependencies**: Step 2

**Files**: `internal/cli/grant_resolve.go`, `internal/authority/current.go`, `internal/cli/authority_change.go`, `internal/authority/change.go`, `internal/cli/dispatch_authority.go`, `internal/cli/grant_resolve_test.go`, `test/functional/features/authority-pass-on.feature`, `test/functional/authority_pass_on_steps_test.go`

### Step 6: the latest release reads the carrier and its workers as holding nothing more

**Goal**: The record shapes steps 1 to 5 write stay safe for the niwa already installed on hosts. The latest niwa release before this feature, v0.60.0 (tag `v0.60.0`, commit 940fbbed0adb6e94ec7e04580253d6e14fdfcd1d), reading a carrier's record that carries `pass_on` and holds nothing, reads it as valid, holding no authority and passing nothing on. Reading a worker's or grandchild's record whose `merge-pr` entry came through the right (`pass-on:dispatcher` from a direct carrier, `pass-on:lineage` one level further down, or either recorded by an in-place `--add`, all of which step 5 now writes), it holds no more than this release does, on its live read and on its record-alone fallback alike. Rewriting a carrier's record with v0.60.0 keeps the `pass_on` member byte for byte. A review session `niwa watch` stages carries no right. Nothing user-visible changes; this step adds a frozen reader and tests only. The design was written when v0.57.0 was the latest release and names it as the older reader; v0.58.0 to v0.60.0 shipped since, and v0.60.0's reader (which already knows the in-place `change` member) is what hosts run now, so it is the one frozen here, and the design's older-reader references are updated to name the latest release before this feature.

**Acceptance Criteria**:

- [ ] `internal/authority/testdata/v0600/` holds a verbatim copy of v0.60.0's `internal/authority` non-test files, plus one added file saying which tag and commit it is and that the copies are never edited, beside the existing `v0560`, and only the test that imports it compiles it.
- [ ] A carrier record written by this release's `niwa dispatch --pass-on merge-pr` (no grant, a `pass_on` member) parses through the frozen `ParseRecord` without error, and the frozen `CurrentGrant` and `RecordedHeld` hold no authority from it.
- [ ] A child record whose `merge-pr` entry has only a `pass-on:dispatcher` source, and a grandchild record whose entry has only a `pass-on:lineage` source, each read through the frozen reader as not holding `merge-pr`; the entry is kept as unknown, not dropped and not counted. A record whose entry has both `dispatch` and a `pass-on:` source reads as holding it on both releases, so v0.60.0 never holds more than this release.
- [ ] A record changed in place by step 5's carrier `--add merge-pr` (entry recorded with `pass-on:dispatcher`, history naming the carrier) reads through the frozen reader as not holding `merge-pr`, and its history entry parses.
- [ ] A carrier's record read and re-marshalled by the frozen `MarshalJSON`, then written back through `mergeMarshaled`, keeps the `pass_on` member's bytes unchanged, across two such rewrites.
- [ ] A review session staged by `niwa watch` has no `pass_on` member in either copy of its record, and `niwa authority show` on it prints no "May pass on:" line naming an authority.

**Check**: `go test ./internal/authority/ ./internal/workspace/ ./internal/cli/ -run 'Frozen|OlderBuild|PassOn|Watch'` passes, and `go test ./internal/authority/ ./internal/workspace/` passes in full. The frozen-reader tests build each record through this release's writers (`Apply`, the dispatch record writer, `RewriteAuthorityRecord`) rather than hand-written JSON, so they track what step 5 actually writes.

**Dependencies**: Step 5

**Files**: `internal/authority/testdata/v0600/` (new, frozen copy), `internal/authority/compat_test.go`, `internal/workspace/authority_rewrite_test.go`, `docs/designs/DESIGN-pass-on-authority.md` (older-reader version only), `internal/cli/watch_authority.go` (read only, unless the staged record needs a guard), a watch authority test in `internal/cli/`

### Step 7: the authority guide explains the pass-on right

**Goal**: A person reading `docs/guides/authority-grants.md` learns what the pass-on right is and how to use it, from the behaviour steps 1 to 6 landed, with nothing in the guide contradicting what niwa does. The guide gains one section on the right and updates the places that now say less than the truth. Nothing in the CLI changes; this step is documentation and the guide's existing tests.

**Acceptance Criteria**:

- [ ] A new section in `docs/guides/authority-grants.md` (beside "Never wider than the dispatcher" or "Changing a running session's authority") says who gives the right (a person at a terminal only, through `niwa dispatch --pass-on <a,...>` or `niwa authority change --add-pass-on`), and that a session asking is refused with `person-only` and an unplaceable caller with `caller-unplaced`.
- [ ] It states the bounds: the grant ceiling (`past-ceiling` in place, the outside-the-grant-ceiling refusal naming `--pass-on` at dispatch), and what the dispatcher (or the root share) holds itself (`past-dispatcher`), so the right is one hop: a carrier can't give the right on, and a worker it dispatched carries none, while an authority it passed travels down as `pass-on:dispatcher` on the worker and `pass-on:lineage` one level further.
- [ ] It says the carrier holds nothing it passes on (its check answers the point decider `person`), that the right is read only from the workspace-root copy of the carrier's record, and what a session editing its own instance copy can and can't gain (nothing: the instance copy's `pass_on` is never counted).
- [ ] It says what removal does at each level: `--remove-pass-on` (a person, or the target's direct dispatcher) takes the right away, and on their next read the worker and grandchild stop holding what came through it, with no record of theirs rewritten.
- [ ] It covers the read-back: `niwa authority show`'s `May pass on:` line and `may_pass_on` JSON member, `check`'s per-point `may_pass_on` mark and passable set, the `held now` line following the carrier's right, and the change notice naming the passable set; and that a session with no right sees output unchanged.
- [ ] It covers in-place additions: a carrier may `--add` an authority it may pass on to a running child it dispatched (recorded with a `pass-on:` source, history naming the carrier), and a session with two dispatchers, one holding an authority and one passing it on, is allowed it.
- [ ] It names the level a coordinator needs: a worker decides a passed authority's point itself only at level `autonomous`, and a child runs no wider than its dispatcher's level, so the carrier has to run at `autonomous` for its worker to decide `merge-pr`; the guide says so in the terms the dispatch path's level cap uses.
- [ ] "A host that also runs an older niwa" gains the pass-on case, naming v0.60.0 (the latest release before the right) as the older reader: a carrier reads as holding and passing nothing; a passed entry is kept as an unknown grant and never held, so the worker loses it under the older binary; if v0.60.0 rewrites a worker's record the passed entry moves to `unknown_grant` and stays there; v0.60.0 rewriting a carrier keeps `pass_on` byte for byte; and the compatibility tests run against the frozen copy under `internal/authority/testdata/v0600`.
- [ ] "Changing a running session's authority" lists `--add-pass-on` and `--remove-pass-on` in its synopsis, and its "At least one of the three is needed" sentence counts all five change flags.
- [ ] `niwa watch`'s review sessions are noted as carrying no right.
- [ ] Next to the right, the guide says in plain terms what the record does not protect: the workspace-root copies under `.niwa-lineage-authority/` and the lineage store aren't on the agent write deny list, so a session that edits a carrier's root copy can widen that carrier's children, and one that edits its own root-copy parent link and lineage entry together can attach itself to a carrier and get what the carrier passes on. The record stays advisory, closing this needs those paths on the deny list, and removing the right doesn't recall an action a child already queued or a check it already passed.

**Check**: `go test ./internal/authority/ ./internal/clidoc/ ./internal/cli/` passes (the guide tests in `internal/authority/guide_test.go` and the CLI docs checks), and every flag, refusal reason, JSON member and line the section quotes is found by `grep` in the code (`internal/cli/dispatch.go`, `internal/cli/authority_change.go`, `internal/clidoc/reasons.go`, `internal/authority/recordtext.go`, `internal/authority/record.go`, `internal/authority/check.go`) or in `docs/guides/program-results.md`.

**Dependencies**: Step 6

**Files**: `docs/guides/authority-grants.md`

## Implementation Sequence

The steps run in order. After step 2, steps 3, 4 and 5 don't depend on each other and can be taken in any order; step 6 follows step 5 and step 7 comes last. The plan's owner details step 3 after step 2's work reaches its terminal, and each later step the same way, in a commit that touches only this plan.
