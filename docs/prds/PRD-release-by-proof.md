---
schema: prd/v1
status: In Progress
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
absorbed:
  - docs/briefs/BRIEF-release-by-proof.md
source_issue: 685
---

# PRD: release-by-proof

## Status

In Progress

Absorbed [BRIEF-release-by-proof](docs/briefs/BRIEF-release-by-proof.md); carried in Absorbed Brief.

## Absorbed Brief

This PRD absorbed the feature's brief, which framed why the work matters before
any requirement was written.

**The problem.** Before niwa removes a finished instance it asks whether any
work in it exists nowhere else, and its content check misses a common shape: a
branch that is one commit of a pull request which was squash-merged after later
commits rewrote the same lines, with its remote branch deleted. niwa#685
records a drain where this kept almost every finished instance on two hosts.
The refusal calls the work unpushed and offers only `--discard-unpushed`,
which lets go of everything in the instance. The person can see where the
content went and niwa can usually check it, but nothing lets the two meet for
one item, and any tightening of hand removal would send more people to the
flag that waives everything.

**The outcome.** A refusal says whether an item isn't on the forge or is on the
forge but not matched by content. For the second kind the person names the
merged pull request that carried that one item; niwa checks it and refuses a
release the forge contradicts. Every other item is still judged, and after the
instance is gone a record says what was released, on what proof, whether niwa
checked it, and who released it.

**The journeys.** A person clears a squash-merged branch by naming its pull
request and the next cleanup removes the instance. A person who names the
wrong pull request is refused and the branch keeps holding the instance. A
person with two unsaved branches releases one and is still refused, by name,
for the other. The automatic reap later honours a release the same way cleanup
does.

**The boundary.** In: releasing one named item by naming where its content is,
the proofs that count and what happens when niwa can or can't check them, the
lasting record, the refusal wording, the fit with both removal engines, and a
place for an authorization check. Out: who may release, making hand removal as
strict as the reap, any whole-instance waiver, recognising the squash case
unasked, uncommitted work, and other forges' APIs.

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
- As a person whose repository lives on a forge niwa can't read, or who has
  no credential on this host, I want to release an item I know is merged by
  saying plainly that niwa couldn't check it, so that I'm not pushed to the
  flag that waives the whole instance, and the record shows the release was
  taken on my word.
- As a person who released a branch and left, when the automatic reap later
  reaches the unit, I want the reap to honour the release and record it, so
  that I don't have to come back and run cleanup by hand.
- As a person reviewing what niwa removed last week, I want to read which
  items were released, on what proof, whether niwa checked it, and who
  released them, so that a release can be audited after the instance is gone.
- As a program driving cleanups, I want the release and removal results as
  JSON with closed reason words, so that I can tell a contradicted proof from
  one niwa couldn't check without parsing prose.

## Requirements

Terms used below. An **item** is one local branch, or one worktree's detached
HEAD, in one repository inside one instance. An item is **unsaved** when the
removal rule or the unpushed-work scan keeps or refuses for it. A remote
**held** an item's branch when the branch has an upstream configured on one of
the repository's remotes, whether or not that remote branch still exists.

### Functional

- **R1. The release command.** `niwa release add <instance> --repo <path>
  (--branch <name> | --detached <worktree-path>) --pr <proof> [--unchecked]`
  makes a release. `<instance>` is taken the way `niwa cleanup` takes it;
  `--repo` is the repository's path inside the instance; `--branch` names a
  local branch and `--detached` names the worktree whose detached HEAD is the
  item. The release is pinned to the commit the item points at when the
  command runs. Exactly one of `--branch` and `--detached` is given; both or
  neither is a usage error. A repository, branch or worktree the instance
  doesn't have is refused with `release-item-unknown`. The command doesn't
  ask whether the item is unsaved: a release for an item that is already
  held is recorded and changes nothing.
- **R2. Ahead of removal, not a removal flag.** `niwa release add` writes a
  release record and removes nothing: the instance's directory, repositories
  and refs are unchanged after it runs. `niwa cleanup`, `niwa destroy`,
  `niwa retire` and the reap gain no flag for releases.
