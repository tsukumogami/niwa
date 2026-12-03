---
status: Superseded
superseded_by: docs/decisions/DECISION-jobdir-vet-file-links-2026-12-03.md
decision: |
  The job-directory vet that runs before every `claude rm` keeps refusing
  every symbolic link, wherever it points: inside the job directory, at the
  job directory itself, and at the jobs root or on the way to it. When
  destroy or a worker's cleanup refuses on a link, it now names the way out,
  printed after the failure's bounded text. For a link inside the job
  directory: remove what holds it and run the command again, or check where
  every link points, then run `niwa destroy --keep-session` and
  `claude rm <id>`. For a job directory reached through a link: run
  `niwa destroy --keep-session`, check where the link points, then run
  `claude rm <id>`. A reap the vet keeps leaves the instance for
  `niwa destroy`, which prints the way out.
rationale: |
  niwa doesn't delete the job directory. Claude Code does, by its own means,
  and niwa can't see whether that delete follows a link. Refusing every link
  keeps the vet's guarantee without depending on that. What made the refusal
  a dead end was that it named the link and nothing else, so a routine
  scratch clone left an instance nobody knew how to destroy. Naming the way
  out fixes that without widening what the vet accepts.
---

# DECISION: the job-directory vet refuses every link and names the way out

## Status

Superseded by
[DECISION-jobdir-vet-file-links-2026-12-03.md](DECISION-jobdir-vet-file-links-2026-12-03.md),
which accepts a link that ends at a regular file inside the job directory.

## Context

`niwa destroy`, `niwa reap` and the cleanup that removes a stopped worker all
vet a Claude Code session's job directory before they run `claude rm`. The vet
(`internal/removal/claude.go`) Lstats every entry, follows no link, and fails
on anything that isn't a regular file or a directory. A failure means no
`claude rm` call is made, and destroy stops with nothing removed. `--force`
doesn't skip the vet. `--keep-session` does, because it passes no session to
`claude rm`.

The vet exists so removal can't reach outside the job directory. niwa doesn't
do that removal itself. `claude rm` makes Claude Code delete the job directory
by its own means, which niwa can't see or pin across Claude Code versions, so
niwa can't rely on that delete leaving a link unfollowed.

Workers keep scratch clones under their job directory's `tmp/`, and some
repositories track symbolic links. shirabe tracks five, all relative links to
files in the same repository. A worker holding such a clone fails the vet with
"a symbolic link at <path>", and before this change the refusal said nothing
more. The instance stayed, and the only way through, `--keep-session`, wasn't
mentioned anywhere near the failure.

## Decision

The vet keeps refusing every symbolic link, at every level it checks. Each
link refusal carries a way out (`VetError.Remedy`, read with
`removal.VetRemedy`). Destroy and a worker's cleanup print it after the
failure's text, outside the 400-byte bound that text is cut to, so a long path
can't cut it off. The reap pass keeps its reason as it was. Its reports cut
kept reasons to 400 and 200 bytes, so a way out added there would be cut off
on a long path, and showing part of it is worse than showing none. A unit the
reap keeps stays in place, and `niwa destroy` on that instance prints the way
out in full.

For a link inside the job directory:

> niwa won't pass a job directory holding a symbolic link to claude rm. Remove
> what holds the link (a scratch clone, say) from the job directory and run
> this again, or check where every link points, then run niwa destroy
> --keep-session and claude rm <id> yourself.

For the job directory itself, the jobs root or a directory on the way to it:

> niwa won't pass a job directory reached through a symbolic link to claude
> rm. Run niwa destroy --keep-session, check where the link points, then run
> claude rm <id> yourself.

Neither way out sends anyone to `claude rm` before they have checked where the
link points. Refusals that aren't about a link name no way out.

## Alternatives considered

- **Accept a link whose target, resolved lexically from the link's directory,
  stays inside the job directory.** Lexical resolution disagrees with the
  kernel when the target runs through another link and then `..`. With
  `J/b -> .` and `J/a -> b/../x`, `a` resolves lexically to `J/x`, inside, but
  on disk to `J/../x`, outside, because the kernel resolves `b` before it
  applies `..`. It would also accept links to directories, which matter only if
  the delete follows links, and that can't be known.
- **Refuse by default, with a flag that accepts links inside the job
  directory.** The flag would need the same confined check as accepting them
  outright, and the routine case would still fail until someone learned the
  flag.
- **niwa unlinks the links itself before `claude rm`.** niwa would write inside
  the job directory before the session is removed, and leave it changed if
  `claude rm` then failed.

## Open question

Accepting only a link that ends at a regular file inside the job directory
remains open. The target would be resolved on disk through an `os.Root` opened
on the job directory, so a chain that leaves the directory at any step fails,
and the target would have to be a regular file on the jobs root's device.
Removing a path that is a link to a file only removes the link, and a
recursive delete never descends through one. Links to directories, dangling
links and links that leave would still be refused. Lexical resolution can't
stand in for the on-disk resolution, because of the `J/b -> .`,
`J/a -> b/../x` case above.

## Consequences

Nothing the vet refused before is accepted now, so its guarantee is unchanged.
A worker whose job directory holds a clone with tracked links still can't be
destroyed in one step. The refusal now says what to do: remove the clone and
run the command again, or keep the session and remove it with `claude rm`
after checking the links. Tests pin both ways out, a refusal for every kind of
link (a file or directory inside, a dangling link, an absolute escape and one
by `..`), and the job-directory and jobs-root cases.
