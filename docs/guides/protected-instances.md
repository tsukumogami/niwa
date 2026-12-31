# Protected instances

A workspace has a list of instances that niwa never removes. Use it for an
instance that has to stay whatever happens to its session: one that holds the
only copy of something, or one you still want to look at.

```
niwa protect tsuku+review --reason "only copy of the benchmark notes"
niwa list --protected
niwa unprotect tsuku+review --reason "the notes are merged"
```

While an instance is on the list, no niwa command removes it, and none removes
its sessions, job entries or records either. That's true for a person as much as
for an agent, and no flag changes it: `--force` and `--discard-unpushed` don't
get past the list. To remove the instance, someone takes it off the list first.

## Protecting an instance

`niwa protect <instance> --reason <text>` takes the name `niwa list` shows, and
needs a reason. Anyone who can run niwa in the workspace may protect an
instance. A name that matches no instance is refused. An instance that's
protected already keeps the entry it has.

A command that is working on the instance holds its lock, and `protect` waits up
to 20 seconds for it. If the command is still at it, or has begun to remove the
instance, `protect` fails, says that the instance is **not** protected, and
changes nothing. Run it again once the other command is done.

The entry holds the folder's name, the instance's name and creation time, who
made the entry, when and why. Any one of the three marks is enough to match, so
an instance whose folder you rename stays protected.

## Taking an instance off the list

`niwa unprotect <instance> --reason <text>` removes nothing. It only lets niwa's
commands judge the instance again. Who may run it depends on who made the entry:

| The entry was made by | Who may take it off |
|---|---|
| A person | A person |
| A caller niwa couldn't identify | A person |
| An agent's session | A person, that same session, or a session that has every session of the instance in its own dispatch subtree |

The session that made an entry may take it off even when the instance is outside
its subtree, or when the instance's session records are gone. That only allows
the `unprotect`. A later `niwa destroy` still applies its own rule for callers.

The name can also be that of an entry that matches no instance any more.

## What stays and what doesn't

Each command that removes instances looks at the list twice: right after it takes
the instance's lock, before it asks anything or touches a session, and again
right before the folder is deleted. This covers:

- `niwa reap`, and the same pass before `niwa dispatch`, `niwa create` and
  `niwa watch`
- `niwa cleanup`, `niwa retire`, `niwa destroy` and `niwa reset`
- the drafts and reviews `niwa watch` discards
- the undo of a failed `dispatch`, `create`, `resume` or watch launch
- finishing a removal that was interrupted

The workspace's own commands, such as `[session.over]` and
`[session.before_remove]`, aren't asked about removing a protected instance.

An undo that can't get the instance's lock leaves everything in place, says so
with the instance's name, and a later pass looks again.

niwa holds the instance's lock while it runs the workspace's
`[session.before_remove]` command, for as long as that command takes. That has
two effects:

- **Other commands on the instance.** `niwa protect`, `niwa apply`,
  `niwa create` and `niwa reset` wait up to 20 seconds for the lock and then
  stop. Others, such as `niwa destroy`, `niwa retire` and `niwa cleanup`, don't
  wait. Each one says which command has the instance, and changes nothing in it.
- **A niwa command inside `before_remove`.** One that needs the same instance's
  lock, such as `niwa protect`, is refused. If the `before_remove` command fails
  because of that, or runs into its timeout while it waits, the instance stays,
  a half-made one too.

The undo of a failed `niwa dispatch` doesn't ask `before_remove`, so that command
can't keep the instance there.

`niwa destroy --workspace` is refused while the workspace has a protected
instance. It names each one and touches nothing.

Two things go on as before:

- **Build trees.** Idle build trees in a protected instance are still trimmed
  (`[session.removal] trim`). The list keeps the instance, not its build output.
- **Worktrees you remove yourself.** `niwa worktree destroy` works in a protected
  instance, and so does the removal at the end of the agent's session that made
  the worktree. The automatic sweep of old worktrees leaves them alone.

A refusal says who protected the instance, when and why, and whom to ask. In
`--json` output its reason is `protected`; see
[program-results.md](program-results.md#niwarefusalv1).

## Seeing the list

`niwa list` marks each protected instance and says who protected it. It also says
whether the workspace has no list, an empty one or how many entries there are,
and names every entry that matches no instance. `niwa list --protected` prints
all entries.

In `niwa list --json` each record has `protected`: `true`, `false` or `null`.
`null` means that niwa can't tell. Don't read it as "no": niwa removes nothing it
can't tell about. `niwa list --protected --json` prints a
[`niwa.protected/v1`](program-results.md#niwaprotectedv1) document.

An entry whose instance is gone stays until someone takes it off. `niwa create`
doesn't give a new instance a name that's on the list. While niwa can't read the
list, any name could be on it, so `niwa create`, `niwa dispatch` and
`niwa watch` make no new instance and name the file to repair.

## Where the list is, and when it can't be read

The list is `~/.niwa/w-<key>/protected.json`, one file for each workspace on each
machine, outside every instance. An agent whose sandbox denies writes to
`~/.niwa/` can't change it. Change it with the commands, not by hand.

The list belongs to the home folder niwa runs with. A niwa that runs with another
`HOME` doesn't find it, and neither does one whose list was deleted. Such a niwa
protects nothing and can't tell that anything is missing.

- **No list** changes nothing. niwa behaves as it did without one.
- **A list niwa can't read** keeps every instance in the workspace, since any of
  them could be on it. The message names the file, and a person repairs it.
- **An instance whose own `.niwa/instance.json` can't be read** is kept while an
  entry matches no instance, since that entry could mean this one.

An older niwa on the same machine doesn't know the list and removes a protected
instance like any other. Upgrade every niwa that works on the workspace before
you rely on it.

## When the workspace's folder was moved

The key in the list's path comes from the workspace's path, so a workspace whose
folder you move starts without a list, and the old one stays behind. niwa notices
this: while the list of a folder that's gone names instances that are here, it
removes nothing in the workspace, and the message gives the command to run:

```
niwa protect --take-over ~/.niwa/w-<old key>/protected.json
```

It copies the old list's entries into this workspace's list as they are, with who
made them and when. The old file stays, and niwa no longer asks about it.

If the old file can't be read, a person repairs it or moves it out of `~/.niwa`.

niwa can't notice a workspace that was copied while the original is still there.
Protect the copy's instances again.

## The list, the keep record and koto's pin

Three things have similar names and don't stand in for one another.

A **keep record**, `.niwa/keep.json`, lies inside the instance and names files to
save or asks for the instance to be kept (see [The keep
record](ephemeral-session-instances.md#the-keep-record)). No niwa command writes
it. Its hold ends when a session works in the instance again,
`niwa cleanup --discard-unpushed` and `niwa destroy --force` get past it, and
`niwa reset --force` doesn't ask it. The list has none of these limits.

**koto's pin and this list are two different things, and neither replaces the
other**: the pin keeps a finished koto session until somebody releases it, and
the list keeps an instance.
