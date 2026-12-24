---
schema: design/v1
status: Current
problem: |
  niwa's two removal engines, the removal rule (internal/removal) behind the
  reap and retire, and the unpushed-work scan (internal/workspace/scan.go)
  behind cleanup and destroy, each judge a branch only by ancestry, a live
  remote branch, or a clean merge into the default branch. Neither has a way
  to accept a person's per-item statement that a commit is on the forge, the
  rule has no forge client at all, and nothing records what a removal let go.
  A release has to be checked once, stored where only niwa can vouch for it,
  matched per ref in both engines, and survive the instance's removal.
decision: |
  A person releases one item with `niwa release add`, naming a pull request.
  niwa checks it against GitHub once, in at most four bounded calls (merged
  into the default branch of the clone's repository or its fork parent, and
  the item's commit an ancestor of the pull request's last head but not of
  its base), and writes the release, pinned to the item's commit, into a
  per-instance file in niwa's host store under ~/.niwa/w-<key>/releases/.
  A new leaf package, internal/release, holds the stores and one matcher
  both engines consult at the point each already judges a single ref, so a
  matching item moves to a `released` list instead of keeping. Every
  removal path writes a removal record under ~/.niwa/w-<key>/removals/
  before deleting, and keeps the instance if that write fails.
rationale: |
  The host store sits inside the protection niwa already gives ~/.niwa (the
  gate's protected tree and the documented sandbox deny), so it needs no
  hash, no copy inside the instance and no change to the ledger, which
  older niwa binaries decode strictly. Checking once at release time keeps
  the reap git-only, and pinning to the commit means new work is judged
  again. Two compare calls answer ancestry for a pull request of any size,
  where the commit list stops at 250. Matching at the engines' existing
  per-ref points keeps each change small and gives both engines the same
  answer. The guard in front of `niwa release add` is best-effort, so the
  gate's command rule and the sandbox rule are the barrier, and the
  residual case of an ungated, unsandboxed agent is named.
upstream: docs/prds/PRD-release-by-proof.md
decision_provenance: inline-resolved
---

# DESIGN: release-by-proof

## Status

Current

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
  form of the actor-attribution design, filled from niwa's caller placement,
  and an authorization check sits in front of the write and allows everyone
  for now.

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

Delegated to /decision. The record may live in niwa's host store only
because nothing the released or removed session can write can create, alter
or forge it. PRD R9 states that requirement, and Security Considerations
shows how this design meets it.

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
`checked` or `unchecked` with its cause, the API base when
`NIWA_GITHUB_API_URL` overrode the default, `released_by`, niwa version and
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
retire right after that check and before the worktrees inside the tombstone
are removed (`pass_act.go`, ahead of the worktree walk that precedes
`removeTombstoneFunc`), so a failed write puts back an instance whose
worktrees, and any released detached HEAD in them, are still there; and in
destroy and cleanup right before
`os.RemoveAll` (`destroy.go`). A failed write keeps the instance with the
new reason `removal-record-unwritten`. The write fsyncs the file and then
the directory, so a crash after deletion can't lose the record.
`niwa release log` prunes records whose own `removed_at` is more than 30
days old when it runs, and never prunes a record it can't parse.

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
- a 404 on the repository or pull request read (calls 1 and 2) gives
  `not-found`;
- a 404 or 422 on a compare call (calls 3 and 4) gives
  `release-commit-not-in-pr`: the forge holds the pull request but doesn't
  know the commit, so the item's commit never reached the forge. This is a
  contradiction, so `--unchecked` can't override it;
- any other non-2xx status (a 429 or a 5xx, for example), a timeout, a body
  over 1 MiB, a decode failure or a network error gives `forge-error`.

Every call has a 20-second context timeout and reads through a 1 MiB limit.
The token comes from `removal.Env.GitHubToken`, which tries `GITHUB_TOKEN`,
then `GH_TOKEN`, then `gh` found outside the workspace, and is sent only to
the API base in use. Call 1 is skipped when the pull request's base
repository is the clone repository itself, since it's needed only to learn
the fork parent and its default branch; the pull request read already
carries `base.repo.default_branch`. The 20-second bound is a package
variable that tests shorten (PRD R17).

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
  `Check` gains `Released []release.Release`, carrying everything the
  removal record needs. `BranchHeld`, which the gone-worktree destroy
  (`internal/cli/worktree_destroy_gone.go`) calls, takes the set as a new
  argument and returns the released items beside `absent` and `keep`, so
  that caller can write the removal record before deleting the branch. The early keeps (no clone
  URL, unreachable proof remote, unusable store) still keep.
- **Unpushed-work scan.** `scanRepo` passes the repository's
  instance-relative name to `scanBranches` and `scanDetachedOrphan`. When
  `judgeTip` doesn't find the item landed and the set matches, the item goes
  to a new `RepoScan.Released []release.Release` list and no `Loss` is made. Dirty, untracked,
  stash and external-worktree losses are judged as before. The scan takes
  the set as a scan option beside `WithForge`, so `internal/workspace`
  doesn't import `internal/removal`.
- **Output.** `clidoc` gains a `released` member on the cleanup, retire,
  verdicts and refusal documents, beside `losses` and `kept_by`.
- **Wording.** The rule's `listRefs` adds `%(upstream)`, and its `ref`
  type (`{OID, Name}` in `git.go`) gains an `Upstream` field. A pending branch
  with an upstream gets the note "pushed but not matched by content" naming
  `niwa release add`, and the others keep "commits the clone URL does not
  show". The scan's `whyNoHome` already reads the upstream; it gains the
  same wording and pointer for a branch that has one. `local-only` and a detached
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
released items it let go, and it keeps the instance if that write fails.
Reap and retire write it after the last check that could still keep the
instance and before the worktree walk. A later failure that puts the
instance back takes the record back only while everything it lists is surely
still there; once `claude rm` ran, for one, the record stays. The pieces fit because they share one key (repository, item, commit) and one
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
  - `Verify`: the GitHub proof check, behind a small `Forge` interface so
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
  instance's repository through `removal.Env`'s git (the hardened
  environment the removal pass already uses, so the repository's own
  configuration and hooks don't run), ask the authorization check, run
  `Verify`, and write. For these two commands the guard fails closed: a
  process listing it can't read, or an instance list it can't enumerate,
  refuses instead of letting the command go on. `list` shows each release
  with whether it still applies, comparing the recorded commit with the
  item's current tip read the same way. `log` takes an optional instance
  name and filters on the record's instance field. When the pull request
  named in the refusal is wanted (PRD R15), `add` needs nothing new: the
  scan's head-branch lookup already names it in the refusal text.
- **Authorization check**: `type Authorizer func(ctx, Request) error`, where
  `Request` carries the item, commit, proof, the unchecked flag and
  `released_by`. The default allows everyone. A refusal gives
  `release-not-authorized`.
- **Removal rule** (`internal/removal`): `checkHeld` changes as Decision 3
  says. The caller loads the set once per unit into `Unit.Releases`, and
  `Evaluate` returns the items it released in `Verdict.Released`. `listRefs`
  adds `%(upstream)`. A released branch also lets go of its upstream's
  remote-tracking ref at the same commit and of a HEAD at that commit, so a
  branch checked out in the clone or a linked worktree is released once.
- **Unpushed-work scan** (`internal/workspace/scan.go`, `durable.go`): adds
  the `WithReleases(Set)` option and `RepoScan.Released`, and changes the
  `whyNoHome` wording.
- **Removal paths** (`internal/cli/pass_act.go`, `retire.go`, `cleanup.go`,
  `destroy.go`, `worktree_destroy_gone.go`, `internal/workspace/destroy.go`):
  write the removal record before deletion, and delete
  `releases/<instance>.json` after it. The CLI reads the instance's creation
  time with `removal.InstanceCreated` and passes the loaded set into the
  workspace destroy as an option, so `internal/workspace` still doesn't
  import `internal/removal`.
- **`niwa create`**: clears `releases/<name>.json` for the new instance; a
  failure only warns, since a leftover names the old creation time.
- **Documents** (`internal/clidoc`): the `released` member, the
  `niwa.release/v1` kind, and the reason words: `release-no-proof`,
  `release-proof-invalid`, `release-item-unknown`, `release-not-merged`,
  `release-wrong-base`, `release-other-repository`,
  `release-commit-not-in-pr`, `release-unchecked`, `release-not-authorized`,
  `release-inside-instance` and `removal-record-unwritten`.
- **`internal/gate`**: its built-in command rules gain `niwa release add`
  and `niwa release withdraw`, refused for any gated session the way the
  gate already matches `niwa destroy`, so a session can't release through
  niwa even when it gets past the guard. Its existing `~/.niwa` tree anchor
  already covers both stores; tests pin both.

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

`released_by` takes its kind, session and evidence from the caller placement
(`callerplace.Place`) the actor-attribution design describes. A placement
that can't be recorded (a malformed session) is written as `unknown` with
the evidence saying so; the field is never left out.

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
4. `niwa release log` lists `removals/`, prunes records whose own
   `removed_at` is more than 30 days old (never by file time, and never a
   record it can't parse), and prints the newest first.

## Implementation Approach

Phases 1 and 2 can each land alone, since nothing calls them yet. Phases 3
to 5 land together: a build that has `niwa release add` and engines that
honour it, but no removal record, would let work go with no trace, which
the PRD forbids.

### Phase 1: Stores and matcher

`internal/release` with `Store`, `RemovalStore`, `Set`, `Item` and
`Applies`, the strict reader and the atomic writer, plus
`hostdir.ReleasesDirName` and `RemovalsDirName`. Unit tests run against a
temp HOME. This comes first because every later phase reads or writes
these types.

Deliverables:
- `internal/release/store.go`, `removals.go`, `match.go` and their tests
- `internal/hostdir/hostdir.go` constants

### Phase 2: Proof check

Extend `internal/github`, add `remoteurl.OwnerRepo`, and add
`release.Verify` with typed causes. Tests use an httptest fake forge
covering every verdict and cause, the compare-call 404 and 422 mapping, the
1 MiB and time bounds, and the four-call limit. It needs only Phase 1's
types, and the command in Phase 3 calls it.

Deliverables:
- `internal/github/pulls.go` additions and tests
- `internal/release/verify.go` and tests

### Phase 3: Command family and gate rule

`niwa release add | list | withdraw | log`, the fail-closed guard, the gate
command rule, the authorizer hook, the `--json` documents and the reason
words. It builds on Phases 1 and 2 and is the first point where a release
can exist, so Phases 4 and 5 ship with it.

Deliverables:
- `internal/cli/release.go` and tests
- `internal/gate` command rule and tests
- `internal/clidoc` kinds and reason words

### Phase 4: Removal record on every path

Every removal path writes the removal record from its verdict's released
list before deletion, keeps the instance on a failed write, deletes the
release file after removal, and `niwa create` clears it. The list is empty
until Phase 5 fills it, so this phase changes no outcome on its own; it
comes first so no build honours a release without recording it.

Deliverables:
- `internal/cli/pass_act.go`, `retire.go`, `cleanup.go`, `destroy.go`,
  `worktree_destroy_gone.go`, `create.go`, `internal/workspace/destroy.go`
  changes and tests

### Phase 5: Engines honour releases

The rule's `checkHeld`, `Check.Released`, `BranchHeld`'s new argument and
result, `listRefs` with `%(upstream)`, the scan's `WithReleases` and
`RepoScan.Released`, the wording change, and the `released` member in the
cleanup, retire, destroy and refusal output. Unit tests reproduce the
squash-merged branch shape with plain git. This phase turns releases on.

Deliverables:
- `internal/removal/held.go`, `repo.go`, `git.go`, `rule.go`,
  `branch_held.go` changes and tests
- `internal/workspace/scan.go`, `durable.go` changes and tests
- `internal/clidoc` `released` member

### Phase 6: Functional tests and guides

Gherkin scenarios for the PRD's acceptance criteria, using `localGitServer`
and a fake forge through `NIWA_GITHUB_API_URL`. Document the commands,
records and reason words in the guides and in `program-results.md`. It
needs the whole feature in place.

Deliverables:
- `test/functional/features/release.feature` (with `@critical` scenarios)
- `docs/guides/release-by-proof.md`, `docs/guides/program-results.md`, and
  the deny-list bullet in `docs/guides/ephemeral-session-instances.md`,
  which names `releases/` and `removals/`

## Security Considerations

A release loosens what removal keeps, so the main risk is a release niwa
didn't mean to honour: one the session forged, one made on a false proof,
or one that outlives the commit it was made for. A wrong release deletes
work, which is the harm the whole removal rule exists to prevent.

### Forging or altering a release (PRD R9)

The PRD requires that nothing the released or removed session can write may
create, alter or forge a release record or a removal record. A session has
two routes: write the store's files directly, or run `niwa release add`
itself. Four layers close them, and they overlap on purpose, because the
first is only best-effort.

- **niwa's own guard refuses the session, best-effort.** `niwa release add`
  and `withdraw` run the `insideInstance` guard that `niwa retire` already
  uses (`internal/cli/guard.go`). It refuses with `release-inside-instance`
  when `NIWA_DISPATCH_ID` or `NIWA_REAP_KEY` is set, when the working
  directory is inside an instance, or when any ancestor process's working
  directory is inside one. For these two commands it fails closed when the
  process listing or the instance list can't be read. It can still be
  defeated: a session can unset both variables, change directory, and
  detach from its process tree so the ancestor walk no longer reaches it.
  So the guard catches mistakes; the next two layers are the barrier.
- **The gate refuses both routes.** The gate's protected paths include the
  whole `~/.niwa` tree (`internal/gate/protect.go`), so a gated session's
  Write, Edit or Bash call that writes under `releases/` or `removals/` is
  denied. Its built-in command rules gain `niwa release add` and
  `niwa release withdraw`, refused for a gated session whatever its
  environment, so the second route is closed there too. Tests pin both,
  and `niwa gate explain` on a path under `releases/` lets a person see the
  coverage on their own host.
- **The sandbox rule refuses the rest.** The ephemeral-session guide tells
  operators to deny sandbox writes to `~/.niwa/`, all of it. That covers
  Bash commands the gate can't parse, and it covers a niwa the session
  starts, because a sandboxed process's children inherit its write rules:
  a `niwa release add` run from inside the sandbox can't write the store.
  The guide's bullet will name `releases/` and `removals/`.
- **The reader refuses what isn't niwa's.** Nothing inside the instance is
  ever read as a release. The store reader doesn't follow symlinks,
  requires the file to be owned by the running user with mode 0600, caps
  its size, decodes strictly, and requires the instance name and creation
  time to match the live instance. Anything else reads as no release, so
  the failure direction is keeping. The creation time comes from the
  instance's `.niwa/instance.json`, which the gate protects as it does for
  the ledger; a session that rewrote it anyway could at most revive a
  release left from an earlier instance of the same name, and `niwa create`
  and every removal delete that file.

**Residual risk, escalated.** A session that runs with neither the gate nor
a sandbox write rule, and that defeats the guard, can run
`niwa release add --unchecked` with a proof that reads as `not-found` and
release an item, and the removal would then delete it. The same session
could already delete the item outright, since it runs as the user, so the
release adds no new power over the work itself; what it adds is a removal
that looks sanctioned. Two things bound it. The removal record names the
release, its cause and `released_by`, so the event is visible afterwards.
And the authorization check in front of every release is where a stricter
answer goes: requiring a caller niwa places as a person for `--unchecked`
is the expected first rule. `released_by` records where niwa placed the
caller, and a caller it can't place reads `unknown`. The sessions this covers are
the ones the gate doesn't run for (a Codex worker, and a session niwa didn't
dispatch, which gets only the gate's undispatched default) on a host that
hasn't adopted the sandbox deny. Operators who run unsandboxed,
ungated agents should know the release route is open to them.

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
- **The API base is an existing trust point.** `NIWA_GITHUB_API_URL` can
  point checks at another server, which could answer `merged: true` for
  anything. It's an existing override, documented for tests and for
  endpoints the person trusts, and set in the environment of whoever runs
  niwa. A session reaching it needs the same route as above (running
  `niwa release add` itself), which the gate and sandbox close. When it is
  set, the record stores the API base used, and `niwa release list` and the
  removal record show it, so a check made against a non-default server is
  visible afterwards. Such a check still records the release as `checked`:
  the override is trusted the way the rest of niwa trusts it. The token is sent only to the API base in use. This
  stays within the residual risk above.

### Untrusted input

- `--pr` is parsed strictly: an `https` URL with no userinfo, dot segments
  or percent-encoding, or a bare decimal number.
- Owner and repository names are path-escaped in API paths. Commit ids are
  checked to be 40 hex characters before they go into a compare path.
- The item's commit, branch name and worktree list are read with the
  removal pass's hardened git environment (`removal.Env`), so a
  `core.fsmonitor`, hook or other setting planted in the instance's
  repository doesn't run as the person. A test plants one and checks it
  doesn't run.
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
- `released_by` is only as good as the caller placement: a caller niwa
  can't place reads `unknown`; Security Considerations names what that
  leaves open.

### Mitigations

- The new store reuses the ledger's binding (instance name and creation
  time) and the same private-directory helper, so its rules match the
  ledger's.
- `removal-record-unwritten` names the cause, and the next removal retries.
- The attribution form is fixed now, so the later change fills a value and
  doesn't change the format.
