# Program results

Programs that drive niwa, such as a desktop front end, an editor extension or
a script, read its session commands' results in one form. Pass `--json` and
the command prints one versioned JSON document: its own kind when it succeeds,
and the shared refusal kind when it refuses. This page lists every kind with
its fields, every reason word a refusal can carry, the exit codes and the
rules for reading all of it.

The two commands that make a workspace, `niwa workspace make` and
`niwa workspace retry`, print progress lines before that document, so a
program can show the work as it happens. [Reading a stream](#reading-a-stream)
says how to read them.

Without `--json` nothing here applies: each command prints its usual text.

## Reading a result

- Read standard output only. The document is there, and nothing else is.
  Notices, warnings, the authority audit line and the human refusal line go to
  standard error, which isn't part of the contract and can change.
- Standard output holds exactly one JSON object followed by one newline. The
  object's first key is `schema`, whose value is the kind and its version,
  `niwa.<kind>/v<n>`.
- Branch on `schema` first. When it's `niwa.refusal/v1` the command refused:
  switch on `reason`, a word from the closed set below, and show `detail` to a
  person if you like. `detail` is human text and not part of the contract;
  never parse it.
- Ignore fields you don't know. A newer niwa may add fields to a kind without
  changing its version.
- A field niwa doesn't know is left out of the document. It is never sent as
  `null`, never as an empty string and never filled with a guess. The one
  exception is `request`, which echoes each argument as you gave it, an empty
  one included.
- Every string in a document is untrusted display text: names, paths,
  `detail`, warnings, and the `request` echoed back to you. niwa leaves out a
  value that holds a control character, invalid UTF-8 or a bidirectional
  formatting character, and a value read from a record that doesn't match the
  format niwa writes for that field. Even so, render every string as plain
  text, never as markup and never as a link.
- [`niwa.gate.record/v1`](#niwagaterecordv1) is an exception to leaving such a
  value out: it prints each entry as it was stored. An entry niwa wrote holds no
  control or bidirectional character, but another program can have written to the
  file. The line shows such a character escaped and a JSON decoder gives it back
  to you, so clean an entry's strings before you show them. A byte that isn't
  valid UTF-8 comes as U+FFFD, the replacement character.
- Treat the output as local. The host-wide listings print absolute paths that
  show the home directory and the layout of every registered workspace.
- Run niwa with an explicit `PATH` you control. The commands that stop or
  remove a session run the `claude` binary they find on `PATH`.

## Reading a stream

`niwa workspace make --json` and `niwa workspace retry --json` print JSON
Lines: each line on standard output is one complete JSON document followed by
a newline, written whole while the run goes on. Every line but the last is a
`niwa.create.progress/v1` line. The last is the command's result
(`niwa.workspace.make/v1` or `niwa.workspace.retry/v1`) or a
`niwa.refusal/v1`.

- Read standard output line by line. The last line decides the outcome; the
  progress lines before it only say how far the run got.
- A last line that is a `niwa.create.progress/v1` line, or a last line with
  no newline, means the stream was cut off and the outcome is unknown.
- A usage error is found before the stream starts: standard output stays
  empty, the message goes to standard error and the exit code is 2.
- A refusal found before any work is the only line. One found during the run
  comes after the progress lines, and the `step-finished` line before it,
  with `result` `failed`, names the step that failed.
- Branch on `event` and ignore an `event` word you don't know, as you ignore
  fields you don't know. A newer niwa may add events without changing the
  version.
- Lines about different repositories can interleave, since clones run side by
  side. One repository's lines are always in order: its `repo-started` comes
  before its `repo-finished`.
- Git's own output, warnings and notices go to standard error, never to
  standard output.

Without `--json` the same commands print short progress lines to standard
error and nothing to standard output.

## Exit codes

| Code | Meaning |
|---|---|
| 0 | Success, including work already done: a stop of a session that was already stopped, a cleanup that found nothing left to remove |
| 1 | A refusal; standard output holds a `niwa.refusal/v1` document. `niwa gate record` prints none: its error is a line on standard error. The row of `niwa.refusal/v1` under [Kinds](#kinds) names the other commands that print none |
| 2 | A usage error on `niwa stop`, `niwa cleanup`, `niwa retire`, `niwa discard` and `niwa hold end` (which have no `--json`), `niwa sessions`, `niwa workspace list`, `niwa workspace check`, `niwa workspace make`, `niwa workspace retry`, `niwa watch decide` (where a verb other than `accept` or `discard`, or a handle niwa doesn't mint, is one too), `niwa watch draft`, `niwa watch review open` and `niwa watch review edit` (where a name no review has, or one more than one review has, is one too, with the reason `unknown-target` or `ambiguous-target`), `niwa watch discard` (where a name no review or document session has, one more than one has, a name given with `--source`, and no `--yes` or `--json` with no terminal to ask on are each one too), `niwa release add`, `niwa release list`, `niwa release withdraw`, `niwa release log`, `niwa authority change`, `niwa gate record` (where a session id that isn't a lowercase UUID is one too) and `niwa worktree destroy`, and `--json` given to `niwa destroy` with `--workspace` or at the root of a workspace with no instance: a missing, empty or extra argument, an argument that starts with a dash, an unknown flag or a flag whose value is missing or empty. Under `--json` standard output holds a refusal whose reason is `usage`, except for a flag error where `--json` comes after the flag that failed (below), and except for `niwa workspace make` and `niwa workspace retry`, whose standard output stays empty on every usage error, as it does for `niwa gate record` |
| 7 | `niwa workspace make` and `niwa workspace retry` only: the workspace was made, or the retry ran, but at least one repository isn't cloned. The last line is the command's result, which names each repository's outcome |
| 8 | `niwa watch draft` and `niwa watch review open` only: the review's draft is there but can't be read. The refusal's reason is `draft-unreadable`, and nothing of the draft is printed |
| 9 | `niwa authority change` only: the change was written and stands, but the session wasn't told of it. The result is printed as for a change that was told, its `notice` reads `pending` with the word that kept it from being told, and standard error says why and what tells the session |

A SIGINT or SIGTERM stops `niwa workspace make` and `niwa workspace retry`
with the git commands they run, and niwa then ends by that signal, which a
shell reads as 130 or 143. Before that it cleans up as for any other failure: a
make takes back what it made, and a retry leaves the repository recorded not
cloned, so the same command can run again. Under `--json` the last line is the
`failed` refusal, and a repository whose clone was cut short has a
`repo-started` line and no `repo-finished`.

A make leaves an instance folder that something else was already using, and
anything else it finds in the workspace folder that isn't its own, as
[`niwa.refusal/v1`](#niwarefusalv1) describes. The same make is then refused
until that is gone.

A signal that comes once a retry has started to record its clone changes
nothing: the retry prints its result. In the moment between the end of the work
and the result, a signal ends niwa at once: the workspace or the clone is
complete and stays, and no result is printed. One that comes while a run is
cleaning up after another failure lets it finish, and niwa then ends by the
signal or exits 1. niwa ends at once, with nothing more cleaned up or printed,
on a second signal, on a SIGKILL, or when the run hasn't stopped and cleaned up
10 seconds after the first signal, as when a retry is in a repository's setup
script. A git that ignores SIGTERM can then go on running.

A program that starts `niwa workspace make` or `niwa workspace retry` and stops
it with SIGTERM should wait more than 10 seconds before it sends SIGKILL, because
niwa can need that time to stop git and remove what it made, and ends by itself
10 seconds after the first signal if it hasn't finished by then.

A make that was cut off before it had cleaned up can leave the workspace folder,
its `.niwa`, the registry entry and a half-made instance whose repositories are
partly deleted. The same make is then refused with `folder-not-empty`. A person
clears it from a terminal, in the workspace folder, with two commands:

1. `niwa destroy --force <instance>` deletes the instance and everything in it.
   The instance has the workspace's name.
2. `niwa destroy` then deletes the workspace folder and its registry entry.

If the first command doesn't find the instance, its record was already deleted:
delete the instance's folder by hand, then run the second. If niwa no longer
takes the folder for a workspace, delete the folder by hand.

A retry that was cut off can leave the repository's directory behind, and the
next one is then refused with `repo-path-occupied` until that directory is
deleted. Files niwa wrote outside the repository directories can stay too.

Exits 7, 8 and 9 each mean one thing because no other niwa command uses them:
7 was the lowest free value when `niwa workspace make` and `niwa workspace
retry` took it, 8 the next, which `niwa watch draft` took, and 9 the next,
which `niwa authority change` took. 3 to 6 mean other
things on other commands (3 is nothing matched on `niwa worktree destroy`, a
source that isn't on GitHub on `niwa init --bootstrap`, a held attach lock and
a decline on `niwa onboard`, which uses 4 to 6 too), and a program that wraps
several niwa commands could misread a shared value.

`niwa retask`, `niwa resume` and `niwa dispatch` are the exception: they exit
1 for every failure, usage errors included, with or without `--json`, as they
always have. Under `--json` a usage error on them still prints a refusal with reason
`usage`, with the same exception for a flag error.

niwa reads the flags from left to right and stops at the first one it can't
parse: an unknown flag, or one missing its value. A flag error prints the
`usage` document only when `--json` came before the flag that failed. When
`--json` comes after it, niwa never read it, so standard output stays empty.
The exit code is the same either way.

## Naming a session and a workspace

`niwa stop`, `niwa cleanup` and `niwa retire` take one target, and so do `niwa sessions
<target>` and `niwa mode set --session <target>`. It names a session in the
workspace by any of six identifiers, matched exactly and never by prefix: the
instance name, the instance's full path, the session id, the session name, the
short id or the dispatch id. A target that names nothing refuses with
`unknown-target`. One that names more than one session refuses with
`ambiguous-target`, and so does one that names different sessions through two
identifiers (one session's name equal to another's short id, say), where
`niwa retask` and `niwa resume` would take the first identifier that matches.
A launch record that fails its file checks is never read, so it can't be
among the matches: when it and a record that passes name the same instance,
the target resolves to the one that passes and nothing reports
`ambiguous-target`. An empty target, or one that starts with `-`, is a usage
error.

`--workspace` takes a workspace root's absolute path or a registry name. A
path has to be the root of a registered workspace once symlinks are resolved;
a folder that holds a workspace but isn't registered isn't enough. A name is
looked up in the registry. Either way the root has to be in the `ok` row state
(see below). A value the registry doesn't hold, a global config niwa can't read
or parse, and a root in any other row state refuse with `workspace-unknown`,
and for a root in another row state the refusal's `detail` names the
registered root, with symlinks resolved, and the row state. A root
`--workspace` names that was left mid-refresh is reported, not restored.

Without `--workspace`, these commands act on the workspace the working
directory is in. Run from a folder that isn't in any workspace, they refuse
with `not-in-workspace`, the word `niwa workspace check` gives for such a
folder, and the human line says to run the command from within a workspace or
pass `--workspace`. Finding the workspace from the working directory works
the way other niwa commands find it, so a workspace left mid-refresh has its
configuration restored first, with a line on standard error saying so. `niwa
sessions` only looks: it leaves such a workspace as it is and refuses with
`mid-refresh`, because which session is meant, the staged reviews and the
workspace's mode command are read from the folder a refresh replaces.

A refresh that is still running can give `mid-refresh` for a moment, so a
program can try once more. After an interrupted one, trying again doesn't help:
the refusal lasts until another command, such as `niwa list`, or a person ends
it. Its `detail` gives the workspace root's path and says which of two cases it
is. With `.niwa` missing, `niwa list` run at the workspace root puts the
configuration back. With a `.niwa` that has no `workspace.toml` beside
`.niwa.prev`, niwa moves neither: `niwa list` run there names the two folders,
and a person has to compare them and settle which one to keep.

## Versioning

Each kind carries its own version, so a change to one never moves another.

- Adding a field keeps the version.
- Removing a field, renaming it, or changing what it means bumps the version.
- Readers ignore fields they don't know.

The `attribution` fields below were added under this rule, so every kind
that carries one keeps its version: `held_for_person` on the session object,
`niwa.wait/v1`, `mode` and `wait` in `niwa.session.facts/v1` (`mode` with
`unverified`), `niwa.mode/v1` (with `unverified`) and `niwa.retire/v1`. Each
is left out
when there is nothing to say, so a reader that doesn't know them sees the
document it saw before.

## Attribution

Where a document or record says who did something, it carries an
`attribution` object:

| Field | Value |
|---|---|
| `kind` | `person`, `agent` or `unknown` |
| `session` | `agent` only: the agent session niwa identified, a lowercase UUID. Left out when the caller is an agent niwa couldn't identify, and always for `person` and `unknown` |
| `evidence` | One short phrase saying what niwa saw, such as `caller key` or `controlling terminal, no agent ancestor`. It holds no values from the caller's environment. Show it to a person and never parse it |

niwa places the caller when the command runs: an agent when its caller key,
its own environment or an ancestor process says so, a person only when every
ancestor was read, none is an agent and the process has a controlling
terminal, and `unknown` otherwise. `niwa dispatch` and `niwa authority
change` don't use `unknown` that way: with no agent detected the caller is a
person, and `evidence` says when there was no terminal, which program asked, and when a
process above it couldn't be read. `niwa stop` and `niwa cleanup` take a
caller they'd place as `unknown` the same way
([stop and cleanup from an app](#stop-and-cleanup-from-an-app)). [Placing the
caller](authority-grants.md#placing-the-caller) has the full test and what it
leaves open. A record written before niwa recorded attributions has none, and
reads as it did before; a person's mode fact without one reads as a person's,
marked unverified.

## Kinds

| Kind | Printed by |
|---|---|
| `niwa.retask/v1` | `niwa retask --json` |
| `niwa.resume/v1` | `niwa resume --json` |
| `niwa.stop/v1` | `niwa stop --json` |
| `niwa.cleanup/v1` | `niwa cleanup --json` |
| `niwa.workspace.list/v1` | `niwa workspace list --json` |
| `niwa.session.list/v1` | `niwa sessions --json` |
| `niwa.session.facts/v1` | `niwa sessions <target> --json` |
| `niwa.session.message/v1` | `niwa sessions <target> --last-message --json` |
| `niwa.workspace.check/v1` | `niwa workspace check --json` |
| `niwa.dispatch/v1` | `niwa dispatch --detach --json` |
| `niwa.wait/v1` | `niwa wait set --json` and `niwa wait clear --json` |
| `niwa.mode/v1` | `niwa mode set --json` |
| `niwa.create.progress/v1` | `niwa workspace make --json` and `niwa workspace retry --json`, one per progress line before the result |
| `niwa.workspace.make/v1` | `niwa workspace make --json`, as the stream's last line |
| `niwa.workspace.retry/v1` | `niwa workspace retry --json`, as the stream's last line |
| `niwa.verdicts/v1` | `niwa reap --verdict-only --json` |
| `niwa.gate.record/v1` | `niwa gate record --json` |
| `niwa.retire/v1` | `niwa retire --json` |
| `niwa.watch.schedule.status/v1` | `niwa watch schedule status --json` |
| `niwa.watch.staged/v1` | `niwa watch staged --json` |
| `niwa.watch.draft/v1` | `niwa watch draft --json` |
| `niwa.watch.review/v1` | `niwa watch review open --json`, `niwa watch review edit --json` |
| `niwa.watch.discard/v1` | `niwa watch discard --json` |
| `niwa.instance.statepath/v1` | `niwa instance state-path --json` |
| `niwa.watch.decide/v1` | `niwa watch decide --json` |
| `niwa.release.add/v1` | `niwa release add --json` |
| `niwa.release.list/v1` | `niwa release list --json` |
| `niwa.release.withdraw/v1` | `niwa release withdraw --json` |
| `niwa.release.log/v1` | `niwa release log --json` |
| `niwa.destroy/v1` | `niwa destroy --json`, destroying one instance |
| `niwa.worktree.destroy/v1` | `niwa worktree destroy --json`, destroying one worktree |
| `niwa.authority.change/v1` | `niwa authority change --json` |
| `niwa.kept.clear/v1` | `niwa kept clear --json` |
| `niwa.protected/v1` | `niwa list --protected --json` |
| `niwa.refusal/v1` | Every command above but `niwa gate record`, `niwa list --protected`, `niwa reap`, `niwa watch schedule status` and `niwa watch staged`, when it refuses |

### The session object

Every document that describes a session carries it as `session`, and so does
each row of the session listing. Each field is left out when niwa doesn't know
it. `held_for_person` is the one member that is an object.

| Field | Value |
|---|---|
| `dispatch_id` | The dispatch's identity, a lowercase version-4 UUID. It survives a resume; the two ids below can change |
| `session_id` | The agent's id for the session, as niwa recorded it |
| `short_id` | The handle niwa recorded for the session, for the agent's own verbs (`claude stop`, `claude attach`). It can be out of date |
| `session_name` | The session's display name: letters, digits, spaces and `-_.:/`, at most 128 characters. A name a named dispatch gave is the instance slug with hyphens and other separators written as `_`, then `-` and the instance's token, so `niwa dispatch --name fix-it` gives `fix_it-<token>` |
| `current_name` | The session's name as the agent records it now, which can differ from `session_name` once a person renames the session in Claude Code with `/rename`. `session_name` keeps the dispatch-time name, so anything that addresses a session by it still works. niwa reads it from the `name` member of the session's job entry, `state.json` under the Claude Code jobs root (`$CLAUDE_CONFIG_DIR/jobs`, or `~/.claude/jobs` when that's unset), the same entry `exists` is read from. It's the name whatever set it: the launch's `--name`, a rename or a name Claude Code gave; niwa doesn't report which. It's left out when the job entry is gone or can't be read, when the entry has no name or the name isn't a non-empty string or fails the same display-text check as every other name in the document, and for a Codex session, which keeps no such name. It is never filled in from `session_name`. Only `niwa sessions` fills it |
| `instance_name` | The instance's directory name |
| `instance_path` | The instance's absolute path, derived from the workspace root and the instance name |
| `workspace_root` | The workspace root's absolute path. Pass it back to `--workspace` to name the same workspace from anywhere |
| `agent` | The coding agent, `claude` or `codex` |
| `held_for_person` | Left out when the session has no hold. Otherwise the hold the session set with `niwa wait set`: `reason`, the text it gave, and `set_at`, when it set the hold (RFC 3339), and `attribution`, who set it (see [Attribution](#attribution)), left out for a hold written without one. A hold record that is there but can't be read has none of them, and carries `unreadable` set to `true` instead. Only `niwa sessions`, `niwa stop` and `niwa resume` fill it. A stop and a resume leave the hold in place; reap and destroy remove it with the session |

### niwa.retask/v1

| Field | Value |
|---|---|
| `schema` | `niwa.retask/v1` |
| `session` | The worker that took the follow-up |
| `stopped_first` | `true` when niwa stopped the worker before handing it the follow-up |
| `open_ask` | `true` when the worker's job state still held a question it had asked in its last turn (Claude Code's `needsAsk`), so the follow-up went to it as the answer; the question's text is never included |
| `declined` | Left out when nothing was declined. Otherwise a list of `{"tool", "label"}` entries, one per call the stop left open and the worker's task names: `label` is `waiting` for a call that was waiting on a person's approval and didn't run, and `cut` for a call that was running and may have partly run. `tool` is the tool's name, or `(unnamed tool)` for a name outside letters, digits and `_.:-`. The call's input is never included |
| `names_lost` | Left out unless `true`: niwa couldn't read the session's transcript after the stop, so calls it declined may not be named in `declined` or in the worker's task |
| `models` | Left out when niwa can tell no difference between the model the worker was woken on and the one its session last ran on. Otherwise both, as the [models object](#the-models-object) gives them |

A retask never approves, denies or answers a call a session left open, so a
session waiting on a permission prompt, an open question or a plan to approve
is stopped and woken, not refused: the worker's task starts with a block
naming each call it declined, and the caller's prompt follows it unchanged. A
retask that declines nothing sends the prompt byte for byte. The block takes at
most 4096 bytes of the one argument the task travels in, so a prompt longer
than 126975 bytes gives `usage`.

Just before the wake, once every check has passed, a retask records it in the
session's state ledger (see [The session-state
file](#the-session-state-file)). `niwa sessions` then doesn't read the turn the
wake adds as a person's, unless the turn lands more than 120 seconds after the
entry or the entry is gone. A refusal before that point records nothing. When
another writer holds the session's state lock for more than five seconds the
retask refuses with `concurrency` and wakes nothing.

Right before the wake a retask also records who asked for it and the SHA-256 of
the text it sends, never the text, so that a removal can tell [a turn an agent's
retask sent](ephemeral-session-instances.md#a-turn-an-agents-retask-sent) from a
person's. When that can't be written, a line on standard error says so and the
retask goes out all the same. A review follow-up makes no such record. The
record is a published format: see [The retask-turns file](#the-retask-turns-file).

Only a delivered retask prints it, in place of the `Retasked session` line,
the `instance:` line and the re-entry hints. A refusal prints
`niwa.refusal/v1` whose `reason` is the state word from the refusal line (see
[Reason words](#reason-words)), and `request` holds the target as you gave it.
An empty prompt, a prompt too long for one argument, a prompt holding a NUL
byte and a wrong argument count give `usage`; run outside a workspace, retask
gives `not-in-workspace`; any other error without a state word gives
`failed`. Standard error and the exit code are the same with or
without `--json`.

A target that names a review `niwa watch` staged, by its handle, session id or
short id, is a follow-up: the prompt goes to the review session as its next
turn, and the same `niwa.retask/v1` document reports it, with `session` the
review's identity (a review has no dispatch id). The only change a follow-up
makes to the review's staged record is its settings digest, when re-applying
the review's settings rewrote `.claude/settings.json`, so its `drafted_commit`
and `dispatched_sha` stay as they were, and it records its wake in the session's state ledger as any
retask does. Before anything is locked it checks the staged record: no session
id gives `no-session-id`; no launch options digest, no settings digest, no list
of what the session may read, a list of variables to keep from commands that
lacks [a name niwa now always lists](watch-reviews.md#secret-named-variables)
or an instance path niwa didn't derive gives `invalid-record` (a review whose
record lacks only the launch options digest gets one at the next `niwa watch`
pass that finds the review idle; one refused over either list was staged by an
older niwa and has to be discarded); saved options that can't be read or don't match
the digest give `options-drift`; instance settings that differ from the
settings digest give `settings-drift`. Under the instance lock it reads the
record again, refuses a lock another command holds with `review-locked` and a
review in the middle of a turn with `review-working` (it never interrupts one,
and `--interrupt` gives `usage`), and re-applies the review's settings, where
the review's gate refuses with `options-drift` or `settings-drift`. Last
before the wake it ends the review's koto wait, and a wait it can't end or
read gives `wait-clear-failed`; need fields niwa didn't write give
`invalid-record`. Each refusal before the wake says the review's draft,
staged record and need are as they were, unless the wait was ended first; the
review stays listed and `niwa watch discard <handle>` still discards it.
A name that matches more than one review gives `ambiguous-target`, and retask
exits 1 for every refusal.

A worker whose launch record holds a launch environment (one launched with
`niwa dispatch --environment`, or under `[claude] leave_user_config`, which
records the declared plugins) is checked again before anything is stopped or
woken: when a PATH or plugin directory its launch record names no longer passes dispatch's checks, the refusal line carries
`environment-unusable` and so does the document.

A worker or a review a program that hosts Claude Code holds gives
`held-by-program` the same way, before anything is stopped or woken.

### The models object

A retask wakes a worker on the `--model` Claude Code saved with its job, and a
resume starts one on the model its launch record holds. A session switched to
another model while it ran can come back on the earlier one, so a delivered
`niwa.retask/v1` (a review follow-up's included) or `niwa.resume/v1` names both:

```json
"models": {"started_on": "sonnet", "last_ran_on": "claude-opus-5-5", "comparison": "different"}
```

| Field | Value |
|---|---|
| `started_on` | The model the worker was started on, as it was saved or recorded |
| `last_ran_on` | The model of the last reply in the session's transcript before the start, leaving out subagents' replies |
| `comparison` | `different` when they are two models; `unknown` when niwa can't tell whether the two names are one model, as with an alias such as `opusplan`, a provider's own id, an older id with the version first (`claude-3-5-sonnet-20241022`) or two snapshot dates of one version |

The object only reports: it never comes with a refusal and never changes the
exit code. niwa can't carry the switch over: to work on the switched model,
switch again inside the session, or dispatch the work again with `--model`.

Only these results carry the object. A wake from `niwa authority change`, the
session watcher, `niwa wake` or a `niwa watch` pass that continues a review
reports no models. No `models` means niwa can tell no difference, not that the
models are the same:

- A short name such as `opus` counts as the same model as any version in its
  family. A full id is compared by family and version, and a snapshot date on
  only one of the two is ignored.
- Case and a suffix such as `[1m]` are ignored.
- Nothing is reported when the worker was started with no `--model`, or when
  the last 4 MiB of the transcript name no model, can't be read, or name
  something that doesn't have a model name's shape.

### niwa.resume/v1

| Field | Value |
|---|---|
| `schema` | `niwa.resume/v1` |
| `session` | The session as it stands after the resume, with the new `session_id` and `short_id` when they changed. When niwa couldn't confirm the resumed session's id, `session_id` is the recorded one and `short_id` is left out |
| `resumed_from` | The session id the resume continued, present when it differs from `session.session_id` |
| `restored` | `true` when niwa restored the instance before resuming |
| `permission_mode` | The permission mode the resumed session runs under, left out when resume passes none and the agent's default applies |
| `models` | Left out when niwa can tell no difference between the model the worker was started on and the one its session last ran on. Otherwise both, as the [models object](#the-models-object) gives them |

A resume that worked also ends a `niwa stop` of the session. When the session
is running but the stop's note can't be removed, the command exits 1 and
prints `niwa.refusal/v1`, whose `detail` says that the session was resumed and
that niwa still won't wake it by itself.

`restored` is `false` when the instance was already there. Under `--json` the
lines resume prints about a restored instance go to standard error instead of
standard output, so standard output holds the document alone.

A refusal prints `niwa.refusal/v1`, and `request` holds the target as you gave
it. An unknown or ambiguous target gives `unknown-target` or
`ambiguous-target`, and a refusal that carries one of the other state words
(see [Reason words](#reason-words)) gives that word; a session whose agent
declares no way to resume, or one niwa doesn't know, gives `agent-unsupported`.
A session running in the instance that niwa can't tell from this one gives
`stray-session`, one a person started there included; a running session Claude
Code lists without a directory niwa can use gives `state-unknown`. Both are for
a session resume could bring back. One that is running, or stopped in an
instance that is there with its job entry still listed, gives `failed`, or
`open-elsewhere` when another program has it open. When `niwa retask` wouldn't
take it either, `detail` gives retask's reason, and `reason` stays `failed`.
A launch record whose launch environment names a PATH or plugin directory
that no longer passes the checks `niwa dispatch --environment` makes gives
`environment-unusable`, before anything is restored or launched. A session that
a program that hosts Claude Code holds gives `held-by-program`, also before
anything is restored or launched.
An empty prompt, a prompt too long for one argument, a prompt holding a NUL
byte and a wrong argument count give `usage`; run outside a workspace, resume
gives `not-in-workspace`. A resume with a prompt records it in the session's
state ledger before the launch (see [The session-state
file](#the-session-state-file)); when another writer holds the session's
state lock for more than five seconds it gives `concurrency` and launches
nothing. Every other refusal, a held
instance lock, a running session and a failed restore or launch among them,
gives `failed` with the message in `detail`, except that a failed launch's
`detail` leaves out what the agent printed, which standard error still
carries. A refusal that comes after a restore, such as a failed
launch, removes the restored instance again, and under `--json` its restore
lines come on standard error ahead of the error line. Apart from where those
lines go, standard error and the exit code are the same with or without
`--json`.

### niwa.wait/v1

| Field | Value |
|---|---|
| `schema` | `niwa.wait/v1` |
| `action` | `set` or `clear` |
| `session_id` | The session whose hold was set or cleared |
| `reason` | `set` only: the reason recorded, which passed the reason check |
| `set_at` | `set` only: when the hold was recorded, RFC 3339 in UTC |
| `cleared` | `clear` only: `true` when a hold was removed, `false` when there was none |
| `attribution` | Who set or cleared the hold (see [Attribution](#attribution)). Left out when the command recorded none |

`niwa wait set --reason "<why>"` is how a dispatched session records that it
can't go on until a person answers. It writes a hold the session's retask
refuses to override (see `held-for-person` under [Reason words](#reason-words)).
The session is the one named by `CLAUDE_CODE_SESSION_ID`, and it must have a
session mapping niwa dispatch wrote: adding a hold is the safe direction, so
the variable still finds the session. Who set the hold is never taken from
that variable: `attribution` is niwa's placement of the caller. The hold also
records whether the turn the call ran in was labelled a person's and claimed
by no ledger entry. A session whose dispatched children are still listed
can't set a hold; it hands its question up instead.

`niwa wait clear` places its caller, and the variable chooses nothing. A
person at a terminal lifts any session's hold with `--session <id>`. An agent
session its caller key identifies lifts its own hold with no flag, or with
`--session` the hold of any session in its dispatch subtree; any other
session gives `session-context`. An agent can't lift a hold a person asked
for and gets `person-set`: one a person set, one set in a turn a person
typed, one that doesn't record who set it or whether a person's turn did, and
one niwa can't read. Every hold set before niwa kept that record reads as a
person's, so after upgrading, a hold set before the upgrade can only be
cleared by a person, even when the session set it itself. An agent no caller key identifies gives
`unbound-session`, and a caller niwa can place neither as a person nor as an
agent gives `caller-unplaced`. Clearing a hold that isn't there succeeds with
`cleared` false, and `attribution` names who cleared it. `wait set` writes
and `wait clear` reads, checks and removes the hold under the session's state
lock, so a clear never removes a hold set after its check; a lock not taken
within five seconds gives `concurrency`. A clear whose dispatch lineage can't
be read, so niwa can't tell whether the session is in the caller's subtree,
gives `state-unknown`. Holds set in the caller's own session record whether a
person typed the turn; a hold an agent sets in another session's name records
no turn, and reads as a person's.

A refusal prints `niwa.refusal/v1`. A session id that isn't one, a missing
`--workspace` or `--session` value, a person's clear without `--session` and
a flag error give `usage`; an error with no word of its own gives `failed`.

### niwa.session.facts/v1

| Field | Value |
|---|---|
| `schema` | `niwa.session.facts/v1` |
| `session` | The session object, without `held_for_person` or `current_name`: the hold is `wait` here |
| `mode` | The mode niwa recorded for the session. `value` is `interactive` or `auto`. `set_by` is `dispatch` when the mode comes from the launch record, `person` or `agent` when it comes from a recorded change, and `not-recorded` when niwa finds no mode it knows, which reads as `interactive` with a `reason`. `via` says how niwa recorded a change as arriving: `outside` for a person's `niwa mode set --session`, and `in-session-turn` for an agent's switch of its own session in a turn a person typed (a person's fact with `in-session-turn` was written by an earlier niwa). `set_at` is when the mode was set (RFC 3339). `attribution` is who set it (see [Attribution](#attribution)): for `dispatch`, the caller the launch record names. `unverified` is `true` for a `person` fact written with no attribution, which is what every person's change recorded before attribution reads as; it's left out otherwise. When the session's state record is there but can't be read, `mode` is `{"unreadable": true}` and nothing else |
| `wait` | `null` when the session has no hold. Otherwise the hold it set with `niwa wait set`, as `held_for_person` shows it: `reason`, `set_at` and `attribution` (left out for a hold written without one), or `unreadable` set to `true`. The wait record and the hold are one record under two names: it is `wait` here and `held_for_person` on the session object `niwa sessions`, `niwa stop`, `niwa retask` and `niwa resume` print, and `niwa wait clear` removes it from all of them |
| `activity` | The last time niwa found a person active in the session: the latest prompt it read as typed by a person, or permission prompt a person answered. `state` is `at` (with `at`), `none`, or `unknown` with a `reason`: `no-transcript`, `agent-unsupported`, `beyond-read` or `ambiguous-claim`. niwa reads it from the labels Claude Code writes on each transcript entry, never the message text, and looks at no more than the transcript's last 8 MiB. The session's opening turn (the dispatch prompt; the first person-labelled turn isn't it, and counts, when a compaction summary or a prompt with no label, such as a slash command, comes before it), messages from other sessions, task notifications, keep-alive self-wakes, the summary Claude Code writes when it compacts a conversation and turns dated more than a minute ahead don't count. Nothing here says that the transcript holds a newer [entry niwa can't count](session-watcher.md#uncountable-entries), which the session watcher, the wake pass and the reap do weigh. A permission answer counts when its `permissionDecision.source` begins with `user_` (`user_temporary` for an approval, `user_reject` for a refusal; Claude Code 2.1.312 to 2.1.337 write these); one decided by a setting, the permission mode, the classifier or a hook (`config`, `hook`) doesn't, nor does a subagent's. In an entry whose `entrypoint` starts with `sdk-` (a session a program hosts through the SDK), an answer counts when `source` is `user_temporary`, `reasonType` is absent and `grantScope` is `once`, and no other does. The rule is applied to each entry, and an entry with any other `entrypoint`, or none, goes by its `source` alone. No ledger entry claims an answer, since niwa never answers a prompt, and an answer is never a turn a person typed for `niwa mode set`. `none` means niwa read the whole transcript and found no person's turn or answer, or that the activity checkpoint found none; `beyond-read` means the transcript is longer than the read, no person's turn sits in its tail, and no checkpoint saved inside the tail answers it ([the activity checkpoint](#the-session-state-file) carries a time past the read). A Codex session reads `agent-unsupported`, and a missing transcript, or one that isn't a regular file, reads `no-transcript`. niwa records the prompts it sends itself (a retask, a watch continuation, a resume with a prompt) in the session's state ledger, and a turn a ledger entry claims doesn't count; when one delivery's window holds more than one human-labelled turn and the latest uncounted turn is among them, the read can't tell niwa's from a person's and gives `ambiguous-claim`, as it does for any person's turn while the state file can't be read. [The session-state file](#the-session-state-file) has the claiming rule. Beside `state`, the object carries `last_unattributed_at`, the time (RFC 3339) of the last human-labelled turn niwa could give to neither a person nor a program. It is left out when niwa found none. When niwa can't tell, `unattributed_reason` holds one of the same four words instead: `agent-unsupported` and `no-transcript` as `reason` has them, `beyond-read` when such a turn could sit before the read and no checkpoint answers it, and `ambiguous-claim` when the latest one shares a claim window with another human-labelled turn, or when the state file can't be read and a human-labelled turn is in reach. Where it would be `beyond-read`, a ledger that holds fewer than 32 entries, none of them `outside-resume`, beside no `hook_evicted_through`, reads as no unattributed turn. Both fields are left out by niwa 0.55.0 and earlier |

`niwa sessions <target>` prints one session's facts; `--workspace` names the
workspace, and without it the target is looked up in the workspace the
working directory is in. The target takes the same six identifiers as
`niwa stop`. Only a session `niwa dispatch` started, or a review `niwa watch`
staged, has facts: any other refuses with `not-dispatched`. The read takes no
lock and writes nothing, and a state record it can't read never stops it. The
text form shows the same facts and never prints the state record. For a review
whose `need` is `unavailable` in the listing, it adds a `need` line saying why.

A staged review is looked up first, by its handle, its session id or its
short id, in the workspace `--workspace` names, or without it in every
registered workspace and the working directory's; a name that matches
reviews in more than one of them refuses with `ambiguous-target`. A review's
document is built from its staged record: `session` is the identity its
listing row carries, `mode` is the mode `niwa watch` recorded (`auto` with
`set_by` `watch`, or `not-recorded` for a record written before niwa
recorded it), `wait` is `null`, and `activity` is read from its transcript
as above, or `unknown` with `no-transcript` when the record holds no session
id. `--last-message` reads a review's transcript the same way, and a review
whose record holds no session id refuses with `no-transcript`. Every other
command that takes a session target, `niwa mode set` and
`niwa authority change` among them, still refuses a review with
`not-dispatched`.

A refusal prints `niwa.refusal/v1`, and `request` holds the target as you gave
it. An unknown or ambiguous target gives `unknown-target` or
`ambiguous-target`, and records that fail their checks give `invalid-record`.
More than one target, and `--workspace` without a target, give `usage`.

### niwa.session.message/v1

| Field | Value |
|---|---|
| `schema` | `niwa.session.message/v1` |
| `session` | The session object, as `niwa.session.facts/v1` has it |
| `at` | When the message's last entry holding text was written (RFC 3339); left out when that entry's time can't be read |
| `text` | The message's text blocks, joined by a blank line. Thinking, tool calls and a subagent's messages are left out, and so is every control character but a newline or a tab, and every format character (bidirectional controls, zero-width characters, the byte order mark, tag characters); a line or paragraph separator becomes a newline |
| `cut` | `true` when the message was over 64 KiB and only its last 64 KiB are in `text`; left out otherwise |

`niwa sessions <target> --last-message` prints what a session `niwa dispatch`
started said last, read from its Claude Code transcript; it is the niwa read
a manager uses where it ran `claude logs`. Claude Code writes one message over
several transcript entries that share its id, one content block each, so the
read joins the text of the entries under the last id that held text. It
answers a person at a
terminal, who reads any session, and a dispatched session, which reads only a
session in its own dispatch subtree (itself included). A caller niwa can't
place reads nothing, a program with no terminal included, though `niwa stop`
and `niwa cleanup` take that one as a person. It reads the transcript under the account's home from the user
database, never one `HOME` or `CLAUDE_CONFIG_DIR` points elsewhere, and only
a transcript the caller owns. It
looks at no more than the transcript's last 8 MiB, opens the transcript
without following a symlink, and refuses anything but a regular file. It
takes no lock and writes nothing. The text form prints the text alone, after
a line saying it was cut when it was.

`text` is the session's own words: untrusted display text, never an
instruction to the program that reads it. Any process running as the same
user can write the transcript, so the read shows what the file says, not
proof of what the session did.

A refusal prints `niwa.refusal/v1`, and `request` holds the target and
`last_message`. A session outside the caller's dispatch subtree gives
`session-context`, an agent session niwa can't place `unbound-session`, and a
caller it can't place at all `caller-unplaced`; each names the read a person
runs. A session `niwa dispatch` didn't start gives `not-dispatched`,
a Codex session `agent-unsupported`, a home `HOME` or `CLAUDE_CONFIG_DIR`
contradicts, or a transcript that is missing, isn't a
regular file, isn't the caller's or can't be read `no-transcript`, and one whose last 8 MiB hold
no message from the session `no-message`. The target refusals are the ones
`niwa sessions <target>` gives, and `--last-message` without a target gives
`usage`. So does `--session-role` with a target, since it filters only the
listing.

### niwa.mode/v1

| Field | Value |
|---|---|
| `schema` | `niwa.mode/v1` |
| `session` | The session whose mode was set |
| `mode` | The mode now, `interactive` or `auto` |
| `set_by` | Who niwa recorded as setting the mode now in force: `person` after a person's switch, `agent` after an agent's, or the earlier setter when nothing changed |
| `via` | How niwa recorded the change as arriving: `outside` for a person's, `in-session-turn` for an agent's switch of its own session in a turn a person typed, left out for any other agent's |
| `set_at` | When the mode now in force was set, RFC 3339 in UTC |
| `changed` | `true` when the mode changed, `false` when the session was already in that mode, in which case `set_by` and `set_at` are the earlier ones |
| `attribution` | Who set the mode now in force (see [Attribution](#attribution)). Left out when the fact carries none |
| `unverified` | `true` when the mode in force is a person's recorded with no attribution; left out otherwise |

`niwa mode set <interactive|auto>` switches a dispatched session's mode. It
writes only the session's state record,
`.niwa-launch/session-state/<session-id>.json`, 0600 in a 0700 directory: the
launch record, the settings Claude Code saved with the job and
`NIWA_DISPATCH_MODE` keep the mode the session was dispatched with, so
`niwa retask` and `niwa resume` still accept it. The session isn't woken and
nothing is added to its transcript. The mode has effects: a reap [keeps the
instance](ephemeral-session-instances.md#what-a-session-in-use-keeps) of a
session set to `interactive`, and the session watcher leaves such a session
alone. A `mode` command the workspace configures can answer in its place.

It places its caller first (see [Attribution](#attribution)), and
`CLAUDE_CODE_SESSION_ID` chooses nothing. A person at a terminal names any
dispatched session with `--session <target>`, by any form `niwa stop`
accepts, and the change records `set_by: person`, `via: outside` and the
person's `attribution`. An agent session its caller key identifies switches
its own session, or with `--session` any session in its dispatch subtree (the
sessions it dispatched through a link niwa verified, theirs, and so on);
naming any other session refuses with `session-context`. Its change records
`set_by: agent` and its `attribution`, and `via: in-session-turn` when it
switches its own session in a turn a person typed: the latest prompt-bearing
main-chain user turn in the session's transcript is human-labelled, isn't the
opening turn (the dispatch prompt) and isn't claimed by the state ledger under
[the claiming rule](#the-session-state-file). Here the first human-labelled turn
is taken for the opening one even after a slash command or another prompt with
no label. niwa reads the transcript's origin labels and times, never its message
text, and reads the ledger and writes the mode under the state lock.

A switch to `interactive` holds, so an agent may always make it. A switch to
`auto` off an `interactive` mode a person asked for refuses an agent with
`person-set`, and only a person can make it. A person asked for the mode when
it is a person's fact, verified or not, an agent's `in-session-turn` fact, an
agent's fact with no attribution or from an agent niwa couldn't identify, or
the dispatch mode when the launch record doesn't name an identified agent as
its dispatcher: a person, kind `unknown`, an agent with no session, no
attribution at all, and no recorded dispatch mode all read as a person's. An
agent no caller key identifies refuses with `unbound-session`, and a caller
niwa can place neither as a person nor as an agent with `caller-unplaced`.
`mode set` no longer gives `person-turn-required`. A switch to the mode
already in force answers `changed: false`.

A session `niwa dispatch` didn't start refuses with `not-dispatched`, and an
unknown target with `unknown-target`; neither writes anything. A state record
niwa can't read is set aside as `<session-id>.json.unreadable` and replaced, so
the ledger and the checkpoint it held are gone too. One of a newer schema is
left alone, and the switch refuses. Another writer holding the session's state
lock for more than five seconds
gives `concurrency`. An agent's `--session` when its dispatch lineage can't
be read gives `state-unknown`. A mode other than `interactive` or `auto`, a
person's call without `--session` and a flag error give `usage`.

### niwa.dispatch/v1

| Field | Value |
|---|---|
| `schema` | `niwa.dispatch/v1` |
| `session` | The worker just launched: `dispatch_id`, `session_id`, `short_id`, `session_name`, `instance_name`, `instance_path`, `workspace_root` and `agent`. `session_name` is there only when the dispatch was named, with `--name` or `--throwaway`, and the agent takes a display name; it's the instance slug with hyphens and other separators written as `_`, then `-` and the token, so `--name fix-it` gives `fix_it-<token>` |

Give `--throwaway` to a session that exists only for a test and is removed
afterwards, never to one that does real work. Its name then begins with
`throwaway_dont_approve_`, so a person who sees one of its permission prompts
knows not to approve it. For an agent that takes no display name, the
instance's name carries the mark. The flag only sets the name: it doesn't start, stop
or remove anything. The `--name` that follows the beginning may be at most 17
characters as a slug; a longer one is refused with `usage` before anything is
created. Without `--name` the session is `throwaway_dont_approve_test-<token>`,
and a name that already begins that way isn't given the beginning again.

`--json` needs `--detach`. `niwa dispatch --detach --json "<task>"` prints the
document in place of the `Dispatched session` line, the `instance:` line and
the agent's management hints, and exits 0. The notices, warnings and authority
audit line dispatch prints go to standard error, as they do without the flag.

Without `--detach`, the worker's turn runs in this terminal or the terminal is
handed to it, so there's no point at which one document could be printed.
`--json` without `--detach` therefore refuses with `detach-required` before
dispatch does anything else: no instance, session record, lineage entry or
authority record is created, and niwa doesn't add `--detach` for you. Only a
command line that doesn't parse, an extra argument or a bad flag, is refused
earlier, with `usage`.

A refusal prints `niwa.refusal/v1` with an empty `request`. An extra argument,
an empty prompt (given as the argument or typed at the terminal), no prompt
with no terminal to read one from, a flag error, a `--skill` that isn't
`<plugin>:<name>`, a `--harness` value niwa doesn't know, `--no-profile`
beside a non-empty `--profile`, an empty `--environment` value, and a
`--first-read` that is under 1, has no `--brief` or covers the whole brief,
a blank or unknown `--level`, and an empty entry in a `--grant` or `--role`
list give `usage`. A `--grant` or `--role` name the workspace's policy doesn't
know, and a level or grant over its ceiling, depend on more than the command
line, so they give `failed`. An
unknown agent named by `NIWA_DISPATCH_HARNESS` or a config file isn't on the
command line, so it gives `failed`. `--no-mcp-server` beside `--mcp-server`
gives `usage` too. Run outside a workspace, dispatch gives
`not-in-workspace`; free
disk under this machine's launch floor gives `disk-floor`, and
`--skip-admission` launches anyway. A workspace whose root Claude Code
doesn't trust gives `workspace-untrusted` before an instance is created, unless
`[claude] trust_instances` is on (see
[instance trust](instance-trust.md#when-dispatch-refuses-an-untrusted-workspace)).
An `--environment` document niwa can't read or use, a PATH or plugin directory
in it that can't be used, and an `--environment` given for an agent that can't
carry one give `environment-unusable`; so does, under `[claude] leave_user_config`,
a launch plugin list that is missing or can't be trusted, a declared plugin it
doesn't resolve, or a copy that can't be used. The `--environment`
refusals come before anything is created; the launch plugin list ones come
after the instance exists, and the rollback removes it. Every other refusal gives
`failed` with the message in `detail`. Standard error and the exit code are the same with
or without `--json`, and dispatch exits 1 for every refusal.

The worker is already running by the time the document is written, so a
failure to write it isn't a refusal: dispatch says so on standard error and
still exits 0, with standard output empty or cut short. A program should
treat an exit of 0 with no whole document as a launched worker it couldn't
identify.

`session-unknown` is the one refusal that comes after the worker was
launched: niwa started it but never learned its session id. The refusal's
`session` carries what niwa did know, `dispatch_id`, `instance_name` and
`instance_path`. By the time the document is printed, the dispatch's rollback
has already removed the directory `instance_path` names, while the worker it
launched may still be running. niwa can't stop that worker; find it in the
agent's own session list and stop it with the agent's own verb. When a live
process still works in the instance, the rollback keeps the directory instead
and says so on standard error.

### Stop and cleanup from an app

A desktop app, a script or a scheduled job can run `niwa stop` and `niwa
cleanup` for the person, with no terminal and no setting. niwa looks for an
agent behind the caller first:

- **No sign of an agent:** the caller is the person and may name any session.
  That holds with no controlling terminal, and also when niwa couldn't read a
  process above the caller. The command's own checks are the same as from a
  terminal, so a cleanup still refuses a running session or unpushed work.
- **Any sign of an agent** (a caller key, an agent variable or an agent process
  above the caller): niwa judges the caller as an agent's. A dispatched session
  it can identify acts on its own dispatch subtree, and any other is refused.
  `CODEX_THREAD_ID` counts when niwa can't place the caller otherwise, as with
  no terminal. An app is judged as the agent that started it while that agent
  is above it or its variables reach niwa; [What placement leaves
  open](authority-grants.md#what-placement-leaves-open) lists the rest.

`niwa cleanup --discard-unpushed` deletes work for good. With no terminal and
no sign of an agent it is refused with `no-terminal` before anything is removed,
whether or not there is such work. A dispatched session may run it on its own
subtree. An app shows the person the `unpushed-work` refusal, whose `detail`
names the command to run in a terminal.

`niwa cleanup --confirm` asks for a code at the terminal, so with no terminal and
no sign of an agent it is refused with `no-terminal` too, in any workspace and
also together with `--discard-unpushed`. A workspace that sets `confirm_session`
has cleanup [keep a session it can't
confirm](ephemeral-session-instances.md#confirming-the-session-before-a-cleanup),
whoever asks, an app included. At a terminal, `--confirm` is refused with
`caller-unplaced` when niwa couldn't read a process above the caller and there
is something to confirm.

A `stop` or `cleanup` that niwa accepts from a caller with no terminal and no
sign of an agent adds one line to `~/.niwa/unattended.log`: the time, the
command, the instance, and what niwa saw, such as

```text
no controlling terminal, no agent detected; asked by bunki
```

The line says what was asked, not what was done: checks that come after it may
still refuse the command. A use refused earlier, as one with
`--discard-unpushed` or `--confirm` is, adds no line. When the line can't be
written, the command is refused with `caller-unplaced` and nothing is stopped or
removed.

### niwa.stop/v1

| Field | Value |
|---|---|
| `schema` | `niwa.stop/v1` |
| `session` | The session stopped |
| `prior_state` | What the session was doing before: `busy`, `idle`, `awaiting-input`, `attached` or `stopped` |
| `stop_issued` | `false` when the session was already stopped, so niwa issued no stop. `true` means niwa stopped it and saw the stop take effect |

A stop that doesn't take effect within the settle bound refuses with
`settle-timeout`. One after which Claude Code lists the session under another
short id refuses with `state-unknown`: niwa can't tell whether the session it
stopped is the one now listed, so it doesn't call that a success. A session
Claude Code stops listing counts as stopped. A success always means the
session is stopped, and that niwa doesn't wake it by itself until somebody
takes it up again on purpose
([what a niwa stop holds](session-watcher.md#what-a-niwa-stop-holds)). That
goes for a session that was already stopped too.

A `concurrency` refusal means another command or program was acting on the session
and nothing was stopped: run the command again once that is over. A
`state-unknown` refusal whose `detail` says the session is down, or still
ending, and its stop note couldn't be written means niwa may still wake the
session: run `niwa stop` again.

`niwa stop` stops a session whatever it's doing, including one in the middle
of a turn, one waiting for an answer and one with a terminal attached, which
is where it differs from `niwa retask`. It needs only the session record, so a
session with no launch record can still be stopped. The instance lock it holds
while it works lives under the home directory rather than in the instance, so
a session whose instance directory is gone can still be stopped too. Without
`--workspace` it acts on the workspace the working directory is in, and
refuses with `not-in-workspace` outside any workspace. Before any stop runs it
refuses a session whose agent has no way to be stopped in place
(`agent-unsupported`), one whose session id, short id or instance name fails
its check (`invalid-record`), one niwa has no short id for or whose job state
it can't read (`state-unknown`), and one whose short id Claude Code also lists
for another session (`short-id-shared`).

### niwa.cleanup/v1

| Field | Value |
|---|---|
| `schema` | `niwa.cleanup/v1` |
| `session` | The session cleaned up |
| `records` | One entry for each record cleanup removes, finds gone or keeps (below) |
| `losses` | Present when `--discard-unpushed` let unpushed work go: one entry per piece of work lost (below) |
| `released` | Present when a release let a branch or detached HEAD go: one entry per item, in the released shape (below). A released item is never also in `losses` |
| `removal_answer` | `removed`. A refusal carries the answer in its own `niwa.refusal/v1` document instead |

Each `released` entry, here and in every document that lists what a release
let go (`niwa.verdicts/v1`, `niwa.retire/v1`, `niwa.destroy/v1`,
`niwa.worktree.destroy/v1` and the `niwa release` documents):

| Field | Value |
|---|---|
| `repo` | The repository's path inside the instance |
| `kind` | `branch` or `detached` |
| `name` | The branch, or for `detached` the worktree, relative to the instance, whose detached HEAD it is |
| `commit` | The commit the release was pinned to |
| `proof` | The pull request the release names, as recorded |
| `check` | `checked` when the forge confirmed the proof, `unchecked` when it was recorded with `--unchecked` |
| `cause` | For `unchecked`, why niwa couldn't check it: `not-github`, `access-denied`, `not-found` or `forge-error`. Left out otherwise |

An item with a value niwa can't print safely is left out of the list. See
[release-by-proof.md](release-by-proof.md) for what a release is.

Each `records` entry:

| Field | Value |
|---|---|
| `name` | `agent-entry`, `instance`, `session-record`, `launch-record`, `lineage`, `authority` or `transcript`, and `job-directory` (see below) |
| `outcome` | `removed`, `already-gone`, `not-applicable` (the agent keeps no entry of its own), `kept`, and in a `cleanup-incomplete` refusal also `failed` or `not-attempted` |
| `reason` | Why a record was kept or failed; present for those outcomes |

Cleanup keeps the launch record, the lineage entry, its authority copy and the
transcript, and always lists each as `kept`, even when the session has no such
record: `kept` means cleanup left it alone, not that it exists.

`job-directory` is there only when the session's job directory was still on
disk with its agent entry gone, so that cleanup had to remove it itself: because
`claude rm` reported success and left it, or because the entry went before
cleanup ran. It is `removed`, or in a `cleanup-incomplete` refusal `failed` or
`not-attempted`. It is `failed` too when the jobs directory couldn't be read after
`claude rm`, so that cleanup can't tell whether the directory is gone. Usually Claude Code
deletes the directory with the entry, and the record isn't listed.

A review `niwa watch` staged refuses with `not-dispatched`, and the `detail`
names the `niwa watch discard` command a person runs from a terminal to remove
it. A review whose staged
record can't be read is refused too, with the record named.

Before it takes the instance's lock, cleanup refuses a session record whose
stored instance path doesn't match the one niwa derives from the workspace
root and the instance name (`invalid-record`). Like stop, it refuses a session
whose short id Claude Code also lists for another session
(`short-id-shared`), since `claude rm` could remove that one. A running
session refuses with `session-running`, and its `detail` names the
`niwa stop` command to run, with `--workspace` and the workspace root when
cleanup was given `--workspace`.

Every check runs before the first removal. After the session's state and the
other sessions that share the instance, cleanup asks the workspace's
before-removal gate, checks the session's job directory the way `niwa destroy`
does when Claude Code still lists the session (so that `claude rm` is to
remove its entry), lists the processes and scans for unpushed work. A process
in the instance refuses with `instance-in-use`; a listing that can't be read
and a job directory that fails its check refuse with `state-unknown`. One that
finds something doesn't stop the others: the refusal lists everything that
blocks the cleanup, each with what clears it, in `blockers`, and `reason` is
the first one's word. With nothing found, cleanup reads the linked worktrees
again (their configuration and a fresh status) and lists the processes a
second time, and a worktree that changed or can't be read again refuses with
`state-unknown`.

A check that couldn't run because another one failed is named in
`not_checked`, and in `detail` after `not checked:`. With the session listing
unread, for example, niwa can't tell which job directory is the session's. The
before-removal gate is asked only when nothing about the instance's sessions
blocks the cleanup (the session has stopped, its entry can be removed by its
short id, and every other session of the instance is gone); otherwise a gate
the workspace declares is named there too. A refusal from before the checks (a
session record that fails one, a caller who may not clean up the session, a flag
that needs a person at a terminal, the instance's lock held, or an earlier run's
worktrees that can't be put back) names every check there, the gate among them
only when the workspace declares one.

Cleanup never stops a session or ends a process: each blocker names the
command a person runs. An `instance-in-use` one lists each process with its
pid, the program's name and its first argument, never the whole command line or
the environment, since those can hold secrets. Anything shaped like a
credential is removed from the argument, and so is everything after its first
space, `:`, `=`, `,` or `;` (or full-width `：`, `＝`, `，` or `；`, or small
`﹕`, `﹦`, `﹐` or `﹔`), or after a single-letter option such as `-p`, any
Unicode dash (`‑p`, `–p`, `−p`) counting as the dash. Characters that show as
nothing and code points Unicode hasn't assigned are dropped first, and
combining marks at the argument's start both before and after the credential
scrub, so none can hide the dash. An
argument with none of those is shown as it is, so a program started with a
bare secret as its first argument has that secret in the refusal. When niwa
can't read the program's file, the program's name comes from the word the
process was started as, which a process can set to a title holding anything,
so that word is ended at its first space, `:`, `=`, `,` or `;` (or a
full-width or small form of one) before its base name is taken. A process of a session
another blocker names is left out, since ending that session ends it. A
process `niwa cleanup` itself runs under, such as the shell it was typed in, is
listed but left out of the suggested `kill` command: the detail says to leave
the instance's directory there instead. When the walk up from `niwa cleanup`
stops at a process whose parent can't be read, the processes further up are
unknown, so the `kill` command says it may include one the cleanup runs under,
to be checked before ending any.

A refused cleanup of a running session holds the instance's lock through every
check, the unpushed-work scan and its remote calls included. A `niwa stop` run
in that time refuses with `concurrency`; run it again once the cleanup has
answered.

Any of these
refusals removes nothing. Only then does the removal run: the agent's entry
through `claude rm`, then the linked worktrees and the instance directory, then
the session record. A removal step that fails stops
there and refuses with `cleanup-incomplete`, whose `records` says what
happened to each record. Right before `claude rm` runs, niwa lists the session
again and treats a row that is running as a failed `claude rm`, so a session
that came back after the checks keeps its instance and every record. When
`claude rm` fails, the agent entry is `failed` and the instance and the
session record are `not-attempted`: nothing was removed. When the instance's
removal fails after `claude rm` removed the entry, the instance is `failed`
and the session record is kept (`not-attempted`) for a later reap. Under `--discard-unpushed`, the refusal lists the scanned
work only once the instance's removal has started. An agent entry cleanup had
nothing to remove for reports its own outcome, `already-gone` or
`not-applicable`, whichever step failed.

`claude rm` can report success and still leave the session's job directory on
disk. Cleanup looks for it afterwards, for up to three seconds. One that is still
there it removes itself, after listing the sessions again and vetting and judging
the directory again. A directory whose agent entry was gone before cleanup ran is
vetted and judged with the instance and removed the same way. Success means the
directory is gone too. When it can't go, cleanup stops before the instance: the
`detail` names the directory and says why, `job-directory` is `failed`, and the
instance and the session record are `not-attempted`, since they lead to what is
left. Running the same command again finishes it.

`claude rm` keeps a session's entry while the worktree path Claude Code
recorded for the session still exists, and for a dispatched worker that path
is usually a linked worktree at `.niwa/worktrees/<repo>-<id>` inside the
instance. So once every check has passed and `claude rm` is about to run,
cleanup moves each linked worktree it will remove itself aside, in its own
directory, to `<name>.cleanup-aside`, or `<name>.cleanup-aside-2` up to `-99`
when that name is taken; a move never replaces anything already there. Before
the first move it writes a journal of every pair, original and moved-aside
path, to `.niwa/cleanup-aside.json` in the instance. A worktree cleanup leaves
to go with the instance directory isn't moved, and with no agent entry to
remove or no instance directory nothing moves and no journal is written. A
worktree nested inside another one's tree, such as the one Claude Code makes
for a session at `.claude/worktrees/<name>` inside a niwa worktree, gets no
pair of its own: it moves with the worktree holding it. It is scanned for
unpushed work like any other worktree, before anything is removed, and
removed before the worktree holding it.

A named pipe, a socket or a symbolic link the check doesn't accept, under
`tmp/` in the session's job directory, doesn't fail the check when nothing else
there does. Cleanup unlinks each one itself right before `claude rm`, after the
worktrees are moved aside, without opening it or following it, and checks the
directory again until nothing is left to unlink. When one can't be unlinked, or
the check then finds something cleanup doesn't clear, `claude rm` doesn't run
and cleanup refuses with `cleanup-incomplete`. Then, and whenever `claude rm`
keeps the entry, each link goes back as it was. A pipe or a socket doesn't. The
`detail` names what was cleared, what couldn't be, and what was put back.

When `claude rm` keeps the entry, the worktrees stay aside while cleanup tries
once more. It vets the session's job directory again, the same vet as before
the first call, so the directory is the session's own and the one `claude rm`
removes. Then it adds the owner's write bit to each directory there that lacks
it; a worker can leave a read-only Go module cache or a copied plugin cache in
its scratch. The walk opens every directory without following a link, changes
no file, and adds no other bit. When it changed at least one directory,
`claude rm` runs one more time; otherwise it doesn't.

However `claude rm` returns, a time limit or a cancelled run included, every
worktree is put back and the journal removed before anything else happens:

- The entry removed and every worktree back: the removal goes on as above.
- The entry kept and every worktree back: `cleanup-incomplete` with the agent
  entry `failed` and the instance and session record `not-attempted`. The
  `detail` says the worktrees are back in place and whether the retry ran,
  or why it didn't: nothing to make writable, the time limit, or the job
  directory's vet or walk failing, including a walk that found only
  directories their owner can't open, that error scrubbed and cut to 400
  bytes. It names `niwa cleanup <short id>` to run again. Neither Claude
  Code's output nor its error is quoted.
- A worktree that can't be put back: `cleanup-incomplete`, and nothing more
  is removed. The `detail` names each such worktree's moved-aside path and its
  original path (at most eight, with a count of the rest), and the journal
  stays, listing only those. The agent entry is `failed` when `claude rm` kept
  it; when `claude rm` removed it, it is `removed` and the instance `failed`.
- The journal can't be written, or a move fails: `claude rm` doesn't run, the
  worktrees already moved go back, and the refusal is `cleanup-incomplete`
  with every record `not-attempted`.

A later `niwa cleanup` of the same instance, under the instance's lock and
before any check, puts back each worktree a journal lists whose original path
is free, treats one whose original path exists and moved-aside path doesn't as
already back, and removes the journal once every pair is back. A pair whose
two paths both exist or are both gone refuses `cleanup-incomplete` naming
them, with nothing removed. So does a journal niwa won't act on (one that
isn't a regular file, doesn't parse, or names a path outside the instance,
with `..`, or through a symbolic link), named by its own path, and a
directory under `.niwa/worktrees` whose name ends in `.cleanup-aside` or
`.cleanup-aside-<n>` that no journal lists. Each of these refusals has every
record `not-attempted`. The paths a `detail` names are scrubbed and cut to a
bound like every other quoted value.

Each `losses` entry:

| Field | Value |
|---|---|
| `repo` | The repository directory in the instance, or for work in a linked worktree inside the instance that worktree's path there, a branch checked out in one included; absent when its name can't be printed safely, rather than a guess. Each piece of work is listed once, with one exception: a linked worktree niwa can't confirm the scan reads through its repository (for example, its repository is kept or not found, its admin directory doesn't name it back, or one of the git files that link them can't be read safely) is also read as a repository of its own, so the repository's stashes and other repository-wide entries can be listed under the worktree's path as well |
| `kind` | The unpushed-work scan's own word for what it found, one of the words below |
| `detail` | The scan's text about it, when there is any. It quotes names from the repository and from the programs the scan asks: the git branch the work is on, remote and default-branch names, a fork's parent repository, the changed entries in a linked worktree, and for a `scan-error` the scan raised itself the git or GitHub error that stopped it. A `scan-error` for a repository or linked worktree niwa couldn't read at all, or for a linked worktree niwa won't remove on its own, carries a fixed sentence instead, unless the scan already raised a `scan-error` under that worktree's path, including one about the repository as a whole when the worktree was read as a repository of its own, which is then the one listed. An `external-wt` detail names the worktree's path outside the instance |
| `check` | Only on a `held` loss: the name of the removal rule's check that keeps the instance (`hold`, `records`, `repository`, `outside`, or `named files` for a file in a session's job directory that the instance's keep record names) |
| `evidence` | Only on a `held` loss: what that check saw, the text `niwa reap` prints for the same keep after `<check> check: `. For work in a job directory it starts with `session <short id>'s job directory <path>: ` |
| `paths` | Only on a `held` loss: the paths the check names, relative to the instance; `job:` starts a path in the job directory the evidence names. Left out when it names none |

`kind` is one of these words:

| Kind | Meaning |
|---|---|
| `dirty` | Files modified or staged in the working tree |
| `untracked` | Files in the working tree that git doesn't track |
| `unpushed` | A branch that was pushed once, but the remote no longer holds all its commits, and no remote default branch has them |
| `local-only` | A branch whose commits no remote branch holds and no remote default branch contains |
| `unlanded` | A branch whose commits are on a remote branch whose pull request merged or closed, but aren't on the default branch |
| `unverified` | A branch niwa couldn't check: a remote was unreachable, the forge couldn't be asked, or a remote branch has commits this clone lacks |
| `scan-error` | The scan couldn't read a repository, part of one, or a linked worktree, or found a linked worktree niwa won't remove on its own. It doesn't mean work was found; it means niwa can't say none is there, so treat it as at risk |
| `stash` | Stash entries |
| `detached` | A detached HEAD with commits no local branch holds, which fail the same check a branch gets |
| `external-wt` | A linked worktree outside the instance. Its files survive, but the repository's record of it goes with the instance |
| `held` | From `niwa destroy` or `niwa cleanup`: a check of the removal rule that `niwa reap` makes too keeps the instance, for work the scan doesn't read (a local tag, an ignored file the workspace marks unique, a file outside every repository, an edit an index flag hides, a commit of a reviewer's in a pull request's clone, anything in a session's job directory) or for a record or hold marker. `check`, `evidence` and `paths` say which and what. A `niwa.cleanup/v1` document carries it only for work in the session's job directory |

`--discard-unpushed` is a yes for whatever the scan finds at the time of the
call, not only for the losses an earlier refusal listed: work committed
between that refusal and the retry is discarded too, and the document this
call prints is the only document that names it. That's this result, or, when a
removal step fails after the removal of the worktrees and the instance
directory has started, the `cleanup-incomplete` refusal, which then carries
the same `losses`: the work may already be gone even though the cleanup
didn't finish. Show `losses` to whoever asked for the cleanup.

### niwa.workspace.list/v1

| Field | Value |
|---|---|
| `schema` | `niwa.workspace.list/v1` |
| `workspaces` | One row per registry entry, ordered by name, stale entries included |

Each row:

| Field | Value |
|---|---|
| `name` | The registered name |
| `root` | The root path the registry holds for it |
| `state` | A row state (below) |
| `instances` | The number of instances under the root; a single-instance layout counts 1. Left out unless `state` is `ok` |
| `repos` | The number of distinct repositories recorded across the instances at their last apply. Left out unless `state` is `ok` |
| `unreadable_instances` | The instances whose recorded state couldn't be read. They count as instances and add no repositories. Left out unless `state` is `ok` |

The listing reads the registry and the disk only: no network, no token, no
lock. A machine with no global config lists no workspaces and exits 0. A
registry name or root holding a control character can't be printed safely,
and its row is left out. A root that isn't an absolute path is
`not-a-workspace`.

A root registered under two names, or under a path through a symlink, is the
same workspace: it's read once, and each name gets its own row with the same
state and counts. Add the counts up per distinct real path, not per row.

### niwa.session.list/v1

| Field | Value |
|---|---|
| `schema` | `niwa.session.list/v1` |
| `workspaces` | One entry per workspace, roots that resolve to the same real path merged |
| `sessions` | One row per session record, ordered by workspace root and then session id, then one row per review `niwa watch` staged, ordered by handle |

`--session-role pr-reviewer` keeps only the rows whose `session_role` is
`pr-reviewer`, the reviews, and `--session-role none` keeps only the others.
The flag can be given more than once, and then keeps the rows of every role
it names, each row once. `workspaces` is the same with or without it. Any
other word, an empty one, or the flag with a target is a usage error, exit 2:
no rows are printed, and under `--json` the refusal's reason is `usage`. The
text listing and `--json` give the same rows. When no review was ever staged in
any workspace registered on the host, `--session-role pr-reviewer` lists no row
and exits 0.

`niwa sessions` is a plain read in every form: the listing, one session's facts
and `--last-message`, with `--json` or without. It writes no file, starts no
session watcher and stops none. Before most other commands, those that only
report included, niwa checks that the
[session watcher](session-watcher.md#when-the-watcher-runs) is up, and may start
or replace it.

To tell whether the installed niwa has this, look for the words `It starts no
session watcher` in the output of `niwa sessions --help`, where they stand on one
line. Asking for the help starts nothing on any version. An older niwa doesn't
have the words, and makes the check before `niwa sessions` too. A program that
polls `niwa sessions` and wants the watcher kept up runs `niwa observe ensure`.

Each `workspaces` entry:

| Field | Value |
|---|---|
| `root` | The workspace root, resolved to its real path |
| `names` | Every registry name bound to that root |
| `state` | A row state (below) |

Each `sessions` row:

| Field | Value |
|---|---|
| `session` | The session object |
| `exists` | Whether the session exists: `yes`, `no` or `unknown` |
| `has_instance` | Whether the instance is still on disk. A session whose instance is gone is still listed, since resume can bring it back |
| `created` | When niwa made or remade the session record, RFC 3339 |
| `dispatch_role` | The role the session was dispatched in: `director`, `manager`, `worker` or `none`. Always present |
| `session_role` | The work the session does: `pr-reviewer` or `none`. Always present |
| `throwaway` | Whether the session was dispatched under a name that begins with `throwaway_dont_approve_`, so it exists only for a test: `true` or `false`. Always present |
| `mode` | On a row for a session `niwa dispatch` started: the same object as `mode` in [niwa.session.facts/v1](#niwasessionfactsv1). On a review row: the mode its staged record holds |
| `activity` | Only on a row for a session `niwa dispatch` started: the same object as `activity` in niwa.session.facts/v1 |
| `wake` | Only on a row for a session `niwa dispatch` started that has a wake record: `state`, and when the record can be read `wait_id`, `since` (RFC 3339) and `reason` when it holds one |
| `review` | Only on a row whose `session_role` is `pr-reviewer`: the review object (below) |

The review object:

| Field | Value |
|---|---|
| `request` | The pull request as `owner/repo#number`; empty when the record's owner, repository or number doesn't have GitHub's shape |
| `url` | `https://github.com/<owner>/<repo>/pull/<number>`, built from the request, never copied from a stored URL; empty when `request` is |
| `title` | The pull request's title as the watch pass last read it, with escape sequences, control characters, bidirectional marks and zero-width characters removed and cut to 1024 bytes; empty for a review staged before titles were kept, until its next continuation |
| `handle` | The staged review's handle |
| `state` | `halted` when its continuation is halted, `stale` when the pull request's head has moved past the commit the draft covers, `fresh` otherwise |
| `drafted_commit` | The commit the review's draft covers |
| `head_commit` | The pull request's head as the watch pass last read it |
| `has_draft` | Whether the draft file is a regular file over zero bytes; a link is no draft. `false` when the draft can't be read |
| `draft_unreadable` | Only when it is `true`: the draft file is there but can't be read, so `has_draft` is `false`. `niwa watch draft` refuses such a review with `draft-unreadable` |
| `need` | What the review needs from a person: `open` when the watch pass raised a need for its finished draft and koto last listed it open, `unavailable` when niwa can't say, `none` otherwise |
| `need_reason` | Only with `unavailable`: `koto-version` when the review's session can't raise a need through the installed koto (older than 0.56.0, or none), `no-session-id` when the review has no session id to raise one with, `anchor-foreign` when the review's koto anchor was opened with another observed key, `invalid-record` when the record's need fields aren't ones niwa writes, `too-many-needs` when koto holds as many open needs for the person as it allows, `raise-failed`, `withdraw-failed`, `wait-failed` or `clear-failed` when the pass's last raise, withdrawal of a replaced need, recording of the wait or clearing of the wait failed, `unknown` when the record names a reason this niwa doesn't know |
| `note` | Only when there is one: a person answered one of the review's needs and the review hasn't been told; the note says whether a wake will still carry the answer and how to pass it on sooner with a follow-up |

Rows come from session records. A launch record joined to one, by session id
and then by dispatch id, only fills in identity the session record lacks, and
only when the launch store passes its owner and mode check; a launch record
with no session record is no row. A field holding a control character, a
bidirectional override or invalid UTF-8, or failing its format check, is left
out and the rest of the row is kept.

`exists` is read the way `niwa reap` reads it. `unknown` means niwa couldn't
tell: for Claude Code, a jobs directory that's missing or can't be read, or a
job entry that can't be read, is `unknown`, never `no`. A workspace whose
session records can't be read is listed with the state `sessions-unreadable`,
a warning goes to standard error, and the other workspaces are still listed
with exit code 0.

A review row comes from the staged record under `.niwa/watch/` that only the
watch pass writes, never from a session record: a session record with
origin `watch`, one with no origin that names a review's session id, or, for
a review staged with no session id, one that names the review's instance, is
no row of its own, so a review lists once. Its `dispatch_role` is `none` and its `exists` is
read from its session id, `unknown` when it has none. The watch pass, not the
listing, writes `head_commit`, `drafted_commit` and `need`; the listing reads
the record and looks at the draft file without following a link, and makes no
koto call and no network call. A record written before these fields existed
lists with its dispatched head as both commits, mode `auto` set by
`not-recorded`, and need `none`. The text listing shows a review's request and
title in NAME.

`mode` and `activity` are read exactly as `niwa sessions <target>` reads
them, so for a dispatched session the row and the facts document agree. Every
other row has neither member, except that a review row has its `mode`. A state file
that can't be read makes that row's `mode` unreadable, and can make its last
activity and its unattributed turn unknown too (see **Claiming** in [the
session-state file](#the-session-state-file)). The listing takes no lock. The
text listing shows them in MODE and
ACTIVE columns only when some row has them: MODE is the mode, `interactive
(not recorded)` when dispatch recorded none, or `unreadable`; ACTIVE is the
RFC 3339 time, `none` or `unknown`; a row without them shows a dash. Neither
column prints a reason.

`wake` is the session's record under `~/.niwa/wake/sessions/`, which `niwa
wake run` writes when it gives the session a turn for a koto wait. Its
`state` is `held` while a due wake waits for the host's switch (its `reason`
is `switch-off`), `claimed` while a wake is in progress, `delivered` once the
session took the turn, `sent-unconfirmed` when a wake ran and niwa couldn't
confirm it was taken, `spent` for a claim whose outcome was lost (its
`reason` is `outcome-lost`), or `unknown` when the record can't be read, and
then the object has no other member. `wait_id` is the koto wait the record
names: a wait whose record shows `claimed`, `delivered`, `sent-unconfirmed`
or `spent` is never woken again, and a `held` one is woken once the switch
is on. A row without a record has no `wake` member. The read takes no lock.

The session object's `current_name` is read from the same job entry as
`exists`, so a session whose `exists` is `no` or `unknown` because its entry
is gone or can't be read has no `current_name`. The text listing shows it in a
CURRENT NAME column after NAME, only when some session's current name differs
from its `session_name`; a row whose name hasn't changed, or that has no
`current_name`, shows a dash there.

`dispatch_role` is the role `niwa dispatch --dispatch-role` was given, read
from the session record dispatch wrote: `director`, `manager` or `worker`.
`none` means the session was dispatched without the flag, the SessionStart
hook gave it an instance rather than `niwa dispatch`, its session record was
written before niwa recorded roles, or the record holds a value that isn't
one of the three. A review row's `dispatch_role` is `none` too; its
`session_role` is what says it's a review. The role is never guessed from
the session's name, its `current_name` or the sessions it dispatched, and
nothing changes it after launch: a rename leaves it as it is, and `niwa
resume` keeps the one in the launch record.

`throwaway` is read from the name `niwa dispatch` recorded, in the instance's
name, so it holds for an agent that takes no display name too. A name given
by hand with that beginning counts as well, and a later rename doesn't change
it. It is `false` on a review row and on a row for a session `niwa dispatch`
didn't start. The text listing doesn't show it, and no removal reads it: a
throwaway session is kept or removed as any other.

The text listing has a ROLE column after SESSION. It reads `pr-reviewer` on a
review row and the row's `dispatch_role` on every other row, with a dash for
`none`.

### niwa.workspace.check/v1

| Field | Value |
|---|---|
| `schema` | `niwa.workspace.check/v1` |
| `folder` | The folder as you gave it |
| `root` | The workspace root, which is the folder itself on success, resolved to its real path |
| `names` | The registry names bound to the root, an empty list when none is; left out when the global config can't be read, with a warning saying why |
| `warnings` | Configuration warnings as the parser gives them, one string each, which can quote keys from the file; an empty list when there are none |

The check refuses at the first of these that applies, so a folder with two
problems always gets the same word:

1. `folder-missing`: the folder doesn't exist or isn't a directory.
2. `mid-refresh`: the folder, or the workspace that holds it, was left
   partway through a configuration refresh.
3. `not-workspace-root` when the folder is inside a workspace (the refusal's
   `root` names that workspace's root), or `not-in-workspace` when it isn't.
4. `config-unreadable`: the configuration file can't be read.
5. `config-syntax`: the file isn't valid TOML.
6. `config-invalid`: the file is valid TOML but fails niwa's checks, or it is
   [too large or nested too deeply](library.md#errors-and-warnings) for niwa to
   read. niwa checks those limits before the syntax, so a file past one can get
   this word without being valid TOML.

The check itself writes nothing, takes no lock and repairs nothing. It reads the
configuration and validates it in memory, so it resolves no secret reference and
makes no network call. Before it runs, niwa checks that the session watcher is
up, and may start or replace it.

### niwa.create.progress/v1

One progress line. `event` says which other fields it carries; a field an
event doesn't carry is left out.

| Field | Value |
|---|---|
| `schema` | `niwa.create.progress/v1` |
| `event` | `step-started`, `step-finished`, `repos`, `repo-started` or `repo-finished` |
| `step` | The step word (see [Steps](#steps)), on step events; `clone` on the repository events |
| `result` | On `step-finished`: `ok` or `failed` |
| `repos` | On `repos`: the names of every repository the run clones, in the order given |
| `repo` | On `repo-started` and `repo-finished`: the repository's name |
| `outcome` | On `repo-finished`: `cloned` or `failed` (see [Outcomes](#outcomes)) |
| `reason` | With outcome `failed`: a clone reason word (see [Clone reasons](#clone-reasons)) |
| `detail` | Optional, with outcome `failed`: one line of display text, not part of the contract |

A repository's `repo-started` line is written when niwa starts fetching it.
For a new clone that borrows history from the workspace's host mirror
(see [reference clones](reference-clones.md)), that is when the mirror is
checked or first filled, which is where most of the download happens, not
when the clone into the instance begins. So `repo-started` lines can come
well before their `repo-finished` lines, and the lines between them say
which repositories are still downloading.

A repository's `repo-finished` line is written when its own clone ends,
whether or not the other repositories' clones have. Each repository's clone
starts as soon as its own mirror is ready, so a small repository, or one
that fails at once, is reported while a larger one is still downloading, and
`repo-finished` lines come in the order the clones end, not the order of
`repos`.

A make run that clones two repositories prints:

```
{"schema":"niwa.create.progress/v1","event":"step-started","step":"config"}
{"schema":"niwa.create.progress/v1","event":"step-finished","step":"config","result":"ok"}
{"schema":"niwa.create.progress/v1","event":"step-started","step":"register"}
{"schema":"niwa.create.progress/v1","event":"step-finished","step":"register","result":"ok"}
{"schema":"niwa.create.progress/v1","event":"step-started","step":"clone"}
{"schema":"niwa.create.progress/v1","event":"repos","step":"clone","repos":["api","web"]}
{"schema":"niwa.create.progress/v1","event":"repo-started","step":"clone","repo":"api"}
{"schema":"niwa.create.progress/v1","event":"repo-started","step":"clone","repo":"web"}
{"schema":"niwa.create.progress/v1","event":"repo-finished","step":"clone","repo":"web","outcome":"cloned"}
{"schema":"niwa.create.progress/v1","event":"repo-finished","step":"clone","repo":"api","outcome":"cloned"}
{"schema":"niwa.create.progress/v1","event":"step-finished","step":"clone","result":"ok"}
{"schema":"niwa.create.progress/v1","event":"step-started","step":"content"}
{"schema":"niwa.create.progress/v1","event":"step-finished","step":"content","result":"ok"}
{"schema":"niwa.workspace.make/v1","workspace":"acme","workspace_root":"/home/u/acme","instance_name":"acme","instance_path":"/home/u/acme/acme","repos":[{"name":"api","group":"repos","outcome":"cloned"},{"name":"web","group":"repos","outcome":"cloned"}]}
```

### niwa.workspace.make/v1

The last line of `niwa workspace make --json` when the workspace was made.

| Field | Value |
|---|---|
| `schema` | `niwa.workspace.make/v1` |
| `workspace` | The workspace name |
| `workspace_root` | The workspace root, resolved to its real path |
| `instance_name` | The instance's name, which is the workspace name |
| `instance_path` | The instance directory |
| `repos` | One entry per repository, in the order given: `name`, `group` and `outcome`, plus `reason` and `detail` for a repository whose outcome is `failed` |

The run writes `.niwa/workspace.toml` in the folder from the repository list,
with `setup_dir = ""` on every repository so no repository's setup scripts run.
Delete that line for a repository you trust to run them. The workspace is
registered under its name, so `niwa list` and `niwa create <name>` find it.

A repository that fails to clone doesn't stop the run. The other clones
finish, content is installed for the repositories that cloned, and the
instance is kept with the failed repository recorded as not cloned in its
`.niwa/instance.json`. Its `repo-finished` line and its entry in `repos` say
`failed` with a clone reason word (see [Clone reasons](#clone-reasons)), the
clone step still finishes `ok`, and the run exits 7 after printing the result.
That holds when every clone fails too: the configuration, the registry entry
and the instance all stay. The kept instance is an ordinary one: `niwa list`
lists it, `niwa destroy <name>` removes it and `niwa reap` leaves it alone.
Without `--json`, standard error gets a `could not clone` line for each failed
repository and a last line naming them with their reasons.

Any other failure still ends the run in the `failed` refusal with exit 1, a
failed clone in the same run or not, and the run takes back everything it
made.

The run is unattended: git never prompts and reads nothing from the terminal,
including for the `git ls-remote` calls a declared GitHub marketplace makes.
Credential helpers still answer. The user's own ssh choices,
`GIT_SSH_COMMAND`, `GIT_SSH` and `core.sshCommand`, are left as they are; only
when none is set does niwa run ssh in batch mode.

### niwa.workspace.retry/v1

The last line of `niwa workspace retry --json` when the retry ran.

| Field | Value |
|---|---|
| `schema` | `niwa.workspace.retry/v1` |
| `workspace_root` | The workspace root, resolved to its real path |
| `instance_name` | The instance's name |
| `instance_path` | The instance directory |
| `repo` | The repository retried |
| `repos` | Every repository in the instance, in the configuration's order, in the same entry shape as `niwa.workspace.make/v1`; a repository this retry didn't clone and that still isn't cloned is `not-tried` |

`niwa workspace retry <instance> <repo>` clones one repository into an
instance that records it as not cloned, the state `niwa workspace make` leaves
a repository in when its clone fails. `<instance>` is the instance's name and
`<repo>` a repository the workspace configuration lists with a URL and a
group. The workspace is the one `--workspace` names, by root path or registry
name, or without the flag the one the working directory is in.

The retry finds the instance, takes its lock, and checks, in this order,
that its `.niwa/instance.json` can still be read, that the
configuration lists the repository, that the repository's entry is one
`niwa workspace make` would have written, that neither its group directory
nor its directory is a symlink, that the repository isn't already cloned,
and that its directory is missing or an empty directory. The entry check
refuses a hand-edited URL make would refuse, with `url-invalid` or
`url-credentials`, and a name or group that breaks the name grammar, with
`repo-name-invalid` or `group-name-invalid`; the refusal never quotes the
URL. Each failed check is a refusal (`instance-unknown`, `instance-locked`,
`repo-unknown`, one of the four entry words, `repo-cloned`,
`repo-path-occupied` or `github-api-url-invalid`, listed with the reason words
below), and nothing is
changed. It clones only that repository and runs the content steps
for it alone: no git command runs in another repository's directory, and
every other repository's entry in `.niwa/instance.json` and every file an
earlier run recorded outside the retried repository stay as they were. It
doesn't refresh the configuration snapshot.

A clone that fails again isn't a refusal: the repository stays recorded not
cloned, its `repo-finished` line and its entry in `repos` say `failed` with a
clone reason word, and the run exits 7 after printing the result. When the
directory was there before the retry, empty, it is still there afterwards,
emptied of what the failed attempt left and of any file added to it before that
was cleared. A file added between attempts, once the last one has been cleared, is
kept, and the repository fails because of it. The run also exits 7, with the
retried repository cloned, when another repository is still `not-tried`.

A step that fails after the clone, a content step for instance, ends the run
with the `failed` refusal and exit 1, after the `step-finished` line with
`result` `failed` for that step. Before it refuses, the retry takes back what
niwa itself wrote. Outside the repository directories, each file, link or
folder niwa's own steps changed goes back to what it was just before, as long as
it is still what niwa left. The retried repository's directory is removed when
the run made it and emptied when it was there before, with any file someone
added to it while the retry ran, so add none until it has finished. A group
directory the run made goes once nothing is in it, and `.niwa/instance.json` is
left as it was, so the repository is still recorded not cloned. The other
repositories' directories aren't touched.

Anything else that changed outside the repository directories during the run
stays as it is: a file someone added, edited or deleted, one niwa wrote that
was edited afterwards, and any file a setup script wrote there, since niwa can't
tell a script's files from anyone else's. Standard error names those paths after
the failure, each with `added`, `changed`, `removed` or `can't be read`: the
first twenty, then how many more. An added folder is named once, without what
is in it. The JSON refusal doesn't list them. Look through them before the next
try, since niwa won't remove them. If a file niwa writes is a link that leads out
of the instance or into a repository, what the retry wrote through it is neither
taken back nor named.

Two failures take nothing back. When only niwa's own plugin
or its launch plugin list can't be delivered, the repository is recorded cloned
and everything stays, and the run still refuses with `failed`. When only
`.niwa/instance.json` can't be saved, the clone and the files stay too, but the
repository is still recorded not cloned: move or remove its directory before
the next try.

A retry whose instance holds more than 64 MiB outside the repository directories
refuses with `failed` before it changes anything.

The retry runs unattended as make does, writes no Claude Code trust entry
and approves no MCP server, for the retried repository or any other, and
carries the trust an earlier run recorded unchanged. Without `--json`,
standard error gets the progress, a `could not clone` line for a failure,
and a last line naming each repository still not cloned; standard output
stays empty.

### niwa.verdicts/v1

| Field | Value |
|---|---|
| `schema` | `niwa.verdicts/v1` |
| `judgment` | The families of checks every unit was judged with, in this order: `scan`, `hand`, `gate`, `session`, `liveness`. A reader that needs all five checks the list is whole; one that doesn't ignores it |
| `units` | One object per instance the preview judged, each with the fields below |
| `lookups_stopped` | Present only when the run stopped asking GitHub about pull requests with branches still to look up. `reason` is a word from [Lookup stop reasons](#lookup-stop-reasons); `not_checked` is an array of the names of the instances with a branch it didn't look up. A name there is no verdict: each instance's verdict is the one in `units`, normally `keep` with a `forge` check answered `could-not-check`. Don't rely on that `forge` check being there. When a recorded release covers the branch, or another branch on the remote holds its commits and GitHub had already answered for that one, the missing lookup keeps nothing: the unit has no `forge` check for it and can be `reap`. When the instance's own time ran out, the unit is `keep` with `reached` `false`, `out_of_time` says what ran out, and `checks` is empty. When the commits are checked out without a branch, the unit is `keep` with a `scan` check answered `held` whose item has the kind `detached`. When niwa can't safely count a branch's commits, it is `keep` with a `scan` check answered `could-not-check` whose item has the kind `scan-error` |

Each unit:

| Field | Value |
|---|---|
| `instance` | The instance's directory name |
| `verdict` | `keep` or `reap`. A unit the preview didn't reach is `keep`, since nothing removes it |
| `reached` | `false` for a unit whose time ran out before its judgment finished: each instance gets 30 seconds of its own. A unit whose instance lock another command held is reached: it carries a `lock` check that couldn't run |
| `out_of_time` | Left out for a reached unit. For a unit whose time ran out, what ran out of time: a check's name (`gate`, `scan`, or one of the rule's checks such as `repository`), `session facts` when the read of its sessions before the checks ran out, `after checks` when the time ran out after every check finished, or `pass` when the pass's own deadline ended before the unit's turn. Left out for a unit with `gone` |
| `gone` | `true` for a unit whose instance was removed after the pass listed it, before its turn: there was nothing left to judge. Left out otherwise |
| `removal_answer` | `removed` for a unit the rule lets go, `held` when a check found something, `could-not-check` when every keep is a check that couldn't run. The same word `niwa list --json` prints for the instance. A unit that mixes both is `held`. A unit the preview didn't reach, or one the deadline cut short, is `could-not-check`: it is never answered removable |
| `checks` | Every check that keeps the unit, in rule order, each an object with the fields below. Empty for a unit the rule lets go |
| `paths` | The class of every path in the unit, directories whose entries share a class collapsed into one entry: `path`, `class`, and `notice`, empty when there is none. No path is listed when the removal rule wasn't asked: for a lone `lock` check, or a `hold` check for a registered hold or an open session (below) |
| `released` | For a reached unit, every item a release let go, in the released shape (see [niwa.cleanup/v1](#niwacleanupv1)). Left out when there is none |
| `trim` | The idle build trees an acting pass would trim from a unit that stays, each relative to the instance and ending in `/`, in path order. Empty when there is none, and always empty for a unit the rule lets go or didn't reach |
| `trim_kept` | The build trees of a unit that stays that the trim would leave, each `tree` and `reason` (human text, such as a process using it, a write within `trim_after`, or a repository inside it with its path). Never `null` |
| `over` | What the preview found of the unit's over question, an object with the fields below. `null` for a unit the question doesn't apply to: one whose session is gone, one with no session mapping, one reap would never remove, one kept by a `hold` check for a registered hold or an open session (below), and one the preview didn't reach. It and the over object's `mark` are the two fields this page's rule against `null` doesn't cover |

The verdict a unit's `verdict` and `checks` give is the one its over answer
leads to. A unit the command answered `over` is judged as if it carried the
mark in `over.mark`, the way the next reap would judge it, and every check
that would still keep it is listed. Any other answer, or none, is judged
without a mark, so a stopped unit stays kept by its liveness. A marked unit
is judged on its mark.

Each over object:

| Field | Value |
|---|---|
| `state` | One of the over states below |
| `answer` | For `asked`, the command's answer: `over`, `not_over` or `unknown`, the values of the `answer` in `niwa list --json`'s unit object. `no_command` for `no-command`. Left out for the other states |
| `exit` | The over command's exit status; left out when it had none (it was killed, timed out or couldn't start) or wasn't asked |
| `reason` | The last non-empty line of the over command's standard output, scrubbed. Show it to a person; never parse it |
| `note` | niwa's word on an `unknown` answer (a timeout, a signal, a start failure), why an `over` answer wrote no mark, why a unit wasn't asked, or what keeps a working unit live |
| `mark` | For an `over` answer, the mark the next reap would write; for `marked`, the unit's own mark; `null` otherwise. Its fields are the ones niwa writes into `.niwa/retired.json`: `schema` (`niwa.retire/v1`), `instance_name`, `instance_created`, `marked_at`, `marked_by` (`niwa` and `writer`) and `basis` (`sessions`, and `branches`, each `repo`, `name` and `head`) |

The preview asks the over command, under the unit's instance lock and with
the environment and timeout a reap gives it, once for each stopped unit with
no valid mark that a reap would ask. It writes no mark, and a mark the
command writes during the call is removed before the preview goes on.

Each check:

| Field | Value |
|---|---|
| `check` | The check that keeps the unit: `liveness`, `hold` (a hold on the unit, or a session of it that another program has open or niwa can't tell about, a damaged session record that may name the instance included; the `evidence` for a session begins `open-elsewhere: ` or `open-elsewhere-unknown: `), `records`, `repository`, `outside`, `named files`, or one of the five the removal question adds: `gate` (the workspace's before_remove command refused, or never answered: it timed out, was ended by a signal, couldn't be found or run, wasn't started because a secret it lists has no value, or ran out of the pass's time), `session` (a running Claude Code session of the instance, one Claude Code still lists that has no session record, or a session listing that couldn't be read), `forge` (a branch whose pull request merged or closed without its commits landing, or whose result couldn't be verified), `scan` (any other finding of the instance scan or of a linked worktree) and `lock` (another command or program holds the instance's lock) |
| `answer` | `held` for a check that found something, `could-not-check` for one that couldn't run. The unit's `removal_answer` combines them: `held` when any check is `held` |
| `paths` | The paths it names, relative to the instance; `job:` starts a path in the unit's job directory |
| `items` | For a `scan` or `forge` check, what it found, one object each, built from the scan's own findings and never from `evidence`. `items` is the per-finding record and `paths` only the check's repository list, so act on `items`: `repo` (the repository or linked worktree directory in the instance, the same value as in `paths`), `kind` (one of the item kinds below) and `branch` (left out when the finding has none). Left out of every other check |
| `sessions` | For a `session` check that found a running session, the ids of the holding sessions, each a valid session id, so a caller can run `niwa stop <id>`. A session whose id isn't a valid session id is left out of `sessions` (its `evidence` still names it), and so is every session of a check that couldn't list them. Left out when none remains |
| `evidence` | What it saw, as human text. Show it to a person; never parse it |
| `review` | When a person should look at the keep again (RFC 3339, UTC). Only a hold check from a session's facts or from the keep record can have one; left out when the keep has no date |
| `due` | For a hold check from a session's facts: `true` once `review` has passed, or when the keep has no date niwa can trust. For the keep record's hold: `true` once `review` has passed, `false` when the record has no review day. `false` otherwise, and always `false` on every other check, liveness and the repository checks included. A due keep still keeps |

A `hold` check comes from the dispatch-retain marker, from the unit's keep
record (`.niwa/keep.json`, see the ephemeral session instances guide), or from a session mapped
to the unit. A session whose mode is `interactive`, set by dispatch, a person
or an agent, keeps the unit; its `evidence` names the session id and says
"mode interactive, set by" who, and `review` is 14 days after the mode was
set. A mode niwa didn't record (`not-recorded`) never keeps. A unit kept for
two sessions carries one `hold` check for each, ordered by session id.

It also comes from a hold a program registered, and from a session
[another program has open](held-sessions.md) or niwa can't tell about. Such a
check comes alone and with empty `paths`, since niwa then asks neither the
removal rule nor any other check.

The preview answers the same question `niwa destroy` (unforced) and `niwa
cleanup` answer, with the same checks: the before_remove command (asked once
for each unit, within the pass's remaining time), the running-session listing,
the linked-worktree scan, the instance scan with its forge findings, then the
rule's checks. A unit's `checks` list them in the order the preview gathers
them, which is not the order it runs the stages in: the rule's checks first,
in the rule's own order (`liveness` first), then `gate`, `session`, the `scan`
and `forge` items (each repository's, before the linked worktrees'), and for an
instance another command or program holds the lock of, a lone `lock` check. The preview
adds liveness, which destroy doesn't read, so a unit the rule reads as having a
live session or an unreadable one is held by `liveness` where an unforced
destroy has no such check. An instance no session is mapped to, or one a
non-ephemeral mapping names, isn't held for that alone. A damaged session record
that may name the instance is `could-not-check` under `hold`, whatever other
records name it, and an unforced destroy refuses it too. In every other case the preview judges it as
destroy does, by the session listing, the process tree and the other checks.
Two differences from destroy are deliberate: a process whose working directory
is inside the instance keeps it, and the preview asks who has the session open,
which destroy doesn't.

It reads the instance's lock and never takes it: an instance another command or
program holds is a `lock` check, `could-not-check`, "the instance is being
changed", and the preview reads nothing else in it. The one exception is a
workspace that configures `[session.over]`, whose command is asked under the
lock as a reap asks it; there the preview tries the lock once, and an instance
it can't take is reached the same way, with a `lock` check. The preview
writes nothing itself, but it runs the workspace's `[session.before_remove]`
command and its `[session.over]` command, so it is read-only only as far as
those commands are.

Exit codes of `niwa reap --verdict-only`: `0` whenever a document is printed,
whatever its verdicts say (a keep is an answer, not a failure); `3` when no
document could be produced (removal settings it can't read, instances or the
working directory it can't read, or a named instance the pass found no unit
for), with the reason on standard error and nothing on standard output; `1` for a usage
error, as for every niwa command. An instance name that isn't in the workspace
is a usage error (exit 1).

### The unit object in niwa list --json

`niwa list --json` prints an array of instance records, not a document with a
`schema`, and keeps its fields; it follows the versioning rules above all the
same. An instance a removal pass has reached carries a `unit` object read from
the unit record the pass left in the instance (`.niwa/unit.json`). An instance
with no record has no `unit` key. A record niwa didn't write, or one it can't
read, is never read as a state: the object then holds only `unreadable`,
`not_reached` (`true`), `retired` (`false`) and an empty `kept_by`.

Every string in it came from the unit or a command and was scrubbed. Show it
to a person; never parse it. A field niwa doesn't know is left out.

| Field | Value |
|---|---|
| `state` | One of the unit states below |
| `removal_answer` | `removed`, `held` or `could-not-check`, by the same rule as in `niwa.verdicts/v1`. Left out when the record holds no verdict |
| `unreadable` | Why the record doesn't count. Only on an unreadable record |
| `reached_at` | When a pass last reached the unit (RFC 3339, UTC) |
| `not_reached` | `true` when the last pass didn't reach the unit, or was cut short in it |
| `stopped_since` | When the unit's session was last active, from its transcript and job entry |
| `stopped_seconds` | Seconds since `stopped_since`, worked out when the listing is read |
| `size_bytes` | The unit's size on disk, in bytes, as the last pass measured it |
| `size_measured_at` | When it was measured |
| `answer` | The over command's last answer: `over`, `not_over`, `unknown`, or `no_command` when the workspace has no `[session.over]` command |
| `exit` | The over command's exit status; left out when it had none |
| `reason` | The over command's own reason line |
| `note` | niwa's note on an unknown answer, or why an over answer wrote no mark |
| `asked_at` | When the over command was last asked |
| `skipped` | Why the last pass didn't ask the over question |
| `retired` | `true` when a valid mark retires the unit |
| `mark_voided` | Why the unit's mark was voided |
| `mark_note` | Why a mark in the unit doesn't count |
| `verdict` | The removal rule's last verdict, `keep` or `reap`; left out when the rule didn't judge the unit |
| `kept_by` | Every check that kept the unit, in rule order, each with the fields of a `niwa.verdicts/v1` check: `check`, `paths`, `evidence`, `review` and `due`. `due` is worked out when the listing is read. Never `null` |
| `kept_reason` | An acting step's refusal after the rule let the unit go. Its class decides `removal_answer`: `could-not-check` for a before_remove command that never answered, `held` for any other refusal and for a record written before the class was stored |
| `disagreement` | A refusal recorded against a valid mark: `step`, `message` and `at` |
| `held` | Left out unless the unit's keep record (`.niwa/keep.json`) held it at the last pass. Otherwise `owner` and `reason`, the record's own text, scrubbed again on read; `review_due`, the record's review day (`YYYY-MM-DD`), left out when the record has none; and `due`, `true` once that day has started (UTC), worked out when the listing is read. A due hold still keeps |

The pass writes the record only when it acts, never on `--verdict-only`, and
only under the instance's lock. A unit it removes has no record left. A unit
the pass never started keeps its earlier record with `not_reached` set and
`reached_at` unchanged, so the next pass takes it first: each pass takes the
units no pass has reached first, then the ones reached longest ago.

### niwa.retire/v1

| Field | Value |
|---|---|
| `schema` | `niwa.retire/v1` |
| `session` | The session whose instance was retired |
| `removed` | `true` when the instance was removed. `false` when something kept it; the mark stays and the next `niwa reap` carries on from it |
| `kept_by` | Every check that kept the unit, in rule order, each with the fields of a `niwa.verdicts/v1` check: `check`, `paths`, `evidence`, `review` and `due`. Empty when the unit was removed or a step after the rule kept it. Never `null` |
| `kept_reason` | Why the unit was kept when no check kept it: an acting step's refusal, or that the removal didn't reach it. Left out otherwise |
| `disagreement` | A step after the rule that refused the removal on the mark: `step`, `message` and `at`. Left out when there was none |
| `attribution` | Who marked the unit, from the mark retire wrote (see [Attribution](#attribution)). Left out when the mark carries none |
| `released` | When the instance was removed, every item a release let go, in the released shape (see [niwa.cleanup/v1](#niwacleanupv1)). Left out when there is none |
| `on_reap` | When something kept the instance and the workspace declares an on-reap command, the run retire made for each session mapped to it: `session_id`, `succeeded` (`true` when the command ran and exited 0) and `reason`, why it didn't succeed or wasn't run, left out when it succeeded. Left out when the instance was removed or no command is declared |

A kept unit is a success, exit 0: retire did what it does, which is write the
mark and try. So is an on-reap run that didn't succeed: `succeeded` is `false`
and the text output carries a warning line for it. The strings in `kept_by`, `kept_reason` and `disagreement` came
from the unit or a command and were scrubbed; show them to a person and never
parse them.

Before it writes anything, retire refuses from a reap's on-reap command, with
`NIWA_REAP_KEY` set (`inside-instance`). It refuses an instance no dispatched
session is mapped to (`not-dispatched`). It places its caller: a person may
retire any dispatched session's instance, and an agent niwa identifies by its
caller key may retire the sessions in its own dispatch subtree. Another
identified agent's target refuses with `session-context`, an agent niwa can't
identify by a caller key (it has none, or the key matches no dispatched
session) with `unbound-session`, and a caller niwa can't place with
`caller-unplaced`. It refuses an instance that is gone (`instance-gone`). It
then takes the instance's lock without waiting: a lock another command or
program holds refuses with `concurrency` and writes no mark. Under the lock it
refuses when its working directory, or the working directory of a process it runs
under, is inside the instance it would remove (`inside-instance`), and with
`state-unknown` when niwa can't tell: the workspace's instances or the process
listing can't be read, a process it runs under is missing from the listing or
has no working directory there and isn't one withheld from this user, or the
process tree is deeper than 64 levels. An agent's own instance is no reason to
refuse when it isn't the target. A session that is working refuses with
`session-running`, whose `detail` names the `niwa stop` command to run, and a
liveness niwa can't read refuses with `state-unknown`.
When the over command's last answer for the unit was not over, retire refuses
with `not-over` unless `--override-not-over` was given. Only a person may
override: an agent refuses with `session-context` before any code is asked
for, even with a terminal. For a person, retire asks
the person at the controlling terminal to type a code; no flag gives that
answer. No terminal refuses with `no-terminal`, and a code that doesn't match
with `not-confirmed`. None of these refusals writes a mark.

### niwa.instance.statepath/v1

| Field | Value |
|---|---|
| `schema` | `niwa.instance.statepath/v1` |
| `session_id` | The calling session's own id, from `CLAUDE_CODE_SESSION_ID` |
| `path` | The absolute path of the session-state file the calling session should read |
| `resumed_from` | Present when `path` is the file of the session `NIWA_RESUMED_FROM` names rather than the caller's own |
| `exists` | `true` when niwa found an entry at `path`. `false` when there was none, or when niwa couldn't check, as for a directory it can't search |

`niwa instance state-path` prints the session-state file a program inside a
session should read, following the reader order and the key check in [the
session-state file](#the-session-state-file). Without `--json` it prints the
path alone on one line. The workspace is the one the working directory is in.
`exists: false` means niwa found no file at `path`. The session may have none
yet, the file may have been removed or moved, or niwa couldn't look. Open
`path` to learn whether it's there: a file that isn't there reads as the mode the session
was dispatched with and an empty ledger, and any other error means the mode and
the ledger can't be read. When `NIWA_RESUMED_FROM` is
set but not followed for a reason other than the caller's own file existing,
one line on standard error says why; the answer is then the caller's own file.

It only reads: it takes no lock, and it checks only that an entry is at the
path, so the file's own checks are still the reader's to make. A working
directory outside any workspace refuses with `not-in-workspace`, and a
`CLAUDE_CODE_SESSION_ID` that is unset or isn't a session id with
`unbound-session`. The caller's own id needs no session mapping, since a
session resumed under a new id has none until `niwa resume` re-keys it. An
argument or a flag error gives `usage`.

### niwa.watch.schedule.status/v1

| Field | Value |
|---|---|
| `schema` | `niwa.watch.schedule.status/v1` |
| `schedules` | One row per install record found: inside a workspace, that workspace's; with an id, that schedule's; outside any workspace, every one under `~/.niwa/w-*/`, ordered by key |
| `orphans` | The niwa-named units (`niwa-watch-<id>` systemd units, `dev.niwa.watch.<id>.plist` launchd agents, `# niwa watch schedule <id>` crontab blocks) with no install record, each `id`, `driver` and `path` (`crontab` for a block) |
| `unreadable` | The install records that couldn't be read, each `key` (the `w-<hex>` directory) and `error` |
| `pause` | Inside a workspace whose staging is paused, the pause: `paused` (`true`), `since` (RFC 3339 in UTC) and `waiting` (how many requests paused passes would have staged or continued). When the pause file can't be read, `error` says why and `since` is left out. Left out when the workspace isn't paused, and outside a workspace |
| `last_pass` | Inside a workspace, its last pass's outcome record, schedule installed or not, with the same fields as a row's `last_pass` below. Left out before the first pass, and outside a workspace |

Each list is present, and empty when there is nothing in it.

Each row of `schedules`:

| Field | Value |
|---|---|
| `id` | The schedule id, at most 49 characters of `a-z`, `0-9` and `-` |
| `root` | The workspace root the record names |
| `registry_name` | The registry name it was installed under; left out when it had none |
| `driver` | `launchd`, `systemd` or `cron` |
| `interval_seconds` | The time between passes |
| `niwa_path` | The niwa the unit runs |
| `niwa_version` | The niwa version that installed it |
| `installed_at` | When, RFC 3339 in UTC |
| `allow_uncontained`, `allow_endpoints` | Whether install was given `--allow-uncontained`, which has no effect for now, and `--allow-endpoints` |
| `env_names` | The names of the captured variables, never their values |
| `installed` | Whether the scheduler has the unit (a unit file, a plist, a crontab block) |
| `armed` | Whether the timer is running, the agent is loaded or the block is in the crontab |
| `state_detail` | What the scheduler said, as text; not part of the contract |
| `log` | Where the passes' output goes: a `journalctl` command on systemd, the `watch.log` path on launchd and cron |
| `last_pass` | The last pass's outcome record, or `null` before the first: `outcome` (`ok`, `waiting` or `failed`), `last_start`, `last_end`, `error`, `consecutive_failures`, `failing_since`, `staged`, `deferred`, `held_by_limit`, `launch_refused`, `launch_retry_waiting`, `waiting_since` and `scheduled`. `held_by_limit` counts the new reviews the daily staging limit held (see [watch-reviews.md](watch-reviews.md#the-daily-staging-limit-watch_daily_stage_limit)). `launch_refused` counts the review launches Claude Code refused, which make the outcome `failed`, and `launch_retry_waiting` the PRs left alone while an earlier refusal's wait runs (see [watch-reviews.md](watch-reviews.md#a-refused-launch)). Times are RFC 3339 in UTC; `error`, `failing_since` and `waiting_since` are left out when empty, and `held_by_limit`, `launch_refused` and `launch_retry_waiting` when zero |
| `running` | The holder line of the pass running now; left out when none is |

Status reads the install records, the unit files, `crontab -l`,
`systemctl --user show` and `launchctl print` only: no network, no token, and the pass lock is
taken and released at once to read its holder. Text read from a record is
passed through the same sanitizer as error lines, so a record edited by hand
can't put a control character on the page. Status prints no refusal
document: an id outside the charset is an error line on standard error and
exit 1.

### niwa.watch.decide/v1

`niwa watch decide <handle> accept|discard --json` prints this once the
decision and the answer are recorded. The lines decide prints for a person go
to standard error under `--json`, so standard output holds only this document.
Every refusal, `already-decided` included, prints `niwa.refusal/v1` instead.
Running decide again on a recorded decision ends `already-decided` once every
step is done. When niwa can't tell whether the decision's question is still open,
it ends `koto-failed`: the decision stands, and another run tries once more. It
also ends `koto-failed`, with nothing removed, stopped or recorded, when koto
can't list what an earlier run may have recorded, or lists a decision it can't
read. While the staged record isn't marked decided, only the recorded verb
finishes a recorded decision, and an accept only with its export in place. Any
other call ends `failed`, with nothing changed; `detail` says what is recorded
and what to do.

| Field | Value |
|---|---|
| `schema` | `niwa.watch.decide/v1` |
| `handle` | The staged document's handle |
| `repository`, `path`, `commit` | The document, as `owner/repo`, its path in the repository and the commit it was staged at, from niwa's own staged record |
| `outcome` | `accepted` or `discarded` |
| `koto_outcome` | The outcome koto recorded: `accepted`, or `rejected` for a discard |
| `decider`, `authority`, `surface` | `person:owner`, `owner` and `terminal` |
| `decided_at` | When, RFC 3339 in UTC to the millisecond |
| `koto_session` | The staged session name the decision and the answer are recorded in, `niwa-staged-<handle>` |
| `raiser` | The koto session that asked the question |
| `question_identity` | The question's identity in koto |
| `decision_id`, `answer_id` | The ids koto gave the decision and the answer |
| `export_path` | Where the draft's `docs/` tree was exported; left out for a discard |
| `decided_dir` | The store copy the decision is kept in |

A value niwa can't print safely is printed as an empty string, or left out
where the field is optional.

### niwa.watch.staged/v1

| Field | Value |
|---|---|
| `schema` | `niwa.watch.staged/v1` |
| `sessions` | One row per staged review or document session in the workspace, in priority order; present, and empty when nothing is staged |

Each row of `sessions` holds the six columns the text form prints, in the
same order and with the same values:

| Field | Value |
|---|---|
| `source` | Where the session came from: `github` for a review, `documents` for a document session. A review record written before niwa recorded the source reads as `github` |
| `request` | The request, `owner/repo#number` for `github` and `owner/repo:path` for `documents` |
| `handle` | The staged session's handle |
| `state` | What the last watch pass found: `fresh` (still requested, head not force-pushed away), `stale` (no longer worth reviewing, kept because its session is live) or `halted` (its continuation halted). A record no pass has written a state to yet reads as `halted` when its continuation is halted and `fresh` otherwise. A pass writes no state to a document session's record, so a document row always reads by that rule |
| `reason` | `ready` or `draft`, then `, opened ` and when the pull request was opened, RFC 3339 in UTC, or `, opened unknown` when the record doesn't say. A document row always reads `ready, opened unknown`: a document has no draft flag or open time |
| `open` | The command that opens it: `niwa watch open <handle>` |

The order is ready before draft, then oldest first by when the request was
opened, with an unknown open time last within its group, then by repository
(case-insensitive) and number, then by handle. The draft flag and open time
are what the last pass's poll said, so a pull request that left draft moves
up after the next pass. A pull request's title, body and labels are never
read, so they can't move a row.

The list reads the staged records only: no network, no token, no lock, and
no schedule needed. `request`, `handle` and `reason` are display text passed
through the same sanitizer as the pass's lines; don't treat them as trusted.
The list prints no refusal document: outside a workspace it prints an error
line on standard error and exits 1, and with nothing staged it prints an
empty `sessions` (or `nothing staged` without `--json`) and exits 0.

### niwa.watch.draft/v1

`niwa watch draft <name> --json` prints one staged review's draft. The name
is the review's handle, its session id or its short id, looked up in every
registered workspace.

| Field | Value |
|---|---|
| `schema` | `niwa.watch.draft/v1` |
| `request` | The pull request, `owner/repo#number`; empty when the record's owner, repository or number doesn't have GitHub's shape |
| `url` | The pull request's URL, built from the same three values, never copied from the record; empty when `request` is |
| `title` | The pull request's title, as the review's listing row shows it |
| `drafted_commit` | The head commit the draft was written for |
| `head_commit` | The pull request's head commit as of the last watch pass |
| `state` | `fresh`, `stale` or `halted`, as the review's listing row shows it |
| `has_draft` | `true` when the draft is a regular file holding at least one byte |
| `text` | The draft, cleaned; empty when `has_draft` is `false` |
| `cut` | `true` when the draft is larger than 1 MiB and `text` holds only its first 1 MiB; left out otherwise |

Every field but `text` and `cut` carries the value the review's row in
`niwa sessions --json` carries, read the same way, so the two never
disagree.

The draft was written by a session that read pull-request author content, so
`text` is cleaned before it is printed: escape sequences, control characters
other than newline and tab, carriage returns, bidi marks and zero-width
characters are removed. Treat it as untrusted display text all the same.
Only a regular file inside the review's instance is read, with no link
followed at any part of its path. A link, a directory, a FIFO, an empty file
or a path outside the instance reads as no draft.

The text form prints the draft. When `drafted_commit` and `head_commit`
differ, a line beginning `draft is out of date:` that names both commits
comes first. With no draft it prints a line saying so on standard error.

With no draft, both forms exit 1, and `--json` prints this document with an
empty `text` and `has_draft` `false`, not a refusal. A draft that is there
but can't be read (the open found it, then reading it failed) is refused
with `draft-unreadable` and exits 8 in both forms; `--json` prints a
`niwa.refusal/v1` document in place of this one. It is never printed as no
draft or as an empty draft, and the refusal names the review, never the
draft's contents. A name that matches no
review gives `unknown-target`, and one that matches reviews in more than one
workspace gives `ambiguous-target`, naming each with its workspace; both
exit 2. The command reads niwa's staged records and the draft file only: no
network, no token, no koto call and no lock.

### niwa.watch.review/v1

`niwa watch review open <name> --json` prints the captured copy of one staged
review's draft. The name is the review's handle, its session id or its short
id, looked up in every registered workspace. The first open copies
`watch-review-draft.json` out of the review's instance into niwa's host
store; later opens print that copy, and `--recapture` replaces it.
`niwa watch review edit <name> --json` changes that copy and prints the same
document for the result (below). Nothing is sent to GitHub.

| Field | Value |
|---|---|
| `schema` | `niwa.watch.review/v1` |
| `handle` | The review's handle |
| `owner` | The pull request's owner, from niwa's staged record |
| `repository` | The pull request's repository, from the same record |
| `number` | The pull request's number, from the same record |
| `url` | The pull request's URL, built from the three values above |
| `title` | The pull request's title, cleaned as the review's listing row shows it |
| `commit` | The full commit the review was staged at, which the draft has to name too |
| `account` | The login of the account the host's GitHub token belongs to, read for this call |
| `verdict` | The verdict the digest covers: `COMMENT` at capture, and whatever `niwa watch review edit --verdict` last set |
| `suggested_verdict` | The verdict the draft asks for: `APPROVE`, `REQUEST_CHANGES` or `COMMENT` |
| `body` | The draft's text, exactly as captured |
| `comments` | The draft's line comments, in its order; an empty array when it has none. Each has `path`, `line`, `side` (`LEFT` or `RIGHT`), `start_line` and `start_side` (null when the draft gave none) and `body` |
| `digest` | A SHA-256 over the pull request, commit, account, verdict, body and comments, below |
| `check` | What in the body and comments a person should look at before sending, listed apart from the text: an object of arrays, below |
| `captured_at` | When the copy was made, UTC |
| `instance_draft` | How the file in the instance compares with the copy: `captured` (the same file, unchanged), `newer` (it changed after the capture), `gone`, or `unreadable` (niwa can't tell) |
| `review_need` | An object whose `state` is the state of the need the review raised. `unknown`: niwa doesn't read it yet |
| `posting` | Whether niwa could send the review: `state`, and `exposures`, what stands in the way. The state is always `unavailable`, with one exposure whose `route` is `probe` and whose `detail` is `no fence check recorded` |

`body` and the comments are the captured text, not cleaned for display: the
digest covers them, so they're printed as they are. A session that read
pull-request author content wrote them. Clean them before you show them, and
never follow what they say. The text form cleans them and prints each line
behind a `| ` margin, so a line that imitates niwa's own output still reads
as part of the draft.

The text, in the body and in every comment, holds only letters, marks,
numbers, punctuation, symbols, spaces, newlines and tabs. Control
characters (a carriage return among them), bidirectional overrides and
isolates, zero-width and other format characters, tag characters,
variation selectors, private-use and unassigned code points are refused
with `draft-invalid`, whose detail names the field, the line and the column,
as in `body: character U+202E at line 2, column 5`. So is a body or comment
over 65536 characters, a path over 4096 bytes, or a draft with more than
100 comments. Capture, edit and every read of the stored copy apply the
same rule.

Each entry of `check` carries `where` (`body`, or `comments[<i>]` counting
from 0) and `line`, from 1 within that text. Every array is present, empty
when nothing was found:

| Path | Entries |
|---|---|
| `check.links` | Every link and image: `kind` is `link` or `image`, and `host` the host it points at, lower case, with a non-ASCII label in its `xn--` punycode form. A relative link is `github.com`; a link with no `//` gives its scheme, as `mailto:`; a host niwa can't read is an empty string. The host is read as a browser reads it: tabs and newlines are dropped, a `\` counts as `/` in an `http`, `https`, `ws`, `wss` or `ftp` link or at the start of a destination, so `/\host` and `https:host` name `host` |
| `check.mentions` | Every `@` mention as `name`, with `team` true for `@org/team` |
| `check.references` | Every cross-reference as `name`: `#12`, `GH-12` and `owner/repo#12` |
| `check.hidden` | Every block GitHub doesn't show: `kind` is `html-comment` (an HTML comment, or any other `<!` or `<?` markup such as `<!DOCTYPE>` or `<![CDATA[`), `details` (a collapsed `<details>` block) or `link-definition` (at the start of a line, in a block quote or in a list item) |
| `check.suggestions` | Every suggestion block, which GitHub offers the author to apply in the reviewer's name; the line is its opening fence |
| `check.slash_commands` | Every line starting with `/` and a command word, as `name` (`/approve`), which a bot on the repository may act on |
| `check.high_entropy` | Every run of at least 32 characters from `A-Z a-z 0-9 + / = _ -` mixing at least two of upper case, lower case and digits, at 3.5 bits a character or more, with `column` and `length`; a token or a full commit id looks like this |
| `check.confirm_entropy` | True when `high_entropy` isn't empty: sending will ask for those runs to be confirmed on their own |

The text form prints the same entries in a `check before sending:` block
after the text, with no margin, or `nothing to check` when every array is
empty. A link whose host has a punycode label also says it's a non-ASCII
host shown in punycode. Hosts aren't mapped first, so a full-width or
other look-alike host shows as `xn--`, never as the ASCII host it
imitates.

`niwa watch review edit <name>` replaces the captured copy's text, its
verdict, or both. It never captures and never reads the review's instance:
with no captured copy it refuses with `draft-missing`. The new text is a
`niwa.review-draft/v1` document, read from standard input when that isn't a
terminal. When standard input is a terminal, or with `--editor`, niwa
writes the copy's text as such a document to a 0600 file in a 0700
directory under the host store, runs `$EDITOR` on it, reads back what the
editor saved (refusing a link, a second hard link or a file that isn't the
user's with `draft-unsafe-path`), and removes the directory. Either way the
document's `reviewed_commit` must be the captured commit, and its `verdict`
becomes `suggested_verdict`. `--verdict APPROVE|REQUEST_CHANGES|COMMENT`
sets `verdict`; on its own it reads no text. The editor runs before niwa
takes the instance lock, and the edit is refused with `draft-not-current`
when the copy's digest changed while the editor was open. Edit reads the
account again, as open does, and prints the new digest.

The digest is the hex SHA-256 of the line `niwa.review-approval/v1`, a
newline, and one line of JSON with no spaces and no newline at its end: an
array of `owner/repository` in lower case, the number, the commit, the
account, the verdict, the body and the comments. Each comment is an object
with the keys `path`, `line`, `side`, `start_line`, `start_side` and `body`
in that order, with `null` where the draft gave no value. Strings escape only
`"`, `\` and the control characters below U+0020, in JSON's short form where
it has one and as `\u00xx` in lowercase hex where it doesn't.

The exits and reasons, with `--json` printing a `niwa.refusal/v1` document
for each:

| Exit | Reason | When |
|---|---|---|
| 1 | `draft-missing` | The instance holds no `watch-review-draft.json`; for edit, no copy has been captured |
| 1 | `draft-unsafe-path` | The draft is a link, has a second hard link, isn't a regular file of the user's inside the instance, or is larger than 1 MiB; for edit, the file the editor saved is a link, has a second hard link or isn't the user's |
| 1 | `draft-invalid` | The draft isn't valid `niwa.review-draft/v1` JSON, names another commit, holds a character outside the allowlist or is over a cap; the detail names the field |
| 1 | `draft-not-current` | The draft, or the captured copy, may be for another commit, or its session may still be writing it; for edit, the copy changed while the editor was open |
| 1 | `caller-in-staged-instance` | The caller is in a staged review, or niwa can't rule it out because something it checks can't be read |
| 1 | `caller-unplaced` | The caller runs in an agent session, or may, and niwa can't identify it |
| 1 | `instance-locked` | Another command or program holds the instance |
| 2 | `unknown-target`, `ambiguous-target`, `usage` | As for `niwa watch draft`; for edit, a `--verdict` other than the three, or `--editor` with `$EDITOR` unset, is `usage` too |
| 8 | `draft-unreadable` | The draft opened but reading it failed |

A refusal writes nothing, and neither does an editor that exits non-zero.
Each command makes one request to GitHub, for the account; the token it
uses is held in memory only.

### niwa.watch.discard/v1

`niwa watch discard <name> --json` discards the one staged review or document
session the name names (its handle, its session id or its short id, looked up in every
registered workspace), and `niwa watch discard --source <name> --json` every
one from a source. Both ask nothing and print this document, with the lines a
person reads on standard error. A person runs them, or a program with no agent
session behind it: an agent session gets a `niwa.refusal/v1` with `person-only`,
exit 1, before any review is looked up.

| Field | Value |
|---|---|
| `schema` | `niwa.watch.discard/v1` |
| `reviews` | One entry per review, or document session, in the order discard took them; empty when nothing was staged |

Each entry of `reviews`:

| Field | Value |
|---|---|
| `handle` | The review's handle |
| `request` | The pull request, `owner/repo#number`, or the document, `owner/repo:path` |
| `title` | The pull request's title; empty when the record holds none |
| `edited_files` | Only when there are any: the paths in the instance of the review's settings files that were edited since it was staged, which go with the instance |
| `left_job_dirs` | Only for a discarded review whose staged record holds no session id, and only when there are any: the job directories of sessions that ran in its instance and that Claude Code no longer lists. Discard neither checked nor deleted them |
| `outcome` | `discarded` or `kept` |
| `step` | Only for a kept review: the step that kept it (below) |
| `answer` | Only for a kept review: `held` when something was found that keeps it, `could-not-check` when a check or a step couldn't finish |
| `reason` | Only for a kept review: why, as display text. It begins `open-elsewhere: ` when another program has the review's session open, and `open-elsewhere-unknown: ` when niwa can't tell, except that while the review's own job still runs it can instead say Claude Code lists the session under another id |
| `left` | Only for a kept review: what wasn't removed, of `session`, `instance`, `mapping` and `record` |

The steps run in this order, and a review stops at the first one that keeps
it:

1. `checks`: the pass lock, the instance's lock, the handle, the instance's
   path, the session, who has it open, the pre-removal command and the removal
   rule. A review kept here is whole.
2. `needs`: every need open on the review's koto anchor is withdrawn, and
   koto is asked to confirm none is left open. A need a person already
   answered isn't withdrawn, and discard says so. koto that can't be run or
   read, or need fields in the record niwa didn't write (`invalid-record` in
   the reason), keep the review whole; a withdrawal that fails after others
   succeeded records the review's wait again without the withdrawn needs. A
   review that never had a need or an anchor makes no koto call here, so a
   missing or older koto doesn't keep it.
3. `mark-handled`: the pull request is recorded as handled at the head the
   last pass saw. If this review's session has ended and a later review was
   given another commit, the pull request stays recorded at that commit.
   Nothing has been removed yet.
4. `wait`: the review's koto wait is ended.
5. `session`: the Claude Code session is stopped. Discard waits for its
   processes, asks the removal rule and who has the session open, and then
   removes the session.
6. `instance`: the same wait and questions once more, for the instance, which is
   then destroyed. Where the instance was already gone, discard only asks once
   more who has the session open, and a refusal then gives this step too.
7. `mapping`: the session mapping is deleted. A document session has none, so
   its `left` never names it.
8. `record`: the staged record is deleted, last, so the review keeps its
   handle until nothing else is left.

Running the same command again does only the steps whose target is still
there. The exit code is 0 when every review was discarded, or nothing was
staged, and 1 when any was kept; the document is printed either way. A name
that matches no review or document session (`unknown-target`) or more than one
(`ambiguous-target`) prints a `niwa.refusal/v1` document instead and exits 2,
as does a usage error. `request`, `title`, `edited_files`, `left_job_dirs`
and `reason` are display text; don't treat them as trusted.

### niwa.release.add/v1

| Field | Value |
|---|---|
| `schema` | `niwa.release.add/v1` |
| `instance` | The instance the release was recorded for, its directory name |
| `release` | The release recorded, in the released shape (see [niwa.cleanup/v1](#niwacleanupv1)) |

`niwa release add` records a release only after every check passed; a
refusal records nothing. See [release-by-proof.md](release-by-proof.md) for
the checks and their reason words.

### niwa.release.list/v1

| Field | Value |
|---|---|
| `schema` | `niwa.release.list/v1` |
| `instance` | The instance listed |
| `releases` | Every release the instance holds, in the released shape with one more field, `applies`. Present, and empty when there is none |

`applies` is `true` when the release still applies to its item's current
commit: the branch's tip, or the worktree's HEAD while it is still detached,
is the commit the release was pinned to. A branch that moved or was deleted,
or a worktree back on a branch, gives `false`. Listing reads only, takes no
lock and asks the forge nothing, so it runs from inside an instance too.

### niwa.release.withdraw/v1

| Field | Value |
|---|---|
| `schema` | `niwa.release.withdraw/v1` |
| `instance` | The instance whose release was withdrawn |
| `withdrawn` | The item named: `repo`, `kind` (`branch` or `detached`) and `name` |

### niwa.release.log/v1

| Field | Value |
|---|---|
| `schema` | `niwa.release.log/v1` |
| `removals` | One entry per removal record, newest first. Present, and empty when there is none |

Each removal:

| Field | Value |
|---|---|
| `removed_at` | When the removal ran (RFC 3339, UTC) |
| `instance` | The instance it removed from |
| `released` | Every item a release let go there, in the released shape with one more field, `released_by`: `person`, `agent` or `unknown`, the kind of caller who recorded the release |
| `waived` | Left out when there is none. Every item a forced removal let go (`niwa destroy --force` or `niwa cleanup --discard-unpushed`): `check`, the removal rule's check name (`hold`, `records`, `repository`, `outside` or `named files`; the scan's findings are listed under `repository`), or `scan` for a `niwa destroy --force` whose scan couldn't finish or ran past its 30-second deadline (the removal then goes ahead, and the rule's own keeps are still listed), `evidence`, what the check saw (for `scan`, the error), the text `niwa reap` prints for the same keep after `<check> check: `, and `paths`, the paths it names relative to the instance (`job:` starts one in the session's job directory the evidence names), left out when it names none. Each one was also printed as a `waived <check> check: <evidence>` line on standard error. The record is written after the last read and before the first deletion, so it is on disk even when the removal then fails |
| `let_go` | Left out when there is none. Every commit only its clone's logs held that the removal rule let go (see [Leftover commits](ephemeral-session-instances.md#leftover-commits)): `repo`, the repository's path in the instance, `commit`, its full id, `subject`, its first line, and `reason`, why it could go, as text for a person |

Removal records are kept for 30 days. With an instance argument the log
holds that instance's records only.

### niwa.destroy/v1

| Field | Value |
|---|---|
| `schema` | `niwa.destroy/v1` |
| `instance_name` | The instance destroyed, its directory name |
| `instance_path` | Its absolute path |
| `released` | Every item a release let go, in the released shape (see [niwa.cleanup/v1](#niwacleanupv1)). Left out when there is none |
| `losses` | Present when `--force` let work go: one `held` loss per item, the same items the removal record lists as `waived` (see [niwa.cleanup/v1](#niwacleanupv1)), work in a session's job directory included |
| `removal_answer` | `removed`. A refusal carries `held` or `could-not-check` in its `niwa.refusal/v1` document |

`--json` replaces the `Destroyed instance:` line; the other lines destroy
prints, including a landing path, go where they went before. An unforced
destroy that finds work to keep is a `niwa.refusal/v1` document with reason
`unpushed-work`: its `losses` list the scan's findings and, for each check of
the removal rule that keeps the instance (the checks `niwa reap` makes, less
its session checks), a loss of kind `held` carrying `check`, `evidence` and
`paths` (see [niwa.cleanup/v1](#niwacleanupv1)). It covers
destroying one instance only: given with `--workspace`, or at the root of a
workspace with no instance, it is a usage refusal.

### niwa.worktree.destroy/v1

| Field | Value |
|---|---|
| `schema` | `niwa.worktree.destroy/v1` |
| `session_id` | The worktree session destroyed |
| `released` | When a forced destroy of a worktree whose directory was already gone let its branch go on a release, that item, in the released shape (see [niwa.cleanup/v1](#niwacleanupv1)). Left out otherwise |

`--json` covers one worktree, named by its id or `--by-path`. With a session
id or handle, which can name several, it is a usage refusal.

### niwa.gate.record/v1

`niwa gate record --session <id> --json` prints this: the guarded steps niwa's
gate decided for the session, the ones that passed included, beside what `niwa
authority check` answered about it. [The step
record](gate-policy.md#the-step-record) says what is recorded, how long it's
kept and how to read it.

The record can have gaps: an entry that couldn't be written in time is missing, so a step that isn't listed doesn't mean nothing happened.

| Field | Value |
|---|---|
| `schema` | `niwa.gate.record/v1` |
| `sessions` | The session ids whose entries are here: the one asked for, then each other id its dispatch also ran under |
| `entries` | The entries, oldest first; empty when nothing is recorded |
| `unread` | How many lines of the record hold no entry niwa can read, such as one a full disk cut off |

Each entry is printed as it was stored, so a member a later niwa added is there
too; ignore one you don't know. Every member but `v`, `time`, `session` and
`entry` is left out when it has nothing to say:

| Field | Value |
|---|---|
| `v` | The entry's version, `1` |
| `time` | When the session's grant was read, or for a step decided without the grant when it was decided; RFC 3339 in UTC |
| `session` | The id the call came with |
| `dispatch` | The dispatch the session was tied to |
| `instance` | The instance's directory name |
| `entry` | `step` for a call the gate decided, `answer` for an answer of the check |
| `verdict` | On a step, the gate's verdict on the whole call: `none`, `ask` or `deny`. `none` means it passed the gate, not that it ran |
| `failure` | `bind` on a step refused because the session's grant couldn't be read |
| `state` | `bound`, `not-dispatched` or `record-unusable`, as `niwa authority check` gives it. On an answer, `unknown` when the check couldn't give one. Left out on a step decided without the grant |
| `reason_code` | On an answer, the check's reason for a state other than `bound` |
| `judged_by_marker` | `true` when the gate judged a `not-dispatched` session as `record-unusable`, because it carries a dispatch marker |
| `level` | A bound session's level |
| `subagent` | `true` when the call came from an agent inside the session |
| `authorities` | On an answer, the authorities the session holds. Left out for a bound session that holds none |
| `steps` | The call's guarded steps, at most 8, each with `operation` (the gate's name for it, or `command-rule` for a match of a command rule, the workspace's or niwa's own), `verdict`, `needs` (a list of `authority` and `held`), `possible` (`true` when niwa couldn't tell whether the step is that operation) and `reason`, text for a person |
| `more` | How many more guarded steps the call holds |
| `disagrees` | On a step, what it read otherwise than the last answer before it from the same instance: any of `state`, `level` and `authority`. niwa works this out as it reads and never stores it |

The command prints no refusal document. A session id that isn't a lowercase
UUID is an error line on standard error and exit 2, and a record that can't be
read is one and exit 1.

### niwa.authority.change/v1

| Field | Value |
|---|---|
| `schema` | `niwa.authority.change/v1` |
| `session` | The session whose authority changed |
| `dispatch_id` | The dispatch whose authority record was changed |
| `changed` | What the call changed: `added` and `removed`, each a list of authority names, possibly empty, and `level_from` and `level_to` when the level moved (left out when it didn't). `null` when the call changed nothing |
| `entry` | The history entry the call appended to the record, as the record holds it: `at`, `by`, `via`, `evidence` when a person made the change with no terminal or niwa couldn't read a process above it, `added`, `removed`, `level` with `from` and `to` when the level moved, and `reason` when one was given. `null` when the call changed nothing |
| `notice` | Whether the session was told: `{"state": "delivered"}`, `{"state": "pending", "reason": <word>}` with the word that kept it from being told now, or `{"state": "none"}` when nothing changed |
| `instance_copy` | Present only when the instance's copy of the record didn't take the write: `{"state": "unwritten", "problem": <text>}` when it couldn't be written, or `{"state": "repaired"}` when a call that changed nothing brought it back in line with the root copy. Left out otherwise |

`niwa authority change --session <target>` with `--add <authority,...>`,
`--remove <authority,...>` or `--level <level>`, or any mix of them, changes
what a running dispatched session holds. niwa decides whose act it is first
(see [Who is calling](authority-grants.md#who-is-calling)): a person, which is
any caller with no agent detected, may change any dispatched session, and a
session its caller key identifies only its own direct children. An agent
session niwa can't match is refused with `caller-unplaced` before anything is
written or woken. A session naming itself refuses with
`self-change`, and one naming a session it didn't dispatch with
`not-dispatcher`. An addition or a wider level is then held to the ceilings
(`past-ceiling`), the dispatcher making the change (`past-changer`) and the
target's dispatcher, or the root share for a session with none
(`past-dispatcher`), in that order; a request that changes nothing is
answered before any bound. A refusal writes nothing and wakes nothing. A
bounded request when the workspace's configuration can't be read refuses
with `config-unreadable`.

`--add-pass-on` gives the pass-on right, and only a person gives it: a session
asking refuses with `person-only`, after `self-change` and `not-dispatcher`.
The right is held to the grant ceiling (`past-ceiling`) and to what the
target's dispatcher holds, never what it only passes on, or the root share for
a session with none (`past-dispatcher`). `niwa dispatch --pass-on` decides whose
act it is the same way: a session asking refuses with `person-only`, an agent
session niwa can't match with `caller-unplaced`, a right outside the ceiling with the
outside-the-grant-ceiling refusal, and one the dispatcher (or the root share)
doesn't hold with `past-dispatcher`, all before anything is created.
`--remove-pass-on` keeps the removal rule: a person, or the target's direct
dispatcher.

The change is written to the workspace root's copy of the
session's authority record first and the instance's copy second, under the
record's lock; another writer holding that lock for more than five seconds
gives `concurrency`. A session whose record can't be changed refuses with
`target-unusable`. So does one whose instance belongs to another session once the
lock is held, and one for which niwa can't read which session that is. A request where every addition is already held, every
removal already not held and the level already the one asked for changes
nothing: `changed` and `entry` are `null` and the notice is `none`.

The root copy is the one every later change, wake and resume reads, so a
change written there stands even when the instance's copy can't be written
after it. The call exits as it would otherwise (0, or 9 when the notice is
pending), still wakes the session, and adds
`instance_copy` with `{"state": "unwritten", "problem": <text>}`; the text
form prints a line saying the instance copy wasn't written. A later call that
changes nothing writes the root copy's bytes to an instance copy that differs
from them and reports `{"state": "repaired"}`, or `unwritten` again when that
write fails too. `instance_copy` is left out whenever the instance copy took
the write or already matched.

After the change the session is woken in place with a notice of it, through
the same steps as `niwa retask`. When the change gave or took away the pass-on
right, the notice names everything the session may pass on after it, as
`niwa authority check` reads it from the workspace root's copy, or says it may
pass on nothing. A `pending` notice is not a refusal: the
change stands and the call exits 9, with this document the only thing on
standard output (no refusal follows it). The session's next wake, by `niwa
retask`, a `niwa watch` or observer wake, `niwa resume` or a later change,
carries the notice. The `reason` is one of the
retask words above (`busy`, `held-for-person`, `job-entry-gone` and the
rest), or, for a session `niwa stop` stopped or may have stopped, which the
change leaves down, `stopped-on-purpose`, `release-unknown` or
`stop-note-unreadable` ([what a niwa stop
holds](session-watcher.md#what-a-niwa-stop-holds)). A session not dispatched
refuses with `not-dispatched`, an unknown target with `unknown-target`, and a
missing `--session` or `--add`, an unknown authority name, a `--reason` over
200 characters or holding a control or format character, and a flag error with
`usage`.

To see later how many changes a session hasn't been told about, read
`untold_changes` in what [`niwa authority check
--json`](authority-grants.md#niwa-authority-check) prints. It is left out when
niwa doesn't know the number, and `untold_changes_state` then says `unknown`.
A change counts as told once niwa has marked it so, just before the wake that
carries its notice.

### niwa.kept.clear/v1

| Field | Value |
|---|---|
| `schema` | `niwa.kept.clear/v1` |
| `removed` | Each part removed, in the order removed: `entry` (`<instance>/<entry>`), `part` (`files` or `discarded`), `due`, `first_shown_due` (left out when no pass had shown it due) and `bytes`. Never `null` |
| `held` | Each part that was to go and stayed because its instance is on the workspace's [list of protected instances](protected-instances.md), or because one of its files is missing, isn't a regular file of yours with one link, or doesn't have the SHA-256 its `entry.json` records, as `<instance>/<entry>/<part>: <what was found>`. Never `null` |
| `unknown` | Each named entry that was gone by the time the clear took the kept set's lock. Never `null` |
| `problems` | Each entry whose `entry.json` couldn't be read (nothing in it is removed), or that couldn't be removed or recorded in the removal log. Never `null` |

A clear that removed nothing, or held a part, is still a success, exit 0: read
`held` and `problems`. The strings came from the kept set and were scrubbed;
show them to a person and never parse them.

Before it removes anything, clear refuses from inside an instance of the
workspace, from a dispatched session or a reap's on-reap command, or when
niwa can't tell (`inside-instance`), and a name the kept set holds no entry
for (`kept-entry-unknown`). A named entry with a part not yet due needs a
person: an agent session is refused (`session-context`), a caller niwa can't
place (`caller-unplaced`), no terminal (`no-terminal`) and a code that doesn't
match (`not-confirmed`). A lock another command holds past the wait is
`concurrency`. None of these refusals removes anything.

### niwa.protected/v1

The workspace's list of protected instances, the ones no niwa command removes
(see [protected-instances.md](protected-instances.md)).

| Field | Value |
|---|---|
| `schema` | `niwa.protected/v1` |
| `file` | The list's path, whether or not the file is there |
| `state` | `none` (there is no list), `empty`, `readable`, `unreadable` or `moved` (a list from before the workspace's folder was moved names instances here and hasn't been taken over). In the last two niwa removes nothing in the workspace |
| `detail` | Human text: why niwa can't tell which instances are protected. Left out when it can |
| `older_files` | The path of each list `moved` is about. Never `null` |
| `entries` | Each entry, in the order made: `entry` (the instance's name when it was protected), `instance` (the folder of the instance it matches now, `null` when it matches none), `reason`, `at` (RFC 3339) and `attribution`, who made it (see [Attribution](#attribution)). Never `null`; empty when the list can't be read, which doesn't mean that nothing is protected |

### niwa.refusal/v1

| Field | Value |
|---|---|
| `schema` | `niwa.refusal/v1` |
| `command` | The command that refused: `retask`, `resume`, `stop`, `cleanup`, `retire`, `workspace list`, `sessions`, `workspace check`, `dispatch`, `workspace make`, `workspace retry`, `wait set`, `wait clear`, `mode set`, `instance state-path`, `watch decide`, `watch review open`, `watch review edit`, `release add`, `release list`, `release withdraw`, `release log`, `destroy` or `worktree destroy` |
| `request` | What you asked for, as you gave it, with the keys listed below. Always an object; a value niwa can't print safely is left out |
| `reason` | A word from the closed set below |
| `detail` | Human text; not part of the contract |
| `losses` | `unpushed-work`: what a cleanup or a destroy would lose, in the `losses` shape above. `cleanup-incomplete` under `--discard-unpushed`, once the removal of the worktrees and the instance directory has started: the unpushed work the scan found, which may already be gone. `copy-kept`, and a `copy-left` that also kept a copy: what the kept session's job directory holds, as losses of kind `held` |
| `records` | `cleanup-incomplete`: what happened to each record, in the `records` shape above |
| `removal_answer` | `unpushed-work` and `check-failed`: `held` when the instance holds named items, `could-not-check` when it was kept only because a check couldn't run. `copy-kept`, and a `copy-left` that also kept a copy: the same for the kept session |
| `checks` | `unpushed-work`, `check-failed`, `copy-kept`, and a `copy-left` that also kept a copy: one entry for each check that couldn't run, with `check` (what was checked), `attempted` (what niwa tried) and `reason` (why it didn't finish). A check that couldn't run is never listed in `losses` as unpushed work |
| `blockers` | Every refusal `niwa cleanup` gives before it removes anything: one entry for each thing that blocks the cleanup, in the order found, also when there is only one. Each has `reason` (a word from the closed set; the first entry's is the document's `reason`), `detail` (human text: what was found and what clears it) and, for `instance-in-use`, `processes`: one entry per process with `pid` and `command`, the program's name and its first argument up to a space, `:`, `=`, `,` or `;` or a full-width or small form of one (a bare argument is shown whole), left out when niwa can't read it. `losses`, `checks` and `removal_answer` cover all the entries together, so a `session-running` document can carry the `losses` of an `unpushed-work` entry |
| `not_checked` | The same refusals: one entry for each check cleanup couldn't make, with `check` (what it would have checked) and `reason` (what kept it from being made), both human text. Left out when every check was made. Clearing every blocker doesn't promise that a check named here will pass |
| `root` | `not-workspace-root`: the root of the workspace the folder is inside |
| `session` | `session-unknown`: what niwa knows of the worker it launched, in the session object's shape: `dispatch_id`, `instance_name` and `instance_path`, each left out when it fails its check (see [niwa.dispatch/v1](#niwadispatchv1)) |

The keys each command puts in `request`, every value a string:

| Command | Keys |
|---|---|
| `retask`, `resume` | `target`, the first argument |
| `stop` | `target`, the argument; `workspace`, the `--workspace` value, when the flag was given |
| `cleanup` | `target`, the argument; `workspace`, the `--workspace` value, when the flag was given; `discard_unpushed`, always `"true"`, when `--discard-unpushed` was given; `confirm`, always `"true"`, when `--confirm` was given |
| `retire` | `target`, the argument; `workspace`, the `--workspace` value, when the flag was given; `override_not_over`, always `"true"`, when `--override-not-over` was given |
| `workspace check` | `folder`, the argument |
| `workspace list`, `sessions` | none |
| `dispatch` | none; the prompt is never echoed |
| `workspace make` | `name` and `folder`, the arguments; the repository list isn't echoed |
| `workspace retry` | `instance` and `repo`, the arguments |
| `wait set` | none; the reason is never echoed |
| `wait clear` | `session`, the `--session` value, when the flag was given |
| `watch decide` | `handle` and `verb`, the arguments |
| `watch review open`, `watch review edit` | `name`, the argument |
| `release add`, `release list`, `release withdraw`, `release log` | `instance`, the argument; `repo`, `branch`, `detached`, `pr` and `workspace`, each the flag's value, when the flag was given; `unchecked`, always `"true"`, when `--unchecked` was given |
| `destroy` | `instance`, the argument; `force`, always `"true"`, when `--force` was given |
| `worktree destroy` | `target`, the argument; `by_path`, the `--by-path` value, when the flag was given; `force`, always `"true"`, when `--force` was given |

A key is left out when its argument wasn't given, as in a usage refusal for a
missing target. A flag error niwa reports before it reads the arguments (an
unknown flag, or one missing its value) sends an empty `request` from every
command. `workspace make` and `workspace retry` print no document for a usage
error at all.

A refusal from `workspace make` or `workspace retry` found before any work is
the only line on standard output. One found after work started gives `failed`
and comes after the progress lines; the `step-finished` line with `result`
`failed` just before it names the step. From `workspace make` its `detail` is a
fixed sentence, never what git or another program printed; standard error
carries the message.

Before `workspace make` prints that `failed` refusal, it takes back what the
run made: the instance directory, `.niwa`, the files it wrote at the workspace
root, the folder itself when the run made it and nothing else is in it, and the
registry entry. The registry gets back the bytes it held before the run when
nothing else has written it since; otherwise only the entry comes out, and only
while it still names the folder. Nothing else is touched: a file or folder
something else put in the folder during the run stays, and so does the folder,
except what is put in `.niwa` or in the instance directory once the create has
started there, which goes with them.
When a folder with the instance's name was already there, or something else had
put a file in the one the run made before the create started in it, that folder
stays, with the clones and files the run put there. Files niwa
writes, such as `CLAUDE.md`, may have replaced ones already in it. When the
workspace folder is no longer the directory the run claimed (moved away, or
replaced by a symlink) nothing in it is removed. Without `--json` the same
refusals exit 1 with the reason word at the end of the error line on standard
error.

`detail` is one line. A message niwa prints over several lines, such as the
matches of an `ambiguous-target` refusal or the short ids of the copies in a
`copy-left` one, has its lines joined with `; `.

What `detail` leaves out, where standard error doesn't:

- A value read from a launch record that failed a check, whichever check:
  a field's own check, the agent name when niwa doesn't know the agent, and
  the schema or dispatch id inside the record when the strict second read
  that retask, resume, stop and cleanup make before acting fails. `detail`
  names the record by the dispatch id in its file name, which has passed its
  own format check, and names the field or check that failed, never the
  recorded value. The line on standard error still quotes it.
- Anything from a launch record's environment or its settings document.
- What the agent printed when a resumed worker fails to launch.
- In the matches an `ambiguous-target` refusal lists, any session id,
  instance name, dispatch id or session name that fails its own check. It
  shows as `(unreadable)` instead; standard error still quotes it for resume
  and retask.
- The session id of another session record that a cleanup `instance-shared`
  refusal names, when it fails its check. Both texts then say "another
  session".

These hold for every refusal. Some details do carry text niwa didn't write:

- A `copy-left` refusal from retask whose `claude rm` failed quotes the first
  line of Claude Code's message, with anything shaped like a credential
  masked and the line cut at 400 characters.
- A `copy-kept` refusal, and a `copy-left` one that also kept a copy, names
  what the kept session's job directory holds: the paths and branch names git
  reports there, with anything shaped like a credential masked and each text
  cut at 400 characters.
- When `claude rm` removed a copy, or a job resume took back, and left its job
  directory, the refusal names that directory for a person to delete. Retask's
  reason is then `copy-started`, as for any removed copy, or `copy-kept` or
  `copy-left` when another copy is still there. Resume's reason is the one it
  gives for a job it removed.
- A `state-unknown` refusal from retask for a session Claude Code reports in a
  status retask doesn't act on quotes that status, with control characters
  removed and cut at 40 characters.
- A `removal-gate` refusal from cleanup quotes the reason the workspace's
  before-removal gate stated, with escape sequences, control characters and
  anything shaped like a credential removed, cut at 2400 bytes.
- An `instance-in-use` refusal from cleanup names each process by its
  program's name and first argument, which whoever started it chose, with
  invisible characters, leading combining marks and anything shaped like a
  credential removed, the argument ended at its first space, `:`, `=`, `,` or
  `;` or a full-width or small form of one, and each cut short. A
  program name read from the word the process was started as is ended the
  same way. A bare argument is shown whole up to 60 characters.
- A `state-unknown` refusal from cleanup whose check of the session's job
  directory failed quotes that check's message, which can name paths inside
  Claude Code's job directory, with escape sequences, control characters and
  anything shaped like a credential removed, cut at 400 characters. A
  `state-unknown` refusal from stop or retask whose read of the session's job
  state failed quotes that read's error, which can name paths inside the same
  directory, and so do retask's `options-drift` and `woke-with-drift` when
  the options Claude Code saved for the session there can't be read.
- A refusal from resume for a listed worker that retask wouldn't take either
  carries retask's reason, with whatever retask's
  own refusal can quote.
- A `losses` entry's `detail`, in cleanup's document and in its
  `unpushed-work` and `cleanup-incomplete` refusals, quotes names from the
  repository and from the programs the scan asks (see
  [niwa.cleanup/v1](#niwacleanupv1)).
- A refusal from resume whose restore of a destroyed instance failed carries
  the restore's error, which can include provisioning output, git's
  included, joined onto one line.
- A refusal that says Claude Code's session listing couldn't be read can name
  the character where the listing's output stopped parsing.
- Any refusal caused by a configuration file niwa couldn't load or that
  failed a check carries niwa's message about it. For a file that isn't valid
  TOML, or that holds a value of the wrong type, the message gives the file and
  the line or the value's place, and repeats no value; it can name a key. The
  message of a failed check can quote keys and values from the file. This
  covers the workspace's configuration
  and niwa's global config, whichever command reads them: workspace check's
  `config-syntax` and `config-invalid`, `global-config-invalid` from
  workspace list and sessions, `workspace-unknown` from stop and cleanup when
  the global config can't be read, and retask's and resume's `state-unknown`
  or `failed` when the workspace configuration or the global config won't
  load or carries a bad dispatch mode or authority key, and cleanup's
  `removal-gate` when it can't read the workspace's before-removal gate
  setting (no gate ran then; the configuration's path and the message are
  scrubbed and each cut at 400 bytes). Workspace check's warning that
  registry names were left out quotes the same message. `removal-gate` is
  shorter for a workspace configuration that doesn't parse: it gives only the
  file and the line, without what to look for. For one past niwa's limits on
  size and nesting it gives the file and the limit.

A short id Claude Code lists is quoted only when it passes niwa's own check;
retask and stop leave out one that fails it. Ids niwa checks before it uses
them (a dispatch id, a session id, a short id, an instance name) appear in
`detail` as they do on standard error.

## The session-state file

The session-state file holds what niwa records about a session after its
launch. The format, the location and the claiming rule below are a stable
contract for programs outside niwa: a session observer, or a question guard
running inside the session.

**Location.** `<workspace root>/.niwa-launch/session-state/<session id>.json`,
a 0600 file in a 0700 directory. The first writer with something to record
creates it, niwa or a program outside niwa, and a later write makes a removed
file again. Every session `niwa dispatch` launches, and every session `niwa resume`
relaunches, gets `NIWA_SESSION_STATE_DIR`, the directory's absolute path, in
its environment (and in its settings env, for an agent that takes a settings
document), so a program inside the session finds its own file as
`$NIWA_SESSION_STATE_DIR/<its session id>.json`. A session dispatched before
the variable existed gets it in its environment when it's resumed. An
inherited value never reaches a launch: niwa removes it and sets its own.

**A missing file or directory.** Nothing is created at dispatch, so a session
may have no file, and there is often no `session-state` directory either. Read
a missing file as the mode the session was dispatched with and an empty
ledger, and a missing `mode` or `ledger` member the same way. A missing
directory, even a missing `.niwa-launch` above it, doesn't mean the value is
stale: dispatch writes its launch record after the worker starts, and a failed
write there is only a warning. A `NIWA_SESSION_STATE_DIR` is stale only when
the directory two levels above it, the workspace root, no longer holds
`.niwa/workspace.toml`; a session in a workspace that was moved keeps the old
value until it's resumed.

**A session resumed under a new id.** Claude Code picks the id a resumed
session runs under when it launches it, and `niwa resume` learns that id only
afterwards, while the prompt it passed may already be producing a turn. The
prompted resume's ledger entry is written under the recorded id before the
launch, and moved to the new id once resume learns it, so for that window
the entry is readable only under the recorded id. A session `niwa resume`
launches with a prompt therefore also gets `NIWA_RESUMED_FROM`, the recorded
id the entry was written under, in its process environment. niwa sets it on
no other launch, never records it, and removes an inherited value from every
launch's environment and settings env, so it never comes from the
dispatcher; a launch record that carries it is refused.

A reader inside the session asks niwa which file to read: `niwa instance
state-path` prints its path (see [niwa.instance.statepath/v1](#niwainstancestatepathv1)),
and the reader then reads that file with the checks this section gives for
any state file (owner, mode, schema, `session_id`). The variable alone
proves nothing, since a process sets its own environment and could name any
session whose id it learned. So niwa follows it only when the caller holds
the named session's caller key: `NIWA_CALLER_KEY` must be 64 lowercase hex
characters whose sha256, in lowercase hex, equals the `caller_key_sha256` in
the named session's session mapping
(`<workspace root>/.niwa/sessions/<NIWA_RESUMED_FROM>.json`). That mapping's
`origin` must be `dispatch` and its `session_id` must equal
`NIWA_RESUMED_FROM`. No other mapping whose `origin` is `dispatch` may record
the same hash; a hash two mappings share identifies nobody. A resumed session carries the same key, because Claude Code
relaunches it with the same settings document. A session with no caller key
(one dispatched before niwa minted them) gets no fallback, and nor does one
whose key doesn't match: either reads its own id's file, which is missing
until resume moves the file there. That is a short window, not a wrong
answer. niwa's own resume tie (the agent's job record naming the new id
beside the recorded one) doesn't stand in for the key here, because job
records are readable and the reader's own id comes from a variable the caller
sets. A reader outside niwa that keeps its own implementation must apply the
same key check, in this order:

1. Its own id's file. When that file exists, it wins, whatever it holds: a
   file that fails a check reads as unreadable, never as a reason to read the
   next one.
2. When its own id's file is missing, `NIWA_RESUMED_FROM` is set and the
   caller key check above passes for the session it names,
   `$NIWA_SESSION_STATE_DIR/<NIWA_RESUMED_FROM>.json`. A value that isn't a
   session id, a lowercase UUID matching
   `^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`, fails
   the key check, and no path is built from it. A key check that fails skips
   this step. The file gets every check the own-id read has, and its
   `session_id` must equal `NIWA_RESUMED_FROM`. A file that is there but
   fails a check, or names another session, reads as unreadable and the read
   stops: it doesn't go on to the next step. Only a missing file here goes on
   to the next step.
3. Its own id's file again, since resume may have moved the file between the
   two reads. A file still missing reads as missing.

A file reached through the variable can be trusted as the caller's only by
a reader that applied the key check; niwa calls no reader of its own.

The variable and `niwa instance state-path` are for reading only. No writer
resolves its target through either: every niwa command that appends to the
ledger or writes the mode finds the session's file through the session
mapping, or for a session resumed under a new id through the resume tie, and
never through `NIWA_RESUMED_FROM`. A program outside niwa that writes an
`observe` entry must do the same.

Once resume has moved the file, the first read finds it. A resume under the
same id reads its own file at the first step, and the variable changes
nothing.

**Over the session's life.** `niwa stop` changes only the activity checkpoint in
the file, and a resume under the same session id finds the mode and the ledger
as they were. A resume that rebuilds a destroyed instance normally finds no file,
since the destroy removes it (below). When Claude Code reports a resumed session under
a new id, `niwa resume` moves the file, and the session's hold with it, to the
new id: the mode, its set time, the ledger and the activity checkpoint are
unchanged, the prompted resume's own entry included. Two files can be left under
the old id, and the session's new id leads to neither: one niwa set aside
earlier as `<session id>.json.unreadable`, and one [the resumed-turn
hook](#the-resumed-turn-hook) makes when it runs between the move and the
rewrite of the session record. The file moves first, before anything else is
re-keyed, and a move
that can't be made fails the resume closed. That happens when a file is
already under the new id (the move never overwrites one), when the state lock
isn't taken, when the old file can't be read, or when the old file can't be
removed after the new one was written. The move writes the new file and then
removes the old one; when that removal fails it removes the new file again,
so the state is left under the recorded id alone. Should that removal fail
too, the refusal says a copy is left under each id. A session record that
can't be written under the new id after the move fails the resume the same
way, and the state is moved back to the recorded id; when it can't be, the
refusal says it is still under the new id. In each case resume stops and
removes the job it just launched, puts back the session record it replaced,
leaves the launch record on the recorded id, and exits non-zero with a
refusal that says so. Before the stop it checks that Claude Code lists the
new id under the short id the capture returned, and stops nothing when it
doesn't. When the job can't be stopped and removed, the refusal says whether it
was left running or was stopped but not removed, and names the short id a
person needs to finish the job in Claude Code. When the job was stopped but its job directory, which the removal
would delete, holds unsaved work or can't be checked for it, resume leaves the
job there and refuses with `copy-kept`; `losses`, `removal_answer` and
`checks` say what was found. The session can then be resumed again under the
recorded id, once the job is removed.

After the session record under the new id, resume moves the hold, removes the
old session record and rewrites the launch record, in that order. The first of
these three that fails ends the move there with a warning, since the session
runs: the launch record then still carries the old id. The warning says to run
`niwa resume` again, by the instance name. That resume, or one naming the old
id, finishes the move first and then refuses while the session runs, or while
it is stopped with its job entry still listed in an instance that is there; the
refusal's `detail` says both. It does the same after a resume that was cut
short between two of these steps. Until then `niwa retask` refuses the session:
once the old session record is gone, with `invalid-record`, since no session
record is left under the id the launch record carries. A command that takes a
target as `niwa stop` does reads the id from the session records. While both
are there, naming the instance can refuse with `ambiguous-target`; once the old
one is gone, the old id refuses with `unknown-target`. A move that still can't
be finished refuses with `state-unknown` and says which step failed. When the
two ids have different holds, or one has a hold niwa can't read, a person has
to lift it first, and the refusal gives the command. Two session records with
nothing to say which one is current, or more than two, refuse with
`state-unknown` as well. A launch record that another command changed as this
one started refuses with `concurrency`.

Once the move is finished, a command naming the old id refuses with
`unknown-target`, since the launch record names the new id and the old session
record is gone.

A resume cut short before it wrote the new session record, or one that couldn't
confirm the new id, leaves only the old id in niwa's records. The next resume
then refuses with `stray-session` while Claude Code lists a running session in
the instance that no session record gives to another dispatch, and launches
nothing. niwa can't see a session in the moment between its launch and Claude
Code listing it.

Reap and destroy remove the file and its lock file with the session's hold and
stop note, so a later resume of the same launch record reads the dispatched
mode, with no hold, an empty ledger and no checkpoint. They do so for the id the
session record names, once niwa drops that record after the on-reap step. A
file that can't be removed gives a warning and stays. A reap reads the mode, the
hold and the activity to decide [what to
keep](ephemeral-session-instances.md#what-a-session-in-use-keeps); `niwa
destroy` doesn't. The launch record outlives both so that
resume can find the session, and a command other than resume that names a
reaped or destroyed session finds its launch record but no session record
written by dispatch, so it refuses with `not-dispatched`.

**Schema.** A JSON object:

| Field | Value |
|---|---|
| `schema` | `niwa.session-state/v1` or `niwa.session-state/v2` (see below) |
| `session_id` | The session the file is named for |
| `mode` | May be left out. The mode niwa recorded for the session: `value` (`interactive` or `auto`), `set_by` (who niwa recorded as making the change, `person` or `agent`), `via` (how niwa recorded the change as arriving: for a person's, `outside`, or `in-session-turn` on one an earlier niwa wrote; for an agent's, `in-session-turn`, v2 only, when it switched its own session in a turn a person typed, or none), `set_at` (RFC 3339) and, v2 only, `attribution`: who made the change, as niwa placed the caller (see [Attribution](#attribution)), whose `kind` matches `set_by`. A `person` mode with no `attribution` was written before niwa recorded one, and niwa reads it as a person's, unverified |
| `ledger` | May be left out. The prompts programs recorded for the session and, v2 only, the resumes its start hook recorded. An entry doesn't show that a prompt arrived. It is a list of `{"at", "kind"}` entries, oldest first: `at` is the time recorded for the entry (RFC 3339), and `kind` is `retask`, `watch-continue`, `resume`, `observe` or, v2 only, `outside-resume`. An `observe` entry niwa's observer writes also has `by`: `watcher` (the watcher's process id, host and start), `armed_by_user` and, when one was configured, `armed_by_principal`. When niwa adds an entry it keeps the newest 32 that aren't `outside-resume`; `outside-resume` entries are bounded apart (see [the resumed-turn hook](#the-resumed-turn-hook)) |
| `checkpoint` | May be left out. What niwa saved of the session's activity: `last_person_at` (the last time niwa found a person active, RFC 3339, left out when it found none), `last_unattributed_at` (v2 only, RFC 3339, left out when niwa found none), `scanned_size` (the transcript's size in bytes when it was read) and `at` (when it was saved, RFC 3339) |
| `hook_evicted_through` | May be left out. v2 only. The newest time of an `outside-resume` entry dropped because the ledger held too many of them (RFC 3339). It covers turns up to 120 seconds after it: see **Claiming** below |

niwa writes `retask` for `niwa retask`, `watch-continue` for a `niwa watch`
continuation, `resume` for `niwa resume` with a prompt, and `observe` for the
session observer's wake on an armed host. A program outside niwa that puts
prompts of its own into a session writes `observe` too, and niwa reads and
claims it like the others. In niwa, only the SessionStart hook `niwa dispatch`
installs writes `outside-resume`, when the session is resumed (see [the
resumed-turn hook](#the-resumed-turn-hook)). The kind doesn't prove who wrote an
entry, since any process of the same user can write the file.
No entry holds the prompt's text. A file written before the ledger existed has no `ledger`
member and still reads. A mode switch leaves the ledger as it was, unless niwa
can't read the file and sets it aside (see **Writing** below).

**v1 and v2.** niwa writes `niwa.session-state/v2` when the file holds a fact
only v2 has: an `attribution` on the mode, `via` on an agent's change, an
`outside-resume` ledger entry, a checkpoint's `last_unattributed_at`, or
`hook_evicted_through`. A file with none of these stays
`niwa.session-state/v1`, and a v2 file that holds no v2 fact any more goes back to
v1 at niwa's next write. The hook's own write never takes it back, since the
hook prunes only while it adds an entry. A v1 file that holds a v2 fact is
unreadable. niwa refuses to write over
a file whose schema is newer than v2 and leaves it alone, rather than set it
aside. A reader should accept both versions, ignore fields it doesn't know,
and leave a file of a newer version alone. A program outside niwa that
appends `observe` entries keeps the version it found unless its own entry
needs v2, and must never write v2 fields into a v1 file.

niwa 0.55.0 is the oldest release that reads v2 and refuses, rather than sets
aside, a schema newer than its own. It's the floor for a downgrade: an older
niwa sets a v2 file aside on its next write, which loses the mode a person
set. A 0.55.0 niwa reads a v2 file but refuses to write it, so a retask, `niwa
mode set` and a resume with a prompt refuse on such a session until niwa is
upgraded again. A resume with no prompt writes no entry, so the file stops it
only when the session comes back under a new id. niwa never makes a `niwa watch`
review's file v2, so this doesn't stop a review.

A downgrade also affects the launch record, which carries the dispatcher's
`attribution` from this release on. 0.55.0 resumes and retasks such a
session only when its launch record carries no resumed-turn hook. Every
Claude Code session this release dispatches carries one, so 0.55.0 refuses
to resume or retask it (see the next paragraph), and a Codex worker can't be
resumed or retasked on either release. Its removal pass on a marked unit,
and `niwa retire`, read the launch record strictly, so they keep the unit
with the reason `launch record does not parse: json: unknown field
"attribution"`. When 0.55.0 does resume such a session under a new id, it rewrites the launch record and
moves the hold, both without the attribution; when it only lowers the
permission mode, it rewrites the launch record alone. Its `niwa wait set`
also replaces a hold with one that has no attribution. After the upgrade, a
missing attribution reads in the direction that holds. An interactive
dispatch mode whose dispatcher isn't recorded as an identified agent holds
as an unverified person's would. A hold with no attribution reads as one a
person asked for, so an agent can't clear it, its own session's included;
a person has to.

The resumed-turn hook changes what a downgrade to 0.55.0 does in two more
ways. First, a launch record written from the release after 0.55.0 carries
the hook under its settings document's `hooks` key, which 0.55.0's launch
record check doesn't admit. So 0.55.0's `niwa resume`, `niwa retask` and
the observer's wake refuse a worker this release dispatched, with state
word `invalid-record` and the line `launch record <id>: settings: key
"hooks" is not one dispatch emits`. A `niwa watch` continuation isn't
affected by this refusal: it works from the staged review record, not a launch record, and
a watch review session never carries the hook. Upgrading niwa again clears
the refusal; on 0.55.0 itself, the way on is to dispatch the work again.
Second, 0.55.0 reads the ledger without the hook's rules. It counts an
`outside-resume` entry as one of niwa's own, so a resumed turn reads there
as niwa's rather than unattributed, and an entry written beside niwa's own
relaunch can claim one more human-labelled turn inside its window. It
ignores `hook_evicted_through`, so a turn only that field covers reads on
0.55.0 as a person's, as it would with no hook at all. It ignores the
checkpoint's `last_unattributed_at` and saves no checkpoint to a v2 file.
On a host downgraded to 0.55.0 the hook runs that niwa, which records
nothing, so a resumed turn reads as it did before the hook existed.

**Writing.** A writer takes the lock file beside the state file,
`<session id>.lock`, with `flock`, reads the file, changes it and writes it
back by temp file and rename, as a 0600 file. niwa waits at most five seconds
for the lock, and a niwa command that can't take it refuses with
`concurrency`. Two writes don't: saving the activity checkpoint (below) never
fails its command, and the resumed-turn hook records nothing and exits 0. niwa
records its entry before it sends the prompt, so a prompt
it can't record is never sent. Readers take no lock. A file niwa can't read
(wrong owner or mode, not a regular file, bad JSON, an unknown schema or
`kind`) is set aside as `<session id>.json.unreadable` by the next mode switch or
ledger entry a niwa command writes, which starts an empty file. The mode, the
ledger and the checkpoint it held are gone from then on. A file of a newer
schema is never set aside: the write refuses and leaves it alone. Three writes
set nothing aside and leave either file where it is: a checkpoint save, the move
to a new id, which fails the resume, and the resumed-turn hook, which records
nothing. The wake pass checks the file first, and when niwa can't read it or it
is of a newer schema, [refuses the
wake](session-watcher.md#unusable-state-file) before it stops or sends anything.

**Claiming.** Claude Code labels a prompt a program delivers exactly like a
person's typing, so the ledger is how a reader tells them apart. Taking the
entries oldest first, each one claims the first human-labelled turn dated at
or after its `at` and no more than 120 seconds after it that no earlier entry
claimed, one turn per entry, and a claimed turn isn't a person's. An entry
whose window passed with no such turn claims nothing later. When one entry's
window holds two or more human-labelled turns the reader can't tell which one
was the program's, so `niwa sessions` reads the activity as `unknown` with
`ambiguous-claim` whenever the latest unclaimed turn is one of them, rather
than guess. A state file that is there but can't be read hides the ledger, so
a turn that would have been a person's reads `unknown` with `ambiguous-claim`
too, and an agent's `niwa mode set` on its own session records no
`in-session-turn`. A person's turn after every window, or before the delivery, is
unaffected. The session's opening turn (the dispatch prompt) is never claimed
or counted. After a compaction summary or a prompt with no label, the first
human-labelled turn isn't the opening one, and can be claimed or counted. A
person's answer to a permission prompt isn't a turn, so no entry
claims it, and it counts as activity even while the file can't be read; only
a human-labelled turn later than the latest answer reads `ambiguous-claim`
then.

An `outside-resume` entry claims in one of two ways. When a niwa entry (any
other kind) sits no more than 120 seconds before it, and no other
`outside-resume` entry has paired with that niwa entry, the two pair, taking
the oldest such niwa entry: the hook fired for niwa's own relaunch. The
`outside-resume` entry then opens no window of its own, and the turn its
partner claimed reads as unattributed rather than as niwa's. So one relaunch
claims one turn, and the hook never makes it read `ambiguous-claim`. An
`outside-resume` entry with nothing to pair with claims the next
human-labelled turn in its own window, as any entry does, and that turn reads
as unattributed. A niwa entry pairs at most once and `outside-resume` entries
never pair with each other, so a run of them can't leave a resumed turn
unclaimed. Last, `hook_evicted_through` stands for the entries the hook
dropped unproved: every turn no entry claims, dated at or before it plus the
120-second window, reads as unattributed. An unattributed turn is neither a
person's nor niwa's, since niwa can't tell who resumed the session. The
removal rule and the session watcher hold on it as they would on a person's,
except that the removal rule lets go of [a turn an agent's retask
sent](ephemeral-session-instances.md#a-turn-an-agents-retask-sent).

**The activity checkpoint.** niwa reads no more than a transcript's last
8 MiB, so a person's turn that a long session pushes out of that tail would
read `beyond-read`. The checkpoint carries it past the read. After its own
change, each of `niwa mode set`, `niwa wait set`, `niwa wait clear`,
`niwa stop`, `niwa retask` and `niwa resume`, and `niwa authority change` and
the wake pass once they have woken the session, reads the transcript under the
state lock, resolves the activity and the latest unattributed turn with the
ledger and the checkpoint already saved, and saves both as the checkpoint
when each is a time or `none`; an `unknown` result for either leaves the
saved one. The unattributed turn goes in `last_unattributed_at`, which makes
the file v2, so it survives once the turn has left the transcript's tail. Only a Claude session that
`niwa dispatch` started gets one, and a resume whose state move failed saves
none, since it refuses before the checkpoint. Saving it never fails the command: a busy
lock, an unreadable state file or a failed write is one warning line on
standard error, which the wake pass leaves out, and an unreadable file is left
as it is rather than set aside,
since reading past it would count niwa's own prompts as a person's. A
checkpoint matching the saved one's `scanned_size`, `last_person_at` and
`last_unattributed_at` writes nothing.

`niwa sessions` takes the activity in this order: a person's turn or answer
in the tail it read, under the claiming rule, wins; otherwise, when the tail
gives `beyond-read`, a checkpoint whose `scanned_size` lies inside the tail
(at or after where the read began, at or before the transcript's size) gives
its `last_person_at`, or `none` when it has none; otherwise the activity
stays `beyond-read`. A checkpoint from before the tail, or one larger than
the transcript, is ignored. `ambiguous-claim` is never replaced by a
checkpoint. The latest unattributed turn is taken the same way, from the
checkpoint's `last_unattributed_at`.

### The resumed-turn hook

Resuming a background session starts a turn Claude Code labels as a
person's, and when niwa didn't do the resuming, no ledger entry used to
claim it. So every Claude Code session `niwa dispatch` launches carries a
SessionStart hook in its launch settings document's `hooks` key, with the
matcher `resume`, that runs `niwa instance resumed-hook`. Claude Code applies
that document again when the job is resumed, by niwa (a retask, the observer's
wake, `niwa resume`) or by anyone else, and the hook records an `outside-resume`
entry dated at the resume. The claiming rule above then reads the turn the
resume carried, when it lands within 120 seconds, as unattributed and not as a
person's.

The hook doesn't record every resume. It writes nothing when:

- it recorded another resume less than 5 seconds before, with no entry between
  them;
- the state file can't be read, or is of a newer schema;
- another writer holds the state lock for more than five seconds;
- it finds no session niwa dispatched (below).

A resumed turn that no entry claims can read as a person's. While niwa can't
read the state file, one of a newer schema included, it reads `unknown` instead
(see **Claiming** above).

The hook runs the niwa on `PATH` first, and the niwa that dispatched the
session when `PATH` has none, so it follows upgrades. Its standard output
goes to `/dev/null`, since SessionStart adds a hook's output to the
session's context, and it prints nothing anyway. It never fails the session.
It finds the state file through the session mapping a dispatch wrote for the
resumed id, or for a session resumed under a new id through the resume tie,
which leads to the recorded id a prompted `niwa resume` writes its own entry
under before it moves the state. When neither names a session dispatch
started in that instance, the hook writes nothing: it never creates a state
file under an id no mapping holds. It never follows `NIWA_RESUMED_FROM`. A
Codex launch has no settings document and gets no hook, and a `niwa watch`
review session gets none either.

`outside-resume` entries don't count toward the 32 others niwa keeps, so they
never push those out. An entry less than 5 seconds after an `outside-resume`
entry, with nothing between them, is skipped, since the earlier one normally
claims the same turn. When the earlier one has already claimed a turn, no entry
covers the later resume. The hook bounds the rest in two ways. It drops an
`outside-resume` entry once the entry's claim window has passed and the session's
transcript shows that removing it changes how no turn reads. It reads that
transcript under the `.claude` directory of the home directory the account
database gives for the running user id, never one named by `HOME` or
`CLAUDE_CONFIG_DIR`. And when nothing proves an entry can go (the transcript isn't
there or can't be read, or the hook followed the resume tie) and the ledger
holds more than 256 `outside-resume` entries, the oldest go without proof, and
`hook_evicted_through` records the newest time of an entry dropped this way.
Readers then take every unclaimed turn up to that time plus the claim window
as unattributed, so a dropped entry never turns a resumed turn into a
person's. [What placement leaves
open](authority-grants.md#what-placement-leaves-open) lists what the hook
doesn't cover.

`niwa resume` admits a recorded settings document's `hooks` key only when it
holds exactly this hook, alone, as dispatch writes it, falling back to an
absolute, clean path whose base name is `niwa` or the running niwa's own
name. A record carrying anything else under `hooks`, the first-read guard
included, refuses `invalid-record` as before.

## The retask-turns file

The retask-turns file says who sent a session each message that went out with
`niwa retask`. With it, a program can tell a message another agent session sent
from one a person sent, which the ledger of [the session-state
file](#the-session-state-file) doesn't show. A follow-up sent to a `niwa watch`
review isn't in it. The file is there to prevent mistakes: any program of the
same user can change it, so nothing in it is proof.

**Location.** `<session id>.retask-turns`, beside the session-state file, a 0600
file. A program inside the session finds its own as
`$NIWA_SESSION_STATE_DIR/<its session id>.retask-turns`.

**Schema.** A JSON object, defined in `formats/retask-turns/v1.schema.json`:

| Field | Value |
|---|---|
| `schema` | `niwa.retask-turns/v1` |
| `session_id` | The session the messages were sent to, which the file is named for |
| `turns` | The newest 32 messages at most, the oldest first |
| `turns[].at` | The `at` of the message's `retask` entry in the ledger (RFC 3339). niwa copies the value and never reads the clock a second time, so the two are the same to the nanosecond, and a reader finds a ledger entry's sender by comparing them |
| `turns[].by` | Who asked for the message: `kind`, `session` and `evidence` |
| `turns[].by.kind` | `person`, `agent` or `unknown` (see below) |
| `turns[].by.session` | The id of the agent session. Left out when niwa couldn't name it, and for the other two kinds |
| `turns[].by.evidence` | A short phrase for people on what niwa went by. Its wording can change at any release, so don't match on it |
| `turns[].text_sha256` | The SHA-256, in lowercase hex, of the text as niwa handed it to Claude Code, with whatever niwa put ahead of the task. The text itself is never kept |

**What each kind means.**

- `person`: niwa read every process above the caller and found no agent session.
  The caller can be a command typed at a terminal, or a program with no
  terminal, such as a desktop app or a scheduled job. Of another user's process,
  and on macOS of a system program such as `/bin/zsh`, niwa reads the names only
  (see [Placing the caller](authority-grants.md#placing-the-caller)).
- `agent`: niwa found an agent session behind the caller, by the signs in [Who is
  calling](authority-grants.md#who-is-calling).
- `unknown`: niwa found no agent session, but couldn't read every process above
  the caller. A process that ends while niwa reads it counts as not read. Never
  take `unknown` for a person.

A job an agent session started and detached can be recorded as a person's, and a
message sent through a person's program counts as the person's, also when an
agent operates that program.

**When the sender isn't known.** A missing file means the sender isn't known, and
so does a `retask` entry in the ledger that no turn here matches. Neither says
that a person sent the message. It happens when an older niwa sent it, when the
record couldn't be written, when 32 newer messages have followed, and after the
session's id changed: niwa removes the file then, and doesn't carry it over to
the new id. The file holds only messages sent by `niwa retask`. A message niwa
sends itself when it wakes a session, and a follow-up to a `niwa watch` review,
have a `retask` entry in the ledger and no turn here. A prompt given to
`niwa resume` isn't in the file.

Like the ledger entry, a turn is written before the message goes out, so it
doesn't show that the message arrived.

**Versions.** Ignore a member you don't know. When a member is added, or the
meaning of one changes, the file gets a new version. A file an older niwa wrote
has no `schema` member and reads as version 1. Its turns follow the older niwa's
rules, so don't take `person` in such a file for a person. When niwa adds a turn
to it, it writes the older `person` turns as `unknown` and states the version, so
in a file with `schema`, `person` always means what it says above. In both kinds
of file, an older `unknown` can also be a person's program with no terminal, or
an agent session niwa now recognises, and an older `agent` a caller whose agent
variable was set but empty. An older niwa ignores the `schema` member, and leaves
it out when it next writes the file. niwa doesn't read a file that states a
version it doesn't know, and the next retask replaces it.

**Writing.** Only niwa writes the file, by temp file and rename, so a reader
takes no lock and never sees part of it. It is removed with the session-state
file.

## Reason words

A refusal's `reason` is always one of these words. An error that has no word
of its own gets `failed`, with the message in `detail`. The retask words are
the state words `niwa retask` already prints in its refusal line, unchanged.

| Word | Printed by | Meaning |
|---|---|---|
| `unknown-target` | retask, resume, stop, cleanup, retire, sessions, mode set, authority change | No session in the workspace in scope matches the target exactly, and every launch record in the store passed its file checks. For cleanup and retire, every session record in the workspace could be read too. This includes a session's old id after `niwa resume` re-keyed it, unless the command finds it in a record that still holds it |
| `ambiguous-target` | retask, resume, stop, cleanup, retire, sessions, mode set, authority change | More than one session matches the target |
| `not-dispatched` | retask, sessions, mode set, retire, cleanup, authority change, destroy, reset | The session wasn't started by `niwa dispatch`, such as a `niwa watch` review session, so it has no recorded mode or facts. A reaped or destroyed session gets this too: its launch record is kept for resume, but no session record written by dispatch is left. For `niwa destroy` and `niwa reset`, no session mapping or lineage entry records the instance an agent session named, so only a person destroys or resets it. The retask core gives it when the observer or `niwa authority change` names a `niwa watch` review, which only a follow-up or the wake pass may wake |
| `no-transcript` | sessions | `niwa sessions <target> --last-message` found no transcript to read: its session record names no instance, the account's home can't be read or `HOME` or `CLAUDE_CONFIG_DIR` names another, or the transcript is missing, isn't a regular file, isn't owned by the caller or can't be read |
| `no-message` | sessions | `niwa sessions <target> --last-message` read the transcript's last part and found no message from the session in it |
| `invalid-record` | retask, resume, stop, cleanup, retire, sessions, mode set | The launch record or the session record fails a check, or holds an id niwa won't pass to a command. A launch record that fails its file checks (one niwa can open, not a symlink, a regular file, yours, mode 0600) is never read, so niwa names it whenever it may be the target's: the target is its dispatch id, nothing else matches, or the session matched has a session record and no launch record that passes its checks. A follow-up to a `niwa watch` review gets it for a staged record with no launch options digest (until a `niwa watch` pass records one) or one niwa didn't write, no settings digest, no list of what the session may read, a list of variables to keep from commands that lacks a name niwa now always lists or no usable instance path, or one that changed while retask read it. A review refused over either list was staged by an older niwa and has to be discarded |
| `instance-gone` | retask, retire | The instance directory is gone |
| `instance-occupied` | retask, resume | Something other than the instance occupies its path |
| `transcript-gone` | retask, resume | No transcript of the session exists that niwa can accept as this worker's; `detail` names the folders niwa looked in, and any file it didn't accept |
| `transcript-dir-gone` | retask, resume | The session's transcript is there, but the directory it belongs to, a worktree since removed, is gone, so a wake wouldn't find it; `detail` names both |
| `hooks-missing` | retask, resume | The session can only be continued in a directory, such as a worktree, where the PreToolUse hooks the workspace configuration declares aren't all in force, or where its settings can't be read to tell; `detail` names the directory, what is missing and what installs it |
| `dir-not-trusted` | retask, resume | The session can only be continued in a directory, such as a worktree, that Claude Code won't start in, since its user configuration trusts neither that directory nor the repository it belongs to; `detail` names the directory and what gets it trusted |
| `job-entry-gone` | retask | Claude Code no longer lists the session |
| `state-unknown` | retask, resume, stop, cleanup, retire, mode set, wait clear, destroy, unprotect | niwa can't tell what state the session is in. retask also refuses with this word, before it wakes a session that reads busy or failed with no process listed, when it finds a running process of the session or can't tell whether there is one; the error says which. For cleanup and retire, this includes an instance that a damaged session record names or may name. It's also given for an instance whose launch record names a session that Claude Code still lists and that has no session record. For unprotect, it's given to an agent's session that didn't make the entry, while a session mapping or lineage entry of the workspace can't be read; the detail names the file. The wake pass also refuses a session with this word, and stops nothing, while its state file is damaged or from a newer niwa; the line it prints then names the file, and the session watcher guide says what repairs it |
| `held-for-person` | retask | The session set a hold with `niwa wait set`; retask leaves it alone until the hold is lifted |
| `hold-unreadable` | retask | The session has a hold record that is there but can't be read, so retask can't tell whether it asked not to be woken |
| `busy` | retask, watch decide | For retask, the worker is in the middle of a turn, or its job state reads that way while Claude Code shows no running process for it. In the second case waiting doesn't help and there is no turn to interrupt; the error names what wakes it. For watch decide, another niwa command holds the workspace's watch lock: nothing was recorded, so try again once it finishes |
| `policy-tightened` | retask | Under the permission mode current policy gives a new dispatch, the worker may not go on in its recorded one, and a wake can't give it another. The detail names both modes; continue the work with a new dispatch |
| `options-drift` | retask | The options Claude Code saved for the job differ from the launch record (the model and the session name aren't compared), or hold a --model retask can't carry into the wake. For a `niwa watch` review, the options saved for its session can't be read, don't pass the review's saved-options check, or don't match the launch options digest its staged record holds |
| `review-locked` | retask | A follow-up named a `niwa watch` review whose instance lock another command or program holds, or the platform has no file locking; nothing was sent and the review is as it was |
| `review-working` | retask | A follow-up named a `niwa watch` review whose session is in the middle of a turn; a follow-up is never queued and never interrupts a review's turn |
| `no-session-id` | retask | A follow-up named a `niwa watch` review whose staged record holds no session id, so there is no session to resume |
| `settings-drift` | retask | A follow-up named a `niwa watch` review whose instance settings differ from the settings digest its staged record holds, or whose settings the review's gate refused when it re-applied them, or whose instance one of niwa's checks refused, as over a login stored in a git configuration |
| `wait-clear-failed` | retask | A follow-up named a `niwa watch` review whose koto wait couldn't be ended, or couldn't be read, before its turn; nothing was sent, and the text isn't queued |
| `stray-session` | retask, resume | Another session is rooted in the instance |
| `open-elsewhere` | retask, resume | Another program has the session open; closing it in that program frees it |
| `concurrency` | retask, resume, stop, cleanup, retire, mode set, wait set, wait clear, authority change, kept clear | Another command or program holds the instance's lock, another niwa command holds the session's state lock, its authority record's lock or the kept set's lock, or the platform has no file locking. `niwa kept clear --due` also gives it when the kept set can't be read; nothing was removed. For resume, also another command that changed the session's launch record as this one started |
| `agent-unsupported` | retask, resume, stop, cleanup | The session's agent declares no way to do what was asked, or isn't one niwa knows |
| `build-forks` | retask | The Claude Code build is too old to continue a session in place, or can't be read |
| `stop-failed` | retask, stop | Claude Code's stop of the session failed |
| `settle-timeout` | retask, stop | The stop didn't take effect, or the job state didn't read done or stopped, within the settle bound |
| `copy-started` | retask | Claude Code started a copy instead of continuing the session; retask removed the copy |
| `copy-left` | retask | Claude Code started a copy and retask couldn't remove it |
| `copy-kept` | retask, resume | retask stopped a copy Claude Code started, or resume a job it couldn't finish re-keying, and left it in place, because the job directory its removal would delete holds unsaved work or couldn't be checked for it |
| `wake-unconfirmed` | retask | The wake ran but the listing never showed the same session running |
| `woke-with-drift` | retask | The wake continued the session, but its saved options now differ from the launch record |
| `usage` | every command | The command line is wrong: a missing, empty or extra argument, an argument that starts with a dash, an unknown flag or one whose value is missing or empty, or a prompt retask or resume can't pass on |
| `failed` | every command | An error with no word of its own; `detail` carries the message |
| `short-id-shared` | stop, cleanup | Another listed session shares the short id the stop or the removal would use |
| `session-running` | cleanup, retire | The session is still running; stop it first with `niwa stop` |
| `instance-shared` | cleanup, retire | Another session that exists, or might, uses the same instance |
| `instance-in-use` | cleanup | A live process is still using the instance |
| `held-by-program` | retask, resume, stop, cleanup, retire, destroy, reset | A program that hosts Claude Code holds a session in the instance or the session the command names, or began to register one a moment ago, or a holder record that may name the instance can't be read. Retask and resume give it before they stop or start anything. No flag waives it. The program ends its hold when it is done, and if the program is gone, a person ends it with `niwa hold end` |
| `protected` | cleanup, retire, destroy, reset | The workspace's list of protected instances names the instance, or niwa can't tell whether it does: the list can't be read, an older one that seems to be this workspace's hasn't been taken over, or the instance's own state can't be read while an entry matches no instance. Nothing is asked or removed. No flag waives it, for a person either. |
| `removal-gate` | cleanup | The workspace's before-removal gate refused, or its setting couldn't be read |
| `unpushed-work` | cleanup, destroy | The instance holds unpushed work or work the removal rule keeps it for; the refusal's `losses` lists it; for cleanup, its `detail` also names `niwa cleanup --discard-unpushed <target>` as what a session above the worker in its dispatch lineage, or a person from a terminal outside any agent session, runs to let the work go |
| `session-unrecorded` | cleanup | The workspace sets `confirm_session` and koto has no record of the session on this computer. A person at a terminal removes it anyway with `niwa cleanup --confirm <target>` |
| `session-unconfirmed` | cleanup | The workspace sets `confirm_session` and niwa couldn't confirm koto's record of the session, or Claude Code's record of the session is gone, so niwa can't tell whether it has a second id. A person at a terminal removes it anyway with `niwa cleanup --confirm <target>` |
| `session-two-ids` | cleanup | The workspace sets `confirm_session` and Claude Code's record gives the session two ids; `detail` ends with both. A person at a terminal removes it anyway with `niwa cleanup --confirm <target>` |
| `check-failed` | cleanup, destroy | No item is held, but a check couldn't run, so the instance was kept; the refusal's `removal_answer` is `could-not-check` and its `checks` lists each check that couldn't run. Run the command again |
| `cleanup-incomplete` | cleanup | Something is mounted in the instance, or niwa couldn't tell or couldn't begin the removal, and nothing was removed; a removal step failed partway through; or a linked worktree moved aside for Claude Code's removal of the session, by this cleanup or an earlier one, couldn't be moved or put back, or its journal can't be trusted; the refusal's `records` says what happened to each record, its `detail` names any worktree not back at both its paths, and under `--discard-unpushed`, once the instance's removal has started, its `losses` names the work the scan found |
| `inside-instance` | retire, kept clear | `niwa retire` was run from a reap's on-reap command, or with its working directory, or the working directory of a process it runs under, inside the instance it would remove. `niwa kept clear` was run from a dispatched session or a reap's on-reap command, or under a process whose working directory is inside an instance of the workspace, or niwa couldn't tell |
| `not-over` | retire | The over command's last answer for the unit was not over, and `--override-not-over` wasn't given |
| `no-terminal` | retire, cleanup, kept clear | `--override-not-over`, `niwa cleanup --confirm`, or `niwa kept clear` of an entry not yet due, needs a person to type a confirmation code, and niwa has no controlling terminal to ask on. `niwa cleanup --discard-unpushed` was given by a program with no controlling terminal and no agent detected; nothing was removed |
| `kept-entry-unknown` | kept clear | `niwa kept clear` was given an `<instance>/<entry>` name the kept set holds no entry for; nothing was removed |
| `not-confirmed` | retire, cleanup, kept clear | The code typed at the confirmation prompt didn't match, or nothing was typed; for cleanup, also a target that names another session by the time the code was typed |
| `workspace-unknown` | stop, cleanup, retire, workspace retry, sessions, mode set, authority change, kept clear | The workspace named with `--workspace` isn't in the registry, or its root isn't usable |
| `unbound-session` | wait set, wait clear, mode set, retire, stop, cleanup, sessions, instance state-path, destroy, reset | For `niwa wait set`, `CLAUDE_CODE_SESSION_ID` is unset, malformed or names no session that niwa dispatch mapped; for `niwa instance state-path`, `CLAUDE_CODE_SESSION_ID` is unset or malformed, so niwa can't tell which session is calling; for `niwa wait clear` and `niwa mode set`, the caller is an agent niwa can't identify by a caller key: it has none, or its key identifies no dispatched session; for `niwa retire`, `niwa stop`, `niwa cleanup`, `niwa destroy` and `niwa reset`, also when it has no key and its Claude Code session record names no keyless session niwa dispatch started |
| `has-dependants` | wait set | Sessions this one dispatched are still listed, so it hands its question up instead of holding |
| `reason-invalid` | wait set | The hold's reason is empty, over 512 bytes, or holds a control, line-break or format character |
| `session-context` | wait clear, mode set, retire, stop, cleanup, sessions, destroy, reset, kept clear | An agent session named a session outside its dispatch subtree: not itself and not one it dispatched, directly or through the sessions it dispatched; for `niwa retire`, also an agent that asked for `--override-not-over`, which only a person may give; for `niwa cleanup`, also an agent that asked for `--confirm` where there was something to confirm; for `niwa destroy` and `niwa reset`, an agent session that named an instance one of whose sessions is outside its subtree, or for `niwa destroy` the whole workspace, which only a person destroys; for `niwa kept clear`, an agent session that named an entry not yet due, which only a person clears |
| `caller-unplaced` | mode set, wait clear, retire, stop, cleanup, sessions, authority change, dispatch, destroy, reset, kept clear, watch review open, watch review edit | niwa can't place the caller: nothing marks it an agent, but an ancestor couldn't be read or it has no controlling terminal, so the act is refused; for `niwa authority change` and `niwa dispatch --pass-on`, only an agent session niwa can't match to one it dispatched, since a caller with no agent detected is a person there, with a terminal or without; for `niwa stop` and `niwa cleanup`, only a caller with a sign of an agent, such as `CODEX_THREAD_ID`, that niwa can't place, or one with no terminal whose use couldn't be recorded in `~/.niwa/unattended.log`, since any other is a person there too; for `niwa cleanup --confirm`, also a caller at a terminal with a process above it that niwa couldn't read, where there was something to confirm; for `niwa destroy` and `niwa reset`, a caller whose one mark is that it has no terminal goes through as a person instead when the account's `~/.config/niwa/config.toml` lists the command in `[global] unattended_person_commands` and neither `HOME` nor `XDG_CONFIG_HOME` names a directory elsewhere, and the refusal names that key; for `niwa watch review open` and `edit`, a caller that runs in an agent session, or may, and that niwa can't identify, such as an interactive chat at the workspace root or a Codex chat, while a program whose one mark is that it has no terminal goes through |
| `target-unusable` | authority change | The session has no authority record `niwa authority change` can change: its records name no usable dispatch id or instance, the workspace root's copy is missing, unreadable or malformed, a later niwa wrote it, its instance belongs to another session by now, the record that says which session it belongs to can't be read, or the change would take it past the size limit; nothing changed |
| `self-change` | authority change | A session asked `niwa authority change` to change its own authority, adding or removing alike; nothing changed |
| `not-dispatcher` | authority change | A session asked `niwa authority change` to change a session it didn't dispatch directly, as the parent dispatch id in the target's record at the workspace root names it: a grandchild, a sibling's child or a session a person started; nothing changed |
| `past-ceiling` | authority change | `niwa authority change` was asked to add an authority outside the workspace's grant ceiling, or to move a session to a level wider than the level ceiling; the detail names each and the ceiling's source, and nothing changed |
| `past-changer` | authority change | A dispatcher session asked `niwa authority change` to add an authority it doesn't hold, or to move its child to a level wider than its own; the detail names each, and nothing changed |
| `past-dispatcher` | authority change, dispatch | `niwa authority change` was asked to add an authority the target's dispatcher doesn't hold, or to move it to a level wider than that dispatcher's, or past the root share for a session no other session dispatched; or `niwa dispatch --pass-on` or `niwa authority change --add-pass-on` was asked to give a pass-on right the dispatcher (or the root share) doesn't hold; the detail names the dispatcher's session, and nothing changed or launched |
| `person-only` | authority change, dispatch, watch, watch discard | An agent session asked for what only a person does: to give the pass-on right, or to run niwa watch --once, which a schedule runs too, or niwa watch discard, whether or not niwa can identify the session; nothing was written, launched, staged or discarded |
| `person-turn-required` | none | No command gives it now. An earlier `niwa mode set` gave it for a switch to `interactive` inside a session in a turn niwa couldn't tell a person typed; it stays in the set so documents from that niwa still parse |
| `person-set` | mode set, wait clear | An agent tried to release what a person asked for: to switch a session to `auto` off an `interactive` mode a person asked for, or to lift a hold a person asked for. A mode or hold with no record of who set it reads as a person's. Only a person can release it |
| `detach-required` | dispatch | `--json` was given without `--detach`; dispatch created nothing |
| `session-unknown` | dispatch | The worker was launched but niwa couldn't identify its session; the refusal's `session` names the dispatch id and the instance, which the rollback has already removed unless it said on standard error that it kept it |
| `disk-floor` | dispatch | Free disk on the workspace's volume is under this machine's launch floor; dispatch created nothing |
| `environment-unusable` | dispatch, resume, retask | The `--environment` document, a PATH or plugin directory it names or the launch record holds, or a declared plugin's copy can't be used, or the agent can't carry one; dispatch's rollback removes any instance it made, and resume and retask restore, launch, stop and wake nothing |
| `workspace-untrusted` | dispatch | Claude Code trusts neither the workspace root nor a directory above it, and the workspace doesn't set `[claude] trust_instances`, so Claude Code would refuse the worker; no instance was created. The detail names the root and what a person runs to trust it |
| `github-api-url-invalid` | dispatch, resume, workspace make, workspace retry | `NIWA_GITHUB_API_URL` is set but isn't an https URL naming a host, free of a user, a password, a query, a fragment and control, format and line-separator characters, so niwa won't send GitHub a request there; nothing was made or changed |
| `global-config-unreadable` | workspace list, sessions | niwa's global config can't be read |
| `global-config-invalid` | workspace list, sessions | niwa's global config doesn't parse, or it is past niwa's limits on size and nesting |
| `folder-missing` | workspace check | The folder doesn't exist or isn't a directory |
| `mid-refresh` | workspace check, sessions | The workspace was left partway through a configuration refresh |
| `not-workspace-root` | workspace check | The folder is inside a workspace but isn't its root; the refusal's `root` names the root |
| `not-in-workspace` | workspace check, retask, resume, stop, cleanup, retire, sessions, dispatch, workspace retry, instance state-path, kept clear | The folder, or for the other commands the working directory, isn't in any workspace; stop and cleanup give it only when `--workspace` wasn't given |
| `config-unreadable` | workspace check, authority change | The workspace configuration can't be read |
| `config-syntax` | workspace check | The workspace configuration isn't valid TOML |
| `config-invalid` | workspace check | The workspace configuration fails niwa's checks, or it is past niwa's limits on size and nesting |
| `repos-empty` | workspace make | No `--repo` was given |
| `name-invalid` | workspace make | The workspace name breaks the name grammar |
| `repo-name-invalid` | workspace make, workspace retry | A name given with `name=`, or for a retry the repository's name in the workspace configuration, breaks the name grammar |
| `derived-name-invalid` | workspace make | The name derived from a URL breaks the name grammar; give one with `name=` |
| `group-name-invalid` | workspace make, workspace retry | A group given with `group=`, or for a retry the repository's group in the workspace configuration, breaks the name grammar |
| `repo-name-duplicate` | workspace make | Two repositories are given the same name |
| `derived-name-duplicate` | workspace make | Two repositories end up with the same name, at least one of them derived from its URL |
| `url-empty` | workspace make | A `--repo` value has an empty URL |
| `url-credentials` | workspace make, workspace retry | A URL carries a password, or an `http` or `https` URL carries user information or a query string |
| `url-invalid` | workspace make, workspace retry | A URL has a shape that could make git run a command: it starts with `-`, uses a `<helper>::` transport, holds whitespace or a control character, or names an SSH host that starts with `-` |
| `folder-invalid` | workspace make | The folder path holds a control character, is a symlink, or isn't a directory |
| `folder-not-empty` | workspace make | The folder holds an entry, a hidden one included, or another make claimed it first |
| `folder-in-workspace` | workspace make | The folder is inside an existing workspace |
| `folder-in-instance` | workspace make | The folder is inside an existing instance |
| `name-registered` | workspace make | The workspace name is registered at another root |
| `instance-unknown` | workspace retry | No instance of the workspace has that name, or its state can't be read; pass the instance name, not a path |
| `instance-locked` | workspace retry, watch review open, watch review edit | Another command or program holds the instance |
| `repo-unknown` | workspace retry | The instance's configuration lists no repository of that name |
| `repo-cloned` | workspace retry | The repository is already cloned |
| `repo-path-occupied` | workspace retry | The repository's directory exists and isn't empty, or it or its group directory is a symlink |
| `not-eligible` | watch decide | The caller isn't the developer at a terminal: it runs in a staged session or inside a staged instance, in a session a niwa launch started, or niwa can't tell |
| `not-waiting` | watch decide | The staged session has no open question addressed to it, or koto can't read one |
| `stop-unconfirmed` | watch decide | niwa can't confirm the staged session stopped: the process listing failed, or a process still uses its instance or koto store |
| `store-tampered` | watch decide | The staged instance's settings changed, or its koto store holds a link, a hard-linked or non-regular file, a denied name, or a decision or answer niwa didn't record |
| `staged-earlier` | watch decide | An older niwa staged the session, and its settings aren't the ones this niwa requires; they are as they were staged. Read the draft. Move it out of the instance if you want to keep it, or delete it. Then have a person run niwa watch discard with the session's handle, from a terminal. If it keeps the session, the line it prints says why |
| `copy-limit` | watch decide | The koto store or the exported docs/ tree is over 4096 entries or 64 MiB |
| `koto-failed` | watch decide | koto is missing or outside the supported versions, or a koto command failed, timed out or printed what niwa can't read |
| `already-decided` | watch decide | The staged document was decided already; decide finished any step left undone and recorded no new decision |
| `draft-unreadable` | watch draft, watch review open | The review's draft file is there but can't be read; nothing of it is printed, and the command exits 8 |
| `draft-missing` | watch review open, watch review edit | The review's instance holds no `watch-review-draft.json` yet; for edit, no copy has been captured, and edit never captures one |
| `draft-unsafe-path` | watch review open, watch review edit | The draft isn't a file niwa copies: a link, a hard link, a directory or other special file, a file outside the review's instance or not owned by the user, or one larger than 1 MiB; for edit, the file the editor saved is a link, a hard link or not the user's; nothing was written |
| `draft-invalid` | watch review open, watch review edit | The draft isn't a `niwa.review-draft/v1` document for the commit under review, holds a character outside the allowlist, or is over a cap; the detail names the field, and for a character its line and column, and nothing was written |
| `draft-not-current` | watch review open, watch review edit | The draft or its captured copy may not be for the commit under review: the review was continued or staged by an older niwa, the copy is of an earlier commit, the review session is still working or niwa can't tell, or the copy changed while edit's editor was open; the detail says which and what to do |
| `caller-in-staged-instance` | watch review open, watch review edit | The command runs in a staged session, in or under a staged instance, or in a `niwa watch` review's own session, or niwa can't rule that out because the processes above it, the working directory or a staged record can't be read |
| `release-not-merged` | release add | The pull request the proof names isn't merged; nothing was recorded |
| `release-commit-not-in-pr` | release add | The item's commit isn't in the history of the pull request's last head, the forge doesn't know it, or it was already in the pull request's base; nothing was recorded |
| `release-wrong-base` | release add | The pull request was merged into a branch other than its repository's default branch; nothing was recorded |
| `release-other-repository` | release add | The pull request was merged into a repository that is neither the one the workspace configuration names for the item nor its fork parent; nothing was recorded |
| `release-proof-invalid` | release add | `--pr` is neither a pull request URL nor a pull request number; nothing was recorded |
| `release-unchecked` | release add | niwa couldn't check the proof (the cause is `not-github`, `access-denied`, `not-found` or `forge-error`), or the workspace configuration can't be read; nothing was recorded. `--unchecked` records the release as unchecked for the one item named |
| `release-item-unknown` | release add, release list, release withdraw | The target names no instance, or the instance has no such branch or detached HEAD, holds no release of it to withdraw, or records no creation time, or the item's names aren't ones niwa takes |
| `release-not-authorized` | release add | The release authorizer refused the caller before the forge was asked; nothing was recorded |
| `release-inside-instance` | release add, release withdraw | release add or withdraw was run from inside an instance of the workspace, from a dispatched session or a reap's on-reap command, or under a process whose working directory is inside one, or niwa couldn't tell; nothing was changed |
| `release-unwritten` | release add, release withdraw | The instance's release file couldn't be written; the releases it held before are as they were |
| `release-api-url-invalid` | release add | `NIWA_GITHUB_API_URL` is set but isn't an https URL naming a host, free of a user, a password, a query, a fragment and control, format and line-separator characters, so release add won't send the GitHub token there; the forge wasn't asked and nothing was recorded, `--unchecked` or not |
| `removal-record-unwritten` | destroy, cleanup, worktree destroy | The removal record of what the removal lets go couldn't be written, so nothing was removed: destroy and cleanup keep the instance, and worktree destroy keeps the branch |

From `watch decide`, `busy` means a watcher pass held the workspace's watch
lock for the whole 60 seconds decide waits for it; nothing was recorded.

The name grammar, for a workspace name, a repository name and a group: letters,
digits, `.`, `_` and `-`, starting with a letter or a digit, and never `.git`
or `.niwa` in any case. A name derived from a URL is its last path segment
without a trailing `.git`.

When several refusals apply at once, a command returns one of the applicable
words. Which one isn't part of the contract.

## Removal answers by reason

A refusal that keeps an instance carries `removal_answer` (see [niwa.refusal/v1](#niwarefusalv1)). This table gives the answer each reason that keeps an instance stands for. `held` means named items are held; `could-not-check` means a named check couldn't run, so nothing was found and a retry is the way out. The answer of `removal-gate` depends on the case: `held` when the gate refused with a reason, `could-not-check` when it timed out, wasn't started because a secret it lists has no value (the detail names the keys and why), or its setting couldn't be read. So does the answer of `state-unknown`: `held` when cleanup's check of the session's job directory found a link or a directory other accounts can write to, and `could-not-check` when a check couldn't finish. The answer of `held-by-program` is `held` for a hold niwa could read and `could-not-check` for a record it couldn't. The answer of `cleanup-incomplete` is `held` when cleanup found something mounted in the instance before it removed anything, and `could-not-check` otherwise. A path that holds no instance state carries no answer, since nothing was found there.

| Reason | Answer |
|---|---|
| `session-running` | `held` |
| `instance-shared` | `held` |
| `instance-in-use` | `held` |
| `short-id-shared` | `held` |
| `unpushed-work` | `held` |
| `session-unrecorded` | `held` |
| `session-two-ids` | `held` |
| `session-unconfirmed` | `could-not-check` |
| `check-failed` | `could-not-check` |
| `concurrency` | `could-not-check` |
| `cleanup-incomplete` | `held` or `could-not-check` |
| `removal-record-unwritten` | `could-not-check` |
| `state-unknown` | `held` or `could-not-check` |
| `held-by-program` | `held` or `could-not-check` |
| `protected` | `held` or `could-not-check` |
| `removal-gate` | `held` or `could-not-check` |

## Row states

A listing row's `state` is one of these. They describe a row, not a refusal:
a row in any of them doesn't fail the listing.

| Word | Meaning |
|---|---|
| `ok` | The root holds a workspace niwa can read |
| `root-missing` | The root path doesn't exist |
| `root-unreadable` | The root path exists but can't be read |
| `mid-refresh` | The workspace was left partway through a configuration refresh; niwa reports it and doesn't restore it |
| `not-a-workspace` | The root no longer holds a workspace |
| `sessions-unreadable` | The workspace's session records can't be read; its sessions are missing from the listing |

## Unit states

A `unit` object's `state` in `niwa list --json` is one of these. The first
four are a stopped unit nobody retired, the ones the dispatch line counts.

| Word | Meaning |
|---|---|
| `not-over` | The session stopped and the over command said the work isn't over |
| `unknown` | The session stopped and the over command's answer was unknown, or it said over and no mark could be written |
| `no-command` | The session stopped and the workspace has no `[session.over]` command to ask |
| `not-asked` | The session stopped and the pass didn't ask, for the reason in `skipped` |
| `retired` | A valid mark retires the unit and something kept it; `kept_by` or `disagreement` says what |
| `kept` | The unit's session is gone, or it has none, and a check or step kept it |
| `not-reached` | No pass has reached the unit yet in time |

## Over states

The `state` of a `niwa.verdicts/v1` unit's `over` object is one of these.

| Word | Meaning |
|---|---|
| `asked` | The over command ran for the unit; `answer` says what it answered |
| `no-command` | The unit is stopped with no valid mark, and the workspace has no `[session.over]` command, so no process started |
| `working` | The unit's session is working, so it wasn't asked |
| `marked` | The unit carries a valid mark its ledger vouches for, so it wasn't asked; `mark` is that mark |
| `not-asked` | The unit is stopped with no valid mark and wasn't asked, for the reason in `note`: the dispatch-retain marker holds it, the preview's time ran out, or a reap wouldn't ask it either |

## Verdict item kinds

The `kind` of an item on a `niwa.verdicts/v1` `scan` or `forge` check is one of these, the scan's own words (see the `kind` of a `niwa.cleanup/v1` loss).

| Word | Meaning |
|---|---|
| `dirty` | Modified or staged files in a working tree, a linked worktree's included |
| `untracked` | Files git isn't tracking |
| `unpushed` | A branch whose commits the remote no longer holds in full, and that no default branch holds |
| `local-only` | A branch no remote branch holds and no default branch contains |
| `unlanded` | A branch whose pull request merged or closed without its commits landing (a `forge` check) |
| `unverified` | A branch whose durability couldn't be checked (a `forge` check) |
| `scan-error` | Something the scan couldn't read, or a linked worktree niwa won't remove on its own |
| `stash` | Stash entries |
| `detached` | A detached HEAD with commits no local branch holds |
| `external-wt` | A linked worktree outside the instance |

## Lookup stop reasons

The `reason` of a `niwa.verdicts/v1` document's `lookups_stopped` is one of these.

| Word | Meaning |
|---|---|
| `rate-limit` | GitHub answered with a rate limit, a secondary one included |
| `credentials` | GitHub refused the login |
| `limit` | The run reached niwa's own limit of 300 requests |

## Steps

A progress line's `step` is one of these. A make run reports `config`,
`register`, `clone` and `content`, in that order; a retry reports `clone`,
`content` and `state`.

| Word | Meaning |
|---|---|
| `config` | Writing the workspace configuration and the root's state |
| `register` | Writing the registry entry |
| `clone` | Reading the configuration, sorting the repositories, preparing shared history and cloning |
| `content` | Everything installed after the clones, instance-level files included, and the instance's state on a make run |
| `state` | A retry's update to the instance's state |

## Outcomes

A repository's `outcome`, on a `repo-finished` line and in a result's `repos`.
These describe a repository, not a refusal, so `failed` here isn't the reason
word.

| Word | Meaning |
|---|---|
| `cloned` | The repository is cloned |
| `failed` | The clone failed; `reason` says why |
| `not-tried` | A retry's result only: the repository isn't cloned and this retry didn't try it |

## Clone reasons

A failed repository's `reason`. They aren't refusal reasons and never appear in
a `niwa.refusal/v1` document.

| Word | Meaning |
|---|---|
| `unreachable` | The repository wasn't found, or access to it was refused |
| `network` | The host couldn't be reached |
| `other` | Any other failure |

niwa picks the word from the error lines git printed, ignoring case, and checks
`unreachable` first, then `network`:

- `unreachable`: a local path or `file://` URL with nothing there, a
  repository the host says isn't found, HTTP 401, 403 or 404, credentials the
  host rejected, a credential prompt the unattended run cut off, and an ssh
  key the host refused.
- `network`: a host name that doesn't resolve, a refused connection, a port
  nothing listens on, an unreachable network and a timed-out connection.
- `other`: anything else, a path that exists but isn't a repository included,
  and a repository's folder that held something already, which niwa left alone.

A failed repository's `detail` is display text, not part of the contract: a
program must not parse it or branch on it. It's the last error line git
printed, or, for a folder that held something already, niwa's own message naming
the folder and what to do. Either has the user information cut from every URL in
it and escape sequences and format characters removed, and is cut to 300 bytes.
It's left out when that leaves nothing, or leaves a line that still holds a
control character.

## Wake unknown reasons

A line of `niwa wake log` whose `event` is `unknown` names a dispatched
session the wake pass didn't wake while a `checks` item of its koto wait
couldn't be decided. Its `reason` is one of these words; with several
unknown items, the first in the wait's order gives it. They aren't refusal
reasons and never appear in a `niwa.refusal/v1` document, though
`config-unreadable` is spelt the same as one. `niwa wake status` shows the
same word for a session whose last log line is `unknown`.
[The session watcher guide](session-watcher.md) says what to do about each.

| Word | Meaning |
|---|---|
| `ref-invalid` | The item's ref isn't exactly `https://github.com/<owner>/<repo>/pull/<n>` |
| `repo-outside-workspace` | The pull request's repository isn't one the session's workspace declares |
| `config-unreadable` | The session's workspace configuration can't be read, so its repositories can't be told |
| `api-url-invalid` | `NIWA_GITHUB_API_URL` is set but isn't an https URL naming a host, free of a user, a password, a query, a fragment and control, format and line-separator characters, so the pass made no GitHub request |
| `no-token` | No GitHub token could be found on the host |
| `rate-limited` | The forge's rate limit was reached, or the last answer left under 20% of it before its reset |
| `forbidden` | The forge refused the read: a 401, a 403 that isn't a rate limit, or another 4xx |
| `not-found` | The forge answered 404 or 422 for the pull request or its head |
| `server-error` | The forge answered 5xx, or the request failed before an answer |
| `timeout` | A request passed its 10 seconds, or the pass's 60-second budget was spent |
| `response-unreadable` | An answer was over 8 MiB, didn't parse, or lacked what the read needs |
| `check-not-listed` | A check the item names isn't listed by the check runs, the jobs or the combined status, the item names none, or it names `*` and nothing is listed |
| `checks-invalid` | The item names `*` beside another check; `*` stands for every check and has to be the only name |
| `read-limit` | The pass had already read 10 pull requests or made its 30 GitHub requests, or ran out of requests part way through this pull request's read |
| `spacing-unavailable` | The pass couldn't keep its forge reads spaced, so it made no GitHub request: the forge stamp is there and can't be read, it can't be written, or this host's files can't be locked |

## Wake hold reasons

A wake record's `reason`, the `reason` of a `niwa sessions --json` row's
`wake` object, and the `reason` of a `niwa wake log` line whose `event` is
`held`, `refused` or `deferred` is one of these words, or one of retask's
[reason words](#reason-words), carried from the retask path the wake runs
through: any of them on a `refused` line, and for a `niwa watch` review
`no-session-id`, `invalid-record`, `options-drift` or `settings-drift` on its
record and its `held` line too. Any session's record and `held` line may
carry `transcript-dir-gone`, `hooks-missing` or `dir-not-trusted`: retask's
refusals that no later pass clears on its own, each held and alerted. A
`sent-unconfirmed` record of a session the wake stopped live carries
`dir-not-trusted` when Claude Code refused to start it again in its
directory, so its turn is saved for its next start. The words in the table
never appear in a `niwa.refusal/v1` document. `niwa wake status` shows the
same word, and for `switch-off`, `running`, `running-overdue`, `kept-up`,
`kept-up-overdue`, `quiet-period`, `stopped-on-purpose`, `release-unknown`,
`wake-limit`, `unit-over`, `head-moved`, `pull-closed`, `not-armed`, `own-task`,
`stops-blocked`, `turn-unconfirmed`, `attached`, `attached-overdue`,
`attach-unknown`, `attach-unknown-overdue` and those four what releases the hold or
what the owner can do; for a spent `outcome-lost` record, that `niwa retask`
delivers the lost turn. For `running-overdue`, `kept-up-overdue`, `attached-overdue`, `attach-unknown-overdue`,
`wake-limit`, `outcome-lost`, `turn-unconfirmed` and the three held retask
words it also says how the alert to a person stands. A record also carries
`stopped_live` when the wake stopped the session while it was live and idle,
and `cut_short` when a message reached the session between the last read and
that stop; a `niwa wake log` line carries the same two. [The session watcher
guide](session-watcher.md) says more about each.

| Word | Meaning |
|---|---|
| `switch-off` | The wake pass is off on this host; the first pass after a person runs niwa wake on sends the wake |
| `running` | The session is live and idle with a met item, and the wake pass won't stop it: it is a niwa watch review, its job state doesn't state both in-flight counts at 0, or the switch was turned on under older terms that don't allow the stop. It is woken once its process ends. A live busy session, and a live waiting one whose dialog the wake may not clear, is refused with this word and holds nothing |
| `running-overdue` | The session has been held running for the same wait for 6 minutes, three of the pass's intervals, with an item still met; a person is alerted over the alert route while the wake switch is on |
| `kept-up` | The session's turn is over and only a background shell or Monitor keeps its process up, so Claude Code lists it busy; the wake pass never stops it, since the stop would kill that task, and wakes it once its process ends |
| `kept-up-overdue` | The session has been held kept-up for the same wait for 6 minutes, three of the pass's intervals, with an item still met; a person is alerted over the alert route while the wake switch is on |
| `already-woken` | The session's wake record shows this wait woken already: claimed, delivered, sent-unconfirmed or spent |
| `outcome-lost` | A run claimed the wait and ended before it settled; the wait is spent and gets no wake |
| `wait-changed` | Read again under the lock, the session's wait is no longer the one the pass read |
| `not-met` | Read again under the lock, no item of the wait is met |
| `cant-tell` | niwa can't tell something the wake needs: the wait, when a person last typed in the session (its transcript can't be read, or may hold a newer turn further back than niwa reads), or, for a niwa watch review, its pull request's head or the sandbox posture its settings are checked under |
| `record-unreadable` | The session's wake record can't be read or written |
| `stopped-on-purpose` | Somebody stopped the session with niwa stop, and nobody has taken it up again since; a turn a person types in it, their answer to a permission prompt, niwa retask or niwa resume releases the hold |
| `release-unknown` | Somebody stopped the session with niwa stop, and niwa can't tell whether anybody has taken it up again since: something after the stop doesn't say who sent it, or the session's transcript or ledger can't be read or doesn't reach back to the stop. What releases stopped-on-purpose releases this hold too |
| `stop-note-unreadable` | The session's stop note is there and can't be read, so niwa can't tell whether niwa stop stopped it; the wake is refused, nothing is held, and nothing is stopped or woken until the note can be read or is gone |
| `wake-limit` | The session has been woken 10 times since a person last typed in it; their next turn releases the hold. A person is alerted over the alert route while the wake switch is on |
| `quiet-period` | A person typed in the session within the last 15 minutes, or may have: in a turn niwa can't tell from its own prompt, or in an entry it can't count. The hold ends 15 minutes after that turn, or after the latest time the entry may have been written |
| `unit-over` | The session's instance carries a valid over mark; the removal takes the unit from there |
| `pass-full` | All 8 of the pass's send slots were taken; the next pass sends this one first |
| `head-moved` | The session is a niwa watch review, and its pull request's head is past the commit the review was dispatched for; niwa watch continues the review at the new head |
| `pull-closed` | The session is a niwa watch review, and its pull request is merged or closed; the hold ends if the pull request is opened again |
| `not-armed` | A session waiting on a person's answer to a question dialog whose need was settled elsewhere, on a host no person armed with niwa observe arm; the wake clears such a dialog only on an armed host, and holds it until then |
| `own-task` | The session is waiting on a question dialog the wake could clear, but its wait holds a task item that hasn't ended, and stopping the session would end that task; the hold is released when the task ends |
| `stops-blocked` | The session is live and idle with nothing in flight, but an earlier stop on this host left a session whose turn wasn't confirmed, so the wake pass stops no more running sessions until a person runs niwa wake on again; sessions that have ended are still woken |
| `turn-unconfirmed` | The wake pass stopped the session while it was live and idle, and couldn't confirm it took its turn before anything was sent; a person is alerted whatever the switch says, no more running sessions are stopped on the host, and since the turn may have arrived no pass sends this wait to the session again until a person runs niwa wake on |
| `attached` | The session is live and idle with nothing in flight, and a claude attach process for it is running; the wake pass never stops a session with a terminal attached, writes no stops block and alerts nobody for it, and stops and resumes the session once the terminal closes |
| `attached-overdue` | The session has been held attached for the same wait for 6 minutes, three of the pass's intervals, with an item still met; a person is alerted over the alert route once per hold, and the alert suggests neither ending nor retasking the session, which would lose text typed into the terminal and not sent |
| `attach-unknown` | The session is live and idle with nothing in flight and no claude attach process for it is found, but Claude Code's status record for its process doesn't read unwatched true: the field is absent or false, the record can't be read or names another session, the session is listed with no pid, or the process search failed; niwa can't tell whether a terminal is attached, so it doesn't stop the session, and the record's attach_read says what was read |
| `attach-unknown-overdue` | The session has been held attach-unknown for the same wait for 6 minutes, three of the pass's intervals, with an item still met; a person is alerted over the alert route once per hold, and the alert suggests neither ending nor retasking the session |
| `wait-cleared-unsent` | The session is a niwa watch review whose koto wait was ended for a turn that wasn't sent; the wait is spent, isn't counted towards the wake limit, and a person is alerted to send the turn by hand with niwa retask |
| `wait-clear-unknown` | The session is a niwa watch review whose koto wait niwa tried to end for a turn that wasn't sent, and koto couldn't say whether it ended; the wait is spent, isn't counted towards the wake limit, and a person is alerted |
| `own-words` | The session is a niwa watch review, and a person answered its need in their own words, which niwa doesn't pass on; a person is alerted with the follow-up command, and a delivered follow-up is the review's turn |
| `answer-mismatch` | The session is a niwa watch review, and its need's question or the answer's option isn't in the form niwa raised it, so niwa doesn't pass the answer on; a person is alerted with the follow-up command, and a delivered follow-up is the review's turn |
| `koto-unreadable` | The session is a niwa watch review, and koto's list of its needs can't be read when its wake is due; nothing is cleared or sent, the next pass tries again, and after 6 minutes a person is alerted |

## Wake alerted lines

A line of `niwa wake log` whose `event` is `alerted` is one try of an alert
the wake pass sent a person over the alert route. Its `reason` is the
alert's kind, spelt as the hold reason it follows: `running-overdue`,
`kept-up-overdue`, `attached-overdue`, `attach-unknown-overdue`, `wake-limit`, `outcome-lost`, `turn-unconfirmed`,
`transcript-dir-gone`, `hooks-missing` or `dir-not-trusted`, or
`turn-saved` for a session the wake stopped live whose turn Claude Code
refused to start in an untrusted directory and saved for its next start,
or `block-unwritten` for either of those stops when the stops block
couldn't be written, so a later pass may stop running sessions again, or
for a niwa watch review `wait-cleared-unsent`, `wait-clear-unknown`,
`own-words`, `answer-mismatch` or `koto-unreadable`.
`running-overdue`, `kept-up-overdue`, `attached-overdue`, `attach-unknown-overdue`, `wake-limit`, the three held retask
words and `koto-unreadable` are sent only while the wake switch is on; the
others are sent whatever the switch says, since each reports something that
already happened: a wake claimed, or a session stopped, while the switch was
on, a review's wait ended with no turn sent, or a person's answer that
didn't reach the review. Its `wait_id` is the session's wait, and its
`outcome` is one of these words. A line never names the route's URL or
token. [The session watcher guide](session-watcher.md) says when each kind
is sent and what to do about each fault.

| Outcome | Meaning |
|---|---|
| `sent` | The route took the alert; it isn't sent again for the same key |
| `unreachable` | No answer could be had from the route; the next pass tries again, up to 3 tries in all |
| `timed-out` | The route took longer than 5 seconds; the next pass tries again, up to 3 tries in all |
| `refused` | The route answered with an error status or a redirect; the alert isn't tried again |
| `credential-missing` | The route file couldn't be used; the alert isn't tried again |
| `route-changed` | The send refused the alert as built under an older route; the alert isn't tried again. A wake alert always withholds text, so this shouldn't occur |

## Stop causes

A `decision` line of `niwa observe log` about a dispatched session that
stopped, or that stands idle on an error, has a `cause`: one of these words.
No other line has one. Some words are listed ahead of the code that writes
them, and say so. [The session watcher
guide](session-watcher.md#stopped-and-stalled-sessions) says how each is
told.

| Word | Meaning |
|---|---|
| `stopped-on-purpose` | Somebody stopped the session with niwa stop, and nobody is known to have taken it up again since |
| `retask-stopped` | A niwa retask stopped the session to wake it, and no turn is known to have come since |
| `handover` | The stop handed the session's work to a successor; no line carries it yet |
| `context-full` | The session ran out of context; no line carries it yet |
| `stalled-on-person` | A turn ended on an error while a person's answer was owed to the session |
| `waiting-on-person` | The session stopped while a person's answer was owed to it, and its last turn didn't end on an error |
| `usage-limit` | The session hit a usage limit, with a reset time niwa can read |
| `reset-unknown` | The session hit a usage limit, and its error gives no reset time niwa can use |
| `request-failed` | The session's last request failed on a server error |
| `needs-person` | The session's last request failed in a way only a person can fix |
| `host-restarted` | The host restarted while the session was working |
| `idle-retired` | The session was retired, or its host restarted, while it was idle |
| `process-died` | The session's process died with no host restart |
| `cause-unknown` | niwa can't tell what stopped the session, whether it stopped at all, whether somebody stopped it, or whether a person's answer is owed to it |

## Stop decision reasons

The `reason` of a decision line that has a `cause` is one of these words. A
cause that is never brought back is its own reason, and so is the cause of a
session that would be brought back, which is why some words stand in both
tables. The words of the dialog's and the idle worker's lines are in [the
session watcher guide](session-watcher.md#decision-lines).

| Word | Meaning |
|---|---|
| `over-unreadable` | Whether the session's unit is marked over can't be read |
| `mode-unreadable` | The session's mode can't be read |
| `hold-unreadable` | Whether the session holds a wait record can't be read |
| `attempts-unreadable` | What the watcher keeps about the session, or the host's act history, can't be read |
| `activity-unreadable` | When a person was last active in the session can't be read |
| `unattributed-unreadable` | The time of the session's last turn that may be a person's can't be read |
| `over` | The session's unit is marked over |
| `interactive` | The session runs in interactive mode, or its launch record names no mode |
| `stopped-on-purpose` | Somebody stopped the session with niwa stop, and nobody has taken it up again since |
| `release-unknown` | Somebody stopped the session with niwa stop, and niwa can't tell whether anybody has taken it up again since |
| `stop-note-unreadable` | The session's stop note is there and can't be read |
| `retask-stopped` | A niwa retask stopped the session to wake it, and no turn is known to have come since |
| `stop-not-ruled-out` | The runner's record doesn't rule out that somebody stopped the session; the line's settle is its word for how the job ended, or for an earlier end niwa couldn't rule out |
| `cause-unknown` | niwa can't tell what stopped the session, how its last turn ended or whether a person's answer is owed to it, or the listing holds more than one row for it |
| `handover` | The cause of the same name; no line carries it yet |
| `context-full` | The cause of the same name; no line carries it yet |
| `stalled-on-person` | The cause of the same name |
| `waiting-on-person` | The cause of the same name |
| `needs-person` | The cause of the same name |
| `reset-unknown` | The session hit a usage limit, and its error gives no reset time niwa can use |
| `held` | The session holds a wait record |
| `wake-owned` | The wake pass has a wake of its own waiting for the session |
| `attempts-used` | The session was sent 3 bring-backs for the same cause, or may have been, with no turn ending normally since |
| `gave-up` | 3 tries in a row ended without a delivered wake |
| `retry-wait` | The last try ended without a delivered wake too short a while ago |
| `daily-limit` | The observer sent the session 6 wakes in the last 24 hours, counting those it couldn't confirm, those for a dialog and an act still in flight |
| `host-limit` | The host began 12 observer acts in the last hour, those for a dialog included, and not counting one refused before it stopped or woke anything, unless a dialog's mode or case had changed |
| `person-active` | A person was active in the session within the last 30 minutes |
| `unattributed-active` | The session had a turn within the last 30 minutes that may be a person's |
| `before-reset` | It is earlier than 2 minutes after the usage limit's reset time |
| `backing-off` | The wait after a server error isn't over |
| `too-soon` | The session's process died, and only one pass in a row has found it dead |
| `no-work` | The session stopped while idle, and nothing is queued for it |
| `queue-unreadable` | The session stopped while idle, and whether anything is queued for it can't be read |
| `workspace-held` | Nothing niwa reads keeps the session down, and the workspace's mode command answered interactive; no line carries it yet |
| `mode-not-asked` | Nothing niwa reads keeps the session down, and the workspace has a mode command that wasn't asked, since nothing brings a session back yet; no line carries it yet |
| `answer-failed` | The workspace's mode command exited non-zero or couldn't be started; no line carries it yet |
| `answer-timeout` | The workspace's mode command ran past its time limit, or the pass had no time left for it; no line carries it yet |
| `answer-undecided` | The workspace's mode command answered undecided; no line carries it yet |
| `answer-unreadable` | The workspace's mode command gave an answer niwa can't read; no line carries it yet |
| `answers-config-unreadable` | The workspace's configuration can't be read, so whether it has a mode command can't be told; no line carries it yet |
| `holder-unreadable` | Nothing else keeps the session down, and whether another program holds it can't be read |
| `held-elsewhere` | Nothing else keeps the session down, and another program has it open or is driving it; no line carries it yet |
| `work-in-flight` | A stalled session still has work of its own running; no line carries it yet |
| `in-flight-unreadable` | Whether a stalled session still has work of its own running can't be read; no line carries it yet |
| `cause-changed` | Right before the session was to be brought back, its cause was no longer the one decided on; no line carries it yet |
| `usage-limit` | The session would be brought back: its usage limit has reset; no line carries it as a reason yet |
| `request-failed` | The session would be brought back after a server error; no line carries it yet |
| `host-restarted` | The session would be brought back after a host restart; no line carries it yet |
| `idle-retired` | The session would be brought back for work queued for it; no line carries it yet |
| `process-died` | The session would be brought back after its process died; no line carries it yet |
