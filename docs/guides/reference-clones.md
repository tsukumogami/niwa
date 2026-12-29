# Reference Clones

niwa keeps one host mirror per repo and workspace, and a new clone can borrow
git objects from it instead of downloading its own copy of the whole history.
This guide says where the mirrors live, how to turn borrowing off, how to make
an instance independent of the mirrors with `niwa dissociate`, how to purge a
commit that must not stay on the host, what the removal check reads from a
mirror, and how to have a broken one rebuilt.

Borrowing is on by default wherever a workspace root exists: instances that
live in their own directories under a workspace root, the layout `niwa create`
makes, borrow with no config change. A single-instance layout, where the
instance is itself the root and there's no workspace root above it, keeps
making full clones. Clones made before borrowing was turned on stay full
clones; only clones made after it borrow.

## Where the mirrors live

A workspace's mirrors live under `~/.niwa/w-<key>/mirrors/`, where `<key>` comes
from a hash of the workspace root's path:

```
~/.niwa/w-<key>/mirrors/
├── <repo>                         # the stable path, a link into .store/
├── .store/<repo>-<stamp>-<rand>/  # the store the link names now, and older ones
└── .meta/                         # state files, store records, mirror.log
```

A borrowing clone's `.git/objects/info/alternates` holds one line, the stable
path followed by `/objects`. It never names a `.store/` directory, so a
restore that builds a new store and moves the link keeps every borrower
reading. Only new clones borrow: a clone that already exists is never turned
into a borrower, or back into a full clone, by `niwa apply` or any other
command except `niwa dissociate`.

## When a repository's folder already holds something

`niwa apply` clones a repository, borrowing or in full, only into a folder that
is missing or empty. It looks before the first attempt:

- A folder with a `.git` in it, a directory or a file, is a clone already. Apply
  never clears it.
- A folder that holds files but no `.git` is left as it is, and the repository
  fails without a retry:

  ```
  cloning repo myapp: /path/to/instance/tools/myapp has files in it but isn't a git clone, so niwa left it as it is. Move the files somewhere else or remove the folder, then run the command again
  ```

- A plain file at that path, a symlink that points to nothing, and a folder niwa
  can't read fail the same way, with the message saying which it is.

In `niwa apply` the first repository that fails ends the run: clones still going
are stopped and cleared, and the next apply makes them. Only
`niwa workspace make` and `niwa workspace retry` go on past a repository that
fails.

A folder with only files niwa wrote in it counts as holding files too. There is no
flag to clear the folder anyway: move the files or remove the folder yourself.

When a clone into a missing or empty folder fails for a reason that may pass, niwa
clears what the attempt left and tries again. It looks once more just before each
full clone starts, and git itself refuses a folder that isn't empty, so a file that
turned up in between is kept and the repository fails as above. A file put in the
folder while git is cloning into it, or before a failed attempt has been cleared, is
removed with that attempt's leftovers. A `niwa create` that fails removes the
instance it was making, with anything put in it meanwhile.

When the repository's folder is itself a symlink to an empty folder, niwa clones
through it but never empties what it points to. If a failed clone leaves anything
there, it stays and the repository fails without another attempt. Remove it before
you run apply again: when it includes a `.git`, the next apply takes it for a
finished clone. A symlink further up the path changes nothing.

Until a `niwa workspace retry` has finished, don't add files to the folder of the
repository it's setting up. When the clone works but a later step fails, niwa takes
back what it wrote, and that removes the new clone with everything in its folder,
files you added included. A setup script has no time limit, so this
can take as long as the repository's own scripts do.

## When a lost mirror held the only copy of a commit

A mirror keeps commits the remote has dropped, and borrowing clones read them
from there. If such a mirror is lost, the restore can't bring those commits
back, and any ref that names one is unreadable from then on. That matters
beyond the ref itself: `git fetch` fetches nothing at all in a clone while one
of its refs names a commit it can't read.

