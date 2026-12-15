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

Not written yet: a later /design phase replaces this line.

## Decision Outcome

Not written yet: a later /design phase replaces this line.

## Solution Architecture

Not written yet: a later /design phase replaces this line.

## Implementation Approach

Not written yet: a later /design phase replaces this line.

## Security Considerations

Not written yet: a later /design phase replaces this line.

## Consequences

Not written yet: a later /design phase replaces this line.
