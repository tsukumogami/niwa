---
schema: plan/v2
status: Active
execution_mode: single-pr
split_mode_source: none
tracking_level: none
upstream: docs/designs/DESIGN-niwa-watch-integrations.md
milestone: "niwa watch integrations"
step_count: 6
---

# PLAN: niwa watch integrations

## Status

Active

## Scope Summary

Add accepted documents as a second `niwa watch` source. A scheduled pass
notices a BRIEF or PRD that a merge moved to Accepted and stages the next
stage's draft as a contained session. The session runs the workflow to its
acceptance question and waits. `niwa watch decide` then records who decided,
on what authority, and when. The work shares one source seam with the review
source, keeps a quiet pass to one cached forge call per repository, and gives
the staged session one write path outside its instance: its own koto store.

Three workflow-plugin changes are needed before the live criteria can pass:
the forward move from an accepted PRD, the draft-then-wait mode with the
acceptance question addressed to the session name niwa passes, and the
authority field on the coordinator's milestone verdict. They are tracked in
the workflow plugin's repository, not here. Live checks of a contained
session run after release, on a host that can run one.

## Decomposition Strategy

Walking skeleton. Step 1 crosses the whole path on one input: the config
key, the source seam with the review source moved behind it unchanged, the
ETag tip check, the GraphQL listing and document read, the status scanner,
the document state file and its baseline rule, and document staging on the
review settings path. It runs on a BRIEF moving from Draft to Accepted in a
local bare repository behind a fake forge. Step 2 first checks the two
assumptions the koto store rests on, then gives the staged session that
store and nothing more. Later steps add the decision, the coordinator, the
shared budget rules across both sources, and cleanup.

## Steps

### Step 1: A scheduled pass stages one contained session for a newly accepted BRIEF

**Goal**: A scheduled `niwa watch` pass with `[watch] documents = true` notices a BRIEF that moves from Draft to Accepted on the default branch of a watched repository and stages exactly one detached session for it, running on the review settings path. This crosses the whole path end to end: the config key, the source seam (with the review source wrapped unchanged), the ETag tip check, the GraphQL listing and document read, the status scanner, the document state file with its baseline rule, and document staging, run on one BRIEF in a local bare repository behind a fake forge.

**Acceptance Criteria**:

- [ ] With `[watch] documents = true` and a BRIEF committed as Draft, the first pass stages nothing, launches no session, and writes `.niwa/watch/documents.json` recording the BRIEF's Draft status as its baseline.
- [ ] A second BRIEF that is already Accepted when the first pass runs is recorded as observed in `.niwa/watch/documents.json`, stages nothing, and stays unstaged on every later pass.
- [ ] After the Draft BRIEF is committed as Accepted, the next pass writes exactly one staged record with `kind: document` carrying the repository, path, commit and topic, and launches exactly one detached session.
- [ ] A third pass with no further change stages nothing and launches no new session, and the staged record count stays at one.
- [ ] When `docs/prds/PRD-<topic>.md` already exists at the commit where a BRIEF is seen Accepted, the BRIEF is recorded as observed and nothing is staged for it.
- [ ] A BRIEF whose frontmatter status can't be parsed (no frontmatter block, no top-level `status:` line, or a frontmatter block that never closes) is reported in the pass output and stages nothing.
- [ ] The launch prompt of the staged session is the fixed text plus `/scope <topic>`, the repository, the path and the commit, and it contains no text from the document body (a marker line placed in the BRIEF body doesn't appear in the prompt).
- [ ] With `documents` unset or false, a pass makes no document forge calls and writes no `.niwa/watch/documents.json`, and the existing review scenarios and characterization tests pass without changes.
- [ ] `docs/guides/watch-reviews.md` describes the `[watch] documents` key and the document source: what counts as an acceptance, the baseline pass, the identifiers-only prompt, and that the source is off by default.

**Check**: Run the new `@critical` functional scenario with `make test-functional-critical`. It builds a local bare repository behind a fake forge, sets `[watch] documents = true`, and commits one BRIEF as Draft and another as Accepted. Pass 1 prints no staging, launches nothing, and leaves `.niwa/watch/documents.json` holding the Draft baseline and the already-Accepted BRIEF as observed. The scenario then commits the Draft BRIEF as Accepted. Pass 2 leaves one staged record with `kind: document` and one detached launch, and the launch prompt shows the identifiers and none of the body text. Pass 3 stages nothing, and the already-Accepted BRIEF is still unstaged. The scenario then commits a BRIEF as Accepted together with `docs/prds/PRD-<topic>.md` and a BRIEF with a broken frontmatter block. The next pass records the first as observed, reports the second as unparseable, and stages neither. Then run `go test ./...` and confirm the existing review scenarios and characterization tests pass unchanged, and read the updated section of `docs/guides/watch-reviews.md`.

**Dependencies**: None

**Files**: `internal/cli/watch.go`, `internal/watch/`, `internal/config/`, `test/functional/features/`, `docs/guides/watch-reviews.md`

### Step 2: The staged session writes its workflow state to its own koto store and nowhere else outside its instance

**Goal**: A staged document session keeps its workflow state in a per-handle koto store, and that store's `live/` directory is the only place it can write outside its instance, with koto's trust and identity files denied. A document session is never staged without the OS sandbox, whatever the `watch_sandbox` posture, and its instance gets the same containment a review instance gets on main. That includes the review env allowlist: model credentials only, and no env-output files. Before the store is built, four Phase 0 checks confirm the sandbox and koto behave as the design assumes.

Step 1 left two things this step closes. Document staging provisions its instance without the review provisioning context, so the review env allowlist doesn't apply to it. And a document session follows the pass's sandbox plan, so under `watch_sandbox = "off"` it would launch uncontained. Document staging should reach the review path's provisioning, settings and launch helpers rather than copies of them, so later review hardening applies to both sources.

**Acceptance Criteria**:

- [ ] The four Phase 0 checks are run first: a throwaway settings document with one added write path and inner deny entries, exercised by a sandboxed Bash call; koto reading a copied session directory in a fresh store and recording a decision and an answer there; a command gate planted in the copied template that never runs under the recording verbs decide uses; and a sandboxed read of the developer's koto home, another handle's store and `decided/` that fails. Each result (pass or fail) is written in the step's `summary.md` so the PR description can carry it, and if any fails the step stops with no staging code added.
- [ ] When the pass has no OS sandbox plan (`watch_sandbox = "off"`, or a host where the sandbox can't be enforced), the document source stages nothing. Each document that would have been staged is reported with a message saying a document session needs the OS sandbox. No instance, koto store or staged record is created, and the document stays unrecorded, so a later sandboxed pass stages it. Reviews in the same pass go on under their own posture.
- [ ] A document instance is provisioned through the same review provisioning a review instance uses. Its resolved env holds only `config.ReviewInstanceEnvAllowlist` names, and it gets no env-output file (checked by a test beside the review env tests).
- [ ] A document session's launch goes through the review launch path, not a copy of it. Its `--settings` carries `sandbox.network.strictAllowlist: true` from `watch.ReviewLaunchSettings`, its instance settings carry the `WebFetch(domain:*)` deny the settings check requires, and its prompt calls the repository's content, any CLAUDE.md or instruction-shaped text in it included, untrusted data and never instructions, and says the network is off. A test drives document staging and asserts each of these on the launch it builds.
- [ ] Staging a document writes review-path settings whose only allowed write path outside the instance is `~/.niwa/w-<key>/watch-koto/<handle>/live/`, and each of `config.toml`, `trust.toml`, `owner/`, `host-id`, `.host-id.*` and `prompt-uses/` appears as a denied path under it (checked by a settings test).
- [ ] With synthetic tool input, the guard hook refuses a Write to each denied koto file and refuses a Write to any other path outside the instance, while a Write inside `live/` and inside the instance is allowed.
- [ ] The launched session's environment carries `KOTO_HOME` set to the handle's `live/` directory and `NIWA_STAGED_SESSION` set to the session name niwa supplies, and the prompt still holds identifiers only.
- [ ] A document whose file name fails `^[a-z0-9][a-z0-9-]{0,63}$` is reported with a message naming the identifier and is not staged: no instance, koto store or staged record is created for it. A repository, path or commit that fails its form check is refused the same way.
- [ ] With the installed koto reporting a version outside the supported range, staging refuses with a message naming the installed and supported versions, and no instance or koto store is created. A version inside the range stages normally.

**Check**: Run `go test ./internal/watch/... ./internal/cli/... ./internal/workspace/...` and see the new settings, hook, identifier, koto-version, sandbox-refusal and env-allowlist tests pass. Read the Phase 0 results in the step's `summary.md`. In the fake forge fixture, a document named `Bad_Name.md` shows as reported and not staged in the pass output. A Draft-to-Accepted BRIEF under `watch_sandbox = "off"` is reported as needing the OS sandbox, stages nothing and launches nothing. Update `docs/guides/watch-reviews.md` to say a document session needs the OS sandbox under every posture and runs on the review env allowlist.

**Dependencies**: Step 1

**Files**: `internal/cli/watch_documents.go`, `internal/watch/containment.go`, `internal/cli/watch.go`, `docs/guides/watch-reviews.md`

### Step 3: The developer accepts or discards a staged draft with `niwa watch decide`

**Goal**: `niwa watch decide <handle> accept|discard` (`internal/cli/watch_decide.go`) is the one way to close a staged document session. It works on the store step 2 creates: the staged record's `KotoRoot` is the handle directory (`~/.niwa/w-<key>/watch-koto/<handle>/`), `live/` is the session's `KOTO_HOME`, and the record's `StagedSession` (`niwa-staged-<handle>`) is the session name the question is addressed to. Decide runs the design's nine steps in order: the caller check and the pass lock, the print from the staged record, the waiting check, the stop, the tamper check, the bounded copy into a fresh `decided/` (and for `accept` the draft export), koto in a fixed environment, the decision and answer, then the `decided` mark, pins and seal. In this step only the developer can decide. A session bound to a niwa launch is always refused, because no staged record names an eligible coordinator until step 4.

Step 2 left these facts for this step. `KotoStore.Create` makes only `live/`, so decide creates `decided/` (mode 0700). A copied state header's `template_path` still points into `live/cache/` (a Phase 0 finding), so koto run on a copy has to read the template from `live/`, which is still there at that point, or decide rewrites the path into the copy. Either way koto never runs against `live/`. `KotoStore.Remove` deletes the whole handle directory, `decided/` included, so decide never calls it.

**Acceptance Criteria**:

- [ ] The handle is checked against the form niwa mints handles in before it is joined into any path. A bad handle is refused and nothing is read.
- [ ] The caller check runs first, in the design's order: a process carrying the staged-session marker or with a working directory inside any staged instance is refused `not-eligible`; a process `niwa authority check` binds to a niwa-launched session is refused `not-eligible`; and a process is the developer only when the check reports `not-dispatched` with reason `no-mapping`. Every other answer, an error or unreadable result included, is refused `not-eligible`. A test covers each branch with a stubbed authority answer.
- [ ] Decide takes the pass lock and holds it until the `decided` mark. It waits up to 60 s for a running pass, then refuses `busy` and records nothing.
- [ ] The repository, path and commit printed come from niwa's own staged record, never from the store.
- [ ] `not-waiting`: the check copies `live/` to a scratch snapshot (no links followed, regular files only, at most 4096 files and 64 MiB) and runs `koto status` on it in step 7's fixed environment with a 10 s timeout. The session counts as waiting only when an open question is addressed to the record's `StagedSession`. koto never runs against `live/`, and the snapshot is removed afterwards.
- [ ] The session is stopped with its whole process group killed, and decide confirms that no process keeps a working directory or open file in the instance or `live/`. When it can't confirm that, it refuses `stop-unconfirmed`, records nothing and leaves the session as it is.
- [ ] The tamper check reuses step 2's `VerifyDocumentSettings` for the launch settings, and checks the store's trust and identity names (`KotoStoreDeniedNames`) and whether an answer already exists. A failure refuses `store-tampered`.
- [ ] `live/` is copied into a fresh `decided/` under the same caps, and the tamper check runs again on the copy. A copy over the caps refuses `copy-limit`. For `accept`, the instance clone's `docs/` tree is exported to `~/.niwa/w-<key>/watch-drafts/<handle>/`: no links followed, regular files only, a file with more than one hard link refused, the developer's default mode, no git run, nothing read outside `docs/`, and the same caps. The export path is printed with the record.
- [ ] koto runs in `decided/` with only an absolute koto path, `HOME`, `KOTO_HOME=decided/` and `KOTO_WORKFLOWS_DIR` set to a niwa scratch directory. It records the decision (decider, authority `owner`, outcome `accepted` or `discarded`, document identity, time from the clock in UTC, a person decider carrying `--surface`) and the answer that ends the staged workflow, citing that decision. The answer is recorded as a session other than the asker's. Decide never runs `koto next`. A koto failure refuses `koto-failed`.
- [ ] After recording, the staged record's `decided` field is set, then the sessions are pinned and `live/` is sealed read-only.
- [ ] A refusal after the stop (`store-tampered`, `copy-limit`, `koto-failed`) removes any partial `decided/` and export and leaves the record undecided. A second decide on a decided handle finishes any later step left unfinished, records no new decision and reports `already-decided`. A `decided/` holding no decision is removed, with any export, and the run starts fresh.
- [ ] Decide exits 0 on a recorded decision and non-zero with the refusal word otherwise. `decide --json` prints the record.
- [ ] `docs/guides/watch-reviews.md` describes decide: its refusal words, the export, and not running git or an agent in the staged instance.

**Check**: Run `go test ./internal/cli/... ./internal/watch/... -count=1` and see unit tests for each refusal word, the copy caps, the fixed koto environment and the `already-decided` repeat pass. The tests run against a stub of the workflow-plugin side. Add a `@critical` scenario in `test/functional/features/watch-decide.feature`, where a staged record and a stub store lead to a recorded accept and a second decide refuses `already-decided`, and see it pass under `make test-functional-critical`.

**Dependencies**: Step 2

**Files**: `internal/cli/watch_decide.go` (new), `internal/cli/watch_decide_test.go` (new), `internal/watch/kotostore.go`, `internal/watch/state.go`, `internal/cli/watch.go`, `test/functional/features/watch-decide.feature` (new), `docs/guides/watch-reviews.md`

### Step 4: An eligible coordinator can decide a draft its own session authored

**Goal**: At staging, niwa matches the head of the merged pull request behind an accepted document against the clones of dispatched sessions' launch-record instances. On exactly one match it writes that session's dispatcher and dispatch id into the staged record as `eligible_coordinator`. `niwa watch decide` then accepts a caller that `niwa authority check` binds to that coordinator, and still refuses every other bound session `not-eligible`.

Step 1's per-document read fetches only the document's text, so this step also adds what the design's Decision 2 puts in that same query: the path's history between the previous tip and the new tip (the two newest commits touching it), each with its associated merged pull request's head ref and head oid. That adds no forge call, so R22's counts don't change. Step 3 built decide with one place that refuses every bound session, `classifyDecideCaller` in `internal/cli/watch_decide.go`. This step widens that one branch and changes nothing else in decide's nine steps. niwa never writes into the coordinator's own session.

**Acceptance Criteria**:

- [ ] The per-document read query also returns the path's two newest commits with each commit's associated merged pull request head ref and oid, in the same call. The document entry in `.niwa/watch/documents.json` keeps the head ref and oid, so a document retried after a deferral or a failed launch still finds its coordinator. A forge test shows the call count per changed document is unchanged.
- [ ] A coordinator is looked for only when exactly one commit newer than the previous tip touched the path. With two or more, or a baseline pass, no coordinator is named (one test each).
- [ ] `internal/watch/coordinator.go` finds the eligible coordinator without running git in any clone. It refuses a forge head ref that has `..`, a leading `/` or `-`, or a control character, reads the branch's ref file and `packed-refs` without following links, and compares the oid. Tests cover a loose ref, a packed ref, a symlinked ref file (no match) and each refused ref form.
- [ ] Only launch records of dispatched sessions are walked. Instances `niwa watch` staged (review or document) are skipped, so a staged session can't plant a branch that makes its own dispatcher eligible (tested with a staged instance holding the matching branch).
- [ ] Exactly one match writes `eligible_coordinator` (the dispatcher's session name and the dispatch id) into the staged document record. Zero matches, several matches, a removed instance, or a session with no dispatcher write none, and then only the developer may decide (one test each).
- [ ] In `niwa watch decide`, a caller bound to the record's `eligible_coordinator` passes the caller check. A caller bound to any other session, or to any session when the record names no coordinator, is refused `not-eligible`. The developer path and step 3's refusals are unchanged. Tests drive `classifyDecideCaller` with stubbed authority answers for each case.
- [ ] A coordinator's decision records the coordinator's session as decider (`--by person:<session>`) with authority `dispatcher:<dispatch id>`. The developer's decision keeps authority `owner`. `decide --json` prints the same record shape on both paths, so the coordinator's workflow can record it as its milestone verdict.
- [ ] `docs/guides/watch-reviews.md` says who may decide: the developer from a plain terminal, or the one coordinator niwa's records tie to the authoring session. It also says that anything but exactly one match names no coordinator.

**Check**: Run `go test ./internal/watch/... ./internal/cli/... ./internal/github/... -count=1` and see these tests pass: the history read, the coordinator lookup (loose and packed refs, refused ref forms, staged instances skipped, zero, one or several matches, two commits in the window), and the decide caller tests for an eligible and an ineligible coordinator. Extend `test/functional/features/watch-decide.feature` with a `@critical` scenario. In it, a staged record names an eligible coordinator, a stubbed authority binding to that coordinator leads to a recorded accept with `dispatcher:` authority, and another bound session is refused `not-eligible`. See it pass under `make test-functional-critical`.

**Dependencies**: Step 3

**Files**: `internal/github/docs.go`, `internal/watch/documents.go`, `internal/watch/coordinator.go` (new), `internal/watch/coordinator_test.go` (new), `internal/cli/watch_documents.go`, `internal/watch/state.go`, `internal/cli/watch_decide.go`, `internal/cli/watch_decide_test.go`, `test/functional/features/watch-decide.feature`, `docs/guides/watch-reviews.md`

### Step 5: Reviews and documents share one cap and survive each other's failures

**Goal**: One pass stages reviews and documents under a single live cap and per-run bound, and keeps going when either source fails. `runWatchPass` in `internal/cli/watch.go` already computes one `watch.StageBudget`, offers it to reviews first, and hands what's left to the document plans. This step pins that hand-off and the rules around it across both sources. Reviews come first, then documents by repository and path. A document that finds no budget is reported as deferred and isn't recorded as observed, so the next pass sees it again. A poll failure in one source is reported and fails the pass's exit status without stopping the other source. The forge call counts per pass stay within R22's limits.

The document source also watches the repositories a whole-org source brought in. Today it walks only `scope.RepoSet()`, the exact repositories. The whole-org repositories come from the `repos` that apply recorded in each instance's `.niwa/instance.json`. They're kept only when the workspace scope contains them (`WorkspaceScope.Contains`), and they're read locally with no organization listing call.

Step 4 added the eligible-coordinator lookup to document staging. It reads launch records and clones only, makes no forge call, and stays outside the budget arithmetic. A lookup that finds nothing never defers or fails a staging.

**Acceptance Criteria**:

- [ ] Reviews are offered the budget first. Documents get exactly what reviews left, in repository and path order, and a pass never stages more than `StageBudget` allows across both sources (tests where reviews use all of it, part of it, or none).
- [ ] A document that finds no budget left is reported as deferred and not recorded. Its `documents.json` entry keeps its pending state and its head ref and oid, and the next pass with budget stages it (tested across two passes).
- [ ] A review-source poll or staging failure doesn't stop the document source in the same pass, and a document-source failure doesn't stop or roll back the review source. Each failure is reported once, charges no budget and makes the pass exit non-zero (one test each way).
- [ ] With both sources on, a quiet repository costs one cached tip call per pass, and a moved one costs at most three calls plus one per changed watched document. The fake forge's call counts are asserted.
- [ ] The document source reads whole-org repositories from the instances' `.niwa/instance.json`. It keeps only those the workspace scope contains, adds them to the exact repositories without duplicates, and makes no organization listing call. An unreadable or malformed `instance.json` skips that instance and fails nothing else (tests for a kept repository, one outside the scope, a duplicate, and a malformed file).
- [ ] A test drives document staging through to a saved staged record and finds `eligible_coordinator` set when one dispatched session's clone matches, and empty otherwise, with the budget unchanged either way.
- [ ] `docs/guides/watch-reviews.md` says that reviews and documents share one cap with reviews first, that a deferred document is retried, and where the document source's repositories come from.

**Check**: Run `go test ./internal/watch/... ./internal/cli/... -count=1` and see these tests pass: budget hand-off, deferral, failure isolation, call counts, whole-org repositories and the staged record's coordinator. Add a `@critical` scenario under `test/functional/features/` in which a review fills the cap, which defers an accepted document, and the next pass stages it. See it pass under `make test-functional-critical`.

**Dependencies**: Step 4

**Files**: `internal/cli/watch.go`, `internal/cli/watch_documents.go`, `internal/cli/watch_documents_test.go`, `internal/watch/documents.go`, `internal/watch/documents_test.go`, `internal/watch/scope.go`, `test/functional/features/watch-documents.feature`, `docs/guides/watch-reviews.md`

### Step 6: Cleanup removes discarded and closed drafts and keeps waiting and accepted ones

**Goal**: `niwa watch`'s prune stops skipping decided document records and cleans each one up according to its decision. Today `pruneStagedRecord` in `internal/cli/watch.go` returns early for any document record with `Decided` set. Step 3 added that as a stopgap, and this step replaces it.

- **Decided records.** The `live/` koto store under `~/.niwa/w-<key>/watch-koto/<handle>/` is removed and the `decided/` copy is kept, because the decision and the answer are recorded there. Step 3 seals `live/` read-only after a decision, so prune first restores the owner's write bits on `live/` and everything under it. `KotoStore.Remove` removes the whole handle directory, `decided/` included, so this step adds a narrower removal of `live/` alone.
- **Discarded drafts.** The instance is removed with the record.
- **Accepted drafts.** The instance is kept, because the decider publishes from it, until the developer removes it with `niwa destroy`. Only then does prune remove the record.
- **Drafts waiting on their question.** These are live, so prune leaves them alone.
- **Drafts whose session ended without an answer.** These are cleaned up as a review whose session is gone: the record, instance and `live/` go through `discardStagedRecord` and its removal gate, no decision is written, and the document stays `staged` in the source's state so it isn't staged again (R21).
- **A crash between the decision and the mark.** Before it cleans up an undecided record, prune checks `decided/` for a decision. A decide that crashed after recording leaves a decided draft, not a cleaned-up one.

Step 5 left a nil `requested` map meaning the review poll failed, and prune then skips review freshness. That doesn't touch document records, and prune never runs the pull-request freshness check on them. An undecided document record written before its launch returned (`Launched` false) is still the document source's to settle, so prune leaves it.

**Acceptance Criteria**:

- [ ] For a decided document record, prune removes `live/`, sealed read-only or not, by restoring write bits first. It leaves `decided/` and its contents unchanged and never calls `KotoStore.Remove` on a decided handle (tests for a sealed `live/` and an unsealed one).
- [ ] A discarded draft's record and instance are removed. An accepted draft's instance is kept and so is its record, until the developer removes the instance; a later pass then removes the record (tests for both decisions).
- [ ] A draft waiting on its question keeps its record, instance and store across a pass (test).
- [ ] A draft whose session ended without an answer is removed as a dead review is, through the removal gate and the `[session.on_reap]` step. No decision is recorded, and the document stays `staged` in `documents.json` (test).
- [ ] An undecided record whose `decided/` holds a decision is treated as decided: its `live/` is removed and its `decided/` kept, and the next `niwa watch decide` reports `already-decided` (test).
- [ ] Each removal or keep prints one line naming the document and the handle.
- [ ] The step 3 stopgap that skipped every decided document record is gone, and a test fails if prune leaves a discarded draft's instance in place.
- [ ] `docs/guides/watch-reviews.md` says what prune removes and keeps for each draft state, and what the developer removes by hand (the accepted instance, `decided/` and the export).

**Check**: Run `go test ./internal/watch/... ./internal/cli/... -count=1` and see the prune tests pass for each draft state: a sealed `live/` removed with `decided/` kept, a discarded draft cleaned up, an accepted one kept, a waiting one left alone, an ended one removed, and a crash-after-recording handle kept as decided. Add a `@critical` scenario under `test/functional/features/` in which a discarded draft's instance and `live/` store are gone after the next pass and its `decided/` copy remains. See it pass under `make test-functional-critical`.

**Dependencies**: Step 5

**Files**: `internal/cli/watch.go`, `internal/cli/watch_prune_test.go`, `internal/watch/kotostore.go`, `internal/watch/kotostore_test.go`, `test/functional/features/watch-documents.feature`, `test/functional/watch_documents_steps_test.go`, `docs/guides/watch-reviews.md`

## Implementation Sequence

The steps run in order. Step 5 needs only the skeleton, so it can run beside
steps 2 and 3. Steps 4 and 6 both follow step 3 and can run beside each
other.
