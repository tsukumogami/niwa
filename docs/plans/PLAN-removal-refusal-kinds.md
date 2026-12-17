---
schema: plan/v2
status: Active
execution_mode: single-pr
split_mode_source: none
tracking_level: none
upstream: docs/designs/DESIGN-removal-refusal-kinds.md
milestone: "Removal commands answer removed, held or could not check"
step_count: 5
---

# PLAN: Removal commands answer removed, held or could not check

## Status

Active

## Scope Summary

Every command that removes an instance (reap, destroy, cleanup) answers one of
three ways: removed, kept because named items are held, or kept because a named
check couldn't run. A check that couldn't run is never reported as unpushed
work and never offers discarding as the way out; it offers a retry. Three
causes of false refusals are fixed where they arise (a failed default-branch
fetch, an unreadable fork lookup, a group-writable job directory), and reap's
count and lines come from the same answer.

## Decomposition Strategy

Walking skeleton. Step 1 crosses the whole path on one input: a clean clone of
its default branch whose remote can't be reached. Today `niwa cleanup` calls
that unpushed work; after step 1 it prints a could-not-check refusal that names
the failed fetch, offers a retry, and carries the answer in `--json`. Each later
step adds one behaviour over the same classes: the held-versus-failed split for
the other keeps, destroy and reap output, the fork and job-directory causes, and
the guide and tests that tie the word set together. One pull request lands all
of it, because the answer vocabulary, the classes and the causes are the same
change seen from different commands.

## Steps

### Step 1: A clean clone with an unreachable remote is kept as could-not-check

**Goal**: Running `niwa cleanup` on an instance whose only repository is a clean
clone of its default branch, with a remote that can't be reached, refuses with
a could-not-check answer instead of reporting unpushed work.

**Acceptance Criteria**:

- [ ] The refusal text names the failed fetch and its reason, says nothing
  about unpushed commits and prints no commit count, and tells the person to run
  the command again (and, for a remote that stays unreachable, to fix or remove
  the remote in the git configuration)
- [ ] The text offers neither `--force` nor `--discard-unpushed`
- [ ] With `--json`, the refusal carries `removal_answer` as `could-not-check`,
  reason `check-failed`, and a `checks` array whose entry has `check`,
  `attempted` and `reason`; the exit status is the one a refusal has today
- [ ] The same instance with one local commit not on the remote still refuses
  as held and names that commit, and the same instance with a reachable remote
  is removed
- [ ] A scan whose fetch was killed by its time bound says "timed out after"
  the bound, not "signal: killed"

**Check**: In a scratch directory, create a workspace instance with one clone
of a local bare remote, delete the remote path, run `niwa cleanup --json` on the
instance and read the refusal; then restore the remote, add one local commit,
and run it again; then push it and run it once more. The three runs show
could-not-check, held with the commit named, and removed.

**Dependencies**: None

**Files**: `internal/clidoc/answer.go`, `internal/clidoc/reasons.go`,
`internal/removal/rule.go`, `internal/workspace/durable.go`,
`internal/removal/git.go`, `internal/cli/cleanup.go`, `internal/cli/hand_refusal.go`

### Step 2: Every keep says held or could-not-check, in destroy and in the documents

**Goal**: Rule checks and scan losses carry a class set where the keep is made,
so destroy, cleanup and the verdicts and list documents give the same answer for
the same instance, and a refusal that holds nothing names no held item.

**Acceptance Criteria**:

- [ ] `niwa destroy --json` and `niwa cleanup --json` print `removal_answer` on
  success (`removed`) and on every refusal (`held` or `could-not-check`), with a
  mixed instance answering `held` and listing its failed checks in `checks`
- [ ] `niwa reap --verdict-only --json` and `niwa list --json` print the same
  `removal_answer` for the same instance, beside the existing over-question
  `answer`
- [ ] A hold file that can't be read, a pid directory that can't be read and a
  walk that stops each keep the instance as could-not-check, and a hold marker
  and a live session keep it as held
- [ ] More than 20 held items name the first 20 and a count of the rest
- [ ] Every reason that keeps an instance maps to one answer in the reasons
  guide, and removing a row from the guide or the code's table fails a test
- [ ] A check site that leaves its class unset fails a test

**Check**: Run the package tests for `internal/removal`, `internal/clidoc` and
`internal/cli` and see the new class, reason-table and page tests pass; run
`niwa destroy --json` on a held instance and on a could-not-check instance in a
scratch workspace and compare their `removal_answer` and `checks`.

**Dependencies**: Step 1

**Files**: `internal/removal/*.go`, `internal/workspace/scan.go`,
`internal/clidoc/clidoc.go`, `internal/cli/destroy.go`, `internal/cli/verdicts.go`,
`internal/cli/list_unit.go`, `docs/guides/program-results.md`

### Step 3: Reap prints and counts the answer

**Goal**: Reap's kept lines start with held or could not check, and its summary
reads `kept N (H held, C could not check)`, with a unit kept by the
before_remove command counted as kept (this fixes the summary saying `kept 0`).

Step 2 left every `removal.Check` carrying a `Class`, `UnitKeep` storing
`class` for a could-not-check keep, and `verdictAnswer` and `recordAnswer`
giving a unit its `removal_answer`. `recordAnswer` reads a unit record's
`KeptReason` as held because that field has no stored class yet.
`removalGate.lastCouldNotCheck` and `gateAnswerOf` give the gate's own answer:
a timeout, an unreadable setting or a command that wouldn't start is
could-not-check, and a refusal is held.

**Acceptance Criteria**:

- [ ] Each kept line `niwa reap` prints starts with `held` or `could not
  check`, by the unit's answer
