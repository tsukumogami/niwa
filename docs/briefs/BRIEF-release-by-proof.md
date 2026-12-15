---
schema: brief/v1
status: Draft
problem: |
  niwa refuses to remove a finished instance when one of its branches reads as
  unpushed, even when that branch's work reached the default branch through a
  squash-merged pull request whose branch was then deleted. The only way past
  the refusal is a flag that waives the check for the whole instance.
outcome: |
  A person refused for one item whose content is already on the forge releases
  that item alone by naming the merged pull request that holds it. niwa checks
  the claim when it can, every other item is still judged, and the removal's
  record keeps what was released, on what proof and by whom.
motivating_context: |
  niwa#685: a cleanup drain on two hosts removed almost nothing, because
  branches whose pull requests had been squash-merged and whose remote
  branches were deleted read as unpushed work. Each refused instance had to
  be checked by hand. Holding hand removal to the same strictness as the
  automatic reap waits on a route like this one, so stricter checks don't push
  people onto the flag that waives everything.
---

# BRIEF: release-by-proof

## Status

Draft

## Problem Statement

When a dispatched worker finishes, its instance holds one or more git
repositories, and each repository holds branches. Before `niwa cleanup`,
`niwa destroy` or the automatic reap removes the instance, niwa asks whether
any of that work exists nowhere else. A branch whose commits are ancestors of
the remote default branch is safe. So is a branch a live remote branch holds,
and one whose changes merge into the default branch with no difference (the
content check that recognises most squash merges).

That last check fails in a common case. A worker pushes a branch, opens a pull
request, and stops partway; later commits on the same pull request rewrite
lines the earlier ones added; the pull request is squash-merged and its
branch deleted. The local branch tip is one of the pull request's own
commits, and its content did reach the default branch, but merging it into
any state the default branch actually had conflicts, so niwa can't prove it
landed. niwa#685 records a drain in which this kept almost every finished
instance on two hosts.

The refusal then says the work "isn't pushed", which is wrong, and offers one
way forward: `--discard-unpushed`. That flag waives the check for every
repository and every branch in the instance, so it would also throw away work
that really isn't pushed. A person who knows exactly where the content went
(the merged pull request is one click away) has no way to say so. They either
check every refused instance by hand and then waive everything, or leave the
instance on disk.

The person can see the proof and niwa can usually check it, but nothing lets
the two meet for one item. Until something does, any tightening of what
removal accepts makes the problem worse, because each new refusal sends people
to the flag that waives everything.

## User Outcome

A person cleaning up after finished workers sees a refusal that names the one
item holding the instance back, and the refusal says what kind of item it is:
work that isn't on the forge, or work that is on the forge but that niwa
couldn't match by content. For the second kind, the person names where the
content is, for that one item: the merged pull request that carried it. niwa
checks that the pull request was merged and holds the commit, and refuses the
release when it doesn't. Once the release is accepted, the item stops holding
the instance; every other item in the instance is still judged exactly as
before, so a second unsaved branch still refuses by name.

After the instance is gone, the removal leaves a record a person can read
later: the repository, the branch and commit that were let go, the pull
request named as proof, whether niwa checked it, and who made the release.
Nobody has to reach for a flag that waives a whole instance to get past one
branch they can account for.

## User Journeys

### A person clears a squash-merged branch

A person runs `niwa cleanup` on a finished worker. It refuses, naming one
branch in one repository as work niwa couldn't match by content, and points at
the release route. The person looks the branch up, finds the merged pull
request that carried it, and releases that branch by naming the pull request.
niwa confirms the pull request was merged and lists the branch's commit. The
next `niwa cleanup` removes the instance, and its result names the released
commit and the pull request.

### A person names the wrong pull request

The same person, working through several refusals, names a pull request that
was merged but doesn't contain the branch's commit. niwa refuses the release,
says the named pull request doesn't hold that commit, and the branch keeps
holding the instance. Nothing is recorded as released, and the cleanup still
refuses with the branch named.

### Two unsaved items in one instance

An instance holds two branches niwa can't prove are safe: one carried by a
merged pull request, one never pushed at all. The person releases the first.
The next cleanup still refuses, now naming only the second branch, and offers
no route that would also let the second one go.

### The automatic reap meets a released item

A person released a branch while the worker's session was still listed, and
left. Later the automatic reap reaches the unit. It honours the release the
same way cleanup does: the released branch no longer keeps the unit, the
removal's record names it, and anything else unique in the unit still keeps.

## Scope Boundary

### In scope

- A way to release one named item in one instance (one branch, or one
  detached commit, in one repository) by naming where its content is.
- Which proofs count, at least a merged pull request whose commit list holds
  the item's commit, and what niwa does when it can check the proof, when the
  check fails, and when it can't check at all.
- The record a release leaves, kept after the instance is removed: the
  commit, the proof, whether it was checked, and who released it.
- Refusal wording that tells "isn't on the forge" apart from "on the forge but
  not recognised by content", and points the second kind at the release
  route, as niwa#685 asks.
- How the release fits niwa's removal rule (`internal/removal`) and the
  cleanup scan (`internal/workspace/scan.go`), so the reap, cleanup and
  destroy honour it alike.
- A seam where an authorization check can sit in front of the release.

### Out of scope

- Who may make a release. That belongs with who may approve a teardown, which
  is decided separately; this work leaves a place for the check and leaves it
  open.
- Making `niwa cleanup` and `niwa destroy` as strict as the automatic reap.
  That follows once this route has reached hosts.
- Any change to `--discard-unpushed`, or any new flag or setting that waives
  the check for a whole instance or a whole repository.
- Teaching the automatic checks to recognise this squash-merge case on their
  own. A release is a person's statement checked against the forge; making
  niwa find the pull request unasked is separate work.
- Releasing uncommitted changes, stashes, untracked files or anything outside
  a repository. A release names a commit on the forge; those have no commit
  there.
- Pull requests on forges other than GitHub being checked. They can be named,
  and what happens when niwa can't check them is part of this work, but no
  other forge's API is added here.

## Open Questions

- Is a release whose proof niwa can't check allowed at all, and if so, how
  does its record say so?
- Does a release outlive a change to the branch it names, or does it cover
  only the commit it was made for?
