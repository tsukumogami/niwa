---
schema: prd/v1
status: Draft
problem: |
  `niwa cleanup` and an unforced `niwa destroy` judge an instance with the
  hand-removal scan, which reads less than the removal rule reap uses. A
  local tag on a commit nothing else holds, an ignored file the workspace
  marks unique, a file outside any repository, an edit hidden by an index
  flag and a reviewer's own commit in a review's pull-request clone are
  deleted without a word; at a terminal, typing the instance name goes past
  what the scan does find; and destroying a workspace root removes
  directories niwa doesn't list without reading them.
goals: |
  Removing an instance by hand keeps at least what the removal rule keeps.
  On default flags cleanup and destroy refuse every held item, name it with
  the rule's own words, and never remove a directory unread. A refused
  person or coordinator is told what makes the instance safe to remove, and
  an instance that holds nothing goes as it does today.
upstream: docs/briefs/BRIEF-hand-removal-keeps-reap-set.md
---

# PRD: hand-removal-keeps-reap-set

## Status

Draft

## Problem Statement

niwa removes instances along two routes that judge them differently. The
automatic reap, a failed dispatch's rollback and `niwa watch discard` ask
niwa's removal rule. The rule reads every ref in every repository, the
instance's files outside any repository, ignored files the workspace's
removal settings mark unique, and the index flags that hide an edit from
`git status`, and keeps the instance when any of them holds something no
remote has. `niwa cleanup` and `niwa destroy` ask the hand-removal scan
instead, which reads dirty and untracked files, local branches, stashes and
a detached HEAD, and nothing else.

Four things follow, each reproducible in a scratch workspace today.

- **Work the scan never reads is deleted.** A local tag on a commit no
  branch or remote holds, an ignored file the workspace marks unique, a
  notes file written beside the repositories, and an edit hidden by a
  skip-worktree flag all go without being named, from cleanup and from an
  unforced destroy alike.
- **A review's pull-request clone is skipped entirely.** The hand-removal
  scan leaves out a review instance's pull-request clone, because every
  commit in it reads as unpushed. A commit the reviewer made there on top
  of the pull request is deleted with it. The rule judges the same clone
  like any other repository and keeps every review instance, new commit or
  not, because the clone has no remote.
- **A terminal confirms past what the scan finds.** When the scan does find
  something, `niwa destroy` at a terminal lists it and goes ahead once the
  person types the instance name. `niwa destroy --workspace` always goes
  ahead once the workspace name is typed or passed with `--confirm`, and
  its scan doesn't read releases.
- **Directories niwa doesn't list go unread.** A directory an interrupted
  provision or destroy left under a workspace root has clones but no
  instance marker. Destroying the workspace, or destroying an empty root,
  removes it with the root without reading it.

The two routes also disagree in their words: the scan names a loss with
its own kind (`unpushed`, `untracked`), reap names a keep with its check
(`repository check: commits the clone URL does not show`), so nobody can
compare a refusal with reap's answer for the same instance.

This matters now because coordinators are moving off `--force` and onto
niwa's own unforced answer. Once they rely on that answer, a check that is
thinner than reap's is the one place left where a careful teardown loses
work.

## Goals

- On default flags, every hand removal (cleanup, destroy of one instance,
  the pick at a root, the empty root and the whole workspace) refuses
  every instance holding something the removal rule keeps, and names each
  held item with the check and evidence reap would print for it.
- Nothing hand removal refuses today stops being refused.
- A directory under a workspace root that niwa doesn't list is read before
  any removal that would take it, and kept with its held work named.
- A reviewer's own commit in a review's pull-request clone is held work for
  every route; the pull request's own fetched commits are not.
- A refusal tells the caller what makes the instance safe to remove, and
  an instance that holds nothing is removed as today.

## User Stories

- As a person at a terminal, I want `niwa destroy <instance>` to refuse an
  instance holding a local-only tag and name the tag and repository, so
  that I don't lose it by typing a name I typed out of habit.
- As a coordinator tearing down a finished worker without a terminal, I
  want an unforced destroy to refuse an unpushed commit and tell me that
  pushing it or releasing it by proof with `niwa release add` makes the
  instance safe, so that I retry unforced instead of reaching for `--force`.
