---
schema: plan/v2
status: Active
execution_mode: multi-pr
split_mode_source: default
split_rationale: |
  Hard Constraint. This plan's design lands on the default branch before any
  step is built: the build waits on the AG1 milestone and on other work, and
  the steps are started later, as separate pull requests, once that work has
  landed. A single pull request would have to hold the design open until the
  whole build is done.
tracking_level: none
upstream: docs/designs/DESIGN-ag3-peer-dispatch.md
milestone: "Peer dispatch"
step_count: 7
---

# PLAN: Peer dispatch

## Status

Active

## Scope Summary

`niwa dispatch --peer` starts a session that its launcher's authority still caps but that reports to a person. A `relation` mark goes into the root authority record and lineage entry. One `IsPeer` predicate is consulted by the five readers that follow the parent link as "reports to": the check's supervising seat, the dispatch subtree, the koto dispatcher, the watcher's orphan path and the `niwa watch` coordinator. A record rewrite helper keeps members it doesn't own, option mistakes become usage errors reported before the policy, and the skill text and guides say when to start a peer.

## Decomposition Strategy

Walking skeleton. Step 1 starts a real peer and a real child from one launcher session in a throwaway workspace and reads both back with `niwa authority check`. That one run crosses the new option, the record write, `IsPeer`, the check's no-dispatcher path and the unchanged cap. Each later step switches one more reader, or adds the rewrite helper, the option errors or the text, on top of that peer. The shirabe dispatch-worker refusal lands in shirabe as its own change and isn't a step here.

## Steps

### Step 1: a peer started with --peer answers to a person and stays capped

**Goal**: Cross the new `--peer` option on `niwa dispatch`, the `relation: "peer"` member written to the root authority record and lineage entry, the `IsPeer(root, dispatchID)` predicate, the `niwa authority check` no-dispatcher path with its new `launcher` key, and the unchanged launcher cap, using one launcher session in a throwaway workspace that dispatches a peer and a child. The input is the launcher's two dispatches, one with `--peer` and one without, read back through `niwa authority check`.

**Acceptance Criteria**:

- [ ] `niwa dispatch --peer` from the launcher exits 0 and starts a session; the same dispatch without `--peer` starts the child.
- [ ] `niwa authority check` for the peer prints the line `dispatcher: none (started as a peer by session <name>; reports to a person)`, with `<name>` the launcher's session name.
- [ ] `niwa authority check --json` for the peer has no `parent` member and a `launcher` object whose `session_id`, `session_name` and `dispatch_id` name the launcher and whose `relation` is `"peer"`.
- [ ] Under level `supervised`, every point in the peer's check names decider `person`, and each point whose decider is `dispatcher` in the child's check carries the ` (no dispatcher)` suffix on its `source` in the peer's.
- [ ] The child's check, taken in the same run, still names decider `dispatcher`, has a `parent` member naming the launcher, and has no `launcher` key.
- [ ] The peer's authority record (both root copies and the instance copy) and its lineage entry hold `"relation": "peer"`, and the parent fields point at the launcher exactly as the child's do.
- [ ] A test compares a child's authority record and lineage entry, written by this step's dispatch, with golden fixtures taken from the commit before it, and they match byte for byte.
- [ ] The child's authority record and lineage entry hold no `relation` member at all.
- [ ] `niwa dispatch --peer --grant merge-pr` from a launcher that doesn't hold merge-pr exits non-zero with the same "wider than the dispatcher's grant" refusal text a child gets for the same grant, and creates no instance, record or job.
- [ ] After the launcher's role is narrowed to drop merge-pr, `niwa authority check` for the already-running peer reports merge-pr as not held, with no new dispatch made in between.
- [ ] `niwa dispatch --peer --no-dispatch` exits non-zero with a usage error naming `--peer`.
- [ ] `niwa dispatch --peer` from a plain terminal, outside any session, writes `relation: "peer"` with empty parent fields, and that session's `niwa authority check` prints today's answer for a dispatch with no parent session (no `dispatcher:` line, deciders unchanged), with no peer clause and no `launcher` key.

**Check**: Run the new Gherkin scenario in `test/functional/features/dispatch-peer.feature` with `make test-functional-critical`, using the `localGitServer` helper to build the throwaway workspace. The scenario has the launcher dispatch one peer and one child, then compares `niwa authority check --json` for both: the peer shows no `parent`, a `launcher` object and decider `person` with the ` (no dispatcher)` suffix, and the child shows decider `dispatcher`. It then asserts the `relation` member in the peer's records and its absence in the child's, and that `--peer --grant merge-pr` from a launcher without merge-pr is refused as wider than the dispatcher. Finally it narrows the launcher's role and checks that the peer reports merge-pr not held.

**Dependencies**: None

