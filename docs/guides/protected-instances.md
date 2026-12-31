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
its sessions, job entries or records either, apart from
[what goes on as before](#what-stays-and-what-doesnt). That's true for a person
as much as for an agent, and no flag changes it: `--force` and
`--discard-unpushed` don't get past the list. To remove the instance, someone
takes it off the list first.

## Protecting an instance

`niwa protect <instance> --reason <text>` takes the name `niwa list` shows, and
needs a reason. Anyone who can run niwa in the workspace may protect an
instance. A name that matches no instance is refused.

Running it again changes nothing: the entry that's there stays as it is. The same
goes for an instance that a person, or a caller niwa couldn't identify, has
protected already. What counts is an entry for exactly this instance, with the
same folder name and creation time. After you renamed the folder, or when niwa
couldn't read the instance's state the first time, running it again adds a full
entry beside the old one. On top of an agent's entry, though, another maker gets
one of their own. So an instance can have several entries, and it stays protected
until the last of them is off.

A command that is working on the instance holds its lock, and `protect` waits up
to 20 seconds for it. If the command is still at it, or has begun to remove the
instance, `protect` fails, says that the instance is **not** protected, and
changes nothing. Run it again once the other command is done. An instance that
had an entry before is still protected, and the message says that instead.
`protect` works only where niwa can lock files. On a file system without file
locks it adds no entry.

The entry holds the folder's name, the instance's name and creation time, who
made the entry, when and why. Any one of the three marks is enough to match, so
an instance whose folder you rename stays protected. An entry made while niwa
couldn't read the instance's state has only the folder's name. Once the state can
be read again, run `niwa protect` once more: it adds the full entry.

## Taking an instance off the list

`niwa unprotect <instance> --reason <text>` removes nothing. It only lets niwa's
commands judge the instance again. Who may run it depends on who made the entry:

| The entry was made by | Who may take it off |
|---|---|
| A person | A person |
| A caller niwa couldn't identify | A person |
| An agent's session | A person, that same session, or a session that has every session of the instance in its own dispatch subtree |

An agent can't take off another session's entry while a session record of the
workspace, a session mapping or a lineage entry, can't be read: that session may
be working in the instance. The message names the file.

The session that made an entry may take it off even when the instance is outside
its subtree, or when session records are gone or can't be read. That only allows
the `unprotect`. A later `niwa destroy` still applies its own rule for callers.

What follows from the table:

- A session's subtree includes the session itself. A worker can therefore take
  off an entry its manager's session made for the worker's own instance. To keep
  that instance from its worker too, have a person protect it.
- An agent's `unprotect` takes off only the entries it may. When another one
  stays, the command says so and fails, and the instance is still protected.
- A chat at the workspace root that no dispatch started is an agent niwa can't
  identify. It can protect an instance and can't take the entry off again.
- A scheduled job counts as no person here, even where
  `unattended_person_commands` lets it run a person's other commands.
- An entry can match more than one instance, after a folder was copied for
  example. An agent then needs the right to each of them.
- After a folder was renamed, the sessions recorded under the names in the entry,
  and under the name in the instance's state, still count for an agent.
- A person's `unprotect` takes off every entry that matches the instance. When the
  folder was copied from another instance, that can include the other one's entry.
  The output names each entry it took off.

The name can also be that of an entry that matches no instance any more. The file
keeps the newest 100 withdrawals, with who took the entry off, when and why.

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
instance, or an entry whose instance niwa doesn't find: that instance may be on a
disk that isn't mounted. It names each one and touches nothing. For an instance
that is gone, it also gives the `niwa unprotect` command that takes the entry off.

`niwa reset` makes an instance again under the name in its state. When you renamed
the folder and another folder has that name now, protected or not, reset refuses
before it removes anything, and names both. If something comes to that place while
reset is removing the instance, reset doesn't build over it. It says that the
instance was removed but not made again, and names the place.

Five things go on as before:

- **Build trees.** Idle build trees in a protected instance are still trimmed
  (`[session.removal] trim`). The list keeps the instance, not its build output.
- **Worktrees you remove yourself.** `niwa worktree destroy` works in a protected
  instance, and so does the removal at the end of the agent's session that made
  the worktree. The automatic sweep of old worktrees leaves them alone.
- **Records of launches that never finished.** Starting a session in an instance
  replaces the records of earlier launches there that never finished.
- **A session started during a wake.** A session started in an instance while
  `niwa retask` or `niwa resume` wakes it can be taken back, in a protected instance
  too.
- **Holds.** `niwa wait clear` and `niwa hold end` still lift a hold in a protected
  instance. The list keeps the instance all the same.

A refusal says who protected the instance, when and why, and whom to ask. In
`--json` output its reason is `protected`; see
[program-results.md](program-results.md#niwarefusalv1).

## Seeing the list

`niwa list` marks each protected instance and says who protected it. It also says
whether the workspace has no list, an empty one or how many entries there are,
and names every entry that matches no instance. `niwa list --protected` prints
all entries.

In `niwa list --json` each record has `protected`: `true`, `false` or `null`.
`null` means that niwa can't tell: the list can't be read, an older list may be
this workspace's, or the instance's own state can't be read while an entry
matches no instance. Don't read it as "no": niwa removes nothing it can't tell
about. `niwa list --protected --json` prints a
[`niwa.protected/v1`](program-results.md#niwaprotectedv1) document.

An entry whose instance is gone stays until someone takes it off. `niwa create`
doesn't give a new instance a name that's on the list. While niwa can't read the
list, any name could be on it, so `niwa create`, `niwa dispatch` and
`niwa watch` make no new instance and name the file to repair.

## Where the list is, and when it can't be read

The list is `~/.niwa/w-<key>/protected.json`, one file for each workspace on each
machine, outside every instance. An agent whose sandbox denies writes to
`~/.niwa/` can't change it. Change it with the commands. Editing it by hand is
only for [repairing it](#repairing-the-list).

The list belongs to the home folder niwa runs with. A niwa that runs with another
`HOME` doesn't find it, and neither does one whose list was deleted. Such a niwa
protects nothing and can't tell that anything is missing.

- **No list** changes nothing. niwa behaves as it did without one.
- **A list niwa can't read** keeps every instance in the workspace, since any of
  them could be on it. The message names the file, what is wrong with it and what
  to do. The next section has the details.
- **An instance whose own `.niwa/instance.json` can't be read** is kept while an
  entry matches no instance, since that entry could mean this one.

Protect an instance first and rename its folder afterwards. If you renamed it and
ran `niwa apply` before you protected it, session records that still have the old
path aren't covered: nothing connects them with the instance any more.

Files a removal had moved into the kept set before it failed stay there past their
due date while their instance is protected.

An older niwa on the same machine doesn't know the list and removes a protected
instance like any other. Upgrade every niwa that works on the workspace before
you rely on it.

## Repairing the list

A list niwa can't read stops every removal in the workspace until a person has
repaired it. Until then `niwa create`, `niwa dispatch`, `niwa watch` and the
session hook make no new instance either. What to do depends on what the message
says is wrong:

- **Its access rights.** Run the `chmod 600 <file>` the message gives. Nobody but
  you may have access to the file.
- **Its contents.** Correct what the message names, so that the file has the form
  below. If you can't, move the file aside and put the instances on the list again
  with `niwa protect`. **In between, nothing is protected**, so do it while no
  other niwa command runs in the workspace.
- **Its schema.** Another version of niwa wrote the file. Run that version, or a
  later one, and don't change the file.
- **A link, a folder, or a file of another user.** niwa expects a regular file
  there, not a link, that belongs to you and has mode 0600. Put one there.

This is a complete list with one entry:

```json
{
  "schema": "niwa.protect/v1",
  "root": "/home/me/work/tsuku",
  "entries": [
    {
      "instance": "tsuku+review",
      "name": "tsuku+review",
      "created": "2030-01-02T09:30:00Z",
      "by": {
        "kind": "person",
        "evidence": "a terminal"
      },
      "at": "2030-01-02T12:00:00Z",
      "reason": "only copy of the benchmark notes"
    }
  ]
}
```

| Field | Required | What it holds |
|---|---|---|
| `schema` | yes | `niwa.protect/v1` |
| `root` | yes | The workspace's folder, as an absolute path |
| `entries` | yes | The entries. An empty list, `[]`, protects nothing |
| `withdrawn`, `taken_over` | no | niwa's record of entries taken off and lists taken over. Without `taken_over`, an older list counts again |

Each entry has these fields:

| Field | Required | What it holds |
|---|---|---|
| `instance` | yes | The name of the instance's folder |
| `name`, `created` | no | The name and the creation time in the instance's `.niwa/instance.json`. Copy them from there: without them, a renamed folder may no longer match |
| `by` | yes | Who made the entry: `kind` is `person`, `agent` or `unknown`, and `evidence` is a short text that isn't empty. An agent's also has `session`, its session id, when niwa knew it |
| `at` | yes | When, in the form of the example |
| `reason` | yes | Why, on one line of at most 512 bytes |

niwa refuses a file with any other field, with a field twice in one place, or
with anything after the list.

A crash or a full disk can't leave half a list: niwa writes a new file beside the
old one, named `.protected.json-` and a number, and puts it in the old one's
place only when it's complete. Such a file left behind by a crash means nothing
to niwa, and you can delete it.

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
Anyone may run it, agents included, since it only adds protection.

If the old file can't be read, a person [repairs it](#repairing-the-list) or
moves it out of `~/.niwa`. After that, nothing on that list is protected any more.

niwa can't notice two cases. Protect the instances again in both:

- You copied a workspace, and the original is still there.
- You moved a workspace, and there is a new workspace at its old path.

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
