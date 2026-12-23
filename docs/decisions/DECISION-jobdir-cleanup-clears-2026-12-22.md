---
status: Accepted
decision: |
  `niwa cleanup` itself unlinks the named pipes, sockets and refused symbolic
  links under `tmp/` in a finished session's job directory, right before it
  asks Claude Code to remove the session, when they are all the job-directory
  vet refuses and every other check has passed. It needs no flag. It never
  opens an entry or follows a link, and it puts the links back when Claude
  Code keeps the session. The vet itself is as strict as before, but lists
  every entry it refuses, each with what clears it. `niwa destroy`,
  `niwa reap` and `niwa watch discard` clear nothing.
rationale: |
  The vet exists because Claude Code deletes a job directory by means niwa
  can't see, and might follow something out of it. Unlinking a pipe, a socket
  or a link removes one name and touches nothing else, so clearing them first
  leaves nothing for that delete to follow. Without it, a worker's ordinary
  leftovers needed a person to delete files by hand, one refusal at a time.
---

# DECISION: niwa cleanup clears pipes, sockets and links from a job directory

## Status

Accepted

## Context

The vet that runs before every `claude rm` refuses a job directory holding a
pipe, a socket, or a symbolic link that doesn't end at a regular file inside
the directory. Workers leave all three in their scratch directory: a test's
control pipe, a server's socket, a link to a worktree, a clone that tracks a
link to a directory. The session that dispatched such a worker couldn't clean
it up. The refusal named the first entry only, so a directory with several took
as many attempts, and for a link the way out was a person's.

[DECISION-jobdir-vet-links-2026-12-03.md](DECISION-jobdir-vet-links-2026-12-03.md)
considered having niwa unlink the links and turned it down, because a
`claude rm` that then failed would leave the directory changed.

## Decision

The vet goes on past an entry it refuses and lists them all. It accepts
exactly what it accepted before.

`niwa cleanup` clears an entry when it is a pipe, a socket or a refused link,
lies under a `tmp` that is a real directory, belongs to the person, and is on
the job directory's filesystem. It does so only when every entry refused is
one of these, and only after every other check has passed. Unpushed work is
judged with the entries still in place, so a link a scratch clone holds
untracked still needs `--discard-unpushed`.

Each entry is unlinked by name from a descriptor of its directory. That
descriptor is reached from the vetted job directory one component at a time
with `O_NOFOLLOW`, and the entry has to be the inode, type and owner the vet
read. Removing one link can leave another dangling, so the vet and the clear
repeat until the vet passes. `claude rm` then runs behind its own, unchanged
vet.

When an entry can't be cleared, or Claude Code keeps the session, the links go
back with the targets they had. A link a scratch clone tracks would otherwise
read as a deletion there, and the next cleanup would refuse it as unpushed
work. This answers the earlier objection for links. Pipes and sockets stay
gone, since nothing can use one once its process has ended.

## Alternatives considered

- **Accept these entries in the vet.** Removing a link removes only the link
  in any ordinary delete, but niwa can't see how Claude Code deletes, and that
  is the reason for the vet. Clearing first doesn't depend on it.
- **A flag that turns clearing on.** The entries hold no work, and work is
  already behind `--discard-unpushed`, so a flag would only add an attempt.
- **Clear anywhere in the job directory.** Outside `tmp/` the files are Claude
  Code's own, and niwa doesn't know what a link there is for. The refusal
  names an `rm` instead.
- **Clear in destroy and reap too.** A reap runs with nobody watching, and
  `niwa cleanup` is what a dispatching session runs. Both list the entries and
  name it.

## Consequences

A session above a worker can remove it whatever pipes, sockets and links it
left in its scratch directory. A refusal that remains names everything to do
at once.

Between the last check of an entry and its unlink, another process of the same
person could put a file at that name, and the file would be unlinked. The
session has ended by then and the directory is about to be deleted whole, and
the call used can't remove a directory. A cleanup killed between the clear and
the put-back leaves the links gone; a scratch clone that tracked one then shows
it as deleted, and `--discard-unpushed` lets that go.
