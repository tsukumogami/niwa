---
schema: design/v1
status: Draft
problem: |
  `niwa cleanup` and an unforced `niwa destroy` decide with
  `workspace.ScanInstance`, which reads less than `removal.Evaluate`, the
  rule reap, rollback and `niwa watch discard` use. Hand removal has to keep
  at least what the rule keeps, name it in the rule's words, read the
  directories niwa doesn't list, and stop letting a typed name confirm past
  held work, without loosening anything the scan refuses today and without
  colliding with the worktree-removal change in flight.
upstream: docs/prds/PRD-hand-removal-keeps-reap-set.md
---

# DESIGN: hand-removal-keeps-reap-set

## Status

Draft

## Context and Problem Statement

niwa has two judges for "may this instance go?". The removal rule,
`removal.Evaluate` in `internal/removal/rule.go`, runs six checks over a
unit: liveness, hold, records, repository, outside and named files. Its
repository check reads every ref (tags included), every worktree HEAD,
stashes, `git status` with ignored files the workspace's
`[session.removal]` settings mark unique, and the index flags
(skip-worktree, assume-unchanged) that hide an edit. Its outside check
reads every file in the instance outside every repository that isn't in
the instance's managed-files list. Reap, the rollback of a failed dispatch
(`keptByRule` in `internal/cli/rollback_rule.go`) and `niwa watch discard`
ask it.

`niwa cleanup` (`internal/cli/cleanup.go`) and `niwa destroy`
(`internal/cli/destroy.go`) ask `workspace.ScanInstance`
(`internal/workspace/scan.go`) instead. The scan reads `refs/heads` only,
`git status` without ignored files, no file outside a repository, no index
flags, and skips a review instance's pull-request clone altogether through
`reviewNotWork` in `destroy_worktrees.go`. It also finds things the rule
doesn't: a branch whose pull request merged or closed without its commits
(`unlanded`), a branch the forge couldn't be asked about (`unverified`), a
linked worktree outside the instance (`external-wt`), and disposable
untracked files. At a terminal, `niwa destroy` lists what the scan found
and goes ahead once the instance name is typed. `niwa destroy --workspace`
scans without reading releases and goes ahead once the workspace name is
confirmed, and both it and the empty-root path remove the whole root,
including any directory under it with clones and no `.niwa/instance.json`,
which `workspace.EnumerateInstances` never lists.

The requirements this design answers, stated so the design stands alone:

- Hand removal applies the rule's repository, outside, records and hold
  checks to every instance it would remove, and refuses any instance they
  keep (R1), while every loss kind the scan reports today still refuses
  (R2). The five holdings the scan misses (a local-only tag, an ignored
  file marked unique, an outside file, an index-hidden edit, a reviewer's
  commit in a pull-request clone) each refuse and are named (R3).
- Each rule keep is named with the check's name (`repository`, `outside`,
  `records`, `hold`) and the exact evidence text the rule produced, one
  line per keeping check, not only the first (R4). Under `--json`, a
  destroy refusal uses reason `unpushed-work` and the `losses` array that
  cleanup uses, with a new loss kind `held` carrying `check`, `evidence`
  and `paths` (R5).
- A review instance's pull-request clone is judged the same way by every
  route: commits the pull request's recorded head holds aren't work,
  anything else in the clone is (R6). The recorded head lives outside the
  instance, outlives a refused discard, and is written before niwa fetches
  a new head into the clone (R7). Without it, the clone keeps.
- Destroying a workspace or an empty root reads every unlisted directory
  under the root first; held work, a file that isn't provisioning output,
  or an unreadable directory keeps the root (R8).
- Typing the instance name no longer confirms past held work; choosing an
  instance from the pick and confirming the workspace name stay, as
  target confirmations (R9). `destroy --force` and `cleanup
  --discard-unpushed` waive held items, print each one they waived and
  record them; neither waives the instance lock or the job-directory
  check (R10). `--workspace` takes no waiver.
- A refusal ends with the next step per kind of item (push, `niwa release
  add`, copy out and delete, remove the hold marker) and names the waiver
  only at a terminal (R11). Every route reads releases, `--workspace`
  included (R12). `niwa destroy` run from a shell inside the instance
  still works (R13). The commands keep their own session checks and don't
  take on the rule's session-activity keeps (R14). An instance holding
  nothing goes with no prompt for a named instance (R15).
- Nothing a hand route keeps today is removed by it afterwards, except a
  released item under `--workspace` and a review instance holding only its
  pull request's commits (R16). Anything the rule can't read keeps (R17).
  No new configuration key or flag (R18). Everything is testable against a
  scratch root (R19).

Two pieces of code in flight bound the change. The worktree-keep work
(niwa#1057) edits `internal/removal/repo.go` (`readRepo`, `classifyLoose`,
`listStashes`, `repoPolicy`, adding `worktreeNarrowing`, `listOwnStashes`
and `listsWorktree`) and renames `isWorkspaceRoot` to `IsWorkspaceRoot` in
`internal/workspace/state.go`. Release by proof (#959) and the earlier
removal-rule work (#1039, #1040, #1041, #1056) are shipped and their
behavior stays as it is.

## Decision Drivers

- **One rule.** Later work defines refusal verdicts once and retries
  half-removed directories against the rule; a second copy of the rule's
  checks inside the scan would drift from it.
- **Stricter only.** Every refusal the scan produces today survives,
  including the forge-backed `unlanded` and `unverified` checks the rule
  doesn't make.
- **Same words.** A refusal's evidence for a rule keep has to be
  byte-identical to the evidence reap prints, so it comes from the same
  `Check.Evidence` value, not from a reformatting of it.
- **Liveness belongs to the caller.** Destroy and cleanup already decide
  about running sessions (preflight, `[session.before_remove]`); the
  rule's liveness and session-activity checks were written for a removal
  nobody asked for and would refuse a person's own worker, or the shell
  the person typed the command in.
- **Fail toward keeping.** Unreadable settings, a missing recorded head,
  an unreadable directory: each keeps, with the reason named.
- **Small surface against niwa#1057.** The change should touch as few of
  the functions #1057 edits as it can, and name the ones it can't avoid,
  so the build can rebase onto #1057 once it merges.
- **No new configuration** and no new flag; the PRD rules both out.
- **Testable offline.** Functional scenarios build scratch roots with
  `localGitServer` bare remotes; nothing reaches a real workspace.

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
