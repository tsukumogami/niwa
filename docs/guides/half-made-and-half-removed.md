# Half-made and half-removed instances

An instance whose create or removal stopped part way is still there, and niwa
says so instead of hiding it. This guide covers what each state means, what
finishes it, and what to do by hand when niwa can't.

## What the marker says

Every instance has a marker, `.niwa/instance.json`, with a `lifecycle` field.
An empty or missing field reads as ready, so instances made before the field
existed are ready.

- `provisioning`: a create wrote the marker and hasn't finished. `niwa list`
  shows `(half-made)` when nothing holds the instance's lock and `(being made)`
  when a create is still running.
- `removing`: a removal began. `niwa list` shows `(half-removed)`.
- A directory holding nothing but an empty `.niwa/` is also listed as
  `(half-removed)`. It is what a removal leaves when it stopped after deleting
  the marker. A directory with nothing in it at all isn't listed: a create may
  have claimed it a moment ago.

With `--json` the same instances carry `state` set to `half-made`,
`being-made` or `half-removed`.

A create that fails, rather than being killed, cleans up after itself. It
removes the directory if it made it, or claimed it while it was empty.

Once a repository's setup script may have run there, niwa looks first for work
the script left, such as a commit that is nowhere else, a new file, or a change
to a file niwa wrote. It asks the same checks a removal asks. If they find
something, or can't tell, the directory stays and the error names it, says why,
and gives the command that removes it. `niwa list` shows it as `(half-made)`,
and a later create or dispatch doesn't build in it. Push what you want to keep,
or move it out, since a copy leaves the original there. Then run the
`niwa destroy` the error printed, which checks again and says what is still
there. When niwa can't read the directory's marker, `niwa destroy` can't take
it, so the error links to the steps for removing it by hand instead, and
`niwa list` shows it with no state, or not at all when the marker is gone. A
dispatch that fails or is interrupted while its instance is being made keeps it
the same way. No session belongs to it, so `niwa cleanup` can't take it, and a
reap keeps it while the checks still find something. A restore by `niwa resume`
keeps it too, and no resume starts the session in it: after the `niwa destroy`,
the next `niwa resume` restores the instance and continues the session.

A directory that was there before the create is kept: its own marker goes back as
it was, and the error says the folder was kept. That doesn't mean nothing in it
changed. Files the create had already written stay, and those niwa writes, such
as the root `CLAUDE.md`, may have replaced yours. A repository folder that holds
files but no `.git` isn't protected either: the clone step can clear it.

## How a removal goes

Every removal route (`niwa destroy`, `niwa cleanup`, `niwa reset`, the reap
pass) judges first and deletes after. In order:

1. The keep judgment, every hook that can refuse and the look for mounts (below).
   Nothing is changed.
2. The flip: the marker's lifecycle becomes `removing`, and what the judgment
   read is read again. When one instance is removed, that includes a last look
   for a file, folder or repository that wasn't there before. A change found
   there, or a read that fails, puts the marker back to ready and keeps the
   instance. If the marker can't be put back, the message says so: nothing was
   removed, but the instance reads `half-removed` until the next removal, which
   judges it again.
3. The removal record of released work, `claude rm` for the agent's entry, a job
   directory Claude Code left behind, and the linked worktrees, which are removed
   in place.
4. Each clone and other top-level entry is renamed whole into
   `.niwa/removing/` and deleted from there, then the rest of `.niwa/`, the
   marker, the empty `.niwa/` and the directory.
5. The workspace's on-reap command, then the session record. A command that
   fails keeps the record, and a later reap runs it again.

A clone is never half-deleted where a person's tools can still see it: it is
either in its place whole or in the staging directory. Anything that stops
after the flip leaves a directory that reads `half-removed`.

## What happens at a mount

The files under a mount point may belong to another place: a bind mount of your
own checkout, a network share, a second disk. Deleting the directory would delete
them there. So before niwa deletes anything it asks the system what is mounted,
and when a mount point is the directory or lies anywhere in it, nothing is
removed. The message names the mount point:

```
nothing was removed: instance test-ws-7 was kept: unmount /home/me/ws/test-ws-7/data first: it is a mount point, and the files under it may belong to another place
```

Unmount it and run the same command again. No flag skips this, `--force` and
`--discard-unpushed` included. It holds for:

- an instance, in `niwa destroy`, `niwa cleanup`, `niwa retire`, `niwa reset` and
  the reap pass. A reset looks before it stops a session.
- a whole workspace, in `niwa destroy --workspace` and in `niwa destroy` where
  there are no instances. A mount anywhere below the root counts, also one outside
  the instances, and every instance stays. niwa looks again after you confirm,
  before each instance and before the root. A mount made in between stops it
  there, and what it had removed by then is gone.
- a linked worktree, in `niwa worktree destroy` with and without `--force`, and
  when a removal finishes one that an earlier run began.
- a build tree the reap pass trims. The tree stays, and the pass goes on.
- a session's job directory.
- files niwa kept from a removed instance, in `niwa kept clear` and when they
  come due. What has a mount in it stays kept.

Without `--force` an instance or a linked worktree can be refused earlier, for
unsaved work, and files in a mounted folder count as such work. That message
names the files and not the mount. Nothing is removed then either.

A folder mounted from the same filesystem counts like any other. When niwa can't
read the list of mounts on Linux or macOS, or the list is empty or cut short, it
removes nothing and says that it doesn't know whether something is mounted there.

Two limits. A mount made after the look isn't seen, and only the mounts that
niwa's own process can see count: one made in another mount namespace, such as a
container's, isn't among them.

## Finishing a half-removed instance

Run the same removal again, for example `niwa destroy <name>`. Before it
judges anything it deletes what the earlier run staged and finishes each
worktree the earlier run had begun removing, then goes on as a fresh removal.
It starts again as many times as it needs to.

The instance is kept, as a check that couldn't run, when:

- a command that doesn't run that first step (`niwa reset`, a verdict-only
  `niwa reap`, a whole-workspace destroy) finds staged remains in a
  `removing` instance. It names `niwa destroy <name>`, which does run it.
- the first step itself fails. Fix what it names and run the command again.

Like every keep, these name what makes the instance safe to remove (push the
work, `niwa release add`, copy it out), never `--force` as the next step. A
refused `niwa reset` also ends with its `--force` command, unless the session
records can't say whose the instance is, as when a damaged one may name it:
`--force` refuses then too.

## When an older niwa made it

A niwa from before this change knows nothing of the marker's `removing` value,
and `provisioning` is the only one it reads. An instance an older niwa left
half-made or half-removed is read by it as it always was. Don't run an older
niwa against an instance a newer one is removing: it reads a `removing` marker
as a ready instance and judges its half-deleted clones as they stand.

## Removing one by hand

niwa keeps an instance, and says why, when it can't use the marker or `.niwa/`:

- the marker is missing from a directory that holds other files, or can't be
  read or parsed;
- a clone can't be read;
- `.niwa/` or `.niwa/instance.json` is a symbolic link. niwa never follows
  one there. A link anywhere else in the instance is removed as a link.

For these, copy out anything you need, then delete the directory yourself.
niwa won't do it because it can't tell what the directory holds.
