---
schema: plan/v2
status: Active
execution_mode: single-pr
split_mode_source: none
tracking_level: none
upstream: docs/designs/DESIGN-release-by-proof.md
milestone: "release-by-proof"
step_count: 8
---

# PLAN: release-by-proof

## Status

Active

## Scope Summary

Lets a person release one unpushed item, named by repository and branch or
detached worktree, on a merged GitHub pull request, so both removal engines
let it go, and records every such removal in niwa's host store.

## Decomposition Strategy

Walking skeleton. Step 1 runs one squash-merged branch, whose remote branch
was deleted, through the whole path: `niwa release add` checks the pull
request against a fake forge and writes the release, the unpushed-work scan
matches it, `niwa cleanup` removes the instance after writing the removal
record, and `niwa release log` reads it back. Each later step adds one
behaviour on top: the reap and retire, the refusals, the unchecked route,
list and withdraw, the protections against a session, the remaining item
kinds and removal paths, and the program-facing documents.

## Steps

### Step 1: A released squash-merged branch lets cleanup remove its instance, and the removal is logged

**Goal**: Cross the command line, the GitHub proof check, the release store in niwa's host store, the unpushed-work scan's per-ref match and the removal record, on one instance holding a branch that was squash-merged and whose remote branch was deleted.

**Acceptance Criteria**:

- [ ] Before any release, `niwa cleanup` refuses the instance and names the branch as pushed but not matched by content, pointing at `niwa release add`.
- [ ] `niwa release add <instance> --repo <repo> --branch <branch> --pr <n>` exits 0 when the fake forge reports the pull request merged into the default branch with the branch tip an ancestor of its last head, and the fake forge's request log shows the pull request read and both compare calls.
- [ ] The same command against a fake forge reporting the pull request unmerged exits non-zero with `release-not-merged`, and `niwa cleanup` still refuses naming the branch.
- [ ] After the release, `niwa cleanup` removes the instance and its output lists the branch under `released`.
- [ ] `niwa release log` prints one record naming the instance, repository, branch, commit, pull request and `checked`.
- [ ] A branch in the same instance that wasn't released still makes `niwa cleanup` refuse, naming that branch.

This step needs only `release-not-merged` among the contradiction words; step 3 adds the rest. Its removal record write already keeps the instance when the write fails; step 7 adds the `removal-record-unwritten` word and the other removal paths.

**Check**: Run the new functional scenario (`make test-functional` filtered to the release feature): a local bare repository behind a github.com clone URL and a fake forge through `NIWA_GITHUB_API_URL` take the instance from refused, to released, to removed, and `niwa release log` shows the record; the unmerged variant stays refused.

**Dependencies**: None

**Files**: `internal/release/`, `internal/hostdir/`, `internal/remoteurl/`, `internal/github/pulls.go`, `internal/cli/release.go`, `internal/workspace/scan.go`, `internal/workspace/durable.go`, `internal/workspace/destroy.go`, `internal/cli/cleanup.go`, `internal/clidoc/`, `test/functional/features/release.feature`

### Step 2: The reap and retire honour a release and word an unmatched pushed branch

**Goal**: A unit the reap or `niwa retire` would keep only for a released branch is removed, with its removal record written after the last pre-removal check and before the worktree walk, and an unreleased pushed branch is described the way cleanup describes it. A release records where niwa places its caller.

**Acceptance Criteria**:

- [ ] `niwa retire` on an instance holding the squash-merged branch keeps it and prints that the branch is pushed but not matched by content, naming `niwa release add`.
- [ ] After `niwa release add` for that branch, `niwa retire` removes the instance and `niwa release log` shows a record for it naming the commit and the pull request.
- [ ] A branch with no upstream still reads "isn't pushed" in the retire output.
- [ ] Moving the released branch to a new commit makes `niwa retire` keep the instance again.
- [ ] When a reap or retire step after the record write fails and the instance stays, the removal record written for it is removed, so `niwa release log` shows no removal that didn't happen.
- [ ] `released_by` on a new release takes its kind, session and evidence from `callerplace.Place` (the attribution package on main), and is never left out; a caller niwa can't place reads `unknown`.

**Check**: Run the internal/removal unit tests for the squash-merged shape and the internal/release tests, then the functional retire scenario: kept with the new wording, released, removed, logged; then a moved branch kept again; then a forced failure after the record write leaving no record.

