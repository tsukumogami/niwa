---
status: Accepted
decision: |
  The job-directory vet that runs before every `claude rm` accepts a symbolic
  link inside the job directory when, and only when, its target resolved on
  disk is a regular file inside the job directory, on the jobs root's device.
  The target is resolved through an `os.Root` opened on the job directory,
  so a chain that leaves the directory at any step fails. Every other link
  is still refused with a way
  out: links to directories, dangling links, absolute links, links that leave
  by `..` or through another link, and links to anything that isn't a regular
  file. A link at the job directory itself, at the jobs root or on the way to
  it is refused as before.
rationale: |
  Removing a path that is a link to a file removes only the link, and a
  recursive delete never descends through one, so such a link can't lead
  `claude rm` out of the job directory, however Claude Code does its delete.
  Resolving the target on disk, as the kernel would, keeps a chain like
  `J/b -> .`, `J/a -> b/../x` from passing as a link to `J/x`. The routine
  case, a scratch clone of a repository that tracks relative links to its own
  files, no longer stops destroy.
---

# DECISION: the job-directory vet accepts in-directory links to regular files

## Status

Accepted. Which links the vet accepts still stands. The way out it quotes for a
link inside the job directory, and the vet stopping at the first entry it
refuses, are replaced by
[DECISION-jobdir-cleanup-clears-2026-12-22.md](DECISION-jobdir-cleanup-clears-2026-12-22.md).

## Context

`niwa destroy`, `niwa reap` and the cleanup that removes a stopped worker all
vet a Claude Code session's job directory before they run `claude rm`. Claude
Code deletes the job directory by its own means, which niwa can't see, so the
vet makes sure nothing that delete might reach lies outside the directory.

[DECISION-jobdir-vet-links-2026-12-03.md](DECISION-jobdir-vet-links-2026-12-03.md)
kept the vet refusing every symbolic link and gave each refusal a way out. It
left one question open: accepting only a link that ends at a regular file
inside the job directory, with the target resolved on disk through an `os.Root`
opened on the job directory, so a chain that leaves the directory at any step
fails, and the target on the jobs root's device. Removing a path that is a link
to a file only removes the link, and a recursive delete never descends through
one. Links to directories, dangling links and links that leave would still be
refused. Lexical resolution can't stand in for the on-disk resolution, because
of the `J/b -> .`, `J/a -> b/../x` case: lexically `a` ends at `J/x`, but on
disk the kernel resolves `b` to `J` before it applies `..`, so `a` ends at
`x` beside the job directory.

Scratch clones under a worker's `tmp/` routinely hold such links. shirabe
tracks five, all relative links to files in the same repository, and each one
stopped destroy.

## Decision

The vet accepts a link inside the job directory only when its target is a
regular file inside the job directory, on the jobs root's device. It finds the
target by resolving the link on disk:

- An `os.Root` is opened on the job directory, and the vet checks it is the
  directory it Lstat'd (same device and inode). If it isn't, the vet fails
  with a plain reason and names no way out, since no link was refused.
- The link is resolved with `Stat` through that root, which follows the link
  and every link after it on disk, and fails when the chain leaves the job
  directory at any step, on an absolute target, a loop or a dangling link.
- What the resolution ends at must be a regular file, and its device must be
  the jobs root's.

The chain cases are pinned by tests against that resolution, each with a
target spelled out rather than built by a path join that would clean it. They
include `J/b -> .` with `J/a -> b/../x`, where the test first reads the file
through `a` to show the kernel really ends outside, and the vet refuses `a`.
A change in how `os.Root` resolves would fail those tests.

An absolute link to a file inside the job directory is refused. That's stricter
than "in-directory links to regular files" reads, and it's on purpose: the
resolution goes through `os.Root`, which takes only relative targets.

An accepted link is never followed. The walk doesn't descend through it, and
its target, an entry of the job directory, is checked on its own.

Every link the vet still refuses names a way out. For a link inside the job
directory:

> niwa passes a job directory to claude rm only when each symbolic link in it
> ends at a regular file inside it. Remove what holds this link (a scratch
> clone, say) from the job directory and run this again, or check where the
> link points, then run niwa destroy --keep-session and claude rm <id>
> yourself.

The way out for the job directory itself, the jobs root or a directory on the
way to it is unchanged.

## Alternatives considered

- **Keep refusing every link.** That's what the superseded record decided. It
  holds the guarantee but leaves the routine scratch clone stopping destroy,
  for links that can't lead the delete anywhere.
- **Resolve the target lexically from the link's directory.** It disagrees
  with the kernel on the chain above: it puts `J/a` at `J/x`, inside.

## Consequences

A job directory whose links all end at regular files inside it now passes the
vet, so a worker holding a clone of a repository that tracks only such links
can be destroyed in one step. Nothing the vet accepts can lead a delete out of
the job directory: an accepted link is a link to a file, which a delete
removes without following. The vet does one more resolution per link, and it
still fails on the first entry it refuses. Tests pin the accepted cases (a file beside the
link, a file reached by `..` that stays inside, a chain of links ending at a
file) and the refused ones (a directory, a dangling link, a loop, an absolute
link inside or out, an escape by `..`, the `J/b -> .`, `J/a -> b/../x` chain,
a pipe, a file on another device), plus the root that isn't the checked job
directory and the job-directory and jobs-root cases.
