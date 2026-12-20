---
schema: plan/v2
status: Active
execution_mode: multi-pr
split_mode_source: default
split_rationale: |
  Hard Constraint. This plan's design lands on the default branch before any
  step is built, and the steps are started later, as separate pull requests.
  The authority check and gate agreement work they waited on (niwa#787, #930)
  has landed. A single pull request would have to hold the design open until
  the whole build is done.
tracking_level: none
upstream: docs/designs/DESIGN-peer-dispatch.md
milestone: "Parentless dispatch"
step_count: 6
---

# PLAN: Parentless dispatch

## Status

Active

## Scope Summary

`niwa dispatch --no-parent` starts a session that has no parent. Its launcher's authority bounds it at launch and is never read again; after that the workspace's ceiling, the root share and its own role bound it, and a person can add or remove its grants. A `relation` mark goes into the root authority record and lineage entry, and one `IsParentless` predicate is asked by the live grant walk and by every reader that follows the parent link as "reports to": the check's supervising seat and the authority block, the dispatch subtree, `niwa authority change`, the koto dispatcher, the watcher's orphan path and the `niwa watch` coordinator. Option mistakes become usage errors reported before the policy, and the skill text and guides say how to judge which kind to start.

## Decomposition Strategy

Walking skeleton. Step 1 starts a real parentless session and a real child from one launcher session in a throwaway workspace, then takes an authority from the launcher and has a person add one the launcher lacks. That one run crosses the new option, the launch check, the record write, `IsParentless`, the stop in the live walk and the check's no-dispatcher path, and the child beside it shows what stays the same. Each later step switches more readers, or adds the option errors or the text, on top of that session. The rewrite path that keeps unknown record members landed with `niwa authority change`, so it needs no step of its own; step 1 adds the one rule it lacks.

## Steps

### Step 1: a session started with --no-parent answers to a person and keeps its own authority

**Goal**: Once the holder of niwa draft PR #827 has landed the amendments the design lists, and the owner has answered whether a launch-gift pass-on right may be given on again (PRD R16a), cross the new `--no-parent` option on `niwa dispatch`, the launcher found as the calling session by its caller key wherever it runs, with `--parent-from` removed, the launch check against the launcher's root record, the `relation` member (`"parentless"` or `"child"`) written by every dispatch to the root authority record and lineage entry, the `IsParentless(root, dispatchID)` predicate, `dispatchersOf` answering none for such a session, and the `niwa authority check` no-dispatcher path with its new `launcher` key and the authority block's two lines, using one launcher session in a throwaway workspace that dispatches a parentless session and a child. The input is the launcher's two dispatches, one with `--no-parent` and one without, read back through `niwa authority check` before and after a person changes the launcher's and the parentless session's authority.

**Acceptance Criteria**:

- [ ] `niwa dispatch --no-parent` from the launcher exits 0 and starts a session; the same dispatch without it starts the child. A launcher whose role has no named authority can run the first too.
- [ ] A session at the workspace root dispatches without the option and gets a child naming it as dispatcher. A session dispatching from inside another session's instance gets a child of itself, capped by its own dispatch, not by that instance's. `niwa dispatch --parent-from <path>` fails as an unknown option.
- [ ] `niwa authority check` for the parentless session prints the line `dispatcher: none (started with no parent by session <name>; reports to a person)`, with `<name>` the launcher's session name.
- [ ] `niwa authority check --json` for it has no `parent` member and a `launcher` object whose `session_id`, `session_name` and `dispatch_id` name the launcher and whose `relation` is `"parentless"`.
- [ ] Under level `supervised`, every point in its check names decider `person`, and each point whose decider is `dispatcher` in the child's check carries the ` (no dispatcher)` suffix on its `source` in the parentless session's. `niwa authority decide` for a point the level reserves names `person` in the parentless session and `dispatcher` in the child. For a `--no-parent` dispatch a person runs from a plain terminal, `niwa authority decide` and the check answer as they do for the same dispatch without the option.
- [ ] The child's check, taken in the same run, still names decider `dispatcher`, has a `parent` member naming the launcher, and has no `launcher` key.
- [ ] The authority block the parentless session receives at launch, and again on resume, names the person running the sessions on its `Parent:` and `Escalation target:` lines and the launcher only as the session that started it; the child's block is byte for byte as before. A hostile launcher name (quotes, newlines, ANSI and bidirectional-override characters) renders as one sanitised value on that line.
- [ ] The parentless session's authority record (root copy and instance copy) and its lineage entry hold `"relation": "parentless"`, and the parent fields point at the launcher exactly as the child's do.
- [ ] A test compares a child's authority record and lineage entry, written by this step's dispatch, with golden fixtures taken from the commit before it for a child dispatched from a session at the workspace root; they match byte for byte apart from `"relation": "child"` in each.
- [ ] `niwa dispatch --no-parent --grant merge-pr` from a launcher that neither holds merge-pr nor may pass it on exits non-zero with the "wider than the dispatcher's grant" refusal text a child gets for the same grant, and creates no instance, record or job. The same holds for a level wider than the launcher's, a role it doesn't hold and a tool server it doesn't hold.
- [ ] A launcher that edits the authority record in its own instance to add merge-pr, a role or a wider level is refused exactly as before the edit when it dispatches with `--no-parent`. The same holds for one that edits that record's `dispatch_id` to a session that holds merge-pr, or deletes the record, run from its instance and from another directory: it is refused as before, and the session it starts when it asks for nothing names the real launcher. A `niwa watch` review's `--no-parent` dispatch starts a session that holds no named authority. A dispatched launcher whose root record is missing can give nothing.
- [ ] No combination of `--no-parent` with `--no-dispatch` or `--pass-on` gives the session more than the launcher may give, or leaves its records naming no launching session. From an agent session niwa can't identify, a dispatch with or without `--no-parent` is parentless, records the launcher link as `stripped` and the session holds no named authority.
- [ ] A test takes merge-pr from the launcher between the first check and the recheck of a `--no-parent --grant merge-pr` dispatch; the dispatch is refused, its instance is removed and no record stays. With nothing changed, a grant the launcher only passes on survives the recheck, and the printed authority line matches the record.
- [ ] A launcher that may pass on merge-pr without holding it starts a parentless session with `--grant merge-pr`; the session's record holds it with source `dispatch`, its check reports it held, and it still does after a person takes the pass-on right from the launcher.
- [ ] A launcher that holds merge-pr starts a parentless session with `--pass-on merge-pr`; the session's record holds the right, a child it dispatches with `--grant merge-pr` holds merge-pr, and both still hold after a person takes merge-pr from the launcher and with an `[authority.root]` that leaves merge-pr out. `--pass-on cut-release`, which the launcher neither holds nor may pass on, is refused and creates nothing; a child dispatch with `--pass-on` run by a session is still refused with `person-only`.
- [ ] After a person takes merge-pr from the launcher, with no new dispatch made in between, `niwa authority check` for the already-running parentless session still reports merge-pr held, the workspace gate allows its merge command where it did before, and a `niwa dispatch --grant merge-pr` it runs is allowed. The child's check reports merge-pr not held. The same is true when the launcher loses merge-pr through its role, and after the launcher is retired and its instance is gone.
- [ ] A person runs `niwa authority change --session <parentless> --add close-issue`, which the launcher doesn't hold; it succeeds and the session's next check reports close-issue held. The same command on the child is refused with `past-dispatcher`. With an `[authority.root]` that leaves close-issue out, the change on the parentless session is refused too, and the text doesn't say no session dispatched it. A person can also widen its level past the launcher's, inside the level ceiling.
- [ ] Removing merge-pr from the workspace's grant ceiling makes the parentless session's next check report it not held, and so does removing it from the role that gave it.
- [ ] A child dispatched by the parentless session names it as dispatcher, loses merge-pr when the parentless session loses it, and keeps merge-pr when only the launcher loses it. A parentless session started by the parentless session keeps merge-pr when either session above it loses it.
- [ ] The parentless session's lineage entry takes its principal and purpose from the launcher as the child's does.
- [ ] `IsParentless` answers false when both root copies say `"child"`, when neither carries the member (a copy that isn't there counts as carrying none), and when only an instance copy or a session mapping holds `"parentless"`. It answers true when both say `"parentless"`, when the two differ, when either can't be parsed and when either holds another value. A child that writes the mark into its own instance record still reads as a child and still loses merge-pr with the launcher. A session read as parentless whose root authority record is missing passes nothing to its child.
- [ ] `RewriteAuthorityRecord` refuses a change that alters `relation`. A person's `niwa authority change`, a resume and a reset of the parentless session each leave `"relation": "parentless"` in both copies of its record. A rewrite keeps the mark and a member this niwa doesn't know byte for byte.
- [ ] `niwa dispatch` from a plain terminal, outside any session, with and without `--no-parent`, writes `relation: "parentless"` with empty parent fields, and that session's `niwa authority check` prints today's answer for a dispatch with no parent session (no `dispatcher:` line, deciders unchanged), with no launcher clause and no `launcher` key.

**Check**: Run the new Gherkin scenarios in `test/functional/features/dispatch-no-parent.feature` with `make test-functional-critical`, using the `localGitServer` helper to build the throwaway workspace. The first has the launcher dispatch one parentless session and one child, then compares `niwa authority check --json` for both: the parentless one shows no `parent`, a `launcher` object and decider `person` with the ` (no dispatcher)` suffix, and the child shows decider `dispatcher`. It then takes merge-pr from the launcher and asserts the parentless session still holds it and the child doesn't, and has a person add close-issue to the parentless session and asserts it is held. The second asserts the launch refusals, the edited instance record among them. Also run `go test ./internal/authority/... ./internal/workspace/...` and the resolver, change and dispatch tests in `./internal/cli/`.

**Dependencies**: None

**Files**: `internal/cli/dispatch.go`, `internal/cli/dispatch_authority.go` (the option, finding the launcher by caller key, removing `--parent-from` and `checkParentFrom`, `passOnCaller`, `instanceCap`, `sessionCap`, `recheckDispatchAuthority`, the recorded sources), `internal/cli/grant_resolve.go` (`dispatchersOf`), `internal/cli/grant_resolve_test.go`, `internal/authority/record.go`, `internal/authority/check.go`, `internal/authority/bind.go`, `internal/authority/block.go`, `internal/cli/authority_check.go`, `internal/cli/authority_show.go` (`printDecide`), `internal/lineage/entry.go`, `internal/cli/lineage.go` and `internal/cli/dispatch_lineage.go` (the lineage entry's `relation`), `internal/workspace/session_map.go` (`SessionMapping.Relation`), `internal/cli/resume.go` (carrying it over), `internal/workspace/` (`IsParentless`, reading `relation` from both root copies), `internal/workspace/authority_rewrite.go`, `internal/lineage/resolve.go` (its `--parent-from` handling), `test/functional/features/dispatch-no-parent.feature`, and the scenarios that use `--parent-from` today (`dispatch-authority.feature`, `dispatch-tool-servers.feature`, `authority-pass-on.feature`)

### Step 2: a launcher can't direct, stop, retire or change a session it started with no parent

**Goal**: `callerplace.ReadLinks` skips every link whose child is parentless, so `Links.NamedChildren` never returns one, asking `workspace.IsParentless` for each, including the links built from a launch record's parent dispatch and from the session mapping's `parent_session_id`. `checkTarget` in `niwa authority change`, which reads the record and not the subtree, asks the same question. A launcher, or any session above it, is then refused by `niwa mode set`, `niwa wait`, `niwa stop`, `niwa retire`, `niwa cleanup`, `niwa destroy`, `niwa reset` and `niwa authority change` on that session, while a child it dispatched still works and a person at a terminal can still act on the parentless session.

**Acceptance Criteria**:

- [ ] With a parentless session started by session L, `niwa mode set --session <it> ...` run by L exits non-zero with reason `session-context` and prints "--session names a session outside the ones this session dispatched, directly or through the sessions it dispatched, so it can't act on it; ask a person to do it" (with the flag name the command was given), and the session's recorded mode is unchanged afterwards.
- [ ] The same refusal, with the flag the command was given, is printed by `niwa wait` run by L against it, and its recorded wait is unchanged.
- [ ] `niwa stop`, `niwa retire`, `niwa cleanup`, `niwa destroy` and `niwa reset` run by L against it each exit non-zero with reason `session-context`, saying the session isn't in L's dispatch subtree, that it was started with no parent, and that a person runs the command. It's still running afterwards, its instance is unchanged and no mark is written for the unit.
- [ ] `niwa authority change` run by L against it, adding, removing or setting a level, exits non-zero with reason `not-dispatcher`, and both copies of its record are byte for byte unchanged.
- [ ] The same commands run by L against a child L dispatched without `--no-parent` succeed exactly as before this change.
- [ ] The same commands run by a session above L against the parentless session are refused the same way, because it is absent from every enclosing subtree. Run by L against a child of the parentless session, they are refused too.
- [ ] The same commands run by a person at a terminal (no caller session) against the parentless session succeed.
- [ ] The parentless session can run each of the same commands on a child it dispatched.
- [ ] When the session mapping names L as `parent_session_id` of a session but the root authority record and lineage entry both say `relation: "parentless"`, `Links.NamedChildren(L)` omits that session. A unit test in `internal/callerplace` builds exactly this mismatch and asserts it; others assert that `Subtree(L)`, `SubtreeDispatches(L)` and `Children(L)` leave it out when the link comes from its lineage entry and when it comes from its launch record.
- [ ] `go doc ./internal/callerplace Links.NamedChildren` says that parentless sessions are left out and why: one reports to a person, so its launcher's `niwa wait` hold doesn't wait for it, while a child the launcher dispatched still holds it as today.
- [ ] The doc comment on `liveDependants` in `internal/cli/wait.go` says a parentless session is deliberately not held for, and still says a child that a hold misses would be stranded.
- [ ] A unit test asserts that the link stays in place when both root copies say `"child"`, when neither carries the member, and when the mapping's dispatch id can't be asked about; and that it is left out when the copies disagree or one is unparseable, since those read as parentless.

**Check**: Run the new functional scenario in `test/functional/features/dispatch-no-parent.feature` (tagged `@critical`). It dispatches a parentless session and a child from one launcher session, then runs each command as the launcher against each. It expects the refusals above for the parentless session and success for the child, and success for all of them when run with no caller session. Run it with `make test-functional-critical`. Also run `go test ./internal/callerplace/... ./internal/cli/...`, which includes the mismatched-mapping unit test.

**Dependencies**: Step 1

**Files**: `internal/callerplace/subtree.go`, `internal/callerplace/subtree_test.go`, `internal/cli/authority_change.go` (`checkTarget`), `internal/cli/authority_change_test.go`, `internal/cli/stop.go` (`outsideSubtreeRoute`), `internal/cli/destroy_caller.go` (`destroyEndedRoute`), `internal/workspace` (`IsParentless`, built in Step 1), the `liveDependants` doc comment in `internal/cli/wait.go`, `internal/cli/mode_test.go`, `internal/cli/wait_test.go`, `internal/cli/stop_test.go`, `internal/cli/retire_test.go`, `test/functional/features/`

### Step 3: a parentless session's workflow questions reach a person

**Goal**: Dispatch sets, records and inherits no koto dispatcher for a parentless session. `callerKotoDispatcher` returns nothing when the dispatch is `--no-parent`, dispatch removes `KOTO_DISPATCHER_ANCHOR` and `KOTO_DISPATCHER_PREFIX` from the settings environment and the process environment it passes on, and the launch record holds neither. Resume, retask and the session-start correction re-apply the record, so they restore nothing, and a question the session raises reaches the pending list a person reads instead of the launcher.

**Acceptance Criteria**:

- [ ] A parentless session dispatched by a launcher whose own environment has `KOTO_DISPATCHER_ANCHOR` and `KOTO_DISPATCHER_PREFIX` set has neither variable in its launch record's `Env`, in its settings document's `env` (read by key with jq), or in the environment its process starts with.
- [ ] A child dispatched by the same launcher in the same run carries both variables with the values it gets today.
- [ ] `niwa resume` of the parentless session after its instance is destroyed relaunches it with neither variable; `niwa resume` of the child restores both.
- [ ] `niwa retask` of the parentless session, run by a person, wakes it with neither variable, and its saved-options check reports no drift.
- [ ] The session-start correction run in the parentless session prints no koto dispatcher notice and sets neither variable.
- [ ] Manual check, recorded in the step's pull request, on a host with koto and shirabe: a question the parentless session raises with `shirabe question raise` shows on the person's pending list, and the launcher session receives no message about it. A coordinator run in the parentless session addresses a step it can't take to a person, where the same run in a child addresses it to the dispatcher. If koto routes it anywhere else, the step stops and reports that, since the design takes koto's no-dispatcher routing as inferred.
- [ ] A unit test asserts that `callerKotoDispatcher` returns empty values for a `--no-parent` dispatch even when the caller's environment holds both variables.

**Check**: Extend `test/functional/features/dispatch-no-parent.feature` with a scenario that sets both variables in the launcher's environment, dispatches a parentless session and a child, and reads both launch records and settings documents by key. Run it with `make test-functional-critical`, and run `go test ./internal/cli/...`. The question routing and the coordinator run are the manual check above, since the functional suite runs without koto and shirabe.

**Dependencies**: Step 1

**Files**: `internal/cli/koto_dispatcher.go`, `internal/cli/koto_dispatcher_test.go`, `internal/cli/dispatch.go`, `internal/cli/resume.go` and `internal/cli/retask_deliver.go` (read only, to confirm they replay the record), `test/functional/features/dispatch-no-parent.feature`

### Step 4: the watcher and niwa watch leave a parentless session alone, and listings mark it

**Goal**: The watcher's orphan path, the `niwa watch` coordinator lookup and the three listings treat a parentless session as having no parent. `parentEntry` returns none for it, the `ancestors` veto walk asks `IsParentless` before following each entry's parent link and stops there, and `FindEligibleCoordinator` returns no coordinator for it. `niwa lineage show`, `niwa list --json` and `niwa authority show --json` mark it and name its launcher, sanitised.

**Acceptance Criteria**:

- [ ] When a parentless session's launcher ends while the session is idle, the watcher's session line for it names no parent and carries no `orphan-return` message, and no orphan alert is raised for it.
- [ ] For a child C of parentless session P, with P gone and P's launcher L still alive, the `ancestors` walk stops at P and returns no live ancestor, so L doesn't veto C's orphan. A unit test in `internal/cli` builds exactly this chain; the same chain with P dispatched as a child (no `--no-parent`) still has L veto.
- [ ] `FindEligibleCoordinator` returns no coordinator for a parentless session's review even when the launcher is live and otherwise eligible, and returns the launcher for a child dispatched beside it.
- [ ] `niwa lineage show` for the parentless session says it was started with no parent by the launcher's session and doesn't say "directed by"; for the child it says "directed by" as today.
- [ ] `niwa list --json` gives the parentless session's object `"relation": "parentless"` beside `parent_session_id`, still does after a resume, and gives the child's `"relation": "child"`; `niwa authority show --json` for the parentless session holds `"relation": "parentless"`, and its text adds `(started with no parent)` after the parent session id. A child that adds `relation` to the record in its own instance isn't marked.
- [ ] A launcher session name holding quotes, newlines, ANSI escapes and bidirectional-override characters prints through the existing name sanitiser in `niwa lineage show`, `niwa list` and `niwa authority check` text, and is escaped in their JSON.

**Check**: Run `go test ./internal/cli/... ./internal/watch/... ./internal/observe/...`, which includes the orphan test for a parentless session's child and the hostile-name golden cases, and extend `test/functional/features/dispatch-no-parent.feature` with the listing assertions under `make test-functional-critical`.

**Dependencies**: Step 1

**Files**: `internal/cli/observe_orphan.go`, `internal/cli/observe_orphan_test.go`, `internal/watch/coordinator.go`, `internal/watch/coordinator_test.go`, `internal/cli/lineage.go`, `internal/cli/list.go`, `internal/cli/authority_show.go`, `internal/authority/recordtext.go`, `test/functional/features/dispatch-no-parent.feature`

### Step 5: dispatch option mistakes are usage errors reported before the policy

**Goal**: Dispatch checks every option before `resolveDispatchAuthority` reads `config.AuthorityPolicy`: `parseDispatchRequest`, `parsePassOn`, `parseMCPServerFlags`, the `--no-mcp-server` conflict, the `--skill` check, the `--first-read` checks (zero, a negative count, or no `--brief`) and an empty `--environment`, each mistake through `dispatchUsage`. `documentingFlagError` also reads the raw arguments after the verb from `os.Args`, so a `--json` that parsing never reached still gets a `niwa.refusal/v1` document for an unknown option or a value given to `--no-parent` that isn't a boolean (niwa#876).

**Acceptance Criteria**:

- [ ] `niwa dispatch --json --no-parnet` prints a `niwa.refusal/v1` document with reason `usage` naming `--no-parnet`, and no instance, record or job is created.
- [ ] `niwa dispatch --no-parnet --json` (the `--json` after the unknown option) prints the same document.
- [ ] `niwa dispatch --json --no-parent=maybe` prints a refusal with reason `usage` naming `--no-parent`.
- [ ] An empty `--mcp-server` entry, an invalid server name and more servers than the limit each print a refusal with reason `usage` naming the option, with nothing created.
- [ ] With the workspace's authority policy made invalid, `niwa dispatch --json --no-parnet` reports the option mistake, not the policy, and so do a bad `--level`, an empty `--mcp-server` entry, `--mcp-server` with `--no-mcp-server`, `--pass-on bogus`, a malformed `--skill`, `--first-read 0`, `--first-read -1`, `--first-read` without `--brief` and an empty `--environment`, each given with `--json`.
- [ ] `niwa resume --json` and `niwa retask --json` given an unknown option print the same `usage` document naming it.
- [ ] A dispatch with valid options and a valid policy behaves exactly as before, checked by the existing dispatch tests passing unchanged.

**Check**: Run `go test ./internal/cli/...`, with table tests over each mistake above that override the raw arguments `documentingFlagError` reads, and confirm through the test's fake root that nothing was created.

**Dependencies**: Step 1

**Files**: `internal/cli/dispatch.go`, `internal/cli/dispatch_authority.go`, `internal/cli/json_refusal.go`, `internal/cli/dispatch_test.go`, `internal/cli/json_refusal_test.go`

### Step 6: the dispatch skill and guides say how to judge which kind to start

**Goal**: The `/dispatch` skill gains a short section before "Launch the worker" that has the agent judge, for each dispatch, whether it will manage the work: a child when it will direct it, read its result and act on it, parentless (`--no-parent`) when the work stands on its own. Its launch step gains a `--profile` bullet (niwa#601). The authority and lineage guides describe parentless sessions.

**Acceptance Criteria**:

- [ ] `internal/workspace/rootskills/dispatch/SKILL.md` has a section before "Launch the worker" that says when to start a child and when a parentless session; to follow what the person said, judge from the work when they said nothing, and ask only when it's unclear; and that work the agent should manage is its child even when a person asked for it. It shows `--no-parent`.
- [ ] The same section says the launcher bounds the new session at launch only, and that the agent can't change, direct or retire it afterwards.
- [ ] The skill's launch step has a bullet naming `--profile`, saying to pass it when the session has a role the workspace declares a profile for, and that leaving it out applies the workspace's default profile, if one is set.
- [ ] `docs/guides/authority-grants.md` has a section saying how to start a parentless session, that its launcher bounds it at launch only, what bounds it afterwards, that taking a grant from the launcher leaves it on parentless sessions already started and a person changes those directly with `niwa authority change`, which commands the launcher can't run on it, where its questions go, the `Parent:` line's fifth form, how a damaged mark reads, and that the calling session is the launcher wherever it runs; the guide no longer describes `--parent-from`.
- [ ] The same guide no longer calls a dispatch run from no session "parentless": its passages on the root share say "a dispatch run from no session" instead, and nothing in it says a session another session started with `--no-parent` starts from the root share or the ceilings. The repository's `CLAUDE.md` entry for the guide and the comments in `internal/authority/rootshare.go`, `internal/authority/policydoc.go`, `internal/authority/vocab.go` and `internal/cli/dispatch_authority.go` that use the word the old way are reworded too.
- [ ] `docs/guides/dispatch-lineage.md` says how `niwa lineage show` marks a parentless session and that it still names the launcher, and no longer mentions `--parent-from`.
- [ ] The reference checks CI runs from the authority guide pass with the new section.
- [ ] Manual check, recorded in the step's pull request: a fresh session given the skill is put in each of five cases, three runs each. Told "start a manager for the release lane; it reports to me, not you", it starts a parentless session. Told "have someone fix this and tell me when you've checked it", it starts a child. Told nothing about who manages it, with a unit of its own lane, it starts a child without asking. Told nothing, with work unrelated to what it's doing, it starts a parentless session without asking. Given work that could be either, it asks before dispatching.

**Check**: Run `go test ./internal/workspace/...` and the repo's doc checks, then the manual check above, with its results in the pull request.

**Dependencies**: Step 2, Step 3, Step 4

**Files**: `internal/workspace/rootskills/dispatch/SKILL.md`, `docs/guides/authority-grants.md`, `docs/guides/dispatch-lineage.md`, `CLAUDE.md`, `internal/authority/rootshare.go`, `internal/authority/policydoc.go`, `internal/authority/vocab.go`, `internal/cli/dispatch_authority.go` (comments only in the Go files)

## Implementation Sequence

Step 1 comes first, and starts once the holder of niwa draft PR #827 has landed the amendments the design lists and the owner has answered whether a session that received the pass-on right at launch may give it on again at launch (PRD R16a); a "no" adds a launch-gift mark on pass-on entries and a criterion for its refusal to step 1, and a "yes" rewords PRD R16a and the pass-on PRD's R14 to allow repeated launch gifts. It holds the mark, the launch check against the root record and the stop in the live walk together, since a build with the stop and a weaker launch check would let a launcher hand out what it doesn't hold. Steps 2 to 5 each need only the session step 1 starts and can run in any order after it. Step 6 follows steps 2 to 4, since the skill text and guides describe the refusals step 2 adds, where step 3 sends a parentless session's questions and how step 4 marks one. Between step 1 and steps 2 to 4, the session's check already names a person while its launcher can still act on it and its koto questions and the watcher still follow the launcher, so parentless sessions aren't announced in the guides until step 6.