**Dependencies**: Step 1

**Files**: `internal/removal/held.go`, `internal/removal/branch_held.go`, `internal/removal/git.go`, `internal/removal/rule.go`, `internal/cli/pass_act.go`, `internal/cli/retire.go`, `internal/cli/release.go`, `internal/release/release.go`, `internal/release/removals.go`, `test/functional/features/release.feature`, `docs/designs/DESIGN-release-by-proof.md`, `docs/prds/PRD-release-by-proof.md`

### Step 3: A contradicted proof is refused with its reason word

**Goal**: `niwa release add` refuses a proof the forge contradicts with the word for that contradiction, records nothing, and gives no route past it. `release.Verify` already returns the four contradictions and `release add` already refuses on them ahead of the uncheckable causes; this step pins each word end to end through the command and the fake forge, and makes sure the uncheckable path step 4 opens can never be reached from a contradiction.

**Acceptance Criteria**:

- [ ] `niwa release add` naming a pull request that isn't merged exits non-zero with `release-not-merged`, and `niwa release log` and the instance's release set are unchanged.
- [ ] A merged pull request whose base is not the base repository's default branch is refused with `release-wrong-base`.
- [ ] A merged pull request into a repository that is neither the clone URL's repository nor its fork parent is refused with `release-other-repository`.
- [ ] A merged pull request whose head doesn't descend from the branch's commit, or whose base already holds the commit, is refused with `release-commit-not-in-pr`; so is a compare call the forge answers with 404 or 422 (a commit the forge doesn't know).
- [ ] Each refusal's text names the pull request and says nothing was recorded; a release that was already in place for the item stays as it was.
- [ ] The retire log scenario's record names the commit hash as well as the instance, branch and pull request.
- [ ] In `release add`, the contradiction check comes before any uncheckable or acknowledged path, so the `--unchecked` flag step 4 adds can't turn a contradiction into a release (a comment at that branch says so, and step 4's tests rely on it).

**Check**: Run the internal/release Verify tests and new internal/cli release add tests that drive each contradiction through a stub forge (no record, no release written, prior release kept), then functional `release.feature` scenarios against the fake forge for not merged, wrong base and commit not in the pull request (including a compare answered 422), each refused with its word and leaving `niwa release log` empty. The retire log scenario from step 2 also asserts the removed commit's hash.

**Dependencies**: Step 2

**Files**: `internal/release/verify.go`, `internal/release/release_test.go`, `internal/cli/release.go`, `internal/cli/release_test.go`, `test/functional/features/release.feature`, `test/functional/release_steps_test.go`

### Step 4: An uncheckable proof is refused unless acknowledged per item

**Goal**: When niwa can't check a proof (`not-github`, `access-denied`, `not-found`, `forge-error`), `niwa release add` refuses with `release-unchecked` naming the cause, records nothing, and says how to acknowledge it; with `--unchecked` it records the release as unchecked with its cause, for that one item. Step 3 made `releaseCheckAndPut` in `internal/cli/release.go` the one place the verdict is acted on, with the contradiction refusal first and a comment saying no uncheckable or acknowledged path may come ahead of it; the acknowledgement goes after that branch, so `--unchecked` can never turn a contradiction into a release. Before adding the flag, `releaseCheckAndPut` takes its inputs as one struct instead of its ten positional parameters.

**Acceptance Criteria**:

- [ ] Without `--unchecked`, each cause is refused with `release-unchecked`, the refusal names the cause and the pull request, says nothing was recorded and names `--unchecked`; no release is written and one already in place stays as it was.
- [ ] A clone URL or proof URL not on github.com gives `not-github` with no forge call made; a 401 or 403 gives `access-denied`; a 404 on the pull request or repository read gives `not-found`; any other non-2xx status, a timeout or a network error gives `forge-error`.
- [ ] With `--unchecked`, an uncheckable proof writes the release with `check` unchecked and its cause; the success line says unchecked and names the cause; `niwa release log` and the cleanup JSON print it as unchecked with the cause after a removal lets it go.
- [ ] `--unchecked` with any of the four contradictions (`release-not-merged`, `release-wrong-base`, `release-other-repository`, `release-commit-not-in-pr`, including a compare answered 404 or 422) is still refused with that word and writes nothing.
- [ ] `--unchecked` with a proof the forge confirms records a checked release; the flag never downgrades a checked one.
- [ ] A test fails if the unchecked path is moved ahead of the contradiction refusal (swapping the two checks turns a test red).
- [ ] `--unchecked` applies to the one item named; it isn't remembered for any other item or a later call.

