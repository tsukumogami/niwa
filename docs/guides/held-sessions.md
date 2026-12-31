# Sessions another program has open

A session niwa stopped can still be open somewhere else: in a terminal running
`claude --resume`, in a desktop app, or in another program that hosts Claude
Code. That's a held session. The person using it is working in a conversation,
and often in a folder, that niwa would otherwise count as finished. So the passes
niwa runs by itself ask who has the session open before they remove anything, and
ask again right before the delete. A step that asks right before it removes asks
once. [What isn't covered yet](#what-isnt-covered-yet) lists the exceptions.

A pass asks in two places:

1. The holds that programs registered with niwa (see [An instance a program
   holds](ephemeral-session-instances.md#an-instance-a-program-holds)).
2. Claude Code's process records. Claude Code keeps one file for each of its
   processes, `<pid>.json` in the `sessions` folder beside its `jobs` folder,
   normally `~/.claude/sessions/`. niwa checks that the process is still running
   and is the one the file was written for. The file of a process that has ended
   keeps nothing.

The answer is held, not held, or can't tell. Held and can't tell both keep the
folder.

## What keeps a held session

| Pass | What it leaves in place |
|---|---|
| `niwa reap`, and the same pass before niwa makes an instance for a dispatch, a create or a watch review | The instance, its worktrees and build trees, and the session's job entry and records |
| The trim of idle build trees | The build trees |
| The sweep of unchanged worktrees whose session ended | The worktree of the held session |
| A `niwa watch` pass, and `niwa watch open` on a review or document whose session is gone | The instance, its session mapping and its staged record |

`niwa watch discard` asks too, though a person runs it. It asks before it stops the
session, and again right before each of its two deletes. [Discarding staged
reviews](watch-reviews.md#discarding-staged-reviews) says what a refusal has
already done.

`niwa reap --verdict-only` gives the same answer without removing anything. A
workspace's over command isn't asked about a held session either. When that
question is all a pass had left to do for the session, it prints no line.

A `niwa watch` pass still brings a live review or document up to date while
somebody has it open, since it removes nothing of it. Only a registered hold
changes that, as [the watch guide](watch-reviews.md#pruning-and-keeping-staged-reviews)
says, or job entries that disagree about the session's id.

A held session's record is kept when its folder is missing. It goes at a later
pass, once nobody has the session open. Niwa asks for the last time before it
runs the workspace's on-reap command, so a session opened while that command
runs doesn't keep the record. A removal also asks
whether a program holds the instance's session in another instance.

A leftover folder that no record names a session for is asked about by its
registered holds alone, so it doesn't stay for ever.

## What a kept line means

When a process has the session open, the reason is `open-elsewhere`:

```text
niwa: kept <instance>: held: open-elsewhere: quit pid <pid> (a terminal, started by <program>, since <start time>), which has session <session id> open
```

For anything but a plain terminal the brackets say `a program` and the entry
point Claude Code recorded. A part niwa can't read is left out. The line never
shows the process's command line. Quit that program, and the next pass treats
the session like any other: it goes if nothing else keeps it.

When niwa can't tell, the reason is `open-elsewhere-unknown`, and what to do
comes first:

```text
niwa: kept <instance>: could not check: open-elsewhere-unknown: <what to do>, so whether another program has session <session id> open can't be told
```

The worktree sweep and the trim print the same reasons after
`niwa: kept worktree` and `niwa: kept build tree`, and a watch pass after
`niwa watch: kept`. A pass that only came to trim an instance's build trees and
finds it held at its first look prints nothing.

A registered hold keeps its own wording, and `niwa hold end` is its way out when
the program is gone. That command does nothing for `open-elsewhere`, where
quitting the program is enough.

## Clearing a record niwa can't use

One bad file can keep every session's folder on the machine until it's cleared,
because it could be about any of them. The kept line names it:

| The line says | What is wrong |
|---|---|
| `move <file> out of its folder or delete it: it is no record of a process` | A `.json` file in the `sessions` folder isn't named for a process. If it names a session, it keeps that one. If it names none, it keeps them all. |
| `check what pid <pid> is, and quit it if it runs Claude Code: its record in <folder> can't be used` | The process is running, but its record is damaged or has a form niwa doesn't know. If the record names no session, it keeps every session of the instance the process works in, or all sessions when niwa can't place the process in one. |
| `clear the job entry <folder> only once nobody uses its session, its work is over and niwa owes it no wake, and leave it when unsure (see niwa's guide held-sessions.md): it can't be used, or disagrees with another` | An entry in the `jobs` folder. One that gives no session id keeps every session. One that names another session than its folder's name does, or whose second id contradicts another entry, keeps the session concerned. [Look at these first](#before-you-clear-a-job-entry). |
| `a job entry in <folder> can't be used and has a name that can't be shown; clear it only once nobody uses its session, its work is over and niwa owes it no wake, and leave it when unsure (see niwa's guide held-sessions.md)` | The same, for an entry whose name has no character that can be shown. [How to find it](#before-you-clear-a-job-entry). |
| `Claude Code's folder <folder> is missing; check that CLAUDE_CONFIG_DIR is the one Claude Code runs with` | niwa found no `sessions` folder, and the `jobs` folder beside it has entries or is missing too. |

Look at a file in the `sessions` folder before you move it: its content may say which
program wrote it. If that program is still running, quit it first. Move the file out of
the folder rather than deleting it when you aren't sure what it is.

If the `sessions` folder is missing and the line names the right place, start a
Claude Code session on that account and look whether the folder is there now. If
it still isn't, that Claude Code keeps no such records, so niwa can't tell and
every pass keeps the sessions it asks about while the `jobs` folder has entries or
is missing. Once you know nobody uses one, remove its instance by hand from the
workspace root with `niwa destroy <instance name>`. Don't make the folder by hand:
niwa would take an empty one to mean that no program has any session open.

A session `niwa watch` staged also has a record, and `niwa watch discard` refuses
while its instance is there. Once you know nobody uses the session, run these from
the workspace root, in a terminal outside any agent session:

```
niwa stop <instance name>
niwa destroy <instance name>
niwa watch discard <handle>
```

If discard says to remove the session in Claude Code's agent view, it still has a job
entry, and the line names it. Remove the session only once its work is over and nobody
has it open, and run discard again. When you're unsure, leave it.

Discard goes on only when all of these hold, and prints that it did:

- The instance is gone, and the folder it was in is there.
- The `jobs` folder is there and can be read, and no entry in it is the session's.
- niwa can use every entry in the `jobs` folder, other sessions' included.
- There is no `sessions` folder. One that is there but can't be read, or holds a
  record niwa can't use, still keeps the review's record.
- No program holds the instance, no record of another session names it, and niwa
  owes the session no wake.

It asks all of this before its first change and again right before it deletes the
record. A `niwa watch` pass doesn't do this, and keeps the record.

A missing `jobs` folder keeps an instance too, since niwa then can't tell whether
its session was deleted. The usual cause is a `CLAUDE_CONFIG_DIR` that isn't the one
Claude Code runs with. Set the right one and run the command again.

A record of niwa's own can be the cause as well. The line names a damaged
one and says to repair it.

The staged record of a `niwa watch` session can lack the session's id. Once that
session is no longer listed, a pass keeps its instance, since niwa can't tell
whether the session is open somewhere. When you know nobody uses it, run
`niwa watch discard <handle>` for a review, which warns that it can't ask and goes
on. Discard refuses a document's session
without an id, so there run `niwa destroy --force <instance name>` from the
workspace root. Forced destroy deletes work nobody pushed too, so look in the
instance first. The next pass then removes the record.

### Before you clear a job entry

A stopped session may still need its entry. niwa can have stopped it in the middle of
its work and still owe it a wake, and the entry can be what tells niwa whose wake that
is. Open the entry's `state.json`: `sessionId` and `resumeSessionId` are the ids of its
session. The folder is named for the start of its session's id. If neither id starts
with the folder's name, the entry is about two sessions, the one in the file and the one
the folder is named for. Clear the entry only when all of these hold, for both sessions
if there are two:

- You can tell which session it is, and you know that session.
- Nobody has it open, and its work is over. That it has stopped doesn't show that. A
  session that waits for something, or for a person, isn't over.
- niwa owes it no wake. The folder `~/.niwa/observer/unstick/` holds a file for each
  session the watcher decided for, named `<session id>.json`. No file named for one of
  its ids holds a `pending_wake`, a `dropped_wake` or an `in_flight`. For a session you
  know only by the folder's name, look at every file whose name starts with it. A session
  can go on under a new id, so a file that holds one of the three and is named for an id
  you can't place may be this session's too. That folder says nothing of a wake for a koto
  wait: if the session has waited on koto, or you can't tell, leave the entry.

One line of `niwa retire` says that a session Claude Code doesn't list also uses the
instance, and when to clear its job entry. For that line, check the list above and then
run `niwa retire` again right before you clear the entry. If it still says to clear it,
it has found no wake that the session watcher owes there. It doesn't look for a wake for
a koto wait ([what the check
covers](ephemeral-session-instances.md#a-wake-niwa-still-owes)). For every other line that
says to clear a job entry, the list above applies.

Once an entry is cleared, niwa may take its session for deleted, and a later pass may
then remove the folders it kept for it. Putting the entry back doesn't bring those back.
To clear it, move the folder that its `state.json` is in out of the `jobs` folder rather
than deleting it. If that folder is a symbolic link, move the link itself and leave what
it leads to.

When the line says that the entry's name can't be shown, or gives it in quotes, this
lists the ids each entry gives, with such characters in its name written as codes like
`^A` or `M-b`:

```sh
grep -HoE '"(sessionId|resumeSessionId)" *: *"[^"]*"' ~/.claude/jobs/*/state.json | LC_ALL=C cat -v
```

Use the folder that the line names where it's another one. The entry is the one whose
name is only such codes, spaces, tabs or line breaks (a line break splits its line in
two). If the list has none like it, the entry gives no id, and if it has several, you
can't tell which one is meant: leave the entry then.

Where you can't tell one of these, leave the entry. The passes niwa runs by itself then
go on keeping the folders the entry is about. An entry that gives no id keeps every
session's folders until it can be read or is cleared.

### When `niwa retire` says that a session's work has to go on first

niwa owes a session of the instance a wake, or can't tell whether it does, and the line
names that session. Leave the instance and its sessions' job entries as they are. If the
session is working, let it finish. Otherwise a person hands it its next prompt, and what
Claude Code lists decides which command takes it:

| Claude Code lists | Command |
|---|---|
| that session, stopped or idle, and no other in the instance | `niwa retask <session-id> <prompt>` |
| not that session, and no other running in the instance | `niwa resume <session-id> <prompt>` |
| that session and another one in the instance | neither, while the other is listed |
| not that session, but another one running in the instance | neither, while the other runs |

A command can still refuse for another reason: do what its message says then.
Neither command reaches the session when both answer `no launch record names it`.

Where neither works, the instance and the job entries still stay as they are. Opening
the session in Claude Code itself may help, but that hasn't been tried. The last way is
to give up the work: `niwa destroy --force <name>` removes the instance with any work in
it that isn't pushed, so push that or copy it out first, and read [what it goes
past](ephemeral-session-instances.md#a-wake-niwa-still-owes) before you run it.

## Retiring a held session

`niwa retire` refuses a registered hold before it writes anything. It doesn't ask
about processes at that point. It writes the unit's mark and then goes through the
same steps as a reap, which find the open session and keep the instance. So for a
session that is open elsewhere:

- `niwa retire` succeeds as a command, and prints `niwa: retired <instance>` with
  `kept:` and the reason. Nothing is removed.
- The mark stays.
- If the workspace declares an
  [on-reap command](ephemeral-session-instances.md#sessionon_reap), it runs for
  each session mapped to the instance, as for any retired instance that something
  keeps, unless a session there has started working again. The session's record
  stays, and the command runs again when the instance goes.

Quit the program the line names. The next `niwa reap` then removes the instance,
if nothing else keeps it. A turn the session had after the mark voids the mark:
run `niwa retire` again once the work in it is really over.

## What isn't covered yet

- **Commands a person gives.** `niwa destroy`, `niwa cleanup`, `niwa stop` and the
  first check of `niwa retire` refuse a registered hold, but don't read who has the
  session open. Cleanup also refuses for a process that works in the instance, but
  misses a program that has the session open from another folder. Destroy doesn't
  look for either. `niwa reset`
  does read the process records, for the sessions mapped to the instance, but only
  under the ids those mappings give. `niwa worktree destroy` asks about neither.
- **A `niwa watch` stage that fails.** Before it takes back the instance it just
  made, it asks about registered holds only.
- **Deciding and attaching.** `niwa watch decide`, and `niwa watch open` when it
  attaches to a session that is still listed, don't ask. tsukumogami/niwa#1713 tracks
  these.
- **A worktree an agent leaves.** The hooks that clean up an agent's own worktree
  when it leaves it don't ask.
- **Waking and listing.** The wake pass, the session watcher, `niwa retask` and
  `niwa sessions` answer as they did before.
- **Codex sessions.** They have no such process records, so only registered holds
  count for them.

A process takes no lock of niwa's, so a program that opens a session in the
instant after the last question isn't seen.
