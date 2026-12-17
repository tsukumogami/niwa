---
schema: brief/v1
status: Accepted
problem: |
  A niwa refusal doesn't say whether it found work or couldn't check. A failed
  fetch of the default branch reads as unpushed work and points at --force,
  and a refusal like the job directory's file mode names neither work nor a
  check. People discard work or get stuck.
outcome: |
  Every removal command answers one of three ways: removed, kept because named
  items are held, or kept because a named check couldn't run. The third offers
  retrying, never discarding, and the JSON answer tells the three apart for
  reap, destroy and cleanup alike.
---

# BRIEF: removal-refusal-kinds

## Status

Accepted

This brief frames how niwa's removal commands report a keep. The downstream
PRD owns the requirements: the wording, exit codes and the shape of the JSON
answer. It builds on the keep rules already merged for hand removal and the
reap set, and doesn't change them.

## Problem Statement

niwa has three ways to remove an instance: `niwa reap`, `niwa destroy` and
`niwa cleanup`. Each can decline. Today the decline carries one of several
shapes, and they don't line up with what a person needs to know, which is
whether niwa found work it would lose, or whether niwa couldn't tell.

Four tracked problems show the gap. When the fetch of the remote's default
branch fails, `niwa cleanup` reports a plain clone of main as holding hundreds
of unpushed commits, because the commits couldn't be compared and every one of
them reads as local (tsukumogami/niwa#686). On a host whose default file mode
is group-writable, every Claude Code job directory fails niwa's mode check, and
the refusal names no way out (tsukumogami/niwa#687). A fork branch whose pull
request niwa can't look up in the parent repository is reported as unverified
and blocks `niwa destroy`, though the only fact established is that the check
didn't finish (tsukumogami/niwa#331). And when the workspace's
`before_remove` command keeps an instance, `niwa reap` prints the keep and
then summarises "kept 0" (tsukumogami/niwa#1079).

The cost is on the person reading the refusal. "Unpushed work" sends them
toward `--force` or `--discard-unpushed` when nothing was found to discard. A
refusal that names nothing leaves them with no step to take at all. And a
script reading the JSON has no field that separates "held" from "couldn't
check", so it can't decide whether to retry or to stop.

## User Outcome

A person who runs a removal command gets one of three answers and can tell
which from the first line. The instance is removed. Or it is kept because
named items are held: a commit that isn't pushed, a hold marker, a file that
isn't in any repository. Or it is kept because a named check couldn't run: the
fetch of the default branch failed, the forge couldn't be asked, the job
directory couldn't be vetted.

For a held keep the refusal names each item and what makes it safe to remove:
push it, record it with `niwa release add`, or copy it out. For a could-not-
check keep it names the check, says why it failed, and offers retrying. It
doesn't call anything unpushed and doesn't offer discarding as the way out.

A host with group-writable job directories no longer hits a refusal for the
directory's mode when it removes a finished session's instance. Someone
scripting around niwa reads a field in the JSON answer and gets the same three
outcomes from reap, destroy and cleanup, in one shape.

## User Journeys

### A person cleans up on a flaky network

They run `niwa cleanup` on a session whose clone is an old checkout of main
with nothing local, and the remote can't be reached. Today they're told the
instance holds unpushed commits. After this, they're told the fetch of the
default branch failed and nothing was compared, and that retrying once the
network is back is the next step. No discard flag is mentioned.

### A person tries to remove an instance with one unpushed commit

They run `niwa destroy` and the instance has a commit no remote holds. The
refusal says the instance is kept because that commit is held, names it, and
says to push it, release it, or copy it out. This case reads the way it does
today; the change is that it is now clearly distinct from the one above.

### A person on a group-writable host removes a finished session

Their umask makes every job directory group-writable. They run `niwa cleanup`
or `niwa reap` on a finished session's instance. The removal goes ahead, with
no refusal about the job directory's file mode.

### A script reads the answer

A wrapper around `niwa reap --json`, `niwa destroy --json` and
`niwa cleanup --json` decides what to do next. It reads one field and
branches: removed, held (stop and tell the person what is held), or could not
check (retry later).

## Scope Boundary

### In scope

- The three-way answer (removed, held, could-not-check) for every command that
  removes an instance, in the human text and in the JSON.
- Moving every refusal that is today an unknown or a failed check into the
  could-not-check kind, with the check named and retrying offered: the failed
  default-branch fetch (tsukumogami/niwa#686), a forge lookup that couldn't be
  completed, including the unverified case of a fork branch
  (tsukumogami/niwa#331), and any check the removal rule couldn't run.
- Removing the refusal for the job directory's file mode on hosts whose default
  mode is group-writable (tsukumogami/niwa#687).
- Counting an instance the workspace's pre-removal command kept in the
  summary of a background pass, or folding that count into the three-way answer
  (tsukumogami/niwa#1079).
- A refusal naming what makes the instance safe to remove, never forcing the removal as
  the expected next step.
- Where each remaining edge case falls, such as a pull request that merged
  with later commits behind it, and how a group-writable host passes the job
  directory check. The PRD and the design settle these.

### Out of scope

- The keep rules themselves. What the rule, the hand-removal scan and the
  recorded pull-request heads decide to keep stays as already merged.
- The order of a removal that can be retried, directories left half-removed or
  half-made, and a removal that was interrupted. Other work scopes those.
- The options that waive held work. They keep their meaning for held work;
  they just stop being the way out of a could-not-check keep.
- Any new configuration key.
