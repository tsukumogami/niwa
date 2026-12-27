---
schema: design/v1
status: Current
problem: |
  niwa's keep rules decide well which instances stay, but the answer they give
  doesn't say why. A keeping check carries only a name and a line of
  evidence, so a check that couldn't run reads like a finding. A failed fetch
  of the default branch becomes a loss of kind `unpushed`, an unverified fork
  branch blocks destroy as if work were at risk, the job-directory vet refuses
  a mode the host's own umask produced, and reap's summary drops the keeps the
  pre-removal command made.
decision: |
  Give every keep a class, held or could-not-check, set where the keep is
  made, and derive one answer per instance with held winning. A new
  `removal_answer` member carries removed, held or could-not-check in the
  destroy, cleanup, verdicts and list documents; failed checks go in a new
  `checks` array under a new `check-failed` reason. Fix the three causes where
  they arise: a scan with no default ref to compare against reports a branch it
  can't place as unverified, a fork's pull requests are searched in the parent,
  and the vet accepts a group-writable directory only when no one else is in
  its group. Reap's keep lines, count and split come from the same classes.
rationale: |
  The class is set at the site that knows whether it read or found, so no
  caller guesses from wording. One combining function and one table of
  reason-to-answer keep the three commands from drifting, and adding a member
  breaks no reader of the existing documents. The scan, vet and forge
  changes each make a check that couldn't run say so rather than say
  something false, and none of them changes what the rule or the scan keeps.
upstream: docs/prds/PRD-removal-refusal-kinds.md
---

# DESIGN: removal-refusal-kinds

## Status

Current

## Context and Problem Statement

niwa has two judges for "may this instance go?". The removal rule
(`removal.Evaluate` and `EvaluateHand` in `internal/removal/rule.go`) runs
named checks and returns each one that keeps the instance as a `Check`: a
name, the paths it names and a line of evidence. The hand-removal scan
(`workspace.ScanInstance`) returns `Loss` values, each with a kind word
(`dirty`, `unpushed`, `local-only`, `unlanded`, `unverified`, `scan-error`,
`stash`, `detached`, `external-wt`, `held`). Reap, destroy and cleanup print
these and, under `--json`, put them in the documents `niwa.refusal/v1`,
`niwa.cleanup/v1`, `niwa.destroy/v1` and `niwa.verdicts/v1`, and in the unit
object of `niwa list --json`.

Neither type says whether the keep is a finding or a failure to look. A `Check`
made because a hold file couldn't be read (`internal/removal/hold.go`), a
record was unreadable (`records.go`), a walk stopped (`walk.go`, `outside.go`)
or a git command failed (the `errs` buckets in `repo.go`) looks the same as
one made because a marker exists or a session is running. The scan's
`unverified` and `scan-error` kinds mean "couldn't check", but destroy's text
and the hand refusal give them the same reason word, `unpushed-work`, as an
unpushed commit.

Four tracked problems come from this, and each has its own cause in the code.