**Check**: Extend the stub-forge tests in `internal/cli/release_test.go` that drive `releaseCheckAndPut`: each cause refused without the flag (no write, prior release kept), each cause recorded unchecked with it, and every contradiction case of `TestReleaseAddRefusesEachContradiction` run again with the flag and still refused. Functional `release.feature` scenarios against the fake forge: a pull request the forge answers 404 (and one it answers 500) refused with `release-unchecked`, then accepted with `--unchecked`, cleanup removing the instance and `niwa release log` printing `unchecked (not-found)`; and `--unchecked` with an unmerged pull request still refused with `release-not-merged`.

**Dependencies**: Step 3

**Files**: `internal/cli/release.go`, `internal/cli/release_test.go`, `internal/release/verify.go`, `internal/release/release_test.go`, `test/functional/features/release.feature`, `test/functional/release_steps_test.go`

### Step 5: Releases can be listed, replaced and withdrawn, and stop applying when the item moves

**Goal**: `niwa release list <instance>` prints each release the instance holds (repository, branch, pinned commit, proof, `checked` or `unchecked (<cause>)`) and whether it still applies, comparing the pinned commit with the branch's tip read the same way `release add` reads it; a branch that moved or was deleted shows as not applying. `niwa release withdraw <instance> --repo <path> --branch <name>` removes that one release under the instance lock, whether or not it still applies, after which the branch is judged as before; withdrawing a release that doesn't exist is refused with `release-item-unknown`. A second `release add` for the same item replaces the first (`release.Put` already drops the earlier entry for the item). Step 4 made `releaseCheckAndPut` in `internal/cli/release.go` take a `releaseCheck` struct and put the verdict decision in `releaseVerdictAllows`; list and withdraw make no forge call and don't touch either. A release recorded unchecked with a bare-number proof (clone off github.com) stores the number, not a URL, so list prints the proof as stored. `release.Set` has no way to drop one item yet; `internal/release/store.go` gains one that rewrites the file through the same temp-file, fsync and rename path `Put` uses, removing the file when the last release goes.

**Acceptance Criteria**:

- [ ] `niwa release list <instance>` prints one line per release with repository, branch, commit, proof, checked or `unchecked (<cause>)`, and `applies` or `doesn't apply`; an instance with none prints a line saying so.
- [ ] After a release, a new commit on the branch makes `list` show it as not applying and `niwa cleanup` refuse naming the branch again; a second `release add` at the new commit replaces the first and `list` shows one release, applying.
- [ ] Deleting a released branch leaves its release listed as not applying, and `withdraw` removes it.
- [ ] `withdraw` removes one release and leaves the instance's other releases byte-for-byte as they were; after it `niwa cleanup` refuses for that branch again; a second `withdraw` of the same item is refused with `release-item-unknown` and writes nothing.
- [ ] `withdraw` takes the instance lock and makes no forge call; `list` makes no forge call.
- [ ] A release file the reader doesn't take as niwa's own (see `release.Load`) lists as no releases, and `withdraw` against it is refused with `release-item-unknown` without rewriting it.

