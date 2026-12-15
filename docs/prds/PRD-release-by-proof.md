---
schema: prd/v1
status: Draft
problem: |
  niwa refuses to remove a finished instance when one branch reads as
  unpushed, even when the branch's work reached the default branch through a
  squash-merged pull request whose remote branch was deleted and whose later
  commits rewrote the same lines. The refusal calls the work unpushed, and
  the only way past it is `--discard-unpushed`, which waives the check for
  the whole instance. A person who can point at the merged pull request has
  no way to release that one item.
goals: |
  A person refused for one item whose content is on the forge releases that
  item alone by naming the merged pull request that holds its commit. niwa
  checks the claim against the forge when it can, the automatic reap,
  retire, cleanup and destroy all honour the release, every other item is
  still judged, and the removal leaves a record of what was released, on what
  proof and by whom.
upstream: docs/briefs/BRIEF-release-by-proof.md
source_issue: 685
---

# PRD: release-by-proof

## Status

Draft

## Problem Statement

Before niwa removes a finished instance, through the automatic reap,
`niwa retire`, `niwa cleanup` or `niwa destroy`, it asks whether any work in
the instance exists nowhere else. A branch is safe when its commits are
ancestors of a remote default branch, when a live remote branch holds it, or
when it merges into the default branch with no difference (the content check
that recognises most squash merges). The reap and retire ask through the
removal rule; cleanup and destroy ask through the unpushed-work scan. Both
make the same three checks.

The content check can't recognise one common shape. A worker pushes a
branch, opens a pull request, and stops partway. Later commits on the same
pull request rewrite lines the earlier ones added. The pull request is
squash-merged and its branch deleted. The local tip is one of the pull
request's own commits and its content did reach the default branch, but
merging it into any state the default branch had conflicts, so niwa can't
prove it landed. niwa#685 records a drain where this kept almost every
finished instance on two hosts. The same shape reproduces with plain git in
a scratch repository: the ancestry check and the content check both report
the branch as not landed.

The refusal then says the work "isn't pushed", which is wrong, and offers
`--discard-unpushed`, which lets go of every branch, stash and file in the
instance. The person can usually see exactly where the content went, and
niwa can usually check it, but nothing connects the two for one item. Any
later tightening of what hand removal accepts would send more people to the
flag that waives everything, so this route has to exist first.

## Goals

- A person who knows where a refused item's content lives can say so for that
  one item, and niwa holds them to it: it checks the named pull request when
  it can and refuses a release the forge contradicts.
- The release changes the verdict for that item and nothing else. Every other
  item in the instance, and every other check, is judged as before.
- Every removal path honours a release the same way, so the person doesn't
  have to release again for the reap after releasing for cleanup.
- After the instance is gone, a person can still read what was released: the
  repository, the branch or detached commit, the commit, the proof, whether
  niwa checked it, and who released it.
- The refusal tells work that isn't on the forge apart from work that is on
  the forge but not recognised by content, and sends only the second kind to
  the release route.

## User Stories

- As a person cleaning up after finished workers, when `niwa cleanup` refuses
  an instance naming one branch that niwa couldn't match by content, I want to
  release that branch by naming the merged pull request that carried it, so
  that the next cleanup removes the instance and its result names the
  released commit and the pull request.
- As the same person working through many refusals, when I name a pull
  request that was merged but doesn't contain the branch's commit, I want niwa
  to refuse the release and say why, so that a mistake can't let real work go.
- As a person looking at an instance with two branches niwa can't prove are
  safe, one carried by a merged pull request and one never pushed, I want to
  release the first and still be refused for the second by name, so that
  releasing one item never lets another go.
- As a person who released a branch and left, when the automatic reap later
  reaches the unit, I want the reap to honour the release and record it, so
  that I don't have to come back and run cleanup by hand.
- As a person reviewing what niwa removed last week, I want to read which
  items were released, on what proof, whether niwa checked it, and who
  released them, so that a release can be audited after the instance is gone.

## Requirements

### Functional

