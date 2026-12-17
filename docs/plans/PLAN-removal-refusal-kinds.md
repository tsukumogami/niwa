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

Reap's kept lines start with held or could not check, its summary reads `kept N (H held, C could not check)`, and a unit kept by the before_remove command counts as kept (fixes the summary saying `kept 0`).

### Step 4: A fork branch and a group-writable job directory stop blocking removal

Fork branches are looked up in the parent with the head owner passed separately and compared to the local tip, and a finished session's job directory passes the vet when no other account can reach it: a directory of the person's on the way from the home directory to the jobs root grants search to no one else (as `~/.claude` at mode 700 does), or its group is the person's own and has no other member.

### Step 5: Guide, wording and tests agree

The removal guide, the results guide and the existing wording tests describe and pin the three answers, the way-out lines and the forbidden strings for every command.

## Implementation Sequence

The steps run in order. Steps 3 and 4 depend only on Step 2 and can run
beside each other. Step 5 closes the work once the behaviour is in place.