When a fetch fails for that reason, `niwa apply` drops a stale remote-tracking
ref under `refs/remotes/origin/`, prints a line naming the clone, the ref and
the commit, and fetches again:

```
app: dropped the stale refs/remotes/origin/topic in /work/myws/tools/app: its commit <id> is gone from the remote and from the host mirror
```

It drops a ref only on proof: `origin` was asked for the commit by id and
refused it as `not our ref`, and the clone borrows from a healthy mirror none
of whose stores, retired ones included, holds the commit. Any other answer
keeps the ref. So does an object or pack file niwa can't read, in a store or
in the clone: that means it can't tell, not that the commit is gone. A commit the
remote still serves is fetched back into the clone instead. Local branches,
tags, the stash, a checked-out commit and other remotes' refs are never changed.

A ref niwa keeps can leave the clone blocked, most often a local branch that
sits on the lost commit itself. `niwa apply` still goes on with everything
else, the other instances of `--cascade` included, and exits non-zero:

```
these clones get no updates until you fix them, then run niwa apply again
  app in /work/myws/tools/app was not fetched:
    refs/heads/old names commit <id>, which can't be read; it isn't a remote-tracking ref of origin, so niwa leaves it to you
      to clear it, if you don't need that commit: git -C /work/myws/tools/app update-ref refs/heads/old refs/remotes/origin/main
```

The message is about these clones only. Anything else that went wrong in the
same run, such as another repo that couldn't be fetched, has its own warning or
error.

This holds for any clone a kept ref blocks, whether or not a lost mirror is
the cause: a damaged clone that doesn't borrow is listed the same way.

The command it gives moves a branch to the default branch's last fetched
commit and leaves your files alone. When the clone has no readable copy of the
default branch, as when its last fetched commit was lost too, the command names
the id of the commit that branch is at on the remote, or the remote's `HEAD`
when it has no such branch, which niwa has fetched into the clone. If niwa
can't get that either, the command says `COMMIT` where you put one the clone
can read. For a worktree that is gone, the command makes git forget it instead,
unlocking it first when it's locked. A branch with unpushed commits of its own
on top of the lost one doesn't block the fetch, and niwa doesn't mention it
here. An `origin` ref is listed the same way when niwa can't prove its commit
gone, with the reason: a store can't be read, or the remote can be reached but
said something other than `not our ref`, which the message quotes. A remote
that can't be reached, or that is lost while niwa asks it about a ref, is a
different case: the ref stays, and it's a warning with exit 0, since the next
`niwa apply` can ask again by itself. The same goes for refs niwa hasn't asked
about after five minutes on one clone. niwa tells the two apart by asking the
remote for its `HEAD` after an answer it doesn't know: only a remote that
fails that too counts as unreachable.

## What the removal check takes from a mirror

Before niwa removes an instance, it checks that every commit in its clones is
safe on the remote, and for that it needs the remote's history. It copies that
history from the workspace's mirror into a scratch store and fetches only what
the mirror lacks, most often the last few commits. The mirror is only read. With
a git older than 2.25, niwa doesn't use the mirror here and fetches the whole
history.

The mirror saves the download and answers nothing. The remote is still asked for
its refs each time, and a commit counts as safe only when one of the commits the
remote named reaches it, or holds the same changes. A branch that's gone from
the remote doesn't count, though the mirror still has its commits. Neither does
a version of the default branch the remote has since replaced. When the remote
can't be asked, or can't send what the mirror lacks, the instance stays.