**Files**: `internal/cli/dispatch.go`, `internal/cli/dispatch_authority.go`, `internal/authority/record.go`, `internal/authority/check.go`, `internal/authority/bind.go`, `internal/cli/authority_check.go`, `internal/lineage/entry.go`, `internal/cli/lineage.go` and `internal/cli/dispatch_lineage.go` (the lineage entry's `relation`), `internal/workspace/session_map.go` (`SessionMapping.Relation`), `internal/workspace/` (`IsPeer`, reading `relation` from both root copies), `test/functional/features/dispatch-peer.feature`

### Step 2: a launcher can't set a peer's mode, wait on it or retire it

**Goal**: `callerplace.ReadLinks` and `Links.NamedChildren` skip every edge whose child is a peer, asking `workspace.IsPeer` for each edge, including the edges built from the session mapping's `parent_session_id`. A launcher, or any session above it, then gets today's outside-the-subtree refusal from `niwa mode set`, `niwa wait` and `niwa retire` when the target is its peer, while a child it dispatched still works and a person at a terminal can still act on the peer.

**Acceptance Criteria**:

- [ ] With a peer dispatched by session L, `niwa mode set --session <peer> ...` run by L exits non-zero and prints "--session names a session outside the ones this session dispatched, directly or through the sessions it dispatched, so it can't act on it; ask a person to do it" (with the flag name the command was given), and the peer's recorded mode is unchanged afterwards.
- [ ] The same refusal text, with the flag the command was given, is printed by `niwa wait` run by L against the peer, and the command exits non-zero without waiting.
- [ ] `niwa retire <unit>` run by L against the peer's unit exits non-zero and prints "cannot retire <unit>: its session isn't in the dispatch subtree of session <L's id>, which runs this; ask a person to retire it; no mark was written", and no mark is written for the unit.
- [ ] The same three commands run by L against a child L dispatched without `--peer` succeed exactly as before this change.
- [ ] The same three commands run by a session above L (L's own launcher) against the peer are refused with the same wording, because the peer is absent from every enclosing subtree.
- [ ] The same three commands run by a person at a terminal (no caller session) against the peer succeed.
- [ ] When the session mapping names L as `parent_session_id` of a session but the root authority record and lineage entry both say `relation: "peer"`, `Links.NamedChildren(L)` omits that session. A unit test in `internal/callerplace` builds exactly this mismatch and asserts it; a second asserts that `Subtree(L)` and `Children(L)`, which read lineage edges only, leave the peer out.
- [ ] `go doc ./internal/callerplace Links.NamedChildren` says that peers are left out and why: a peer reports to a person, so its launcher's `niwa wait` hold doesn't wait for it, while a child the launcher dispatched still holds it as today.
- [ ] The doc comment on `liveDependants` in `internal/cli/wait.go` says a peer is deliberately not held for, and still says a child that a hold misses would be stranded.
- [ ] A unit test asserts that when the two root copies disagree (one says peer, one doesn't), the session is still read as a child and stays in L's subtree, matching `IsPeer`'s all-copies rule.
- [ ] A unit test asserts that a missing or unparseable root record leaves the edge in place, so a peer mark that can't be read never hides a child from a refusal that depends on `NamedChildren`.

**Check**: Run the new functional scenario in `test/functional/features/dispatch-peer.feature` (tagged `@critical`). It dispatches a peer and a child from one launcher session, then runs `niwa mode set`, `niwa wait` and `niwa retire` as the launcher against each. It expects the three refusals above for the peer and success for the child, and success for all three when run with no caller session. Run it with `make test-functional-critical`. Also run `go test ./internal/callerplace/... ./internal/cli/...`, which includes the mismatched-mapping unit test.

**Dependencies**: Step 1

**Files**: `internal/callerplace/subtree.go`, `internal/callerplace/subtree_test.go`, `internal/workspace` (`IsPeer`, built in Step 1), the `NamedChildren` doc comment, the `liveDependants` doc comment in `internal/cli/wait.go`, `internal/cli/mode_test.go`, `internal/cli/wait_test.go`, `internal/cli/retire_test.go`, `test/functional/features/`

### Step 3: a peer's workflow questions reach a person

Dispatch sets, records and inherits no koto dispatcher for a peer, so launch, resume, retask and session start route its questions to the pending list a person reads.

### Step 4: the watcher and niwa watch leave a peer alone, and listings mark it

The watcher raises no orphan and niwa watch names no review coordinator for a peer, and the orphan ancestor walk stops at a peer so its launcher never vetoes the orphan of the peer's child, while niwa lineage show, niwa list --json and niwa authority show --json mark it as a peer with the launcher name sanitised.

### Step 5: a rewrite of an authority record keeps every field it does not own

workspace.RewriteAuthorityRecord keeps unowned members byte for byte across two simulated features, writing the root copy then the instance copy under one lock, and refuses a newer-version record.

### Step 6: dispatch option mistakes are usage errors reported before the policy

Each option mistake the PRD lists for niwa#876, an unknown option and a value given to --peer prints a usage refusal naming the option, ahead of any authority policy error, with nothing launched.

### Step 7: the dispatch skill and guides say when to start a peer

The /dispatch skill says when to start a peer or a child and names --profile (niwa#601), and the authority, lineage and session-instance guides describe peers.

## Implementation Sequence

Step 1 comes first. Steps 2 to 6 each need only the peer step 1 starts and can run in any order after it. Step 7 follows steps 2 to 4, since the skill text and guides describe the refusals step 2 adds, where step 3 sends a peer's questions and how step 4 marks a peer. Step 1 refuses `--peer --no-dispatch` because it is part of the option's own meaning; step 6 covers the general option mistakes.
