---
schema: design/v1
status: Draft
problem: |
  niwa's two removal engines, the removal rule (internal/removal) behind the
  reap and retire, and the unpushed-work scan (internal/workspace/scan.go)
  behind cleanup and destroy, each judge a branch only by ancestry, a live
  remote branch, or a clean merge into the default branch. Neither has a way
  to accept a person's per-item statement that a commit is on the forge, the
  rule has no forge client at all, and nothing records what a removal let go.
  A release has to be checked once, stored where only niwa can vouch for it,
  matched per ref in both engines, and survive the instance's removal.
upstream: docs/prds/PRD-release-by-proof.md
---

# DESIGN: release-by-proof

## Status

Draft

## Context and Problem Statement

A finished instance is removed by one of two engines. The removal rule in
`internal/removal` runs the automatic reap and `niwa retire`. For each
repository, `checkHeld` (`internal/removal/held.go`) drops refs whose tip is a
live tip on a proof remote, then refs proven by ancestry or by a merge-tree
content check in a scratch store, and keeps the unit with one aggregated
evidence string for whatever is left. The unpushed-work scan in
`internal/workspace/scan.go` runs `niwa cleanup` and `niwa destroy`.
`scanBranches` and `scanDetachedOrphan` call `judgeTip`
(`internal/workspace/durable.go`), which tries ancestry, then the same content
check against the default branch, then a live home that the forge vouches
for, and emits a `Loss` of kind `unpushed`, `local-only` or `unlanded`.

Both engines hold the item's exact identity (repository, ref, commit) only at
one point each: the `pending` slice in `checkHeld`, and the moment after
`judgeTip` in the scan. Neither carries a commit id on its output. The rule
names refs by full refname and worktree HEADs as `HEAD of worktree <path>`;
the scan uses short branch names and leaves the branch empty for a detached
HEAD.

The case the PRD exists for, a branch that is one commit of a pull request
that was squash-merged after later commits rewrote the same lines, fails all
three checks in both engines (reproduced with plain git: ancestry and the
content check both say not landed). The only way past it is
`--discard-unpushed`, which waives every check for the instance.

The PRD asks for a per-item release that both engines honour. That raises
these technical problems.

- **Checking a proof.** niwa must decide that a GitHub pull request is merged
  into the default branch of the item's repository (or of its parent, when
  the repository is a fork) and that the item's commit is one of its commits,
  for a pull request of any size (the forge lists at most 250 commits in one
  answer). It must give one of four reason words when it can't read the pull
  request (`not-github`, `access-denied`, `not-found`, `forge-error`), and one
  of four when the pull request contradicts the claim (`release-not-merged`,
  `release-wrong-base`, `release-other-repository`,
  `release-commit-not-in-pr`). Each forge call is limited to 20 seconds and
  1 MiB, and a release makes at most four calls. `internal/github` has the
  pull request read and a compare call, but decodes neither `merged` nor the
  base repository, and returns typed status errors from only three methods.
- **No forge in the rule.** `internal/removal` imports no GitHub client; its
  only network evidence is `git ls-remote`. The PRD forbids any forge call
  at removal time because of a release.
- **Only niwa-written releases count.** The instance's agent can write any
  file inside the instance. A release must count only when niwa wrote it, as
  the retire mark counts only with a matching entry in niwa's ledger under
  `~/.niwa/w-<key>/ledger/`.
- **Pinned to one commit.** A release applies only while the item points at
  the commit it was made for; a moved branch, a deleted branch or a changed
  detached HEAD stops it applying.
- **Surviving removal.** The ledger and everything inside the instance are
  deleted on removal, and no removal records what it removed today. A removal
  record naming each released item must outlive the instance for at least 30
  days, be written before the instance's files are deleted, and stop the
  removal when it can't be written.
