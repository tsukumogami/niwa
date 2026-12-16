---
schema: plan/v2
status: Active
execution_mode: single-pr
split_mode_source: none
tracking_level: none
upstream: docs/designs/DESIGN-ag1-check-matches-gate.md
milestone: "AG1 check matches gate"
step_count: 3
---

# PLAN: AG1 check matches gate

## Status

Active

## Scope Summary

`niwa authority check` should answer a bound session the way the gate does. Two gaps close in one pull request. A point named after a grant the session lacks now answers person with the gate's `holds ...; needs ...` text (niwa#787, where the check moves to the gate). And the live effective level ceiling from the machine, overlay and workspace layers narrows a bound session's level in the shared bound lookup, so the check, the gate hook and gate explain all see a lowered level (niwa#930, where both sides move together).

## Decomposition Strategy

Walking skeleton. Step 1 runs one real case end to end: a session dispatched with `--grant merge-pr --grant close-issue` asks about `release`, and the check, the shared bound lookup, the gate hook and gate explain all name the same missing grant. Step 2 adds the live level to that same lookup, so a lowered configuration reaches running sessions. Step 3 brings the help text and the authority guide in line with both answers.

## Steps

### Step 1: A session lacking a grant is told so by the check, in the gate's words

**Goal**: For a bound session, `niwa authority check --point` with `merge-pr`, `close-issue`, `cut-release`, `merge`, `close` or `release` now answers decider person, author exclusion on, source `holds <held>; needs <authority>` when the live grant lacks that authority, matching the text in the gate's refusal. The step crosses the check command, the shared bound lookup (`bindToRecord` and `CheckBound`) and the gate hook and `gate explain`, and runs on one real input: a session dispatched with `--grant merge-pr --grant close-issue` asking about `release`.

**Fixes**: tsukumogami/niwa 787 check says a session decides a release the gate refuses

**Acceptance Criteria**:

- [ ] For a session dispatched with `--grant merge-pr --grant close-issue` at the autonomous level, `niwa authority check --point release` prints, in its plain output, the release point with decider person, author exclusion on and source `holds merge-pr,close-issue; needs cut-release`, and exits 0.
- [ ] The same check with JSON output carries a point named `release` with decider `person`, author exclusion `on` and source `holds merge-pr,close-issue; needs cut-release`; the schema name and the set of fields are the same as before the change.
- [ ] The gate hook, given `gh release create --draft` from that session, refuses with a reason containing `holds merge-pr,close-issue; needs cut-release`, the same `holds ...; needs ...` text the check printed.
- [ ] The short names `merge`, `close` and `release` echo the point as asked in the answer (not `merge-pr`, `close-issue` or `cut-release`), while `merge-pr`, `close-issue` and `cut-release` echo as typed; a near-miss such as `Release` or `release-create` is not answered as not-held.
- [ ] For authorities the session does hold (`merge-pr` and `close-issue` in the scenario), the point answers are the same as before the change.
- [ ] A session dispatched with the grants given out of order (`--grant close-issue --grant merge-pr`) asking about `release` gets the source `holds merge-pr,close-issue; needs cut-release`, in the check and in the gate's reason alike.
- [ ] For that session, `teardown`, `observe-unstick`, `release-create` and `Release` are answered as `niwa authority decide` answers them for the same level, not as not-held.
- [ ] `niwa gate explain` for the not-held authority prints the same verdict and reason as the gate hook does for the same command, and the gate's verdict for a not-held authority is the same whatever the point answer says (denied, with the `holds ...; needs ...` reason).

**Check**: Run `go test ./internal/authority/... ./internal/gate/... ./internal/cli/... -run 'TestCheckBoundNotHeld|TestPointAuthority|TestNotHeldText|TestGateNotHeldMatchesCheck|TestExplainMatchesHook'` (the worker adds tests under these names, written first and seen failing before the change), and see them pass with the output asserting the strings above. Then walk the scenario in a scratch workspace: dispatch a session with `--grant merge-pr --grant close-issue`, run `niwa authority check --point release` and `niwa authority check --point release --json` from it, then `niwa gate explain` for `gh release create --draft`. Look for decider person, author exclusion on and `holds merge-pr,close-issue; needs cut-release` in all three, with exit 0 for the check commands.

**Dependencies**: None

**Files**: `internal/authority/vocab.go`, `internal/authority/check.go`, `internal/gate/decide.go`, `internal/gate/reasons.go`, and their tests

### Step 2: Lowering the configured level reaches running sessions

**Goal**: A bound session's level is the stricter of its record and the current effective level ceiling (machine, overlay, workspace), re-read on every check and gate decision from the same policy load as the grant. The check, the gate hook and gate explain all answer at the narrowed level and name the narrowing layer, and raising the level changes nothing. Step 1 put the not-held answer in `CheckBound` ahead of `Decide`, so the narrowing changes only the record's `Level` and `LevelSource` in `bindToRecord` (through a `BindReader` read of the live effective level), and a not-held point keeps its `holds ...; needs ...` source untouched.

**Fixes**: tsukumogami/niwa 930 gate does not apply a lowered machine authority_level to running sessions

**Acceptance Criteria**:

- [ ] For a session dispatched at autonomous, after the machine `[global] authority_level` is set to `strict`, `niwa authority check` prints `level: strict from machine` and `point merge-pr: decider person, author exclusion on (machine)`; the gate hook denies `gh pr merge` with `level strict; merge-pr settled by person`, and `niwa gate explain` gives the same verdict and reason.
- [ ] With only the overlay `[authority]` level set to `strict`, or only the workspace level set to `supervised`, the check, the gate hook and gate explain each answer at that level and name `overlay` or `workspace` as the source of the level and of every level-answered point.
- [ ] When two layers set the same narrowing level, the source names the machine over the workspace and the overlay over the workspace.
- [ ] A point named after a grant the session lacks (for example `cut-release` or `release`) keeps its `holds ...; needs ...` source when the level is also narrowed, and is not relabelled with the narrowing layer.
- [ ] Raising the machine level (for example from strict to autonomous) leaves a session whose record says supervised answering supervised, with the record's own source.
- [ ] For every record level (autonomous, supervised, strict) against every machine level, no point's decider becomes `session` where it was `person` before, and the reported level is never wider than the record's.
- [ ] When no layer narrows the level, the output of `niwa authority check`, the gate hook and gate explain is byte-identical to the output before this change.
- [ ] If the machine config is unparseable, or sets `authority_level = lenient`, `niwa authority check` exits 1 and the gate hook denies the gated command.
- [ ] In that same broken-configuration state, `niwa authority show` and `niwa authority decide` still print the session's record without failing.

**Check**: Run `go test ./internal/authority/... ./internal/cli/... ./internal/gate/...` and see it pass, including the new cases for lowering through the machine, overlay and workspace, both tie orders, raising, the record-by-machine matrix and the failed-load denial. Then in a scratch workspace with a session dispatched at autonomous, set the machine `authority_level = "strict"` and run `niwa authority check` for that session: the output must contain `level: strict from machine` and `point merge-pr: decider person, author exclusion on (machine)`. Feed the gate hook a `gh pr merge` command for the same session and see a denial containing `level strict; merge-pr settled by person`. Set `authority_level = "lenient"` and see `niwa authority check` exit 1.

**Dependencies**: Step 1

**Files**: `internal/authority/bind.go`, `internal/authority/bind_test.go`, `internal/cli/authority_check.go`, `internal/cli/authority_check_test.go`, `internal/cli/gate_test.go`

### Step 3: Help and guide describe the live answer

**Goal**: The `niwa authority check`, `show` and `decide` help and the authority guide (`docs/guides/authority-grants.md`) say what steps 1 and 2 made true. `check` answers a bound session at the stricter of its record's level and the current effective level ceiling (machine, then overlay, then workspace on a tie), re-read on every call, naming the narrowing layer as the level's and the points' source; a point named `merge-pr`, `close-issue`, `cut-release`, `merge`, `close` or `release` whose authority the session's live grant lacks answers decider person, author exclusion on, source `holds <held>; needs <authority>`, the gate's own words. `show` and `decide` stay record readers and say so: they print the level as recorded and never the live narrowing. No code behaviour changes.

**Acceptance Criteria**:

- [ ] `niwa authority check --help` says a bound session's level is the stricter of its record's and the current effective level ceiling, read on every call, and that the narrowing layer (`machine`, `overlay` or `workspace`) is then the source of the level and of every level-answered point.
- [ ] `niwa authority check --help` says a point named after a grant the session lacks (`merge-pr`, `close-issue`, `cut-release`, or the short names `merge`, `close`, `release`) answers person, author exclusion on, with source `holds <held>; needs <authority>`, and that this source is kept when the level is also narrowed.
- [ ] `niwa authority show --help` and `niwa authority decide --help` say they print the record's level as stored, not narrowed by a later config change, and point at `check` for the live answer.
- [ ] `docs/guides/authority-grants.md` no longer says the level isn't re-resolved (the sentence "The level isn't re-resolved; it stays as recorded." near the end of the grant section); it says `check`, the gate hook and gate explain follow a lowered level while `show`, `decide` and `niwa list --json` print the record as stored, and that raising the level changes nothing for a running session.
- [ ] The guide's `niwa authority check` section describes the not-held point answer and the live level, with one example each: `point release: decider person, author exclusion on (holds merge-pr,close-issue; needs cut-release)` and `level: strict from machine` with `point merge-pr: decider person, author exclusion on (machine)`.
- [ ] Nothing outside help text, the guide and any pinned help-text test changes; existing tests pass.

**Check**: Run `go build ./... && go test ./internal/cli/...` and see it pass. Run `go run ./cmd/niwa authority check --help`, `go run ./cmd/niwa authority show --help` and `go run ./cmd/niwa authority decide --help` and read the live-level and not-held wording in check's help and the record-reader wording in show's and decide's. Run `grep -n "isn't re-resolved" docs/guides/authority-grants.md` and see no match; grep the guide for `holds merge-pr,close-issue; needs cut-release` and `level: strict from machine` and see both.

**Dependencies**: Step 2

**Files**: `internal/cli/authority_check.go`, `internal/cli/authority_show.go`, `docs/guides/authority-grants.md`, and any help-text test that pins those strings

## Implementation Sequence

The steps run in order, in one pull request whose body carries `Fixes #787` and `Fixes #930`. Step 2 builds on the bound lookup Step 1 changes, and Step 3 documents what both steps make true.
