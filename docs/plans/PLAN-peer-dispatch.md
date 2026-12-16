---
schema: plan/v2
status: Active
execution_mode: multi-pr
split_mode_source: default
split_rationale: |
  Hard Constraint. This plan's design lands on the default branch before any
  step is built: the build waits on the authority check and gate agreement work (niwa#787, #930), and
  the steps are started later, as separate pull requests, once that work has
  landed. A single pull request would have to hold the design open until the
  whole build is done.
tracking_level: none
upstream: docs/designs/DESIGN-peer-dispatch.md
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

**Goal**: Dispatch sets, records and inherits no koto dispatcher for a peer. `callerKotoDispatcher` returns nothing when the dispatch is `--peer`, dispatch removes `KOTO_DISPATCHER_ANCHOR` and `KOTO_DISPATCHER_PREFIX` from the settings environment and the process environment it passes on, and the launch record holds neither. Resume, retask and the session-start correction re-apply the record, so they restore nothing, and a question the peer raises reaches the pending list a person reads instead of the launcher.

**Acceptance Criteria**:

- [ ] A peer dispatched by a launcher whose own environment has `KOTO_DISPATCHER_ANCHOR` and `KOTO_DISPATCHER_PREFIX` set has neither variable in its launch record's `Env`, in its settings document's `env` (read by key with jq), or in the environment its worker process starts with.
- [ ] A child dispatched by the same launcher in the same run carries both variables with the launcher's values, as today.
- [ ] `niwa resume` of the peer after its instance is destroyed relaunches a worker with neither variable; `niwa resume` of the child restores both.
- [ ] `niwa retask` of the peer wakes a worker with neither variable, and its saved-options check reports no drift.
- [ ] The session-start correction run in the peer prints no koto dispatcher notice and sets neither variable.
- [ ] A question the peer raises with `shirabe question raise` shows on the person's pending list, and the launcher session receives no message about it. If koto routes it anywhere else, the step stops and reports that, since the design takes koto's no-dispatcher routing as inferred.
- [ ] A unit test asserts that `callerKotoDispatcher` returns empty values for a peer dispatch even when the caller's environment holds both variables.

**Check**: Extend `test/functional/features/dispatch-peer.feature` with a scenario that sets both variables in the launcher's environment, dispatches a peer and a child, reads both launch records and settings documents by key, raises a question from the peer, and reads the pending list. Run it with `make test-functional-critical`, and run `go test ./internal/cli/...`.

**Dependencies**: Step 1

**Files**: `internal/cli/koto_dispatcher.go`, `internal/cli/koto_dispatcher_test.go`, `internal/cli/dispatch.go`, `internal/cli/resume.go` and `internal/cli/retask_deliver.go` (read only, to confirm they replay the record), `test/functional/features/dispatch-peer.feature`

### Step 4: the watcher and niwa watch leave a peer alone, and listings mark it

**Goal**: The watcher's orphan path, the `niwa watch` coordinator lookup and the three listings treat a peer as having no parent. `parentEntry` returns none for a peer, the `ancestors` veto walk asks `IsPeer` before following each entry's parent link and stops at a peer, and `FindEligibleCoordinator` returns no coordinator for a peer. `niwa lineage show`, `niwa list --json` and `niwa authority show --json` mark the peer and name its launcher, sanitised.

**Acceptance Criteria**:

- [ ] When a peer's launcher ends while the peer is idle, the watcher's session line for the peer names no parent and carries no `orphan-return` message, and no orphan alert is raised for it.
- [ ] For a child C of peer P, with P gone and P's launcher L still alive, the `ancestors` walk stops at P and returns no live ancestor, so L doesn't veto C's orphan. A unit test in `internal/cli` builds exactly this chain; the same chain with P dispatched as a child (no `--peer`) still has L veto.
- [ ] `FindEligibleCoordinator` returns no coordinator for a peer's review even when the launcher is live and otherwise eligible, and returns the launcher for a child dispatched beside it.
- [ ] `niwa lineage show` for the peer says it was started as a peer by the launcher's session name and doesn't say "directed by"; for the child it says "directed by" as today.
- [ ] `niwa list --json` gives the peer's session object `"relation": "peer"` and gives the child's no `relation` member; `niwa authority show --json` for the peer holds `"relation": "peer"`.
- [ ] A launcher session name holding quotes, newlines, ANSI escapes and bidirectional-override characters prints through the existing name sanitiser in `niwa lineage show`, `niwa list` and `niwa authority check` text, and is escaped in their JSON.

**Check**: Run `go test ./internal/cli/... ./internal/watch/... ./internal/observe/...`, which includes the grandchild-of-a-peer orphan test and the hostile-name golden cases, and extend `test/functional/features/dispatch-peer.feature` with the listing assertions under `make test-functional-critical`.

**Dependencies**: Step 1

**Files**: `internal/cli/observe_orphan.go`, `internal/cli/observe_orphan_test.go`, `internal/watch/coordinator.go`, `internal/watch/coordinator_test.go`, `internal/cli/lineage.go`, `internal/cli/list.go`, `internal/cli/authority_show.go`, `test/functional/features/dispatch-peer.feature`

### Step 5: every write of an authority record keeps the fields it doesn't own

**Goal**: `workspace.RewriteAuthorityRecord` is the one write path for an authority record, at launch and after it. It takes the lock beside the root copy, reads the record as a raw object, refuses a newer-version record, applies the change, merges only the members the writer owns over the raw object, and writes the root copy then the instance copy atomically. The three writers that exist today, dispatch's instance record and root copy (`internal/cli/dispatch.go`) and `niwa watch`'s review record (`internal/cli/watch_authority.go`), go through that same path, and a guard test fails if any code writes the record another way.

**Acceptance Criteria**:

- [ ] A record holding two members the typed record doesn't know (one object, one array, standing for two later features) keeps both byte for byte in the root copy and the instance copy across two rewrites that each change an owned member.
- [ ] A record whose version is newer than this niwa's is refused with `ErrNewerVersionRecord`, and neither copy's bytes change.
- [ ] A change that clears `Record.Relation` leaves `"relation": "peer"` in both copies, since the rewrite doesn't own it.
- [ ] Two rewrites run at once, each changing a different owned member, leave both copies identical and holding both changes.
- [ ] A failure injected after the root copy is written leaves the instance copy unchanged and the two copies differing only in owned members, with `relation` the same in both.
- [ ] Dispatch's instance record, dispatch's root copy and the `niwa watch` review record are written through the helper's write path, and a child's records still match step 1's golden fixtures byte for byte.
- [ ] A guard test parses the module's non-test Go files and fails if any function outside the helper's write path both names the record's location (`AuthorityRecordPath`, `AuthorityCopyPath`, `AuthorityRecordFile` or `AuthorityCopyDirName`) and calls a file write (`os.WriteFile`, `os.Create`, `os.OpenFile`, `os.Rename`). A planted direct write in the test's own fixture makes it fail, and reads such as the gate's `os.Lstat` don't.
- [ ] A test parses a record with each `v1Optional` member absent and again with its default, and `authority.Decide` answers every point the same way for both.

**Check**: Run `go test ./internal/workspace/... ./internal/authority/... ./internal/cli/...`, which includes the two-feature round trip, the concurrency test, the injected failure, the golden comparison and the guard test.

**Dependencies**: Step 1

**Files**: `internal/workspace/authority_record.go`, `internal/workspace/authority_record_test.go`, `internal/workspace/authority_writers_test.go`, `internal/authority/record.go`, `internal/cli/dispatch.go`, `internal/cli/dispatch_authority.go` (`writeAuthorityRecordFunc`), `internal/cli/watch_authority.go`

### Step 6: dispatch option mistakes are usage errors reported before the policy

**Goal**: Dispatch checks every option before `resolveDispatchAuthority` reads `config.AuthorityPolicy`: `parseDispatchRequest`, `parseMCPServerFlags`, the `--no-mcp-server` conflict, the `--parent-from` shape check and the `--peer` conflict, each mistake through `dispatchUsage`. `documentingFlagError` also reads the raw arguments after the verb from `os.Args`, so a `--json` that parsing never reached still gets a `niwa.refusal/v1` document for an unknown option or a value given to `--peer` (niwa#876).

**Acceptance Criteria**:

- [ ] `niwa dispatch --json --peeer` prints a `niwa.refusal/v1` document with reason `usage` naming `--peeer`, and no instance, record or job is created.
- [ ] `niwa dispatch --peeer --json` (the `--json` after the unknown option) prints the same document.
- [ ] `niwa dispatch --json --peer=maybe` prints a refusal with reason `usage` naming `--peer`.
- [ ] An empty `--mcp-server` entry, an invalid server name, more servers than the limit, and an empty or a relative `--parent-from` each print a refusal with reason `usage` naming the option, with nothing created.
- [ ] With the workspace's authority policy made invalid, `niwa dispatch --json --peeer` reports the option mistake, not the policy.
- [ ] `niwa resume --json` and `niwa retask --json` given an unknown option print the same `usage` document naming it.
- [ ] A dispatch with valid options and a valid policy behaves exactly as before, checked by the existing dispatch tests passing unchanged.

**Check**: Run `go test ./internal/cli/...`, with table tests over each mistake above that override the raw arguments `documentingFlagError` reads, and confirm through the test's fake root that nothing was created.

**Dependencies**: Step 1

**Files**: `internal/cli/dispatch.go`, `internal/cli/dispatch_authority.go`, `internal/cli/json_refusal.go`, `internal/cli/dispatch_test.go`, `internal/cli/json_refusal_test.go`

### Step 7: the dispatch skill and guides say when to start a peer

**Goal**: The `/dispatch` skill gains a short section before "Launch the worker" saying to start a child for work the agent will direct and read the result of, and a peer (`--peer`) when its person asked it to start work that isn't its own, and its launch step gains a `--profile` bullet (niwa#601). The authority, lineage and ephemeral-session guides describe peers.

**Acceptance Criteria**:

- [ ] `internal/workspace/rootskills/dispatch/SKILL.md` has a section before "Launch the worker" that says when to start a child and when a peer, shows `--peer` for the peer, and says a launcher can't set a peer's mode, wait on it or retire it.
- [ ] The skill's launch step has a bullet naming `--profile`, saying to pass it when the session has a role the workspace declares a profile for, and that leaving it out applies the workspace's default profile, if one is set.
- [ ] `docs/guides/authority-grants.md` has a peer section saying how to start one, that its launcher still caps it, which commands a launcher can no longer run on it, where its questions go, and that an older niwa reads a peer as a child.
- [ ] `docs/guides/dispatch-lineage.md` says how `niwa lineage show` marks a peer.
- [ ] `docs/guides/ephemeral-session-instances.md` names the root's `.niwa-lineage/` and `.niwa-lineage-authority/` directories among the places to deny an agent writes to.
- [ ] The reference checks CI runs from the authority guide pass with the new section.
- [ ] Manual check, recorded in the step's pull request: a fresh session given the skill and asked to start work "for me, not for you" starts a peer, and asked to start a unit it will direct starts a child, in each of three runs.

**Check**: Run `go test ./internal/workspace/...` and the repo's doc checks, then the manual three-run check above, with its results in the pull request.

**Dependencies**: Step 2, Step 3, Step 4

**Files**: `internal/workspace/rootskills/dispatch/SKILL.md`, `docs/guides/authority-grants.md`, `docs/guides/dispatch-lineage.md`, `docs/guides/ephemeral-session-instances.md`

## Implementation Sequence

Step 1 comes first. Steps 2 to 6 each need only the peer step 1 starts and can run in any order after it. Step 7 follows steps 2 to 4, since the skill text and guides describe the refusals step 2 adds, where step 3 sends a peer's questions and how step 4 marks a peer. Step 1 refuses `--peer --no-dispatch` because it is part of the option's own meaning; step 6 covers the general option mistakes. Between step 1 and steps 3 and 4, a peer's check already names a person while its koto questions and the watcher still follow the launcher, so peers aren't announced in the guides until step 7.
