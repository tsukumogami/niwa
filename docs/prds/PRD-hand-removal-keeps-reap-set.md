---
schema: prd/v1
status: In Progress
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
absorbed:
  - docs/briefs/BRIEF-hand-removal-keeps-reap-set.md
---

# PRD: hand-removal-keeps-reap-set

## Status

In Progress

Absorbed [BRIEF-hand-removal-keeps-reap-set](docs/briefs/BRIEF-hand-removal-keeps-reap-set.md); carried in Absorbed Brief.

## Absorbed Brief

This PRD absorbed the feature's brief, which framed why the work matters
before any requirement was written.

**The problem.** niwa removes instances along two routes that judge them
differently. The automatic reap asks the removal rule, which reads every
ref, files outside any repository, ignored files the workspace marks
unique and index flags. `niwa cleanup` and `niwa destroy` ask a thinner
scan, so work reap would keep is deleted by hand without a word, a typed
name at a terminal goes past what the scan does find, and a directory
niwa doesn't list goes with a workspace root unread.

**The outcome.** A person who removes an instance by hand gets at least
the protection the automatic reap gives: every instance reap would keep is
refused on default flags and each held item is named with reap's reason,
and an instance holding nothing goes as it does today. A coordinator
tearing down a finished worker acts on a refusal without a waiver: it
pushes the work, or releases an item whose content is already on the forge
(a branch whose pull request was squash-merged, say) with
`niwa release add`, and retries unforced. A refusal after that is a defect
to report, not a reason to force.

**The boundary.** Worktree removal, how a release by proof is checked, the
split between "held" and "couldn't check", how session liveness is read,
teardown scripts outside niwa and half-deleted directories are other work;
Out of Scope below lists them.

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
- Nothing hand removal refuses today stops being refused, except an item
  the person released by proof, which every route now honors.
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

Terms used below. **Held item**: anything the removal rule's checks named
in R1, or the hand-removal scan, keep an instance for. **Default flags**:
no `--force` on destroy and no `--discard-unpushed` on cleanup. **At a
terminal**: stdin is a terminal (tests use a pseudo-terminal). **Refuse**:
exit with the refusal exit status the program results guide
(`docs/guides/program-results.md`) gives cleanup's refusals today, remove
nothing, and print the refusal. **Provisioning output**: the files and
directories the workspace's configuration has niwa write at an instance's
top level, the same set niwa records as an instance's managed files when
it provisions one.

### Functional