- **R3. A release always names its proof.** A release with no `--pr` is
  refused with `release-no-proof`. `<proof>` is a pull request URL on
  github.com (`https://github.com/<owner>/<repo>/pull/<n>`), any other
  `https` URL (a pull or merge request on another forge, which niwa can't
  read, R6), or a bare number, read as a pull request in the repository the
  item's configured clone URL names. Anything else is refused with
  `release-proof-invalid`.
- **R4. What the check proves.** niwa accepts a pull request as proof when the
  forge says all of: it is merged; its base is the default branch of the
  repository the item's configured clone URL names, or of that repository's
  parent when the forge reports the configured repository as a fork; and the
  item's commit is one of the pull request's commits. The item's commit counts
  as one of its commits when it is an ancestor of, or equal to, the pull
  request's last head commit and isn't an ancestor of the pull request's base
  commit as the forge reports it. This holds for a pull request of any number
  of commits.
- **R5. A contradicted proof is refused.** When niwa reads the pull request
  and it fails R4, the release is refused, nothing is recorded, and the
  refusal names the failed part with one of: `release-not-merged`,
  `release-wrong-base` (merged into a branch other than the default branch),
  `release-other-repository`, `release-commit-not-in-pr`. A pull request
  the forge holds whose comparison with the item's commit fails because the
  forge doesn't know that commit is refused with `release-commit-not-in-pr`,
  not treated as a proof niwa can't check.
- **R6. A proof niwa can't check.** When niwa can't read the pull request,
  the release is refused with `release-unchecked` and one cause from the
  closed set `not-github` (the clone URL or the named pull request isn't on
  github.com), `access-denied` (the forge answered 401 or
  403, with or without a credential),
  `not-found` (the forge answered that the pull request doesn't exist or
  isn't visible), and `forge-error` (no answer within the time bound, an
  answer over the size bound, a server error, or a network failure). The same
  command repeated with `--unchecked` records the release as unchecked, with
  that cause, and the command's output names the release as unchecked with
  its cause. `--unchecked` applies only to the item that command names and
  never releases any other item, branch, repository or instance.
  `--unchecked` never overrides R5: a proof the forge contradicts stays
  refused.
- **R7. The release covers one commit.** A release applies only while the
  item still points at the commit it was pinned to. When the branch moves, is
  deleted, or the detached HEAD changes, the release no longer applies and the
  item is judged as before. A new `niwa release add` for the same item
  replaces the earlier release.
- **R8. Every removal path honours a release.** The automatic reap,
  `niwa retire`, `niwa cleanup`, `niwa destroy`, and the forced destroy of a
  dispatched session whose worktree is already gone treat an item whose
  release applies as held. Where the item's worktree is already gone, a
  release of its branch applies while the branch still points at the pinned
  commit. Nothing else changes: a repository that keeps or
  refuses for another reason (an unreachable clone URL, a dirty work tree, a
  stash, untracked files, another unsaved item) still does, naming that
  reason.
- **R9. Only niwa-written releases count.** niwa holds release records in
  its own host store, outside the instance directory. Nothing the released
  session, or the session whose instance is being removed, can write may
  create, alter or forge a release record or a removal record. For a
  session under niwa's gate, the gate refuses both a write to these records
  and a `niwa release add` or `niwa release withdraw`; under the documented
  sandbox write rule, the same writes are refused, including those of a
  niwa the session starts. `niwa release add` and `niwa release withdraw`
  also refuse with `release-inside-instance` when run from inside the
  instance they name or from a dispatched session. A file placed
  anywhere inside the instance releases nothing, and a record niwa can't read
  as its own (malformed, for another instance, or for an earlier instance of
  the same name) releases nothing; the item is judged as before.
- **R10. The release names who made it.** The release record holds
  `released_by`, in the attribution form niwa uses for facts that loosen
  removal: a kind of `person`, `agent` or `unknown`, the session when niwa
  knows it, and the evidence for the kind. The kind comes from where niwa
  places the caller; a caller niwa can't place gets the kind `unknown`
  written explicitly, never a missing field. It also holds the version of
  niwa that wrote it.
- **R11. A place for an authorization check.** `niwa release add` asks one
  authorization check before it writes the record. The check receives the
  item, the commit, the proof, whether it is unchecked, and `released_by`. In
  this version the check allows every caller. When the check refuses, the
  release is refused with `release-not-authorized` and nothing is written.