**Check**: Unit tests in `internal/release/release_test.go` for the drop-one-item store call (other items kept, last item removes the file, a file not niwa's own left untouched) and in `internal/cli/release_test.go` for the list lines (applies, moved, deleted, unchecked with cause) and withdraw refusals. A functional `release.feature` scenario against the fake forge: release, move the branch on, `list` shows not applying and cleanup refuses; add again and `list` shows one applying release; delete the branch and `list` shows not applying; `withdraw` removes it; a second `withdraw` refused with `release-item-unknown`; the fake forge's log shows no request from list or withdraw.

**Dependencies**: Step 4

**Files**: `internal/cli/release.go`, `internal/cli/release_test.go`, `internal/release/store.go`, `internal/release/release_test.go`, `test/functional/features/release.feature`, `test/functional/release_steps_test.go`

### Step 6: A session can't release

**Goal**: Close the two routes a session has to create or drop a release: running `niwa release add` or `niwa release withdraw` itself, and writing the store under `~/.niwa/w-<key>/releases/` or `removals/` directly. `add` and `withdraw` (step 5 added `withdraw`; it goes through `releaseWithdraw` in `internal/cli/release.go`, which takes the instance lock) run the `insideInstance` guard from `internal/cli/guard.go` before the lock and refuse with `release-inside-instance` when `NIWA_DISPATCH_ID` or `NIWA_REAP_KEY` is set, the working directory is inside an instance, or an ancestor process's working directory is. For these two commands the guard fails closed: a process listing it can't read, or an instance list it can't enumerate, refuses instead of going on (`insideInstance` itself fails open today, so this needs a fail-closed variant or a flag, leaving `retire`'s behaviour unchanged). `list` and `log` read only and stay unguarded. The gate's built-in command rules (`internal/gate/commands.go`) gain `niwa release add` and `niwa release withdraw`, matched the way `niwa destroy` is, so a gated session is refused whatever its environment; the existing `~/.niwa` tree anchor in `internal/gate/protect.go` already covers both stores and gets tests pinning it. `add` asks an authorization hook (`type Authorizer func(ctx, Request) error`, `Request` carrying the item, commit, proof, the unchecked flag and `released_by`) before `Verify`; the default allows everyone, a refusal gives `release-not-authorized` and writes nothing.

**Acceptance Criteria**:

- [ ] `niwa release add` and `niwa release withdraw` with `NIWA_DISPATCH_ID` or `NIWA_REAP_KEY` set, or run from a working directory inside the instance, are refused with `release-inside-instance`, ask the forge nothing, and leave the release file byte-for-byte as it was.
- [ ] A process listing or instance list the guard can't read refuses `add` and `withdraw` with `release-inside-instance`; `niwa retire`'s guard still lets the command go on in the same case.
- [ ] `niwa release list` and `niwa release log` are not refused by the guard.
- [ ] The gate denies `niwa release add` and `niwa release withdraw` for a gated session, including the shapes it already matches for `niwa destroy`, and still allows `niwa release list` and `niwa release log`.
- [ ] Gate tests pin the verdict for `niwa release add ... --unchecked` (denied like the plain form) and for a session no dispatch started, which gets the same undispatched default `niwa destroy` gets.
- [ ] The gate denies a Write, Edit or Bash write to a path under `~/.niwa/w-<key>/releases/` and `removals/`, and `niwa gate explain` on such a path names the protection.
- [ ] An authorizer that refuses makes `add` fail with `release-not-authorized` before any forge call, writing no release; the default authorizer allows, so every earlier scenario still passes.

**Check**: Unit tests in `internal/cli/release_test.go` for the guard on `add` and `withdraw` (each trigger, the fail-closed cases with the process listing and instance enumeration stubbed to fail, no forge call, release file unchanged) and the authorizer refusal; in `internal/cli/guard_test.go` that `retire`'s guard still fails open; in `internal/gate` for the command rule (`add`, `withdraw` denied, `list`, `log` allowed) and the protected `releases/` and `removals/` paths. A functional `release.feature` scenario: `niwa release add` and `niwa release withdraw` run inside the dispatched worker's instance (working directory there, or `NIWA_DISPATCH_ID` set) are refused with `release-inside-instance` and `niwa release list` from the root still shows the release as it was. Earlier scenarios run `niwa release ...` "on the worker"; confirm that path runs from outside the instance with neither variable set, or those scenarios start failing under the guard.

**Dependencies**: Step 5

**Files**: `internal/cli/release.go`, `internal/cli/release_test.go`, `internal/cli/guard.go`, `internal/cli/guard_test.go`, `internal/release/release.go`, `internal/gate/commands.go`, `internal/gate/protect_test.go`, `internal/gate/` command rule tests, `test/functional/features/release.feature`, `test/functional/release_steps_test.go`

### Step 7: Detached HEADs, the gone-worktree destroy and a failed record write

