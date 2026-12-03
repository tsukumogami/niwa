---
status: Accepted
decision: |
  The job-directory vet that runs before every `claude rm` also accepts a
  symbolic link inside the job directory that leaves it, when, and only when,
  the link resolved on disk ends at a regular file directly inside `/bin`,
  `/sbin`, `/usr/bin` or `/usr/sbin`, and that file and that directory are
  each owned by root with no group or other write permission. The set is
  matched on the fully resolved path, never on the link's text or a hop in
  between. Every other link that leaves the job directory is refused exactly
  as before, with the same reason and the same way out.
rationale: |
  A PATH shim such as `tmp/bash32/bash -> /bin/bash` is an ordinary way to run
  a script under the shell a platform ships, and a session keeps its scratch
  files in its job directory. Removing the shim removes only the link, so it
  can't lead `claude rm` to the binary, the same reason links to files inside
  are accepted. Accepting it in the vet fixes reap for every session that
  makes one, with no new place for sessions to learn and nothing added to
  dispatch.
---

# DECISION: the job-directory vet accepts PATH shims to system binaries

## Status

Accepted

## Context

`niwa destroy`, `niwa reap` and the cleanup that removes a stopped worker all
vet a Claude Code session's job directory before they run `claude rm`.
[DECISION-jobdir-vet-file-links-2026-12-03.md](DECISION-jobdir-vet-file-links-2026-12-03.md)
settled which links inside the job directory pass: a link whose target,
resolved through an `os.Root` opened on the job directory, is a regular file
inside it. Any link that leaves the directory fails, since the `os.Root`
refuses an absolute target and a chain that steps outside.

A worker put a PATH shim in its job directory so it could run a script under
the system shell:

```
<job dir>/tmp/bash32/bash -> /bin/bash
```

At reap the vet refused it ("doesn't end at a file inside the job directory:
path escapes from parent"), and getting past it took a hand deletion of the
link and a second destroy. Every session that shims a system binary in its
job directory hits the same refusal.

## Decision

When the `os.Root` can't resolve a link inside the job directory, the vet
gives it one more chance before refusing it. The link passes only when all of
these hold:

- `filepath.EvalSymlinks` resolves the link on disk, following every link in
  the chain, to a clean absolute path. A dangling link or a loop fails here.
- The directory of that resolved path is exactly one of `/bin`, `/sbin`,
  `/usr/bin` or `/usr/sbin`. The match is on the resolved path, so
  `/binx/tool`, `/bin/../etc/hosts` and a file in a subdirectory of `/bin`
  don't match.
- Read with Lstat, that directory is a real directory and the resolved path is
  a regular file. A link to a system directory itself, to a directory inside
  one, or to a pipe or device fails.
- The file and the directory are each owned by root, with no group or other
  write permission. These checks run on the final file and directory the
  chain ends at, never on a hop in between.

When any of these fails, the vet refuses the link exactly as it did before:
the same reason text and the same way out. A link the `os.Root` does resolve
is judged as before too, so a link to a directory or a pipe inside the job
directory is still refused.

An accepted shim is never followed. The walk doesn't descend through it, and
removing it removes only the link.

On Linux with a merged `/usr`, `/bin` and `/sbin` are links to `/usr/bin` and
`/usr/sbin`, and a shim to `/bin/bash` resolves into `/usr/bin`, which is in
the set.

## Alternatives considered

- **A supported shim location outside the job directory.** niwa would give
  each session a place for PATH shims, inside the instance say, that destroy
  removes with the instance, and the vet would stay as strict as it is. It
  lost because it fixes nothing for the case that happens: a session keeps its
  scratch files in its job directory's `tmp/`, so a shim lands there unless
  every session learns the new place or a helper makes shims for it. It also
  needs new launch-time plumbing to create the directory and tell the session
  where it is, which puts the change on the dispatch path, where the vet
  change stays on the removal path alone.
- **Accept any link that leaves the job directory and ends at a regular
  file.** Removing such a link also removes only the link, but it drops the
  line the file-links record drew, that nothing outside the job directory is
  trusted by default. A narrow, named set keeps a widening a deliberate
  choice.
- **Match the set on the link's text or on a cleaned lexical path.** A lexical
  match disagrees with the disk on chains and `..` after a link, the reason
  the file-links record resolves on disk. Matching the resolved path leaves
  no prefix or `..` trick.

## Consequences

A session that shims a binary in `/bin`, `/sbin`, `/usr/bin` or `/usr/sbin`
from its job directory can be reaped with no hand step and no `--force`.
Every other link that leaves the job directory is still refused as before,
and the file-links record's rules for links inside are unchanged.

Known limits, left out on purpose so that widening the set is a deliberate
choice:

- A target that resolves through a Linux alternatives link into `/usr/lib/...`
  or another directory outside the set is refused, even when it starts at
  `/usr/bin`.
- Package-manager directories such as `/usr/local/bin` and
  `/opt/homebrew/bin` aren't in the set, since the person can write to them.
- A distribution that keeps system binaries somewhere else, such as NixOS's
  `/run/current-system/sw/bin`, isn't covered.

Tests pin the accepted shims (absolute, by `..`, through a link outside, and
through a link inside a system directory, plus a real `/bin/sh` shim through
the vet and through `niwa destroy`) and the refused ones (a prefix directory,
a `..` back out of a system directory, a file in a subdirectory of one, a
directory inside one, the directory itself, a dangling link, a pipe, a
group-writable file, a file outside the set, a chain through an outside link
that ends outside the set, another owner or group or other write on the file
or the directory). One test pins the whole refusal text.
