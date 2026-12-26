# Releasing work on a merged pull request's proof

A squash merge lands a branch's changes on the default branch as one new
commit. The branch's own commits end up in no remote branch, and the default
branch may not match them by content either.

niwa looks for the merged pull request itself then, and lets the branch go when
it finds one (see [What niwa finds without a release](#what-niwa-finds-without-a-release)).
When it can't, its unpushed-work check keeps the instance: cleanup refuses with
`unpushed-work`, and destroy asks for `--force`. A release is for those cases.

A release says those commits are safe to lose. It names one branch, or one
worktree's detached HEAD, pins it to the commit it points at now, and names the
merged pull request that holds that commit. niwa asks the forge whether the
proof holds before it records anything. A later removal lets the item go
instead of keeping the instance for it, and writes down what it let go.

## What niwa finds without a release

`niwa destroy`, `niwa cleanup`, `niwa reset`, `niwa destroy --workspace` and
`niwa reap --verdict-only` ask GitHub about a local branch whose commits they
find neither on the default branch nor on a live remote branch that will stay.
The proof is the branch's exact tip commit, never a branch name, and it has two
parts, read in this order:

1. GitHub names, for that commit, a merged pull request of the repository
   `origin`'s URL names, merged into its default branch.
2. After that answer, `origin` is asked what `refs/pull/<number>/head` is now.
   That commit is the tip, or has the tip in its history.

With both, the branch is let go, and the four commands that remove print which
pull request holds it:

```
niwa: lets go branch feat in tools/app: merged PR #7 of acme/widget holds its commits
```

Right before the first removal those commands ask both questions again, and an
answer that is different or missing by then keeps everything. Only `niwa destroy
--force` goes on, and lists the branch with what it waives.

A commit that was amended away on such a branch goes with it, as it does on any
branch a removal lets go; the removal record lists it, and `niwa release log`
prints it.

Anything else keeps the instance, and the finding says why where there is
something to say: one more local commit, a pull request that is open or was
closed without merging, one merged into another branch or in another repository
(a fork's parent included), a head that no longer holds the commit, an answer
that failed, timed out or could be missing a pull request, no GitHub sign-in,
an `origin` that isn't on github.com or has more than one URL. Only branches are
let go this way. A detached HEAD, a stash, a tag and changed files are judged as
they are without it.

Each branch asked about costs one request, and branches at the same commit
share it. One scan, and one last look, sends at most 300 of them.

## The commands

```
niwa release add <instance> --repo <repo> --branch <branch> --pr <url-or-number> [--unchecked]
niwa release add <instance> --repo <repo> --detached <worktree> --pr <url-or-number> [--unchecked]
niwa release list <instance>
niwa release withdraw <instance> --repo <repo> (--branch <branch> | --detached <worktree>)
niwa release log [<instance>]
```

Every command takes `--workspace` (`-w`), a workspace root or a registered
name, and `--json`. Without `--workspace` it acts on the workspace the working
directory is in.

`--repo` is the repository's path inside the instance, the way `niwa cleanup`
names it. `--branch` names a local branch of that repository. `--detached`
names a worktree by its path relative to the instance, and the repository has
to list that worktree with a detached HEAD; a worktree on a branch is refused,
and you release the branch instead. The two can't be given together.

`--pr` is the pull request's URL on github.com, or its number in the item's
repository.

## What the forge has to confirm

`niwa release add` reads the pull request and two compare answers from GitHub.
It records the release only when all of these hold:

- The pull request is merged (`release-not-merged` otherwise).
- It was merged into its repository's default branch (`release-wrong-base`).
- That repository is the one the workspace configuration names for the item,
  or that repository's fork parent (`release-other-repository`).
- The item's commit is in the history of the pull request's last head and
  wasn't already in its base (`release-commit-not-in-pr`). A commit the forge
  doesn't know gets the same word.

A `--pr` value that is neither a pull request URL nor a number is refused with
`release-proof-invalid`. Each of these refusals records nothing, whatever
flags were given.

`release add` asks the server `NIWA_GITHUB_API_URL` names when it is set, and
records that server with the release. When it isn't GitHub's own API,
`niwa release list` and the line a session destroy prints for a release
follow the proof with `via <server>`, so a release checked somewhere else
shows as such.

## When niwa can't check

When niwa can't ask the forge at all, the release is refused with
`release-unchecked` and one of four causes:

| Cause | When |
|---|---|
| `not-github` | The repository or the pull request isn't on github.com |
| `access-denied` | The forge refused niwa's request |
| `not-found` | The forge doesn't find the pull request |
| `forge-error` | The forge failed to answer |

A workspace configuration niwa can't read gives `release-unchecked` too,
since the item's repository on the forge isn't known.

`--unchecked` accepts that for the one item the command names. The release is
recorded as unchecked, with its cause, and `niwa release list`, the removal
record and `niwa release log` all say so. niwa never remembers the
acknowledgement for another item or a later call, and it never turns a proof
the forge contradicted into a release.

## Where a release can be made from

`release add` and `release withdraw` run from outside the workspace's
instances. niwa refuses them with `release-inside-instance` when the working
directory is inside an instance, when `NIWA_DISPATCH_ID` or `NIWA_REAP_KEY` is
set (a dispatched session, or a reap's on-reap command), when a process the
command runs under has its working directory inside one, and when it can't
tell: the process listing, the instance list or the working directory can't be
read. The check runs before anything else, so a refused call asks the forge
nothing and changes nothing. The point is that a session can't release its own
work.

`release list` and `release log` only read, so they run from anywhere.

Before the forge is asked, `release add` asks the release authorizer. A
refusal there is `release-not-authorized`, and nothing is recorded. This
release ships an authorizer that allows every caller; it is the place a later
policy plugs in.

`release add` sends your GitHub token to the server `NIWA_GITHUB_API_URL`
names, or to GitHub's own API when it's unset. A set value has to pass the
check other commands make on that variable
([Another GitHub server](workspace-config-sources.md#github-api-url)): an
https URL that names a host, with no user or password, no query or fragment (a
bare `?` or `#` included) and no control character, format character (a bidi
control or any zero-width character, the joiners U+200C and U+200D included),
line separator or byte that isn't valid UTF-8. Anything else is refused with
`release-api-url-invalid` before the authorizer or the forge is asked, with
`--unchecked` or without, and nothing is recorded. The refusal names the
reason but not the value. niwa's own test build also accepts plain http on a
loopback address, for its fake forge; a release build never does.

## When a release stops applying

A release applies only while its item still points at the commit it was
pinned to. A branch that moved on or was deleted, or a worktree that went back
to a branch, is judged as if it had no release, and `niwa release list` shows
the release as not applying. Release the new commit again if it is merged too.

`niwa release add`, and `niwa release list` when the instance has releases, read
the branches or worktrees of the whole instance. A path niwa can't read, or a
`.git` entry in another letter case such as `.GIT`, stops them, even in a
repository the release doesn't name. The message names the path. Rename such an
entry to `.git`, or remove it if it isn't a repository, and run the command
again.

A detached release lets go only the worktree it names. Another worktree whose
HEAD is detached at the same commit is judged on its own, and keeps the
instance unless something holds it.

A release is bound to the instance's creation time. An instance destroyed and
made again under the same name doesn't inherit the old instance's releases.

`niwa release withdraw` removes one release, whether or not it still applies,
and leaves the others. Withdrawing a release the instance doesn't hold is
refused with `release-item-unknown`.

## What a removal does with a release

The reap, `niwa cleanup`, `niwa retire`, `niwa destroy` of one instance or of
the workspace, an unforced `niwa reset`, a forced `niwa worktree destroy` of a worktree whose
directory is already gone, and `niwa worktree destroy` without `--force` all
read the instance's releases. An item a release covers keeps nothing; it is
listed as released, never as a loss.

`niwa worktree destroy` without `--force`, the hook teardown, the failed-create
rollback and the reap sweep delete a session branch only when deleting it
loses nothing, and a release for the branch at its tip is one way to show
that. Without one it can also ask GitHub itself, by the same check
`niwa release add` makes, but it records no release when it does. A branch it
keeps gets a warning naming the `niwa release add` command to run, from a
person's shell outside the workspace's instances
([worktree.md](worktree.md#the-worktree-branch-in-git)). Its names are printed
bare or in single quotes; when one wouldn't show in a terminal as it is, the
warning prints no command and gives the branch's name with escapes.

Before it deletes anything, the removal writes a removal record naming every
item a release let go and every
[leftover commit](ephemeral-session-instances.md) it lets go. When that record can't be written, nothing is removed:
destroy, cleanup and the reap keep the instance, worktree destroy keeps the
branch, and the refusal word is `removal-record-unwritten`. When the removal
then fails and deletes nothing, the record is taken back, so the log names no
removal that didn't happen. It stays once anything it lists may be gone: after
`claude rm` ran, which can delete a session's own directory, after the removal
of a worktree was tried when the record lists a leftover commit or a released
detached HEAD, and when a branch can't be shown to be where it was.

`niwa release log` lists the records, newest first, one line per released
item: the instance, the item, its commit, the proof, whether it was checked,
and who released it. The records also name each
[leftover commit](ephemeral-session-instances.md#leftover-commits) a removal
let go, one line per commit with the reason. A record is kept for 30 days after its removal, and it
outlives the instance it names. With an instance argument the log shows that
instance's records only.

## Where releases live

Releases are kept in niwa's host store, one file per instance under
`~/.niwa/w-<key>/releases/`, and removal records under
`~/.niwa/w-<key>/removals/`. Nothing goes into the instance. An agent that can
write those directories can release work or rewrite the log, so deny agent
writes there; [ephemeral-session-instances.md](ephemeral-session-instances.md)
has the full list of such places.

A release file that can't be written refuses `release add` or `withdraw` with
`release-unwritten`, and the releases the file held before are left as they
were.

## Machine-readable output

With `--json` each command prints one document: `niwa.release.add/v1`,
`niwa.release.list/v1`, `niwa.release.withdraw/v1` or `niwa.release.log/v1`,
or a `niwa.refusal/v1` document when it refuses. The documents that report a
removal (`niwa.cleanup/v1`, `niwa.verdicts/v1`, `niwa.retire/v1`,
`niwa.destroy/v1` and `niwa.worktree.destroy/v1`) carry a `released` list of
what a release let go. [program-results.md](program-results.md) has every
field and the full table of reason words.