- **Output.** Removal results gain a `released` member beside `losses`
  (adding a member keeps a document's version). Refusals must say "pushed
  but not matched by content" for a branch with a configured upstream, and
  keep "isn't pushed" for one without. New reason words join the closed set
  the program-results guide mirrors.
- **Who and whether.** The record carries `released_by` in the attribution
  form of the actor-attribution design (planned, not built), and an
  authorization check sits in front of the write and allows everyone for now.

## Decision Drivers

- **One item, one commit.** Nothing may widen beyond the named item: no
  whole-instance or whole-repository waiver, and `--discard-unpushed` stays
  as it is.
- **Fail toward keeping.** The rule already keeps on any doubt. A corrupt,
  unvouched or stale release must read as no release, never as a pass.
- **Same answer in both engines.** A release that cleanup honours must be
  honoured by the reap, retire, destroy and the forced destroy, from the
  same record and the same matching rule.
- **No forge dependency at removal time.** The reap stays a git-only path.
- **Reuse niwa's existing trust anchors.** The ledger's write-and-vouch
  pattern, the strict `internal/remoteurl` parser, `removal.Env`'s filtered
  token lookup, and the program-results document rules already exist and are
  tested.
- **Small change to each engine.** Each engine gains one lookup at its
  existing per-ref point; neither is restructured.
- **Testable offline.** Every behaviour in the PRD's criteria must run against
  a local bare repository and a fake forge, as the destroy forge tests do
  today.
- **Leave room for the other lane.** Who may release, and attribution itself,
  are designed elsewhere; this design must accept them later without a format
  break.

## Considered Options

### Decision 1: Where the release and removal records live, and how a release is vouched

Delegated to /decision. Settled by the coordinator of this work on one
condition: the record may live in niwa's host store only if nothing the
released or removed session can write can create, alter or forge it. That
condition is now PRD R9, and Security Considerations shows how this design
meets it.

A release lets one item count as held in both removal engines, so only
releases niwa wrote may count: the instance's own agent can write anything
inside the instance. A removal that lets a released item go must leave a
record outside the instance, written before the instance's files are
deleted, kept at least 30 days and readable by `niwa release log`.

Key assumptions:

- niwa's protection of `~/.niwa/` is the boundary, as it already is for the
  ledger and the retire mark. The niwa gate protects the whole `~/.niwa`
  tree (`internal/gate/protect.go`, `addTree(h, ".niwa")`), and the
  ephemeral-session guide tells operators to deny sandbox writes to
  `~/.niwa/`, all of it.
- "Kept at least 30 days" runs from the instance's removal.

#### Chosen: A host store under `~/.niwa/w-<key>/` for both records, the location being the vouch

Release records are one file per instance at
`~/.niwa/w-<key>/releases/<instance>.json`, schema `niwa.release/v1`, mode
0600 in a 0700 directory made with `hostdir.EnsurePrivateDir`, and written
by temp file, fsync and rename. The file names the instance and its creation
time, read through `removal.InstanceCreated` (the ledger's own binding), and
holds one entry per item: repository (slash path inside the instance), kind
(`branch` or `detached`), the branch name or worktree path, commit, proof,
`checked` or `unchecked` with its cause, `released_by`, niwa version and
release time. There is no hash and no copy inside the instance.

The reader doesn't follow symlinks, checks the owner, caps the size and
decodes strictly. A missing, unreadable, malformed, wrong-schema,
wrong-instance or wrong-creation-time file reads as no release. Each entry
is checked on its own, so one bad entry voids only itself. Releases are read
at the instance's own path, before any tombstone rename, and carried on the
verdict.

`niwa release add` and `withdraw` take the instance lock, the same lock
every removal holds from verdict to deletion, so a release can't change
mid-removal. `niwa create` clears `releases/<name>.json` for a new instance;
a leftover is inert anyway because it names the old creation time. Each
niwa removal deletes the file beside its existing ledger removal.

Removal records are one file per removal at
`~/.niwa/w-<key>/removals/<instance>-<created>-<removed-at>-<rand>.json`,
so two removals of same-named instances stay two records. Each lists every
released item let go (the fields above plus the removal time) and the
workspace root. It is built from the releases the verdict loaded and written
under the instance lock after the last pre-removal check: in the reap and
retire right before the tombstone is removed (`pass_act.go`,
`removeTombstoneFunc`), and in destroy and cleanup right before
`os.RemoveAll` (`destroy.go`). A failed write keeps the instance with the
new reason `removal-record-unwritten`. `niwa release log` prunes records
older than 30 days when it runs.

#### Alternatives Considered

- **A release file inside the instance's `.niwa`, vouched by a ledger hash
  (the retire mark's pattern).** Rejected. The hash exists only to bridge a
  file the agent can write, so the agent could void a person's release or
  stall a removal by touching the file. Its protection during a removal
  duplicates the instance lock. It needs a two-step write with rollback.
- **A `releases` member inside the existing ledger file.** Rejected. An
  older niwa decodes the ledger strictly and would fail the whole file,
  voiding the retire marks and unit records of any released instance, and
  mixed-version hosts are realistic (the watch schedule records a
  version-resolved path, and the observer runs for a long time).
- **A store under the workspace root beside `.niwa-launch/`.** Rejected. A
  store whose forgery deletes work belongs under the strongest anchor; the
  root needs its own deny entries and gate patterns, and a workspace
  destroy would need an archive step.
- **Stamping the launch record (`stampReaped`).** Rejected. It runs after
  the instance is gone, so it can't be written before deletion; launch
  records exist only for dispatched workers, while `niwa destroy` removes
  developer instances too; and they are pruned with the transcript.

### Decision 2: How a pull request proof is checked

Resolved inline.

niwa must decide that a GitHub pull request is merged into the default
branch of the item's repository (or of its parent, for a fork) and that the
item's commit is one of its commits, for a pull request of any size, in at
most four calls of 20 seconds and 1 MiB each.

Key assumptions:

- GitHub keeps `refs/pull/<n>/head` in the base repository after a merge, so
  the head commit stays reachable after squash merge and branch deletion.
- `NIWA_GITHUB_API_URL` stays the one override of the API base, as for the
  rest of niwa.

#### Chosen: Read the repository and the pull request, then two compare calls

1. `GET /repos/{owner}/{repo}` for the clone URL's repository (parsed with
   `internal/remoteurl`, which gains an owner/repo accessor): decodes
   `default_branch`, `fork` and `parent.full_name`.
2. `GET /repos/{owner}/{repo}/pulls/{n}` for the named pull request (a bare
   number reads the clone repository's): decodes `merged`, `base.ref`,
   `base.sha`, `base.repo.full_name`, `base.repo.default_branch` and
   `head.sha`.
3. `GET /repos/{base}/compare/{item}...{head.sha}`: `identical` or `ahead`
   means the item is an ancestor of, or equal to, the last head commit.
4. `GET /repos/{base}/compare/{base.sha}...{item}`: `behind` or `identical`
   means the item was already in the base.

The verdict is checked in order. Not merged gives `release-not-merged`. A
base repository that is neither the clone repository nor its parent gives
`release-other-repository`. A base branch other than that repository's
default branch gives `release-wrong-base`. A failed ancestry in call 3, or
an item already in the base in call 4, gives `release-commit-not-in-pr`.
`--unchecked` never overrides any of these.

When niwa can't check:

- a clone URL or proof URL not on github.com gives `not-github`, with no
  call made;
- a 401 or 403 gives `access-denied`;
- a 404 gives `not-found`;
- a 5xx, a timeout, a body over 1 MiB, a decode failure or a network error
  gives `forge-error`.

Every call has a 20-second context timeout and reads through a 1 MiB limit.
The token comes from `removal.Env.GitHubToken`, which tries `GITHUB_TOKEN`,
then `GH_TOKEN`, then `gh` found outside the workspace.

#### Alternatives Considered

- **The pull request's commit list.** Rejected. The forge lists at most 250
  commits, so a large pull request needs a cap rule and several pages.
- **Fetching `refs/pull/<n>/head` with git and testing ancestry locally.**
  Rejected. It adds a network fetch of any size to the release path and
  still needs the API for the merged state and the base.
- **`/commits/{sha}/pulls`.** Rejected. GitHub doesn't document which pull
  requests it lists for a commit that is no longer on any branch, so a miss
  can't be told apart from a refutation.

### Decision 3: How both engines match a release

Resolved inline.

Both engines hold an item's exact identity (repository, ref, commit) at only
one point each: the `pending` slice in `checkHeld`, and right after
`judgeTip` in the scan. Neither carries a commit id on its output, and they
name refs differently.

Key assumptions:

- The rule's ref listing can add `%(upstream)` to its format without
  changing which refs it lists.

#### Chosen: One matcher, consulted at each engine's existing per-ref point

A new leaf package, `internal/release`, holds the record types, the store
reader and writer from Decision 1, and one matcher:

```go
func (s Set) Applies(repo string, item Item, oid string) (Release, bool)
```

The item key is the repository's path relative to the instance (the clone's
path, for a linked worktree too), the kind (`branch` with its short name, or
`detached` with its worktree path relative to the instance), and the full
commit id. A release applies only when the key and the commit both match
exactly.

- **Removal rule.** After its live-tip and store checks, `checkHeld` moves
  each ref still in `pending` that the set matches to a new `released` list.
  `Check` gains `Released []release.Item`. `BranchHeld` calls `checkHeld`,
  so the forced destroy needs no other change. The early keeps (no clone
  URL, unreachable proof remote, unusable store) still keep.
- **Unpushed-work scan.** `scanRepo` passes the repository's
  instance-relative name to `scanBranches` and `scanDetachedOrphan`. When
  `judgeTip` doesn't find the item landed and the set matches, the item goes
  to a new `RepoScan.Released` list and no `Loss` is made. Dirty, untracked,
  stash and external-worktree losses are judged as before. The scan takes
  the set as a scan option beside `WithForge`, so `internal/workspace`
  doesn't import `internal/removal`.
- **Output.** `clidoc` gains a `released` member on the cleanup, retire,
  verdicts and refusal documents, beside `losses` and `kept_by`.
- **Wording.** The rule's `listRefs` adds `%(upstream)`. A pending branch
  with an upstream gets the note "pushed but not matched by content" naming
  `niwa release add`, and the others keep "commits the clone URL does not
  show". The scan's `whyNoHome` already reads the upstream and uses the same
  wording and pointer for a branch that has one. `local-only` and a detached
  HEAD keep "isn't pushed".

#### Alternatives Considered

- **Matching on the engines' outputs.** Rejected. Neither `Check` evidence
  nor `Loss` carries a commit id, so pinning would need every ref read
  again.
- **Filtering released refs out before the engines run.** Rejected. Each
  engine lists its own refs, so this needs two filters anyway, and it hides
  the released item from the verdict, so the result couldn't name it.
- **Checking inside `judgeTip`.** Rejected. `judgeTip` doesn't know the
  repository's instance-relative name or the worktree, and threading them in
  widens a function every branch goes through, for no gain over the call
  site.

## Decision Outcome

A person makes a release ahead of removal with `niwa release add`, naming one
item and a pull request. niwa checks the pull request against GitHub with at
most four bounded calls (Decision 2) and, when it passes or when the person
acknowledges an uncheckable proof with `--unchecked`, writes the release into
the instance's file in niwa's host store, pinned to the item's commit
(Decision 1). Every removal path reads that file once, at the instance's own
path, and each engine asks the matcher at the point where it already judges
one ref (Decision 3). A matching item moves to `released` instead of keeping
or refusing, so it never shows up in `losses`. Anything else the repository
or the instance holds is judged exactly as before.

Before deleting the instance, the removal writes a removal record listing the
released items it let go, and it keeps the instance if that write fails. The
pieces fit because they share one key (repository, item, commit) and one
store, and because the only network call happens when the person runs `niwa
release add`, never at removal time.

## Solution Architecture

### Overview

The feature adds one leaf package, one command family, a GitHub check, a
lookup in each removal engine, and a removal record written by every removal
path before deletion.

### Components

- **`internal/release`** (new, leaf; imports `internal/hostdir` and
  `internal/remoteurl`):
  - `Store`: reads and writes `~/.niwa/w-<key>/releases/<instance>.json`;
  - `RemovalStore`: writes, lists and prunes `~/.niwa/w-<key>/removals/`;
  - `Set` and `Item`: the matcher;
  - `Check`: the GitHub proof check, behind a small `Forge` interface so
    tests use a fake.
- **`internal/github`**: one new method decoding the fields Decision 2 names
  for the pull request, and the repository read extended with
  `default_branch`. Both return `*StatusError` on a non-2xx answer and read
  through a 1 MiB limit.
- **`internal/remoteurl`**: an `OwnerRepo()` accessor for github.com URLs.
- **`internal/cli/release.go`** (new): `niwa release add | list | withdraw |
  log`, each with `--json`. `add` and `withdraw` refuse through the existing
  `insideInstance` guard (`internal/cli/guard.go`) with
  `release-inside-instance`, take the instance lock, resolve the item in the
  instance's repository with git, ask the authorization check, run `Check`,
  and write.
- **Authorization check**: `type Authorizer func(ctx, Request) error`, where
  `Request` carries the item, commit, proof, the unchecked flag and
  `released_by`. The default allows everyone. A refusal gives
  `release-not-authorized`.
- **Removal rule** (`internal/removal`): `checkHeld` and `Check` change as
  Decision 3 says. `Evaluate` loads the set once per unit, and `listRefs`
  adds `%(upstream)`.
- **Unpushed-work scan** (`internal/workspace/scan.go`, `durable.go`): adds
  the `WithReleases(Set)` option and `RepoScan.Released`, and changes the
  `whyNoHome` wording.
- **Removal paths** (`internal/cli/pass_act.go`, `retire.go`, `cleanup.go`,
  `destroy.go`, `internal/workspace/destroy.go`): write the removal record
  before deletion, and delete `releases/<instance>.json` after it.
- **Documents** (`internal/clidoc`): the `released` member, the
  `niwa.release/v1` kind, and the reason words: `release-no-proof`,
  `release-proof-invalid`, `release-item-unknown`, `release-not-merged`,
  `release-wrong-base`, `release-other-repository`,
  `release-commit-not-in-pr`, `release-unchecked`, `release-not-authorized`,
  `release-inside-instance` and `removal-record-unwritten`.
- **`internal/gate`**: no change. Its existing `~/.niwa` tree anchor already
  covers both stores; a test pins that coverage.

### Key Interfaces

```go
package release

type Kind string // "branch" | "detached"

type Item struct {
    Repo string // slash path inside the instance
    Kind Kind
    Name string // branch short name, or worktree path inside the instance
}

type Release struct {
    Item       Item
    Commit     string
    Proof      string // pull request URL as resolved
    APIBase    string // set only when NIWA_GITHUB_API_URL overrode the default
    Checked    bool
    Cause      string // not-github | access-denied | not-found | forge-error, when !Checked
    ReleasedBy Attribution
    NiwaVersion string
    ReleasedAt time.Time
}

type Attribution struct { // the actor-attribution form
    Kind     string // person | agent | unknown
    Session  string
    Evidence []string
}

func Load(home, root, instance string, created time.Time) Set // never errors: bad reads as empty
func (s Set) Applies(repo string, it Item, oid string) (Release, bool)
func (s Set) All() []Release

type Forge interface {
    Repo(ctx context.Context, owner, repo string) (RepoInfo, error)
    Pull(ctx context.Context, owner, repo string, n int) (PullInfo, error)
    Compare(ctx context.Context, owner, repo, base, head string) (string, error)
}
func Verify(ctx context.Context, f Forge, clone, proof, commit string) (Verdict, error)
```

`released_by` takes its kind from the caller placement the actor-attribution
design describes when that lands. Until then niwa records `unknown` with
the evidence it has (the `insideInstance` result and whether a controlling
terminal is present), so the form doesn't change later.

### Data Flow

1. `niwa release add <instance> --repo r --branch b --pr P` checks the guard,
   takes the instance lock, and reads `b`'s commit `C` in the instance's
   repository `r`. It asks the authorizer, then `Verify(clone URL of r, P,
   C)`. A contradiction refuses, and an uncheckable proof refuses unless
   `--unchecked` was given. Otherwise it writes or replaces the entry in
   `releases/<instance>.json` and releases the lock.
2. A removal path takes the instance lock and computes its verdict. The
   engine loads the `Set` from the store (instance name and creation time
   must match). `checkHeld` or `scanBranches`/`scanDetachedOrphan` call
   `Applies(r, b, tip)`; a match whose tip equals `C` moves to `released`.
3. If nothing else keeps, the path writes `removals/<...>.json` from the
   verdict's `released` list. If that write fails, it keeps the instance
   with `removal-record-unwritten`. Otherwise it deletes the instance, then
   `releases/<instance>.json`.
4. `niwa release log` lists `removals/`, prunes files older than 30 days,
   and prints the newest first.

## Implementation Approach

### Phase 1: Store and matcher

`internal/release` with `Store`, `Set`, `Item` and `Applies`, the strict
reader and the atomic writer, plus `hostdir.ReleasesDirName` and
`RemovalsDirName`. Unit tests run against a temp HOME.

Deliverables:
- `internal/release/store.go`, `match.go` and their tests
- `internal/hostdir/hostdir.go` constants

### Phase 2: Proof check

Extend `internal/github`, add `remoteurl.OwnerRepo`, and add `release.Verify`
with typed causes. Tests use an httptest fake forge covering every verdict and
cause, the 1 MiB and timeout bounds, and the four-call limit.

Deliverables:
- `internal/github/pulls.go` additions and tests
- `internal/release/verify.go` and tests

### Phase 3: Command family

`niwa release add | list | withdraw | log`, the guard refusal, the
authorizer hook, `--json` documents and reason words.

Deliverables:
- `internal/cli/release.go` and tests
- `internal/clidoc` kinds and reason words

### Phase 4: Engines honour releases

The rule's `checkHeld` and `Check.Released`, `listRefs` with `%(upstream)`,
the scan's `WithReleases`, `RepoScan.Released`, and the wording change. Unit
tests reproduce the squash-merged branch shape with plain git.

Deliverables:
- `internal/removal/held.go`, `repo.go`, `rule.go` changes and tests
- `internal/workspace/scan.go`, `durable.go` changes and tests

### Phase 5: Removal record on every path

Write the removal record before deletion in the reap, retire, cleanup and
destroy paths, keep on a failed write, delete the release file after
removal, and clear it on `niwa create`.

Deliverables:
- `internal/cli/pass_act.go`, `retire.go`, `cleanup.go`, `destroy.go`,
  `internal/workspace/destroy.go` changes and tests

### Phase 6: Functional tests and guides

Gherkin scenarios for the PRD's acceptance criteria, using `localGitServer`
and a fake forge through `NIWA_GITHUB_API_URL`. Document the commands,
records and reason words in the guides and in `program-results.md`.

Deliverables:
- `test/functional/features/release.feature` (with `@critical` scenarios)
- `docs/guides/release-by-proof.md`, `docs/guides/program-results.md`, the
  deny-list bullet in `docs/guides/ephemeral-session-instances.md`

## Security Considerations

A release loosens what removal keeps, so the main risk is a release niwa
didn't mean to honour: one the session forged, one made on a false proof,
or one that outlives the commit it was made for. A wrong release deletes
work, which is the harm the whole removal rule exists to prevent.

### Forging or altering a release (PRD R9)

The PRD requires that nothing the released or removed session can write may
create, alter or forge a release record or a removal record. Four layers
meet that requirement.

- **niwa's own command refuses the session.** `niwa release add` and
  `withdraw` run the `insideInstance` guard that `niwa retire` already uses
  (`internal/cli/guard.go`). They refuse with `release-inside-instance` when
  `NIWA_DISPATCH_ID` or `NIWA_REAP_KEY` is set, when the working directory
  is inside an instance, or when any ancestor process's working directory is
  inside one. A session therefore can't write a release through niwa itself.
- **The gate refuses direct writes.** The niwa gate's protected paths
  include the whole `~/.niwa` tree (`internal/gate/protect.go`), so a gated
  session's Write, Edit or Bash call that would write under
  `~/.niwa/w-<key>/releases/` or `removals/` is denied. A test pins that
  both stores fall under that anchor.
- **The sandbox rule refuses the rest.** The ephemeral-session guide already
  tells operators to deny sandbox writes to `~/.niwa/`, all of it, which
  covers Bash, including commands the gate can't parse. The guide's bullet
  will name the two new stores.
- **The reader refuses what isn't niwa's.** Nothing inside the instance is
  ever read as a release. The store reader doesn't follow symlinks, requires
  the file to be owned by the running user with mode 0600, caps its size,
  decodes strictly, and requires the instance name and creation time to
  match the live instance. Anything else reads as no release, so the
  failure direction is keeping.

**Residual risk.** A process running as the same user, outside both the
gate and a sandbox write rule, can write any file in the home directory,
including these stores, the ledger and the retire mark. That holds for
every record niwa keeps today. The PRD names it as a known limitation, and
the guarantee holds for sessions launched under the gate or the documented
sandbox rules. A session at the workspace root, outside every instance,
isn't refused by the guard. Deciding which of those callers may release is
the authorization lane's question, and the `Authorizer` hook is where that
answer goes.

### A false or stale proof

- **Contradiction always wins.** `--unchecked` covers only causes where
  niwa couldn't read the forge. A pull request that isn't merged, merged
  elsewhere, belongs to another repository, or doesn't hold the commit is
  refused whatever flags are given.
- **The repository comes from configuration.** The repository a pull
  request must belong to comes from the clone URL in the workspace
  configuration, parsed with the strict `internal/remoteurl`, never from the
  instance's own `git remote`. The fork parent is read from the forge.
- **Pinned to one commit.** A release applies only while the item's tip
  equals the recorded commit, so new work on a released branch is judged
  again. The instance lock covers the verdict through deletion, and the
  removal paths' existing re-read before deletion catches a ref that moved
  in between.
- **The API base is visible.** `NIWA_GITHUB_API_URL` can point checks at
  another server. It's an existing override set by whoever runs niwa, and
  the guard keeps sessions from running `niwa release add`. When it is set,
  the record stores the API base used, and `niwa release list` and the
  removal record show it, so a check made against a non-default server is
  visible.

### Untrusted input

- `--pr` is parsed strictly: an `https` URL with no userinfo, dot segments
  or percent-encoding, or a bare decimal number.
- Owner and repository names are path-escaped in API paths. Commit ids are
  checked to be 40 hex characters before they go into a compare path.
- `--repo` must name a repository that niwa's own repository walk found
  inside the instance; a path with `..` or one outside the instance is
  `release-item-unknown`. `--branch` is checked with
  `git check-ref-format --branch`. `--detached` must name a worktree the
  repository lists.
- Every forge answer is read through a 1 MiB limit and a 20-second timeout,
  and decoded into fixed structs. A failed decode is `forge-error`, never a
  pass.

### Data exposure

The GitHub token is taken as the unpushed-work scan takes it, and it never
reaches output, the release record or the removal record (a test with a
known token value checks all three). The records hold:

- the repository paths inside the instance;
- branch names and commit ids;
- the pull request URL;
- the attribution;
- the workspace root path.

They sit in 0600 files in a 0700 directory, readable only by the user who
already owns the instance. Nothing is sent anywhere except the four GitHub
reads, which carry only the owner, repository, pull request number and
commit ids, all of which the forge already holds.

### Supply chain

The design adds no new dependency. It uses niwa's existing GitHub client and
git.

## Consequences

### Positive

- A person can clear the squash-merged case one item at a time without
  `--discard-unpushed`, and the forge, not the person, decides whenever it
  can.
- The reap stays a git-only path: no forge call at removal time.
- Every removal of a released item leaves a record that survives the
  instance, which removal didn't keep before.
- The same key and store serve both engines, so cleanup and the reap can't
  disagree about a release.

### Negative

- niwa gets a second pattern for facts that loosen removal: host-held
  records beside the ledger-vouched records inside the instance.
- Every removal path gains one more write before deletion, and a failed
  write now keeps an instance that would have been removed.
- Releases don't follow an instance when the workspace root moves, as the
  ledger and the locks already don't.
- `released_by` reads `unknown` until actor attribution lands.

### Mitigations

- The new store reuses the ledger's binding (instance name and creation
  time) and the same private-directory helper, so its rules match the
  ledger's.
- `removal-record-unwritten` names the cause, and the next removal retries.
- The attribution form is fixed now, so the later change fills a value and
  doesn't change the format.