- **R1. One item per release.** A release names exactly one item: one local
  branch, or one worktree's detached HEAD, in one repository inside one
  instance, at one commit. It names the instance the way `niwa stop` and
  `niwa cleanup` take a target, and the repository by its path inside the
  instance.
- **R2. A release is made ahead of removal, not as a removal flag.** A person
  makes a release with its own command, separate from `niwa cleanup`,
  `niwa destroy`, `niwa retire` and the reap. The command writes a release
  record and removes nothing. The removal commands gain no new flag for it.
- **R3. A release always names its proof.** A release with no proof is
  refused. The one proof this version accepts is a GitHub pull request,
  named by its URL or by its number in the item's repository.
- **R4. What the check proves.** niwa accepts a pull request as proof when the
  forge says all of: the pull request is merged; it was merged into the
  default branch of the repository the item's configured clone URL names (or
  of that repository's parent, when the configured repository is a fork); and
  the item's commit is one of the pull request's commits. A commit that is an
  ancestor of the pull request's last head commit, and not already on the
  default branch before the pull request, counts as one of its commits, so a
  pull request with more commits than the forge lists in one answer is still
  checked.
- **R5. A contradicted proof is refused.** When niwa can read the pull
  request and it fails any part of R4 (not merged, merged elsewhere, another
  repository, or the commit isn't in it), the release is refused, nothing is
  recorded, and the refusal names the part that failed.
- **R6. A proof niwa can't check.** When niwa can't read the pull request (the
  repository isn't on github.com, no credential reaches it, the forge answers
  that it doesn't exist or isn't visible, or the forge can't be reached), the
  release is refused by default and the refusal says why it couldn't be
  checked. The person may make the same release again with an explicit
  acknowledgement that it is unchecked; niwa then records it as unchecked,
  with the reason. The acknowledgement applies to that one item only.
- **R7. The release covers one commit.** A release matches its item only
  while the item's ref still points at the commit it was made for. When the
  branch moves, or the detached HEAD changes, the release no longer applies
  and the item is judged as before.
- **R8. Every removal path honours a release.** The automatic reap, `niwa
  retire`, `niwa cleanup`, `niwa destroy`, and the forced destroy of a session
  whose worktree is gone treat a released item as held, at the point where
  each would otherwise keep or refuse for that item. Nothing else changes: a
  repository that keeps for another reason (an unreachable clone URL, a dirty
  work tree, a stash, untracked files, another unreleased branch) still keeps
  or refuses, naming that reason.
- **R9. Only niwa-written releases count.** A release record counts only when
  niwa wrote it and its own record of that write vouches for it, the way a
  retire mark counts. A file the instance's own agent writes in the same
  place releases nothing.
- **R10. The release names who made it.** The release record names who made
  the release, in the attribution niwa records for other facts that loosen
  removal, and the niwa version that wrote it.
- **R11. A place for an authorization check.** The release command asks one
  authorization check before it writes the record. In this version the check
  allows every caller that can run the command; the check's input carries the
  item, the proof and who is asking, so a later policy can refuse.
- **R12. The removal's record.** When an instance holding a released item is
  removed, niwa writes a removal record outside the instance that lists every
  released item it let go: repository, ref or detached HEAD, commit, proof,
  whether it was checked (and why not, when not), who released it, and when.
  The record outlives the instance for at least 30 days, and a niwa command
  can show it.
- **R13. Results name released items.** The result of a removal that let a
  released item go names it in its human output and in its JSON document, in
  a member of its own, separate from losses. A released item never appears as
  a loss. A refusal or a kept unit that still holds a released item names the
  release beside its other evidence.
- **R14. A refusal tells the two kinds apart.** When the scan or the rule
  keeps for a branch whose commits a remote held at some point (its remote
  branch was deleted or diverged, or its pull request merged without it
  landing by content), the refusal says the work was pushed but niwa couldn't
  match it to the default branch by content, and points at the release route
  for that item. Work no remote ever held keeps the "isn't pushed" wording and
  is not pointed at the release route.
- **R15. A suggested proof.** When niwa already found a merged pull request
  for the refused branch by its head branch name, the refusal names that pull
  request as a candidate proof. It never releases on that finding itself.
- **R16. A release can be withdrawn and listed.** A person can list the
  releases an instance holds and withdraw one before removal. Withdrawing a
  release puts the item back under the ordinary checks.

### Non-functional

- **R17. Bounded forge reads.** Each forge call a release makes is bounded in
  time (no more than 20 seconds) and in response size, and a release makes no
  more than a small fixed number of calls. A call that runs out of time or
  size reads as "couldn't check" (R6), never as a pass.
- **R18. Credentials as removal reads them.** The release command takes its
  forge credential the way niwa's removal scan does (from the environment, or
  `gh` found outside the workspace), and never prints it.
- **R19. No forge call at removal time.** A removal honours a release from
  its record alone. The automatic reap makes no new network call because of a
  release.
- **R20. Documented.** The release command, the proof it accepts, the
  unchecked acknowledgement, the removal record and the new refusal words are
  documented in niwa's user guides and in the program-results guide.

## Acceptance Criteria

- [ ] In a functional test, an instance holds one branch that is a prefix of
      a pull request which was squash-merged after later commits rewrote the
      same lines, and whose remote branch was deleted. `niwa cleanup` refuses
      the instance and names that branch, with wording that says the work was
      pushed but not matched by content.
- [ ] Releasing that branch by naming the merged pull request succeeds, and
      the next `niwa cleanup` removes the instance; its JSON result lists the
      released item with its commit and the pull request, and lists no loss
      for it.
- [ ] After that removal, the removal record is readable through a niwa
      command and names the repository, the branch, the commit, the pull
      request, that it was checked, and who released it.
- [ ] Naming a merged pull request that doesn't contain the branch's commit
      is refused, the refusal says the commit isn't in that pull request, no
      release record is written, and `niwa cleanup` still refuses naming the
      branch.
- [ ] Naming an open or closed-unmerged pull request is refused, saying it
      isn't merged.
- [ ] Naming a merged pull request from another repository is refused, saying
      it belongs to another repository.
- [ ] With two unsaved branches in one instance, releasing one leaves
      `niwa cleanup` refusing and naming only the other.
- [ ] A release whose pull request can't be read (a fake forge that answers
      404, or a repository not on github.com) is refused by default with the
      reason; repeated with the unchecked acknowledgement, it is recorded as
      unchecked with that reason, and the removal record says unchecked.
