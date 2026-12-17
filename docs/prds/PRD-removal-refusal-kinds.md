---
schema: prd/v1
status: In Progress
problem: |
  niwa's removal commands (reap, destroy and cleanup) keep an instance for
  two different reasons and report both the same way. Sometimes they found
  work that would be lost. Sometimes a check couldn't run, and they can't
  tell. A failed fetch of the default branch prints as hundreds of unpushed
  commits and sends the person toward a discard option, a group-writable job
  directory refuses with no way out, and reap's summary counts a keep it just
  printed as zero.
goals: |
  Every removal answers one of three ways: removed, kept because named items
  are held, or kept because a named check couldn't run. The human text and
  the JSON tell them apart for all three commands. A could-not-check answer
  names the check and offers retrying; a held answer names the items and what
  makes them safe to remove. No refusal is left that names neither.
upstream: docs/briefs/BRIEF-removal-refusal-kinds.md
source_issue: 686
---

# PRD: removal-refusal-kinds

## Status

In Progress

## Problem Statement

niwa removes an instance by three routes: the background pass and `niwa reap`,
`niwa destroy`, and `niwa cleanup`. Each can decline, and a decline is one of
two different facts. Either niwa found something it would lose (an unpushed
commit, a hold marker, a file outside every repository, a running session), or
a check it needs couldn't run (the remote couldn't be reached, the forge
couldn't be asked, a directory couldn't be read). Today the code reports the
second as if it were the first, or reports it with no kind at all.