- **R12. The removal record.** When niwa removes an instance and lets a
  released item go, it writes a removal record outside the instance and the
  workspace's instance directories before it deletes the instance's files. It
  lists every released item it let go: repository, branch or detached HEAD,
  commit, proof, `checked` or `unchecked` with its cause, `released_by`, the
  release time and the removal time. A removal that refuses or keeps writes no
  record. When the removal record can't be written, the removal doesn't
  happen: the instance is kept and the result says the record couldn't be
  written, with the reason `removal-record-unwritten`. niwa keeps each removal record for at least 30 days and may delete
  it after that. `niwa release log [<instance>]` prints the records, most
  recent first, and two removals of instances that shared a name stay two
  records. `niwa release log <instance>` prints only that instance's
  records.
- **R13. Results name released items.** The result of a removal that let a
  released item go names it in its human output and in a `released` member of
  its JSON document, beside `losses`. A released item never appears in
  `losses`. A refusal or a kept unit that still holds a released item lists
  it under `released` too, so the person sees it isn't what keeps the unit.
- **R14. A refusal tells the two kinds apart.** When the scan or the rule
  keeps or refuses for a branch a remote held (its remote branch was deleted,
  or the remote branch doesn't contain the local tip), the refusal says the
  branch was "pushed but not matched by content" and names
  `niwa release add` for that item. This holds for the removal rule's kept
  evidence (reap and retire) as for the scan's refusal (cleanup and
  destroy). A branch no remote
  held, and a detached HEAD, keep the "isn't pushed" wording without that
  pointer.
- **R15. A suggested proof.** When the unpushed-work scan already found a
  merged pull request for a refused branch by its head branch name, the
  refusal names that pull request as a candidate proof; when several merged
  pull requests share the name, it names the most recently merged. The
  removal rule makes no forge call, so the reap's kept evidence names no
  candidate. niwa never releases on that finding by itself.
- **R16. Listing and withdrawing.** `niwa release list <instance>` prints the
  releases the instance holds and whether each still applies (R7).
  `niwa release withdraw <instance> --repo <path> (--branch <name> |
  --detached <worktree-path>)` removes one; the item is then judged as before.
  A release can be withdrawn whether or not it still applies, including one
  whose branch was deleted. Withdrawing a release that doesn't exist is
  refused with `release-item-unknown`.
- **R16a. JSON results.** Every `niwa release` command takes `--json` and
  prints one document of kind `niwa.release/v1` under the program-results
  rules; a refusal prints a `niwa.refusal/v1` document carrying the reason
  word.

### Non-functional

- **R17. Bounded forge reads.** `niwa release add` makes at most four forge
  calls. Each is bounded to 20 seconds and to 1 MiB of response. A call that
  passes either bound gives `release-unchecked` with cause `forge-error`,
  never a pass. The time bound can be shortened for tests.
- **R18. Credentials as removal reads them.** `niwa release add` takes its
  forge credential the way the unpushed-work scan does (`GITHUB_TOKEN`,
  `GH_TOKEN`, then `gh auth token` from a `gh` found outside the workspace),
  and never writes it to output, to the release record or to the removal
  record.
- **R19. No forge call at removal time.** Honouring a release reads only its
  record and the item's current commit. No removal path makes a forge call
  because of a release.
- **R20. Documented.** The `niwa release` commands, the proof they accept,
  `--unchecked`, the removal record, the `released` member and every reason
  word above are documented in niwa's user guides, and the reason words and
  document members in the program-results guide, which the existing page test
  keeps in step with the code.

## Acceptance Criteria

Each criterion runs in a functional test with a local bare repository behind
github.com and a fake forge, unless it says otherwise.

- [ ] An instance holds a branch whose tip is one commit of a pull request
      that was squash-merged after later commits rewrote the same lines, and
      whose remote branch was deleted. `niwa cleanup` refuses the instance,
      names the branch, carries "pushed but not matched by content", and
      names `niwa release add`.
- [ ] `niwa release add` for that branch naming the merged pull request by URL
      succeeds, and the instance's directory and refs are unchanged. The next
      `niwa cleanup` removes the instance; its JSON result lists the item
      under `released` with its commit and the pull request, its human output
      names the item, and `losses` doesn't list it.