- As a coordinator, I want a refusal for a file outside every repository
  to name the file, so that I can move it somewhere durable and retry.
- As a person cleaning up a finished session's instance with
  `niwa cleanup`, I want a review instance whose pull-request clone holds
  my own commit to be refused and named, while a review that holds only
  the pull request's commits is removed.
- As a person destroying a whole workspace, I want a leftover directory
  with clones and no instance marker to be read, and the destroy refused
  with its unpushed commit named, so that an interrupted provision's clone
  isn't lost with the root.
- As a person who has decided some held work can go, I want an explicit
  waiver that names everything it waived, so that the decision is mine and
  on the record, not a side effect of typing a confirmation.

## Requirements

### Functional

**R1. One judgment for hand removal.** Before removing an instance,
`niwa cleanup` and an unforced `niwa destroy` (one instance, the pick at a
root, and each instance under `--workspace`) apply the removal rule's
content checks to it: the repository check (every ref, worktree HEAD,
stash, status including ignored files the workspace marks unique, index
flags), the outside check (files outside every repository that niwa didn't
generate), the records check's readability of the instance's own niwa
state, and the hold marker. An instance any of these keeps is refused.

**R2. Nothing loosens.** Everything the hand-removal scan refuses today
still refuses: dirty and untracked files, local branches whose commits no
remote has, branches whose pull request merged or closed without them,
stashes, detached HEADs, linked worktrees outside the instance and scan
errors. Hand removal refuses when the scan or the rule keeps.

**R3. The five holdings.** On default flags, cleanup and destroy refuse,
and name, each of: a local tag on a commit no branch or remote holds; an
ignored file matching a pattern the workspace's removal settings mark
unique; a file in the instance outside every repository that niwa didn't
generate; a tracked file whose edit is hidden by a skip-worktree or
assume-unchanged flag; and a commit in a review instance's pull-request
clone that the pull request's recorded head doesn't hold.

**R4. Named with reap's words.** Each item the rule keeps is named, in the
refusal, with the check name and the evidence text the rule produced for
it, the same text `niwa reap` prints for that instance. Every keeping
check is named, not only the first. Items only the hand-removal scan finds
keep their current kind words.

**R5. Machine-readable refusal.** Under `--json`, a destroy refusal for
held work carries a reason word and the held items, as cleanup's refusal
does today. Each item the rule kept appears with its check name and
evidence. The reason words and fields are documented in the program
results guide.

**R6. Review pull-request clones.** A review instance's pull-request clone
is judged by every route that reads it (reap's rule, destroy, cleanup,
`niwa watch discard` and the rollback of a review launch Claude Code
refused) by one rule: a commit the recorded head
of the pull request holds is not the person's work; anything else in the
clone (a commit beyond that head, a stash, a dirty or untracked file) is
judged as in any repository. The recorded head is one niwa wrote outside
the instance, so the session under review can't change it. When no
recorded head can be read, the whole clone is judged as in any repository,
which keeps. The rollback of a review stage that failed for any other
reason keeps the instance for inspection, as it does today.

**R7. The recorded head outlives the review.** niwa keeps a review
instance's recorded head for as long as the instance exists, including
after a discard the rule refused, and updates it whenever it fetches a new
head into the clone, so a commit niwa fetched is never read as the
reviewer's.

**R8. Unlisted directories.** Destroying a workspace, or an empty workspace
root, reads every directory under the root that niwa doesn't list as an
instance before removing the root. A directory holding a repository with
held work, or a file niwa's provisioning doesn't write, is kept and named;
the root is then not removed, and the refusal says which directory kept
it. A directory holding only clean clones and what niwa's provisioning
writes is removed with the root, as today.

**R9. Terminal confirmation.** Typing the instance name at a terminal no
longer confirms past held work: on default flags, destroy refuses held
work at a terminal exactly as it does without one. A person at a terminal
still confirms which instance to remove (the pick at a root) and the name
of a workspace being destroyed (`--workspace`, typed or `--confirm`);
those confirm the target, not held work.