Four open issues show it. When the fetch of a remote's default branch fails,
the scan can't compare a clone's commits with the remote, so each one reads as
local, and a plain clone of main is refused as holding 581 unpushed commits
(tsukumogami/niwa#686). The refusal's text carries a caveat about the failed
fetch, but its kind is `unpushed`, and the refusal's next step is a discard
option. On a host whose default file mode is group-writable, Claude Code
creates every job directory group-writable, niwa's vet of the directory
refuses, and the refusal names no way forward
(tsukumogami/niwa#687). A branch on a fork whose pull request can't be found
in the parent repository is reported as `unverified` and blocks `niwa destroy`
as if work were at risk, though the only established fact is that the lookup
didn't finish (tsukumogami/niwa#331). And when the workspace's pre-removal
command keeps an instance during a reap, reap prints the keep and then
summarises `kept 0` (tsukumogami/niwa#1079).

Three people pay for this. A person reading the refusal reaches for a discard
option when nothing was found to discard, or can't find any next step. A
script reading the JSON has no member that separates held from could-not-check,
so it can't decide whether to stop or retry. A person watching reap can't
reconcile its summary with its own output.

The keep rules are settled and shipped: the removal rule, the hand-removal
scan that now also applies the rule's repository, outside, records and hold
checks, recorded pull-request heads, and worktree keeps. This PRD changes how a
keep is classified and worded. It doesn't change which instances are kept.

## Goals

- Every removal command answers one of three words: removed, held or
  could-not-check.
- A could-not-check answer never says work is unpushed and never offers
  discarding as the way out; it names the check, says why it failed and offers
  retrying.
- A held answer names every held item and what makes the instance safe to
  remove: push it, record it with `niwa release add`, copy it out, or remove
  the hold.
- A host whose default file mode is group-writable removes a finished
  session's instance without a refusal about the job directory's mode.
- The JSON answer carries the three words in one member, with the same
  meaning for reap, destroy and cleanup.
- No refusal remains that names neither a held item nor a failed check.

## User Stories

As a person cleaning up on a flaky network, I want a failed fetch to read as
"couldn't check, try again" and not as unpushed commits, so that I don't
discard anything to get past a problem that a retry fixes.

As a person whose instance holds one commit no remote has, I want to be told
that commit is held and how to make it safe, so that I push it instead of
guessing.

As a person on a host with a group-writable default mode, I want a finished
session's instance to go without a file-mode refusal, so that I don't repair
every job directory by hand.

As a person whose fork branch has an open pull request in the parent
repository, I want a lookup that couldn't finish to read as "couldn't check",
so that I'm not told my branch is at risk when niwa only failed to ask.

As a script author wrapping the removal commands, I want one JSON member that
says removed, held or could-not-check, so that I branch on it and don't parse
text.

As a person reading reap's output, I want the summary's counts to match the
lines above it, so that I can trust the summary.

## Requirements

Terms used below. **Held item**: something niwa found that a removal would
lose or break: an unpushed or local-only commit or branch, a stash, a dirty or
untracked file, a file outside every repository, a hold marker, a running
session, a live process in the instance, a path the job-directory vet found
that it won't remove through (a symbolic link, a directory owned by someone
else). **Failed check**: a check the removal needs that couldn't be completed,
so niwa doesn't know whether anything is held. **Answer**: one of `removed`,
`held`, `could-not-check`. **Refuse**: the exit status and refusal document the
program results guide (`docs/guides/program-results.md`) gives each command's
refusals today.

### Functional

**R1. Three answers.** `niwa destroy` and `niwa cleanup` end an instance's
removal with exactly one answer. A reap (the background pass, and
`niwa reap` with or without an instance) ends each unit it judges with one.
`removed` means the instance is gone. `held` means at least one held item
kept it. `could-not-check` means no held item was found and at least one
failed check kept it. When an instance has both, the answer is `held`, however
the findings are ordered, and the output also names the failed checks.

**R2. Which checks fail rather than hold.** These are failed checks, not held
items: a fetch of a remote's default branch that failed or timed out; a remote
niwa couldn't reach to list its branches; a forge lookup (including a pull
request search in a fork's parent repository) that couldn't be completed; a
git command the scan needs that failed; a file, directory, record or setting
the rule needs that couldn't be read; the job-directory vet running out of
time or being unable to read an entry; a lock held by another niwa command
(`concurrency`); and the pre-removal command timing out or being unreadable.
Anything those same checks found that names an item stays held.

**R3. A failed fetch reads as could-not-check.** When the default branch of a
remote couldn't be fetched, commits reachable from the default branch aren't
reported as unpushed or local-only on that account. A clone with no local
branches, no changes and nothing outside main, however long main's history, is
answered `could-not-check`, naming the failed fetch, the remote and the
reason. A clone that also has a local branch with a commit no remote holds, a
dirty file or any other held item is `held` for those items, and the failed
fetch is named as a failed check. When niwa's own network bound for the scan
(20 seconds today) ended the fetch, the reason says it timed out and gives the
bound.

**R4. Could-not-check never offers discarding.** A `could-not-check` refusal
doesn't call anything unpushed or lost, and doesn't name a discard or force
option as the next step. It says to run the command again once the cause is
fixed, and names the cause's fix: for a remote that is permanently gone or
misconfigured, fixing or removing the remote in the repository's git
configuration; for a missing tool or an unreadable setting, that tool or
setting.

**R5. Held answers name items and the way out.** A `held` refusal names each
held item and, per kind, what makes the instance safe to remove: for a commit
or branch, push it, record it with `niwa release add`, or copy it out; for a
stash, a dirty or untracked file or a file outside every repository, commit
and push it, or copy it out and delete it; for a hold marker, remove it; for a
running session or a live process, stop it. A refusal that lists more than 20
items names the first 20 and the count of the rest. It doesn't present a
force or discard option as the expected next step. At a terminal, a command
that has a waiver may mention it once, after the way out, as it does today.

**R6. Fork branches.** For a repository that is a fork, a branch whose pull
request is looked up in the parent repository: an open pull request passes; a
merged or closed pull request whose commits aren't on the default branch is
`held` (the existing `unlanded` finding); a lookup that couldn't be completed
is `could-not-check`, and so is a lookup that found a pull request whose
target repository niwa didn't search, or that can't rule one out. None of
these passes the branch. What the scan reports today as `unverified` is
`could-not-check`.

**R7. Job directory mode.** A job directory whose group can write doesn't
refuse the removal of a session's instance once the session is finished
(stopped, done or gone) when no other account can write into it: either a
directory on the way to it (the jobs root or one above it, up to the home
directory) is the person's and lets no other account pass through it, as
Claude Code's own `~/.claude` at mode 700 does, or its group has no member
other than the person (the person's own group, as a host with a
group-writable default mode makes it). The mode bits alone don't decide: a
directory another account can reach and write, or owned by someone else,
still refuses. niwa never
changes a mode. A job directory the vet refuses for another reason (a
symbolic link, a foreign owner, a group with another member) refuses as
`held` and names the path and the way out; one the vet couldn't finish
checking refuses as `could-not-check` and says to run the command again. The
rule holds for destroy, cleanup and reap alike.

**R8. No nameless refusals.** Every refusal reason that keeps an instance
(`session-running`, `instance-shared`, `instance-in-use`, `short-id-shared`,
`removal-gate`, `unpushed-work`, `cleanup-incomplete`, `concurrency` and one
new word, `check-failed`) maps to an answer in the code's list
(`internal/clidoc/reasons.go`) and in the reasons guide. `session-running`,
`instance-shared`, `instance-in-use`, `short-id-shared` and `unpushed-work`
are `held`; `unpushed-work` is used only when at least one held item was
found. `check-failed` is `could-not-check`: it is the reason when every
finding is a failed check, so a refusal for a failed fetch never carries the
word `unpushed-work`. `removal-gate` is `held` when the gate refused with a
reason and `could-not-check` when it timed out or its setting couldn't be
read. `concurrency` is `could-not-check`. `cleanup-incomplete` is
`could-not-check` and nothing else about it changes. A reason that doesn't
keep an instance (an unknown target, a usage error) carries no answer. Each
refusal's text names its held items or failed checks.

**R9. Reap's lines and summary.** For each instance a reap keeps, the line it
prints says whether the instance is held or couldn't be checked, and names the
items or checks. The summary's kept count includes every kept instance,
including those the pre-removal command kept, and reports how many are held
and how many couldn't be checked.

**R10. The machine-readable answer.** Every JSON document that reports an
instance's removal carries a member named `removal_answer` with one of `removed`,
`held` or `could-not-check`. For destroy and cleanup that is the success
document and the refusal document. For reap it is each unit of the verdicts
document (where `removed` means the rule would let it go) and the unit object
`niwa list --json` prints for the same instance, which carry the same value
for the same instance. In a unit object the member sits beside the existing
over-question `answer`, which keeps its meaning. A `held` refusal
lists its items as `losses`, as now. A `could-not-check` refusal lists a
`checks` array whose entries each have `check` (the check's name), `attempted`
(what niwa tried) and `reason` (why it failed), and its `losses` has no entry
of kind `unpushed`, `local-only` or `unlanded` raised by the failed check.

**R11. Exit status.** A kept instance exits with the status its command uses
today for a refusal, whatever the answer, so no caller's handling changes;
`removal_answer` is how a caller tells them apart. Reap's exit status for a kept unit
doesn't change.

### Non-functional

**R12. Keep rules don't change.** An instance kept today stays kept and one
removed today is removed, with one exception: the job directory case in R7.
An instance R3 and R6 reclassify stays kept and changes only its answer and
wording. The checks the removal rule and the hand-removal scan run, and what
they judge, are as already merged.

**R13. Same words everywhere.** The text a check produces (its evidence) is
the same in reap's output, destroy's and cleanup's. The answer word and the
way-out text come from one place in the code.

**R14. Testable without a real host.** Every requirement is checkable against
a scratch workspace root: a local bare repository as the remote, the remote
made unreachable by pointing it at a missing path, the network bound shortened
by the test hook the scan already has, a job directory given a mode and a
group by the test, a forge stub (an injected client or a fake `gh` on the
path), and a pre-removal command that sleeps or exits with a reason.

**R15. No new configuration.** No new setting key and no new flag.

## Acceptance Criteria

Each runs against a scratch workspace root. "Keeps" means exits with the
command's refusal status, removes nothing, and leaves the instance on disk.
The forbidden strings for a could-not-check answer's text are `unpushed`,
`--force`, `--discard-unpushed` and `discard`. A way-out is checked by its
required substrings: `push`, `niwa release add` and `copy` for a commit or
branch, `remove` and the marker's path for a hold marker, and `again` for any
retry.

Three answers:

- [ ] A clone of main with 50 commits, no local branches, no changes, and its
  remote made unreachable: `niwa cleanup`, `niwa destroy <instance>` and
  `niwa reap <instance>` each keep it with the answer `could-not-check`; the
  text names the failed fetch and the remote, contains `again`, and contains
  none of the forbidden strings; the instance is still on disk.
- [ ] The same clone with the fetch ended by the scan's network bound (the
  bound shortened by the test hook): the text says the fetch timed out and
  states the bound.
- [ ] The same clone with the remote reachable again: each command removes it,
  the human text says the instance was removed, and under `--json` the answer
  is `removed`.
- [ ] A clone with one commit on a local branch no remote holds, remote
  reachable: all three commands keep it as `held`, naming the commit and the
  branch, with the required substrings for a commit.
- [ ] That clone with the remote unreachable: the answer is `held`, naming the
  commit, and the failed fetch is also named as a failed check. Run again with
  the failed check found first (the unreachable remote listed before the held
  item) and the answer is still `held`.
- [ ] A clone with a stash, one with a dirty file, one with a file outside
  every repository, one with a hold marker, and one with a running session:
  each is `held`, names the item, and carries its way out from R5; none
  mentions a force or discard option before the way out.
- [ ] An instance with 25 held files: the refusal names the first 20 and says
  5 more.

Failed checks:

- [ ] Each failed check in R2, in turn (a failed git command on a repository
  whose `.git` is corrupted; an unreadable record; an unreadable setting; a
  failed branch listing; a held instance lock; a pre-removal command that
  times out): the instance is kept with the answer `could-not-check`, the
  `checks` entry names the check, what was attempted and why, and the text
  contains `again` and none of the forbidden strings.
- [ ] For a repository whose remote is permanently gone: the text names fixing
  or removing the remote in the repository's configuration.

Job directory:

- [ ] With the test's umask 0002 and the job directory created mode 775 in the
  person's own group, a finished session's instance is removed by `niwa
  cleanup`, `niwa destroy` and `niwa reap`, with no refusal naming the
  directory's mode, and the directory's mode is unchanged while the check
  runs.
- [ ] A job directory mode 775 whose group has a second member, one writable by
  others, one owned by another user (a stubbed owner lookup), and one holding a
  symbolic link: each keeps the instance as `held`, names the path and its way
  out. A vet that runs out of time: `could-not-check`, and the text contains
  `again`.

Fork branches:

- [ ] With the forge stub: an open pull request in the parent passes; a merged
  pull request in the parent whose commits aren't on the default branch is
  `held`; a failing stub is `could-not-check` naming the lookup; a pull
  request targeting another repository is `could-not-check`; a branch the scan
  reports as `unverified` is `could-not-check`, and `niwa destroy` no longer
  names it as work at risk.

Machine-readable answer:

- [ ] `--json` on `niwa cleanup` and on `niwa destroy <instance>` in the three
  cases prints `removal_answer` as `removed`, `held` and `could-not-check`
  respectively. The held document's `losses` names the commit. The
  could-not-check document has a `checks` array with `check`, `attempted` and
  `reason`, and its `losses` has no entry of kind `unpushed`.
- [ ] `niwa reap --verdict-only --json` and `niwa list --json` print the same
  `removal_answer` for the same unit in each of the three cases.
- [ ] Every reason word in the code's list (`internal/clidoc/reasons.go`) has an
  answer assigned in the code and in `docs/guides/program-results.md`; a test
  fails when a reason is added without one.
- [ ] The exit status of each command in each of the three cases equals the
  status it had before the change for the same instance.

Reap:

- [ ] A reap where the workspace's pre-removal command keeps one instance (by
  refusing with a reason, by timing out, and by an unreadable setting, in
  three runs) prints a keep line that names the reason, the timeout or the
  setting, and a summary whose kept count is 1; the split reports the refusal
  as held and the other two as could-not-check.
- [ ] A reap that keeps two instances for held work and one for a failed check
  prints `kept 3` and the split `2 held, 1 could not check`.

Unchanged behavior:

- [ ] The existing tests for each command keep their expected outcome (kept or
  removed) for every scenario; only the expected wording and the new members
  change, and the one outcome change is the job directory case.
- [ ] A change to the flag set or the settings schema fails the existing
  reference-page test; the change adds neither.
- [ ] The evidence text for the same held instance is identical in the output
  of reap, destroy and cleanup.

## Out of Scope

- The order of a removal that can be retried, directories left half-removed or
  half-made, and a removal that was interrupted (tsukumogami/niwa#303,
  #513 and #546 track them). The refusal reasons for them keep their text and
  only gain the `removal_answer` member.
- Changing what the removal rule or the hand-removal scan keeps.
- The waiver options. They keep their meaning for held work.
- Changing a job directory's mode, or any file's mode, on the person's behalf.
- Per-session retry or backoff of a failed check. The answer offers retrying;
  it doesn't retry.

## Known Limitations

- A failed check keeps an instance until a retry succeeds. For a remote that
  is permanently gone, the refusal names fixing or removing the remote; until
  then the instance stays kept.
- Whether a could-not-check instance holds anything stays unknown until the
  check runs; the answer says so rather than guessing.

## Decisions and Trade-offs

**A mixed instance answers held.** If an instance has held items and failed
checks, the person has something concrete to act on and the failed checks are
secondary. The alternative, a fourth answer for both, adds a word callers have
to handle with no new action.

**A forge lookup that can't complete is could-not-check; one that completes
and finds a merged pull request is held.** The first is unknown; the second is
a finding. This keeps the scan's existing `unlanded` check as it is.

**Vet findings that name a path are held.** A symbolic link or a foreign owner
is something niwa found, and the path is the item. A vet that couldn't finish
is a failed check.

**The exit status doesn't distinguish the two.** Callers already handle the
refusal status, and the JSON member carries the distinction. A distinct status
would change every existing wrapper's behavior for a refusal they already
treat as "kept".

**The answer is a member added to existing documents.** A new document type
would break callers that read the current ones; adding a member doesn't.