- [ ] The same release naming the pull request by bare number succeeds.
- [ ] After that removal, with the instance directory gone,
      `niwa release log` prints a record naming the repository, the branch,
      the commit, the pull request, `checked`, a `released_by` whose kind is
      where niwa places the caller (`unknown` when it can't), and the niwa
      version `niwa version` prints.
- [ ] A removal record dated 29 days ago is still printed by
      `niwa release log`.
- [ ] Two removals of instances that shared a name print as two records,
      the later first; `niwa release log <instance>` for another instance
      prints neither.
- [ ] When the place the removal record goes is made unwritable,
      `niwa cleanup` keeps the instance and says the record couldn't be
      written, with the reason `removal-record-unwritten`.
- [ ] A `niwa cleanup` that refuses for another item writes no removal
      record.
- [ ] `niwa release add` with both `--branch` and `--detached`, or neither,
      exits with a usage error. `niwa release add` with no `--pr` is refused with `release-no-proof`;
      with `--pr not-a-pr` it is refused with `release-proof-invalid`; for a
      branch the repository doesn't have it is refused with
      `release-item-unknown`. None writes a record.
- [ ] Naming a merged pull request that doesn't contain the branch's commit is
      refused with `release-commit-not-in-pr`, writes no record, and the next
      `niwa cleanup` still refuses naming the branch.
- [ ] A pull request that is open, or closed without merging, is refused with
      `release-not-merged`.
- [ ] A pull request merged into a branch other than the default branch is
      refused with `release-wrong-base`.
- [ ] A merged pull request from a repository that is neither the clone URL's
      repository nor its parent is refused with `release-other-repository`.
- [ ] When the fake forge reports the clone URL's repository as a fork, a
      pull request merged into its parent's default branch that holds the
      commit is accepted.
- [ ] A commit that was already an ancestor of the pull request's base commit
      is refused with `release-commit-not-in-pr`.
- [ ] A pull request with 300 commits whose 10th commit is the item's tip is
      accepted.
- [ ] The fake forge answering 404 gives `release-unchecked` with
      `not-found`; answering 401, or 403 with a token set, gives
      `access-denied`; a clone URL not on github.com gives `not-github`; a
      500 gives `forge-error`. Each writes no record.
- [ ] A proof URL on another forge
      (`https://gitlab.example/o/r/-/merge_requests/4`) gives
      `release-unchecked` with `not-github`, and with `--unchecked` is
      recorded as unchecked with `not-github`.
- [ ] The 404 case repeated with `--unchecked` records the release as
      unchecked with `not-found`, and the command's output says unchecked
      and `not-found`; the removal record says `unchecked` and
      `not-found`. A second item in the same instance released without
      `--unchecked` against the same 404 is still refused.
- [ ] `--unchecked` with a proof the forge contradicts (an unmerged pull
      request) is refused with `release-not-merged`.
- [ ] A fake forge that stalls past a bound shortened for the test gives
      `release-unchecked` with `forge-error`; one that sends more than 1 MiB
      gives the same. The fake forge counts no more than four requests per
      release.
- [ ] After a release, a new commit on the branch makes
      `niwa release list` show the release as not applying, and
      `niwa cleanup` refuses naming the branch again. A second
      `niwa release add` at the new commit replaces the first, and
      `niwa release list` shows one release. Deleting a released branch
      leaves its release listed as not applying, and `niwa release withdraw`
      removes it.
- [ ] A detached HEAD in a linked worktree, at a commit of a merged pull
      request, released with `--detached` lets cleanup remove the instance;
      moving that HEAD to another commit after the release makes cleanup
      refuse again.
- [ ] With two unsaved branches in one instance, releasing one leaves
      `niwa cleanup` refusing and naming only the other, and the refusal lists
      the released one under `released`.
- [ ] The reap, given a unit whose only unsaved item is a released branch,
      removes the unit and writes a removal record naming the item. A unit
      with a released branch and a dirty work tree is kept for the dirty work
      tree, and its kept line lists the release under `released`.
- [ ] A unit with a released branch and a stash, and one with a released
      branch and untracked files, each make `niwa cleanup` refuse naming the
      stash or the files.
- [ ] `niwa destroy` and `niwa retire`, given an instance whose only unsaved
      item is a released branch, each remove the instance and write a removal
      record naming the item.
- [ ] The forced destroy of a dispatched session whose worktree is gone, whose
      branch is released, removes the session without refusing for that
      branch.
- [ ] `niwa release add` and `niwa release withdraw` run with the working
      directory inside the named instance, or with `NIWA_DISPATCH_ID` set,
      are refused with `release-inside-instance` and write nothing.
- [ ] niwa's gate, asked about a write to the release store or the removal
      store from a dispatched session, refuses it, and refuses
      `niwa release add` and `niwa release withdraw` from that session.
- [ ] A release store entry left from an earlier instance of the same name
      releases nothing for the new instance.
- [ ] A release record in the release store's format, placed inside the
      instance by hand, releases nothing: `niwa cleanup` still refuses naming
      the branch.
- [ ] For the squash-merged branch of the first criterion, the reap's kept
      line and `niwa retire`'s refusal both carry "pushed but not matched by
      content" and name `niwa release add`.
- [ ] A branch with no upstream on any remote is refused with the "isn't
      pushed" wording and no mention of `niwa release add`.
- [ ] When the fake forge has a merged pull request whose head branch is the
      refused branch's name, the refusal names that pull request as a
      candidate proof, and the branch still refuses until a release is made.
- [ ] `niwa release withdraw` removes a release, after which `niwa cleanup`
      refuses for that item again; withdrawing it a second time is refused
      with `release-item-unknown`.
- [ ] During `niwa cleanup`, `niwa destroy` and the reap of an instance with a
      released item, the fake forge records no request about that item's pull
      request.
- [ ] With `GITHUB_TOKEN` set to a known value, the value appears nowhere in
      `niwa release add`'s output, the release record or the removal record.
- [ ] No removal command accepts a release flag, and `--discard-unpushed`
      behaves as before.
- [ ] `niwa release add --json`, `list --json`, `withdraw --json` and
      `log --json` each print one `niwa.release/v1` document, and a refused
      `add --json` prints a `niwa.refusal/v1` document with the reason word.
- [ ] In a unit test, an authorization check that refuses makes
      `niwa release add` fail with `release-not-authorized` and write no
      record.
- [ ] The program-results page test passes with every new reason word and the
      `released` member documented, and the user guides describe each
      `niwa release` command.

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
  released on that pull request. The forge contradicts the claim, so
  `--unchecked` doesn't help either (R6); the branch stays refused.
- A pull request merged into a branch other than the default branch (a
  stacked pull request) doesn't satisfy R4, even when that branch later
  merged into the default branch. The person names the pull request that
  merged into the default branch when its commits include the item's commit;
  otherwise the item stays refused.
- Without a credential, the forge answers "not found" for a private
  repository's pull request, which niwa can't tell apart from a pull request
  that doesn't exist. Both read as `release-unchecked` with cause
  `not-found` (R6).
- A process running as the same user that neither niwa's gate nor a
  sandbox write rule covers can write niwa's host store, as it can write
  every other record niwa keeps there. The guarantee in R9 holds for
  sessions launched under the guard or the documented sandbox rules.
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
- **Refusal wording follows the branch's upstream.** The scan already tells
  "no remote ever held this" apart from "a remote held it once"; the rule's
  evidence doesn't yet. Both engines read the same fact, a configured
  upstream on one of the repository's remotes, and both give a held branch
  the "pushed but not matched" wording and the pointer to the release route
  (R14). Rejected: changing the wording in the scan only.
- **`--unchecked` covers what niwa can't read, never what the forge denies.**
  An acknowledgement that could override a contradicted proof would turn a
  mistyped number into a release. Rejected: one acknowledgement for both.
- **One `niwa release` command family.** `add`, `list`, `withdraw` and `log`
  sit under one name so the person finds the whole route in one help page,
  and no removal command grows a flag. Rejected: a flag on each removal
  command; a `niwa release <instance>` form, where an instance named `list`
  would be ambiguous.
- **Answers to the brief's open questions.** A release whose proof niwa can't
  check is allowed only with the per-item acknowledgement, and its record
  says unchecked (R6). A release covers only the commit it was made for and
  stops applying when the branch moves (R7).