**R10. The waivers.** `niwa destroy --force` and `niwa cleanup
--discard-unpushed` stay, and waive everything R1 to R3 and R8 would
refuse, for the instance or directory they name. Each lists every item it
waived, with the same words a refusal would have used, before removing.
Neither waives the instance lock, another command's hold on the instance,
or the session job-directory check, as today.

**R11. The refusal names the next step.** A refusal for held work says,
per kind of item, what makes the instance safe to remove: push the branch
or tag; release a branch or detached HEAD whose content is already on the
forge with `niwa release add`; copy an outside, ignored or index-hidden
file somewhere durable and remove it from the instance. It doesn't offer a
waiver as the next step. The waiver is named only when stdin is a
terminal, as the person's own decision.

**R12. Releases everywhere.** Every hand removal reads the instance's
releases, `--workspace` included, so an item released with `niwa release
add` doesn't refuse any route, and the removal record names it.

**R13. Running from inside.** `niwa destroy` run from inside the instance
it removes still works: the shell that ran niwa, and niwa's own process
chain, aren't read as a live process in the instance.

**R14. Liveness stays with the commands.** The checks cleanup and destroy
already make about sessions (a running session refuses; the
`[session.before_remove]` command's answer) stay as they are. Hand removal
doesn't add the rule's idle-session keeps (a session in interactive mode,
a person active within the activity window), which exist for a removal no
person asked for.

**R15. Empty instances still go.** An instance whose repositories are
clean and pushed, with nothing else in it, is removed by cleanup and an
unforced destroy with no prompt beyond what the command asks today.

### Non-functional

**R16. Stricter only.** No instance or directory that some hand-removal
route keeps today is removed by that route after this change. Two narrow exceptions,
both instances holding nothing of the person's: the removal rule stops
keeping a review instance that holds only its pull request's fetched
commits (cleanup, destroy and discard already remove it today), and a
directory under the root that niwa doesn't list goes only after it has been
read and found to hold nothing.

**R17. Fail toward keeping.** When the rule can't read something it needs
(a repository, the workspace's removal settings, the recorded head, an
unlisted directory), the instance or directory is kept and the reason
named.

**R18. No new configuration.** No new workspace key or command flag.

**R19. Testable in scratch.** Every behavior is reachable from tests that
build throwaway instances under a scratch workspace root, without touching
a real workspace.

## Acceptance Criteria

Each criterion runs against a scratch workspace root built for the test.

- [ ] An instance whose only held item is a local tag on a commit no
  branch or remote holds: `niwa cleanup` and `niwa destroy <instance>`
  (no `--force`, no terminal) each exit non-zero, name the tag and its
  repository, and leave the instance on disk; `niwa reap` keeps the same
  instance and its kept line names the same tag.
- [ ] The same three commands, with the same outcome and matching named
  item, for each of: an ignored file matching a pattern the workspace's
  removal settings mark unique; a file in the instance outside every
  repository; a tracked file edited under a skip-worktree flag; and a
  review instance whose pull-request clone holds one commit on top of the
  recorded head.
- [ ] For each of those five, the evidence text destroy and cleanup print
  for the rule's keep is identical to the evidence text reap prints for it.
- [ ] A review instance whose pull-request clone holds only the fetched
  pull-request head is removed by `niwa cleanup` and by an unforced
  `niwa destroy`, and `niwa watch discard` removes it.
- [ ] A review instance whose recorded head was removed by hand: cleanup
  and an unforced destroy refuse it and name the pull-request clone.
- [ ] Under a scratch root holding one instance and a directory with a
  clone and no instance marker, where the clone has an unpushed commit:
  `niwa destroy --workspace --confirm <name>` exits non-zero, names the
  directory and the commit, and leaves the root and the directory on disk.
- [ ] The same root with the unmarked directory's clone clean and pushed,
  and nothing else in the directory but what provisioning writes: the
  workspace destroy succeeds and the root is gone.
- [ ] An empty workspace root holding only an unmarked directory with an
  unpushed commit: `niwa destroy` at the root exits non-zero and names the
  commit.
- [ ] An instance holding nothing: `niwa cleanup` and an unforced
  `niwa destroy` each remove it with exit 0.
- [ ] An instance with an unpushed branch, destroyed at a terminal: the
  command refuses and names the branch; typing the instance name is not
  offered and doesn't remove it.
- [ ] `niwa destroy --force` on an instance holding a local-only tag and an
  outside file removes it, and its output names both items as waived;
  `niwa cleanup --discard-unpushed` does the same.
- [ ] A refusal for an unpushed branch, run without a terminal, names
  pushing and `niwa release add` and doesn't mention `--force`; the same
  refusal at a terminal also names `--force` as the person's own choice.
- [ ] After `niwa release add` releases the only held branch, an unforced
  destroy, a cleanup, and a `--workspace` destroy of that instance each go
  ahead, and the removal record names the release.
- [ ] `niwa destroy` with no argument, run from a shell whose working
  directory is inside an instance holding nothing, removes it.
- [ ] Every item in the current hand-removal scan's kind list
  (dirty, untracked, unpushed, local-only, unlanded, unverified, stash,
  detached, external-wt, scan-error) still refuses an unforced destroy and
  a cleanup.
- [ ] `niwa destroy --json` refusing held work prints a refusal document
  with a reason word and one item per held thing, each rule keep carrying
  its check name and evidence.
- [ ] A workspace whose removal settings can't be read: cleanup and an
  unforced destroy refuse and name that reason.

## Out of Scope

- Removing a worktree, by command, by the session-end hook or as the
  rollback of a failed setup; that is separate work in flight, and this
  feature doesn't change worktree removal.
- How a release by proof is checked and recorded, and releasing anything
  but a branch or detached HEAD (a tag, a file).
- Splitting a refusal into "held" and "couldn't check", and how reap
  counts its keeps in its summary line.
- How niwa reads whether a session is still running, and how a dead
  session's unfinished run stops holding its instance.
- Teardown scripts outside niwa, and how they call niwa.
- Retrying a directory a failed removal left half-deleted.
- A waiver for `--workspace`: a person who wants to remove held work in a
  workspace removes those instances one by one first.

## Known Limitations

- Review instances created before this change have no lasting recorded
  head once their staged record is gone; cleanup and destroy refuse them
  until a person waives the clone with `--force`.
- An unlisted directory has no list of the files niwa generated in it, so
  telling provisioning output from a person's file there rests on what
  provisioning writes at an instance's top level; anything else keeps.
- Requiring the rule's checks makes an unforced destroy read more, so it
  takes longer on an instance with many repositories.

## Decisions and Trade-offs

**The commands apply the rule's content checks, not a widened scan.** The
alternative was to teach the hand-removal scan to read tags, ignored
files, outside files, index flags and the review clone. That would be a
second copy of every check the rule already has, and the two would drift;
later work that defines refusal verdicts once, and that retries half-removed
directories, needs one rule to build on. The scan stays only for what the
rule doesn't read (R2), so nothing loosens. The design decides how the
commands call the rule.

**A typed name no longer confirms past held work.** The brief left open
what a person at a terminal may still confirm past. Keeping the typed
name would leave the old gap open for anyone at a terminal, which is where
habitual confirmation happens. The person's waiver stays, but as an
explicit flag that lists what it waived (R10). Confirmation of the target
(which instance, which workspace) stays because it guards a different
mistake.

**Session-activity keeps stay with reap.** The rule keeps an idle
interactive session's instance, or one a person touched within the last
72 hours, because reap removes without anyone asking. A hand removal is
someone asking, and the commands already refuse a running session. Adding
those keeps would refuse a person removing their own worker and wouldn't
protect any work the content checks miss.

**One rule for the review clone, for every route.** Keeping destroy's
exclusion would leave a reviewer's commit unprotected; judging the clone
like any repository would make every review unremovable without a waiver.
Telling the pull request's commits from the reviewer's against a head niwa
recorded outside the instance protects the commit and lets an untouched
review go, and applying it everywhere keeps destroy, cleanup, discard and
the rule from disagreeing.

**Cleanup removes one session's instance.** The brief's story of
cleaning up "a whole workspace" doesn't match `niwa cleanup`, which takes
one session target. The stories here use cleanup as it is.