niwa reads the copied history through to its first commit before it uses it. If
anything is missing or damaged, or the work on this host takes longer than 8
seconds (for all of an instance's repos together when a reap pass checks it),
niwa drops the copy and fetches the whole history from the remote, as it does
for a repo with no mirror. The time spent on the copy is lost then, and on a
slow connection the check can run out of time, which keeps the instance.

### Having a broken mirror rebuilt

`niwa apply` finds and rebuilds a mirror whose link, state file or `HEAD` is
missing or whose packs are missing or changed, and once a day it reads every
pack for damage. It doesn't look for a `shallow` file, for an alternates file
that names another store, or for objects missing from packs that are otherwise
sound. niwa makes none of these itself, but a mirror that has one stays as it is
until somebody has it rebuilt.

Don't delete the mirror for that: clones borrow from it and can't be read
without it. Delete only its state file,
`~/.niwa/w-<key>/mirrors/.meta/<repo>.json`, and run `niwa apply`. The old store
stays linked until the new one is complete, so the clones stay readable, and it's
kept until no clone needs it. Every sound object in it is copied into the new
store, commits the remote has dropped included.

Do this only when `<repo>.stores` is in the same directory, and leave that file
alone: it tells niwa which old stores to copy from. If it's missing, delete
nothing. The removal check works without the mirror's help, only slower.

## Turning borrowing off

`share_git_history` turns borrowing off for the whole workspace or for one
repo:

```toml
[workspace]
name = "myws"
share_git_history = false     # no repo borrows...

[repos.app]
share_git_history = true      # ...except app, which still does

[repos.secrets]
share_git_history = false     # this repo never borrows and gets no mirror
```

The repo's value wins over the workspace's in both directions. With the
workspace off and a repo on, only that repo borrows. With the workspace on
and a repo off, that repo gets a full clone with no alternates file, and niwa
seeds no mirror for it. Leaving both unset means on. To turn borrowing off
for one repo and keep it for the rest, set only that repo's
`share_git_history = false`.

The setting governs clones made after it changes. Clones that already borrow
keep borrowing. A repo you turn off while an instance still borrows from its
mirror keeps that mirror checked and restored, because those clones break
without it. Once its last borrower is dissociated (see below), `niwa apply`
stops checking and restoring that mirror, and you can delete it.

## Making an instance independent: `niwa dissociate`

```
niwa dissociate [instance]
```

With no argument it acts on the instance the current directory is in; from the
workspace root, name the instance. It copies every object each clone borrows
into the clone's own pack, then removes the clone's alternates file once
`git fsck` passes without it. Worktrees of those clones share the clone's
objects, so they're covered too. It lists each clone it changed, and a run
with nothing left to change prints `nothing to change`.

Run it:

- **Before copying or archiving an instance.** A clone copied by hand keeps an
  alternates line that niwa's retention scan can't see. Once the store it
  reads is retired and removed, the copy can't read its history.
- **On an instance you keep for a long time.** A borrowing instance keeps the
  mirror's disk in use until it's dissociated or deleted.

A dissociated clone holds every object it reaches, a removed secret included,
because it copies what the mirror held. Purging a commit from a dissociated
clone means making a fresh clone.

Before you run it, look for clones elsewhere that borrow from one in the instance, and
make those independent first ([how](#making-one-clone-independent-by-hand)). It can drop
commits that no branch, tag or reflog of the instance's clone holds, such as those of a
deleted branch, and a clone elsewhere that needs one of them can't read its history after
that.

What it refuses, with nothing changed:

- another command or program holds the instance's lock;
- free space on the instance's volume is below the mirror pack sizes of the
  instance's repos, as the mirror state files record them, counting 1 GiB for
  a repo with no size recorded;
- a clone's alternates file can't be read for certain.

Every clone is copied before any alternates file is removed, so a failure part
way leaves every clone still borrowing and readable, and running the command
again is safe. A clone that doesn't borrow is left alone. A clone whose
alternates file names anything outside this workspace's mirrors is reported
and left as it is.

While it checks a clone, the command renames the clone's alternates file to
`alternates.niwa-dissociate`. If it's interrupted at that point, the next
`niwa dissociate` on the instance finishes the step: it runs `git fsck` with
the file still aside, then removes the file when the check passes or renames
it back to `alternates` when it fails.

Git doesn't take the instance lock, so run `niwa dissociate` on an
idle instance: a git command you run in the instance meanwhile isn't blocked.

### Making one clone independent by hand

`niwa dissociate` works on an instance niwa can read. For a clone in a directory
niwa doesn't list, or in an instance whose state can't be read, do the same by
hand before you copy or move the clone. One that still borrows can't read its history
once the workspace's mirrors are gone, and `niwa destroy --workspace` removes them.

Before you move a directory, look for clones elsewhere that borrow from one in it too.
niwa makes none, but `git clone --shared` or `--reference` does, and such a clone can't
read its history while the directory isn't at its old path. This lists those below
your home directory whose file names the directory; look in other places you keep
clones as well:

```sh
find ~/ -path '*/objects/info/alternates' -exec grep -lF '<directory name>' {} +
```

Keep the slash after `~`: without it, `find` lists nothing where your home directory
is a symbolic link.

Make each of them independent first, before you run the commands below in the clone it
borrows from. Another clone may borrow from one you found: search for that one's
directory name in the same way, and begin with the clone no other borrows from. The
commands can drop commits that no branch, tag or reflog of that clone
holds, such as those of a deleted branch. A clone elsewhere that needs one of them can't
read its history after that, and can't be made independent any more.

A clone borrows when it has the file `.git/objects/info/alternates`. Run this at
the top of the clone while nothing else uses it:

```sh
git repack -a -d &&
mv .git/objects/info/alternates .git/objects/info/alternates.niwa-dissociate &&
if git fsck; then
  rm .git/objects/info/alternates.niwa-dissociate
else
  mv .git/objects/info/alternates.niwa-dissociate .git/objects/info/alternates
  false
fi
```

It copies what the clone borrows into the clone, sets the file aside, and deletes
it only if `git fsck` passes without it. If the repack fails, as when the disk is
full, nothing has changed. If the check fails, the file goes back. Either way the
clone still borrows and can be read where it is, so don't delete the directory yet.

If the commands stopped part way and left
`.git/objects/info/alternates.niwa-dissociate`, the copying is done: run only the
part from `if git fsck` to `fi`. Without that file, run them all again.

Where `.git` is a file, as in a linked worktree, the history is in another clone,
unpushed commits included. If the worktree is on a detached HEAD, first run
`git branch <name>` in it: in a copy, git doesn't find the worktree where it looks
for it, and sooner or later deletes commits that no branch holds. Then make the
other clone independent and copy it too: `git rev-parse --git-common-dir` prints its
git directory. The worktree's folder is needed only for changes that aren't
committed.

## Purging a commit that must not stay on the host

The mirror keeps commits the remote has dropped, so a secret pushed by mistake
stays on the host after it's removed upstream. To purge it, do these steps in
this order:

1. **Rotate the secret.** Once it's rotated, every copy left anywhere is
   worthless, whatever happens to the steps below.
2. **Clean every borrowing instance.** In each instance that borrows from the
   repo's mirror, rewrite or delete every local branch that reaches the
   commit, then run `git fetch --prune`.
3. **Delete the mirror.** Remove the repo's stable path,
   `~/.niwa/w-<key>/mirrors/<repo>`, and its `.store/<repo-id>-*` directories.
4. **Ask the forge to drop the commit.** A hosting service can keep a commit
   reachable by id after every branch that named it is gone.

Why the order matters: the next niwa command restores a deleted mirror, and a
restore fetches back, by id, any commit a borrower's ref still reaches while
the remote still serves it. Cleaning the borrowers before deleting the mirror
keeps the commit from coming back, and asking the forge last means the commit
is gone from the remote only after nothing on the host can ask for it.

Dissociated clones and clones copied by hand hold their own copy of every
object they reach. Steps 2 and 3 don't reach those: replace them with a fresh
clone.