**Goal**: A release can name a worktree's detached HEAD, every removal path that can lose released work honours releases and writes the removal record, and a record that can't be written keeps the instance with its own word. `niwa release add` gains `--detached <worktree-path>` (mutually exclusive with `--branch`): the path is relative to the instance and must name a worktree the repository lists, read through `removal.Env`'s hardened git; the release is a `release.KindDetached` item pinned to that HEAD and checked against the proof as a branch is. Step 6's guard and authorizer already run in front of add; the `--detached` form goes through the same `releaseGuard`, `releaseAuthorizer` and `releaseCheckAndPut`, and the gate's built-in `niwa release add` rule already matches it. `niwa release withdraw` takes `--detached` too, and `niwa release list` resolves a detached item's tip from its worktree's HEAD (step 5 left it listing as not applying). The removal rule and the unpushed-work scan honour a detached release (`checkHeld` and `scanDetachedOrphan` let go of a HEAD at the pinned commit). The gone-worktree destroy (`internal/cli/worktree_destroy_gone.go`, which calls `removal.Env.BranchHeld`) and `niwa destroy` (`internal/cli/destroy.go`, through `internal/workspace/destroy.go`) load the instance's releases, honour them and write the removal record right before deletion, as cleanup does through `workspace.WithRemovalRecord`. Every path whose record write fails (cleanup, reap, retire, destroy, gone-worktree destroy) keeps the instance and reports `removal-record-unwritten`. `niwa create` removes `releases/<name>.json` for the new instance; a failure only warns.

**Acceptance Criteria**:

- [ ] `niwa release add <instance> --repo <repo> --detached <worktree> --pr <n>` records a detached release pinned to the worktree's HEAD when the forge confirms it; `--detached` naming no listed worktree, or given with `--branch`, is refused with `release-item-unknown` or a usage error and writes nothing.
- [ ] After that release, `niwa cleanup` (and the reap) lets the detached HEAD go and its removal record names the item as `detached` with the worktree path; a HEAD moved to another commit keeps the instance again.
- [ ] `niwa release list` shows a detached release as applying while the worktree's HEAD is at the pinned commit, and `niwa release withdraw --detached` drops it.
- [ ] The gone-worktree destroy and `niwa destroy` let a released branch go, write the removal record before deleting, and `niwa release log` shows it; an unreleased squash-merged branch still keeps.
- [ ] A forced failure of the record write (the `removal-record` test-hook stage) keeps the instance on cleanup, retire, destroy and the gone-worktree destroy, each reporting `removal-record-unwritten`, with no record left behind.
- [ ] `niwa create` of an instance whose name had a leftover release file removes it, so the new instance lists no release; a removal failure warns and the create goes on.
- [ ] `release add --detached` and `release withdraw --detached` from inside the instance are refused with `release-inside-instance` as the branch forms are.
- [ ] The release guard's ancestor walk refuses `add` and `withdraw` when a parent process is missing from the listing, instead of stopping without a verdict; `retire`'s guard is unchanged.
- [ ] The gate's mention fallback in `internal/shellops/interp.go` covers `niwa release add` and `niwa release withdraw` as it covers the other denied niwa commands, with a test.

**Check**: Unit tests in `internal/cli/release_test.go` for `--detached` (stub forge, worktree resolution, refusal cases, guard), in `internal/removal` and `internal/workspace` for a released detached HEAD, and for the destroy paths' record write and its forced failure. Functional `release.feature` scenarios: a detached worktree released and removed by cleanup with the record logged; `niwa destroy` and the gone-worktree destroy honouring a release; a forced record-write failure keeping the instance with `removal-record-unwritten`; `niwa create` over a stale release file.

**Dependencies**: Step 6

**Files**: `internal/cli/release.go`, `internal/cli/release_test.go`, `internal/release/store.go`, `internal/release/removals.go`, `internal/removal/held.go`, `internal/removal/branch_held.go`, `internal/workspace/scan.go`, `internal/workspace/durable.go`, `internal/workspace/destroy.go`, `internal/cli/destroy.go`, `internal/cli/worktree_destroy_gone.go`, `internal/cli/cleanup.go`, `internal/cli/pass_act.go`, `internal/cli/retire.go`, `internal/cli/create.go`, `internal/cli/guard.go`, `internal/shellops/interp.go`, `internal/clidoc/`, `test/functional/features/release.feature`, `test/functional/release_steps_test.go`

### Step 8: Programs and people can read it all