**A failed fetch reads as unpushed commits (niwa#686).** `judgeTip` in
`internal/workspace/durable.go` compares a branch tip to the default refs of
the remotes (`defaults`). A remote gets a default ref only when ls-remote
worked and the default branch's commit is local or fetched into a scratch
store. When the fetch fails, `defaults` is empty and `countNotOn` runs
`rev-list --count <tip>` with no `--not`, which counts the whole history; that
is the "581 commits not on any remote default branch". `whyNoHome` then
returns `unpushed` when the live head's commit is an ancestor of the tip, which
is true of a clean clone of main. The fetch failure reaches the person only as
a caveat in parentheses; it never changes the kind. The caveat reads "signal:
killed" because the scratch fetch (`Env.ScanFetch`, `internal/removal/git.go`)
runs under its own 10-second constant, a different bound from the scan's
20-second `DefaultScanNetworkTimeout`, and `run` returns a killed process's
bare error text when stderr is empty.

**A fork branch reads as at risk (niwa#331).** `githubForge.HeadPR`
(`internal/cli/destroy_forge.go`) refuses a fork's lookup ("is a fork of P,
whose pull requests aren't checked"), `vouch` turns any such error into
`unknown`, and `judgeTip` sets `unverified`, which blocks destroy. The pull
request lives in the parent, and `ListPullsByHead` in `internal/github/pulls.go`
takes one owner for both the repository and the head prefix, so it can't ask
the parent about a fork's branch.

**A job directory made by the host's umask refuses (niwa#687).**
`jobDirVet.checkDir` in `internal/removal/claude.go` refuses any directory
with a group or other write bit (`Perm()&0o022`). Claude Code under umask 0002
creates every job directory mode 775. The refusal's remedy asks the person to
run `chmod go-w`, one session at a time.

**Reap's keep line and count disagree (niwa#1079).** `actReap` in
`internal/cli/pass_act.go` sets `out.outcome` for a unit the before_remove
command keeps but not `out.kept`, which `countPass` reads, so the summary
says `kept 0`. The same branch gives one fixed reason, "the before_remove
command kept it", whether the command refused with a reason or timed out.

The PRD (`docs/prds/PRD-removal-refusal-kinds.md`) turns these into three
answers (removed, held, could-not-check), one JSON member, a closed table of
reasons and answers, and the vet and fetch behavior above. This design says
how, within what niwa#1128, #1139, #1148, #1154 and #1057 merged: the keep
rules don't change.

## Decision Drivers

- **D1. Classify where the keep is made.** Only the site that read or found
  knows which it did. Matching on evidence text would break on the next
  rewording.
- **D2. One derivation.** The answer, the way-out text and the reason word come
  from one place, so reap, destroy and cleanup can't drift (PRD R13).
- **D3. Keep rules unchanged.** Nothing kept today is removed after this
  change, except the job-directory mode case (PRD R12).
- **D4. Fail toward keeping.** A check that can't decide keeps and says so.
  The two changes that look like loosening, the group-writable vet and the
  fork lookup, are narrow and have a keep for every case they can't decide.
- **D5. Compatible documents.** Existing readers of the refusal, cleanup,
  destroy, verdicts and list documents keep working: members are added, none is
  renamed or changes meaning.
- **D6. Don't touch removal order.** A parallel effort changes the order of
  steps within `actReap`, `cleanupIncomplete` and `cleanup_aside.go`,
  `runDestroyInstance`, and `disagreementReason`. This change reads and labels
  what those functions report and moves no step (see Shared Functions).
- **D7. Testable offline.** Every case runs in a scratch root with a local
  bare remote, a missing-path remote, injected seams and a fake forge client.

## Considered Options

### Decision 1: Where a keep gets its class

The rule produces `Check` values from many sites, and the scan produces
`Loss` values from many more. The answer needs a class on each.

**Chosen: a `Class` field on `removal.Check`, set at the site, with a default
from the container.** `removal.Check` gains `Class` (`ClassUnset` is the zero value, then
`ClassHeld` and `ClassCouldNotCheck`; `runChecks` treats an unset class as
held, so nothing that keeps today stops keeping, and a test enumerates every
check site and fails on one that leaves the class unset, so a failed check
can't read as a finding by omission).
The `errs` buckets in `repo.go` and `walk.go` (`keepAt(&errs, ...)`,
`f.errs`) and the unreadable-path sites in `hold.go`, `records.go`,
`liveness.go` and `outside.go` set `ClassCouldNotCheck`. The found-item
buckets (`refKeeps`, `stashKeeps`, `modKeeps`, `flagKeeps`, `untrackedKeeps`,
the marker, a live session) set `ClassHeld` explicitly. `runChecks` stamps `Name`
today; it stays the one place that copies a check, and `Class` rides along.
For the scan, `workspace.LossKind` gets a method `Class()` returning
could-not-check for `unverified` and `scan-error` and held for every other
kind; a repository the scan couldn't enumerate (`RepoScan.Skipped`) is
could-not-check.

**Alternatives considered.**

- *Match the evidence text* (`unreadable`, `could not be read`). It needs no
  struct change, but the strings are free text produced at 40 sites, and a
  reworded line silently becomes held. Rejected under D1.
- *A second `Check` slice on `Verdict` for failures* (`Verdict.Failed`). The
  rule's callers iterate `Verdict.Checks` in rule order and print one line each;
  a second slice splits that order, and the re-read and tombstone checks read
  `Checks` as the whole keep. Rejected: it touches the shared functions' inputs.
- *Classify at print time from the check name* (records and liveness are
  could-not-check). A check name covers both a finding and a failure (records
  keeps for a missing launch record and for an unreadable directory). Rejected.

### Decision 2: The answer, its carriers and its words

**Chosen: `clidoc` owns the words and the combining rule; `removal_answer` is
a new member; failed checks go in a `checks` array; a new reason word
`check-failed` carries a refusal that holds no item.** `internal/clidoc` gets
`AnswerRemoved`, `AnswerHeld`, `AnswerCouldNotCheck` and
`Combine(held bool, failed bool) string` (held wins). It also gets the table
the PRD calls for, `ReasonAnswer(reason string) (answer string, decided bool)`,
over the reasons that keep an instance: `session-running`, `instance-shared`,
`instance-in-use`, `short-id-shared` and `unpushed-work` are held;
`check-failed`, `concurrency` and `cleanup-incomplete` are could-not-check;
`removal-gate` is a typed entry, held when the gate refused with a reason and
could-not-check on a timeout or an unreadable setting, and the caller supplies
which from the gate's result; the page test accepts that entry. A page test fails when a reason
that keeps an instance is missing from the table or from
`docs/guides/program-results.md`.

The member is `removal_answer` because a unit object already has `answer`
(the over question's `over`, `not_over`, `unknown`, `no_command`). It is
added to `niwa.refusal/v1` (on a kept instance), `niwa.cleanup/v1`,
`niwa.destroy/v1`, each unit of `niwa.verdicts/v1` and the unit object of
`niwa list --json`. A failed check is `clidoc.FailedCheck{Check, Attempted,
Reason}`, listed in `checks` on the refusal document; the same entries feed the
text. A refusal that holds an item keeps reason `unpushed-work` and its
`losses` as now; one that holds none uses `check-failed` and has no `losses`
entry raised by a failed check. `check-failed` reuses the refusal exit status
each command uses today (PRD R11), and each command's test asserts it. Both
refusal texts list at most 20 items and then a count of the rest; if the cap
is not already in `hand_refusal.go` and the cleanup text, the commands commit
adds it.

**Alternatives considered.**

- *Reuse `unpushed-work` for both and add only the member.* A script reading
  `reason` still sees "unpushed" for a failed fetch, and the PRD forbids the
  could-not-check text from calling anything unpushed. Rejected.
- *A new document type for the answer.* It breaks every reader of the existing
  documents for no gain (D5). Rejected.
- *Distinct exit statuses.* Callers treat the refusal status as "kept"; a new
  status changes their behavior. The PRD keeps the status (R11). Rejected.
- *Name the member `answer` on units too.* It collides with the over-question
  answer. Rejected for `removal_answer` everywhere.

### Decision 3: A failed fetch, and who gets could-not-check (niwa#686)

**Chosen: in `judgeTip`, a tip the scan can't place because the remote
couldn't be read is `unverified` when the instance's last known state says it
is on the remote, and held when it isn't.** Three cases, by what the scan
read:

- *The default ref is missing because the fetch failed (the remote's branch
  heads were listed).* `whyNoHome` treats `refreshErr` as it treats `lsErr`,
  adding the remote to its unreachable list. When the live head's commit
  equals the tip, or the branch is the remote's default branch, the verdict is
  `unverified`: "couldn't compare with <remote>/<branch>: <reason>", no count.
  A branch with commits beyond the live head, or with no remote branch, stays
  `local-only` or `unpushed`.
- *The listing itself failed (`lsErr`; no heads).* A tip contained in a local
  remote-tracking ref for that remote is `unverified` (the last known state
  says it was pushed). A tip contained in none is `local-only`, held, because
  no known copy of it exists on the remote; the failed listing is also
  reported in `checks`. This is the PRD case of a local-only commit with an
  unreachable remote.
- *Counts.* `countNotOn` and `countUnlanded` never run without a base: with no
  default ref they count against the remote's tracking refs, and with none
  the held line says "commits not known to be on the remote" with no number.

A mixed instance answers held for the held branches and lists the failed
fetch in `checks`.

For the "signal: killed" text: `Env` gets a `FetchTimeout` field, set from the
scan's network bound (the `WithNetworkTimeout` option, 20 seconds by default)
by the scan and read by `ScanFetch` in place of the 10-second `networkTimeout`
const, so there is one bound and the test hook already shortens it. `lsRemoteRefs`
keeps the const. `run` maps a context deadline, or a kill by that context, to
"timed out after <bound>". A fetch killed for another reason keeps its error
text.

**Alternatives considered.**

- *Report `unverified` for every branch whenever any fetch failed.* It hides
  real local-only branches behind a network blip, which the PRD requires to
  stay held. Rejected.
- *Retry the fetch inside the scan.* The scan already runs under a deadline;
  retrying doubles the wait and still needs an answer when it fails again.
  Rejected; the refusal offers the retry.
- *Leave the kind and fix only the text.* The kind is what a script reads.
  Rejected.

### Decision 4: Fork branches (niwa#331)

**Chosen: search the parent for the fork's pull requests with the head owner
passed separately, compare the pull request's head commit with the local tip,
and treat anything undecided as could-not-check.** `ListPullsByHead` takes
`repoOwner, repo, headOwner, branch`, validates each part and URL-encodes the
`headOwner:branch` query value, so a branch name with `&` or `#` can't alter
the query. `githubForge.HeadPR` calls `RepoForkInfo`; for a fork it asks the
parent for `state=all` pull requests whose head is `<fork-owner>:<branch>`
and passes the result to `classifyHeadPulls`. One rule: an open pull request
whose head commit is the local tip, or contains it, passes; a merged or closed
one without the commits is `unlanded` (held); an open one that doesn't contain
the tip is held (commits never pushed); an error or an empty result is
could-not-check. For a fork, `HeadPR` returns an error on an empty result, so
`vouch` (which treats `HeadPRNone` as durable for a same-repository branch)
reads it as unverified. `TestDestroyForge_ForkRemoteNeverPassesOnForkLookup`
keeps holding for the empty result.

**Alternatives considered.**

- *Search the whole fork network.* The forge's API doesn't list a network's
  repositories cheaply, and the extra calls cost the scan's time bound. Rejected.
- *Treat every fork branch as could-not-check.* It leaves #331's open-PR case
  blocked. Rejected.

### Decision 5: The job-directory vet (niwa#687)

**Chosen: accept a group- or other-write bit when no other account can
reach the directory to use it; refuse everything else as today.** The vet
exists so niwa never removes a directory someone else could have written
into, and a write bit only matters to an account that can get to the
directory. Two tests say no one can, and either is enough.

*A closed directory on the way.* `vetChain` already Lstats every directory
from the home directory down to the jobs root. If one of them is owned by the
person and grants search (the x bit) to neither group nor others, no other
account can reach anything below it, and the write bits on the jobs root and
the job directory are moot. Claude Code creates `~/.claude` at mode 700, so
on the usual layout this test passes on every platform, darwin included,
whatever the umask. A directory in the chain whose group may search counts as
closed when its group passes the private-group test below. The test uses only the
modes, owners and gids the vet has already read, and `removedIsVetted`
re-reads the closed directory's mode and owner with the rest, so a mode
opened between the vet and the removal refuses.

*A private group.* Without a closed directory on the way, `checkDir` keeps
its order (link, directory, owner). Other-write set refuses. Group-write set
refuses unless `jobDirVet.groupIsPrivate(gid)` is true, which needs all of:

- the directory's gid is the gid of the person's own account in `/etc/passwd`,
  and isn't 0 or another system group;
- `/etc/nsswitch.conf` names `files` for `passwd` and `group`, and every other
  source it names for `passwd`, `group` or `initgroups` visibly has nothing to
  add at that moment (niwa#1244). `systemd` adds nothing when its userdb folders
  are missing or empty and `/run/systemd/userdb` holds only the sockets of
  systemd's own services that serve no person's account (`io.systemd.Home`
  isn't one of them); `sss` adds nothing when sssd never ran, so that its
  socket `/var/lib/sss/pipes/nss` doesn't exist. Anything else, LDAP and
  winbind included, a missing or unreadable file and a symbolic link are
  could-not-check, so a group whose members the local files don't list is
  never read as private. A stock Ubuntu names `systemd`, and one with sssd's
  packages names `sss` too, which is why naming a source isn't enough to
  refuse;
- no other account is a member: neither the group's member list in
  `/etc/group` nor any `/etc/passwd` entry whose primary gid matches, leaving
  out the person's own account. A missing or duplicate gid line or a
  malformed line refuses as unreadable;
- the files are read through one bounded read each (a size cap, no symlink
  followed), and a short read or a file with no final newline is unreadable.

The test, in `internal/privategroup`, reads files and folder listings only. It
runs no `getent` or `id` and connects to no socket, since a frozen sssd or
userdb service would keep any of them waiting, and `getent group` doesn't show
a member that only systemd's userdb adds. It guards against mistakes, not
against bad faith: a userdb service that is stopped when niwa looks isn't seen.

On darwin the private-group test never passes, because its account data
isn't in those files; a test asserts it, so a different file layout can't turn
that relaxation on. A darwin host relies on the closed directory on the way,
which `~/.claude` at mode 700 gives it. The seam takes the gid from `syscall.Stat_t`, next to the uid and device
`statIDs` reads. Session liveness is still decided before the vet runs, so a
live session in a group-writable directory keeps the instance as
`session-running`, and the relaxation applies only to a finished session's
directories (PRD R7). `walk` applies the same group test to each nested
directory's gid, so a subdirectory changed to a shared group still refuses,
and `removedIsVetted` re-reads the mode and gid and re-runs the test, not only
the device and inode, so a change between the vet and the removal refuses.

Every other failure to finish the vet (a timeout, an unreadable entry, an
unreadable group file) sets `VetError.unreadable`; `VetClass(err)` returns
could-not-check for those and held for a symbolic link, a foreign owner, an
other-writable directory and a group with another member. A refusal over a
group niwa can't tell the members of names the path, the group and what keeps
it from being told, before a kept line's cut at 200 characters, and prints no
account name. Running the command again doesn't change that, so its way out is
`chmod 700` on the folder the jobs directory is in, where the person owns it
and it is on the way from their home directory, and otherwise what has to
change. niwa never changes a mode.

**Alternatives considered.**

- *Clear the bit with `chmod go-w` before the vet.* The vet exists so niwa
  never removes a directory someone else could have written into; clearing the
  bit first hides that the directory was open (`writableRemedy` already says
  this). The PRD puts mode changes out of scope. Rejected.
- *Accept any group-write bit.* A directory shared with a group of other
  accounts is exactly what the vet is for. Rejected.
- *The private-group test alone.* It leaves darwin, whose primary group
  `staff` holds every local account, refusing every job directory made under
  umask 002, even though `~/.claude` lets no one else through. Rejected in
  favour of accepting either test.
- *Read membership with `os/user`.* Go's `os/user` can't list a group's
  members. Rejected for the file seam, with a host whose other account
  sources niwa can't see into falling to could-not-check rather than to accept.

### Decision 6: Reap's lines, count and split (niwa#1079)

**Chosen: `keptUnit` gains the class; the before_remove branch sets it and
`out.kept`; the line and summary read it.** The gate's result already
distinguishes a refusal with a reason from a timeout or an unreadable setting
(`removalGate.exec`, `check`, `askEnded`); the branch passes the result's class
through. The kept line becomes
`niwa: kept <name>: held: <check> check: <evidence>` or
`niwa: kept <name>: could not check: <check> check: <evidence>`; the evidence
is the rule's, byte for byte. `countPass` counts the distinct kept units and
the two classes, and `reapLine` prints `kept N (H held, C could not check)`,
leaving out a zero part and the parentheses when both are zero. The unit
record stores the class on each `UnitKeep` and on `KeptReason`, and
`list_unit.go` and `verdicts.go` copy it to `removal_answer`.

**Alternatives considered.**

- *Only set `out.kept` (the narrow fix for #1079).* The PRD folds the count into
  the answer; a split is what a script and a person need. Rejected.
- *Print the class as a trailing tag.* It hides the word in a long evidence
  line. Rejected for a prefix.

## Decision Outcome

Every keep carries a class set where it's made. One function derives an
instance's answer from its keeps, with held winning, and one table maps the
reasons that keep an instance to an answer. The destroy, cleanup, verdicts and
list documents gain `removal_answer`; a refusal with only failed checks uses
the new `check-failed` reason and a `checks` array. The three causes are fixed
where they arise: the scan names a tip it couldn't place as unverified, the
fork lookup asks the parent, and the vet accepts a group-write bit only for a
group no one else is in. Reap prints and counts the class.

## Solution Architecture

### Overview

```
removal.Check{Class}  workspace.LossKind.Class()   gate result (class)
        \                    |                       /
         +-------- clidoc.Combine(held, failed) -----+
                             |
     removal_answer + checks[] + reason (ReasonAnswer table)
        |            |              |
  destroy/cleanup  verdicts/list  reap lines + summary
```

### Components

- `internal/removal/rule.go`, `repo.go`, `walk.go`, `hold.go`, `records.go`,
  `liveness.go`, `outside.go`: `Check.Class`; sites set it.
- `internal/removal/unit.go`: `UnitKeep` and `UnitKeepOf` carry the class.
- `internal/removal/claude.go`: `groupIsPrivate` seam, `checkDir`, `VetError`
  gains `unreadable`; `VetClass(err)` for callers.
- `internal/removal/git.go`: `ScanFetch` takes the scan's bound and names a
  timeout.
- `internal/workspace/durable.go`, `scan.go`: `judgeTip` and `whyNoHome`,
  `LossKind.Class()`.
- `internal/github/pulls.go`, `internal/cli/destroy_forge.go`: parent lookup.
- `internal/clidoc`: `answer.go` (words, `Combine`, `FailedCheck`),
  `reasons.go` (`check-failed`, `ReasonAnswer`), `clidoc.go` (`Refusal`,
  `Loss`), `unit.go`.
- `internal/cli`: `hand_refusal.go` (text, JSON, way-out lines for a
  could-not-check refusal), `cleanup.go` and `destroy.go` (documents),
  `pass_act.go`, `pass_unit.go`, `pass.go`, `list_unit.go`, `verdicts.go`
  (reap), `destroy_session.go` (vet text).
- `docs/guides/program-results.md`, the removal guide, and the page tests.

### Key Interfaces

```go
// internal/removal
type Class uint8 // ClassHeld (zero), ClassCouldNotCheck
type Check struct{ /* ... */ Class Class }

// internal/clidoc
const (AnswerRemoved = "removed"; AnswerHeld = "held"; AnswerCouldNotCheck = "could-not-check")
func Combine(held, failed bool) string
func ReasonAnswer(reason string) (answer string, decided bool)
type FailedCheck struct{ Check, Attempted, Reason string }
```

### Data Flow

A removal command judges an instance and gets keeps: rule checks (each with a
class) and scan losses (each with a kind, hence a class). It splits them into
held items and failed checks. `Combine` gives the answer. For a refusal the
reason is `unpushed-work` (held, as now) or `check-failed` (no held item); the
text lists held items with their way out, then failed checks with the retry;
the document gets `removal_answer`, `losses` and `checks`. A success document
gets `removed`. Reap runs the same split per unit, prints the prefixed line,
counts both classes, and stores the class in the unit record, from which
`niwa list --json` reads it; `--verdict-only` computes it from the verdict.

### Shared Functions

Four functions this change reads or labels are shared with work that changes
the order of removal steps. This change edits them only as far as the answer
needs, and moves no step:

- `actReap` in `pass_act.go`: the `keep` and `disagree` closures and the
  `keptUnit` and `unitOutcome` they fill get the class and `out.kept`. The
  order of gate, re-read, release record, tombstone, rename, check, walk and
  removal, `renameBack` and the tombstone keeps stay as they are.
- `cleanupIncomplete` and `cleanup_aside.go`: the `cleanupIncomplete` state and
  its `cleanupRefuseWith` calls only gain the answer member
  (could-not-check); the journal, moves and `takeBackRemovalRecord` calls stay.
- `runDestroyInstance` in `destroy.go` and `RemovalStartedError`: the refusal
  built before removal starts gains the answer and text; the sequence after it
  and the take-back stay.
- `disagreementReason` in `pass_marked.go`: unchanged. The class is read from
  the `removal.Disagreement`'s step (vet and gate steps map to a class by a
  switch beside the formatter), not added to the ledger's JSON.

## Implementation Approach

One pull request, built in five commits so each leaves the tests green.

1. **Vocabulary.** `clidoc` words, `Combine`, `FailedCheck`, `check-failed`,
   `ReasonAnswer`, guide rows and page tests. No behavior changes.
2. **Classes.** `Check.Class`, the sites, `LossKind.Class()`, `UnitKeep`;
   tests assert each site's class.
3. **Causes.** The scan change and bound, the fork lookup, the vet seam.
   Tests: clean clone with an unreachable remote (50 commits), a timed-out
   fetch, local-only branch plus failed fetch, fork cases with a fake client,
   umask-0002 job directory with a private group and with a second member.
4. **Commands.** Hand refusal, cleanup and destroy documents and text, vet
   text; the way-out lines per kind; forbidden-string tests.
5. **Reap.** Prefixed lines, `out.kept`, count and split, unit records, list
   and verdicts documents; the guide's kept-lines test.

Existing tests that pin wording change in step with their commit; their kept
or removed outcome doesn't change, except the vet test for a private group.

## Security Considerations

The change makes niwa say more about why it kept an instance and removes one
refusal, so the review is of that one.

**The vet change.** The vet protects against removing a directory another
account could have written into. A directory writable by a group with another
member, by others, or owned by someone else still refuses. The new acceptance
needs the group to be the person's own with no other member, and the answer
to that comes from files niwa reads, so a group it can't read refuses. A
person who adds an account to their group later changes the answer on the next
run, because it's read each time. The decision isn't cached.

**Text and JSON.** The failed-check `attempted` and `reason` strings come from
git and the forge and pass the same scrub the evidence passes (`Clean`). A
value that fails it is replaced by a fixed placeholder, never dropped, so a
hostile remote name or git message can't hide a failed check. One test covers
the `checks` text, the reason words and reap's kept-line evidence. Nothing new
reaches a shell. The way-out lines name paths with the existing
`ShellWord` quoting.

**Fork lookup.** A failed or ambiguous lookup keeps the branch; only an open
pull request in the parent whose head commit holds the local tip passes it, so
commits made after the push still keep the branch. The head owner and branch
are validated and encoded in the query.

The group files are the same root-owned files the system trusts for access
decisions, read with the limits above. No new network host, dependency or
stored data.

## Consequences

### Positive

- A failed check never reads as unpushed work, and no could-not-check refusal
  offers a discard option.
- A script reads one member for the answer in all five documents.
- A host with group-writable job directories removes a finished session without
  a per-session repair.
- Reap's summary matches its lines.

### Negative

- The kept line gains a word, so scripts that match the whole line see a
  change; the evidence part is unchanged.
- Two vet outcomes depend on files niwa reads (`/etc/group`, `/etc/passwd`); a
  host with another source of group data keeps refusing, as could-not-check.
- A fork whose pull request sits in a repository niwa can't search stays
  blocked until it has an open pull request in the parent.

### Mitigations

- The guide lists the new line forms and the reason words.
- The could-not-check refusal says what to run again and, for a permanent
  cause, what to fix.
- The vet's refusal for an unreadable group names the fixed file it couldn't
  read and no account or group name.
- The could-not-check refusal's way-out builder in `hand_refusal.go` says to
  run the command again and, for a remote that stays unreachable, to fix or
  remove the remote in the git configuration; a commands-commit test asserts
  those substrings and the absence of the discard options.