- [ ] After a release, a new commit on the released branch makes the release
      stop applying: `niwa cleanup` refuses naming the branch again.
- [ ] The automatic reap, given a unit whose only unique item is a released
      branch, removes the unit and writes the removal record naming the item;
      a unit with a released branch and a dirty work tree is kept for the
      dirty work tree.
- [ ] `niwa destroy` and `niwa retire` honour a release in the same scenario
      the cleanup test uses.
- [ ] A release record written into `.niwa` by something other than niwa (no
      matching entry in niwa's record of its writes) releases nothing.
- [ ] A branch no remote ever held is refused with the "isn't pushed" wording
      and with no pointer to the release route.
- [ ] When the forge lookup by head branch found a merged pull request for a
      refused branch, the refusal names that pull request as a candidate
      proof, and the branch still refuses until a release is made.
- [ ] Listing an instance's releases shows each release; withdrawing one makes
      the next cleanup refuse for that item again.
- [ ] No removal command gains a flag for releases, and `--discard-unpushed`
      behaves as before.
- [ ] A forge call that doesn't answer within 20 seconds makes the release
      read as "couldn't check", not as a pass.
- [ ] The release command asks the authorization check before writing; a test
      that makes the check refuse sees the release refused and no record
      written.

## Out of Scope

- **Who may release.** Which callers may make a release belongs with who may
  approve a teardown, decided separately. This version leaves a check in
  front of the record (R11) and lets every caller through.
- **Making hand removal as strict as the reap.** Holding `niwa cleanup` and
  `niwa destroy` to the removal rule follows once this route has reached
  hosts.
- **Any whole-instance or whole-repository waiver.** `--discard-unpushed`
  is unchanged and nothing here adds a setting or flag that waives the check
  for more than one item.
- **Recognising the squash case unasked.** niwa doesn't release on its own
  when it finds a merged pull request by head branch; it only suggests it
  (R15). Making the automatic checks recognise this shape is separate work.
- **Items without a commit on the forge.** Uncommitted changes, stashes,
  untracked files, tags and files outside a repository can't be released.
- **Other forges.** A pull request on another forge can be named only as an
  unchecked release (R6); no other forge's API is added.
- **Rewriting the content check.** The content check in the scan and the rule
  stays as it is.

## Known Limitations

- A commit that was force-pushed out of a pull request before it merged is not
  one of its commits, so a branch whose tip was dropped that way can't be
  released on that pull request; it needs the unchecked acknowledgement.
- A pull request merged into a branch other than the default branch (a
  stacked pull request) doesn't satisfy R4, even when that branch later
  merged into the default branch. The person names the pull request that
  merged into the default branch, when its commits include the item's
  commit, or makes an unchecked release.
- Without a credential, the forge answers "not found" for a private
  repository's pull request, which niwa can't tell apart from a pull request
  that doesn't exist. Both read as "couldn't check" (R6).
- Who released an item is only as reliable as niwa's attribution of its
  caller. Until niwa places its caller beyond its environment, an agent that
  hides its identity can be recorded as a person.

## Decisions and Trade-offs

- **A separate release command, not a cleanup flag.** A flag on `niwa
  cleanup` would serve cleanup only; the reap and retire would need a second
  route, and a release made during one cleanup attempt would be lost when
  that attempt refused for another item. A record made ahead of removal is
  honoured by every path and survives between attempts. Rejected: a
  repeatable per-item flag on `niwa cleanup` and `niwa destroy`.
- **Check at release time, honour at removal time.** The automatic reap has
  no forge client and makes only git calls today. Checking once, when the
  person names the proof, and pinning the release to the commit (R7) gives
  the same assurance without a forge dependency in the removal rule.
  Rejected: re-checking the pull request at every removal.
- **Ancestor of the pull request's head counts as one of its commits.** The
  forge lists at most 250 commits of a pull request in one answer. Asking
  whether the commit is an ancestor of the pull request's last head commit,
  and not already on the base, answers the same question for a pull request
  of any size. Rejected: reading the commit list and refusing past its cap.
- **A release with no proof is not allowed; one niwa can't check is allowed
  only on an explicit, per-item acknowledgement.** The person must always say
  where the content is. When niwa can check, the forge decides. When it
  can't, refusing outright would push people on other forges, or without a
  credential, back to `--discard-unpushed`, which is what this work exists to
  avoid; accepting silently would let a mistyped number release real work.
  An acknowledgement that names one item, recorded as unchecked with its
  reason, keeps the release narrow and visible. Rejected: refusing every
  unchecked release; accepting unchecked releases without acknowledgement.
- **A fork's parent counts as the same repository.** A pull request from a
  fork merges into the parent, so requiring the fork's own repository would
  refuse every fork workflow. The parent is read from the forge, never from
  the person's input. Rejected: same repository only.
- **The removal record lives outside the instance.** A release record inside
  the instance, and niwa's record of its writes, are removed with the
  instance, and no removal records what it removed today. The removal record
  has to sit where the instance's removal doesn't reach. The design picks the
  place.
- **Refusal wording follows what the scan already knows.** The scan already
  tells "no remote ever held this" apart from "a remote held it once"; the
  rule's evidence doesn't yet. Both get the second kind's wording and the
  pointer to the release route.
- **Answers to the brief's open questions.** A release whose proof niwa can't
  check is allowed only with the per-item acknowledgement, and its record
  says unchecked (R6). A release covers only the commit it was made for and
  stops applying when the branch moves (R7).