**Goal**: Everything steps 1 to 7 added is readable by a program through `--json` and by a person through a guide. `internal/clidoc` gains the release reason words, so `--json` stops mapping them to `failed`: `release-not-merged`, `release-commit-not-in-pr`, `release-wrong-base`, `release-other-repository`, `release-proof-invalid`, `release-unchecked`, `release-item-unknown`, `release-not-authorized`, `release-inside-instance`, `release-unwritten` and `removal-record-unwritten` (each with the command that prints it). The `released` member (`clidoc.Released`, already emitted by `niwa cleanup` in `internal/cli/cleanup.go`) is documented with its `branch` and `detached` kinds, and carried by every removal command that lets a released item go (cleanup, the reap, retire, destroy, the gone-worktree destroy). `niwa release add`, `list`, `withdraw` and `log` gain `--json` with their own versioned `schema` kinds, registered in clidoc, refusing through `niwa.refusal/v1`. `docs/guides/program-results.md` lists the new kinds, the `released` member and the reason words, and `internal/clidoc/page_test.go` passes against it. A new `docs/guides/release-by-proof.md` explains releasing work by proof: the four `release` subcommands, `--branch` and `--detached`, what the forge has to confirm, `--unchecked`, when a release stops applying, the removal log, the guard and authorizer that keep a session from releasing, and the reason words. `docs/guides/ephemeral-session-instances.md` gains a deny-list bullet naming the two stores an agent must not write to: `~/.niwa/w-<key>/releases/` and `~/.niwa/w-<key>/removals/`. niwa's CLAUDE.md contributor-guide list gains the new guide.

**Acceptance Criteria**:

- [ ] Each release reason word and `removal-record-unwritten` is in clidoc's closed set; a forced `removal-record` failure under `niwa cleanup --json` prints a `niwa.refusal/v1` document whose reason is `removal-record-unwritten`, not `failed`.
- [ ] `niwa release add|list|withdraw|log --json` each print one JSON object with `schema` first; a refusal prints `niwa.refusal/v1` with the release reason word and the documented exit code.
- [ ] The `released` member appears with `kind: detached` and the worktree path for a released detached HEAD, and with `kind: branch` for a branch, on cleanup, reap, retire, destroy and the gone-worktree destroy `--json` output.
- [ ] `docs/guides/program-results.md` documents the new kinds, the `released` member and every new reason word, and `internal/clidoc/page_test.go` fails if one is removed from either side.
- [ ] A detached release lets go only the worktree it names: another worktree whose detached HEAD is at the same commit still keeps the instance (fix `releasedOf` in `internal/removal/held.go` and the scan's detached match to compare the worktree path as well as the commit), with a unit test and a line in the release scenario.
- [ ] `docs/guides/release-by-proof.md` exists and is listed in niwa's CLAUDE.md contributor guides.
- [ ] `docs/guides/ephemeral-session-instances.md` names the `releases/` and `removals/` stores in its deny list.

**Check**: Unit tests in `internal/clidoc` (page test, reasons) and `internal/cli` for the release `--json` documents and the `released` member on each removal path; a functional `program_results.feature` or `release.feature` scenario for `release list --json` and the `removal-record-unwritten` refusal document.

**Dependencies**: Step 7

**Files**: `internal/removal/held.go`, `internal/workspace/scan.go`, `internal/clidoc/reasons.go`, `internal/clidoc/clidoc.go`, `internal/clidoc/page_test.go`, `internal/cli/release.go`, `internal/cli/release_test.go`, `internal/cli/cleanup.go`, `internal/cli/pass_act.go`, `internal/cli/retire.go`, `internal/cli/destroy.go`, `internal/cli/worktree_destroy_gone.go`, `docs/guides/program-results.md`, `docs/guides/release-by-proof.md`, `docs/guides/ephemeral-session-instances.md`, `CLAUDE.md`, `test/functional/features/release.feature`, `test/functional/release_steps_test.go`

**Left as follow-up (listed in the pull request body, not built here)**: the multi-instance workspace destroy (`ScanInstancesParallel` in `internal/cli/destroy.go`) doesn't load releases, so it keeps a released instance rather than removing it; destroy and cleanup take a removal record back only when no worktree removal was due and no `RemovalStartedError` came back, which differs slightly from the reap's take-back.

## Implementation Sequence

The steps run in order in one pull request. Steps 3, 5 and 6 each need only
step 1 and can be worked beside step 2; step 4 follows step 3, step 7 follows
step 2, and step 8 comes last.