**R1. One judgment for hand removal.** Before removing an instance,
`niwa cleanup` and `niwa destroy` on default flags (one named instance,
the instance chosen from the pick at a root, and each instance under
`--workspace`) apply these checks of the removal rule to it: the
repository check (every ref, worktree HEAD, stash, status including
ignored files the workspace marks unique, index flags), the outside check
(files outside every repository that aren't provisioning output), the
records check's reading of the instance's own `.niwa` state, and the hold
marker (`.niwa/dispatch-retain`). The records check keeps an instance
whose `.niwa` directory or `.niwa/pids` can't be read; a missing launch
record doesn't keep a hand removal, since the person names the instance.
An instance any of these keeps is refused.

**R2. Nothing the scan finds loosens.** Every loss kind the hand-removal
scan reports today still refuses on default flags: `dirty`, `untracked`,
`unpushed`, `local-only`, `unlanded`, `unverified`, `stash`, `detached`,
`external-wt` and `scan-error` (a branch whose pull request merged or
closed without its commits, a branch the forge couldn't be asked about, a
linked worktree outside the instance, and a repository the scan couldn't
read). An instance is refused when the scan or the rule keeps it.

**R3. The five holdings.** On default flags, cleanup and destroy refuse,
and name, each of: a local tag on a commit no branch or remote holds; an
ignored file matching a pattern the workspace's removal settings mark
unique; a file in the instance outside every repository that isn't
provisioning output; a tracked file whose edit is hidden by a
skip-worktree or an assume-unchanged flag; and a commit in a review
instance's pull-request clone that the pull request's recorded head
(R6) doesn't hold.

**R4. Named with reap's words.** For each check of the rule that keeps
the instance, the refusal prints one line holding the check's name (the
rule's own names: `repository`, `outside`, `records`, `hold`) and
the exact evidence text the rule produced, the same text the rule's kept
line in `niwa reap` carries for that instance. Every keeping check gets a
line, not only the first. Items only the hand-removal scan finds keep the
scan's current wording.

**R5. Machine-readable refusal.** Under `--json`, a destroy refusal for
held items uses the reason word `unpushed-work` and the `losses` array
that cleanup's refusal uses today. Each rule keep is one entry of kind
`held`, with the fields `check` (the check's name), `evidence` (the
evidence text) and `paths` (the paths the check named, relative to the
instance). Cleanup's refusal gains the same `held` entries. The program
results guide documents the kind and its fields.

**R6. Review pull-request clones.** A review instance's pull-request
clone is judged one way by reap's rule, destroy, cleanup, `niwa watch
discard`, and the rollback niwa runs when Claude Code refuses to launch a
review session: a commit that the pull request's recorded head holds is
not the person's work; anything else in the clone (a commit beyond that
head, a stash, a dirty, untracked or index-hidden file) is judged as in
any repository. The recorded head is a record niwa writes outside the
instance for this purpose, keyed by the instance (the design names it), so
the session under review can't change it through the instance. The record
is trusted as far as niwa's host store is: a process that can write
`~/.niwa/` could forge a head that covers its own commit and let a removal
take it, the same exposure releases carry, and a workspace that runs agents
denies them writes there. A review instance created before
this change has no such record. When no recorded head can be
read, the whole clone is judged as in any repository, which keeps. The
rollback niwa runs when a review stage fails for any other reason keeps
the instance for inspection, as it does today.

**R7. The recorded head outlives the review.** niwa keeps a review
instance's recorded head for as long as the instance exists, including
after a `niwa watch discard` the rule refused, and records the new head
before it fetches a new head into the clone, so a commit niwa fetched is
never read as the reviewer's.

**R8. Unlisted directories.** Destroying a workspace, and destroying an
empty workspace root (one niwa lists no instance under), read every directory directly under the root that
niwa doesn't list as an instance before removing the root. A directory
holding a held item, or a file that isn't provisioning output, keeps the
root: the command refuses, names each such directory and its held items,
and removes nothing. A directory that can't be read keeps the root the
same way. A directory holding only clean, pushed clones and provisioning
output goes with the root, as today.

**R9. Terminal confirmation.** Typing the instance name at a terminal no
longer confirms past a held item: on default flags, destroy refuses held
items at a terminal as it does without one (apart from R11's last line),
and prints no
instance-name prompt. Two confirmations stay as they are: choosing an
instance from the pick at a root, and the workspace name `--workspace`
asks for (typed, or given with `--confirm`). They confirm the target, and
a held item still refuses after either.

**R10. The waivers.** `niwa destroy --force <instance>` and `niwa cleanup
--discard-unpushed` stay, and waive every held item R1 to R3 would refuse
in the instance they remove. Before removing, each prints every item it
waived, one line each, worded as the refusal would have worded it, and
the removal record lists them. Neither waives: the instance lock another
niwa command holds; the job-directory check (every session's Claude Code
job directory must resolve under the jobs root and contain no link, pipe
or socket). What each waives about a running session stays as today:
cleanup's waiver doesn't waive it, and destroy's `--force` does, as it
does today. `--workspace` takes no
waiver, as today.

**R11. The refusal names the next step.** A refusal for held items ends
with what makes the instance safe to remove, per kind of item present:
push the branch or tag; release a branch or detached HEAD whose content
is already on the forge with `niwa release add`; copy an outside, ignored
or index-hidden file somewhere durable and delete it from the instance;
commit or copy out a dirty or untracked file or a stash; remove
`.niwa/dispatch-retain` once whatever placed it is done; push a review
clone's commit to the pull request's branch or copy it out; for an
unlisted directory, the same steps inside it, or remove it by hand once
read; for unreadable settings or state, fix what the refusal names.
When stdin is not a terminal, the refusal doesn't mention `--force` or
`--discard-unpushed`. When it is, one last line names the waiver as the
person's own decision.

**R12. Releases everywhere.** Every hand removal reads the instance's
releases, `--workspace` included. A branch or detached HEAD released with
`niwa release add` doesn't refuse any route, and the removal record names
the release.

**R13. Running from inside.** `niwa destroy` run with no argument from a
shell whose working directory is inside the instance still works: the
shell that ran niwa and niwa's own process chain aren't read as a live
process in the instance. An instance holding a held item is refused for
that item, not for the shell.

**R14. Session checks stay with the commands.** The session checks cleanup
and destroy make today (a running session refuses; the
`[session.before_remove]` command's answer) stay as they are. Hand
removal doesn't add the rule's session-activity keeps: a session recorded
in interactive mode, a wait record, or a person active in the session
within the rule's 72-hour activity window.

**R15. Instances holding nothing still go.** An instance with no held
item is removed by cleanup and by destroy on default flags, with no
prompt for a named instance.

### Non-functional

**R16. Stricter only.** No instance or directory that a hand-removal
route keeps today is removed by that route after this change, with two
named exceptions: a branch or detached HEAD the person released by proof,
which `--workspace` now honors as the other routes already do (R12); a
review instance holding only its pull request's fetched commits, which
the rule stops keeping (cleanup, destroy and discard already remove it).
Nothing else.

**R17. Fail toward keeping.** When the rule can't read something it needs
(a repository, the workspace's removal settings, the recorded head, an
unlisted directory), the instance or directory is kept and the reason
named in the refusal.

**R18. No new configuration.** No new workspace key and no new command
flag.

**R19. Testable in scratch.** Every acceptance criterion below runs
against throwaway instances under a scratch workspace root, without
touching a real workspace or the network beyond a local bare remote.

## Acceptance Criteria

Each criterion runs against a scratch workspace root, with a local bare
repository as the clones' remote. "Refuses" means exits with the refusal
status, removes nothing, and leaves the instance or root on disk. "Names"
means the refusal's text contains the item's name (the tag, branch, file
path or commit) and its repository's path relative to the instance.

Five holdings, three routes:

- [ ] An instance whose only held item is a local tag on a commit no
  branch or remote holds: `niwa cleanup` and `niwa destroy <instance>`
  (default flags, no terminal) each refuse and name the tag; the removal
  rule, asked as reap asks it, keeps the instance, and the evidence line
  destroy and cleanup print for the repository check equals the line
  reap's kept output carries.
- [ ] The same, separately, for: an ignored file matching a pattern the
  workspace's removal settings mark unique; a file `notes.txt` at the
  instance's top level; a tracked file edited under a skip-worktree flag;
  a tracked file edited under an assume-unchanged flag; and a review
  instance whose pull-request clone holds one commit on top of the
  recorded head.
- [ ] An instance holding both a local-only tag and an outside file: the
  refusal prints a line for the repository check and a line for the
  outside check.

Review clones:

- [ ] A review instance whose pull-request clone holds only the fetched
  head: cleanup, destroy on default flags and `niwa watch discard` each
  remove it, and the rule, asked as reap asks it, doesn't keep it.
- [ ] A stopped review instance whose pull-request clone holds only the
  recorded head: `niwa reap` removes it. The same instance whose clone
  also holds a reviewer's commit is kept, and reap's keep line names the
  repository check.
- [ ] A review instance whose clone holds a stash, and one whose clone
  holds an untracked file: cleanup and destroy each refuse and name it.
- [ ] A review instance whose clone holds a reviewer's commit: `niwa
  watch discard` refuses it, and the recorded head is still readable
  after the refusal.
- [ ] A review continued onto a new pull-request head: the recorded head
  names the new head before the clone holds it, and destroy then removes
  the instance.
- [ ] A review instance whose recorded head was deleted: cleanup and
  destroy refuse it and name the pull-request clone.

Unlisted directories:

- [ ] A root holding one clean instance and a directory with a clone and
  no instance marker, the clone holding an unpushed commit: `niwa destroy
  --workspace --confirm <name>` refuses and names the directory and the
  commit.
- [ ] The same root with that directory's clone clean and pushed and only
  provisioning output beside it: the workspace destroy removes the root.
- [ ] The same root with the clone clean and a `notes.txt` in the
  directory: the workspace destroy refuses and names `notes.txt`.
- [ ] The same root with the directory unreadable (mode 000): the
  workspace destroy refuses and names the directory.
- [ ] An empty root holding only an unmarked directory whose clone has an
  unpushed commit: `niwa destroy` at the root refuses and names the
  commit.

Confirmation and waivers:

- [ ] At a pseudo-terminal, `niwa destroy <instance>` on an instance with
  an unpushed branch refuses, names the branch, and prints no prompt for
  the instance name.
- [ ] At a pseudo-terminal at a root with two instances, `niwa destroy`
  still asks which instance to remove; choosing one holding an unpushed
  branch then refuses.
- [ ] `niwa destroy --workspace` without `--confirm`, at a
  pseudo-terminal, still asks for the workspace name; with every instance
  clean, typing it removes the root.
- [ ] `niwa destroy --force <instance>` on an instance holding a
  local-only tag and `notes.txt` removes it, prints one waived line for
  each, and its removal record lists both; `niwa cleanup
  --discard-unpushed` does the same.
- [ ] `niwa destroy --force <instance>` while another niwa command holds
  the instance's lock refuses.
- [ ] `niwa destroy --force` with `--workspace` is refused, as today.

Next steps:

- [ ] Without a terminal, a refusal for an unpushed branch names pushing
  and `niwa release add`; for a local-only tag names pushing the tag; for
  `notes.txt`, an ignored-unique file and an index-hidden file names
  copying it out and deleting it; and none of them contains `--force` or
  `--discard-unpushed`.
- [ ] At a pseudo-terminal, the same refusal for an unpushed branch ends
  with one line naming `--force`.

Releases, sessions and the rest:

- [ ] After `niwa release add` releases the only held branch: destroy on
  default flags removes the instance and its removal record names the
  release; the same for cleanup; the same for `--workspace`. An instance
  with one released and one unreleased branch is still refused under
  `--workspace`, naming the unreleased one.
- [ ] `niwa destroy` with no argument, run from a shell whose working
  directory is inside an instance holding nothing, removes it; the same
  from inside an instance holding an unpushed branch refuses and names
  the branch, not a process.
- [ ] An instance whose dispatched session is recorded in interactive
  mode and was active an hour ago, holding nothing: destroy on default
  flags removes it. An instance whose session Claude Code lists as
  running: destroy refuses and names the session.
- [ ] An instance holding `.niwa/dispatch-retain`: cleanup and destroy
  refuse and name the hold.
- [ ] An instance whose `.niwa/pids` is a file it can't read: cleanup and
  destroy refuse and name the records check. An instance with no launch
  record and nothing held: both remove it.
- [ ] `niwa destroy --force <instance>` on an instance whose session job
  directory holds a symbolic link refuses, as today.
- [ ] Each loss kind the scan reports today (`dirty`, `untracked`,
  `unpushed`, `local-only`, `unlanded`, `unverified`, `stash`,
  `detached`, `external-wt`, `scan-error`), set up one per instance,
  still refuses destroy on default flags and cleanup.
- [ ] `niwa destroy --json <instance>` and `niwa cleanup --json` refusing
  a local-only tag each print a refusal document with reason
  `unpushed-work` and a `losses` entry of kind `held` whose `check` is
  `repository` and whose `evidence` equals the rule's; the program results
  guide lists the `held` kind and its fields.
- [ ] A workspace whose `[session.removal]` settings are invalid: cleanup
  and destroy on default flags refuse and name the invalid settings. A
  repository whose `.git` can't be read: they refuse and name the
  repository.
- [ ] An instance holding nothing: cleanup and destroy on default flags
  each remove it and exit 0.
- [ ] `niwa destroy --help` and `niwa cleanup --help` list the same flags
  as before the change.

## Out of Scope

- Removing a worktree, by command, by the session-end hook or as the
  rollback of a failed setup; that is separate work in flight, and this
  feature doesn't change worktree removal. It does change how reap judges
  an instance that holds linked worktrees: reap counts each one as a
  repository, as destroy and cleanup do, so an instance whose only extra
  content is a clean linked worktree is removed rather than kept.
- How a release by proof is checked and recorded, and releasing anything
  but a branch or detached HEAD (a tag, a file).
- Splitting a refusal into "held" and "couldn't check", and how reap
  counts its keeps in its summary line.
- How niwa reads whether a session is still running, and how a dead
  session's unfinished run stops holding its instance.
- Teardown scripts outside niwa, and how they call niwa.
- Retrying a directory a failed removal left half-deleted.
- A waiver for `--workspace`: a person who wants to remove held work in a
  workspace removes those instances one by one first, with
  `niwa destroy --force <instance>`.

## Known Limitations

- Review instances created before this change have no lasting recorded
  head once their staged record is gone; cleanup and destroy refuse them
  until a person waives the clone (`niwa destroy --force` or `niwa cleanup
  --discard-unpushed`).
- An unlisted directory has no record of what niwa wrote in it, so
  provisioning output there is read from the workspace's configuration as
  it is now; a file an older configuration wrote keeps the root.
- Hand removal reads more than it did, so a destroy of an instance with
  many repositories takes longer than it does today.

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

**Cleanup removes one session's instance.** The absorbed brief's story of
cleaning up "a whole workspace" doesn't match `niwa cleanup`, which takes
one session target. The stories here use cleanup as it is.