- [ ] The summary reads `kept N (H held, C could not check)`, and N counts a
  unit kept by the before_remove command, so a sweep kept only by the gate no
  longer says `kept 0`
- [ ] A unit record's `KeptReason` stores a class beside it, `recordAnswer`
  reads it, and a record written before the class existed still reads as held;
  the record stays strictly decoded
- [ ] Reap's text and `--json` output agree on the counts, and the exit status
  is unchanged
- [ ] The order of removal steps in `actReap`, the `cleanupIncomplete` path and
  `cleanup_aside.go` is unchanged: only the answer kinds, wording and JSON move

**Check**: Run `go test ./internal/cli ./internal/removal ./internal/clidoc`
and see the new reap line and count tests pass, including one where a
before_remove command that refuses gives `kept 1 (1 held, 0 could not check)`
and one where it times out gives `kept 1 (0 held, 1 could not check)`.

**Dependencies**: Step 2

**Files**: `internal/cli/pass_act.go`, `internal/cli/pass.go`,
`internal/cli/pass_unit.go`, `internal/cli/verdicts.go`,
`internal/removal/unit.go`, `internal/cli/removal_gate.go`,
`docs/guides/program-results.md`

### Step 4: A fork branch and a group-writable job directory stop blocking removal

**Goal**: A branch whose pull request lives in a fork's parent is judged by
that pull request instead of being reported unverified, and a finished
session's job directory that no other account can reach passes the vet
whatever its group-write bit. Steps 1 to 3 already print and count each keep
as held or could not check, so this step changes only which answer these cases
give.

**Acceptance Criteria**:

- [ ] `ListPullsByHead` takes the repository owner, repository, head owner and
  branch separately, validates each and URL-encodes the `headOwner:branch`
  query value, so a branch name with `&` or `#` can't alter the query
- [ ] For a fork, `HeadPR` asks the parent for `state=all` pull requests whose
  head is `<fork-owner>:<branch>`: an open one whose head is or contains the
  local tip passes; a merged or closed one without the commits is held
  (`unlanded`); an open one that doesn't contain the tip is held; an error or
  an empty result is could-not-check, never a pass
- [ ] A job directory with group or other write passes the vet when a
  directory of the person's between the home directory and the jobs root
  grants search to neither group nor others (as `~/.claude` at mode 700
  does), on darwin and Linux alike; `removedIsVetted` re-reads that
  directory's mode and owner, so opening it between the vet and the removal
  refuses
- [ ] Without such a directory, a group-writable job directory passes only
  when `groupIsPrivate` holds (the person's own primary group, accounts read
  only from local files, no other member); darwin never passes this test
- [ ] A job directory another account can reach still refuses, as held, naming
  the path and the way out; a vet that couldn't finish (timeout, unreadable
  entry, unreadable group file) refuses as could-not-check and says to run the
  command again; niwa never changes a mode
- [ ] A live session in a group-writable directory still keeps the instance as
  `session-running`

**Check**: Run `go test ./internal/removal ./internal/workspace ./internal/cli`
and see the fork lookup tests (open with the tip, open without it, merged,
empty, error, a branch name with `&`) and the vet tests (closed ancestor at
mode 700 with a 775 job directory passes; every chain directory open to group
search with a shared group refuses as held; private group passes on Linux and
refuses on darwin; a mode opened after the vet refuses) pass.

**Dependencies**: Step 3

**Files**: `internal/removal/claude.go`, `internal/removal/gh.go`,
`internal/workspace/durable.go`, `internal/cli/destroy_forge.go`,
`internal/cli/destroy_session.go`, `internal/cli/watch_discard.go`

### Step 5: Guide, wording and tests agree

**Goal**: The removal guide, the results guide and the wording tests describe and pin the three answers (removed, held, could not check), the way-out lines and the forbidden strings for every command, now that step 4 has landed the fork lookup and the closed-directory and private-group job directory vet.

**Acceptance Criteria**:

- [ ] `docs/guides/watch-reviews.md` and `docs/guides/ephemeral-session-instances.md` describe the job directory rule as step 4 left it: a write bit passes when a directory of the person's on the way to the jobs root is closed to group and others, or when the group is the person's private group on Linux; otherwise the refusal is held and names the path and `chmod go-w <path>` (not recursive); a vet that couldn't finish is could-not-check and says to run the command again. The old sentence "neither it nor the jobs root is writable by group or others" is gone
- [ ] The guides say a fork branch is judged by the pull request the parent holds for `<fork-owner>:<branch>`, and that an empty result or a failed lookup is could-not-check, not a pass
- [ ] The `watch discard` report line is built from `removal.WritableWhy` and `removal.WritableWayOut`, so one sentence is pinned by the wording tests, not two
- [ ] Wording tests pin each answer's text and the forbidden strings for destroy, cleanup, retask, the reap pass and `watch discard`, and a test shows a live session in a group-writable job directory still keeps the instance as `session-running`
- [ ] When the closed-directory test can't read the group files, the vet refuses as could-not-check, not held; a test pins it
- [ ] `markedRemovals` returns its vet answer without a bare positional string that could be swapped with the keep reason

**Check**: Run `go test -timeout 45m ./internal/removal ./internal/workspace ./internal/cli` and the `session-job-dir-vet.feature` scenarios, and grep the guides for the old job directory sentence to see none remains.

**Dependencies**: Step 4

**Files**: `docs/guides/watch-reviews.md`, `docs/guides/ephemeral-session-instances.md`, `internal/cli/watch_discard.go`, `internal/cli/pass_marked.go`, `internal/cli/cleanup_test.go`, `internal/cli/watch_discard_test.go`, `internal/removal/claude.go`

## Implementation Sequence

The steps run in order. Steps 3 and 4 depend only on Step 2 and can run
beside each other. Step 5 closes the work once the behaviour is in place.
